package journal

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mahauber/agentgateway-portal/internal/money"
)

const callerFactsSQL = `
SELECT c.id,
    coalesce((SELECT m.cost_center FROM journal_monthly m
        WHERE m.caller_kind IN ('person', 'machine') AND m.caller_id = c.id AND m.month = $2::date AND m.gateway = $3
        ORDER BY m.last_call_at DESC NULLS LAST LIMIT 1), ''),
    coalesce((SELECT e.budget_tier FROM journal_event e
        WHERE e.caller_kind IN ('person', 'machine') AND e.caller_id = c.id AND e.gateway = $3
            AND e.occurred_at >= $2::date AND e.occurred_at < $4::date AND e.budget_tier IS NOT NULL
        ORDER BY e.occurred_at DESC LIMIT 1), '')
FROM unnest($1::text[]) AS c (id)`

// CallerFacts is what the journal knows of a person or machine in a month: the cost centre and the
// budget tier of its newest call, each empty when unknown.
type CallerFacts struct {
	CostCenter string
	Tier       string
}

// CallerFacts returns the facts of each of the callers, people or machines, through gateway in the
// month that starts at month. The tier comes from the single calls, so it is unknown for a month
// whose calls are past their retention.
func (s *Store) CallerFacts(ctx context.Context, gateway string, month time.Time, callers []string) (map[string]CallerFacts, error) {
	start, end := monthDays(month)

	rows, err := s.pool.Query(ctx, callerFactsSQL, callers, start, gateway, end)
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

// SpendFilter selects the monthly sums of a budget: the calls of a person or machine, of a cost
// centre, of a model, or of a combination; an empty field selects any.
type SpendFilter struct {
	Caller     string
	CostCenter string
	Model      string
}

// Spend is what the calls a SpendFilter selects cost in a month, and the time of the newest.
type Spend struct {
	Cost     money.Units
	LastCall time.Time
}

// BudgetSpend returns the spend through gateway in the month that starts at month of each filter,
// in the order of filters, from the monthly sums. Filters with the same fields set share a query.
func (s *Store) BudgetSpend(ctx context.Context, gateway string, month time.Time, filters []SpendFilter) ([]Spend, error) {
	out := make([]Spend, len(filters))
	shapes := map[[3]bool][]int{}

	for i, f := range filters {
		shape := [3]bool{f.Caller != "", f.CostCenter != "", f.Model != ""}
		shapes[shape] = append(shapes[shape], i)
	}

	start, _ := monthDays(month)

	for shape, idx := range shapes {
		if err := s.spendOf(ctx, gateway, start, shape, idx, filters, out); err != nil {
			return nil, err
		}
	}

	return out, nil
}

func (s *Store) spendOf(ctx context.Context, gateway, start string, shape [3]bool, idx []int, filters []SpendFilter, out []Spend) error {
	ids := make([]int32, 0, len(idx))
	caller, cc, model := make([]string, 0, len(idx)), make([]string, 0, len(idx)), make([]string, 0, len(idx))

	for _, i := range idx {
		ids = append(ids, int32(i)) //nolint:gosec // indexes of a page of filters
		caller, cc, model = append(caller, filters[i].Caller), append(cc, filters[i].CostCenter), append(model, filters[i].Model)
	}

	conds := []string{"m.month = $5::date", "m.gateway = $6"}
	if shape[0] {
		conds = append(conds, "m.caller_kind IN ('person', 'machine')", "m.caller_id = f.caller")
	}

	if shape[1] {
		conds = append(conds, "m.cost_center = f.cost_center")
	}

	if shape[2] {
		conds = append(conds, "m.model = f.model")
	}

	query := `SELECT f.i, coalesce(sum(m.cost_eur), 0)::text, max(m.last_call_at)
FROM unnest($1::int[], $2::text[], $3::text[], $4::text[]) AS f (i, caller, cost_center, model)
LEFT JOIN journal_monthly m ON ` + strings.Join(conds, " AND ") + `
GROUP BY f.i`

	rows, err := s.pool.Query(ctx, query, ids, caller, cc, model, start, gateway)
	if err != nil {
		return fmt.Errorf("journal: budget spend: %w", err)
	}

	_, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (struct{}, error) {
		var (
			i    int32
			cost string
			last *time.Time
		)

		if err := r.Scan(&i, &cost, &last); err != nil {
			return struct{}{}, err
		}

		units, err := money.Round(cost)
		if err != nil {
			return struct{}{}, err
		}

		out[i].Cost = units
		if last != nil {
			out[i].LastCall = last.UTC()
		}

		return struct{}{}, nil
	})
	if err != nil {
		return fmt.Errorf("journal: budget spend: %w", err)
	}

	return nil
}
