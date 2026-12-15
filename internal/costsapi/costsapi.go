// Package costsapi serves the cost data of the journal to admins: the FOCUS export under
// GET /api/v1/focus, its first rows as JSON under GET /api/v1/focus/preview and the sums under
// GET /api/v1/costs/summary.
package costsapi

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

// Journal sums the journal over a range of days and finds the models whose calls lost their price.
type Journal interface {
	Summary(ctx context.Context, from, to time.Time, gateway string, tags map[string]string) (journal.Summary, error)
	PriceLosses(ctx context.Context, since time.Time, gateway string, kind usage.CallerKind, caller string) ([]usage.PriceLoss, error)
}

// Exporter counts and streams FOCUS rows; *focus.Exporter is one.
type Exporter interface {
	Check(f focus.Filter) error
	Currency() string
	Count(ctx context.Context, f focus.Filter) (int64, error)
	Export(ctx context.Context, f focus.Filter, v focus.Version, format focus.Format, begin func() io.Writer) error
	Preview(ctx context.Context, f focus.Filter, v focus.Version, limit int) ([]focus.Row, error)
}

// Counter reports the calls without a price the journal received; *journal.Metrics is one.
type Counter interface {
	Unpriced() uint64
}

// API holds the handlers of the cost routes.
type API struct {
	journal  Journal
	exporter Exporter
	counter  Counter
	log      *slog.Logger
	now      func() time.Time
}

// New returns the cost routes on j, e and c, logging to log. All arguments must be non-nil.
func New(j Journal, e Exporter, c Counter, log *slog.Logger) *API {
	return &API{journal: j, exporter: e, counter: c, log: log, now: time.Now}
}

// Register adds GET /api/v1/focus, GET /api/v1/focus/preview and GET /api/v1/costs/summary to
// mux. Each takes the optional parameter gateway, which keeps the calls of that gateway only, and
// the parameters metadata.<name>, which keep the calls of keys with that metadata only. The export
// takes the FOCUS version 1.4 or 1.5, 1.5 when none is given, and answers 429 with
// the code busy while the exporter runs as many exports as it allows. The preview takes the same
// filters and version and returns the first limit rows of that export as JSON, 10 when no limit is
// given and at most focus.MaxPreviewRows; it never answers busy. All answer 401 without an actor in
// the request context and 403 for an actor who is not an admin; they expect the session or bearer
// middleware to have put the actor there.
func (a *API) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/focus", adminOnly(http.HandlerFunc(a.focus)))
	mux.Handle("GET /api/v1/focus/preview", adminOnly(http.HandlerFunc(a.preview)))
	mux.Handle("GET /api/v1/costs/summary", adminOnly(http.HandlerFunc(a.summary)))
}

func adminOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, ok := identity.ActorFrom(r.Context())

		switch {
		case !ok:
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Sign in first.")
		case !actor.Admin:
			writeError(w, http.StatusForbidden, "forbidden", "Only admins may read cost data.")
		default:
			next.ServeHTTP(w, r)
		}
	})
}

type kindJSON struct {
	CallerKind usage.CallerKind `json:"caller_kind"`
	Cost       money.Units      `json:"cost"`
	Calls      int64            `json:"calls"`
}

type gatewaySpendJSON struct {
	Gateway string      `json:"gateway"`
	Cost    money.Units `json:"cost"`
	Calls   int64       `json:"calls"`
}

type priceLossJSON struct {
	Gateway       string    `json:"gateway"`
	Model         string    `json:"model"`
	RealModel     string    `json:"real_model"`
	LastPriced    time.Time `json:"last_priced"`
	FirstUnpriced time.Time `json:"first_unpriced"`
	UnpricedCalls int64     `json:"unpriced_calls"`
}

func priceLossesJSON(losses []usage.PriceLoss) []priceLossJSON {
	out := make([]priceLossJSON, 0, len(losses))
	for _, l := range losses {
		out = append(out, priceLossJSON{
			Gateway: l.Gateway, Model: l.Model, RealModel: l.RealModel, LastPriced: l.LastPriced,
			FirstUnpriced: l.FirstUnpriced, UnpricedCalls: l.Unpriced,
		})
	}

	return out
}

type summaryJSON struct {
	From          string             `json:"from"`
	To            string             `json:"to"`
	Currency      string             `json:"currency"`
	Cost          money.Units        `json:"cost"`
	Calls         int64              `json:"calls"`
	Tokens        int64              `json:"tokens"`
	Rows          int64              `json:"rows"`
	ByCallerKind  []kindJSON         `json:"by_caller_kind"`
	ByGateway     []gatewaySpendJSON `json:"by_gateway"`
	Unpriced      uint64             `json:"unpriced"`
	UnpricedCalls int64              `json:"unpriced_calls"`
	JournalStart  *time.Time         `json:"journal_start"`
	PriceLosses   []priceLossJSON    `json:"price_losses"`
}

