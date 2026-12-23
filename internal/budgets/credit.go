package budgets

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

// CreditService is the rate limit service as a raise uses it; *ratelimit.Client is one.
type CreditService interface {
	Addresses(ctx context.Context) ([]string, error)
	Read(ctx context.Context, addr, domain string, d ratelimit.Descriptor) (ratelimit.Answer, error)
	Credit(ctx context.Context, addr, domain string, d ratelimit.Descriptor, units uint64) (ratelimit.Answer, error)
}

// Counter is a target's counter at the rate limit service: the descriptor exactly as the gateway
// sends it, in its domain.
type Counter struct {
	Target     Target
	Domain     string
	Descriptor ratelimit.Descriptor
	Service    CreditService
}

// ErrNoCounter is returned when the rate limit service answers a target without a monthly limit:
// no budget counts on the descriptor, so a credit would change nothing the gateway reads.
var ErrNoCounter = errors.New("the rate limit service has no monthly limit for this budget")

// ErrKeyPolicy is returned when the key policy does not say how the gateway counts a key's budget.
var ErrKeyPolicy = errors.New("the key policy has no key budget descriptor the portal can send")

// WithCredit makes the raises of the usage's gateway credit through c instead of the address of
// the settings or of the policies' backendRef, and returns the usage.
func (s *Usage) WithCredit(c CreditService) *Usage {
	s.credit = c

	return s
}

func (s *Usage) creditService(d Discovery, svc RateLimitService) CreditService {
	if s.credit != nil {
		return s.credit
	}

	addr := svc.Address()
	if svc == d.Service {
		addr = cmp.Or(s.settings.RateLimit.Address, addr)
	}

	return &ratelimit.Client{Target: addr}
}

// BudgetCounter returns the counter of a budget of the policies by the entry names of its
// descriptor and the value of every entry.
func (s *Usage) BudgetCounter(ctx context.Context, descriptor, values []string) (Counter, error) {
	d, err := s.Discovery(ctx)
	if err != nil {
		return Counter{}, err
	}

	dim, ok := d.Dimension(descriptor)
	if !ok {
		return Counter{}, &InvalidError{Err: errors.New("no budget descriptor of the gateway's policies is " + DimensionID(descriptor))}
	}

	if len(values) != len(dim.Entries) {
		return Counter{}, &InvalidError{Err: fmt.Errorf("a raise names a value for each of the %d entries of %s", len(dim.Entries), dim.ID())}
	}

	if err := checkValues(values); err != nil {
		return Counter{}, &InvalidError{Err: err}
	}

	c := Counter{Target: BudgetTarget(descriptor, values), Domain: d.Domain, Service: s.creditService(d, d.Service)}
	for i, v := range values {
		c.Descriptor.Entries = append(c.Descriptor.Entries, ratelimit.Entry{Key: dim.Entries[i].Name, Value: v})
	}

	return c, nil
}

// Labelled returns the entries of a budget target with their labels and fields from the policies,
// the entry names alone when the policies no longer name the descriptor or cannot be read.
func (s *Usage) Labelled(ctx context.Context, t Target) []EntryValue {
	if t.Kind != TargetBudget {
		return []EntryValue{}
	}

	var dim Dimension

	if d, err := s.Discovery(ctx); err == nil {
		dim, _ = d.Dimension(t.Descriptor)
	}

	out := make([]EntryValue, 0, len(t.Descriptor))

	for i, name := range t.Descriptor {
		e := EntryValue{Name: name, Label: name}
		if i < len(dim.Entries) {
			e.Label, e.Field = dim.Entries[i].Label, dim.Entries[i].Field
		}

		if i < len(t.Values) {
			e.Value = t.Values[i]
		}

		out = append(out, e)
	}

	return out
}

// KeyBudget is what the gateway's key policy reads from a key to size its budget.
type KeyBudget struct {
	Name  string
	Units int64
	Mode  budget.Mode
}

