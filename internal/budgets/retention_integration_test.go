//go:build integration

package budgets

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const retentionRows = `
INSERT INTO budget_audit (at, gateway, kind, actor, descriptor, budget_values, month, units, reason) VALUES
    ('2026-12-01', 'default', 'amount', 'a', '{cost_center}', '{CC-1}', '2026-12', 500, 'replaced'),
    ('2027-01-01', 'default', 'amount', 'a', '{cost_center}', '{CC-1}', '2027-01', 700, 'in force'),
    ('2026-12-01', 'other', 'amount', 'a', '{cost_center}', '{CC-1}', '2026-12', 900, 'in force on another gateway'),
    ('2026-12-01', 'default', 'amount', 'a', '{cost_center}', '{CC-2}', '2026-12', 500, 'removed later'),
    ('2027-01-02', 'default', 'amount', 'a', '{cost_center}', '{CC-2}', '2027-01', NULL, 'the removal'),
    ('2026-12-01', 'default', 'amount', 'a', '{cost_center}', '{CC-3}', '2026-12', 100, 'replaced within the retention'),
    ('2027-12-01', 'default', 'amount', 'a', '{cost_center}', '{CC-3}', '2027-12', NULL, 'removed within the retention'),
    ('2026-12-01 08:00', 'default', 'amount', 'a', '{model}', '{low}', '2026-12', 1, 'same second, first'),
    ('2026-12-01 08:00', 'default', 'amount', 'a', '{model}', '{low}', '2026-12', 2, 'same second, last'),
    ('2026-12-01', 'default', 'amount', 'a', '{model}', '{CC-1}', '2026-12', 300, 'in force in another dimension');
INSERT INTO budget_audit (at, gateway, kind, actor, descriptor, budget_values, month, units, reason, target_kind) VALUES
    ('2027-01-15 11:59:59', 'default', 'request', 'p', '{tier}', '{large}', '2027-01', 5, 'a second too old', 'budget'),
    ('2027-01-15 12:00:00', 'default', 'request', 'p', '{tier}', '{large}', '2027-01', 5, 'at the limit', 'budget'),
    ('2027-01-02', 'default', 'raise', 'a', '{cost_center}', '{CC-1}', '2027-01', 5, 'a raise of a budget in force', 'budget'),
    ('2028-02-01', 'default', 'decline', 'a', '{tier}', '{large}', '2028-02', 5, 'of this month', 'budget');

INSERT INTO budget_request (created_at, gateway, month, requester, requester_subject, target_kind, descriptor, budget_values, units, reason, state, decided_at)
    VALUES
    ('2027-01-02', 'default', '2027-01', 'p', 's', 'key', '{k}', '{r1}', 5, 'granted', 'granted', '2027-01-03'),
    ('2027-01-02', 'default', '2027-01', 'p', 's', 'key', '{k}', '{r2}', 5, 'declined', 'declined', '2027-01-03'),
    ('2027-01-02', 'default', '2027-01', 'p', 's', 'key', '{k}', '{r3}', 5, 'never decided', 'open', NULL),
    ('2027-01-02', 'default', '2027-01', 'p', 's', 'key', '{k}', '{r4}', 5, 'decided within the retention', 'granted', '2027-01-20'),
    ('2027-01-02', 'default', '2027-01', 'p', 's', 'key', '{k}', '{r5}', 5, 'its raise is pending', 'open', NULL),
    ('2028-02-02', 'default', '2028-02', 'p', 's', 'key', '{k}', '{r6}', 5, 'open this month', 'open', NULL);

INSERT INTO budget_raise (created_at, gateway, month, actor, target_kind, descriptor, budget_values, requested_units, units, counter_units, reason, request_id, idempotency_key, state, done_at)
    SELECT v.at::timestamptz, 'default', v.month, 'a', 'key', '{k}', ARRAY[v.target], 5, 5, 9, v.reason,
        (SELECT id FROM budget_request WHERE budget_values = ARRAY[v.target]), v.reason, v.state, v.done::timestamptz
    FROM (VALUES
        ('2027-01-03', '2027-01', 'r1', 'the first try', 'failed', '2027-01-03'),
        ('2027-01-03', '2027-01', 'r1', 'the grant', 'applied', '2027-01-03'),
        ('2027-01-03', '2027-01', 'r3', 'no answer', 'unknown', '2027-01-03'),
        ('2027-01-03', '2027-01', 'own', 'without a request', 'applied', '2027-01-03'),
        ('2027-01-15 11:00', '2027-01', 'own', 'finished within the retention', 'applied', '2027-01-15 13:00'),
        ('2027-01-03', '2027-01', 'r5', 'still pending', 'pending', NULL),
        ('2028-02-02', '2028-02', 'own', 'of this month', 'applied', '2028-02-02')
    ) AS v (at, month, target, reason, state, done);

INSERT INTO budget_carry_over (created_at, gateway, month, descriptor, person, tier, units, counter_units, total_units, state, done_at) VALUES
    ('2027-01-03', 'default', '2027-01', '{tier,user}', 'too old', 'large', 5, 0, 5, 'applied', '2027-01-03'),
    ('2027-01-03', 'default', '2027-01', '{tier,user}', 'too old and pending', 'large', 5, 0, 5, 'pending', NULL),
    ('2027-01-15 11:00', 'default', '2027-01', '{tier,user}', 'finished within the retention', 'large', 5, 0, 5, 'unknown', '2027-01-15 13:00'),
    ('2027-01-03', 'default', '2028-02', '{tier,user}', 'of this month', 'large', 5, 0, 5, 'applied', '2027-01-03')`

