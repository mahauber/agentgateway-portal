// Package usageapi serves the admin usage view: the journal's monthly sums ranked by person,
// machine, cost centre, key, agent or model under GET /api/v1/usage, and the same table as CSV under
// GET /api/v1/usage.csv.
package usageapi

import (
	"context"
	"encoding/base64"
	"encoding/csv"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const (
	defaultLimit = 50
	maxLimit     = 200
	maxMonths    = 13
	maxText      = 255
	maxCursor    = 1024
	monthLayout  = "2006-01"
)

// The values of the query parameter by and the dimension each ranks.
var dimensions = map[string]journal.Dimension{
	"person":      journal.ByPerson,
	"machine":     journal.ByMachine,
	"cost_center": journal.ByCostCenter,
	"key":         journal.ByKey,
	"agent":       journal.ByAgent,
	"model":       journal.ByModel,
}

// Journal ranks the journal's monthly sums; *journal.Store is one.
type Journal interface {
	Rank(ctx context.Context, q journal.RankQuery) (journal.Ranking, error)
}

// Keys lists the keys of one gateway with their owners; *keys.Service is one.
type Keys interface {
	List(ctx context.Context) ([]keys.Key, error)
	WithOwners(ctx context.Context, list []keys.Key) error
}

// Gateway is a gateway whose keys carry budgets and owners.
type Gateway struct {
	Name string
	Keys Keys
}

// API holds the handlers of the usage view.
type API struct {
	journal  Journal
	gateways []Gateway
	budgets  []*budgets.Usage
	log      *slog.Logger
	now      func() time.Time
}

// New returns the usage view on j with the keys of gateways and the budgets of the gateways that
// control them, logging to log. j and log must be non-nil.
func New(j Journal, gateways []Gateway, b []*budgets.Usage, log *slog.Logger) *API {
	return &API{journal: j, gateways: gateways, budgets: b, log: log, now: time.Now}
}

// Register adds GET /api/v1/usage and GET /api/v1/usage.csv to mux. Both answer 401 without an
// actor in the request context and 403 for an actor who is not an admin.
func (a *API) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/usage", adminOnly(http.HandlerFunc(a.page)))
	mux.Handle("GET /api/v1/usage.csv", adminOnly(http.HandlerFunc(a.csv)))
}

func adminOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, ok := identity.ActorFrom(r.Context())

		switch {
		case !ok:
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Sign in first.")
		case !actor.Admin:
			writeError(w, http.StatusForbidden, "forbidden", "Only admins may read the usage of others.")
		default:
			next.ServeHTTP(w, r)
		}
	})
}

type request struct {
	by       string
	query    journal.RankQuery
	previous [2]time.Time
	// owner is the subject whose keys the key ranking keeps, empty for none.
	owner string
}

type totalJSON struct {
	Rows     int64       `json:"rows"`
	Cost     money.Units `json:"cost"`
	Tokens   int64       `json:"tokens"`
	Requests int64       `json:"requests"`
}

type budgetJSON struct {
	Used    money.Units `json:"used"`
	Limit   money.Units `json:"limit"`
	Percent int         `json:"percent"`
}

type rowJSON struct {
	ID           string         `json:"id"`
	Gateway      *string        `json:"gateway"`
	Name         *string        `json:"name"`
	Cost         money.Units    `json:"cost"`
	Tokens       int64          `json:"tokens"`
	Requests     int64          `json:"requests"`
	PreviousCost money.Units    `json:"previous_cost"`
	TopModel     *string        `json:"top_model"`
	LastCall     *time.Time     `json:"last_call"`
	Budget       *budgetJSON    `json:"budget"`
	Budgets      []budgets.JSON `json:"budgets"`
}

