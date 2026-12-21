package keys

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

var testNow = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

func unitService(t *testing.T, opts Options) *Service {
	t.Helper()

	if opts.Namespace == "" {
		opts.Namespace = "keys"
	}

	if opts.MaxMonthlyBudget == 0 {
		opts.MaxMonthlyBudget = 500 * money.PerUnit
	}

	if opts.Now == nil {
		opts.Now = func() time.Time { return testNow }
	}

	s, err := New(nil, nil, opts)
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func validSettings() Settings {
	return Settings{
		Purpose:       "batch summaries",
		CostCenter:    "CC-1001",
		Models:        []string{"low", "medium"},
		MonthlyBudget: 15 * money.PerUnit,
		Expires:       testNow.AddDate(0, 3, 0),
	}
}

func TestValidName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    string
		expected bool
	}{
		{name: "one letter", input: "a", expected: true},
		{name: "with dashes", input: "team-a-batch", expected: true},
		{name: "42 characters", input: strings.Repeat("a", 42), expected: true},
		{name: "43 characters", input: strings.Repeat("a", 43), expected: false},
		{name: "empty", input: "", expected: false},
		{name: "upper case", input: "Team", expected: false},
		{name: "leading dash", input: "-a", expected: false},
		{name: "trailing dash", input: "a-", expected: false},
		{name: "dot", input: "a.b", expected: false},
		{name: "path", input: "../a", expected: false},
		{name: "newline", input: "a\n", expected: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := ValidName(tt.input); got != tt.expected {
				t.Errorf("ValidName(%q) = %v, want %v", tt.input, got, tt.expected)
			}
		})
	}
}

func TestService_checkSettings(t *testing.T) {
	t.Parallel()

	s := unitService(t, Options{})

	tests := []settingsCase{
		{name: "valid", change: func(*Settings) {}},
		{name: "all models", change: func(v *Settings) { v.Models = []string{AllModels} }},
		{name: "limits", change: func(v *Settings) { v.RequestsPerMinute, v.TokensPerMinute = 60, 200_000 }},
		{name: "no purpose", change: func(v *Settings) { v.Purpose = "" }, expected: "purpose is required"},
		{name: "control character in purpose", change: func(v *Settings) { v.Purpose = "a\x00b" }, expected: "control characters"},
		{name: "long purpose", change: func(v *Settings) { v.Purpose = strings.Repeat("ä", 201) }, expected: "at most 200"},
		{name: "no cost center", change: func(v *Settings) { v.CostCenter = "" }, expected: "cost_center"},
		{name: "formula cost center", change: func(v *Settings) { v.CostCenter = "=1+1" }, expected: "cost_center"},
		{name: "no models", change: func(v *Settings) { v.Models = nil }, expected: "models must list"},
		{name: "model twice", change: func(v *Settings) { v.Models = []string{"low", "low"} }, expected: "listed twice"},
		{name: "bad model", change: func(v *Settings) { v.Models = []string{"low medium"} }, expected: "not a valid model"},
		{name: "wildcard pattern", change: func(v *Settings) { v.Models = []string{"gpt-*"} }, expected: "not a valid model"},
		{name: "zero budget", change: func(v *Settings) { v.MonthlyBudget = 0 }, expected: "must be positive"},
		{name: "budget over max", change: func(v *Settings) { v.MonthlyBudget = 500*money.PerUnit + 1 }, expected: "at most 500.00"},
		{name: "budget at max", change: func(v *Settings) { v.MonthlyBudget = 500 * money.PerUnit }},
		{name: "negative limit", change: func(v *Settings) { v.RequestsPerMinute = -1 }, expected: "requests_per_minute"},
		{name: "huge limit", change: func(v *Settings) { v.TokensPerMinute = maxLimit + 1 }, expected: "tokens_per_minute"},
		{name: "soft budget", change: func(v *Settings) { v.BudgetMode = budget.Soft }},
		{name: "throttle", change: func(v *Settings) { v.BudgetMode, v.ThrottleRequestsPerMinute = budget.Throttle, 2 }},
		{name: "throttle without a rate", change: func(v *Settings) { v.BudgetMode = budget.Throttle }, expected: "throttle_requests_per_minute"},
		{
			name: "throttle too fast",
			change: func(v *Settings) {
				v.BudgetMode, v.ThrottleRequestsPerMinute = budget.Throttle, MaxThrottleRequestsPerMinute+1
			},
			expected: "throttle_requests_per_minute",
		},
		{name: "rate without throttle is dropped", change: func(v *Settings) { v.ThrottleRequestsPerMinute = -5 }},
		{name: "unknown budget mode", change: func(v *Settings) { v.BudgetMode = "loose" }, expected: "budget_mode"},
		{name: "rotation interval", change: func(v *Settings) { v.RotationInterval = 90 * day }},
		{name: "negative rotation interval", change: func(v *Settings) { v.RotationInterval = -day }, expected: "rotation_interval_days"},
	}

	checkSettingsCases(t, s, tests)
}

