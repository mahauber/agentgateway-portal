//go:build integration

package journal

import (
	"reflect"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func monthEntries() []Entry {
	at := func(d, h int) time.Time { return time.Date(2026, time.November, d, h, 0, 0, 0, time.UTC) }
	call := func(when time.Time, id string, kind usage.CallerKind, caller, gateway, model, cost string, in, out int64) Entry {
		return Entry{
			OccurredAt: when, RequestID: id, CallerKind: kind, CallerID: caller, CostCenter: "CC-1", Gateway: gateway,
			Model: model, RealModel: model + "-real", InputTokens: in, OutputTokens: out, CostEUR: cost, HTTPStatus: 200,
			Client: "openai",
		}
	}

	unpriced := call(at(3, 10), "p4", usage.Person, "sub-1", usage.DefaultGateway, "preview", "0", 5, 5)
	unpriced.Unpriced = true
	cached := call(at(3, 9), "p3", usage.Person, "sub-1", "remote", "low", "0.000005", 100, 10)
	cached.CacheRead, cached.CacheWrite = 40, 20

	return []Entry{
		call(at(2, 8), "p1", usage.Person, "sub-1", usage.DefaultGateway, "low", "0.000004", 100, 10),
		call(at(2, 9), "p2", usage.Person, "sub-1", usage.DefaultGateway, "high", "0.25", 200, 20),
		cached,
		unpriced,
		call(at(30, 23), "p5", usage.Person, "sub-1", usage.DefaultGateway, "high", "1", 10, 1),
		call(time.Date(2026, time.October, 31, 23, 59, 0, 0, time.UTC), "p0", usage.Person, "sub-1", usage.DefaultGateway, "low", "9", 1, 1),
		call(time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC), "p6", usage.Person, "sub-1", usage.DefaultGateway, "low", "9", 1, 1),
		call(at(2, 8), "o1", usage.Person, "sub-2", usage.DefaultGateway, "low", "7", 1, 1),
		call(at(2, 8), "m1", usage.Machine, "sub-1", usage.DefaultGateway, "low", "5", 1, 1),
		call(at(2, 8), "k1", usage.VirtualKey, "team-a", usage.DefaultGateway, "low", "0.5", 1, 1),
		call(at(4, 8), "k2", usage.VirtualKey, "team-a", "remote", "low", "0.25", 1, 1),
		call(at(4, 9), "k3", usage.VirtualKey, "team-b", usage.DefaultGateway, "low", "3", 1, 1),
	}
}

func TestStoreCallerMonth(t *testing.T) {
	t.Parallel()

	j, _ := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	if _, err := j.Write(t.Context(), monthEntries()); err != nil {
		t.Fatal(err)
	}

	november := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)
	day := func(d int) time.Time { return time.Date(2026, time.November, d, 0, 0, 0, 0, time.UTC) }

	m, err := j.CallerMonth(t.Context(), usage.Person, "sub-1", november)
	if err != nil {
		t.Fatal(err)
	}

	expected := usage.Month{
		Spend: 125_001, Calls: 5, Unpriced: 1,
		Tokens: usage.Tokens{Input: 415, Output: 46, CacheRead: 40, CacheWrite: 20},
		ByModel: []usage.ModelSpend{
			{Model: "high", Calls: 2, Tokens: 231, Spend: money.Units(125_000)},
			{Model: "low", Calls: 2, Tokens: 220, Spend: money.Units(1)},
			{Model: "preview", Calls: 1, Tokens: 10, Spend: 0, Unpriced: 1},
		},
		Days: []usage.Day{
			{Day: day(2), Calls: 2, Tokens: 330, Spend: 25_000, ByModel: []usage.ModelSpend{
				{Model: "high", Calls: 1, Tokens: 220, Spend: 25_000},
				{Model: "low", Calls: 1, Tokens: 110, Spend: 0},
			}},
			{Day: day(3), Calls: 2, Tokens: 120, Spend: 1, Unpriced: 1, ByModel: []usage.ModelSpend{
				{Model: "low", Calls: 1, Tokens: 110, Spend: 1},
				{Model: "preview", Calls: 1, Tokens: 10, Spend: 0, Unpriced: 1},
			}},
			{Day: day(30), Calls: 1, Tokens: 11, Spend: 100_000, ByModel: []usage.ModelSpend{
				{Model: "high", Calls: 1, Tokens: 11, Spend: 100_000},
			}},
		},
	}

	if !reflect.DeepEqual(m, expected) {
		t.Errorf("CallerMonth() =\n%+v\nwant\n%+v", m, expected)
	}

	empty, err := j.CallerMonth(t.Context(), usage.Person, "unknown", november)
	if err != nil || !reflect.DeepEqual(empty, usage.Month{}) {
		t.Errorf("CallerMonth(unknown) = %+v, %v; want a zero Month", empty, err)
	}

	quoted, err := j.CallerMonth(t.Context(), usage.Person, "sub-1' OR caller_id <> '", november)
	if err != nil || !reflect.DeepEqual(quoted, usage.Month{}) {
		t.Errorf("CallerMonth(quoted) = %+v, %v; want a zero Month", quoted, err)
	}
}

func TestStoreTotalsOf(t *testing.T) {
	t.Parallel()

	j, _ := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	if _, err := j.Write(t.Context(), monthEntries()); err != nil {
		t.Fatal(err)
	}

	november := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)

	all, err := j.TotalsOf(t.Context(), "", usage.VirtualKey, []string{"team-a", "unknown"}, november)
	if err != nil {
		t.Fatal(err)
	}

	expected := map[string]usage.Total{
		"team-a": {Spend: 75_000, Calls: 2, LastCall: time.Date(2026, time.November, 4, 8, 0, 0, 0, time.UTC), Client: "openai"},
	}
	if !reflect.DeepEqual(all, expected) {
		t.Errorf("TotalsOf(every gateway) = %+v, want %+v", all, expected)
	}

	remote, err := j.TotalsOf(t.Context(), "remote", usage.VirtualKey, []string{"team-a", "team-b"}, november)
	if err != nil || len(remote) != 1 || remote["team-a"].Spend != 25_000 || remote["team-a"].Calls != 1 {
		t.Errorf("TotalsOf(remote) = %+v, %v; want team-a with one call of 0.25", remote, err)
	}

	none, err := j.TotalsOf(t.Context(), "", usage.VirtualKey, nil, november)
	if err != nil || len(none) != 0 {
		t.Errorf("TotalsOf(no callers) = %+v, %v; want none", none, err)
	}
}
