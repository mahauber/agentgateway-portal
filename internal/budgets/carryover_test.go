package budgets

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

type outcome int

const (
	withAnswer outcome = iota
	lostAfterwards
	lostBefore
)

type counterStore struct {
	mu       sync.Mutex
	counters map[string]int64
	limits   map[string]uint32
	next     outcome
	noLimit  bool
	cached   bool
	writes   []int64
	reads    int
}

func newCounterStore() *counterStore {
	return &counterStore{counters: map[string]int64{}, limits: map[string]uint32{"small": 500, "large": 2000, "huge": 10_000}}
}

func personTier(tier, person string) []ratelimit.Entry {
	return []ratelimit.Entry{{Key: "tier", Value: tier}, {Key: "user", Value: person}}
}

func (s *counterStore) at(tier, person string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.counters[counterKey(personTier(tier, person))]
}

func (s *counterStore) add(tier, person string, units int64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := counterKey(personTier(tier, person))
	s.counters[key] = max(s.counters[key]+units, 0)
}

func (s *counterStore) answer(d ratelimit.Descriptor) ratelimit.Answer {
	limit, ok := s.limits[d.Entries[0].Value]
	if d.MonthlyLimit != nil {
		limit, ok = *d.MonthlyLimit, true
	}

	if s.noLimit || !ok {
		return ratelimit.Answer{}
	}

	n := s.counters[counterKey(d.Entries)]
	if s.cached && n > int64(s.limits[d.Entries[0].Value]) {
		return ratelimit.Answer{Limit: &limit, Monthly: true, OverLimit: true}
	}

	return ratelimit.Answer{Limit: &limit, Monthly: true, Remaining: uint32(max(int64(limit)-n, 0)), OverLimit: n > int64(limit)}
}

func (s *counterStore) Addresses(context.Context) ([]string, error) {
	return []string{"10.0.0.1:8081"}, nil
}

func (s *counterStore) Read(_ context.Context, _, _ string, d ratelimit.Descriptor) (ratelimit.Answer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.answer(d), nil
}

func (s *counterStore) ReadMany(_ context.Context, _, _ string, descriptors []ratelimit.Descriptor) ([]ratelimit.Answer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.reads++

	out := make([]ratelimit.Answer, 0, len(descriptors))
	for _, d := range descriptors {
		out = append(out, s.answer(d))
	}

	return out, nil
}

func (s *counterStore) write(ctx context.Context, d ratelimit.Descriptor, units int64) (ratelimit.Answer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return ratelimit.Answer{}, err
	}

	how := s.next
	s.next = withAnswer

	if how == lostBefore {
		return ratelimit.Answer{}, errors.New("connection refused")
	}

	key := counterKey(d.Entries)
	s.counters[key] = max(s.counters[key]+units, 0)
	s.writes = append(s.writes, units)

	if how == lostAfterwards {
		return ratelimit.Answer{}, errors.New("deadline exceeded")
	}

	return s.answer(d), nil
}

func (s *counterStore) Debit(ctx context.Context, _, _ string, d ratelimit.Descriptor, units uint64) (ratelimit.Answer, error) {
	return s.write(ctx, d, int64(units))
}

func (s *counterStore) Credit(ctx context.Context, _, _ string, d ratelimit.Descriptor, units uint64) (ratelimit.Answer, error) {
	return s.write(ctx, d, -int64(units))
}

type raiseAt struct {
	Raised

	rows int
}

type memoryLedger struct {
	lock     sync.Mutex
	mu       sync.Mutex
	rows     []CarryOver
	outcomes []CarryOver
	raises   []raiseAt
	clock    func() time.Time
	deaf     bool
	begun    func()
}

func (l *memoryLedger) raise(tier, person string, applied, possible int64) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.raises = append(l.raises, raiseAt{Raised{Descriptor: tierUser, Values: []string{tier, person}, Applied: applied, Possible: possible}, len(l.rows)})
}

func (l *memoryLedger) Raised(context.Context, string, string) ([]Raised, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	out := make([]Raised, 0, len(l.raises))
	for _, r := range l.raises {
		out = append(out, r.Raised)
	}

	return out, nil
}

func (l *memoryLedger) states(gateway, month string) map[string]CarryState {
	var list []CarryOver

	for _, x := range l.rows {
		if x.State == RaiseFailed {
			x.Units = 0
		}

		if x.Gateway == gateway && x.Month == month && x.State != RaisePending && x.State != RaiseUnknown {
			list = append(list, x)
		}
	}

	return carryStates(list)
}

