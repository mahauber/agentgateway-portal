package chart

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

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
		amount, perEuro, expected string
	}{
		{"0.02", "100000", "units: 2000\n"},
		{"20.5", "10000", "units: 205000\n"},
		{"0.00001", "10000", "not a whole number of budget units"},
		{"1.00015", "10000", "not a whole number of budget units"},
	} {
		t.Run(tt.amount+" at "+tt.perEuro, func(t *testing.T) {
			t.Parallel()

			args := append(append([]string{}, base...), "--set", "keys.unitsPerEuro="+tt.perEuro,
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
