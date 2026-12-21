package budgets

import (
	"context"
	"log/slog"
	"testing"
	"time"
)

type staleResolver struct {
	before []time.Time
}

func (s *staleResolver) ResolveStale(_ context.Context, before time.Time) (int, error) {
	s.before = append(s.before, before)

	return 1, nil
}

func TestRaiseSweeper_RunOnce(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	r := &staleResolver{}
	s := &RaiseSweeper{Requests: r, After: time.Minute, Interval: time.Minute, Now: func() time.Time { return now }, Logger: slog.New(slog.DiscardHandler)}

	s.RunOnce(t.Context())

	if len(r.before) != 1 || !r.before[0].Equal(now.Add(-time.Minute)) {
		t.Fatalf("ResolveStale(%v), want once with %v", r.before, now.Add(-time.Minute))
	}

	if !s.NeedLeaderElection() {
		t.Fatal("the sweep runs on every replica")
	}
}
