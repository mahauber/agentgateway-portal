package budgets

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

type cluster struct {
	policies
	configMaps map[string]corev1.ConfigMap
}

func (c cluster) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	cm, ok := obj.(*corev1.ConfigMap)
	if !ok {
		return c.policies.Get(ctx, key, obj, opts...)
	}

	found, ok := c.configMaps[key.String()]
	if !ok {
		return apierrors.NewNotFound(corev1.Resource("configmaps"), key.Name)
	}

	*cm = found

	return nil
}

type fakeJournal struct {
	facts   map[string]journal.CallerFacts
	spend   map[journal.SpendFilter]journal.Spend
	filters []journal.SpendFilter
}

func (f *fakeJournal) CallerFacts(_ context.Context, gateway string, _ time.Time, callers []string) (map[string]journal.CallerFacts, error) {
	out := map[string]journal.CallerFacts{}

	for _, c := range callers {
		if gateway == "default" {
			out[c] = f.facts[c]
		}
	}

	return out, nil
}

func (f *fakeJournal) BudgetSpend(_ context.Context, _ string, _ time.Time, filters []journal.SpendFilter) ([]journal.Spend, error) {
	f.filters = append(f.filters, filters...)

	out := make([]journal.Spend, len(filters))
	for i, fl := range filters {
		out[i] = f.spend[fl]
	}

	return out, nil
}

var december = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func usageService(t *testing.T, j *fakeJournal) *Usage {
	t.Helper()

	p := policies{"ns/people": global("budgets", "ratelimit",
		descriptor("Tokens", "c", "", "tier", "user"),
		descriptor("Tokens", "c", "", "cost_center"),
		descriptor("Tokens", "c", "", "cost_center", "user"),
		descriptor("Tokens", "c", "", "model"),
		descriptor("Tokens", "c", "", "org"),
	)}
	entries := map[string]Mapping{
		"tier": {Field: Tier, Label: "Tier"}, "user": {Field: Caller, Label: "Person"},
		"cost_center": {Field: CostCenter, Label: "Cost centre"}, "model": {Field: Model, Label: "Model"},
		"org": {Field: Organisation, Label: "Organisation"},
	}
	settings := Settings{
		Gateway: "default", Policies: []PolicyRef{{"ns", "people"}}, Entries: entries, UnitsPerEuro: 100_000,
		RateLimit: RateLimit{Namespace: "ai-gateway", Name: "budget-ratelimit-default"},
	}

	d, err := Discover(t.Context(), p, settings.Policies, entries)
	if err != nil {
		t.Fatal(err)
	}

	cfg, _ := Render(d.Domain, d.Dimensions, []Amount{amount(tierUser, []string{"large"}, 2_000_000)}, []Amount{
		amount(pot, []string{"CC-1"}, 50_000_000),
		amount(perCC, nil, 0),
		amount([]string{"model"}, []string{"high"}, 100_000),
		amount([]string{"org"}, nil, 1_000_000_000),
	})

	file, err := cfg.File()
	if err != nil {
		t.Fatal(err)
	}

	c := cluster{policies: p, configMaps: map[string]corev1.ConfigMap{
		"ai-gateway/budget-ratelimit-default": {Data: map[string]string{ConfigFile: string(file)}},
	}}

	u := NewUsage(settings, c, c, j)
	u.now = func() time.Time { return december.Add(72 * time.Hour) }

	return u
}

func euro(t *testing.T, s string) money.Units {
	t.Helper()

	u, err := money.Parse(s)
	if err != nil {
		t.Fatal(err)
	}

	return u
}

