package budgets

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

// Portal is the actor of audit rows for what the portal does on its own.
var Portal = identity.Actor{Name: "portal"}

// CarryOver is a change of the counter of a person's budget tier by what the person used of the
// month's budget in other tiers. Units is added to the counter, or taken off it when negative, after
// a credit in another tier. Counter is where the counter stood before.
type CarryOver struct {
	ID         int64
	Created    time.Time
	Gateway    string
	Month      string
	Descriptor []string
	// Values are the values of every entry of the descriptor, the person's included. They are not
	// stored, but for the audit row.
	Values  []string
	Person  string
	Tier    string
	Units   int64
	Counter int64
	// Total and Tiers are those of its CarrySize.
	Total int64
	Tiers []string
	// Reason says in the audit log why, and is not stored either.
	Reason string
	State  RaiseState
	Error  string
	Done   time.Time
}

// CarryLost is the state of a carry-over that was recorded but never sent, because counters were lost
// (CarrySize.Lost). Its units count in the sums like those of an applied one.
const CarryLost = "lost"

// Carried is the sum of the applied and lost carry-overs onto the counter of a person's tier in a month.
type Carried struct {
	Descriptor []string
	Person     string
	Tier       string
	Units      int64
}

// Raised is what raises took off a budget's counter in a month: Applied for certain, and Possible with
// those that are pending or unknown.
type Raised struct {
	Descriptor []string
	Values     []string
	Applied    int64
	Possible   int64
}

// CarryOvers keeps the carry-overs between budget tiers in Postgres (the table budget_carry_over),
// each outcome with its row in the budget audit log.
type CarryOvers struct {
	pool *pgxpool.Pool
}

// NewCarryOvers returns the carry-overs on pool.
func NewCarryOvers(pool *pgxpool.Pool) *CarryOvers {
	return &CarryOvers{pool: pool}
}

const carriedSQL = `
SELECT descriptor, person, tier, sum(units)::bigint FROM budget_carry_over
WHERE gateway = $1 AND month = $2 AND state IN ('applied', 'lost') AND ($3::text[] IS NULL OR person = ANY($3))
GROUP BY descriptor, person, tier
ORDER BY descriptor, person, tier`

// Carried returns the applied carry-overs of gateway in month, YYYY-MM, of people, or of everyone
// for nil, as one sum per budget, person and tier.
func (s *CarryOvers) Carried(ctx context.Context, gateway, month string, people []string) ([]Carried, error) {
	rows, err := s.pool.Query(ctx, carriedSQL, gateway, month, people)
	if err != nil {
		return nil, fmt.Errorf("budgets: carried over: %w", err)
	}

	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Carried])
	if err != nil {
		return nil, fmt.Errorf("budgets: carried over: %w", err)
	}

	return out, nil
}

const (
	openCarrySQL = `
SELECT EXISTS (SELECT FROM budget_carry_over
    WHERE gateway = $1 AND month = $2 AND descriptor = $3 AND person = $4 AND state IN ('pending', 'unknown'))`

	statesSQL = `
SELECT descriptor, person, tier, CASE WHEN state = 'failed' THEN 0 ELSE units END, total_units, tiers, created_at
FROM budget_carry_over
WHERE gateway = $1 AND month = $2 AND state IN ('applied', 'lost', 'failed')
    AND ($3::text IS NULL OR person = $3 AND descriptor = $4)
ORDER BY id`

	beginCarrySQL = `
INSERT INTO budget_carry_over (gateway, month, descriptor, person, tier, units, counter_units, total_units, tiers)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING id, created_at`

	lostCarrySQL = `UPDATE budget_carry_over SET state = 'lost', error = $2, done_at = now() WHERE id = $1`
)

// States returns what was carried over through gateway in month, YYYY-MM, by carryKey.
func (s *CarryOvers) States(ctx context.Context, gateway, month string) (map[string]CarryState, error) {
	return statesOf(ctx, s.pool, gateway, month, nil, nil)
}

type queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func statesOf(ctx context.Context, q queryer, gateway, month string, person *string, descriptor []string) (map[string]CarryState, error) {
	rows, err := q.Query(ctx, statesSQL, gateway, month, person, descriptor)
	if err != nil {
		return nil, fmt.Errorf("budgets: states of carry-overs: %w", err)
	}

	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (CarryOver, error) {
		var x CarryOver

		return x, row.Scan(&x.Descriptor, &x.Person, &x.Tier, &x.Units, &x.Total, &x.Tiers, &x.Created)
	})
	if err != nil {
		return nil, fmt.Errorf("budgets: states of carry-overs: %w", err)
	}

	return carryStates(list), nil
}

func carryStates(list []CarryOver) map[string]CarryState {
	out := map[string]CarryState{}

	for _, x := range list {
		key := carryKey(x.Descriptor, x.Person)

		st := out[key]
		if st.Carried == nil {
			st.Carried = map[string]int64{}
		}

		st.Carried[x.Tier] += x.Units
		st.Times, st.Total, st.Tiers = append(st.Times, x.Created), x.Total, x.Tiers
		out[key] = st
	}

	return out
}

const raisedSQL = `
SELECT descriptor, budget_values, coalesce(sum(units) FILTER (WHERE state = 'applied'), 0)::bigint, sum(units)::bigint
FROM budget_raise
WHERE gateway = $1 AND month = $2 AND target_kind = 'budget' AND state <> 'failed'
GROUP BY descriptor, budget_values`

// Raised returns what raises took off the budgets of gateway in month, YYYY-MM.
func (s *CarryOvers) Raised(ctx context.Context, gateway, month string) ([]Raised, error) {
	return raisedOf(ctx, s.pool, gateway, month)
}

func raisedOf(ctx context.Context, q queryer, gateway, month string) ([]Raised, error) {
	rows, err := q.Query(ctx, raisedSQL, gateway, month)
	if err != nil {
		return nil, fmt.Errorf("budgets: raised: %w", err)
	}

	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Raised])
	if err != nil {
		return nil, fmt.Errorf("budgets: raised: %w", err)
	}

	return out, nil
}

// Begin records x as pending under a lock on x's budget, person and month, so that of two leaders at
// once only one carries over. size gets what was carried over so far and returns the size of x. Begin
// reports false, and records nothing, for 0 units and while another carry-over of the budget, person
// and month is pending or unknown. It also reports false for a size that is Lost, which it records as
// CarryLost with a failed row of 0 units in the audit log.
func (s *CarryOvers) Begin(ctx context.Context, x CarryOver, size CarrySizer) (CarryOver, bool, error) {
	begun := false

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		lock := strings.Join([]string{"carry over", x.Gateway, x.Month, strings.Join(x.Descriptor, "\x1f"), x.Person}, "\x1e")
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", lock); err != nil {
			return err
		}

		var open bool
		if err := tx.QueryRow(ctx, openCarrySQL, x.Gateway, x.Month, x.Descriptor, x.Person).Scan(&open); err != nil || open {
			return err
		}

		states, err := statesOf(ctx, tx, x.Gateway, x.Month, &x.Person, x.Descriptor)
		if err != nil {
			return err
		}

		z, err := size(ctx, states[carryKey(x.Descriptor, x.Person)], func(ctx context.Context) ([]Raised, error) {
			return raisedOf(ctx, tx, x.Gateway, x.Month)
		})
		if err != nil || z.Units == 0 && !z.Lost {
			return err
		}

		x.Units, x.Counter, x.Total, x.Tiers, begun = z.Units, z.Counter, z.Total, z.Tiers, !z.Lost

		if err := tx.QueryRow(ctx, beginCarrySQL, x.Gateway, x.Month, x.Descriptor, x.Person, x.Tier, x.Units, x.Counter, x.Total, nonNil(x.Tiers)).Scan(&x.ID, &x.Created); err != nil || begun {
			return err
		}

		return recordLost(ctx, tx, x)
	})
	if err != nil {
		return CarryOver{}, false, fmt.Errorf("budgets: begin carry-over: %w", err)
	}

	x.Created, x.State = x.Created.UTC(), RaisePending

	return x, begun, nil
}

