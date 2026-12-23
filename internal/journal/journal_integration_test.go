//go:build integration

package journal

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math/big"
	mrand "math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"

	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func adminExec(t *testing.T, admin, sql string) {
	t.Helper()

	ctx := context.Background()

	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}

	_, err = conn.Exec(ctx, sql)
	if err = errors.Join(err, conn.Close(ctx)); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func freshDatabase(t *testing.T) string {
	t.Helper()

	admin := os.Getenv("TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("TEST_DATABASE_URL is not set; run mise run test:db")
	}

	name := "journal_test_" + strings.ToLower(rand.Text())
	adminExec(t, admin, "CREATE DATABASE "+name)
	t.Cleanup(func() { adminExec(t, admin, "DROP DATABASE "+name+" WITH (FORCE)") })

	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}

	u.Path = "/" + name

	return u.String()
}

func openJournal(t *testing.T, retention Retention, now time.Time) (*Store, *pgxpool.Pool) {
	t.Helper()

	ctx := t.Context()

	pool, err := Open(ctx, freshDatabase(t))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(pool.Close)

	if err := Migrate(ctx, pool, slog.New(slog.DiscardHandler), focus.Migrations()); err != nil {
		t.Fatal(err)
	}

	j := New(pool, retention)
	if _, err := j.Maintain(ctx, now); err != nil {
		t.Fatal(err)
	}

	return j, pool
}

func entryAt(at time.Time, id, caller, model, cost string) Entry {
	return Entry{
		OccurredAt: at, RequestID: id, CallerKind: usage.Agent, CallerID: caller, Model: model, RealModel: model,
		InputTokens: 100, OutputTokens: 10, CostEUR: cost, HTTPStatus: 200, Client: ClientAgent,
	}
}

func scalar[T any](t *testing.T, pool *pgxpool.Pool, sql string, args ...any) T {
	t.Helper()

	var v T
	if err := pool.QueryRow(t.Context(), sql, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}

	return v
}

func sumsMatchEvents(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()

	diff := scalar[int64](t, pool, `
		WITH expected AS (
			SELECT caller_kind, caller_id, (occurred_at AT TIME ZONE 'UTC')::date AS day, cost_center, model,
				real_model, client, gateway, coalesce(tags, '{}') AS tags, count(*) AS requests,
				sum(input_tokens) AS input_tokens, sum(output_tokens) AS output_tokens, sum(cost_eur) AS cost_eur,
				sum(cache_read_tokens) AS cache_read_tokens, sum(cache_write_tokens) AS cache_write_tokens,
				sum(cost_input_eur) AS cost_input_eur, sum(cost_output_eur) AS cost_output_eur,
				sum(cost_cache_read_eur) AS cost_cache_read_eur, sum(cost_cache_write_eur) AS cost_cache_write_eur
			FROM journal_event GROUP BY 1, 2, 3, 4, 5, 6, 7, 8, 9
		), actual AS (
			SELECT caller_kind, caller_id, day, cost_center, model, real_model, client, gateway, tags, requests, input_tokens,
				output_tokens, cost_eur, cache_read_tokens, cache_write_tokens, cost_input_eur, cost_output_eur,
				cost_cache_read_eur, cost_cache_write_eur FROM journal_daily
		)
		SELECT count(*) FROM ((SELECT * FROM expected EXCEPT SELECT * FROM actual)
			UNION ALL (SELECT * FROM actual EXCEPT SELECT * FROM expected)) d`)
	if diff != 0 {
		t.Errorf("%d daily sums differ from the events", diff)
	}
}

func TestMigrate_concurrent(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	pool, err := Open(ctx, freshDatabase(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var wg sync.WaitGroup

	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() { errs[i] = Migrate(ctx, pool, slog.New(slog.DiscardHandler), focus.Migrations()) })
	}

	wg.Wait()

	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	all, err := checkMigrations(Migrations(), focus.Migrations())
	if err != nil {
		t.Fatal(err)
	}

	if n := scalar[int64](t, pool, "SELECT count(*) FROM schema_migration WHERE app = 'journal'"); n != int64(len(all)) {
		t.Errorf("schema_migration has %d rows for journal, want %d", n, len(all))
	}
}

