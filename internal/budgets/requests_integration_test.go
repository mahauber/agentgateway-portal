//go:build integration

package budgets

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

func TestRequests(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	s := NewRequests(pool)
	ctx := t.Context()
	alice := identity.Actor{Name: "Alice", Subject: "sub-alice", Issuer: "https://id.example"}
	admin := identity.Actor{Name: "admin1", Subject: "sub-admin1", Issuer: "https://id.example"}
	tier := BudgetTarget([]string{"tier", "user"}, []string{"large", "sub-alice"})

	open := func(t *testing.T, month string, target Target, units int64) Request {
		t.Helper()

		r, err := s.Open(ctx, Request{Gateway: "default", Month: month, Requester: alice, Target: target, Units: units, Reason: "deadline"})
		if err != nil {
			t.Fatal(err)
		}

		return r
	}

	first := open(t, "2026-12", tier, 5000)
	if first.ID == 0 || first.State != RequestOpen || first.Created.IsZero() {
		t.Fatalf("Open() = %+v", first)
	}

	if _, err := s.Open(ctx, Request{Gateway: "default", Month: "2026-12", Requester: alice, Target: tier, Units: 1, Reason: "again"}); !errors.Is(err, ErrRequestOpen) {
		t.Fatalf("second Open() = %v, want ErrRequestOpen", err)
	}

	key := open(t, "2026-12", KeyTarget("ci"), 2000)
	old := open(t, "2026-11", KeyTarget("ci"), 100)

	t.Run("list", func(t *testing.T) {
		mine, err := s.List(ctx, RequestFilter{Requester: &alice, Current: "2026-12"})
		if err != nil || len(mine) != 3 || mine[0].ID != old.ID || mine[0].State != RequestExpired || mine[1].ID != key.ID {
			t.Fatalf("List(mine) = %+v, %v", mine, err)
		}

		other, err := s.List(ctx, RequestFilter{Requester: &identity.Actor{Subject: "sub-alice", Issuer: "https://other.example"}})
		if err != nil || len(other) != 0 {
			t.Fatalf("List(another issuer) = %+v, %v", other, err)
		}

		month, err := s.List(ctx, RequestFilter{Gateway: "default", Month: "2026-12", Current: "2026-12"})
		if err != nil || len(month) != 2 || month[1].Target.Kind != TargetBudget || month[1].Units != 5000 || !same(month[1].Requester, alice) {
			t.Fatalf("List(month) = %+v, %v", month, err)
		}
	})

	t.Run("decline", func(t *testing.T) {
		got, err := s.Decline(ctx, "default", key.ID, admin, "use the team budget", "2026-12")
		if err != nil || got.State != RequestDeclined || !same(got.Decider, admin) || got.Decision != "use the team budget" || got.Decided.IsZero() {
			t.Fatalf("Decline() = %+v, %v", got, err)
		}

		for name, c := range map[string]struct {
			id   int64
			want error
		}{
			"again":      {key.ID, ErrRequestDecided},
			"past month": {old.ID, ErrRequestExpired},
			"unknown":    {999999, ErrRequestNotFound},
		} {
			if _, err := s.Decline(ctx, "default", c.id, admin, "r", "2026-12"); !errors.Is(err, c.want) {
				t.Errorf("Decline(%s) = %v, want %v", name, err, c.want)
			}
		}

		if _, err := s.Decline(ctx, "other", first.ID, admin, "r", "2026-12"); !errors.Is(err, ErrRequestNotFound) {
			t.Errorf("Decline(another gateway) = %v", err)
		}
	})

	t.Run("raise for a request", func(t *testing.T) {
		x := Raise{Gateway: "default", Month: "2026-12", Actor: admin, Target: tier, Requested: 6000, Reason: "ok", RequestID: &first.ID}
		if _, err := s.BeginRaise(ctx, x, counterAt(9000)); !errors.Is(err, ErrAboveRequest) {
			t.Fatalf("BeginRaise(above the request) = %v", err)
		}

		x.Requested, x.Target = 4000, BudgetTarget([]string{"tier", "user"}, []string{"small", "sub-alice"})
		if _, err := s.BeginRaise(ctx, x, counterAt(9000)); !errors.Is(err, ErrTargetMismatch) {
			t.Fatalf("BeginRaise(another target) = %v", err)
		}

		x.Target = tier

		failed, err := s.BeginRaise(ctx, x, counterAt(3000))
		if err != nil || failed.State != RaisePending || failed.Units != 3000 || failed.Counter != 3000 {
			t.Fatalf("BeginRaise() = %+v, %v", failed, err)
		}

		if _, err := s.Decline(ctx, "default", first.ID, admin, "r", "2026-12"); !errors.Is(err, ErrRequestDecided) {
			t.Fatalf("Decline() while a raise is pending = %v", err)
		}

		if failed, err = s.FinishRaise(ctx, failed, nil, errors.New("deadline exceeded")); err != nil || failed.State != RaiseFailed {
			t.Fatalf("FinishRaise(failed) = %+v, %v", failed, err)
		}

		r, err := s.Get(ctx, "default", first.ID, "2026-12")
		if err != nil || r.State != RequestOpen || r.Raise == nil || r.Raise.State != RaiseFailed || r.Raise.Error != "deadline exceeded" {
			t.Fatalf("Get() after a failed raise = %+v, %v", r, err)
		}

		applied, err := s.BeginRaise(ctx, x, counterAt(9000))
		if err != nil || applied.Units != 4000 {
			t.Fatalf("BeginRaise() again = %+v, %v", applied, err)
		}

		if applied, err = s.FinishRaise(ctx, applied, new(int64(5000)), nil); err != nil || applied.State != RaiseApplied || *applied.Remaining != 5000 {
			t.Fatalf("FinishRaise() = %+v, %v", applied, err)
		}

		r, err = s.Get(ctx, "default", first.ID, "2026-12")
		if err != nil || r.State != RequestGranted || !same(r.Decider, admin) || r.Raise.ID != applied.ID || r.Raise.Units != 4000 {
			t.Fatalf("Get() after the grant = %+v, %v", r, err)
		}

		if _, err := s.BeginRaise(ctx, x, counterAt(9000)); !errors.Is(err, ErrRequestDecided) {
			t.Fatalf("BeginRaise() of a granted request = %v", err)
		}
	})

	t.Run("audit", func(t *testing.T) {
		rows, err := NewAuditLog(pool).List(ctx, AuditFilter{Gateway: "default"})
		if err != nil {
			t.Fatal(err)
		}

		var kinds []string
		for _, r := range rows {
			kinds = append(kinds, string(r.Kind)+"/"+r.Result)
		}

		if got := strings.Join(kinds, " "); got != "raise/done raise/failed decline/done request/done request/done request/done" {
			t.Fatalf("audit kinds = %s", got)
		}

		raise := rows[0]
		if raise.TargetKind != TargetBudget || *raise.Units != 4000 || *raise.PreviousUnits != 9000 || *raise.RequestID != first.ID ||
			raise.RaiseID == nil || !same(raise.Actor, admin) || raise.Month != "2026-12" {
			t.Fatalf("raise row = %+v", raise)
		}

		if rows[1].Error != "deadline exceeded" {
			t.Fatalf("failed raise row = %+v", rows[1])
		}

		if decline := rows[2]; decline.TargetKind != TargetKey || decline.Values[0] != "ci" || *decline.Units != 2000 || decline.Reason != "use the team budget" {
			t.Fatalf("decline row = %+v", decline)
		}

		for _, sql := range []string{"UPDATE budget_audit SET reason = 'x' WHERE kind = 'raise'", "DELETE FROM budget_audit WHERE kind = 'request'"} {
			if _, err := pool.Exec(ctx, sql); err == nil || !strings.Contains(err.Error(), "append-only") {
				t.Errorf("%s = %v, want refused as append-only", sql, err)
			}
		}
	})
}

