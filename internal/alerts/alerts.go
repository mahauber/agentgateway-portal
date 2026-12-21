// Package alerts tells the owners of virtual keys, and the admins about a model that lost its
// price, a budget that many share or a request for more budget, before something breaks: a key's
// spend crossing a share of its monthly budget, a key about to expire and the end of a rotation's
// overlap go to the channel the key names, a lost price and a new request go to the admin channel,
// and the use of the organisation's, a cost centre's or a model's budget crossing a share of its
// amount goes to the channel of its budget or the admin channel. Each alert is sent at most once per
// subject, rule, threshold and month; only the leader evaluates.
package alerts

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

// Rule is what an alert is about.
type Rule string

// The rules. RuleOrganisationBudget, RuleCostCenterBudget and RuleModelBudget are the budgets
// beyond keys that many callers share. RuleTest is a test message of a channel, sent on an admin's
// request and never deduplicated.
const (
	RuleBudget             Rule = "budget"
	RuleExpiry             Rule = "expiry"
	RuleRotationOverlap    Rule = "rotation_overlap"
	RuleRotationDue        Rule = "rotation_due"
	RulePriceLoss          Rule = "price_loss"
	RuleOrganisationBudget Rule = "organisation_budget"
	RuleCostCenterBudget   Rule = "cost_center_budget"
	RuleModelBudget        Rule = "model_budget"
	RuleBudgetRequest      Rule = "budget_request"
	RuleTest               Rule = "test"
)

// Rules are the settings of the key rules. BudgetThresholds are the shares of a key's monthly
// budget in percent at which a key alerts unless it names its own; ExpiryWithin is how long before
// its expiry a key alerts; OverlapEndingWithin is how long before the previous value of a rotated
// key stops working it alerts. A duration of 0 turns its rule off. RotationDue turns on the alert
// when a key's rotation reminder falls due.
type Rules struct {
	BudgetThresholds    budget.Thresholds
	ExpiryWithin        time.Duration
	OverlapEndingWithin time.Duration
	RotationDue         bool
}

// Alert is one message. Month is the first instant in UTC of the month it counts for: the month of
// the spend for RuleBudget, of the expiry for RuleExpiry and RuleRotationOverlap, of the due date
// for RuleRotationDue, of the first call without a price for RulePriceLoss, of the counter for the
// rules of shared budgets, of the request for RuleBudgetRequest. Threshold is the share in percent
// for RuleBudget and the rules of shared budgets, the generation whose overlap ends for
// RuleRotationOverlap, the due date as the number YYYYMMDD (UTC) for RuleRotationDue and 0
// otherwise. Subject is the key's name, or for RulePriceLoss the model as callers named it, with
// RealModel the model that served it, or for a shared budget its SharedSubject; for
// RuleBudgetRequest it is the request's id, and Request the request; for RuleTest it is the
// channel's name. Currency is the ISO 4217 code of Spend, Budget, Amount, Used and the request's
// amount. Dimension, Label, Value, Amount and Used describe the counter of a shared budget.
type Alert struct {
	Rule      Rule
	Gateway   string
	Subject   string
	RealModel string
	Threshold int
	Month     time.Time
	Channel   string

	Currency      string
	Spend         money.Units
	Budget        money.Units
	Expires       time.Time
	DueAt         time.Time
	IntervalDays  int
	LastPriced    time.Time
	FirstUnpriced time.Time
	UnpricedCalls int64

	Dimension string
	Label     string
	Value     string
	Amount    money.Units
	Used      money.Units

	Request *budgets.RequestJSON
}

const day = 24 * time.Hour

