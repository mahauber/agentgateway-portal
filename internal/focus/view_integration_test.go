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
