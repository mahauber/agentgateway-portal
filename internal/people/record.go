package people

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/retention"
)

const recordSQL = `
INSERT INTO person_request (kind, actor, actor_subject, actor_issuer, reason) VALUES ('export', $1, $2, $3, $4) RETURNING id`

const finishSQL = `UPDATE person_request SET state = $2, done_at = now() WHERE id = $1 AND state = 'open'`

const trimSQL = `
DELETE FROM person_request WHERE kind = 'export' AND created_at < $1 OR kind = 'erasure' AND state <> 'open' AND done_at < $1`

func (s *Service) record(ctx context.Context, by identity.Actor, reason string) (int64, error) {
	var id int64
	if err := s.pool.QueryRow(ctx, recordSQL, by.Name, by.Subject, by.Issuer, reason).Scan(&id); err != nil {
		return 0, fmt.Errorf("people: record export: %w", err)
	}

	return id, nil
}

func (s *Service) finish(ctx context.Context, id int64, cause error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordWithin)
	defer cancel()

	state := "done"
	if cause != nil {
		state = "failed"
	}

	if _, err := s.pool.Exec(ctx, finishSQL, id, state); err != nil {
		s.log.ErrorContext(ctx, "outcome of a person export not recorded", "id", id, "state", state, "error", err)
	}
}

// Trim deletes the records of exports made, and of erasures ended, more than months before now and
// returns how many.
func (s *Service) Trim(ctx context.Context, now time.Time, months int) (int64, error) {
	tag, err := s.pool.Exec(ctx, trimSQL, retention.Cutoff(now.UTC(), months))
	if err != nil {
		return 0, fmt.Errorf("people: trim: %w", err)
	}

	return tag.RowsAffected(), nil
}

// Retention runs on the leader and, every Interval, deletes the records of exports and ended erasures
// older than Months (Service.Trim).
type Retention struct {
	Service  *Service
	Months   int
	Interval time.Duration
	Logger   *slog.Logger
}

var _ manager.LeaderElectionRunnable = (*Retention)(nil)

// NeedLeaderElection reports that the retention runs on the leader only.
func (*Retention) NeedLeaderElection() bool { return true }

// Start trims at once and then every Interval until ctx ends.
func (r *Retention) Start(ctx context.Context) error {
	t := time.NewTicker(r.Interval)
	defer t.Stop()

	for {
		n, err := r.Service.Trim(ctx, time.Now(), r.Months)

		switch {
		case err != nil && ctx.Err() == nil:
			r.Logger.ErrorContext(ctx, "retention of person exports", "error", err)
		case n > 0:
			r.Logger.InfoContext(ctx, "records of person exports beyond the retention deleted", "records", n)
		}

		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}
