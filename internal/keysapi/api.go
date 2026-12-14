// Package keysapi serves the JSON API of virtual keys, their audit log, the offered models and
// the gateway status under /api/v1. Every route requires an admin; writes also require the
// header X-Portal-Request: 1.
package keysapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/gateway"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

// CSRFHeader must be "1" on every write.
const CSRFHeader = "X-Portal-Request"

const maxBody = 64 << 10

// Deps are what the handlers use. DefaultMonthlyBudget is the budget the new-key dialog
// suggests, DefaultThrottleRequestsPerMinute the rate it suggests for the budget mode throttle;
// BudgetWarnings are the shares of a key's budget at which a key is marked. Now defaults to
// time.Now.
type Deps struct {
	Keys                             *keys.Service
	Gateway                          *gateway.Checker
	Usage                            usage.Source
	Log                              *slog.Logger
	DefaultMonthlyBudget             money.Units
	DefaultThrottleRequestsPerMinute int64
	BudgetWarnings                   budget.Thresholds
	Now                              func() time.Time
}

type handler struct {
	Deps
}

// Register adds the routes of keys, audit, models and gateway to mux.
func Register(mux *http.ServeMux, d Deps) {
	if d.Now == nil {
		d.Now = time.Now
	}

	h := &handler{Deps: d}

	mux.Handle("GET /api/v1/keys", h.read(h.listKeys))
	mux.Handle("POST /api/v1/keys", h.write(h.createKey))
	mux.Handle("GET /api/v1/keys/{name}", h.read(h.getKey))
	mux.Handle("PATCH /api/v1/keys/{name}", h.write(h.editKey))
	mux.Handle("POST /api/v1/keys/{name}/rotate", h.write(h.rotateKey))
	mux.Handle("POST /api/v1/keys/{name}/revoke", h.write(h.revokeKey))
	mux.Handle("GET /api/v1/audit", h.read(h.audit))
	mux.Handle("GET /api/v1/audit.csv", h.read(h.auditCSV))
	mux.Handle("GET /api/v1/models", h.read(h.models))
	mux.Handle("GET /api/v1/gateway", h.read(h.gateway))
}

type actorHandler func(http.ResponseWriter, *http.Request, identity.Actor)

func (h *handler) read(next actorHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a, ok := h.admin(w, r); ok {
			next(w, r, a)
		}
	})
}

func (h *handler) write(next actorHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, ok := h.admin(w, r)
		if !ok {
			return
		}

		if r.Header.Get(CSRFHeader) != "1" {
			writeError(w, http.StatusForbidden, "csrf", "writes need the header "+CSRFHeader+": 1")

			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		next(w, r, a)
	})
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

func (h *handler) models(w http.ResponseWriter, r *http.Request, _ identity.Actor) {
	models, err := h.Gateway.Models(r.Context())
	if err != nil {
		h.fail(w, r, err)

		return
	}

	writeJSON(w, http.StatusOK, models)
}

func (h *handler) gateway(w http.ResponseWriter, r *http.Request, _ identity.Actor) {
	st, err := h.Gateway.Status(r.Context())
	if err != nil {
		h.fail(w, r, err)

		return
	}

	writeJSON(w, http.StatusOK, st)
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