func (l *memoryLedger) States(_ context.Context, gateway, month string) (map[string]CarryState, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.states(gateway, month), nil
}

func (l *memoryLedger) Carried(context.Context, string, string, []string) ([]Carried, error) {
	return nil, errors.New("not used")
}

func (l *memoryLedger) Begin(ctx context.Context, x CarryOver, size CarrySizer) (CarryOver, bool, error) {
	x, ok, err := l.begin(ctx, x, size)
	if ok && l.begun != nil {
		l.begun()
	}

	return x, ok, err
}

func (l *memoryLedger) begin(ctx context.Context, x CarryOver, size CarrySizer) (CarryOver, bool, error) {
	l.lock.Lock()
	defer l.lock.Unlock()

	l.mu.Lock()
	st := l.states(x.Gateway, x.Month)[carryKey(x.Descriptor, x.Person)]
	open := l.open(x)
	l.mu.Unlock()

	if open {
		return x, false, nil
	}

	z, err := size(ctx, st, func(ctx context.Context) ([]Raised, error) { return l.Raised(ctx, x.Gateway, x.Month) })
	if err != nil || z.Units == 0 && !z.Lost {
		return x, false, err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	x.ID, x.State, x.Created = int64(len(l.rows)+1), RaisePending, l.clock()
	x.Units, x.Counter, x.Total, x.Tiers = z.Units, z.Counter, z.Total, z.Tiers

	if z.Lost {
		x.State = CarryLost
	}

	l.rows = append(l.rows, x)

	return x, !z.Lost, nil
}

func (l *memoryLedger) open(x CarryOver) bool {
	return slices.ContainsFunc(l.rows, func(r CarryOver) bool {
		return r.Person == x.Person && r.Month == x.Month && slices.Equal(r.Descriptor, x.Descriptor) && (r.State == RaisePending || r.State == RaiseUnknown)
	})
}

func (l *memoryLedger) Finish(_ context.Context, x CarryOver, state RaiseState, cause error) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.deaf {
		return false, errors.New("the portal stopped")
	}

	r := &l.rows[x.ID-1]
	if r.State != RaisePending && r.State != RaiseUnknown {
		return false, nil
	}

	r.State, x.State = state, state
	if cause != nil {
		x.Error = cause.Error()
	}

	l.outcomes = append(l.outcomes, x)

	return true, nil
}

func (l *memoryLedger) Unsettled(_ context.Context, _, month string, _ time.Duration) ([]CarryOver, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var out []CarryOver

	for _, x := range l.rows {
		if x.State == RaisePending && x.Month <= month || x.State == RaiseUnknown && x.Month == month {
			x.Values, x.Reason = nil, ""
			out = append(out, x)
		}
	}

	return out, nil
}

func (l *memoryLedger) CreditedSince(_ context.Context, x CarryOver) (applied, possible int64, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	for _, r := range l.raises {
		switch {
		case !slices.Equal(r.Values, x.Values):
		case r.rows >= int(x.ID):
			applied, possible = applied+r.Applied, possible+r.Possible
		default:
			possible += r.Possible - r.Applied
		}
	}

	return applied, possible, nil
}

type tierLog struct {
	mu      sync.Mutex
	changes map[string]*journal.TierChange
	asked   int
}

func (l *tierLog) call(person, tier string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.changes == nil {
		l.changes = map[string]*journal.TierChange{}
	}

	c := l.changes[person]
	if c == nil {
		c = &journal.TierChange{Caller: person}
		l.changes[person] = c
	}

	c.Tier = tier
	if !slices.Contains(c.Tiers, tier) {
		c.Tiers = append(c.Tiers, tier)
	}
}

func (l *tierLog) TierChanges(context.Context, string, time.Time) ([]journal.TierChange, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.asked++

	var out []journal.TierChange

	for _, c := range l.changes {
		if len(c.Tiers) > 1 {
			out = append(out, *c)
		}
	}

	slices.SortFunc(out, func(a, b journal.TierChange) int { return cmp.Compare(a.Caller, b.Caller) })

	return out, nil
}

type carryWorld struct {
	*Carrier

	store  *counterStore
	ledger *memoryLedger
	log    *tierLog
}

