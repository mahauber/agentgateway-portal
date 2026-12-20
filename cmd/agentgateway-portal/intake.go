package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	authenticationv1 "k8s.io/api/authentication/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/mahauber/agentgateway-portal/internal/config"
	"github.com/mahauber/agentgateway-portal/internal/intake"
	"github.com/mahauber/agentgateway-portal/internal/server"
)

const intakeUnchecked = "the OTLP intake does not check who sends: anything that reaches its port can write model calls for every gateway (journal.intake.auth in the chart, docs/gateway.md)"

func intakeWarning(cfg config.Config) string {
	if cfg.IntakeAuth.Enforce || len(cfg.Gateways) < 2 {
		return ""
	}

	return intakeUnchecked
}

func intakeHandler(mgr manager.Manager, cfg config.Config, clusters map[string]client.Client, ingest http.Handler, metrics *server.Metrics, log *slog.Logger) (http.Handler, error) {
	a := cfg.IntakeAuth
	if !a.Checked() {
		return ingest, nil
	}

	log = log.With("component", "intake")

	var tokens *intake.Tokens

	if a.TokenHashesDir != "" {
		names := make([]string, 0, len(cfg.Gateways))
		for _, g := range cfg.Gateways {
			names = append(names, g.Name)
		}

		t, err := intake.LoadTokens(a.TokenHashesDir, names, log)
		if err != nil {
			return nil, err
		}

		if err := mgr.Add(t); err != nil {
			return nil, fmt.Errorf("manager: %w", err)
		}

		tokens = t
	}

	var accounts *intake.ServiceAccounts

	if len(a.Collectors) > 0 {
		reviewers := map[string]intake.Reviewer{}
		for _, c := range a.Collectors {
			reviewers[c.Cluster] = reviewer(clusters[c.Cluster])
		}

		s, err := intake.NewServiceAccounts(a.Audience, a.Collectors, reviewers)
		if err != nil {
			return nil, err
		}

		accounts = s
	}

	guard := intake.NewGuard(tokens, accounts, a.Enforce, log)
	metrics.MustRegister(guard)

	return guard.Wrap(ingest), nil
}

func reviewer(c client.Client) intake.Reviewer {
	return func(ctx context.Context, review *authenticationv1.TokenReview) error {
		return c.Create(ctx, review)
	}
}
