package journal

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const pricesSQL = `
WITH daily AS (
    SELECT model, real_model, coalesce(last_call_at, (day + 1)::timestamp AT TIME ZONE 'UTC') AS at,
        requests > unpriced_requests AND (cost_input_eur > 0 OR cost_output_eur > 0 OR cost_eur = 0
            OR cost_cache_read_eur > 0 OR cost_cache_write_eur > 0) AS priced,
        input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
        cost_input_eur, cost_cache_read_eur, cost_cache_write_eur
    FROM journal_daily
    WHERE day >= $1::date AND gateway = $2
), pair AS (
    SELECT model, real_model, max(at) AS last_at,
        max(at) FILTER (WHERE priced AND input_tokens > cache_read_tokens + cache_write_tokens
            AND (((cache_read_tokens = 0 OR cost_cache_read_eur > 0)
                AND (cache_write_tokens = 0 OR cost_cache_write_eur > 0)) OR cost_input_eur = 0)) AS input_at,
        max(at) FILTER (WHERE priced AND output_tokens > 0) AS output_at,
        max(at) FILTER (WHERE priced AND cache_read_tokens > 0) AS cache_read_at,
        max(at) FILTER (WHERE priced AND cache_write_tokens > 0) AS cache_write_at
    FROM daily
    GROUP BY model, real_model
)
SELECT p.model, p.real_model, w.direction, c.occurred_at, c.unpriced,
    c.cost_eur > 0 AND c.parts = 0 AS unsplit,
    w.direction LIKE 'cache%' AND c.cost = 0 AND c.cost_input_eur > 0 AS in_input,
    trim_scale(round(c.cost / nullif(c.tokens, 0) * 1000000, 6))::text
FROM pair p
CROSS JOIN LATERAL (VALUES
    ('last', p.last_at), ('input', p.input_at), ('output', p.output_at), ('cache_read', p.cache_read_at),
    ('cache_write', p.cache_write_at)
) AS w (direction, at)
CROSS JOIN LATERAL (
    SELECT e.occurred_at, e.unpriced, e.cost_eur, e.cost_input_eur, v.parts, v.tokens, v.cost
    FROM journal_event e
    CROSS JOIN LATERAL (SELECT
        e.cost_input_eur + e.cost_output_eur + e.cost_cache_read_eur + e.cost_cache_write_eur AS parts,
        CASE w.direction WHEN 'input' THEN e.input_tokens - e.cache_read_tokens - e.cache_write_tokens
            WHEN 'output' THEN e.output_tokens WHEN 'cache_read' THEN e.cache_read_tokens
            WHEN 'cache_write' THEN e.cache_write_tokens ELSE 0 END AS tokens,
        CASE w.direction WHEN 'input' THEN e.cost_input_eur WHEN 'output' THEN e.cost_output_eur
            WHEN 'cache_read' THEN e.cost_cache_read_eur WHEN 'cache_write' THEN e.cost_cache_write_eur
            ELSE 0 END AS cost
    ) AS v
    WHERE e.gateway = $2 AND e.model = p.model AND e.real_model = p.real_model
        AND e.occurred_at >= $1::date::timestamp AT TIME ZONE 'UTC' AND e.occurred_at <= w.at
        AND (w.direction = 'last' OR (NOT e.unpriced AND (e.cost_eur = 0 OR v.parts > 0) AND v.tokens > 0))
        AND (w.direction <> 'input' OR e.cost_input_eur = 0
            OR ((e.cache_read_tokens = 0 OR e.cost_cache_read_eur > 0)
                AND (e.cache_write_tokens = 0 OR e.cost_cache_write_eur > 0)))
    ORDER BY e.occurred_at DESC, e.request_id DESC
    LIMIT 1
) AS c
ORDER BY p.model, p.real_model`

// Prices returns, for every model as the caller named it with the model that served it through
// gateway on or after the day of since, how its newest call was priced and what the newest call
// with tokens of a direction and a cost per direction was charged for them. Such a price is that
// one call's cost divided by its tokens. A call whose cached tokens cost nothing on their own gives
// no input price, because the gateway may have charged them as input. since must not lie before
// Retention.EventsKeptFrom.
func (s *Store) Prices(ctx context.Context, gateway string, since time.Time) ([]usage.ModelPrice, error) {
	rows, err := s.pool.Query(ctx, pricesSQL, since.UTC().Format(time.DateOnly), gateway)
	if err != nil {
		return nil, fmt.Errorf("journal: prices: %w", err)
	}

	out := []usage.ModelPrice{}

	var (
		model, realModel, direction string
		at                          time.Time
		unpriced, unsplit, inInput  bool
		amount                      *string
	)

	_, err = pgx.ForEachRow(rows, []any{&model, &realModel, &direction, &at, &unpriced, &unsplit, &inInput, &amount}, func() error {
		if n := len(out); n == 0 || out[n-1].Model != model || out[n-1].RealModel != realModel {
			out = append(out, usage.ModelPrice{Model: model, RealModel: realModel})
		}

		m := &out[len(out)-1]

		if amount == nil {
			m.LastCall, m.LastState = at.UTC(), priceState(unpriced, unsplit)

			return nil
		}

		price := &usage.Price{PerMillion: *amount, At: at.UTC(), InInput: inInput}

		switch direction {
		case "input":
			m.Input = price
		case "output":
			m.Output = price
		case "cache_read":
			m.CacheRead = price
		case "cache_write":
			m.CacheWrite = price
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("journal: prices: %w", err)
	}

	return out, nil
}

func priceState(unpriced, unsplit bool) usage.PriceState {
	switch {
	case unpriced:
		return usage.Unpriced
	case unsplit:
		return usage.Unsplit
	default:
		return usage.Priced
	}
}
