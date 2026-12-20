package budgets

import (
	"context"
	"errors"
	"slices"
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
	facts map[string]journal.CallerFacts
}

func (f fakeJournal) CallerFacts(_ context.Context, gateway string, _ time.Time, callers []string) (map[string]journal.CallerFacts, error) {
	out := map[string]journal.CallerFacts{}

	for _, c := range callers {
		if gateway == "default" {
			out[c] = f.facts[c]
		}
	}

	return out, nil
}

var december = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

const unitsPerEuro = 100_000

func organisationDescriptor() map[string]any {
	d := descriptor("Tokens", "c", "", "org")
	d["entries"] = []any{map[string]any{"name": "org", "expression": `"all"`}}

	return d
}

func usageService(t *testing.T, service *fakeService) *Usage {
	t.Helper()

	p := policies{"ns/people": global("budgets", "ratelimit",
		descriptor("Tokens", "c", "", "tier", "user"),
		descriptor("Tokens", "c", "", "cost_center"),
		descriptor("Tokens", "c", "", "cost_center", "user"),
		descriptor("Tokens", "c", "", "model"),
		organisationDescriptor(),
	)}
	entries := map[string]Mapping{
		"tier": {Field: Tier, Label: "Tier"}, "user": {Field: Caller, Label: "Person"},
		"cost_center": {Field: CostCenter, Label: "Cost centre"}, "model": {Field: Model, Label: "Model"},
		"org": {Field: Organisation, Label: "Organisation"},
	}
	settings := Settings{
		Gateway: "default", Policies: []PolicyRef{{"ns", "people"}}, Entries: entries, UnitsPerEuro: unitsPerEuro,
		RateLimit: RateLimit{Namespace: "ai-gateway", Name: "budget-ratelimit-default"},
	}

	d, err := Discover(t.Context(), p, settings.Policies, entries)
	if err != nil {
		t.Fatal(err)
	}

	cfg, _ := Render(d.Domain, d.Dimensions, []Amount{amount(tierUser, []string{"large"}, 20*unitsPerEuro)}, []Amount{
		amount(tierUser, []string{"small"}, 5*unitsPerEuro),
		amount(pot, []string{"CC-1"}, 500*unitsPerEuro),
		amount(perCC, nil, 3*unitsPerEuro),
		amount([]string{"model"}, []string{"high"}, unitsPerEuro),
		amount([]string{"org"}, nil, 10_000*unitsPerEuro),
	})

	file, err := cfg.File()
	if err != nil {
		t.Fatal(err)
	}

	service.load(t, file)

	c := cluster{policies: p, configMaps: map[string]corev1.ConfigMap{
		"ai-gateway/budget-ratelimit-default": {Data: map[string]string{ConfigFile: string(file)}},
	}}

	j := fakeJournal{facts: map[string]journal.CallerFacts{"sub-ada": {CostCenter: "CC-1"}, "sub-bob": {CostCenter: "CC-2"}}}

	return NewUsage(settings, c, c, j, service).WithClock(func() time.Time { return december.Add(72 * time.Hour) })
}

func euro(t *testing.T, s string) money.Units {
	t.Helper()

	u, err := money.Parse(s)
	if err != nil {
		t.Fatal(err)
	}

	return u
}

func dimensions(list []Budget) []string {
	out := make([]string, 0, len(list))
	for _, b := range list {
		out = append(out, b.Dimension+":"+b.Entries[0].Value)
	}

	return out
}

func TestPersonBudgets(t *testing.T) {
	t.Parallel()

	service := &fakeService{used: map[string]uint32{
		"tier=large,user=sub-ada":        21 * unitsPerEuro,
		"cost_center=CC-1,user=sub-ada":  unitsPerEuro,
		"cost_center=CC-2,user=sub-ada":  2 * unitsPerEuro,
		"cost_center=CC-1,user=sub-none": unitsPerEuro,
	}}

	got, err := usageService(t, service).PersonBudgets(t.Context(), december, "sub-ada")
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(dimensions(got), []string{"tier/user:large", "cost_center/user:CC-1"}) {
		t.Fatalf("PersonBudgets() = %v", dimensions(got))
	}

	checkAda(t, got[0], got[1])

	for _, want := range []string{"tier=large,user=sub-ada", "tier=small,user=sub-ada", "cost_center=CC-1,user=sub-ada"} {
		if !slices.Contains(service.asked, want) {
			t.Fatalf("asked %v, want %s among them", service.asked, want)
		}
	}
}

func checkAda(t *testing.T, tier, each Budget) {
	t.Helper()

	if tier.Amount != euro(t, "20") || tier.Used != euro(t, "20") || tier.Remaining() != 0 || !tier.UsedUp || tier.Percent() != 100 {
		t.Fatalf("tier = %+v", tier)
	}

	if tier.Entries[0] != (EntryValue{Name: "tier", Label: "Tier", Field: Tier, Value: "large"}) || tier.Entries[1].Value != "sub-ada" {
		t.Fatalf("tier entries = %+v", tier.Entries)
	}

	if each.Amount != euro(t, "3") || each.Used != euro(t, "1") || each.UsedUp || each.Percent() != 33 {
		t.Fatalf("cost centre per person = %+v", each)
	}
}

