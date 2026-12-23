package budgets

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

// TargetKind is what a request or a raise is for.
type TargetKind string

// The kinds of targets: a budget of the policies or a virtual key's budget.
const (
	TargetBudget TargetKind = "budget"
	TargetKey    TargetKind = "key"
)

// Target names the counter a request or a raise is for: a budget by the entry names of its
// descriptor and the values of every entry, the person's included, or a key by its name alone.
type Target struct {
	Kind       TargetKind
	Descriptor []string
	Values     []string
}

// BudgetTarget returns the target of the budget counter with the entry names and values.
func BudgetTarget(descriptor, values []string) Target {
	return Target{Kind: TargetBudget, Descriptor: slices.Clone(descriptor), Values: slices.Clone(values)}
}

// KeyTarget returns the target of the budget of the key name.
func KeyTarget(name string) Target {
	return Target{Kind: TargetKey, Descriptor: []string{}, Values: []string{name}}
}

// Equal reports whether t and o name the same counter.
func (t Target) Equal(o Target) bool {
	return t.Kind == o.Kind && slices.Equal(t.Descriptor, o.Descriptor) && slices.Equal(t.Values, o.Values)
}

func (t Target) lock(gateway, month string) string {
	return strings.Join([]string{gateway, month, string(t.Kind), strings.Join(t.Descriptor, "\x1f"), strings.Join(t.Values, "\x1f")}, "\x1e")
}

// RequestState is where a request for more budget stands.
type RequestState string

// The states of a request. A request of a past month that is still open has expired; nobody can
// grant or decline it any more.
const (
	RequestOpen     RequestState = "open"
	RequestGranted  RequestState = "granted"
	RequestDeclined RequestState = "declined"
	RequestExpired  RequestState = "expired"
)

// Request is a person's request for more budget in a month, YYYY-MM in UTC.
type Request struct {
	ID        int64
	Created   time.Time
	Gateway   string
	Month     string
	Requester identity.Actor
	Target    Target
	Units     int64
	Reason    string
	State     RequestState
	Decided   time.Time
	Decider   identity.Actor
	Decision  string
	// Raise is the newest raise for the request, nil before any.
	Raise *Raise
}

// RaiseState is where a credit at the counter stands.
type RaiseState string

// The states of a raise: pending from the check of the cap until the rate limit service answers
// the credit, then applied, failed when nothing was credited, or unknown when the credit was sent
// but no answer came, or the portal stopped before it recorded one. An unknown raise counts
// against the cap of its counter and month like a pending one.
const (
	RaisePending RaiseState = "pending"
	RaiseApplied RaiseState = "applied"
	RaiseFailed  RaiseState = "failed"
	RaiseUnknown RaiseState = "unknown"
)

// Raise is a credit at a target's counter for the rest of a month. Requested is what the admin
// asked to credit, Units what was credited after the cap, Counter the counter before the credit
// and Remaining what the counter still allowed after it. IdempotencyKey, when set, makes a second
// raise with the same key on the gateway return the first one (Repeated) instead of crediting again.
type Raise struct {
	IdempotencyKey string
	Repeated       bool

	ID        int64
	Created   time.Time
	Gateway   string
	Month     string
	Actor     identity.Actor
	Target    Target
	Requested int64
	Units     int64
	Counter   int64
	Reason    string
	RequestID *int64
	State     RaiseState
	Error     string
	Remaining *int64
	Done      time.Time
}

// Capped reports that less was credited than asked for, because the counter stood lower.
func (r Raise) Capped() bool { return r.Units < r.Requested }

// The errors of requests and raises.
var (
	ErrRequestOpen     = errors.New("an open request for this budget exists")
	ErrRequestNotFound = errors.New("no such request")
	ErrRequestDecided  = errors.New("the request was granted or declined, or a raise for it is being applied")
	ErrRequestExpired  = errors.New("the request is of a past month and has expired")
	ErrAboveRequest    = errors.New("a grant may not exceed the amount requested")
	ErrTargetMismatch  = errors.New("the raise names another budget than the request")
	ErrNothingToCredit = errors.New("nothing to credit: the counter stands at no more than the credits still being applied")
)

