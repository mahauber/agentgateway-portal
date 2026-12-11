package money

import (
	"encoding/json"
	"math/big"
	"testing"
)

func TestParse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		input         string
		expected      Units
		expectedError bool
	}{
		{name: "two decimals", input: "1.24", expected: 124_000},
		{name: "whole", input: "3", expected: 300_000},
		{name: "five decimals", input: "0.00001", expected: 1},
		{name: "six decimals", input: "0.000001", expectedError: true},
		{name: "negative", input: "-1", expectedError: true},
		{name: "exponent", input: "1e-5", expectedError: true},
		{name: "empty", input: "", expectedError: true},
		{name: "comma", input: "1,5", expectedError: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := Parse(tt.input)
			if (err != nil) != tt.expectedError || got != tt.expected {
				t.Errorf("Parse(%q) = %d, %v; want %d, error %v", tt.input, got, err, tt.expected, tt.expectedError)
			}
		})
	}
}

func TestRound(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input    string
		expected Units
	}{
		{input: "0.000005", expected: 1},
		{input: "0.0000049999", expected: 0},
		{input: "1e-05", expected: 1},
		{input: "0.0020460", expected: 205},
		{input: "10.2999999999", expected: 1_030_000},
		{input: "-0.000005", expected: -1},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			t.Parallel()

			if got, err := Round(tt.input); err != nil || got != tt.expected {
				t.Errorf("Round(%q) = %d, %v; want %d", tt.input, got, err, tt.expected)
			}
		})
	}
}

func TestUnitsString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input    Units
		expected string
	}{
		{input: 124_000, expected: "1.24"},
		{input: 100_000, expected: "1.00"},
		{input: 810, expected: "0.0081"},
		{input: 123, expected: "0.00123"},
		{input: 0, expected: "0.00"},
		{input: -50_000, expected: "-0.50"},
		{input: 4_294_967_295, expected: "42949.67295"},
	}

	for _, tt := range tests {
		t.Run(tt.expected, func(t *testing.T) {
			t.Parallel()

			if got := tt.input.String(); got != tt.expected {
				t.Errorf("Units(%d).String() = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestUnitsJSON(t *testing.T) {
	t.Parallel()

	var v struct {
		A Units `json:"a"`
		B Units `json:"b"`
		C Units `json:"c"`
	}

	if err := json.Unmarshal([]byte(`{"a": 0.5, "b": "1.5", "c": 1e-05}`), &v); err != nil {
		t.Fatal(err)
	}

	if v.A != 50_000 || v.B != 150_000 || v.C != 1 {
		t.Errorf("decoded %+v, want 50000, 150000 and 1", v)
	}

	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	if string(out) != `{"a":"0.50","b":"1.50","c":"0.00001"}` {
		t.Errorf("encoded %s", out)
	}

	if err := json.Unmarshal([]byte(`{"a": true}`), &v); err == nil {
		t.Error("a boolean was taken as an amount")
	}
}

func TestPercent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		part, whole Units
		expected    int
	}{
		{name: "62 percent", part: 124_000, whole: 200_000, expected: 62},
		{name: "half rounds up", part: 1, whole: 200, expected: 1},
		{name: "just below half", part: 4_999, whole: 1_000_000, expected: 0},
		{name: "with a raise", part: 140_000, whole: 150_000, expected: 93},
		{name: "two thirds", part: 100_000, whole: 150_000, expected: 67},
		{name: "over the limit", part: 104_000, whole: 100_000, expected: 104},
		{name: "no whole", part: 1, whole: 0, expected: 0},
		{name: "nothing used", part: 0, whole: 100, expected: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := Percent(tt.part, tt.whole); got != tt.expected {
				t.Errorf("Percent(%d, %d) = %d, want %d", tt.part, tt.whole, got, tt.expected)
			}
		})
	}
}

func TestSum(t *testing.T) {
	t.Parallel()

	got, err := Sum("0.000004", "0.000004", "1.24")
	if err != nil || got != 124_001 {
		t.Errorf("Sum() = %d, %v; want 124001 from the exact total 1.240008", got, err)
	}

	if _, err := FromRat(new(big.Rat).SetFrac64(1<<62, 1)); err == nil {
		t.Error("an amount beyond int64 units was accepted")
	}
}
