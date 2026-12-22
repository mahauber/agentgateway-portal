// Package budgetsapi serves the admin-only budget amounts of each gateway under /api/v1/budgets:
// the budget dimensions its policies name with where their alerts go, the amounts from Git and
// from the portal with whether the rate limit service applies them, and the change of an amount
// with its audit row; and the requests for more budget under /api/v1/budget-requests with their
// decline, and the raises at the counter under /api/v1/raises.
package budgetsapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

// CSRFHeader must be "1" on every write.
const CSRFHeader = "X-Portal-Request"

// ConfirmWithin is how long an amount may wait for the rate limit service before it counts as not
// confirmed.
const ConfirmWithin = 2 * time.Minute

// WriteTimeout bounds the write of an amount with its audit row and, when the row fails, the undo;
// they run to the end when the client goes away.
const WriteTimeout = 30 * time.Second

const (
	maxBody   = 16 << 10
	maxReason = 500
)

// Audit records changes of amounts; *budgets.AuditLog is one.
type Audit interface {
	Record(ctx context.Context, r budgets.AuditRow) (budgets.AuditRow, error)
}

// Gateway is one gateway whose budgets the portal controls, with its keys for the raises of keys.
type Gateway struct {
	Name  string
	Store *budgets.Store
	Usage *budgets.Usage
	Keys  KeyReader
}

// API holds the handlers.
type API struct {
	gateways        []Gateway
	all             []string
	audit           Audit
	requests        Requests
	log             *slog.Logger
	now             func() time.Time
	adminChannel    string
	alertThresholds budget.Thresholds
}

// New returns the routes of the budgets of gateways; all names every gateway of the portal, the
// default first, so that a gateway without budgets answers as such.
func New(gateways []Gateway, all []string, audit Audit, log *slog.Logger) *API {
	return &API{gateways: gateways, all: all, audit: audit, log: log, now: time.Now}
}

// WithRequests makes the routes of requests and raises keep them in r, and returns the API.
func (a *API) WithRequests(r Requests) *API {
	a.requests = r

	return a
}

// WithAlerts makes the page show where the alerts of each budget go: the admin channel and the
// thresholds of the alerts when the budget's settings name none. It returns a.
func (a *API) WithAlerts(adminChannel string, thresholds budget.Thresholds) *API {
	a.adminChannel, a.alertThresholds = adminChannel, thresholds

	return a
}

// Register adds GET /api/v1/budgets, PUT /api/v1/budgets/amounts, GET /api/v1/budget-requests,
// POST /api/v1/budget-requests/{id}/decline and POST /api/v1/raises to mux. All take the gateway from
// the query parameter gateway, the default without one. The routes that write answer 401 without an
// actor and 403 for one who is not an admin; those that read do not check who calls, which
// server.Handler does before them.
func (a *API) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/budgets", a.read(a.get))
	mux.Handle("PUT /api/v1/budgets/amounts", a.write(a.put))
	mux.Handle("GET /api/v1/budget-requests", a.read(a.listRequests))
	mux.Handle("POST /api/v1/budget-requests/{id}/decline", a.write(a.decline))
	mux.Handle("POST /api/v1/raises", a.write(a.raise))
}

func (a *API) write(next func(http.ResponseWriter, *http.Request, identity.Actor, *Gateway)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, ok := identity.ActorFrom(r.Context())

		switch {
		case !ok || actor.Name == "":
			writeError(w, http.StatusUnauthorized, "unauthenticated", "sign in first")

			return
		case !actor.Admin:
			writeError(w, http.StatusForbidden, "forbidden", "admins only")

			return
		case r.Header.Get(CSRFHeader) != "1":
			writeError(w, http.StatusForbidden, "csrf", "writes need the header "+CSRFHeader+": 1")

			return
		}

		a.read(func(w http.ResponseWriter, r *http.Request, g *Gateway) {
			next(w, r, actor, g)
		}).ServeHTTP(w, r)
	})
}

func (a *API) read(next func(http.ResponseWriter, *http.Request, *Gateway)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("gateway")
		if name == "" && len(a.all) > 0 {
			name = a.all[0]
		}

		if !slices.Contains(a.all, name) {
			writeError(w, http.StatusNotFound, "unknown_gateway", "no such gateway")

			return
		}

		i := slices.IndexFunc(a.gateways, func(g Gateway) bool { return g.Name == name })
		if i < 0 {
			writeError(w, http.StatusNotFound, "budgets_off", "the portal does not control the budgets of this gateway")

			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		next(w, r, &a.gateways[i])
	})
}

type entryJSON struct {
	Name  string        `json:"name"`
	Label string        `json:"label"`
	Field budgets.Field `json:"field"`
}

