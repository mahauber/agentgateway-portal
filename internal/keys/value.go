package keys

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log/slog"
)

const valuePrefix = "vk-"

// Value is a key value. It prints, logs and marshals as a placeholder; only Reveal returns it.
type Value struct {
	v string
}

func newValue() (Value, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return Value{}, fmt.Errorf("keys: random: %w", err)
	}

	return Value{v: valuePrefix + base64.RawURLEncoding.EncodeToString(b)}, nil
}

// Reveal returns the key value.
func (v Value) Reveal() string {
	return v.v
}

// String returns a placeholder.
func (Value) String() string {
	return "[redacted]"
}

// LogValue returns a placeholder.
func (Value) LogValue() slog.Value {
	return slog.StringValue("[redacted]")
}

// GoString returns a placeholder.
func (Value) GoString() string {
	return "[redacted]"
}

// MarshalText returns a placeholder.
func (Value) MarshalText() ([]byte, error) {
	return []byte("[redacted]"), nil
}

// Hash returns the hash of a key value in the form the gateway compares: "sha256:<hex>".
func Hash(value string) string {
	sum := sha256.Sum256([]byte(value))

	return "sha256:" + hex.EncodeToString(sum[:])
}
