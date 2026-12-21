package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func counter(dimension string, field budgets.Field, label, value string, amount, used int64) budgets.Budget {
	return budgets.Budget{
		Gateway: "default", Dimension: dimension,
		Entries: []budgets.EntryValue{{Name: dimension, Label: label, Field: field, Value: value}},
		Amount:  money.Units(amount) * money.PerUnit, Used: money.Units(used) * money.PerUnit,
	}
}

func organisation(amount, used int64) budgets.Budget {
	return counter("organisation", budgets.Organisation, "Organisation", "all", amount, used)
}

func costCenter(value string, amount, used int64) budgets.Budget {
	return counter("cost_center", budgets.CostCenter, "Cost centre", value, amount, used)
}

func TestSharedBudgetAlerts(t *testing.T) {
	t.Parallel()

	list := []budgets.Budget{
		organisation(10_000, 8_000),
		costCenter("CC-1", 100, 79),
		costCenter("CC-2", 100, 130),
		counter("model", budgets.Model, "Model", "gpt-large", 50, 30),
		costCenter("CC-zero", 0, 0),
		counter("tier/user", budgets.Tier, "Tier", "large", 10, 10),
	}

	tests := []struct {
		name     string
		settings map[string]budgets.Alerting
		admin    string
		want     []string
	}{
		{
			name:  "admin channel at the default thresholds",
			admin: "admins",
			want: []string{
				"organisation_budget default/[\"organisation\",\"all\"] 80 2026-12 admins",
				"cost_center_budget default/[\"cost_center\",\"CC-2\"] 80 2026-12 admins",
				"cost_center_budget default/[\"cost_center\",\"CC-2\"] 100 2026-12 admins",
			},
		},
		{
			name:  "a channel and thresholds per budget",
			admin: "admins",
			settings: map[string]budgets.Alerting{
				"cost_center": {Channel: "finops"},
				"model":       {Thresholds: budget.Thresholds{50, 60}},
			},
			want: []string{
				"organisation_budget default/[\"organisation\",\"all\"] 80 2026-12 admins",
				"cost_center_budget default/[\"cost_center\",\"CC-2\"] 80 2026-12 finops",
				"cost_center_budget default/[\"cost_center\",\"CC-2\"] 100 2026-12 finops",
				"model_budget default/[\"model\",\"gpt-large\"] 50 2026-12 admins",
				"model_budget default/[\"model\",\"gpt-large\"] 60 2026-12 admins",
			},
		},
		{
			name:  "empty thresholds mute a budget",
			admin: "admins",
			settings: map[string]budgets.Alerting{
				"organisation": {Thresholds: budget.Thresholds{}},
				"cost_center":  {Channel: "finops", Thresholds: budget.Thresholds{}},
			},
		},
		{
			name:     "no admin channel sends only to budgets with a channel",
			settings: map[string]budgets.Alerting{"cost_center": {Channel: "finops", Thresholds: budget.Thresholds{130}}},
			want:     []string{"cost_center_budget default/[\"cost_center\",\"CC-2\"] 130 2026-12 finops"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			settings := budgets.Settings{Alerts: tt.settings}
			expectList(t, "alerts", SharedBudgetAlerts("default", list, settings, tt.admin, testRules.BudgetThresholds, testNow), tt.want...)
		})
	}
}

func TestSharedBudgetAlerts_fields(t *testing.T) {
	t.Parallel()

	got := SharedBudgetAlerts("lab", []budgets.Budget{costCenter("CC 1=a", 100, 85)}, budgets.Settings{}, "admins", budget.Thresholds{80}, testNow)
	if len(got) != 1 {
		t.Fatalf("alerts = %+v", got)
	}

	want := Alert{
		Rule: RuleCostCenterBudget, Gateway: "lab", Subject: `["cost_center","CC 1=a"]`, Threshold: 80, Month: monthOf(testNow),
		Channel: "admins", Dimension: "cost_center", Label: "Cost centre", Value: "CC 1=a",
		Amount: 100 * money.PerUnit, Used: 85 * money.PerUnit,
	}
	if got[0] != want {
		t.Errorf("alert = %+v, want %+v", got[0], want)
	}
}

