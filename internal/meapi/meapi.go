// Package meapi serves a signed-in person their own usage and keys: GET /api/v1/me/usage and
// GET /api/v1/me/keys, the actions of a key's owner under /api/v1/me/keys/{name}: rotate,
// revoke the previous key, revoke and choose the alert channel, and the person's requests for
// more budget under /api/v1/me/budget-requests. All are open to every signed-in person, admin or
// not, and take the person from the actor of the request alone, never from a query parameter, a
// header or the body; the actions are taken only on a key the person owns, and a request only for
// the person's own budget or a key the person owns.
package meapi

import (
	"context"
	"encoding/json/v2"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

// MonthsBack is how many months before the current one the usage can be asked for.
const MonthsBack = 12

const monthLayout = "2006-01"

// Journal reads a person's month and the month's totals of some keys; *journal.Store is one.
type Journal interface {
	CallerMonth(ctx context.Context, kind usage.CallerKind, caller string, month time.Time) (usage.Month, error)
	TotalsOf(ctx context.Context, gateway string, kind usage.CallerKind, callers []string, month time.Time) (map[string]usage.Total, error)
}

// Keys lists the keys of one gateway with their owners and takes the actions of their owners;
// *keys.Service is one.
type Keys interface {
	List(ctx context.Context) ([]keys.Key, error)
	WithOwners(ctx context.Context, list []keys.Key) error
	Bounds() keys.Bounds
	Rotate(ctx context.Context, actor identity.Actor, name string, in keys.RotateInput) (keys.Key, keys.Value, error)
	RevokePrevious(ctx context.Context, actor identity.Actor, name, resourceVersion string, in keys.RevokePreviousInput) (keys.Key, error)
	Revoke(ctx context.Context, actor identity.Actor, name string, in keys.RevokeInput) error
	Edit(ctx context.Context, actor identity.Actor, name, resourceVersion string, in keys.EditInput) (keys.Key, error)
}

// Gateway is one gateway whose keys a person may own, with the OpenAI base URL shown beside a new
// key value, empty when none is configured.
type Gateway struct {
	Name    string
	BaseURL string
	Keys    Keys
}

// API holds the handlers of the routes under /api/v1/me/.
type API struct {
	journal  Journal
	gateways []Gateway
	budgets  []*budgets.Usage
	requests Requests
	log      *slog.Logger
	now      func() time.Time
}

// New returns the routes on j, the keys of gateways, the default gateway first, and the budgets of
// the gateways that control them, logging to log.
func New(j Journal, gateways []Gateway, b []*budgets.Usage, log *slog.Logger) *API {
	return &API{journal: j, gateways: gateways, budgets: b, log: log, now: time.Now}
}

// Register adds GET /api/v1/me/usage, GET /api/v1/me/keys, the owner's actions on a key and
// GET and POST /api/v1/me/budget-requests to mux. All answer 401 without an actor in the request
// context, which the session or bearer middleware puts there.
func (a *API) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/me/usage", signedIn(a.usage))
	mux.Handle("GET /api/v1/me/keys", signedIn(a.keys))
	mux.Handle("GET /api/v1/me/budget-requests", signedIn(a.myRequests))
	mux.Handle("POST /api/v1/me/budget-requests", a.write(a.request))
	mux.Handle("POST /api/v1/me/keys/{name}/rotate", a.write(a.rotate))
	mux.Handle("POST /api/v1/me/keys/{name}/revoke-previous", a.write(a.revokePrevious))
	mux.Handle("POST /api/v1/me/keys/{name}/revoke", a.write(a.revoke))
	mux.Handle("PATCH /api/v1/me/keys/{name}", a.write(a.setAlerts))
}

func signedIn(next func(http.ResponseWriter, *http.Request, identity.Actor)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, ok := identity.ActorFrom(r.Context())
		if !ok || actor.Name == "" || actor.Subject == "" {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Sign in first.")

			return
		}

		next(w, r, actor)
	})
}

