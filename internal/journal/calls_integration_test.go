//go:build integration

package journal

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func callEntries() []Entry {
	at := func(d, h, m int) time.Time { return time.Date(2026, time.November, d, h, m, 0, 0, time.UTC) }
	call := func(t time.Time, id string, kind usage.CallerKind, caller, cc, model, client string) Entry {
		return Entry{
			OccurredAt: t, RequestID: id, CallerKind: kind, CallerID: caller, CostCenter: cc, Model: model,
			RealModel: model + "-real", InputTokens: 100, OutputTokens: 10, CostEUR: "0.001", HTTPStatus: 200, Client: client,
			Split: Split{Input: "0.0006", Output: "0.0004", CacheRead: "0", CacheWrite: "0"},
		}
	}

	timed := call(at(9, 10, 0), "b", usage.VirtualKey, "team-a", "CC-1", "fast", "openai")
	timed.Duration, timed.HasDuration, timed.CacheRead, timed.CacheWrite = 1234*time.Millisecond, true, 60, 20

	tie := call(at(9, 10, 0), "a", usage.VirtualKey, "team-a", "CC-1", "big", "openai")
	tie.HTTPStatus = 0

	unsplit := call(at(9, 11, 0), "c", usage.Person, "f3a1", "CC-2", "fast", "claude-cli")
	unsplit.Split = Split{}

	free := call(at(8, 9, 0), "d", usage.Person, "f3a1", "", "preview", "curl")
	free.CostEUR, free.Split, free.Unpriced = "0", Split{Input: "0", Output: "0", CacheRead: "0", CacheWrite: "0"}, true

	staging := call(at(9, 12, 0), "g", usage.VirtualKey, "team-b", "CC-1", "fast", "openai")
	staging.Gateway = "staging"

	return []Entry{
		timed, tie, unsplit, free,
		call(at(1, 0, 0), "e", usage.Agent, "hr", "", "fast", ClientAgent),
		call(time.Date(2026, time.October, 31, 23, 59, 59, 999999000, time.UTC), "f", usage.Machine, "batch", "CC-1", "fast", "python"),
		staging,
	}
}

func callIDs(calls []Call) []string {
	ids := make([]string, len(calls))
	for i, c := range calls {
		ids[i] = c.RequestID
	}

	return ids
}

