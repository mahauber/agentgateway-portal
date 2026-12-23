package people

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
)

// Format is the version of the exported document. A new field keeps it; a field that is removed or
// changes its meaning raises it.
const Format = 1

// ErrBusy is returned by an export while another one of its kind, of people for themselves or of
// admins, is built on the same service, or while the finished ones not yet sent fill its memory.
var ErrBusy = errors.New("people: another export is running")

// CountersWithin bounds the wait for the rate limit services' answers in an export.
const CountersWithin = 10 * time.Second

// ReadWithin bounds how long an export holds its database connection and its locks.
const ReadWithin = time.Minute

const (
	recordWithin = 30 * time.Second
	writeBuffer  = 64 << 10
)

// Keys reads everything the key objects of one gateway hold; *keys.Service is one.
type Keys interface {
	Held(ctx context.Context) (keys.Held, error)
}

// Gateway is one gateway with its keys.
type Gateway struct {
	Name string
	Keys Keys
}

// Amounts reads the budget amounts of one gateway; *budgets.Store is one.
type Amounts interface {
	Load(ctx context.Context) (budgets.State, error)
}

// BudgetGateway is one gateway whose budgets the portal controls.
type BudgetGateway struct {
	Usage   *budgets.Usage
	Amounts Amounts
}

// Service searches people and exports what the portal holds about one. It builds one export of a
// person for themselves and one of an admin at a time.
type Service struct {
	pool     *pgxpool.Pool
	gateways []Gateway
	budgets  []BudgetGateway
	currency string
	log      *slog.Logger
	now      func() time.Time
	own      *lane
	admins   *lane
	maxFile  int
}

// New returns a service on pool, which holds the journal, the sessions, the budget tables and the
// alerts, the keys of gateways and the budgets of those that control them. currency is the ISO 4217
// code of every amount.
func New(pool *pgxpool.Pool, gateways []Gateway, b []BudgetGateway, currency string, log *slog.Logger) *Service {
	return &Service{
		pool: pool, gateways: gateways, budgets: b, currency: currency, log: log, now: time.Now, own: newLane(), admins: newLane(),
		maxFile: MaxFileBytes,
	}
}

type document struct {
	person     Person
	budgets    []BudgetGateway
	created    time.Time
	currency   string
	incomplete []string
	contested  []string
	words      texts

	sessions       []sessionJSON
	keys           []keyJSON
	keyActions     []keyActionJSON
	requests       []requestJSON
	raises         []raiseJSON
	budgetActions  []budgetActionJSON
	amounts        []amountJSON
	counters       []budgets.JSON
	alerts         []alertJSON
	personRequests []personRequestJSON
}

type amountJSON struct {
	Gateway string         `json:"gateway"`
	Source  budgets.Source `json:"source"`
	Target  targetJSON     `json:"target"`
	Units   int64          `json:"units"`
}

// Export writes everything the portal holds about p as one JSON document to the writer that begin
// returns, compressed with gzip when compressed is set. It builds the whole document in memory first
// and calls begin only then, without a database connection or the slot of its kind, so an error
// returned before that leaves the caller free to answer otherwise; an error after it means the
// document is cut short. It returns ErrBusy at once while another export of a person for themselves
// is built, ErrTooLarge for a document beyond MaxFileBytes, and an UnavailableError for a gateway
// that cannot be read.
func (s *Service) Export(ctx context.Context, p Person, compressed bool, begin func() io.Writer) error {
	f, err := s.build(ctx, s.own, p)
	if err != nil {
		return err
	}
	defer s.own.release(f)

	return send(f, compressed, begin())
}

// ExportFor exports p as Export does on behalf of the admin by, for reason, beside the exports of
// people for themselves. It records who, when and why in the table person_request before it calls
// begin with the id of that record, and never the ids of p.
func (s *Service) ExportFor(ctx context.Context, p Person, by identity.Actor, reason string, compressed bool, begin func(id int64) io.Writer) error {
	f, err := s.build(ctx, s.admins, p)
	if err != nil {
		return err
	}
	defer s.admins.release(f)

	id, err := s.record(ctx, by, reason)
	if err != nil {
		return err
	}

	err = send(f, compressed, begin(id))
	s.finish(ctx, id, err)

	return err
}

func send(f *file, compressed bool, w io.Writer) error {
	if err := f.send(w, compressed); err != nil {
		return fmt.Errorf("people: send export: %w", err)
	}

	return nil
}

func (s *Service) build(ctx context.Context, l *lane, p Person) (*file, error) {
	return l.build(s.maxFile, func(w io.Writer) error {
		clusters, err := s.readClusters(ctx)
		if err != nil {
			return err
		}

		return s.write(ctx, p, clusters, w)
	})
}

func (s *Service) write(ctx context.Context, p Person, clusters []cluster, w io.Writer) error {
	d := &document{person: p, budgets: s.budgets, created: s.now().UTC().Truncate(time.Second), currency: s.currency, incomplete: []string{}}
	d.words.isOwn(p.terms()...)

	if err := s.readBudgets(ctx, d); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, ReadWithin)
	defer cancel()

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("people: begin: %w", err)
	}

	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if err := d.readSessions(ctx, tx); err != nil {
		return err
	}

	d.contest(holdersIn(clusters))
	d.readKeys(clusters)

	if err := d.readLedger(ctx, tx); err != nil {
		return err
	}

	if err := d.removeOthers(ctx, tx); err != nil {
		return err
	}

	if err := d.stream(ctx, tx, w); err != nil {
		return fmt.Errorf("people: write export: %w", err)
	}

	return nil
}

