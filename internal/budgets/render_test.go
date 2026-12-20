package budgets

import (
	"strings"
	"testing"

	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

func units(n int64) *int64 { return new(n) }

var dims = []Dimension{
	{Entries: []Entry{{Name: "tier", Field: Tier}, {Name: "user", Label: "person", Field: Caller}}},
	{Entries: []Entry{{Name: "cost_center", Field: CostCenter}}},
	{Entries: []Entry{{Name: "cost_center", Field: CostCenter}, {Name: "user", Label: "person", Field: Caller}}},
	{Entries: []Entry{{Name: "org", Field: Organisation}}},
}

func amount(descriptor, values []string, n int64) Amount {
	if values == nil {
		values = []string{}
	}

	return Amount{Descriptor: descriptor, Values: values, Units: n}
}

var (
	tierUser = []string{"tier", "user"}
	pot      = []string{"cost_center"}
	perCC    = []string{"cost_center", "user"}
)

func lookup(t *testing.T, cfg *ratelimit.Config, names []string, values ...string) (uint32, bool) {
	t.Helper()

	entries := make([]ratelimit.Entry, 0, len(names))
	for i, n := range names {
		entries = append(entries, ratelimit.Entry{Key: n, Value: values[i]})
	}

	return cfg.Lookup(entries)
}

func TestRenderPrecedence(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		defaults []Amount
		portal   []Amount
		want     uint32
		wantOK   bool
	}{
		{"in Git only: Git applies", []Amount{amount(tierUser, []string{"small"}, 2000)}, nil, 2000, true},
		{"in the portal only: the portal applies", nil, []Amount{amount(tierUser, []string{"small"}, 2500)}, 2500, true},
		{"in both: the portal applies", []Amount{amount(tierUser, []string{"small"}, 2000)}, []Amount{amount(tierUser, []string{"small"}, 2500)}, 2500, true},
		{"in neither: no limit", []Amount{amount(tierUser, []string{"large"}, 9000)}, nil, 0, false},
		{"in neither, a default from Git", []Amount{amount(tierUser, nil, 1000)}, nil, 1000, true},
		{"in neither, a default from the portal", nil, []Amount{amount(tierUser, nil, 1100)}, 1100, true},
		{"in neither, defaults in both: the portal's applies", []Amount{amount(tierUser, nil, 1000)}, []Amount{amount(tierUser, nil, 1100)}, 1100, true},
		{"in Git, a default in the portal: Git's value applies", []Amount{amount(tierUser, []string{"small"}, 2000)}, []Amount{amount(tierUser, nil, 1100)}, 2000, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg, _ := Render("budgets", dims, tt.defaults, tt.portal)

			got, ok := lookup(t, cfg, tierUser, "small", "alice")
			if got != tt.want || ok != tt.wantOK {
				t.Fatalf("small tier = %d, %t; want %d, %t", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestRenderOutcomes(t *testing.T) {
	t.Parallel()

	defaults := []Amount{amount(tierUser, []string{"small"}, 2000), amount(pot, []string{"CC-1"}, 50)}
	portal := []Amount{
		amount(tierUser, []string{"small"}, 2500),
		amount(perCC, nil, 20),
		amount(tierUser, []string{"large", "alice"}, 1),
		amount([]string{"project"}, []string{"p"}, 1),
		amount([]string{"org"}, nil, 100),
		amount([]string{"org"}, []string{"all"}, 100),
	}

	cfg, out := Render("budgets", dims, defaults, portal)

	got := map[string]string{}
	for _, o := range out {
		got[string(o.Source)+" "+DimensionID(o.Amount.Descriptor)+" "+strings.Join(o.Amount.Values, ",")] = o.Reason
	}

	want := map[string]string{
		"portal tier/user small":       ReasonRendered,
		"default tier/user small":      ReasonOverridden,
		"default cost_center CC-1":     ReasonRendered,
		"portal cost_center/user ":     ReasonRendered,
		"portal tier/user large,alice": ReasonPersonEntry,
		"portal project p":             ReasonUnknownDescriptor,
		"portal org ":                  ReasonRendered,
		"portal org all":               ReasonInvalid,
	}

	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q", k, got[k], v)
		}
	}

	if len(got) != len(want) {
		t.Fatalf("outcomes = %v", got)
	}

	if u, ok := lookup(t, cfg, perCC, "CC-1", "alice"); !ok || u != 20 {
		t.Fatalf("a person of CC-1 = %d, %t; want the default per person through CC-1's own entry", u, ok)
	}

	if u, ok := cfg.Lookup(Probe([]string{"org"}, nil)); !ok || u != 100 {
		t.Fatalf("organisation = %d, %t", u, ok)
	}
}

func TestCheckValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		dim    Dimension
		values []string
		want   string
	}{
		{dims[0], []string{"large"}, ""},
		{dims[0], nil, ""},
		{dims[0], []string{"large", "alice"}, "person"},
		{dims[1], []string{"a", "b"}, "has 1 entries"},
		{dims[1], []string{""}, "empty"},
		{dims[1], []string{"CC-*"}, "wildcard"},
		{dims[1], []string{strings.Repeat("x", 256)}, "255"},
		{dims[1], []string{"\xff"}, "UTF-8"},
		{dims[1], []string{"CC\u007f1"}, "control"},
		{dims[1], []string{"CC\u00851"}, "control"},
		{dims[1], []string{"CC\u009f"}, "control"},
		{dims[1], []string{"CC\ufffe"}, "control"},
		{dims[1], []string{"CC\uffff"}, "control"},
		{dims[1], []string{"CC\ufdd0"}, "non-characters"},
		{dims[1], []string{"CC\ufdef"}, "non-characters"},
		{dims[1], []string{"CC\U0001fffe"}, "non-characters"},
		{dims[1], []string{"CC\U0010ffff"}, "non-characters"},
		{dims[1], []string{"CC\ufdcf\ufdf0\ufffd\U0001fffd"}, ""},
		{dims[1], []string{"Kostenstelle Süd \u00e9"}, ""},
		{dims[3], []string{"all"}, "organisation"},
	}

	for _, tt := range tests {
		err := CheckValues(tt.dim, tt.values)
		if (tt.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("CheckValues(%s, %q) = %v, want %q", tt.dim.ID(), tt.values, err, tt.want)
		}
	}
}

func TestCheckAmounts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		list []Amount
		want string
	}{
		{[]Amount{amount(pot, []string{"CC-1"}, 1), amount(pot, nil, 2)}, ""},
		{[]Amount{amount(pot, []string{"CC-1"}, 1), amount(pot, []string{"CC-1"}, 2)}, "same budget"},
		{[]Amount{amount(pot, []string{"CC-1"}, -1)}, "between 0"},
		{[]Amount{amount(pot, []string{"CC-1"}, int64(ratelimit.MaxUnits)+1)}, "between 0"},
		{[]Amount{amount(nil, nil, 1)}, "name its entries"},
		{[]Amount{amount(pot, []string{"a", "b"}, 1)}, "has 1 entries"},
		{[]Amount{amount(pot, []string{"x*"}, 1)}, "wildcard"},
	}

	for _, tt := range tests {
		err := CheckAmounts(tt.list)
		if (tt.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("CheckAmounts(%v) = %v, want %q", tt.list, err, tt.want)
		}
	}
}

func TestProbeNeverMatchesAValue(t *testing.T) {
	t.Parallel()

	p := Probe(perCC, []string{"CC-1"})
	if p[0].Value != "CC-1" || len(p[1].Value) <= MaxValueLength || CheckValues(dims[1], []string{p[1].Value}) == nil {
		t.Fatalf("Probe() = %v", p)
	}
}
