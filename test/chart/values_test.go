package chart

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

func TestValues_budgetAlerts(t *testing.T) {
	t.Parallel()

	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm missing: run the tests through mise, for example with `mise run test`")
	}

	base := []string{
		"template", release, chartDir, "-f", chartDir + "/ci/minimal-values.yaml",
		"--set", "budgets.enabled=true", "--set-json", `budgets.policies=[{"namespace":"a","name":"b"}]`,
		"--set-json", `networkPolicy.egress.rateLimit.to=[{"podSelector":{}}]`,
	}

	render := func(t *testing.T, alerts string) (string, error) {
		t.Helper()

		var out bytes.Buffer

		cmd := exec.CommandContext(t.Context(), helm, append(append([]string{}, base...), "--set-json", "budgets.alerts="+alerts,
			"--show-only", "templates/budgets.yaml")...)
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()

		return out.String(), err
	}

	out, err := render(t, `{"organisation":{"channel":"ops","thresholds":[50,100]},"model":{"thresholds":[]},"cost_center":{}}`)
	if err != nil {
		t.Fatalf("helm template = %v, %s", err, out)
	}

	var cm corev1.ConfigMap
	if err := yaml.Unmarshal([]byte(strings.SplitN(out, "\n---", 2)[0]), &cm); err != nil {
		t.Fatal(err)
	}

	var entries []struct {
		Alerts map[string]json.RawMessage `json:"alerts"`
	}
	if err := json.Unmarshal([]byte(cm.Data["budgets.json"]), &entries); err != nil || len(entries) != 1 {
		t.Fatalf("budgets.json = %q: %v", cm.Data["budgets.json"], err)
	}

	got, _ := json.Marshal(entries[0].Alerts)
	if want := `{"cost_center":{},"model":{"thresholds":[]},"organisation":{"channel":"ops","thresholds":[50,100]}}`; string(got) != want {
		t.Errorf("alerts = %s, want %s: a missing thresholds must stay missing and an empty list empty", got, want)
	}

	for alerts, refusal := range map[string]string{
		`{"":{}}`:                      "invalid propertyName ''",
		`{"model":{"thresholds":[0]}}`: "/budgets/alerts/model/thresholds/0",
		`{"model":{"colour":"red"}}`:   "/budgets/alerts/model",
	} {
		if out, err := render(t, alerts); err == nil || !strings.Contains(out, refusal) {
			t.Errorf("helm template with alerts %s = %v, %s; want a refusal %s", alerts, err, out, refusal)
		}
	}
}

func TestValues_budgetDefaultsInWholeUnits(t *testing.T) {
	t.Parallel()

	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm missing: run the tests through mise, for example with `mise run test`")
	}

	base := []string{
		"template", release, chartDir, "-f", chartDir + "/ci/minimal-values.yaml",
		"--set", "budgets.enabled=true", "--set-json", `budgets.policies=[{"namespace":"a","name":"b"}]`,
		"--set-json", `networkPolicy.egress.rateLimit.to=[{"podSelector":{}}]`,
	}

	for _, tt := range []struct {
		amount, perUnit, expected string
	}{
		{"0.02", "100000", "units: 2000\n"},
		{"20.5", "10000", "units: 205000\n"},
		{"0.00001", "10000", "not a whole number of budget units"},
		{"1.00015", "10000", "not a whole number of budget units"},
	} {
		t.Run(tt.amount+" at "+tt.perUnit, func(t *testing.T) {
			t.Parallel()

			args := append(append([]string{}, base...), "--set", "keys.unitsPerCurrencyUnit="+tt.perUnit,
				"--set-json", `budgets.defaults=[{"descriptor":["cost_center"],"amount":"`+tt.amount+`"}]`)

			var out bytes.Buffer

			cmd := exec.CommandContext(t.Context(), helm, args...)
			cmd.Stdout, cmd.Stderr = &out, &out
			_ = cmd.Run()

			if !strings.Contains(out.String(), tt.expected) {
				t.Errorf("helm template = %s, want %q", out.String(), tt.expected)
			}
		})
	}
}

