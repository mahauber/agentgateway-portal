package budgets

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

type creditCall struct {
	addr   string
	domain string
	d      ratelimit.Descriptor
	units  uint64
	ctxErr error
}

type fakeCredit struct {
	mu      sync.Mutex
	addrs   []string
	down    map[string]bool
	read    ratelimit.Answer
	beyond  uint32
	answer  ratelimit.Answer
	fail    error
	reads   []string
	credits []creditCall
}

func (f *fakeCredit) Addresses(context.Context) ([]string, error) { return f.addrs, nil }

func (f *fakeCredit) Read(_ context.Context, addr, _ string, d ratelimit.Descriptor) (ratelimit.Answer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.reads = append(f.reads, addr)
	if f.down[addr] {
		return ratelimit.Answer{}, errors.New("connection refused")
	}

	if d.MonthlyLimit != nil && *d.MonthlyLimit == ratelimit.MaxUnits && f.beyond == 0 {
		return monthly(ratelimit.MaxUnits, 0, true), nil
	}

	if d.MonthlyLimit != nil && *d.MonthlyLimit == ratelimit.MaxUnits {
		return monthly(ratelimit.MaxUnits, ratelimit.MaxUnits-f.beyond, false), nil
	}

	return f.read, nil
}

func (f *fakeCredit) Credit(ctx context.Context, addr, domain string, d ratelimit.Descriptor, units uint64) (ratelimit.Answer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.credits = append(f.credits, creditCall{addr: addr, domain: domain, d: d, units: units, ctxErr: ctx.Err()})

	return f.answer, f.fail
}

type fakeLedger struct {
	pending   int64
	begun     *Raise
	finished  *Raise
	cause     error
	beginErr  error
	finishCtx error
	onBegin   func()
	repeated  *Raise
}

func (l *fakeLedger) BeginRaise(ctx context.Context, x Raise, read func(context.Context) (int64, error)) (Raise, error) {
	if l.repeated != nil && x.IdempotencyKey != "" {
		return *l.repeated, nil
	}

	if l.beginErr != nil {
		return Raise{}, l.beginErr
	}

	counter, err := read(ctx)
	if err != nil {
		return Raise{}, err
	}

	x.Counter = counter
	if x.Units, err = CreditOf(x.Requested, counter, l.pending); err != nil {
		return Raise{}, err
	}

	x.ID, x.State = 7, RaisePending
	l.begun = &x

	if l.onBegin != nil {
		l.onBegin()
	}

	return x, nil
}

func (l *fakeLedger) FinishRaise(ctx context.Context, x Raise, state RaiseState, remaining *int64, cause error) (Raise, error) {
	l.finishCtx = ctx.Err()
	x.State, x.Remaining = state, remaining

	if cause != nil {
		x.Error = cause.Error()
	}

	l.finished, l.cause = &x, cause

	return x, nil
}

func monthly(limit, remaining uint32, over bool) ratelimit.Answer {
	return ratelimit.Answer{Limit: &limit, Monthly: true, Remaining: remaining, OverLimit: over}
}

