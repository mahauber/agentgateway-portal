package focus

import (
	"encoding/json/jsontext"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Row is one row of the view focus_v1_4 or focus_v1_5. Decimals and JSON are kept as the exact
// text Postgres gives. CredentialID, PrincipalID and RequesterDetails exist from FOCUS 1.5 on.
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
	CredentialID        *string
	PrincipalID         *string
	RequesterDetails    *string
}

type kind int

const (
	plain kind = iota
	number
	object
)

type column struct {
	name  string
	kind  kind
	field func(*Row) any
}

var columns14 = []column{
	{"BilledCost", number, func(r *Row) any { return &r.BilledCost }},
	{"BillingAccountId", plain, func(r *Row) any { return &r.BillingAccountID }},
	{"BillingAccountName", plain, func(r *Row) any { return &r.BillingAccountName }},
	{"BillingCurrency", plain, func(r *Row) any { return &r.BillingCurrency }},
	{"BillingPeriodEnd", plain, func(r *Row) any { return &r.BillingPeriodEnd }},
	{"BillingPeriodStart", plain, func(r *Row) any { return &r.BillingPeriodStart }},
	{"ChargeCategory", plain, func(r *Row) any { return &r.ChargeCategory }},
	{"ChargeClass", plain, func(r *Row) any { return &r.ChargeClass }},
	{"ChargeDescription", plain, func(r *Row) any { return &r.ChargeDescription }},
	{"ChargeFrequency", plain, func(r *Row) any { return &r.ChargeFrequency }},
	{"ChargePeriodEnd", plain, func(r *Row) any { return &r.ChargePeriodEnd }},
	{"ChargePeriodStart", plain, func(r *Row) any { return &r.ChargePeriodStart }},
	{"ConsumedQuantity", number, func(r *Row) any { return &r.ConsumedQuantity }},
	{"ConsumedUnit", plain, func(r *Row) any { return &r.ConsumedUnit }},
	{"ContractedCost", number, func(r *Row) any { return &r.ContractedCost }},
	{"EffectiveCost", number, func(r *Row) any { return &r.EffectiveCost }},
	{"HostProviderName", plain, func(r *Row) any { return &r.HostProviderName }},
	{"InvoiceIssuerName", plain, func(r *Row) any { return &r.InvoiceIssuerName }},
	{"ListCost", number, func(r *Row) any { return &r.ListCost }},
	{"PricingQuantity", number, func(r *Row) any { return &r.PricingQuantity }},
	{"PricingUnit", plain, func(r *Row) any { return &r.PricingUnit }},
	{"ResourceId", plain, func(r *Row) any { return &r.ResourceID }},
	{"ResourceName", plain, func(r *Row) any { return &r.ResourceName }},
	{"ResourceType", plain, func(r *Row) any { return &r.ResourceType }},
	{"ServiceCategory", plain, func(r *Row) any { return &r.ServiceCategory }},
	{"ServiceName", plain, func(r *Row) any { return &r.ServiceName }},
	{"ServiceProviderName", plain, func(r *Row) any { return &r.ServiceProviderName }},
	{"ServiceSubcategory", plain, func(r *Row) any { return &r.ServiceSubcategory }},
	{"SkuId", plain, func(r *Row) any { return &r.SkuID }},
	{"SkuMeter", plain, func(r *Row) any { return &r.SkuMeter }},
	{"SkuPriceDetails", object, func(r *Row) any { return &r.SkuPriceDetails }},
	{"SkuPriceId", plain, func(r *Row) any { return &r.SkuPriceID }},
	{"Tags", object, func(r *Row) any { return &r.Tags }},
}

var columns15 = append(slices.Clip(columns14),
	column{"CredentialId", plain, func(r *Row) any { return &r.CredentialID }},
	column{"PrincipalId", plain, func(r *Row) any { return &r.PrincipalID }},
	column{"RequesterDetails", object, func(r *Row) any { return &r.RequesterDetails }},
)

var views = map[Version]string{Version14: "focus_v1_4", Version15: "focus_v1_5"}

func columnsOf(v Version) []column {
	if v == Version14 {
		return columns14
	}

	return columns15
}

func names(cols []column) []string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = c.name
	}

	return out
}

const whereSQL = `
WHERE "ChargePeriodStart" >= $1 AND "ChargePeriodStart" < $2
    AND ($3 = '' OR "Tags"->>'agentgateway/caller_kind' = $3)
    AND ($4 = '' OR "Tags"->>'agentgateway/cost_center' = $4)
    AND ($5 = '' OR "Tags"->>'agentgateway/gateway' = $5)
    AND ($6::jsonb IS NULL OR "Tags" @> $6::jsonb)`

const countSQL = `SELECT count(*) FROM focus_v1_5` + whereSQL

const settingsSQL = `SELECT set_config('agentgateway_portal.billing_currency', $1, true),
    set_config('agentgateway_portal.billing_account_id', $2, true),
    set_config('agentgateway_portal.billing_account_name', $3, true),
    set_config('agentgateway_portal.provider_name', $4, true)`

var previewSQL = func() map[Version]string {
	out := map[Version]string{}
	for v, q := range selectSQL {
		out[v] = q + "\nLIMIT $7"
	}

	return out
}()

var selectSQL = func() map[Version]string {
	out := map[Version]string{}

	for v, view := range views {
		cols := columnsOf(v)
		list := make([]string, len(cols))

		for i, c := range cols {
			list[i] = pgx.Identifier{c.name}.Sanitize()
			if c.kind != plain {
				list[i] += "::text"
			}
		}

		out[v] = `SELECT ` + strings.Join(list, ", ") + ` FROM ` + view + whereSQL + `
ORDER BY "ChargePeriodStart", "Tags"->>'agentgateway/caller_kind', "Tags"->>'agentgateway/caller',
    "Tags"->>'agentgateway/cost_center', "ResourceId", "Tags"->>'agentgateway/client', "Tags"->>'agentgateway/gateway',
    "SkuPriceId", "Tags"`
	}

	return out
}()

func scanner(v Version) func(pgx.Rows) (Row, error) {
	cols := columnsOf(v)

	return func(rows pgx.Rows) (Row, error) {
		var r Row

		dest := make([]any, len(cols))
		for i, c := range cols {
			dest[i] = c.field(&r)
		}

		err := rows.Scan(dest...)

		return r, err
	}
}

func cells(r Row, cols []column) []any {
	out := make([]any, len(cols))

	for i, c := range cols {
		switch p := c.field(&r).(type) {
		case *string:
			if c.kind == number {
				out[i] = decimal(*p)
			} else {
				out[i] = *p
			}
		case **string:
			out[i] = *p
		case *time.Time:
			out[i] = *p
		}
	}

	return out
}

type decimal string

// Record returns the columns of r in FOCUS version v by name: decimals and text as strings, times
// as RFC 3339 in UTC, null as nil, and the JSON columns SkuPriceDetails, Tags and
// RequesterDetails as jsontext.Value.
func Record(r Row, v Version) map[string]any {
	cols := columnsOf(v)
	out := make(map[string]any, len(cols))

	for i, value := range cells(r, cols) {
		switch x := value.(type) {
		case decimal:
			value = string(x)
		case *string:
			if x == nil {
				value = nil
			} else {
				value = *x
			}
		case time.Time:
			value = x.UTC().Format(time.RFC3339)
		}

		if s, ok := value.(string); ok && cols[i].kind == object {
			value = jsontext.Value(s)
		}

		out[cols[i].name] = value
	}

	return out
}
