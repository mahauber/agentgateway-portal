package focus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

// Format is the file format of an export.
type Format string

// The formats of an export.
const (
	CSV     Format = "csv"
	Parquet Format = "parquet"
)

// Version is the FOCUS version of an export.
type Version string

// The FOCUS versions of an export. DefaultVersion is the newest.
const (
	Version14      Version = "1.4"
	Version15      Version = "1.5"
	DefaultVersion         = Version15
)

// ParseVersion returns the version named by s, DefaultVersion when s is empty, or ErrVersion.
func ParseVersion(s string) (Version, error) {
	if s == "" {
		return DefaultVersion, nil
	}

	if _, ok := views[Version(s)]; !ok {
		return "", ErrVersion
	}

	return Version(s), nil
}

// The errors of a filter that the caller can correct.
var (
	ErrInvalidRange = errors.New("focus: from and to must be days with from not after to")
	ErrRangeTooLong = errors.New("focus: the range is longer than allowed")
	ErrInvalidKind  = errors.New("focus: caller kind must be person, machine, virtual_key or agent")
	ErrInvalidText  = errors.New("focus: cost centre is not a short text")
	ErrGateway      = errors.New("focus: gateway must be 1 to 32 characters of a-z, 0-9 and -")
	ErrMetadata     = errors.New("focus: metadata must pair a metadata name with a value of 1 to 128 characters")
	ErrFormat       = errors.New("focus: format must be csv or parquet")
	ErrVersion      = errors.New("focus: version must be 1.4 or 1.5")
)

// ErrBusy is returned by Export while Options.MaxConcurrent other exports run.
var ErrBusy = errors.New("focus: too many exports are running")

// TagPrefix starts the keys of the tags the export writes into the column Tags.
const TagPrefix = "agentgateway/"

// MaxTextBytes is the longest text in bytes that a FOCUS column takes from the configuration or a
// filter.
const MaxTextBytes = 255

// MaxPreviewRows is the most rows one preview returns.
const MaxPreviewRows = 100

// ErrPreviewLimit is returned by Preview for a limit outside 1 to MaxPreviewRows.
var ErrPreviewLimit = fmt.Errorf("focus: limit must be between 1 and %d", MaxPreviewRows)

const (
	defaultMaxRangeDays = 92
	defaultConcurrent   = 2
	defaultName         = "agentgateway"
	flushEvery          = 256
	flushFirst          = 8
)

var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

// Options configures the export. Empty fields take their defaults.
type Options struct {
	// Currency is the ISO 4217 code of BillingCurrency, EUR by default.
	Currency string
	// BillingAccountID and BillingAccountName fill the columns of that name, agentgateway by
	// default.
	BillingAccountID   string
	BillingAccountName string
	// ProviderName fills HostProviderName, InvoiceIssuerName and ServiceProviderName,
	// agentgateway by default.
	ProviderName string
	// GatewayDisplayNames maps a gateway's name to its display name for SubAccountName in FOCUS 1.5;
	// a gateway not in it, or with an empty display name, carries its name.
	GatewayDisplayNames map[string]string
	// MaxRangeDays is the longest range of days one export covers, 92 by default.
	MaxRangeDays int
	// MaxConcurrent is the most exports that run at once, each holding a database connection, 2 by
	// default.
	MaxConcurrent int
}

func (o Options) withDefaults() Options {
	if o.Currency == "" {
		o.Currency = "EUR"
	}

	if o.BillingAccountID == "" {
		o.BillingAccountID = defaultName
	}

	if o.BillingAccountName == "" {
		o.BillingAccountName = defaultName
	}

	if o.ProviderName == "" {
		o.ProviderName = defaultName
	}

	if o.MaxRangeDays == 0 {
		o.MaxRangeDays = defaultMaxRangeDays
	}

	if o.MaxConcurrent == 0 {
		o.MaxConcurrent = defaultConcurrent
	}

	return o
}

func (o Options) check() error {
	var errs []error

	if !currencyCode.MatchString(o.Currency) {
		errs = append(errs, fmt.Errorf("currency %q is not an ISO 4217 code", o.Currency))
	}

	for _, s := range []string{o.BillingAccountID, o.BillingAccountName, o.ProviderName} {
		if !ValidText(s) {
			errs = append(errs, fmt.Errorf("%q is not a short text", s))
		}
	}

	for name, display := range o.GatewayDisplayNames {
		if !usage.ValidGateway(name) {
			errs = append(errs, fmt.Errorf("gateway %q is not a gateway name", name))
		}

		if display != "" && !ValidText(display) {
			errs = append(errs, fmt.Errorf("%q is not a short text", display))
		}
	}

	if o.MaxRangeDays < 1 {
		errs = append(errs, errors.New("the longest range must be at least one day"))
	}

	if o.MaxConcurrent < 1 {
		errs = append(errs, errors.New("at least one export must be allowed at once"))
	}

	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("focus: options: %w", err)
	}

	return nil
}

