package config

import (
	"errors"
	"io/fs"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/auth"
	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/intake"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

func minimal() map[string]string {
	return map[string]string{
		"DATABASE_URL_FILE":       "/run/db/url",
		"PORTAL_URL":              "https://portal.example.org",
		"OIDC_ISSUER":             "https://id.example.org/realms/a",
		"OIDC_CLIENT_ID":          "portal",
		"OIDC_CLIENT_SECRET_FILE": "/run/oidc/secret",
		"OIDC_ADMIN_CLAIM":        "realm_access.roles",
		"OIDC_ADMIN_VALUE":        "platform-admin",
		"KEYS_NAMESPACE":          "ai-keys",
		"GATEWAY_POLICY_NAME":     "virtual-keys",
		"GATEWAY_NAMESPACE":       "ai-gateway",
		"GATEWAY_NAME":            "agentgateway",
	}
}

var files = map[string]string{
	"/run/db/url":      "postgres://portal@db/portal\n",
	"/run/oidc/secret": "s3cr3t-value\n",
	"/run/empty":       "\n",
	"/run/gateways.json": `[
		{"name": "staging", "displayName": "Staging", "kubeconfig": "/run/gateways/staging/kubeconfig",
		 "keysNamespace": "keys-staging", "gatewayNamespace": "gw", "gatewayName": "agw", "listener": "keys",
		 "modelNamespace": "models", "baseURL": "https://staging.example.org/v1"},
		{"name": "lab", "keysNamespace": "lab", "policyName": "lab-keys", "gatewayNamespace": "lab", "gatewayName": "agw"}
	]`,
	"/run/gateways-bad.json": `[
		{"name": "default", "keysNamespace": "a", "gatewayNamespace": "a", "gatewayName": "a"},
		{"name": "Bad_Name", "kubeconfig": "relative/kubeconfig", "baseURL": "/v1"},
		{"name": "twice", "keysNamespace": "a", "gatewayNamespace": "a", "gatewayName": "a"},
		{"name": "twice", "keysNamespace": "b", "gatewayNamespace": "b", "gatewayName": "b"}
	]`,
	"/run/gateways-unknown.json": `[{"name": "x", "cluster": "elsewhere"}]`,
	"/run/collectors.json": `[
		{"name": "local", "namespace": "otel", "serviceAccount": "collector", "gateways": ["default", "lab"]},
		{"name": "relay", "cluster": "staging", "namespace": "otel", "serviceAccount": "relay", "gateways": ["staging"]}
	]`,
	"/run/collectors-bad.json": `[
		{"name": "Local", "cluster": "lab", "namespace": "Otel", "serviceAccount": "", "gateways": []},
		{"name": "relay", "cluster": "elsewhere", "namespace": "otel", "serviceAccount": "relay", "gateways": ["prod"]},
		{"name": "relay", "namespace": "otel", "serviceAccount": "relay", "gateways": ["default"]}
	]`,
	"/run/collectors-unknown.json": `[{"name": "x", "audience": "a"}]`,
	"/run/gateways-display.json": `[
		{"name": "long", "displayName": "` + strings.Repeat("ä", 128) + `", "keysNamespace": "a", "gatewayNamespace": "a", "gatewayName": "a"},
		{"name": "nul", "displayName": "Prod\u0000", "keysNamespace": "b", "gatewayNamespace": "b", "gatewayName": "b"},
		{"name": "longest", "displayName": "` + strings.Repeat("ä", 127) + `a", "keysNamespace": "c", "gatewayNamespace": "c", "gatewayName": "c"}
	]`,
	"/run/budgets.json": `[
		{"gateway": "default", "namespace": "ai-keys", "policies": [{"namespace": "ai-gateway", "name": "people"}],
		 "entries": {"tier": {"journal": "tier", "label": "Tier"}, "user": {"journal": "caller"}, "project": {}},
		 "rateLimit": {"namespace": "ai-gateway", "configMap": "budget-ratelimit-default"},
		 "alerts": {"organisation": {"channel": "ops"}, "cost_center": {"channel": "team", "thresholds": [50, 90]}, "model": {"thresholds": []}}},
		{"gateway": "lab", "namespace": "lab", "portalManaged": false, "policies": [{"namespace": "lab", "name": "budgets"}],
		 "rateLimit": {"namespace": "lab", "configMap": "rl", "address": "ratelimit.lab.svc:8081"}}
	]`,
	"/run/budgets-bad-alerts.json": `[
		{"gateway": "default", "namespace": "a", "policies": [{"namespace": "a", "name": "b"}], "rateLimit": {"namespace": "a", "configMap": "b"},
		 "alerts": {"": {}, "organisation": {"channel": "nope"}, "cost_center": {"thresholds": [90, 50]}, "model": {"thresholds": [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11]}}}
	]`,
	"/run/budgets-bad.json": `[
		{"gateway": "staging", "namespace": "a", "policies": [{"namespace": "a", "name": "b"}], "rateLimit": {"namespace": "a", "configMap": "b"}},
		{"gateway": "nowhere", "policies": [{"name": "b"}], "entries": {"x": {"journal": "salary", "label": "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"}}, "rateLimit": {"address": "no-port"}},
		{"gateway": "lab", "namespace": "a", "rateLimit": {"namespace": "a", "configMap": "b"}},
		{"gateway": "lab", "namespace": "a", "policies": [{"namespace": "a", "name": "b"}], "rateLimit": {"namespace": "a", "configMap": "b"}}
	]`,
	"/run/alerts/team/url":  "https://hooks.example.org/services/team\n",
	"/run/alerts/hook/url":  "http://receiver.example.svc:8080/alerts",
	"/run/alerts/hook/key":  "signing-key",
	"/run/alerts/bad/url":   "not a url",
	"/run/alerts/mail/user": "mailer\n",
	"/run/alerts/mail/code": "mail" + "-value\n",
	"/run/channels.json": `[
		{"name": "team", "type": "slack", "urlFile": "/run/alerts/team/url"},
		{"name": "ops", "type": "teams", "urlFile": "/run/alerts/team/url"},
		{"name": "hook", "type": "webhook", "urlFile": "/run/alerts/hook/url", "signingKeyFile": "/run/alerts/hook/key"},
		{"name": "mail", "type": "email", "host": "smtp.example.org", "port": 587, "from": "portal@example.org",
		 "to": ["team@example.org", "oncall@example.org"], "tls": "starttls",
		 "usernameFile": "/run/alerts/mail/user", "passwordFile": "/run/alerts/mail/code"}
	]`,
	"/run/channels-bad.json": `[
		{"name": "Team", "type": "email", "urlFile": "relative/url"},
		{"name": "hook", "type": "webhook", "urlFile": "/run/alerts/bad/url"},
		{"name": "slack", "type": "slack", "urlFile": "/run/nope", "signingKeyFile": "/run/alerts/hook/key"},
		{"name": "slack", "type": "teams", "urlFile": "/run/empty"},
		{"name": "carrier", "type": "pigeon", "urlFile": "/run/alerts/hook/url"},
		{"name": "mail-fields", "type": "email", "host": "smtp.example.org", "port": 0, "from": "nope", "to": [], "tls": "plain", "usernameFile": "/run/alerts/mail/user"},
		{"name": "mail-missing", "type": "email", "host": "smtp.example.org", "port": 70000, "from": "portal@example.org", "to": ["nope"], "tls": "starttls", "usernameFile": "/run/alerts/mail/user", "passwordFile": "/run/alerts/mail/missing"},
		{"name": "mail-empty", "type": "email", "host": "smtp.example.org", "port": 587, "from": "portal@example.org", "to": ["team@example.org"], "usernameFile": "/run/empty", "passwordFile": "/run/alerts/mail/code"}
	]`,
}

func load(t *testing.T, values map[string]string) (Config, error) {
	t.Helper()

	return Load(func(k string) string { return values[k] }, func(p string) ([]byte, error) {
		v, ok := files[p]
		if !ok {
			return nil, fs.ErrNotExist
		}

		return []byte(v), nil
	})
}

func with(changes map[string]string) map[string]string {
	v := minimal()
	maps.Copy(v, changes)

	for k, val := range changes {
		if val == "" {
			delete(v, k)
		}
	}

	return v
}

func TestLoad_defaults(t *testing.T) {
	t.Parallel()

	cfg, err := load(t, minimal())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	checks := []struct {
		name          string
		got, expected any
	}{
		{"listen", []string{cfg.HTTPAddr, cfg.OTLPAddr, cfg.MetricsAddr}, []string{":8080", ":4318", ":9090"}},
		{"log format", cfg.LogFormat, "json"},
		{"database url", cfg.DatabaseURL, "postgres://portal@db/portal"},
		{"migration timeout", cfg.MigrationTimeout, time.Hour},
		{"public url", cfg.PublicURL.String(), "https://portal.example.org"},
		{"secure cookie", cfg.CookieSecure, true},
		{"hsts", cfg.HSTSMaxAge, 8760 * time.Hour},
		{"client secret", cfg.OIDC.ClientSecret, "s3cr3t-value"},
		{"redirect", cfg.OIDC.RedirectURL, "https://portal.example.org/auth/callback"},
		{"scopes", cfg.OIDC.Scopes, []string{"openid", "profile", "email"}},
		{"name claim", cfg.OIDC.NameClaim, "preferred_username"},
		{"groups claim", cfg.OIDC.GroupsClaim, "groups"},
		{"person claim", cfg.OIDC.PersonClaim, "sub"},
		{"email verified claim", cfg.OIDC.EmailVerifiedClaim, "email_verified"},
		{"trust unverified email", cfg.OIDC.TrustUnverifiedEmail, false},
		{"bearer audience", cfg.OIDC.BearerAudience, ""},
		{"session", cfg.SessionMaxAge, 10 * time.Hour},
		{"selector", []string{cfg.Keys.SelectorKey, cfg.Keys.SelectorValue}, []string{"agentgateway-portal.dev/key", "true"}},
		{"max budget", cfg.Keys.MaxMonthlyBudget, money.Units(0)},
		{"default budget", cfg.DefaultMonthlyBudget, 500 * money.PerUnit},
		{"lifetime", cfg.Keys.MaxLifetime, 8760 * time.Hour},
		{"overlaps", cfg.Keys.RotationOverlaps, []time.Duration{0, day, 7 * day, 14 * day}},
		{"intervals", cfg.Keys.RotationIntervals, []time.Duration{30 * day, 90 * day, 180 * day}},
		{"remove after", cfg.Keys.RemoveAfter, 720 * time.Hour},
		{"audit retention", cfg.Keys.AuditRetentionMonths, 13},
		{"units", cfg.Keys.UnitsPerCurrencyUnit, int64(100_000)},
		{"budget modes", cfg.Keys.BudgetModes, []budget.Mode{budget.Hard}},
		{"metadata names", cfg.Keys.MetadataNames, []string(nil)},
		{"throttle rate", cfg.DefaultThrottleRequestsPerMinute, int64(2)},
		{"warnings", cfg.BudgetWarnings, budget.Thresholds{80, 100}},
		{"policy namespace", cfg.Gateway.PolicyNamespace, "ai-keys"},
		{"gateway selector", cfg.Gateway.SelectorKey, "agentgateway-portal.dev/key"},
		{"journal", []int{cfg.JournalRetention.EventMonths, cfg.JournalRetention.DailyMonths}, []int{1, 13}},
		{"intake", []int{cfg.JournalIntake.MaxBodyBytes, cfg.JournalIntake.MaxRecords, cfg.JournalIntake.MaxConcurrent}, []int{4 << 20, 2048, 4}},
		{"currency", []string{cfg.Currency, cfg.FOCUS.Currency, cfg.Alerts.Currency}, []string{"USD", "USD", "USD"}},
		{"focus", []int{cfg.FOCUS.MaxRangeDays, cfg.FOCUS.MaxConcurrent}, []int{92, 2}},
		{"lease", cfg.LeaderElectionID, "agentgateway-portal"},
		{"trace url", cfg.Calls.TraceURL, ""},
		{"call log retention", cfg.Calls.Retention, cfg.JournalRetention},
	}

	for _, c := range checks {
		if !equal(c.got, c.expected) {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.expected)
		}
	}
}

