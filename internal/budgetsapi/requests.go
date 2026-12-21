package budgetsapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

// Requests keeps the requests for more budget and the raises; *budgets.Requests is one.
type Requests interface {
	budgets.RaiseLedger
	List(ctx context.Context, f budgets.RequestFilter) ([]budgets.Request, bool, error)
	CountOpen(ctx context.Context, gateway, month string) (int, error)
	Get(ctx context.Context, gateway string, id int64, current string) (budgets.Request, error)
	Decline(ctx context.Context, gateway string, id int64, actor identity.Actor, reason, current string) (budgets.Request, error)
}

// KeyReader reads a key of the gateway; *keys.Service is one.
type KeyReader interface {
	Get(ctx context.Context, name string) (keys.Key, []keys.Revision, error)
}

// MonthsBack is how many months before the current one the requests can be listed for.
const MonthsBack = 12

const monthLayout = "2006-01"

type requestsJSON struct {
	Gateway  string                `json:"gateway"`
	Month    string                `json:"month"`
	Months   []string              `json:"months"`
	Open     int                   `json:"open"`
	Requests []budgets.RequestJSON `json:"requests"`
	// Truncated reports that the month has more requests than DefaultRequestLimit, the newest of
	// which the list holds; Open counts them all.
	Truncated bool `json:"truncated"`
}

func (a *API) months() []string {
	current := a.currentMonth()
	out := make([]string, 0, MonthsBack+1)

	for i := range MonthsBack + 1 {
		out = append(out, current.AddDate(0, -i, 0).Format(monthLayout))
	}

	return out
}

func (a *API) listRequests(w http.ResponseWriter, r *http.Request, _ identity.Actor, g *Gateway) {
	months := a.months()
	month := months[0]

	if v := r.URL.Query().Get("month"); v != "" {
		if !slices.Contains(months, v) {
			writeError(w, http.StatusBadRequest, "invalid", "month must be YYYY-MM, the current month or one of the 12 before it")

			return
		}

		month = v
	}

	list, truncated, err := a.requests.List(r.Context(), budgets.RequestFilter{Gateway: g.Name, Month: month, Current: months[0]})
	if err != nil {
		a.unavailable(w, r, err)

		return
	}

	out := requestsJSON{
		Gateway: g.Name, Month: month, Months: months, Requests: make([]budgets.RequestJSON, 0, len(list)), Truncated: truncated,
	}

	if month == months[0] {
		if out.Open, err = a.requests.CountOpen(r.Context(), g.Name, month); err != nil {
			a.unavailable(w, r, err)

			return
		}
	}

	for _, req := range list {
		out.Requests = append(out.Requests, budgets.RequestView(r.Context(), g.Usage, req))
	}

	writeJSON(w, http.StatusOK, out)
}

type declineJSON struct {
	Reason string `json:"reason"`
}

func (a *API) decline(w http.ResponseWriter, r *http.Request, actor identity.Actor, g *Gateway) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusNotFound, "not_found", "no such request")

		return
	}

	var in declineJSON
	if !readBody(w, r, &in) {
		return
	}

	if problem := checkReason(in.Reason, true); problem != "" {
		writeError(w, http.StatusBadRequest, "invalid", problem)

		return
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), WriteTimeout)
	defer cancel()

	req, err := a.requests.Decline(ctx, g.Name, id, actor, in.Reason, a.months()[0])
	if err != nil {
		a.raiseRefused(w, r, err)

		return
	}

	a.log.InfoContext(ctx, "budget request declined", "gateway", g.Name, "request", id, "actor", actor.Name)
	writeJSON(w, http.StatusOK, map[string]budgets.RequestJSON{"request": budgets.RequestView(ctx, g.Usage, req)})
}

type raiseInJSON struct {
	Target    *budgets.TargetJSON `json:"target"`
	Amount    *money.Units        `json:"amount"`
	Reason    string              `json:"reason"`
	RequestID *int64              `json:"request_id"`
}