// Requests keeps the requests for more budget and the raises in Postgres (journal migration 022),
// each change with its row in the budget audit log.
type Requests struct {
	pool *pgxpool.Pool
}

// NewRequests returns the requests and raises on pool.
func NewRequests(pool *pgxpool.Pool) *Requests {
	return &Requests{pool: pool}
}

const maxError = 500

const openSQL = `
INSERT INTO budget_request (gateway, month, requester, requester_subject, requester_issuer, target_kind, descriptor,
    budget_values, units, reason)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING id, created_at`

// Open records r as an open request with its audit row and returns it with its id and time. It
// fails with ErrRequestOpen while an open request of the month names the same target.
func (s *Requests) Open(ctx context.Context, r Request) (Request, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, openSQL, r.Gateway, r.Month, r.Requester.Name, r.Requester.Subject, r.Requester.Issuer,
			string(r.Target.Kind), nonNil(r.Target.Descriptor), nonNil(r.Target.Values), r.Units, r.Reason,
		).Scan(&r.ID, &r.Created); err != nil {
			return err
		}

		_, err := record(ctx, tx, AuditRow{
			Gateway: r.Gateway, Kind: KindRequest, Actor: r.Requester, Descriptor: r.Target.Descriptor,
			Values: r.Target.Values, Month: r.Month, Units: &r.Units, Reason: r.Reason, TargetKind: r.Target.Kind,
			RequestID: &r.ID,
		})

		return err
	})

	switch {
	case violates(err, "budget_request_open"):
		return Request{}, ErrRequestOpen
	case err != nil:
		return Request{}, fmt.Errorf("budgets: open request: %w", err)
	}

	r.Created, r.State = r.Created.UTC(), RequestOpen

	return r, nil
}

func violates(err error, constraint string) bool {
	var pg *pgconn.PgError

	return errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == constraint
}

// RequestFilter selects requests; an empty field selects any. Requester selects the requests of a
// person by subject and issuer, Since those of that month or later, Open the open ones only.
// Current is the current month, YYYY-MM in UTC, before which an open request shows as expired.
// Limit is the most requests returned, DefaultRequestLimit for 0 and every one for less than 0.
type RequestFilter struct {
	Gateway   string
	Month     string
	Since     string
	Requester *identity.Actor
	Open      bool
	Current   string
	Limit     int
}

const requestColumns = `
r.id, r.created_at, r.gateway, r.month, r.requester, r.requester_subject, r.requester_issuer, r.target_kind,
r.descriptor, r.budget_values, r.units, r.reason, r.state, r.decided_at, r.decider, r.decider_subject,
r.decider_issuer, r.decision,
x.id, x.created_at, x.actor, x.actor_subject, x.actor_issuer, x.requested_units, x.units, x.counter_units, x.reason,
x.state, x.error, x.remaining_units, x.done_at, coalesce(x.idempotency_key, '')`

const requestFrom = `
FROM budget_request r
LEFT JOIN LATERAL (SELECT * FROM budget_raise WHERE request_id = r.id ORDER BY id DESC LIMIT 1) x ON true`

const listRequestsSQL = `SELECT ` + requestColumns + requestFrom + `
WHERE ($1 = '' OR r.gateway = $1)
    AND ($2 = '' OR r.month = $2)
    AND ($3 = '' OR r.month >= $3)
    AND ($4 = '' OR (r.requester_subject = $4 AND r.requester_issuer = $5))
    AND (NOT $6 OR r.state = 'open')
ORDER BY r.created_at DESC, r.id DESC
LIMIT $7`

// DefaultRequestLimit is how many requests List returns without a Limit.
const DefaultRequestLimit = 500

// List returns the requests f selects, newest first, each with its newest raise, and whether more
// than f's limit matched, so that the list is cut.
func (s *Requests) List(ctx context.Context, f RequestFilter) ([]Request, bool, error) {
	subject, issuer := "", ""
	if f.Requester != nil {
		subject, issuer = f.Requester.Subject, f.Requester.Issuer
		if subject == "" {
			return []Request{}, false, nil
		}
	}

	var limit *int

	switch {
	case f.Limit == 0:
		limit = new(DefaultRequestLimit + 1)
	case f.Limit > 0:
		limit = new(f.Limit + 1)
	}

	rows, err := s.pool.Query(ctx, listRequestsSQL, f.Gateway, f.Month, f.Since, subject, issuer, f.Open, limit)
	if err != nil {
		return nil, false, fmt.Errorf("budgets: list requests: %w", err)
	}

	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Request, error) { return scanRequest(row, f.Current) })
	if err != nil {
		return nil, false, fmt.Errorf("budgets: list requests: %w", err)
	}

	if limit != nil && len(out) == *limit {
		return out[:*limit-1], true, nil
	}

	return out, false, nil
}