func TestCredit(t *testing.T) {
	t.Parallel()

	admin := identity.Actor{Name: "admin1", Subject: "sub-admin1"}

	tests := []struct {
		name          string
		read          ratelimit.Answer
		beyond        uint32
		limit         *uint32
		answer        ratelimit.Answer
		fail          error
		pending       int64
		requested     int64
		down          map[string]bool
		wantErr       error
		wantState     RaiseState
		wantUnits     int64
		wantCounter   int64
		wantRemaining int64
		wantAddr      string
	}{
		{
			name: "credits what was asked", read: monthly(10000, 2000, false), answer: monthly(10000, 5000, false),
			requested: 3000, wantState: RaiseApplied, wantUnits: 3000, wantCounter: 8000, wantRemaining: 5000, wantAddr: "10.0.0.1:8081",
		},
		{
			name: "caps at the counter", read: monthly(10000, 4000, false), answer: monthly(10000, 10000, false),
			requested: 9000, wantState: RaiseApplied, wantUnits: 6000, wantCounter: 6000, wantRemaining: 10000, wantAddr: "10.0.0.1:8081",
		},
		{
			name: "caps at a counter far above the limit", read: monthly(10000, 0, true), beyond: 35000, answer: monthly(10000, 10000, false),
			requested: 50000, wantState: RaiseApplied, wantUnits: 35000, wantCounter: 35000, wantRemaining: 10000, wantAddr: "10.0.0.1:8081",
		},
		{
			name: "refuses a counter answered from the local cache", read: monthly(10000, 0, true), requested: 100, wantErr: ErrCachedCounter,
		},
		{
			name: "takes the largest limit as the counter of a soft key above it", limit: new(uint32(ratelimit.MaxUnits)),
			answer: monthly(ratelimit.MaxUnits, 0, true), requested: 3000, wantState: RaiseApplied, wantUnits: 3000,
			wantCounter: ratelimit.MaxUnits, wantAddr: "10.0.0.1:8081",
		},
		{
			name: "reads a soft key below the largest limit", limit: new(uint32(ratelimit.MaxUnits)), beyond: 35000,
			answer: monthly(ratelimit.MaxUnits, ratelimit.MaxUnits-32000, false), requested: 3000, wantState: RaiseApplied,
			wantUnits: 3000, wantCounter: 35000, wantRemaining: ratelimit.MaxUnits - 32000, wantAddr: "10.0.0.1:8081",
		},
		{
			name: "subtracts credits still pending", read: monthly(10000, 2000, false), pending: 5000,
			answer: monthly(10000, 5000, false), requested: 9000, wantState: RaiseApplied, wantUnits: 3000, wantCounter: 8000,
			wantRemaining: 5000, wantAddr: "10.0.0.1:8081",
		},
		{
			name: "refuses an unused counter", read: monthly(10000, 10000, false), requested: 100, wantErr: ErrNothingToCredit,
		},
		{
			name: "refuses a counter without a limit", read: ratelimit.Answer{}, requested: 100, wantErr: ErrNoCounter,
		},
		{
			name: "refuses a limit that is not monthly", read: ratelimit.Answer{Limit: new(uint32(5))}, requested: 100, wantErr: ErrNoCounter,
		},
		{
			name: "reads and credits at the next replica", read: monthly(10000, 2000, false), answer: monthly(10000, 3000, false),
			requested: 1000, down: map[string]bool{"10.0.0.1:8081": true}, wantState: RaiseApplied, wantUnits: 1000,
			wantCounter: 8000, wantRemaining: 3000, wantAddr: "10.0.0.2:8081",
		},
		{
			name: "fails when no replica answers", read: monthly(10000, 2000, false), requested: 1000,
			down: map[string]bool{"10.0.0.1:8081": true, "10.0.0.2:8081": true}, wantErr: ErrUnavailable,
		},
		{
			name: "records a credit without an answer as unknown", read: monthly(10000, 2000, false), fail: errors.New("deadline exceeded"),
			requested: 1000, wantState: RaiseUnknown, wantUnits: 1000, wantCounter: 8000, wantAddr: "10.0.0.1:8081",
		},
		{
			name: "records a credit that matched no counter", read: monthly(10000, 2000, false), answer: ratelimit.Answer{},
			requested: 1000, wantState: RaiseFailed, wantUnits: 1000, wantCounter: 8000, wantAddr: "10.0.0.1:8081",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			svc := &fakeCredit{addrs: []string{"10.0.0.1:8081", "10.0.0.2:8081"}, down: tt.down, read: tt.read, beyond: tt.beyond, answer: tt.answer, fail: tt.fail}
			ledger := &fakeLedger{pending: tt.pending}
			c := Counter{
				Target: BudgetTarget([]string{"tier", "user"}, []string{"large", "alice"}), Domain: "budgets", Service: svc,
				Descriptor: ratelimit.Descriptor{Entries: []ratelimit.Entry{{Key: "tier", Value: "large"}, {Key: "user", Value: "alice"}}, MonthlyLimit: tt.limit},
			}

			got, err := Credit(t.Context(), ledger, c, RaiseInput{Gateway: "default", Month: "2026-12", Actor: admin, Units: tt.requested, Reason: "r", Now: inDecember}, time.Second)

			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) || ledger.begun != nil || len(svc.credits) != 0 {
					t.Fatalf("Credit() = %+v, %v; want %v and no credit", got, err, tt.wantErr)
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			checkRaise(t, got, tt.wantState, tt.wantUnits, tt.wantCounter, tt.wantRemaining)
			checkCredited(t, svc, c, tt.wantAddr, tt.wantUnits)
		})
	}
}

