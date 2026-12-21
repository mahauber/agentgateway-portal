package alerts

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

var testNow = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

var testRules = Rules{BudgetThresholds: budget.Thresholds{80, 100}, ExpiryWithin: 7 * day, OverlapEndingWithin: day, RotationDue: true}

func dueKey(name string, issued time.Time) keys.Key {
	k := testKey(name)
	k.Issued, k.RotationInterval = issued, 30*day

	return k
}

func TestKeyAlerts_rotationDue(t *testing.T) {
	t.Parallel()

	due := dueKey("due", time.Date(2026, 11, 16, 9, 30, 0, 0, time.UTC))
	notYet := dueKey("not-yet", testNow.Add(-30*day+time.Second))
	expired := dueKey("expired", testNow.Add(-40*day))
	expired.Expires = testNow
	none := testKey("no-interval")
	none.Issued = testNow.Add(-400 * day)

	list := []keys.Key{due, notYet, expired, none}

	got := KeyAlerts("default", list, nil, testRules, testNow)
	expectList(t, "alerts", got, "rotation_due default/due 20261216 2026-12 team")

	if want := "The rotation of key due on gateway default is due since 16 December 2026 09:30 UTC (every 30 days). " +
		"Rotate it and hand the new value to its users; the portal does not rotate on its own."; got[0].Text() != want {
		t.Errorf("Text() = %q, want %q", got[0].Text(), want)
	}

	if got[0].Link("https://portal.example.org") != "https://portal.example.org/keys/due" {
		t.Errorf("Link() = %q", got[0].Link("https://portal.example.org"))
	}

	off := testRules
	off.RotationDue = false
	expectList(t, "alerts with the rule off", KeyAlerts("default", list, nil, off, testNow))
}

func testKey(name string) keys.Key {
	expires := testNow.Add(90 * day)

	k := keys.Key{Name: name, Managed: true, Generations: []keys.Generation{{Number: 1, Expires: expires}}}
	k.MonthlyBudget, k.Expires, k.Alerts = 100*money.PerUnit, expires, keys.Alerts{Channel: "team"}

	return k
}

func summary(list []Alert) []string {
	out := []string{}
	for _, a := range list {
		out = append(out, fmt.Sprintf("%s %s/%s %d %s %s", a.Rule, a.Gateway, a.Subject, a.Threshold, a.Month.Format("2006-01"), a.Channel))
	}

	return out
}

func expectList(t *testing.T, what string, got []Alert, want ...string) {
	t.Helper()

	if g, w := strings.Join(summary(got), "\n"), strings.Join(want, "\n"); g != w {
		t.Errorf("%s:\n%s\nwant:\n%s", what, g, w)
	}
}

func TestKeyAlerts_budget(t *testing.T) {
	t.Parallel()

	own := testKey("own")
	own.Alerts.BudgetThresholds = []int{50}

	silent := testKey("silent")
	silent.Alerts = keys.Alerts{}

	foreign := testKey("foreign")
	foreign.Managed = false

	revoked := testKey("revoked")
	revoked.Ended = keys.ActionRevoked

	list := []keys.Key{testKey("below"), testKey("eighty"), testKey("over"), own, silent, foreign, revoked}
	spend := func(whole int64) usage.Total { return usage.Total{Spend: money.Units(whole) * money.PerUnit} }
	totals := map[string]usage.Total{
		"below": {Spend: 80*money.PerUnit - 1}, "eighty": spend(80), "over": spend(130),
		"own": spend(60), "silent": spend(200), "foreign": spend(200), "revoked": spend(200),
	}

	expectList(t, "alerts", KeyAlerts("default", list, totals, testRules, testNow),
		"budget default/eighty 80 2026-12 team",
		"budget default/over 80 2026-12 team",
		"budget default/over 100 2026-12 team",
		"budget default/own 50 2026-12 team",
	)
}

func TestKeyAlerts_expiryAndOverlap(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

	soon := testKey("soon")
	soon.Expires = now.Add(3 * day)

	edge := testKey("edge")
	edge.Expires = now.Add(7 * day)

	later := testKey("later")
	later.Expires = now.Add(7*day + time.Second)

	expired := testKey("expired")
	expired.Expires = now

	rotating := testKey("rotating")
	rotating.Generations = []keys.Generation{
		{Number: 3, Expires: now},
		{Number: 4, Expires: now.Add(20 * time.Hour)},
		{Number: 5, Expires: now.Add(day + time.Hour)},
		{Number: 6, Expires: rotating.Expires},
	}

	list := []keys.Key{soon, edge, later, expired, rotating}

	expectList(t, "alerts", KeyAlerts("staging", list, nil, testRules, now),
		"expiry staging/soon 0 2026-12 team",
		"expiry staging/edge 0 2027-01 team",
		"rotation_overlap staging/rotating 4 2026-12 team",
	)

	expectList(t, "alerts with both rules off", KeyAlerts("staging", list, nil, Rules{}, now))
}

