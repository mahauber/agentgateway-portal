package config

import (
	"testing"
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadDefaults(t *testing.T) {
	t.Parallel()

	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := Config{ListenAddr: ":8080", LogFormat: "json"}
	if cfg != want {
		t.Errorf("Load = %+v, want %+v", cfg, want)
	}
}

func TestLoadValues(t *testing.T) {
	t.Parallel()

	cfg, err := Load(env(map[string]string{"LISTEN_ADDR": "127.0.0.1:9000", "LOG_FORMAT": "text"}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := Config{ListenAddr: "127.0.0.1:9000", LogFormat: "text"}
	if cfg != want {
		t.Errorf("Load = %+v, want %+v", cfg, want)
	}
}

func TestLoadRejects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		values map[string]string
	}{
		{"address without port", map[string]string{"LISTEN_ADDR": "localhost"}},
		{"port not a number", map[string]string{"LISTEN_ADDR": ":http"}},
		{"port zero", map[string]string{"LISTEN_ADDR": ":0"}},
		{"port too high", map[string]string{"LISTEN_ADDR": ":65536"}},
		{"unknown log format", map[string]string{"LOG_FORMAT": "xml"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if _, err := Load(env(tt.values)); err == nil {
				t.Error("Load returned no error")
			}
		})
	}
}