// Filter selects the rows of an export: the days from From to To, both included, as dates in UTC,
// and optionally one caller kind, one cost centre, one gateway, and the rows whose tags hold each
// pair of Metadata under agentgateway/<name>.
type Filter struct {
	From       time.Time
	To         time.Time
	CallerKind usage.CallerKind
	CostCenter string
	Gateway    string
	Metadata   map[string]string
}

// Exporter streams the view focus_v1_4 or focus_v1_5 as CSV or Parquet.
type Exporter struct {
	pool  *pgxpool.Pool
	opts  Options
	slots chan struct{}
}

// New returns an exporter that reads from pool with opts, or an error when opts are invalid.
func New(pool *pgxpool.Pool, opts Options) (*Exporter, error) {
	opts = opts.withDefaults()
	if err := opts.check(); err != nil {
		return nil, err
	}

	return &Exporter{pool: pool, opts: opts, slots: make(chan struct{}, opts.MaxConcurrent)}, nil
}

// Currency returns the billing currency of the export.
func (e *Exporter) Currency() string {
	return e.opts.Currency
}

// Check returns ErrInvalidRange, ErrRangeTooLong, ErrInvalidKind, ErrInvalidText, ErrGateway or
// ErrMetadata when f cannot be exported.
func (e *Exporter) Check(f Filter) error {
	return f.check(e.opts.MaxRangeDays)
}

func (f Filter) check(maxDays int) error {
	from, to := day(f.From), day(f.To)

	switch {
	case f.From.IsZero() || f.To.IsZero() || to.Before(from):
		return ErrInvalidRange
	case maxDays > 0 && int64(to.Sub(from)/(24*time.Hour)) >= int64(maxDays):
		return fmt.Errorf("%w: at most %d days", ErrRangeTooLong, maxDays)
	}

	switch f.CallerKind {
	case "", usage.Agent, usage.Person, usage.Machine, usage.VirtualKey:
	default:
		return ErrInvalidKind
	}

	if f.CostCenter != "" && !ValidText(f.CostCenter) {
		return ErrInvalidText
	}

	if f.Gateway != "" && !usage.ValidGateway(f.Gateway) {
		return ErrGateway
	}

	return checkMetadata(f.Metadata)
}

func checkMetadata(m map[string]string) error {
	for name, value := range m {
		if !usage.ValidMetadataName(name) || !usage.ValidMetadataValue(value) {
			return ErrMetadata
		}
	}

	return nil
}

func (f Filter) args(prefix string) []any {
	var tags *string

	if len(f.Metadata) > 0 {
		prefixed := make(map[string]string, len(f.Metadata))
		for name, value := range f.Metadata {
			prefixed[prefix+name] = value
		}

		b, _ := json.Marshal(prefixed)
		t := string(b)
		tags = &t
	}

	return []any{day(f.From), day(f.To).AddDate(0, 0, 1), string(f.CallerKind), f.CostCenter, f.Gateway, tags}
}

// Export writes the rows of f as FOCUS version v in format to the writer that begin returns. It
// calls begin only once the query has started, so an error returned before that leaves the caller
// free to answer otherwise; an error after it means the output is cut short. Memory stays bounded
// by the rows of one Parquet row group. While Options.MaxConcurrent exports run, it returns ErrBusy
// at once.
func (e *Exporter) Export(ctx context.Context, f Filter, v Version, format Format, begin func() io.Writer) error {
	if err := e.Check(f); err != nil {
		return err
	}

	if _, ok := views[v]; !ok {
		return ErrVersion
	}

	if format != CSV && format != Parquet {
		return ErrFormat
	}

	select {
	case e.slots <- struct{}{}:
		defer func() { <-e.slots }()
	default:
		return ErrBusy
	}

	tx, err := e.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("focus: begin: %w", err)
	}

	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	rows, err := e.query(ctx, tx, f, v)
	if err != nil {
		return fmt.Errorf("focus: query: %w", err)
	}
	defer rows.Close()

	scan := scanner(v)

	first, hasFirst, err := peek(rows, scan)
	if err != nil {
		return fmt.Errorf("focus: query: %w", err)
	}

	write := writeCSV
	if format == Parquet {
		write = writeParquet
	}

	if err := write(begin(), v, stream(rows, scan, first, hasFirst)); err != nil {
		return fmt.Errorf("focus: write %s: %w", format, err)
	}

	return nil
}

