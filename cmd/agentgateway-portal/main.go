// Command agentgateway-portal serves the portal for virtual keys and cost data of an agentgateway.
package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/go-logr/logr"
	"github.com/jackc/pgx/v5/pgxpool"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/klog/v2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/cluster"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/mahauber/agentgateway-portal/internal/alerts"
	"github.com/mahauber/agentgateway-portal/internal/alertsapi"
	"github.com/mahauber/agentgateway-portal/internal/auth"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/budgetsapi"
	"github.com/mahauber/agentgateway-portal/internal/callsapi"
	"github.com/mahauber/agentgateway-portal/internal/config"
	"github.com/mahauber/agentgateway-portal/internal/costsapi"
	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/gateway"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/keysapi"
	"github.com/mahauber/agentgateway-portal/internal/kubeconfig"
	"github.com/mahauber/agentgateway-portal/internal/meapi"
	"github.com/mahauber/agentgateway-portal/internal/modelsapi"
	"github.com/mahauber/agentgateway-portal/internal/people"
	"github.com/mahauber/agentgateway-portal/internal/peopleapi"
	"github.com/mahauber/agentgateway-portal/internal/redact"
	"github.com/mahauber/agentgateway-portal/internal/server"
	"github.com/mahauber/agentgateway-portal/internal/usageapi"
)

//go:embed all:dist
var dist embed.FS

const (
	startTimeout    = time.Minute
	outgoingTimeout = 15 * time.Second
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Getenv, os.ReadFile, os.Stderr)

	stop()
	os.Exit(code)
}

func run(ctx context.Context, getenv func(string) string, readFile func(string) ([]byte, error), stderr io.Writer) int {
	cfg, err := config.Load(getenv, readFile)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, redact.Text(err.Error()))

		return 2
	}

	log := newLogger(cfg.LogFormat, stderr)
	ctrl.SetLogger(logr.FromSlogHandler(log.Handler()))
	klog.SetSlogLogger(log)

	if err := serve(ctx, cfg, log); err != nil {
		log.Error("stopped", "error", err)

		return 1
	}

	return 0
}

func newLogger(format string, w io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{ReplaceAttr: redact.ReplaceAttr}
	if format == "text" {
		return slog.New(slog.NewTextHandler(w, opts))
	}

	return slog.New(slog.NewJSONHandler(w, opts))
}

func openDatabase(ctx context.Context, cfg config.Config, log *slog.Logger, timeout time.Duration, migrations ...fs.FS) (*pgxpool.Pool, error) {
	openCtx, cancelOpen := context.WithTimeout(ctx, timeout)
	defer cancelOpen()

	pool, err := journal.Open(openCtx, cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}

	if err := migrate(ctx, pool, cfg.MigrationTimeout, log, migrations); err != nil {
		pool.Close()

		return nil, err
	}

	maintainCtx, cancelMaintain := context.WithTimeout(ctx, timeout)
	defer cancelMaintain()

	done, err := journal.New(pool, cfg.JournalRetention).Maintain(maintainCtx, time.Now())
	if err != nil {
		pool.Close()

		return nil, err
	}

	log.InfoContext(ctx, "database ready", "partitions_created", done.Created, "partitions_dropped", done.Dropped)

	return pool, nil
}

func migrate(ctx context.Context, pool *pgxpool.Pool, timeout time.Duration, log *slog.Logger, migrations []fs.FS) error {
	migrateCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	began := time.Now()

	err := journal.Migrate(migrateCtx, pool, log, migrations...)
	if err == nil {
		err = auth.Migrate(migrateCtx, pool, log)
	}

	switch {
	case err != nil && ctx.Err() == nil && migrateCtx.Err() != nil:
		return fmt.Errorf("migrations did not finish within DATABASE_MIGRATION_TIMEOUT (%s): %w", timeout, err)
	case err != nil:
		return err
	}

	log.InfoContext(ctx, "database migrated", "seconds", journal.Seconds(time.Since(began)))

	return nil
}

func newManager(cfg config.Config) (manager.Manager, error) {
	rest, err := ctrl.GetConfig()
	if err != nil {
		return nil, fmt.Errorf("kubernetes config: %w", err)
	}

	mgr, err := ctrl.NewManager(rest, managerOptions(cfg))
	if err != nil {
		return nil, fmt.Errorf("manager: %w", err)
	}

	return mgr, nil
}

