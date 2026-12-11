//go:build integration

package focus

import (
	"math/big"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func viewLines(t *testing.T, tx pgx.Tx) string {
	t.Helper()

	rows, err := tx.Query(t.Context(), `SELECT to_jsonb(f)::text FROM focus_v1_4 f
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

	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()

	if _, err := tx.Exec(t.Context(), "SET LOCAL TimeZone = 'UTC'"); err != nil {
		t.Fatal(err)
	}

	got := viewLines(t, tx)

	const golden = "testdata/focus_v1_4.golden"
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
		set_config('agentgateway_portal.provider_name', 'Example IT', true)`); err != nil {
		t.Fatal(err)
	}

	var currency, id, name, host, issuer, service string
	if err := tx.QueryRow(t.Context(), `SELECT DISTINCT "BillingCurrency", "BillingAccountId", "BillingAccountName",
		"HostProviderName", "InvoiceIssuerName", "ServiceProviderName" FROM focus_v1_4`).Scan(
		&currency, &id, &name, &host, &issuer, &service); err != nil {
		t.Fatal(err)
	}

	if currency != "USD" || id != "acct-1" || name != "Example Ltd" || host != "Example IT" || issuer != host || service != host {
		t.Errorf("settings gave %s, %s, %s, %s, %s, %s", currency, id, name, host, issuer, service)
	}

	if _, err := tx.Exec(t.Context(), "SET LOCAL TimeZone = 'Pacific/Kiritimati'"); err != nil {
		t.Fatal(err)
	}

	var shifted int64
	if err := tx.QueryRow(t.Context(), `SELECT count(*) FROM focus_v1_4
		WHERE extract(epoch FROM "ChargePeriodStart")::bigint % 86400 <> 0
		OR extract(epoch FROM "BillingPeriodStart")::bigint % 86400 <> 0
		OR extract(epoch FROM "ChargePeriodEnd" - "ChargePeriodStart") <> 86400`).Scan(&shifted); err != nil {
		t.Fatal(err)
	}

	if shifted != 0 {
		t.Errorf("%d rows do not start at midnight UTC under a session time zone of +14:00", shifted)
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

	var view, daily string
	if err := pool.QueryRow(t.Context(), `SELECT (SELECT sum("BilledCost") FROM focus_v1_4)::text,
		(SELECT sum(cost_eur) FROM journal_daily)::text`).Scan(&view, &daily); err != nil {
		t.Fatal(err)
	}

	v, _ := new(big.Rat).SetString(view)
	d, _ := new(big.Rat).SetString(daily)

	if v == nil || d == nil || v.Cmp(d) != 0 {
		t.Errorf("sum of BilledCost = %s, journal_daily = %s", view, daily)
	}

	var tokens, consumed int64
	if err := pool.QueryRow(t.Context(), `SELECT
		(SELECT sum(greatest(input_tokens - cache_read_tokens - cache_write_tokens, 0) + output_tokens
			+ cache_read_tokens + cache_write_tokens) FROM journal_daily)::bigint,
		(SELECT sum("ConsumedQuantity") FROM focus_v1_4)::bigint`).Scan(&tokens, &consumed); err != nil {
		t.Fatal(err)
	}

	if tokens != consumed {
		t.Errorf("ConsumedQuantity sums to %d, the journal's disjoint token counts to %d", consumed, tokens)
	}
}
