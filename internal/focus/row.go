package focus

import (
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Row is one row of the view focus_v1_4. Decimals are kept as the exact text Postgres gives.
type Row struct {
	BilledCost          string
	BillingAccountID    string
	BillingAccountName  string
	BillingCurrency     string
	BillingPeriodEnd    time.Time
	BillingPeriodStart  time.Time
	ChargeCategory      string
	ChargeClass         *string
	ChargeDescription   string
	ChargeFrequency     string
	ChargePeriodEnd     time.Time
	ChargePeriodStart   time.Time
	ConsumedQuantity    string
	ConsumedUnit        string
	ContractedCost      string
	EffectiveCost       string
	HostProviderName    string
	InvoiceIssuerName   string
	ListCost            string
	PricingQuantity     string
	PricingUnit         string
	ResourceID          string
	ResourceName        string
	ResourceType        string
	ServiceCategory     string
	ServiceName         string
	ServiceProviderName string
	ServiceSubcategory  string
	SkuID               string
	SkuMeter            string
	SkuPriceDetails     string
	SkuPriceID          string
	Tags                string
}

var columns = [...]string{
	"BilledCost", "BillingAccountId", "BillingAccountName", "BillingCurrency", "BillingPeriodEnd",
	"BillingPeriodStart", "ChargeCategory", "ChargeClass", "ChargeDescription", "ChargeFrequency",
	"ChargePeriodEnd", "ChargePeriodStart", "ConsumedQuantity", "ConsumedUnit", "ContractedCost",
	"EffectiveCost", "HostProviderName", "InvoiceIssuerName", "ListCost", "PricingQuantity",
	"PricingUnit", "ResourceId", "ResourceName", "ResourceType", "ServiceCategory", "ServiceName",
	"ServiceProviderName", "ServiceSubcategory", "SkuId", "SkuMeter", "SkuPriceDetails", "SkuPriceId",
	"Tags",
}

var textColumns = map[string]bool{
	"BilledCost": true, "ConsumedQuantity": true, "ContractedCost": true, "EffectiveCost": true,
	"ListCost": true, "PricingQuantity": true, "SkuPriceDetails": true, "Tags": true,
}

const whereSQL = `
WHERE "ChargePeriodStart" >= $1 AND "ChargePeriodStart" < $2
    AND ($3 = '' OR "Tags"->>'agentgateway/caller_kind' = $3)
    AND ($4 = '' OR "Tags"->>'agentgateway/cost_center' = $4)`

const countSQL = `SELECT count(*) FROM focus_v1_4` + whereSQL

const settingsSQL = `SELECT set_config('agentgateway_portal.billing_currency', $1, true),
    set_config('agentgateway_portal.billing_account_id', $2, true),
    set_config('agentgateway_portal.billing_account_name', $3, true),
    set_config('agentgateway_portal.provider_name', $4, true)`

var selectSQL = func() string {
	cols := make([]string, len(columns))
	for i, c := range columns {
		cols[i] = pgx.Identifier{c}.Sanitize()
		if textColumns[c] {
			cols[i] += "::text"
		}
	}

	return `SELECT ` + strings.Join(cols, ", ") + ` FROM focus_v1_4` + whereSQL + `
ORDER BY "ChargePeriodStart", "Tags"->>'agentgateway/caller_kind', "Tags"->>'agentgateway/caller',
    "Tags"->>'agentgateway/cost_center', "ResourceId", "Tags"->>'agentgateway/client', "SkuPriceId"`
}()

func scan(rows pgx.Rows) (Row, error) {
	var r Row

	err := rows.Scan(
		&r.BilledCost, &r.BillingAccountID, &r.BillingAccountName, &r.BillingCurrency, &r.BillingPeriodEnd,
		&r.BillingPeriodStart, &r.ChargeCategory, &r.ChargeClass, &r.ChargeDescription, &r.ChargeFrequency,
		&r.ChargePeriodEnd, &r.ChargePeriodStart, &r.ConsumedQuantity, &r.ConsumedUnit, &r.ContractedCost,
		&r.EffectiveCost, &r.HostProviderName, &r.InvoiceIssuerName, &r.ListCost, &r.PricingQuantity,
		&r.PricingUnit, &r.ResourceID, &r.ResourceName, &r.ResourceType, &r.ServiceCategory, &r.ServiceName,
		&r.ServiceProviderName, &r.ServiceSubcategory, &r.SkuID, &r.SkuMeter, &r.SkuPriceDetails, &r.SkuPriceID,
		&r.Tags,
	)

	return r, err
}

func (r Row) cells() [len(columns)]any {
	return [...]any{
		decimal(r.BilledCost), r.BillingAccountID, r.BillingAccountName, r.BillingCurrency, r.BillingPeriodEnd,
		r.BillingPeriodStart, r.ChargeCategory, r.ChargeClass, r.ChargeDescription, r.ChargeFrequency,
		r.ChargePeriodEnd, r.ChargePeriodStart, decimal(r.ConsumedQuantity), r.ConsumedUnit, decimal(r.ContractedCost),
		decimal(r.EffectiveCost), r.HostProviderName, r.InvoiceIssuerName, decimal(r.ListCost), decimal(r.PricingQuantity),
		r.PricingUnit, r.ResourceID, r.ResourceName, r.ResourceType, r.ServiceCategory, r.ServiceName,
		r.ServiceProviderName, r.ServiceSubcategory, r.SkuID, r.SkuMeter, r.SkuPriceDetails, r.SkuPriceID,
		r.Tags,
	}
}

type decimal string