func TestValues_budgetDefaultValues(t *testing.T) {
	t.Parallel()

	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm missing: run the tests through mise, for example with `mise run test`")
	}

	for _, tt := range []struct {
		name, value string
		refused     bool
	}{
		{"plain", "CC-1", false},
		{"umlauts and the replacement character", "Kostenstelle Süd \ufffd", false},
		{"a wildcard", "CC-*", true},
		{"a control character", "CC\u0007", true},
		{"a C1 control character", "CC\u0085", true},
		{"U+FFFE", "CC\ufffe", true},
		{"U+FDD0", "CC\ufdd0", true},
		{"U+10FFFF", "CC\U0010ffff", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			values, err := json.Marshal([]map[string]any{{"descriptor": []string{"cost_center"}, "values": []string{tt.value}, "amount": "1"}})
			if err != nil {
				t.Fatal(err)
			}

			var out bytes.Buffer

			cmd := exec.CommandContext(t.Context(), helm, "template", release, chartDir, "-f", chartDir+"/ci/minimal-values.yaml",
				"--set", "budgets.enabled=true", "--set-json", `budgets.policies=[{"namespace":"a","name":"b"}]`,
				"--set-json", `networkPolicy.egress.rateLimit.to=[{"podSelector":{}}]`, "--set-json", "budgets.defaults="+string(values))
			cmd.Stdout, cmd.Stderr = &out, &out
			err = cmd.Run()

			if refused := err != nil && strings.Contains(out.String(), "at '/budgets/defaults/0/values/0'"); refused != tt.refused {
				t.Errorf("helm template with %q: %v, %s", tt.value, err, out.String())
			}
		})
	}
}

func TestValues_textLength(t *testing.T) {
	t.Parallel()

	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm missing: run the tests through mise, for example with `mise run test`")
	}

	gateways := func(displayName string) string {
		b, err := json.Marshal([]map[string]string{{
			"name": "staging", "displayName": displayName, "keysNamespace": "staging", "gatewayNamespace": "staging", "gatewayName": "agw",
		}})
		if err != nil {
			t.Fatal(err)
		}

		return "gateways=" + string(b)
	}

	tests := []struct {
		name    string
		set     []string
		refused string
	}{
		{name: "default gateway at the limit", set: []string{"--set", "gateway.displayName=" + strings.Repeat("a", 255)}},
		{name: "default gateway beyond it", set: []string{"--set", "gateway.displayName=" + strings.Repeat("a", 256)}, refused: "at '/gateway/displayName'"},
		{name: "further gateway at the limit", set: []string{"--set-json", gateways(strings.Repeat("a", 255))}},
		{name: "further gateway beyond it", set: []string{"--set-json", gateways(strings.Repeat("a", 256))}, refused: "at '/gateways/0/displayName'"},
		{name: "billing account id at the limit", set: []string{"--set", "focus.billingAccountId=" + strings.Repeat("a", 255)}},
		{name: "billing account id beyond it", set: []string{"--set", "focus.billingAccountId=" + strings.Repeat("a", 256)}, refused: "at '/focus/billingAccountId'"},
		{name: "billing account name at the limit", set: []string{"--set", "focus.billingAccountName=" + strings.Repeat("a", 255)}},
		{name: "billing account name beyond it", set: []string{"--set", "focus.billingAccountName=" + strings.Repeat("a", 256)}, refused: "at '/focus/billingAccountName'"},
		{name: "provider name at the limit", set: []string{"--set", "focus.providerName=" + strings.Repeat("a", 255)}},
		{name: "provider name beyond it", set: []string{"--set", "focus.providerName=" + strings.Repeat("a", 256)}, refused: "at '/focus/providerName'"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			args := append([]string{"template", release, chartDir, "-f", chartDir + "/ci/minimal-values.yaml"}, tt.set...)

			var out bytes.Buffer

			cmd := exec.CommandContext(t.Context(), helm, args...)
			cmd.Stdout, cmd.Stderr = &out, &out
			err := cmd.Run()

			switch {
			case tt.refused == "" && err != nil:
				t.Errorf("helm template = %v, %s; want it rendered", err, out.String())
			case tt.refused != "" && (err == nil || !strings.Contains(out.String(), tt.refused)):
				t.Errorf("helm template = %v, %s; want a refusal %s", err, out.String(), tt.refused)
			}
		})
	}
}