func monthOf(t time.Time) time.Time {
	t = t.UTC()

	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// KeyAlerts returns the alerts that the keys of gateway call for at now: for every managed key with
// a Secret and a channel, one per budget threshold its spend of the month (totals by key name)
// reached, one when it expires within rules.ExpiryWithin, one per older generation that still
// works and stops within rules.OverlapEndingWithin, and one when its rotation is due. Whether an
// alert was sent before is not its concern.
func KeyAlerts(gateway string, list []keys.Key, totals map[string]usage.Total, rules Rules, now time.Time) []Alert {
	var out []Alert

	for _, k := range list {
		if !k.Managed || k.Ended != "" || k.Alerts.Channel == "" {
			continue
		}

		base := Alert{Gateway: gateway, Subject: k.Name, Channel: k.Alerts.Channel}
		out = append(out, budgetAlerts(base, k, totals[k.Name].Spend, rules.BudgetThresholds, now)...)
		out = append(out, lifeAlerts(base, k, rules, now)...)
	}

	return out
}

func lifeAlerts(base Alert, k keys.Key, rules Rules, now time.Time) []Alert {
	var out []Alert

	if rules.ExpiryWithin > 0 && k.Expires.After(now) && !k.Expires.After(now.Add(rules.ExpiryWithin)) {
		a := base
		a.Rule, a.Month, a.Expires = RuleExpiry, monthOf(k.Expires), k.Expires.UTC()
		out = append(out, a)
	}

	if rules.RotationDue && k.RotationDueAt(now) {
		due := k.RotationDue().UTC()
		a := base
		a.Rule, a.Month, a.DueAt, a.IntervalDays = RuleRotationDue, monthOf(due), due, int(k.RotationInterval/day)
		a.Threshold = due.Year()*10000 + int(due.Month())*100 + due.Day()
		out = append(out, a)
	}

	if rules.OverlapEndingWithin <= 0 {
		return out
	}

	newest := k.Newest().Number

	for _, g := range k.Generations {
		if g.Number == newest || !g.Expires.After(now) || g.Expires.After(now.Add(rules.OverlapEndingWithin)) {
			continue
		}

		a := base
		a.Rule, a.Threshold, a.Month, a.Expires = RuleRotationOverlap, g.Number, monthOf(g.Expires), g.Expires.UTC()
		out = append(out, a)
	}

	return out
}

func budgetAlerts(base Alert, k keys.Key, spend money.Units, defaults budget.Thresholds, now time.Time) []Alert {
	thresholds := defaults
	if k.Alerts.BudgetThresholds != nil {
		thresholds = k.Alerts.BudgetThresholds
	}

	if k.MonthlyBudget <= 0 {
		return nil
	}

	var out []Alert

	for _, t := range thresholds {
		if int64(spend)*100 < int64(k.MonthlyBudget)*int64(t) {
			continue
		}

		a := base
		a.Rule, a.Threshold, a.Month, a.Spend, a.Budget = RuleBudget, t, monthOf(now), spend, k.MonthlyBudget
		out = append(out, a)
	}

	return out
}

// PriceLossAlerts returns one alert to channel per price loss.
func PriceLossAlerts(losses []usage.PriceLoss, channel string) []Alert {
	out := make([]Alert, 0, len(losses))

	for _, l := range losses {
		out = append(out, Alert{
			Rule: RulePriceLoss, Gateway: l.Gateway, Subject: l.Model, RealModel: l.RealModel,
			Month: monthOf(l.FirstUnpriced), Channel: channel,
			LastPriced: l.LastPriced, FirstUnpriced: l.FirstUnpriced, UnpricedCalls: l.Unpriced,
		})
	}

	return out
}

// BudgetRequestAlerts returns one alert to channel per open request for more budget.
func BudgetRequestAlerts(requests []budgets.RequestJSON, channel string) []Alert {
	out := make([]Alert, 0, len(requests))

	for i := range requests {
		r := requests[i]

		month, err := time.Parse("2006-01", r.Month)
		if err != nil || r.State != budgets.RequestOpen {
			continue
		}

		out = append(out, Alert{
			Rule: RuleBudgetRequest, Gateway: r.Gateway, Subject: strconv.FormatInt(r.ID, 10), Month: month, Channel: channel,
			Request: &r,
		})
	}

	return out
}

// RequestTarget says in words what r asks more for: the key, or the budget by the labels and values
// of its entries but the person's.
func RequestTarget(r budgets.RequestJSON) string {
	if r.Target.Kind == budgets.TargetKey {
		return "key " + r.Target.Key
	}

	var parts []string

	for _, e := range r.Target.Entries {
		if e.Field != budgets.Caller {
			parts = append(parts, e.Label+" "+e.Value)
		}
	}

	if len(parts) == 0 {
		return "the budget " + r.Target.Dimension
	}

	return "the budget " + strings.Join(parts, ", ")
}

// Text is the alert as one English sentence or two.
func (a Alert) Text() string {
	switch a.Rule {
	case RuleBudget:
		return fmt.Sprintf("Key %s on gateway %s has used %d%% of its monthly budget: %s %s of %s %s in %s.",
			a.Subject, a.Gateway, a.Threshold, a.Spend, a.Currency, a.Budget, a.Currency, a.Month.Format("January 2006"))
	case RuleExpiry:
		return fmt.Sprintf("Key %s on gateway %s expires on %s. Extend it, or replace it before then.",
			a.Subject, a.Gateway, a.Expires.Format("2 January 2006 15:04 MST"))
	case RuleRotationOverlap:
		return fmt.Sprintf("The previous value of key %s on gateway %s (generation %d) stops working on %s. "+
			"Make sure every client uses the current value.", a.Subject, a.Gateway, a.Threshold, a.Expires.Format("2 January 2006 15:04 MST"))
	case RuleRotationDue:
		return fmt.Sprintf("The rotation of key %s on gateway %s is due since %s (every %d days). "+
			"Rotate it and hand the new value to its users; the portal does not rotate on its own.",
			a.Subject, a.Gateway, a.DueAt.Format("2 January 2006 15:04 MST"), a.IntervalDays)
	case RulePriceLoss:
		return fmt.Sprintf("Model %s on gateway %s has no price since %s: %d %s recorded at 0 %s. "+
			"Its last call with a price was on %s. Check the gateway's price catalog.",
			modelName(a.Subject, a.RealModel), a.Gateway, a.FirstUnpriced.UTC().Format("2 January 2006 15:04 MST"),
			a.UnpricedCalls, plural(a.UnpricedCalls, "call was", "calls were"), a.Currency, a.LastPriced.UTC().Format("2 January 2006 15:04 MST"))
	case RuleOrganisationBudget, RuleCostCenterBudget, RuleModelBudget:
		return a.sharedText()
	case RuleBudgetRequest:
		if r := a.Request; r != nil {
			return fmt.Sprintf("%s asks for %s %s more on %s of gateway %s in %s: %q. Grant or decline it on the page Budgets.",
				r.Requester.Name, r.Amount, a.Currency, RequestTarget(*r), a.Gateway, a.Month.Format("January 2006"), r.Reason)
		}
	case RuleTest:
		return fmt.Sprintf("Test message from the Portal for agentgateway to the channel %s.", a.Subject)
	}

	return string(a.Rule)
}

func modelName(model, served string) string {
	if served == "" || served == model {
		return model
	}

	return model + " (served by " + served + ")"
}

func plural(n int64, one, many string) string {
	if n == 1 {
		return one
	}

	return many
}

// Link is the page of the portal at publicURL that the alert is about: the key's page, the cost
// data page for a lost price, the page Budgets of the gateway for a shared budget or a request, and
// the alert history for a test.
func (a Alert) Link(publicURL string) string {
	base := strings.TrimSuffix(publicURL, "/")

	switch a.Rule {
	case RuleBudget, RuleExpiry, RuleRotationOverlap, RuleRotationDue:
		return withGateway(base+"/keys/"+a.Subject, a.Gateway)
	case RuleOrganisationBudget, RuleCostCenterBudget, RuleModelBudget, RuleBudgetRequest:
		return withGateway(base+"/budgets", a.Gateway)
	case RulePriceLoss:
		return base + "/costs"
	case RuleTest:
	}

	return base + "/alerts"
}

func withGateway(link, gateway string) string {
	if gateway == usage.DefaultGateway {
		return link
	}

	return link + "?gateway=" + gateway
}
