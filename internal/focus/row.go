package focus

import (
	"encoding/json/jsontext"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Row is one row of the view focus_v1_4 or focus_v1_5. Decimals and JSON are kept as the exact
// text Postgres gives. CredentialID, PrincipalID, RequesterDetails, SubAccountID, SubAccountName
// and SubAccountType exist from FOCUS 1.5 on.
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
	SubAccountID        string
	SubAccountName      string
	SubAccountType      string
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
	column{"SubAccountId", plain, func(r *Row) any { return &r.SubAccountID }},
	column{"SubAccountName", plain, func(r *Row) any { return &r.SubAccountName }},
	column{"SubAccountType", plain, func(r *Row) any { return &r.SubAccountType }},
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

const dailyRowsSQL = `1 + (output_tokens > 0 OR cost_output_eur <> 0)::int
        + (cache_read_tokens > 0 OR cost_cache_read_eur <> 0)::int
        + (cache_write_tokens > 0 OR cost_cache_write_eur <> 0)::int`

const dailyWhereSQL = `
WHERE day >= $1 AND day < $2
    AND ($3 = '' OR caller_kind = $3)
    AND ($4 = '' OR cost_center = $4)
    AND ($5 = '' OR gateway = $5)
    AND ($6::jsonb IS NULL OR tags @> $6::jsonb)`

const countSQL = `SELECT coalesce(sum(` + dailyRowsSQL + `), 0)
FROM journal_daily` + dailyWhereSQL

const previewBoundSQL = `WITH per_day AS (
    SELECT day, sum(` + dailyRowsSQL + `) AS n FROM journal_daily` + dailyWhereSQL + `
    GROUP BY day
), last_day AS (
    SELECT day, before FROM (SELECT day, sum(n) OVER (ORDER BY day) - n AS before FROM per_day) AS d
    WHERE before < $7
    ORDER BY day DESC
    LIMIT 1
)
SELECT l.day, c.caller_kind, c.caller_id
FROM last_day AS l
CROSS JOIN LATERAL (
    SELECT caller_kind, caller_id
    FROM (
        SELECT caller_kind, caller_id, sum(n) OVER (ORDER BY caller_kind, caller_id) - n AS before
        FROM (
            SELECT caller_kind, caller_id, sum(` + dailyRowsSQL + `) AS n FROM journal_daily` + dailyWhereSQL + `
                AND day = l.day
            GROUP BY caller_kind, caller_id
        ) AS per_caller
    ) AS p
    WHERE l.before + p.before < $7
    ORDER BY caller_kind DESC, caller_id DESC
    LIMIT 1
) AS c`

const settingsSQL = `SELECT set_config('agentgateway_portal.billing_currency', $1, true),
    set_config('agentgateway_portal.billing_account_id', $2, true),
    set_config('agentgateway_portal.billing_account_name', $3, true),
    set_config('agentgateway_portal.provider_name', $4, true),
    set_config('agentgateway_portal.gateway_display_names', $5, true)`

const previewWhereSQL = `
    AND ("ChargePeriodStart" < $7
        OR ("Tags"->>'agentgateway/caller_kind', "Tags"->>'agentgateway/caller') <= ($8, $9))`

const orderSQL = `
ORDER BY "ChargePeriodStart", "Tags"->>'agentgateway/caller_kind', "Tags"->>'agentgateway/caller',
    "Tags"->>'agentgateway/cost_center', "ResourceId", "Tags"->>'agentgateway/client', "Tags"->>'agentgateway/gateway',
    "SkuPriceId", "Tags"`

var previewSQL = func() map[Version]string {
	out := map[Version]string{}
	for v, q := range selectFromSQL {
		out[v] = q + whereSQL + previewWhereSQL + orderSQL + "\nLIMIT $10"
	}

	return out
}()

var selectSQL = func() map[Version]string {
	out := map[Version]string{}
	for v, q := range selectFromSQL {
		out[v] = q + whereSQL + orderSQL
	}

	return out
}()

var selectFromSQL = func() map[Version]string {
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

		out[v] = `SELECT ` + strings.Join(list, ", ") + ` FROM ` + view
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
