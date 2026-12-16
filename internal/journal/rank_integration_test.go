//go:build integration

package journal

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func rankEntry(at time.Time, id string, kind usage.CallerKind, caller, name, cc, model, cost string) Entry {
	e := entryAt(at, id, caller, model, cost)
	e.CallerKind, e.CallerName, e.CostCenter, e.Client = kind, name, cc, "codex"

	return e
}

func rankJournal(t *testing.T) *Store {
	t.Helper()

	j, _ := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)

	oct := time.Date(2026, time.October, 20, 9, 0, 0, 0, time.UTC)
	nov := time.Date(2026, time.November, 3, 9, 0, 0, 0, time.UTC)
	remote := rankEntry(nov.Add(5*time.Hour), "k3", usage.VirtualKey, "team-a", "", "CC-9", "low", "0.4")
	remote.Gateway = "remote"

	if _, err := j.Write(t.Context(), []Entry{
		rankEntry(oct, "o1", usage.Person, "sub-ada", "ada", "CC-1", "low", "1"),
		rankEntry(oct, "o2", usage.Person, "sub-bob", "Bob", "CC-2", "low", "3"),
		rankEntry(nov, "p1", usage.Person, "sub-ada", "ada", "CC-1", "low", "0.5"),
		rankEntry(nov.Add(time.Hour), "p2", usage.Person, "sub-ada", "Ada Testperson", "CC-1", "high", "1.5"),
		rankEntry(nov.Add(2*time.Hour), "p3", usage.Person, "sub-bob", "", "CC-2", "low", "1"),
		rankEntry(nov.Add(3*time.Hour), "p4", usage.Person, "sub-cy", "Cy", "", "high", "0.25"),
		rankEntry(nov.Add(4*time.Hour), "k1", usage.VirtualKey, "team-a", "", "CC-1", "low", "0.75"),
		rankEntry(nov.Add(4*time.Hour), "k2", usage.VirtualKey, "team-b", "", "CC-1", "high", "0.1"),
		remote,
		rankEntry(nov.Add(6*time.Hour), "a1", usage.Agent, "hr", "", "", "low", "0.2"),
	}); err != nil {
		t.Fatal(err)
	}

	return j
}

func rows(r Ranking) string {
	var out []string

	for _, row := range r.Rows {
		last := "-"
		if !row.LastCall.IsZero() {
			last = row.LastCall.Format("02T15")
		}

		out = append(out, strings.Join([]string{
			row.ID, row.Gateway, row.Name, row.Cost, fmt.Sprint(row.Tokens), fmt.Sprint(row.Requests), row.PreviousCost,
			row.TopModel, last,
		}, " "))
	}

	return strings.Join(out, " | ")
}