func checkRaise(t *testing.T, got Raise, state RaiseState, units, counter, remaining int64) {
	t.Helper()

	if got.State != state || got.Units != units || got.Counter != counter {
		t.Fatalf("Credit() = %+v", got)
	}

	if state == RaiseApplied && (got.Remaining == nil || *got.Remaining != remaining) {
		t.Fatalf("remaining = %v, want %d", got.Remaining, remaining)
	}
}

func checkCredited(t *testing.T, svc *fakeCredit, c Counter, addr string, units int64) {
	t.Helper()

	if len(svc.credits) != 1 || svc.credits[0].addr != addr || svc.credits[0].units != uint64(units) ||
		svc.credits[0].domain != "budgets" || !slices.Equal(svc.credits[0].d.Entries, c.Descriptor.Entries) {
		t.Fatalf("credits = %+v", svc.credits)
	}
}

func TestCredit_outlivesTheRequest(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	svc := &fakeCredit{addrs: []string{"10.0.0.1:8081"}, read: monthly(10000, 0, false), answer: monthly(10000, 5000, false)}
	ledger := &fakeLedger{onBegin: cancel}
	c := Counter{Target: KeyTarget("ci"), Domain: "budgets", Service: svc}

	got, err := Credit(ctx, ledger, c, RaiseInput{Gateway: "default", Month: "2026-12", Units: 5000, Reason: "r", Now: inDecember}, time.Minute)
	if err != nil || got.State != RaiseApplied {
		t.Fatalf("Credit() = %+v, %v", got, err)
	}

	if svc.credits[0].ctxErr != nil || ledger.finishCtx != nil {
		t.Fatalf("credit context %v, finish context %v; want both alive after the client went away", svc.credits[0].ctxErr, ledger.finishCtx)
	}
}

func inDecember() time.Time { return time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC) }

func TestCredit_monthChangedBeforeTheCredit(t *testing.T) {
	t.Parallel()

	svc := &fakeCredit{addrs: []string{"10.0.0.1:8081"}, read: monthly(10000, 0, false), answer: monthly(10000, 5000, false)}
	ledger := &fakeLedger{}
	c := Counter{Target: KeyTarget("ci"), Domain: "budgets", Service: svc}
	january := func() time.Time { return time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC) }

	got, err := Credit(t.Context(), ledger, c, RaiseInput{Gateway: "default", Month: "2026-12", Units: 5000, Reason: "r", Now: january}, time.Minute)
	if err != nil || got.State != RaiseFailed || !errors.Is(ledger.cause, ErrMonthChanged) || len(svc.credits) != 0 {
		t.Fatalf("Credit() = %+v, %v; credits %v; want failed without sending", got, err, svc.credits)
	}
}

func TestCredit_repeatedRaiseSendsNothing(t *testing.T) {
	t.Parallel()

	svc := &fakeCredit{addrs: []string{"10.0.0.1:8081"}, read: monthly(10000, 0, false)}
	ledger := &fakeLedger{repeated: &Raise{ID: 3, State: RaiseApplied, Units: 700, Repeated: true}}
	c := Counter{Target: KeyTarget("ci"), Domain: "budgets", Service: svc}

	got, err := Credit(t.Context(), ledger, c, RaiseInput{Gateway: "default", Month: "2026-12", Units: 5000, Reason: "r", IdempotencyKey: "k1", Now: inDecember}, time.Minute)
	if err != nil || got.ID != 3 || !got.Repeated || len(svc.credits) != 0 || ledger.finished != nil {
		t.Fatalf("Credit() = %+v, %v; credits %v", got, err, svc.credits)
	}
}

