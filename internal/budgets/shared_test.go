package budgets

import (
	"errors"
	"slices"
	"testing"

	"github.com/mahauber/agentgateway-portal/internal/budget"
)

func sharedNames(list []Budget) []string {
	out := make([]string, 0, len(list))
	for _, b := range list {
		out = append(out, b.Dimension+"="+b.Entries[0].Value)
	}

	return out
}

func TestDimension_Shared(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		entries []Entry
		want    bool
	}{
		{name: "organisation", entries: []Entry{{Name: "org", Field: Organisation, Value: "all"}}, want: true},
		{name: "cost centre", entries: []Entry{{Name: "cost_center", Field: CostCenter}}, want: true},
		{name: "model", entries: []Entry{{Name: "model", Field: Model}}, want: true},
		{name: "tier", entries: []Entry{{Name: "tier", Field: Tier}}},
		{name: "unmapped", entries: []Entry{{Name: "project"}}},
		{name: "per person in a cost centre", entries: []Entry{{Name: "cost_center", Field: CostCenter}, {Name: "user", Field: Caller}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := (Dimension{Entries: tt.entries}).Shared(); got != tt.want {
				t.Errorf("Shared() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSettings_AlertingOf(t *testing.T) {
	t.Parallel()

	s := Settings{Alerts: map[string]Alerting{
		"cost_center": {Channel: "finops", Thresholds: budget.Thresholds{50}},
		"model":       {Thresholds: budget.Thresholds{}},
		"org":         {Channel: "platform"},
	}}
	defaults := budget.Thresholds{80, 100}

	tests := []struct {
		dimension  string
		channel    string
		thresholds budget.Thresholds
	}{
		{dimension: "cost_center", channel: "finops", thresholds: budget.Thresholds{50}},
		{dimension: "model", channel: "admins", thresholds: budget.Thresholds{}},
		{dimension: "org", channel: "platform", thresholds: defaults},
		{dimension: "other", channel: "admins", thresholds: defaults},
	}

	for _, tt := range tests {
		channel, thresholds := s.AlertingOf(tt.dimension, "admins", defaults)
		if channel != tt.channel || !slices.Equal(thresholds, tt.thresholds) || (thresholds == nil) != (tt.thresholds == nil) {
			t.Errorf("AlertingOf(%q) = %q, %v, want %q, %v", tt.dimension, channel, thresholds, tt.channel, tt.thresholds)
		}
	}
}

func TestShared(t *testing.T) {
	t.Parallel()

	service := &fakeService{used: map[string]uint32{
		"org=all":          8_000 * unitsPerCurrencyUnit,
		"cost_center=CC-1": 100 * unitsPerCurrencyUnit,
		"cost_center=CC-3": 95 * unitsPerCurrencyUnit,
		"model=high":       unitsPerCurrencyUnit / 2,
	}}

	u := usageService(t, service, amount(pot, nil, 100*unitsPerCurrencyUnit))
	u.journal = fakeJournal{costCenters: []string{"CC-1", "CC-2", "CC-3"}, models: []string{"high", "low"}}

	got, err := u.Shared(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	want := []string{"org=all", "cost_center=CC-1", "cost_center=CC-2", "cost_center=CC-3", "model=high"}
	if !slices.Equal(sharedNames(got), want) {
		t.Fatalf("Shared() = %v, want %v", sharedNames(got), want)
	}

	checks := []struct {
		name   string
		amount string
		used   string
	}{
		{name: "organisation", amount: "10000", used: "8000"},
		{name: "own amount", amount: "500", used: "100"},
		{name: "default without use", amount: "100", used: "0"},
		{name: "default", amount: "100", used: "95"},
		{name: "model", amount: "1", used: "0.5"},
	}

	for i, c := range checks {
		if got[i].Amount != parsed(t, c.amount) || got[i].Used != parsed(t, c.used) || got[i].Gateway != "default" {
			t.Errorf("%s: %+v, want amount %s and used %s", c.name, got[i], c.amount, c.used)
		}
	}

	if got[1].Entries[0] != (EntryValue{Name: "cost_center", Label: "Cost centre", Field: CostCenter, Value: "CC-1"}) {
		t.Errorf("entries = %+v", got[1].Entries)
	}

	if slices.Contains(service.asked, "model=low") {
		t.Errorf("asked %v: a model without an amount and without a default must not be asked", service.asked)
	}
}

func TestSharedWithoutDefaultsReadsNoJournal(t *testing.T) {
	t.Parallel()

	u := usageService(t, &fakeService{})
	u.journal = fakeJournal{err: errors.New("journal down")}

	got, err := u.Shared(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(sharedNames(got), []string{"org=all", "cost_center=CC-1", "model=high"}) {
		t.Fatalf("Shared() = %v", sharedNames(got))
	}
}

func TestSharedFails(t *testing.T) {
	t.Parallel()

	journalDown := errors.New("journal down")

	u := usageService(t, &fakeService{}, amount(pot, nil, 100*unitsPerCurrencyUnit))
	u.journal = fakeJournal{err: journalDown}

	if _, err := u.Shared(t.Context()); !errors.Is(err, journalDown) {
		t.Fatalf("Shared() with the journal down = %v", err)
	}

	down := usageService(t, &fakeService{down: true})
	if _, err := down.Shared(t.Context()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Shared() with the service down = %v, want ErrUnavailable", err)
	}
}
