//go:build integration

package focus

import (
	"bytes"
	"encoding/csv"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"github.com/parquet-go/parquet-go"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func export(t *testing.T, e *Exporter, f Filter, format Format) []byte {
	t.Helper()

	var b bytes.Buffer

	began := false
	begin := func() io.Writer {
		began = true

		return &b
	}

	if err := e.Export(t.Context(), f, format, begin); err != nil {
		t.Fatal(err)
	}

	if !began {
		t.Fatal("the export never began")
	}

	return b.Bytes()
}

func november() Filter {
	return Filter{From: date("2026-11-01"), To: date("2026-11-30")}
}

func journalSum(t *testing.T, e *Exporter) *big.Rat {
	t.Helper()

	var sum string
	if err := e.pool.QueryRow(t.Context(), "SELECT sum(cost_eur)::text FROM journal_daily").Scan(&sum); err != nil {
		t.Fatal(err)
	}

	r, ok := new(big.Rat).SetString(sum)
	if !ok {
		t.Fatalf("sum %q", sum)
	}

	return r
}

func TestExport_csv(t *testing.T) {
	t.Parallel()

	e, err := New(openFocus(t), Options{})
	if err != nil {
		t.Fatal(err)
	}

	out := export(t, e, november(), CSV)

	const golden = "testdata/export.csv.golden"
	if *update {
		if err := os.WriteFile(golden, out, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	expected, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(out, expected) {
		t.Errorf("CSV differs from %s:\n%s", golden, out)
	}

	records, err := csv.NewReader(bytes.NewReader(out)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	total := new(big.Rat)

	for _, r := range records[1:] {
		c, ok := new(big.Rat).SetString(r[0])
		if !ok {
			t.Fatalf("BilledCost %q", r[0])
		}

		total.Add(total, c)
	}

	if want := journalSum(t, e); total.Cmp(want) != 0 {
		t.Errorf("BilledCost sums to %s, the journal to %s", total.FloatString(30), want.FloatString(30))
	}
}

func TestExport_parquet(t *testing.T) {
	t.Parallel()

	e, err := New(openFocus(t), Options{Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}

	out := export(t, e, november(), Parquet)

	rows, err := parquet.Read[parquetRow](bytes.NewReader(out), int64(len(out)))
	if err != nil {
		t.Fatal(err)
	}

	if len(rows) != 11 {
		t.Fatalf("read %d rows, want 11", len(rows))
	}

	csvRows, err := csv.NewReader(bytes.NewReader(export(t, e, november(), CSV))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	for i, p := range rows {
		c := csvRows[i+1]

		cost, _ := new(big.Rat).SetString(c[0])
		if got := new(big.Rat).SetFrac(new(big.Int).SetBytes(p.BilledCost[:]), costFactor); got.Cmp(roundTo18(cost)) != 0 {
			t.Errorf("row %d: Parquet cost %s, CSV %s", i, got.FloatString(18), c[0])
		}

		if p.BillingCurrency != "USD" || defuse(p.SkuPriceID) != c[31] || p.Tags != c[32] || p.ChargePeriodStart.UTC().Format("2006-01-02T15:04:05Z") != c[11] {
			t.Errorf("row %d differs from the CSV: %+v", i, p)
		}
	}
}

func roundTo18(r *big.Rat) *big.Rat {
	b, err := costValue(r.FloatString(40))
	if err != nil {
		panic(err)
	}

	return new(big.Rat).SetFrac(new(big.Int).SetBytes(b[:]), costFactor)
}

func TestExport_filters(t *testing.T) {
	t.Parallel()

	e, err := New(openFocus(t), Options{})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		filter   Filter
		expected int
	}{
		{name: "all", filter: november(), expected: 11},
		{name: "virtual keys", filter: Filter{From: date("2026-11-01"), To: date("2026-11-30"), CallerKind: usage.VirtualKey}, expected: 7},
		{name: "cost centre", filter: Filter{From: date("2026-11-01"), To: date("2026-11-30"), CostCenter: "4711"}, expected: 2},
		{name: "one day", filter: Filter{From: date("2026-11-03"), To: date("2026-11-03")}, expected: 2},
		{name: "last day", filter: Filter{From: date("2026-11-30"), To: date("2026-11-30")}, expected: 3},
		{name: "nothing", filter: Filter{From: date("2026-10-01"), To: date("2026-10-31")}, expected: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			records, err := csv.NewReader(bytes.NewReader(export(t, e, tt.filter, CSV))).ReadAll()
			if err != nil {
				t.Fatal(err)
			}

			if len(records)-1 != tt.expected {
				t.Errorf("%d rows, want %d", len(records)-1, tt.expected)
			}
		})
	}
}

func TestExporterCount(t *testing.T) {
	t.Parallel()

	e, err := New(openFocus(t), Options{})
	if err != nil {
		t.Fatal(err)
	}

	if n, err := e.Count(t.Context(), november()); err != nil || n != 11 {
		t.Errorf("Count() = %d, %v; want 11", n, err)
	}

	if n, err := e.Count(t.Context(), Filter{From: date("2000-01-01"), To: date("2999-12-31")}); err != nil || n != 11 {
		t.Errorf("Count() of a millennium = %d, %v; want 11", n, err)
	}
}

func TestExport_failsBeforeBegin(t *testing.T) {
	t.Parallel()

	pool := openFocus(t)

	e, err := New(pool, Options{MaxRangeDays: 7})
	if err != nil {
		t.Fatal(err)
	}

	begin := func() io.Writer {
		t.Error("begin was called")

		return io.Discard
	}

	if err := e.Export(t.Context(), november(), CSV, begin); err == nil {
		t.Error("a range of 30 days passed a limit of 7")
	}

	if err := e.Export(t.Context(), Filter{From: date("2026-11-01"), To: date("2026-11-02")}, "xlsx", begin); err == nil {
		t.Error("an unknown format passed")
	}

	pool.Close()

	if err := e.Export(t.Context(), Filter{From: date("2026-11-01"), To: date("2026-11-02")}, CSV, begin); err == nil {
		t.Error("an export from a closed pool succeeded")
	}
}

func TestExport_sample(t *testing.T) {
	t.Parallel()

	dir := os.Getenv("FOCUS_SAMPLE_DIR")
	if dir == "" {
		t.Skip("FOCUS_SAMPLE_DIR is not set; run mise run test:focus")
	}

	e, err := New(openFocus(t), Options{})
	if err != nil {
		t.Fatal(err)
	}

	for _, format := range []Format{CSV, Parquet} {
		if err := os.WriteFile(filepath.Join(dir, "focus."+string(format)), export(t, e, november(), format), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
