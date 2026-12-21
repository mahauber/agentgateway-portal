package keys

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.t = t
}

func noSignIns(context.Context) ([]identity.SignIn, error) {
	return nil, nil
}

func countRevisions(revs []Revision, action Action) int {
	n := 0

	for _, r := range revs {
		if r.Action == action {
			n++
		}
	}

	return n
}

func runTwice(t *testing.T, c *Cleaner, concurrently bool) {
	t.Helper()

	if !concurrently {
		for range 2 {
			if err := c.RunOnce(t.Context()); err != nil {
				t.Fatal(err)
			}
		}

		return
	}

	errs := make([]error, 2)

	var wg sync.WaitGroup

	for i := range errs {
		wg.Go(func() { errs[i] = c.RunOnce(t.Context()) })
	}

	wg.Wait()

	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestCleaner_RunOnce(t *testing.T) {
	t.Parallel()

	for _, concurrently := range []bool{false, true} {
		name := "one after another"
		if concurrently {
			name = "at once"
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s, _, clk := envService(t)
			c := NewCleaner(s, noSignIns, slog.New(slog.DiscardHandler))
			k, _ := createKey(t, s, "team-a")
			createKey(t, s, "team-b")

			runTwice(t, c, concurrently)

			if n := countRevisions(revisionsOf(t, s, "team-a"), ActionExpired); n != 0 {
				t.Fatalf("%d expired revisions before the expiry", n)
			}

			clk.Set(k.Expires.Add(time.Minute))
			runTwice(t, c, concurrently)

			revs := revisionsOf(t, s, "team-a")
			if n := countRevisions(revs, ActionExpired); n != 1 {
				t.Fatalf("%d expired revisions, want 1: %+v", n, revs)
			}

			last := revs[len(revs)-1]
			if last.Actor != SystemActor || last.Result != ResultDone {
				t.Errorf("expired revision = %+v", last)
			}

			if len(secretsOf(t, s, "team-a")) != 1 {
				t.Fatal("an expired key was removed before remove-after")
			}

			clk.Add(721 * time.Hour)
			runTwice(t, c, concurrently)

			for _, name := range []string{"team-a", "team-b"} {
				revs := revisionsOf(t, s, name)
				if n := countRevisions(revs, ActionRemoved); n != 1 || len(secretsOf(t, s, name)) != 0 {
					t.Errorf("%s: %d removed revisions, %d secrets; want 1 and 0", name, n, len(secretsOf(t, s, name)))
				}

				for _, r := range revs {
					if r.Result != ResultDone {
						t.Errorf("%s: revision %d is %s", name, r.Number, r.Result)
					}
				}
			}
		})
	}
}

func TestCleaner_RunOnce_rotated(t *testing.T) {
	t.Parallel()

	s, _, clk := envService(t)
	c := NewCleaner(s, noSignIns, slog.New(slog.DiscardHandler))
	createKey(t, s, "team-c")

	if _, _, err := s.Rotate(t.Context(), admin1, "team-c", RotateInput{Overlap: 0, Reason: "leak"}); err != nil {
		t.Fatal(err)
	}

	clk.Add(31 * day)
	runTwice(t, c, false)

	revs := revisionsOf(t, s, "team-c")
	if countRevisions(revs, ActionExpired) != 0 || countRevisions(revs, ActionRemoved) != 1 {
		t.Errorf("revisions = %+v; want the old generation removed and no expiry", revs)
	}

	if left := secretsOf(t, s, "team-c"); len(left) != 1 || left[0].Name != "vk-team-c-2" {
		t.Errorf("secrets = %v", left)
	}
}

func TestCleaner_RunOnce_previousRevoked(t *testing.T) {
	t.Parallel()

	s, _, clk := envService(t)
	c := NewCleaner(s, noSignIns, slog.New(slog.DiscardHandler))
	createKey(t, s, "team-r")

	k, _, err := s.Rotate(t.Context(), admin1, "team-r", RotateInput{Overlap: 14 * day, Reason: "routine"})
	if err != nil {
		t.Fatal(err)
	}

	clk.Add(time.Hour)

	if _, err := s.RevokePrevious(t.Context(), admin1, "team-r", k.ResourceVersion, RevokePreviousInput{Reason: "done early"}); err != nil {
		t.Fatal(err)
	}

	clk.Add(30 * day)
	runTwice(t, c, false)
	expect(t, "secrets on the last day", len(secretsOf(t, s, "team-r")), 2)

	clk.Add(time.Second)
	runTwice(t, c, false)

	revs := revisionsOf(t, s, "team-r")
	if countRevisions(revs, ActionExpired) != 0 || countRevisions(revs, ActionRemoved) != 1 {
		t.Errorf("revisions = %+v; want the previous generation removed and no expiry", revs)
	}

	if left := secretsOf(t, s, "team-r"); len(left) != 1 || left[0].Name != "vk-team-r-2" {
		t.Errorf("secrets = %v", left)
	}
}

