//go:build integration

package journal

import (
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func personAt(at time.Time, id, caller, cc, tier, model, cost string) Entry {
	e := entryAt(at, id, caller, model, cost)
	e.CallerKind, e.CostCenter, e.BudgetTier = usage.Person, cc, tier

	return e
}

func TestBudgetQueries(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)

	nov := time.Date(2026, time.November, 3, 9, 0, 0, 0, time.UTC)
	oct := time.Date(2026, time.October, 20, 9, 0, 0, 0, time.UTC)

	other := personAt(nov, "g", "sub-ada", "CC-1", "small", "low", "9")
	other.Gateway = "other"

	if _, err := j.Write(ctx, []Entry{
		personAt(oct, "a", "sub-ada", "CC-9", "large", "low", "4"),
		personAt(nov, "b", "sub-ada", "CC-1", "small", "low", "0.25"),
		personAt(nov.Add(time.Hour), "c", "sub-ada", "CC-2", "", "high", "0.5"),
		personAt(nov.Add(2*time.Hour), "d", "sub-ada", "CC-1", "large", "low", "0.125"),
		personAt(nov.Add(time.Minute), "e", "sub-bob", "CC-1", "", "low", "1"),
		other,
	}); err != nil {
		t.Fatal(err)
	}

	if got := scalar[string](t, pool, `SELECT string_agg(coalesce(budget_tier, '-'), ' ' ORDER BY request_id) FROM journal_event`); got != "large small - large - small" {
		t.Fatalf("budget_tier = %q", got)
	}

	facts, err := j.CallerFacts(ctx, "default", nov, []string{"sub-ada", "sub-bob", "sub-none"})
	if err != nil {
		t.Fatal(err)
	}

	if facts["sub-ada"] != (CallerFacts{CostCenter: "CC-1", Tier: "large"}) || facts["sub-bob"] != (CallerFacts{CostCenter: "CC-1"}) || facts["sub-none"] != (CallerFacts{}) {
		t.Fatalf("CallerFacts() = %+v", facts)
	}

	spend, err := j.BudgetSpend(ctx, "default", nov, []SpendFilter{
		{Caller: "sub-ada"},
		{Caller: "sub-ada", CostCenter: "CC-1"},
		{CostCenter: "CC-1"},
		{Model: "high"},
		{Caller: "sub-none"},
		{Caller: "sub-bob"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := []Spend{
		{Cost: units(t, "0.875"), LastCall: nov.Add(2 * time.Hour)},
		{Cost: units(t, "0.375"), LastCall: nov.Add(2 * time.Hour)},
		{Cost: units(t, "1.375"), LastCall: nov.Add(2 * time.Hour)},
		{Cost: units(t, "0.5"), LastCall: nov.Add(time.Hour)},
		{},
		{Cost: units(t, "1"), LastCall: nov.Add(time.Minute)},
	}

	for i := range want {
		if spend[i] != want[i] {
			t.Errorf("BudgetSpend()[%d] = %+v, want %+v", i, spend[i], want[i])
		}
	}
}

func units(t *testing.T, euro string) money.Units {
	t.Helper()

	u, err := money.Parse(euro)
	if err != nil {
		t.Fatal(err)
	}

	return u
}
