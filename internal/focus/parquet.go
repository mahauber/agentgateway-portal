package focus

import (
	"errors"
	"fmt"
	"io"
	"iter"
	"math/big"
	"strconv"
	"time"

	"github.com/parquet-go/parquet-go"
)

const (
	costScale    = 18
	costBytes    = 16
	rowGroupRows = 10_000
)

var (
	costFactor = new(big.Int).Exp(big.NewInt(10), big.NewInt(costScale), nil)
	costLimit  = new(big.Int).Exp(big.NewInt(10), big.NewInt(38), nil)
	errCost    = errors.New("not a cost that fits DECIMAL(38, 18)")
)

type parquetRow struct {
	BilledCost          [costBytes]byte `parquet:"BilledCost,decimal(18:38)"`
	BillingAccountID    string          `parquet:"BillingAccountId"`
	BillingAccountName  string          `parquet:"BillingAccountName"`
	BillingCurrency     string          `parquet:"BillingCurrency"`
	BillingPeriodEnd    time.Time       `parquet:"BillingPeriodEnd,timestamp(millisecond:utc)"`
	BillingPeriodStart  time.Time       `parquet:"BillingPeriodStart,timestamp(millisecond:utc)"`
	ChargeCategory      string          `parquet:"ChargeCategory"`
	ChargeClass         *string         `parquet:"ChargeClass,optional"`
	ChargeDescription   string          `parquet:"ChargeDescription"`
	ChargeFrequency     string          `parquet:"ChargeFrequency"`
	ChargePeriodEnd     time.Time       `parquet:"ChargePeriodEnd,timestamp(millisecond:utc)"`
	ChargePeriodStart   time.Time       `parquet:"ChargePeriodStart,timestamp(millisecond:utc)"`
	ConsumedQuantity    int64           `parquet:"ConsumedQuantity,decimal(0:18)"`
	ConsumedUnit        string          `parquet:"ConsumedUnit"`
	ContractedCost      [costBytes]byte `parquet:"ContractedCost,decimal(18:38)"`
	EffectiveCost       [costBytes]byte `parquet:"EffectiveCost,decimal(18:38)"`
	HostProviderName    string          `parquet:"HostProviderName"`
	InvoiceIssuerName   string          `parquet:"InvoiceIssuerName"`
	ListCost            [costBytes]byte `parquet:"ListCost,decimal(18:38)"`
	PricingQuantity     int64           `parquet:"PricingQuantity,decimal(0:18)"`
	PricingUnit         string          `parquet:"PricingUnit"`
	ResourceID          string          `parquet:"ResourceId"`
	ResourceName        string          `parquet:"ResourceName"`
	ResourceType        string          `parquet:"ResourceType"`
	ServiceCategory     string          `parquet:"ServiceCategory"`
	ServiceName         string          `parquet:"ServiceName"`
	ServiceProviderName string          `parquet:"ServiceProviderName"`
	ServiceSubcategory  string          `parquet:"ServiceSubcategory"`
	SkuID               string          `parquet:"SkuId"`
	SkuMeter            string          `parquet:"SkuMeter"`
	SkuPriceDetails     string          `parquet:"SkuPriceDetails"`
	SkuPriceID          string          `parquet:"SkuPriceId"`
	Tags                string          `parquet:"Tags"`
}

type parquetRow15 struct {
	parquetRow

	CredentialID     *string `parquet:"CredentialId,optional"`
	PrincipalID      *string `parquet:"PrincipalId,optional"`
	RequesterDetails *string `parquet:"RequesterDetails,optional"`
	SubAccountID     string  `parquet:"SubAccountId"`
	SubAccountName   string  `parquet:"SubAccountName"`
	SubAccountType   string  `parquet:"SubAccountType"`
}

func writeParquet(w io.Writer, v Version, rows iter.Seq2[Row, error]) error {
	if v == Version14 {
		return writeRows(w, rows, toParquet)
	}

	return writeRows(w, rows, toParquet15)
}

