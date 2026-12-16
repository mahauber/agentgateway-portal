//go:build integration

package journal

import (
	"io/fs"
	"log/slog"
	"reflect"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func tagged(caller, id string, when time.Time, cost string, tags map[string]string) Entry {
	return Entry{
		OccurredAt: when, RequestID: id, CallerKind: usage.VirtualKey, CallerID: caller, CostCenter: "CC-1",
		Model: "low", RealModel: "spark-base", InputTokens: 100, OutputTokens: 10, CostEUR: cost, HTTPStatus: 200,
		Client: "openai", Tags: tags,
	}
}

func TestStore_tags(t *testing.T) {
	t.Parallel()

	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	at := func(h int) time.Time { return time.Date(2026, time.November, 9, h, 0, 0, 0, time.UTC) }
	alpha, beta := map[string]string{"project": "alpha", "environment": "prod"}, map[string]string{"project": "beta"}

	for _, batch := range [][]Entry{
		{tagged("team-a", "a2", at(14), "0.25", beta), tagged("team-b", "b1", at(9), "0.5", nil)},
		{tagged("team-a", "a1", at(8), "0.5", alpha), tagged("team-a", "a0", at(7), "0.5", nil)},
		{tagged("team-a", "a3", at(15), "0.25", beta)},
	} {
		if _, err := j.Write(t.Context(), batch); err != nil {
			t.Fatal(err)
		}
	}

	sumsMatchEvents(t, pool)
	monthlyMatchesDaily(t, pool)

	if got := scalar[string](t, pool, "SELECT string_agg(request_id || '=' || coalesce(tags::text, '-'), ' ' ORDER BY request_id) FROM journal_event"); got != `a0=- a1={"project": "alpha", "environment": "prod"} a2={"project": "beta"} a3={"project": "beta"} b1=-` {
		t.Errorf("event tags = %s", got)
	}

	if got := scalar[string](t, pool, `SELECT string_agg(concat_ws(' ', tags::text, requests, cost_eur), ', ' ORDER BY tags)
		FROM journal_daily WHERE caller_id = 'team-a'`); got != `{} 1 0.5, {"project": "beta"} 2 0.50, {"project": "alpha", "environment": "prod"} 1 0.5` {
		t.Errorf("the daily sums of team-a are %s, want one per set of tags with its own calls and cost", got)
	}

	if got := scalar[string](t, pool, "SELECT tags::text FROM journal_daily WHERE caller_id = 'team-b'"); got != "{}" {
		t.Errorf("the daily sum of team-b carries %s, want none", got)
	}

	if got := scalar[string](t, pool, `SELECT string_agg(concat_ws(' ', tags::text, calls, cost), ', ' ORDER BY tags)
		FROM usage_monthly WHERE caller = 'team-a'`); got != `{} 1 0.5, {"project": "beta"} 2 0.50, {"project": "alpha", "environment": "prod"} 1 0.5` {
		t.Errorf("the monthly sums of team-a are %s, want one per set of tags", got)
	}

	day := at(0)

	for _, tt := range []struct {
		tags  map[string]string
		calls int64
		cost  money.Units
	}{
		{nil, 5, 200_000},
		{beta, 2, 50_000},
		{map[string]string{"project": "alpha"}, 1, 50_000},
		{map[string]string{"environment": "prod"}, 1, 50_000},
		{map[string]string{"project": "beta", "environment": "prod"}, 0, 0},
	} {
		s, err := j.Summary(t.Context(), day, day, "", tt.tags)
		if err != nil || s.Calls != tt.calls || s.Cost != tt.cost {
			t.Errorf("Summary(%v) = %+v, %v; want %d calls of %d units", tt.tags, s, err, tt.calls, tt.cost)
		}
	}

	calls, err := j.Calls(t.Context(), CallQuery{From: day, To: day.Add(24 * time.Hour), Tags: map[string]string{"project": "alpha"}, Limit: 10})
	if err != nil || len(calls) != 1 || calls[0].RequestID != "a1" || !reflect.DeepEqual(calls[0].Tags, alpha) {
		t.Errorf("Calls(project=alpha) = %+v, %v; want a1 with its tags", calls, err)
	}

	calls, err = j.Calls(t.Context(), CallQuery{From: day, To: day.Add(24 * time.Hour), Limit: 10})
	if err != nil || len(calls) != 5 || calls[4].Tags != nil {
		t.Errorf("Calls() = %+v, %v; want five, the oldest without tags", calls, err)
	}

	for _, view := range []string{"focus_v1_5", "focus_v1_4"} {
		if got := scalar[string](t, pool, `SELECT string_agg(concat_ws(' ', p, n, cost), ', ' ORDER BY p) FROM (
			SELECT coalesce("Tags"->>'agentgateway/project', '-') AS p, count(*) AS n, sum("BilledCost") AS cost
			FROM `+view+` WHERE "Tags"->>'agentgateway/caller' = 'team-a' GROUP BY 1) AS r`); got != "- 2 0.5, alpha 2 0.5, beta 2 0.50" {
			t.Errorf("%s rows of team-a per project = %s, want two rows and the exact cost of each set of tags", view, got)
		}
	}

	if got := scalar[string](t, pool, `SELECT "Tags"::text FROM focus_v1_5 WHERE "PrincipalId" = 'virtual_key:team-a'
		AND "Tags"->>'agentgateway/project' = 'beta' LIMIT 1`); got != `{"agentgateway/caller": "team-a", "agentgateway/client": "openai", "agentgateway/gateway": "default", "agentgateway/project": "beta", "agentgateway/caller_kind": "virtual_key", "agentgateway/cost_center": "CC-1"}` {
		t.Errorf("FOCUS tags of team-a's project beta = %s", got)
	}

	if got := scalar[string](t, pool, `SELECT "Tags"::text FROM focus_v1_4 WHERE "Tags"->>'agentgateway/caller' = 'team-b' LIMIT 1`); got != `{"agentgateway/caller": "team-b", "agentgateway/client": "openai", "agentgateway/gateway": "default", "agentgateway/caller_kind": "virtual_key", "agentgateway/cost_center": "CC-1"}` {
		t.Errorf("FOCUS tags of team-b = %s", got)
	}
}

func TestMigrate_tagsSplitDailySums(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	pool, err := Open(ctx, freshDatabase(t))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(pool.Close)

	before := fstest.MapFS{}

	for _, set := range []fs.FS{Migrations(), focus.Migrations()} {
		names, err := fs.Glob(set, "*.sql")
		if err != nil {
			t.Fatal(err)
		}

		for _, name := range names {
			if name >= "016" {
				continue
			}

			body, err := fs.ReadFile(set, name)
			if err != nil {
				t.Fatal(err)
			}

			before[name] = &fstest.MapFile{Data: body}
		}
	}

	migrateOnly(t, pool, before)

	if _, err := pool.Exec(ctx, `INSERT INTO journal_daily (day, requests, input_tokens, output_tokens, caller_kind,
		caller_id, cost_center, model, real_model, cost_eur, client, tags, tags_at) VALUES
		('2026-11-09', 3, 300, 30, 'virtual_key', 'team-a', 'CC-1', 'low', 'spark-base', 1.5, 'openai',
			'{"project": "beta"}', '2026-11-09T15:00:00Z'),
		('2026-11-10', 1, 100, 10, 'virtual_key', 'team-a', 'CC-1', 'low', 'spark-base', 0.5, 'openai', NULL, NULL),
		('2026-11-09', 2, 200, 20, 'virtual_key', 'team-b', 'CC-1', 'low', 'spark-base', 1, 'openai', NULL, NULL)`); err != nil {
		t.Fatal(err)
	}

	if err := Migrate(ctx, pool, slog.New(slog.DiscardHandler), focus.Migrations()); err != nil {
		t.Fatal(err)
	}

	monthlyMatchesDaily(t, pool)

	if got := scalar[string](t, pool, `SELECT string_agg(concat_ws(' ', caller_id, tags::text, requests), ', '
		ORDER BY caller_id, tags) FROM journal_monthly`); got != `team-a {} 1, team-a {"project": "beta"} 3, team-b {} 2` {
		t.Errorf("monthly sums after the migration = %s, want those of team-a split by its tags", got)
	}

	if n := scalar[int64](t, pool, `SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'journal_daily' AND column_name = 'tags_at'`); n != 0 {
		t.Errorf("journal_daily keeps tags_at")
	}

	j := New(pool, Retention{EventMonths: 13, DailyMonths: 13})
	if _, err := j.Maintain(ctx, testNow); err != nil {
		t.Fatal(err)
	}

	noon := time.Date(2026, time.November, 10, 12, 0, 0, 0, time.UTC)
	if _, err := j.Write(ctx, []Entry{
		tagged("team-a", "a1", noon, "0.5", nil),
		tagged("team-a", "a2", noon.Add(time.Hour), "0.5", map[string]string{"project": "beta"}),
	}); err != nil {
		t.Fatal(err)
	}

	monthlyMatchesDaily(t, pool)

	if got := scalar[string](t, pool, `SELECT string_agg(concat_ws(' ', tags::text, requests, cost_eur), ', ' ORDER BY tags)
		FROM journal_daily WHERE caller_id = 'team-a' AND day = '2026-11-10'`); got != `{} 2 1.0, {"project": "beta"} 1 0.5` {
		t.Errorf("daily sums of team-a on November 10 = %s, want the untagged sums merged and beta apart", got)
	}
}
