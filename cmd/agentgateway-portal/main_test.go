package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"io/fs"
	"strings"
	"testing"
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