func TestMigrate_clientKeepsExistingRows(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	pool, err := Open(ctx, freshDatabase(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	first, err := fs.ReadFile(Migrations(), "001_journal.sql")
	if err != nil {
		t.Fatal(err)
	}

	migrateOnly(t, pool, fstest.MapFS{"001_journal.sql": {Data: first}})

	for _, sql := range []string{
		`CREATE TABLE journal_event_2026_11 PARTITION OF journal_event
			FOR VALUES FROM ('2026-11-01T00:00:00Z') TO ('2026-12-01T00:00:00Z')`,
		`INSERT INTO journal_event (occurred_at, input_tokens, output_tokens, request_id, caller_kind, caller_id,
			cost_center, model, real_model, cost_eur) VALUES ('2026-11-10T08:00:00Z', 1, 1, 'old', 'agent', 'hr', '', 'low', 'spark-base', 1)`,
		`INSERT INTO journal_daily (day, requests, input_tokens, output_tokens, caller_kind, caller_id, cost_center,
			model, real_model, cost_eur) VALUES ('2026-11-10', 1, 1, 1, 'agent', 'hr', '', 'low', 'spark-base', 1)`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}

	if err := Migrate(ctx, pool, slog.New(slog.DiscardHandler), focus.Migrations()); err != nil {
		t.Fatal(err)
	}

	event := scalar[string](t, pool, "SELECT client FROM journal_event WHERE request_id = 'old'")
	daily := scalar[string](t, pool, "SELECT client FROM journal_daily WHERE caller_id = 'hr'")

	if event != ClientUnknown || daily != ClientUnknown {
		t.Errorf("existing rows have client %q and %q, want unknown", event, daily)
	}

	j := New(pool, Retention{EventMonths: 13, DailyMonths: 13})
	e := entryAt(time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC), "new", "hr", "low", "1")
	e.RealModel = "spark-base"

	if n, err := j.Write(ctx, []Entry{e}); err != nil || n != 1 {
		t.Fatalf("write: %d new, %v", n, err)
	}

	if n := scalar[int64](t, pool, "SELECT count(*) FROM journal_daily WHERE caller_id = 'hr' AND day = '2026-11-10'"); n != 2 {
		t.Errorf("hr has %d daily rows on 2026-11-10, want one for unknown and one for agent", n)
	}
}

func poolBefore003(t *testing.T) *pgxpool.Pool {
	t.Helper()

	ctx := t.Context()

	pool, err := Open(ctx, freshDatabase(t))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(pool.Close)

	first, err := fs.ReadFile(Migrations(), "001_journal.sql")
	if err != nil {
		t.Fatal(err)
	}

	second, err := fs.ReadFile(Migrations(), "002_client.sql")
	if err != nil {
		t.Fatal(err)
	}

	migrateOnly(t, pool, fstest.MapFS{"001_journal.sql": {Data: first}, "002_client.sql": {Data: second}})

	for _, sql := range []string{
		`CREATE TABLE journal_event_2026_11 PARTITION OF journal_event
			FOR VALUES FROM ('2026-11-01T00:00:00Z') TO ('2026-12-01T00:00:00Z')`,
		`INSERT INTO journal_event (occurred_at, input_tokens, output_tokens, request_id, caller_kind, caller_id,
			cost_center, model, real_model, cost_eur, client) VALUES ('2026-11-10T08:00:00Z', 7, 1, 'old', 'agent',
			'hr', '', 'low', 'spark-base', 1, 'agent')`,
		`INSERT INTO journal_daily (day, requests, input_tokens, output_tokens, caller_kind, caller_id, cost_center,
			model, real_model, cost_eur, client) VALUES ('2026-11-10', 1, 7, 1, 'agent', 'hr', '', 'low', 'spark-base', 1, 'agent')`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}

	if err := Migrate(ctx, pool, slog.New(slog.DiscardHandler), focus.Migrations()); err != nil {
		t.Fatal(err)
	}

	return pool
}

func TestMigrate_cacheTokensKeepExistingRows(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	pool := poolBefore003(t)

	if n := scalar[int64](t, pool, "SELECT cache_read_tokens + cache_write_tokens FROM journal_event WHERE request_id = 'old'"); n != 0 {
		t.Errorf("an event from before migration 003 has %d cache tokens, want 0", n)
	}

	e := entryAt(time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC), "new", "hr", "low", "1")
	e.RealModel, e.InputTokens, e.CacheRead, e.CacheWrite = "spark-base", 1000, 600, 50

	j := New(pool, Retention{EventMonths: 13, DailyMonths: 13})
	for range 2 {
		if _, err := j.Write(ctx, []Entry{e}); err != nil {
			t.Fatal(err)
		}
	}

	var in, read, write int64
	if err := pool.QueryRow(ctx, `SELECT input_tokens, cache_read_tokens, cache_write_tokens FROM journal_daily
		WHERE caller_id = 'hr' AND day = '2026-11-10'`).Scan(&in, &read, &write); err != nil {
		t.Fatal(err)
	}

	if in != 1007 || read != 600 || write != 50 {
		t.Errorf("daily sums = %d input, %d cache read, %d cache write; want 1007, 600 and 50", in, read, write)
	}

	if _, err := pool.Exec(ctx, `UPDATE journal_event SET cache_read_tokens = -1 WHERE request_id = 'new'`); err == nil {
		t.Error("a negative cache read count was accepted")
	}

	sumsMatchEvents(t, pool)
}

