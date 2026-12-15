// Package callsapi serves the call log to admins: the journal's single calls under
// GET /api/v1/calls, without any prompt or answer content.
package callsapi

import (
	"context"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

// TraceIDPlaceholder is the part of a trace URL template that each call's trace id replaces.
const TraceIDPlaceholder = "{traceId}"

const (
	// TypeModel is the type of a model call, the only type of row the call log holds yet.
	TypeModel = "model"

	defaultLimit = 50
	maxLimit     = 200
	defaultRange = 24 * time.Hour
	maxText      = 255
	maxCursor    = 512
)

var traceRequestID = regexp.MustCompile(`^([0-9a-f]{32})-[0-9a-f]{16}$`)

// Journal reads the journal's single calls; *journal.Store is one.
type Journal interface {
	Calls(ctx context.Context, q journal.CallQuery) ([]journal.Call, error)
}

// Options configure the call log.
type Options struct {
	// TraceURL is a URL template with TraceIDPlaceholder that links a call to the tracing UI;
	// empty for no links. CheckTraceURL tells whether it is valid.
	TraceURL string
	// Retention is the journal's, from which each answer names the oldest time single calls are
	// kept from.
	Retention journal.Retention
}

// API holds the handler of the call log.
type API struct {
	journal Journal
	opts    Options
	log     *slog.Logger
	now     func() time.Time
}

// New returns the call log on j, logging to log. j and log must be non-nil.
func New(j Journal, o Options, log *slog.Logger) *API {
	return &API{journal: j, opts: o, log: log, now: time.Now}
}

// CheckTraceURL reports whether template is an absolute http or https URL that holds
// TraceIDPlaceholder.
func CheckTraceURL(template string) error {
	if !strings.Contains(template, TraceIDPlaceholder) {
		return fmt.Errorf("must contain %s", TraceIDPlaceholder)
	}

	u, err := url.Parse(strings.ReplaceAll(template, TraceIDPlaceholder, strings.Repeat("0", 32)))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return errors.New("must be an absolute http or https URL")
	}

	return nil
}

// Register adds GET /api/v1/calls to mux. It answers 401 without an actor in the request context
// and 403 for an actor who is not an admin.
func (a *API) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/calls", adminOnly(http.HandlerFunc(a.calls)))
}

func adminOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, ok := identity.ActorFrom(r.Context())

		switch {
		case !ok:
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Sign in first.")
		case !actor.Admin:
			writeError(w, http.StatusForbidden, "forbidden", "Only admins may read the call log.")
		default:
			next.ServeHTTP(w, r)
		}
	})
}

type tokensJSON struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
}

type directionsJSON struct {
	Input      string `json:"input"`
	Output     string `json:"output"`
	CacheRead  string `json:"cache_read"`
	CacheWrite string `json:"cache_write"`
}

type callJSON struct {
	Type            string            `json:"type"`
	Time            time.Time         `json:"time"`
	RequestID       string            `json:"request_id"`
	TraceID         *string           `json:"trace_id"`
	TraceURL        *string           `json:"trace_url"`
	CallerKind      usage.CallerKind  `json:"caller_kind"`
	Caller          string            `json:"caller"`
	CostCenter      string            `json:"cost_center"`
	Client          string            `json:"client"`
	Gateway         string            `json:"gateway"`
	Status          *int              `json:"status"`
	DurationMS      *int64            `json:"duration_ms"`
	Model           string            `json:"model"`
	RealModel       string            `json:"real_model"`
	Tokens          tokensJSON        `json:"tokens"`
	Cost            string            `json:"cost"`
	CostByDirection *directionsJSON   `json:"cost_by_direction"`
	Unpriced        bool              `json:"unpriced"`
	Metadata        map[string]string `json:"metadata"`
}

type listJSON struct {
	From       time.Time  `json:"from"`
	To         time.Time  `json:"to"`
	KeptFrom   time.Time  `json:"kept_from"`
	Calls      []callJSON `json:"calls"`
	NextCursor *string    `json:"next_cursor"`
}

func (a *API) calls(w http.ResponseWriter, r *http.Request) {
	q, err := a.query(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())

		return
	}

	limit := q.Limit
	q.Limit++

	calls, err := a.journal.Calls(r.Context(), q)
	if err != nil {
		a.log.ErrorContext(r.Context(), "call log unavailable", "error", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "The journal cannot be read right now.")

		return
	}

	out := listJSON{
		From: q.From, To: q.To, KeptFrom: a.opts.Retention.EventsKeptFrom(a.now()),
		Calls: []callJSON{},
	}

	if len(calls) > limit {
		calls = calls[:limit]
		next := encodeCursor(calls[limit-1].CallPosition)
		out.NextCursor = &next
	}

	for _, c := range calls {
		out.Calls = append(out.Calls, a.callJSON(c))
	}

	writeJSON(w, http.StatusOK, out)
}