func TestService_checkSettings_owner(t *testing.T) {
	t.Parallel()

	checkSettingsCases(t, unitService(t, Options{}), []settingsCase{
		{name: "no owner", change: func(v *Settings) { v.Owner = identity.Contact{} }},
		{name: "person", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactPerson, Email: "jane@example.org", Name: "Jane"}
		}},
		{name: "group from before the field group", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactGroup, Email: "search-team@example.org"}
		}},
		{name: "group by Keycloak path", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactGroup, Group: "/platform/search-team"}
		}},
		{name: "group by Entra object ID with a contact address", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactGroup, Group: "3f2c8a1e-5b7d-4c0e-9a61-2d4f8b9c0e17", Email: "search@example.org"}
		}},
		{name: "group by AD FS name", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactGroup, Group: `EXAMPLE\Search Team`}
		}},
		{name: "group by e-mail address", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactGroup, Group: "search@example.org"}
		}},
		{name: "group of 256 characters", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactGroup, Group: strings.Repeat("g", 256)}
		}},
		{name: "group of 257 characters", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactGroup, Group: strings.Repeat("g", 257)}
		}, expected: "owner.group must be"},
		{name: "group with a control character", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactGroup, Group: "search\tteam"}
		}, expected: "owner.group must be"},
		{name: "group with space at the end", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactGroup, Group: "search-team "}
		}, expected: "owner.group must be"},
		{name: "group with a contact that is no e-mail address", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactGroup, Group: "search-team", Email: "/platform/search-team"}
		}, expected: "owner.email must be an e-mail address"},
		{name: "group with a subject", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactGroup, Group: "search-team", Subject: "f3a1"}
		}, expected: "takes no subject"},
		{name: "person with a group", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactPerson, Email: "jane@example.org", Group: "search-team"}
		}, expected: "takes no group"},
		{name: "subject with a group", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactSubject, Subject: "f3a1", Issuer: testIssuer, Group: "search-team"}
		}, expected: "takes no email or group"},
		{name: "subject", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactSubject, Subject: "f3a1", Issuer: testIssuer}
		}},
		{name: "unknown owner kind", change: func(v *Settings) { v.Owner = identity.Contact{Kind: "team", Email: "a@example.org"} }, expected: "owner.kind"},
		{name: "group without group or address", change: func(v *Settings) { v.Owner = identity.Contact{Kind: identity.ContactGroup} }, expected: "owner.group is required"},
		{name: "owner address with a name", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactPerson, Email: "Jane <jane@example.org>"}
		}, expected: "owner.email"},
		{name: "person bound to a sign-in", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactPerson, Email: "jane@example.org", Subject: "f3a1", Issuer: testIssuer, BoundAt: testNow}
		}},
		{name: "subject without subject", change: func(v *Settings) { v.Owner = identity.Contact{Kind: identity.ContactSubject, Issuer: testIssuer} }, expected: "owner.subject is required"},
		{name: "subject with an address", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactSubject, Subject: "f3a1", Email: "jane@example.org"}
		}, expected: "takes no email or group"},
		{name: "owner name with control characters", change: func(v *Settings) {
			v.Owner = identity.Contact{Kind: identity.ContactGroup, Email: "a@example.org", Name: "a\nb"}
		}, expected: "owner.name"},
	})
}

type settingsCase struct {
	name     string
	change   func(*Settings)
	expected string
}

func checkSettingsCases(t *testing.T, s *Service, tests []settingsCase) {
	t.Helper()

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			v := validSettings()
			tt.change(&v)

			problems := s.checkSettings(v)
			if tt.expected == "" {
				if len(problems) > 0 {
					t.Fatalf("checkSettings() = %v, want no problems", problems)
				}

				return
			}

			if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, tt.expected) }) {
				t.Fatalf("checkSettings() = %v, want a problem with %q", problems, tt.expected)
			}
		})
	}
}