func equal(a, b any) bool {
	switch x := a.(type) {
	case []string:
		y, ok := b.([]string)

		return ok && slices.Equal(x, y)
	case []time.Duration:
		y, ok := b.([]time.Duration)

		return ok && slices.Equal(x, y)
	case []int:
		y, ok := b.([]int)

		return ok && slices.Equal(x, y)
	case []budget.Mode:
		y, ok := b.([]budget.Mode)

		return ok && slices.Equal(x, y)
	case budget.Thresholds:
		y, ok := b.(budget.Thresholds)

		return ok && slices.Equal(x, y)
	case []any:
		y, ok := b.([]any)

		return ok && slices.Equal(x, y)
	default:
		return a == b
	}
}

func TestLoad_defaultIntervalsWithinLifetime(t *testing.T) {
	t.Parallel()

	for lifetime, expected := range map[string][]time.Duration{
		"2160h": {30 * day, 90 * day},
		"240h":  {},
	} {
		cfg, err := load(t, with(map[string]string{"KEYS_MAX_LIFETIME": lifetime}))
		if err != nil {
			t.Fatalf("Load with %s: %v", lifetime, err)
		}

		if !equal(cfg.Keys.RotationIntervals, expected) {
			t.Errorf("intervals with %s = %v, want %v", lifetime, cfg.Keys.RotationIntervals, expected)
		}
	}
}

