package focus

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func date(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}

	return t
}

func TestFilterCheck(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		filter   Filter
		expected error
	}{
		{name: "one day", filter: Filter{From: date("2026-11-01"), To: date("2026-11-01")}},
		{name: "92 days", filter: Filter{From: date("2026-09-01"), To: date("2026-12-01")}},
		{name: "93 days", filter: Filter{From: date("2026-09-01"), To: date("2026-12-02")}, expected: ErrRangeTooLong},
		{name: "to before from", filter: Filter{From: date("2026-11-02"), To: date("2026-11-01")}, expected: ErrInvalidRange},
		{name: "a millennium", filter: Filter{From: date("1000-01-01"), To: date("2999-12-31")}, expected: ErrRangeTooLong},
		{name: "no from", filter: Filter{To: date("2026-11-01")}, expected: ErrInvalidRange},
		{name: "caller kind", filter: Filter{From: date("2026-11-01"), To: date("2026-11-30"), CallerKind: usage.VirtualKey, CostCenter: "CC-1"}},
		{name: "unknown caller kind", filter: Filter{From: date("2026-11-01"), To: date("2026-11-30"), CallerKind: "robot"}, expected: ErrInvalidKind},
		{name: "cost centre with nul", filter: Filter{From: date("2026-11-01"), To: date("2026-11-30"), CostCenter: "a\x00"}, expected: ErrInvalidText},
		{name: "cost centre not utf-8", filter: Filter{From: date("2026-11-01"), To: date("2026-11-30"), CostCenter: "\xff"}, expected: ErrInvalidText},
		{name: "gateway", filter: Filter{From: date("2026-11-01"), To: date("2026-11-30"), Gateway: "staging"}},
		{name: "not a gateway name", filter: Filter{From: date("2026-11-01"), To: date("2026-11-30"), Gateway: "ai-gateway/agw"}, expected: ErrGateway},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if err := tt.filter.check(defaultMaxRangeDays); !errors.Is(err, tt.expected) {
				t.Errorf("check() = %v, want %v", err, tt.expected)
			}
		})
	}
}

func TestNew(t *testing.T) {
	t.Parallel()

	e, err := New(nil, Options{})
	if err != nil {
		t.Fatal(err)
	}

	expected := Options{Currency: "EUR", BillingAccountID: "agentgateway", BillingAccountName: "agentgateway", ProviderName: "agentgateway", MaxRangeDays: 92, MaxConcurrent: 2}
	if !reflect.DeepEqual(e.opts, expected) || e.Currency() != "EUR" {
		t.Errorf("options = %+v, want %+v", e.opts, expected)
	}

	for _, opts := range []Options{
		{Currency: "eur"},
		{Currency: "EURO"},
		{ProviderName: "a\x00b"},
		{MaxRangeDays: -1},
		{MaxConcurrent: -1},
		{GatewayDisplayNames: map[string]string{"Bad_Name": "x"}},
		{GatewayDisplayNames: map[string]string{"default": "a\x00b"}},
	} {
		if _, err := New(nil, opts); err == nil {
			t.Errorf("New(%+v) accepted invalid options", opts)
		}
	}

	if err := e.Check(Filter{From: date("2026-01-01"), To: date("2026-12-31")}); !errors.Is(err, ErrRangeTooLong) {
		t.Errorf("Check() = %v, want ErrRangeTooLong", err)
	}
}

func TestValidText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		text     string
		expected bool
	}{
		{name: "plain", text: "Production", expected: true},
		{name: "255 bytes in 128 characters", text: strings.Repeat("ä", 127) + "a", expected: true},
		{name: "256 bytes in 128 characters", text: strings.Repeat("ä", 128)},
		{name: "empty"},
		{name: "NUL", text: "Prod\x00"},
		{name: "not UTF-8", text: "Prod\xff"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := ValidText(tt.text); got != tt.expected {
				t.Errorf("ValidText(%q) = %v, want %v", tt.text, got, tt.expected)
			}
		})
	}
}

func TestParseVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input         string
		expected      Version
		expectedError error
	}{
		{input: "", expected: Version15},
		{input: "1.5", expected: Version15},
		{input: "1.4", expected: Version14},
		{input: "1.3", expectedError: ErrVersion},
		{input: "v1.5", expectedError: ErrVersion},
		{input: "1.50", expectedError: ErrVersion},
		{input: " 1.5", expectedError: ErrVersion},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			t.Parallel()

			got, err := ParseVersion(tt.input)
			if got != tt.expected || !errors.Is(err, tt.expectedError) {
				t.Errorf("ParseVersion(%q) = %q, %v; want %q, %v", tt.input, got, err, tt.expected, tt.expectedError)
			}
		})
	}
}

func TestExporterPreview_refuses(t *testing.T) {
	t.Parallel()

	e, err := New(nil, Options{})
	if err != nil {
		t.Fatal(err)
	}

	november := Filter{From: date("2026-11-01"), To: date("2026-11-30")}

	tests := []struct {
		name     string
		filter   Filter
		version  Version
		limit    int
		expected error
	}{
		{name: "limit 0", filter: november, version: DefaultVersion, limit: 0, expected: ErrPreviewLimit},
		{name: "limit over the most", filter: november, version: DefaultVersion, limit: MaxPreviewRows + 1, expected: ErrPreviewLimit},
		{name: "93 days", filter: Filter{From: date("2026-09-01"), To: date("2026-12-02")}, version: DefaultVersion, limit: 4, expected: ErrRangeTooLong},
		{name: "version 1.3", filter: november, version: "1.3", limit: 4, expected: ErrVersion},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if _, err := e.Preview(t.Context(), tt.filter, tt.version, tt.limit); !errors.Is(err, tt.expected) {
				t.Errorf("Preview() = %v, want %v", err, tt.expected)
			}
		})
	}
}
