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

const callerMonthSQL = `
SELECT GROUPING(day, model), coalesce(day, $3::date), coalesce(model, ''), coalesce(sum(requests), 0)::bigint,
    coalesce(sum(input_tokens), 0)::bigint, coalesce(sum(output_tokens), 0)::bigint,
    coalesce(sum(cache_read_tokens), 0)::bigint, coalesce(sum(cache_write_tokens), 0)::bigint,
    coalesce(sum(cost_eur), 0)::text, coalesce(sum(unpriced_requests), 0)::bigint
FROM journal_daily
WHERE caller_kind = $1 AND caller_id = $2 AND day >= $3::date AND day < $4::date
GROUP BY GROUPING SETS ((day, model), (day), (model), ())
ORDER BY 1 DESC, 2, sum(cost_eur) DESC, 3`

const (
	groupedDayModel = 0
	groupedDay      = 1
	groupedModel    = 2
	groupedAll      = 3
)

var totalsSomeSQL = strings.Replace(totalsSQL, "{{caller}}", " AND caller_id = ANY($6)", 1)

// CallerMonth returns what the caller of kind spent through every gateway in the month that starts
// at month, in total, by model and by day and model, read from the daily sums. A caller without
// calls in that month gets a zero Month.
func (s *Store) CallerMonth(ctx context.Context, kind usage.CallerKind, caller string, month time.Time) (usage.Month, error) {
	start, end := monthDays(month)

	rows, err := s.pool.Query(ctx, callerMonthSQL, string(kind), caller, start, end)
	if err != nil {
		return usage.Month{}, fmt.Errorf("journal: month of %s/%s: %w", kind, caller, err)
	}

	var m usage.Month

	days := map[time.Time]int{}

	_, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (struct{}, error) {
		var (
			grouping int
			day      time.Time
			spend    string
			ms       usage.ModelSpend
			tokens   usage.Tokens
		)

		if err := r.Scan(&grouping, &day, &ms.Model, &ms.Calls, &tokens.Input, &tokens.Output,
			&tokens.CacheRead, &tokens.CacheWrite, &spend, &ms.Unpriced); err != nil {
			return struct{}{}, err
		}

		ms.Tokens = tokens.Input + tokens.Output

		ms.Spend, err = money.Round(spend)
		if err != nil {
			return struct{}{}, err
		}

		switch grouping {
		case groupedAll:
			m.Spend, m.Calls, m.Unpriced, m.Tokens = ms.Spend, ms.Calls, ms.Unpriced, tokens
		case groupedModel:
			m.ByModel = append(m.ByModel, ms)
		case groupedDay:
			days[day.UTC()] = len(m.Days)
			m.Days = append(m.Days, usage.Day{Day: day.UTC(), Calls: ms.Calls, Tokens: ms.Tokens, Spend: ms.Spend, Unpriced: ms.Unpriced})
		case groupedDayModel:
			i, ok := days[day.UTC()]
			if !ok {
				return struct{}{}, fmt.Errorf("model %s on %s without its day", ms.Model, day.Format(time.DateOnly))
			}

			m.Days[i].ByModel = append(m.Days[i].ByModel, ms)
		}

		return struct{}{}, nil
	})
	if err != nil {
		return usage.Month{}, fmt.Errorf("journal: month of %s/%s: %w", kind, caller, err)
	}

	return m, nil
}

// TotalsOf returns, per caller of kind among callers, what it spent through gateway, or through
// every gateway when it is empty, in the month that starts at month, as Totals does for every
// caller. A caller without calls in that month is missing from the map.
func (s *Store) TotalsOf(ctx context.Context, gateway string, kind usage.CallerKind, callers []string, month time.Time) (map[string]usage.Total, error) {
	if len(callers) == 0 {
		return map[string]usage.Total{}, nil
	}

	startDay, _ := monthDays(month)
	start, end := monthBounds(month)

	rows, err := s.pool.Query(ctx, totalsSomeSQL, string(kind), startDay, start, end, gateway, callers)
	if err != nil {
		return nil, fmt.Errorf("journal: totals of %s: %w", kind, err)
	}

	totals, err := collectTotals(rows)
	if err != nil {
		return nil, fmt.Errorf("journal: totals of %s: %w", kind, err)
	}

	return totals, nil
}
