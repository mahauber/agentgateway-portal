//go:build integration

package journal

import (
	"fmt"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func priceText(m usage.ModelPrice) string {
	direction := func(p *usage.Price) string {
		if p == nil {
			return "-"
		}

		text := p.PerMillion + "@" + p.At.Format("02T15:04")
		if p.InInput {
			text += "(in input)"
		}

		return text
	}

	return fmt.Sprintf("%s %s %s %s %s %s", m.LastCall.Format("02T15:04"), m.LastState,
		direction(m.Input), direction(m.Output), direction(m.CacheRead), direction(m.CacheWrite))
}

func TestStorePrices(t *testing.T) {
	t.Parallel()

	at := func(d, h int) time.Time { return time.Date(2026, time.November, d, h, 0, 0, 0, time.UTC) }
	n := 0
	call := func(t time.Time, model, realModel string, change func(*Entry)) Entry {
		n++
		e := entryAt(t, fmt.Sprintf("r%02d", n), "team-a", model, "0")
		e.RealModel, e.Gateway = realModel, "default"
		e.InputTokens, e.OutputTokens = 1000, 100
		change(&e)

		return e
	}
	priced := func(cost, input, output string) func(*Entry) {
		return func(e *Entry) {
			e.CostEUR, e.Split = cost, Split{Input: input, Output: output, CacheRead: "0", CacheWrite: "0"}
		}
	}
	unpriced := func(e *Entry) { e.Unpriced = true }

	entries := []Entry{
		call(at(3, 9), "changed", "changed", priced("0.0045", "0.003", "0.0015")),
		call(at(4, 9), "changed", "changed", priced("0.0035", "0.0025", "0.001")),
		call(at(4, 8), "changed", "changed", priced("0.0045", "0.003", "0.0015")),

		call(at(3, 9), "cached", "cached", func(e *Entry) {
			e.CacheRead, e.CacheWrite = 400, 200
			e.CostEUR = "0.00357"
			e.Split = Split{Input: "0.0012", Output: "0.0015", CacheRead: "0.00012", CacheWrite: "0.00075"}
		}),
		call(at(5, 9), "cached", "cached", priced("0.0045", "0.003", "0.0015")),

		call(at(3, 9), "cached-as-input", "cached-as-input", priced("0.0045", "0.003", "0.0015")),
		call(at(4, 9), "cached-as-input", "cached-as-input", func(e *Entry) {
			priced("0.0045", "0.003", "0.0015")(e)
			e.CacheRead = 400
		}),

		call(at(5, 9), "free", "free", func(*Entry) {}),
		call(at(5, 9), "preview", "preview", unpriced),
		call(at(5, 9), "total-only", "total-only", func(e *Entry) { e.CostEUR = "0.0045" }),

		call(at(6, 9), "lost", "lost", priced("0.0045", "0.003", "0.0015")),
		call(at(6, 8), "lost", "lost", priced("0.009", "0.006", "0.003")),
		call(at(6, 10), "lost", "lost", unpriced),
		call(at(6, 11), "lost", "lost", func(e *Entry) { e.CostEUR = "0.0045" }),
		call(at(7, 9), "lost", "lost", unpriced),

		call(at(8, 9), "smart", "fast", priced("0.0002", "0.0001", "0.0001")),
		call(at(8, 9), "smart", "strong", priced("0.02", "0.01", "0.01")),

		call(at(9, 9), "changed", "changed", func(e *Entry) {
			priced("0.009", "0.006", "0.003")(e)
			e.Gateway = "remote"
		}),
		call(at(1, 9), "old", "old", priced("0.0045", "0.003", "0.0015")),
	}

	j, _ := openJournal(t, Retention{EventMonths: 1, DailyMonths: 13}, testNow)
	if _, err := j.Write(t.Context(), entries); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		gateway string
		want    map[string]string
	}{
		{gateway: "default", want: map[string]string{
			"changed/changed":                 "04T09:00 priced 2.5@04T09:00 10@04T09:00 - -",
			"cached/cached":                   "05T09:00 priced 3@05T09:00 15@05T09:00 0.3@03T09:00 3.75@03T09:00",
			"cached-as-input/cached-as-input": "04T09:00 priced 3@03T09:00 15@04T09:00 0@04T09:00(in input) -",
			"free/free":                       "05T09:00 priced 0@05T09:00 0@05T09:00 - -",
			"preview/preview":                 "05T09:00 unpriced - - - -",
			"total-only/total-only":           "05T09:00 unsplit - - - -",
			"lost/lost":                       "07T09:00 unpriced 3@06T09:00 15@06T09:00 - -",
			"smart/fast":                      "08T09:00 priced 0.1@08T09:00 1@08T09:00 - -",
			"smart/strong":                    "08T09:00 priced 10@08T09:00 100@08T09:00 - -",
		}},
		{gateway: "remote", want: map[string]string{
			"changed/changed": "09T09:00 priced 6@09T09:00 30@09T09:00 - -",
		}},
		{gateway: "none", want: map[string]string{}},
	}

	for _, tt := range tests {
		t.Run(tt.gateway, func(t *testing.T) {
			t.Parallel()

			prices, err := j.Prices(t.Context(), tt.gateway, at(2, 23))
			if err != nil {
				t.Fatal(err)
			}

			if len(prices) != len(tt.want) {
				t.Errorf("Prices() returned %d models, want %d", len(prices), len(tt.want))
			}

			for _, p := range prices {
				name := p.Model + "/" + p.RealModel
				if got := priceText(p); got != tt.want[name] {
					t.Errorf("%s = %q, want %q", name, got, tt.want[name])
				}
			}
		})
	}
}

func TestStorePrices_dailySumsWithoutLastCall(t *testing.T) {
	t.Parallel()

	j, pool := openJournal(t, Retention{EventMonths: 1, DailyMonths: 13}, testNow)

	e := entryAt(testNow, "r1", "team-a", "chat", "0.0005")
	e.Split = Split{Input: "0.0003", Output: "0.0002", CacheRead: "0", CacheWrite: "0"}

	if _, err := j.Write(t.Context(), []Entry{e}); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(t.Context(), "UPDATE journal_daily SET last_call_at = NULL"); err != nil {
		t.Fatal(err)
	}

	prices, err := j.Prices(t.Context(), "default", testNow.Add(-usage.PriceWindow))
	if err != nil || len(prices) != 1 {
		t.Fatalf("Prices() = %+v, %v; want one model", prices, err)
	}

	if got, want := priceText(prices[0]), "10T12:00 priced 3@10T12:00 20@10T12:00 - -"; got != want {
		t.Errorf("Prices() = %q, want %q", got, want)
	}
}

func TestPriceWindow_withinKeptCalls(t *testing.T) {
	t.Parallel()

	for day := range 366 {
		now := time.Date(2027, time.January, 1+day, 23, 59, 0, 0, time.UTC)
		since := now.Add(-usage.PriceWindow).Truncate(24 * time.Hour)

		if kept := (Retention{EventMonths: 1}).EventsKeptFrom(now); since.Before(kept) {
			t.Errorf("the window at %s starts at %s, before the calls kept from %s", now, since, kept)
		}
	}
}