func (a *API) raise(w http.ResponseWriter, r *http.Request, actor identity.Actor, g *Gateway) {
	key := r.Header.Get(IdempotencyHeader)
	if key != "" && !idempotencyPattern.MatchString(key) {
		writeError(w, http.StatusBadRequest, "invalid", IdempotencyHeader+" must have 1 to 128 characters of letters, digits, - and _")

		return
	}

	var in raiseInJSON
	if !readBody(w, r, &in) {
		return
	}

	month := a.months()[0]
	ctx := r.Context()

	target, requested, err := a.raiseTarget(ctx, in, g, month)
	if err != nil {
		a.raiseRefused(w, r, err)

		return
	}

	units, problem := a.raiseUnits(in, requested, g)
	if problem != "" {
		writeError(w, http.StatusBadRequest, "invalid", problem)

		return
	}

	c, err := a.counter(ctx, g, target)
	if err != nil {
		a.raiseRefused(w, r, err)

		return
	}

	x, err := budgets.Credit(ctx, a.requests, c, budgets.RaiseInput{
		Gateway: g.Name, Month: month, Actor: actor, Units: units, Reason: in.Reason, RequestID: in.RequestID,
		IdempotencyKey: key, Now: a.now,
	}, WriteTimeout)
	if err != nil {
		a.raiseRefused(w, r, err)

		return
	}

	a.answerRaise(w, r, actor, g, x)
}

func (a *API) answerRaise(w http.ResponseWriter, r *http.Request, actor identity.Actor, g *Gateway, x budgets.Raise) {
	ctx := r.Context()
	body := budgets.RaiseView(ctx, g.Usage, x)

	var e struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Raise budgets.RaiseJSON `json:"raise"`
	}

	e.Raise = body

	switch {
	case x.Repeated:
		writeJSON(w, http.StatusOK, map[string]budgets.RaiseJSON{"raise": body})
	case x.State == budgets.RaiseFailed:
		a.log.WarnContext(ctx, "budget raise failed", "gateway", g.Name, "raise", x.ID, "actor", actor.Name, "error", x.Error)
		e.Error.Code, e.Error.Message = "credit_failed", "Nothing was credited: "+x.Error
		writeJSON(w, http.StatusBadGateway, e)
	case x.State == budgets.RaiseUnknown:
		a.log.WarnContext(ctx, "budget raise unknown", "gateway", g.Name, "raise", x.ID, "actor", actor.Name, "error", x.Error)
		e.Error.Code = "credit_unknown"
		e.Error.Message = "The credit was sent, but the rate limit service did not answer; it may or may not have been taken. " +
			"It keeps counting against this month's cap: " + x.Error
		writeJSON(w, http.StatusBadGateway, e)
	default:
		a.log.InfoContext(ctx, "budget raised", "gateway", g.Name, "raise", x.ID, "actor", actor.Name, "units", x.Units)
		writeJSON(w, http.StatusCreated, map[string]budgets.RaiseJSON{"raise": body})
	}
}

// IdempotencyHeader names the optional header of POST /api/v1/raises whose value, 1 to 128
// characters of a-z, A-Z, 0-9, '-' and '_', makes a repeated raise with the same value on the gateway
// answer the first raise instead of crediting again.
const IdempotencyHeader = "Idempotency-Key"

var idempotencyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type problemError string

func (p problemError) Error() string { return string(p) }

func (a *API) raiseTarget(ctx context.Context, in raiseInJSON, g *Gateway, month string) (budgets.Target, *int64, error) {
	if in.RequestID == nil && in.Target == nil {
		return budgets.Target{}, nil, problemError("a raise names its target or the request it grants")
	}

	var (
		target    budgets.Target
		requested *int64
	)

	if in.RequestID != nil {
		req, err := a.requests.Get(ctx, g.Name, *in.RequestID, month)
		if err != nil {
			return budgets.Target{}, nil, err
		}

		target, requested = req.Target, &req.Units
	}

	if in.Target == nil {
		return target, requested, nil
	}

	t, problem := in.Target.Target()

	switch {
	case problem != "":
		return budgets.Target{}, nil, problemError(problem)
	case requested != nil && !t.Equal(target):
		return budgets.Target{}, nil, problemError("the target is not the request's")
	}

	return t, requested, nil
}

