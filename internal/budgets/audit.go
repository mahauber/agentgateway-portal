package budgets

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

// Kind is what a row of the budget audit log records.
type Kind string

// The kinds of rows. KindAmount is a change of an amount made through the portal, KindRequest a
// person's request for more budget, KindDecline an admin's decline of a request, KindRaise a credit
// at the counter, granted for a request or not, and KindCarryOver what the portal added to the counter
// of a person's budget tier because the person used it in another tier.
const (
	KindAmount    Kind = "amount"
	KindRequest   Kind = "request"
	KindDecline   Kind = "decline"
	KindRaise     Kind = "raise"
	KindCarryOver Kind = "carry_over"
)

// Kinds lists every Kind.
var Kinds = []Kind{KindAmount, KindRequest, KindDecline, KindRaise, KindCarryOver}

// The results of a row: every row but those of raises and carry-overs is done. A raise has a row
// pending when its cap is checked and one done, failed or unknown with its outcome. A carry-over has
// one with its outcome, and one more once an unknown outcome is settled.
const (
	ResultDone    = "done"
	ResultFailed  = "failed"
	ResultPending = "pending"
	ResultUnknown = "unknown"
)

// AuditRow is one row of the budget audit log: who changed which budget of which gateway, for
// which month, from what to what, and why. Units and PreviousUnits are nil for no amount. A row of
// a request, a decline or a raise names its Target; Units is the amount asked for, declined or
// credited, and PreviousUnits of a raise is the counter before the credit. Units of a carry-over is
// what was added to the counter, negative for what was taken off, and PreviousUnits the counter before.
type AuditRow struct {
	ID            int64
	At            time.Time
	Gateway       string
	Kind          Kind
	Actor         identity.Actor
	Descriptor    []string
	Values        []string
	Month         string
	Units         *int64
	PreviousUnits *int64
	Reason        string
	TargetKind    TargetKind
	RequestID     *int64
	RaiseID       *int64
	Result        string
	Error         string
}

// AuditFilter selects rows of one gateway; an empty field selects any. Month is the month, YYYY-MM
// in UTC, of the row's time.
type AuditFilter struct {
	Gateway string
	Month   string
	Actor   string
	Kind    Kind
}

// AuditLog is the append-only budget audit log in Postgres (journal migrations 021, 022 and 023);
// only the retention deletes from it (Requests.Trim).
type AuditLog struct {
	pool *pgxpool.Pool
}

// NewAuditLog returns the audit log on pool.
func NewAuditLog(pool *pgxpool.Pool) *AuditLog {
	return &AuditLog{pool: pool}
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const recordSQL = `
INSERT INTO budget_audit (gateway, kind, actor, actor_subject, actor_issuer, descriptor, budget_values, month,
    units, previous_units, reason, target_kind, request_id, raise_id, result, error)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, NULLIF($12, ''), $13, $14, $15, $16)
RETURNING id, at`

// Record appends r and returns it with its id and time.
func (l *AuditLog) Record(ctx context.Context, r AuditRow) (AuditRow, error) {
	return record(ctx, l.pool, r)
}

func record(ctx context.Context, q querier, r AuditRow) (AuditRow, error) {
	if r.Result == "" {
		r.Result = ResultDone
	}

	if err := q.QueryRow(ctx, recordSQL, r.Gateway, string(r.Kind), r.Actor.Name, r.Actor.Subject, r.Actor.Issuer,
		nonNil(r.Descriptor), nonNil(r.Values), r.Month, r.Units, r.PreviousUnits, r.Reason, string(r.TargetKind),
		r.RequestID, r.RaiseID, r.Result, r.Error,
	).Scan(&r.ID, &r.At); err != nil {
		return AuditRow{}, fmt.Errorf("budgets: record audit: %w", err)
	}

	r.At = r.At.UTC()

	return r, nil
}

const listSQL = `
SELECT id, at, gateway, kind, actor, actor_subject, actor_issuer, descriptor, budget_values, month, units,
    previous_units, reason, coalesce(target_kind, ''), request_id, raise_id, result, error
FROM budget_audit
WHERE gateway = $1
    AND ($2 = '' OR (at >= to_date($2, 'YYYY-MM')::timestamp AT TIME ZONE 'UTC'
        AND at < (to_date($2, 'YYYY-MM') + interval '1 month') AT TIME ZONE 'UTC'))
    AND ($3 = '' OR actor = $3)
    AND ($4 = '' OR kind = $4)
ORDER BY at DESC, id DESC`

// List returns the rows f selects, newest first.
func (l *AuditLog) List(ctx context.Context, f AuditFilter) ([]AuditRow, error) {
	rows, err := l.pool.Query(ctx, listSQL, f.Gateway, f.Month, f.Actor, string(f.Kind))
	if err != nil {
		return nil, fmt.Errorf("budgets: list audit: %w", err)
	}

	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (AuditRow, error) {
		var (
			a            AuditRow
			kind, target string
		)

		err := r.Scan(&a.ID, &a.At, &a.Gateway, &kind, &a.Actor.Name, &a.Actor.Subject, &a.Actor.Issuer,
			&a.Descriptor, &a.Values, &a.Month, &a.Units, &a.PreviousUnits, &a.Reason, &target, &a.RequestID, &a.RaiseID,
			&a.Result, &a.Error)
		a.Kind, a.TargetKind, a.At = Kind(kind), TargetKind(target), a.At.UTC()

		return a, err
	})
	if err != nil {
		return nil, fmt.Errorf("budgets: list audit: %w", err)
	}

	return out, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}

	return s
}

const latestSQL = `
SELECT DISTINCT ON (descriptor, budget_values) descriptor, budget_values, units
FROM budget_audit
WHERE gateway = $1 AND kind = 'amount'
ORDER BY descriptor, budget_values, at DESC, id DESC`

// Latest returns the newest amount the log records for each budget of gateway, by key; nil for a
// removed one.
func (l *AuditLog) Latest(ctx context.Context, gateway string) (map[string]*int64, error) {
	rows, err := l.pool.Query(ctx, latestSQL, gateway)
	if err != nil {
		return nil, fmt.Errorf("budgets: latest amounts: %w", err)
	}

	out := map[string]*int64{}

	_, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (struct{}, error) {
		var (
			descriptor, values []string
			units              *int64
		)

		if err := r.Scan(&descriptor, &values, &units); err != nil {
			return struct{}{}, err
		}

		out[Key(descriptor, values)] = units

		return struct{}{}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("budgets: latest amounts: %w", err)
	}

	return out, nil
}