func TestService_checkMetadata(t *testing.T) {
	t.Parallel()

	s := unitService(t, Options{MetadataNames: []string{"project", "environment"}})

	tests := []struct {
		name     string
		metadata map[string]string
		kept     map[string]string
		expected []string
	}{
		{name: "none"},
		{name: "allowed", metadata: map[string]string{"project": "Search relaunch", "environment": "prod"}},
		{name: "not allowed", metadata: map[string]string{"team": "a"}, expected: []string{`metadata "team" is not allowed`}},
		{name: "kept although no longer allowed", metadata: map[string]string{"team": "a"}, kept: map[string]string{"team": "a"}},
		{name: "changed and no longer allowed", metadata: map[string]string{"team": "b"}, kept: map[string]string{"team": "a"}, expected: []string{`metadata "team" is not allowed`}},
		{name: "empty value", metadata: map[string]string{"project": ""}, expected: []string{"metadata project must be 1 to 128"}},
		{name: "space at the end", metadata: map[string]string{"project": "a "}, expected: []string{"metadata project"}},
		{name: "long value", metadata: map[string]string{"environment": strings.Repeat("ä", 129)}, expected: []string{"metadata environment"}},
		{name: "control character", metadata: map[string]string{"environment": "a\tb"}, expected: []string{"metadata environment"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			problems := s.checkMetadata(tt.metadata, tt.kept)
			if len(problems) != len(tt.expected) {
				t.Fatalf("checkMetadata() = %v, want %d problems", problems, len(tt.expected))
			}

			for i, p := range problems {
				if !strings.Contains(p, tt.expected[i]) {
					t.Errorf("problem %q, want one with %q", p, tt.expected[i])
				}
			}
		})
	}
}

func TestCheckMetadataNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		names    []string
		expected string
	}{
		{name: "none"},
		{name: "valid", names: []string{"project", "application", "environment", "cost_owner_2"}},
		{name: "upper case", names: []string{"Project"}, expected: `"Project" must be`},
		{name: "starts with a digit", names: []string{"2fa"}, expected: `"2fa" must be`},
		{name: "dash", names: []string{"cost-owner"}, expected: `"cost-owner" must be`},
		{name: "33 characters", names: []string{strings.Repeat("a", 33)}, expected: "must be"},
		{name: "a FOCUS tag of the journal", names: []string{"caller_kind"}, expected: `"caller_kind" must be`},
		{name: "twice", names: []string{"project", "project"}, expected: "listed twice"},
		{name: "too many", names: strings.Fields("a b c d e f g h i j k l m n o p q"), expected: "at most 16"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := CheckMetadataNames(tt.names)
			if tt.expected == "" && err != nil || tt.expected != "" && (err == nil || !strings.Contains(err.Error(), tt.expected)) {
				t.Errorf("CheckMetadataNames(%v) = %v, want %q", tt.names, err, tt.expected)
			}
		})
	}

	if _, err := (Options{Namespace: "keys", MetadataNames: []string{"gateway"}}).withDefaults(); err == nil {
		t.Error("options with a reserved metadata name were accepted")
	}
}

func TestService_checkSettings_noBudgetLimit(t *testing.T) {
	t.Parallel()

	s, err := New(nil, nil, Options{Namespace: "keys", Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}

	v := validSettings()
	v.MonthlyBudget = 1_000_000 * money.PerUnit

	if problems := s.checkSettings(v); len(problems) > 0 {
		t.Errorf("checkSettings() = %v, want no problems without a budget limit", problems)
	}

	if b := s.Bounds(); b.MaxMonthlyBudget != 0 {
		t.Errorf("Bounds().MaxMonthlyBudget = %v, want 0", b.MaxMonthlyBudget)
	}
}

func TestService_checkExpires(t *testing.T) {
	t.Parallel()

	s := unitService(t, Options{MaxLifetime: 30 * day})

	tests := []struct {
		name     string
		input    time.Time
		expected bool
	}{
		{name: "tomorrow", input: testNow.Add(day), expected: true},
		{name: "at max lifetime", input: testNow.Add(30 * day), expected: true},
		{name: "after max lifetime", input: testNow.Add(30*day + time.Second), expected: false},
		{name: "now", input: testNow, expected: false},
		{name: "past", input: testNow.Add(-time.Hour), expected: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := len(s.checkExpires(tt.input, testNow)) == 0; got != tt.expected {
				t.Errorf("checkExpires(%s) ok = %v, want %v", tt.input, got, tt.expected)
			}
		})
	}
}

