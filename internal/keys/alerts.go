package keys

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/mahauber/agentgateway-portal/internal/budget"
)

// MaxAlertThresholds is the most budget thresholds a key or the alert rules may list.
const MaxAlertThresholds = 10

// Alerts is where the alerts of a key go: the name of one of the alert channels, and the shares of
// its monthly budget in percent, ascending, at which it alerts, nil for the rules' defaults. A key
// without a channel gets no alerts and keeps no thresholds.
type Alerts struct {
	Channel          string `json:"channel"`
	BudgetThresholds []int  `json:"budget_thresholds,omitempty"`
}

// IsZero reports whether a sends no alerts.
func (a Alerts) IsZero() bool {
	return a.Channel == ""
}

func (a Alerts) normalized() Alerts {
	if a.Channel == "" {
		return Alerts{}
	}

	if len(a.BudgetThresholds) == 0 {
		a.BudgetThresholds = nil
	}

	return a
}

func checkAlerts(a Alerts) []string {
	if a.IsZero() {
		return nil
	}

	var p []string

	if len(a.Channel) > 32 {
		p = append(p, "alerts.channel must be at most 32 characters")
	}

	if len(a.BudgetThresholds) > MaxAlertThresholds {
		p = append(p, fmt.Sprintf("alerts.budget_thresholds must list at most %d shares", MaxAlertThresholds))
	} else if _, err := budget.ParseThresholds(a.BudgetThresholds); err != nil {
		p = append(p, "alerts.budget_thresholds: "+err.Error())
	}

	return p
}

func (s *Service) checkAlertChannel(a Alerts) []string {
	if a.IsZero() || slices.Contains(s.opts.AlertChannels, a.Channel) {
		return nil
	}

	if len(s.opts.AlertChannels) == 0 {
		return []string{"alerts.channel: no alert channels are offered"}
	}

	return []string{fmt.Sprintf("alerts.channel %q is not offered; offered are %v", a.Channel, s.opts.AlertChannels)}
}

func encodeAlerts(a Alerts) string {
	if a.IsZero() {
		return ""
	}

	b, err := json.Marshal(a)
	if err != nil {
		return ""
	}

	return string(b)
}

func decodeAlerts(s string) Alerts {
	var a Alerts
	if s == "" || json.Unmarshal([]byte(s), &a) != nil {
		return Alerts{}
	}

	return a.normalized()
}