func (e *Exporter) query(ctx context.Context, tx pgx.Tx, f Filter, v Version) (pgx.Rows, error) {
	if _, err := tx.Exec(ctx, settingsSQL,
		e.opts.Currency, e.opts.BillingAccountID, e.opts.BillingAccountName, e.opts.ProviderName,
		e.opts.gatewayDisplayNames(),
	); err != nil {
		return nil, err
	}

	return tx.Query(ctx, selectSQL[v], f.args(TagPrefix)...)
}

func stream(rows pgx.Rows, scan func(pgx.Rows) (Row, error), first Row, hasFirst bool) iter.Seq2[Row, error] {
	return func(yield func(Row, error) bool) {
		if !hasFirst || !yield(first, nil) {
			return
		}

		for rows.Next() {
			r, err := scan(rows)
			if !yield(r, err) || err != nil {
				return
			}
		}

		if err := rows.Err(); err != nil {
			yield(Row{}, err)
		}
	}
}

func peek(rows pgx.Rows, scan func(pgx.Rows) (Row, error)) (Row, bool, error) {
	if !rows.Next() {
		return Row{}, false, rows.Err()
	}

	r, err := scan(rows)

	return r, err == nil, err
}

func day(t time.Time) time.Time {
	y, m, d := t.UTC().Date()

	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func (o Options) gatewayDisplayNames() string {
	names := make(map[string]string, len(o.GatewayDisplayNames))

	for name, display := range o.GatewayDisplayNames {
		if display != "" {
			names[name] = display
		}
	}

	b, _ := json.Marshal(names)

	return string(b)
}

// ValidText reports whether s can fill a FOCUS text column from the configuration or a filter: 1 to
// MaxTextBytes bytes of UTF-8 without NUL.
func ValidText(s string) bool {
	return s != "" && len(s) <= MaxTextBytes && !strings.ContainsRune(s, 0) && utf8.ValidString(s)
}

func flush(w io.Writer) {
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

// Count returns how many rows an export of f holds in either version. Unlike an export, it takes a
// range of any length.
func (e *Exporter) Count(ctx context.Context, f Filter) (int64, error) {
	if err := f.check(0); err != nil {
		return 0, err
	}

	var n int64
	if err := e.pool.QueryRow(ctx, countSQL, f.args("")...).Scan(&n); err != nil {
		return 0, fmt.Errorf("focus: count: %w", err)
	}

	return n, nil
}

// Preview returns the first limit rows that an export of f as FOCUS version v would hold, in the
// same order, read in one short transaction from the days and callers that hold them. It takes no
// export slot, so it runs while Options.MaxConcurrent exports do.
func (e *Exporter) Preview(ctx context.Context, f Filter, v Version, limit int) ([]Row, error) {
	if err := e.Check(f); err != nil {
		return nil, err
	}

	if _, ok := views[v]; !ok {
		return nil, ErrVersion
	}

	if limit < 1 || limit > MaxPreviewRows {
		return nil, ErrPreviewLimit
	}

	tx, err := e.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("focus: begin: %w", err)
	}

	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	out := make([]Row, 0, limit)

	var (
		end          time.Time
		kind, caller string
	)

	err = tx.QueryRow(ctx, previewBoundSQL, append(f.args(""), limit)...).Scan(&end, &kind, &caller)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}

	if err != nil {
		return nil, fmt.Errorf("focus: preview: %w", err)
	}

	f.To = end

	if _, err := tx.Exec(ctx, settingsSQL,
		e.opts.Currency, e.opts.BillingAccountID, e.opts.BillingAccountName, e.opts.ProviderName,
		e.opts.gatewayDisplayNames(),
	); err != nil {
		return nil, fmt.Errorf("focus: preview: %w", err)
	}

	rows, err := tx.Query(ctx, previewSQL[v], append(f.args(TagPrefix), day(end), kind, caller, limit)...)
	if err != nil {
		return nil, fmt.Errorf("focus: preview: %w", err)
	}

	defer rows.Close()

	scan := scanner(v)

	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("focus: preview: %w", err)
		}

		out = append(out, r)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("focus: preview: %w", err)
	}

	return out, nil
}
