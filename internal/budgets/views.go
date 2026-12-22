package budgets

import (
	"context"
	"strings"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/money"
)

// TargetJSON names the counter of a request or a raise as the API shows and takes it: a budget by
// its dimension and the value of each entry, the person's included, or a key by its name.
type TargetJSON struct {
	Kind      TargetKind   `json:"kind"`
	Dimension string       `json:"dimension,omitempty"`
	Values    []string     `json:"values,omitempty"`
	Key       string       `json:"key,omitempty"`
	Entries   []EntryValue `json:"entries,omitempty"`
}

// Target returns the target t names, or what is wrong with it.
func (t TargetJSON) Target() (Target, string) {
	switch t.Kind {
	case TargetBudget:
		if t.Dimension == "" || t.Key != "" {
			return Target{}, "a budget target names its dimension and values"
		}

		return BudgetTarget(strings.Split(t.Dimension, "/"), t.Values), ""
	case TargetKey:
		if t.Key == "" || t.Dimension != "" || len(t.Values) > 0 {
			return Target{}, "a key target names the key only"
		}

		return KeyTarget(t.Key), ""
	}

	return Target{}, "target.kind must be budget or key"
}

// TargetView returns t as the API shows it, the entries of a budget labelled by u.
func TargetView(ctx context.Context, u *Usage, t Target) TargetJSON {
	if t.Kind == TargetKey {
		return TargetJSON{Kind: t.Kind, Key: t.Values[0]}
	}

	out := TargetJSON{Kind: t.Kind, Dimension: DimensionID(t.Descriptor), Values: t.Values}
	if u != nil {
		out.Entries = u.Labelled(ctx, t)
	}

	return out
}

// ActorJSON is the person who asked or decided.
type ActorJSON struct {
	Name    string `json:"name"`
	Subject string `json:"subject,omitempty"`
}

// RaiseJSON is a raise as the API shows it.
type RaiseJSON struct {
	ID        int64        `json:"id"`
	Gateway   string       `json:"gateway"`
	Month     string       `json:"month"`
	Created   time.Time    `json:"created"`
	Actor     ActorJSON    `json:"actor"`
	Target    TargetJSON   `json:"target"`
	Requested money.Units  `json:"requested"`
	Amount    money.Units  `json:"amount"`
	Counter   money.Units  `json:"counter"`
	Capped    bool         `json:"capped"`
	Reason    string       `json:"reason"`
	RequestID *int64       `json:"request_id"`
	State     RaiseState   `json:"state"`
	Error     string       `json:"error,omitempty"`
	Remaining *money.Units `json:"remaining"`
	UsedUp    *bool        `json:"used_up"`
	Done      *time.Time   `json:"done_at"`
}

// RequestJSON is a request as the API shows it.
type RequestJSON struct {
	ID        int64        `json:"id"`
	Gateway   string       `json:"gateway"`
	Month     string       `json:"month"`
	Created   time.Time    `json:"created"`
	Requester ActorJSON    `json:"requester"`
	Target    TargetJSON   `json:"target"`
	Amount    money.Units  `json:"amount"`
	Reason    string       `json:"reason"`
	State     RequestState `json:"state"`
	Pending   bool         `json:"pending"`
	Decided   *time.Time   `json:"decided_at"`
	Decider   *ActorJSON   `json:"decided_by"`
	Decision  string       `json:"decision"`
	Granted   *money.Units `json:"granted"`
	Raise     *RaiseJSON   `json:"raise"`
}

// Feed lists the open requests of a month for the alerts, as the API shows them, in money of the
// gateway whose budgets usage controls.
type Feed struct {
	Requests interface {
		List(ctx context.Context, f RequestFilter) ([]Request, bool, error)
	}
	Usages []*Usage
}

// OpenRequests returns every open request of month, YYYY-MM, of the gateways of f.Usages.
func (f Feed) OpenRequests(ctx context.Context, month string) ([]RequestJSON, error) {
	list, _, err := f.Requests.List(ctx, RequestFilter{Month: month, Current: month, Open: true, Limit: -1})
	if err != nil {
		return nil, err
	}

	var out []RequestJSON

	for _, r := range list {
		for _, u := range f.Usages {
			if r.State == RequestOpen && u.Settings().Gateway == r.Gateway {
				out = append(out, RequestView(ctx, u, r))
			}
		}
	}

	return out, nil
}

func amountOf(u *Usage, units int64) money.Units {
	if u == nil {
		return 0
	}

	m, err := u.Amount(units)
	if err != nil {
		return 0
	}

	return m
}

// RaiseView returns x as the API shows it, amounts in money of u's gateway.
func RaiseView(ctx context.Context, u *Usage, x Raise) RaiseJSON {
	out := RaiseJSON{
		ID: x.ID, Gateway: x.Gateway, Month: x.Month, Created: x.Created, Actor: ActorJSON{Name: x.Actor.Name, Subject: x.Actor.Subject},
		Target: TargetView(ctx, u, x.Target), Requested: amountOf(u, x.Requested), Amount: amountOf(u, x.Units),
		Counter: amountOf(u, x.Counter), Capped: x.Capped(), Reason: x.Reason, RequestID: x.RequestID, State: x.State,
		Error: x.Error,
	}

	if x.Remaining != nil {
		out.Remaining = new(amountOf(u, *x.Remaining))
		out.UsedUp = new(*x.Remaining == 0)
	}

	if !x.Done.IsZero() {
		out.Done = new(x.Done)
	}

	return out
}

// RequestView returns r as the API shows it, amounts in money of u's gateway.
func RequestView(ctx context.Context, u *Usage, r Request) RequestJSON {
	out := RequestJSON{
		ID: r.ID, Gateway: r.Gateway, Month: r.Month, Created: r.Created,
		Requester: ActorJSON{Name: r.Requester.Name, Subject: r.Requester.Subject}, Target: TargetView(ctx, u, r.Target),
		Amount: amountOf(u, r.Units), Reason: r.Reason, State: r.State, Decision: r.Decision,
	}

	if !r.Decided.IsZero() {
		out.Decided = new(r.Decided)
		out.Decider = &ActorJSON{Name: r.Decider.Name, Subject: r.Decider.Subject}
	}

	if r.Raise != nil {
		x := RaiseView(ctx, u, *r.Raise)
		out.Raise = &x
		out.Pending = r.Raise.State == RaisePending

		if r.Raise.State == RaiseApplied {
			out.Granted = new(x.Amount)
		}
	}

	return out
}

// OwnRequestView returns r as RequestView does, for the person who asked: without the subjects of
// the admins who decided and raised and without the error of a raise.
func OwnRequestView(ctx context.Context, u *Usage, r Request) RequestJSON {
	out := RequestView(ctx, u, r)

	if out.Decider != nil {
		out.Decider.Subject = ""
	}

	if out.Raise != nil {
		out.Raise.Actor.Subject, out.Raise.Error = "", ""
	}

	return out
}
