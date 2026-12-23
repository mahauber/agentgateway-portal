//go:build integration

package budgets

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func adding(units, counter int64) CarrySizer {
	return func(context.Context, CarryState, func(context.Context) ([]Raised, error)) (CarrySize, error) {
		return CarrySize{Units: units, Counter: counter, Total: 1000 + units, Tiers: []string{"small"}}, nil
	}
}

func TestCarryOvers(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	s, log := NewCarryOvers(pool), NewAuditLog(pool)
	ctx := t.Context()
	x := CarryOver{Gateway: "default", Month: "2026-12", Descriptor: tierUser, Person: "sub-ada", Tier: "large"}

	begin := func(x CarryOver, units int64) (CarryOver, bool) {
		t.Helper()

		got, ok, err := s.Begin(ctx, x, adding(units, 7))
		if err != nil {
			t.Fatal(err)
		}

		got.Values, got.Reason = []string{x.Tier, x.Person}, "used in tier small"

		return got, ok
	}

	finish := func(x CarryOver, state RaiseState, cause error, want bool) {
		t.Helper()

		if ok, err := s.Finish(ctx, x, state, cause); err != nil || ok != want {
			t.Fatalf("Finish(%s) = %t, %v; want %t", state, ok, err, want)
		}
	}

	if _, ok := begin(x, 0); ok {
		t.Fatal("a carry-over of nothing began")
	}

	first, ok := begin(x, 400)
	if !ok || first.ID == 0 || first.State != RaisePending || first.Units != 400 || first.Counter != 7 {
		t.Fatalf("Begin() = %+v, %t", first, ok)
	}

	small := x
	small.Tier = "small"

	if _, ok := begin(small, 5); ok {
		t.Fatal("a second carry-over began beside a pending one")
	}

	finish(first, RaiseUnknown, errors.New("deadline exceeded"), true)

	if _, ok := begin(small, 5); ok {
		t.Fatal("a second carry-over began beside an unknown one")
	}

	for month, n := range map[string]int{"2026-12": 1, "2027-01": 0} {
		if open, err := s.Unsettled(ctx, "default", month, 0); err != nil || len(open) != n {
			t.Errorf("Unsettled(%s) = %+v, %v; want %d", month, open, err, n)
		}
	}

	if open, err := s.Unsettled(ctx, "default", "2026-12", time.Hour); err != nil || len(open) != 0 {
		t.Errorf("Unsettled(an hour ago) = %+v, %v", open, err)
	}

	finish(first, RaiseApplied, nil, true)
	finish(first, RaiseFailed, ErrNotTaken, false)

	back, ok := begin(small, -30)
	if !ok {
		t.Fatal("no carry-over after the settled one")
	}

	finish(back, RaiseApplied, nil, true)

	checkCarryState(t, s, x)
	checkCarried(t, s)
	checkCarryAudit(t, log)
	checkLost(t, s, log, x)

	late := x
	late.Month = "2026-11"

	if _, ok := begin(late, 5); !ok {
		t.Fatal("no carry-over of another month")
	}

	if open, err := s.Unsettled(ctx, "default", "2026-12", 0); err != nil || len(open) != 1 || open[0].Month != "2026-11" || open[0].Person != "sub-ada" {
		t.Errorf("Unsettled() = %+v, %v; want the one of November", open, err)
	}
}

