package config

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/alerts"
	"github.com/mahauber/agentgateway-portal/internal/budget"
)

func TestLoad_alertDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := load(t, minimal())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	a := cfg.Alerts
	if len(a.Channels) != 0 || a.AdminChannel != "" || !equal(a.Rules.BudgetThresholds, budget.Thresholds{80, 100}) ||
		a.Rules.ExpiryWithin != 7*day || a.Rules.OverlapEndingWithin != day || !a.Rules.RotationDue ||
		a.RetentionMonths != 13 || len(cfg.Keys.AlertChannels) != 0 {
		t.Errorf("alerts = %+v, key channels %v", a, cfg.Keys.AlertChannels)
	}
}

func TestLoad_alerts(t *testing.T) {
	t.Parallel()

	cfg, err := load(t, with(map[string]string{
		"ALERT_CHANNELS_FILE": "/run/channels.json", "ALERT_ADMIN_CHANNEL": "ops", "ALERT_BUDGET_THRESHOLDS": "50,90,100",
		"ALERT_EXPIRY_DAYS": "14", "ALERT_ROTATION_OVERLAP_ENDING_DAYS": "0", "GATEWAYS_FILE": "/run/gateways.json",
		"ALERT_ROTATION_DUE": "false", "ALERT_RETENTION_MONTHS": "24",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := []alerts.Channel{
		{Name: "team", Type: alerts.Slack, URLFile: "/run/alerts/team/url"},
		{Name: "ops", Type: alerts.Teams, URLFile: "/run/alerts/team/url"},
		{Name: "hook", Type: alerts.Webhook, URLFile: "/run/alerts/hook/url", SigningKeyFile: "/run/alerts/hook/key"},
		{
			Name: "mail", Type: alerts.Email, Host: "smtp.example.org", Port: 587, From: "portal@example.org",
			To: []string{"team@example.org", "oncall@example.org"}, TLS: alerts.TLSStartTLS,
			UsernameFile: "/run/alerts/mail/user", PasswordFile: "/run/alerts/mail/code",
		},
	}
	if !reflect.DeepEqual(cfg.Alerts.Channels, want) {
		t.Errorf("channels = %+v, want %+v", cfg.Alerts.Channels, want)
	}

	r := cfg.Alerts.Rules
	if cfg.Alerts.AdminChannel != "ops" || !equal(r.BudgetThresholds, budget.Thresholds{50, 90, 100}) || r.ExpiryWithin != 14*day || r.OverlapEndingWithin != time.Duration(0) ||
		r.RotationDue || cfg.Alerts.RetentionMonths != 24 {
		t.Errorf("alerts = %+v", cfg.Alerts)
	}

	for _, g := range cfg.Gateways {
		if !equal(g.Keys.AlertChannels, []string{"team", "hook", "mail"}) {
			t.Errorf("gateway %s offers %v, want every channel but the admin channel", g.Name, g.Keys.AlertChannels)
		}
	}
}

func TestLoad_rejectsAlerts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		values   map[string]string
		expected []string
	}{
		{"missing file", map[string]string{"ALERT_CHANNELS_FILE": "/run/nope.json"}, []string{"ALERT_CHANNELS_FILE: cannot read the file it names"}},
		{"not a list", map[string]string{"ALERT_CHANNELS_FILE": "/run/db/url"}, []string{"ALERT_CHANNELS_FILE: must hold a JSON list of channels"}},
		{"bad entries", map[string]string{"ALERT_CHANNELS_FILE": "/run/channels-bad.json"}, []string{
			"ALERT_CHANNELS_FILE: channel 1: name must be 1 to 32 characters",
			"ALERT_CHANNELS_FILE: channel 1: host must be set",
			"ALERT_CHANNELS_FILE: channel 1: port must be from 1 to 65535",
			"ALERT_CHANNELS_FILE: channel 1: from must be an e-mail address",
			"ALERT_CHANNELS_FILE: channel 1: to must list at least one e-mail address",
			"ALERT_CHANNELS_FILE: channel 1: urlFile is for the types webhook, slack and teams only",
			"ALERT_CHANNELS_FILE: channel 2: the file of urlFile must hold an absolute http or https URL",
			"ALERT_CHANNELS_FILE: channel 2: signingKeyFile must be an absolute path",
			"ALERT_CHANNELS_FILE: channel 3: cannot read the file of urlFile",
			"ALERT_CHANNELS_FILE: channel 3: signingKeyFile is for the type webhook only",
			"ALERT_CHANNELS_FILE: channel 4: the file of urlFile is empty",
			`ALERT_CHANNELS_FILE: channel 4: name "slack" is taken`,
			"ALERT_CHANNELS_FILE: channel 5: type must be one of [webhook slack teams email]",
			"ALERT_CHANNELS_FILE: channel 6: port must be from 1 to 65535",
			"ALERT_CHANNELS_FILE: channel 6: from must be an e-mail address",
			"ALERT_CHANNELS_FILE: channel 6: to must list at least one e-mail address",
			"ALERT_CHANNELS_FILE: channel 6: tls must be starttls or implicit",
			"ALERT_CHANNELS_FILE: channel 6: usernameFile and passwordFile must be set together",
			"ALERT_CHANNELS_FILE: channel 7: port must be from 1 to 65535",
			"ALERT_CHANNELS_FILE: channel 7: to[0] must be an e-mail address",
			"ALERT_CHANNELS_FILE: channel 7: cannot read the file of passwordFile",
			"ALERT_CHANNELS_FILE: channel 8: the file of usernameFile is empty",
		}},
		{"admin channel", map[string]string{"ALERT_CHANNELS_FILE": "/run/channels.json", "ALERT_ADMIN_CHANNEL": "nope"}, []string{"ALERT_ADMIN_CHANNEL: must name a channel"}},
		{"admin without channels", map[string]string{"ALERT_ADMIN_CHANNEL": "ops"}, []string{"ALERT_ADMIN_CHANNEL: must name a channel"}},
		{"thresholds", map[string]string{"ALERT_BUDGET_THRESHOLDS": "100,80"}, []string{"ALERT_BUDGET_THRESHOLDS: thresholds must ascend"}},
		{"too many thresholds", map[string]string{"ALERT_BUDGET_THRESHOLDS": "1,2,3,4,5,6,7,8,9,10,11"}, []string{"ALERT_BUDGET_THRESHOLDS: must list at most 10 thresholds"}},
		{"days", map[string]string{"ALERT_EXPIRY_DAYS": "-1", "ALERT_ROTATION_OVERLAP_ENDING_DAYS": "x"}, []string{
			"ALERT_EXPIRY_DAYS: must be a whole number from 0 to 3650",
			"ALERT_ROTATION_OVERLAP_ENDING_DAYS: must be a whole number from 0 to 3650",
		}},
		{"rotation due and retention", map[string]string{"ALERT_ROTATION_DUE": "sometimes", "ALERT_RETENTION_MONTHS": "0"}, []string{
			"ALERT_ROTATION_DUE: must be true or false",
			"ALERT_RETENTION_MONTHS: must be a whole number from 1 to 1200",
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := load(t, with(tt.values))
			for _, e := range tt.expected {
				if err == nil || !strings.Contains(err.Error(), e) {
					t.Errorf("Load() = %v, want an error with %q", err, e)
				}
			}

			if err != nil && strings.Contains(err.Error(), "signing-key") {
				t.Errorf("Load() = %v shows a signing key", err)
			}
		})
	}
}
