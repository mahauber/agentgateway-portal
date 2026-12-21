//go:build integration

package budgets

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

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
		mine, cut, err := s.List(ctx, RequestFilter{Requester: &alice, Current: "2026-12"})
		if err != nil || cut || len(mine) != 3 || mine[0].ID != old.ID || mine[0].State != RequestExpired || mine[1].ID != key.ID {
			t.Fatalf("List(mine) = %+v, %t, %v", mine, cut, err)
		}

		other, _, err := s.List(ctx, RequestFilter{Requester: &identity.Actor{Subject: "sub-alice", Issuer: "https://other.example"}})
		if err != nil || len(other) != 0 {
			t.Fatalf("List(another issuer) = %+v, %v", other, err)
		}

		month, _, err := s.List(ctx, RequestFilter{Gateway: "default", Month: "2026-12", Current: "2026-12"})
		if err != nil || len(month) != 2 || month[1].Target.Kind != TargetBudget || month[1].Units != 5000 || !same(month[1].Requester, alice) {
			t.Fatalf("List(month) = %+v, %v", month, err)
		}

		limited, cut, err := s.List(ctx, RequestFilter{Requester: &alice, Limit: 2})
		if err != nil || !cut || len(limited) != 2 {
			t.Fatalf("List(limit 2) = %d requests, %t, %v; want 2 and cut", len(limited), cut, err)
		}

		if n, err := s.CountOpen(ctx, "default", "2026-12"); err != nil || n != 2 {
			t.Fatalf("CountOpen() = %d, %v", n, err)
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

		if failed, err = s.FinishRaise(ctx, failed, RaiseFailed, nil, errors.New("deadline exceeded")); err != nil || failed.State != RaiseFailed {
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

		if applied, err = s.FinishRaise(ctx, applied, RaiseApplied, new(int64(5000)), nil); err != nil || applied.State != RaiseApplied || *applied.Remaining != 5000 {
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

		want := "raise/done raise/pending raise/failed raise/pending decline/done request/done request/done request/done"
		if got := strings.Join(kinds, " "); got != want {
			t.Fatalf("audit kinds = %s, want %s", got, want)
		}

		raise := rows[0]
		if raise.TargetKind != TargetBudget || *raise.Units != 4000 || *raise.PreviousUnits != 9000 || *raise.RequestID != first.ID ||
			raise.RaiseID == nil || !same(raise.Actor, admin) || raise.Month != "2026-12" || *rows[1].RaiseID != *raise.RaiseID {
			t.Fatalf("raise rows = %+v, %+v", raise, rows[1])
		}

		if rows[2].Error != "deadline exceeded" {
			t.Fatalf("failed raise row = %+v", rows[2])
		}

		if decline := rows[4]; decline.TargetKind != TargetKey || decline.Values[0] != "ci" || *decline.Units != 2000 || decline.Reason != "use the team budget" {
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

func TestRequests_unknownRaises(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	s := NewRequests(pool)
	ctx := t.Context()
	admin := identity.Actor{Name: "admin1"}
	alice := identity.Actor{Name: "Alice", Subject: "sub-alice"}
	target := KeyTarget("ci")

	req, err := s.Open(ctx, Request{Gateway: "default", Month: "2026-12", Requester: alice, Target: target, Units: 600, Reason: "r"})
	if err != nil {
		t.Fatal(err)
	}

	x := Raise{Gateway: "default", Month: "2026-12", Actor: admin, Target: target, Requested: 600, Reason: "r", RequestID: &req.ID}

	sent, err := s.BeginRaise(ctx, x, counterAt(1000))
	if err != nil {
		t.Fatal(err)
	}

	if sent, err = s.FinishRaise(ctx, sent, RaiseUnknown, nil, errors.New("connection reset")); err != nil || sent.State != RaiseUnknown {
		t.Fatalf("FinishRaise(unknown) = %+v, %v", sent, err)
	}

	again, err := s.BeginRaise(ctx, x, counterAt(1000))
	if err != nil || again.Units != 400 {
		t.Fatalf("a second grant after an unknown raise = %+v, %v; want the request open again and the unknown 600 off the cap", again, err)
	}

	if _, err := s.FinishRaise(ctx, again, RaiseApplied, new(int64(0)), nil); err != nil {
		t.Fatal(err)
	}

	credits, err := s.KeyCredits(ctx, "default", "2026-12")
	if err != nil || len(credits) != 1 || credits["ci"] != 400 {
		t.Fatalf("KeyCredits() = %v, %v; want the applied 400 only", credits, err)
	}
}

func TestRequests_resolveStale(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	s := NewRequests(pool)
	ctx := t.Context()
	admin := identity.Actor{Name: "admin1"}
	alice := identity.Actor{Name: "Alice", Subject: "sub-alice"}
	target := KeyTarget("ci")

	req, err := s.Open(ctx, Request{Gateway: "default", Month: "2026-12", Requester: alice, Target: target, Units: 300, Reason: "r"})
	if err != nil {
		t.Fatal(err)
	}

	stuck, err := s.BeginRaise(ctx, Raise{Gateway: "default", Month: "2026-12", Actor: admin, Target: target, Requested: 300, Reason: "r", RequestID: &req.ID}, counterAt(1000))
	if err != nil {
		t.Fatal(err)
	}

	if n, err := s.ResolveStale(ctx, stuck.Created.Add(-time.Second)); err != nil || n != 0 {
		t.Fatalf("ResolveStale(before it began) = %d, %v", n, err)
	}

	if n, err := s.ResolveStale(ctx, time.Now().Add(time.Second)); err != nil || n != 1 {
		t.Fatalf("ResolveStale() = %d, %v", n, err)
	}

	r, err := s.Get(ctx, "default", req.ID, "2026-12")
	if err != nil || r.State != RequestOpen || r.Raise.State != RaiseUnknown || r.Raise.Error != ErrStopped.Error() {
		t.Fatalf("Get() = %+v, %v", r, err)
	}

	if _, err := s.Decline(ctx, "default", req.ID, admin, "r", "2026-12"); err != nil {
		t.Fatalf("Decline() after the sweep = %v; want the request unblocked", err)
	}

	rows, err := NewAuditLog(pool).List(ctx, AuditFilter{Gateway: "default", Kind: KindRaise})
	if err != nil || len(rows) != 2 || rows[0].Result != ResultUnknown || rows[1].Result != ResultPending {
		t.Fatalf("raise rows = %+v, %v", rows, err)
	}
}

func TestRequests_idempotency(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	s := NewRequests(pool)
	ctx := t.Context()
	x := Raise{Gateway: "default", Month: "2026-12", Actor: identity.Actor{Name: "admin1"}, Target: KeyTarget("ci"), Requested: 100, Reason: "r", IdempotencyKey: "k-1"}

	first, err := s.BeginRaise(ctx, x, counterAt(1000))
	if err != nil || first.Repeated {
		t.Fatal(first, err)
	}

	read := false

	second, err := s.BeginRaise(ctx, x, func(context.Context) (int64, error) { read = true; return 1000, nil })
	if err != nil || !second.Repeated || second.ID != first.ID || read {
		t.Fatalf("a repeated raise = %+v, %v (read %t); want the first one without a read", second, err, read)
	}

	x.Gateway = "staging"

	if other, err := s.BeginRaise(ctx, x, counterAt(1000)); err != nil || other.Repeated {
		t.Fatalf("the same key on another gateway = %+v, %v", other, err)
	}
}
