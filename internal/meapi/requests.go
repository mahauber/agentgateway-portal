package meapi

import (
	"context"
	"errors"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

// Requests keeps the requests for more budget; *budgets.Requests is one.
type Requests interface {
	Open(ctx context.Context, r budgets.Request) (budgets.Request, error)
	List(ctx context.Context, f budgets.RequestFilter) ([]budgets.Request, bool, error)
	KeyCredits(ctx context.Context, gateway, month string) (map[string]int64, error)
}

// WriteTimeout bounds the write of a request with its audit row; it runs to the end when the
// client goes away.
const WriteTimeout = 30 * time.Second

const maxReason = 500

// WithRequests makes the routes of a person's requests keep them in r, and returns the API.
func (a *API) WithRequests(r Requests) *API {
	a.requests = r

	return a
}

func (a *API) usageOf(gateway string) *budgets.Usage {
	for _, u := range a.budgets {
		if u.Settings().Gateway == gateway {
			return u
		}
	}

	return nil
}

type myRequestsJSON struct {
	Requests []budgets.RequestJSON `json:"requests"`
	// Truncated reports that the person has more requests than budgets.DefaultRequestLimit, the
	// newest of which the list holds.
	Truncated bool `json:"truncated"`
}

func (a *API) myRequests(w http.ResponseWriter, r *http.Request, actor identity.Actor) {
	current := a.currentMonth()

	list, truncated, err := a.requests.List(r.Context(), budgets.RequestFilter{
		Requester: &actor, Since: current.AddDate(0, -MonthsBack, 0).Format(monthLayout), Current: current.Format(monthLayout),
	})
	if err != nil {
		a.log.ErrorContext(r.Context(), "own budget requests unavailable", "subject", actor.Subject, "error", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Your requests cannot be read right now.")

		return
	}

	out := myRequestsJSON{Requests: make([]budgets.RequestJSON, 0, len(list)), Truncated: truncated}

	for _, req := range list {
		if u := a.usageOf(req.Gateway); u != nil {
			out.Requests = append(out.Requests, budgets.OwnRequestView(r.Context(), u, req))
		}
	}

	writeJSON(w, http.StatusOK, out)
}

type requestInJSON struct {
	Target budgets.TargetJSON `json:"target"`
	Amount *money.Units       `json:"amount"`
	Reason string             `json:"reason"`
}

var errNotYours = errors.New("no such budget or key of yours")

func (a *API) request(w http.ResponseWriter, r *http.Request, actor identity.Actor, g Gateway) {
	var in requestInJSON
	if err := readBody(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid", err.Error())

		return
	}

	target, problem := in.Target.Target()
	if problem == "" {
		problem = checkReason(in.Reason)
	}

	if problem != "" {
		writeError(w, http.StatusBadRequest, "invalid", problem)

		return
	}

	month := a.currentMonth()
	u := a.usageOf(g.Name)

	err := a.ownTarget(r.Context(), actor, g, u, month, target)

	switch {
	case errors.Is(err, errNotYours):
		writeError(w, http.StatusNotFound, "not_found", "You can ask for more only on your own budgets and keys of this month.")

		return
	case errors.Is(err, budgets.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Your budgets cannot be read right now.")

		return
	case err != nil:
		a.log.ErrorContext(r.Context(), "budget request refused", "gateway", g.Name, "subject", actor.Subject, "error", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Your budgets cannot be read right now.")

		return
	case u == nil:
		writeError(w, http.StatusNotFound, "budgets_off", "The portal does not control the budgets of this gateway.")

		return
	}

	units, problem := requestUnits(in.Amount, u.Settings().UnitsPerCurrencyUnit)
	if problem != "" {
		writeError(w, http.StatusBadRequest, "invalid", problem)

		return
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), WriteTimeout)
	defer cancel()

	req, err := a.requests.Open(ctx, budgets.Request{
		Gateway: g.Name, Month: month.Format(monthLayout), Requester: actor, Target: target, Units: units, Reason: in.Reason,
	})

	switch {
	case errors.Is(err, budgets.ErrRequestOpen):
		writeError(w, http.StatusConflict, "conflict", "You already have an open request for this budget this month.")

		return
	case err != nil:
		a.log.ErrorContext(ctx, "budget request not saved", "gateway", g.Name, "subject", actor.Subject, "error", err)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Your request cannot be saved right now.")

		return
	}

	a.log.InfoContext(ctx, "budget requested", "gateway", g.Name, "request", req.ID, "subject", actor.Subject)
	writeJSON(w, http.StatusCreated, map[string]budgets.RequestJSON{"request": budgets.OwnRequestView(ctx, u, req)})
}

func (a *API) ownTarget(ctx context.Context, actor identity.Actor, g Gateway, u *budgets.Usage, month time.Time, t budgets.Target) error {
	switch {
	case t.Kind == budgets.TargetKey:
		return a.ownKey(ctx, actor, g, t.Values[0])
	case u == nil, actor.Person == "":
		return errNotYours
	}

	ask, cancel := context.WithTimeout(ctx, budgets.AskWithin)
	defer cancel()

	mine, err := u.PersonBudgets(ask, month, actor.Person)
	if err != nil {
		return err
	}

	for _, b := range mine {
		values := make([]string, 0, len(b.Entries))
		names := make([]string, 0, len(b.Entries))

		for _, e := range b.Entries {
			names, values = append(names, e.Name), append(values, e.Value)
		}

		if slices.Equal(names, t.Descriptor) && slices.Equal(values, t.Values) && slices.Contains(values, actor.Person) {
			return nil
		}
	}

	return errNotYours
}

func (a *API) ownKey(ctx context.Context, actor identity.Actor, g Gateway, name string) error {
	owned, err := ownedKeys(ctx, g.Keys, actor)
	if err != nil {
		return err
	}

	now := a.now()

	if !slices.ContainsFunc(owned, func(k keys.Key) bool {
		return k.Name == name && k.Ended == "" && k.MonthlyBudget > 0 && (k.Expires.IsZero() || k.Expires.After(now))
	}) {
		return errNotYours
	}

	return nil
}

func checkReason(reason string) string {
	switch {
	case strings.TrimSpace(reason) == "":
		return "reason is required"
	case utf8.RuneCountInString(reason) > maxReason || strings.ContainsFunc(reason, unicode.IsControl):
		return "reason must have at most 500 characters and no control characters"
	}

	return ""
}

func requestUnits(amount *money.Units, perEuro int64) (int64, string) {
	if amount == nil || *amount <= 0 {
		return 0, "amount must be more than 0"
	}

	r := new(big.Rat).Mul(big.NewRat(int64(*amount), int64(money.PerUnit)), big.NewRat(perEuro, 1))

	switch {
	case !r.IsInt():
		return 0, "the amount must be a whole number of budget units"
	case !r.Num().IsInt64() || r.Num().Int64() > ratelimit.MaxUnits:
		return 0, "the amount is larger than the largest counter"
	}

	return r.Num().Int64(), ""
}
