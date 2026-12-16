package main

import (
	"context"
	"fmt"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func budgetQueries(ctx context.Context, store *journal.Store, today time.Time) ([]portalQuery, error) {
	current := monthOf(today)
	page := journal.RankQuery{From: current, To: current, Order: journal.MeasureCost, Limit: callPage}

	people, err := store.Rank(ctx, withBy(page, journal.ByPerson))
	if err != nil {
		return nil, fmt.Errorf("people of the page: %w", err)
	}

	centres, err := store.Rank(ctx, withBy(page, journal.ByCostCenter))
	if err != nil {
		return nil, fmt.Errorf("cost centres of the page: %w", err)
	}

	callers := make([]string, 0, len(people.Rows))
	for _, r := range people.Rows {
		callers = append(callers, r.ID)
	}

	facts, err := store.CallerFacts(ctx, usage.DefaultGateway, current, callers)
	if err != nil {
		return nil, fmt.Errorf("facts of the page: %w", err)
	}

	var ofPeople, inCentres, ofCentres []journal.SpendFilter

	for _, c := range callers {
		ofPeople = append(ofPeople, journal.SpendFilter{Caller: c})
		inCentres = append(inCentres, journal.SpendFilter{Caller: c, CostCenter: facts[c].CostCenter})
	}

	for _, r := range centres.Rows {
		ofCentres = append(ofCentres, journal.SpendFilter{CostCenter: r.ID})
	}

	spend := func(name, comment string, filters []journal.SpendFilter) portalQuery {
		return portalQuery{"budgets: " + name, comment, func(ctx context.Context) (int64, error) {
			s, err := store.BudgetSpend(ctx, usage.DefaultGateway, current, filters)

			return int64(len(s)), err
		}}
	}

	return []portalQuery{
		{"budgets: cost centre and tier of a page of people", "Newest cost centre and tier of the first 50 people, current month", func(ctx context.Context) (int64, error) {
			f, err := store.CallerFacts(ctx, usage.DefaultGateway, current, callers)

			return int64(len(f)), err
		}},
		spend("spend of a page of people", "Spend of the first 50 people, current month", ofPeople),
		spend("spend of a page of people in their cost centres", "Spend of the first 50 people in their newest cost centre, current month", inCentres),
		spend("spend of a page of cost centres", "Spend of the first 50 cost centres, current month", ofCentres),
		spend("spend of the organisation", "Spend of every call, current month", []journal.SpendFilter{{}}),
	}, nil
}

func withBy(q journal.RankQuery, by journal.Dimension) journal.RankQuery {
	q.By = by

	return q
}