func newCarryWorld(t *testing.T) carryWorld {
	t.Helper()

	var ticks atomic.Int64

	clock := func() time.Time { return december.Add(72 * time.Hour).Add(time.Duration(ticks.Add(1))) }
	w := carryWorld{store: newCounterStore(), ledger: &memoryLedger{clock: clock}, log: &tierLog{}}
	u := usageService(t, &fakeService{}, amount(tierUser, []string{"huge"}, 100*unitsPerCurrencyUnit)).WithCarryOvers(w.ledger, w.store)
	w.Carrier = &Carrier{Usage: u, Journal: w.log, Ledger: w.ledger, Timeout: time.Minute, Logger: slog.New(slog.DiscardHandler)}

	return w
}

func (w carryWorld) run(t *testing.T) {
	t.Helper()

	if err := w.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (w carryWorld) call(tier string, units int64) {
	w.store.add(tier, "sub-ada", units)
	w.log.call("sub-ada", tier)
}

func (w carryWorld) credit(tier string, units int64) {
	w.store.add(tier, "sub-ada", -units)
	w.ledger.raise(tier, "sub-ada", units, units)
}

func (w carryWorld) loseCounters(tiers ...string) {
	w.store.mu.Lock()
	defer w.store.mu.Unlock()

	for _, tier := range tiers {
		delete(w.store.counters, counterKey(personTier(tier, "sub-ada")))
	}
}

func TestCarryOf(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		current           string
		counters, carried map[string]int64
		want              int64
	}{
		"nothing used yet":           {"large", map[string]int64{"small": 0}, nil, 0},
		"the first change":           {"large", map[string]int64{"small": 400}, nil, 400},
		"already carried":            {"large", map[string]int64{"small": 400}, map[string]int64{"large": 400}, 0},
		"back to the first":          {"small", map[string]int64{"large": 700}, map[string]int64{"large": 400}, 300},
		"back again":                 {"large", map[string]int64{"small": 900}, map[string]int64{"large": 400, "small": 300}, 200},
		"three tiers":                {"huge", map[string]int64{"small": 400, "large": 700}, map[string]int64{"large": 400}, 700},
		"a credit in the old tier":   {"large", map[string]int64{"small": 100}, map[string]int64{"large": 400}, -300},
		"a credit of what came over": {"small", map[string]int64{"large": 0}, map[string]int64{"large": 400}, -400},
		"its own counter in the map": {"large", map[string]int64{"small": 400, "large": 50}, map[string]int64{"large": 100}, 300},
	} {
		if got := CarryOf(tt.current, tt.counters, tt.carried); got != tt.want {
			t.Errorf("%s: CarryOf() = %d, want %d", name, got, tt.want)
		}
	}
}

type carryStep struct {
	tier   string
	use    int64
	credit int64
	want   int64
}

func TestCarrier_oneBudgetAMonth(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		steps  []carryStep
		writes []int64
	}{
		"one tier": {
			steps: []carryStep{{tier: "small", use: 400, want: 400}, {tier: "small", use: 50, want: 450}},
		},
		"up": {
			steps:  []carryStep{{tier: "small", use: 400, want: 400}, {tier: "large", use: 10, want: 410}, {tier: "large", use: 10, want: 420}},
			writes: []int64{400},
		},
		"down below what was used, far above the limit": {
			steps:  []carryStep{{tier: "large", use: 1900, want: 1900}, {tier: "small", use: 10, want: 1910}},
			writes: []int64{1900},
		},
		"there and back and there again": {
			steps: []carryStep{
				{tier: "small", use: 400, want: 400},
				{tier: "large", use: 300, want: 700},
				{tier: "small", use: 200, want: 900},
				{tier: "large", use: 100, want: 1000},
				{tier: "small", use: 1, want: 1001},
			},
			writes: []int64{400, 300, 200, 100},
		},
		"over the limit and back": {
			steps: []carryStep{
				{tier: "large", use: 1500, want: 1500}, {tier: "small", use: 30, want: 1530}, {tier: "large", use: 70, want: 1600},
			},
			writes: []int64{1500, 30},
		},
		"three tiers": {
			steps: []carryStep{
				{tier: "small", use: 100, want: 100},
				{tier: "large", use: 200, want: 300},
				{tier: "huge", use: 300, want: 600},
				{tier: "small", use: 5, want: 605},
				{tier: "huge", use: 1, want: 606},
			},
			writes: []int64{100, 300, 500, 5},
		},
		"back without use in between": {
			steps: []carryStep{{tier: "small", use: 400, want: 400}, {tier: "large", want: 400}, {tier: "small", want: 400}, {tier: "large", want: 400}},
			writes: []int64{
				400,
			},
		},
		"a credit before the change stays": {
			steps:  []carryStep{{tier: "small", use: 500, want: 500}, {tier: "small", credit: 200, want: 300}, {tier: "large", use: 10, want: 310}},
			writes: []int64{300},
		},
		"a credit in the new tier stays on the way back": {
			steps: []carryStep{
				{tier: "small", use: 400, want: 400},
				{tier: "large", use: 100, want: 500},
				{tier: "large", credit: 450, want: 50},
				{tier: "small", use: 5, want: 55},
				{tier: "large", use: 5, want: 60},
			},
			writes: []int64{400, -350, 5},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newCarryWorld(t)

			for i, s := range tt.steps {
				w.call(s.tier, s.use)

				if s.credit > 0 {
					w.credit(s.tier, s.credit)
				}

				w.run(t)
				w.run(t)

				if got := w.store.at(s.tier, "sub-ada"); got != s.want {
					t.Errorf("step %d: the counter of %s = %d, want %d", i+1, s.tier, got, s.want)
				}
			}

			if !slices.Equal(w.store.writes, tt.writes) {
				t.Errorf("carried over %v, want %v", w.store.writes, tt.writes)
			}
		})
	}
}