func TestPersonBudgets(t *testing.T) {
	t.Parallel()

	last := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	j := &fakeJournal{
		facts: map[string]journal.CallerFacts{
			"sub-ada": {CostCenter: "CC-1", Tier: "large"},
			"sub-bob": {CostCenter: "CC-2"},
		},
		spend: map[journal.SpendFilter]journal.Spend{
			{Caller: "sub-ada"}:                     {Cost: euro(t, "21"), LastCall: last},
			{Caller: "sub-ada", CostCenter: "CC-1"}: {Cost: euro(t, "3"), LastCall: last},
		},
	}

	got, err := usageService(t, j).PersonBudgets(t.Context(), december, []string{"sub-ada", "sub-bob", "sub-none"})
	if err != nil {
		t.Fatal(err)
	}

	ada := got["sub-ada"]
	if len(ada) != 2 || len(got["sub-bob"]) != 1 || len(got["sub-none"]) != 0 {
		t.Fatalf("PersonBudgets() = %+v", got)
	}

	checkAda(t, ada, last)

	if bob := got["sub-bob"][0]; bob.Dimension != "cost_center/user" || bob.Used != 0 || !bob.BlockedSince.IsZero() {
		t.Fatalf("bob = %+v", bob)
	}
}

func checkAda(t *testing.T, ada []Budget, last time.Time) {
	t.Helper()

	tier, each := ada[0], ada[1]
	if each.Dimension != "cost_center/user" || each.Amount != 0 || each.Used != euro(t, "3") || !each.BlockedSince.Equal(last) || each.Percent() != 100 {
		t.Fatalf("cost centre per person = %+v", each)
	}

	if tier.Dimension != "tier/user" || tier.Amount != euro(t, "20") || tier.Used != euro(t, "21") || tier.Remaining() != 0 || !tier.BlockedSince.Equal(last) {
		t.Fatalf("tier = %+v", tier)
	}

	if tier.Entries[0] != (EntryValue{Name: "tier", Label: "Tier", Field: Tier, Value: "large"}) || tier.Entries[1].Value != "sub-ada" {
		t.Fatalf("tier entries = %+v", tier.Entries)
	}
}

func TestSingleBudgets(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{spend: map[journal.SpendFilter]journal.Spend{
		{CostCenter: "CC-1"}: {Cost: euro(t, "100")},
		{Model: "high"}:      {Cost: euro(t, "0.5")},
	}}
	s := usageService(t, j)
	month := december

	cc, err := s.SingleBudgets(t.Context(), month, CostCenter, []string{"CC-1", "CC-2"})
	if err != nil {
		t.Fatal(err)
	}

	if len(cc) != 1 || cc["CC-1"][0].Amount != euro(t, "500") || cc["CC-1"][0].Remaining() != euro(t, "400") || cc["CC-1"][0].Percent() != 20 {
		t.Fatalf("cost centres = %+v", cc)
	}

	models, err := s.SingleBudgets(t.Context(), month, Model, []string{"high", "low"})
	if err != nil {
		t.Fatal(err)
	}

	if len(models) != 1 || models["high"][0].Amount != euro(t, "1") || models["high"][0].Used != euro(t, "0.5") {
		t.Fatalf("models = %+v", models)
	}
}

func TestOrganisationBudget(t *testing.T) {
	t.Parallel()

	last := december.Add(time.Hour)
	j := &fakeJournal{spend: map[journal.SpendFilter]journal.Spend{{}: {Cost: euro(t, "10000"), LastCall: last}}}
	u := usageService(t, j)

	b, ok, err := u.OrganisationBudget(t.Context(), december)
	if err != nil || !ok {
		t.Fatalf("OrganisationBudget() = %v, %t", err, ok)
	}

	if b.Amount != euro(t, "10000") || b.Used != euro(t, "10000") || !b.BlockedSince.Equal(last) || b.Dimension != "org" {
		t.Fatalf("organisation = %+v", b)
	}

	if _, ok, err := u.OrganisationBudget(t.Context(), december.AddDate(0, -1, 0)); ok || err != nil {
		t.Fatalf("a past month = %t, %v; want none", ok, err)
	}
}

func TestBudgetsOfThePastMonthAreNotShown(t *testing.T) {
	t.Parallel()

	got, err := usageService(t, &fakeJournal{}).SingleBudgets(t.Context(), december.AddDate(0, -1, 0), CostCenter, []string{"CC-1"})
	if err != nil || len(got) != 0 {
		t.Fatalf("SingleBudgets(November) = %v, %v", got, err)
	}
}