// KeyCounter returns the counter of a key's budget as the chart's key policy sends it: the key
// policy's budget descriptor with the key's name, and the limitOverride of the key's monthly units
// for a hard budget and of the largest counter for the other modes.
func (s *Usage) KeyCounter(ctx context.Context, k KeyBudget) (Counter, error) {
	switch {
	case k.Units <= 0:
		return Counter{}, &InvalidError{Err: errors.New("the key has no monthly budget")}
	case k.Units > ratelimit.MaxUnits:
		return Counter{}, &InvalidError{Err: errors.New("the key's monthly budget is larger than the largest counter")}
	}

	d, err := s.Discovery(ctx)
	if err != nil {
		return Counter{}, err
	}

	p, err := readKeyPolicy(ctx, s.policies, s.settings.KeyPolicy)
	if err != nil {
		return Counter{}, err
	}

	limit := uint32(ratelimit.MaxUnits)
	if k.Mode == "" || k.Mode == budget.Hard {
		limit = uint32(k.Units)
	}

	return Counter{
		Target: KeyTarget(k.Name), Domain: p.domain, Service: s.creditService(d, p.service),
		Descriptor: ratelimit.Descriptor{Entries: []ratelimit.Entry{{Key: p.entry, Value: k.Name}}, MonthlyLimit: &limit},
	}, nil
}

type keyPolicy struct {
	domain  string
	service RateLimitService
	entry   string
}

func readKeyPolicy(ctx context.Context, r client.Reader, ref PolicyRef) (keyPolicy, error) {
	if ref.Name == "" {
		return keyPolicy{}, ErrKeyPolicy
	}

	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(policyKind)

	err := r.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, u)

	switch {
	case apierrors.IsNotFound(err) || meta.IsNoMatchError(err):
		return keyPolicy{}, fmt.Errorf("%w: the AgentgatewayPolicy %s does not exist", ErrKeyPolicy, ref)
	case err != nil:
		return keyPolicy{}, fmt.Errorf("budgets: get key policy %s: %w", ref, err)
	}

	var p policySpec

	b, err := json.Marshal(u.Object)
	if err == nil {
		err = json.Unmarshal(b, &p)
	}

	g := p.Spec.Traffic.RateLimit.Global
	if err != nil || g == nil {
		return keyPolicy{}, fmt.Errorf("%w: the AgentgatewayPolicy %s has no global rate limit", ErrKeyPolicy, ref)
	}

	out := keyPolicy{domain: g.Domain, service: RateLimitService{Namespace: cmp.Or(g.BackendRef.Namespace, ref.Namespace), Name: g.BackendRef.Name, Port: g.BackendRef.Port}}

	for _, desc := range g.Descriptors {
		if desc.Unit == "Tokens" && strings.Contains(desc.LimitOverride, "monthly_budget_units") && len(desc.Entries) == 1 &&
			strings.TrimSpace(desc.Entries[0].Expression) == "apiKey.name" {
			out.entry = desc.Entries[0].Name

			return out, nil
		}
	}

	return keyPolicy{}, fmt.Errorf("%w: no descriptor of %s with the one entry apiKey.name, unit Tokens and a limitOverride of monthly_budget_units", ErrKeyPolicy, ref)
}

// RaiseInput is an admin's raise: Units to credit at most, why, the request it grants, if any, and
// the key that makes a repeated raise return the first one. Now is the clock that tells whether the
// month changed before the credit is sent; nil is time.Now.
type RaiseInput struct {
	Gateway        string
	Month          string
	Actor          identity.Actor
	Units          int64
	Reason         string
	RequestID      *int64
	IdempotencyKey string
	Now            func() time.Time
}

// RaiseLedger records raises; *Requests is one.
type RaiseLedger interface {
	BeginRaise(ctx context.Context, x Raise, read func(context.Context) (int64, error)) (Raise, error)
	FinishRaise(ctx context.Context, x Raise, state RaiseState, remaining *int64, cause error) (Raise, error)
}

