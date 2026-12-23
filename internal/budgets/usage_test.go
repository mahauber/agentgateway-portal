package budgets

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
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
	reads      *atomic.Int32
}

func (c cluster) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	cm, ok := obj.(*corev1.ConfigMap)
	if !ok {
		return c.policies.Get(ctx, key, obj, opts...)
	}

	if c.reads != nil {
		c.reads.Add(1)
	}

	found, ok := c.configMaps[key.String()]
	if !ok {
		return apierrors.NewNotFound(corev1.Resource("configmaps"), key.Name)
	}

	*cm = found

	return nil
}

type fakeJournal struct {
	facts       map[string]journal.CallerFacts
	costCenters []string
	models      []string
	err         error
}

func (f fakeJournal) MonthCostCenters(_ context.Context, gateway string, month time.Time) ([]string, error) {
	if gateway != "default" || !month.Equal(december) {
		return nil, nil
	}

	return f.costCenters, f.err
}

func (f fakeJournal) MonthModels(_ context.Context, gateway string, month time.Time) ([]string, error) {
	if gateway != "default" || !month.Equal(december) {
		return nil, nil
	}

	return f.models, f.err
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

const unitsPerCurrencyUnit = 100_000

func organisationDescriptor() map[string]any {
	d := descriptor("Tokens", "c", "", "org")
	d["entries"] = []any{map[string]any{"name": "org", "expression": `"all"`}}

	return d
}

func usageService(t *testing.T, service *fakeService, extra ...Amount) *Usage {
	t.Helper()

	u, _ := usageCluster(t, service, extra...)

	return u
}

func usageCluster(t *testing.T, service *fakeService, extra ...Amount) (*Usage, cluster) {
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
		Gateway: "default", Policies: []PolicyRef{{"ns", "people"}}, Entries: entries, UnitsPerCurrencyUnit: unitsPerCurrencyUnit,
		RateLimit: RateLimit{Namespace: "ai-gateway", Name: "budget-ratelimit-default"},
	}

	d, err := Discover(t.Context(), p, settings.Policies, entries, settings.PersonClaim)
	if err != nil {
		t.Fatal(err)
	}

	cfg, _ := Render(d.Domain, d.Dimensions, []Amount{amount(tierUser, []string{"large"}, 20*unitsPerCurrencyUnit)}, append([]Amount{
		amount(tierUser, []string{"small"}, 5*unitsPerCurrencyUnit),
		amount(pot, []string{"CC-1"}, 500*unitsPerCurrencyUnit),
		amount(perCC, nil, 3*unitsPerCurrencyUnit),
		amount([]string{"model"}, []string{"high"}, unitsPerCurrencyUnit),
		amount([]string{"org"}, nil, 10_000*unitsPerCurrencyUnit),
	}, extra...))

	file, err := cfg.File()
	if err != nil {
		t.Fatal(err)
	}

	service.load(t, file)

	c := cluster{policies: p, configMaps: map[string]corev1.ConfigMap{
		"ai-gateway/budget-ratelimit-default": {Data: map[string]string{ConfigFile: string(file)}},
	}, reads: &atomic.Int32{}}

	j := fakeJournal{facts: map[string]journal.CallerFacts{"sub-ada": {CostCenter: "CC-1"}, "sub-bob": {CostCenter: "CC-2"}}}

	return NewUsage(settings, c, c, j, service).WithClock(func() time.Time { return december.Add(72 * time.Hour) }), c
}

func parsed(t *testing.T, s string) money.Units {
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
		"tier=large,user=sub-ada":        21 * unitsPerCurrencyUnit,
		"cost_center=CC-1,user=sub-ada":  unitsPerCurrencyUnit,
		"cost_center=CC-2,user=sub-ada":  2 * unitsPerCurrencyUnit,
		"cost_center=CC-1,user=sub-none": unitsPerCurrencyUnit,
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

	if slices.Contains(service.asked, "cost_center=CC-1") {
		t.Fatalf("asked %v, want no pot of the cost centre for the person alone", service.asked)
	}
}

func checkAda(t *testing.T, tier, each Budget) {
	t.Helper()

	if tier.Amount != parsed(t, "20") || tier.Used != parsed(t, "20") || tier.Remaining() != 0 || !tier.UsedUp || tier.Percent() != 100 {
		t.Fatalf("tier = %+v", tier)
	}

	if tier.Entries[0] != (EntryValue{Name: "tier", Label: "Tier", Field: Tier, Value: "large"}) || tier.Entries[1].Value != "sub-ada" {
		t.Fatalf("tier entries = %+v", tier.Entries)
	}

	if each.Amount != parsed(t, "3") || each.Used != parsed(t, "1") || each.UsedUp || each.Percent() != 33 {
		t.Fatalf("cost centre per person = %+v", each)
	}
}