type pageJSON struct {
	By           string    `json:"by"`
	From         string    `json:"from"`
	To           string    `json:"to"`
	PreviousFrom string    `json:"previous_from"`
	PreviousTo   string    `json:"previous_to"`
	Total        totalJSON `json:"total"`
	Rows         []rowJSON `json:"rows"`
	NextCursor   *string   `json:"next_cursor"`
	// Organisation holds the organisation-wide budget of each gateway with one in a range of the
	// current month.
	Organisation []budgets.JSON `json:"organisation"`
	// Budgets holds the budgets of the person, machine or cost centre the filter names in a range of
	// the current month, as the rate limit service counts them.
	Budgets []budgets.JSON `json:"budgets"`
	// SharedBudgets holds, for the person or machine the filter names in a range of the current
	// month, the budgets everyone in the cost centre of their newest call counts on.
	SharedBudgets []budgets.JSON `json:"shared_budgets"`
	// BudgetsUnavailable reports that the rate limit service did not answer for the budgets.
	BudgetsUnavailable bool `json:"budgets_unavailable"`
}

func (a *API) page(w http.ResponseWriter, r *http.Request) {
	req, err := a.parse(r.URL.Query(), true)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())

		return
	}

	limit := req.query.Limit
	req.query.Limit++

	ranking, keyBudgets, ok := a.rank(w, r, &req)
	if !ok {
		return
	}

	total, err := totalOf(ranking)
	if err != nil {
		a.unavailable(w, r, err)

		return
	}

	out := pageJSON{
		By: req.by, From: req.query.From.Format(monthLayout), To: req.query.To.Format(monthLayout),
		PreviousFrom: req.previous[0].Format(monthLayout), PreviousTo: req.previous[1].Format(monthLayout),
		Total: total, Rows: []rowJSON{}, Organisation: []budgets.JSON{}, Budgets: []budgets.JSON{},
		SharedBudgets: []budgets.JSON{},
	}

	rows := ranking.Rows
	if len(rows) > limit {
		rows = rows[:limit]
		next := encodeCursor(rows[limit-1].Position(req.query.Order))
		out.NextCursor = &next
	}

	for _, row := range rows {
		j, err := rowOf(row, keyBudgets)
		if err != nil {
			a.unavailable(w, r, err)

			return
		}

		out.Rows = append(out.Rows, j)
	}

	if req.query.From.Equal(req.query.To) {
		a.addBudgets(r.Context(), req, &out)
	}

	writeJSON(w, http.StatusOK, out)
}

func (a *API) csv(w http.ResponseWriter, r *http.Request) {
	req, err := a.parse(r.URL.Query(), false)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())

		return
	}

	ranking, keyBudgets, ok := a.rank(w, r, &req)
	if !ok {
		return
	}

	lines := make([][]string, 0, len(ranking.Rows))

	for _, row := range ranking.Rows {
		j, err := rowOf(row, keyBudgets)
		if err != nil {
			a.unavailable(w, r, err)

			return
		}

		lines = append(lines, csvLine(j))
	}

	name := fmt.Sprintf("usage-%s-%s-%s.csv", req.by, req.query.From.Format(monthLayout), req.query.To.Format(monthLayout))

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	out := csv.NewWriter(w)
	_ = out.Write([]string{
		req.by, "gateway", "name", "cost", "tokens", "requests", "previous_cost", "top_model", "last_call",
		"budget_used", "budget_limit", "budget_percent",
	})
	_ = out.WriteAll(lines)
}

func csvLine(j rowJSON) []string {
	text := func(s *string) string {
		if s == nil {
			return ""
		}

		return defuse(*s)
	}

	line := []string{
		defuse(j.ID), text(j.Gateway), text(j.Name), j.Cost.String(), strconv.FormatInt(j.Tokens, 10),
		strconv.FormatInt(j.Requests, 10), j.PreviousCost.String(), text(j.TopModel), "", "", "", "",
	}

	if j.LastCall != nil {
		line[8] = j.LastCall.Format(time.RFC3339)
	}

	if b := j.Budget; b != nil {
		line[9], line[10], line[11] = b.Used.String(), b.Limit.String(), strconv.Itoa(b.Percent)
	}

	return line
}

func defuse(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}

	return s
}

type budgetKey struct{ gateway, name string }