func TestCleaner_trim(t *testing.T) {
	t.Parallel()

	s, _, clk := envService(t)
	c := NewCleaner(s, noSignIns, slog.New(slog.DiscardHandler))
	ctx := t.Context()
	createKey(t, s, "team-d")

	if err := s.Revoke(ctx, admin1, "team-d", RevokeInput{Reason: "done", ConfirmName: "team-d"}); err != nil {
		t.Fatal(err)
	}

	if _, _, err := s.Create(ctx, admin1, CreateInput{Name: "team-d", Settings: validSettings()}); err == nil {
		t.Fatal("a revoked name was reused")
	}

	clk.Add(30 * day)
	createKey(t, s, "team-e")

	if err := c.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}

	if n := len(revisionsOf(t, s, "team-d")); n != 3 {
		t.Fatalf("%d revisions of team-d before the retention passed, want 3", n)
	}

	clk.Set(testNow.AddDate(0, 13, 1))
	runTwice(t, c, false)

	revs := revisionsOf(t, s, "team-d")
	if len(revs) != 2 || revs[0].Action != ActionRevoked || revs[1].Result != ResultRefused {
		t.Errorf("revisions of team-d after trimming = %+v; want the newest and the newest done", revs)
	}

	if _, _, err := s.Create(ctx, admin1, CreateInput{Name: "team-d", Settings: validSettings()}); err == nil {
		t.Error("trimming freed a revoked name")
	}
}

func TestCleaner_Start(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	clk := &clock{t: testNow}

	s, err := New(c, c, Options{Namespace: ns, MaxMonthlyBudget: 500 * money.PerEuro, CleanupInterval: 10 * time.Millisecond, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}

	k, _, err := s.Create(t.Context(), admin1, CreateInput{Name: "team-f", Settings: validSettings()})
	if err != nil {
		t.Fatal(err)
	}

	loop := NewCleaner(s, noSignIns, slog.New(slog.DiscardHandler))
	if !loop.NeedLeaderElection() {
		t.Error("the loop does not ask for leader election")
	}

	clk.Set(k.Expires.Add(31 * day))

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() { done <- loop.Start(ctx) }()

	deadline := time.Now().Add(10 * time.Second)
	for len(secretsOf(t, s, "team-f")) > 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}

	cancel()

	if err := <-done; err != nil {
		t.Errorf("Start = %v", err)
	}

	if len(secretsOf(t, s, "team-f")) > 0 {
		t.Error("the loop did not remove the key")
	}
}

func TestCleaner_Start_interrupted(t *testing.T) {
	t.Parallel()

	s, st, clk := stepService(t)
	c := NewCleaner(s, noSignIns, slog.New(slog.DiscardHandler))
	later := testNow.AddDate(0, 14, 0)

	expired := func(name string) {
		clk.Set(testNow)
		createKey(t, s, name)
		clk.Set(later)
	}

	settled := func(name string) bool {
		revs := revisionsOf(t, s, name)
		for _, r := range revs {
			if r.Result == ResultPending {
				t.Errorf("%s: revision %d stayed pending", name, r.Number)
			}
		}

		removed := countRevisions(revs, ActionRemoved)
		left := len(secretsOf(t, s, name))

		if removed+left != 1 {
			t.Errorf("%s: %d removed revisions, %d secrets; want one of them", name, removed, left)
		}

		return removed == 1
	}

	expired("base")
	st.arm(-1, nil)

	if err := c.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	calls := st.calls
	st.disarm()
	settled("base")

	outcomes := map[bool]int{}

	for at := 0; at <= calls; at++ {
		name := fmt.Sprintf("run-%d", at)
		expired(name)

		ctx, cancel := context.WithCancel(t.Context())
		st.arm(at, cancel)

		err := c.Start(ctx)

		st.disarm()
		cancel()

		if err != nil {
			t.Errorf("%s: Start = %v", name, err)
		}

		outcomes[settled(name)]++

		if err := c.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}

		revs := revisionsOf(t, s, name)
		expect(t, name+": expired, removed, secrets after the next run",
			[]any{countRevisions(revs, ActionExpired), countRevisions(revs, ActionRemoved), len(secretsOf(t, s, name))}, []any{1, 1, 0})
	}

	if outcomes[true] == 0 || outcomes[false] == 0 {
		t.Errorf("outcomes = %v; want runs that removed the key and runs that left it", outcomes)
	}
}

func withInterval(d time.Duration) Settings {
	v := validSettings()
	v.RotationInterval = d

	return v
}