func managerOptions(cfg config.Config) ctrl.Options {
	return ctrl.Options{
		Cache:                         cache.Options{DefaultNamespaces: map[string]cache.Config{cfg.Keys.Namespace: {}}},
		Client:                        uncachedKeys(),
		Metrics:                       metricsserver.Options{BindAddress: "0"},
		LeaderElection:                true,
		LeaderElectionID:              cfg.LeaderElectionID,
		LeaderElectionNamespace:       cfg.Keys.Namespace,
		LeaderElectionReleaseOnCancel: true,
	}
}

func uncachedKeys() client.Options {
	return client.Options{Cache: &client.CacheOptions{DisableFor: []client.Object{&corev1.Secret{}, &corev1.ConfigMap{}}}}
}

func remoteOptions(namespace string) func(*cluster.Options) {
	return func(o *cluster.Options) {
		o.Cache.DefaultNamespaces = map[string]cache.Config{namespace: {}}
		o.Client = uncachedKeys()
	}
}

type probes struct {
	metrics *server.Metrics
	journal *journal.Metrics
	ready   *server.Gate
}

func serve(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	p := probes{metrics: server.NewMetrics(), journal: journal.NewMetrics(), ready: &server.Gate{}}
	probeServer := server.New(cfg.MetricsAddr, server.Probes(p.metrics, p.journal, p.ready.Check), log)

	return whileProbed(ctx, log, probeServer, func(ctx context.Context) error {
		return start(ctx, cfg, log, p)
	})
}

func whileProbed(ctx context.Context, log *slog.Logger, probeServer *http.Server, run func(context.Context) error) error {
	runCtx, stopRun := context.WithCancel(ctx)
	defer stopRun()

	probeCtx, stopProbes := context.WithCancel(context.WithoutCancel(ctx))
	defer stopProbes()

	probesDone := make(chan error, 1)

	go func() {
		err := server.Serve(probeCtx, log, probeServer)
		if err != nil {
			stopRun()
		}

		probesDone <- err
	}()

	err := run(runCtx)

	stopProbes()

	return errors.Join(err, <-probesDone)
}