func (a *API) rank(w http.ResponseWriter, r *http.Request, req *request) (journal.Ranking, map[budgetKey]money.Units, bool) {
	ctx := r.Context()

	var list map[string][]keys.Key

	if req.query.By == journal.ByKey {
		var err error

		list, err = a.keys(ctx, req.query.Gateway, req.owner != "")

		switch {
		case err != nil && req.owner != "":
			a.log.ErrorContext(ctx, "usage: keys unavailable", "error", err)
			writeError(w, http.StatusServiceUnavailable, "unavailable", "The keys cannot be read right now.")

			return journal.Ranking{}, nil, false
		case err != nil:
			a.log.WarnContext(ctx, "usage: key budgets unavailable", "error", err)
		}
	}

	if req.owner != "" {
		refs, err := a.owned(ctx, req, list)
		if err != nil {
			a.unavailable(w, r, err)

			return journal.Ranking{}, nil, false
		}

		req.query.Keys, req.query.OnlyKeys = refs, true
	}

	ranking, err := a.journal.Rank(ctx, req.query)
	if err != nil {
		a.unavailable(w, r, err)

		return journal.Ranking{}, nil, false
	}

	if !req.query.From.Equal(req.query.To) {
		return ranking, nil, true
	}

	return ranking, budgetsOf(list), true
}

func budgetsOf(list map[string][]keys.Key) map[budgetKey]money.Units {
	out := map[budgetKey]money.Units{}

	for gateway, ks := range list {
		for _, k := range ks {
			if k.Ended == "" && k.MonthlyBudget > 0 {
				out[budgetKey{gateway, k.Name}] = k.MonthlyBudget
			}
		}
	}

	return out
}

func (a *API) keys(ctx context.Context, gateway string, owners bool) (map[string][]keys.Key, error) {
	out := map[string][]keys.Key{}

	var errs []error

	for _, g := range a.gateways {
		if gateway != "" && g.Name != gateway {
			continue
		}

		list, err := g.Keys.List(ctx)
		if err == nil && owners {
			err = g.Keys.WithOwners(ctx, list)
		}

		if err != nil {
			errs = append(errs, fmt.Errorf("gateway %s: %w", g.Name, err))

			continue
		}

		out[g.Name] = list
	}

	return out, errors.Join(errs...)
}

func (a *API) owned(ctx context.Context, req *request, list map[string][]keys.Key) ([]journal.KeyRef, error) {
	person, err := a.journal.Rank(ctx, journal.RankQuery{
		By: journal.ByPerson, From: req.query.From, To: req.query.To, CallerKind: usage.Person, Caller: req.owner, Limit: 1,
	})
	if err != nil {
		return nil, err
	}

	owner := identity.Actor{Subject: req.owner}
	if admin, ok := identity.ActorFrom(ctx); ok {
		owner.Issuer = admin.Issuer
	}

	if len(person.Rows) > 0 {
		owner.Email = person.Rows[0].Name
	}

	refs := []journal.KeyRef{}

	for gateway, ks := range list {
		for _, k := range ks {
			if ownedBy(k.Owner, owner) {
				refs = append(refs, journal.KeyRef{Gateway: gateway, Name: k.Name})
			}
		}
	}

	return refs, nil
}

func ownedBy(c identity.Contact, person identity.Actor) bool {
	if c.Kind == identity.ContactPerson {
		return c.Email != "" && strings.EqualFold(c.Email, person.Email)
	}

	return c.Includes(person)
}

func totalOf(r journal.Ranking) (totalJSON, error) {
	cost, err := money.Round(r.Cost)

	return totalJSON{Rows: r.Count, Cost: cost, Tokens: r.Tokens, Requests: r.Requests}, err
}

func rowOf(row journal.RankRow, keyBudgets map[budgetKey]money.Units) (rowJSON, error) {
	cost, err := money.Round(row.Cost)
	if err != nil {
		return rowJSON{}, err
	}

	previous, err := money.Round(row.PreviousCost)
	if err != nil {
		return rowJSON{}, err
	}

	out := rowJSON{ID: row.ID, Cost: cost, Tokens: row.Tokens, Requests: row.Requests, PreviousCost: previous, Budgets: []budgets.JSON{}}

	if row.Gateway != "" {
		gateway := row.Gateway
		out.Gateway = &gateway
	}

	if row.Name != "" {
		name := row.Name
		out.Name = &name
	}

	if row.TopModel != "" {
		top := row.TopModel
		out.TopModel = &top
	}

	if !row.LastCall.IsZero() {
		last := row.LastCall.UTC()
		out.LastCall = &last
	}

	if limit, ok := keyBudgets[budgetKey{row.Gateway, row.ID}]; ok {
		out.Budget = &budgetJSON{Used: cost, Limit: limit, Percent: money.Percent(cost, limit)}
	}

	return out, nil
}