func writeRows[T any](w io.Writer, rows iter.Seq2[Row, error], convert func(Row) (T, error)) error {
	pw := parquet.NewGenericWriter[T](w, parquet.MaxRowsPerRowGroup(rowGroupRows), parquet.Compression(&parquet.Snappy))
	batch := make([]T, 0, flushEvery)

	write := func() error {
		if _, err := pw.Write(batch); err != nil {
			return err
		}

		batch = batch[:0]

		return nil
	}

	for r, err := range rows {
		if err != nil {
			return err
		}

		p, err := convert(r)
		if err != nil {
			return err
		}

		if batch = append(batch, p); len(batch) == cap(batch) {
			if err := write(); err != nil {
				return err
			}
		}
	}

	if err := write(); err != nil {
		return err
	}

	return pw.Close()
}

func toParquet(r Row) (parquetRow, error) {
	var errs []error

	cost := func(s string) [costBytes]byte {
		b, err := costValue(s)
		errs = append(errs, err)

		return b
	}

	quantity := func(s string) int64 {
		n, err := strconv.ParseInt(s, 10, 64)
		errs = append(errs, err)

		return n
	}

	p := parquetRow{
		BilledCost: cost(r.BilledCost), BillingAccountID: r.BillingAccountID, BillingAccountName: r.BillingAccountName,
		BillingCurrency: r.BillingCurrency, BillingPeriodEnd: r.BillingPeriodEnd.UTC(),
		BillingPeriodStart: r.BillingPeriodStart.UTC(), ChargeCategory: r.ChargeCategory, ChargeClass: r.ChargeClass,
		ChargeDescription: r.ChargeDescription, ChargeFrequency: r.ChargeFrequency,
		ChargePeriodEnd: r.ChargePeriodEnd.UTC(), ChargePeriodStart: r.ChargePeriodStart.UTC(),
		ConsumedQuantity: quantity(r.ConsumedQuantity), ConsumedUnit: r.ConsumedUnit,
		ContractedCost: cost(r.ContractedCost), EffectiveCost: cost(r.EffectiveCost),
		HostProviderName: r.HostProviderName, InvoiceIssuerName: r.InvoiceIssuerName, ListCost: cost(r.ListCost),
		PricingQuantity: quantity(r.PricingQuantity), PricingUnit: r.PricingUnit, ResourceID: r.ResourceID,
		ResourceName: r.ResourceName, ResourceType: r.ResourceType, ServiceCategory: r.ServiceCategory,
		ServiceName: r.ServiceName, ServiceProviderName: r.ServiceProviderName,
		ServiceSubcategory: r.ServiceSubcategory, SkuID: r.SkuID, SkuMeter: r.SkuMeter,
		SkuPriceDetails: r.SkuPriceDetails, SkuPriceID: r.SkuPriceID, Tags: r.Tags,
	}

	if err := errors.Join(errs...); err != nil {
		return parquetRow{}, fmt.Errorf("row of %s on %s: %w", r.SkuPriceID, r.ChargePeriodStart.Format(time.DateOnly), err)
	}

	return p, nil
}

func toParquet15(r Row) (parquetRow15, error) {
	p, err := toParquet(r)

	return parquetRow15{
		parquetRow: p, CredentialID: r.CredentialID, PrincipalID: r.PrincipalID, RequesterDetails: r.RequesterDetails,
		SubAccountID: r.SubAccountID, SubAccountName: r.SubAccountName, SubAccountType: r.SubAccountType,
	}, err
}

func costValue(s string) ([costBytes]byte, error) {
	var out [costBytes]byte

	r, ok := new(big.Rat).SetString(s)
	if !ok || r.Sign() < 0 {
		return out, fmt.Errorf("%q: %w", s, errCost)
	}

	scaled := new(big.Rat).Mul(r, new(big.Rat).SetInt(costFactor))
	q, m := new(big.Int).QuoRem(scaled.Num(), scaled.Denom(), new(big.Int))

	if new(big.Int).Mul(m, big.NewInt(2)).Cmp(scaled.Denom()) >= 0 {
		q.Add(q, big.NewInt(1))
	}

	if q.Cmp(costLimit) >= 0 {
		return out, fmt.Errorf("%q: %w", s, errCost)
	}

	q.FillBytes(out[:])

	return out, nil
}