func checkCarryState(t *testing.T, s *CarryOvers, x CarryOver) {
	t.Helper()

	states, err := s.States(t.Context(), "default", "2026-12")
	if err != nil || len(states) != 1 {
		t.Fatalf("States() = %+v, %v", states, err)
	}

	check := func(what string, st CarryState) {
		if len(st.Carried) != 2 || st.Carried["large"] != 400 || st.Carried["small"] != -30 || st.Total != 970 || len(st.Times) != 2 || !slices.Equal(st.Tiers, []string{"small"}) {
			t.Errorf("%s = %+v", what, st)
		}
	}

	check("the state of the person", states[carryKey(tierUser, "sub-ada")])

	if _, _, err := s.Begin(t.Context(), x, func(_ context.Context, st CarryState, _ func(context.Context) ([]Raised, error)) (CarrySize, error) {
		check("the state Begin gives", st)

		return CarrySize{}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func checkLost(t *testing.T, s *CarryOvers, log *AuditLog, x CarryOver) {
	t.Helper()

	x.Values = []string{x.Tier, x.Person}

	if _, ok, err := s.Begin(t.Context(), x, func(context.Context, CarryState, func(context.Context) ([]Raised, error)) (CarrySize, error) {
		return CarrySize{Units: -370, Counter: 3, Total: 3, Lost: true}, nil
	}); err != nil || ok {
		t.Fatalf("Begin() of a loss = %t, %v; want nothing to send", ok, err)
	}

	states, err := s.States(t.Context(), "default", "2026-12")
	if st := states[carryKey(tierUser, "sub-ada")]; err != nil || st.Carried["large"] != 30 || st.Total != 3 {
		t.Errorf("state after a loss = %+v, %v", st, err)
	}

	rows, err := log.List(t.Context(), AuditFilter{Gateway: "default", Kind: KindCarryOver})
	if err != nil || rows[0].Result != ResultFailed || *rows[0].Units != 0 || rows[0].Error != ErrCountersLost.Error() || len(rows[0].Values) != 2 {
		t.Errorf("audit row of a loss = %+v, %v", rows[0], err)
	}
}

func checkCarried(t *testing.T, s *CarryOvers) {
	t.Helper()

	for name, tt := range map[string]struct {
		month  string
		people []string
		want   int
	}{
		"everyone": {"2026-12", nil, 2}, "the person": {"2026-12", []string{"sub-ada", "sub-bob"}, 2},
		"another": {"2026-12", []string{"sub-bob"}, 0}, "another month": {"2026-11", nil, 0},
	} {
		if got, err := s.Carried(t.Context(), "default", tt.month, tt.people); err != nil || len(got) != tt.want {
			t.Errorf("Carried(%s) = %+v, %v; want %d", name, got, err, tt.want)
		}
	}
}

func checkCarryAudit(t *testing.T, log *AuditLog) {
	t.Helper()

	rows, err := log.List(t.Context(), AuditFilter{Gateway: "default", Kind: KindCarryOver})
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for _, r := range rows {
		got = append(got, r.Result)

		if r.Actor.Name != Portal.Name || r.TargetKind != TargetBudget || r.Reason != "used in tier small" || *r.PreviousUnits != 7 || len(r.Values) != 2 {
			t.Errorf("audit row = %+v", r)
		}
	}

	if !slices.Equal(got, []string{ResultDone, ResultDone, ResultUnknown}) || *rows[0].Units != -30 || *rows[1].Units != 400 {
		t.Errorf("results = %v", got)
	}
}

func TestCarryOvers_creditedSince(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	s, requests := NewCarryOvers(pool), NewRequests(pool)
	ctx := t.Context()
	admin := identity.Actor{Name: "admin1", Subject: "sub-admin1"}

	raise := func(tier string, units int64, state RaiseState) {
		t.Helper()

		r, err := requests.BeginRaise(ctx, Raise{
			Gateway: "default", Month: "2026-12", Actor: admin, Target: BudgetTarget(tierUser, []string{tier, "sub-ada"}), Requested: units, Reason: "r",
		}, counterAt(100_000))
		if err != nil {
			t.Fatal(err)
		}

		if state == RaisePending {
			return
		}

		if _, err := requests.FinishRaise(ctx, r, state, nil, nil); err != nil {
			t.Fatal(err)
		}
	}

	raise("large", 1, RaiseApplied)
	raise("large", 10, RaiseUnknown)

	x, _, err := s.Begin(ctx, CarryOver{Gateway: "default", Month: "2026-12", Descriptor: tierUser, Person: "sub-ada", Tier: "large"}, adding(5, 0))
	if err != nil {
		t.Fatal(err)
	}

	x.Values = []string{"large", "sub-ada"}

	raise("large", 100, RaiseApplied)
	raise("large", 1000, RaisePending)
	raise("large", 10_000, RaiseFailed)
	raise("small", 7, RaiseApplied)

	if applied, possible, err := s.CreditedSince(ctx, x); err != nil || applied != 100 || possible != 1110 {
		t.Errorf("CreditedSince() = %d, %d, %v; want 100, 1110 without the credit before it, the failed one and the other tier's", applied, possible, err)
	}
}

func poolOf(t *testing.T, conns int32) *pgxpool.Pool {
	t.Helper()

	cfg := freshPool(t).Config()
	cfg.MaxConns = conns

	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(pool.Close)

	return pool
}

func TestCarrier_smallPool(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		conns    int32
		gateways int
	}{{1, 1}, {1, 4}, {4, 4}} {
		t.Run(fmt.Sprintf("%d connections, %d gateways", tt.conns, tt.gateways), func(t *testing.T) {
			t.Parallel()

			const people = 40

			pool := poolOf(t, tt.conns)
			ledger, log := NewCarryOvers(pool), &tierLog{}

			for i := range people {
				log.call(fmt.Sprintf("sub-%d", i), "small")
				log.call(fmt.Sprintf("sub-%d", i), "large")
			}

			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()

			var wg sync.WaitGroup

			for g := range tt.gateways {
				store := newCounterStore()
				for i := range people {
					store.add("small", fmt.Sprintf("sub-%d", i), 100)
				}

				u := usageService(t, &fakeService{}).WithCarryOvers(ledger, store)
				u.settings.Gateway = fmt.Sprintf("gateway-%d", g)
				c := &Carrier{Usage: u, Journal: log, Ledger: ledger, Timeout: time.Minute, After: time.Hour, Logger: slog.New(slog.DiscardHandler)}

				wg.Go(func() {
					if err := c.RunOnce(ctx); err != nil {
						t.Error(err)
					}
				})
			}

			wg.Wait()

			var applied int
			if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM budget_carry_over WHERE state = 'applied'").Scan(&applied); err != nil || applied != people*tt.gateways {
				t.Errorf("%d carry-overs applied, %v; want %d", applied, err, people*tt.gateways)
			}
		})
	}
}

func TestCredit_smallPool(t *testing.T) {
	t.Parallel()

	requests := NewRequests(poolOf(t, 1))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	var wg sync.WaitGroup

	for i := range 8 {
		target := BudgetTarget(tierUser, []string{"small", fmt.Sprintf("sub-%d", i%2)})
		c := Counter{
			Target: target, Domain: "budgets", Descriptor: ratelimit.Descriptor{Entries: personTier("small", target.Values[1])},
			Service: &fakeCredit{addrs: []string{"10.0.0.1:8081"}, read: monthly(10000, 0, true), beyond: 35000, answer: monthly(10000, 5000, false)},
		}

		wg.Go(func() {
			x, err := Credit(ctx, requests, c, RaiseInput{
				Gateway: "default", Month: "2026-12", Actor: identity.Actor{Name: "admin1", Subject: "sub-admin1"}, Units: 100, Reason: "r", Now: inDecember,
			}, 10*time.Second)
			if err != nil || x.State != RaiseApplied {
				t.Errorf("Credit() = %+v, %v", x, err)
			}
		})
	}

	wg.Wait()
}

func TestCarrier_onPostgres(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	ledger, store, ctx := NewCarryOvers(pool), newCounterStore(), t.Context()
	j := journal.New(pool, journal.Retention{EventMonths: 1, DailyMonths: 13})
	now := december.Add(72 * time.Hour)

	if _, err := j.Maintain(ctx, now); err != nil {
		t.Fatal(err)
	}

	people := []string{"sub-a", "sub-b", "sub-c", "sub-d", "sub-e", "sub-f"}
	want := map[string]int64{}

	call := func(n int, tier string, units int64) {
		t.Helper()

		var batch []journal.Entry

		for _, p := range people {
			store.add(tier, p, units)
			want[p] += units
			batch = append(batch, journal.Entry{
				OccurredAt: now.Add(time.Duration(n) * time.Minute), RequestID: p, CallerKind: usage.Person, CallerID: p, Model: "low", RealModel: "low",
				CostEUR: "0.01", HTTPStatus: 200, Client: "c", Tier: tier,
			})
		}

		if _, err := j.Write(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}

	leaders := func() {
		t.Helper()

		var wg sync.WaitGroup

		for range 5 {
			u := usageService(t, &fakeService{}).WithCarryOvers(ledger, store)
			c := &Carrier{Usage: u, Journal: j, Ledger: ledger, Timeout: time.Minute, After: time.Hour, Logger: slog.New(slog.DiscardHandler)}

			wg.Go(func() {
				if err := c.RunOnce(ctx); err != nil {
					t.Error(err)
				}
			})
		}

		wg.Wait()
	}

	for i, step := range []struct {
		tier  string
		units int64
	}{{"small", 400}, {"large", 300}, {"small", 50}, {"large", 0}, {"small", 1}} {
		call(i, step.tier, step.units)
		leaders()

		for _, p := range people {
			if got := store.at(step.tier, p); got != want[p] {
				t.Fatalf("step %d: counter of %s for %s = %d, want %d", i, step.tier, p, got, want[p])
			}
		}
	}

	if n := len(store.writes); n != 3*len(people) {
		t.Errorf("%d debits for %d people, want one each for the 3 changes with use to move", n, len(people))
	}
}