// ErrMonthChanged is the cause of a raise that was not sent because the month ended between the
// read of the counter and the credit.
var ErrMonthChanged = errors.New("the month changed before the credit was sent; nothing was credited")

// Credit raises c's budget for the rest of in.Month: it reads the counter without counting, within
// AskWithin, checks the cap and records the raise as pending (RaiseLedger.BeginRaise), sends one
// credit with is_negative_hits to the address that answered the read, and records the outcome. A
// raise whose month ended before the credit is sent is failed without sending. An answer without a
// limit is failed; an error of the call, sent or not, leaves the outcome unknown. From the pending
// row on it runs under context.WithoutCancel and timeout, so a client that goes away does not leave
// the raise pending. A repeated raise (in.IdempotencyKey) comes back as it is. A raise that failed
// or is unknown comes back with its state and a nil error; the error is that of the ledger or of
// the check.
func Credit(ctx context.Context, ledger RaiseLedger, c Counter, in RaiseInput, timeout time.Duration) (Raise, error) {
	var addr string

	read := func(ctx context.Context) (int64, error) {
		ctx, cancel := context.WithTimeout(ctx, AskWithin)
		defer cancel()

		a, at, err := readCounter(ctx, c)
		addr = at

		return a, err
	}

	x, err := ledger.BeginRaise(ctx, Raise{
		Gateway: in.Gateway, Month: in.Month, Actor: in.Actor, Target: c.Target, Requested: in.Units,
		Reason: in.Reason, RequestID: in.RequestID, IdempotencyKey: in.IdempotencyKey,
	}, read)
	if err != nil || x.Repeated {
		return x, err
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()

	now := in.Now
	if now == nil {
		now = time.Now
	}

	switch {
	case now().UTC().Format("2006-01") != x.Month:
		return ledger.FinishRaise(ctx, x, RaiseFailed, nil, ErrMonthChanged)
	case x.Units <= 0:
		return ledger.FinishRaise(ctx, x, RaiseFailed, nil, ErrNothingToCredit)
	}

	a, cause := c.Service.Credit(ctx, addr, c.Domain, c.Descriptor, uint64(x.Units))

	switch {
	case cause != nil:
		return ledger.FinishRaise(ctx, x, RaiseUnknown, nil, cause)
	case a.Limit == nil || !a.Monthly:
		return ledger.FinishRaise(ctx, x, RaiseFailed, nil, ErrNoCounter)
	}

	return ledger.FinishRaise(ctx, x, RaiseApplied, new(int64(a.Remaining)), nil)
}

func readCounter(ctx context.Context, c Counter) (int64, string, error) {
	addrs, err := c.Service.Addresses(ctx)
	if err == nil && len(addrs) == 0 {
		err = errors.New("the rate limit service has no address")
	}

	if err != nil {
		return 0, "", errors.Join(ErrUnavailable, err)
	}

	errs := []error{ErrUnavailable}

	for i, addr := range addrs {
		a, err := readOne(ctx, c, addr, len(addrs)-i)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		counter, ok := a.Counter()
		if !ok {
			return 0, addr, ErrNoCounter
		}

		if !beyondLimit(a) {
			return counter, addr, nil
		}

		uncapped := c
		uncapped.Descriptor = ratelimit.Uncapped(c.Descriptor.Entries)

		if a, err = readOne(ctx, uncapped, addr, len(addrs)-i); err == nil && a.OverLimit {
			err = ErrCachedCounter
		}

		if err != nil {
			errs = append(errs, err)

			continue
		}

		if counter, ok = a.Counter(); !ok {
			return 0, addr, ErrNoCounter
		}

		return counter, addr, nil
	}

	return 0, "", errors.Join(errs...)
}

func readOne(ctx context.Context, c Counter, addr string, left int) (ratelimit.Answer, error) {
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(left))
		defer cancel()
	}

	return c.Service.Read(ctx, addr, c.Domain, c.Descriptor)
}