func TestLoad_roles(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		changes  map[string]string
		expected []auth.RoleClaim
	}{
		{name: "none"},
		{
			name:     "the claim defaults to the admin's dotted path",
			changes:  map[string]string{"OIDC_READER_VALUE": "portal-reader"},
			expected: []auth.RoleClaim{{Role: identity.Reader, Claim: "realm_access.roles", Value: "portal-reader"}},
		},
		{
			name: "a claim of its own",
			changes: map[string]string{
				"OIDC_ADMIN_CLAIM": "resource_access.portal.roles", "OIDC_READER_VALUE": "portal-reader",
				"OIDC_COST_READER_CLAIM": "groups", "OIDC_COST_READER_VALUE": "portal-cost-reader",
			},
			expected: []auth.RoleClaim{
				{Role: identity.Reader, Claim: "resource_access.portal.roles", Value: "portal-reader"},
				{Role: identity.CostReader, Claim: "groups", Value: "portal-cost-reader"},
			},
		},
		{
			name:    "the same value for the admin and both roles",
			changes: map[string]string{"OIDC_READER_VALUE": "platform-admin", "OIDC_COST_READER_VALUE": "platform-admin"},
			expected: []auth.RoleClaim{
				{Role: identity.Reader, Claim: "realm_access.roles", Value: "platform-admin"},
				{Role: identity.CostReader, Claim: "realm_access.roles", Value: "platform-admin"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := load(t, with(tt.changes))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}

			if !reflect.DeepEqual(cfg.OIDC.Roles, tt.expected) {
				t.Errorf("OIDC.Roles = %+v, want %+v", cfg.OIDC.Roles, tt.expected)
			}
		})
	}
}

func TestLoad_values(t *testing.T) {
	t.Parallel()

	cfg, err := load(t, with(map[string]string{
		"PORTAL_URL":                                "http://127.0.0.1:8080/",
		"LOG_FORMAT":                                "text",
		"DATABASE_MIGRATION_TIMEOUT":                "3h30m",
		"HSTS_MAX_AGE":                              "8760h",
		"OIDC_REDIRECT_URL":                         "http://localhost:8080/auth/callback",
		"OIDC_SCOPES":                               "openid groups",
		"OIDC_BEARER_AUDIENCE":                      "agentgateway-portal",
		"OIDC_EMAIL_VERIFIED_CLAIM":                 "xms_edov",
		"OIDC_TRUST_UNVERIFIED_EMAIL":               "true",
		"KEYS_SELECTOR":                             "team.example/key=yes",
		"KEYS_MAX_MONTHLY_BUDGET":                   "1000",
		"KEYS_DEFAULT_MONTHLY_BUDGET":               "12.50",
		"KEYS_ROTATION_OVERLAP_DAYS":                "0, 3, 3",
		"KEYS_ROTATION_INTERVAL_DAYS":               "90, 365",
		"KEYS_BUDGET_MODES":                         "soft, throttle",
		"KEYS_METADATA_NAMES":                       "project, environment",
		"KEYS_BUDGET_WARNINGS":                      "50,90,100",
		"KEYS_DEFAULT_THROTTLE_REQUESTS_PER_MINUTE": "6",
		"GATEWAY_BASE_URL":                          "https://ai.example.org/v1",
		"GATEWAY_LISTENER":                          "direct",
		"OTLP_MAX_BODY_MIB":                         "8",
		"OTLP_MAX_RECORDS":                          "512",
		"OTLP_MAX_CONCURRENT_REQUESTS":              "2",
		"FOCUS_MAX_CONCURRENT_EXPORTS":              "1",
		"CURRENCY":                                  "JPY",
		"BUDGET_UNITS_PER_CURRENCY_UNIT":            "100",
		"TRACE_URL_TEMPLATE":                        "https://tempo.example.org/trace/{traceId}",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	checks := []struct {
		name          string
		got, expected any
	}{
		{"public url", cfg.PublicURL.String(), "http://127.0.0.1:8080"},
		{"secure cookie", cfg.CookieSecure, false},
		{"log format", cfg.LogFormat, "text"},
		{"migration timeout", cfg.MigrationTimeout, 210 * time.Minute},
		{"hsts", cfg.HSTSMaxAge, 8760 * time.Hour},
		{"redirect", cfg.OIDC.RedirectURL, "http://localhost:8080/auth/callback"},
		{"scopes", cfg.OIDC.Scopes, []string{"openid", "groups"}},
		{"bearer audience", cfg.OIDC.BearerAudience, "agentgateway-portal"},
		{"email verified claim", cfg.OIDC.EmailVerifiedClaim, "xms_edov"},
		{"trust unverified email", cfg.OIDC.TrustUnverifiedEmail, true},
		{"selector", []string{cfg.Keys.SelectorKey, cfg.Keys.SelectorValue, cfg.Gateway.SelectorValue}, []string{"team.example/key", "yes", "yes"}},
		{"metadata names", cfg.Keys.MetadataNames, []string{"project", "environment"}},
		{"max budget", cfg.Keys.MaxMonthlyBudget, 1000 * money.PerUnit},
		{"default budget", cfg.DefaultMonthlyBudget, money.Units(1_250_000)},
		{"overlaps", cfg.Keys.RotationOverlaps, []time.Duration{0, 3 * day}},
		{"intervals", cfg.Keys.RotationIntervals, []time.Duration{90 * day, 365 * day}},
		{"budget modes", cfg.Keys.BudgetModes, []budget.Mode{budget.Soft, budget.Throttle}},
		{"throttle rate", cfg.DefaultThrottleRequestsPerMinute, int64(6)},
		{"warnings", cfg.BudgetWarnings, budget.Thresholds{50, 90, 100}},
		{"base url", cfg.Gateway.BaseURL, "https://ai.example.org/v1"},
		{"listener", cfg.Gateway.ListenerName, "direct"},
		{"intake", []int{cfg.JournalIntake.MaxBodyBytes, cfg.JournalIntake.MaxRecords, cfg.JournalIntake.MaxConcurrent}, []int{8 << 20, 512, 2}},
		{"exports", cfg.FOCUS.MaxConcurrent, 1},
		{"currency", []string{cfg.Currency, cfg.FOCUS.Currency, cfg.Alerts.Currency}, []string{"JPY", "JPY", "JPY"}},
		{"units", cfg.Keys.UnitsPerCurrencyUnit, int64(100)},
		{"trace url", cfg.Calls.TraceURL, "https://tempo.example.org/trace/{traceId}"},
	}

	for _, c := range checks {
		if !equal(c.got, c.expected) {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.expected)
		}
	}
}

func TestLoad_hsts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		changes  map[string]string
		expected time.Duration
	}{
		{"https default", nil, 8760 * time.Hour},
		{"https off", map[string]string{"HSTS_MAX_AGE": "0s"}, 0},
		{"https set", map[string]string{"HSTS_MAX_AGE": "720h"}, 720 * time.Hour},
		{"http default", map[string]string{"PORTAL_URL": "http://127.0.0.1:8080"}, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := load(t, with(tt.changes))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}

			if cfg.HSTSMaxAge != tt.expected {
				t.Errorf("HSTSMaxAge = %v, want %v", cfg.HSTSMaxAge, tt.expected)
			}
		})
	}
}

