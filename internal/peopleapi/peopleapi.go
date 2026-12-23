// Package peopleapi serves what the portal holds about a person: to admins the search for a person's
// ids under POST /api/v1/people/search, and the export and the erasure of the ids they confirm under
// POST /api/v1/people/export and POST /api/v1/erasures; the list of erasures, without ids, under
// GET /api/v1/erasures; and to every signed-in person the export of their own data under
// GET /api/v1/me/export, which takes the person from the actor of the request alone.
package peopleapi

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/people"
)

// CSRFHeader must be "1" on every POST, which a form of another site cannot send.
const CSRFHeader = "X-Portal-Request"

// StalledAfter is how long a client may take none of an export before the connection is aborted.
const StalledAfter = 45 * time.Second

const (
	maxBody   = 64 << 10
	maxReason = 500
)

// People searches and exports; *people.Service is one.
type People interface {
	Search(ctx context.Context, text string) (people.Found, error)
	Export(ctx context.Context, p people.Person, compressed bool, begin func() io.Writer) error
	ExportFor(ctx context.Context, p people.Person, by identity.Actor, reason string, compressed bool, begin func(id int64) io.Writer) error
	PreviewErasure(ctx context.Context, p people.Person, actions people.Actions, reason string, by identity.Actor) (people.Preview, error)
	StartErasure(ctx context.Context, p people.Person, actions people.Actions, reason string, by identity.Actor) (people.Erasure, error)
	Erasures(ctx context.Context) ([]people.Erasure, error)
}

// API holds the handlers of the routes.
type API struct {
	people People
	log    *slog.Logger
	now    func() time.Time
	stall  time.Duration
}

// New returns the routes on p, logging to log.
func New(p People, log *slog.Logger) *API {
	return &API{people: p, log: log, now: time.Now, stall: StalledAfter}
}

// Register adds POST /api/v1/people/search, POST /api/v1/people/export, GET /api/v1/me/export and GET
// and POST /api/v1/erasures to mux. The three that take a POST check the caller themselves; GET
// /api/v1/erasures does not, which server.Handler does before it. The exports answer 429 with the code busy
// while another one of the same route is built on this instance, the caller's last one is still sent or
// too many are, and 507 with the code too_large for a document beyond people.MaxFileBytes. They are
// compressed with gzip for a client that accepts it, and cut off when it takes nothing for StalledAfter.
func (a *API) Register(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/people/search", a.admin(a.search))
	mux.Handle("POST /api/v1/people/export", a.admin(a.export))
	mux.HandleFunc("GET /api/v1/me/export", a.mine)
	mux.Handle("POST /api/v1/erasures", a.admin(a.erase))
	mux.HandleFunc("GET /api/v1/erasures", a.erasures)
}

func (a *API) admin(next func(http.ResponseWriter, *http.Request, identity.Actor)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, ok := identity.ActorFrom(r.Context())

		switch {
		case !ok || actor.Name == "" || actor.Subject == "":
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Sign in first.")
		case !actor.Admin:
			writeError(w, http.StatusForbidden, "forbidden", "Admins only.")
		case r.Header.Get(CSRFHeader) != "1":
			writeError(w, http.StatusForbidden, "csrf", "writes need the header "+CSRFHeader+": 1")
		default:
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
			next(w, r, actor)
		}
	})
}

func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.UnmarshalRead(r.Body, v, json.RejectUnknownMembers(true)); err != nil {
		writeError(w, http.StatusBadRequest, "invalid", "the body is not the expected JSON object")

		return false
	}

	return true
}

type searchRequest struct {
	Text string `json:"text"`
}

func (a *API) search(w http.ResponseWriter, r *http.Request, actor identity.Actor) {
	var in searchRequest
	if !readBody(w, r, &in) {
		return
	}

	found, err := a.people.Search(r.Context(), in.Text)

	switch {
	case errors.Is(err, people.ErrText):
		writeError(w, http.StatusBadRequest, "invalid", err.Error())
	case err != nil:
		a.fail(w, r, "person search", err)
	default:
		a.log.InfoContext(r.Context(), "person searched", "actor", actor.Name, "subject", actor.Subject)
		writeJSON(w, http.StatusOK, found)
	}
}

type exportRequest struct {
	JournalIDs []string        `json:"journal_ids"`
	SignIns    []people.SignIn `json:"sign_ins"`
	Emails     []string        `json:"emails"`
	Names      []string        `json:"names"`
	Reason     string          `json:"reason"`
}