type dimensionJSON struct {
	ID           string      `json:"id"`
	Entries      []entryJSON `json:"entries"`
	Policies     []string    `json:"policies"`
	MaxValues    int         `json:"max_values"`
	PerPerson    bool        `json:"per_person"`
	Organisation bool        `json:"organisation"`
	Alerts       *alertsJSON `json:"alerts"`
}

type alertsJSON struct {
	Channel    *string `json:"channel"`
	Thresholds []int   `json:"thresholds"`
}

type amountJSON struct {
	Dimension   string         `json:"dimension"`
	Values      []string       `json:"values"`
	Amount      money.Units    `json:"amount"`
	Source      budgets.Source `json:"source"`
	GitAmount   *money.Units   `json:"git_amount"`
	State       string         `json:"state"`
	Message     string         `json:"message,omitempty"`
	Detail      string         `json:"detail,omitempty"`
	ConfirmedAt *time.Time     `json:"confirmed_at"`
	Used        *money.Units   `json:"used"`
}

type pageJSON struct {
	Gateway              string          `json:"gateway"`
	PortalManaged        bool            `json:"portal_managed"`
	UnitsPerCurrencyUnit int64           `json:"units_per_currency_unit"`
	MaxAmount            money.Units     `json:"max_amount"`
	Domain               string          `json:"domain"`
	Writable             bool            `json:"writable"`
	Warnings             []string        `json:"warnings"`
	Error                string          `json:"error,omitempty"`
	RenderedAt           *time.Time      `json:"rendered_at"`
	Dimensions           []dimensionJSON `json:"dimensions"`
	Amounts              []amountJSON    `json:"amounts"`
	// UsedUnavailable reports that the rate limit service did not answer for the use of the pots.
	UsedUnavailable bool `json:"used_unavailable"`
}

// The states of an amount.
const (
	StateSaved        = "saved"
	StateActive       = "active"
	StateNotConfirmed = "not_confirmed"
	StateNotApplied   = "not_applied"
)

func (a *API) get(w http.ResponseWriter, r *http.Request, g *Gateway) {
	ctx := r.Context()
	settings := g.Usage.Settings()

	d, err := g.Usage.Discovery(ctx)
	if err != nil {
		a.unavailable(w, r, err)

		return
	}

	st, err := g.Store.Load(ctx)
	if err != nil {
		a.unavailable(w, r, err)

		return
	}

	_, status, err := budgets.ReadRendered(ctx, g.Store.Reader(), settings.RateLimit)
	if err != nil {
		a.unavailable(w, r, err)

		return
	}

	out := pageJSON{
		Gateway: g.Name, PortalManaged: settings.PortalManaged, UnitsPerCurrencyUnit: settings.UnitsPerCurrencyUnit,
		MaxAmount: fromUnits(ratelimit.MaxUnits, settings.UnitsPerCurrencyUnit), Domain: d.Domain, Writable: d.Writable,
		Warnings: d.Warnings, Error: status.Error, Dimensions: []dimensionJSON{}, Amounts: []amountJSON{},
	}

	if !status.RenderedAt.IsZero() {
		out.RenderedAt = new(status.RenderedAt.UTC())
	}

	for _, dim := range d.Dimensions {
		out.Dimensions = append(out.Dimensions, a.dimensionOf(dim, settings))
	}

	if w := settings.AlertWarnings(d.Dimensions); len(w) > 0 {
		out.Warnings = slices.Concat(d.Warnings, w)
	}

	out.Amounts = a.amounts(d, st, status, settings)
	out.UsedUnavailable = !a.addUsed(ctx, g, d, out.Amounts)

	writeJSON(w, http.StatusOK, out)
}

func (a *API) dimensionOf(dim budgets.Dimension, settings budgets.Settings) dimensionJSON {
	out := dimensionJSON{
		ID: dim.ID(), Policies: dim.Policies, MaxValues: dim.MaxValues(), PerPerson: dim.Person() >= 0,
		Organisation: dim.Organisation(), Entries: []entryJSON{},
	}

	if dim.Shared() {
		channel, thresholds := settings.AlertingOf(dim.ID(), a.adminChannel, a.alertThresholds)
		out.Alerts = &alertsJSON{Thresholds: append([]int{}, thresholds...)}

		if channel != "" {
			out.Alerts.Channel = &channel
		}
	}

	for _, e := range dim.Entries {
		out.Entries = append(out.Entries, entryJSON{Name: e.Name, Label: e.Label, Field: e.Field})
	}

	return out
}