func (a *API) raiseUnits(in raiseInJSON, requested *int64, g *Gateway) (int64, string) {
	if problem := checkReason(in.Reason, requested == nil); problem != "" {
		return 0, problem
	}

	switch {
	case in.Amount == nil && requested != nil:
		return *requested, ""
	case in.Amount == nil:
		return 0, "amount is required"
	}

	u, problem := units(in.Amount, g.Usage.Settings().UnitsPerCurrencyUnit)

	switch {
	case problem != "":
		return 0, problem
	case *u <= 0:
		return 0, "the amount must be more than 0"
	case requested != nil && *u > *requested:
		return 0, budgets.ErrAboveRequest.Error()
	case requested != nil && *u < *requested && strings.TrimSpace(in.Reason) == "":
		return 0, "a grant of less than requested needs a reason"
	}

	return *u, ""
}

func (a *API) counter(ctx context.Context, g *Gateway, t budgets.Target) (budgets.Counter, error) {
	if t.Kind == budgets.TargetBudget {
		return g.Usage.BudgetCounter(ctx, t.Descriptor, t.Values)
	}

	if g.Keys == nil {
		return budgets.Counter{}, errKeyNotFound
	}

	k, _, err := g.Keys.Get(ctx, t.Values[0])

	switch {
	case errors.Is(err, keys.ErrNotFound) || err == nil && k.Ended != "":
		return budgets.Counter{}, errKeyNotFound
	case err != nil:
		return budgets.Counter{}, err
	}

	return g.Usage.KeyCounter(ctx, KeyBudgetOf(k, g.Usage.Settings().UnitsPerCurrencyUnit))
}

// KeyBudgetOf returns the budget the key policy reads from k at perUnit budget units a unit of the
// currency.
func KeyBudgetOf(k keys.Key, perUnit int64) budgets.KeyBudget {
	u, _ := units(&k.MonthlyBudget, perUnit)

	out := budgets.KeyBudget{Name: k.Name, Mode: k.BudgetMode}
	if u != nil {
		out.Units = *u
	}

	return out
}

var errKeyNotFound = errors.New("no such key")

func (a *API) raiseRefused(w http.ResponseWriter, r *http.Request, err error) {
	var (
		invalid *budgets.InvalidError
		problem problemError
	)

	switch {
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, "invalid", invalid.Error())
	case errors.As(err, &problem):
		writeError(w, http.StatusBadRequest, "invalid", problem.Error())
	case errors.Is(err, budgets.ErrRequestNotFound):
		writeError(w, http.StatusNotFound, "not_found", "no such request")
	case errors.Is(err, errKeyNotFound):
		writeError(w, http.StatusNotFound, "not_found", "no such key")
	case errors.Is(err, budgets.ErrRequestDecided):
		writeError(w, http.StatusConflict, "conflict", budgets.ErrRequestDecided.Error())
	case errors.Is(err, budgets.ErrRequestExpired):
		writeError(w, http.StatusConflict, "expired", budgets.ErrRequestExpired.Error())
	case errors.Is(err, budgets.ErrAboveRequest), errors.Is(err, budgets.ErrTargetMismatch):
		writeError(w, http.StatusBadRequest, "invalid", err.Error())
	case errors.Is(err, budgets.ErrNothingToCredit):
		writeError(w, http.StatusConflict, "nothing_to_credit", "Nothing to credit: the budget has no use this month beyond credits still being applied.")
	case errors.Is(err, budgets.ErrNoCounter):
		writeError(w, http.StatusConflict, "no_counter", "The rate limit service has no monthly limit for this budget, so nothing counts on it.")
	case errors.Is(err, budgets.ErrKeyPolicy):
		writeError(w, http.StatusConflict, "key_policy", err.Error())
	case errors.Is(err, budgets.ErrUnavailable):
		a.log.ErrorContext(r.Context(), "budget raise: rate limit service unavailable", "error", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "The rate limit service does not answer right now.")
	default:
		a.unavailable(w, r, err)
	}
}

func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(v); err != nil || dec.More() {
		writeError(w, http.StatusBadRequest, "invalid", "the body is not the expected JSON object")

		return false
	}

	return true
}

func checkReason(reason string, required bool) string {
	switch {
	case required && strings.TrimSpace(reason) == "":
		return "reason is required"
	case utf8.RuneCountInString(reason) > maxReason || strings.ContainsFunc(reason, unicode.IsControl):
		return "reason must have at most 500 characters and no control characters"
	}

	return ""
}
