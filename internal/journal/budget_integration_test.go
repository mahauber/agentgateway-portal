//go:build integration

package journal

import (
	"slices"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func TestCallerFacts(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	j, _ := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)

	nov := time.Date(2026, time.November, 3, 9, 0, 0, 0, time.UTC)
	oct := time.Date(2026, time.October, 20, 9, 0, 0, 0, time.UTC)
	person := func(at time.Time, id, caller, cc string) Entry {
		e := entryAt(at, id, caller, "low", "0.5")
		e.CallerKind, e.CostCenter = usage.Person, cc

		return e
	}

	other := person(nov.Add(3*time.Hour), "g", "sub-ada", "CC-7")
	other.Gateway = "other"

	if _, err := j.Write(ctx, []Entry{
		person(oct, "a", "sub-ada", "CC-9"),
		person(nov, "b", "sub-ada", "CC-1"),
		person(nov.Add(2*time.Hour), "c", "sub-ada", "CC-2"),
		person(nov.Add(time.Minute), "d", "sub-bob", "CC-1"),
		other,
	}); err != nil {
		t.Fatal(err)
	}

	facts, err := j.CallerFacts(ctx, "default", nov, []string{"sub-ada", "sub-bob", "sub-none"})
	if err != nil {
		t.Fatal(err)
	}

	if facts["sub-ada"].CostCenter != "CC-2" || facts["sub-bob"].CostCenter != "CC-1" || facts["sub-none"].CostCenter != "" {
		t.Fatalf("CallerFacts() = %+v", facts)
	}
}

func TestMonthValues(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	j, _ := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)

	nov := time.Date(2026, time.November, 3, 9, 0, 0, 0, time.UTC)
	call := func(at time.Time, id, model, cc, gateway string) Entry {
		e := entryAt(at, id, "sub-ada", model, "0.5")
		e.CallerKind, e.CostCenter, e.Gateway = usage.Person, cc, gateway

		return e
	}

	if _, err := j.Write(ctx, []Entry{
		call(nov, "a", "low", "CC-2", ""),
		call(nov.Add(time.Hour), "b", "high", "CC-1", ""),
		call(nov.Add(2*time.Hour), "c", "low", "", ""),
		call(nov.Add(3*time.Hour), "d", "other-model", "CC-7", "other"),
		call(nov.AddDate(0, -1, 0), "e", "old-model", "CC-9", ""),
	}); err != nil {
		t.Fatal(err)
	}

	costCenters, err := j.MonthCostCenters(ctx, "default", nov)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(costCenters, []string{"CC-1", "CC-2"}) {
		t.Fatalf("MonthCostCenters() = %v", costCenters)
	}

	models, err := j.MonthModels(ctx, "default", nov)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(models, []string{"high", "low"}) {
		t.Fatalf("MonthModels() = %v", models)
	}

	none, err := j.MonthCostCenters(ctx, "default", nov.AddDate(0, 1, 0))
	if err != nil || len(none) != 0 {
		t.Fatalf("MonthCostCenters(December) = %v, %v", none, err)
	}
}