func TestCredit_readIsBounded(t *testing.T) {
	t.Parallel()

	svc := &fakeCredit{addrs: []string{"10.0.0.1:8081"}, read: monthly(10000, 0, false), answer: monthly(10000, 5000, false)}
	ledger := &fakeLedger{}
	c := Counter{Target: KeyTarget("ci"), Domain: "budgets", Service: deadlineCheck{fakeCredit: svc, t: t}}

	if _, err := Credit(t.Context(), ledger, c, RaiseInput{Gateway: "default", Month: "2026-12", Units: 5000, Reason: "r", Now: inDecember}, time.Minute); err != nil {
		t.Fatal(err)
	}
}

type deadlineCheck struct {
	*fakeCredit

	t *testing.T
}

func (d deadlineCheck) Read(ctx context.Context, addr, domain string, desc ratelimit.Descriptor) (ratelimit.Answer, error) {
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > AskWithin {
		d.t.Errorf("the read has no deadline within %s: %v %t", AskWithin, deadline, ok)
	}

	return d.fakeCredit.Read(ctx, addr, domain, desc)
}

func TestCreditOf(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                        string
		requested, counter, pending int64
		want                        int64
		wantErr                     bool
	}{
		{name: "less than the counter", requested: 100, counter: 500, want: 100},
		{name: "the whole counter", requested: 500, counter: 500, want: 500},
		{name: "capped", requested: 900, counter: 500, want: 500},
		{name: "capped by pending credits", requested: 900, counter: 500, pending: 300, want: 200},
		{name: "nothing used", requested: 1, counter: 0, wantErr: true},
		{name: "everything pending", requested: 1, counter: 500, pending: 500, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := CreditOf(tt.requested, tt.counter, tt.pending)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Fatalf("CreditOf(%d, %d, %d) = %d, %v", tt.requested, tt.counter, tt.pending, got, err)
			}
		})
	}
}