func (a *API) export(w http.ResponseWriter, r *http.Request, actor identity.Actor) {
	var in exportRequest
	if !readBody(w, r, &in) {
		return
	}

	p := people.Person{JournalIDs: in.JournalIDs, SignIns: in.SignIns, Emails: in.Emails, Names: in.Names}

	if err := p.Check(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid", err.Error())

		return
	}

	if problem := checkReason(in.Reason); problem != "" {
		writeError(w, http.StatusBadRequest, "invalid", problem)

		return
	}

	record, compressed := int64(0), acceptsGzip(r)

	err := a.people.ExportFor(r.Context(), p, actor, in.Reason, compressed, func(id int64) io.Writer {
		record = id

		return a.begin(w, r, fmt.Sprintf("person-export-%d.json", id), compressed)
	})
	if record != 0 {
		a.log.InfoContext(r.Context(), "person exported", "actor", actor.Name, "subject", actor.Subject, "id", record, "complete", err == nil)
	}

	a.done(w, r, "person export", err, record != 0)
}

func (a *API) mine(w http.ResponseWriter, r *http.Request) {
	actor, ok := identity.ActorFrom(r.Context())
	if !ok || actor.Name == "" || actor.Subject == "" {
		writeError(w, http.StatusUnauthorized, "unauthenticated", "Sign in first.")

		return
	}

	began, compressed := false, acceptsGzip(r)

	err := a.people.Export(r.Context(), people.Of(actor), compressed, func() io.Writer {
		began = true

		return a.begin(w, r, "my-data-"+a.now().UTC().Format(time.DateOnly)+".json", compressed)
	})
	if began {
		a.log.InfoContext(r.Context(), "own data exported", "subject", actor.Subject, "complete", err == nil)
	}

	a.done(w, r, "own export", err, began)
}

func acceptsGzip(r *http.Request) bool {
	for accepted := range strings.SplitSeq(strings.Join(r.Header.Values("Accept-Encoding"), ","), ",") {
		coding, weight, _ := strings.Cut(accepted, ";")
		if !strings.EqualFold(strings.TrimSpace(coding), "gzip") {
			continue
		}

		q, given := strings.CutPrefix(strings.ReplaceAll(strings.ToLower(weight), " ", ""), "q=")
		if !given {
			return true
		}

		v, err := strconv.ParseFloat(q, 64)

		return err == nil && v > 0
	}

	return false
}

type steadyWriter struct {
	w       io.Writer
	control *http.ResponseController
	stall   time.Duration
	end     time.Time
}

func (s steadyWriter) Write(b []byte) (int, error) {
	deadline := time.Now().Add(s.stall)
	if !s.end.IsZero() && s.end.Before(deadline) {
		deadline = s.end
	}

	_ = s.control.SetWriteDeadline(deadline)

	return s.w.Write(b)
}

func (a *API) begin(w http.ResponseWriter, r *http.Request, name string, compressed bool) io.Writer {
	h := w.Header()
	h.Add("Vary", "Accept-Encoding")

	if compressed {
		h.Set("Content-Encoding", "gzip")
	}

	h.Set("Content-Type", "application/json")
	h.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)

	end, _ := r.Context().Deadline()

	return steadyWriter{w: w, control: http.NewResponseController(w), stall: a.stall, end: end}
}

func (a *API) done(w http.ResponseWriter, r *http.Request, what string, err error, began bool) {
	switch {
	case err == nil:
	case began:
		a.log.ErrorContext(r.Context(), what+" cut short", "error", err)
		panic(http.ErrAbortHandler)
	case errors.Is(err, people.ErrBusy):
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "busy", "Another export is running, yours or someone else's. Try again in a minute.")
	case errors.Is(err, people.ErrTooLarge):
		a.log.ErrorContext(r.Context(), what+" too large", "max_bytes", people.MaxFileBytes)
		writeError(w, http.StatusInsufficientStorage, "too_large",
			"The data is more than one export can hold. Nothing was exported; an admin can read it in the portal's database.")
	default:
		a.fail(w, r, what, err)
	}
}

func (a *API) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	if invalid, ok := errors.AsType[*people.InvalidError](err); ok {
		writeError(w, http.StatusBadRequest, "invalid", invalid.Error())

		return
	}

	a.log.ErrorContext(r.Context(), what+" unavailable", "error", err)

	if u, ok := errors.AsType[*people.UnavailableError](err); ok {
		writeError(w, http.StatusServiceUnavailable, "unavailable",
			"The gateway "+u.Gateway+" cannot be read right now, so the answer would not be complete. Try again later.")

		return
	}

	if errors.Is(err, people.ErrDatabase) {
		writeError(w, http.StatusNotImplemented, "unsupported_database",
			"The portal's database cannot compare names: this needs PostgreSQL 17 or later and a database with the encoding UTF8.")

		return
	}

	writeError(w, http.StatusServiceUnavailable, "unavailable", "The data cannot be read completely right now. Try again later.")
}

func checkReason(reason string) string {
	switch {
	case strings.TrimSpace(reason) == "":
		return "reason is required"
	case utf8.RuneCountInString(reason) > maxReason || strings.ContainsFunc(reason, unicode.IsControl):
		return "reason must have at most 500 characters and no control characters"
	}

	return ""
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
