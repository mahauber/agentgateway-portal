package people

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
)

// ErasedPrefix starts the random id that stands for an erased person in the journal. ErasedPerson
// stands for every erased person elsewhere: it is the same for all, so that nothing links a name that
// stays beside it to the random id.
const (
	ErasedPrefix = "erased-"
	ErasedPerson = "erased"
)

func isErased(id string) bool { return id == ErasedPerson || strings.HasPrefix(id, ErasedPrefix) }

// Actions says what an erasure does with what the person did as an admin or as the owner of a key.
type Actions string

// KeepActions leaves the person's own actions in the audit log until its retention ends,
// ReplaceActions puts ErasedPerson in their place.
const (
	KeepActions    Actions = "keep"
	ReplaceActions Actions = "replace"
)

// The times of an erasure: a pass every PassEvery, or RetryAfter after one that failed, until one that
// begins ErasureLasts or later after the first ends without an error.
const (
	PassEvery    = time.Hour
	RetryAfter   = 10 * time.Minute
	ErasureLasts = 24 * time.Hour
)

// Counts are numbers of rows and objects by what they are.
type Counts map[string]int64

// What an erasure counts as changed.
const (
	countCalls          = "calls"
	countDailySums      = "daily_sums"
	countBudgetTiers    = "budget_tiers"
	countCarryOvers     = "carry_overs"
	countSessions       = "sessions"
	countBudgetRequests = "budget_requests"
	countRaises         = "raises"
	countBudgetActions  = "budget_actions"
	countAlerts         = "alerts"
	countPersonRequests = "person_requests"
	countKeys           = "keys"
	countKeyActions     = "key_actions"
	countCallsDeleted   = "calls_deleted"
)

// What an erasure counts as left as it is.
const (
	leftOwnActions    = "own_actions"
	leftSharedAddress = "shared_address"
	leftWorkingKeys   = "working_keys"
	leftForeignKeys   = "foreign_keys"
	leftUnreadable    = "unreadable"
	leftAmounts       = "budget_amounts"
	leftUnknownEntry  = "unknown_budget_entries"
	leftSessions      = "other_sign_ins"
	leftMonthlySums   = "monthly_sums"
	leftGateways      = "missing_gateways"
)

// What an erasure counts as gone wrong, beside the codes of a Blocker.
const (
	failedGateway  = "gateway_unavailable"
	failedChanged  = "changed_meanwhile"
	failedInternal = "internal"
)

// Blocker is what must be settled before a person can be erased: a key of theirs that still works,
// or an open budget request of this month.
type Blocker struct {
	Code    string `json:"code"`
	Gateway string `json:"gateway"`
	Key     string `json:"key,omitzero"`
	Request int64  `json:"request,omitzero"`
}

// The codes of a Blocker.
const (
	BlockedByKey     = "working_key"
	BlockedByRequest = "open_request"
)

// BlockedError refuses an erasure because of its blockers.
type BlockedError struct{ Blockers []Blocker }

// Error lists the blockers.
func (e *BlockedError) Error() string {
	parts := make([]string, 0, len(e.Blockers))

	for _, b := range e.Blockers {
		if b.Code == BlockedByKey {
			parts = append(parts, "the key "+b.Gateway+"/"+b.Key+" still works")
		} else {
			parts = append(parts, fmt.Sprintf("the budget request %d of gateway %s is open", b.Request, b.Gateway))
		}
	}

	return "people: the person cannot be erased: " + strings.Join(parts, "; ")
}

// The errors of StartErasure beside BlockedError.
var (
	ErrErasureOpen    = errors.New("people: an erasure of one of these ids is still open")
	ErrReasonNames    = errors.New("the reason holds an id or a name recorded for one of them; it is kept, so it must not name the person. Name your case instead, for example its number")
	ErrErasedID       = errors.New("the id " + ErasedPerson + " and those that start with " + ErasedPrefix + " stand for people who were erased")
	ErrUnknownActions = errors.New("actions must be keep or replace")
	ErrOwnActions     = errors.New("nobody removes their own name from the audit log: another admin must start an erasure of you with replace")
	errErasureClosed  = errors.New("people: the erasure is no longer open")
)

// Preview is what an erasure would change now, what it would leave, and what stands in its way:
// the blockers, and the ids that match nothing and would refuse the start. ByAddress are the keys it
// would change because of an e-mail address alone. Names are all ids with the names recorded for each, so
// that an id of someone else stands out.
type Preview struct {
	Counts    Counts       `json:"counts"`
	Left      Counts       `json:"left"`
	Blocked   []Blocker    `json:"blocked"`
	Unknown   Person       `json:"unknown"`
	ByAddress []AddressKey `json:"by_address"`
	Names     []NamedID    `json:"names"`
}

