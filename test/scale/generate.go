package main

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/journal"
)

type model struct {
	model, realModel                 string
	input, output, cacheRead, cacheW int64
	unpriced                         bool
}

var models = []model{
	{model: "large", realModel: "large-2025-10", input: 3000, output: 15000, cacheRead: 300, cacheW: 3750},
	{model: "small", realModel: "small-2025-08", input: 250, output: 1250, cacheRead: 25, cacheW: 300},
	{model: "tier-high", realModel: "large-2025-10", input: 3000, output: 15000, cacheRead: 300, cacheW: 3750},
	{model: "tier-low", realModel: "small-2025-08", input: 250, output: 1250, cacheRead: 25, cacheW: 300},
	{model: "embed", realModel: "embed-3", input: 20},
	{model: "chat-preview", realModel: "chat-preview", unpriced: true},
}

const pricedModels = 5

var clients = []string{"claude-code", "codex", "copilot", "opencode", "librechat", "unknown"}

const setupSQL = `
CREATE TABLE scale_caller (
    n integer PRIMARY KEY,
    kind text NOT NULL,
    id text NOT NULL,
    cost_center text NOT NULL,
    active_permille integer NOT NULL,
    max_combos integer NOT NULL,
    max_requests integer NOT NULL
);

CREATE TABLE scale_model (
    i integer PRIMARY KEY,
    model text NOT NULL,
    real_model text NOT NULL,
    p_in bigint NOT NULL,
    p_out bigint NOT NULL,
    p_cache_read bigint NOT NULL,
    p_cache_write bigint NOT NULL,
    unpriced boolean NOT NULL
);

CREATE FUNCTION scale_hash(x bigint) RETURNS bigint LANGUAGE sql IMMUTABLE PARALLEL SAFE
RETURN hashint8(x)::bigint + 2147483648;

CREATE FUNCTION scale_rows(d0 date, d1 date)
RETURNS TABLE (day date, n integer, model integer, client text, h bigint, requests integer)
LANGUAGE sql STABLE PARALLEL SAFE AS $$
SELECT d.day::date, c.n,
    CASE WHEN j.j = 0 THEN 5 ELSE (c.n + j.j) % 5 END,
    CASE WHEN c.kind = 'person' THEN (ARRAY['claude-code', 'codex', 'copilot', 'opencode', 'librechat', 'unknown'])[1 + (c.n + 2 * j.j) % 6]
        ELSE 'unknown' END,
    scale_hash(c.n::bigint * 1000003 + j.j * 7919 + (d.day::date - date '2000-01-01')),
    (1 + scale_hash(c.n::bigint * 31 + j.j + (d.day::date - date '2000-01-01') * 65537) % c.max_requests)::integer
FROM generate_series(d0, d1 - 1, interval '1 day') AS d (day)
JOIN scale_caller c ON scale_hash(c.n::bigint * 400009 + (d.day::date - date '2000-01-01')) % 1000 < c.active_permille
CROSS JOIN LATERAL generate_series(CASE WHEN c.n % 97 = 0 THEN 0 ELSE 1 END,
    (1 + scale_hash(c.n::bigint * 17 + (d.day::date - date '2000-01-01')) % c.max_combos)::integer) AS j (j)
$$;`

const callersSQL = `
INSERT INTO scale_caller
SELECT n, 'person', md5('person-' || n)::uuid::text,
    CASE WHEN n % 50 = 0 THEN '' ELSE 'cc-' || lpad((scale_hash(n) % $2)::text, 5, '0') END,
    (1000 * $3::bigint / $1)::integer, 3, 10
FROM generate_series(1, $1) AS n
UNION ALL
SELECT $1 + n, 'virtual_key', 'key-' || lpad(n::text, 5, '0'), 'cc-' || lpad((n * 7 % $2)::text, 5, '0'), 750, 2, 100
FROM generate_series(1, $4) AS n
UNION ALL
SELECT $1 + $4 + n, 'machine', md5('machine-' || n)::uuid::text, 'cc-' || lpad((n * 13 % $2)::text, 5, '0'), 800, 2, 100
FROM generate_series(1, $5) AS n
UNION ALL
SELECT $1 + $4 + $5 + n, 'agent', 'agents-' || lpad(n::text, 3, '0'), 'cc-' || lpad((n * 17 % $2)::text, 5, '0'), 1000, 4, 50
FROM generate_series(1, $6) AS n`

