//go:build integration

package journal

import (
	"io/fs"
	"log/slog"
	"slices"
	"strconv"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func gatewayEntries() []Entry {
	at := func(d, h int) time.Time { return time.Date(2026, time.November, d, h, 0, 0, 0, time.UTC) }
	key := func(gateway string, when time.Time, id, cost string, unpriced bool) Entry {
		return Entry{
			OccurredAt: when, RequestID: id, CallerKind: usage.VirtualKey, CallerID: "team-a", CostCenter: "CC-1",
			Model: "low", RealModel: "spark-base", InputTokens: 100, OutputTokens: 10, CostEUR: cost, HTTPStatus: 200,
			Client: "openai", Gateway: gateway, Unpriced: unpriced,
		}
	}

	return []Entry{
		key("", at(9, 8), "d1", "0.5", false),
		key("default", at(9, 9), "d2", "0.5", false),
		key("staging", at(9, 8), "s1", "0.25", false),
		key("staging", at(9, 9), "s2", "0", true),
		key("staging", at(9, 10), "s3", "0", true),
	}
}

func TestStore_gateways(t *testing.T) {
	t.Parallel()

	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	if _, err := j.Write(t.Context(), gatewayEntries()); err != nil {
		t.Fatal(err)
	}

	sumsMatchEvents(t, pool)
	monthlyMatchesDaily(t, pool)

	if n := scalar[int64](t, pool, "SELECT count(*) FROM journal_daily WHERE caller_id = 'team-a'"); n != 2 {
		t.Errorf("team-a has %d daily rows, want one per gateway", n)
	}

	november := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)

	for _, tt := range []struct {
		gateway string
		spend   money.Units
		calls   int64
	}{{"default", 100_000, 2}, {"staging", 25_000, 3}, {"", 125_000, 5}, {"other", 0, 0}} {
		totals, err := j.Totals(t.Context(), tt.gateway, usage.VirtualKey, november)
		if err != nil {
			t.Fatal(err)
		}

		if got := totals["team-a"]; got.Spend != tt.spend || got.Calls != tt.calls {
			t.Errorf("Totals(%q) = %+v, want spend %d over %d calls", tt.gateway, got, tt.spend, tt.calls)
		}

		d, err := j.Detail(t.Context(), tt.gateway, usage.VirtualKey, "team-a", november)
		if err != nil || d.Calls != tt.calls || d.Tokens.Input != tt.calls*100 {
			t.Errorf("Detail(%q) = %+v, %v; want %d calls", tt.gateway, d, err, tt.calls)
		}
	}

	day := time.Date(2026, time.November, 9, 0, 0, 0, 0, time.UTC)

	all, err := j.Summary(t.Context(), day, day, "", nil)
	if err != nil {
		t.Fatal(err)
	}

	expected := []GatewaySummary{{Gateway: "default", Cost: 100_000, Calls: 2}, {Gateway: "staging", Cost: 25_000, Calls: 3}}
	if all.Cost != 125_000 || !slices.Equal(all.ByGateway, expected) {
		t.Errorf("Summary() = %d by %+v, want 125000 by %+v", all.Cost, all.ByGateway, expected)
	}

	staging, err := j.Summary(t.Context(), day, day, "staging", nil)
	if err != nil || staging.Cost != 25_000 || staging.Calls != 3 || staging.Unpriced != 2 || len(staging.ByGateway) != 1 {
		t.Errorf("Summary(staging) = %+v, %v; want 25000 over 3 calls, 2 unpriced", staging, err)
	}

	since := time.Date(2026, time.November, 8, 0, 0, 0, 0, time.UTC)

	losses, err := j.PriceLosses(t.Context(), since, "", "", "")
	if err != nil || len(losses) != 1 || losses[0].Gateway != "staging" || losses[0].Unpriced != 2 {
		t.Errorf("PriceLosses() = %+v, %v; want the loss of staging alone", losses, err)
	}

	if losses, err := j.PriceLosses(t.Context(), since, "default", "", ""); err != nil || len(losses) != 0 {
		t.Errorf("PriceLosses(default) = %+v, %v; want none, the default gateway kept its price", losses, err)
	}

	if losses, err := j.PriceLosses(t.Context(), since, "staging", usage.VirtualKey, "team-a"); err != nil || len(losses) != 1 {
		t.Errorf("PriceLosses(staging, team-a) = %+v, %v; want one", losses, err)
	}
}

func TestMigrate_gatewayKeepsExistingRows(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	pool, err := Open(ctx, freshDatabase(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	before := fstest.MapFS{}

	for _, set := range []fs.FS{Migrations(), focus.Migrations()} {
		names, err := fs.Glob(set, "*.sql")
		if err != nil {
			t.Fatal(err)
		}

		for _, name := range names {
			if n, _ := strconv.Atoi(name[:3]); n > 11 {
				continue
			}

			data, err := fs.ReadFile(set, name)
			if err != nil {
				t.Fatal(err)
			}

			before[name] = &fstest.MapFile{Data: data}
		}
	}

	migrateOnly(t, pool, before)

	old := New(pool, Retention{EventMonths: 13, DailyMonths: 13})
	if _, err := pool.Exec(ctx, `CREATE TABLE journal_event_2026_11 PARTITION OF journal_event
		FOR VALUES FROM ('2026-11-01T00:00:00Z') TO ('2026-12-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO journal_event (occurred_at, input_tokens, output_tokens, request_id,
		caller_kind, caller_id, cost_center, model, real_model, cost_eur, client) VALUES
		('2026-11-10T08:00:00Z', 1, 1, 'old', 'virtual_key', 'team-a', '', 'low', 'spark-base', 1, 'openai')`); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO journal_daily (day, requests, input_tokens, output_tokens, caller_kind,
		caller_id, cost_center, model, real_model, cost_eur, client) VALUES
		('2026-11-10', 1, 1, 1, 'virtual_key', 'team-a', '', 'low', 'spark-base', 1, 'openai')`); err != nil {
		t.Fatal(err)
	}

	if err := Migrate(ctx, pool, slog.New(slog.DiscardHandler), focus.Migrations()); err != nil {
		t.Fatal(err)
	}

	for _, table := range []string{"journal_event", "journal_daily", "journal_monthly", "usage_monthly", "focus_token_charge"} {
		if g := scalar[string](t, pool, "SELECT string_agg(DISTINCT gateway, ',') FROM "+table); g != "default" {
			t.Errorf("%s has the gateways %q after the migration, want default", table, g)
		}
	}

	tag := scalar[string](t, pool, `SELECT "Tags"->>'agentgateway/gateway' FROM focus_v1_5 LIMIT 1`)
	if tag != "default" {
		t.Errorf("the FOCUS tag agentgateway/gateway is %q, want default", tag)
	}

	e := Entry{
		OccurredAt: time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC), RequestID: "new", CallerKind: usage.VirtualKey,
		CallerID: "team-a", Model: "low", RealModel: "spark-base", InputTokens: 1, OutputTokens: 1, CostEUR: "1",
		HTTPStatus: 200, Client: "openai",
	}

	if n, err := old.Write(ctx, []Entry{e}); err != nil || n != 1 {
		t.Fatalf("write: %d new, %v", n, err)
	}

	if n := scalar[int64](t, pool, "SELECT requests FROM journal_daily WHERE caller_id = 'team-a' AND gateway = 'default'"); n != 2 {
		t.Errorf("the daily sum of the default gateway has %d calls, want the old and the new one", n)
	}

	monthlyMatchesDaily(t, pool)
}