func TestMigrate_costSplitKeepsExistingRows(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	pool := poolBefore003(t)

	if split := scalar[string](t, pool, `SELECT concat_ws(' ', cost_input_eur, cost_output_eur, cost_cache_read_eur,
		cost_cache_write_eur, cost_eur) FROM journal_event WHERE request_id = 'old'`); split != "0 0 0 0 1" {
		t.Errorf("an event from before migration 005 has the split and total %q, want 0 0 0 0 1", split)
	}

	j := New(pool, Retention{EventMonths: 13, DailyMonths: 13})
	split := entryAt(time.Date(2026, time.November, 10, 9, 0, 0, 0, time.UTC), "split", "hr", "low", "0.0342000")
	split.RealModel = "spark-base"
	split.Split = Split{Input: "0.0135000", Output: "0.0160000", CacheRead: "0.0030000", CacheWrite: "0.0017000"}
	unsplit := entryAt(time.Date(2026, time.November, 10, 10, 0, 0, 0, time.UTC), "unsplit", "hr", "low", "0.5")
	unsplit.RealModel = "spark-base"

	for range 2 {
		if _, err := j.Write(ctx, []Entry{split, unsplit}); err != nil {
			t.Fatal(err)
		}
	}

	if daily := scalar[string](t, pool, `SELECT concat_ws(' ', cost_input_eur, cost_output_eur, cost_cache_read_eur,
		cost_cache_write_eur, cost_eur) FROM journal_daily WHERE caller_id = 'hr' AND client = 'agent'`); daily != "0.0135000 0.0160000 0.0030000 0.0017000 1.5342000" {
		t.Errorf("daily split and total = %q, want 0.0135000 0.0160000 0.0030000 0.0017000 1.5342000", daily)
	}

	for _, sql := range []string{
		`UPDATE journal_event SET cost_input_eur = cost_input_eur + 0.0000001 WHERE request_id = 'split'`,
		`UPDATE journal_event SET cost_input_eur = 0.6, cost_output_eur = -0.1 WHERE request_id = 'unsplit'`,
		`UPDATE journal_event SET cost_input_eur = 0.4 WHERE request_id = 'unsplit'`,
	} {
		if _, err := pool.Exec(ctx, sql); err == nil {
			t.Errorf("%s was accepted", sql)
		}
	}

	sumsMatchEvents(t, pool)
	monthlyMatchesDaily(t, pool)
}

