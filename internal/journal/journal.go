// Package journal records every model call of agentgateway in Postgres, priced or marked unpriced:
// one row per request in a table partitioned by month, plus exact daily sums per caller, cost
// centre, model, client, gateway and key metadata. It takes the gateway's access log over OTLP/HTTP.
package journal

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const writeSQL = `
WITH incoming AS (
    SELECT * FROM unnest(
        $1::timestamptz[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::text[],
        $8::bigint[], $9::bigint[], $10::text[], $11::bigint[], $12::text[], $13::bigint[], $14::bigint[],
        $15::text[], $16::text[], $17::text[], $18::text[], $19::boolean[], $20::bigint[], $21::text[],
        $22::text[], $23::text[], $24::text[]
    ) AS i (occurred_at, request_id, caller_kind, caller_id, cost_center, model, real_model,
            input_tokens, output_tokens, cost_eur, http_status, client, cache_read_tokens, cache_write_tokens,
            cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur, unpriced, duration_ms, gateway,
            tags, caller_name, tier)
),
inserted AS (
    INSERT INTO journal_event (occurred_at, input_tokens, output_tokens, http_status, request_id,
        caller_kind, caller_id, cost_center, model, real_model, cost_eur, client, cache_read_tokens, cache_write_tokens,
        cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur, unpriced, duration_ms, gateway, tags,
        caller_name, tier)
    SELECT occurred_at, input_tokens, output_tokens, nullif(http_status, 0)::smallint, request_id,
        caller_kind, caller_id, cost_center, model, real_model, cost_eur::numeric, client,
        cache_read_tokens, cache_write_tokens, cost_input_eur::numeric, cost_output_eur::numeric,
        cost_cache_read_eur::numeric, cost_cache_write_eur::numeric, unpriced, duration_ms, gateway, tags::jsonb,
        caller_name, tier
    FROM incoming
    ORDER BY occurred_at, request_id
    ON CONFLICT DO NOTHING
    RETURNING occurred_at, request_id, caller_kind, caller_id, cost_center, model, real_model, client, gateway,
        input_tokens, output_tokens, cost_eur, cache_read_tokens, cache_write_tokens,
        cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur, unpriced,
        coalesce(tags, '{}') AS tags, caller_name, tier
),
summed AS (
    INSERT INTO journal_daily AS d (caller_kind, caller_id, day, cost_center, model, real_model,
        client, gateway, tags, requests, input_tokens, output_tokens, cost_eur, cache_read_tokens, cache_write_tokens,
        cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur, unpriced_requests, last_call_at,
        caller_name)
    SELECT caller_kind, caller_id, (occurred_at AT TIME ZONE 'UTC')::date, cost_center, model,
        real_model, client, gateway, tags, count(*), sum(input_tokens), sum(output_tokens), sum(cost_eur),
        sum(cache_read_tokens), sum(cache_write_tokens), sum(cost_input_eur), sum(cost_output_eur),
        sum(cost_cache_read_eur), sum(cost_cache_write_eur), count(*) FILTER (WHERE unpriced), max(occurred_at),
        (array_agg(caller_name ORDER BY occurred_at DESC, request_id DESC) FILTER (WHERE caller_name IS NOT NULL))[1]
    FROM inserted
    GROUP BY 1, 2, 3, 4, 5, 6, 7, 8, 9
    ORDER BY 1, 2, 3, 4, 5, 6, 7, 8, 9
    ON CONFLICT (caller_kind, caller_id, day, cost_center, model, real_model, client, gateway, tags) DO UPDATE SET
        requests = d.requests + excluded.requests,
        input_tokens = d.input_tokens + excluded.input_tokens,
        output_tokens = d.output_tokens + excluded.output_tokens,
        cost_eur = d.cost_eur + excluded.cost_eur,
        cache_read_tokens = d.cache_read_tokens + excluded.cache_read_tokens,
        cache_write_tokens = d.cache_write_tokens + excluded.cache_write_tokens,
        cost_input_eur = d.cost_input_eur + excluded.cost_input_eur,
        cost_output_eur = d.cost_output_eur + excluded.cost_output_eur,
        cost_cache_read_eur = d.cost_cache_read_eur + excluded.cost_cache_read_eur,
        cost_cache_write_eur = d.cost_cache_write_eur + excluded.cost_cache_write_eur,
        unpriced_requests = d.unpriced_requests + excluded.unpriced_requests,
        last_call_at = greatest(d.last_call_at, excluded.last_call_at),
        caller_name = CASE
            WHEN excluded.caller_name IS NOT NULL AND (d.last_call_at IS NULL OR excluded.last_call_at >= d.last_call_at)
            THEN excluded.caller_name ELSE d.caller_name END
),
tiered AS (
    INSERT INTO journal_tier AS t (month, gateway, caller_id, tier, tiers, last_call_at)
    SELECT date_trunc('month', occurred_at AT TIME ZONE 'UTC')::date, gateway, caller_id,
        (array_agg(tier ORDER BY occurred_at DESC, request_id DESC))[1], array_agg(DISTINCT tier ORDER BY tier),
        max(occurred_at)
    FROM inserted
    WHERE tier IS NOT NULL
    GROUP BY 1, 2, 3
    ORDER BY 1, 2, 3
    ON CONFLICT (month, gateway, caller_id) DO UPDATE SET
        tier = CASE WHEN excluded.last_call_at >= t.last_call_at THEN excluded.tier ELSE t.tier END,
        tiers = CASE WHEN t.tiers @> excluded.tiers THEN t.tiers
            ELSE ARRAY(SELECT DISTINCT unnest(t.tiers || excluded.tiers) ORDER BY 1) END,
        last_call_at = greatest(t.last_call_at, excluded.last_call_at)
)
SELECT count(*) FROM inserted`

