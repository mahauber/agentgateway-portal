package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const (
	budgetDomain               = "agentgateway-portal"
	budgetUnitsPerCurrencyUnit = 100_000
	budgetPots                 = 500
)

var budgetEntries = map[string]budgets.Mapping{
	"tier":        {Field: budgets.Tier, Label: "Tier"},
	"user":        {Field: budgets.Caller, Label: "Person"},
	"cost_center": {Field: budgets.CostCenter, Label: "Cost centre"},
}

type budgetCluster struct {
	rendered []byte
}

func (c budgetCluster) Get(_ context.Context, _ client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	switch o := obj.(type) {
	case *unstructured.Unstructured:
		descriptor := func(names ...string) any {
			entries := []any{}
			for _, n := range names {
				entries = append(entries, map[string]any{"name": n, "expression": "x"})
			}

			return map[string]any{"entries": entries, "unit": "Tokens", "cost": "c"}
		}
		o.Object = map[string]any{"spec": map[string]any{"traffic": map[string]any{"rateLimit": map[string]any{"global": map[string]any{
			"backendRef": map[string]any{"name": "ratelimit", "port": int64(8081)}, "domain": budgetDomain,
			"descriptors": []any{descriptor("tier", "user"), descriptor("cost_center"), descriptor("cost_center", "user")},
		}}}}}
	case *corev1.ConfigMap:
		o.Data = map[string]string{budgets.ConfigFile: string(c.rendered)}
	}

	return nil
}

func (budgetCluster) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return nil
}

func budgetSettings(address string) budgets.Settings {
	return budgets.Settings{
		Gateway: usage.DefaultGateway, Policies: []budgets.PolicyRef{{Namespace: "scale", Name: "people"}}, Entries: budgetEntries,
		UnitsPerCurrencyUnit: budgetUnitsPerCurrencyUnit,
		RateLimit:            budgets.RateLimit{Namespace: "scale", Name: "budget-ratelimit-default", Address: address},
	}
}

func budgetConfig(ctx context.Context) ([]byte, error) {
	s := budgetSettings("")

	d, err := budgets.Discover(ctx, budgetCluster{}, s.Policies, s.Entries, s.PersonClaim)
	if err != nil {
		return nil, err
	}

	whole := func(n int64) int64 { return n * budgetUnitsPerCurrencyUnit }
	amounts := []budgets.Amount{
		{Descriptor: []string{"tier", "user"}, Values: []string{"small"}, Units: whole(20)},
		{Descriptor: []string{"tier", "user"}, Values: []string{"large"}, Units: whole(100)},
		{Descriptor: []string{"cost_center"}, Values: []string{}, Units: whole(1_000)},
		{Descriptor: []string{"cost_center", "user"}, Values: []string{}, Units: whole(50)},
	}

	for i := range budgetPots {
		amounts = append(amounts, budgets.Amount{Descriptor: []string{"cost_center"}, Values: []string{fmt.Sprintf("cc-%05d", i)}, Units: whole(5_000)})
	}

	cfg, _ := budgets.Render(d.Domain, d.Dimensions, nil, amounts)

	return cfg.File()
}

func writeBudgetConfig(ctx context.Context, path string) error {
	data, err := budgetConfig(ctx)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	return os.WriteFile(path, data, 0o644)
}

func rankedIDs(ctx context.Context, store *journal.Store, q journal.RankQuery) ([]string, error) {
	r, err := store.Rank(ctx, q)
	if err != nil {
		return nil, err
	}

	ids := make([]string, 0, len(r.Rows))

	for _, row := range r.Rows {
		if row.ID != "" {
			ids = append(ids, row.ID)
		}
	}

	return ids, nil
}