const tokensSQL = `
    t.input, t.output, t.cache_read, t.cache_write,
    CASE WHEN m.unpriced THEN 0 ELSE greatest(t.input - t.cache_read - t.cache_write, 0) * m.p_in / 1e9 END,
    CASE WHEN m.unpriced THEN 0 ELSE t.output * m.p_out / 1e9 END,
    CASE WHEN m.unpriced THEN 0 ELSE t.cache_read * m.p_cache_read / 1e9 END,
    CASE WHEN m.unpriced THEN 0 ELSE t.cache_write * m.p_cache_write / 1e9 END`

const historySQL = `
INSERT INTO journal_daily (caller_kind, caller_id, day, cost_center, model, real_model, client, requests,
    input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
    cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur, cost_eur, unpriced_requests)
SELECT kind, id, day, cost_center, model, real_model, client, requests,
    input, output, cache_read, cache_write, ci, co, cr, cw, ci + co + cr + cw, unpriced_requests
FROM (
    SELECT c.kind, c.id, r.day, c.cost_center, m.model, m.real_model, r.client, r.requests,
        CASE WHEN m.unpriced THEN r.requests ELSE 0 END AS unpriced_requests,` + tokensSQL + `
    FROM scale_rows($1, $2) r
    JOIN scale_caller c ON c.n = r.n
    JOIN scale_model m ON m.i = r.model
    CROSS JOIN LATERAL (
        SELECT r.requests::bigint * (200 + r.h % 3000) AS input, r.requests::bigint * (50 + r.h / 7 % 800) AS output,
            r.requests::bigint * (200 + r.h % 3000) * (r.h / 11 % 4) / 10 AS cache_read,
            r.requests::bigint * (200 + r.h % 3000) * (r.h / 13 % 3) / 100 AS cache_write
    ) t
) AS s (kind, id, day, cost_center, model, real_model, client, requests, unpriced_requests,
    input, output, cache_read, cache_write, ci, co, cr, cw)`

const eventsSQL = `
INSERT INTO journal_event (occurred_at, request_id, caller_kind, caller_id, cost_center, model, real_model, client,
    http_status, unpriced, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
    cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur, cost_eur)
SELECT at, request_id, kind, id, cost_center, model, real_model, client, 200, unpriced,
    input, output, cache_read, cache_write, ci, co, cr, cw, ci + co + cr + cw
FROM (
    SELECT r.day::timestamp AT TIME ZONE 'UTC' + make_interval(secs => (r.h + e.e * 7919) % 86400) AS at,
        md5(r.n || '/' || r.day || '/' || r.model || '/' || e.e) AS request_id,
        c.kind, c.id, c.cost_center, m.model, m.real_model, r.client, m.unpriced,` + tokensSQL + `
    FROM scale_rows($1, $2) r
    JOIN scale_caller c ON c.n = r.n
    JOIN scale_model m ON m.i = r.model
    CROSS JOIN LATERAL generate_series(1, r.requests) AS e (e)
    CROSS JOIN LATERAL (
        SELECT (200 + (r.h + e.e * 131) % 3000)::bigint AS input, (50 + (r.h / 7 + e.e * 17) % 800)::bigint AS output,
            (200 + (r.h + e.e * 131) % 3000) * (r.h / 11 % 4) / 10 AS cache_read,
            (200 + (r.h + e.e * 131) % 3000) * (r.h / 13 % 3) / 100 AS cache_write
    ) t
) AS s (at, request_id, kind, id, cost_center, model, real_model, client, unpriced,
    input, output, cache_read, cache_write, ci, co, cr, cw)`