func TestCarrier_creditOnTheTierLeft(t *testing.T) {
	t.Parallel()

	w := newCarryWorld(t)
	w.call("small", 500)
	w.call("large", 20)
	w.run(t)

	w.credit("small", 300)
	w.run(t)

	if got := w.store.at("large", "sub-ada"); got != 220 {
		t.Errorf("counter of large = %d, want 220: the grant of a request made before the change", got)
	}

	last := w.ledger.outcomes[len(w.ledger.outcomes)-1]
	if last.Units != -300 || last.Reason != "credited in tier small, counts in tier large too" {
		t.Errorf("last carry-over = %+v", last)
	}
}

func TestCarrier_tierWhoseAmountWasRemoved(t *testing.T) {
	t.Parallel()

	w := newCarryWorld(t)
	w.call("trial", 70)
	w.call("large", 20)
	w.run(t)

	if got := w.store.at("large", "sub-ada"); got != 90 {
		t.Errorf("counter of large = %d, want 90 with the use of a tier that has no amount any more", got)
	}
}

func TestCarrier_amountRemovedAfterACarryOver(t *testing.T) {
	t.Parallel()

	w := newCarryWorld(t)
	w.store.add("huge", "sub-ada", 300)
	w.call("small", 100)
	w.call("large", 20)
	w.run(t)

	w.Usage = usageService(t, &fakeService{}).WithCarryOvers(w.ledger, w.store)
	delete(w.store.limits, "huge")
	w.run(t)

	w.call("small", 5)
	w.run(t)

	if got := w.store.at("small", "sub-ada"); got != 425 {
		t.Errorf("counter of small = %d, want 425 with the 300 of a tier that has no amount any more", got)
	}

	if slices.ContainsFunc(w.ledger.rows, func(x CarryOver) bool { return x.State == CarryLost }) {
		t.Errorf("carry-overs = %+v, want no loss", w.ledger.rows)
	}
}

func TestCarrier_domainNotLoaded(t *testing.T) {
	t.Parallel()

	w := newCarryWorld(t)
	w.call("small", 100)
	w.call("large", 20)
	w.store.noLimit = true

	if err := w.RunOnce(t.Context()); !errors.Is(err, ErrNoCounter) || len(w.ledger.rows) != 0 {
		t.Errorf("RunOnce() = %v with %d carry-overs, want ErrNoCounter and none", err, len(w.ledger.rows))
	}
}

func TestCarrier_lateUseOfTheTierLeft(t *testing.T) {
	t.Parallel()

	w := newCarryWorld(t)
	w.call("small", 100)
	w.call("large", 20)
	w.run(t)

	w.store.add("small", "sub-ada", 40)
	w.run(t)

	if got := w.store.at("large", "sub-ada"); got != 160 {
		t.Errorf("counter of large = %d, want 160 with the call that ended after the change", got)
	}
}