func TestValues_rotationIntervalWithinLifetime(t *testing.T) {
	t.Parallel()

	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm missing: run the tests through mise, for example with `mise run test`")
	}

	tests := []struct {
		name     string
		set      []string
		expected string
	}{
		{name: "default", expected: "no KEYS_ROTATION_INTERVAL_DAYS"},
		{name: "within", set: []string{"--set", "keys.maxLifetime=2160h", "--set-json", "keys.rotationIntervalDays=[30,90]"}, expected: `KEYS_ROTATION_INTERVAL_DAYS: "30,90"`},
		{name: "beyond", set: []string{"--set", "keys.maxLifetime=2159h59m", "--set-json", "keys.rotationIntervalDays=[30,90]"}, expected: "keys.rotationIntervalDays: 90 days exceed keys.maxLifetime 2159h59m"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			args := append([]string{"template", release, chartDir, "-f", chartDir + "/ci/minimal-values.yaml"}, tt.set...)

			var out bytes.Buffer

			cmd := exec.CommandContext(t.Context(), helm, args...)
			cmd.Stdout, cmd.Stderr = &out, &out
			_ = cmd.Run()

			got := out.String()
			if tt.expected == "no KEYS_ROTATION_INTERVAL_DAYS" {
				if strings.Contains(got, "KEYS_ROTATION_INTERVAL_DAYS") || !strings.Contains(got, "KEYS_MAX_LIFETIME") {
					t.Errorf("helm template rendered the interval or failed: %s", got)
				}

				return
			}

			if !strings.Contains(got, tt.expected) {
				t.Errorf("helm template = %s, want %q", got, tt.expected)
			}
		})
	}
}

func TestValues_currency(t *testing.T) {
	t.Parallel()

	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm missing: run the tests through mise, for example with `mise run test`")
	}

	policy := []string{
		"--set", "gatewayPolicy.enabled=true", "--set", "keys.namespace=ai-gateway",
		"--set", "gatewayPolicy.rateLimit.backendRef.name=ratelimit", "--set", "gatewayPolicy.rateLimit.domain=keys",
	}

	tests := []struct {
		name     string
		set      []string
		expected []string
		refused  bool
	}{
		{
			name:     "default",
			set:      policy,
			expected: []string{`CURRENCY: "USD"`, `BUDGET_UNITS_PER_CURRENCY_UNIT: "100000"`, "int(math.round(llm.cost.total * 100000.0))"},
		},
		{
			name:     "euro at ten thousand units",
			set:      append([]string{"--set", "currency=EUR", "--set", "keys.unitsPerCurrencyUnit=10000"}, policy...),
			expected: []string{`CURRENCY: "EUR"`, `BUDGET_UNITS_PER_CURRENCY_UNIT: "10000"`, "int(math.round(llm.cost.total * 10000.0))"},
		},
		{name: "lower case", set: []string{"--set", "currency=usd"}, expected: []string{"at '/currency'"}, refused: true},
		{name: "old currency", set: []string{"--set", "focus.billingCurrency=EUR"}, expected: []string{"billingCurrency"}, refused: true},
		{name: "old units", set: []string{"--set", "keys.unitsPerEuro=100000"}, expected: []string{"unitsPerEuro"}, refused: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			args := append([]string{"template", release, chartDir, "-f", chartDir + "/ci/minimal-values.yaml"}, tt.set...)

			var out bytes.Buffer

			cmd := exec.CommandContext(t.Context(), helm, args...)
			cmd.Stdout, cmd.Stderr = &out, &out
			err := cmd.Run()

			if (err != nil) != tt.refused {
				t.Fatalf("helm template: %v, want refused %v: %s", err, tt.refused, out.String())
			}

			for _, e := range tt.expected {
				if !strings.Contains(out.String(), e) {
					t.Errorf("helm template = %s, want %q", out.String(), e)
				}
			}
		})
	}
}