func TestLoad_gateways(t *testing.T) {
	t.Parallel()

	single, err := load(t, with(map[string]string{"GATEWAY_DISPLAY_NAME": "Production"}))
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}

	if len(single.Gateways) != 1 {
		t.Fatalf("Gateways = %+v, want only the default", single.Gateways)
	}

	def := single.Gateways[0]
	if def.Name != "default" || def.DisplayName != "Production" || def.Kubeconfig != "" ||
		def.Keys.Namespace != "ai-keys" || def.Check.GatewayName != "agentgateway" {
		t.Errorf("default gateway = %+v, want the one of the single-gateway settings", def)
	}

	cfg, err := load(t, with(map[string]string{"GATEWAYS_FILE": "/run/gateways.json", "KEYS_MAX_MONTHLY_BUDGET": "1000"}))
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}

	if len(cfg.Gateways) != 3 || cfg.Gateways[0].DisplayName != "default" {
		t.Fatalf("Gateways = %+v, want default, staging and lab", cfg.Gateways)
	}

	staging, lab := cfg.Gateways[1], cfg.Gateways[2]

	tests := []struct {
		name     string
		actual   any
		expected any
	}{
		{"name", []string{staging.Name, lab.Name}, []string{"staging", "lab"}},
		{"display name", []string{staging.DisplayName, lab.DisplayName}, []string{"Staging", "lab"}},
		{"kubeconfig", []string{staging.Kubeconfig, lab.Kubeconfig}, []string{"/run/gateways/staging/kubeconfig", ""}},
		{"keys namespace", []string{staging.Keys.Namespace, lab.Keys.Namespace}, []string{"keys-staging", "lab"}},
		{"policy namespace", []string{staging.Check.PolicyNamespace, lab.Check.PolicyNamespace}, []string{"keys-staging", "lab"}},
		{"policy", []string{staging.Check.PolicyName, lab.Check.PolicyName}, []string{"virtual-keys", "lab-keys"}},
		{"gateway", []string{staging.Check.GatewayNamespace, staging.Check.GatewayName, staging.Check.ListenerName}, []string{"gw", "agw", "keys"}},
		{"models", staging.Check.ModelNamespace, "models"},
		{"base url", staging.Check.BaseURL, "https://staging.example.org/v1"},
		{"shared key limits", staging.Keys.MaxMonthlyBudget, 1000 * money.PerUnit},
		{"shared selector", []string{staging.Keys.SelectorKey, staging.Check.SelectorValue}, []string{"agentgateway-portal.dev/key", "true"}},
		{"default unchanged", cfg.Gateways[0].Keys.Namespace, "ai-keys"},
	}

	for _, tt := range tests {
		if !equal(tt.actual, tt.expected) {
			t.Errorf("%s = %v, want %v", tt.name, tt.actual, tt.expected)
		}
	}
}

func TestLoad_focusDisplayNames(t *testing.T) {
	t.Parallel()

	single, err := load(t, with(map[string]string{"GATEWAY_DISPLAY_NAME": "Production"}))
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}

	if !maps.Equal(single.FOCUS.GatewayDisplayNames, map[string]string{"default": "Production"}) {
		t.Errorf("FOCUS gateway display names = %v, want the default gateway's display name", single.FOCUS.GatewayDisplayNames)
	}

	cfg, err := load(t, with(map[string]string{"GATEWAYS_FILE": "/run/gateways.json"}))
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}

	if !maps.Equal(cfg.FOCUS.GatewayDisplayNames, map[string]string{"default": "default", "staging": "Staging", "lab": "lab"}) {
		t.Errorf("FOCUS gateway display names = %v, want every gateway's display name", cfg.FOCUS.GatewayDisplayNames)
	}
}

