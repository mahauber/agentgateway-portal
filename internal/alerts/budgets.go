package alerts

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
)

// SharedBudgets are the budgets of one gateway that many callers share, as the rate limit service
// counts them, and the budget dimensions its policies name; *budgets.Usage is one.
type SharedBudgets interface {
	Shared(ctx context.Context) ([]budgets.Budget, error)
	Settings() budgets.Settings
	Discovery(ctx context.Context) (budgets.Discovery, error)
}

var sharedRules = map[budgets.Field]Rule{
	budgets.Organisation: RuleOrganisationBudget,
	budgets.CostCenter:   RuleCostCenterBudget,
	budgets.Model:        RuleModelBudget,
}

// SharedSubject is the subject of the alert of a shared budget: the dimension and the counter's
// value as a JSON array of two strings, which holds any entry name and value apart.
func SharedSubject(dimension, value string) string {
	b, _ := json.Marshal([2]string{dimension, value})

	return string(b)
}

// SplitSharedSubject returns the dimension and the value of the subject of a shared budget's alert;
// a subject that SharedSubject did not write is the value of no dimension.
func SplitSharedSubject(subject string) (string, string) {
	var pair [2]string
	if err := json.Unmarshal([]byte(subject), &pair); err != nil {
		return "", subject
	}

	return pair[0], pair[1]
}

// SharedBudgetAlerts returns the alerts that the shared budgets of gateway call for at now: one per
// threshold that a counter's use has reached of its amount, for the month of now, to the channel
// and at the thresholds that settings.AlertingOf gives the counter's dimension with admin and
// defaults. A counter whose amount is 0 gives none.
func SharedBudgetAlerts(gateway string, list []budgets.Budget, settings budgets.Settings, admin string, defaults budget.Thresholds, now time.Time) []Alert {
	var out []Alert

	for _, b := range list {
		if len(b.Entries) != 1 || b.Amount <= 0 {
			continue
		}

		e := b.Entries[0]

		rule, ok := sharedRules[e.Field]
		if !ok {
			continue
		}

		channel, thresholds := settings.AlertingOf(b.Dimension, admin, defaults)
		if channel == "" {
			continue
		}

		for _, t := range thresholds {
			if int64(b.Used)*100 < int64(b.Amount)*int64(t) {
				continue
			}

			out = append(out, Alert{
				Rule: rule, Gateway: gateway, Subject: SharedSubject(b.Dimension, e.Value), Threshold: t,
				Month: monthOf(now), Channel: channel,
				Dimension: b.Dimension, Label: e.Label, Value: e.Value, Amount: b.Amount, Used: b.Used,
			})
		}
	}

	return out
}

func (a Alert) sharedText() string {
	used := fmt.Sprintf("%d%%: %s %s of %s %s used in %s, as the rate limit service counts it.",
		a.Threshold, a.Used, a.Currency, a.Amount, a.Currency, a.Month.Format("January 2006"))

	if a.Rule == RuleOrganisationBudget {
		return fmt.Sprintf("The organisation budget on gateway %s has reached %s "+
			"At 100%% the gateway refuses every call that counts on it.", a.Gateway, used)
	}

	return fmt.Sprintf("The budget %s %s on gateway %s has reached %s "+
		"At 100%% the gateway refuses the calls that count on it.", a.Label, a.Value, a.Gateway, used)
}
