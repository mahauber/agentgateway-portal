// Package modelsapi serves the page Models under GET /api/v1/models/overview: the
// AgentgatewayModels of a gateway's listener, how its virtual models choose among them, and the
// prices the journal saw their calls charged at. It changes nothing.
package modelsapi

import (
	"context"
	"encoding/json/v2"
	"log/slog"
	"net/http"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/gateway"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const pricesWithin = 10 * time.Second

// Journal reads the prices calls were charged at; *journal.Store is one.
type Journal interface {
	Prices(ctx context.Context, gateway string, since time.Time) ([]usage.ModelPrice, error)
}

// Models lists the models of a gateway's listener; *gateway.Checker is one.
type Models interface {
	ListenerModels(ctx context.Context) ([]gateway.ListenerModel, error)
}

// Gateway is one gateway whose models the API serves, by its name in the query parameter gateway.
type Gateway struct {
	Name   string
	Models Models
}

// API holds the handler of the page Models.
type API struct {
	journal  Journal
	gateways []Gateway
	log      *slog.Logger
	now      func() time.Time
}

// New returns the page's route on j and gateways, the default gateway first, logging to log. j and
// log must be non-nil.
func New(j Journal, gateways []Gateway, log *slog.Logger) *API {
	return &API{journal: j, gateways: gateways, log: log, now: time.Now}
}

// Register adds GET /api/v1/models/overview to mux. It does not check who calls, which
// server.Handler does before it.
func (a *API) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/models/overview", a.overview)
}

// Calls says whether the journal has calls of a concrete model since the start of the window.
type Calls string

// The values of Calls. Unclear means that a virtual model's calls were served under a name that
// does not tell which of its targets served them, this model among them; Unknown that the journal
// could not be read.
const (
	Seen    Calls = "seen"
	None    Calls = "none"
	Unclear Calls = "unclear"
	Unknown Calls = "unknown"
)

type directionJSON struct {
	PerMillion string    `json:"per_million"`
	At         time.Time `json:"at"`
	InInput    bool      `json:"in_input"`
}

type priceJSON struct {
	UpstreamModel string           `json:"upstream_model"`
	LastCall      time.Time        `json:"last_call"`
	LastState     usage.PriceState `json:"last_state"`
	Input         *directionJSON   `json:"input"`
	Output        *directionJSON   `json:"output"`
	CacheRead     *directionJSON   `json:"cache_read"`
	CacheWrite    *directionJSON   `json:"cache_write"`
}

type targetJSON struct {
	Model    string `json:"model"`
	Resource string `json:"resource"`
	Priority *int64 `json:"priority"`
	Weight   *int64 `json:"weight"`
	When     string `json:"when"`
}

type routingJSON struct {
	Kind    gateway.RoutingKind `json:"kind"`
	Targets []targetJSON        `json:"targets"`
}

type modelJSON struct {
	Name             string       `json:"name"`
	Resource         string       `json:"resource"`
	OnListener       bool         `json:"on_listener"`
	Internal         bool         `json:"internal"`
	Pattern          bool         `json:"pattern"`
	Accepted         bool         `json:"accepted"`
	Problems         []string     `json:"problems"`
	Provider         string       `json:"provider"`
	Host             string       `json:"host"`
	UpstreamModel    string       `json:"upstream_model"`
	UpstreamComputed bool         `json:"upstream_computed"`
	Routing          *routingJSON `json:"routing"`
	Calls            *Calls       `json:"calls"`
	Prices           []priceJSON  `json:"prices"`
}

type overviewJSON struct {
	Since           string      `json:"since"`
	PricesAvailable bool        `json:"prices_available"`
	Models          []modelJSON `json:"models"`
}

func (a *API) overview(w http.ResponseWriter, r *http.Request) {
	g, ok := a.gateway(r.URL.Query().Get("gateway"))
	if !ok {
		writeError(w, http.StatusNotFound, "unknown_gateway", "No such gateway.")

		return
	}

	models, err := g.Models.ListenerModels(r.Context())
	if err != nil {
		a.log.ErrorContext(r.Context(), "models unavailable", "gateway", g.Name, "error", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "The gateway's models cannot be read right now.")

		return
	}

	since := a.now().UTC().Add(-usage.PriceWindow)

	ctx, cancel := context.WithTimeout(r.Context(), pricesWithin)
	defer cancel()

	prices, err := a.journal.Prices(ctx, g.Name, since)
	if err != nil {
		a.log.ErrorContext(r.Context(), "prices of models unavailable", "gateway", g.Name, "error", err)
	}

	out := overviewJSON{Since: since.Format(time.DateOnly), PricesAvailable: err == nil, Models: make([]modelJSON, len(models))}
	found := attribute(models, prices)

	for i, m := range models {
		out.Models[i] = modelOf(m, found[i], err == nil)
	}

	writeJSON(w, http.StatusOK, out)
}

func (a *API) gateway(name string) (Gateway, bool) {
	for _, g := range a.gateways {
		if name == "" || g.Name == name {
			return g, true
		}
	}

	return Gateway{}, false
}

func modelOf(m gateway.ListenerModel, f charged, available bool) modelJSON {
	out := modelJSON{
		Name: m.Name, Resource: m.Resource, OnListener: m.OnListener, Internal: m.Internal, Pattern: m.Pattern,
		Accepted: m.Accepted, Problems: m.Problems, Provider: m.Provider, Host: m.Host, UpstreamModel: m.UpstreamModel,
		UpstreamComputed: m.UpstreamComputed, Prices: make([]priceJSON, len(f.prices)),
	}

	for i, p := range f.prices {
		out.Prices[i] = priceJSON{
			UpstreamModel: p.RealModel, LastCall: p.LastCall, LastState: p.LastState, Input: directionOf(p.Input),
			Output: directionOf(p.Output), CacheRead: directionOf(p.CacheRead), CacheWrite: directionOf(p.CacheWrite),
		}
	}

	if m.Routing != nil {
		out.Routing = routingOf(*m.Routing)

		return out
	}

	calls := None

	switch {
	case !available:
		calls = Unknown
	case len(f.prices) > 0:
		calls = Seen
	case f.unclear:
		calls = Unclear
	}

	out.Calls = &calls

	return out
}

func routingOf(r gateway.Routing) *routingJSON {
	out := &routingJSON{Kind: r.Kind, Targets: make([]targetJSON, len(r.Targets))}

	for i, t := range r.Targets {
		out.Targets[i] = targetJSON{Model: t.Model, Resource: t.Resource, When: t.When}

		switch r.Kind {
		case gateway.Failover:
			out.Targets[i].Priority = &t.Priority
		case gateway.Weighted:
			out.Targets[i].Weight = &t.Weight
		case gateway.Conditional, gateway.Callout:
		}
	}

	return out
}

func directionOf(p *usage.Price) *directionJSON {
	if p == nil {
		return nil
	}

	return &directionJSON{PerMillion: p.PerMillion, At: p.At, InInput: p.InInput}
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
	_ = json.MarshalWrite(w, v)
}
