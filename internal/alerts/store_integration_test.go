//go:build integration

package alerts

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/focus"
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

	name := "alerts_test_" + strings.ToLower(rand.Text())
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

func TestStore(t *testing.T) {
	t.Parallel()

	s := NewStore(freshPool(t))
	ctx := t.Context()

	a := budgetAlert
	other := a
	other.Threshold = 100

	nextMonth := a
	nextMonth.Month = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

	sent, err := s.Sent(ctx, a)
	if err != nil || sent {
		t.Fatalf("Sent() before any try = %v, %v", sent, err)
	}

	e, err := s.Record(ctx, a, errors.New("the channel answered 500"), testNow)
	if err != nil {
		t.Fatal(err)
	}

	if e.Status != StatusFailed || e.Attempts != 1 || e.Error != "the channel answered 500" || e.Message != a.Text() || !e.Month.Equal(a.Month) {
		t.Errorf("failed entry = %+v", e)
	}

	if sent, _ := s.Sent(ctx, a); sent {
		t.Error("a failed alert counts as sent")
	}

	later := testNow.Add(time.Minute)

	e, err = s.Record(ctx, a, nil, later)
	if err != nil {
		t.Fatal(err)
	}

	if e.Status != StatusSent || e.Attempts != 2 || e.Error != "" || !e.FirstAt.Equal(testNow) || !e.LastAt.Equal(later) {
		t.Errorf("sent entry = %+v", e)
	}

	if sent, _ := s.Sent(ctx, a); !sent {
		t.Error("a sent alert does not count as sent")
	}

	if e, err := s.Record(ctx, a, errors.New("again"), later); err != nil || e.ID != 0 {
		t.Errorf("Record() after sent = %+v, %v; want a zero entry", e, err)
	}

	for _, b := range []Alert{other, nextMonth} {
		if sent, _ := s.Sent(ctx, b); sent {
			t.Errorf("%d %s counts as sent", b.Threshold, b.Month)
		}
	}

	test := Alert{Rule: RuleTest, Subject: "team", Month: a.Month, Channel: "team"}
	for range 2 {
		if _, err := s.Record(ctx, test, nil, later); err != nil {
			t.Fatal(err)
		}
	}

	list, err := s.List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}

	if len(list) != 3 || list[0].Rule != RuleTest || list[2].Rule != RuleBudget || list[2].Status != StatusSent {
		t.Errorf("List() = %+v", list)
	}

	if list, _ := s.List(ctx, 1); len(list) != 1 {
		t.Errorf("List(1) = %d entries", len(list))
	}

	if n, err := s.Prune(ctx, later); err != nil || n != 0 {
		t.Errorf("Prune(latest try) = %d, %v; want nothing deleted", n, err)
	}

	if n, err := s.Prune(ctx, later.Add(time.Microsecond)); err != nil || n != 3 {
		t.Errorf("Prune(after the latest try) = %d, %v; want 3", n, err)
	}

	if sent, _ := s.Sent(ctx, a); sent {
		t.Error("a pruned alert still counts as sent")
	}
}

func TestStore_concurrentRecords(t *testing.T) {
	t.Parallel()

	s := NewStore(freshPool(t))
	ctx := t.Context()

	var wg sync.WaitGroup

	errs := make([]error, 8)
	for i := range errs {
		wg.Go(func() {
			_, errs[i] = s.Record(ctx, budgetAlert, errors.New("down"), testNow)
		})
	}

	wg.Wait()

	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}

	list, err := s.List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}

	if len(list) != 1 || list[0].Attempts != len(errs) {
		t.Errorf("List() = %+v, want one entry with %d attempts", list, len(errs))
	}
}