func TestCarrier_withoutAnAnswer(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		how      outcome
		stopped  bool
		between  int64
		credited int64
		unknown  int64
		want     int64
		states   []RaiseState
	}{
		"it was taken":                            {how: lostAfterwards, want: 400, states: []RaiseState{RaiseUnknown, RaiseApplied}},
		"it was not taken":                        {how: lostBefore, want: 400, states: []RaiseState{RaiseUnknown, RaiseFailed, RaiseApplied}},
		"stopped after it was taken":              {stopped: true, want: 400, states: []RaiseState{RaiseApplied}},
		"stopped before it was sent":              {how: lostBefore, stopped: true, want: 400, states: []RaiseState{RaiseFailed, RaiseApplied}},
		"taken, then calls":                       {how: lostAfterwards, between: 90, want: 490, states: []RaiseState{RaiseUnknown, RaiseApplied}},
		"not taken, calls below it":               {how: lostBefore, between: 90, want: 490, states: []RaiseState{RaiseUnknown, RaiseFailed, RaiseApplied}},
		"not taken, calls beyond it: left out":    {how: lostBefore, between: 700, want: 700, states: []RaiseState{RaiseUnknown, RaiseApplied}},
		"taken, then credited: not debited again": {how: lostAfterwards, credited: 350, want: 50, states: []RaiseState{RaiseUnknown, RaiseApplied}},
		"not taken, beside a credit in doubt":     {how: lostBefore, unknown: 100, want: 400, states: []RaiseState{RaiseUnknown, RaiseFailed, RaiseApplied}},
		"stopped, taken and credited in full":     {stopped: true, credited: 400, want: 0, states: []RaiseState{RaiseApplied}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newCarryWorld(t)
			w.call("small", 400)
			w.log.call("sub-ada", "large")

			w.store.next, w.ledger.deaf = tt.how, tt.stopped
			_ = w.RunOnce(t.Context())
			w.ledger.deaf = false

			w.store.add("large", "sub-ada", tt.between)

			if tt.credited > 0 {
				w.credit("large", tt.credited)
			}

			if tt.unknown > 0 {
				w.ledger.raise("large", "sub-ada", 0, tt.unknown)
			}

			for range 4 {
				w.run(t)
			}

			if got := w.store.at("large", "sub-ada"); got != tt.want {
				t.Errorf("counter of large = %d, want %d", got, tt.want)
			}

			var states []RaiseState
			for _, x := range w.ledger.outcomes {
				states = append(states, x.State)

				if !slices.Equal(x.Values, []string{"large", "sub-ada"}) || x.Reason == "" {
					t.Errorf("outcome = %+v, want its values and a reason", x)
				}
			}

			if !slices.Equal(states, tt.states) {
				t.Errorf("outcomes = %v, want %v", states, tt.states)
			}
		})
	}
}

func TestCarrier_random(t *testing.T) {
	t.Parallel()

	for seed := range uint64(300) {
		rnd := rand.New(rand.NewPCG(seed, 1))
		w := newCarryWorld(t)
		tiers := []string{"small", "large", "huge"}
		current, total := "small", int64(0)

		var trace []string

		settled := func() {
			for range 4 {
				w.run(t)
			}
		}

		for range 40 {
			switch rnd.IntN(10) {
			case 0, 1:
				current = tiers[rnd.IntN(len(tiers))]
				w.log.call("sub-ada", current)
				trace = append(trace, "to "+current)
			case 2, 3, 4:
				n := rnd.Int64N(400)
				w.call(current, n)
				total += n
				trace = append(trace, fmt.Sprintf("%s +%d", current, n))
			case 5, 6:
				tier := tiers[rnd.IntN(len(tiers))]
				n := min(rnd.Int64N(300), w.store.at(tier, "sub-ada"))
				w.credit(tier, n)

				total -= n
				trace = append(trace, fmt.Sprintf("%s credited %d", tier, n))
			case 7:
				if rnd.IntN(4) > 0 {
					continue
				}

				settled()
				w.loseCounters(tiers...)
				settled()

				total = 0

				trace = append(trace, "counters lost")
			default:
				w.store.next = outcome(rnd.IntN(3))
				trace = append(trace, fmt.Sprintf("run %d", w.store.next))
				w.run(t)
				w.store.next = withAnswer

				settled()
			}
		}

		settled()

		if got := w.store.at(current, "sub-ada"); got != max(total, 0) {
			t.Fatalf("seed %d: the counter of %s = %d, want %d after %v", seed, current, got, total, trace)
		}
	}
}

