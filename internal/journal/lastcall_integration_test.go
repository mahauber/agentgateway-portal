//go:build integration

package journal

import (
	"io/fs"
	"log/slog"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func named(id, caller, name string, at time.Time) Entry {
	e := entryAt(at, id, caller, "low", "0.5")
	e.CallerKind, e.CallerName = usage.Person, name

	return e
}

func TestJournalWrite_lastCallAndName(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)

	nine := time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC)

	for _, batch := range [][]Entry{
		{named("a", "sub-ada", "ada", nine), named("b", "sub-ada", "", nine.Add(time.Hour))},
		{named("c", "sub-ada", "ada.testperson", nine.Add(-time.Hour))},
		{named("d", "sub-ada", "Ada Testperson", nine.Add(2*time.Hour)), named("e", "sub-bob", "", nine)},
		{named("f", "sub-ada", "", nine.Add(3*time.Hour))},
	} {
		if _, err := j.Write(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}

	if got := scalar[string](t, pool, `SELECT concat_ws(' ', requests, last_call_at, caller_name) FROM journal_daily
		WHERE caller_id = 'sub-ada'`); got != "5 2026-11-10 12:00:00+00 Ada Testperson" {
		t.Errorf("daily sum of sub-ada = %q, want 5 calls, the last at 12:00 and the newest name", got)
	}

	if got := scalar[string](t, pool, `SELECT concat_ws(' ', requests, last_call_at, caller_name) FROM journal_monthly
		WHERE caller_id = 'sub-ada'`); got != "5 2026-11-10 12:00:00+00 Ada Testperson" {
		t.Errorf("monthly sum of sub-ada = %q, want 5 calls, the last at 12:00 and the newest name", got)
	}

	if got := scalar[string](t, pool, `SELECT concat_ws(' ', last_call_at, coalesce(caller_name, '-')) FROM journal_monthly
		WHERE caller_id = 'sub-bob'`); got != "2026-11-10 09:00:00+00 -" {
		t.Errorf("monthly sum of sub-bob = %q, want its last call and no name", got)
	}

	if got := scalar[string](t, pool, `SELECT string_agg(coalesce(caller_name, '-'), ' ' ORDER BY request_id)
		FROM journal_event`); got != "ada - ada.testperson Ada Testperson - -" {
		t.Errorf("names of the calls = %q, want each call's own", got)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO journal_daily (day, requests, input_tokens, output_tokens, caller_kind,
		caller_id, cost_center, model, real_model, cost_eur, client) VALUES
		('2026-11-11', 1, 10, 1, 'person', 'sub-ada', '', 'low', 'low', 0.1, 'agent')`); err != nil {
		t.Fatal(err)
	}

	if got := scalar[string](t, pool, `SELECT concat_ws(' ', requests, last_call_at, caller_name) FROM journal_monthly
		WHERE caller_id = 'sub-ada'`); got != "6 2026-11-10 12:00:00+00 Ada Testperson" {
		t.Errorf("monthly sum of sub-ada after a daily sum without either = %q, want both kept", got)
	}

	monthlyMatchesDaily(t, pool)
}

func TestMigrate_lastCallFromEvents(t *testing.T) {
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
			if name >= "019" {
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

	old := New(pool, Retention{EventMonths: 13, DailyMonths: 13})
	if _, err := old.Maintain(ctx, testNow); err != nil {
		t.Fatal(err)
	}

	for _, sql := range []string{
		`INSERT INTO journal_event (occurred_at, input_tokens, output_tokens, request_id, caller_kind, caller_id,
			cost_center, model, real_model, cost_eur, client, gateway) VALUES
			('2026-11-03T08:00:00Z', 7, 1, 'a', 'person', 'sub-ada', '', 'low', 'low', 1, 'codex', 'default'),
			('2026-11-09T17:30:00Z', 7, 1, 'b', 'person', 'sub-ada', '', 'low', 'low', 1, 'codex', 'default'),
			('2026-10-30T10:00:00Z', 7, 1, 'c', 'person', 'sub-ada', '', 'low', 'low', 1, 'codex', 'default')`,
		`INSERT INTO journal_daily (day, requests, input_tokens, output_tokens, caller_kind, caller_id, cost_center,
			model, real_model, cost_eur, client) VALUES
			('2026-11-03', 1, 7, 1, 'person', 'sub-ada', '', 'low', 'low', 1, 'codex'),
			('2026-11-09', 1, 7, 1, 'person', 'sub-ada', '', 'low', 'low', 1, 'codex'),
			('2026-10-30', 1, 7, 1, 'person', 'sub-ada', '', 'low', 'low', 1, 'codex'),
			('2025-12-30', 1, 7, 1, 'person', 'sub-ada', '', 'low', 'low', 1, 'codex')`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}

	if err := Migrate(ctx, pool, slog.New(slog.DiscardHandler), focus.Migrations()); err != nil {
		t.Fatal(err)
	}

	if got := scalar[string](t, pool, `SELECT string_agg(concat_ws(' ', month, coalesce(last_call_at::text, '-')), ', '
		ORDER BY month) FROM journal_monthly`); got != "2025-12-01 -, 2026-10-01 2026-10-30 10:00:00+00, 2026-11-01 2026-11-09 17:30:00+00" {
		t.Errorf("last calls after the migration = %q, want those of the kept single calls", got)
	}

	monthlyMatchesDaily(t, pool)
}