const eventsDailySQL = `
INSERT INTO journal_daily (caller_kind, caller_id, day, cost_center, model, real_model, client, requests,
    input_tokens, output_tokens, cost_eur, cache_read_tokens, cache_write_tokens,
    cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur, unpriced_requests)
SELECT caller_kind, caller_id, (occurred_at AT TIME ZONE 'UTC')::date, cost_center, model, real_model, client,
    count(*), sum(input_tokens), sum(output_tokens), sum(cost_eur), sum(cache_read_tokens), sum(cache_write_tokens),
    sum(cost_input_eur), sum(cost_output_eur), sum(cost_cache_read_eur), sum(cost_cache_write_eur),
    count(*) FILTER (WHERE unpriced)
FROM journal_event
WHERE occurred_at >= $1 AND occurred_at < $2
GROUP BY 1, 2, 3, 4, 5, 6, 7`

// migrateTo applies the migrations numbered up to last as journal.Migrate does, so that the
// history is written into the schema of that version and the later migrations meet it.
func migrateTo(ctx context.Context, pool *pgxpool.Pool, last int) error {
	type file struct {
		name  string
		files fs.FS
	}

	var list []file

	for _, set := range []fs.FS{journal.Migrations(), focus.Migrations()} {
		names, err := fs.Glob(set, "*.sql")
		if err != nil {
			return err
		}

		for _, name := range names {
			list = append(list, file{name: name, files: set})
		}
	}

	slices.SortFunc(list, func(a, b file) int { return strings.Compare(a.name, b.name) })

	if _, err := pool.Exec(ctx, `CREATE TABLE schema_migration (
		app text NOT NULL,
		version integer NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT now(),
		PRIMARY KEY (app, version)
	)`); err != nil {
		return fmt.Errorf("migration table: %w", err)
	}

	for _, f := range list {
		n, err := strconv.Atoi(f.name[:3])
		if err != nil {
			return fmt.Errorf("migration %s: %w", f.name, err)
		}

		if n > last {
			break
		}

		body, err := fs.ReadFile(f.files, f.name)
		if err != nil {
			return err
		}

		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(body)); err != nil {
				return err
			}

			_, err := tx.Exec(ctx, "INSERT INTO schema_migration (app, version) VALUES ('journal', $1)", n)

			return err
		}); err != nil {
			return fmt.Errorf("migration %s: %w", f.name, err)
		}
	}

	return nil
}

// generate writes the synthetic callers and models, the daily sums of every month before the
// current one and, for the current month up to the day before today, single calls and their daily
// sums as the journal's write statement would have summed them.
func generate(ctx context.Context, log *slog.Logger, pool *pgxpool.Pool, c config) error {
	if _, err := pool.Exec(ctx, setupSQL); err != nil {
		return fmt.Errorf("setup: %w", err)
	}

	if _, err := pool.Exec(ctx, callersSQL, c.people, c.costCentres, c.active, c.keys, c.machines, c.agents); err != nil {
		return fmt.Errorf("callers: %w", err)
	}

	for i, m := range models {
		if _, err := pool.Exec(ctx, "INSERT INTO scale_model VALUES ($1, $2, $3, $4, $5, $6, $7, $8)",
			i, m.model, m.realModel, m.input, m.output, m.cacheRead, m.cacheW, m.unpriced); err != nil {
			return fmt.Errorf("models: %w", err)
		}
	}

	monthStart := time.Date(c.today.Year(), c.today.Month(), 1, 0, 0, 0, 0, time.UTC)
	from := c.today.AddDate(0, -c.months, 0)

	for start := from; start.Before(monthStart); {
		end := time.Date(start.Year(), start.Month()+1, 1, 0, 0, 0, 0, time.UTC)

		began := time.Now()

		tag, err := pool.Exec(ctx, historySQL, start.Format(time.DateOnly), end.Format(time.DateOnly))
		if err != nil {
			return fmt.Errorf("history %s: %w", start.Format("2006-01"), err)
		}

		log.Info("daily sums", "month", start.Format("2006-01"), "rows", tag.RowsAffected(), "took", time.Since(began).Round(time.Second))
		start = end
	}

	if c.today.After(monthStart) {
		began := time.Now()

		tag, err := pool.Exec(ctx, eventsSQL, monthStart.Format(time.DateOnly), c.today.Format(time.DateOnly))
		if err != nil {
			return fmt.Errorf("events: %w", err)
		}

		log.Info("single calls", "rows", tag.RowsAffected(), "took", time.Since(began).Round(time.Second))

		if _, err := pool.Exec(ctx, eventsDailySQL, monthStart, c.today); err != nil {
			return fmt.Errorf("daily sums of the current month: %w", err)
		}
	}

	return nil
}

