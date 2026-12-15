package journal

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const summarySQL = `
SELECT caller_kind, sum(cost_eur)::text, sum(requests)::bigint, sum(input_tokens + output_tokens)::bigint,
    sum(unpriced_requests)::bigint
FROM journal_daily
WHERE day >= $1::date AND day <= $2::date AND ($3 = '' OR gateway = $3) AND ($4::jsonb IS NULL OR tags @> $4::jsonb)
GROUP BY caller_kind
ORDER BY sum(cost_eur) DESC, caller_kind`

const gatewaySummarySQL = `
SELECT gateway, sum(cost_eur)::text, sum(requests)::bigint
FROM journal_daily
WHERE day >= $1::date AND day <= $2::date AND ($3 = '' OR gateway = $3) AND ($4::jsonb IS NULL OR tags @> $4::jsonb)
GROUP BY gateway
ORDER BY sum(cost_eur) DESC, gateway`

// KindSummary is what the callers of one kind spent in a range of days.
type KindSummary struct {
	Kind  usage.CallerKind
	Cost  money.Units
	Calls int64
}

// GatewaySummary is what the callers of one gateway spent in a range of days.
type GatewaySummary struct {
	Gateway string
	Cost    money.Units
	Calls   int64
}

// Summary is what all callers spent in a range of days. Tokens counts input and output tokens as
// agentgateway logs them; the input tokens include those read from or written to the prompt cache.
type Summary struct {
	Cost   money.Units
	Calls  int64
	Tokens int64
	// Unpriced counts the calls among Calls that had no price and are recorded at 0.
	Unpriced     int64
	ByCallerKind []KindSummary
	ByGateway    []GatewaySummary
	// JournalStart is the first day with a daily sum, or nil while the journal is empty.
	JournalStart *time.Time
}

// Summary returns the sums of the days in the range, from and to included, as dates in UTC, of the
// calls through gateway, or through every gateway when it is empty, and of the daily sums whose
// tags hold every pair of tags, with the most expensive caller kind and gateway first. Each cost is
// the exact sum of the journal rounded to units.
func (s *Store) Summary(ctx context.Context, from, to time.Time, gateway string, tags map[string]string) (Summary, error) {
	var sum Summary

	fromDay, toDay := from.UTC().Format(time.DateOnly), to.UTC().Format(time.DateOnly)

	contains, err := tagFilter(tags)
	if err != nil {
		return sum, err
	}

	rows, err := s.pool.Query(ctx, summarySQL, fromDay, toDay, gateway, contains)
	if err != nil {
		return sum, fmt.Errorf("journal: summary: %w", err)
	}

	total := []string{}

	sum.ByCallerKind, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (KindSummary, error) {
		var (
			k        KindSummary
			cost     string
			tokens   int64
			unpriced int64
			roundErr error
		)

		if err := r.Scan(&k.Kind, &cost, &k.Calls, &tokens, &unpriced); err != nil {
			return k, err
		}

		k.Cost, roundErr = money.Round(cost)
		total = append(total, cost)
		sum.Calls += k.Calls
		sum.Tokens += tokens
		sum.Unpriced += unpriced

		return k, roundErr
	})
	if err != nil {
		return Summary{}, fmt.Errorf("journal: summary: %w", err)
	}

	if sum.Cost, err = money.Sum(total...); err != nil {
		return Summary{}, fmt.Errorf("journal: summary: %w", err)
	}

	if sum.ByGateway, err = s.gatewaySummary(ctx, fromDay, toDay, gateway, contains); err != nil {
		return Summary{}, fmt.Errorf("journal: summary by gateway: %w", err)
	}

	var start *time.Time
	if err := s.pool.QueryRow(ctx, "SELECT min(day)::timestamp AT TIME ZONE 'UTC' FROM journal_daily").Scan(&start); err != nil {
		return Summary{}, fmt.Errorf("journal: start: %w", err)
	}

	if start != nil {
		utc := start.UTC()
		sum.JournalStart = &utc
	}

	return sum, nil
}

func (s *Store) gatewaySummary(ctx context.Context, fromDay, toDay, gateway string, contains *string) ([]GatewaySummary, error) {
	rows, err := s.pool.Query(ctx, gatewaySummarySQL, fromDay, toDay, gateway, contains)
	if err != nil {
		return nil, err
	}

	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (GatewaySummary, error) {
		var (
			g    GatewaySummary
			cost string
		)

		if err := r.Scan(&g.Gateway, &cost, &g.Calls); err != nil {
			return g, err
		}

		g.Cost, err = money.Round(cost)

		return g, err
	})
}

func tagFilter(tags map[string]string) (*string, error) {
	if len(tags) == 0 {
		return nil, nil
	}

	b, err := json.Marshal(tags)
	if err != nil {
		return nil, fmt.Errorf("journal: encode tags: %w", err)
	}

	f := string(b)

	return &f, nil
}
