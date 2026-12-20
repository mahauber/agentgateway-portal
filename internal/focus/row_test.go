package focus

import (
	"encoding/json/jsontext"
	"testing"
	"time"
)

func TestRecord(t *testing.T) {
	t.Parallel()

	principal := "virtual_key:team-a"
	row := Row{
		BilledCost:        "0.0000000001",
		ChargePeriodStart: time.Date(2026, time.November, 30, 1, 0, 0, 0, time.FixedZone("CET", 3600)),
		ChargeDescription: "=1+1",
		SkuPriceDetails:   `{"ModelId": "claude-sonnet"}`,
		Tags:              `{}`,
		PrincipalID:       &principal,
		SubAccountID:      "default",
		SubAccountName:    "Production",
		SubAccountType:    "Gateway",
	}

	tests := []struct {
		name            string
		version         Version
		expectedColumns int
	}{
		{name: "1.4", version: Version14, expectedColumns: 33},
		{name: "1.5", version: Version15, expectedColumns: 39},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := Record(row, tt.version)
			if len(r) != tt.expectedColumns {
				t.Errorf("%d columns, want %d", len(r), tt.expectedColumns)
			}

			expected := map[string]any{
				"BilledCost":        "0.0000000001",
				"ChargePeriodStart": "2026-11-30T00:00:00Z",
				"ChargeDescription": "=1+1",
				"ChargeClass":       nil,
				"SkuPriceDetails":   jsontext.Value(`{"ModelId": "claude-sonnet"}`),
				"Tags":              jsontext.Value(`{}`),
			}
			if tt.version == Version15 {
				expected["PrincipalId"] = "virtual_key:team-a"
				expected["CredentialId"] = nil
				expected["RequesterDetails"] = nil
				expected["SubAccountId"] = "default"
				expected["SubAccountName"] = "Production"
				expected["SubAccountType"] = "Gateway"
			}

			for column, value := range expected {
				got, ok := r[column]
				if v, isJSON := value.(jsontext.Value); isJSON {
					if g, _ := got.(jsontext.Value); string(g) != string(v) {
						t.Errorf("%s = %#v, want %s", column, got, v)
					}

					continue
				}

				if !ok || got != value {
					t.Errorf("%s = %#v (%t), want %#v", column, got, ok, value)
				}
			}
		})
	}
}
