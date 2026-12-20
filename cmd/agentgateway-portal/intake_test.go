package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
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

func TestCheckAudience(t *testing.T) {
	t.Parallel()

	kind := func(context.Context) (string, error) { return "https://kubernetes.default.svc.cluster.local", nil }
	eks := func(context.Context) (string, error) { return "https://oidc.example.org/id/abc/", nil }
	down := func(context.Context) (string, error) { return "", errors.New("forbidden") }

	tests := []struct {
		name     string
		audience string
		issuers  map[string]func(context.Context) (string, error)
		refused  string
	}{
		{name: "own audience", audience: "agentgateway-portal", issuers: map[string]func(context.Context) (string, error){"": kind, "staging": eks}},
		{name: "the portal cluster's issuer", audience: "https://kubernetes.default.svc.cluster.local", issuers: map[string]func(context.Context) (string, error){"": kind}, refused: "of the portal"},
		{name: "a remote cluster's issuer", audience: "https://oidc.example.org/id/abc", issuers: map[string]func(context.Context) (string, error){"": kind, "staging": eks}, refused: "of the gateway staging"},
		{name: "issuer not readable", audience: "https://oidc.example.org/id/abc", issuers: map[string]func(context.Context) (string, error){"staging": down}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := checkAudience(t.Context(), tt.audience, tt.issuers, slog.New(slog.DiscardHandler))
			if (err != nil) != (tt.refused != "") || (err != nil && !strings.Contains(err.Error(), tt.refused)) {
				t.Errorf("checkAudience() = %v, want a refusal naming %q", err, tt.refused)
			}
		})
	}
}
