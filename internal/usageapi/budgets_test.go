package usageapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/journal"
)

type budgetCluster struct {
	client.Reader

	rendered []byte
}

func (c budgetCluster) Get(_ context.Context, _ client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	switch o := obj.(type) {
	case *unstructured.Unstructured:
		entries := func(names ...string) any {
			out := []any{}
			for _, n := range names {
				out = append(out, map[string]any{"name": n, "expression": "x"})
			}

			return map[string]any{"entries": out, "unit": "Tokens", "cost": "c"}
		}
		o.Object = map[string]any{"spec": map[string]any{"traffic": map[string]any{"rateLimit": map[string]any{"global": map[string]any{
			"backendRef": map[string]any{"name": "ratelimit", "port": int64(8081)}, "domain": "budgets",
			"descriptors": []any{entries("tier", "user"), entries("cost_center"), entries("model"), entries("org")},
		}}}}}
	case *corev1.ConfigMap:
		o.Data = map[string]string{budgets.ConfigFile: string(c.rendered)}
	}

	return nil
}

type budgetJournal struct{}

func (budgetJournal) CallerFacts(_ context.Context, _ string, _ time.Time, callers []string) (map[string]journal.CallerFacts, error) {
	out := map[string]journal.CallerFacts{}
	for _, c := range callers {
		out[c] = journal.CallerFacts{CostCenter: "CC-1", Tier: "large"}
	}

	return out, nil
}

func (budgetJournal) BudgetSpend(_ context.Context, _ string, _ time.Time, filters []journal.SpendFilter) ([]journal.Spend, error) {
	out := make([]journal.Spend, len(filters))
	for i := range filters {
		out[i] = journal.Spend{Cost: 30 * 100_000, LastCall: testNow.Add(-time.Hour)}
	}

	return out, nil
}

func budgetUsage(t *testing.T) *budgets.Usage {
	t.Helper()

	dims := []budgets.Dimension{
		{Entries: []budgets.Entry{{Name: "tier", Field: budgets.Tier}, {Name: "user", Field: budgets.Caller}}},
		{Entries: []budgets.Entry{{Name: "cost_center", Field: budgets.CostCenter}}},
		{Entries: []budgets.Entry{{Name: "model", Field: budgets.Model}}},
		{Entries: []budgets.Entry{{Name: "org", Field: budgets.Organisation}}},
	}
	cfg, _ := budgets.Render("budgets", dims, nil, []budgets.Amount{
		{Descriptor: []string{"tier", "user"}, Values: []string{"large"}, Units: 2_000_000},
		{Descriptor: []string{"cost_center"}, Values: []string{"CC-1"}, Units: 500_000_000},
		{Descriptor: []string{"org"}, Values: []string{}, Units: 1_000_000_000},
	})

	file, err := cfg.File()
	if err != nil {
		t.Fatal(err)
	}

	c := budgetCluster{rendered: file}
	s := budgets.Settings{
		Gateway: "default", Policies: []budgets.PolicyRef{{Namespace: "ns", Name: "people"}}, UnitsPerEuro: 100_000,
		Entries: map[string]budgets.Mapping{
			"tier": {Field: budgets.Tier, Label: "Tier"}, "user": {Field: budgets.Caller, Label: "Person"},
			"cost_center": {Field: budgets.CostCenter, Label: "Cost centre"}, "model": {Field: budgets.Model},
			"org": {Field: budgets.Organisation, Label: "Organisation"},
		},
		RateLimit: budgets.RateLimit{Namespace: "ns", Name: "budget-ratelimit-default"},
	}

	return budgets.NewUsage(s, c, c, budgetJournal{}).WithClock(func() time.Time { return testNow })
}

type budgetPage struct {
	Rows []struct {
		ID      string `json:"id"`
		Budgets []struct {
			Dimension    string  `json:"dimension"`
			Amount       string  `json:"amount"`
			Used         string  `json:"used"`
			Remaining    string  `json:"remaining"`
			Percent      int     `json:"percent"`
			BlockedSince *string `json:"blocked_since"`
		} `json:"budgets"`
	} `json:"rows"`
	Organisation []struct {
		Amount string `json:"amount"`
	} `json:"organisation"`
}

func TestUsage_budgets(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{ranking: people()}
	a := New(j, nil, []*budgets.Usage{budgetUsage(t)}, slog.New(slog.DiscardHandler))
	a.now = func() time.Time { return testNow }

	mux := http.NewServeMux()
	a.Register(mux)

	w := get(t, mux, "/api/v1/usage?by=person&from=2026-12&to=2026-12", admin)
	p := decodeAs[budgetPage](t, w)

	if len(p.Rows) == 0 || len(p.Rows[0].Budgets) != 1 || len(p.Organisation) != 1 || p.Organisation[0].Amount != "10000.00" {
		t.Fatalf("page = %s", w.Body)
	}

	checkTierBudget(t, p)

	w = get(t, mux, "/api/v1/usage?by=person&from=2026-11&to=2026-11", admin)
	if p := decodeAs[budgetPage](t, w); len(p.Rows) == 0 || len(p.Rows[0].Budgets) != 0 || len(p.Organisation) != 0 {
		t.Fatalf("a past month shows budgets: %s", w.Body)
	}
}

func checkTierBudget(t *testing.T, p budgetPage) {
	t.Helper()

	b := p.Rows[0].Budgets[0]
	if b.Dimension != "tier/user" || b.Amount != "20.00" || b.Used != "30.00" || b.Remaining != "0.00" || b.Percent != 150 || b.BlockedSince == nil {
		t.Fatalf("budget = %+v", b)
	}
}

func decodeAs[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()

	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("%d %s: %v", w.Code, w.Body, err)
	}

	return v
}
