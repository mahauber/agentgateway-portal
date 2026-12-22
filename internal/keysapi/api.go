// Package keysapi serves the JSON API of virtual keys, their audit log, the offered models and
// the gateway status under /api/v1. Every route requires an admin; writes also require the
// header X-Portal-Request: 1.
package keysapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/gateway"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

// CSRFHeader must be "1" on every write.
const CSRFHeader = "X-Portal-Request"

const maxBody = 64 << 10

// Gateway is one gateway whose keys the API serves: its name in the query parameter gateway, the
// name shown for it, its keys and its check.
type Gateway struct {
	Name        string
	DisplayName string
	Keys        *keys.Service
	Checker     *gateway.Checker
}

// Deps are what the handlers use. Gateways lists every gateway, the default first; a request
// without the query parameter gateway is served by the default. DefaultMonthlyBudget is the budget
// the new-key dialog suggests, DefaultThrottleRequestsPerMinute the rate it suggests for the budget
// mode throttle; BudgetWarnings are the shares of a key's budget at which a key is marked, and
// AlertBudgetThresholds those at which a key with an alert channel alerts unless it names its own.
// IntakeWarning, when set, is shown with every gateway check. Now defaults to time.Now.
type Deps struct {
	Gateways                         []Gateway
	Usage                            usage.Source
	Log                              *slog.Logger
	DefaultMonthlyBudget             money.Units
	DefaultThrottleRequestsPerMinute int64
	BudgetWarnings                   budget.Thresholds
	AlertBudgetThresholds            budget.Thresholds
	IntakeWarning                    string
	// BudgetAudit is the log of budget changes, which the audit log shows beside the revisions of
	// keys; nil leaves them out. UnitsPerCurrencyUnit converts its amounts.
	BudgetAudit          BudgetAudit
	UnitsPerCurrencyUnit int64
	// BudgetGateways names the gateways whose budgets the portal controls, so that their keys can
	// be raised.
	BudgetGateways []string
	// Credits reads the raises of keys, which a key's status, used share and warning take off its
	// spend; nil takes none off.
	Credits budgets.KeyCreditReader
	Now     func() time.Time
}

type handler struct {
	Deps

	gw      Gateway
	credits map[string]money.Units
}

// Register adds the routes of gateways, keys, audit, models and the gateway check to mux. The routes
// that write answer 401 without an actor in the request context and 403 for one who is not an admin;
// those that read do not check who calls, which server.Handler does before them.
func Register(mux *http.ServeMux, d Deps) {
	if d.Now == nil {
		d.Now = time.Now
	}

	h := &handler{Deps: d}

	mux.HandleFunc("GET /api/v1/gateways", h.gateways)
	mux.Handle("GET /api/v1/keys", h.read((*handler).listKeys))
	mux.Handle("POST /api/v1/keys", h.write((*handler).createKey))
	mux.Handle("GET /api/v1/keys/{name}", h.read((*handler).getKey))
	mux.Handle("PATCH /api/v1/keys/{name}", h.write((*handler).editKey))
	mux.Handle("POST /api/v1/keys/{name}/rotate", h.write((*handler).rotateKey))
	mux.Handle("POST /api/v1/keys/{name}/revoke", h.write((*handler).revokeKey))
	mux.Handle("POST /api/v1/keys/{name}/revoke-previous", h.write((*handler).revokePrevious))
	mux.Handle("POST /api/v1/keys/{name}/owner/unbind", h.write((*handler).unbindOwner))
	mux.Handle("GET /api/v1/audit", h.read((*handler).audit))
	mux.Handle("GET /api/v1/audit.csv", h.read((*handler).auditCSV))
	mux.Handle("GET /api/v1/models", h.read((*handler).models))
	mux.Handle("GET /api/v1/gateway", h.read((*handler).gateway))
}

func (h *handler) read(next func(*handler, http.ResponseWriter, *http.Request)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g, ok := h.on(w, r); ok {
			next(g, w, r)
		}
	})
}

func (h *handler) write(next func(*handler, http.ResponseWriter, *http.Request, identity.Actor)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, ok := h.admin(w, r)
		if !ok {
			return
		}

		if r.Header.Get(CSRFHeader) != "1" {
			writeError(w, http.StatusForbidden, "csrf", "writes need the header "+CSRFHeader+": 1")

			return
		}

		g, ok := h.on(w, r)
		if !ok {
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		next(g, w, r, a)
	})
}

