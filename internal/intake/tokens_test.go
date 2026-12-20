package intake

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func hashOf(token string) string {
	sum := sha256.Sum256([]byte(token))

	return hex.EncodeToString(sum[:])
}

func mountSecret(t *testing.T, dir string, data map[string]string) {
	t.Helper()

	if err := writeGeneration(dir, data); err != nil {
		t.Fatal(err)
	}
}

func writeGeneration(dir string, data map[string]string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}

	gen := filepath.Join(dir, fmt.Sprintf("..2026_12_17_10_00_%02d", len(entries)))
	errs := []error{os.Mkdir(gen, 0o755)}

	for k, v := range data {
		errs = append(errs, os.WriteFile(filepath.Join(gen, k), []byte(v), 0o600))
	}

	tmp := filepath.Join(dir, "..data_tmp")
	errs = append(errs, os.Symlink(filepath.Base(gen), tmp), os.Rename(tmp, filepath.Join(dir, "..data")))

	for _, e := range entries {
		if _, keep := data[e.Name()]; !keep && !strings.HasPrefix(e.Name(), "..") {
			errs = append(errs, os.Remove(filepath.Join(dir, e.Name())))
		}
	}

	for k := range data {
		if _, err := os.Lstat(filepath.Join(dir, k)); err != nil {
			errs = append(errs, os.Symlink(filepath.Join("..data", k), filepath.Join(dir, k)))
		}
	}

	return errors.Join(errs...)
}

func discard() *slog.Logger {
	return slog.New(slog.DiscardHandler)
}

func TestLoadTokens(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	mountSecret(t, dir, map[string]string{
		"default": hashOf("token-a") + "\n" + hashOf("token-b") + "\n",
		"staging": "\n" + hashOf("token-s"),
	})

	tokens, err := LoadTokens(dir, []string{"default", "staging"}, discard())
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		token    string
		expected Credential
		found    bool
	}{
		{name: "first token of a gateway", token: "token-a", expected: Credential{Kind: KindToken, Name: "default", ID: hashOf("token-a")[:12], Gateways: []string{"default"}}, found: true},
		{name: "second token of a gateway", token: "token-b", expected: Credential{Kind: KindToken, Name: "default", ID: hashOf("token-b")[:12], Gateways: []string{"default"}}, found: true},
		{name: "token of another gateway", token: "token-s", expected: Credential{Kind: KindToken, Name: "staging", ID: hashOf("token-s")[:12], Gateways: []string{"staging"}}, found: true},
		{name: "unknown token", token: "token-x"},
		{name: "a hash is not a token", token: hashOf("token-a")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, ok := tokens.Verify(tt.token)
			if ok != tt.found || got.key() != tt.expected.key() || !slices.Equal(got.Gateways, tt.expected.Gateways) {
				t.Errorf("Verify(%q) = %+v, %v; want %+v, %v", tt.token, got, ok, tt.expected, tt.found)
			}
		})
	}

	if n := len(tokens.Credentials()); n != 3 {
		t.Errorf("Credentials() has %d entries, want 3", n)
	}
}

func TestLoadTokens_rejects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		data     map[string]string
		expected string
	}{
		{name: "file of an unknown gateway", data: map[string]string{"elsewhere": hashOf("x")}, expected: `file "elsewhere" names no configured gateway`},
		{name: "line that is no hash", data: map[string]string{"default": "token-in-plain-text"}, expected: "default line 1: not a SHA-256 hash"},
		{name: "hash in upper case", data: map[string]string{"default": strings.ToUpper(hashOf("x"))}, expected: "default line 1: not a SHA-256 hash"},
		{name: "short hash", data: map[string]string{"default": hashOf("x")[:40]}, expected: "not a SHA-256 hash"},
		{name: "hash of two gateways", data: map[string]string{"default": hashOf("x"), "staging": hashOf("x")}, expected: "is also one of"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			mountSecret(t, dir, tt.data)

			if _, err := LoadTokens(dir, []string{"default", "staging"}, discard()); err == nil || !strings.Contains(err.Error(), tt.expected) {
				t.Errorf("LoadTokens() error = %v, want one containing %q", err, tt.expected)
			}
		})
	}

	if _, err := LoadTokens(filepath.Join(t.TempDir(), "missing"), []string{"default"}, discard()); err == nil {
		t.Error("LoadTokens() of a missing folder succeeded")
	}
}

func TestTokens_Verify_comparesEveryHash(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	mountSecret(t, dir, map[string]string{"default": strings.Join([]string{hashOf("a"), hashOf("b"), hashOf("c"), hashOf("d")}, "\n")})

	tokens, err := LoadTokens(dir, []string{"default"}, discard())
	if err != nil {
		t.Fatal(err)
	}

	for _, token := range []string{"a", "d", "unknown"} {
		compared := 0
		tokens.compare = func(x, y []byte) int {
			compared++

			return subtle.ConstantTimeCompare(x, y)
		}

		tokens.Verify(token)

		if compared != 4 {
			t.Errorf("Verify(%q) compared %d hashes, want all 4 whatever matches", token, compared)
		}
	}
}

func TestTokens_Reload(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	mountSecret(t, dir, map[string]string{"default": hashOf("old")})

	tokens, err := LoadTokens(dir, []string{"default"}, discard())
	if err != nil {
		t.Fatal(err)
	}

	mountSecret(t, dir, map[string]string{"default": hashOf("old") + "\n" + hashOf("new")})

	if err := tokens.Reload(); err != nil {
		t.Fatal(err)
	}

	for _, token := range []string{"old", "new"} {
		if _, ok := tokens.Verify(token); !ok {
			t.Errorf("during the rotation Verify(%q) failed, want both tokens accepted", token)
		}
	}

	mountSecret(t, dir, map[string]string{"default": hashOf("new")})

	if err := tokens.Reload(); err != nil {
		t.Fatal(err)
	}

	if _, ok := tokens.Verify("old"); ok {
		t.Error("after the rotation the old token is still accepted")
	}

	mountSecret(t, dir, map[string]string{"default": "broken"})

	if err := tokens.Reload(); err == nil {
		t.Error("Reload() of a broken file succeeded")
	}

	if _, ok := tokens.Verify("new"); !ok {
		t.Error("a broken reload dropped the previous hashes")
	}
}

func TestTokens_Reload_keepsAGatewaysLastHash(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		data map[string]string
	}{
		{name: "key emptied", data: map[string]string{"default": hashOf("d"), "staging": ""}},
		{name: "key removed", data: map[string]string{"default": hashOf("d")}},
		{name: "Secret emptied", data: map[string]string{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			mountSecret(t, dir, map[string]string{"default": hashOf("d"), "staging": hashOf("s")})

			tokens, err := LoadTokens(dir, []string{"default", "staging", "lab"}, discard())
			if err != nil {
				t.Fatal(err)
			}

			mountSecret(t, dir, tt.data)

			if err := tokens.Reload(); err == nil || !strings.Contains(err.Error(), "staging") {
				t.Errorf("Reload() = %v, want a refusal naming staging", err)
			}

			if _, ok := tokens.Verify("s"); !ok {
				t.Error("the refused reload dropped the previous hashes of staging")
			}

			if got, want := tokens.Counts(), map[string]int{"default": 1, "staging": 1, "lab": 0}; !maps.Equal(got, want) {
				t.Errorf("Counts() = %v, want %v", got, want)
			}
		})
	}
}
