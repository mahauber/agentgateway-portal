//go:build integration

package journal

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func tieredCall(at time.Time, id, caller, tier string) Entry {
	e := entryAt(at, id, caller, "low", "0.5")
	e.CallerKind, e.Tier = usage.Person, tier

	return e
}

func TestTierChanges(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)

	nov := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)
	at := func(hour int) time.Time { return nov.Add(time.Duration(hour) * time.Hour) }

	other := tieredCall(at(9), "o2", "sub-other", "large")
	other.Gateway = "other"

	for _, batch := range [][]Entry{
		{tieredCall(at(-1), "o1", "sub-october", "small"), tieredCall(at(1), "o3", "sub-october", "large")},
		{tieredCall(at(1), "a1", "sub-ada", "small"), tieredCall(at(1), "b1", "sub-bob", "small"), tieredCall(at(8), "o4", "sub-other", "small"), other},
		{tieredCall(at(5), "a2", "sub-ada", "large"), tieredCall(at(4), "a3", "sub-ada", "small"), tieredCall(at(2), "b2", "sub-bob", "small")},
		{tieredCall(at(3), "a4", "sub-ada", "small"), tieredCall(at(6), "a5", "sub-ada", ""), tieredCall(at(1), "c1", "sub-cid", "large")},
		{tieredCall(at(2), "c2", "sub-cid", "small")},
		{tieredCall(at(1), "d1", "sub-dee", "a"), tieredCall(at(2), "d2", "sub-dee", "b"), tieredCall(at(3), "d3", "sub-dee", "a")},
		{tieredCall(at(5), "a2", "sub-ada", "never written twice")},
	} {
		if _, err := j.Write(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}

	got, err := j.TierChanges(ctx, "default", nov.AddDate(0, 0, 20))
	if err != nil {
		t.Fatal(err)
	}

	want := []TierChange{
		{Caller: "sub-ada", Tier: "large", Tiers: []string{"large", "small"}, LastCall: at(5)},
		{Caller: "sub-cid", Tier: "small", Tiers: []string{"large", "small"}, LastCall: at(2)},
		{Caller: "sub-dee", Tier: "a", Tiers: []string{"a", "b"}, LastCall: at(3)},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("TierChanges() = %v, want %v", got, want)
	}

	facts, err := j.CallerFacts(ctx, "default", nov, []string{"sub-ada", "sub-bob", "sub-none"})
	if err != nil || facts["sub-ada"].Tier != "large" || facts["sub-bob"].Tier != "small" || facts["sub-none"].Tier != "" {
		t.Fatalf("CallerFacts() = %+v, %v", facts, err)
	}

	if tiers := scalar[string](t, pool, `SELECT string_agg(coalesce(tier, '-'), ' ' ORDER BY request_id) FROM journal_event WHERE caller_id = 'sub-ada'`); tiers != "small large small small -" {
		t.Errorf("tiers of the calls = %q", tiers)
	}

	if err := j.TrimTiers(ctx, nov.AddDate(0, 0, 29)); err != nil {
		t.Fatal(err)
	}

	if months := scalar[string](t, pool, `SELECT string_agg(DISTINCT month::text, ' ') FROM journal_tier`); months != "2026-11-01" {
		t.Errorf("months left = %q, want the current one", months)
	}
}

func TestSeeTiers(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	at := func(hour int) time.Time { return time.Date(2026, time.November, 3, hour, 0, 0, 0, time.UTC) }

	if _, err := j.Write(ctx, []Entry{tieredCall(at(1), "a", "sub-ada", "small"), tieredCall(at(5), "b", "sub-ada", "large"), tieredCall(at(5), "c", "sub-bob", "large")}); err != nil {
		t.Fatal(err)
	}

	row := func() string {
		return scalar[string](t, pool, `SELECT string_agg(concat_ws(' ', caller_id, tier, tiers, extract(hour FROM last_call_at AT TIME ZONE 'UTC')), ', ' ORDER BY caller_id) FROM journal_tier`)
	}
	version := func() string {
		return scalar[string](t, pool, `SELECT string_agg(concat_ws('/', ctid, xmin, xmax), ' ' ORDER BY caller_id) FROM journal_tier`)
	}

	see := func(hour int, caller, tier string, want int) {
		t.Helper()

		before := version()

		n, err := j.SeeTiers(ctx, []TierSighting{{At: at(hour), Gateway: "default", Caller: caller, Tier: tier}})
		if err != nil || n != want {
			t.Fatalf("SeeTiers(%d, %s, %s) = %d, %v; want %d", hour, caller, tier, n, err, want)
		}

		if want == 0 && version() != before {
			t.Errorf("SeeTiers(%d, %s, %s) wrote or locked a row without a change of tier", hour, caller, tier)
		}
	}

	see(6, "sub-ada", "large", 0)
	see(4, "sub-ada", "small", 0)
	see(6, "sub-nobody", "small", 0)
	see(6, "sub-ada", "small", 1)

	for hour := 7; hour < 20; hour++ {
		see(hour, "sub-ada", "small", 0)
	}

	see(6, "sub-bob", "huge", 1)

	if got := row(); got != "sub-ada small {large,small} 6, sub-bob huge {huge,large} 6" {
		t.Errorf("tiers = %q", got)
	}

	if n := scalar[int64](t, pool, `SELECT count(*) FROM journal_event`); n != 3 {
		t.Errorf("%d calls recorded, want 3", n)
	}
}

func TestTiers_writtenAtOnce(t *testing.T) {
	t.Parallel()

	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	start := time.Date(2026, time.November, 3, 0, 0, 0, 0, time.UTC)

	var wg sync.WaitGroup

	for w := range 8 {
		wg.Go(func() {
			for n := range 20 {
				var batch []Entry
				for p := range 10 {
					at := start.Add(time.Duration(n*8+w) * time.Minute)
					batch = append(batch, tieredCall(at, fmt.Sprintf("%d-%d-%d", w, n, p), fmt.Sprintf("sub-%d", p), []string{"small", "large"}[n/10]))
				}

				if w%2 == 1 {
					slices.Reverse(batch)
				}

				if _, err := j.Write(t.Context(), batch); err != nil {
					t.Error(err)
				}
			}
		})
	}

	wg.Wait()

	if n := scalar[int64](t, pool, `SELECT count(*) FROM journal_tier WHERE tier = 'large' AND tiers = '{large,small}' AND last_call_at = $1`,
		start.Add(159*time.Minute)); n != 10 {
		t.Errorf("%d of 10 people have the tier of their newest call", n)
	}
}