func start(ctx context.Context, cfg config.Config, log *slog.Logger, p probes) error {
	files, err := fs.Sub(dist, "dist")
	if err != nil {
		return fmt.Errorf("frontend: %w", err)
	}

	pool, err := openDatabase(ctx, cfg, log, startTimeout, focus.Migrations())
	if err != nil {
		return err
	}
	defer pool.Close()

	store := journal.New(pool, cfg.JournalRetention).WithMetrics(p.journal)
	client := &http.Client{Timeout: outgoingTimeout}

	discoverCtx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()

	sessions := auth.NewSessions(pool, nil)

	signIn, err := auth.New(discoverCtx, auth.Options{
		Issuer: cfg.OIDC.Issuer, ClientID: cfg.OIDC.ClientID, ClientSecret: cfg.OIDC.ClientSecret,
		RedirectURL: cfg.OIDC.RedirectURL, Scopes: cfg.OIDC.Scopes, AdminClaim: cfg.OIDC.AdminClaim,
		AdminValue: cfg.OIDC.AdminValue, Roles: cfg.OIDC.Roles, NameClaim: cfg.OIDC.NameClaim, GroupsClaim: cfg.OIDC.GroupsClaim, PersonClaim: cfg.OIDC.PersonClaim,
		EmailVerifiedClaim: cfg.OIDC.EmailVerifiedClaim, TrustUnverifiedEmail: cfg.OIDC.TrustUnverifiedEmail,
		BearerAudience: cfg.OIDC.BearerAudience, PublicURL: cfg.PublicURL, SessionMaxAge: cfg.SessionMaxAge,
		CookieSecure: cfg.CookieSecure, HTTP: client,
	}, sessions, log)
	if err != nil {
		return err
	}

	mgr, err := newManager(cfg)
	if err != nil {
		return err
	}

	gateways, clusters, err := newGateways(mgr, cfg.Gateways, ownerSignIns(cfg.OIDC, sessions), log)
	if err != nil {
		return err
	}

	exporter, err := focus.New(pool, cfg.FOCUS)
	if err != nil {
		return err
	}

	budgetLog := budgets.NewAuditLog(pool)
	requests := budgets.NewRequests(pool)

	budgetGateways, err := newBudgets(mgr, cfg, gateways, store, budgetLog, requests, budgets.NewCarryOvers(pool), log)
	if err != nil {
		return err
	}

	notifier := newNotifier(cfg, gateways, budgetGateways, store, alerts.NewStore(pool), log).
		WithRequests(budgets.Feed{Requests: requests, Usages: usagesOf(budgetGateways)})
	held := newPeople(cfg, pool, gateways, budgetGateways, log)

	peopleLog := log.With("component", "people")

	if err := addRunnables(mgr, maintenance(store, log), notifier,
		&people.Retention{Service: held, Months: cfg.Keys.AuditRetentionMonths, Interval: time.Hour, Logger: peopleLog},
		&people.Eraser{Service: held, Interval: erasureInterval, Logger: peopleLog}); err != nil {
		return err
	}

	p.metrics.MustRegister(notifier.Metrics(), people.NewCollector(held))

	keyDeps := keysapi.Deps{
		Gateways: gateways, Usage: store, Log: log, DefaultMonthlyBudget: cfg.DefaultMonthlyBudget,
		DefaultThrottleRequestsPerMinute: cfg.DefaultThrottleRequestsPerMinute, BudgetWarnings: cfg.BudgetWarnings,
		AlertBudgetThresholds: cfg.Alerts.Rules.BudgetThresholds, BudgetAudit: budgetLog, UnitsPerCurrencyUnit: cfg.Keys.UnitsPerCurrencyUnit,
		IntakeWarning: intakeWarning(cfg), BudgetGateways: budgetNames(budgetGateways), Credits: requests,
	}
	p.metrics.MustRegister(keysapi.NewWarningCollector(keyDeps), keysapi.NewRotationCollector(keyDeps))

	budgetsAPI := budgetsapi.New(budgetGateways, gatewayNames(gateways), budgetLog, log).
		WithAlerts(cfg.Alerts.AdminChannel, cfg.Alerts.Rules.BudgetThresholds).WithRequests(requests)

	routes := apis{
		keys:    keyDeps,
		costs:   costsapi.New(store, exporter, p.journal, log),
		calls:   callsapi.New(store, cfg.Calls, log),
		models:  modelsapi.New(store, modelGateways(gateways), log),
		alerts:  alertsapi.New(notifier, log),
		mine:    meapi.New(store, ownGateways(gateways, cfg.Gateways), usagesOf(budgetGateways), log).WithRequests(requests),
		usage:   usageapi.New(store, usageGateways(gateways), usagesOf(budgetGateways), log),
		budgets: budgetsAPI,
		people:  peopleapi.New(held, log),
	}

	ui := server.Handler(server.Options{
		PublicURL: cfg.PublicURL, FormOrigin: signIn.LogoutOrigin(), HSTSMaxAge: cfg.HSTSMaxAge, Currency: cfg.Currency,
		Log: log, Metrics: p.metrics,
	}, signIn, routes.register, server.SPA(files))
	mapping := journal.DefaultMapping()
	mapping.MetadataNames = cfg.Keys.MetadataNames

	ingest, err := intakeHandler(ctx, mgr, cfg, clusters, journal.NewIngest(store, mapping, p.journal, log, cfg.JournalIntake), p.metrics, log)
	if err != nil {
		return err
	}

	if keyDeps.IntakeWarning != "" {
		log.WarnContext(ctx, "OTLP intake does not check senders", "gateways", len(cfg.Gateways), "detail", keyDeps.IntakeWarning)
	}

	otlp := server.OTLP(ingest, log)

	p.ready.Open(store.Ping, func(ctx context.Context) error {
		if !mgr.GetCache().WaitForCacheSync(ctx) {
			return errors.New("kubernetes cache not synced")
		}

		return nil
	})

	return runUntilStopped(ctx, mgr, log, server.New(cfg.HTTPAddr, ui, log), server.New(cfg.OTLPAddr, otlp, log))
}

func addRunnables(mgr manager.Manager, list ...manager.Runnable) error {
	for _, r := range list {
		if err := mgr.Add(r); err != nil {
			return fmt.Errorf("manager: %w", err)
		}
	}

	return nil
}

func maintenance(store *journal.Store, log *slog.Logger) manager.Runnable {
	return manager.RunnableFunc(func(ctx context.Context) error {
		store.KeepMaintained(ctx, log)

		return nil
	})
}

type apis struct {
	keys    keysapi.Deps
	costs   *costsapi.API
	calls   *callsapi.API
	models  *modelsapi.API
	alerts  *alertsapi.API
	mine    *meapi.API
	usage   *usageapi.API
	budgets *budgetsapi.API
	people  *peopleapi.API
}

func (a apis) register(mux *http.ServeMux) {
	keysapi.Register(mux, a.keys)
	a.costs.Register(mux)
	a.calls.Register(mux)
	a.models.Register(mux)
	a.alerts.Register(mux)
	a.mine.Register(mux)
	a.usage.Register(mux)
	a.budgets.Register(mux)
	a.people.Register(mux)
}