func budgetQueries(ctx context.Context, pool *pgxpool.Pool, store *journal.Store, today time.Time, person, address string) ([]portalQuery, error) {
	current := monthOf(today)
	page := journal.RankQuery{From: current, To: current, Order: journal.MeasureCost, Limit: callPage}

	callers, err := rankedIDs(ctx, store, withBy(page, journal.ByPerson))
	if err != nil {
		return nil, fmt.Errorf("people of the page: %w", err)
	}

	queries := []portalQuery{
		{"budgets: cost centre of a person", "Newest cost centre of the busiest person, current month", func(ctx context.Context) (int64, error) {
			f, err := store.CallerFacts(ctx, usage.DefaultGateway, current, []string{person})

			return int64(len(f)), err
		}},
		{"budgets: cost centres of a page of people", "Newest cost centre of the first 50 people by cost, current month", func(ctx context.Context) (int64, error) {
			f, err := store.CallerFacts(ctx, usage.DefaultGateway, current, callers)

			return int64(len(f)), err
		}},
		{"budgets: cost centres of the month", "Every cost centre with calls this month, which the budget alerts ask the rate limit service for under an amount for every other cost centre", func(ctx context.Context) (int64, error) {
			list, err := store.MonthCostCenters(ctx, usage.DefaultGateway, current)

			return int64(len(list)), err
		}},
		{"budgets: changes of tier", "The people whose calls of the month name more than one budget tier, which the leader reads every 15 seconds", func(ctx context.Context) (int64, error) {
			list, err := store.TierChanges(ctx, usage.DefaultGateway, current)

			return int64(len(list)), err
		}},
	}

	if address == "" {
		return queries, nil
	}

	rendered, err := budgetConfig(ctx)
	if err != nil {
		return nil, err
	}

	cluster := budgetCluster{rendered: rendered}
	carried := budgets.NewCarryOvers(pool)
	services := []*budgets.Usage{budgets.NewUsage(budgetSettings(address), cluster, cluster, store, nil).WithClock(func() time.Time { return today }).WithCarryOvers(carried, nil)}
	carrier := &budgets.Carrier{Usage: services[0], Journal: store, Ledger: carried, Timeout: time.Minute, After: time.Hour, Logger: slog.New(slog.DiscardHandler)}

	return append(queries,
		portalQuery{"budgets: page of people with budgets", "Usage, first 50 people by cost and the budgets of each from the rate limit service in one request, current month", func(ctx context.Context) (int64, error) {
			ids, err := rankedIDs(ctx, store, withBy(page, journal.ByPerson))
			if err != nil {
				return 0, err
			}

			found, err := budgets.OfPeople(ctx, services, current, ids)

			return int64(len(found)), err
		}},
		portalQuery{"budgets: page of cost centres with budgets", "Usage, first 50 cost centres by cost and the pot of each from the rate limit service in one request, current month", func(ctx context.Context) (int64, error) {
			ids, err := rankedIDs(ctx, store, withBy(page, journal.ByCostCenter))
			if err != nil {
				return 0, err
			}

			found, err := budgets.OfValues(ctx, services, current, budgets.CostCenter, ids)

			return int64(len(found)), err
		}},
		portalQuery{"budgets: budgets of a page of people", "The budgets of the first 50 people: their cost centres and the one request to the rate limit service, without the ranking", func(ctx context.Context) (int64, error) {
			found, err := budgets.OfPeople(ctx, services, current, callers)

			return int64(len(found)), err
		}},
		portalQuery{"budgets: counters of the budget alerts", "The leader's minute of budget alerts: the cost centres of the month and every cost centre's counter, own amount or the default's, from the rate limit service", func(ctx context.Context) (int64, error) {
			found, err := services[0].Shared(ctx)

			return int64(len(found)), err
		}},
		portalQuery{"budgets: carry-over between tiers", "The leader's round every 15 seconds with nothing left to carry over: the changes of tier, what was carried over and the counters of the other tiers from the rate limit service", func(ctx context.Context) (int64, error) {
			return 0, carrier.RunOnce(ctx)
		}},
	), nil
}

func withBy(q journal.RankQuery, by journal.Dimension) journal.RankQuery {
	q.By = by

	return q
}