func TestStoreRank(t *testing.T) {
	t.Parallel()

	j := rankJournal(t)
	nov := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)
	month := RankQuery{From: nov, To: nov}

	with := func(change func(*RankQuery)) RankQuery {
		q := month
		change(&q)

		return q
	}

	tests := []struct {
		name     string
		query    RankQuery
		expected string
		total    string
	}{
		{
			name:     "people",
			query:    with(func(q *RankQuery) { q.By = ByPerson }),
			expected: "sub-ada  Ada Testperson 2.0 220 2 1 high 03T10 | sub-bob   1 110 1 3 low 03T11 | sub-cy  Cy 0.25 110 1 0 high 03T12",
			total:    "3 3.25 440 4",
		},
		{
			name:  "cost centres",
			query: with(func(q *RankQuery) { q.By = ByCostCenter }),
			expected: "CC-1   2.85 440 4 1 high 03T13 | CC-2   1 110 1 3 low 03T11 | " +
				"   0.45 220 2 0 high 03T15 | CC-9   0.4 110 1 0 low 03T14",
			total: "4 4.70 880 8",
		},
		{
			name:     "keys of every gateway",
			query:    with(func(q *RankQuery) { q.By = ByKey }),
			expected: "team-a default  0.75 110 1 0 low 03T13 | team-a remote  0.4 110 1 0 low 03T14 | team-b default  0.1 110 1 0 high 03T13",
			total:    "3 1.25 330 3",
		},
		{
			name:     "agents",
			query:    with(func(q *RankQuery) { q.By = ByAgent }),
			expected: "hr   0.2 110 1 0 low 03T15",
			total:    "1 0.2 110 1",
		},
		{
			name:     "models",
			query:    with(func(q *RankQuery) { q.By = ByModel }),
			expected: "low   2.85 550 5 4  03T15 | high   1.85 330 3 0  03T13",
			total:    "2 4.70 880 8",
		},
		{
			name:     "people of a cost centre",
			query:    with(func(q *RankQuery) { q.By, q.HasCostCenter, q.CostCenter = ByPerson, true, "CC-1" }),
			expected: "sub-ada  Ada Testperson 2.0 220 2 1 high 03T10",
			total:    "1 2.0 220 2",
		},
		{
			name:     "people without a cost centre",
			query:    with(func(q *RankQuery) { q.By, q.HasCostCenter = ByPerson, true }),
			expected: "sub-cy  Cy 0.25 110 1 0 high 03T12",
			total:    "1 0.25 110 1",
		},
		{
			name:     "models of a person",
			query:    with(func(q *RankQuery) { q.By, q.CallerKind, q.Caller = ByModel, usage.Person, "sub-ada" }),
			expected: "high   1.5 110 1 0  03T10 | low   0.5 110 1 1  03T09",
			total:    "2 2.0 220 2",
		},
		{
			name: "keys named by the caller",
			query: with(func(q *RankQuery) {
				q.By, q.OnlyKeys, q.Keys = ByKey, true, []KeyRef{{Gateway: "remote", Name: "team-a"}, {Gateway: "default", Name: "team-b"}}
			}),
			expected: "team-a remote  0.4 110 1 0 low 03T14 | team-b default  0.1 110 1 0 high 03T13",
			total:    "2 0.5 220 2",
		},
		{
			name:     "no keys named",
			query:    with(func(q *RankQuery) { q.By, q.OnlyKeys = ByKey, true }),
			expected: "",
			total:    "0 0 0 0",
		},
		{
			name:     "a gateway",
			query:    with(func(q *RankQuery) { q.By, q.Gateway = ByKey, "remote" }),
			expected: "team-a remote  0.4 110 1 0 low 03T14",
			total:    "1 0.4 110 1",
		},
		{
			name:     "search by a name the person had",
			query:    with(func(q *RankQuery) { q.By, q.Search = ByPerson, "TESTPERSON" }),
			expected: "sub-ada  Ada Testperson 2.0 220 2 1 high 03T10",
			total:    "1 2.0 220 2",
		},
		{
			name:     "search by subject",
			query:    with(func(q *RankQuery) { q.By, q.Search = ByPerson, "B-b" }),
			expected: "sub-bob   1 110 1 3 low 03T11",
			total:    "1 1 110 1",
		},
		{
			name:     "search cost centres",
			query:    with(func(q *RankQuery) { q.By, q.Search = ByCostCenter, "cc-" }),
			expected: "CC-1   2.85 440 4 1 high 03T13 | CC-2   1 110 1 3 low 03T11 | CC-9   0.4 110 1 0 low 03T14",
			total:    "3 4.25 660 6",
		},
		{
			name:     "fewest requests first",
			query:    with(func(q *RankQuery) { q.By, q.Order, q.Ascending, q.Limit = ByPerson, MeasureRequests, true, 2 }),
			expected: "sub-bob   1 110 1 3 low 03T11 | sub-cy  Cy 0.25 110 1 0 high 03T12",
			total:    "3 3.25 440 4",
		},
		{
			name: "after a row",
			query: with(func(q *RankQuery) {
				q.By, q.Order, q.Limit = ByPerson, MeasureTokens, 1
				q.After = &RankPosition{Value: "110", ID: "sub-bob"}
			}),
			expected: "sub-cy  Cy 0.25 110 1 0 high 03T12",
			total:    "3 3.25 440 4",
		},
		{
			name:     "two months",
			query:    RankQuery{By: ByPerson, From: nov.AddDate(0, -1, 0), To: nov},
			expected: "sub-bob  Bob 4 220 2 0 low 03T11 | sub-ada  Ada Testperson 3.0 330 3 0 high 03T10 | sub-cy  Cy 0.25 110 1 0 high 03T12",
			total:    "3 7.25 660 6",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := j.Rank(t.Context(), tt.query)
			if err != nil {
				t.Fatal(err)
			}

			if r := rows(got); r != tt.expected {
				t.Errorf("rows\n got %s\nwant %s", r, tt.expected)
			}

			if total := fmt.Sprintf("%d %s %d %d", got.Count, got.Cost, got.Tokens, got.Requests); total != tt.total {
				t.Errorf("total = %s, want %s", total, tt.total)
			}
		})
	}
}