const carryOvers = "budget_carry_over"

func reasonsOf(t *testing.T, pool *pgxpool.Pool, table string) []string {
	t.Helper()

	column := "reason"
	if table == carryOvers {
		column = "person"
	}

	rows, err := pool.Query(t.Context(), "SELECT "+column+" FROM "+pgx.Identifier{table}.Sanitize()+" ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}

	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}

	return out
}

func expectReasons(t *testing.T, pool *pgxpool.Pool, want map[string][]string) {
	t.Helper()

	for table, reasons := range want {
		if got := reasonsOf(t, pool, table); !slices.Equal(got, reasons) {
			t.Errorf("%s holds %q, want %q", table, got, reasons)
		}
	}
}

func retentionPool(t *testing.T, rows string) *pgxpool.Pool {
	t.Helper()

	pool := freshPool(t)

	var db string
	if err := pool.QueryRow(t.Context(), "SELECT current_database()").Scan(&db); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(t.Context(), "SET timezone TO 'UTC'; "+rows); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(t.Context(), "ALTER DATABASE "+db+" SET timezone TO 'Pacific/Kiritimati'"); err != nil {
		t.Fatal(err)
	}

	pool.Reset()

	return pool
}

func TestRequests_Trim(t *testing.T) {
	t.Parallel()

	pool := retentionPool(t, retentionRows)
	s, l := NewRequests(pool), NewAuditLog(pool)
	ctx := t.Context()
	now := time.Date(2028, 2, 15, 12, 0, 0, 0, time.UTC)

	amounts := func() map[string]int64 {
		out := map[string]int64{}

		for _, gateway := range []string{"default", "other"} {
			latest, err := l.Latest(ctx, gateway)
			if err != nil {
				t.Fatal(err)
			}

			for key, units := range latest {
				if units != nil {
					out[gateway+" "+key] = *units
				}
			}
		}

		return out
	}

	before := amounts()
	if len(before) != 4 {
		t.Fatalf("amounts in force before = %v, want 4", before)
	}

	done, err := s.Trim(ctx, now, 13)
	if err != nil {
		t.Fatal(err)
	}

	if want := (Trimmed{Audit: 7, Raises: 4, Requests: 3, CarryOvers: 2}); done != want {
		t.Errorf("Trim() = %+v, want %+v", done, want)
	}

	left := map[string][]string{
		"budget_audit": {
			"in force", "in force on another gateway", "removed within the retention", "same second, last",
			"in force in another dimension", "at the limit", "of this month",
		},
		"budget_request": {"decided within the retention", "its raise is pending", "open this month"},
		"budget_raise":   {"finished within the retention", "still pending", "of this month"},
		carryOvers:       {"finished within the retention", "of this month"},
	}
	expectReasons(t, pool, left)

	if after := amounts(); len(after) != len(before) || after["other "+Key([]string{"cost_center"}, []string{"CC-1"})] != 900 ||
		after["default "+Key([]string{"cost_center"}, []string{"CC-1"})] != 700 || after["default "+Key([]string{"model"}, []string{"low"})] != 2 {
		t.Errorf("amounts in force after = %v, before %v", after, before)
	}

	if done, err := s.Trim(ctx, now, 13); err != nil || done != (Trimmed{}) {
		t.Errorf("a second Trim() = %+v, %v; want nothing deleted", done, err)
	}

	expectReasons(t, pool, left)
}

