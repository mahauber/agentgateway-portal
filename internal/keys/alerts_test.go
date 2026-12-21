package keys

import (
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/mahauber/agentgateway-portal/internal/money"
)

func alertService(t *testing.T, channels ...string) *Service {
	t.Helper()

	c, ns := env.Client(t)

	s, err := New(c, c, Options{
		Namespace: ns, MaxMonthlyBudget: 500 * money.PerUnit, AlertChannels: channels, Now: func() time.Time { return testNow },
	})
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func alertsOf(obj corev1.Secret) string {
	return obj.Annotations[AnnotationAlerts]
}

func TestService_alerts(t *testing.T) {
	t.Parallel()

	s := alertService(t, "team", "billing")
	ctx := t.Context()

	in := CreateInput{Name: "team-a", Settings: validSettings()}
	in.Alerts = Alerts{Channel: "team", BudgetThresholds: []int{50, 90}}

	k, _, err := s.Create(ctx, admin1, in)
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "created", []any{k.Alerts, alertsOf(secretsOf(t, s, "team-a")[0])},
		[]any{in.Alerts, `{"channel":"team","budget_thresholds":[50,90]}`})
	expect(t, "revision", *revisionsOf(t, s, "team-a")[0].Change.After.Alerts, in.Alerts)

	defaults := Alerts{Channel: "billing", BudgetThresholds: []int{}}

	k, err = s.Edit(ctx, admin1, "team-a", k.ResourceVersion, EditInput{Alerts: &defaults, Reason: "billing watches it"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "edited", []any{k.Alerts, alertsOf(secretsOf(t, s, "team-a")[0])}, []any{Alerts{Channel: "billing"}, `{"channel":"billing"}`})

	k, _, err = s.Rotate(ctx, admin1, "team-a", RotateInput{Overlap: day, Reason: "routine"})
	if err != nil {
		t.Fatal(err)
	}

	for _, obj := range secretsOf(t, s, "team-a") {
		expect(t, "after the rotation "+obj.Name, alertsOf(obj), `{"channel":"billing"}`)
	}

	k, err = s.Edit(ctx, admin1, "team-a", k.ResourceVersion, EditInput{Alerts: &Alerts{BudgetThresholds: []int{10}}, Reason: "quiet"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "stopped", []any{k.Alerts.IsZero(), alertsOf(secretsOf(t, s, "team-a")[1])}, []any{true, ""})

	revs := revisionsOf(t, s, "team-a")
	last := revs[len(revs)-1]
	expect(t, "last revision", []any{*last.Change.Before.Alerts, last.Change.After.Alerts == nil}, []any{Alerts{Channel: "billing"}, true})
}

func TestService_alertsRefused(t *testing.T) {
	t.Parallel()

	s := alertService(t, "team")
	ctx := t.Context()

	tests := []struct {
		name   string
		alerts Alerts
		want   string
	}{
		{"not offered", Alerts{Channel: "billing"}, `alerts.channel "billing" is not offered; offered are [team]`},
		{"descending", Alerts{Channel: "team", BudgetThresholds: []int{90, 50}}, "alerts.budget_thresholds: thresholds must ascend"},
		{"too high", Alerts{Channel: "team", BudgetThresholds: []int{1001}}, "alerts.budget_thresholds: threshold 1001 must lie between 1 and 1000"},
		{"too many", Alerts{Channel: "team", BudgetThresholds: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}}, "at most 10 shares"},
	}

	for i, tt := range tests {
		in := CreateInput{Name: "refused-" + string(rune('a'+i)), Settings: validSettings()}
		in.Alerts = tt.alerts

		_, _, err := s.Create(ctx, admin1, in)
		expectInvalid(t, tt.name, err)

		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: Create() = %v, want %q", tt.name, err, tt.want)
		}
	}

	none := alertService(t)
	in := CreateInput{Name: "no-channels", Settings: validSettings()}
	in.Alerts = Alerts{Channel: "team"}

	if _, _, err := none.Create(ctx, admin1, in); err == nil || !strings.Contains(err.Error(), "no alert channels are offered") {
		t.Errorf("Create() without channels = %v", err)
	}
}

func TestService_keepsAChannelNoLongerOffered(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	ctx := t.Context()

	before, err := New(c, c, Options{Namespace: ns, AlertChannels: []string{"old"}, Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}

	in := CreateInput{Name: "team-a", Settings: validSettings()}
	in.Alerts = Alerts{Channel: "old"}

	k, _, err := before.Create(ctx, admin1, in)
	if err != nil {
		t.Fatal(err)
	}

	after, err := New(c, c, Options{Namespace: ns, AlertChannels: []string{"new"}, Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}

	purpose := "still alerting"

	k, err = after.Edit(ctx, admin1, "team-a", k.ResourceVersion, EditInput{Purpose: &purpose, Reason: "r"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "kept", k.Alerts, Alerts{Channel: "old"})

	if _, err := after.Edit(ctx, admin1, "team-a", k.ResourceVersion, EditInput{Alerts: &Alerts{Channel: "other"}, Reason: "r"}); err == nil {
		t.Error("an edit to a channel that is not offered passed")
	}
}

func TestDecodeAlerts(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		in   string
		want Alerts
	}{
		{"", Alerts{}},
		{"not json", Alerts{}},
		{`{"budget_thresholds":[50]}`, Alerts{}},
		{`{"channel":"team","budget_thresholds":[]}`, Alerts{Channel: "team"}},
		{`{"channel":"team","budget_thresholds":[50,90],"later":true}`, Alerts{Channel: "team", BudgetThresholds: []int{50, 90}}},
	} {
		expect(t, "decodeAlerts("+tt.in+")", decodeAlerts(tt.in), tt.want)
	}
}