func TestLoad_focusTexts(t *testing.T) {
	t.Parallel()

	names := []string{"GATEWAY_DISPLAY_NAME", "FOCUS_BILLING_ACCOUNT_ID", "FOCUS_BILLING_ACCOUNT_NAME", "FOCUS_PROVIDER_NAME"}
	longest := strings.Repeat("ä", 127) + "a"

	accepted := map[string]string{}
	for _, name := range names {
		accepted[name] = longest
	}

	cfg, err := load(t, with(accepted))
	if err != nil {
		t.Fatalf("Load() of texts of 255 bytes = %v", err)
	}

	if _, err := focus.New(nil, cfg.FOCUS); err != nil {
		t.Errorf("focus.New() = %v, want the options config.Load accepts", err)
	}

	for _, bad := range []struct{ name, text string }{
		{"256 bytes in 128 characters", strings.Repeat("ä", 128)},
		{"NUL", "Acme\x00"},
		{"not UTF-8", "Acme\xff"},
	} {
		t.Run(bad.name, func(t *testing.T) {
			t.Parallel()

			refused := map[string]string{"KEYS_NAMESPACE": ""}
			for _, name := range names {
				refused[name] = bad.text
			}

			_, err := load(t, with(refused))
			for _, name := range append([]string{"KEYS_NAMESPACE: must be set"}, names...) {
				if err == nil || !strings.Contains(err.Error(), name) {
					t.Errorf("Load() = %v, want an error naming %s", err, name)
				}
			}

			if err != nil && strings.Count(err.Error(), "must be UTF-8 text of at most 255 bytes without NUL") != len(names) {
				t.Errorf("Load() = %v, want each of %v refused as text", err, names)
			}
		})
	}
}

func TestLoad_rejectsGateways(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		file     string
		expected []string
	}{
		{"missing file", "/run/nope.json", []string{"GATEWAYS_FILE: cannot read the file it names"}},
		{"not a list", "/run/db/url", []string{"GATEWAYS_FILE: must hold a JSON list of gateways"}},
		{"unknown field", "/run/gateways-unknown.json", []string{"GATEWAYS_FILE: must hold a JSON list of gateways"}},
		{"bad entries", "/run/gateways-bad.json", []string{
			`GATEWAYS_FILE: gateway 1: name "default" is taken`,
			"GATEWAYS_FILE: gateway 2: name must be 1 to 32 characters",
			"GATEWAYS_FILE: gateway 2: kubeconfig must be an absolute path",
			"GATEWAYS_FILE: gateway 2: baseURL must be an absolute http or https URL",
			"GATEWAYS_FILE: gateway 2: keysNamespace must be set",
			"GATEWAYS_FILE: gateway 2: gatewayName must be set",
			`GATEWAYS_FILE: gateway 4: name "twice" is taken`,
		}},
		{"display names", "/run/gateways-display.json", []string{
			"GATEWAYS_FILE: gateway 1: displayName must be UTF-8 text of at most 255 bytes without NUL",
			"GATEWAYS_FILE: gateway 2: displayName must be UTF-8 text of at most 255 bytes without NUL",
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := load(t, with(map[string]string{"GATEWAYS_FILE": tt.file}))
			for _, e := range tt.expected {
				if err == nil || !strings.Contains(err.Error(), e) {
					t.Errorf("Load() = %v, want an error with %q", err, e)
				}
			}

			if err != nil && strings.Contains(err.Error(), "gateway 3") {
				t.Errorf("Load() = %v, want no problem with the first of two equal names", err)
			}
		})
	}
}

func TestLoad_intakeAuth(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		changes  map[string]string
		expected IntakeAuth
		checked  bool
	}{
		{name: "off", changes: map[string]string{}, expected: IntakeAuth{Audience: "agentgateway-portal"}},
		{name: "observed", changes: map[string]string{"OTLP_TOKEN_HASHES_DIR": "/run/otlp-tokens"}, expected: IntakeAuth{TokenHashesDir: "/run/otlp-tokens", Audience: "agentgateway-portal"}, checked: true},
		{name: "enforced", changes: map[string]string{
			"GATEWAYS_FILE": "/run/gateways.json", "OTLP_AUTH_ENABLED": "true", "OTLP_TOKEN_HASHES_DIR": "/run/otlp-tokens",
			"OTLP_COLLECTORS_FILE": "/run/collectors.json", "OTLP_TOKEN_AUDIENCE": "portal-intake",
		}, expected: IntakeAuth{
			Enforce: true, TokenHashesDir: "/run/otlp-tokens", Audience: "portal-intake", Collectors: []intake.Collector{
				{Name: "local", Namespace: "otel", ServiceAccount: "collector", Gateways: []string{"default", "lab"}},
				{Name: "relay", Cluster: "staging", Namespace: "otel", ServiceAccount: "relay", Gateways: []string{"staging"}},
			},
		}, checked: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg, err := load(t, with(tt.changes))
			if err != nil {
				t.Fatalf("Load() = %v", err)
			}

			if !reflect.DeepEqual(cfg.IntakeAuth, tt.expected) || cfg.IntakeAuth.Checked() != tt.checked {
				t.Errorf("IntakeAuth = %+v (checked %v), want %+v (checked %v)", cfg.IntakeAuth, cfg.IntakeAuth.Checked(), tt.expected, tt.checked)
			}
		})
	}
}

