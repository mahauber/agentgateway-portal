// Command e2e-real runs the Playwright tests of frontend/e2e-real against the real portal binary:
// it starts an API server with envtest, a test OpenID provider and the binary on free ports of
// 127.0.0.1, seeds the cluster and, over OTLP, the journal, runs the tests and stops everything.
// It needs TEST_DATABASE_URL, an empty Postgres database, and the envtest binaries in
// KUBEBUILDER_ASSETS. It is not part of the portal's image.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/go-logr/logr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/mahauber/agentgateway-portal/internal/oidctest"
)

const (
	keysNamespace    = "ai-keys"
	gatewayNamespace = "ai-gateway"
	bearerAudience   = "agentgateway-portal-api"
)

func main() {
	os.Exit(run())
}

func run() int {
	binary := flag.String("binary", "bin/agentgateway-portal", "the portal binary")
	crds := flag.String("crds", "internal/gateway/testdata/crds", "the folder of the agentgateway CRDs")
	frontend := flag.String("frontend", "frontend", "the frontend folder with playwright.real.config.ts")

	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	ctrl.SetLogger(logr.Discard())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	code, err := runTests(ctx, log, *binary, *crds, *frontend)
	if err != nil {
		log.Error("e2e-real", "error", err)

		return 1
	}

	return code
}

func runTests(ctx context.Context, log *slog.Logger, binary, crds, frontend string) (int, error) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" || os.Getenv("KUBEBUILDER_ASSETS") == "" {
		return 0, errors.New("TEST_DATABASE_URL and KUBEBUILDER_ASSETS must be set; run mise run test:e2e-real")
	}

	tmp, err := os.MkdirTemp("", "agp-e2e-")
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	kubeconfig, stopCluster, err := startCluster(ctx, crds, tmp)
	if err != nil {
		return 0, err
	}
	defer stopCluster()

	issuerListener, err := listen(ctx)
	if err != nil {
		return 0, err
	}

	addrs, err := freeAddrs(ctx, 3)
	if err != nil {
		return 0, err
	}

	portalURL := "http://" + addrs[0]

	issuer := oidctest.Start(issuerListener, oidctest.Client{
		RedirectURIs:           []string{portalURL + "/auth/callback"},
		PostLogoutRedirectURIs: []string{portalURL + "/"},
	})
	defer issuer.Close()

	p, err := startPortal(ctx, binary, tmp, kubeconfig, issuer.URL(), dbURL, addrs)
	if err != nil {
		return 0, err
	}
	defer p.stop(log)

	if err := seedJournal(ctx, p.otlpURL, time.Now().UTC()); err != nil {
		return 0, err
	}

	log.Info("portal ready", "url", p.url, "issuer", issuer.URL())

	cmd := exec.CommandContext(ctx, "npx", "playwright", "test", "--config", "playwright.real.config.ts")
	cmd.Dir = frontend
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr

	cmd.Env = append(os.Environ(),
		"PORTAL_URL="+p.url,
		"ISSUER_URL="+issuer.URL(),
		"E2E_BEARER_TOKEN="+issuer.AccessToken("admin1", bearerAudience, time.Hour),
		"E2E_EMPLOYEE_TOKEN="+issuer.AccessToken("employee1", bearerAudience, time.Hour),
		"E2E_READER_TOKEN="+issuer.AccessToken("reader1", bearerAudience, time.Hour),
		"E2E_COST_READER_TOKEN="+issuer.AccessToken("costreader1", bearerAudience, time.Hour),
	)

	if err := cmd.Run(); err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			p.dumpLog()

			return exit.ExitCode(), nil
		}

		return 0, fmt.Errorf("playwright: %w", err)
	}

	if len(issuer.Logouts()) == 0 {
		return 1, errors.New("the sign-out never reached the provider's end-session endpoint")
	}

	return 0, nil
}

func listen(ctx context.Context) (net.Listener, error) {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}

	return ln, nil
}

func freeAddr(ctx context.Context) (string, error) {
	ln, err := listen(ctx)
	if err != nil {
		return "", err
	}

	addr := ln.Addr().String()

	return addr, ln.Close()
}

func freeAddrs(ctx context.Context, n int) ([]string, error) {
	addrs := make([]string, n)
	for i := range addrs {
		a, err := freeAddr(ctx)
		if err != nil {
			return nil, err
		}

		addrs[i] = a
	}

	return addrs, nil
}