func rotationDues(t *testing.T, s *Service, name string) []State {
	t.Helper()

	var out []State

	for _, r := range revisionsOf(t, s, name) {
		if r.Action != ActionRotationDue {
			continue
		}

		if r.Actor != SystemActor || r.Result != ResultDone || r.Change.After == nil {
			t.Errorf("%s: rotation due revision %+v", name, r)

			continue
		}

		out = append(out, *r.Change.After)
	}

	return out
}

func dueText(states []State) []string {
	out := []string{}
	for _, st := range states {
		out = append(out, fmt.Sprintf("%d %dd %s", st.Generation, *st.RotationIntervalDays, st.RotationDue.Format(time.DateOnly)))
	}

	return out
}

func TestCleaner_RunOnce_rotationDue(t *testing.T) {
	t.Parallel()

	for _, concurrently := range []bool{false, true} {
		name := "one after another"
		if concurrently {
			name = "at once"
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s, _, clk := envService(t)
			c := NewCleaner(s, noSignIns, slog.New(slog.DiscardHandler))
			ctx := t.Context()

			for _, k := range []string{"due-a", "due-b"} {
				if _, _, err := s.Create(ctx, admin1, CreateInput{Name: k, Settings: withInterval(30 * day)}); err != nil {
					t.Fatal(err)
				}
			}

			createKey(t, s, "plain")

			clk.Add(30*day - time.Second)
			runTwice(t, c, concurrently)
			expect(t, "reminders a second before the due time", dueText(rotationDues(t, s, "due-a")), []string{})

			clk.Add(time.Second)
			runTwice(t, c, concurrently)
			expect(t, "reminders of due-a", dueText(rotationDues(t, s, "due-a")), []string{"1 30d 2027-01-10"})
			expect(t, "reminders of due-b", len(rotationDues(t, s, "due-b")), 1)
			expect(t, "reminders of a key without interval", len(rotationDues(t, s, "plain")), 0)

			clk.Add(5 * day)
			runTwice(t, c, concurrently)
			expect(t, "reminders five days later", len(rotationDues(t, s, "due-a")), 1)

			if _, _, err := s.Rotate(ctx, admin1, "due-a", RotateInput{Overlap: day, Reason: "routine"}); err != nil {
				t.Fatal(err)
			}

			runTwice(t, c, concurrently)
			expect(t, "reminders right after the rotation", len(rotationDues(t, s, "due-a")), 1)

			clk.Add(30 * day)
			runTwice(t, c, concurrently)
			expect(t, "reminders of the second generation", dueText(rotationDues(t, s, "due-a")), []string{"1 30d 2027-01-10", "2 30d 2027-02-14"})
		})
	}
}

func TestCleaner_RunOnce_rotationDueExpired(t *testing.T) {
	t.Parallel()

	s, _, clk := envService(t)
	c := NewCleaner(s, noSignIns, slog.New(slog.DiscardHandler))
	v := withInterval(30 * day)
	v.Expires = testNow.Add(20 * day)

	if _, _, err := s.Create(t.Context(), admin1, CreateInput{Name: "short", Settings: v}); err != nil {
		t.Fatal(err)
	}

	clk.Add(31 * day)
	runTwice(t, c, false)

	revs := revisionsOf(t, s, "short")
	expect(t, "expired and rotation due revisions", []int{countRevisions(revs, ActionExpired), countRevisions(revs, ActionRotationDue)}, []int{1, 0})
}

func TestCleaner_Start_interruptedRotationDue(t *testing.T) {
	t.Parallel()

	s, st, clk := stepService(t)
	c := NewCleaner(s, noSignIns, slog.New(slog.DiscardHandler))

	due := func(name string) {
		clk.Set(testNow)

		if _, _, err := s.Create(t.Context(), admin1, CreateInput{Name: name, Settings: withInterval(30 * day)}); err != nil {
			t.Fatal(err)
		}

		clk.Set(testNow.Add(31 * day))
	}

	due("base")
	st.arm(-1, nil)

	if err := c.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	calls := st.calls
	st.disarm()

	for at := 0; at <= calls; at++ {
		name := fmt.Sprintf("run-%d", at)
		due(name)

		ctx, cancel := context.WithCancel(t.Context())
		st.arm(at, cancel)

		err := c.Start(ctx)

		st.disarm()
		cancel()

		if err != nil {
			t.Errorf("%s: Start = %v", name, err)
		}

		for _, r := range revisionsOf(t, s, name) {
			if r.Result == ResultPending {
				t.Errorf("%s: revision %d stayed pending", name, r.Number)
			}
		}

		if err := c.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}

		expect(t, name+": rotation due revisions after the next run", len(rotationDues(t, s, name)), 1)
	}
}