func same(a, b identity.Actor) bool {
	return a.Name == b.Name && a.Subject == b.Subject && a.Issuer == b.Issuer
}

func counterAt(n int64) func(context.Context) (int64, error) {
	return func(context.Context) (int64, error) { return n, nil }
}

func TestRequests_raisesAtOnce(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	s := NewRequests(pool)
	admin := identity.Actor{Name: "admin1"}
	target := BudgetTarget([]string{"cost_center"}, []string{"CC-1"})

	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		units []int64
		errs  []error
	)

	for range 2 {
		wg.Go(func() {
			x, err := s.BeginRaise(t.Context(), Raise{Gateway: "default", Month: "2026-12", Actor: admin, Target: target, Requested: 800, Reason: "r"}, counterAt(1000))

			mu.Lock()
			defer mu.Unlock()

			units, errs = append(units, x.Units), append(errs, err)
		})
	}

	wg.Wait()

	if errors.Join(errs...) != nil || units[0]+units[1] != 1000 {
		t.Fatalf("two raises at once credited %v, %v; want 1000 together, never more than the counter", units, errs)
	}

	if _, err := s.BeginRaise(t.Context(), Raise{Gateway: "default", Month: "2026-12", Actor: admin, Target: target, Requested: 1, Reason: "r"}, counterAt(1000)); !errors.Is(err, ErrNothingToCredit) {
		t.Fatalf("a third raise while both are pending = %v, want ErrNothingToCredit", err)
	}

	other, err := s.BeginRaise(t.Context(), Raise{Gateway: "default", Month: "2027-01", Actor: admin, Target: target, Requested: 5, Reason: "r"}, counterAt(1000))
	if err != nil || other.Units != 5 {
		t.Fatalf("a raise of the next month = %+v, %v", other, err)
	}
}
