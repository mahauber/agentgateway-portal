package redact

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

func newKey(t *testing.T) string {
	t.Helper()

	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}

	return "vk-" + base64.RawURLEncoding.EncodeToString(b)
}

type holder struct {
	Name  string
	Value string
}

type valuer struct{ s string }

func (v valuer) LogValue() slog.Value { return slog.StringValue(v.s) }

func TestText(t *testing.T) {
	t.Parallel()

	k := newKey(t)

	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{name: "alone", input: k, expected: Mask},
		{name: "in a sentence", input: "key " + k + " issued", expected: "key " + Mask + " issued"},
		{name: "bearer", input: "Bearer " + k, expected: "Bearer " + Mask},
		{name: "twice", input: k + "," + k, expected: Mask + "," + Mask},
		{name: "secret name", input: "vk-team-a-2", expected: "vk-team-a-2"},
		{name: "too short", input: k[:40], expected: k[:40]},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := Text(tt.input); got != tt.expected {
				t.Errorf("Text(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestReplaceAttr(t *testing.T) {
	t.Parallel()

	k := newKey(t)
	hdr := http.Header{"Authorization": {"Bearer token-of-a-person"}, "X-Note": {k}, "Cookie": {"s=abc"}}

	handlers := map[string]func(*bytes.Buffer) slog.Handler{
		"json": func(b *bytes.Buffer) slog.Handler {
			return slog.NewJSONHandler(b, &slog.HandlerOptions{ReplaceAttr: ReplaceAttr})
		},
		"text": func(b *bytes.Buffer) slog.Handler {
			return slog.NewTextHandler(b, &slog.HandlerOptions{ReplaceAttr: ReplaceAttr})
		},
	}

	for name, newHandler := range handlers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			log := slog.New(newHandler(&out)).With("bound", k).WithGroup("g")
			log.Info("issued "+k,
				"string", k,
				"error", fmt.Errorf("wrapped: %w", errors.New("bad key "+k)),
				"struct", holder{Name: "a", Value: k},
				"pointer", &holder{Value: k},
				"slice", []string{"x", k},
				"bytes", []byte(k),
				"header", hdr,
				"valuer", valuer{s: k},
				slog.Group("nested", "deeper", k),
				"Authorization", "Bearer token-of-a-person",
				"cookie", "session=abc",
				"Set-Cookie", "session=abc",
			)
			log.LogAttrs(context.Background(), slog.LevelWarn, "attrs", slog.Any("any", map[string]any{"k": k}))

			text := out.String()
			for _, leak := range []string{k, k[3:], "token-of-a-person", "session=abc", "s=abc"} {
				if strings.Contains(text, leak) {
					t.Errorf("output holds %q:\n%s", leak, text)
				}
			}

			if !strings.Contains(text, Mask) {
				t.Errorf("output holds no mask:\n%s", text)
			}

			if hdr.Get("Authorization") != "Bearer token-of-a-person" || hdr.Get("X-Note") != k {
				t.Error("ReplaceAttr changed the logged header itself")
			}
		})
	}
}
