package main

import (
	"context"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func budgetQueries(store *journal.Store, today time.Time, person string) []portalQuery {
	current := monthOf(today)

	return []portalQuery{
		{"budgets: cost centre of a person", "Newest cost centre of the busiest person, current month", func(ctx context.Context) (int64, error) {
			f, err := store.CallerFacts(ctx, usage.DefaultGateway, current, []string{person})

			return int64(len(f)), err
		}},
	}
}
