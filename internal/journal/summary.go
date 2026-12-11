package journal

import (
	"context"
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
WHERE day >= $1::date AND day <= $2::date
GROUP BY caller_kind
ORDER BY sum(cost_eur) DESC, caller_kind`

// KindSummary is what the callers of one kind spent in a range of days.
type KindSummary struct {
	Kind  usage.CallerKind
	Cost  money.Units
	Calls int64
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
	// JournalStart is the first day with a daily sum, or nil while the journal is empty.
	JournalStart *time.Time
}

// Summary returns the sums of the days in the range, from and to included, as dates in UTC, with the
// most expensive caller kind first. Each cost is the exact sum of the journal rounded to units.
func (s *Store) Summary(ctx context.Context, from, to time.Time) (Summary, error) {
	var sum Summary

	rows, err := s.pool.Query(ctx, summarySQL, from.UTC().Format(time.DateOnly), to.UTC().Format(time.DateOnly))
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
