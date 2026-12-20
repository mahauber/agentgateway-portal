//go:build integration

package focus

import (
	"math/big"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func viewLines(t *testing.T, tx pgx.Tx, view string) string {
	t.Helper()

	rows, err := tx.Query(t.Context(), `SELECT to_jsonb(f)::text FROM `+pgx.Identifier{view}.Sanitize()+` f
		ORDER BY "ChargePeriodStart", "Tags"::text, "ResourceId", "SkuPriceId"`)
	if err != nil {
		t.Fatal(err)
	}

	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}

	return strings.Join(lines, "\n") + "\n"
}

func TestView_golden(t *testing.T) {
	t.Parallel()

	pool := openFocus(t)

	for _, view := range views {
		t.Run(view, func(t *testing.T) {
			t.Parallel()

			tx, err := pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(t.Context()) }()

			if _, err := tx.Exec(t.Context(), "SET LOCAL TimeZone = 'UTC'"); err != nil {
				t.Fatal(err)
			}

			got := viewLines(t, tx, view)

			golden := "testdata/" + view + ".golden"
			if *update {
				if err := os.WriteFile(golden, []byte(got), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			expected, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}

			if got != string(expected) {
				t.Errorf("view rows differ from %s:\n%s", golden, got)
			}
		})
	}
}

func TestView_sameRows(t *testing.T) {
	t.Parallel()

	pool := openFocus(t)

	var diff int64
	if err := pool.QueryRow(t.Context(), `WITH v14 AS (
			SELECT "BilledCost", "ChargeDescription", "ChargePeriodStart", "ConsumedQuantity", "ResourceId",
				"SkuPriceId", "SkuMeter", "Tags", "SkuPriceDetails"->>'x_ModelId' AS model,
				"SkuPriceDetails"->>'x_TokenDirection' AS direction, "SkuPriceDetails"->>'x_TokenCacheAction' AS cache
			FROM focus_v1_4
		), v15 AS (
			SELECT "BilledCost", "ChargeDescription", "ChargePeriodStart", "ConsumedQuantity", "ResourceId",
				"SkuPriceId", "SkuMeter", "Tags", "SkuPriceDetails"->>'ModelId', "SkuPriceDetails"->>'TokenDirection',
				"SkuPriceDetails"->>'TokenCacheAction'
			FROM focus_v1_5
		)
		SELECT count(*) FROM ((SELECT * FROM v14 EXCEPT ALL SELECT * FROM v15)
			UNION ALL (SELECT * FROM v15 EXCEPT ALL SELECT * FROM v14)) d`).Scan(&diff); err != nil {
		t.Fatal(err)
	}

	if diff != 0 {
		t.Errorf("%d rows differ between focus_v1_4 and focus_v1_5 beyond the key names", diff)
	}

	var bad int64
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM focus_v1_5
		WHERE "CredentialId" IS NOT NULL
			OR "PrincipalId" <> ("Tags"->>'agentgateway/caller_kind') || ':' || ("Tags"->>'agentgateway/caller')
			OR jsonb_array_length("RequesterDetails") <> 1
			OR "RequesterDetails"->0->>'key' <> 'Principal'
			OR "RequesterDetails"->0->'value'->>'Type' IS NULL
			OR "SubAccountId" <> ("Tags"->>'agentgateway/gateway')
			OR "SubAccountName" <> "SubAccountId"
			OR "SubAccountType" <> 'Gateway'
			OR "SkuPriceDetails" ?| array['x_ModelId', 'x_TokenDirection', 'x_TokenCacheAction']`).Scan(&bad); err != nil {
		t.Fatal(err)
	}

	if bad != 0 {
		t.Errorf("%d rows of focus_v1_5 have a credential, a principal unlike their caller, bad requester details, bad sub accounts or x_ keys", bad)
	}
}

func TestView_settings(t *testing.T) {
	t.Parallel()

	pool := openFocus(t)

	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()

	if _, err := tx.Exec(t.Context(), `SELECT set_config('agentgateway_portal.billing_currency', 'USD', true),
		set_config('agentgateway_portal.billing_account_id', 'acct-1', true),
		set_config('agentgateway_portal.billing_account_name', 'Example Ltd', true),
		set_config('agentgateway_portal.provider_name', 'Example IT', true),
		set_config('agentgateway_portal.gateway_display_names', '{"default": "Production", "staging": "Staging"}', true)`); err != nil {
		t.Fatal(err)
	}

	for _, view := range views {
		checkSettings(t, tx, view)
	}

	rows, err := tx.Query(t.Context(), `SELECT format('%s, %s, %s: %s', "SubAccountId", "SubAccountName", "SubAccountType", count(*))
		FROM focus_v1_5 GROUP BY "SubAccountId", "SubAccountName", "SubAccountType" ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}

	subAccounts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{"default, Production, Gateway: 13", "staging, Staging, Gateway: 1"}; !slices.Equal(subAccounts, want) {
		t.Errorf("focus_v1_5: sub accounts %q, want %q", subAccounts, want)
	}

	if _, err := tx.Exec(t.Context(), "SET LOCAL TimeZone = 'Pacific/Kiritimati'"); err != nil {
		t.Fatal(err)
	}

	for _, view := range views {
		checkMidnight(t, tx, view)
	}
}

