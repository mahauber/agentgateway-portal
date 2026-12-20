package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/mahauber/agentgateway-portal/internal/config"
	"github.com/mahauber/agentgateway-portal/internal/intake"
	"github.com/mahauber/agentgateway-portal/internal/server"
)

const issuerTimeout = 10 * time.Second

type kubeCluster struct {
	client client.Client
	config *rest.Config
}

const intakeUnchecked = "the OTLP intake does not check who sends: anything that reaches its port can write model calls for every gateway (journal.intake.auth in the chart, docs/gateway.md)"

func intakeWarning(cfg config.Config) string {
	if cfg.IntakeAuth.Enforce || len(cfg.Gateways) < 2 {
		return ""
	}

	return intakeUnchecked
}

func intakeHandler(ctx context.Context, mgr manager.Manager, cfg config.Config, clusters map[string]kubeCluster, ingest http.Handler, metrics *server.Metrics, log *slog.Logger) (http.Handler, error) {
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
		issuers := map[string]func(context.Context) (string, error){}

		for _, c := range a.Collectors {
			reviewers[c.Cluster] = reviewer(clusters[c.Cluster].client)
			issuers[c.Cluster] = issuer(clusters[c.Cluster].config)
		}

		if err := checkAudience(ctx, a.Audience, issuers, issuerTimeout, log); err != nil {
			return nil, err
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

func checkAudience(ctx context.Context, audience string, issuers map[string]func(context.Context) (string, error), timeout time.Duration, log *slog.Logger) error {
	clusters := slices.Sorted(maps.Keys(issuers))
	found := make([]string, len(clusters))
	errs := make([]error, len(clusters))

	var wg sync.WaitGroup

	for i, cluster := range clusters {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()

			found[i], errs[i] = issuers[cluster](ctx)
		})
	}

	wg.Wait()

	for i, cluster := range clusters {
		name := clusterLabel(cluster)

		iss, err := found[i], errs[i]
		if err != nil {
			log.WarnContext(ctx, "OTLP_TOKEN_AUDIENCE not compared with the cluster's issuer", "cluster", name, "error", err)

			continue
		}

		if strings.TrimSuffix(iss, "/") == strings.TrimSuffix(audience, "/") {
			return fmt.Errorf("OTLP_TOKEN_AUDIENCE is the service account issuer of the cluster %s, an audience of its API server; choose one of this installation's own", name)
		}
	}

	return nil
}

func clusterLabel(cluster string) string {
	if cluster == "" {
		return "of the portal"
	}

	return "of the gateway " + cluster
}

func issuer(rc *rest.Config) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		d, err := discovery.NewDiscoveryClientForConfig(rc)
		if err != nil {
			return "", fmt.Errorf("discovery client: %w", err)
		}

		b, err := d.RESTClient().Get().AbsPath("/.well-known/openid-configuration").DoRaw(ctx)
		if err != nil {
			return "", fmt.Errorf("openid configuration: %w", err)
		}

		var doc struct {
			Issuer string `json:"issuer"`
		}

		if err := json.Unmarshal(b, &doc); err != nil || doc.Issuer == "" {
			return "", errors.New("openid configuration: no issuer")
		}

		return doc.Issuer, nil
	}
}

func reviewer(c client.Client) intake.Reviewer {
	return func(ctx context.Context, review *authenticationv1.TokenReview) error {
		return c.Create(ctx, review)
	}
}