func TestStoreCalls(t *testing.T) {
	t.Parallel()

	j, _ := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	if _, err := j.Write(t.Context(), callEntries()); err != nil {
		t.Fatal(err)
	}

	from := time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	all := CallQuery{From: from, To: to, Limit: 100}

	tests := []struct {
		name     string
		query    CallQuery
		expected []string
	}{
		{name: "newest first, ties by request id", query: all, expected: []string{"g", "c", "b", "a", "d", "e", "f"}},
		{name: "oldest first", query: CallQuery{From: from, To: to, Oldest: true, Limit: 100}, expected: []string{"f", "e", "d", "a", "b", "c", "g"}},
		{name: "limit", query: CallQuery{From: from, To: to, Limit: 2}, expected: []string{"g", "c"}},
		{name: "from inclusive", query: CallQuery{From: time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC), To: to, Limit: 100}, expected: []string{"g", "c", "b", "a", "d", "e"}},
		{name: "to exclusive", query: CallQuery{From: from, To: time.Date(2026, time.November, 9, 10, 0, 0, 0, time.UTC), Limit: 100}, expected: []string{"d", "e", "f"}},
		{name: "caller kind", query: CallQuery{From: from, To: to, CallerKind: usage.Person, Limit: 100}, expected: []string{"c", "d"}},
		{name: "key", query: CallQuery{From: from, To: to, CallerKind: usage.VirtualKey, Caller: "team-a", Limit: 100}, expected: []string{"b", "a"}},
		{name: "caller of any kind", query: CallQuery{From: from, To: to, Caller: "hr", Limit: 100}, expected: []string{"e"}},
		{name: "cost centre", query: CallQuery{From: from, To: to, CostCenter: "CC-1", Limit: 100}, expected: []string{"g", "b", "a", "f"}},
		{name: "model", query: CallQuery{From: from, To: to, Model: "fast", Limit: 100}, expected: []string{"g", "c", "b", "e", "f"}},
		{name: "client", query: CallQuery{From: from, To: to, Client: "openai", Limit: 100}, expected: []string{"g", "b", "a"}},
		{name: "gateway", query: CallQuery{From: from, To: to, Gateway: "staging", Limit: 100}, expected: []string{"g"}},
		{name: "default gateway", query: CallQuery{From: from, To: to, Gateway: "default", Limit: 100}, expected: []string{"c", "b", "a", "d", "e", "f"}},
		{name: "unpriced", query: CallQuery{From: from, To: to, Unpriced: true, Limit: 100}, expected: []string{"d"}},
		{name: "filters together", query: CallQuery{From: from, To: to, CostCenter: "CC-1", Model: "fast", Client: "openai", Limit: 100}, expected: []string{"g", "b"}},
		{name: "nothing matches", query: CallQuery{From: from, To: to, Model: "none", Limit: 100}, expected: []string{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			calls, err := j.Calls(t.Context(), tt.query)
			if err != nil {
				t.Fatal(err)
			}

			if got := callIDs(calls); !slices.Equal(got, tt.expected) {
				t.Errorf("Calls() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestStoreCalls_fields(t *testing.T) {
	t.Parallel()

	j, _ := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	if _, err := j.Write(t.Context(), callEntries()); err != nil {
		t.Fatal(err)
	}

	calls, err := j.Calls(t.Context(), CallQuery{
		From: time.Date(2026, time.November, 8, 0, 0, 0, 0, time.UTC), To: time.Date(2026, time.November, 10, 0, 0, 0, 0, time.UTC), Limit: 100,
	})
	if err != nil {
		t.Fatal(err)
	}

	byID := map[string]Call{}
	for _, c := range calls {
		byID[c.RequestID] = c
	}

	expected := Call{
		CallPosition: CallPosition{At: time.Date(2026, time.November, 9, 10, 0, 0, 0, time.UTC), RequestID: "b"},
		CallerKind:   usage.VirtualKey, Caller: "team-a", CostCenter: "CC-1", Model: "fast", RealModel: "fast-real", Client: "openai",
		Gateway: "default", Tokens: usage.Tokens{Input: 100, Output: 10, CacheRead: 60, CacheWrite: 20}, Cost: "0.001",
		Split: Split{Input: "0.0006", Output: "0.0004", CacheRead: "0", CacheWrite: "0"}, HTTPStatus: 200,
		Duration: 1234 * time.Millisecond, HasDuration: true,
	}
	if !reflect.DeepEqual(byID["b"], expected) {
		t.Errorf("call b = %+v, want %+v", byID["b"], expected)
	}

	if c := byID["a"]; c.HTTPStatus != 0 || c.HasDuration {
		t.Errorf("call a: status %d, duration %v %v; want neither", c.HTTPStatus, c.Duration, c.HasDuration)
	}

	if c := byID["c"]; c.Split != (Split{}) || c.Cost != "0.001" {
		t.Errorf("unsplit call c: split %+v, cost %s; want no split and the total", c.Split, c.Cost)
	}

	if c := byID["d"]; !c.Unpriced || c.Cost != "0" || c.Split != (Split{Input: "0", Output: "0", CacheRead: "0", CacheWrite: "0"}) {
		t.Errorf("unpriced call d = %+v, want unpriced at 0 in every direction", c)
	}
}

func TestStoreCalls_paging(t *testing.T) {
	t.Parallel()

	j, _ := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)

	tie := time.Date(2026, time.November, 9, 10, 0, 0, 0, time.UTC)

	var entries []Entry

	for i, id := range []string{"t3", "t1", "t2", "t5", "t4"} {
		entries = append(entries,
			entryAt(tie, id, "hr", "fast", "0.1"),
			entryAt(tie.Add(time.Duration(i+1)*time.Microsecond), "u"+id, "hr", "fast", "0.1"),
			entryAt(tie.AddDate(0, -1, i), "o"+id, "hr", "fast", "0.1"))
	}

	if _, err := j.Write(t.Context(), entries); err != nil {
		t.Fatal(err)
	}

	from, to := time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

	for _, oldest := range []bool{false, true} {
		whole, err := j.Calls(t.Context(), CallQuery{From: from, To: to, Oldest: oldest, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}

		for _, size := range []int{1, 2, 3, len(entries)} {
			var (
				paged []Call
				after *CallPosition
			)

			for range len(entries) + 1 {
				page, err := j.Calls(t.Context(), CallQuery{From: from, To: to, Oldest: oldest, After: after, Limit: size})
				if err != nil {
					t.Fatal(err)
				}

				paged = append(paged, page...)
				if len(page) < size {
					break
				}

				after = &page[len(page)-1].CallPosition
			}

			if got, want := callIDs(paged), callIDs(whole); len(want) != len(entries) || !slices.Equal(got, want) {
				t.Errorf("oldest %v, pages of %d: %v, want %v", oldest, size, got, want)
			}
		}
	}
}