func TestValues_personClaim(t *testing.T) {
	t.Parallel()

	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm missing: run the tests through mise, for example with `mise run test`")
	}

	policy := []string{
		"--set", "gatewayPolicy.enabled=true", "--set", "keys.namespace=ai-gateway",
		"--set", "gatewayPolicy.rateLimit.backendRef.name=ratelimit", "--set", "gatewayPolicy.rateLimit.domain=keys",
	}

	tests := []struct {
		name     string
		set      []string
		expected []string
		absent   []string
		refused  bool
	}{
		{name: "default", set: policy, expected: []string{`OIDC_PERSON_CLAIM: "sub"`}, absent: []string{"portal.person"}},
		{
			name:     "oid",
			set:      append([]string{"--set", "people.idClaim=oid"}, policy...),
			expected: []string{`OIDC_PERSON_CLAIM: "oid"`, "- name: portal.person\n            expression: 'jwt[\"oid\"]'"},
		},
		{
			name:     "a dotted path",
			set:      append([]string{"--set", "people.idClaim=ext.person"}, policy...),
			expected: []string{`OIDC_PERSON_CLAIM: "ext.person"`, `expression: 'jwt["ext"]["person"]'`},
		},
		{name: "without the policy", set: []string{"--set", "people.idClaim=oid"}, expected: []string{`OIDC_PERSON_CLAIM: "oid"`}, absent: []string{"portal.person"}},
		{name: "empty", set: []string{"--set", "people.idClaim="}, expected: []string{"at '/people/idClaim'"}, refused: true},
		{name: "a quote", set: []string{"--set", `people.idClaim=o"id`}, expected: []string{"at '/people/idClaim'"}, refused: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			args := append([]string{"template", release, chartDir, "-f", chartDir + "/ci/minimal-values.yaml"}, tt.set...)

			var out bytes.Buffer

			cmd := exec.CommandContext(t.Context(), helm, args...)
			cmd.Stdout, cmd.Stderr = &out, &out
			err := cmd.Run()

			if (err != nil) != tt.refused {
				t.Fatalf("helm template: %v, want refused %v: %s", err, tt.refused, out.String())
			}

			for _, e := range tt.expected {
				if !strings.Contains(out.String(), e) {
					t.Errorf("helm template = %s, want %q", out.String(), e)
				}
			}

			for _, a := range tt.absent {
				if strings.Contains(out.String(), a) {
					t.Errorf("helm template = %s, want no %q", out.String(), a)
				}
			}
		})
	}
}

func TestValues_roles(t *testing.T) {
	t.Parallel()

	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm missing: run the tests through mise, for example with `mise run test`")
	}

	tests := []struct {
		name     string
		set      []string
		expected []string
		absent   []string
		refused  bool
	}{
		{name: "default", absent: []string{"OIDC_READER_", "OIDC_COST_READER_"}},
		{name: "no roles, as with the values of 0.4.0", set: []string{"oidc.roles=null"}, absent: []string{"OIDC_READER_", "OIDC_COST_READER_"}},
		{
			name:     "a value",
			set:      []string{"oidc.roles.reader.value=portal-reader"},
			expected: []string{`OIDC_READER_VALUE: "portal-reader"`},
			absent:   []string{"OIDC_READER_CLAIM", "OIDC_COST_READER_"},
		},
		{
			name:     "a value and a claim",
			set:      []string{"oidc.roles.costReader.value=finance", "oidc.roles.costReader.claim=ext.groups"},
			expected: []string{`OIDC_COST_READER_CLAIM: "ext.groups"`, `OIDC_COST_READER_VALUE: "finance"`},
			absent:   []string{"OIDC_READER_"},
		},
		{name: "a reader's claim alone", set: []string{"oidc.roles.reader.claim=groups"}, expected: []string{"at '/oidc/roles/reader/value'"}, refused: true},
		{name: "a cost reader's claim alone", set: []string{"oidc.roles.costReader.claim=groups"}, expected: []string{"at '/oidc/roles/costReader/value'"}, refused: true},
		{
			name:     "a claim that is no dotted path",
			set:      []string{"oidc.roles.reader.claim=realm_access..roles", "oidc.roles.reader.value=x"},
			expected: []string{"at '/oidc/roles/reader/claim'"},
			refused:  true,
		},
		{name: "an unknown role", set: []string{"oidc.roles.auditor.value=x"}, expected: []string{"at '/oidc/roles'"}, refused: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			args := []string{"template", release, chartDir, "-f", chartDir + "/ci/minimal-values.yaml"}
			for _, s := range tt.set {
				args = append(args, "--set", s)
			}

			var out bytes.Buffer

			cmd := exec.CommandContext(t.Context(), helm, args...)
			cmd.Stdout, cmd.Stderr = &out, &out
			err := cmd.Run()

			if (err != nil) != tt.refused {
				t.Fatalf("helm template: %v, want refused %v: %s", err, tt.refused, out.String())
			}

			for _, e := range tt.expected {
				if !strings.Contains(out.String(), e) {
					t.Errorf("helm template = %s, want %q", out.String(), e)
				}
			}

			for _, a := range tt.absent {
				if strings.Contains(out.String(), a) {
					t.Errorf("helm template = %s, want no %q", out.String(), a)
				}
			}
		})
	}
}

