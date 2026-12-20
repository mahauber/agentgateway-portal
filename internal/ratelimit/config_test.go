package ratelimit

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func spike(t *testing.T) *Config {
	t.Helper()

	c := New("budgets")
	add := func(units uint32, path ...Entry) {
		if err := c.Add(path, units); err != nil {
			t.Fatalf("Add(%v) = %v", path, err)
		}
	}

	add(10000, Entry{"tier", "large"}, Entry{"user", ""})
	add(5000, Entry{"tier", "small"}, Entry{"user", ""})
	add(100000042, Entry{"cost_center", "CC-00042"})
	add(2000042, Entry{"cost_center", "CC-00042"}, Entry{"user", ""})
	add(700, Entry{"cost_center", ""})

	return c
}

func TestLookup(t *testing.T) {
	t.Parallel()

	c := spike(t)

	tests := []struct {
		name    string
		entries []Entry
		want    uint32
		wantOK  bool
	}{
		{"tier per person", []Entry{{"tier", "large"}, {"user", "alice"}}, 10000, true},
		{"other tier", []Entry{{"tier", "small"}, {"user", "bob"}}, 5000, true},
		{"unknown tier", []Entry{{"tier", "medium"}, {"user", "bob"}}, 0, false},
		{"tier alone", []Entry{{"tier", "large"}}, 0, false},
		{"pot", []Entry{{"cost_center", "CC-00042"}}, 100000042, true},
		{"person in pot", []Entry{{"cost_center", "CC-00042"}, {"user", "alice"}}, 2000042, true},
		{"default pot", []Entry{{"cost_center", "CC-1"}}, 700, true},
		{"default without person entry", []Entry{{"cost_center", "CC-1"}, {"user", "alice"}}, 0, false},
		{"too deep", []Entry{{"tier", "large"}, {"user", "alice"}, {"model", "m"}}, 0, false},
		{"nothing", nil, 0, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, ok := c.Lookup(tt.entries)
			if got != tt.want || ok != tt.wantOK {
				t.Fatalf("Lookup(%v) = %d, %t; want %d, %t", tt.entries, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestAddRefuses(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		path []Entry
		want string
	}{
		{"empty", nil, "empty path"},
		{"no key", []Entry{{"", "x"}}, "without a key"},
		{"wildcard value", []Entry{{"cost_center", "CC-*"}}, "wildcard"},
		{"wildcard key", []Entry{{"cost*", ""}}, "wildcard"},
		{"twice", []Entry{{"tier", "large"}, {"user", ""}}, "set twice"},
		{"composite clash", []Entry{{"tier_large", ""}, {"user", ""}}, "share the key"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := spike(t).Add(tt.path, 1)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Add(%v) = %v, want an error with %q", tt.path, err, tt.want)
			}
		})
	}
}

func TestFile(t *testing.T) {
	t.Parallel()

	c := spike(t)

	f, err := c.File()
	if err != nil {
		t.Fatal(err)
	}

	var root struct {
		Domain      string
		Descriptors []struct {
			Key         string
			Value       string
			RateLimit   *struct{ Unit string } `yaml:"rate_limit"`
			Descriptors []struct {
				Key       string
				RateLimit *struct {
					Unit            string
					RequestsPerUnit uint32 `yaml:"requests_per_unit"`
				} `yaml:"rate_limit"`
			}
		}
	}

	if err := yaml.Unmarshal(f, &root); err != nil {
		t.Fatalf("no YAML: %v", err)
	}

	if root.Domain != "budgets" || len(root.Descriptors) != 4 {
		t.Fatalf("file = %+v", root)
	}

	large := root.Descriptors[2]
	if large.Key != "tier" || large.Value != "large" || large.RateLimit != nil || large.Descriptors[0].Key != "user" ||
		large.Descriptors[0].RateLimit.Unit != "month" || large.Descriptors[0].RateLimit.RequestsPerUnit != 10000 {
		t.Fatalf("tier large = %+v", large)
	}

	again, err := c.File()
	if err != nil || !bytes.Equal(f, again) {
		t.Fatalf("two renders differ: %v", err)
	}
}

func TestFileRefusesALargeFile(t *testing.T) {
	t.Parallel()

	c := New("budgets")
	for i := range 9000 {
		if err := c.Add([]Entry{{"cost_center", fmt.Sprintf("CC-%05d", i)}, {"user", ""}}, MaxUnits); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := c.File(); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("File() = %v, want a refusal of the size", err)
	}
}

func TestFileEscapesValues(t *testing.T) {
	t.Parallel()

	c := New("d")
	odd := "Finance & Ops: \"EU\" <1> ü\n"

	if err := c.Add([]Entry{{"cost_center", odd}}, 5); err != nil {
		t.Fatal(err)
	}

	f, err := c.File()
	if err != nil {
		t.Fatal(err)
	}

	var root struct {
		Descriptors []struct{ Value string }
	}
	if err := yaml.Unmarshal(f, &root); err != nil {
		t.Fatal(err)
	}

	if len(root.Descriptors) != 1 || root.Descriptors[0].Value != odd {
		t.Fatalf("value read back = %+v, want %q", root.Descriptors, odd)
	}
}

func TestInheritOpen(t *testing.T) {
	t.Parallel()

	c := spike(t)
	if err := c.Add([]Entry{{"cost_center", "CC-7"}, {"user", ""}}, 70); err != nil {
		t.Fatal(err)
	}

	if err := c.Add([]Entry{{"cost_center", ""}, {"user", ""}}, 9); err != nil {
		t.Fatal(err)
	}

	before, _ := c.Lookup([]Entry{{"cost_center", "CC-00042"}, {"user", "alice"}})

	if err := c.InheritOpen(); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		entries []Entry
		want    uint32
	}{
		{[]Entry{{"cost_center", "CC-00042"}, {"user", "alice"}}, 2000042},
		{[]Entry{{"cost_center", "CC-00042"}}, 100000042},
		{[]Entry{{"cost_center", "CC-7"}}, 700},
		{[]Entry{{"cost_center", "CC-7"}, {"user", "alice"}}, 70},
		{[]Entry{{"cost_center", "CC-8"}, {"user", "alice"}}, 9},
	} {
		if got, ok := c.Lookup(tt.entries); !ok || got != tt.want {
			t.Errorf("Lookup(%v) = %d, %t; want %d", tt.entries, got, ok, tt.want)
		}
	}

	if before != 2000042 {
		t.Fatalf("a value's own entry changed: %d", before)
	}
}

func TestParseReadsFile(t *testing.T) {
	t.Parallel()

	c := spike(t)
	if err := c.InheritOpen(); err != nil {
		t.Fatal(err)
	}

	f, err := c.File()
	if err != nil {
		t.Fatal(err)
	}

	back, err := Parse(f)
	if err != nil {
		t.Fatal(err)
	}

	again, err := back.File()
	if err != nil || !bytes.Equal(f, again) || back.Domain() != "budgets" {
		t.Fatalf("Parse(File()) differs: %v\n%s\n%s", err, f, again)
	}

	if got, ok := back.Lookup([]Entry{{"tier", "large"}, {"user", "alice"}}); !ok || got != 10000 {
		t.Fatalf("Lookup() = %d, %t", got, ok)
	}

	empty, err := Parse(nil)
	if _, ok := empty.Lookup([]Entry{{"tier", "large"}}); err != nil || ok {
		t.Fatalf("Parse(nil) = %v", err)
	}

	if _, err := Parse([]byte("{")); err == nil {
		t.Fatal("Parse accepted broken JSON")
	}
}

func TestValues(t *testing.T) {
	t.Parallel()

	c := spike(t)

	if got := c.Values(nil, "tier"); strings.Join(got, ",") != "large,small" {
		t.Fatalf("Values(tier) = %v", got)
	}

	if got := c.Values([]Entry{{"cost_center", "CC-00042"}}, "user"); len(got) != 0 {
		t.Fatalf("Values below a pot = %v, want none", got)
	}

	if got := c.Values([]Entry{{"nothing", "x"}}, "user"); got != nil {
		t.Fatalf("Values below nothing = %v", got)
	}
}