func TestSharedSubject(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, dimension, value string
	}{
		{name: "plain", dimension: "cost_center", value: "CC-1"},
		{name: "= in the entry name", dimension: "cc=x", value: "y"},
		{name: "= in the value", dimension: "cc", value: "x=y"},
		{name: "quotes, slashes and a comma", dimension: `a"/,b`, value: `"],["`},
		{name: "unicode", dimension: "Kostenstelle", value: "Süd \u00e4"},
	}

	seen := map[string]string{}

	for _, tt := range tests {
		subject := SharedSubject(tt.dimension, tt.value)
		if d, v := SplitSharedSubject(subject); d != tt.dimension || v != tt.value {
			t.Errorf("%s: SplitSharedSubject(%q) = %q, %q", tt.name, subject, d, v)
		}

		if other, ok := seen[subject]; ok {
			t.Errorf("%s and %s share the subject %q", tt.name, other, subject)
		}

		seen[subject] = tt.name
	}

	if SharedSubject("cc=x", "y") == SharedSubject("cc", "x=y") {
		t.Error("an = in the entry name and one in the value give the same subject")
	}

	if d, v := SplitSharedSubject("cost_center=CC-1"); d != "" || v != "cost_center=CC-1" {
		t.Errorf("SplitSharedSubject of a foreign subject = %q, %q", d, v)
	}
}

func TestAlert_TextAndLink_sharedBudgets(t *testing.T) {
	t.Parallel()

	month := monthOf(testNow)
	tests := []struct {
		alert Alert
		text  string
		link  string
	}{
		{
			alert: Alert{Rule: RuleOrganisationBudget, Gateway: "default", Threshold: 80, Month: month, Currency: "USD", Amount: 10_000 * money.PerUnit, Used: 8_000 * money.PerUnit},
			text:  "The organisation budget on gateway default has reached 80%: 8000.00 USD of 10000.00 USD used in December 2026, as the rate limit service counts it. At 100% the gateway refuses every call that counts on it.",
			link:  "https://portal.example.org/budgets",
		},
		{
			alert: Alert{Rule: RuleCostCenterBudget, Gateway: "lab", Threshold: 100, Month: month, Label: "Cost centre", Value: "CC-1", Currency: "EUR", Amount: 500 * money.PerUnit, Used: 512 * money.PerUnit},
			text:  "The budget Cost centre CC-1 on gateway lab has reached 100%: 512.00 EUR of 500.00 EUR used in December 2026, as the rate limit service counts it. At 100% the gateway refuses the calls that count on it.",
			link:  "https://portal.example.org/budgets?gateway=lab",
		},
		{
			alert: Alert{Rule: RuleModelBudget, Gateway: "default", Threshold: 50, Month: month, Label: "Model", Value: "gpt-large", Currency: "USD", Amount: 20 * money.PerUnit, Used: 10 * money.PerUnit},
			text:  "The budget Model gpt-large on gateway default has reached 50%: 10.00 USD of 20.00 USD used in December 2026, as the rate limit service counts it. At 100% the gateway refuses the calls that count on it.",
			link:  "https://portal.example.org/budgets",
		},
	}

	for _, tt := range tests {
		t.Run(string(tt.alert.Rule), func(t *testing.T) {
			t.Parallel()

			if got := tt.alert.Text(); got != tt.text {
				t.Errorf("Text() = %q, want %q", got, tt.text)
			}

			if got := tt.alert.Link("https://portal.example.org/"); got != tt.link {
				t.Errorf("Link() = %q, want %q", got, tt.link)
			}
		})
	}
}

func TestPayloadOf_sharedBudgets(t *testing.T) {
	t.Parallel()

	month := monthOf(testNow)
	tests := []struct {
		name  string
		alert Alert
		want  map[string]any
	}{
		{
			name: "organisation",
			alert: Alert{
				Rule: RuleOrganisationBudget, Gateway: "default", Subject: SharedSubject("organisation", "all"), Threshold: 80, Month: month, Channel: "admins",
				Dimension: "organisation", Label: "Organisation", Value: "all", Currency: "USD", Amount: 10_000 * money.PerUnit, Used: 8_000 * money.PerUnit,
			},
			want: map[string]any{"budget": "organisation", "amount": "10000.00", "used": "8000.00", "currency": "USD", "url": "https://portal.example.org/budgets"},
		},
		{
			name: "cost centre",
			alert: Alert{
				Rule: RuleCostCenterBudget, Gateway: "lab", Subject: SharedSubject("cost_center", "CC-1"), Threshold: 100, Month: month, Channel: "finops",
				Dimension: "cost_center", Label: "Cost centre", Value: "CC-1", Currency: "USD", Amount: 500 * money.PerUnit, Used: 500 * money.PerUnit,
			},
			want: map[string]any{"budget": "cost_center", "value": "CC-1", "amount": "500.00", "used": "500.00", "currency": "USD", "url": "https://portal.example.org/budgets?gateway=lab"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var p map[string]any
			if err := json.Unmarshal([]byte(toJSON(t, PayloadOf(tt.alert, "https://portal.example.org", testNow))), &p); err != nil {
				t.Fatal(err)
			}

			want := map[string]any{
				"rule": string(tt.alert.Rule), "gateway": tt.alert.Gateway, "channel": tt.alert.Channel,
				"threshold": float64(tt.alert.Threshold), "month": "2026-12", "text": tt.alert.Text(), "sent_at": "2026-12-16T10:00:00Z",
			}
			maps.Copy(want, tt.want)

			if g, w := toJSON(t, p), toJSON(t, want); g != w {
				t.Errorf("payload = %s, want %s", g, w)
			}
		})
	}
}

