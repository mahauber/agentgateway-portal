package journal

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const callerFactsSQL = `
SELECT c.id,
    coalesce((SELECT m.cost_center FROM journal_monthly m
        WHERE m.caller_kind IN ('person', 'machine') AND m.caller_id = c.id AND m.month = $2::date AND m.gateway = $3
        ORDER BY m.last_call_at DESC NULLS LAST LIMIT 1), ''),
    coalesce(t.tier, '')
FROM unnest($1::text[]) AS c (id)
LEFT JOIN journal_tier t ON t.month = $2::date AND t.gateway = $3 AND t.caller_id = c.id`

// CallerFacts is what the journal knows of a person or machine in a month: the cost centre of its
// newest call and the budget tier of its newest call that names one, each empty when unknown.
type CallerFacts struct {
	CostCenter string
	Tier       string
}

// CallerFacts returns the facts of each of the callers, people or machines, through gateway in the
// month that starts at month.
func (s *Store) CallerFacts(ctx context.Context, gateway string, month time.Time, callers []string) (map[string]CallerFacts, error) {
	start, _ := monthDays(month)

	rows, err := s.pool.Query(ctx, callerFactsSQL, callers, start, gateway)
	if err != nil {
		return nil, fmt.Errorf("journal: caller facts: %w", err)
	}

	out := make(map[string]CallerFacts, len(callers))

	_, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (struct{}, error) {
		var (
			id string
			f  CallerFacts
		)

		if err := r.Scan(&id, &f.CostCenter, &f.Tier); err != nil {
			return struct{}{}, err
		}

		out[id] = f

		return struct{}{}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("journal: caller facts: %w", err)
	}

	return out, nil
}

const tierChangesSQL = `
SELECT caller_id, tier, tiers FROM journal_tier
WHERE month = $1::date AND gateway = $2 AND cardinality(tiers) > 1
ORDER BY caller_id`

// TierChange is a person or application whose calls of a month name more than one budget tier: the
// tier of the newest call and all of them, sorted.
type TierChange struct {
	Caller string
	Tier   string
	Tiers  []string
}

// TierChanges returns the callers through gateway whose calls of the month that starts at month
// name more than one budget tier, sorted.
func (s *Store) TierChanges(ctx context.Context, gateway string, month time.Time) ([]TierChange, error) {
	start, _ := monthDays(month)

	rows, err := s.pool.Query(ctx, tierChangesSQL, start, gateway)
	if err != nil {
		return nil, fmt.Errorf("journal: tier changes: %w", err)
	}

	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[TierChange])
	if err != nil {
		return nil, fmt.Errorf("journal: tier changes: %w", err)
	}

	return out, nil
}

const (
	monthCostCentersSQL = `SELECT DISTINCT cost_center FROM journal_monthly
WHERE month = $1::date AND gateway = $2 AND cost_center <> '' ORDER BY 1`
	monthModelsSQL = `SELECT DISTINCT model FROM journal_monthly
WHERE month = $1::date AND gateway = $2 AND model <> '' ORDER BY 1`
)

// MonthCostCenters returns the cost centres of the calls through gateway in the month that starts
// at month, sorted.
func (s *Store) MonthCostCenters(ctx context.Context, gateway string, month time.Time) ([]string, error) {
	return s.monthValues(ctx, "cost centres", monthCostCentersSQL, gateway, month)
}

// MonthModels returns the models, as the callers named them, of the calls through gateway in the
// month that starts at month, sorted.
func (s *Store) MonthModels(ctx context.Context, gateway string, month time.Time) ([]string, error) {
	return s.monthValues(ctx, "models", monthModelsSQL, gateway, month)
}

func (s *Store) monthValues(ctx context.Context, what, query, gateway string, month time.Time) ([]string, error) {
	start, _ := monthDays(month)

	rows, err := s.pool.Query(ctx, query, start, gateway)
	if err != nil {
		return nil, fmt.Errorf("journal: %s of the month: %w", what, err)
	}

	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("journal: %s of the month: %w", what, err)
	}

	return out, nil
}