const countOpenSQL = `SELECT count(*) FROM budget_request WHERE gateway = $1 AND month = $2 AND state = 'open'`

// CountOpen returns the number of open requests of gateway in month, YYYY-MM.
func (s *Requests) CountOpen(ctx context.Context, gateway, month string) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx, countOpenSQL, gateway, month).Scan(&n); err != nil {
		return 0, fmt.Errorf("budgets: count open requests: %w", err)
	}

	return n, nil
}

const raisedPerKeySQL = `
SELECT budget_values[1], sum(units) FROM budget_raise
WHERE gateway = $1 AND month = $2 AND target_kind = 'key' AND state = 'applied'
GROUP BY budget_values[1]`

// KeyCredits returns the units of the applied raises of each key of gateway in month, YYYY-MM.
func (s *Requests) KeyCredits(ctx context.Context, gateway, month string) (map[string]int64, error) {
	rows, err := s.pool.Query(ctx, raisedPerKeySQL, gateway, month)
	if err != nil {
		return nil, fmt.Errorf("budgets: key credits: %w", err)
	}

	out := map[string]int64{}

	_, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (struct{}, error) {
		var (
			name  string
			units int64
		)

		err := row.Scan(&name, &units)
		out[name] = units

		return struct{}{}, err
	})
	if err != nil {
		return nil, fmt.Errorf("budgets: key credits: %w", err)
	}

	return out, nil
}

const getRequestSQL = `SELECT ` + requestColumns + requestFrom + ` WHERE r.gateway = $1 AND r.id = $2`

// Get returns the request id of gateway with its newest raise, ErrRequestNotFound when there is none.
func (s *Requests) Get(ctx context.Context, gateway string, id int64, current string) (Request, error) {
	rows, err := s.pool.Query(ctx, getRequestSQL, gateway, id)
	if err != nil {
		return Request{}, fmt.Errorf("budgets: get request: %w", err)
	}

	r, err := pgx.CollectOneRow(rows, func(row pgx.CollectableRow) (Request, error) { return scanRequest(row, current) })

	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Request{}, ErrRequestNotFound
	case err != nil:
		return Request{}, fmt.Errorf("budgets: get request: %w", err)
	}

	return r, nil
}

func scanRequest(row pgx.CollectableRow, current string) (Request, error) {
	var (
		r                Request
		kind, state      string
		decided          *time.Time
		raiseID          *int64
		raiseAt, done    *time.Time
		actor, sub, iss  *string
		requested, units *int64
		counter          *int64
		reason, rstate   *string
		rerr             *string
		remaining        *int64
		idempotency      string
	)

	if err := row.Scan(&r.ID, &r.Created, &r.Gateway, &r.Month, &r.Requester.Name, &r.Requester.Subject,
		&r.Requester.Issuer, &kind, &r.Target.Descriptor, &r.Target.Values, &r.Units, &r.Reason, &state, &decided,
		&r.Decider.Name, &r.Decider.Subject, &r.Decider.Issuer, &r.Decision,
		&raiseID, &raiseAt, &actor, &sub, &iss, &requested, &units, &counter, &reason, &rstate, &rerr, &remaining, &done,
		&idempotency,
	); err != nil {
		return Request{}, err
	}

	r.Created, r.Target.Kind, r.State = r.Created.UTC(), TargetKind(kind), stateAt(RequestState(state), r.Month, current)
	if decided != nil {
		r.Decided = decided.UTC()
	}

	if raiseID != nil {
		x := &Raise{
			ID: *raiseID, Created: raiseAt.UTC(), Gateway: r.Gateway, Month: r.Month,
			Actor:  identity.Actor{Name: *actor, Subject: *sub, Issuer: *iss},
			Target: r.Target, Requested: *requested, Units: *units, Counter: *counter, Reason: *reason,
			RequestID: &r.ID, State: RaiseState(*rstate), Error: *rerr, Remaining: remaining, IdempotencyKey: idempotency,
		}
		if done != nil {
			x.Done = done.UTC()
		}

		r.Raise = x
	}

	return r, nil
}