func (s *Service) readBudgets(ctx context.Context, d *document) error {
	for _, g := range s.budgets {
		name := g.Usage.Settings().Gateway

		st, err := g.Amounts.Load(ctx)
		if err != nil {
			return &UnavailableError{Gateway: name, Err: err}
		}

		if st.Invalid != nil || st.DefaultsInvalid != nil {
			d.incomplete = append(d.incomplete, fmt.Sprintf(
				"The budget amounts of gateway %s cannot be read; whether they name the person is not known.", name))
		}

		d.addAmounts(name, budgets.SourcePortal, st.Portal)
		d.addAmounts(name, budgets.SourceDefault, st.Defaults)
	}

	if len(d.person.JournalIDs) == 0 {
		return nil
	}

	ask, cancel := context.WithTimeout(ctx, CountersWithin)
	defer cancel()

	month := time.Date(d.created.Year(), d.created.Month(), 1, 0, 0, 0, 0, time.UTC)

	for _, g := range s.budgets {
		found, err := budgets.OfPeople(ask, []*budgets.Usage{g.Usage}, month, d.person.JournalIDs)
		if err != nil {
			return &UnavailableError{Gateway: g.Usage.Settings().Gateway, Err: err}
		}

		for _, id := range d.person.JournalIDs {
			d.counters = append(d.counters, found[id]...)
		}
	}

	return nil
}

func (d *document) addAmounts(gateway string, source budgets.Source, list []budgets.Amount) {
	for _, a := range list {
		if d.names(gateway, budgets.TargetBudget, a.Descriptor, a.Values) {
			d.amounts = append(d.amounts, amountJSON{
				Gateway: gateway, Source: source, Target: d.target(gateway, budgets.TargetBudget, a.Descriptor, a.Values), Units: a.Units,
			})
		}
	}
}

func (d *document) notes() []string {
	out := []string{
		"Other people appear by role only. A text that someone else wrote is left out and marked as withheld, unless the portal shows it to the person on My usage.",
		"Not in it: keys that belong to a group and the metadata of keys; the portal's log; and what has left the portal, such as the gateway's own log, sent messages, downloaded files and backups.",
	}

	if d.person.own {
		out = append(out, "It covers the ids this file names, which are those of your sign-in. Calls, budgets and keys under an earlier id, or "+
			"under an e-mail address that other sign-ins used too, are not in it; an admin can export those.")

		if len(d.person.JournalIDs) == 0 {
			out = append(out, "Your sign-in carried no person id, so your calls and budgets cannot be found.")
		}
	} else if len(d.contested) > 0 {
		out = append(out, "An e-mail address this file names was also found with a sign-in that is not among its ids. Past actions on keys that name only the address are left out.")
	}

	return out
}

func (d *document) stream(ctx context.Context, tx pgx.Tx, w io.Writer) error {
	buffered := bufio.NewWriterSize(w, writeBuffer)
	enc := jsontext.NewEncoder(buffered)

	if err := enc.WriteToken(jsontext.BeginObject); err != nil {
		return err
	}

	slices.SortStableFunc(d.keyActions, func(a, b keyActionJSON) int { return a.Time.Compare(b.Time) })

	for _, m := range []struct {
		name  string
		value any
	}{
		{"format", Format},
		{"created", d.created},
		{"currency", d.currency},
		{"ids", d.person},
		{"notes", d.notes()},
		{"incomplete", d.incomplete},
		{"sessions", d.sessions},
		{"keys", d.keys},
		{"key_actions", d.keyActions},
		{"budget_requests", d.requests},
		{"raises", d.raises},
		{"budget_actions", d.budgetActions},
		{"budget_amounts", d.amounts},
		{"budget_counters", d.counters},
		{"alerts", d.alerts},
		{"person_requests", d.personRequests},
	} {
		if err := errors.Join(enc.WriteToken(jsontext.String(m.name)), json.MarshalEncode(enc, m.value)); err != nil {
			return err
		}
	}

	if err := streamRows[monthJSON](ctx, tx, enc, "monthly_sums", monthlySQL, d.person.JournalIDs); err != nil {
		return err
	}

	if err := streamRows[dayJSON](ctx, tx, enc, "daily_sums", dailySQL, d.person.JournalIDs); err != nil {
		return err
	}

	if err := streamRows[callJSON](ctx, tx, enc, "calls", callsSQL, d.person.JournalIDs); err != nil {
		return err
	}

	return errors.Join(
		enc.WriteToken(jsontext.String("complete")), enc.WriteToken(jsontext.True), enc.WriteToken(jsontext.EndObject), buffered.Flush(),
	)
}

func streamRows[T any](ctx context.Context, tx pgx.Tx, enc *jsontext.Encoder, name, sql string, args ...any) error {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	defer rows.Close()

	if err := errors.Join(enc.WriteToken(jsontext.String(name)), enc.WriteToken(jsontext.BeginArray)); err != nil {
		return err
	}

	for rows.Next() {
		v, err := pgx.RowToStructByPos[T](rows)
		if err == nil {
			err = json.MarshalEncode(enc, v)
		}

		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}

	return enc.WriteToken(jsontext.EndArray)
}
