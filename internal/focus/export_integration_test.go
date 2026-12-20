//go:build integration

package focus

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"maps"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"

	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func export(t *testing.T, e *Exporter, f Filter, v Version, format Format) []byte {
	t.Helper()

	var b bytes.Buffer

	began := false
	begin := func() io.Writer {
		began = true

		return &b
	}

	if err := e.Export(t.Context(), f, v, format, begin); err != nil {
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

	for _, v := range []Version{Version14, Version15} {
		t.Run(string(v), func(t *testing.T) {
			t.Parallel()

			out := export(t, e, november(), v, CSV)

			golden := "testdata/export_v" + strings.ReplaceAll(string(v), ".", "_") + ".csv.golden"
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
		})
	}
}

func TestExport_parquet(t *testing.T) {
	t.Parallel()

	e, err := New(openFocus(t), Options{Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}

	out14 := export(t, e, november(), Version14, Parquet)

	rows14, err := parquet.Read[parquetRow](bytes.NewReader(out14), int64(len(out14)))
	if err != nil {
		t.Fatal(err)
	}

	out15 := export(t, e, november(), Version15, Parquet)

	rows15, err := parquet.Read[parquetRow15](bytes.NewReader(out15), int64(len(out15)))
	if err != nil {
		t.Fatal(err)
	}

	if len(rows14) != 14 || len(rows15) != 14 {
		t.Fatalf("read %d and %d rows, want 14 each", len(rows14), len(rows15))
	}

	csv14, err := csv.NewReader(bytes.NewReader(export(t, e, november(), Version14, CSV))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	csv15, err := csv.NewReader(bytes.NewReader(export(t, e, november(), Version15, CSV))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	for i, p := range rows14 {
		checkParquetRow(t, i, p, csv14[i+1])
	}

	for i, p := range rows15 {
		c := csv15[i+1]
		checkParquetRow(t, i, p.parquetRow, c)

		if p.CredentialID != nil || defuse(*p.PrincipalID) != c[34] || *p.RequesterDetails != c[35] ||
			p.SubAccountID != c[36] || p.SubAccountName != c[37] || p.SubAccountType != c[38] {
			t.Errorf("row %d of 1.5 differs from the CSV: %v %v", i, *p.PrincipalID, *p.RequesterDetails)
		}
	}
}

func checkParquetRow(t *testing.T, i int, p parquetRow, c []string) {
	t.Helper()

	cost, _ := new(big.Rat).SetString(c[0])
	if got := new(big.Rat).SetFrac(new(big.Int).SetBytes(p.BilledCost[:]), costFactor); got.Cmp(roundTo18(cost)) != 0 {
		t.Errorf("row %d: Parquet cost %s, CSV %s", i, got.FloatString(18), c[0])
	}

	if p.BillingCurrency != "USD" || defuse(p.SkuPriceID) != c[31] || p.SkuPriceDetails != c[30] || p.Tags != c[32] ||
		p.ChargePeriodStart.UTC().Format("2006-01-02T15:04:05Z") != c[11] {
		t.Errorf("row %d differs from the CSV: %+v", i, p)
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

	tests := []struct {
		name     string
		filter   Filter
		expected int
	}{
		{name: "all", filter: november(), expected: 14},
		{name: "virtual keys", filter: Filter{From: date("2026-11-01"), To: date("2026-11-30"), CallerKind: usage.VirtualKey}, expected: 9},
		{name: "cost centre", filter: Filter{From: date("2026-11-01"), To: date("2026-11-30"), CostCenter: "4711"}, expected: 2},
		{name: "one day", filter: Filter{From: date("2026-11-03"), To: date("2026-11-03")}, expected: 4},
		{name: "last day", filter: Filter{From: date("2026-11-30"), To: date("2026-11-30")}, expected: 3},
		{name: "nothing", filter: Filter{From: date("2026-10-01"), To: date("2026-10-31")}, expected: 0},
		{name: "default gateway", filter: Filter{From: date("2026-11-01"), To: date("2026-11-30"), Gateway: "default"}, expected: 13},
		{name: "another gateway", filter: Filter{From: date("2026-11-01"), To: date("2026-11-30"), Gateway: "staging"}, expected: 1},
		{name: "a gateway without calls", filter: Filter{From: date("2026-11-01"), To: date("2026-11-30"), Gateway: "lab"}, expected: 0},
	}

	e, err := New(openFocus(t), Options{MaxConcurrent: 2 * len(tests)})
	if err != nil {
		t.Fatal(err)
	}

	for _, v := range []Version{Version14, Version15} {
		for _, tt := range tests {
			t.Run(string(v)+" "+tt.name, func(t *testing.T) {
				t.Parallel()

				records, err := csv.NewReader(bytes.NewReader(export(t, e, tt.filter, v, CSV))).ReadAll()
				if err != nil {
					t.Fatal(err)
				}

				if len(records)-1 != tt.expected {
					t.Errorf("%d rows, want %d", len(records)-1, tt.expected)
				}

				if n, err := e.Count(t.Context(), tt.filter); err != nil || n != int64(tt.expected) {
					t.Errorf("Count() = %d, %v; want %d", n, err, tt.expected)
				}
			})
		}
	}
}

func TestExport_metadata(t *testing.T) {
	t.Parallel()

	pool := openFocus(t)
	tagged := journal.Entry{
		OccurredAt: time.Date(2026, time.November, 5, 9, 0, 0, 0, time.UTC), RequestID: "t1", CallerKind: usage.VirtualKey,
		CallerID: "team-search", CostCenter: "CC-1001", Model: "low", RealModel: "spark-base", InputTokens: 100, OutputTokens: 10,
		CostEUR: "0.01", HTTPStatus: 200, Client: "openai", Tags: map[string]string{"project": "search", "environment": "prod"},
		Split: journal.Split{Input: "0.006", Output: "0.004", CacheRead: "0", CacheWrite: "0"},
	}

	if _, err := journal.New(pool, journal.Retention{EventMonths: 13, DailyMonths: 13}).Write(t.Context(), []journal.Entry{tagged}); err != nil {
		t.Fatal(err)
	}

	e, err := New(pool, Options{})
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		metadata map[string]string
		expected int64
	}{
		{nil, 16},
		{map[string]string{"project": "search"}, 2},
		{map[string]string{"project": "search", "environment": "prod"}, 2},
		{map[string]string{"project": "other"}, 0},
	} {
		f := november()
		f.Metadata = tt.metadata

		if n, err := e.Count(t.Context(), f); err != nil || n != tt.expected {
			t.Errorf("Count(%v) = %d, %v; want %d", tt.metadata, n, err, tt.expected)
		}
	}

	f := november()
	f.Metadata = map[string]string{"project": "search"}

	rows, err := e.Preview(t.Context(), f, Version15, 10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("Preview() = %d rows, %v; want 2", len(rows), err)
	}

	for _, r := range rows {
		if !strings.Contains(r.Tags, `"agentgateway/project": "search"`) || !strings.Contains(r.Tags, `"agentgateway/environment": "prod"`) {
			t.Errorf("Tags = %s, want the key's metadata", r.Tags)
		}
	}

	f.Metadata = map[string]string{"cost_center": "CC-1001"}
	if err := e.Check(f); !errors.Is(err, ErrMetadata) {
		t.Errorf("Check() of a reserved name = %v, want ErrMetadata", err)
	}
}

func TestExporterCount(t *testing.T) {
	t.Parallel()

	e, err := New(openFocus(t), Options{})
	if err != nil {
		t.Fatal(err)
	}

	if n, err := e.Count(t.Context(), november()); err != nil || n != 14 {
		t.Errorf("Count() = %d, %v; want 14", n, err)
	}

	if n, err := e.Count(t.Context(), Filter{From: date("2000-01-01"), To: date("2999-12-31")}); err != nil || n != 14 {
		t.Errorf("Count() of a millennium = %d, %v; want 14", n, err)
	}
}

type subAccount struct {
	principal, id, name, kind string
}

func checkSubAccounts(t *testing.T, source string, got []subAccount, names map[string]string) {
	t.Helper()

	perGateway := map[string]int{}

	for i, s := range got {
		perGateway[s.id]++

		id := "default"
		if s.principal == "machine:eval-runner" {
			id = "staging"
		}

		if s.id != id || s.name != names[id] || s.kind != "Gateway" {
			t.Errorf("%s row %d of %s: sub account %q, %q, %q; want %q, %q, Gateway", source, i, s.principal, s.id, s.name, s.kind, id, names[id])
		}
	}

	if want := map[string]int{"default": 13, "staging": 1}; !maps.Equal(perGateway, want) {
		t.Errorf("%s: rows per SubAccountId %v, want %v", source, perGateway, want)
	}
}

func TestExport_subAccounts(t *testing.T) {
	t.Parallel()

	pool := openFocus(t)

	tests := []struct {
		name     string
		opts     Options
		expected map[string]string
	}{
		{
			name:     "display names",
			opts:     Options{GatewayDisplayNames: map[string]string{"default": "Production", "staging": "Staging", "lab": "Lab"}},
			expected: map[string]string{"default": "Production", "staging": "Staging"},
		},
		{
			name:     "an empty display name",
			opts:     Options{GatewayDisplayNames: map[string]string{"default": "Production", "staging": ""}},
			expected: map[string]string{"default": "Production", "staging": "staging"},
		},
		{
			name:     "no display names",
			expected: map[string]string{"default": "default", "staging": "staging"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e, err := New(pool, tt.opts)
			if err != nil {
				t.Fatal(err)
			}

			rows, err := e.Preview(t.Context(), november(), Version15, MaxPreviewRows)
			if err != nil {
				t.Fatal(err)
			}

			preview := make([]subAccount, 0, len(rows))
			for _, r := range rows {
				preview = append(preview, subAccount{*r.PrincipalID, r.SubAccountID, r.SubAccountName, r.SubAccountType})
			}

			checkSubAccounts(t, "preview", preview, tt.expected)

			records, err := csv.NewReader(bytes.NewReader(export(t, e, november(), Version15, CSV))).ReadAll()
			if err != nil {
				t.Fatal(err)
			}

			if !slices.Equal(records[0][36:], []string{"SubAccountId", "SubAccountName", "SubAccountType"}) {
				t.Fatalf("CSV header ends with %q", records[0][36:])
			}

			fromCSV := make([]subAccount, 0, len(records)-1)
			for _, r := range records[1:] {
				fromCSV = append(fromCSV, subAccount{r[34], r[36], r[37], r[38]})
			}

			checkSubAccounts(t, "CSV", fromCSV, tt.expected)

			out := export(t, e, november(), Version15, Parquet)

			parquetRows, err := parquet.Read[parquetRow15](bytes.NewReader(out), int64(len(out)))
			if err != nil {
				t.Fatal(err)
			}

			fromParquet := make([]subAccount, 0, len(parquetRows))
			for _, p := range parquetRows {
				fromParquet = append(fromParquet, subAccount{*p.PrincipalID, p.SubAccountID, p.SubAccountName, p.SubAccountType})
			}

			checkSubAccounts(t, "Parquet", fromParquet, tt.expected)
		})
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

	if err := e.Export(t.Context(), november(), DefaultVersion, CSV, begin); err == nil {
		t.Error("a range of 30 days passed a limit of 7")
	}

	if err := e.Export(t.Context(), Filter{From: date("2026-11-01"), To: date("2026-11-02")}, DefaultVersion, "xlsx", begin); err == nil {
		t.Error("an unknown format passed")
	}

	for _, v := range []Version{"1.3", "v1.5", "1.50", ""} {
		if err := e.Export(t.Context(), Filter{From: date("2026-11-01"), To: date("2026-11-02")}, v, CSV, begin); !errors.Is(err, ErrVersion) {
			t.Errorf("version %q: %v, want ErrVersion", v, err)
		}
	}

	pool.Close()

	if err := e.Export(t.Context(), Filter{From: date("2026-11-01"), To: date("2026-11-02")}, DefaultVersion, CSV, begin); err == nil {
		t.Error("an export from a closed pool succeeded")
	}
}

type blockingWriter struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingWriter) Write(p []byte) (int, error) {
	select {
	case b.started <- struct{}{}:
		<-b.release
	case <-b.release:
	}

	return len(p), nil
}

func TestExport_busy(t *testing.T) {
	t.Parallel()

	const limit = 2

	e, err := New(openFocus(t), Options{MaxConcurrent: limit})
	if err != nil {
		t.Fatal(err)
	}

	bw := &blockingWriter{started: make(chan struct{}), release: make(chan struct{})}
	errs := make(chan error, limit)

	for range limit {
		go func() {
			errs <- e.Export(t.Context(), november(), DefaultVersion, CSV, func() io.Writer { return bw })
		}()
	}

	for range limit {
		<-bw.started
	}

	began := false
	if err := e.Export(t.Context(), november(), DefaultVersion, CSV, func() io.Writer {
		began = true

		return io.Discard
	}); !errors.Is(err, ErrBusy) || began {
		t.Errorf("export beyond the limit = %v, began %t; want ErrBusy before it begins", err, began)
	}

	close(bw.release)

	for range limit {
		if err := <-errs; err != nil {
			t.Errorf("export within the limit: %v", err)
		}
	}

	export(t, e, november(), DefaultVersion, CSV)
}

func TestExporterPreview(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		filter   Filter
		limit    int
		expected int
	}{
		{name: "first row", filter: november(), limit: 1, expected: 1},
		{name: "first caller", filter: november(), limit: 2, expected: 2},
		{name: "first four", filter: november(), limit: 4, expected: 4},
		{name: "past the first day", filter: november(), limit: 7, expected: 7},
		{name: "up to the last day", filter: november(), limit: 14, expected: 14},
		{name: "more than there are", filter: november(), limit: MaxPreviewRows, expected: 14},
		{name: "virtual keys", filter: Filter{From: date("2026-11-01"), To: date("2026-11-30"), CallerKind: usage.VirtualKey}, limit: 3, expected: 3},
		{name: "cost centre", filter: Filter{From: date("2026-11-01"), To: date("2026-11-30"), CostCenter: "4711"}, limit: 10, expected: 2},
		{name: "nothing", filter: Filter{From: date("2026-10-01"), To: date("2026-10-31")}, limit: 4, expected: 0},
	}

	e, err := New(openFocus(t), Options{Currency: "USD", MaxConcurrent: 2 * len(tests)})
	if err != nil {
		t.Fatal(err)
	}

	for _, v := range []Version{Version14, Version15} {
		for _, tt := range tests {
			t.Run(string(v)+" "+tt.name, func(t *testing.T) {
				t.Parallel()

				rows, err := e.Preview(t.Context(), tt.filter, v, tt.limit)
				if err != nil || len(rows) != tt.expected {
					t.Fatalf("Preview() = %d rows, %v; want %d", len(rows), err, tt.expected)
				}

				records, err := csv.NewReader(bytes.NewReader(export(t, e, tt.filter, v, CSV))).ReadAll()
				if err != nil {
					t.Fatal(err)
				}

				for i, r := range rows {
					if got := record(r, columnsOf(v)); !slices.Equal(got, records[i+1]) {
						t.Errorf("row %d of the preview differs from the export:\n%v\n%v", i, got, records[i+1])
					}

					if r.BillingCurrency != "USD" {
						t.Errorf("row %d: BillingCurrency %s, want USD", i, r.BillingCurrency)
					}
				}
			})
		}
	}
}

func TestExporterPreview_whileBusy(t *testing.T) {
	t.Parallel()

	const limit = 2

	e, err := New(openFocus(t), Options{MaxConcurrent: limit})
	if err != nil {
		t.Fatal(err)
	}

	bw := &blockingWriter{started: make(chan struct{}), release: make(chan struct{})}
	errs := make(chan error, limit)

	for range limit {
		go func() {
			errs <- e.Export(t.Context(), november(), DefaultVersion, CSV, func() io.Writer { return bw })
		}()
	}

	for range limit {
		<-bw.started
	}

	if rows, err := e.Preview(t.Context(), november(), DefaultVersion, 4); err != nil || len(rows) != 4 {
		t.Errorf("Preview() while %d exports run = %d rows, %v; want 4", limit, len(rows), err)
	}

	close(bw.release)

	for range limit {
		if err := <-errs; err != nil {
			t.Errorf("export: %v", err)
		}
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

	for _, v := range []Version{Version14, Version15} {
		for _, format := range []Format{CSV, Parquet} {
			name := filepath.Join(dir, "focus-"+string(v)+"."+string(format))
			if err := os.WriteFile(name, export(t, e, november(), v, format), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}
