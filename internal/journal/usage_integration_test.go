//go:build integration

package journal

import (
	"slices"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func usageEntries() []Entry {
	day := func(d, h int) time.Time { return time.Date(2026, time.November, d, h, 0, 0, 0, time.UTC) }
	key := func(at time.Time, id, model, realModel, cost, client string, in, out, read, write int64) Entry {
		return Entry{
			OccurredAt: at, RequestID: id, CallerKind: usage.VirtualKey, CallerID: "team-a", CostCenter: "CC-1",
			Model: model, RealModel: realModel, InputTokens: in, OutputTokens: out, CacheRead: read, CacheWrite: write,
			CostEUR: cost, HTTPStatus: 200, Client: client,
		}
	}

	person := key(day(3, 9), "p1", "low", "spark-base", "0.5", "claude-cli", 10, 1, 0, 0)
	person.CallerKind, person.CallerID = usage.Person, "team-a"
	free := key(day(4, 9), "k5", "free", "free-model", "0", "openai", 20, 2, 0, 0)
	free.Unpriced = true

	return []Entry{
		key(day(2, 8), "k1", "low", "spark-base", "0.000004", "openai", 1000, 100, 400, 0),
		key(day(2, 9), "k2", "low", "spark-base", "0.000004", "openai", 2000, 200, 0, 300),
		key(day(30, 23), "k3", "high", "big-model", "1.2", "claude-cli", 50, 5, 0, 0),
		key(time.Date(2026, time.October, 31, 23, 59, 0, 0, time.UTC), "k0", "low", "spark-base", "9", "openai", 1, 1, 0, 0),
		key(time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC), "k4", "low", "spark-base", "9", "openai", 1, 1, 0, 0),
		person,
		free,
	}
}

func TestStoreTotals(t *testing.T) {
	t.Parallel()

	j, _ := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	if _, err := j.Write(t.Context(), usageEntries()); err != nil {
		t.Fatal(err)
	}

	november := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)

	totals, err := j.Totals(t.Context(), "", usage.VirtualKey, november)
	if err != nil {
		t.Fatal(err)
	}

	expected := usage.Total{Spend: 120_001, Calls: 4, LastCall: time.Date(2026, time.November, 30, 23, 0, 0, 0, time.UTC), Client: "claude-cli"}
	if len(totals) != 1 || totals["team-a"] != expected {
		t.Errorf("Totals() = %+v, want only team-a with %+v", totals, expected)
	}

	people, err := j.Totals(t.Context(), "", usage.Person, november.Add(36*time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	if people["team-a"].Spend != 50_000 || people["team-a"].Calls != 1 {
		t.Errorf("people = %+v, want the person team-a apart from the key of that name", people)
	}

	none, err := j.Totals(t.Context(), "", usage.Agent, november)
	if err != nil || len(none) != 0 {
		t.Errorf("Totals(agent) = %+v, %v; want none", none, err)
	}
}

func TestStoreDetail(t *testing.T) {
	t.Parallel()

	j, _ := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	if _, err := j.Write(t.Context(), usageEntries()); err != nil {
		t.Fatal(err)
	}

	november := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)

	d, err := j.Detail(t.Context(), "", usage.VirtualKey, "team-a", november)
	if err != nil {
		t.Fatal(err)
	}

	if d.Spend != 120_001 || d.Calls != 4 || d.Client != "claude-cli" {
		t.Errorf("total = %+v", d.Total)
	}

	if d.Tokens != (usage.Tokens{Input: 3070, Output: 307, CacheRead: 400, CacheWrite: 300}) {
		t.Errorf("tokens = %+v", d.Tokens)
	}

	expected := []usage.ModelSpend{
		{Model: "high", RealModel: "big-model", Calls: 1, Tokens: 55, Spend: money.Units(120_000)},
		{Model: "low", RealModel: "spark-base", Calls: 2, Tokens: 3300, Spend: money.Units(1)},
		{Model: "free", RealModel: "free-model", Calls: 1, Tokens: 22, Spend: 0, Unpriced: 1},
	}

	if !slices.Equal(d.ByModel, expected) {
		t.Errorf("by model = %+v, want %+v", d.ByModel, expected)
	}

	empty, err := j.Detail(t.Context(), "", usage.VirtualKey, "unknown", november)
	if err != nil || empty.Calls != 0 || len(empty.ByModel) != 0 {
		t.Errorf("Detail(unknown) = %+v, %v; want a zero detail", empty, err)
	}
}

func TestStoreSummary_empty(t *testing.T) {
	t.Parallel()

	j, _ := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)

	empty, err := j.Summary(t.Context(), time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC), "", nil)
	if err != nil || empty.Calls != 0 || empty.JournalStart != nil || len(empty.ByCallerKind) != 0 {
		t.Fatalf("Summary() of an empty journal = %+v, %v", empty, err)
	}
}

func TestStoreSummary(t *testing.T) {
	t.Parallel()

	j, _ := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)

	if _, err := j.Write(t.Context(), usageEntries()); err != nil {
		t.Fatal(err)
	}

	s, err := j.Summary(t.Context(), time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC), "", nil)
	if err != nil {
		t.Fatal(err)
	}

	if s.Cost != 170_001 || s.Calls != 5 || s.Tokens != 3388 || s.Unpriced != 1 {
		t.Errorf("summary = %d units, %d calls, %d tokens, %d unpriced; want 170001, 5, 3388, 1", s.Cost, s.Calls, s.Tokens, s.Unpriced)
	}

	expected := []KindSummary{{Kind: usage.VirtualKey, Cost: 120_001, Calls: 4}, {Kind: usage.Person, Cost: 50_000, Calls: 1}}
	if len(s.ByCallerKind) != 2 || s.ByCallerKind[0] != expected[0] || s.ByCallerKind[1] != expected[1] {
		t.Errorf("by caller kind = %+v, want %+v", s.ByCallerKind, expected)
	}

	if s.JournalStart == nil || !s.JournalStart.Equal(time.Date(2026, time.October, 31, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("journal start = %v, want 2026-10-31", s.JournalStart)
	}
}