// Erasure is one erasure as the portal keeps it, without the ids of the person. State is open, done, or
// failed for one the leader refused before it changed anything. ErasedID is set by StartErasure only,
// and not when the admin who asked erased themselves: the one id missing in a list of the others would
// be theirs. The numbers of their calls and sums are left out of Counts and Left for the same reason.
// Errors counts what went wrong in the last pass, by code.
type Erasure struct {
	ID        int64
	Created   time.Time
	Actor     string
	Subject   string
	Reason    string
	State     string
	Actions   Actions
	ErasedID  string `db:"-"`
	Counts    Counts
	Left      Counts
	Passes    int
	FirstPass *time.Time
	LastPass  *time.Time
	NextPass  *time.Time
	Done      *time.Time
	Errors    Counts
}

const erasureColumns = `id, created_at, actor, actor_subject, reason, state, actions,
    CASE WHEN own THEN counts - ARRAY['` + countCalls + `', '` + countCallsDeleted + `', '` + countDailySums + `'] ELSE counts END,
    CASE WHEN own THEN remaining - '` + leftMonthlySums + `' ELSE remaining END, passes, first_pass_at, last_pass_at, next_pass_at, done_at, errors`

type storedIDs struct {
	Person

	Spellings []string `json:"spellings"`
	Contested []string `json:"contested"`
	Gateways  []string `json:"gateways"`
}

type erasure struct {
	s        *Service
	row      int64
	randomID string
	doc      *document
	actions  Actions
	gateways []string
	unknown  Person
	named    []NamedID
	dry      bool
	counts   Counts
	left     Counts
}

func (s *Service) newErasure(p Person, randomID string, actions Actions) *erasure {
	return &erasure{
		s: s, randomID: randomID, actions: actions, counts: Counts{}, left: Counts{},
		doc: &document{person: p, budgets: s.budgets},
	}
}

func (e *erasure) person() Person { return e.doc.person }

func (e *erasure) stored() (string, error) {
	ids, err := json.Marshal(storedIDs{Person: e.person(), Spellings: e.doc.spellings, Contested: e.doc.contested, Gateways: e.gateways})
	if err != nil {
		return "", fmt.Errorf("people: encode ids: %w", err)
	}

	return string(ids), nil
}

func checkErasure(p Person, actions Actions, reason string, by identity.Actor) error {
	if err := p.Check(); err != nil {
		return err
	}

	if actions != KeepActions && actions != ReplaceActions {
		return ErrUnknownActions
	}

	if actions == ReplaceActions && p.isActor(by) {
		return ErrOwnActions
	}

	ids := slices.Concat(p.JournalIDs, p.subjects(), p.Emails)

	if slices.ContainsFunc(ids, isErased) {
		return ErrErasedID
	}

	if p.isIn(reason) {
		return ErrReasonNames
	}

	return nil
}

// InvalidError is a request for an erasure that can never be granted.
type InvalidError struct{ Err error }

// Error says what is wrong with the request.
func (e *InvalidError) Error() string { return e.Err.Error() }

// Unwrap returns the cause.
func (e *InvalidError) Unwrap() error { return e.Err }

// PreviewErasure counts what an erasure of p that the admin by asks for would change and leave at this
// moment, and changes nothing.
func (s *Service) PreviewErasure(ctx context.Context, p Person, actions Actions, reason string, by identity.Actor) (Preview, error) {
	_, out, err := s.prepare(ctx, p, actions, reason, by)

	return out, err
}

func (s *Service) prepare(ctx context.Context, p Person, actions Actions, reason string, by identity.Actor) (*erasure, Preview, error) {
	if err := checkErasure(p, actions, reason, by); err != nil {
		return nil, Preview{}, &InvalidError{Err: err}
	}

	clusters, err := s.readClusters(ctx)
	if err != nil {
		return nil, Preview{}, err
	}

	e := s.newErasure(p, ErasedPrefix+newErasedID(), actions)
	e.dry = true

	for _, c := range clusters {
		e.gateways = append(e.gateways, c.gateway)
	}

	if err := e.readAmounts(ctx); err != nil {
		return nil, Preview{}, err
	}

	if err := e.readEvidence(ctx, clusters); err != nil {
		return nil, Preview{}, databaseError(err)
	}

	if err := e.doc.checkReason(reason, e.named); err != nil {
		return nil, Preview{}, err
	}

	blocked, err := e.blockers(ctx, clusters)
	if err != nil {
		return nil, Preview{}, err
	}

	if err := e.run(ctx, clusters); err != nil {
		return nil, Preview{}, databaseError(err)
	}

	return e, Preview{
		Counts: e.counts, Left: e.left, Blocked: blocked, Unknown: e.unknown, ByAddress: e.byAddress(clusters), Names: e.named,
	}, nil
}

func newErasedID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)

	return hex.EncodeToString(b)
}

func (e *erasure) readEvidence(ctx context.Context, clusters []cluster) error {
	return pgx.BeginTxFunc(ctx, e.s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := e.doc.readEvidence(ctx, tx, clusters); err != nil {
			return err
		}

		if !e.dry {
			return nil
		}

		return e.findUnknown(ctx, tx, clusters)
	})
}

const blockingRequestsSQL = `
SELECT id, gateway, target_kind, descriptor, budget_values,
    coalesce((requester_subject, requester_issuer) ` + isPerson + `, false)
FROM budget_request WHERE state = 'open' AND month = $3 ORDER BY id`