type fakeShared struct {
	mu       sync.Mutex
	list     []budgets.Budget
	err      error
	settings budgets.Settings
	dims     []budgets.Dimension
	deadline bool
	asked    int
}

func (f *fakeShared) Shared(ctx context.Context) ([]budgets.Budget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	_, f.deadline = ctx.Deadline()
	f.asked++

	return slices.Clone(f.list), f.err
}

func (f *fakeShared) Settings() budgets.Settings { return f.settings }

func (f *fakeShared) Discovery(context.Context) (budgets.Discovery, error) {
	return budgets.Discovery{Dimensions: f.dims}, nil
}

func (f *fakeShared) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.asked
}

func (f *fakeShared) set(list ...budgets.Budget) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.list = list
}

func TestNotifier_RunOnce_sharedBudgets(t *testing.T) {
	t.Parallel()

	def := &fakeShared{settings: budgets.Settings{Alerts: map[string]budgets.Alerting{"cost_center": {Channel: "team"}}}}
	lab := &fakeShared{err: errors.Join(budgets.ErrUnavailable, errors.New("connection refused"))}

	a := testKey("team-a")
	a.Expires = testNow.Add(day)
	a.Generations = []keys.Generation{{Number: 1, Expires: a.Expires}}

	f := newFixture([]Gateway{
		{Name: "default", Keys: keyList{}, Budgets: def},
		{Name: "lab", Keys: keyList{a}, Budgets: lab},
		{Name: "remote", Keys: keyList{}},
	}, "admins")

	run := func(what string, want ...string) {
		t.Helper()

		err := f.n.RunOnce(t.Context())
		if !errors.Is(err, budgets.ErrUnavailable) || !strings.Contains(err.Error(), "gateway lab") {
			t.Errorf("%s: RunOnce() = %v, want the lab's rate limit service's error", what, err)
		}

		if got := strings.Join(f.poster.take(), "\n"); got != strings.Join(want, "\n") {
			t.Errorf("%s: sent\n%s\nwant\n%s", what, got, strings.Join(want, "\n"))
		}
	}

	def.set(organisation(1_000, 100), costCenter("CC-1", 100, 50))
	run("below every threshold", "team:expiry lab/team-a 0")

	if !def.deadline {
		t.Error("the shared budgets were asked without a deadline")
	}

	def.set(organisation(1_000, 850), costCenter("CC-1", 100, 101))
	run("over",
		"admins:organisation_budget default/[\"organisation\",\"all\"] 80",
		"team:cost_center_budget default/[\"cost_center\",\"CC-1\"] 80",
		"team:cost_center_budget default/[\"cost_center\",\"CC-1\"] 100",
	)
	run("again")

	*f.clock = time.Date(2027, 1, 1, 0, 3, 0, 0, time.UTC)

	def.set(organisation(1_000, 0), costCenter("CC-1", 100, 0))
	run("a new month starts a new counter")
}

