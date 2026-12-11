package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/mahauber/agentgateway-portal/internal/focus"
)

func TestCheckMigrations(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		sets          []fs.FS
		expected      []string
		expectedError bool
	}{
		{
			name:     "in order",
			sets:     []fs.FS{fstest.MapFS{"002_more.sql": {}, "001_first.sql": {}, "README.md": {}}},
			expected: []string{"001_first.sql", "002_more.sql"},
		},
		{
			name:     "continued by a second set",
			sets:     []fs.FS{fstest.MapFS{"001_first.sql": {}, "002_more.sql": {}}, fstest.MapFS{"003_view.sql": {}}},
			expected: []string{"001_first.sql", "002_more.sql", "003_view.sql"},
		},
		{name: "none", sets: []fs.FS{fstest.MapFS{}}, expectedError: true},
		{name: "gap", sets: []fs.FS{fstest.MapFS{"001_first.sql": {}, "003_third.sql": {}}}, expectedError: true},
		{name: "gap between sets", sets: []fs.FS{fstest.MapFS{"001_first.sql": {}}, fstest.MapFS{"003_third.sql": {}}}, expectedError: true},
		{name: "same number twice", sets: []fs.FS{fstest.MapFS{"001_first.sql": {}}, fstest.MapFS{"001_other.sql": {}}}, expectedError: true},
		{name: "bad name", sets: []fs.FS{fstest.MapFS{"001-first.sql": {}}}, expectedError: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			list, err := checkMigrations(tt.sets...)
			if (err != nil) != tt.expectedError {
				t.Fatalf("checkMigrations() error = %v, want error %v", err, tt.expectedError)
			}

			var names []string
			for _, m := range list {
				names = append(names, m.name)
			}

			if !slices.Equal(names, tt.expected) {
				t.Errorf("checkMigrations() = %q, want %q", names, tt.expected)
			}
		})
	}
}

func TestMigrations_platformCompatible(t *testing.T) {
	t.Parallel()

	expected := map[string]string{
		"001_journal.sql": "6ae8d5c7bfeba0d2d848697de276ae18c5452c45dea88039dbf3e5fc640220aa",
		"002_client.sql":  "e8f8a0ca3697849cd026d68d3fd0241981ff70e5878cb0d2289bcdfac80dca5f",
	}

	for name, sum := range expected {
		body, err := fs.ReadFile(Migrations(), name)
		if err != nil {
			t.Fatal(err)
		}

		if got := sha256.Sum256(body); hex.EncodeToString(got[:]) != sum {
			t.Errorf("%s differs from the platform's journal migration", name)
		}
	}

	if _, err := checkMigrations(Migrations(), focus.Migrations()); err != nil {
		t.Error(err)
	}

	if _, err := checkMigrations(Migrations()); err == nil {
		t.Error("the journal's migrations pass without the view migrations of focus")
	}
}