func (a *API) amounts(d budgets.Discovery, st budgets.State, status budgets.Status, settings budgets.Settings) []amountJSON {
	portal := st.Portal
	if !settings.PortalManaged {
		portal = nil
	}

	_, outcomes := budgets.Render(d.Domain, d.Dimensions, st.Defaults, portal)
	git := map[string]money.Units{}

	for _, o := range outcomes {
		if o.Source == budgets.SourceDefault {
			git[o.Amount.Key()] = fromUnits(o.Amount.Units, settings.UnitsPerCurrencyUnit)
		}
	}

	out := make([]amountJSON, 0, len(outcomes))

	for _, o := range outcomes {
		if o.Reason == budgets.ReasonOverridden {
			continue
		}

		row := amountJSON{
			Dimension: budgets.DimensionID(o.Amount.Descriptor), Values: o.Amount.Values,
			Amount: fromUnits(o.Amount.Units, settings.UnitsPerCurrencyUnit), Source: o.Source, Message: o.Message,
		}

		if v, ok := git[o.Amount.Key()]; ok && o.Source == budgets.SourcePortal {
			row.GitAmount = &v
		}

		row.State, row.ConfirmedAt = a.state(o, status)
		if row.State == StateNotConfirmed || row.State == StateSaved {
			e := status.Entries[o.Amount.Key()]
			row.Message, row.Detail = e.Message, e.Detail
		}

		out = append(out, row)
	}

	return out
}

func (a *API) state(o budgets.Outcome, status budgets.Status) (string, *time.Time) {
	if !o.Rendered() {
		return StateNotApplied, nil
	}

	e, ok := status.Entries[o.Amount.Key()]

	switch {
	case !ok || e.Units != o.Amount.Units:
		return StateSaved, nil
	case !e.ConfirmedAt.IsZero() && (e.UnconfirmedSince.IsZero() || a.now().Sub(e.UnconfirmedSince) <= ConfirmWithin):
		return StateActive, new(e.ConfirmedAt.UTC())
	case !e.ConfirmedAt.IsZero():
		return StateNotConfirmed, nil
	case a.now().Sub(e.Since) > ConfirmWithin:
		return StateNotConfirmed, nil
	default:
		return StateSaved, nil
	}
}

func (a *API) addUsed(ctx context.Context, g *Gateway, d budgets.Discovery, rows []amountJSON) bool {
	month := a.currentMonth()

	ctx, cancel := context.WithTimeout(ctx, budgets.AskWithin)
	defer cancel()

	q := budgets.Query{Values: map[budgets.Field][]string{}, Organisation: true}

	for _, dim := range d.Dimensions {
		if len(dim.Entries) != 1 || (dim.Entries[0].Field != budgets.CostCenter && dim.Entries[0].Field != budgets.Model) {
			continue
		}

		f := dim.Entries[0].Field
		q.Values[f] = append(q.Values[f], valuesOf(rows, dim.ID())...)
	}

	found, err := g.Usage.Ask(ctx, month, q)
	if err != nil {
		a.log.WarnContext(ctx, "budgets: use unavailable", "gateway", g.Name, "error", err)

		return false
	}

	for _, byValue := range found.Values {
		setUsed(rows, byValue)
	}

	for i := range rows {
		if org := found.Organisation; org != nil && rows[i].Dimension == org.Dimension && len(rows[i].Values) == 0 {
			rows[i].Used = new(org.Used)
		}
	}

	return true
}

func setUsed(rows []amountJSON, found map[string][]budgets.Budget) {
	for i := range rows {
		if len(rows[i].Values) != 1 {
			continue
		}

		for _, b := range found[rows[i].Values[0]] {
			if b.Dimension == rows[i].Dimension {
				rows[i].Used = new(b.Used)
			}
		}
	}
}

func valuesOf(rows []amountJSON, dimension string) []string {
	var out []string

	for _, row := range rows {
		if row.Dimension == dimension && len(row.Values) == 1 {
			out = append(out, row.Values[0])
		}
	}

	return out
}

func (a *API) currentMonth() time.Time {
	now := a.now().UTC()

	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
}

type putJSON struct {
	Dimension string       `json:"dimension"`
	Values    []string     `json:"values"`
	Amount    *money.Units `json:"amount"`
	Seen      *money.Units `json:"seen"`
	Reason    string       `json:"reason"`
}