func TestCarrier_leavesAlone(t *testing.T) {
	t.Parallel()

	day := func(n int) time.Time { return december.AddDate(0, 0, n) }

	for name, tt := range map[string]struct {
		now     time.Time
		prepare func(w carryWorld)
		asked   int
	}{
		"a person of one tier":          {now: day(3), prepare: func(w carryWorld) { w.call("small", 10) }, asked: 1},
		"the first minutes of a month":  {now: december.Add(time.Minute), prepare: func(w carryWorld) { w.call("small", 10); w.call("large", 0) }},
		"the last minutes of a month":   {now: december.AddDate(0, 1, 0).Add(-time.Minute), prepare: func(w carryWorld) { w.call("small", 10); w.call("large", 0) }},
		"a tier without an amount":      {now: day(3), prepare: func(w carryWorld) { w.call("small", 10); w.call("unknown", 0) }, asked: 1},
		"a change without use to move":  {now: day(3), prepare: func(w carryWorld) { w.call("small", 0); w.call("large", 10) }, asked: 1},
		"one already pending elsewhere": {now: day(3), prepare: pendingElsewhere, asked: 1},
		"calls without the attribute":   {now: day(3), prepare: func(w carryWorld) { w.store.add("small", "sub-ada", 10) }, asked: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newCarryWorld(t)
			w.Usage.now = func() time.Time { return tt.now }
			tt.prepare(w)
			w.run(t)

			if len(w.store.writes) != 0 || w.log.asked != tt.asked {
				t.Errorf("wrote %v, asked the journal %d times, want nothing written and %d", w.store.writes, w.log.asked, tt.asked)
			}
		})
	}
}

func pendingElsewhere(w carryWorld) {
	w.call("small", 10)
	w.call("large", 0)
	w.Ledger = hiding{w.ledger}
	w.ledger.rows = []CarryOver{{ID: 1, Gateway: "default", Month: "2026-12", Descriptor: tierUser, Person: "sub-ada", Tier: "large", Units: 10, State: RaisePending}}
}

type hiding struct{ *memoryLedger }

func (hiding) Unsettled(context.Context, string, string, time.Duration) ([]CarryOver, error) {
	return nil, nil
}

func TestCarrier_monthEndsBeforeTheDebit(t *testing.T) {
	t.Parallel()

	w := newCarryWorld(t)
	w.call("small", 10)
	w.call("large", 0)

	now := december.AddDate(0, 0, 3)
	w.Usage.now = func() time.Time { return now }
	w.ledger.begun = func() { now = december.AddDate(0, 1, 0).Add(time.Hour) }
	w.run(t)

	if len(w.store.writes) != 0 || w.ledger.rows[0].State != RaiseFailed {
		t.Fatalf("wrote %v, state %s; want nothing sent into the next month", w.store.writes, w.ledger.rows[0].State)
	}
}

func TestCarrier_wokenTooLate(t *testing.T) {
	t.Parallel()

	w := newCarryWorld(t)
	w.Timeout = 20 * time.Millisecond
	w.call("small", 100)
	w.call("large", 0)
	w.ledger.begun = func() { time.Sleep(60 * time.Millisecond) }
	_ = w.RunOnce(t.Context())

	if len(w.store.writes) != 0 {
		t.Errorf("sent %v after the time in which another leader waits", w.store.writes)
	}
}