func TestLoad_rejectsIntakeAuth(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		changes  map[string]string
		expected []string
	}{
		{"enabled without credentials", map[string]string{"OTLP_AUTH_ENABLED": "true"}, []string{"OTLP_AUTH_ENABLED: needs OTLP_TOKEN_HASHES_DIR or OTLP_COLLECTORS_FILE"}},
		{"relative folder", map[string]string{"OTLP_TOKEN_HASHES_DIR": "run/otlp-tokens"}, []string{"OTLP_TOKEN_HASHES_DIR: must be an absolute path"}},
		{"API server audience", map[string]string{"OTLP_TOKEN_AUDIENCE": "https://kubernetes.default.svc"}, []string{"OTLP_TOKEN_AUDIENCE: must not be an audience of the Kubernetes API server"}},
		{"API server audience with the cluster domain", map[string]string{"OTLP_TOKEN_AUDIENCE": "https://kubernetes.default.svc.cluster.local/"}, []string{"OTLP_TOKEN_AUDIENCE: must not be"}},
		{"API server audience without a scheme", map[string]string{"OTLP_TOKEN_AUDIENCE": "kubernetes.default.svc"}, []string{"OTLP_TOKEN_AUDIENCE: must not be"}},
		{"missing file", map[string]string{"OTLP_COLLECTORS_FILE": "/run/nope.json"}, []string{"OTLP_COLLECTORS_FILE: cannot read the file it names"}},
		{"unknown field", map[string]string{"OTLP_COLLECTORS_FILE": "/run/collectors-unknown.json"}, []string{"OTLP_COLLECTORS_FILE: must hold a JSON list of collectors"}},
		{"bad entries", map[string]string{"OTLP_COLLECTORS_FILE": "/run/collectors-bad.json", "GATEWAYS_FILE": "/run/gateways.json"}, []string{
			"OTLP_COLLECTORS_FILE: collector 1: name must be 1 to 32 characters",
			`OTLP_COLLECTORS_FILE: collector 1: cluster "lab" must be empty or a gateway with a kubeconfig`,
			"OTLP_COLLECTORS_FILE: collector 1: namespace must be a namespace name",
			"OTLP_COLLECTORS_FILE: collector 1: serviceAccount must be a ServiceAccount name",
			"OTLP_COLLECTORS_FILE: collector 1: gateways must name at least one gateway",
			`OTLP_COLLECTORS_FILE: collector 2: cluster "elsewhere" must be empty or a gateway with a kubeconfig`,
			`OTLP_COLLECTORS_FILE: collector 2: gateway "prod" is not configured`,
			`OTLP_COLLECTORS_FILE: collector 3: name "relay" is taken`,
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := load(t, with(tt.changes))
			for _, e := range tt.expected {
				if err == nil || !strings.Contains(err.Error(), e) {
					t.Errorf("Load() = %v, want an error with %q", err, e)
				}
			}
		})
	}
}

