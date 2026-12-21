package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io/fs"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/cluster"

	"github.com/mahauber/agentgateway-portal/internal/config"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/kubetest"
)

func TestRun_invalidConfig(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer

	env := map[string]string{"LISTEN_ADDR": "nope", "OIDC_CLIENT_SECRET_FILE": "/secret"}
	code := run(t.Context(), func(k string) string { return env[k] }, func(string) ([]byte, error) { return nil, fs.ErrNotExist }, &stderr)

	if code != 2 {
		t.Errorf("run() = %d, want 2", code)
	}

	for _, want := range []string{"LISTEN_ADDR", "DATABASE_URL_FILE", "OIDC_ISSUER", "KEYS_NAMESPACE"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr does not name %s: %s", want, stderr.String())
		}
	}
}

func TestNewLogger(t *testing.T) {
	t.Parallel()

	b := make([]byte, 32)
	_, _ = rand.Read(b)
	value := "vk-" + base64.RawURLEncoding.EncodeToString(b)

	for _, format := range []string{"json", "text"} {
		var out bytes.Buffer

		newLogger(format, &out).Info("issued "+value, "secret", value, "Authorization", "Bearer abc")

		if strings.Contains(out.String(), value) || strings.Contains(out.String(), "Bearer abc") || !strings.Contains(out.String(), "[redacted]") {
			t.Errorf("%s log = %s", format, out.String())
		}
	}
}

func TestManagerOptions_keysUncached(t *testing.T) {
	t.Parallel()

	env, err := kubetest.Start()
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Error(err)
		}
	})

	c, ns := env.Client(t)
	ctx := t.Context()
	meta := metav1.ObjectMeta{Name: "not-from-the-portal", Namespace: ns}

	for _, obj := range []client.Object{&corev1.Secret{ObjectMeta: meta}, &corev1.ConfigMap{ObjectMeta: meta}, &corev1.ServiceAccount{ObjectMeta: meta}} {
		if err := c.Create(ctx, obj); err != nil {
			t.Fatal(err)
		}
	}

	mgr, err := ctrl.NewManager(env.Config(t), managerOptions(config.Config{Keys: keys.Options{Namespace: ns}, LeaderElectionID: "test"}))
	if err != nil {
		t.Fatal(err)
	}

	remote, err := cluster.New(env.Config(t), remoteOptions(ns))
	if err != nil {
		t.Fatal(err)
	}

	key := client.ObjectKeyFromObject(&corev1.Secret{ObjectMeta: meta})

	for name, r := range map[string]client.Reader{"manager": mgr.GetClient(), "remote cluster": remote.GetClient()} {
		if err := r.Get(ctx, key, &corev1.Secret{}); err != nil {
			t.Errorf("%s: Secret before the cache started: %v", name, err)
		}

		if err := r.Get(ctx, key, &corev1.ConfigMap{}); err != nil {
			t.Errorf("%s: ConfigMap before the cache started: %v", name, err)
		}

		var notStarted *cache.ErrCacheNotStarted
		if err := r.Get(ctx, key, &corev1.ServiceAccount{}); !errors.As(err, &notStarted) {
			t.Errorf("%s: ServiceAccount before the cache started = %v, want the cache's error", name, err)
		}
	}
}

func TestOwnerSignIns(t *testing.T) {
	t.Parallel()

	if ownerSignIns(config.OIDC{Issuer: "https://id.example", TrustUnverifiedEmail: true}, nil) != nil {
		t.Error("owners are bound to sign-ins whose e-mail address the provider did not verify")
	}

	if ownerSignIns(config.OIDC{Issuer: "https://id.example"}, nil) == nil {
		t.Error("owners are not bound with verified e-mail addresses")
	}
}
