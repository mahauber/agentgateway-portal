package journal

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const priceLossCandidatesSQL = `
SELECT gateway, model, real_model
FROM journal_daily
WHERE day >= $1::date AND ($2 = '' OR gateway = $2)
GROUP BY gateway, model, real_model
HAVING max(day) FILTER (WHERE unpriced_requests > 0) >= min(day) FILTER (WHERE requests > unpriced_requests)
ORDER BY gateway, model, real_model`

const priceLossesSQL = `
WITH candidate AS (
    SELECT * FROM unnest($2::text[], $3::text[], $4::text[]) AS c (gateway, model, real_model)
), priced AS (
    SELECT e.gateway, e.model, e.real_model, max(e.occurred_at) AS last_priced
    FROM journal_event e JOIN candidate c USING (gateway, model, real_model)
    WHERE e.occurred_at >= $1 AND NOT e.unpriced
    GROUP BY e.gateway, e.model, e.real_model
)
SELECT p.gateway, p.model, p.real_model, p.last_priced, min(e.occurred_at), count(*)
FROM priced p
JOIN journal_event e ON e.gateway = p.gateway AND e.model = p.model AND e.real_model = p.real_model
WHERE e.occurred_at >= $1 AND e.occurred_at > p.last_priced AND e.unpriced
    AND ($6 = '' OR (e.caller_kind = $5 AND e.caller_id = $6))
GROUP BY p.gateway, p.model, p.real_model, p.last_priced
ORDER BY p.last_priced DESC, p.gateway, p.model, p.real_model`

// PriceLosses returns the models, as the caller named them with the model that served them, whose
// last call with a price through one gateway at or after since was followed by calls without one
// through the same gateway, the most recent loss first. An empty gateway looks at every gateway,
// each on its own. The last price is that of every caller's calls. With an empty caller the calls without a
// price of every caller count; otherwise only those of caller of kind, and a model this caller did
// not call without a price since the loss is left out. A model priced at 0 is never unpriced, so it
// never appears.
func (s *Store) PriceLosses(ctx context.Context, since time.Time, gateway string, kind usage.CallerKind, caller string) ([]usage.PriceLoss, error) {
	losses, err := s.priceLosses(ctx, since, gateway, kind, caller)
	if err != nil {
		return nil, fmt.Errorf("journal: price losses: %w", err)
	}

	return losses, nil
}

func (s *Store) priceLosses(ctx context.Context, since time.Time, gateway string, kind usage.CallerKind, caller string) ([]usage.PriceLoss, error) {
	rows, err := s.pool.Query(ctx, priceLossCandidatesSQL, since.UTC().Format(time.DateOnly), gateway)
	if err != nil {
		return nil, err
	}

	var gateways, models, realModels []string

	if _, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (struct{}, error) {
		var gw, model, realModel string
		if err := r.Scan(&gw, &model, &realModel); err != nil {
			return struct{}{}, err
		}

		gateways = append(gateways, gw)
		models, realModels = append(models, model), append(realModels, realModel)

		return struct{}{}, nil
	}); err != nil {
		return nil, err
	}

	losses := []usage.PriceLoss{}
	if len(models) == 0 {
		return losses, nil
	}

	rows, err = s.pool.Query(ctx, priceLossesSQL, since, gateways, models, realModels, string(kind), caller)
	if err != nil {
		return nil, err
	}

	return pgx.AppendRows(losses, rows, func(r pgx.CollectableRow) (usage.PriceLoss, error) {
		var l usage.PriceLoss

		err := r.Scan(&l.Gateway, &l.Model, &l.RealModel, &l.LastPriced, &l.FirstUnpriced, &l.Unpriced)
		l.LastPriced, l.FirstUnpriced = l.LastPriced.UTC(), l.FirstUnpriced.UTC()

		return l, err
	})
}
