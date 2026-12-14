package kubeconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const template = `apiVersion: v1
kind: Config
current-context: remote
contexts:
  - name: remote
    context: {cluster: remote, user: portal}
clusters:
  - name: remote
    cluster:
      server: SERVER
      certificate-authority: ca.crt
CLUSTER
users:
  - name: portal
    user:
USER
`

func write(t *testing.T, server, cluster, user string) string {
	t.Helper()

	dir := t.TempDir()
	body := strings.NewReplacer("SERVER", server, "CLUSTER", cluster, "USER", user).Replace(template)

	for name, content := range map[string]string{"kubeconfig": body, "token": "file-token\n", "ca.crt": "not read here\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return filepath.Join(dir, "kubeconfig")
}

func TestLoad(t *testing.T) {
	t.Parallel()

	path := write(t, "https://remote.example.org:6443", "", "      tokenFile: token")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}

	dir := filepath.Dir(path)

	if cfg.Host != "https://remote.example.org:6443" || cfg.BearerTokenFile != filepath.Join(dir, "token") ||
		cfg.CAFile != filepath.Join(dir, "ca.crt") || cfg.Insecure {
		t.Errorf("Load() = host %q, token file %q, CA %q, insecure %v; want the server, the token file and the CA beside the kubeconfig",
			cfg.Host, cfg.BearerTokenFile, cfg.CAFile, cfg.Insecure)
	}

	inline, err := Load(write(t, "https://remote.example.org", "", "      token: inline-token"))
	if err != nil || inline.BearerToken != "inline-token" {
		t.Errorf("Load() with an inline token = %v, %v; want the token", inline, err)
	}
}

func TestLoad_refuses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		server   string
		cluster  string
		user     string
		expected string
	}{
		{"http", "http://remote.example.org", "", "      token: t", "the server must be an https URL"},
		{"insecure", "https://remote.example.org", "      insecure-skip-tls-verify: true", "      token: t", "insecure-skip-tls-verify"},
		{"proxy", "https://remote.example.org", "      proxy-url: http://proxy.example.org", "      token: t", "proxy-url"},
		{"no token", "https://remote.example.org", "", "      username: admin\n      password: not-in-errors", "needs a token"},
		{"basic", "https://remote.example.org", "", "      token: t\n      username: admin\n      password: not-in-errors", "basic authentication"},
		{"exec", "https://remote.example.org", "", "      token: t\n      exec: {apiVersion: client.authentication.k8s.io/v1, command: sh}", "exec and auth-provider"},
		{"auth provider", "https://remote.example.org", "", "      token: t\n      auth-provider: {name: oidc}", "exec and auth-provider"},
		{"client certificate", "https://remote.example.org", "", "      token: t\n      client-certificate-data: Zm9v\n      client-key-data: Zm9v", "client certificates"},
		{"impersonation", "https://remote.example.org", "", "      token: t\n      as: system:admin", "impersonation"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := Load(write(t, tt.server, tt.cluster, tt.user))
			if err == nil || !strings.Contains(err.Error(), tt.expected) {
				t.Errorf("Load() = %v, want an error with %q", err, tt.expected)
			}

			if err != nil && strings.Contains(err.Error(), "not-in-errors") {
				t.Errorf("Load() = %v holds the password", err)
			}
		})
	}

	if _, err := Load(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("Load() of a missing file succeeded")
	}
}