func recordLost(ctx context.Context, tx pgx.Tx, x CarryOver) error {
	if _, err := tx.Exec(ctx, lostCarrySQL, x.ID, ErrCountersLost.Error()); err != nil {
		return err
	}

	_, err := record(ctx, tx, AuditRow{
		Gateway: x.Gateway, Kind: KindCarryOver, Actor: Portal, Descriptor: x.Descriptor, Values: x.Values, Month: x.Month,
		Units: new(int64(0)), PreviousUnits: &x.Counter, Reason: "counters lost", TargetKind: TargetBudget, Result: ResultFailed,
		Error: ErrCountersLost.Error(),
	})

	return err
}

const finishCarrySQL = `
UPDATE budget_carry_over SET state = $2, error = $3, done_at = now()
WHERE id = $1 AND state IN ('pending', 'unknown')
RETURNING done_at`

// Finish records the outcome of the pending or unknown carry-over x with its row in the audit log:
// applied, failed when the counter did not change, or unknown, each but applied with cause. It reports
// false, and records nothing, for a carry-over that already has an outcome.
func (s *CarryOvers) Finish(ctx context.Context, x CarryOver, state RaiseState, cause error) (bool, error) {
	x.State, x.Error = state, ""
	if cause != nil {
		x.Error = truncate(cause.Error(), maxError)
	}

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, finishCarrySQL, x.ID, string(x.State), x.Error).Scan(&x.Done); err != nil {
			return err
		}

		_, err := record(ctx, tx, AuditRow{
			Gateway: x.Gateway, Kind: KindCarryOver, Actor: Portal, Descriptor: x.Descriptor, Values: x.Values, Month: x.Month,
			Units: &x.Units, PreviousUnits: &x.Counter, Reason: x.Reason, TargetKind: TargetBudget, Result: resultOf(x.State), Error: x.Error,
		})

		return err
	})

	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("budgets: finish carry-over %d: %w", x.ID, err)
	}

	return true, nil
}

const unsettledSQL = `
SELECT id, created_at, gateway, month, descriptor, person, tier, units, counter_units, state FROM budget_carry_over
WHERE gateway = $1 AND created_at < now() - $3::interval
    AND (state = 'pending' AND month <= $2 OR state = 'unknown' AND month = $2)
ORDER BY id`

// Unsettled returns the carry-overs of gateway that began more than after ago and are still pending,
// or unknown and of month, YYYY-MM, the current one.
func (s *CarryOvers) Unsettled(ctx context.Context, gateway, month string, after time.Duration) ([]CarryOver, error) {
	rows, err := s.pool.Query(ctx, unsettledSQL, gateway, month, after)
	if err != nil {
		return nil, fmt.Errorf("budgets: unsettled carry-overs: %w", err)
	}

	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (CarryOver, error) {
		var (
			x     CarryOver
			state string
		)

		err := row.Scan(&x.ID, &x.Created, &x.Gateway, &x.Month, &x.Descriptor, &x.Person, &x.Tier, &x.Units, &x.Counter, &state)
		x.Created, x.State = x.Created.UTC(), RaiseState(state)

		return x, err
	})
	if err != nil {
		return nil, fmt.Errorf("budgets: unsettled carry-overs: %w", err)
	}

	return out, nil
}

const raisedSinceSQL = `
SELECT coalesce(sum(units) FILTER (WHERE state = 'applied'), 0)::bigint, coalesce(sum(units), 0)::bigint FROM budget_raise
WHERE gateway = $1 AND month = $2 AND target_kind = 'budget' AND descriptor = $3 AND budget_values = $4
    AND (state IN ('pending', 'unknown') OR state = 'applied' AND done_at >= $5)`

// CreditedSince returns the units that raises took off x's counter since x began: applied for certain,
// and possible with those that are pending or unknown.
func (s *CarryOvers) CreditedSince(ctx context.Context, x CarryOver) (applied, possible int64, err error) {
	if err := s.pool.QueryRow(ctx, raisedSinceSQL, x.Gateway, x.Month, x.Descriptor, x.Values, x.Created).Scan(&applied, &possible); err != nil {
		return 0, 0, fmt.Errorf("budgets: credits beside a carry-over: %w", err)
	}

	return applied, possible, nil
}