func TestPersonBudgetsShowEveryTierWithUse(t *testing.T) {
	t.Parallel()

	service := &fakeService{used: map[string]uint32{
		"tier=small,user=sub-ada": unitsPerCurrencyUnit,
		"tier=large,user=sub-ada": 2 * unitsPerCurrencyUnit,
	}}

	got, err := usageService(t, service).PersonBudgets(t.Context(), december, "sub-ada")
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(dimensions(got), []string{"tier/user:small", "tier/user:large", "cost_center/user:CC-1"}) {
		t.Fatalf("PersonBudgets() = %v", dimensions(got))
	}
}

type fixedCarried []Carried

func (f fixedCarried) Carried(_ context.Context, _, _ string, people []string) ([]Carried, error) {
	return slices.DeleteFunc(slices.Clone(f), func(c Carried) bool { return !slices.Contains(people, c.Person) }), nil
}

func TestPersonBudgetsShowOneAfterATierChange(t *testing.T) {
	t.Parallel()

	const unit = unitsPerCurrencyUnit

	for name, tt := range map[string]struct {
		small, large           uint32
		tier                   string
		carried                int64
		used, carry, remaining string
		percent                int
		usedUp                 bool
	}{
		"before the carry-over":        {small: 4 * unit, tier: "large", used: "0", carry: "0", remaining: "20"},
		"after it":                     {small: 4 * unit, large: 5 * unit, tier: "large", carried: 4 * unit, used: "5", carry: "4", remaining: "15", percent: 25},
		"down beyond the amount":       {large: 12 * unit, small: 13 * unit, tier: "small", carried: 12 * unit, used: "13", carry: "12", remaining: "0", percent: 260, usedUp: true},
		"credited below what came":     {large: 12 * unit, small: 2 * unit, tier: "small", carried: 12 * unit, used: "2", carry: "2", remaining: "3", percent: 40},
		"over the limit, none carried": {large: 30 * unit, tier: "large", used: "20", carry: "0", remaining: "0", percent: 100, usedUp: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			store := newCounterStore()
			store.add("small", "sub-ada", int64(tt.small))
			store.add("large", "sub-ada", int64(tt.large))

			u := usageService(t, &fakeService{used: map[string]uint32{"tier=small,user=sub-ada": tt.small, "tier=large,user=sub-ada": tt.large}}).
				WithCarryOvers(fixedCarried{{Descriptor: tierUser, Person: "sub-ada", Tier: tt.tier, Units: tt.carried}}, store)
			u.journal = fakeJournal{facts: map[string]journal.CallerFacts{"sub-ada": {Tier: tt.tier}}}

			got, err := u.PersonBudgets(t.Context(), december, "sub-ada")
			if err != nil {
				t.Fatal(err)
			}

			if !slices.Equal(dimensions(got), []string{"tier/user:" + tt.tier}) {
				t.Fatalf("PersonBudgets() = %v, want the current tier alone", dimensions(got))
			}

			b := got[0].JSON()
			if b.Used != parsed(t, tt.used) || b.Carried != parsed(t, tt.carry) || b.Remaining != parsed(t, tt.remaining) || b.Percent != tt.percent || b.UsedUp != tt.usedUp {
				t.Errorf("budget = %+v, want %+v", b, tt)
			}
		})
	}
}

func TestPersonBudgetsWithoutACounter(t *testing.T) {
	t.Parallel()

	u := usageService(t, &fakeService{})

	bob, err := u.PersonBudgets(t.Context(), december, "sub-bob")
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(dimensions(bob), []string{"cost_center/user:CC-2"}) || bob[0].Used != 0 || bob[0].Amount != parsed(t, "3") {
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
		"cost_center=CC-1": 100 * unitsPerCurrencyUnit,
		"model=high":       unitsPerCurrencyUnit / 2,
	}}
	s := usageService(t, service)

	cc, err := s.SingleBudgets(t.Context(), december, CostCenter, []string{"CC-1", "CC-2"})
	if err != nil {
		t.Fatal(err)
	}

	if len(cc) != 1 || cc["CC-1"][0].Amount != parsed(t, "500") || cc["CC-1"][0].Remaining() != parsed(t, "400") || cc["CC-1"][0].Percent() != 20 {
		t.Fatalf("cost centres = %+v", cc)
	}

	models, err := s.SingleBudgets(t.Context(), december, Model, []string{"high", "low"})
	if err != nil {
		t.Fatal(err)
	}

	if len(models) != 1 || models["high"][0].Amount != parsed(t, "1") || models["high"][0].Used != parsed(t, "0.5") {
		t.Fatalf("models = %+v", models)
	}
}