func TestCarrier_Start(t *testing.T) {
	t.Parallel()

	w := newCarryWorld(t)
	c := NewCarrier(w.Usage, w.log, w.ledger, w.Logger)

	if c.After <= c.Timeout || c.PerHour <= 0 {
		t.Errorf("NewCarrier() = %+v, want After beyond Timeout and a limit per hour", c)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := c.Start(ctx); err != nil {
		t.Errorf("Start() = %v", err)
	}

	c.After = c.Timeout
	if err := c.Start(ctx); err == nil {
		t.Error("Start() took an After no longer than Timeout")
	}
}

func TestCarrier_clampsACreditAtTheCounter(t *testing.T) {
	t.Parallel()

	w := newCarryWorld(t)
	w.call("small", 500)
	w.call("large", 100)
	w.run(t)

	w.credit("small", 300)
	w.credit("large", 580)
	w.run(t)

	if last := w.ledger.rows[len(w.ledger.rows)-1]; last.Units != -20 || w.store.at("large", "sub-ada") != 0 {
		t.Errorf("carried over %d onto a counter of 20, which stands at %d", last.Units, w.store.at("large", "sub-ada"))
	}

	w.call("large", 100)
	w.run(t)

	if got := w.store.at("large", "sub-ada"); got != 0 {
		t.Errorf("counter of large = %d, want 0: 880 credited of 700 used", got)
	}
}

func TestCarrier_countersLost(t *testing.T) {
	t.Parallel()

	for name, lost := range map[string][]string{
		"all": {"small", "large"}, "of the current tier": {"small"}, "of the tier left": {"large"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newCarryWorld(t)
			w.call("small", 400)
			w.call("large", 1500)
			w.run(t)
			w.call("small", 10)
			w.run(t)

			writes := len(w.store.writes)
			w.loseCounters(lost...)

			before := w.store.at("small", "sub-ada")

			for range 8 {
				w.call("small", 50)
				w.run(t)
			}

			if got := w.store.at("small", "sub-ada"); got != before+400 || len(w.store.writes) != writes {
				t.Errorf("counter of small = %d, want %d; %v written after the loss", got, before+400, w.store.writes[writes:])
			}

			rows := slices.DeleteFunc(slices.Clone(w.ledger.rows), func(x CarryOver) bool { return x.State != CarryLost })
			if len(rows) != 1 {
				t.Errorf("%d losses recorded, want one", len(rows))
			}

			whole := w.store.at("small", "sub-ada")
			w.call("large", 5)
			w.run(t)

			if got := w.store.at("large", "sub-ada"); got != whole+5 {
				t.Errorf("counter of large after the next change = %d, want %d", got, whole+5)
			}
		})
	}
}

func TestCarrier_creditWithoutAnAnswer(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		how               outcome
		calls             int64
		elsewhere         bool
		credited, unknown int64
		want              int64
		states            []RaiseState
	}{
		"taken, calls hide it":                    {how: lostAfterwards, calls: 360, want: 410, states: []RaiseState{RaiseApplied}},
		"taken, nothing since":                    {how: lostAfterwards, want: 50, states: []RaiseState{RaiseApplied}},
		"taken, fewer calls than it":              {how: lostAfterwards, calls: 100, want: 150, states: []RaiseState{RaiseApplied}},
		"taken, credited since":                   {how: lostAfterwards, credited: 50, want: 0, states: []RaiseState{RaiseApplied}},
		"taken, beside a credit in doubt of it":   {how: lostAfterwards, unknown: 350, want: 50, states: []RaiseState{RaiseApplied}},
		"not taken, nothing since":                {how: lostBefore, want: 50, states: []RaiseState{RaiseFailed, RaiseApplied}},
		"not taken, a call in the other tier":     {how: lostBefore, elsewhere: true, want: 51, states: []RaiseState{RaiseFailed, RaiseApplied}},
		"not taken, credited since":               {how: lostBefore, credited: 50, want: 0, states: []RaiseState{RaiseFailed, RaiseApplied}},
		"not taken, beside a credit in doubt":     {how: lostBefore, unknown: 350, want: 50, states: []RaiseState{RaiseFailed, RaiseApplied}},
		"not taken, calls since: the credit goes": {how: lostBefore, calls: 360, want: 760, states: []RaiseState{RaiseApplied}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := newCarryWorld(t)
			w.call("small", 400)
			w.call("large", 100)
			w.run(t)
			w.credit("large", 450)
			w.call("small", 0)

			w.store.next = tt.how
			_ = w.RunOnce(t.Context())

			w.store.add("small", "sub-ada", tt.calls)

			if tt.elsewhere {
				w.call("large", 1)
				w.call("small", 0)
			}

			if tt.credited > 0 {
				w.credit("small", tt.credited)
			}

			if tt.unknown > 0 {
				w.ledger.raise("small", "sub-ada", 0, tt.unknown)
			}

			for range 4 {
				w.run(t)
			}

			if got := w.store.at("small", "sub-ada"); got != tt.want {
				t.Errorf("counter of small = %d, want %d", got, tt.want)
			}

			var states []RaiseState
			for _, x := range w.ledger.outcomes[2:] {
				states = append(states, x.State)
			}

			if !slices.Equal(states, tt.states) {
				t.Errorf("outcomes after the unknown one = %v, want %v", states, tt.states)
			}
		})
	}
}

func TestCarrier_cachedCounter(t *testing.T) {
	t.Parallel()

	w := newCarryWorld(t)
	w.call("small", 510)
	w.call("large", 0)
	w.store.cached = true

	if err := w.RunOnce(t.Context()); !errors.Is(err, ErrCachedCounter) || len(w.store.writes) != 0 {
		t.Errorf("RunOnce() = %v, wrote %v; want ErrCachedCounter and nothing written", err, w.store.writes)
	}
}