func (a *API) put(w http.ResponseWriter, r *http.Request, actor identity.Actor, g *Gateway) {
	ctx := r.Context()
	settings := g.Usage.Settings()

	var in putJSON

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(&in); err != nil || dec.More() {
		writeError(w, http.StatusBadRequest, "invalid", "the body is not the expected JSON object")

		return
	}

	d, err := g.Usage.Discovery(ctx)
	if err != nil {
		a.unavailable(w, r, err)

		return
	}

	change, problem := a.change(in, d, settings)
	if problem != "" {
		writeError(w, http.StatusBadRequest, "invalid", problem)

		return
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), WriteTimeout)
	defer cancel()

	prev, err := g.Store.Set(ctx, change)
	if err != nil {
		a.refused(w, r, err)

		return
	}

	row := budgets.AuditRow{
		Gateway: g.Name, Kind: budgets.KindAmount, Actor: actor, Descriptor: change.Descriptor, Values: change.Values,
		Month: a.now().UTC().Format("2006-01"), Units: change.Units, PreviousUnits: prev, Reason: in.Reason,
	}

	if _, err := a.audit.Record(ctx, row); err != nil {
		undo := budgets.Change{Descriptor: change.Descriptor, Values: change.Values, Units: prev, Seen: change.Units}
		if _, uerr := g.Store.Set(ctx, undo); uerr != nil {
			a.log.ErrorContext(ctx, "budgets: amount saved without its audit row", "gateway", g.Name, "dimension", in.Dimension, "error", err, "undo", uerr)
			writeError(w, http.StatusInternalServerError, "internal", "the amount was saved, but its audit row was not written; it will show as changed outside the portal")

			return
		}

		a.log.ErrorContext(ctx, "budgets: amount set back, its audit row was not written", "gateway", g.Name, "dimension", in.Dimension, "error", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "The amount was not saved: the audit log cannot be written right now.")

		return
	}

	a.log.InfoContext(ctx, "budget amount set", "gateway", g.Name, "dimension", in.Dimension, "actor", actor.Name)
	writeJSON(w, http.StatusOK, map[string]any{"dimension": in.Dimension, "values": change.Values, "amount": in.Amount, "state": StateSaved})
}

func (a *API) change(in putJSON, d budgets.Discovery, settings budgets.Settings) (budgets.Change, string) {
	switch {
	case strings.TrimSpace(in.Reason) == "":
		return budgets.Change{}, "reason is required"
	case utf8.RuneCountInString(in.Reason) > maxReason || strings.ContainsFunc(in.Reason, unicode.IsControl):
		return budgets.Change{}, "reason must have at most 500 characters and no control characters"
	}

	dim, ok := d.Dimension(strings.Split(in.Dimension, "/"))
	if !ok {
		return budgets.Change{}, "no budget descriptor of the gateway's policies is " + in.Dimension
	}

	values := in.Values
	if values == nil {
		values = []string{}
	}

	if err := budgets.CheckValues(dim, values); err != nil {
		return budgets.Change{}, err.Error()
	}

	c := budgets.Change{Descriptor: dim.Names(), Values: values}

	var problem string

	c.Units, problem = units(in.Amount, settings.UnitsPerCurrencyUnit)
	if problem != "" {
		return budgets.Change{}, problem
	}

	c.Seen, problem = units(in.Seen, settings.UnitsPerCurrencyUnit)
	if problem != "" {
		return budgets.Change{}, "seen: " + problem
	}

	return c, ""
}

func units(amount *money.Units, perUnit int64) (*int64, string) {
	if amount == nil {
		return nil, ""
	}

	r := new(big.Rat).Mul(big.NewRat(int64(*amount), int64(money.PerUnit)), big.NewRat(perUnit, 1))
	largest := fromUnits(ratelimit.MaxUnits, perUnit)

	switch {
	case !r.IsInt():
		return nil, "the amount must be a whole number of budget units of " + fromUnits(1, perUnit).String() + " each"
	case *amount > largest:
		return nil, "the amount may be at most " + largest.String() + ", the largest counter the rate limit service takes at " + fromUnits(1, perUnit).String() + " a unit"
	}

	return new(r.Num().Int64()), ""
}

func fromUnits(units, perUnit int64) money.Units {
	m, err := money.FromRat(big.NewRat(units, perUnit))
	if err != nil {
		return 0
	}

	return m
}

func (a *API) refused(w http.ResponseWriter, r *http.Request, err error) {
	var invalid *budgets.InvalidError

	switch {
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, "invalid", invalid.Error())
	case errors.Is(err, budgets.ErrChanged):
		writeError(w, http.StatusConflict, "conflict", "the amount was changed by someone else; reload it")
	case errors.Is(err, budgets.ErrHandEdited):
		writeError(w, http.StatusConflict, "conflict", budgets.ErrHandEdited.Error())
	case errors.Is(err, budgets.ErrReadOnly):
		writeError(w, http.StatusConflict, "read_only", budgets.ErrReadOnly.Error())
	default:
		a.unavailable(w, r, err)
	}
}

func (a *API) unavailable(w http.ResponseWriter, r *http.Request, err error) {
	a.log.ErrorContext(r.Context(), "budgets unavailable", "error", err)
	writeError(w, http.StatusServiceUnavailable, "unavailable", "The budgets cannot be read right now.")
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	var b struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}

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