func TestOrganisationBudget(t *testing.T) {
	t.Parallel()

	u := usageService(t, &fakeService{used: map[string]uint32{"org=all": 10_000 * unitsPerCurrencyUnit}})

	b, ok, err := u.OrganisationBudget(t.Context(), december)
	if err != nil || !ok {
		t.Fatalf("OrganisationBudget() = %v, %t", err, ok)
	}

	if b.Amount != parsed(t, "10000") || b.Used != parsed(t, "10000") || !b.UsedUp || b.Dimension != "org" || b.Entries[0].Value != "all" {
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
		"tier=large,user=sub-ada": unitsPerCurrencyUnit,
		"tier=small,user=sub-bob": 2 * unitsPerCurrencyUnit,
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

func TestPersonBudgetsOfATierWithoutAmount(t *testing.T) {
	t.Parallel()

	service := &fakeService{used: map[string]uint32{"tier=small,user=sub-ada": unitsPerCurrencyUnit, "tier=blocked,user=sub-bob": 1}}
	u := usageService(t, service, amount(tierUser, []string{"blocked"}, 0))

	ada, err := u.PersonBudgets(t.Context(), december, "sub-ada")
	if err != nil || slices.Contains(dimensions(ada), "tier/user:blocked") || !slices.Contains(dimensions(ada), "tier/user:small") {
		t.Fatalf("a person without use of the tier of amount 0 = %v, %v; want only the tier used", dimensions(ada), err)
	}

	bob, err := u.PersonBudgets(t.Context(), december, "sub-bob")
	if err != nil || len(bob) == 0 || bob[0].Dimension+":"+bob[0].Entries[0].Value != "tier/user:blocked" || !bob[0].UsedUp {
		t.Fatalf("a person who called on the tier of amount 0 = %+v, %v; want it, used up", bob, err)
	}
}

func TestAskReadsTheConfigurationOnce(t *testing.T) {
	t.Parallel()

	service := &fakeService{}
	u, c := usageCluster(t, service)

	for range 3 {
		if _, err := u.Ask(t.Context(), december, Query{People: []string{"sub-ada"}, Values: map[Field][]string{CostCenter: {"CC-1"}}, Organisation: true}); err != nil {
			t.Fatal(err)
		}
	}

	if n := c.reads.Load(); n != 1 || service.batches != 3 {
		t.Fatalf("%d reads of the rendered ConfigMap and %d requests for three pages, want one read and a request a page", n, service.batches)
	}
}

func TestAskTriesTheNextAddress(t *testing.T) {
	t.Parallel()

	service := &fakeService{failing: map[string]bool{"10.0.0.1:8081": true}}

	ctx, cancel := context.WithTimeout(t.Context(), AskWithin)
	defer cancel()

	a, err := usageService(t, service).Ask(ctx, december, Query{Organisation: true})
	if err != nil || a.Organisation == nil || service.batches != 2 {
		t.Fatalf("Ask() with the first replica down = %+v, %v after %d requests", a, err, service.batches)
	}

	service.mu.Lock()
	service.failing["10.0.0.2:8081"] = true
	service.mu.Unlock()

	if _, err := usageService(t, service).Ask(ctx, december, Query{Organisation: true}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Ask() with every replica down = %v, want ErrUnavailable", err)
	}
}

type slowPolicies struct {
	policies
	release chan struct{}
}

func (s slowPolicies) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	<-s.release

	return s.policies.Get(ctx, key, obj, opts...)
}

func TestDiscoveryDoesNotHoldACallerPastItsDeadline(t *testing.T) {
	t.Parallel()

	p := slowPolicies{policies: policies{"ns/people": global("budgets", "ratelimit", descriptor("Tokens", "c", "", "cost_center"))}, release: make(chan struct{})}
	u := NewUsage(Settings{Gateway: "default", Policies: []PolicyRef{{"ns", "people"}}, Entries: map[string]Mapping{"cost_center": {Field: CostCenter}}}, p, p, fakeJournal{}, &fakeService{})

	for range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		start := time.Now()

		_, err := u.Discovery(ctx)

		cancel()

		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
			t.Fatalf("Discovery() during a slow read = %v after %s, want the caller's deadline", err, time.Since(start))
		}
	}

	close(p.release)

	if d, err := u.Discovery(t.Context()); err != nil || len(d.Dimensions) != 1 {
		t.Fatalf("Discovery() after the read = %+v, %v", d, err)
	}
}