func (a *API) addBudgets(ctx context.Context, req request, out *pageJSON) {
	var services []*budgets.Usage

	for _, u := range a.budgets {
		if req.query.Gateway == "" || u.Settings().Gateway == req.query.Gateway {
			services = append(services, u)
		}
	}

	if len(services) == 0 {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, budgets.AskWithin)
	defer cancel()

	q, rowField := budgetQuery(req, out.Rows)

	found, err := budgets.Of(ctx, services, req.query.From, q)
	if err != nil {
		a.log.WarnContext(ctx, "usage: budgets unavailable", "error", err)

		out.BudgetsUnavailable = true
	}

	for i := range out.Rows {
		id := out.Rows[i].ID

		list, ok := found.People[id]
		if rowField != budgets.Caller {
			list, ok = found.Values[rowField][id]
		}

		if rowField != "" && ok {
			out.Rows[i].Budgets = list
		}
	}

	subject, costCenter := opened(req)

	switch {
	case subject != "":
		out.Budgets = append(out.Budgets, found.People[subject]...)
	case costCenter != "":
		out.Budgets = append(out.Budgets, found.Values[budgets.CostCenter][costCenter]...)
	}

	out.SharedBudgets = append(out.SharedBudgets, found.Pots...)
	out.Organisation = append(out.Organisation, found.Organisation...)
}

func budgetQuery(req request, rows []rowJSON) (budgets.Query, budgets.Field) {
	q := budgets.Query{Values: map[budgets.Field][]string{}, Organisation: true}

	var field budgets.Field

	switch req.query.By {
	case journal.ByPerson, journal.ByMachine:
		field = budgets.Caller
	case journal.ByCostCenter:
		field = budgets.CostCenter
	case journal.ByModel:
		field = budgets.Model
	case journal.ByKey, journal.ByAgent:
	}

	for _, row := range rows {
		if field == budgets.Caller {
			q.People = append(q.People, row.ID)
		} else if field != "" {
			q.Values[field] = append(q.Values[field], row.ID)
		}
	}

	subject, costCenter := opened(req)

	switch {
	case subject != "":
		q.People = append(q.People, subject)
		q.PotsOf = subject
	case costCenter != "":
		q.Values[budgets.CostCenter] = append(q.Values[budgets.CostCenter], costCenter)
	}

	return q, field
}

func opened(req request) (subject, costCenter string) {
	q := req.query

	subject = req.owner
	if q.CallerKind == usage.Person || q.CallerKind == usage.Machine {
		subject = q.Caller
	}

	return subject, q.CostCenter
}

func (a *API) unavailable(w http.ResponseWriter, r *http.Request, err error) {
	a.log.ErrorContext(r.Context(), "usage unavailable", "error", err)
	writeError(w, http.StatusServiceUnavailable, "unavailable", "The journal cannot be read right now.")
}

func (a *API) parse(v url.Values, paged bool) (request, error) {
	var (
		req  request
		q    = &req.query
		errs []error
	)

	fail := func(name, why string) { errs = append(errs, fmt.Errorf("%s %s", name, why)) }

	req.by = v.Get("by")
	if req.by == "" {
		req.by = "person"
	}

	by, ok := dimensions[req.by]
	if !ok {
		fail("by", "must be person, machine, cost_center, key, agent or model")
	}

	q.By = by
	q.From, q.To = a.months(v, fail)
	n := monthsBetween(q.From, q.To)
	req.previous = [2]time.Time{q.From.AddDate(0, -n, 0), q.From.AddDate(0, -1, 0)}

	if q.Gateway = v.Get("gateway"); q.Gateway != "" && !usage.ValidGateway(q.Gateway) {
		fail("gateway", "must be 1 to 32 characters of a-z, 0-9 and -")
	}

	q.CostCenter, q.HasCostCenter = costCenter(v, fail)

	kind, caller := callerOf(v, fail)
	if by == journal.ByKey && kind == usage.Person && caller != "" {
		req.owner = caller
	} else {
		q.CallerKind, q.Caller = kind, caller
	}

	q.Search = text("q", strings.TrimSpace(v.Get("q")), fail)
	q.Order, q.Ascending = order(v, fail)

	if paged {
		q.Limit = limit(v.Get("limit"), fail)

		if s := v.Get("cursor"); s != "" {
			p, err := decodeCursor(s)
			if err != nil {
				fail("cursor", "is not a cursor of this list")
			}

			q.After = &p
		}
	}

	return req, errors.Join(errs...)
}