func (a *API) callJSON(c journal.Call) callJSON {
	out := callJSON{
		Type: TypeModel, Time: c.At, RequestID: c.RequestID, CallerKind: c.CallerKind, Caller: c.Caller,
		CostCenter: c.CostCenter, Client: c.Client, Gateway: c.Gateway, Model: c.Model, RealModel: c.RealModel, Cost: c.Cost,
		Unpriced: c.Unpriced, Metadata: map[string]string{},
		Tokens: tokensJSON{
			Input: c.Tokens.Input, Output: c.Tokens.Output, CacheRead: c.Tokens.CacheRead, CacheWrite: c.Tokens.CacheWrite,
		},
	}

	if m := traceRequestID.FindStringSubmatch(c.RequestID); m != nil {
		trace := m[1]
		out.TraceID = &trace

		if a.opts.TraceURL != "" {
			link := strings.ReplaceAll(a.opts.TraceURL, TraceIDPlaceholder, trace)
			out.TraceURL = &link
		}
	}

	maps.Copy(out.Metadata, c.Tags)

	if c.HTTPStatus != 0 {
		status := c.HTTPStatus
		out.Status = &status
	}

	if c.HasDuration {
		ms := c.Duration.Milliseconds()
		out.DurationMS = &ms
	}

	if c.Split != (journal.Split{}) {
		out.CostByDirection = &directionsJSON{
			Input: c.Split.Input, Output: c.Split.Output, CacheRead: c.Split.CacheRead, CacheWrite: c.Split.CacheWrite,
		}
	}

	return out
}

func (a *API) query(v url.Values) (journal.CallQuery, error) {
	var (
		q    journal.CallQuery
		errs []error
	)

	fail := func(name, why string) { errs = append(errs, fmt.Errorf("%s %s", name, why)) }

	if t := v.Get("type"); t != "" && t != TypeModel {
		fail("type", "must be "+TypeModel)
	}

	q.From, q.To = a.timeRange(v, fail)
	q.CallerKind, q.Caller = caller(v, fail)
	q.CostCenter = text("cost_center", v.Get("cost_center"), fail)
	q.Model = text("model", v.Get("model"), fail)
	q.Client = text("client", v.Get("client"), fail)

	if q.Gateway = v.Get("gateway"); q.Gateway != "" && !usage.ValidGateway(q.Gateway) {
		fail("gateway", "must be 1 to 32 characters of a-z, 0-9 and -")
	}

	tags, err := usage.MetadataFilter(v)
	if err != nil {
		errs = append(errs, err)
	}

	q.Tags = tags
	q.Unpriced = choice("unpriced", v.Get("unpriced"), "false", "true", fail)
	q.Oldest = choice("dir", v.Get("dir"), "desc", "asc", fail)
	q.Limit = limit(v.Get("limit"), fail)

	if s := v.Get("cursor"); s != "" {
		p, err := decodeCursor(s)
		if err != nil {
			fail("cursor", "is not a cursor of this list")
		}

		q.After = &p
	}

	return q, errors.Join(errs...)
}

func (a *API) timeRange(v url.Values, fail func(string, string)) (time.Time, time.Time) {
	to := a.now().UTC()
	if s := v.Get("to"); s != "" {
		to = parseTime("to", s, fail)
	}

	from := to.Add(-defaultRange)
	if s := v.Get("from"); s != "" {
		from = parseTime("from", s, fail)
	}

	if !from.Before(to) {
		fail("from", "must be before to")
	}

	return from, to
}

func caller(v url.Values, fail func(string, string)) (usage.CallerKind, string) {
	kind := usage.CallerKind(v.Get("caller_kind"))
	switch kind {
	case "", usage.Person, usage.Machine, usage.VirtualKey, usage.Agent:
	default:
		fail("caller_kind", "must be person, machine, virtual_key or agent")
	}

	id := text("caller", v.Get("caller"), fail)

	key := text("key", v.Get("key"), fail)
	if key == "" {
		return kind, id
	}

	if (kind != "" && kind != usage.VirtualKey) || (id != "" && id != key) {
		fail("key", "must name the same caller as caller_kind and caller")
	}

	return usage.VirtualKey, key
}

func choice(name, s, off, on string, fail func(string, string)) bool {
	switch s {
	case "", off:
		return false
	case on:
		return true
	}

	fail(name, "must be "+off+" or "+on)

	return false
}

func limit(s string, fail func(string, string)) int {
	if s == "" {
		return defaultLimit
	}

	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > maxLimit {
		fail("limit", fmt.Sprintf("must be a whole number from 1 to %d", maxLimit))
	}

	return n
}

func parseTime(name, s string, fail func(string, string)) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		fail(name, "must be a time in RFC 3339, such as 2026-12-14T09:00:00Z")
	}

	return t.UTC()
}

func text(name, s string, fail func(string, string)) string {
	if len(s) > maxText || !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		fail(name, fmt.Sprintf("must be text of at most %d bytes", maxText))

		return ""
	}

	return s
}

func encodeCursor(p journal.CallPosition) string {
	return base64.RawURLEncoding.EncodeToString([]byte(p.At.UTC().Format(time.RFC3339Nano) + " " + p.RequestID))
}

func decodeCursor(s string) (journal.CallPosition, error) {
	var p journal.CallPosition

	if len(s) > maxCursor {
		return p, errors.New("too long")
	}

	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return p, err
	}

	at, id, ok := strings.Cut(string(b), " ")
	if !ok || id == "" || len(id) > maxText || !utf8.ValidString(id) || strings.ContainsRune(id, 0) {
		return p, errors.New("no request id")
	}

	p.At, err = time.Parse(time.RFC3339Nano, at)
	p.At, p.RequestID = p.At.UTC(), id

	return p, err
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