func TestRequests_Trim_currentMonth(t *testing.T) {
	t.Parallel()

	pool := retentionPool(t, `
INSERT INTO budget_audit (at, gateway, kind, actor, descriptor, budget_values, month, units, reason, target_kind) VALUES
    ('2027-02-28 23:59:58', 'default', 'raise', 'a', '{k}', '{key-a}', '2027-02', 5, 'last month', 'key'),
    ('2027-03-01 00:00:00', 'default', 'raise', 'a', '{k}', '{key-a}', '2027-03', 5, 'this month', 'key');
INSERT INTO budget_request (created_at, gateway, month, requester, requester_subject, target_kind, descriptor, budget_values, units, reason) VALUES
    ('2027-02-28 23:59:58', 'default', '2027-02', 'p', 's', 'key', '{k}', '{key-a}', 5, 'last month'),
    ('2027-02-28 23:59:58', 'default', '2027-03', 'p', 's', 'key', '{k}', '{key-a}', 5, 'this month by the portal clock'),
    ('2027-03-01 00:00:00', 'default', '2027-03', 'p', 's', 'key', '{k}', '{key-b}', 5, 'this month');
INSERT INTO budget_raise (created_at, gateway, month, actor, target_kind, descriptor, budget_values, requested_units, units, counter_units, reason, state, done_at) VALUES
    ('2027-02-28 23:00:00', 'default', '2027-02', 'a', 'key', '{k}', '{key-a}', 5, 5, 9, 'last month', 'applied', '2027-02-28 23:00:00'),
    ('2027-02-28 23:59:58', 'default', '2027-03', 'a', 'key', '{k}', '{key-a}', 7, 7, 9, 'this month by the portal clock', 'applied', '2027-02-28 23:59:58'),
    ('2027-03-01 00:00:00', 'default', '2027-03', 'a', 'key', '{k}', '{key-a}', 5, 5, 9, 'this month', 'applied', '2027-03-01 00:00:00')`)
	s := NewRequests(pool)

	if _, err := s.Trim(t.Context(), time.Date(2027, 3, 31, 23, 59, 59, 0, time.UTC), 1); err != nil {
		t.Fatal(err)
	}

	expectReasons(t, pool, map[string][]string{
		"budget_audit":   {"this month"},
		"budget_request": {"this month by the portal clock", "this month"},
		"budget_raise":   {"this month by the portal clock", "this month"},
	})

	if credits, err := s.KeyCredits(t.Context(), "default", "2027-03"); err != nil || credits["key-a"] != 12 {
		t.Errorf("KeyCredits() = %v, %v; want 12 for key-a", credits, err)
	}
}

func TestRequests_Trim_atOnce(t *testing.T) {
	t.Parallel()

	pool := retentionPool(t, retentionRows)
	s := NewRequests(pool)
	now := time.Date(2028, 2, 15, 12, 0, 0, 0, time.UTC)
	errs := make([]error, 4)
	done := make([]Trimmed, len(errs))

	var wg sync.WaitGroup

	for i := range errs {
		wg.Go(func() { done[i], errs[i] = s.Trim(t.Context(), now, 13) })
	}

	wg.Wait()

	var sum Trimmed

	for i, err := range errs {
		if err != nil {
			t.Errorf("Trim() beside others = %v", err)
		}

		sum.Audit, sum.Raises, sum.Requests = sum.Audit+done[i].Audit, sum.Raises+done[i].Raises, sum.Requests+done[i].Requests
		sum.CarryOvers += done[i].CarryOvers
	}

	if want := (Trimmed{Audit: 7, Raises: 4, Requests: 3, CarryOvers: 2}); sum != want {
		t.Errorf("deleted by all runs = %+v, want %+v", sum, want)
	}
}

func TestAuditLog_onlyTheRetentionDeletes(t *testing.T) {
	t.Parallel()

	pool := retentionPool(t, retentionRows)
	all := reasonsOf(t, pool, "budget_audit")

	inTx := func(setting, sql string) error {
		return pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(t.Context(), "SELECT set_config('agentgateway_portal.audit_retention_before', $1, true)", setting); err != nil {
				return err
			}

			_, err := tx.Exec(t.Context(), sql)

			return err
		})
	}

	for name, tt := range map[string]struct{ setting, sql string }{
		"no setting":            {"", "DELETE FROM budget_audit"},
		"a row at the limit":    {"2027-01-15T12:00:00Z", "DELETE FROM budget_audit WHERE reason = 'at the limit'"},
		"younger rows too":      {"2027-01-15T12:00:00Z", "DELETE FROM budget_audit"},
		"an update of old rows": {"2027-01-15T12:00:00Z", "UPDATE budget_audit SET reason = 'x' WHERE at < '2027-01-01'"},
		"truncate":              {"2030-01-01T00:00:00Z", "TRUNCATE budget_audit"},
	} {
		if err := inTx(tt.setting, tt.sql); err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("%s: %s = %v, want refused as append-only", name, tt.sql, err)
		}
	}

	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()

	if err := pgx.BeginFunc(t.Context(), conn, func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), "SELECT set_config('agentgateway_portal.audit_retention_before', '2030-01-01T00:00:00Z', true)")

		return err
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := conn.Exec(context.WithoutCancel(t.Context()), "DELETE FROM budget_audit"); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Errorf("a deletion on the connection of an earlier run = %v, want refused as append-only", err)
	}

	expectReasons(t, pool, map[string][]string{"budget_audit": all})
}