func TestService_checkInterval(t *testing.T) {
	t.Parallel()

	s := unitService(t, Options{RotationIntervals: []time.Duration{30 * day, 90 * day}})

	tests := []struct {
		name     string
		input    time.Duration
		expected bool
	}{
		{name: "none", input: 0, expected: true},
		{name: "offered", input: 90 * day, expected: true},
		{name: "not offered", input: 60 * day, expected: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := len(s.checkInterval(tt.input)) == 0; got != tt.expected {
				t.Errorf("checkInterval(%s) ok = %v, want %v", tt.input, got, tt.expected)
			}
		})
	}
}

func TestService_budgetUnits(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                 string
		unitsPerCurrencyUnit int64
		input                money.Units
		expected             int64
		expectedOK           bool
	}{
		{name: "default", input: 15 * money.PerUnit, expected: 1_500_000, expectedOK: true},
		{name: "default smallest", input: 1, expected: 1, expectedOK: true},
		{name: "cents", unitsPerCurrencyUnit: 100, input: 1_234_000, expected: 1234, expectedOK: true},
		{name: "below a cent", unitsPerCurrencyUnit: 100, input: 1_234_500, expectedOK: false},
		{name: "millionths", unitsPerCurrencyUnit: 1_000_000, input: 3, expected: 30, expectedOK: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := unitService(t, Options{UnitsPerCurrencyUnit: tt.unitsPerCurrencyUnit})

			got, ok := s.budgetUnits(tt.input)
			if ok != tt.expectedOK || (ok && got != tt.expected) {
				t.Fatalf("budgetUnits(%d) = %d, %v; want %d, %v", tt.input, got, ok, tt.expected, tt.expectedOK)
			}

			if ok && s.budgetMoney(got) != tt.input {
				t.Errorf("budgetMoney(%d) = %d, want %d", got, s.budgetMoney(got), tt.input)
			}
		})
	}
}

func TestOptions_withDefaults(t *testing.T) {
	t.Parallel()

	o, err := Options{Namespace: "keys", MaxMonthlyBudget: 1}.withDefaults()
	if err != nil {
		t.Fatal(err)
	}

	if o.SelectorKey != DefaultSelectorKey || o.SelectorValue != "true" || o.MaxLifetime != 8760*time.Hour ||
		o.RemoveAfter != 720*time.Hour || o.AuditRetentionMonths != 13 || o.UnitsPerCurrencyUnit != 100_000 ||
		!slices.Equal(o.RotationOverlaps, []time.Duration{0, day, 7 * day, 14 * day}) {
		t.Errorf("defaults = %+v", o)
	}

	if _, err := (Options{MaxMonthlyBudget: 1}).withDefaults(); err == nil {
		t.Error("options without a namespace were accepted")
	}

	if _, err := (Options{Namespace: "keys"}).withDefaults(); err != nil {
		t.Errorf("options without a budget limit were refused: %v", err)
	}

	if _, err := (Options{Namespace: "keys", MaxMonthlyBudget: -1}).withDefaults(); err == nil {
		t.Error("a negative budget limit was accepted")
	}

	if _, err := (Options{Namespace: "keys", MaxMonthlyBudget: 1, RotationOverlaps: []time.Duration{-day}}).withDefaults(); err == nil {
		t.Error("a negative overlap was accepted")
	}
}

func TestOptions_rotationIntervals(t *testing.T) {
	t.Parallel()

	o, err := Options{Namespace: "keys"}.withDefaults()
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "default intervals", o.RotationIntervals, []time.Duration{30 * day, 90 * day, 180 * day})

	o, err = Options{Namespace: "keys", MaxLifetime: 100 * day}.withDefaults()
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "default intervals within 100 days", o.RotationIntervals, []time.Duration{30 * day, 90 * day})

	if _, err := (Options{Namespace: "keys", MaxLifetime: 60 * day, RotationIntervals: []time.Duration{90 * day}}).withDefaults(); err == nil {
		t.Error("an interval beyond the maximum lifetime was accepted")
	}

	for _, d := range []time.Duration{0, 36 * time.Hour} {
		if _, err := (Options{Namespace: "keys", RotationIntervals: []time.Duration{d}}).withDefaults(); err == nil {
			t.Errorf("a rotation interval of %s was accepted", d)
		}
	}
}

func TestOptions_writeTimeout(t *testing.T) {
	t.Parallel()

	o, err := Options{Namespace: "keys"}.withDefaults()
	if err != nil || o.WriteTimeout != 30*time.Second {
		t.Errorf("default write timeout = %v (%v), want 30s", o.WriteTimeout, err)
	}

	if _, err := (Options{Namespace: "keys", WriteTimeout: -time.Second}).withDefaults(); err == nil {
		t.Error("a negative write timeout was accepted")
	}
}
