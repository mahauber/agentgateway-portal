package keys

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestNewValue(t *testing.T) {
	t.Parallel()

	seen := map[string]bool{}

	for range 100 {
		v, err := newValue()
		if err != nil {
			t.Fatal(err)
		}

		s := v.Reveal()
		if !strings.HasPrefix(s, "vk-") {
			t.Fatalf("value %q lacks the prefix vk-", s)
		}

		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(s, "vk-"))
		if err != nil || len(raw) != 32 {
			t.Fatalf("value %q is not base64url of 32 bytes: %v", s, err)
		}

		if seen[s] {
			t.Fatalf("value %q came twice", s)
		}

		seen[s] = true
	}
}

func TestValue_redacted(t *testing.T) {
	t.Parallel()

	v, err := newValue()
	if err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer

	log := slog.New(slog.NewJSONHandler(&logs, nil))
	log.Info("issued", "value", v, "wrapped", struct{ V Value }{v})
	slog.New(slog.NewTextHandler(&logs, nil)).Info("issued", "value", v)

	out, err := json.Marshal(map[string]any{"v": v})
	if err != nil {
		t.Fatal(err)
	}

	printed := []string{
		fmt.Sprint(v), fmt.Sprintf("%v %+v %#v %s %q", v, v, v, v, v),
		fmt.Sprintf("%+v", struct{ V Value }{v}), string(out), logs.String(),
	}

	for _, p := range printed {
		if strings.Contains(p, v.Reveal()) {
			t.Errorf("the value shows in %q", p)
		}
	}
}

func TestHash(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input    string
		expected string
	}{
		{input: "vk-test", expected: "sha256:16e137ebde2685fcb981531c58ce7a56e7b9607fa66e5d826022917f687ff4d7"},
		{input: "", expected: "sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
	}

	for _, tt := range tests {
		if got := Hash(tt.input); got != tt.expected {
			t.Errorf("Hash(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}
