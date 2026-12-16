package journal

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

var _ usage.Source = (*Store)(nil)

const totalsSQL = `
WITH sums AS (
    SELECT caller_id, sum(cost_eur)::text AS spend, sum(requests)::bigint AS calls
    FROM journal_monthly
    WHERE caller_kind = $1 AND month = $2::date AND ($5 = '' OR gateway = $5){{caller}}
    GROUP BY caller_id
)
SELECT s.caller_id, s.spend, s.calls, l.occurred_at, coalesce(l.client, '')
FROM sums s
LEFT JOIN LATERAL (
    SELECT e.occurred_at, e.client
    FROM journal_event e
    WHERE e.caller_kind = $1 AND e.caller_id = s.caller_id AND e.occurred_at >= $3 AND e.occurred_at < $4
        AND ($5 = '' OR e.gateway = $5)
    ORDER BY e.occurred_at DESC, e.request_id DESC
    LIMIT 1
) l ON true
ORDER BY s.caller_id`

var (
	totalsAllSQL = strings.Replace(totalsSQL, "{{caller}}", "", 1)
	totalsOneSQL = strings.Replace(totalsSQL, "{{caller}}", " AND caller_id = $6", 1)
)

const directionSumsSQL = `
SELECT coalesce(sum(input_tokens), 0)::bigint, coalesce(sum(output_tokens), 0)::bigint,
    coalesce(sum(cache_read_tokens), 0)::bigint, coalesce(sum(cache_write_tokens), 0)::bigint
FROM journal_monthly
WHERE caller_kind = $1 AND caller_id = $2 AND month = $3::date AND ($4 = '' OR gateway = $4)`

const byModelSQL = `
SELECT model, real_model, sum(requests)::bigint, sum(input_tokens + output_tokens)::bigint,
    sum(cost_eur)::text, sum(unpriced_requests)::bigint
FROM journal_monthly
WHERE caller_kind = $1 AND caller_id = $2 AND month = $3::date AND ($4 = '' OR gateway = $4)
GROUP BY model, real_model
ORDER BY sum(cost_eur) DESC, model, real_model`

// Totals returns, per caller of kind, what the caller spent through gateway, or through every
// gateway when it is empty, in the month that starts at month, with the time and client of its
// newest call. Spend is the exact sum of the journal rounded to
// units. A caller without calls in that month is missing from the map.
func (s *Store) Totals(ctx context.Context, gateway string, kind usage.CallerKind, month time.Time) (map[string]usage.Total, error) {
	totals, err := s.totals(ctx, gateway, kind, "", month)
	if err != nil {
		return nil, fmt.Errorf("journal: totals of %s: %w", kind, err)
	}

	return totals, nil
}

// Detail returns what the caller of kind spent through gateway, or through every gateway when it
// is empty, in the month that starts at month, its tokens by
// direction and its spend by model, the most expensive first. Tokens.Input counts every input
// token as agentgateway logs it, the tokens read from or written to the prompt cache included. A
// caller without calls in that month gets a zero Detail.
func (s *Store) Detail(ctx context.Context, gateway string, kind usage.CallerKind, caller string, month time.Time) (usage.Detail, error) {
	d, err := s.detail(ctx, gateway, kind, caller, month)
	if err != nil {
		return usage.Detail{}, fmt.Errorf("journal: detail of %s/%s: %w", kind, caller, err)
	}

	return d, nil
}

func (s *Store) detail(ctx context.Context, gateway string, kind usage.CallerKind, caller string, month time.Time) (usage.Detail, error) {
	var d usage.Detail

	if caller == "" {
		return d, nil
	}

	totals, err := s.totals(ctx, gateway, kind, caller, month)
	if err != nil {
		return d, err
	}

	d.Total = totals[caller]
	start, _ := monthDays(month)

	if err := s.pool.QueryRow(ctx, directionSumsSQL, string(kind), caller, start, gateway).Scan(
		&d.Tokens.Input, &d.Tokens.Output, &d.Tokens.CacheRead, &d.Tokens.CacheWrite,
	); err != nil {
		return d, fmt.Errorf("tokens: %w", err)
	}

	rows, err := s.pool.Query(ctx, byModelSQL, string(kind), caller, start, gateway)
	if err != nil {
		return d, fmt.Errorf("by model: %w", err)
	}

	d.ByModel, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (usage.ModelSpend, error) {
		var (
			m     usage.ModelSpend
			spend string
		)

		if err := r.Scan(&m.Model, &m.RealModel, &m.Calls, &m.Tokens, &spend, &m.Unpriced); err != nil {
			return m, err
		}

		m.Spend, err = money.Round(spend)

		return m, err
	})
	if err != nil {
		return d, fmt.Errorf("by model: %w", err)
	}

	return d, nil
}

func (s *Store) totals(ctx context.Context, gateway string, kind usage.CallerKind, caller string, month time.Time) (map[string]usage.Total, error) {
	startDay, _ := monthDays(month)
	start, end := monthBounds(month)

	query, args := totalsAllSQL, []any{string(kind), startDay, start, end, gateway}
	if caller != "" {
		query, args = totalsOneSQL, append(args, caller)
	}

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}

	return collectTotals(rows)
}

func collectTotals(rows pgx.Rows) (map[string]usage.Total, error) {
	totals := map[string]usage.Total{}

	_, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (struct{}, error) {
		var (
			id, spend string
			t         usage.Total
			last      *time.Time
		)

		if err := r.Scan(&id, &spend, &t.Calls, &last, &t.Client); err != nil {
			return struct{}{}, err
		}

		if last != nil {
			t.LastCall = last.UTC()
		}

		var err error

		t.Spend, err = money.Round(spend)
		totals[id] = t

		return struct{}{}, err
	})
	if err != nil {
		return nil, err
	}

	return totals, nil
}

func monthBounds(month time.Time) (time.Time, time.Time) {
	m := monthOf(month)

	return m.start(), (m + 1).start()
}

func monthDays(month time.Time) (string, string) {
	start, end := monthBounds(month)

	return start.Format(time.DateOnly), end.Format(time.DateOnly)
}
