package journal

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const priceLossCandidatesSQL = `
SELECT model, real_model
FROM journal_daily
WHERE day >= $1::date
GROUP BY model, real_model
HAVING max(day) FILTER (WHERE unpriced_requests > 0) >= min(day) FILTER (WHERE requests > unpriced_requests)
ORDER BY model, real_model`

const priceLossesSQL = `
WITH candidate AS (
    SELECT * FROM unnest($2::text[], $3::text[]) AS c (model, real_model)
), priced AS (
    SELECT e.model, e.real_model, max(e.occurred_at) AS last_priced
    FROM journal_event e JOIN candidate c USING (model, real_model)
    WHERE e.occurred_at >= $1 AND NOT e.unpriced
    GROUP BY e.model, e.real_model
)
SELECT p.model, p.real_model, p.last_priced, min(e.occurred_at), count(*)
FROM priced p
JOIN journal_event e ON e.model = p.model AND e.real_model = p.real_model
WHERE e.occurred_at >= $1 AND e.occurred_at > p.last_priced AND e.unpriced
    AND ($5 = '' OR (e.caller_kind = $4 AND e.caller_id = $5))
GROUP BY p.model, p.real_model, p.last_priced
ORDER BY p.last_priced DESC, p.model, p.real_model`

// PriceLosses returns the models, as the caller named them with the model that served them, whose
// last call with a price at or after since was followed by calls without one, the most recent loss
// first. The last price is that of every caller's calls. With an empty caller the calls without a
// price of every caller count; otherwise only those of caller of kind, and a model this caller did
// not call without a price since the loss is left out. A model priced at 0 is never unpriced, so it
// never appears.
func (s *Store) PriceLosses(ctx context.Context, since time.Time, kind usage.CallerKind, caller string) ([]usage.PriceLoss, error) {
	losses, err := s.priceLosses(ctx, since, kind, caller)
	if err != nil {
		return nil, fmt.Errorf("journal: price losses: %w", err)
	}

	return losses, nil
}

func (s *Store) priceLosses(ctx context.Context, since time.Time, kind usage.CallerKind, caller string) ([]usage.PriceLoss, error) {
	rows, err := s.pool.Query(ctx, priceLossCandidatesSQL, since.UTC().Format(time.DateOnly))
	if err != nil {
		return nil, err
	}

	var models, realModels []string

	if _, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (struct{}, error) {
		var model, realModel string
		if err := r.Scan(&model, &realModel); err != nil {
			return struct{}{}, err
		}

		models, realModels = append(models, model), append(realModels, realModel)

		return struct{}{}, nil
	}); err != nil {
		return nil, err
	}

	losses := []usage.PriceLoss{}
	if len(models) == 0 {
		return losses, nil
	}

	rows, err = s.pool.Query(ctx, priceLossesSQL, since, models, realModels, string(kind), caller)
	if err != nil {
		return nil, err
	}

	return pgx.AppendRows(losses, rows, func(r pgx.CollectableRow) (usage.PriceLoss, error) {
		var l usage.PriceLoss

		err := r.Scan(&l.Model, &l.RealModel, &l.LastPriced, &l.FirstUnpriced, &l.Unpriced)
		l.LastPriced, l.FirstUnpriced = l.LastPriced.UTC(), l.FirstUnpriced.UTC()

		return l, err
	})
}
