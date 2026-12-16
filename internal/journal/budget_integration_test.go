//go:build integration

package journal

import (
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
