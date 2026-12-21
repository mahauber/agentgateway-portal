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

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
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
				"organisation_budget default/organisation=all 80 2026-12 admins",
				"cost_center_budget default/cost_center=CC-2 80 2026-12 admins",
				"cost_center_budget default/cost_center=CC-2 100 2026-12 admins",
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
				"organisation_budget default/organisation=all 80 2026-12 admins",
				"cost_center_budget default/cost_center=CC-2 80 2026-12 finops",
				"cost_center_budget default/cost_center=CC-2 100 2026-12 finops",
				"model_budget default/model=gpt-large 50 2026-12 admins",
				"model_budget default/model=gpt-large 60 2026-12 admins",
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
			want:     []string{"cost_center_budget default/cost_center=CC-2 130 2026-12 finops"},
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
		Rule: RuleCostCenterBudget, Gateway: "lab", Subject: "cost_center=CC 1=a", Threshold: 80, Month: monthOf(testNow),
		Channel: "admins", Dimension: "cost_center", Label: "Cost centre", Value: "CC 1=a",
		Amount: 100 * money.PerUnit, Used: 85 * money.PerUnit,
	}
	if got[0] != want {
		t.Errorf("alert = %+v, want %+v", got[0], want)
	}

	if d, v := SplitSharedSubject(got[0].Subject); d != "cost_center" || v != "CC 1=a" {
		t.Errorf("SplitSharedSubject() = %q, %q", d, v)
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
				Rule: RuleOrganisationBudget, Gateway: "default", Subject: "organisation=all", Threshold: 80, Month: month, Channel: "admins",
				Dimension: "organisation", Label: "Organisation", Value: "all", Currency: "USD", Amount: 10_000 * money.PerUnit, Used: 8_000 * money.PerUnit,
			},
			want: map[string]any{"budget": "organisation", "amount": "10000.00", "used": "8000.00", "currency": "USD", "url": "https://portal.example.org/budgets"},
		},
		{
			name: "cost centre",
			alert: Alert{
				Rule: RuleCostCenterBudget, Gateway: "lab", Subject: "cost_center=CC-1", Threshold: 100, Month: month, Channel: "finops",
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
	deadline bool
}

func (f *fakeShared) Shared(ctx context.Context) ([]budgets.Budget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	_, f.deadline = ctx.Deadline()

	return slices.Clone(f.list), f.err
}

func (f *fakeShared) Settings() budgets.Settings { return f.settings }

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
		"admins:organisation_budget default/organisation=all 80",
		"team:cost_center_budget default/cost_center=CC-1 80",
		"team:cost_center_budget default/cost_center=CC-1 100",
	)
	run("again")

	*f.clock = time.Date(2027, 1, 1, 0, 1, 0, 0, time.UTC)

	def.set(organisation(1_000, 0), costCenter("CC-1", 100, 0))
	run("a new month starts a new counter")
}