func (a *API) summary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	f, err := filter(q, "", "")
	if err == nil && f.Gateway != "" && !usage.ValidGateway(f.Gateway) {
		err = focus.ErrGateway
	}

	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())

		return
	}

	s, err := a.journal.Summary(r.Context(), f.From, f.To, f.Gateway, f.Metadata)
	if err != nil {
		a.unavailable(w, r, "summary", err)

		return
	}

	rows, err := a.exporter.Count(r.Context(), f)
	if err != nil {
		a.unavailable(w, r, "count", err)

		return
	}

	losses, err := a.journal.PriceLosses(r.Context(), a.now().Add(-usage.PriceLossWindow), f.Gateway, "", "")
	if err != nil {
		a.unavailable(w, r, "price losses", err)

		return
	}

	out := summaryJSON{
		From: q.Get("from"), To: q.Get("to"), Currency: a.exporter.Currency(), Cost: s.Cost, Calls: s.Calls,
		Tokens: s.Tokens, Rows: rows, ByCallerKind: []kindJSON{}, ByGateway: []gatewaySpendJSON{}, Unpriced: a.counter.Unpriced(),
		UnpricedCalls: s.Unpriced, JournalStart: s.JournalStart, PriceLosses: priceLossesJSON(losses),
	}

	for _, k := range s.ByCallerKind {
		out.ByCallerKind = append(out.ByCallerKind, kindJSON{CallerKind: k.Kind, Cost: k.Cost, Calls: k.Calls})
	}

	for _, g := range s.ByGateway {
		out.ByGateway = append(out.ByGateway, gatewaySpendJSON{Gateway: g.Gateway, Cost: g.Cost, Calls: g.Calls})
	}

	writeJSON(w, http.StatusOK, out)
}

func (a *API) selection(w http.ResponseWriter, r *http.Request) (focus.Filter, focus.Version, bool) {
	q := r.URL.Query()

	f, err := filter(q, q.Get("caller_kind"), q.Get("cost_center"))
	if err == nil {
		err = a.exporter.Check(f)
	}

	version, versionErr := focus.ParseVersion(q.Get("version"))
	if err == nil {
		err = versionErr
	}

	switch {
	case errors.Is(err, focus.ErrRangeTooLong):
		writeError(w, http.StatusBadRequest, "range_too_long", err.Error())

		return f, version, false
	case err != nil:
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())

		return f, version, false
	}

	return f, version, true
}

func (a *API) focus(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	format := focus.Format(q.Get("format"))
	if format == "" {
		format = focus.CSV
	}

	f, version, ok := a.selection(w, r)
	if !ok {
		return
	}

	if format != focus.CSV && format != focus.Parquet {
		writeError(w, http.StatusBadRequest, "invalid_request", focus.ErrFormat.Error())

		return
	}

	began := false
	begin := func() io.Writer {
		began = true

		contentType := "text/csv; charset=utf-8"
		if format == focus.Parquet {
			contentType = "application/vnd.apache.parquet"
		}

		h := w.Header()
		h.Set("Content-Type", contentType)
		h.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q",
			"focus-"+q.Get("from")+"-"+q.Get("to")+"."+string(format)))
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)

		return w
	}

	err := a.exporter.Export(r.Context(), f, version, format, begin)

	switch {
	case err == nil:
	case errors.Is(err, focus.ErrBusy):
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "busy", "Other exports are running. Try again in a minute.")
	case !began:
		a.unavailable(w, r, "export", err)
	default:
		a.log.ErrorContext(r.Context(), "focus export cut short", "error", err)
		panic(http.ErrAbortHandler)
	}
}

const defaultPreviewRows = 10

type previewJSON struct {
	Version focus.Version    `json:"version"`
	Rows    []map[string]any `json:"rows"`
}

func (a *API) preview(w http.ResponseWriter, r *http.Request) {
	f, version, ok := a.selection(w, r)
	if !ok {
		return
	}

	limit := defaultPreviewRows

	if s := r.URL.Query().Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > focus.MaxPreviewRows {
			writeError(w, http.StatusBadRequest, "invalid_request", focus.ErrPreviewLimit.Error())

			return
		}

		limit = n
	}

	rows, err := a.exporter.Preview(r.Context(), f, version, limit)
	if err != nil {
		a.unavailable(w, r, "preview", err)

		return
	}

	out := previewJSON{Version: version, Rows: make([]map[string]any, len(rows))}
	for i, row := range rows {
		out.Rows[i] = focus.Record(row, version)
	}

	writeJSON(w, http.StatusOK, out)
}

func filter(q url.Values, kind, costCenter string) (focus.Filter, error) {
	var errs []error

	f := focus.Filter{CallerKind: usage.CallerKind(kind), CostCenter: costCenter, Gateway: q.Get("gateway")}

	f.From, errs = parseDay("from", q.Get("from"), errs)
	f.To, errs = parseDay("to", q.Get("to"), errs)

	var err error
	if f.Metadata, err = usage.MetadataFilter(q); err != nil {
		errs = append(errs, err)
	}

	if err := errors.Join(errs...); err != nil {
		return f, err
	}

	if f.To.Before(f.From) {
		return f, errors.New("to must not be before from")
	}

	return f, nil
}

func parseDay(name, value string, errs []error) (time.Time, []error) {
	t, err := time.Parse(time.DateOnly, value)
	if err != nil {
		return t, append(errs, fmt.Errorf("%s must be a day as YYYY-MM-DD", name))
	}

	return t, errs
}

func (a *API) unavailable(w http.ResponseWriter, r *http.Request, what string, err error) {
	a.log.ErrorContext(r.Context(), "cost data unavailable", "step", what, "error", err)
	writeError(w, http.StatusServiceUnavailable, "unavailable", "The journal cannot be read right now.")
}

type errorJSON struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	var e errorJSON

	e.Error.Code, e.Error.Message = code, message
	writeJSON(w, status, e)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.MarshalWrite(w, v, json.Deterministic(true))
}