func newPeople(cfg config.Config, pool *pgxpool.Pool, gateways []keysapi.Gateway, budgetGateways []budgetsapi.Gateway,
	log *slog.Logger,
) *people.Service {
	keyGateways := make([]people.Gateway, 0, len(gateways))
	for _, g := range gateways {
		keyGateways = append(keyGateways, people.Gateway{Name: g.Name, Keys: g.Keys})
	}

	amounts := make([]people.BudgetGateway, 0, len(budgetGateways))
	for _, g := range budgetGateways {
		amounts = append(amounts, people.BudgetGateway{Usage: g.Usage, Amounts: g.Store})
	}

	return people.New(pool, keyGateways, amounts, cfg.Currency, log.With("component", "people"))
}

const (
	budgetSyncInterval = 15 * time.Second
	erasureInterval    = 15 * time.Second
)

func newBudgets(mgr manager.Manager, cfg config.Config, gateways []keysapi.Gateway, j *journal.Store, audit *budgets.AuditLog,
	requests *budgets.Requests, carryOvers *budgets.CarryOvers, log *slog.Logger,
) ([]budgetsapi.Gateway, error) {
	out := make([]budgetsapi.Gateway, 0, len(cfg.Budgets))

	for _, s := range cfg.Budgets {
		var keySvc budgetsapi.KeyReader

		for _, g := range gateways {
			if g.Name == s.Gateway {
				keySvc = g.Keys
			}
		}

		store := budgets.NewStore(s, mgr.GetAPIReader(), mgr.GetClient())
		syncer := &budgets.Syncer{
			Settings: s, Store: store, Log: audit, Policies: mgr.GetAPIReader(), Reader: mgr.GetAPIReader(),
			Writer: mgr.GetClient(), Logger: log.With("component", "budgets", "gateway", s.Gateway),
			Interval: budgetSyncInterval, Now: time.Now,
		}

		if err := mgr.Add(syncer); err != nil {
			return nil, fmt.Errorf("manager: %w", err)
		}

		u := budgets.NewUsage(s, mgr.GetAPIReader(), mgr.GetAPIReader(), j, nil).WithCarryOvers(carryOvers, nil)
		carrier := &budgets.Carrier{
			Usage: u, Journal: j, Ledger: carryOvers, Interval: budgetSyncInterval, Timeout: budgetsapi.WriteTimeout,
			After: 2 * budgetsapi.WriteTimeout, Logger: log.With("component", "budgets", "gateway", s.Gateway),
		}

		if err := mgr.Add(carrier); err != nil {
			return nil, fmt.Errorf("manager: %w", err)
		}

		out = append(out, budgetsapi.Gateway{Name: s.Gateway, Store: store, Usage: u, Keys: keySvc})
	}

	sweeper := &budgets.RaiseSweeper{
		Requests: requests, After: 2 * budgetsapi.WriteTimeout, Interval: time.Minute, Now: time.Now,
		Logger: log.With("component", "budgets"),
	}
	if err := mgr.Add(sweeper); err != nil {
		return nil, fmt.Errorf("manager: %w", err)
	}

	retention := &budgets.Retention{
		Requests: requests, Months: cfg.Keys.AuditRetentionMonths, Interval: time.Hour, Now: time.Now,
		Logger: log.With("component", "budgets"),
	}
	if err := mgr.Add(retention); err != nil {
		return nil, fmt.Errorf("manager: %w", err)
	}

	return out, nil
}

func budgetNames(list []budgetsapi.Gateway) []string {
	out := make([]string, 0, len(list))
	for _, g := range list {
		out = append(out, g.Name)
	}

	return out
}

func usagesOf(list []budgetsapi.Gateway) []*budgets.Usage {
	out := make([]*budgets.Usage, 0, len(list))
	for _, g := range list {
		out = append(out, g.Usage)
	}

	return out
}

func gatewayNames(list []keysapi.Gateway) []string {
	out := make([]string, 0, len(list))
	for _, g := range list {
		out = append(out, g.Name)
	}

	return out
}

func ownerSignIns(oidc config.OIDC, sessions *auth.Sessions) keys.SignIns {
	if oidc.TrustUnverifiedEmail {
		return nil
	}

	return func(ctx context.Context) ([]identity.SignIn, error) {
		return sessions.SignedIn(ctx, oidc.Issuer)
	}
}

func ownGateways(list []keysapi.Gateway, conf []config.Gateway) []meapi.Gateway {
	out := make([]meapi.Gateway, 0, len(list))
	for i, g := range list {
		out = append(out, meapi.Gateway{Name: g.Name, BaseURL: conf[i].Check.BaseURL, Keys: g.Keys})
	}

	return out
}