func stateAt(stored RequestState, month, current string) RequestState {
	if stored == RequestOpen && current != "" && month < current {
		return RequestExpired
	}

	return stored
}

const lockRequestSQL = `
SELECT state, month, units, target_kind, descriptor, budget_values,
    EXISTS (SELECT FROM budget_raise WHERE request_id = $2 AND state IN ('pending', 'applied'))
FROM budget_request WHERE gateway = $1 AND id = $2 FOR UPDATE`

type lockedRequest struct {
	state   RequestState
	month   string
	units   int64
	target  Target
	raising bool
}

func lockRequest(ctx context.Context, tx pgx.Tx, gateway string, id int64, current string) (lockedRequest, error) {
	var (
		l           lockedRequest
		state, kind string
	)

	err := tx.QueryRow(ctx, lockRequestSQL, gateway, id).Scan(&state, &l.month, &l.units, &kind, &l.target.Descriptor,
		&l.target.Values, &l.raising)

	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return l, ErrRequestNotFound
	case err != nil:
		return l, err
	}

	l.state, l.target.Kind = RequestState(state), TargetKind(kind)

	switch {
	case l.state != RequestOpen || l.raising:
		return l, ErrRequestDecided
	case l.month != current:
		return l, ErrRequestExpired
	}

	return l, nil
}

const declineSQL = `
UPDATE budget_request SET state = 'declined', decided_at = now(), decider = $3, decider_subject = $4,
    decider_issuer = $5, decision = $6
WHERE gateway = $1 AND id = $2`

// Decline declines the open request id of gateway for actor with reason and records it in the audit
// log. It fails with ErrRequestNotFound, ErrRequestDecided or, for a request of another month than
// current, ErrRequestExpired.
func (s *Requests) Decline(ctx context.Context, gateway string, id int64, actor identity.Actor, reason, current string) (Request, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		l, err := lockRequest(ctx, tx, gateway, id, current)
		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, declineSQL, gateway, id, actor.Name, actor.Subject, actor.Issuer, reason); err != nil {
			return err
		}

		_, err = record(ctx, tx, AuditRow{
			Gateway: gateway, Kind: KindDecline, Actor: actor, Descriptor: l.target.Descriptor, Values: l.target.Values,
			Month: l.month, Units: &l.units, Reason: reason, TargetKind: l.target.Kind, RequestID: &id,
		})

		return err
	})
	if err != nil {
		return Request{}, requestError("decline request", err)
	}

	return s.Get(ctx, gateway, id, current)
}

func requestError(op string, err error) error {
	for _, known := range []error{ErrRequestNotFound, ErrRequestDecided, ErrRequestExpired, ErrAboveRequest, ErrTargetMismatch, ErrNothingToCredit} {
		if errors.Is(err, known) {
			return err
		}
	}

	if violates(err, "budget_raise_request") {
		return ErrRequestDecided
	}

	return fmt.Errorf("budgets: %s: %w", op, err)
}

const pendingSQL = `
SELECT coalesce(sum(units), 0) FROM budget_raise
WHERE gateway = $1 AND month = $2 AND target_kind = $3 AND descriptor = $4 AND budget_values = $5
    AND state IN ('pending', 'unknown')`

const beginRaiseSQL = `
INSERT INTO budget_raise (gateway, month, actor, actor_subject, actor_issuer, target_kind, descriptor, budget_values,
    requested_units, units, counter_units, reason, request_id, idempotency_key)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, NULLIF($14, ''))
RETURNING id, created_at`

const raiseColumns = `id, created_at, gateway, month, actor, actor_subject, actor_issuer, target_kind, descriptor,
    budget_values, requested_units, units, counter_units, reason, request_id, state, error, remaining_units, done_at,
    coalesce(idempotency_key, '')`

const repeatedSQL = `SELECT ` + raiseColumns + ` FROM budget_raise WHERE gateway = $1 AND idempotency_key = $2`

