// Package alertsapi serves the alert history and the test of a channel to admins under
// /api/v1/alerts. It never shows a channel's URL or signing key.
package alertsapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/alerts"
	"github.com/mahauber/agentgateway-portal/internal/identity"
)

// CSRFHeader must be "1" on every write.
const CSRFHeader = "X-Portal-Request"

// HistoryLimit is how many alerts GET /api/v1/alerts returns, the latest try first.
const HistoryLimit = 200

// Alerts is what the routes use; *alerts.Notifier is one.
type Alerts interface {
	Channels() []alerts.Channel
	AdminChannel() string
	Test(ctx context.Context, name string) (alerts.Entry, error)
	History(ctx context.Context, limit int) ([]alerts.Entry, error)
}

// API holds the handlers of the alerts.
type API struct {
	alerts Alerts
	log    *slog.Logger
}

// New returns the API of a, logging to log.
func New(a Alerts, log *slog.Logger) *API {
	return &API{alerts: a, log: log}
}

// Register adds GET /api/v1/alerts and POST /api/v1/alerts/channels/{name}/test to mux. The test
// answers 401 without an actor in the request context and 403 for an actor who is not an admin; the
// list does not check who calls, which server.Handler does before it.
func (a *API) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/alerts", a.list)
	mux.Handle("POST /api/v1/alerts/channels/{name}/test", write(http.HandlerFunc(a.test)))
}

func write(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, ok := identity.ActorFrom(r.Context())

		switch {
		case !ok || actor.Name == "":
			writeError(w, http.StatusUnauthorized, "unauthenticated", "sign in first")
		case !actor.Admin:
			writeError(w, http.StatusForbidden, "forbidden", "admins only")
		case r.Header.Get(CSRFHeader) != "1":
			writeError(w, http.StatusForbidden, "csrf", "writes need the header "+CSRFHeader+": 1")
		default:
			next.ServeHTTP(w, r)
		}
	})
}

type channelJSON struct {
	Name  string      `json:"name"`
	Type  alerts.Type `json:"type"`
	Admin bool        `json:"admin"`
}

type entryJSON struct {
	ID        int64         `json:"id"`
	Rule      alerts.Rule   `json:"rule"`
	Gateway   *string       `json:"gateway"`
	Key       *string       `json:"key"`
	Model     *string       `json:"model"`
	RealModel *string       `json:"real_model"`
	Budget    *string       `json:"budget"`
	Value     *string       `json:"value"`
	RequestID *int64        `json:"request_id"`
	Threshold *int          `json:"threshold"`
	Month     string        `json:"month"`
	Channel   string        `json:"channel"`
	Status    alerts.Status `json:"status"`
	Attempts  int           `json:"attempts"`
	Error     *string       `json:"error"`
	Message   string        `json:"message"`
	FirstAt   time.Time     `json:"first_at"`
	LastAt    time.Time     `json:"last_at"`
}

type listJSON struct {
	Channels []channelJSON `json:"channels"`
	Alerts   []entryJSON   `json:"alerts"`
}

func ptr[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}

	return &v
}

func entryOf(e alerts.Entry) entryJSON {
	out := entryJSON{
		ID: e.ID, Rule: e.Rule, Gateway: ptr(e.Gateway), Month: e.Month.Format("2006-01"), Channel: e.Channel,
		Status: e.Status, Attempts: e.Attempts, Error: ptr(e.Error), Message: e.Message, FirstAt: e.FirstAt, LastAt: e.LastAt,
	}

	switch e.Rule {
	case alerts.RuleBudget:
		out.Key, out.Threshold = ptr(e.Subject), ptr(e.Threshold)
	case alerts.RuleExpiry, alerts.RuleRotationOverlap, alerts.RuleRotationDue:
		out.Key = ptr(e.Subject)
	case alerts.RulePriceLoss:
		out.Model, out.RealModel = ptr(e.Subject), ptr(e.RealModel)
	case alerts.RuleOrganisationBudget, alerts.RuleCostCenterBudget, alerts.RuleModelBudget:
		dimension, value := alerts.SplitSharedSubject(e.Subject)
		out.Budget, out.Threshold = ptr(dimension), ptr(e.Threshold)

		if e.Rule != alerts.RuleOrganisationBudget {
			out.Value = ptr(value)
		}
	case alerts.RuleBudgetRequest:
		if id, err := strconv.ParseInt(e.Subject, 10, 64); err == nil {
			out.RequestID = ptr(id)
		}
	case alerts.RuleTest:
	}

	return out
}

func (a *API) list(w http.ResponseWriter, r *http.Request) {
	entries, err := a.alerts.History(r.Context(), HistoryLimit)
	if err != nil {
		a.log.ErrorContext(r.Context(), "alert history unavailable", "error", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "the alert history cannot be read right now")

		return
	}

	channels := []channelJSON{}
	for _, c := range a.alerts.Channels() {
		channels = append(channels, channelJSON{Name: c.Name, Type: c.Type, Admin: c.Name == a.alerts.AdminChannel()})
	}

	out := make([]entryJSON, 0, len(entries))
	for _, e := range entries {
		out = append(out, entryOf(e))
	}

	writeJSON(w, http.StatusOK, listJSON{Channels: channels, Alerts: out})
}

func (a *API) test(w http.ResponseWriter, r *http.Request) {
	e, err := a.alerts.Test(r.Context(), r.PathValue("name"))

	switch {
	case errors.Is(err, alerts.ErrUnknownChannel):
		writeError(w, http.StatusNotFound, "unknown_channel", "no such channel")

		return
	case err != nil:
		a.log.ErrorContext(r.Context(), "alert test not recorded", "channel", r.PathValue("name"), "error", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "the test could not be recorded")

		return
	}

	actor, _ := identity.ActorFrom(r.Context())
	a.log.InfoContext(r.Context(), "alert test", "channel", e.Channel, "status", e.Status, "actor", actor.Name, "subject", actor.Subject)
	writeJSON(w, http.StatusOK, map[string]entryJSON{"alert": entryOf(e)})
}

type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	var b errorBody

	b.Error.Code, b.Error.Message = code, message
	writeJSON(w, status, b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