func TestLoad_rejects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		changes  map[string]string
		expected string
	}{
		{"no database", map[string]string{"DATABASE_URL_FILE": ""}, "DATABASE_URL_FILE: must be set"},
		{"database file missing", map[string]string{"DATABASE_URL_FILE": "/nope"}, "DATABASE_URL_FILE: cannot read"},
		{"migration timeout zero", map[string]string{"DATABASE_MIGRATION_TIMEOUT": "0s"}, "DATABASE_MIGRATION_TIMEOUT: must be at least 1m"},
		{"migration timeout unit", map[string]string{"DATABASE_MIGRATION_TIMEOUT": "1d"}, "DATABASE_MIGRATION_TIMEOUT: must be a duration"},
		{"empty secret", map[string]string{"OIDC_CLIENT_SECRET_FILE": "/run/empty"}, "OIDC_CLIENT_SECRET_FILE: the file it names is empty"},
		{"bearer audience is the client", map[string]string{"OIDC_BEARER_AUDIENCE": "portal"}, "OIDC_BEARER_AUDIENCE: must differ from OIDC_CLIENT_ID"},
		{"address", map[string]string{"LISTEN_ADDR": "localhost"}, "LISTEN_ADDR: must be host:port"},
		{"port", map[string]string{"OTLP_LISTEN_ADDR": ":0"}, "OTLP_LISTEN_ADDR: port"},
		{"log format", map[string]string{"LOG_FORMAT": "xml"}, "LOG_FORMAT"},
		{"portal url with path", map[string]string{"PORTAL_URL": "https://example.org/portal"}, "PORTAL_URL: must be an http or https origin"},
		{"portal url scheme", map[string]string{"PORTAL_URL": "ftp://example.org"}, "PORTAL_URL"},
		{"issuer", map[string]string{"OIDC_ISSUER": "id.example.org"}, "OIDC_ISSUER: must be an absolute"},
		{"scopes without openid", map[string]string{"OIDC_SCOPES": "profile"}, "OIDC_SCOPES: must contain openid"},
		{"admin claim", map[string]string{"OIDC_ADMIN_CLAIM": "realm_access..roles"}, "OIDC_ADMIN_CLAIM: must be a dotted path"},
		{"groups claim", map[string]string{"OIDC_GROUPS_CLAIM": "groups."}, "OIDC_GROUPS_CLAIM: must be a dotted path"},
		{"person claim", map[string]string{"OIDC_PERSON_CLAIM": "ext..person"}, "OIDC_PERSON_CLAIM: must be a dotted path"},
		{"email verified claim", map[string]string{"OIDC_EMAIL_VERIFIED_CLAIM": ".verified"}, "OIDC_EMAIL_VERIFIED_CLAIM: must be a dotted path"},
		{"trust unverified email", map[string]string{"OIDC_TRUST_UNVERIFIED_EMAIL": "maybe"}, "OIDC_TRUST_UNVERIFIED_EMAIL"},
		{"admin value", map[string]string{"OIDC_ADMIN_VALUE": ""}, "OIDC_ADMIN_VALUE: must be set"},
		{"reader claim", map[string]string{"OIDC_READER_CLAIM": "realm_access..roles", "OIDC_READER_VALUE": "x"}, "OIDC_READER_CLAIM: must be a dotted path"},
		{"reader claim without a value", map[string]string{"OIDC_READER_CLAIM": "groups"}, "OIDC_READER_VALUE: must be set with OIDC_READER_CLAIM"},
		{"reader value with a space", map[string]string{"OIDC_READER_VALUE": " portal-reader"}, "OIDC_READER_VALUE: must not start or end with white space"},
		{"cost reader value of spaces", map[string]string{"OIDC_COST_READER_VALUE": " "}, "OIDC_COST_READER_VALUE: must not start or end with white space"},
		{"cost reader claim", map[string]string{"OIDC_COST_READER_CLAIM": ".", "OIDC_COST_READER_VALUE": "x"}, "OIDC_COST_READER_CLAIM: must be a dotted path"},
		{"cost reader claim without a value", map[string]string{"OIDC_COST_READER_CLAIM": "groups", "OIDC_READER_VALUE": "x"}, "OIDC_COST_READER_VALUE: must be set with OIDC_COST_READER_CLAIM"},
		{"cookie", map[string]string{"SESSION_COOKIE_SECURE": "maybe"}, "SESSION_COOKIE_SECURE"},
		{"session", map[string]string{"SESSION_MAX_AGE": "10s"}, "SESSION_MAX_AGE: must be at least 1m"},
		{"hsts", map[string]string{"HSTS_MAX_AGE": "-1h"}, "HSTS_MAX_AGE"},
		{"namespace", map[string]string{"KEYS_NAMESPACE": ""}, "KEYS_NAMESPACE: must be set"},
		{"selector", map[string]string{"KEYS_SELECTOR": "key"}, "KEYS_SELECTOR: must be label=value"},
		{"lifetime", map[string]string{"KEYS_MAX_LIFETIME": "1h"}, "KEYS_MAX_LIFETIME: must be at least 24h"},
		{"lifetime unit", map[string]string{"KEYS_MAX_LIFETIME": "365d"}, "KEYS_MAX_LIFETIME: must be a duration"},
		{"budget", map[string]string{"KEYS_MAX_MONTHLY_BUDGET": "1e3"}, "KEYS_MAX_MONTHLY_BUDGET"},
		{"default budget zero", map[string]string{"KEYS_DEFAULT_MONTHLY_BUDGET": "0"}, "KEYS_DEFAULT_MONTHLY_BUDGET: must be positive"},
		{"default over max", map[string]string{"KEYS_MAX_MONTHLY_BUDGET": "100"}, "must not exceed KEYS_MAX_MONTHLY_BUDGET"},
		{"overlaps", map[string]string{"KEYS_ROTATION_OVERLAP_DAYS": "1,x"}, "KEYS_ROTATION_OVERLAP_DAYS"},
		{"interval zero", map[string]string{"KEYS_ROTATION_INTERVAL_DAYS": "0,30"}, "KEYS_ROTATION_INTERVAL_DAYS: must list whole days from 1 to 3650"},
		{"interval text", map[string]string{"KEYS_ROTATION_INTERVAL_DAYS": "monthly"}, "KEYS_ROTATION_INTERVAL_DAYS"},
		{"interval beyond lifetime", map[string]string{"KEYS_MAX_LIFETIME": "720h", "KEYS_ROTATION_INTERVAL_DAYS": "30,90"}, "KEYS_ROTATION_INTERVAL_DAYS: must not exceed KEYS_MAX_LIFETIME"},
		{"budget mode", map[string]string{"KEYS_BUDGET_MODES": "hard,loose"}, "KEYS_BUDGET_MODES: unknown budget mode"},
		{"metadata name", map[string]string{"KEYS_METADATA_NAMES": "project,Team"}, `KEYS_METADATA_NAMES: metadata name "Team" must be`},
		{"metadata name reserved", map[string]string{"KEYS_METADATA_NAMES": "cost_center"}, `KEYS_METADATA_NAMES: metadata name "cost_center" must be`},
		{"metadata name twice", map[string]string{"KEYS_METADATA_NAMES": "project,project"}, `KEYS_METADATA_NAMES: metadata name "project" is listed twice`},
		{"warnings order", map[string]string{"KEYS_BUDGET_WARNINGS": "100,80"}, "KEYS_BUDGET_WARNINGS: thresholds must ascend"},
		{"warnings text", map[string]string{"KEYS_BUDGET_WARNINGS": "80,x"}, "KEYS_BUDGET_WARNINGS: must list whole percentages"},
		{"throttle rate", map[string]string{"KEYS_DEFAULT_THROTTLE_REQUESTS_PER_MINUTE": "0"}, "KEYS_DEFAULT_THROTTLE_REQUESTS_PER_MINUTE"},
		{"remove after", map[string]string{"KEYS_REMOVE_AFTER": "-1h"}, "KEYS_REMOVE_AFTER"},
		{"retention", map[string]string{"AUDIT_RETENTION_MONTHS": "0"}, "AUDIT_RETENTION_MONTHS"},
		{"units", map[string]string{"BUDGET_UNITS_PER_CURRENCY_UNIT": "0"}, "BUDGET_UNITS_PER_CURRENCY_UNIT"},
		{"currency lower case", map[string]string{"CURRENCY": "usd"}, "CURRENCY: must be an ISO 4217 code"},
		{"currency name", map[string]string{"CURRENCY": "EURO"}, "CURRENCY: must be an ISO 4217 code"},
		{"old currency", map[string]string{"FOCUS_BILLING_CURRENCY": "EUR"}, "FOCUS_BILLING_CURRENCY: was renamed to CURRENCY"},
		{"old units", map[string]string{"BUDGET_UNITS_PER_EURO": "100000"}, "BUDGET_UNITS_PER_EURO: was renamed to BUDGET_UNITS_PER_CURRENCY_UNIT"},
		{"policy namespace", map[string]string{"GATEWAY_POLICY_NAMESPACE": "other"}, "GATEWAY_POLICY_NAMESPACE: must be KEYS_NAMESPACE"},
		{"policy", map[string]string{"GATEWAY_POLICY_NAME": ""}, "GATEWAY_POLICY_NAME"},
		{"base url", map[string]string{"GATEWAY_BASE_URL": "/v1"}, "GATEWAY_BASE_URL"},
		{"display name too long", map[string]string{"GATEWAY_DISPLAY_NAME": strings.Repeat("ä", 128)}, "GATEWAY_DISPLAY_NAME: must be UTF-8 text of at most 255 bytes without NUL"},
		{"display name not UTF-8", map[string]string{"GATEWAY_DISPLAY_NAME": "Prod\xff"}, "GATEWAY_DISPLAY_NAME: must be UTF-8 text"},
		{"journal", map[string]string{"JOURNAL_EVENT_RETENTION_MONTHS": "x"}, "JOURNAL_EVENT_RETENTION_MONTHS"},
		{"focus range", map[string]string{"FOCUS_MAX_RANGE_DAYS": "0"}, "FOCUS_MAX_RANGE_DAYS"},
		{"focus exports", map[string]string{"FOCUS_MAX_CONCURRENT_EXPORTS": "0"}, "FOCUS_MAX_CONCURRENT_EXPORTS"},
		{"intake body", map[string]string{"OTLP_MAX_BODY_MIB": "65"}, "OTLP_MAX_BODY_MIB"},
		{"intake records", map[string]string{"OTLP_MAX_RECORDS": "0"}, "OTLP_MAX_RECORDS"},
		{"intake requests", map[string]string{"OTLP_MAX_CONCURRENT_REQUESTS": "many"}, "OTLP_MAX_CONCURRENT_REQUESTS"},
		{"trace url without id", map[string]string{"TRACE_URL_TEMPLATE": "https://tempo.example.org/trace/"}, "TRACE_URL_TEMPLATE: must contain {traceId}"},
		{"trace url relative", map[string]string{"TRACE_URL_TEMPLATE": "/trace/{traceId}"}, "TRACE_URL_TEMPLATE: must be an absolute"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := load(t, with(tt.changes))
			if err == nil || !strings.Contains(err.Error(), tt.expected) {
				t.Errorf("Load() = %v, want an error with %q", err, tt.expected)
			}
		})
	}
}

