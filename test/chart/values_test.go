package chart

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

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
