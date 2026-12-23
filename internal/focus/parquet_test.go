package focus

import (
	"bytes"
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/format"
)

func decimalText(b [costBytes]byte) string {
	n := new(big.Int).SetBytes(b[:])

	return new(big.Rat).SetFrac(n, costFactor).FloatString(costScale)
}

func TestWriteParquet_readBack(t *testing.T) {
	t.Parallel()

	var b bytes.Buffer
	if err := writeParquet(&b, Version14, seqOf(fixtureRows(), nil)); err != nil {
		t.Fatal(err)
	}

	got, err := parquet.Read[parquetRow](bytes.NewReader(b.Bytes()), int64(b.Len()))
	if err != nil {
		t.Fatal(err)
	}

	rows := fixtureRows()
	if len(got) != len(rows) {
		t.Fatalf("read %d rows, want %d", len(got), len(rows))
	}

	for i, r := range rows {
		expected, err := toParquet(r)
		if err != nil {
			t.Fatal(err)
		}

		if got[i] != expected {
			t.Errorf("row %d = %+v, want %+v", i, got[i], expected)
		}
	}

	if cost := decimalText(got[0].BilledCost); cost != "0.003146000000000000" {
		t.Errorf("BilledCost = %s, want 0.003146", cost)
	}

	if got[0].ChargeClass != nil || !got[0].ChargePeriodStart.Equal(rows[0].ChargePeriodStart) {
		t.Errorf("ChargeClass %v and ChargePeriodStart %v", got[0].ChargeClass, got[0].ChargePeriodStart)
	}
}

func TestWriteParquet_schema(t *testing.T) {
	t.Parallel()

	for _, v := range []Version{Version14, Version15} {
		t.Run(string(v), func(t *testing.T) {
			t.Parallel()

			var b bytes.Buffer
			if err := writeParquet(&b, v, seqOf(nil, nil)); err != nil {
				t.Fatal(err)
			}

			f, err := parquet.OpenFile(bytes.NewReader(b.Bytes()), int64(b.Len()))
			if err != nil {
				t.Fatal(err)
			}

			schema := f.Schema().String()
			for _, want := range []string{
				"BilledCost (DECIMAL(38,18))",
				"ConsumedQuantity (DECIMAL(18,0))",
				"ChargePeriodStart (TIMESTAMP(isAdjustedToUTC=true,unit=MILLIS))",
				"optional binary ChargeClass (STRING)",
				"binary SkuPriceDetails (STRING)",
			} {
				if !strings.Contains(schema, want) {
					t.Errorf("schema lacks %q:\n%s", want, schema)
				}
			}

			cols := names(columnsOf(v))
			fields := f.Schema().Fields()

			if len(fields) != len(cols) {
				t.Fatalf("%d columns, want %d", len(fields), len(cols))
			}

			for i, field := range fields {
				if field.Name() != cols[i] {
					t.Errorf("column %d is %s, want %s", i, field.Name(), cols[i])
				}
			}
		})
	}
}

func TestWriteParquet_compression(t *testing.T) {
	t.Parallel()

	for _, v := range []Version{Version14, Version15} {
		t.Run(string(v), func(t *testing.T) {
			t.Parallel()

			var b bytes.Buffer
			if err := writeParquet(&b, v, seqOf(fixtureRows(), nil)); err != nil {
				t.Fatal(err)
			}

			f, err := parquet.OpenFile(bytes.NewReader(b.Bytes()), int64(b.Len()))
			if err != nil {
				t.Fatal(err)
			}

			groups := f.Metadata().RowGroups
			if len(groups) == 0 {
				t.Fatal("no row group was written")
			}

			for _, g := range groups {
				if len(g.Columns) != len(columnsOf(v)) {
					t.Errorf("%d column chunks, want %d", len(g.Columns), len(columnsOf(v)))
				}

				for _, c := range g.Columns {
					if c.MetaData.Codec != format.Snappy {
						t.Errorf("column %v is written with %s, want %s", c.MetaData.PathInSchema, c.MetaData.Codec, format.Snappy)
					}
				}
			}
		})
	}
}

func TestWriteParquet_readBack15(t *testing.T) {
	t.Parallel()

	var b bytes.Buffer
	if err := writeParquet(&b, Version15, seqOf(fixtureRows(), nil)); err != nil {
		t.Fatal(err)
	}

	got, err := parquet.Read[parquetRow15](bytes.NewReader(b.Bytes()), int64(b.Len()))
	if err != nil {
		t.Fatal(err)
	}

	rows := fixtureRows()
	if len(got) != len(rows) {
		t.Fatalf("read %d rows, want %d", len(got), len(rows))
	}

	for i, r := range rows {
		expected, err := toParquet(r)
		if err != nil {
			t.Fatal(err)
		}

		if got[i].parquetRow != expected || got[i].CredentialID != nil || *got[i].PrincipalID != *r.PrincipalID ||
			*got[i].RequesterDetails != *r.RequesterDetails || got[i].SubAccountID != r.SubAccountID ||
			got[i].SubAccountName != r.SubAccountName || got[i].SubAccountType != r.SubAccountType {
			t.Errorf("row %d = %+v, want %+v", i, got[i], r)
		}
	}
}

func TestCostValue(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input         string
		expected      string
		expectedError bool
	}{
		{input: "0.0020460", expected: "0.002046000000000000"},
		{input: "0", expected: "0.000000000000000000"},
		{input: "12345678901234567890.123456789012345678", expected: "12345678901234567890.123456789012345678"},
		{input: "0.0000000000000000005", expected: "0.000000000000000001"},
		{input: "0.0000000000000000004", expected: "0.000000000000000000"},
		{input: "100000000000000000000", expectedError: true},
		{input: "-1", expectedError: true},
		{input: "free", expectedError: true},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			t.Parallel()

			b, err := costValue(tt.input)
			if (err != nil) != tt.expectedError {
				t.Fatalf("costValue(%q) error = %v", tt.input, err)
			}

			if !tt.expectedError && decimalText(b) != tt.expected {
				t.Errorf("costValue(%q) = %s, want %s", tt.input, decimalText(b), tt.expected)
			}
		})
	}
}

func TestWriteParquet_badRow(t *testing.T) {
	t.Parallel()

	rows := fixtureRows()
	rows[1].ConsumedQuantity = "1.5"

	if err := writeParquet(&bytes.Buffer{}, Version14, seqOf(rows, nil)); err == nil {
		t.Error("a quantity that is not whole was written")
	}

	broken := errors.New("connection reset")
	if err := writeParquet(&bytes.Buffer{}, Version15, seqOf(rows[:1], broken)); !errors.Is(err, broken) {
		t.Errorf("writeParquet() = %v, want the error of the rows", err)
	}
}
