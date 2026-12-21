package meapi

import (
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

// CSRFHeader must be "1" on every write, as on the admin routes.
const CSRFHeader = "X-Portal-Request"

const (
	maxBody            = 64 << 10
	day                = 24 * time.Hour
	defaultOverlapDays = 7
	maxOverlapDays     = 3650
)

type ownerHandler func(w http.ResponseWriter, r *http.Request, actor identity.Actor, g Gateway)

func (a *API) write(next ownerHandler) http.Handler {
	return signedIn(func(w http.ResponseWriter, r *http.Request, actor identity.Actor) {
		if r.Header.Get(CSRFHeader) != "1" {
			writeError(w, http.StatusForbidden, "csrf", "writes need the header "+CSRFHeader+": 1")

			return
		}

		g, ok := a.gateway(r.URL.Query().Get("gateway"))
		if !ok {
			writeError(w, http.StatusNotFound, "unknown_gateway", "no such gateway")

			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		next(w, r, actor, g)
	})
}

func (a *API) gateway(name string) (Gateway, bool) {
	for _, g := range a.gateways {
		if name == "" || g.Name == name {
			return g, true
		}
	}

	return Gateway{}, false
}

var errBody = errors.New("the body is not the expected JSON object")

func readBody(r *http.Request, v any) error {
	if err := json.UnmarshalRead(r.Body, v, json.RejectUnknownMembers(true)); err != nil {
		return errBody
	}

	return nil
}

func ifMatch(r *http.Request) string {
	v := strings.TrimSpace(r.Header.Get("If-Match"))
	v = strings.TrimPrefix(v, "W/")

	return strings.Trim(v, `"`)
}

type issuedJSON struct {
	Key    keyJSON `json:"key"`
	Secret string  `json:"secret"`
}

type rotateRequest struct {
	OverlapDays *int   `json:"overlap_days"`
	Reason      string `json:"reason"`
}

func (a *API) rotate(w http.ResponseWriter, r *http.Request, actor identity.Actor, g Gateway) {
	var req rotateRequest
	if err := readBody(r, &req); err != nil {
		a.fail(w, r, actor, g, err)

		return
	}

	overlap := time.Duration(defaultOverlapDays) * day
	if req.OverlapDays != nil {
		overlap = -1
		if d := *req.OverlapDays; d >= 0 && d <= maxOverlapDays {
			overlap = time.Duration(d) * day
		}
	}

	k, value, err := g.Keys.Rotate(r.Context(), actor, r.PathValue("name"), keys.RotateInput{Overlap: overlap, Reason: req.Reason, AsOwner: true})
	if err != nil {
		a.fail(w, r, actor, g, err)

		return
	}

	writeJSON(w, http.StatusOK, issuedJSON{Key: a.ownedKeyOf(r, g, k), Secret: value.Reveal()})
}

type reasonRequest struct {
	Reason string `json:"reason"`
}

func (a *API) revokePrevious(w http.ResponseWriter, r *http.Request, actor identity.Actor, g Gateway) {
	var req reasonRequest
	if err := readBody(r, &req); err != nil {
		a.fail(w, r, actor, g, err)

		return
	}

	k, err := g.Keys.RevokePrevious(r.Context(), actor, r.PathValue("name"), ifMatch(r), keys.RevokePreviousInput{Reason: req.Reason, AsOwner: true})
	if err != nil {
		a.fail(w, r, actor, g, err)

		return
	}

	a.writeKey(w, r, g, k)
}

type revokeRequest struct {
	Reason      string `json:"reason"`
	ConfirmName string `json:"confirm_name"`
}

func (a *API) revoke(w http.ResponseWriter, r *http.Request, actor identity.Actor, g Gateway) {
	var req revokeRequest
	if err := readBody(r, &req); err != nil {
		a.fail(w, r, actor, g, err)

		return
	}

	name := r.PathValue("name")
	if err := g.Keys.Revoke(r.Context(), actor, name, keys.RevokeInput{Reason: req.Reason, ConfirmName: req.ConfirmName, AsOwner: true}); err != nil {
		a.fail(w, r, actor, g, err)

		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"name": name, "revoked": true})
}

type channelRequest struct {
	Channel string `json:"channel"`
}

type alertsRequest struct {
	Alerts *channelRequest `json:"alerts"`
	Reason string          `json:"reason"`
}

func (a *API) setAlerts(w http.ResponseWriter, r *http.Request, actor identity.Actor, g Gateway) {
	var req alertsRequest
	if err := readBody(r, &req); err != nil || req.Alerts == nil {
		a.fail(w, r, actor, g, errBody)

		return
	}

	in := keys.EditInput{Alerts: &keys.Alerts{Channel: req.Alerts.Channel}, Reason: req.Reason, AsOwner: true}

	k, err := g.Keys.Edit(r.Context(), actor, r.PathValue("name"), ifMatch(r), in)
	if err != nil {
		a.fail(w, r, actor, g, err)

		return
	}

	a.writeKey(w, r, g, k)
}

func (a *API) ownedKeyOf(r *http.Request, g Gateway, k keys.Key) keyJSON {
	list := []keys.Key{k}
	if err := g.Keys.WithOwners(r.Context(), list); err != nil {
		a.log.WarnContext(r.Context(), "owner of a key unavailable", "gateway", g.Name, "key", k.Name, "error", err)
	}

	return keyOf(g.Name, list[0], usage.Total{}, 0, false, a.now())
}

func (a *API) writeKey(w http.ResponseWriter, r *http.Request, g Gateway, k keys.Key) {
	w.Header().Set("ETag", `"`+k.ResourceVersion+`"`)
	writeJSON(w, http.StatusOK, map[string]keyJSON{"key": a.ownedKeyOf(r, g, k)})
}

func (a *API) fail(w http.ResponseWriter, r *http.Request, actor identity.Actor, g Gateway, err error) {
	status, code, message := classify(err)

	level := slog.LevelInfo
	if status >= http.StatusInternalServerError {
		level = slog.LevelError
	}

	a.log.LogAttrs(r.Context(), level, "owner action refused",
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.String("gateway", g.Name),
		slog.String("actor", actor.Name),
		slog.String("subject", actor.Subject),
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
		return http.StatusConflict, "conflict", c.Reason
	}

	switch {
	case errors.Is(err, errBody):
		return http.StatusBadRequest, "invalid", err.Error()
	case errors.Is(err, keys.ErrPreconditionRequired):
		return http.StatusPreconditionRequired, "precondition_required", "send the key's resource_version as If-Match"
	case errors.Is(err, keys.ErrNotFound), errors.Is(err, keys.ErrForeign):
		return http.StatusNotFound, "not_found", "no such key"
	case errors.Is(err, keys.ErrConflict):
		return http.StatusConflict, "conflict", "the key was changed by someone else; reload it"
	default:
		return http.StatusInternalServerError, "internal", "internal error"
	}
}