func TestStateAt(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		stored  RequestState
		month   string
		current string
		want    RequestState
	}{
		{name: "open this month", stored: RequestOpen, month: "2026-12", current: "2026-12", want: RequestOpen},
		{name: "open of a past month", stored: RequestOpen, month: "2026-11", current: "2026-12", want: RequestExpired},
		{name: "open of a past year", stored: RequestOpen, month: "2025-12", current: "2026-01", want: RequestExpired},
		{name: "granted of a past month", stored: RequestGranted, month: "2026-11", current: "2026-12", want: RequestGranted},
		{name: "declined of a past month", stored: RequestDeclined, month: "2026-11", current: "2026-12", want: RequestDeclined},
		{name: "no current month", stored: RequestOpen, month: "2026-11", want: RequestOpen},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := stateAt(tt.stored, tt.month, tt.current); got != tt.want {
				t.Fatalf("stateAt() = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestKeyCounter(t *testing.T) {
	t.Parallel()

	keyPolicy := map[string]any{"traffic": map[string]any{"rateLimit": map[string]any{"global": map[string]any{
		"backendRef": map[string]any{"kind": "Service", "name": "ratelimit", "namespace": "ai-gateway", "port": int64(8081)},
		"domain":     "agentgateway-portal",
		"descriptors": []any{map[string]any{
			"entries": []any{map[string]any{"name": "virtual_key", "expression": "apiKey.name"}}, "unit": "Tokens",
			"cost":          "int(math.round(llm.cost.total * 100000.0))",
			"limitOverride": `{"unit": "month", "requestsPerUnit": default(apiKey.budget_mode, "hard") == "hard" ? int(apiKey.monthly_budget_units) : 4294967295}`,
		}},
	}}}}
	people := global("agentgateway-portal", "ratelimit", descriptor("Tokens", "c", "", "tier", "user"))

	tests := []struct {
		name      string
		policies  policies
		key       KeyBudget
		wantLimit uint32
		wantErr   bool
	}{
		{
			name: "hard budget", policies: policies{"ai-keys/virtual-keys": keyPolicy, "ai-gateway/people": people},
			key: KeyBudget{Name: "ci", Units: 500000, Mode: budget.Hard}, wantLimit: 500000,
		},
		{
			name: "no mode is hard", policies: policies{"ai-keys/virtual-keys": keyPolicy, "ai-gateway/people": people},
			key: KeyBudget{Name: "ci", Units: 500000}, wantLimit: 500000,
		},
		{
			name: "throttled budget", policies: policies{"ai-keys/virtual-keys": keyPolicy, "ai-gateway/people": people},
			key: KeyBudget{Name: "ci", Units: 500000, Mode: budget.Throttle}, wantLimit: ratelimit.MaxUnits,
		},
		{
			name: "no key policy", policies: policies{"ai-gateway/people": people},
			key: KeyBudget{Name: "ci", Units: 500000}, wantErr: true,
		},
		{
			name: "a key policy without the key budget", policies: policies{"ai-keys/virtual-keys": people, "ai-gateway/people": people},
			key: KeyBudget{Name: "ci", Units: 500000}, wantErr: true,
		},
		{
			name: "no monthly budget", policies: policies{"ai-keys/virtual-keys": keyPolicy, "ai-gateway/people": people},
			key: KeyBudget{Name: "ci"}, wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := Settings{
				Gateway: "default", Policies: []PolicyRef{{Namespace: "ai-gateway", Name: "people"}}, Entries: mapping,
				KeyPolicy: PolicyRef{Namespace: "ai-keys", Name: "virtual-keys"}, UnitsPerCurrencyUnit: 100000,
				RateLimit: RateLimit{Address: "ratelimit-headless.ai-gateway.svc:8081"},
			}

			c, err := NewUsage(s, tt.policies, nil, nil, nil).KeyCounter(t.Context(), tt.key)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("KeyCounter() = %+v, want an error", c)
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			want := []ratelimit.Entry{{Key: "virtual_key", Value: "ci"}}
			if !slices.Equal(c.Descriptor.Entries, want) || c.Descriptor.MonthlyLimit == nil || *c.Descriptor.MonthlyLimit != tt.wantLimit ||
				c.Domain != "agentgateway-portal" || !c.Target.Equal(KeyTarget("ci")) {
				t.Fatalf("KeyCounter() = %+v", c)
			}

			if rc, ok := c.Service.(*ratelimit.Client); !ok || rc.Target != "ratelimit-headless.ai-gateway.svc:8081" {
				t.Fatalf("service = %+v, want the budgets' address for the same Service", c.Service)
			}
		})
	}
}

func TestBudgetCounter(t *testing.T) {
	t.Parallel()

	s := Settings{
		Gateway: "default", Policies: []PolicyRef{{Namespace: "ai-gateway", Name: "people"}}, Entries: mapping,
	}
	u := NewUsage(s, policies{"ai-gateway/people": global("budgets", "ratelimit", descriptor("Tokens", "c", "", "tier", "user"))}, nil, nil, nil)

	c, err := u.BudgetCounter(t.Context(), []string{"tier", "user"}, []string{"large", "alice"})
	if err != nil {
		t.Fatal(err)
	}

	want := []ratelimit.Entry{{Key: "tier", Value: "large"}, {Key: "user", Value: "alice"}}
	if !slices.Equal(c.Descriptor.Entries, want) || c.Descriptor.MonthlyLimit != nil || c.Domain != "budgets" {
		t.Fatalf("BudgetCounter() = %+v", c)
	}

	if rc, ok := c.Service.(*ratelimit.Client); !ok || rc.Target != "ratelimit.ai-gateway.svc:8081" {
		t.Fatalf("service = %+v", c.Service)
	}

	for name, values := range map[string][]string{
		"a value short": {"large"},
		"empty value":   {"large", ""},
		"wildcard":      {"large", "a*"},
	} {
		if _, err := u.BudgetCounter(t.Context(), []string{"tier", "user"}, values); err == nil {
			t.Errorf("%s: BudgetCounter() succeeded", name)
		}
	}

	if _, err := u.BudgetCounter(t.Context(), []string{"cost_center"}, []string{"CC-1"}); err == nil {
		t.Error("BudgetCounter() of an unknown descriptor succeeded")
	}
}