func costCenter(v url.Values, fail func(string, string)) (string, bool) {
	cc := text("cost_center", v.Get("cost_center"), fail)

	switch v.Get("without_cost_center") {
	case "", "false":
		return cc, cc != ""
	case "true":
		if cc != "" {
			fail("without_cost_center", "cannot go with cost_center")
		}

		return "", true
	}

	fail("without_cost_center", "must be true or false")

	return cc, cc != ""
}

func callerOf(v url.Values, fail func(string, string)) (usage.CallerKind, string) {
	kind := usage.CallerKind(v.Get("caller_kind"))
	switch kind {
	case "", usage.Person, usage.Machine, usage.VirtualKey, usage.Agent:
	default:
		fail("caller_kind", "must be person, machine, virtual_key or agent")
	}

	return kind, text("caller", v.Get("caller"), fail)
}

func order(v url.Values, fail func(string, string)) (journal.Measure, bool) {
	m := journal.MeasureCost

	switch s := v.Get("sort"); s {
	case "", string(journal.MeasureCost):
	case string(journal.MeasureTokens), string(journal.MeasureRequests):
		m = journal.Measure(s)
	default:
		fail("sort", "must be cost, tokens or requests")
	}

	switch v.Get("dir") {
	case "", "desc":
		return m, false
	case "asc":
		return m, true
	}

	fail("dir", "must be desc or asc")

	return m, false
}

func (a *API) months(v url.Values, fail func(string, string)) (time.Time, time.Time) {
	now := a.now().UTC()
	current := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	month := func(name string, fallback time.Time) time.Time {
		s := v.Get(name)
		if s == "" {
			return fallback
		}

		t, err := time.Parse(monthLayout, s)
		if err != nil {
			fail(name, "must be a month such as 2026-12")

			return fallback
		}

		return t
	}

	to := month("to", current)
	from := month("from", to)

	switch n := monthsBetween(from, to); {
	case n < 1:
		fail("from", "must not be after to")
	case n > maxMonths:
		fail("from", fmt.Sprintf("must be at most %d months before to", maxMonths-1))
	}

	return from, to
}

func monthsBetween(from, to time.Time) int {
	return (to.Year()-from.Year())*12 + int(to.Month()) - int(from.Month()) + 1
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

func text(name, s string, fail func(string, string)) string {
	if len(s) > maxText || !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		fail(name, fmt.Sprintf("must be text of at most %d bytes", maxText))

		return ""
	}

	return s
}

type cursorJSON struct {
	Value   string `json:"v"`
	ID      string `json:"i"`
	Gateway string `json:"g"`
}

func encodeCursor(p journal.RankPosition) string {
	b, err := json.Marshal(cursorJSON{Value: p.Value, ID: p.ID, Gateway: p.Gateway})
	if err != nil {
		panic(err)
	}

	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (journal.RankPosition, error) {
	if len(s) > maxCursor {
		return journal.RankPosition{}, errors.New("too long")
	}

	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return journal.RankPosition{}, err
	}

	var c cursorJSON
	if err := json.Unmarshal(b, &c); err != nil {
		return journal.RankPosition{}, err
	}

	if _, ok := new(big.Rat).SetString(c.Value); !ok || len(c.ID) > maxText || len(c.Gateway) > maxText {
		return journal.RankPosition{}, errors.New("not a position")
	}

	return journal.RankPosition{Value: c.Value, ID: c.ID, Gateway: c.Gateway}, nil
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