// BeginRaise checks the cap of x and records it as pending with a pending row in the audit log, in
// one transaction that holds a lock on x's target and month, so that two raises of the same counter
// at once cannot both pass the cap. read returns the counter as the rate limit service answers it
// without counting. The credit is the smaller of x.Requested and the counter less the credits of
// the target and month still pending or unknown; it fails with ErrNothingToCredit when that is
// nothing. A raise for a request takes the request's target, and fails as Decline does or with
// ErrAboveRequest. A raise whose IdempotencyKey the gateway already has returns that raise, marked
// Repeated, and changes nothing.
func (s *Requests) BeginRaise(ctx context.Context, x Raise, read func(context.Context) (int64, error)) (Raise, error) {
	if x.IdempotencyKey != "" {
		if seen, ok, err := s.repeated(ctx, x.Gateway, x.IdempotencyKey); err != nil || ok {
			return seen, err
		}
	}

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockRaise(ctx, tx, x); err != nil {
			return err
		}

		counter, err := read(ctx)
		if err != nil {
			return err
		}

		var pending int64
		if err := tx.QueryRow(ctx, pendingSQL, x.Gateway, x.Month, string(x.Target.Kind), nonNil(x.Target.Descriptor),
			nonNil(x.Target.Values)).Scan(&pending); err != nil {
			return err
		}

		x.Counter = counter
		if x.Units, err = CreditOf(x.Requested, counter, pending); err != nil {
			return err
		}

		if err := tx.QueryRow(ctx, beginRaiseSQL, x.Gateway, x.Month, x.Actor.Name, x.Actor.Subject, x.Actor.Issuer,
			string(x.Target.Kind), nonNil(x.Target.Descriptor), nonNil(x.Target.Values), x.Requested, x.Units, x.Counter,
			x.Reason, x.RequestID, x.IdempotencyKey).Scan(&x.ID, &x.Created); err != nil {
			return err
		}

		x.State = RaisePending

		return recordRaise(ctx, tx, x)
	})

	if x.IdempotencyKey != "" && violates(err, "budget_raise_idempotency") {
		seen, _, rerr := s.repeated(ctx, x.Gateway, x.IdempotencyKey)

		return seen, rerr
	}

	if err != nil {
		return Raise{}, requestError("begin raise", err)
	}

	x.Created = x.Created.UTC()

	return x, nil
}

func lockRaise(ctx context.Context, tx pgx.Tx, x Raise) error {
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", x.Target.lock(x.Gateway, x.Month)); err != nil {
		return err
	}

	if x.RequestID == nil {
		return nil
	}

	l, err := lockRequest(ctx, tx, x.Gateway, *x.RequestID, x.Month)

	switch {
	case err != nil:
		return err
	case !l.target.Equal(x.Target):
		return ErrTargetMismatch
	case x.Requested > l.units:
		return ErrAboveRequest
	}

	return nil
}

func (s *Requests) repeated(ctx context.Context, gateway, key string) (Raise, bool, error) {
	rows, err := s.pool.Query(ctx, repeatedSQL, gateway, key)
	if err != nil {
		return Raise{}, false, fmt.Errorf("budgets: repeated raise: %w", err)
	}

	x, err := pgx.CollectOneRow(rows, scanRaise)

	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Raise{}, false, nil
	case err != nil:
		return Raise{}, false, fmt.Errorf("budgets: repeated raise: %w", err)
	}

	x.Repeated = true

	return x, true, nil
}

func scanRaise(row pgx.CollectableRow) (Raise, error) {
	var (
		x           Raise
		kind, state string
		done        *time.Time
	)

	err := row.Scan(&x.ID, &x.Created, &x.Gateway, &x.Month, &x.Actor.Name, &x.Actor.Subject, &x.Actor.Issuer, &kind,
		&x.Target.Descriptor, &x.Target.Values, &x.Requested, &x.Units, &x.Counter, &x.Reason, &x.RequestID, &state,
		&x.Error, &x.Remaining, &done, &x.IdempotencyKey)
	x.Target.Kind, x.State, x.Created = TargetKind(kind), RaiseState(state), x.Created.UTC()

	if done != nil {
		x.Done = done.UTC()
	}

	return x, err
}

