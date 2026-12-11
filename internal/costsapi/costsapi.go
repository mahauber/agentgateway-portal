// Package costsapi serves the cost data of the journal to admins: the FOCUS export under
// GET /api/v1/focus and the sums under GET /api/v1/costs/summary.
package costsapi

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

// Journal sums the journal over a range of days.
type Journal interface {
	Summary(ctx context.Context, from, to time.Time) (journal.Summary, error)
}

// Exporter counts and streams FOCUS rows; *focus.Exporter is one.
type Exporter interface {
	Check(f focus.Filter) error
	Currency() string
	Count(ctx context.Context, f focus.Filter) (int64, error)
	Export(ctx context.Context, f focus.Filter, v focus.Version, format focus.Format, begin func() io.Writer) error
}

// Counter reports the records the journal ignored; *journal.Metrics is one.
type Counter interface {
	Ignored(reason journal.Reason) uint64
}

// API holds the handlers of the cost routes.
type API struct {
	journal  Journal
	exporter Exporter
	counter  Counter
	log      *slog.Logger
}

// New returns the cost routes on j, e and c, logging to log. All arguments must be non-nil.
func New(j Journal, e Exporter, c Counter, log *slog.Logger) *API {
	return &API{journal: j, exporter: e, counter: c, log: log}
}

// Register adds GET /api/v1/focus and GET /api/v1/costs/summary to mux; the export takes the
// FOCUS version 1.4 or 1.5, 1.5 when none is given, and answers 429 with the code busy while the
// exporter runs as many exports as it allows. Both answer 401 without an actor in the request
// context and 403 for an actor who is not an admin; they expect the session or bearer middleware to
// have put the actor there.
func (a *API) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/focus", adminOnly(http.HandlerFunc(a.focus)))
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

type summaryJSON struct {
	From         string      `json:"from"`
	To           string      `json:"to"`
	Currency     string      `json:"currency"`
	Cost         money.Units `json:"cost"`
	Calls        int64       `json:"calls"`
	Tokens       int64       `json:"tokens"`
	Rows         int64       `json:"rows"`
	ByCallerKind []kindJSON  `json:"by_caller_kind"`
	Unpriced     uint64      `json:"unpriced"`
	JournalStart *time.Time  `json:"journal_start"`
}

func (a *API) summary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	f, err := filter(q.Get("from"), q.Get("to"), "", "")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())

		return
	}

	s, err := a.journal.Summary(r.Context(), f.From, f.To)
	if err != nil {
		a.unavailable(w, r, "summary", err)

		return
	}

	rows, err := a.exporter.Count(r.Context(), f)
	if err != nil {
		a.unavailable(w, r, "count", err)

		return
	}

	out := summaryJSON{
		From: q.Get("from"), To: q.Get("to"), Currency: a.exporter.Currency(), Cost: s.Cost, Calls: s.Calls,
		Tokens: s.Tokens, Rows: rows, ByCallerKind: []kindJSON{}, Unpriced: a.counter.Ignored(journal.ReasonUnpriced),
		JournalStart: s.JournalStart,
	}

	for _, k := range s.ByCallerKind {
		out.ByCallerKind = append(out.ByCallerKind, kindJSON{CallerKind: k.Kind, Cost: k.Cost, Calls: k.Calls})
	}

	writeJSON(w, http.StatusOK, out)
}

func (a *API) focus(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	format := focus.Format(q.Get("format"))
	if format == "" {
		format = focus.CSV
	}

	f, err := filter(q.Get("from"), q.Get("to"), q.Get("caller_kind"), q.Get("cost_center"))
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

		return
	case err != nil:
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())

		return
	case format != focus.CSV && format != focus.Parquet:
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

	err = a.exporter.Export(r.Context(), f, version, format, begin)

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

func filter(from, to, kind, costCenter string) (focus.Filter, error) {
	var errs []error

	f := focus.Filter{CallerKind: usage.CallerKind(kind), CostCenter: costCenter}

	f.From, errs = parseDay("from", from, errs)
	f.To, errs = parseDay("to", to, errs)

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
	_ = json.MarshalWrite(w, v)
}