const tagSQL = `
WITH tagged AS (
    SELECT id, jsonb_build_object('project', 'p-' || (n % 7), 'environment', 'production') AS tags
    FROM (SELECT caller_id AS id, substr(caller_id, 5)::int AS n FROM journal_daily
        WHERE caller_kind = 'virtual_key' AND day >= $1 GROUP BY caller_id) AS k
    WHERE n % 5 = 0
),
events AS (
    UPDATE journal_event e SET tags = t.tags FROM tagged t
    WHERE e.caller_kind = 'virtual_key' AND e.caller_id = t.id AND e.occurred_at >= $1 AND e.tags IS NULL
)
UPDATE journal_daily d SET tags = t.tags FROM tagged t
WHERE d.caller_kind = 'virtual_key' AND d.caller_id = t.id AND d.day >= $1 AND d.tags = '{}'`

const nameSQL = `
UPDATE journal_monthly m SET caller_name = 'Person ' || lpad(c.n::text, 6, '0')
FROM scale_caller c
WHERE m.caller_kind = 'person' AND m.caller_id = c.id AND m.month >= $1 AND m.caller_name IS NULL`

func personName(n int) string {
	return fmt.Sprintf("Person %06d", n)
}

// nameCallers gives the people of the current and the previous month's monthly sums a name, as the
// journal keeps it for people whose tokens carry the name claim (migration 019); older months keep
// none.
func nameCallers(ctx context.Context, log *slog.Logger, pool *pgxpool.Pool, today time.Time) error {
	began := time.Now()

	tag, err := pool.Exec(ctx, nameSQL, monthOf(today).AddDate(0, -1, 0))
	if err != nil {
		return fmt.Errorf("name people: %w", err)
	}

	if _, err := pool.Exec(ctx, "VACUUM ANALYZE journal_monthly"); err != nil {
		return fmt.Errorf("vacuum: %w", err)
	}

	log.Info("names", "rows", tag.RowsAffected(), "took", time.Since(began).Round(time.Second))

	return nil
}

const (
	tierSQL = `
INSERT INTO journal_tier (month, gateway, caller_id, tier, tiers, last_call_at)
SELECT DISTINCT m.month, m.gateway, m.caller_id, CASE WHEN c.n % 10 = 0 THEN 'large' ELSE 'small' END,
    CASE WHEN c.n % 100 = 0 THEN ARRAY['large', 'small'] WHEN c.n % 10 = 0 THEN ARRAY['large'] ELSE ARRAY['small'] END,
    $1::timestamptz
FROM journal_monthly m JOIN scale_caller c ON c.id = m.caller_id AND c.kind = m.caller_kind
WHERE m.caller_kind = 'person' AND m.month = $1::date`
)

func personTier(n int) string {
	if n%10 == 0 {
		return "large"
	}

	return "small"
}

// tierCallers gives the people of the current month the budget tier of their newest call, as the
// journal keeps it for people whose calls name one, and every hundredth a second tier.
func tierCallers(ctx context.Context, log *slog.Logger, pool *pgxpool.Pool, today time.Time) error {
	tag, err := pool.Exec(ctx, tierSQL, monthOf(today))
	if err != nil {
		return fmt.Errorf("tiers of people: %w", err)
	}

	if _, err := pool.Exec(ctx, "VACUUM ANALYZE journal_tier"); err != nil {
		return fmt.Errorf("vacuum: %w", err)
	}

	log.Info("budget tiers", "people", tag.RowsAffected())

	return nil
}

// tagKeys gives every fifth key metadata in the current month's calls and daily sums, as the gateway
// logs it for keys with metadata (migration 014).
func tagKeys(ctx context.Context, log *slog.Logger, pool *pgxpool.Pool, today time.Time) error {
	began := time.Now()

	if _, err := pool.Exec(ctx, tagSQL, monthOf(today)); err != nil {
		return fmt.Errorf("tag keys: %w", err)
	}

	log.Info("key metadata", "took", time.Since(began).Round(time.Second))

	return nil
}