func (h *handler) on(w http.ResponseWriter, r *http.Request) (*handler, bool) {
	name := r.URL.Query().Get("gateway")

	for _, g := range h.Gateways {
		if name == "" || g.Name == name {
			return &handler{Deps: h.Deps, gw: g}, true
		}
	}

	writeError(w, http.StatusNotFound, "unknown_gateway", "no such gateway")

	return nil, false
}

type gatewayJSON struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Default     bool   `json:"default"`
	Budgets     bool   `json:"budgets"`
}

func (h *handler) gateways(w http.ResponseWriter, _ *http.Request) {
	out := make([]gatewayJSON, len(h.Gateways))
	for i, g := range h.Gateways {
		out[i] = gatewayJSON{Name: g.Name, DisplayName: g.DisplayName, Default: i == 0, Budgets: slices.Contains(h.BudgetGateways, g.Name)}
	}

	writeJSON(w, http.StatusOK, map[string][]gatewayJSON{"gateways": out})
}

func (h *handler) admin(w http.ResponseWriter, r *http.Request) (identity.Actor, bool) {
	a, ok := identity.ActorFrom(r.Context())

	switch {
	case !ok || a.Name == "":
		writeError(w, http.StatusUnauthorized, "unauthenticated", "sign in first")
	case !a.Admin:
		writeError(w, http.StatusForbidden, "forbidden", "admins only")
	default:
		return a, true
	}

	return identity.Actor{}, false
}

func (h *handler) models(w http.ResponseWriter, r *http.Request) {
	models, err := h.gw.Checker.Models(r.Context())
	if err != nil {
		h.fail(w, r, err)

		return
	}

	writeJSON(w, http.StatusOK, models)
}

func (h *handler) gateway(w http.ResponseWriter, r *http.Request) {
	st, err := h.gw.Checker.Status(r.Context())
	if err != nil {
		h.fail(w, r, err)

		return
	}

	writeJSON(w, http.StatusOK, gatewayCheck{Status: st, IntakeWarning: h.IntakeWarning})
}

type gatewayCheck struct {
	gateway.Status

	IntakeWarning string `json:"intake_warning,omitempty"`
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

func (h *handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, code, message := classify(err)

	level := slog.LevelInfo
	if status >= http.StatusInternalServerError {
		level = slog.LevelError
	}

	a, _ := identity.ActorFrom(r.Context())
	h.Log.LogAttrs(r.Context(), level, "api request refused",
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.String("gateway", h.gw.Name),
		slog.String("actor", a.Name),
		slog.String("subject", a.Subject),
		slog.Int("status", status),
		slog.String("error", err.Error()),
	)
	writeError(w, status, code, message)
}

func classify(err error) (int, string, string) {
	if v, ok := errors.AsType[*keys.ValidationError](err); ok {
		return http.StatusBadRequest, "invalid", strings.Join(v.Problems, "; ")
	}

	if c, ok := errors.AsType[*keys.ConflictError](err); ok {
		if c.NameTaken {
			return http.StatusConflict, "name_taken", c.Reason
		}

		return http.StatusConflict, "conflict", c.Reason
	}

	if _, ok := errors.AsType[*requestError](err); ok {
		return http.StatusBadRequest, "invalid", err.Error()
	}

	switch {
	case errors.Is(err, keys.ErrPreconditionRequired):
		return http.StatusPreconditionRequired, "precondition_required", "send the key's resource_version as If-Match"
	case errors.Is(err, keys.ErrNotFound):
		return http.StatusNotFound, "not_found", "no such key"
	case errors.Is(err, keys.ErrForeign):
		return http.StatusConflict, "foreign", "the key was not issued by the portal and is read-only"
	case errors.Is(err, keys.ErrConflict):
		return http.StatusConflict, "conflict", "the key was changed by someone else; reload it"
	default:
		return http.StatusInternalServerError, "internal", "internal error"
	}
}

type requestError struct {
	msg string
}

func (e *requestError) Error() string {
	return e.msg
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(v); err != nil {
		return &requestError{msg: "the body is not the expected JSON object"}
	}

	if dec.More() {
		return &requestError{msg: "the body holds more than one JSON value"}
	}

	return nil
}