func checkSettings(t *testing.T, tx pgx.Tx, view string) {
	t.Helper()

	var currency, id, name, host, issuer, service string
	if err := tx.QueryRow(t.Context(), `SELECT DISTINCT "BillingCurrency", "BillingAccountId", "BillingAccountName",
		"HostProviderName", "InvoiceIssuerName", "ServiceProviderName" FROM `+view).Scan(
		&currency, &id, &name, &host, &issuer, &service); err != nil {
		t.Fatal(err)
	}

	if currency != "USD" || id != "acct-1" || name != "Example Ltd" || host != "Example IT" || issuer != host || service != host {
		t.Errorf("%s: settings gave %s, %s, %s, %s, %s, %s", view, currency, id, name, host, issuer, service)
	}
}

func checkMidnight(t *testing.T, tx pgx.Tx, view string) {
	t.Helper()

	var shifted int64
	if err := tx.QueryRow(t.Context(), `SELECT count(*) FROM `+view+`
		WHERE extract(epoch FROM "ChargePeriodStart")::bigint % 86400 <> 0
		OR extract(epoch FROM "BillingPeriodStart")::bigint % 86400 <> 0
		OR extract(epoch FROM "ChargePeriodEnd" - "ChargePeriodStart") <> 86400`).Scan(&shifted); err != nil {
		t.Fatal(err)
	}

	if shifted != 0 {
		t.Errorf("%s: %d rows do not start at midnight UTC under a session time zone of +14:00", view, shifted)
	}
}

func TestView_costPerDirection(t *testing.T) {
	t.Parallel()

	pool := openFocus(t)

	var diff int64
	if err := pool.QueryRow(t.Context(), `WITH journal AS (
			SELECT day, sum(cost_eur - cost_output_eur - cost_cache_read_eur - cost_cache_write_eur) AS input,
				sum(cost_output_eur) AS output,
				sum(cost_cache_read_eur) AS cache_read, sum(cost_cache_write_eur) AS cache_write
			FROM journal_daily GROUP BY day
		), view AS (
			SELECT "ChargePeriodStart"::date AS day,
				coalesce(sum("BilledCost") FILTER (WHERE "SkuPriceDetails"->>'x_TokenCacheAction' = 'Uncached'), 0) AS input,
				coalesce(sum("BilledCost") FILTER (WHERE "SkuPriceDetails"->>'x_TokenDirection' = 'Output'), 0) AS output,
				coalesce(sum("BilledCost") FILTER (WHERE "SkuPriceDetails"->>'x_TokenCacheAction' = 'Read'), 0) AS cache_read,
				coalesce(sum("BilledCost") FILTER (WHERE "SkuPriceDetails"->>'x_TokenCacheAction' = 'Write'), 0) AS cache_write
			FROM focus_v1_4 GROUP BY 1
		)
		SELECT count(*) FROM ((SELECT * FROM journal EXCEPT SELECT * FROM view)
			UNION ALL (SELECT * FROM view EXCEPT SELECT * FROM journal)) d`).Scan(&diff); err != nil {
		t.Fatal(err)
	}

	if diff != 0 {
		t.Errorf("%d days differ between the cost per direction of the view and of the journal", diff)
	}
}

func TestView_costSumsEqualJournal(t *testing.T) {
	t.Parallel()

	pool := openFocus(t)

	for _, view := range views {
		var sum, daily string
		if err := pool.QueryRow(t.Context(), `SELECT (SELECT sum("BilledCost") FROM `+view+`)::text,
			(SELECT sum(cost_eur) FROM journal_daily)::text`).Scan(&sum, &daily); err != nil {
			t.Fatal(err)
		}

		v, _ := new(big.Rat).SetString(sum)
		d, _ := new(big.Rat).SetString(daily)

		if v == nil || d == nil || v.Cmp(d) != 0 {
			t.Errorf("%s: sum of BilledCost = %s, journal_daily = %s", view, sum, daily)
		}

		var tokens, consumed int64
		if err := pool.QueryRow(t.Context(), `SELECT
			(SELECT sum(greatest(input_tokens - cache_read_tokens - cache_write_tokens, 0) + output_tokens
				+ cache_read_tokens + cache_write_tokens) FROM journal_daily)::bigint,
			(SELECT sum("ConsumedQuantity") FROM `+view+`)::bigint`).Scan(&tokens, &consumed); err != nil {
			t.Fatal(err)
		}

		if tokens != consumed {
			t.Errorf("%s: ConsumedQuantity sums to %d, the journal's disjoint token counts to %d", view, consumed, tokens)
		}
	}
}