func TestNotifier_RunOnce_leavesTheStartOfAMonthAlone(t *testing.T) {
	t.Parallel()

	def := &fakeShared{settings: budgets.Settings{Alerts: map[string]budgets.Alerting{"cost_center": {Channel: "team"}}}}
	f := newFixture([]Gateway{{Name: "default", Keys: keyList{}, Budgets: def}}, "admins")

	def.set(costCenter("CC-1", 100, 101))

	for _, at := range []time.Time{
		time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2027, 1, 1, 0, 0, 5, 0, time.UTC),
		time.Date(2027, 1, 1, 0, 1, 59, 0, time.UTC),
	} {
		*f.clock = at

		if err := f.n.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	if got := f.poster.take(); len(got) != 0 || def.calls() != 0 {
		t.Fatalf("a December counter read in the first two minutes of January: asked %d times, sent %q", def.calls(), got)
	}

	*f.clock = time.Date(2027, 1, 1, 0, 2, 0, 0, time.UTC)

	def.set(costCenter("CC-1", 100, 3))

	if err := f.n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	*f.clock = time.Date(2027, 1, 20, 0, 0, 0, 0, time.UTC)

	def.set(costCenter("CC-1", 100, 85))

	if err := f.n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	want := []string{`team:cost_center_budget default/["cost_center","CC-1"] 80`}
	if got := f.poster.take(); !slices.Equal(got, want) || def.calls() != 2 {
		t.Errorf("January's own crossing: asked %d times, sent %q, want %q", def.calls(), got, want)
	}

	if got := f.ledger.summary(); len(got) != 1 || !strings.Contains(got[0], "80 team sent") {
		t.Errorf("ledger = %q, want January's 80 only", got)
	}
}

func deferredOf(t *testing.T, n *Notifier) float64 {
	t.Helper()

	var m dto.Metric
	if err := n.deferred.Write(&m); err != nil {
		t.Fatal(err)
	}

	return m.GetCounter().GetValue()
}

func TestNotifier_RunOnce_capsSendsAndSendsKeysAndPricesFirst(t *testing.T) {
	t.Parallel()

	a := testKey("team-a")
	a.Expires = testNow.Add(day)
	a.Generations = []keys.Generation{{Number: 1, Expires: a.Expires}}

	def := &fakeShared{}
	def.set(costCenter("CC-1", 100, 200), costCenter("CC-2", 100, 200), costCenter("CC-3", 100, 200))

	f := newFixture([]Gateway{{Name: "default", Keys: keyList{a}, Budgets: def}}, "admins", func(o *Options) {
		o.MaxSendsPerRun = 3
	})
	f.usage.losses = []usage.PriceLoss{{Gateway: "default", Model: "chat", RealModel: "chat", LastPriced: testNow.Add(-day), FirstUnpriced: testNow.Add(-time.Hour), Unpriced: 2}}

	if err := f.n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"team:expiry default/team-a 0",
		"admins:price_loss default/chat 0",
		`admins:cost_center_budget default/["cost_center","CC-1"] 80`,
	}
	if got := f.poster.take(); !slices.Equal(got, want) {
		t.Errorf("first run sent %q, want %q", got, want)
	}

	if got := deferredOf(t, f.n); got != 5 {
		t.Errorf("alerts_deferred_total = %v, want 5", got)
	}

	for range 2 {
		if err := f.n.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	if got := f.poster.take(); len(got) != 5 {
		t.Errorf("the next runs sent %q, want the 5 deferred alerts", got)
	}

	if got := deferredOf(t, f.n); got != 7 {
		t.Errorf("alerts_deferred_total = %v, want 7: 5, then 2, then none", got)
	}
}

func TestNotifier_RunOnce_startsNoSendWithoutTimeForIt(t *testing.T) {
	t.Parallel()

	def := &fakeShared{}
	def.set(costCenter("CC-1", 100, 200))

	f := newFixture([]Gateway{{Name: "default", Keys: keyList{}, Budgets: def}}, "admins", func(o *Options) {
		o.RunTimeout = SendReserve - time.Second
	})

	if err := f.n.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	if got := f.poster.take(); len(got) != 0 {
		t.Errorf("sent %q with less than SendReserve left", got)
	}

	if got := deferredOf(t, f.n); got != 2 {
		t.Errorf("alerts_deferred_total = %v, want 2", got)
	}

	if got := f.ledger.summary(); len(got) != 0 {
		t.Errorf("ledger = %q: a deferred alert is no failed one", got)
	}
}

func TestNotifier_RunOnce_warnsOnceAboutAlertSettings(t *testing.T) {
	t.Parallel()

	def := &fakeShared{
		settings: budgets.Settings{Alerts: map[string]budgets.Alerting{
			"project":     {Channel: "team"},
			"cost_center": {Channel: "team"},
		}},
		dims: []budgets.Dimension{{Entries: []budgets.Entry{{Name: "cost_center", Field: budgets.CostCenter}}}},
	}
	f := newFixture([]Gateway{{Name: "default", Keys: keyList{}, Budgets: def}}, "admins")

	for range 3 {
		if err := f.n.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	logs := f.logs.String()
	if got := strings.Count(logs, "budget alert settings"); got != 1 || !strings.Contains(logs, "budget project, which the budget policies do not have") {
		t.Errorf("warned %d times, want once about project:\n%s", got, logs)
	}
}