func TestCarrier_twoRulesForTheTier(t *testing.T) {
	t.Parallel()

	w := newCarryWorld(t)
	w.PerHour = 4
	now := december.Add(72 * time.Hour)
	w.Usage.now = func() time.Time { return now }
	w.ledger.clock = w.Usage.now

	for i := range 240 {
		w.call([]string{"small", "large"}[i%2], 1)
		w.run(t)

		now = now.Add(15 * time.Second)
	}

	if n := len(w.ledger.outcomes); n != 4 {
		t.Errorf("%d carry-overs in an hour, want 4", n)
	}

	w.call("small", 0)

	now = now.Add(time.Hour)

	w.run(t)

	if got := w.store.at("small", "sub-ada"); got != 240 {
		t.Errorf("counter of small = %d, want all 240 after the pause", got)
	}
}

func TestCarrier_backInAUsedUpTier(t *testing.T) {
	t.Parallel()

	w := newCarryWorld(t)
	w.PerHour = 4
	w.call("small", 510)
	w.call("large", 100)
	w.run(t)

	w.log.call("sub-ada", "small")
	w.run(t)

	if got := w.store.at("small", "sub-ada"); got != 610 {
		t.Fatalf("counter of small = %d, want 610 after a refused call there", got)
	}

	w.credit("small", 200)
	w.run(t)

	if got := w.store.at("small", "sub-ada"); got != 410 {
		t.Errorf("counter of small = %d, want 410, below its 500, after a raise", got)
	}
}

func TestCarrier_pastMonthLeftPending(t *testing.T) {
	t.Parallel()

	w := newCarryWorld(t)
	w.ledger.rows = []CarryOver{{ID: 1, Gateway: "default", Month: "2026-11", Descriptor: tierUser, Person: "sub-ada", Tier: "large", Units: 10, State: RaisePending}}
	w.run(t)

	if w.ledger.rows[0].State != RaiseUnknown || w.store.reads != 0 {
		t.Fatalf("state = %s after %d reads, want unknown without a read of this month's counter", w.ledger.rows[0].State, w.store.reads)
	}
}

func TestCarrier_twoLeaders(t *testing.T) {
	t.Parallel()

	w := newCarryWorld(t)

	for i := range 20 {
		person := fmt.Sprintf("sub-%d", i)
		w.store.add("small", person, 100)
		w.log.call(person, "small")
		w.log.call(person, "large")
	}

	var wg sync.WaitGroup

	for range 4 {
		wg.Go(func() {
			if err := w.RunOnce(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()

	for i := range 20 {
		if got := w.store.at("large", fmt.Sprintf("sub-%d", i)); got != 100 {
			t.Errorf("counter of sub-%d = %d, want 100 once", i, got)
		}
	}
}

func TestDiscovery_PerTier(t *testing.T) {
	t.Parallel()

	dim := func(fields ...Entry) Dimension { return Dimension{Entries: fields} }
	tier, user := Entry{Name: "tier", Field: Tier}, Entry{Name: "user", Field: Caller}
	org := Entry{Name: "org", Field: Organisation, Value: "all"}

	for name, tt := range map[string]struct {
		dims []Dimension
		want []string
	}{
		"tier and person":             {[]Dimension{dim(tier, user), dim(user), dim(tier)}, []string{"tier/user"}},
		"a fixed value beside them":   {[]Dimension{dim(org, tier, user)}, []string{"org/tier/user"}},
		"two budgets of one tier":     {[]Dimension{dim(tier, user), dim(org, tier, user)}, []string{"tier/user", "org/tier/user"}},
		"a cost centre beside them":   {[]Dimension{dim(tier, Entry{Name: "cc", Field: CostCenter}, user)}, nil},
		"an entry nobody mapped":      {[]Dimension{dim(tier, Entry{Name: "x"}, user)}, nil},
		"tiers under two entry names": {[]Dimension{dim(tier, user), dim(Entry{Name: "image_tier", Field: Tier}, user)}, nil},
		"an entry without its value":  {[]Dimension{dim(Entry{Name: "org", Field: Organisation}, tier, user)}, nil},
	} {
		var got []string
		for _, d := range (Discovery{Dimensions: tt.dims}).PerTier() {
			got = append(got, d.ID())
		}

		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: PerTier() = %v, want %v", name, got, tt.want)
		}
	}
}
