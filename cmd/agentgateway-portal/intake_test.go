package main

import (
	"testing"

	"github.com/mahauber/agentgateway-portal/internal/config"
	"github.com/mahauber/agentgateway-portal/internal/intake"
)

func TestIntakeWarning(t *testing.T) {
	t.Parallel()

	one := []config.Gateway{{Name: "default"}}
	two := []config.Gateway{{Name: "default"}, {Name: "staging"}}
	tokens := config.IntakeAuth{TokenHashesDir: "/run/otlp-tokens"}
	collectors := config.IntakeAuth{Collectors: []intake.Collector{{Name: "relay"}}}

	tests := []struct {
		name   string
		cfg    config.Config
		warned bool
	}{
		{name: "one gateway, unchecked", cfg: config.Config{Gateways: one}},
		{name: "two gateways, unchecked", cfg: config.Config{Gateways: two}, warned: true},
		{name: "two gateways, observed", cfg: config.Config{Gateways: two, IntakeAuth: tokens}, warned: true},
		{name: "two gateways, enforced with tokens", cfg: config.Config{Gateways: two, IntakeAuth: config.IntakeAuth{Enforce: true, TokenHashesDir: tokens.TokenHashesDir}}},
		{name: "two gateways, enforced with collectors", cfg: config.Config{Gateways: two, IntakeAuth: config.IntakeAuth{Enforce: true, Collectors: collectors.Collectors}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := intakeWarning(tt.cfg); (got != "") != tt.warned {
				t.Errorf("intakeWarning() = %q, want a warning: %v", got, tt.warned)
			}
		})
	}
}