func TestPriceLossAlerts(t *testing.T) {
	t.Parallel()

	losses := []usage.PriceLoss{{
		Gateway: "default", Model: "chat", RealModel: "chat-2", LastPriced: testNow.Add(-40 * day),
		FirstUnpriced: time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC), Unpriced: 3,
	}}

	got := PriceLossAlerts(losses, "admins")
	expectList(t, "alerts", got, "price_loss default/chat 0 2026-11 admins")

	got[0].Currency = "USD"
	if want := "Model chat (served by chat-2) on gateway default has no price since 30 November 2026 23:00 UTC: 3 calls were recorded at 0 USD."; !strings.HasPrefix(got[0].Text(), want) {
		t.Errorf("text = %q, want it to start with %q", got[0].Text(), want)
	}
}

func TestAlert_TextAndLink(t *testing.T) {
	t.Parallel()

	tests := []struct {
		alert Alert
		text  string
		link  string
	}{
		{
			alert: Alert{Rule: RuleBudget, Gateway: "default", Subject: "team-a", Threshold: 80, Month: monthOf(testNow), Currency: "EUR", Spend: 8 * money.PerUnit, Budget: 10 * money.PerUnit},
			text:  "Key team-a on gateway default has used 80% of its monthly budget: 8.00 EUR of 10.00 EUR in December 2026.",
			link:  "https://portal.example.org/keys/team-a",
		},
		{
			alert: Alert{Rule: RuleExpiry, Gateway: "staging", Subject: "team-a", Expires: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)},
			text:  "Key team-a on gateway staging expires on 20 December 2026 00:00 UTC. Extend it, or replace it before then.",
			link:  "https://portal.example.org/keys/team-a?gateway=staging",
		},
		{
			alert: Alert{Rule: RuleRotationOverlap, Gateway: "default", Subject: "team-a", Threshold: 2, Expires: testNow},
			text:  "The previous value of key team-a on gateway default (generation 2) stops working on 16 December 2026 10:00 UTC. Make sure every client uses the current value.",
			link:  "https://portal.example.org/keys/team-a",
		},
		{
			alert: Alert{Rule: RulePriceLoss, Gateway: "default", Subject: "chat", RealModel: "chat", UnpricedCalls: 1, FirstUnpriced: testNow, LastPriced: testNow.Add(-time.Hour), Currency: "JPY"},
			text:  "Model chat on gateway default has no price since 16 December 2026 10:00 UTC: 1 call was recorded at 0 JPY. Its last call with a price was on 16 December 2026 09:00 UTC. Check the gateway's price catalog.",
			link:  "https://portal.example.org/costs",
		},
		{
			alert: Alert{Rule: RuleBudgetRequest, Gateway: "staging", Subject: "7", Month: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Currency: "EUR", Request: &budgets.RequestJSON{
				ID: 7, Requester: budgets.ActorJSON{Name: "Alice Example"}, Amount: 20 * money.PerUnit, Reason: "conference demo",
				Target: budgets.TargetJSON{Kind: budgets.TargetBudget, Dimension: "tier/user", Entries: []budgets.EntryValue{
					{Name: "tier", Label: "Tier", Field: budgets.Tier, Value: "large"}, {Name: "user", Label: "Person", Field: budgets.Caller, Value: "sub-alice"},
				}},
			}},
			text: `Alice Example asks for 20.00 EUR more on the budget Tier large of gateway staging in December 2026: "conference demo". Grant or decline it on the page Budgets.`,
			link: "https://portal.example.org/budgets?gateway=staging",
		},
		{
			alert: Alert{Rule: RuleBudgetRequest, Gateway: "default", Subject: "8", Month: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Currency: "USD", Request: &budgets.RequestJSON{
				ID: 8, Requester: budgets.ActorJSON{Name: "Bob"}, Amount: money.PerUnit, Reason: "release",
				Target: budgets.TargetJSON{Kind: budgets.TargetKey, Key: "ci-nightly"},
			}},
			text: `Bob asks for 1.00 USD more on key ci-nightly of gateway default in December 2026: "release". Grant or decline it on the page Budgets.`,
			link: "https://portal.example.org/budgets",
		},
		{
			alert: Alert{Rule: RuleTest, Subject: "team"},
			text:  "Test message from the Portal for agentgateway to the channel team.",
			link:  "https://portal.example.org/alerts",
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
