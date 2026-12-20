//go:build integration

package budgets

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/journal"
)

func adminExec(t *testing.T, admin, sql string) {
	t.Helper()

	ctx := context.Background()

	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}

	_, err = conn.Exec(ctx, sql)
	if err = errors.Join(err, conn.Close(ctx)); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func freshPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	admin := os.Getenv("TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("TEST_DATABASE_URL is not set; run mise run test:db")
	}

	name := "budgets_test_" + strings.ToLower(rand.Text())
	adminExec(t, admin, "CREATE DATABASE "+name)
	t.Cleanup(func() { adminExec(t, admin, "DROP DATABASE "+name+" WITH (FORCE)") })

	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}

	u.Path = "/" + name

	pool, err := journal.Open(t.Context(), u.String())
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(pool.Close)

	if err := journal.Migrate(t.Context(), pool, slog.New(slog.DiscardHandler), focus.Migrations()); err != nil {
		t.Fatal(err)
	}

	return pool
}

func TestAuditLog(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	l := NewAuditLog(pool)
	ctx := t.Context()
	admin := identity.Actor{Name: "admin1", Subject: "sub-admin1", Issuer: "https://id.example"}

	first, err := l.Record(ctx, AuditRow{
		Gateway: "default", Kind: KindAmount, Actor: admin, Descriptor: []string{"cost_center"},
		Values: []string{"CC-1"}, Month: "2026-12", Units: units(500), Reason: "finance plan",
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := l.Record(ctx, AuditRow{
		Gateway: "default", Kind: KindAmount, Actor: identity.Actor{Name: "admin2"}, Descriptor: []string{"tier", "user"},
		Month: "2027-01", PreviousUnits: units(500), Reason: "no amount from January",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := l.Record(ctx, AuditRow{Gateway: "other", Kind: KindAmount, Actor: admin, Descriptor: []string{"x"}, Month: "2026-12", Reason: "r"}); err != nil {
		t.Fatal(err)
	}

	all, err := l.List(ctx, AuditFilter{Gateway: "default"})
	if err != nil {
		t.Fatal(err)
	}

	if len(all) != 2 || all[0].Actor.Name != "admin2" || all[0].Units != nil || *all[0].PreviousUnits != 500 || all[0].Values == nil {
		t.Fatalf("List() = %+v", all)
	}

	if got := all[1]; got.ID != first.ID || got.Actor.Name != admin.Name || got.Actor.Subject != admin.Subject || got.Actor.Issuer != admin.Issuer || !slices.Equal(got.Values, []string{"CC-1"}) || *got.Units != 500 || got.Reason != "finance plan" {
		t.Fatalf("List()[1] = %+v, want %+v", got, first)
	}

	month := first.At.Format("2006-01")
	for f, want := range map[AuditFilter]int{
		{Gateway: "default", Actor: "admin1"}:    1,
		{Gateway: "default", Kind: KindAmount}:   2,
		{Gateway: "default", Month: month}:       2,
		{Gateway: "default", Month: "2001-01"}:   0,
		{Gateway: "default", Kind: "carry_over"}: 0,
	} {
		got, err := l.List(ctx, f)
		if err != nil || len(got) != want {
			t.Errorf("List(%+v) = %d rows, %v; want %d", f, len(got), err, want)
		}
	}

	for _, sql := range []string{
		"UPDATE budget_audit SET reason = 'x'",
		"DELETE FROM budget_audit",
		"TRUNCATE budget_audit",
	} {
		if _, err := pool.Exec(ctx, sql); err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("%s = %v, want refused as append-only", sql, err)
		}
	}
}

func TestAuditLogMonthIsUTC(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	ctx := t.Context()

	var db string
	if err := pool.QueryRow(ctx, "SELECT current_database()").Scan(&db); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(ctx, "ALTER DATABASE "+db+" SET timezone TO 'Pacific/Kiritimati'"); err != nil {
		t.Fatal(err)
	}

	pool.Reset()

	if _, err := pool.Exec(ctx, `INSERT INTO budget_audit (at, gateway, kind, actor, descriptor, budget_values, month, reason)
		VALUES ('2026-11-30 23:30:00+00', 'default', 'amount', 'admin1', '{cost_center}', '{}', '2026-11', 'late')`); err != nil {
		t.Fatal(err)
	}

	l := NewAuditLog(pool)
	for month, want := range map[string]int{"2026-11": 1, "2026-12": 0} {
		got, err := l.List(ctx, AuditFilter{Gateway: "default", Month: month})
		if err != nil || len(got) != want {
			t.Errorf("List(%s) in a session at UTC+14 = %d rows, %v; want %d", month, len(got), err, want)
		}
	}
}