func TestJournalMaintain_partitions(t *testing.T) {
	t.Parallel()

	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)

	expected := []string{"journal_event_2026_10", "journal_event_2026_11", "journal_event_2026_12", "journal_event_2027_01"}

	rows, err := pool.Query(t.Context(), `SELECT c.relname FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid WHERE i.inhparent = 'journal_event'::regclass ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}

	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(names, expected) {
		t.Errorf("partitions = %q, want %q", names, expected)
	}

	var wg sync.WaitGroup

	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() {
			var done Maintenance

			done, errs[i] = j.Maintain(t.Context(), testNow)
			if len(done.Created) > 0 {
				errs[i] = fmt.Errorf("a second run created %q", done.Created)
			}
		})
	}

	wg.Wait()

	for _, err := range errs {
		if err != nil {
			t.Error(err)
		}
	}

	nextMonth, err := j.Maintain(t.Context(), testNow.AddDate(0, 1, 0))
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(nextMonth.Created, []string{"journal_event_2027_02"}) {
		t.Errorf("a month later the run created %q, want only journal_event_2027_02", nextMonth.Created)
	}
}

func TestJournalWrite_duplicates(t *testing.T) {
	t.Parallel()

	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	ctx := t.Context()
	at := testNow.Add(-time.Minute)
	batch := []Entry{
		entryAt(at, "a", "it-helpdesk", "spark-base", "0.001"),
		entryAt(at, "b", "it-helpdesk", "spark-base", "0.002"),
		entryAt(at.Add(-24*time.Hour), "c", "hr", "spark-base", "0.000000000000000000000000000001"),
	}

	for i, expected := range []int{3, 0} {
		if n, err := j.Write(ctx, batch); err != nil || n != expected {
			t.Fatalf("write %d: %d new, %v; want %d new", i+1, n, err, expected)
		}
	}

	twice := []Entry{entryAt(at, "d", "hr", "spark-base", "1"), entryAt(at, "d", "hr", "spark-base", "1")}
	if n, err := j.Write(ctx, twice); err != nil || n != 1 {
		t.Fatalf("a batch with one entry twice: %d new, %v; want 1 new", n, err)
	}

	if n := scalar[int64](t, pool, "SELECT count(*) FROM journal_event"); n != 4 {
		t.Errorf("journal_event has %d rows, want 4", n)
	}

	cost := scalar[string](t, pool, "SELECT cost_eur::text FROM journal_daily WHERE caller_id = 'it-helpdesk'")
	requests := scalar[int64](t, pool, "SELECT requests FROM journal_daily WHERE caller_id = 'it-helpdesk'")

	if cost != "0.003" || requests != 2 {
		t.Errorf("daily sum of it-helpdesk = %s EUR in %d requests, want 0.003 EUR in 2", cost, requests)
	}

	if tiny := scalar[string](t, pool, "SELECT cost_eur::text FROM journal_event WHERE request_id = 'c'"); tiny != "0.000000000000000000000000000001" {
		t.Errorf("cost of c = %s, want it unchanged", tiny)
	}

	if status := scalar[*int16](t, pool, "SELECT http_status FROM journal_event WHERE request_id = 'a'"); status == nil || *status != 200 {
		t.Errorf("http status of a = %v, want 200", status)
	}

	sumsMatchEvents(t, pool)
}

func randomCost(r *mrand.Rand) string {
	return fmt.Sprintf("%d.%09d%04d", r.IntN(3), r.IntN(1_000_000_000), r.IntN(10_000))
}

func randomSplit(r *mrand.Rand) (string, Split) {
	parts := [4]string{}
	total := new(big.Rat)

	for i := range parts {
		parts[i] = fmt.Sprintf("0.%07d", r.IntN(10_000_000))
		p, _ := new(big.Rat).SetString(parts[i])
		total.Add(total, p)
	}

	return total.FloatString(7), Split{Input: parts[0], Output: parts[1], CacheRead: parts[2], CacheWrite: parts[3]}
}

func redeliveryEntries(r *mrand.Rand, n int) ([]Entry, *big.Rat) {
	callers := []string{"it-helpdesk", "hr", "hub", "finance", "legal"}
	models := []string{"spark-base", "low"}
	clients := []string{ClientAgent, "claude-cli", "codex_cli_rs", ClientUnknown}

	entries := make([]Entry, n)
	total := new(big.Rat)

	for i := range entries {
		at := testNow.Add(-time.Duration(r.IntN(72*3600)) * time.Second)
		e := entryAt(at, fmt.Sprintf("req-%05d", i), callers[r.IntN(len(callers))], models[r.IntN(len(models))], randomCost(r))
		e.Client = clients[r.IntN(len(clients))]

		if i%2 == 0 {
			e.CostEUR, e.Split = randomSplit(r)
		}

		entries[i] = e

		c, _ := new(big.Rat).SetString(e.CostEUR)
		total.Add(total, c)
	}

	return entries, total
}

func TestJournalWrite_concurrentRedelivery(t *testing.T) {
	t.Parallel()

	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	r := mrand.New(mrand.NewPCG(1, 2))
	entries, total := redeliveryEntries(r, 3000)

	deliveries := make([][]Entry, 8)
	for i := range deliveries {
		for _, e := range entries {
			if i == 0 || r.IntN(3) == 0 {
				deliveries[i] = append(deliveries[i], e)
			}
		}

		r.Shuffle(len(deliveries[i]), func(a, b int) { deliveries[i][a], deliveries[i][b] = deliveries[i][b], deliveries[i][a] })
	}

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		inserted int
		retries  int
	)

	for _, d := range deliveries {
		wg.Go(func() {
			for chunk := range slices.Chunk(d, 250) {
				n, tries, err := writeRetrying(j, chunk)
				if err != nil {
					t.Error(err)

					return
				}

				mu.Lock()
				inserted += n
				retries += tries
				mu.Unlock()
			}
		})
	}

	wg.Wait()
	t.Logf("8 writers, %d deliveries of %d entries, %d retried writes", sumLen(deliveries), len(entries), retries)

	if inserted != len(entries) {
		t.Errorf("writes reported %d new entries, want %d", inserted, len(entries))
	}

	if n := scalar[int64](t, pool, "SELECT count(*) FROM journal_event"); n != int64(len(entries)) {
		t.Errorf("journal_event has %d rows, want %d", n, len(entries))
	}

	sum := scalar[string](t, pool, "SELECT sum(cost_eur)::text FROM journal_daily")
	if got, _ := new(big.Rat).SetString(sum); got.Cmp(total) != 0 {
		t.Errorf("daily sums total %s EUR, want exactly %s", sum, total.FloatString(13))
	}

	if requests := scalar[int64](t, pool, "SELECT sum(requests)::bigint FROM journal_daily"); requests != int64(len(entries)) {
		t.Errorf("daily sums count %d requests, want %d", requests, len(entries))
	}

	sumsMatchEvents(t, pool)
	monthlyMatchesDaily(t, pool)
}

func writeRetrying(j *Store, entries []Entry) (int, int, error) {
	var err error

	for tries := range 10 {
		var n int
		if n, err = j.Write(context.Background(), entries); err == nil {
			return n, tries, nil
		}
	}

	return 0, 10, err
}

func sumLen(batches [][]Entry) int {
	n := 0
	for _, b := range batches {
		n += len(b)
	}

	return n
}

func TestJournalMaintain_retention(t *testing.T) {
	t.Parallel()

	june := time.Date(2026, time.June, 15, 12, 0, 0, 0, time.UTC)
	j, pool := openJournal(t, Retention{EventMonths: 2, DailyMonths: 1}, june)
	ctx := t.Context()

	batch := []Entry{
		entryAt(time.Date(2026, time.May, 20, 0, 0, 0, 0, time.UTC), "may", "hr", "spark-base", "1"),
		entryAt(time.Date(2026, time.June, 10, 0, 0, 0, 0, time.UTC), "june", "hr", "spark-base", "1"),
		entryAt(time.Date(2026, time.August, 9, 0, 0, 0, 0, time.UTC), "august-9", "hr", "spark-base", "1"),
		entryAt(time.Date(2026, time.August, 10, 0, 0, 0, 0, time.UTC), "august-10", "hr", "spark-base", "1"),
	}

	if n, err := j.Write(ctx, batch); err != nil || n != len(batch) {
		t.Fatalf("write: %d new, %v", n, err)
	}

	done, err := j.Maintain(ctx, time.Date(2026, time.September, 10, 8, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}

	slices.Sort(done.Dropped)

	if !slices.Equal(done.Dropped, []string{"journal_event_2026_05", "journal_event_2026_06"}) {
		t.Errorf("dropped %q, want May and June 2026", done.Dropped)
	}

	if done.DeletedDays != 3 {
		t.Errorf("deleted %d daily sums, want 3: May 20, June 10 and August 9", done.DeletedDays)
	}

	if n := scalar[int64](t, pool, "SELECT count(*) FROM journal_event"); n != 2 {
		t.Errorf("journal_event keeps %d rows, want the 2 of August", n)
	}

	if day := scalar[time.Time](t, pool, "SELECT min(day) FROM journal_daily"); !day.Equal(time.Date(2026, time.August, 10, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("oldest daily sum is %v, want 2026-08-10", day)
	}

	monthlyMatchesDaily(t, pool)
}

func TestJournalMaintain_retentionAtMonthEnd(t *testing.T) {
	t.Parallel()

	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, time.Date(2026, time.March, 5, 12, 0, 0, 0, time.UTC))
	ctx := t.Context()

	batch := []Entry{
		entryAt(time.Date(2026, time.February, 27, 12, 0, 0, 0, time.UTC), "february-27", "hr", "spark-base", "1"),
		entryAt(time.Date(2026, time.February, 28, 12, 0, 0, 0, time.UTC), "february-28", "hr", "spark-base", "1"),
		entryAt(time.Date(2026, time.March, 1, 12, 0, 0, 0, time.UTC), "march-1", "hr", "spark-base", "1"),
		entryAt(time.Date(2026, time.March, 2, 12, 0, 0, 0, time.UTC), "march-2", "hr", "spark-base", "1"),
	}

	if n, err := j.Write(ctx, batch); err != nil || n != len(batch) {
		t.Fatalf("write: %d new, %v", n, err)
	}

	done, err := j.Maintain(ctx, time.Date(2027, time.March, 31, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}

	if done.DeletedDays != 1 {
		t.Errorf("deleted %d daily sums, want 1: February 27", done.DeletedDays)
	}

	if day := scalar[time.Time](t, pool, "SELECT min(day) FROM journal_daily"); !day.Equal(time.Date(2026, time.February, 28, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("oldest daily sum is %v, want 2026-02-28", day)
	}

	monthlyMatchesDaily(t, pool)
}

func TestIngest_endToEnd(t *testing.T) {
	t.Parallel()

	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, time.Now())
	h := NewIngest(j, DefaultMapping(), NewMetrics(), slog.New(slog.DiscardHandler), Limits{})

	rec := agentCall()
	rec.ObservedTimeUnixNano = uint64(time.Now().Add(-time.Minute).UnixNano())
	free := unpriced(keyCall())
	free.ObservedTimeUnixNano = rec.ObservedTimeUnixNano
	free.SpanId = []byte{0, 0, 0, 0, 0, 0, 0, 1}
	body := export(t, rec, &logspb.LogRecord{ObservedTimeUnixNano: 1}, free)

	for range 2 {
		w := post(h, body, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
	}

	m := h.Metrics
	if a, d, i, u := m.accepted.Load(), m.duplicate.Load(), m.ignoredOf(ReasonNoCost).Load(), m.unpriced.Load(); a != 2 || d != 2 || i != 2 || u != 2 {
		t.Errorf("accepted %d, duplicate %d, no_cost %d, unpriced %d; want 2, 2, 2, 2", a, d, i, u)
	}

	if cost := scalar[string](t, pool, "SELECT cost_eur::text FROM journal_daily WHERE caller_id = 'it-helpdesk'"); cost != "0.0020460" {
		t.Errorf("daily cost = %s, want 0.0020460", cost)
	}

	if row := scalar[string](t, pool, `SELECT concat_ws('|', cost_eur, cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur, unpriced::text)
		FROM journal_event WHERE caller_id = 'team-a'`); row != "0|0|0|0|0|true" {
		t.Errorf("unpriced event = %s, want 0|0|0|0|0|true", row)
	}

	if row := scalar[string](t, pool, `SELECT concat_ws('|', requests, unpriced_requests, cost_eur, input_tokens)
		FROM journal_daily WHERE caller_id = 'team-a'`); row != "1|1|0|1834" {
		t.Errorf("unpriced daily sum = %s, want 1|1|0|1834", row)
	}

	if n := scalar[int64](t, pool, "SELECT unpriced_requests FROM journal_daily WHERE caller_id = 'it-helpdesk'"); n != 0 {
		t.Errorf("priced daily sum has %d unpriced requests, want 0", n)
	}

	if err := j.Ping(t.Context()); err != nil {
		t.Errorf("ping: %v", err)
	}
}

func TestIngest_otherGateways(t *testing.T) {
	t.Parallel()

	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, time.Now())
	h := NewIngest(j, DefaultMapping(), NewMetrics(), slog.New(slog.DiscardHandler), Limits{})

	at := uint64(time.Now().Add(-time.Minute).UnixNano())
	call := func(gateway string, span byte) *logspb.LogRecord {
		rec := replaced(keyCall(), str("portal.gateway", gateway))
		rec.ObservedTimeUnixNano = at
		rec.SpanId = []byte{0, 0, 0, 0, 0, 0, 0, span}

		return rec
	}

	w := postAs(WithGateways(t.Context(), "token/staging", []string{"staging"}), h,
		export(t, call("staging", 1), call("default", 2), call("staging", 3), call("lab", 4)))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	if n, _ := partialSuccessOf(t, w.Body.Bytes()); n != 2 {
		t.Errorf("rejected_log_records = %d, want 2", n)
	}

	if rows := scalar[string](t, pool, "SELECT string_agg(gateway, ',') FROM journal_event"); rows != "staging,staging" {
		t.Errorf("journal_event gateways = %s, want the two calls of staging only", rows)
	}

	if row := scalar[string](t, pool, "SELECT string_agg(concat_ws('|', gateway, requests), ',') FROM journal_daily"); row != "staging|2" {
		t.Errorf("journal_daily = %s, want staging|2", row)
	}

	if n := h.Metrics.Ignored(ReasonGatewayMismatch); n != 2 {
		t.Errorf("gateway_mismatch = %d, want 2", n)
	}
}

func TestIngest_databaseDown(t *testing.T) {
	t.Parallel()

	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, time.Now())
	h := NewIngest(j, DefaultMapping(), NewMetrics(), slog.New(slog.DiscardHandler), Limits{})

	pool.Close()

	rec := agentCall()
	rec.ObservedTimeUnixNano = uint64(time.Now().Add(-time.Minute).UnixNano())

	if w := post(h, export(t, rec), nil); w.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503 so that the collector retries", w.Code)
	}

	if err := j.Ping(t.Context()); err == nil {
		t.Error("ping succeeded on a closed pool")
	}
}

func migrateOnly(t *testing.T, pool *pgxpool.Pool, files fs.FS) {
	t.Helper()

	list, err := checkMigrations(files)
	if err != nil {
		t.Fatal(err)
	}

	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()

	if err := apply(t.Context(), conn.Conn(), list, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
}

func TestJournalWrite_footprint(t *testing.T) {
	t.Parallel()

	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	r := mrand.New(mrand.NewPCG(3, 4))

	const rows, batch = 100_000, 1000

	people := make([]string, 2000)
	for i := range people {
		people[i] = fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", r.Uint32(), r.IntN(1<<16), r.IntN(1<<16), r.IntN(1<<16), r.Uint64()&(1<<48-1))
	}

	start := time.Now()

	for range rows / batch {
		entries := make([]Entry, batch)
		for i := range entries {
			p := r.IntN(len(people))
			e := entryAt(testNow.Add(-time.Duration(r.IntN(30*24*3600))*time.Second),
				fmt.Sprintf("%032x-%016x", r.Uint64(), r.Uint64()),
				people[p], "spark-base", randomCost(r))
			e.CallerKind, e.CostCenter = usage.Person, fmt.Sprintf("%04d", p%40)
			entries[i] = e
		}

		if _, err := j.Write(t.Context(), entries); err != nil {
			t.Fatal(err)
		}
	}

	elapsed := time.Since(start)

	if _, err := pool.Exec(t.Context(), "VACUUM ANALYZE journal_event, journal_daily"); err != nil {
		t.Fatal(err)
	}

	eventBytes := scalar[int64](t, pool, `SELECT sum(pg_total_relation_size(i.inhrelid))::bigint FROM pg_inherits i
		WHERE i.inhparent = 'journal_event'::regclass`)
	dailyRows := scalar[int64](t, pool, "SELECT count(*) FROM journal_daily")
	dailyBytes := scalar[int64](t, pool, "SELECT pg_total_relation_size('journal_daily')")

	t.Logf("%d rows in batches of %d: %.0f rows/s, %d bytes per event row with its index, %d daily rows at %d bytes each",
		rows, batch, float64(rows)/elapsed.Seconds(), eventBytes/rows, dailyRows, dailyBytes/dailyRows)

	if eventBytes/rows > 1000 {
		t.Errorf("an event row takes %d bytes, want well under 1000", eventBytes/rows)
	}
}
