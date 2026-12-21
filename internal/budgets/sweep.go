package budgets

import (
	"context"
	"log/slog"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/manager"
)

// StaleResolver marks raises left pending as unknown; *Requests is one.
type StaleResolver interface {
	ResolveStale(ctx context.Context, before time.Time) (int, error)
}

// RaiseSweeper runs on the leader and, every Interval, marks a raise still pending After it began
// as unknown, with its audit row (Requests.ResolveStale): the portal that sent it stopped, or could
// not record the answer, so its request can be decided again.
type RaiseSweeper struct {
	Requests StaleResolver
	After    time.Duration
	Interval time.Duration
	Now      func() time.Time
	Logger   *slog.Logger
}

var _ manager.LeaderElectionRunnable = (*RaiseSweeper)(nil)

// NeedLeaderElection reports that the sweep runs on the leader only.
func (*RaiseSweeper) NeedLeaderElection() bool { return true }

// Start sweeps at once and then every Interval until ctx ends.
func (s *RaiseSweeper) Start(ctx context.Context) error {
	t := time.NewTicker(s.Interval)
	defer t.Stop()

	for {
		s.RunOnce(ctx)

		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// RunOnce marks the raises pending for longer than After as unknown.
func (s *RaiseSweeper) RunOnce(ctx context.Context) {
	n, err := s.Requests.ResolveStale(ctx, s.Now().Add(-s.After))

	switch {
	case err != nil && ctx.Err() == nil:
		s.Logger.ErrorContext(ctx, "budget raises left pending", "error", err)
	case n > 0:
		s.Logger.WarnContext(ctx, "budget raises left pending marked unknown", "raises", n)
	}
}