func newGateways(mgr manager.Manager, list []config.Gateway, signIns keys.SignIns, log *slog.Logger) ([]keysapi.Gateway, map[string]kubeCluster, error) {
	out := make([]keysapi.Gateway, 0, len(list))
	clusters := map[string]kubeCluster{"": {client: mgr.GetClient(), config: mgr.GetConfig()}}

	for _, g := range list {
		c, r, rc, err := clusterOf(mgr, g)
		if err != nil {
			return nil, nil, fmt.Errorf("gateway %s: %w", g.Name, err)
		}

		if g.Kubeconfig != "" {
			clusters[g.Name] = kubeCluster{client: c, config: rc}
		}

		keySvc, err := keys.New(c, r, g.Keys)
		if err != nil {
			return nil, nil, fmt.Errorf("gateway %s: %w", g.Name, err)
		}

		checker, err := gateway.New(r, g.Check)
		if err != nil {
			return nil, nil, fmt.Errorf("gateway %s: %w", g.Name, err)
		}

		if err := mgr.Add(keys.NewCleaner(keySvc, signIns, log.With("gateway", g.Name))); err != nil {
			return nil, nil, fmt.Errorf("manager: %w", err)
		}

		out = append(out, keysapi.Gateway{Name: g.Name, DisplayName: g.DisplayName, Keys: keySvc, Checker: checker})
	}

	return out, clusters, nil
}

func modelGateways(gateways []keysapi.Gateway) []modelsapi.Gateway {
	list := make([]modelsapi.Gateway, 0, len(gateways))
	for _, g := range gateways {
		list = append(list, modelsapi.Gateway{Name: g.Name, Models: g.Checker})
	}

	return list
}

func usageGateways(gateways []keysapi.Gateway) []usageapi.Gateway {
	list := make([]usageapi.Gateway, 0, len(gateways))
	for _, g := range gateways {
		list = append(list, usageapi.Gateway{Name: g.Name, Keys: g.Keys})
	}

	return list
}

func newNotifier(cfg config.Config, gateways []keysapi.Gateway, budgetGateways []budgetsapi.Gateway, u *journal.Store,
	ledger *alerts.Store, log *slog.Logger,
) *alerts.Notifier {
	list := make([]alerts.Gateway, 0, len(gateways))
	for _, g := range gateways {
		a := alerts.Gateway{Name: g.Name, Keys: g.Keys}
		if i := slices.IndexFunc(budgetGateways, func(b budgetsapi.Gateway) bool { return b.Name == g.Name }); i >= 0 {
			a.Budgets = budgetGateways[i].Usage
		}

		list = append(list, a)
	}

	client := &http.Client{Timeout: outgoingTimeout, CheckRedirect: alerts.NoRedirects}
	sender := alerts.NewSender(client, cfg.PublicURL.String())

	return alerts.NewNotifier(list, u, ledger, sender, cfg.Alerts, log.With("component", "alerts"))
}

func clusterOf(mgr manager.Manager, g config.Gateway) (client.Client, client.Reader, *rest.Config, error) {
	if g.Kubeconfig == "" {
		return mgr.GetClient(), mgr.GetAPIReader(), mgr.GetConfig(), nil
	}

	rc, err := kubeconfig.Load(g.Kubeconfig)
	if err != nil {
		return nil, nil, nil, err
	}

	remote, err := cluster.New(rc, remoteOptions(g.Keys.Namespace))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("cluster: %w", err)
	}

	if err := mgr.Add(remote); err != nil {
		return nil, nil, nil, fmt.Errorf("manager: %w", err)
	}

	return remote.GetClient(), remote.GetAPIReader(), rc, nil
}

func runUntilStopped(ctx context.Context, mgr manager.Manager, log *slog.Logger, servers ...*http.Server) error {
	serveCtx, stopServing := context.WithCancel(ctx)
	defer stopServing()

	mgrCtx, stopManager := context.WithCancel(context.WithoutCancel(ctx))
	defer stopManager()

	mgrDone := make(chan error, 1)

	go func() {
		err := mgr.Start(mgrCtx)
		if err != nil {
			stopServing()
		}

		mgrDone <- err
	}()

	serveErr := server.Serve(serveCtx, log, servers...)

	stopManager()

	if err := <-mgrDone; err != nil {
		return errors.Join(serveErr, fmt.Errorf("manager: %w", err))
	}

	return serveErr
}