func resultOf(state RaiseState) string {
	switch state {
	case RaisePending:
		return ResultPending
	case RaiseFailed:
		return ResultFailed
	case RaiseUnknown:
		return ResultUnknown
	case RaiseApplied:
	}

	return ResultDone
}

func recordRaise(ctx context.Context, tx pgx.Tx, x Raise) error {
	_, err := record(ctx, tx, AuditRow{
		Gateway: x.Gateway, Kind: KindRaise, Actor: x.Actor, Descriptor: x.Target.Descriptor, Values: x.Target.Values,
		Month: x.Month, Units: &x.Units, PreviousUnits: &x.Counter, Reason: x.Reason, TargetKind: x.Target.Kind,
		RequestID: x.RequestID, RaiseID: &x.ID, Result: resultOf(x.State), Error: x.Error,
	})

	return err
}

// CreditOf is what a raise of requested units credits on a counter that stands at counter while
// credits of pending units are still being applied: as much as asked, at most the counter less the
// pending credits, so that the counter never goes below zero. It fails with ErrNothingToCredit
// when that leaves nothing.
func CreditOf(requested, counter, pending int64) (int64, error) {
	units := min(requested, counter-pending)
	if units <= 0 {
		return 0, ErrNothingToCredit
	}

	return units, nil
}

const finishRaiseSQL = `
UPDATE budget_raise SET state = $2, error = $3, remaining_units = $4, done_at = now()
WHERE id = $1 AND state = 'pending'
RETURNING done_at`

const grantSQL = `
UPDATE budget_request SET state = 'granted', decided_at = $2, decider = $3, decider_subject = $4,
    decider_issuer = $5, decision = $6
WHERE id = $1 AND state = 'open'`

// FinishRaise records the outcome of the pending raise x: state applied with what remains, failed
// when nothing was credited, or unknown when the credit was sent without an answer, each but applied
// with cause. An applied raise for a request grants the request. Each gets its row in the audit log.
func (s *Requests) FinishRaise(ctx context.Context, x Raise, state RaiseState, remaining *int64, cause error) (Raise, error) {
	x.State, x.Error, x.Remaining = state, "", remaining
	if state != RaiseApplied {
		x.Remaining = nil
	}

	if cause != nil {
		x.Error = truncate(cause.Error(), maxError)
	}

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, finishRaiseSQL, x.ID, string(x.State), x.Error, x.Remaining).Scan(&x.Done); err != nil {
			return err
		}

		if x.State == RaiseApplied && x.RequestID != nil {
			if _, err := tx.Exec(ctx, grantSQL, *x.RequestID, x.Done, x.Actor.Name, x.Actor.Subject, x.Actor.Issuer, x.Reason); err != nil {
				return err
			}
		}

		return recordRaise(ctx, tx, x)
	})
	if err != nil {
		return x, fmt.Errorf("budgets: finish raise %d: %w", x.ID, err)
	}

	x.Done = x.Done.UTC()

	return x, nil
}

// ErrStopped is the cause of a raise that stayed pending: the portal stopped, or could not record
// the answer, before the raise had an outcome.
var ErrStopped = errors.New("the portal recorded no answer of the rate limit service; the credit may or may not have been taken")

const staleSQL = `
UPDATE budget_raise SET state = 'unknown', error = $2, done_at = now()
WHERE state = 'pending' AND created_at < $1
RETURNING ` + raiseColumns

// ResolveStale marks every raise still pending that began before cutoff as unknown, each with its
// row in the audit log, and returns how many it marked. A request whose raise is unknown can be
// granted or declined again, while the unknown credit keeps counting against the cap.
func (s *Requests) ResolveStale(ctx context.Context, cutoff time.Time) (int, error) {
	var n int

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, staleSQL, cutoff.UTC(), ErrStopped.Error())
		if err != nil {
			return err
		}

		stale, err := pgx.CollectRows(rows, scanRaise)
		if err != nil {
			return err
		}

		for _, x := range stale {
			if err := recordRaise(ctx, tx, x); err != nil {
				return err
			}
		}

		n = len(stale)

		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("budgets: resolve stale raises: %w", err)
	}

	return n, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}

	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}

	return s[:n]
}
