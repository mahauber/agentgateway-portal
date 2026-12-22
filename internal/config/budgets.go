package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"

	"github.com/mahauber/agentgateway-portal/internal/alerts"
	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/keys"
)

const budgetsFile = "BUDGETS_FILE"

type budgetEntry struct {
	Gateway       string                  `json:"gateway"`
	Namespace     string                  `json:"namespace"`
	PortalManaged *bool                   `json:"portalManaged"`
	Policies      []budgetPolicy          `json:"policies"`
	Entries       map[string]budgetFields `json:"entries"`
	RateLimit     budgetRateLimit         `json:"rateLimit"`
	Alerts        map[string]budgetAlerts `json:"alerts"`
}

type budgetAlerts struct {
	Channel    string `json:"channel"`
	Thresholds []int  `json:"thresholds"`
}

type budgetPolicy struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

type budgetFields struct {
	Journal string `json:"journal"`
	Label   string `json:"label"`
}

type budgetRateLimit struct {
	Namespace string `json:"namespace"`
	ConfigMap string `json:"configMap"`
	Address   string `json:"address"`
}

const maxLabel = 64

func (r *reader) budgets(gateways []Gateway, channels []alerts.Channel, personClaim string) []budgets.Settings {
	path := r.getenv(budgetsFile)
	if path == "" {
		return nil
	}

	b, err := r.readFile(path)
	if err != nil {
		r.fail(budgetsFile, errors.New("cannot read the file it names"))

		return nil
	}

	var entries []budgetEntry

	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&entries); err != nil || dec.More() {
		r.fail(budgetsFile, errors.New("must hold a JSON list of the budgets of gateways"))

		return nil
	}

	out := make([]budgets.Settings, 0, len(entries))
	seen := map[string]bool{}

	for i, e := range entries {
		s, problems := budgetSettings(e, gateways)
		s.PersonClaim = personClaim

		var alertProblems []string

		s.Alerts, alertProblems = budgetAlerting(e.Alerts, channels)
		problems = append(problems, alertProblems...)

		if seen[e.Gateway] {
			problems = append(problems, fmt.Sprintf("gateway %q is listed twice", e.Gateway))
		}

		seen[e.Gateway] = true

		for _, p := range problems {
			r.fail(fmt.Sprintf("%s: entry %d", budgetsFile, i+1), errors.New(p))
		}

		out = append(out, s)
	}

	return out
}

func budgetSettings(e budgetEntry, gateways []Gateway) (budgets.Settings, []string) {
	var problems []string

	s := budgets.Settings{
		Gateway: e.Gateway, Namespace: e.Namespace, PortalManaged: e.PortalManaged == nil || *e.PortalManaged,
		RateLimit: budgets.RateLimit{
			Namespace: e.RateLimit.Namespace, Name: e.RateLimit.ConfigMap, Address: e.RateLimit.Address,
		},
	}

	i := slices.IndexFunc(gateways, func(g Gateway) bool { return g.Name == e.Gateway })

	switch {
	case i < 0:
		problems = append(problems, fmt.Sprintf("gateway %q is not a gateway of the portal", e.Gateway))
	case gateways[i].Kubeconfig != "":
		problems = append(problems, fmt.Sprintf("gateway %q runs in another cluster; budgets are controlled in the portal's own cluster only", e.Gateway))
	default:
		s.UnitsPerCurrencyUnit = gateways[i].Keys.UnitsPerCurrencyUnit
		s.KeyPolicy = budgets.PolicyRef{Namespace: gateways[i].Check.PolicyNamespace, Name: gateways[i].Check.PolicyName}
	}

	for field, v := range map[string]string{"namespace": e.Namespace, "rateLimit.namespace": e.RateLimit.Namespace, "rateLimit.configMap": e.RateLimit.ConfigMap} {
		if v == "" {
			problems = append(problems, field+" must be set")
		}
	}

	if len(e.Policies) == 0 {
		problems = append(problems, "policies must name at least one AgentgatewayPolicy")
	}

	for _, p := range e.Policies {
		if p.Namespace == "" || p.Name == "" {
			problems = append(problems, "each policy needs a namespace and a name")
		}

		s.Policies = append(s.Policies, budgets.PolicyRef{Namespace: p.Namespace, Name: p.Name})
	}

	var entryProblems []string

	s.Entries, entryProblems = mappings(e.Entries)
	problems = append(problems, entryProblems...)

	if e.RateLimit.Address != "" {
		if _, port, err := net.SplitHostPort(e.RateLimit.Address); err != nil || !validPort(port) {
			problems = append(problems, "rateLimit.address must be host:port")
		}
	}

	slices.Sort(problems)

	return s, problems
}

func mappings(entries map[string]budgetFields) (map[string]budgets.Mapping, []string) {
	out := map[string]budgets.Mapping{}

	var problems []string

	for name, f := range entries {
		field := budgets.Field(f.Journal)
		if f.Journal != "" && !slices.Contains(budgets.Fields, field) {
			problems = append(problems, fmt.Sprintf("entry %q: journal must be one of caller, cost_center, model, tier, organisation", name))
		}

		if len(f.Label) > maxLabel {
			problems = append(problems, fmt.Sprintf("entry %q: label must have at most %d bytes", name, maxLabel))
		}

		out[name] = budgets.Mapping{Field: field, Label: f.Label}
	}

	return out, problems
}

func budgetAlerting(entries map[string]budgetAlerts, channels []alerts.Channel) (map[string]budgets.Alerting, []string) {
	out := make(map[string]budgets.Alerting, len(entries))

	var problems []string

	for _, dimension := range slices.Sorted(maps.Keys(entries)) {
		e := entries[dimension]

		if dimension == "" {
			problems = append(problems, "alerts: a budget needs its descriptor's entry names joined by /")
		}

		if e.Channel != "" && !slices.ContainsFunc(channels, func(c alerts.Channel) bool { return c.Name == e.Channel }) {
			problems = append(problems, fmt.Sprintf("alerts of %q: channel %q is not a channel of %s", dimension, e.Channel, alertChannelsFile))
		}

		var thresholds budget.Thresholds

		if e.Thresholds != nil {
			t, err := budget.ParseThresholds(e.Thresholds)

			switch {
			case err != nil:
				problems = append(problems, fmt.Sprintf("alerts of %q: %v", dimension, err))
			case len(t) > keys.MaxAlertThresholds:
				problems = append(problems, fmt.Sprintf("alerts of %q: at most %d thresholds", dimension, keys.MaxAlertThresholds))
			}

			thresholds = append(budget.Thresholds{}, t...)
		}

		out[dimension] = budgets.Alerting{Channel: e.Channel, Thresholds: thresholds}
	}

	return out, problems
}

func validPort(p string) bool {
	n, err := strconv.Atoi(p)

	return err == nil && n > 0 && n < 65536
}