const (
	deadlockDetected = "40P01"
	writeAttempts    = 5
)

// Store writes entries to Postgres, keeps its partitions and retention and reports usage.
type Store struct {
	pool      *pgxpool.Pool
	retention Retention
	metrics   *Metrics
}

// Retention says how many months events and daily sums are kept after the month or day they
// belong to has ended.
type Retention struct {
	EventMonths int
	DailyMonths int
}

// New returns a store on pool that keeps data as long as retention says.
func New(pool *pgxpool.Pool, retention Retention) *Store {
	return &Store{pool: pool, retention: retention, metrics: NewMetrics()}
}

// WithMetrics makes the store count the writes it repeats in m, and returns it.
func (s *Store) WithMetrics(m *Metrics) *Store {
	s.metrics = m

	return s
}

// Open connects to the database at url, which may carry pgx pool settings such as pool_max_conns,
// and checks that it answers. Times read from timestamptz columns are in UTC.
func Open(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, errors.New("journal: cannot parse the database url")
	}

	cfg.AfterConnect = func(_ context.Context, conn *pgx.Conn) error {
		conn.TypeMap().RegisterType(&pgtype.Type{
			Name: "timestamptz", OID: pgtype.TimestamptzOID, Codec: &pgtype.TimestamptzCodec{ScanLocation: time.UTC},
		})

		return nil
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("journal: open: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()

		return nil, fmt.Errorf("journal: ping: %w", err)
	}

	return pool, nil
}

// Write records entries in one statement, which is one transaction: each event once, keyed by its
// time and request identity, and the daily sums grown by exactly the events that were new. An entry
// with an empty Split is recorded with a cost of zero in every direction, and an unpriced entry
// counts in the daily sum's unpriced_requests. An entry without HasDuration is recorded without a
// duration. Entries with different Tags go into different daily sums. Each daily sum keeps the time
// of its newest call and the newest CallerName among its calls, which its monthly sum follows. A new
// entry with a Tier moves the caller's row of its month in journal_tier: the tier of the newest call
// and every tier seen. A statement that Postgres ends because of a deadlock is repeated and counted
// (WithMetrics). It returns how many entries were new; the rest were already recorded.
func (s *Store) Write(ctx context.Context, entries []Entry) (int, error) {
	n := len(entries)
	at := make([]time.Time, n)
	id, kind, caller, cc := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	model, realModel, cost := make([]string, n), make([]string, n), make([]string, n)
	in, out, status := make([]int64, n), make([]int64, n), make([]int64, n)
	client, cacheRead, cacheWrite := make([]string, n), make([]int64, n), make([]int64, n)
	costIn, costOut, costRead, costWrite := make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	unpriced, gateway := make([]bool, n), make([]string, n)
	took, tags, name, tier := make([]*int64, n), make([]*string, n), make([]*string, n), make([]*string, n)

	for i, e := range entries {
		if e.CallerName != "" {
			name[i] = &e.CallerName
		}

		if e.Tier != "" {
			tier[i] = &e.Tier
		}

		at[i], id[i], kind[i], caller[i] = e.OccurredAt, e.RequestID, string(e.CallerKind), e.CallerID
		cc[i], model[i], realModel[i], cost[i] = e.CostCenter, e.Model, e.RealModel, e.CostEUR
		in[i], out[i], status[i] = e.InputTokens, e.OutputTokens, e.HTTPStatus
		client[i], cacheRead[i], cacheWrite[i] = e.Client, e.CacheRead, e.CacheWrite
		costIn[i], costOut[i] = cmp.Or(e.Split.Input, "0"), cmp.Or(e.Split.Output, "0")
		costRead[i], costWrite[i] = cmp.Or(e.Split.CacheRead, "0"), cmp.Or(e.Split.CacheWrite, "0")
		unpriced[i], gateway[i] = e.Unpriced, cmp.Or(e.Gateway, usage.DefaultGateway)

		if e.HasDuration {
			ms := e.Duration.Milliseconds()
			took[i] = &ms
		}

		if len(e.Tags) > 0 {
			b, err := json.Marshal(e.Tags)
			if err != nil {
				return 0, fmt.Errorf("journal: encode tags: %w", err)
			}

			t := string(b)
			tags[i] = &t
		}
	}

	for attempt := 1; ; attempt++ {
		var inserted int

		err := s.pool.QueryRow(ctx, writeSQL,
			at, id, kind, caller, cc, model, realModel, in, out, cost, status, client, cacheRead, cacheWrite,
			costIn, costOut, costRead, costWrite, unpriced, took, gateway, tags, name, tier,
		).Scan(&inserted)
		if err == nil {
			return inserted, nil
		}

		if pg, ok := errors.AsType[*pgconn.PgError](err); !ok || pg.Code != deadlockDetected || attempt == writeAttempts {
			return 0, fmt.Errorf("journal: write %d entries: %w", n, err)
		}

		s.metrics.repeated.Add(1)
	}
}

// Ping checks that the database answers.
func (s *Store) Ping(ctx context.Context) error {
	if err := s.pool.Ping(ctx); err != nil {
		return fmt.Errorf("journal: ping: %w", err)
	}

	return nil
}