func (e *erasure) blockers(ctx context.Context, clusters []cluster) ([]Blocker, error) {
	out := []Blocker{}
	now := e.s.now()

	for _, c := range clusters {
		for _, k := range c.Keys {
			if e.person().owns(k.Owner) && works(k, now) {
				out = append(out, Blocker{Code: BlockedByKey, Gateway: c.gateway, Key: k.Name})
			}
		}
	}

	type row struct {
		ID         int64
		Gateway    string
		Kind       budgets.TargetKind
		Descriptor []string
		Values     []string
		Asked      bool
	}

	rows, err := e.s.pool.Query(ctx, blockingRequestsSQL, e.person().subjects(), e.person().issuers(), now.UTC().Format("2006-01"))
	if err != nil {
		return nil, fmt.Errorf("people: read open requests: %w", err)
	}

	open, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		return nil, fmt.Errorf("people: read open requests: %w", err)
	}

	for _, r := range open {
		if r.Asked || e.doc.names(r.Gateway, r.Kind, r.Descriptor, r.Values) {
			out = append(out, Blocker{Code: BlockedByRequest, Gateway: r.Gateway, Request: r.ID})
		}
	}

	return out, nil
}

const (
	lockErasuresSQL = `SELECT pg_advisory_xact_lock(hashtextextended('person erasure', 0))`

	openIDsSQL = `SELECT ids FROM person_request WHERE kind = 'erasure' AND state = 'open'`

	startErasureSQL = `
INSERT INTO person_request (kind, actor, actor_subject, actor_issuer, reason, actions, erased_id, ids, next_pass_at, own)
VALUES ('erasure', $1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING ` + erasureColumns
)

// StartErasure records the erasure of p on behalf of the admin by, for reason, and returns it. The
// leader does the work (Eraser). It fails with a BlockedError while something stands in the way, with
// ErrErasureOpen while an erasure of one of the ids is open, with an UnknownError for ids that match
// nothing, and with an InvalidError for a request that names no one, an erased person, or the person in
// the reason, or by which an admin would replace their own actions.
func (s *Service) StartErasure(ctx context.Context, p Person, actions Actions, reason string, by identity.Actor) (Erasure, error) {
	e, preview, err := s.prepare(ctx, p, actions, reason, by)
	if err != nil {
		return Erasure{}, err
	}

	ids, err := e.stored()
	if err != nil {
		return Erasure{}, err
	}

	var started Erasure

	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, lockErasuresSQL); err != nil {
			return err
		}

		open, err := collect[struct{ IDs storedIDs }](ctx, tx, "open erasures", openIDsSQL)
		if err != nil {
			return err
		}

		if slices.ContainsFunc(open, func(o struct{ IDs storedIDs }) bool { return overlap(o.IDs.Person, p) }) {
			return ErrErasureOpen
		}

		if !preview.Unknown.isNobody() {
			return &UnknownError{IDs: preview.Unknown}
		}

		if len(preview.Blocked) > 0 {
			return &BlockedError{Blockers: preview.Blocked}
		}

		found, err := collect[Erasure](ctx, tx, "started erasure", startErasureSQL, by.Name, by.Subject, by.Issuer, reason, string(actions), e.randomID, ids, s.now(), p.isActor(by))
		if err != nil {
			return err
		}

		started = found[0]
		if !p.isActor(by) {
			started.ErasedID = e.randomID
		}

		return nil
	})
	if err != nil {
		return Erasure{}, fmt.Errorf("people: start erasure: %w", err)
	}

	return started, nil
}

func overlap(a, b Person) bool {
	return slices.ContainsFunc(a.JournalIDs, func(id string) bool { return slices.Contains(b.JournalIDs, id) }) ||
		slices.ContainsFunc(a.SignIns, func(in SignIn) bool { return slices.Contains(b.SignIns, in) }) ||
		slices.ContainsFunc(a.Emails, b.hasEmail)
}

// MaxErasures is how many erasures Erasures returns.
const MaxErasures = 200

// Erasures returns the newest erasures, the newest first.
func (s *Service) Erasures(ctx context.Context) ([]Erasure, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+erasureColumns+` FROM person_request WHERE kind = 'erasure' ORDER BY id DESC LIMIT $1`, MaxErasures)
	if err != nil {
		return nil, fmt.Errorf("people: list erasures: %w", err)
	}

	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Erasure])
	if err != nil {
		return nil, fmt.Errorf("people: list erasures: %w", err)
	}

	return out, nil
}

// OpenErasures returns how many erasures are open and when the oldest of them was asked for.
func (s *Service) OpenErasures(ctx context.Context) (int, time.Time, error) {
	var (
		n      int
		oldest *time.Time
	)

	if err := s.pool.QueryRow(ctx, `SELECT count(*), min(created_at) FROM person_request WHERE kind = 'erasure' AND state = 'open'`).Scan(&n, &oldest); err != nil {
		return 0, time.Time{}, fmt.Errorf("people: count open erasures: %w", err)
	}

	if oldest == nil {
		return n, time.Time{}, nil
	}

	return n, *oldest, nil
}
