package focus

import (
	"bytes"
	"encoding/csv"
	"errors"
	"strings"
	"testing"
)

func TestWriteCSV(t *testing.T) {
	t.Parallel()

	var b bytes.Buffer
	if err := writeCSV(&b, Version14, seqOf(fixtureRows(), nil)); err != nil {
		t.Fatal(err)
	}

	records, err := csv.NewReader(&b).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	if len(records) != 4 || strings.Join(records[0], ",") != strings.Join(names(columns14), ",") {
		t.Fatalf("got %d records with header %q", len(records), records[0])
	}

	at := func(record []string, column string) string {
		for i, c := range columns14 {
			if c.name == column {
				return record[i]
			}
		}

		t.Fatalf("no column %s", column)

		return ""
	}

	tests := []struct {
		row      int
		column   string
		expected string
	}{
		{row: 1, column: "BilledCost", expected: "0.0031460"},
		{row: 1, column: "ChargePeriodStart", expected: "2026-11-02T00:00:00Z"},
		{row: 1, column: "ChargeClass", expected: ""},
		{row: 1, column: "SkuPriceDetails", expected: `{"x_ModelId": "spark-base", "x_TokenDirection": "Input", "x_TokenCacheAction": "Uncached"}`},
		{row: 1, column: "ConsumedQuantity", expected: "2734"},
		{row: 3, column: "BilledCost", expected: "0.000000000000000000000000000001"},
		{row: 3, column: "ResourceName", expected: "'@model"},
		{row: 3, column: "SkuId", expected: "'=x/input"},
		{row: 3, column: "Tags", expected: `{"agentgateway/caller": "=cmd", "agentgateway/client": "openai", "agentgateway/caller_kind": "virtual_key", "agentgateway/cost_center": "+CC"}`},
	}

	for _, tt := range tests {
		if got := at(records[tt.row], tt.column); got != tt.expected {
			t.Errorf("row %d %s = %q, want %q", tt.row, tt.column, got, tt.expected)
		}
	}
}

func TestWriteCSV_version15(t *testing.T) {
	t.Parallel()

	var b bytes.Buffer
	if err := writeCSV(&b, Version15, seqOf(fixtureRows(), nil)); err != nil {
		t.Fatal(err)
	}

	records, err := csv.NewReader(&b).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	header := strings.Join(records[0], ",")
	if !strings.HasPrefix(header, strings.Join(names(columns14), ",")+",") ||
		!strings.HasSuffix(header, ",CredentialId,PrincipalId,RequesterDetails,SubAccountId,SubAccountName,SubAccountType") {
		t.Fatalf("header %q, want the columns of 1.4 followed by the 1.5 columns", header)
	}

	last := records[1][len(records[1])-6:]
	if last[0] != "" || last[1] != "agent:it-helpdesk" || last[2] != `[{"key": "Principal", "value": {"Name": "it-helpdesk", "Type": "Agent"}}]` ||
		last[3] != "default" || last[4] != "default" || last[5] != "Gateway" {
		t.Errorf("1.5 columns = %q", last)
	}
}

func TestWriteCSV_flushesEarly(t *testing.T) {
	t.Parallel()

	w := &flushRecorder{}
	if err := writeCSV(w, Version14, seqOf(fixtureRows(), nil)); err != nil {
		t.Fatal(err)
	}

	if len(w.flushed) != 4 || !strings.HasPrefix(w.flushed[0], "BilledCost,") || !strings.HasPrefix(w.flushed[1], "0.0031460,") {
		t.Errorf("flushed %q, want the header first and then each of the first rows", w.flushed)
	}
}

func TestWriteCSV_stopsOnError(t *testing.T) {
	t.Parallel()

	broken := errors.New("connection reset")
	if err := writeCSV(&bytes.Buffer{}, Version15, seqOf(fixtureRows()[:1], broken)); !errors.Is(err, broken) {
		t.Errorf("writeCSV() = %v, want the error of the rows", err)
	}
}

func TestDefuse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input    string
		expected string
	}{
		{input: "=1+1", expected: "'=1+1"},
		{input: "+CC", expected: "'+CC"},
		{input: "-real", expected: "'-real"},
		{input: "@model", expected: "'@model"},
		{input: "\tx", expected: "'\tx"},
		{input: "\rx", expected: "'\rx"},
		{input: "spark-base", expected: "spark-base"},
		{input: "", expected: ""},
	}

	for _, tt := range tests {
		t.Run(tt.expected, func(t *testing.T) {
			t.Parallel()

			if got := defuse(tt.input); got != tt.expected {
				t.Errorf("defuse(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

type flushRecorder struct {
	bytes.Buffer

	flushed []string
}

func (f *flushRecorder) Flush() {
	f.flushed = append(f.flushed, f.String())
	f.Reset()
}
