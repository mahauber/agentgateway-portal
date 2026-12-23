// Package peopleapi serves what the portal holds about a person: to admins the search for a person's
// ids under POST /api/v1/people/search and the export of the ids they confirm under
// POST /api/v1/people/export, and to every signed-in person the export of their own data under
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
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/people"
)

// CSRFHeader must be "1" on every POST, which a form of another site cannot send.
const CSRFHeader = "X-Portal-Request"

const (
	maxBody   = 64 << 10
	maxReason = 500
)

// People searches and exports; *people.Service is one.
type People interface {
	Search(ctx context.Context, text string) (people.Found, error)
	Export(ctx context.Context, p people.Person, begin func() io.Writer) error
	ExportFor(ctx context.Context, p people.Person, by identity.Actor, reason string, begin func(id int64) io.Writer) error
}

// API holds the handlers of the routes.
type API struct {
	people People
	log    *slog.Logger
	now    func() time.Time
}

// New returns the routes on p, logging to log.
func New(p People, log *slog.Logger) *API {
	return &API{people: p, log: log, now: time.Now}
}

// Register adds POST /api/v1/people/search, POST /api/v1/people/export and GET /api/v1/me/export to
// mux. The two of the admins check the caller themselves; the exports answer 429 with the code busy
// while another export runs on this instance.
func (a *API) Register(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/people/search", a.admin(a.search))
	mux.Handle("POST /api/v1/people/export", a.admin(a.export))
	mux.HandleFunc("GET /api/v1/me/export", a.mine)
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
	Reason     string          `json:"reason"`
}

func (a *API) export(w http.ResponseWriter, r *http.Request, actor identity.Actor) {
	var in exportRequest
	if !readBody(w, r, &in) {
		return
	}

	p := people.Person{JournalIDs: in.JournalIDs, SignIns: in.SignIns, Emails: in.Emails}

	if err := p.Check(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid", err.Error())

		return
	}

	if problem := checkReason(in.Reason); problem != "" {
		writeError(w, http.StatusBadRequest, "invalid", problem)

		return
	}

	record := int64(0)

	err := a.people.ExportFor(r.Context(), p, actor, in.Reason, func(id int64) io.Writer {
		record = id

		return begin(w, fmt.Sprintf("person-export-%d.json", id))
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

	began := false

	err := a.people.Export(r.Context(), people.Of(actor), func() io.Writer {
		began = true

		return begin(w, "my-data-"+a.now().UTC().Format(time.DateOnly)+".json")
	})
	if began {
		a.log.InfoContext(r.Context(), "own data exported", "subject", actor.Subject, "complete", err == nil)
	}

	a.done(w, r, "own export", err, began)
}

func begin(w http.ResponseWriter, name string) io.Writer {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)

	return w
}

func (a *API) done(w http.ResponseWriter, r *http.Request, what string, err error, began bool) {
	switch {
	case err == nil:
	case began:
		a.log.ErrorContext(r.Context(), what+" cut short", "error", err)
		panic(http.ErrAbortHandler)
	case errors.Is(err, people.ErrBusy):
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "busy", "Another export is running. Try again in a minute.")
	default:
		a.fail(w, r, what, err)
	}
}

func (a *API) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	a.log.ErrorContext(r.Context(), what+" unavailable", "error", err)

	if u, ok := errors.AsType[*people.UnavailableError](err); ok {
		writeError(w, http.StatusServiceUnavailable, "unavailable",
			"The gateway "+u.Gateway+" cannot be read right now, so the answer would not be complete. Try again later.")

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