func TestValues_accessLogAttributes(t *testing.T) {
	t.Parallel()

	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm missing: run the tests through mise, for example with `mise run test`")
	}

	tests := []struct {
		name      string
		set       []string
		attribute string
		setBy     string
	}{
		{name: "gateway", attribute: "portal.gateway", setBy: "the chart"},
		{name: "caller name by default", attribute: "portal.caller_name", setBy: "gatewayPolicy.accessLog.callerNameClaim"},
		{name: "caller name without the claim", set: []string{"--set", "gatewayPolicy.accessLog.callerNameClaim="}, attribute: "portal.caller_name"},
		{name: "person with another claim", set: []string{"--set", "people.idClaim=oid"}, attribute: "portal.person", setBy: "people.idClaim"},
		{name: "person with the subject", attribute: "portal.person"},
		{name: "metadata", set: []string{"--set-json", `keys.metadataNames=["environment","project"]`}, attribute: "portal.tags.project", setBy: "keys.metadataNames"},
		{name: "metadata not in the allow list", set: []string{"--set-json", `keys.metadataNames=["environment"]`}, attribute: "portal.tags.project"},
		{name: "a default of the list", attribute: "cost_center"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			args := append([]string{
				"template", release, chartDir, "-f", chartDir + "/ci/minimal-values.yaml", "--show-only", "templates/agentgatewaypolicy.yaml",
				"--set", "gatewayPolicy.enabled=true", "--set", "keys.namespace=ai-gateway",
				"--set", "gatewayPolicy.rateLimit.backendRef.name=ratelimit", "--set", "gatewayPolicy.rateLimit.domain=keys",
				"--set-json", `gatewayPolicy.accessLog.attributes=[{"name":"` + tt.attribute + `","expression":"jwt.own"}]`,
			}, tt.set...)

			var out bytes.Buffer

			cmd := exec.CommandContext(t.Context(), helm, args...)
			cmd.Stdout, cmd.Stderr = &out, &out
			err := cmd.Run()

			if tt.setBy != "" {
				want := "gatewayPolicy.accessLog.attributes: " + tt.attribute + " is already set by " + tt.setBy + "; remove it from the list"
				if err == nil || !strings.Contains(out.String(), want) {
					t.Errorf("helm template = %v, %s; want a refusal %q", err, out.String(), want)
				}

				return
			}

			if err != nil {
				t.Fatalf("helm template = %v, %s; want it rendered", err, out.String())
			}

			if want := "- name: \"" + tt.attribute + "\"\n            expression: 'jwt.own'"; !strings.Contains(out.String(), want) {
				t.Errorf("helm template = %s, want %q", out.String(), want)
			}

			if n := strings.Count(out.String(), tt.attribute); n != 1 {
				t.Errorf("helm template names %s %d times, want once: %s", tt.attribute, n, out.String())
			}
		})
	}
}
