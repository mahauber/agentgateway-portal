//go:build integration

package journal

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func monthlyMatchesDaily(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()

	diff := scalar[int64](t, pool, `
		WITH expected AS (
			SELECT date_trunc('month', day::timestamp)::date AS month, caller_kind, caller_id, cost_center, model,
				real_model, client, gateway, tags, sum(requests) AS requests, sum(unpriced_requests) AS unpriced_requests,
				sum(input_tokens) AS input_tokens, sum(output_tokens) AS output_tokens,
				sum(cache_read_tokens) AS cache_read_tokens, sum(cache_write_tokens) AS cache_write_tokens,
				sum(cost_eur) AS cost_eur, sum(cost_input_eur) AS cost_input_eur, sum(cost_output_eur) AS cost_output_eur,
				sum(cost_cache_read_eur) AS cost_cache_read_eur, sum(cost_cache_write_eur) AS cost_cache_write_eur
			FROM journal_daily GROUP BY 1, 2, 3, 4, 5, 6, 7, 8, 9
		), actual AS (
			SELECT month, caller_kind, caller_id, cost_center, model, real_model, client, gateway, tags, requests, unpriced_requests,
				input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_eur, cost_input_eur,
				cost_output_eur, cost_cache_read_eur, cost_cache_write_eur FROM journal_monthly
		)
		SELECT count(*) FROM ((SELECT * FROM expected EXCEPT SELECT * FROM actual)
			UNION ALL (SELECT * FROM actual EXCEPT SELECT * FROM expected)) d`)
	if diff != 0 {
		t.Errorf("%d monthly sums differ from the daily sums", diff)
	}
}

func TestMonthly_followsDaily(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)

	priced := entryAt(time.Date(2026, time.November, 3, 9, 0, 0, 0, time.UTC), "a", "hr", "low", "0.25")
	priced.Split = Split{Input: "0.1", Output: "0.1", CacheRead: "0.04", CacheWrite: "0.01"}
	sameMonth := entryAt(time.Date(2026, time.November, 20, 9, 0, 0, 0, time.UTC), "b", "hr", "low", "0.5")
	nextMonth := entryAt(time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC), "c", "hr", "low", "1")
	unpriced := entryAt(time.Date(2026, time.November, 4, 9, 0, 0, 0, time.UTC), "d", "hr", "preview", "0")
	unpriced.Unpriced = true

	for range 2 {
		if _, err := j.Write(ctx, []Entry{priced, sameMonth, nextMonth, unpriced}); err != nil {
			t.Fatal(err)
		}
	}

	if got := scalar[string](t, pool, `SELECT concat_ws(' ', requests, cost_eur, cost_input_eur, unpriced_requests)
		FROM journal_monthly WHERE month = '2026-11-01' AND model = 'low'`); got != "2 0.75 0.1 0" {
		t.Errorf("November of low = %q, want 2 calls, 0.75, 0.1 input, 0 unpriced", got)
	}

	if got := scalar[int64](t, pool, `SELECT unpriced_requests FROM journal_monthly WHERE model = 'preview'`); got != 1 {
		t.Errorf("preview has %d unpriced calls, want 1", got)
	}

	monthlyMatchesDaily(t, pool)

	for _, sql := range []string{
		`UPDATE journal_daily SET cost_center = 'CC-7' WHERE day = '2026-11-20'`,
		`UPDATE journal_daily SET requests = requests + 1, cost_eur = cost_eur + 1 WHERE day = '2026-11-03'`,
		`UPDATE journal_daily SET tags = '{"project": "beta"}' WHERE day = '2026-12-01'`,
		`DELETE FROM journal_daily WHERE day = '2026-12-01'`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}

		monthlyMatchesDaily(t, pool)
	}

	if n := scalar[int64](t, pool, `SELECT count(*) FROM journal_monthly WHERE month = '2026-12-01'`); n != 0 {
		t.Errorf("December keeps %d monthly sums after its daily sums were deleted, want 0", n)
	}

	if got := scalar[string](t, pool, `SELECT string_agg(concat_ws(' ', cost_center, calls, cost), ', ' ORDER BY cost_center)
		FROM usage_monthly WHERE model = 'low'`); got != " 2 1.25, CC-7 1 0.5" {
		t.Errorf("usage_monthly of low = %q, want the calls and cost of each cost centre", got)
	}
}