func TestPersonBudgetsShowEveryTierWithUse(t *testing.T) {
	t.Parallel()

	service := &fakeService{used: map[string]uint32{
		"tier=small,user=sub-ada": unitsPerEuro,
		"tier=large,user=sub-ada": 2 * unitsPerEuro,
	}}

	got, err := usageService(t, service).PersonBudgets(t.Context(), december, "sub-ada")
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(dimensions(got), []string{"tier/user:small", "tier/user:large", "cost_center/user:CC-1"}) {
		t.Fatalf("PersonBudgets() = %v", dimensions(got))
	}
}

func TestPersonBudgetsWithoutACounter(t *testing.T) {
	t.Parallel()

	u := usageService(t, &fakeService{})

	bob, err := u.PersonBudgets(t.Context(), december, "sub-bob")
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(dimensions(bob), []string{"cost_center/user:CC-2"}) || bob[0].Used != 0 || bob[0].Amount != euro(t, "3") {
		t.Fatalf("bob = %+v", bob)
	}

	none, err := u.PersonBudgets(t.Context(), december, "sub-none")
	if err != nil || len(none) != 0 {
		t.Fatalf("PersonBudgets(sub-none) = %+v, %v; want none", none, err)
	}
}

func TestPersonBudgetsWithTheServiceDown(t *testing.T) {
	t.Parallel()

	service := &fakeService{}
	u := usageService(t, service)
	service.down = true

	if _, err := u.PersonBudgets(t.Context(), december, "sub-ada"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("PersonBudgets() = %v, want ErrUnavailable", err)
	}

	if _, err := OfPerson(t.Context(), []*Usage{u}, december, "sub-ada"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("OfPerson() = %v, want ErrUnavailable", err)
	}
}

func TestSingleBudgets(t *testing.T) {
	t.Parallel()

	service := &fakeService{used: map[string]uint32{
		"cost_center=CC-1": 100 * unitsPerEuro,
		"model=high":       unitsPerEuro / 2,
	}}
	s := usageService(t, service)

	cc, err := s.SingleBudgets(t.Context(), december, CostCenter, []string{"CC-1", "CC-2"})
	if err != nil {
		t.Fatal(err)
	}

	if len(cc) != 1 || cc["CC-1"][0].Amount != euro(t, "500") || cc["CC-1"][0].Remaining() != euro(t, "400") || cc["CC-1"][0].Percent() != 20 {
		t.Fatalf("cost centres = %+v", cc)
	}

	models, err := s.SingleBudgets(t.Context(), december, Model, []string{"high", "low"})
	if err != nil {
		t.Fatal(err)
	}

	if len(models) != 1 || models["high"][0].Amount != euro(t, "1") || models["high"][0].Used != euro(t, "0.5") {
		t.Fatalf("models = %+v", models)
	}
}

func TestOrganisationBudget(t *testing.T) {
	t.Parallel()

	u := usageService(t, &fakeService{used: map[string]uint32{"org=all": 10_000 * unitsPerEuro}})

	b, ok, err := u.OrganisationBudget(t.Context(), december)
	if err != nil || !ok {
		t.Fatalf("OrganisationBudget() = %v, %t", err, ok)
	}

	if b.Amount != euro(t, "10000") || b.Used != euro(t, "10000") || !b.UsedUp || b.Dimension != "org" || b.Entries[0].Value != "all" {
		t.Fatalf("organisation = %+v", b)
	}
}

func TestBudgetsOfAPastMonthAreNotAsked(t *testing.T) {
	t.Parallel()

	service := &fakeService{}
	u := usageService(t, service)
	november := december.AddDate(0, -1, 0)

	if got, err := u.SingleBudgets(t.Context(), november, CostCenter, []string{"CC-1"}); err != nil || len(got) != 0 {
		t.Fatalf("SingleBudgets(November) = %v, %v", got, err)
	}

	if got, err := u.PersonBudgets(t.Context(), november, "sub-ada"); err != nil || len(got) != 0 {
		t.Fatalf("PersonBudgets(November) = %v, %v", got, err)
	}

	if _, ok, err := u.OrganisationBudget(t.Context(), november); ok || err != nil {
		t.Fatalf("OrganisationBudget(November) = %t, %v; want none", ok, err)
	}

	if len(service.asked) != 0 {
		t.Fatalf("asked %v for a past month", service.asked)
	}
}

func TestPeopleBudgetsAskInOneRequest(t *testing.T) {
	t.Parallel()

	service := &fakeService{used: map[string]uint32{
		"tier=large,user=sub-ada": unitsPerEuro,
		"tier=small,user=sub-bob": 2 * unitsPerEuro,
	}}

	got, err := usageService(t, service).PeopleBudgets(t.Context(), december, []string{"sub-ada", "sub-bob", "sub-none"})
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(dimensions(got["sub-ada"]), []string{"tier/user:large", "cost_center/user:CC-1"}) ||
		!slices.Equal(dimensions(got["sub-bob"]), []string{"tier/user:small", "cost_center/user:CC-2"}) || len(got["sub-none"]) != 0 {
		t.Fatalf("PeopleBudgets() = %v, %v, %v", dimensions(got["sub-ada"]), dimensions(got["sub-bob"]), got["sub-none"])
	}

	if service.batches != 1 || len(service.asked) != 8 {
		t.Fatalf("%d requests with %v, want one with every tier of the three and the cost centres of two", service.batches, service.asked)
	}
}
