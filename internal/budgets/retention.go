package budgets

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/mahauber/agentgateway-portal/internal/retention"
)

// Trimmed counts the rows a run of Requests.Trim deleted.
type Trimmed struct {
	Audit      int64
	Raises     int64
	Requests   int64
	CarryOvers int64
}

const (
	trimLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended('budget retention', 0))`

	trimBeforeSQL = `SELECT set_config('agentgateway_portal.audit_retention_before', $1, true)`

	trimRaisesSQL = `
DELETE FROM budget_raise
WHERE coalesce(done_at, created_at) < $1 AND month < $2 AND state <> 'pending'`

	trimRequestsSQL = `
DELETE FROM budget_request r
WHERE coalesce(r.decided_at, r.created_at) < $1 AND r.month < $2
    AND NOT EXISTS (SELECT FROM budget_raise x WHERE x.request_id = r.id)`

	trimCarryOversSQL = `DELETE FROM budget_carry_over WHERE coalesce(done_at, created_at) < $1 AND month < $2`

	trimAuditSQL = `
DELETE FROM budget_audit a
WHERE a.at < $1
    AND (a.kind <> 'amount' OR NOT EXISTS (
        SELECT FROM (
            SELECT DISTINCT ON (gateway, descriptor, budget_values) id, units
            FROM budget_audit
            WHERE kind = 'amount'
            ORDER BY gateway, descriptor, budget_values, at DESC, id DESC) n
        WHERE n.id = a.id AND n.units IS NOT NULL))`
)

// Trim deletes what is older at now than months: the raises and the carry-overs by their outcome,
// the requests by their decision, or their start while open, and the rows of the audit log. It keeps everything of the
// month of now, a raise still pending, a request with a raise that stays, and the newest row of
// each amount in force, which Latest reads.
func (s *Requests) Trim(ctx context.Context, now time.Time, months int) (Trimmed, error) {
	now = now.UTC()
	before := retention.Cutoff(now, months).Truncate(time.Second)

	var done Trimmed

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, trimLockSQL); err != nil {
			return fmt.Errorf("lock: %w", err)
		}

		if _, err := tx.Exec(ctx, trimBeforeSQL, before.Format(time.RFC3339)); err != nil {
			return fmt.Errorf("admit the deletion: %w", err)
		}

		current := now.Format("2006-01")

		for _, d := range []struct {
			what string
			sql  string
			args []any
			n    *int64
		}{
			{"raises", trimRaisesSQL, []any{before, current}, &done.Raises},
			{"requests", trimRequestsSQL, []any{before, current}, &done.Requests},
			{"carry-overs", trimCarryOversSQL, []any{before, current}, &done.CarryOvers},
			{"audit rows", trimAuditSQL, []any{before}, &done.Audit},
		} {
			tag, err := tx.Exec(ctx, d.sql, d.args...)
			if err != nil {
				return fmt.Errorf("delete %s: %w", d.what, err)
			}

			*d.n = tag.RowsAffected()
		}

		return nil
	})
	if err != nil {
		return Trimmed{}, fmt.Errorf("budgets: trim: %w", err)
	}

	return done, nil
}

// Trimmer deletes rows beyond the retention; *Requests is one.
type Trimmer interface {
	Trim(ctx context.Context, now time.Time, months int) (Trimmed, error)
}

// Retention runs on the leader and, every Interval, deletes the rows of the budget audit log, the
// requests, the raises and the carry-overs older than Months (Requests.Trim).
type Retention struct {
	Requests Trimmer
	Months   int
	Interval time.Duration
	Now      func() time.Time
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
		r.RunOnce(ctx)

		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// RunOnce deletes the rows older than Months and logs how many.
func (r *Retention) RunOnce(ctx context.Context) {
	done, err := r.Requests.Trim(ctx, r.Now(), r.Months)

	switch {
	case err != nil && ctx.Err() == nil:
		r.Logger.ErrorContext(ctx, "budget retention", "error", err)
	case done != Trimmed{}:
		r.Logger.InfoContext(ctx, "budget rows beyond the retention deleted",
			"audit", done.Audit, "requests", done.Requests, "raises", done.Raises, "carry_overs", done.CarryOvers)
	}
}