func TestStoreRank_machines(t *testing.T) {
	t.Parallel()

	j, _ := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	nov := time.Date(2026, time.November, 3, 9, 0, 0, 0, time.UTC)

	if _, err := j.Write(t.Context(), []Entry{
		rankEntry(nov, "m1", usage.Machine, "svc-1", "billing-exporter", "CC-1", "low", "0.3"),
		rankEntry(nov.Add(time.Hour), "m2", usage.Machine, "svc-2", "", "CC-1", "high", "0.5"),
		rankEntry(nov, "p1", usage.Person, "sub-ada", "Ada Testperson", "CC-1", "low", "1"),
	}); err != nil {
		t.Fatal(err)
	}

	month := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)

	for _, tt := range []struct {
		search, expected string
	}{
		{"", "svc-2   0.5 110 1 0 high 03T10 | svc-1  billing-exporter 0.3 110 1 0 low 03T09"},
		{"EXPORTER", "svc-1  billing-exporter 0.3 110 1 0 low 03T09"},
		{"ada", ""},
	} {
		got, err := j.Rank(t.Context(), RankQuery{By: ByMachine, From: month, To: month, Search: tt.search})
		if err != nil {
			t.Fatal(err)
		}

		if r := rows(got); r != tt.expected {
			t.Errorf("machines matching %q\n got %s\nwant %s", tt.search, r, tt.expected)
		}
	}
}

func TestStoreRank_pages(t *testing.T) {
	t.Parallel()

	j := rankJournal(t)
	nov := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)

	for _, m := range []Measure{MeasureCost, MeasureTokens, MeasureRequests} {
		for _, asc := range []bool{false, true} {
			all, err := j.Rank(t.Context(), RankQuery{By: ByCostCenter, From: nov, To: nov, Order: m, Ascending: asc})
			if err != nil {
				t.Fatal(err)
			}

			var paged []RankRow

			q := RankQuery{By: ByCostCenter, From: nov, To: nov, Order: m, Ascending: asc, Limit: 1}

			for range 10 {
				page, err := j.Rank(t.Context(), q)
				if err != nil {
					t.Fatal(err)
				}

				if len(page.Rows) == 0 {
					break
				}

				paged = append(paged, page.Rows...)
				p := page.Rows[0].Position(m)
				q.After = &p
			}

			if !reflect.DeepEqual(paged, all.Rows) {
				t.Errorf("%s ascending %v: pages\n%s\nwant\n%s", m, asc, rows(Ranking{Rows: paged}), rows(all))
			}
		}
	}
}

func TestStoreRank_unknown(t *testing.T) {
	t.Parallel()

	j := rankJournal(t)
	nov := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)

	if _, err := j.Rank(t.Context(), RankQuery{By: "caller", From: nov, To: nov}); err == nil {
		t.Error("Rank by an unknown dimension succeeded")
	}

	if _, err := j.Rank(t.Context(), RankQuery{By: ByModel, From: nov, To: nov.AddDate(0, -1, 0)}); err == nil {
		t.Error("Rank of a range that ends before it starts succeeded")
	}
}
