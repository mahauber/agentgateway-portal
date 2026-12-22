package usageapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

type budgetCluster struct {
	client.Reader

	rendered []byte
	noPots   bool
}

func (c budgetCluster) Get(_ context.Context, _ client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	switch o := obj.(type) {
	case *unstructured.Unstructured:
		entries := func(expression string, names ...string) any {
			out := []any{}
			for _, n := range names {
				out = append(out, map[string]any{"name": n, "expression": expression})
			}

			return map[string]any{"entries": out, "unit": "Tokens", "cost": "c"}
		}

		descriptors := []any{entries("x", "tier", "user"), entries("x", "model"), entries(`"all"`, "org")}
		if !c.noPots {
			descriptors = append(descriptors, entries("x", "cost_center"))
		}

		o.Object = map[string]any{"spec": map[string]any{"traffic": map[string]any{"rateLimit": map[string]any{"global": map[string]any{
			"backendRef": map[string]any{"name": "ratelimit", "port": int64(8081)}, "domain": "budgets",
			"descriptors": descriptors,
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
		out[c] = journal.CallerFacts{CostCenter: "CC-1"}
	}

	out["sub-without"] = journal.CallerFacts{}

	return out, nil
}

func (budgetJournal) MonthCostCenters(context.Context, string, time.Time) ([]string, error) {
	return nil, nil
}

func (budgetJournal) MonthModels(context.Context, string, time.Time) ([]string, error) {
	return nil, nil
}

type rateLimitService struct {
	mu      sync.Mutex
	cfg     *ratelimit.Config
	used    map[string]uint32
	noPots  bool
	down    bool
	hang    bool
	asked   []string
	batches int
}

func (s *rateLimitService) Addresses(context.Context) ([]string, error) {
	return []string{"10.0.0.1:8081"}, nil
}

func (s *rateLimitService) Check(_ context.Context, _, _ string, entries []ratelimit.Entry) (ratelimit.Answer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.down {
		return ratelimit.Answer{}, errors.New("connection refused")
	}

	parts := make([]string, 0, len(entries))
	for _, e := range entries {
		parts = append(parts, e.Key+"="+e.Value)
	}

	key := strings.Join(parts, ",")
	s.asked = append(s.asked, key)

	limit, ok := s.cfg.Lookup(entries)
	if !ok {
		return ratelimit.Answer{}, nil
	}

	used := s.used[key]

	return ratelimit.Answer{Limit: &limit, Monthly: true, Remaining: limit - min(used, limit), OverLimit: used > limit}, nil
}

func (s *rateLimitService) CheckMany(ctx context.Context, addr, domain string, descriptors [][]ratelimit.Entry) ([]ratelimit.Answer, error) {
	s.mu.Lock()
	s.batches++
	hang := s.hang
	s.mu.Unlock()

	if hang {
		<-ctx.Done()

		return nil, ctx.Err()
	}

	out := make([]ratelimit.Answer, 0, len(descriptors))

	for _, d := range descriptors {
		a, err := s.Check(ctx, addr, domain, d)
		if err != nil {
			return nil, err
		}

		out = append(out, a)
	}

	return out, nil
}

func budgetUsage(t *testing.T, service *rateLimitService) *budgets.Usage {
	t.Helper()

	dims := []budgets.Dimension{
		{Entries: []budgets.Entry{{Name: "tier", Field: budgets.Tier}, {Name: "user", Field: budgets.Caller}}},
		{Entries: []budgets.Entry{{Name: "cost_center", Field: budgets.CostCenter}}},
		{Entries: []budgets.Entry{{Name: "model", Field: budgets.Model}}},
		{Entries: []budgets.Entry{{Name: "org", Field: budgets.Organisation}}},
	}
	cfg, _ := budgets.Render("budgets", dims, nil, []budgets.Amount{
		{Descriptor: []string{"tier", "user"}, Values: []string{"large"}, Units: 2_000_000},
		{Descriptor: []string{"cost_center"}, Values: []string{"CC-1"}, Units: 50_000_000},
		{Descriptor: []string{"model"}, Values: []string{"high"}, Units: 100_000},
		{Descriptor: []string{"org"}, Values: []string{}, Units: 1_000_000_000},
	})

	file, err := cfg.File()
	if err != nil {
		t.Fatal(err)
	}

	if service.cfg, err = ratelimit.Parse(file); err != nil {
		t.Fatal(err)
	}

	c := budgetCluster{rendered: file, noPots: service.noPots}
	s := budgets.Settings{
		Gateway: "default", Policies: []budgets.PolicyRef{{Namespace: "ns", Name: "people"}}, UnitsPerCurrencyUnit: 100_000,
		Entries: map[string]budgets.Mapping{
			"tier": {Field: budgets.Tier, Label: "Tier"}, "user": {Field: budgets.Caller, Label: "Person"},
			"cost_center": {Field: budgets.CostCenter, Label: "Cost centre"}, "model": {Field: budgets.Model},
			"org": {Field: budgets.Organisation, Label: "Organisation"},
		},
		RateLimit: budgets.RateLimit{Namespace: "ns", Name: "budget-ratelimit-default"},
	}

	return budgets.NewUsage(s, c, c, budgetJournal{}, service).WithClock(func() time.Time { return testNow })
}

type budgetOf struct {
	Dimension string `json:"dimension"`
	Amount    string `json:"amount"`
	Used      string `json:"used"`
	Remaining string `json:"remaining"`
	Percent   int    `json:"percent"`
	UsedUp    bool   `json:"used_up"`
}

type budgetPage struct {
	Rows []struct {
		ID      string     `json:"id"`
		Budgets []budgetOf `json:"budgets"`
	} `json:"rows"`
	Budgets            []budgetOf `json:"budgets"`
	SharedBudgets      []budgetOf `json:"shared_budgets"`
	BudgetsUnavailable bool       `json:"budgets_unavailable"`
	Organisation       []budgetOf `json:"organisation"`
}

func budgetMux(t *testing.T, service *rateLimitService, ranking journal.Ranking) *http.ServeMux {
	t.Helper()

	a := New(&fakeJournal{ranking: ranking}, nil, []*budgets.Usage{budgetUsage(t, service)}, slog.New(slog.DiscardHandler))
	a.now = func() time.Time { return testNow }

	mux := http.NewServeMux()
	a.Register(mux)

	return mux
}

func TestUsage_budgetsOfAPageInOneRequest(t *testing.T) {
	t.Parallel()

	service := &rateLimitService{used: map[string]uint32{"tier=large,user=sub-ada": 500_000, "tier=large,user=sub-bob": 2_500_000}}
	w := get(t, budgetMux(t, service, people()), "/api/v1/usage?by=person&from=2026-12&to=2026-12", admin)
	p := decodeAs[budgetPage](t, w)

	if len(p.Rows) != 3 || len(p.Budgets) != 0 || p.BudgetsUnavailable {
		t.Fatalf("page = %s", w.Body)
	}

	checkPageBudgets(t, p)

	if service.batches != 1 || !slices.Contains(service.asked, "tier=large,user==sub-cy") || !slices.Contains(service.asked, "org=all") {
		t.Fatalf("%d requests with %v, want one for the page and the organisation", service.batches, service.asked)
	}

	service.mu.Lock()
	service.batches = 0
	service.mu.Unlock()

	w = get(t, budgetMux(t, service, people()), "/api/v1/usage?by=person&from=2026-12&to=2026-12&caller_kind=person&caller=sub-ada", admin)
	if p := decodeAs[budgetPage](t, w); len(p.Budgets) != 1 || service.batches != 1 {
		t.Fatalf("a page with an opened person: %d requests, %s", service.batches, w.Body)
	}
}

func checkPageBudgets(t *testing.T, p budgetPage) {
	t.Helper()

	if len(p.Rows[0].Budgets) != 1 || p.Rows[0].Budgets[0].Used != "5.00" || len(p.Rows[1].Budgets) != 1 || !p.Rows[1].Budgets[0].UsedUp || len(p.Rows[2].Budgets) != 0 {
		t.Fatalf("rows = %+v", p.Rows)
	}

	if len(p.Organisation) != 1 || p.Organisation[0].Amount != "10000.00" {
		t.Fatalf("organisation = %+v", p.Organisation)
	}
}

func TestUsage_budgetsOfCostCentres(t *testing.T) {
	t.Parallel()

	ranking := journal.Ranking{Count: 2, Rows: []journal.RankRow{{ID: "CC-1", Cost: "1", PreviousCost: "0"}, {ID: "", Cost: "1", PreviousCost: "0"}}}
	service := &rateLimitService{used: map[string]uint32{"cost_center=CC-1": 10_000_000}}
	w := get(t, budgetMux(t, service, ranking), "/api/v1/usage?by=cost_center&from=2026-12&to=2026-12", admin)
	p := decodeAs[budgetPage](t, w)

	if len(p.Rows) != 2 || len(p.Rows[0].Budgets) != 1 || p.Rows[0].Budgets[0].Percent != 20 || len(p.Rows[1].Budgets) != 0 {
		t.Fatalf("page = %s", w.Body)
	}
}

func TestUsage_budgetsOfAnOpenedPerson(t *testing.T) {
	t.Parallel()

	service := &rateLimitService{used: map[string]uint32{"tier=large,user=sub-ada": 3_000_000}}
	w := get(t, budgetMux(t, service, people()), "/api/v1/usage?by=model&from=2026-12&to=2026-12&caller_kind=person&caller=sub-ada", admin)
	p := decodeAs[budgetPage](t, w)

	if len(p.Budgets) != 1 {
		t.Fatalf("page = %s", w.Body)
	}

	b := p.Budgets[0]
	if b.Dimension != "tier/user" || b.Amount != "20.00" || b.Used != "20.00" || b.Remaining != "0.00" || b.Percent != 100 || !b.UsedUp {
		t.Fatalf("budget = %+v", b)
	}
}

func TestUsage_sharedBudgetsOfAnOpenedPerson(t *testing.T) {
	t.Parallel()

	service := &rateLimitService{used: map[string]uint32{"tier=large,user=sub-ada": 500_000, "cost_center=CC-1": 60_000_000}}
	w := get(t, budgetMux(t, service, people()), "/api/v1/usage?by=person&from=2026-12&to=2026-12&caller_kind=person&caller=sub-ada", admin)
	p := decodeAs[budgetPage](t, w)

	if len(p.Budgets) != 1 || p.Budgets[0].Dimension != "tier/user" || p.Budgets[0].UsedUp {
		t.Fatalf("own budgets = %+v", p.Budgets)
	}

	want := budgetOf{Dimension: "cost_center", Amount: "500.00", Used: "500.00", Remaining: "0.00", Percent: 100, UsedUp: true}
	if len(p.SharedBudgets) != 1 || p.SharedBudgets[0] != want {
		t.Fatalf("shared budgets = %+v, want %+v", p.SharedBudgets, want)
	}

	if service.batches != 1 {
		t.Fatalf("%d requests with %v, want one for the page", service.batches, service.asked)
	}
}

func TestUsage_withoutSharedBudgets(t *testing.T) {
	t.Parallel()

	const opened = "/api/v1/usage?by=model&from=2026-12&to=2026-12&caller_kind=person&caller="

	pot := map[string]uint32{"cost_center=CC-1": 60_000_000}

	for name, tc := range map[string]struct {
		service     *rateLimitService
		target      string
		unavailable bool
	}{
		"a person without a cost centre":      {service: &rateLimitService{used: pot}, target: opened + "sub-without"},
		"a gateway without such a budget":     {service: &rateLimitService{used: pot, noPots: true}, target: opened + "sub-ada"},
		"a service that does not answer":      {service: &rateLimitService{down: true}, target: opened + "sub-ada", unavailable: true},
		"a list of people without one open":   {service: &rateLimitService{used: pot}, target: "/api/v1/usage?by=person&from=2026-12&to=2026-12"},
		"a cost centre, whose pot is budgets": {service: &rateLimitService{used: pot}, target: "/api/v1/usage?by=person&from=2026-12&to=2026-12&cost_center=CC-1"},
		"a past month":                        {service: &rateLimitService{used: pot}, target: strings.ReplaceAll(opened, "2026-12", "2026-11") + "sub-ada"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := get(t, budgetMux(t, tc.service, people()), tc.target, admin)
			p := decodeAs[budgetPage](t, w)

			if w.Code != http.StatusOK || p.SharedBudgets == nil || len(p.SharedBudgets) != 0 || p.BudgetsUnavailable != tc.unavailable {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		})
	}
}

func TestUsage_budgetsOfAnOpenedCostCentre(t *testing.T) {
	t.Parallel()

	service := &rateLimitService{used: map[string]uint32{"cost_center=CC-1": 10_000_000}}
	w := get(t, budgetMux(t, service, people()), "/api/v1/usage?by=person&from=2026-12&to=2026-12&cost_center=CC-1", admin)
	p := decodeAs[budgetPage](t, w)

	if len(p.Budgets) != 1 || p.Budgets[0].Dimension != "cost_center" || p.Budgets[0].Used != "100.00" || p.Budgets[0].Percent != 20 {
		t.Fatalf("page = %s", w.Body)
	}
}

func TestUsage_budgetsOfModels(t *testing.T) {
	t.Parallel()

	ranking := journal.Ranking{Count: 1, Rows: []journal.RankRow{{ID: "high", Cost: "0.5", PreviousCost: "0"}}}
	service := &rateLimitService{used: map[string]uint32{"model=high": 50_000}}
	w := get(t, budgetMux(t, service, ranking), "/api/v1/usage?by=model&from=2026-12&to=2026-12", admin)
	p := decodeAs[budgetPage](t, w)

	if len(p.Rows) != 1 || len(p.Rows[0].Budgets) != 1 || p.Rows[0].Budgets[0].Percent != 50 {
		t.Fatalf("page = %s", w.Body)
	}
}

func TestUsage_budgetsWithTheServiceDown(t *testing.T) {
	t.Parallel()

	service := &rateLimitService{down: true}
	w := get(t, budgetMux(t, service, people()), "/api/v1/usage?by=model&from=2026-12&to=2026-12&caller_kind=person&caller=sub-ada", admin)
	p := decodeAs[budgetPage](t, w)

	if w.Code != http.StatusOK || !p.BudgetsUnavailable || len(p.Budgets) != 0 || len(p.Rows) == 0 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}

	w = get(t, budgetMux(t, service, people()), "/api/v1/usage?by=person&from=2026-12&to=2026-12", admin)
	if p := decodeAs[budgetPage](t, w); w.Code != http.StatusOK || !p.BudgetsUnavailable || len(p.Rows) != 3 || len(p.Rows[0].Budgets) != 0 {
		t.Fatalf("a list with the service down: %d %s", w.Code, w.Body)
	}
}

func TestUsage_budgetsOfAServiceThatDoesNotAnswer(t *testing.T) {
	t.Parallel()

	service := &rateLimitService{hang: true}
	start := time.Now()
	w := get(t, budgetMux(t, service, people()), "/api/v1/usage?by=person&from=2026-12&to=2026-12&caller_kind=person&caller=sub-ada", admin)
	p := decodeAs[budgetPage](t, w)

	if w.Code != http.StatusOK || !p.BudgetsUnavailable || len(p.Rows) != 3 || len(p.Budgets) != 0 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}

	if took := time.Since(start); took > budgets.AskWithin+time.Second {
		t.Fatalf("the page took %s with a service that does not answer, want at most about %s", took, budgets.AskWithin)
	}
}

func TestUsage_budgetsOfAPastMonth(t *testing.T) {
	t.Parallel()

	service := &rateLimitService{}
	w := get(t, budgetMux(t, service, people()), "/api/v1/usage?by=model&from=2026-11&to=2026-11&caller_kind=person&caller=sub-ada", admin)
	p := decodeAs[budgetPage](t, w)

	if len(p.Budgets) != 0 || len(p.Organisation) != 0 || p.BudgetsUnavailable || len(service.asked) != 0 {
		t.Fatalf("a past month shows budgets: %s, asked %v", w.Body, service.asked)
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