func TestLoad_reportsEveryProblem(t *testing.T) {
	t.Parallel()

	_, err := load(t, map[string]string{})
	if err == nil {
		t.Fatal("Load accepted an empty environment")
	}

	for _, name := range []string{"DATABASE_URL_FILE", "PORTAL_URL", "OIDC_ISSUER", "OIDC_CLIENT_ID", "KEYS_NAMESPACE", "GATEWAY_NAME"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error does not name %s: %v", name, err)
		}
	}

	if strings.Contains(err.Error(), "s3cr3t") {
		t.Error("the error holds a secret")
	}

	var joined interface{ Unwrap() []error }
	if !errors.As(err, &joined) || len(joined.Unwrap()) < 6 {
		t.Errorf("error is not a joined list: %v", err)
	}
}

func TestLoad_budgets(t *testing.T) {
	t.Parallel()

	cfg, err := load(t, with(map[string]string{
		"GATEWAYS_FILE": "/run/gateways.json", "BUDGETS_FILE": "/run/budgets.json", "BUDGET_UNITS_PER_CURRENCY_UNIT": "10000",
		"ALERT_CHANNELS_FILE": "/run/channels.json", "OIDC_PERSON_CLAIM": "oid",
	}))
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}

	if len(cfg.Budgets) != 2 {
		t.Fatalf("Budgets = %+v", cfg.Budgets)
	}

	def, lab := cfg.Budgets[0], cfg.Budgets[1]

	tests := []struct {
		name     string
		actual   any
		expected any
	}{
		{"gateways", []string{def.Gateway, lab.Gateway}, []string{"default", "lab"}},
		{"portal managed", []bool{def.PortalManaged, lab.PortalManaged}, []bool{true, false}},
		{"units", def.UnitsPerCurrencyUnit, int64(10000)},
		{"policy", def.Policies, []budgets.PolicyRef{{Namespace: "ai-gateway", Name: "people"}}},
		{"entries", def.Entries, map[string]budgets.Mapping{"tier": {Field: budgets.Tier, Label: "Tier"}, "user": {Field: budgets.Caller}, "project": {}}},
		{"rate limit", def.RateLimit, budgets.RateLimit{Namespace: "ai-gateway", Name: "budget-ratelimit-default"}},
		{"address", lab.RateLimit.Address, "ratelimit.lab.svc:8081"},
		{"key policy", []budgets.PolicyRef{def.KeyPolicy, lab.KeyPolicy}, []budgets.PolicyRef{{Namespace: "ai-keys", Name: "virtual-keys"}, {Namespace: "lab", Name: "lab-keys"}}},
		{"alerts", def.Alerts, map[string]budgets.Alerting{
			"organisation": {Channel: "ops"},
			"cost_center":  {Channel: "team", Thresholds: budget.Thresholds{50, 90}},
			"model":        {Thresholds: budget.Thresholds{}},
		}},
		{"no alerts", lab.Alerts, map[string]budgets.Alerting{}},
		{"person claim", []string{cfg.OIDC.PersonClaim, def.PersonClaim, lab.PersonClaim}, []string{"oid", "oid", "oid"}},
	}

	for _, tt := range tests {
		if !reflect.DeepEqual(tt.actual, tt.expected) {
			t.Errorf("%s = %v, want %v", tt.name, tt.actual, tt.expected)
		}
	}

	if def.Alerts["organisation"].Thresholds != nil || def.Alerts["model"].Thresholds == nil {
		t.Errorf("thresholds: missing must stay nil, empty must stay empty: %#v", def.Alerts)
	}
}

func TestLoad_rejectsBudgetAlerts(t *testing.T) {
	t.Parallel()

	_, err := load(t, with(map[string]string{
		"GATEWAYS_FILE": "/run/gateways.json", "BUDGETS_FILE": "/run/budgets-bad-alerts.json", "ALERT_CHANNELS_FILE": "/run/channels.json",
	}))
	if err == nil {
		t.Fatal("Load() accepted bad budget alerts")
	}

	for _, want := range []string{
		"BUDGETS_FILE: entry 1: alerts: a budget needs its descriptor's entry names joined by /",
		`BUDGETS_FILE: entry 1: alerts of "organisation": channel "nope" is not a channel of ALERT_CHANNELS_FILE`,
		`BUDGETS_FILE: entry 1: alerts of "cost_center": thresholds must ascend`,
		`BUDGETS_FILE: entry 1: alerts of "model": at most 10 thresholds`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Load() = %v, want %q", err, want)
		}
	}
}

func TestLoad_rejectsBudgets(t *testing.T) {
	t.Parallel()

	_, err := load(t, with(map[string]string{"GATEWAYS_FILE": "/run/gateways.json", "BUDGETS_FILE": "/run/budgets-bad.json"}))
	if err == nil {
		t.Fatal("Load() accepted bad budgets")
	}

	for _, want := range []string{
		`BUDGETS_FILE: entry 1: gateway "staging" runs in another cluster`,
		`BUDGETS_FILE: entry 2: gateway "nowhere" is not a gateway of the portal`,
		"BUDGETS_FILE: entry 2: namespace must be set",
		"BUDGETS_FILE: entry 2: each policy needs a namespace and a name",
		`BUDGETS_FILE: entry 2: entry "x": journal must be one of`,
		`BUDGETS_FILE: entry 2: entry "x": label must have at most 64 bytes`,
		"BUDGETS_FILE: entry 2: rateLimit.address must be host:port",
		"BUDGETS_FILE: entry 2: rateLimit.configMap must be set",
		"BUDGETS_FILE: entry 3: policies must name at least one AgentgatewayPolicy",
		`BUDGETS_FILE: entry 4: gateway "lab" is listed twice`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Load() = %v, want %q", err, want)
		}
	}
}