func startCluster(ctx context.Context, crds, tmp string) (string, func(), error) {
	env := &envtest.Environment{CRDDirectoryPaths: []string{crds}, ErrorIfCRDPathMissing: true}

	cfg, err := env.Start()
	if err != nil {
		return "", nil, fmt.Errorf("envtest: %w", err)
	}

	stop := func() { _ = env.Stop() }

	user, err := env.AddUser(envtest.User{Name: "agentgateway-portal", Groups: []string{"system:masters"}}, nil)
	if err != nil {
		stop()

		return "", nil, fmt.Errorf("envtest user: %w", err)
	}

	kc, err := user.KubeConfig()
	if err != nil {
		stop()

		return "", nil, fmt.Errorf("kubeconfig: %w", err)
	}

	path := filepath.Join(tmp, "kubeconfig")
	if err := os.WriteFile(path, kc, 0o600); err != nil {
		stop()

		return "", nil, err
	}

	c, err := client.New(cfg, client.Options{})
	if err != nil {
		stop()

		return "", nil, err
	}

	if err := seedCluster(ctx, c); err != nil {
		stop()

		return "", nil, err
	}

	return path, stop, nil
}

type portal struct {
	cmd     *exec.Cmd
	url     string
	otlpURL string
	logPath string
	exited  chan struct{}
	waitErr error
}

func startPortal(ctx context.Context, binary, tmp, kubeconfig, issuer, dbURL string, addrs []string) (*portal, error) {
	files := map[string]string{"db-url": dbURL, "oidc-secret": oidctest.ClientSecret}
	for name, v := range files {
		if err := os.WriteFile(filepath.Join(tmp, name), []byte(v), 0o600); err != nil {
			return nil, err
		}
	}

	p := &portal{url: "http://" + addrs[0], otlpURL: "http://" + addrs[1] + "/v1/logs", logPath: filepath.Join(tmp, "portal.log"), exited: make(chan struct{})}

	out, err := os.Create(p.logPath)
	if err != nil {
		return nil, err
	}

	p.cmd = exec.CommandContext(ctx, binary)
	p.cmd.Stdout, p.cmd.Stderr = out, out
	p.cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + tmp,
		"KUBECONFIG=" + kubeconfig,
		"LOG_FORMAT=text",
		"LISTEN_ADDR=" + addrs[0],
		"OTLP_LISTEN_ADDR=" + addrs[1],
		"METRICS_LISTEN_ADDR=" + addrs[2],
		"DATABASE_URL_FILE=" + filepath.Join(tmp, "db-url"),
		"PORTAL_URL=" + p.url,
		"OIDC_ISSUER=" + issuer,
		"OIDC_CLIENT_ID=" + oidctest.ClientID,
		"OIDC_CLIENT_SECRET_FILE=" + filepath.Join(tmp, "oidc-secret"),
		"OIDC_ADMIN_CLAIM=realm_access.roles",
		"OIDC_ADMIN_VALUE=" + oidctest.AdminRole,
		"OIDC_READER_VALUE=" + oidctest.ReaderRole,
		"OIDC_COST_READER_CLAIM=groups",
		"OIDC_COST_READER_VALUE=" + oidctest.CostReaderRole,
		"OIDC_BEARER_AUDIENCE=" + bearerAudience,
		"KEYS_NAMESPACE=" + keysNamespace,
		"GATEWAY_POLICY_NAME=virtual-keys",
		"GATEWAY_NAMESPACE=" + gatewayNamespace,
		"GATEWAY_NAME=agentgateway",
		"GATEWAY_LISTENER=direct",
		"GATEWAY_MODEL_NAMESPACE=" + gatewayNamespace,
		"GATEWAY_BASE_URL=https://ai.example.org/v1",
		"TRACE_URL_TEMPLATE=https://tempo.example.org/trace/{traceId}",
	}

	if err := p.cmd.Start(); err != nil {
		_ = out.Close()

		return nil, fmt.Errorf("start the portal: %w", err)
	}

	go func() {
		p.waitErr = p.cmd.Wait()
		_ = out.Close()

		close(p.exited)
	}()

	if err := p.waitReady(ctx, "http://"+addrs[2]+"/readyz"); err != nil {
		p.dumpLog()
		p.stop(slog.Default())

		return nil, err
	}

	return p, nil
}

func (p *portal) waitReady(ctx context.Context, url string) error {
	deadline := time.Now().Add(90 * time.Second)

	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}

		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()

			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}

		select {
		case <-p.exited:
			return fmt.Errorf("the portal stopped before it was ready: %w", p.waitErr)
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}

	return errors.New("the portal did not get ready within 90 seconds")
}

func (p *portal) dumpLog() {
	if b, err := os.ReadFile(p.logPath); err == nil {
		_, _ = fmt.Fprintf(os.Stderr, "--- portal log ---\n%s--- end of portal log ---\n", b)
	}
}

func (p *portal) stop(log *slog.Logger) {
	select {
	case <-p.exited:
		return
	default:
	}

	_ = p.cmd.Process.Signal(syscall.SIGTERM)

	select {
	case <-p.exited:
		if p.waitErr != nil {
			log.Warn("the portal stopped with an error", "error", p.waitErr)
			p.dumpLog()
		}
	case <-time.After(30 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.exited
		log.Warn("the portal did not stop within 30 seconds and was killed")
	}
}