func (a *API) currentMonth() time.Time {
	now := a.now().UTC()

	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func (a *API) months() []time.Time {
	current := a.currentMonth()
	out := make([]time.Time, 0, MonthsBack+1)

	for i := range MonthsBack + 1 {
		out = append(out, current.AddDate(0, -i, 0))
	}

	return out
}

type modelJSON struct {
	Model         string      `json:"model"`
	Calls         int64       `json:"calls"`
	Tokens        int64       `json:"tokens"`
	Cost          money.Units `json:"cost"`
	UnpricedCalls int64       `json:"unpriced_calls"`
}

type dayJSON struct {
	Day           string      `json:"day"`
	Calls         int64       `json:"calls"`
	Tokens        int64       `json:"tokens"`
	Cost          money.Units `json:"cost"`
	UnpricedCalls int64       `json:"unpriced_calls"`
	ByModel       []modelJSON `json:"by_model"`
}

type usageJSON struct {
	Month         string      `json:"month"`
	Months        []string    `json:"months"`
	Spend         money.Units `json:"spend"`
	Calls         int64       `json:"calls"`
	UnpricedCalls int64       `json:"unpriced_calls"`
	TokensIn      int64       `json:"tokens_in"`
	TokensOut     int64       `json:"tokens_out"`
	CacheRead     int64       `json:"cache_read"`
	CacheWrite    int64       `json:"cache_write"`
	ByModel       []modelJSON `json:"by_model"`
	ByDay         []dayJSON   `json:"by_day"`
	// Budgets are the person's budgets of the current month as the rate limit service counts them,
	// empty for a past month.
	Budgets []budgets.JSON `json:"budgets"`
	// BudgetsUnavailable reports that the rate limit service did not answer for the budgets.
	BudgetsUnavailable bool `json:"budgets_unavailable"`
	// PersonIDMissing reports that the sign-in carried no person id, so that no calls or budgets of
	// the person can be found; the month is then empty.
	PersonIDMissing bool `json:"person_id_missing"`
}

func modelsJSON(in []usage.ModelSpend) []modelJSON {
	out := make([]modelJSON, 0, len(in))
	for _, m := range in {
		out = append(out, modelJSON{Model: m.Model, Calls: m.Calls, Tokens: m.Tokens, Cost: m.Spend, UnpricedCalls: m.Unpriced})
	}

	return out
}

func (a *API) usage(w http.ResponseWriter, r *http.Request, actor identity.Actor) {
	months := a.months()
	month := months[0]

	if v := r.URL.Query().Get("month"); v != "" {
		m, err := time.Parse(monthLayout, v)
		if err != nil || m.After(months[0]) || m.Before(months[len(months)-1]) {
			writeError(w, http.StatusBadRequest, "invalid_request",
				"month must be YYYY-MM, the current month or one of the 12 before it")

			return
		}

		month = m
	}

	var m usage.Month

	if actor.Person != "" {
		var err error

		m, err = a.journal.CallerMonth(r.Context(), usage.Person, actor.Person, month)
		if err != nil {
			a.log.ErrorContext(r.Context(), "own usage unavailable", "subject", actor.Subject, "error", err)
			writeError(w, http.StatusServiceUnavailable, "unavailable", "Your usage cannot be read right now.")

			return
		}
	}

	out := usageJSON{
		Month: month.Format(monthLayout), Months: make([]string, 0, len(months)), Spend: m.Spend, Calls: m.Calls,
		UnpricedCalls: m.Unpriced, TokensIn: m.Tokens.Input, TokensOut: m.Tokens.Output, CacheRead: m.Tokens.CacheRead,
		CacheWrite: m.Tokens.CacheWrite, ByModel: modelsJSON(m.ByModel), ByDay: make([]dayJSON, 0, len(m.Days)),
		Budgets: []budgets.JSON{}, PersonIDMissing: actor.Person == "",
	}

	for _, mo := range months {
		out.Months = append(out.Months, mo.Format(monthLayout))
	}

	if out.PersonIDMissing {
		writeJSON(w, http.StatusOK, out)

		return
	}

	ask, cancel := context.WithTimeout(r.Context(), budgets.AskWithin)
	defer cancel()

	if found, err := budgets.OfPerson(ask, a.budgets, month, actor.Person); err != nil {
		a.log.WarnContext(r.Context(), "own budgets unavailable", "subject", actor.Subject, "error", err)

		out.BudgetsUnavailable = true
	} else {
		out.Budgets = found
	}

	for _, d := range m.Days {
		out.ByDay = append(out.ByDay, dayJSON{
			Day: d.Day.Format(time.DateOnly), Calls: d.Calls, Tokens: d.Tokens, Cost: d.Spend, UnpricedCalls: d.Unpriced,
			ByModel: modelsJSON(d.ByModel),
		})
	}

	writeJSON(w, http.StatusOK, out)
}

type keyJSON struct {
	Gateway       string           `json:"gateway"`
	Name          string           `json:"name"`
	Status        keys.Status      `json:"status"`
	Owner         identity.Contact `json:"owner"`
	Purpose       string           `json:"purpose"`
	CostCenter    string           `json:"cost_center"`
	Models        []string         `json:"models"`
	MonthlyBudget *money.Units     `json:"monthly_budget"`
	BudgetMode    budget.Mode      `json:"budget_mode"`
	SpendMonth    *money.Units     `json:"spend_month"`
	CreditedMonth *money.Units     `json:"credited_month,omitempty"`
	CallsMonth    *int64           `json:"calls_month"`
	UsedPercent   *int             `json:"used_percent"`
	LastCall      *time.Time       `json:"last_call"`
	Expires       *time.Time       `json:"expires"`
	RotationDue   bool             `json:"rotation_due"`
	RotationDueAt *time.Time       `json:"rotation_due_at,omitempty"`
	Managed       bool             `json:"managed"`
	Alerts        *keys.Alerts     `json:"alerts"`
	Previous      *time.Time       `json:"previous_expires"`
	Version       string           `json:"resource_version"`
}

type gatewayJSON struct {
	Name             string   `json:"name"`
	BaseURL          string   `json:"base_url,omitempty"`
	RotationOverlaps []int    `json:"rotation_overlaps"`
	AlertChannels    []string `json:"alert_channels"`
	Budgets          bool     `json:"budgets"`
}

type keysJSON struct {
	Keys     []keyJSON     `json:"keys"`
	Gateways []gatewayJSON `json:"gateways"`
}

func gatewayOf(g Gateway) gatewayJSON {
	b := g.Keys.Bounds()
	out := gatewayJSON{Name: g.Name, BaseURL: g.BaseURL, RotationOverlaps: []int{}, AlertChannels: append([]string{}, b.AlertChannels...)}

	for _, o := range b.RotationOverlaps {
		out.RotationOverlaps = append(out.RotationOverlaps, int(o/day))
	}

	return out
}

func (a *API) keys(w http.ResponseWriter, r *http.Request, actor identity.Actor) {
	now := a.now()
	month := a.currentMonth()
	out := keysJSON{Keys: []keyJSON{}, Gateways: make([]gatewayJSON, 0, len(a.gateways))}

	for _, g := range a.gateways {
		gj := gatewayOf(g)
		gj.Budgets = a.usageOf(g.Name) != nil
		out.Gateways = append(out.Gateways, gj)

		owned, err := ownedKeys(r.Context(), g.Keys, actor)
		if err != nil {
			a.log.ErrorContext(r.Context(), "own keys unavailable", "gateway", g.Name, "subject", actor.Subject, "error", err)
			writeError(w, http.StatusServiceUnavailable, "unavailable", "Your keys cannot be read right now.")

			return
		}

		names := make([]string, 0, len(owned))
		for _, k := range owned {
			names = append(names, k.Name)
		}

		totals, uerr := a.journal.TotalsOf(r.Context(), g.Name, usage.VirtualKey, names, month)
		if uerr != nil {
			a.log.WarnContext(r.Context(), "usage unavailable", "gateway", g.Name, "error", uerr)
		}

		credits := a.credits(r.Context(), g.Name, month)

		for _, k := range owned {
			t, ok := totals[k.Name]
			out.Keys = append(out.Keys, keyOf(g.Name, k, t, credits[k.Name], uerr == nil && (ok || k.Managed), now))
		}
	}

	writeJSON(w, http.StatusOK, out)
}

func ownedKeys(ctx context.Context, k Keys, actor identity.Actor) ([]keys.Key, error) {
	list, err := k.List(ctx)
	if err == nil {
		err = k.WithOwners(ctx, list)
	}

	if err != nil {
		return nil, err
	}

	owned := make([]keys.Key, 0, len(list))

	for _, key := range list {
		if key.Owner.Includes(actor) {
			owned = append(owned, key)
		}
	}

	return owned, nil
}

func (a *API) credits(ctx context.Context, gateway string, month time.Time) map[string]money.Units {
	u := a.usageOf(gateway)
	if u == nil || a.requests == nil {
		return map[string]money.Units{}
	}

	credits, err := budgets.KeyCreditsOf(ctx, a.requests, gateway, month, u.Settings().UnitsPerCurrencyUnit)
	if err != nil {
		a.log.WarnContext(ctx, "key credits unavailable", "gateway", gateway, "error", err)
	}

	return credits
}

func keyOf(gateway string, k keys.Key, t usage.Total, credited money.Units, known bool, now time.Time) keyJSON {
	spent := budgets.Effective(t.Spend, credited)
	out := keyJSON{
		Gateway: gateway, Name: k.Name, Status: keys.StatusOf(k, spent, known, now), Owner: k.Owner,
		Purpose: k.Purpose, CostCenter: k.CostCenter, Models: append([]string{}, k.Models...), BudgetMode: k.BudgetMode,
		RotationDue: k.RotationDueAt(now), Managed: k.Managed, Previous: previousExpires(k, now),
	}

	if k.Managed {
		out.Version = k.ResourceVersion
	}

	if !k.Alerts.IsZero() {
		alerts := keys.Alerts{Channel: k.Alerts.Channel, BudgetThresholds: slices.Clone(k.Alerts.BudgetThresholds)}
		out.Alerts = &alerts
	}

	if k.MonthlyBudget > 0 {
		b := k.MonthlyBudget
		out.MonthlyBudget = &b
	}

	if !k.Expires.IsZero() {
		e := k.Expires.UTC()
		out.Expires = &e
	}

	if due := k.RotationDue(); !due.IsZero() {
		due = due.UTC()
		out.RotationDueAt = &due
	}

	if known {
		spend, calls, pct := t.Spend, t.Calls, money.Percent(spent, k.MonthlyBudget)

		if credited > 0 {
			out.CreditedMonth = &credited
		}

		out.SpendMonth, out.CallsMonth, out.UsedPercent = &spend, &calls, &pct

		if !t.LastCall.IsZero() {
			last := t.LastCall.UTC()
			out.LastCall = &last
		}
	}

	return out
}

func previousExpires(k keys.Key, now time.Time) *time.Time {
	newest := k.Newest().Number

	var latest time.Time

	for _, g := range k.Generations {
		if g.Number != newest && g.Expires.After(now) && g.Expires.After(latest) {
			latest = g.Expires
		}
	}

	if latest.IsZero() || !k.Managed {
		return nil
	}

	latest = latest.UTC()

	return &latest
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
