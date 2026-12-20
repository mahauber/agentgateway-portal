// Package kubetest runs a Kubernetes API server for tests with envtest. It needs the envtest
// binaries in KUBEBUILDER_ASSETS; without them the tests that ask for a client are skipped.
package kubetest

import (
	"fmt"
	"os"
	"testing"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// AssetsVariable names the directory of the envtest binaries.
const AssetsVariable = "KUBEBUILDER_ASSETS"

// Env is a running API server, or nil when the envtest binaries are missing.
type Env struct {
	env    *envtest.Environment
	config *rest.Config
}

// Start starts an API server with the CRDs found in dirs. It returns a nil Env without an error
// when KUBEBUILDER_ASSETS is not set.
func Start(dirs ...string) (*Env, error) {
	if os.Getenv(AssetsVariable) == "" {
		return nil, nil
	}

	ctrl.SetLogger(logr.Discard())

	env := &envtest.Environment{CRDDirectoryPaths: dirs, ErrorIfCRDPathMissing: true}

	cfg, err := env.Start()
	if err != nil {
		return nil, fmt.Errorf("kubetest: start: %w", err)
	}

	return &Env{env: env, config: cfg}, nil
}

// Stop stops the API server.
func (e *Env) Stop() error {
	if e == nil {
		return nil
	}

	if err := e.env.Stop(); err != nil {
		return fmt.Errorf("kubetest: stop: %w", err)
	}

	return nil
}

// Config returns a copy of the API server's admin config. It skips the test when the envtest
// binaries are missing.
func (e *Env) Config(t *testing.T) *rest.Config {
	t.Helper()

	if e == nil {
		t.Skipf("envtest binaries missing: set %s", AssetsVariable)
	}

	return rest.CopyConfig(e.config)
}

// Client returns a client that reads from the API server directly and a new namespace for the
// test. It skips the test when the envtest binaries are missing.
func (e *Env) Client(t *testing.T) (client.Client, string) {
	t.Helper()

	if e == nil {
		t.Skipf("envtest binaries missing: set %s, for example with `mise run test` or "+
			"`%s=$(setup-envtest use -p path $(hack/versions.sh envtest)) go test ./...`", AssetsVariable, AssetsVariable)
	}

	c, err := client.New(e.config, client.Options{})
	if err != nil {
		t.Fatal(err)
	}

	ns := &corev1.Namespace{GenerateName: "test-"}
	if err := c.Create(t.Context(), ns); err != nil {
		t.Fatal(err)
	}

	return c, ns.Name
}

// ClientAs returns a client that acts as the ServiceAccount name of namespace ns, impersonated by
// the API server's admin, so that RBAC and admission apply to it as to a pod of that account. It
// skips the test when the envtest binaries are missing.
func (e *Env) ClientAs(t *testing.T, ns, name string) client.Client {
	t.Helper()

	if e == nil {
		t.Skipf("envtest binaries missing: set %s", AssetsVariable)
	}

	cfg := rest.CopyConfig(e.config)
	cfg.Impersonate = rest.ImpersonationConfig{
		UserName: "system:serviceaccount:" + ns + ":" + name,
		Groups:   []string{"system:serviceaccounts", "system:serviceaccounts:" + ns, "system:authenticated"},
	}

	c, err := client.New(cfg, client.Options{})
	if err != nil {
		t.Fatal(err)
	}

	return c
}
