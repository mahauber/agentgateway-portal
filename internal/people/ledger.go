package people

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mahauber/agentgateway-portal/internal/alerts"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

const isPerson = `IN (SELECT * FROM unnest($1::text[], $2::text[]))`

const sessionsSQL = `
SELECT subject, issuer, name, email, groups, admin, roles, person_id, created_at, expires_at
FROM auth_session WHERE (subject, issuer) ` + isPerson + `
ORDER BY created_at`

type sessionJSON struct {
	Subject  string    `json:"subject"`
	Issuer   string    `json:"issuer"`
	Name     string    `json:"name"`
	Email    string    `json:"email"`
	Groups   []string  `json:"groups"`
	Admin    bool      `json:"admin"`
	Roles    []string  `json:"roles"`
	PersonID string    `json:"person_id"`
	Created  time.Time `json:"created"`
	Expires  time.Time `json:"expires"`
}

const holdersSQL = `
SELECT DISTINCT email, subject, issuer FROM auth_session WHERE lower(email` + unicodeRules + `) = ANY($1) AND subject <> '' AND issuer <> ''`

const journalNamesSQL = `
SELECT DISTINCT caller_name FROM journal_monthly
WHERE caller_kind = 'person' AND caller_id = ANY($1) AND caller_name IS NOT NULL`

const requestsSQL = `
SELECT id, created_at, gateway, month, requester, requester_subject, requester_issuer, target_kind, descriptor,
    budget_values, units, reason, state, decided_at, decider, decider_subject, decider_issuer, decision
FROM budget_request
WHERE (requester_subject, requester_issuer) ` + isPerson + ` OR (decider_subject, decider_issuer) ` + isPerson + `
    OR budget_values && $3
ORDER BY id`

type requestRow struct {
	ID               int64
	Created          time.Time
	Gateway          string
	Month            string
	Requester        string
	RequesterSubject string
	RequesterIssuer  string
	Kind             budgets.TargetKind
	Descriptor       []string
	Values           []string
	Units            int64
	Reason           string
	State            budgets.RequestState
	Decided          *time.Time
	Decider          string
	DeciderSubject   string
	DeciderIssuer    string
	Decision         string
}

type valueJSON struct {
	Name     string `json:"name"`
	Value    string `json:"value,omitzero"`
	Withheld bool   `json:"withheld,omitzero"`
}

type targetJSON struct {
	Kind      budgets.TargetKind `json:"kind"`
	Key       string             `json:"key,omitzero"`
	Dimension string             `json:"dimension,omitzero"`
	Values    []valueJSON        `json:"values,omitzero"`
}

type requestJSON struct {
	ID               int64                `json:"id"`
	Gateway          string               `json:"gateway"`
	Month            string               `json:"month"`
	Created          time.Time            `json:"created"`
	Requester        string               `json:"requester"`
	RequesterName    *string              `json:"requester_name,omitzero"`
	Target           targetJSON           `json:"target"`
	Units            int64                `json:"units"`
	Amount           *money.Units         `json:"amount,omitzero"`
	Reason           *string              `json:"reason,omitzero"`
	ReasonWithheld   bool                 `json:"reason_withheld,omitzero"`
	State            budgets.RequestState `json:"state"`
	Decided          *time.Time           `json:"decided_at,omitzero"`
	Decider          string               `json:"decided_by,omitzero"`
	DeciderName      *string              `json:"decided_by_name,omitzero"`
	Decision         *string              `json:"decision,omitzero"`
	DecisionWithheld bool                 `json:"decision_withheld,omitzero"`
}

const raisesSQL = `
SELECT id, created_at, gateway, month, actor, actor_subject, actor_issuer, target_kind, descriptor, budget_values,
    requested_units, units, reason, request_id, state, done_at
FROM budget_raise
WHERE (actor_subject, actor_issuer) ` + isPerson + `
    OR budget_values && $3 OR request_id = ANY($4)
ORDER BY id`

type raiseRow struct {
	ID           int64
	Created      time.Time
	Gateway      string
	Month        string
	Actor        string
	ActorSubject string
	ActorIssuer  string
	Kind         budgets.TargetKind
	Descriptor   []string
	Values       []string
	Requested    int64
	Units        int64
	Reason       string
	RequestID    *int64
	State        budgets.RaiseState
	Done         *time.Time
}

type raiseJSON struct {
	ID             int64              `json:"id"`
	Gateway        string             `json:"gateway"`
	Month          string             `json:"month"`
	Created        time.Time          `json:"created"`
	By             string             `json:"by"`
	ByName         *string            `json:"by_name,omitzero"`
	Target         targetJSON         `json:"target"`
	RequestedUnits int64              `json:"requested_units"`
	Units          int64              `json:"units"`
	Amount         *money.Units       `json:"amount,omitzero"`
	Reason         *string            `json:"reason,omitzero"`
	ReasonWithheld bool               `json:"reason_withheld,omitzero"`
	RequestID      *int64             `json:"request_id,omitzero"`
	State          budgets.RaiseState `json:"state"`
	Done           *time.Time         `json:"done_at,omitzero"`
}

const carryOversSQL = `
SELECT id, created_at, gateway, month, person, descriptor, tier, tiers, units, state, done_at
FROM budget_carry_over WHERE person = ANY($1)
ORDER BY id`

type carryOverRow struct {
	ID         int64
	Created    time.Time
	Gateway    string
	Month      string
	Person     string
	Descriptor []string
	Tier       string
	Tiers      []string
	Units      int64
	State      budgets.RaiseState
	Done       *time.Time
}

type carryOverJSON struct {
	ID        int64              `json:"id"`
	Gateway   string             `json:"gateway"`
	Month     string             `json:"month"`
	Created   time.Time          `json:"created"`
	JournalID string             `json:"journal_id"`
	Dimension string             `json:"dimension"`
	Tier      string             `json:"tier"`
	Tiers     []string           `json:"tiers"`
	Units     int64              `json:"units"`
	Amount    *money.Units       `json:"amount,omitzero"`
	State     budgets.RaiseState `json:"state"`
	Done      *time.Time         `json:"done_at,omitzero"`
}

const auditSQL = `
SELECT id, at, gateway, kind, actor, actor_subject, actor_issuer, coalesce(target_kind, 'budget'), descriptor,
    budget_values, month, units, previous_units, reason, request_id, raise_id, result
FROM budget_audit
WHERE (actor_subject, actor_issuer) ` + isPerson + `
    OR budget_values && $3 OR request_id = ANY($4)
ORDER BY id`

type auditRow struct {
	ID            int64
	At            time.Time
	Gateway       string
	Kind          budgets.Kind
	Actor         string
	ActorSubject  string
	ActorIssuer   string
	TargetKind    budgets.TargetKind
	Descriptor    []string
	Values        []string
	Month         string
	Units         *int64
	PreviousUnits *int64
	Reason        string
	RequestID     *int64
	RaiseID       *int64
	Result        string
}

type budgetActionJSON struct {
	ID             int64        `json:"id"`
	Time           time.Time    `json:"time"`
	Gateway        string       `json:"gateway"`
	Action         budgets.Kind `json:"action"`
	By             string       `json:"by"`
	ByName         *string      `json:"by_name,omitzero"`
	Target         targetJSON   `json:"target"`
	Month          string       `json:"month"`
	Units          *int64       `json:"units,omitzero"`
	PreviousUnits  *int64       `json:"previous_units,omitzero"`
	Reason         *string      `json:"reason,omitzero"`
	ReasonWithheld bool         `json:"reason_withheld,omitzero"`
	RequestID      *int64       `json:"request_id,omitzero"`
	RaiseID        *int64       `json:"raise_id,omitzero"`
	Result         string       `json:"result"`
}

const alertsSQL = `
SELECT id, rule, gateway, subject, month::text, status, message, first_at, last_at
FROM alert WHERE rule = $1 AND subject = ANY($2)
ORDER BY id`

type alertRow struct {
	ID        int64
	Rule      alerts.Rule
	Gateway   string
	RequestID string
	Month     string
	Status    alerts.Status
	Message   string
	First     time.Time
	Last      time.Time
}

type alertJSON struct {
	ID        int64         `json:"id"`
	Rule      alerts.Rule   `json:"rule"`
	Gateway   string        `json:"gateway"`
	RequestID string        `json:"request_id"`
	Month     string        `json:"month"`
	Status    alerts.Status `json:"status"`
	Message   *string       `json:"message,omitzero"`
	First     time.Time     `json:"first_at"`
	Last      time.Time     `json:"last_at"`
}

const personRequestsSQL = `
SELECT id, created_at, kind, state, done_at, actor, reason FROM person_request WHERE (actor_subject, actor_issuer) ` + isPerson + `
ORDER BY id`

type personRequestRow struct {
	ID      int64
	Created time.Time
	Kind    string
	State   string
	Done    *time.Time
	Actor   string
	Reason  string
}

type personRequestJSON struct {
	ID      int64      `json:"id"`
	Created time.Time  `json:"created"`
	Kind    string     `json:"kind"`
	State   string     `json:"state"`
	Done    *time.Time `json:"done_at,omitzero"`
	ByName  *string    `json:"by_name,omitzero"`
	Reason  *string    `json:"reason,omitzero"`
}

const knownSQL = `
WITH known (term) AS (
    SELECT caller_name FROM journal_monthly WHERE caller_kind = 'person'
    UNION SELECT caller_id FROM journal_monthly WHERE caller_kind = 'person'
    UNION SELECT unnest(ARRAY[subject, name, email, person_id]) FROM auth_session
    UNION SELECT unnest(ARRAY[requester, requester_subject, decider, decider_subject]) FROM budget_request
    UNION SELECT unnest(ARRAY[actor, actor_subject]) FROM budget_raise
    UNION SELECT unnest(ARRAY[actor, actor_subject]) FROM budget_audit WHERE kind <> 'carry_over'
    UNION SELECT unnest(ARRAY[actor, actor_subject]) FROM person_request
)
SELECT term FROM known WHERE term <> '' AND position(lower(term` + unicodeRules + `) IN ` + lowerText + `) > 0`

func collect[T any](ctx context.Context, tx pgx.Tx, what, sql string, args ...any) ([]T, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("people: read %s: %w", what, err)
	}

	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[T])
	if err != nil {
		return nil, fmt.Errorf("people: read %s: %w", what, err)
	}

	return out, nil
}

func (d *document) readSessions(ctx context.Context, tx pgx.Tx) error {
	var err error

	if d.sessions, err = collect[sessionJSON](ctx, tx, "sessions", sessionsSQL, d.person.subjects(), d.person.issuers()); err != nil {
		return err
	}

	for i, s := range d.sessions {
		d.words.isOwn(s.Name, s.Email, s.PersonID)
		d.sessions[i].Created, d.sessions[i].Expires = s.Created.UTC(), s.Expires.UTC()
	}

	names, err := collect[struct{ Name string }](ctx, tx, "names", journalNamesSQL, d.person.JournalIDs)
	if err != nil {
		return err
	}

	for _, n := range names {
		d.words.isOwn(n.Name)
	}

	return nil
}

func (d *document) readEvidence(ctx context.Context, tx pgx.Tx, clusters []cluster) error {
	emails := make([]string, 0, len(d.person.Emails))
	for _, e := range d.person.Emails {
		emails = append(emails, strings.ToLower(e))
	}

	type row struct{ Email, Subject, Issuer string }

	found, err := collect[row](ctx, tx, "sign-ins", holdersSQL, emails)
	if err != nil {
		return err
	}

	for _, h := range found {
		d.contest([]holder{{email: h.Email, Subject: h.Subject, Issuer: h.Issuer}})
	}

	d.contest(holdersIn(clusters))

	if err := d.readNames(ctx, tx, clusters); err != nil {
		return err
	}

	d.contestNames(clusters)

	return d.readKeyRequests(ctx, tx, clusters)
}

const keyRequestsSQL = `
SELECT gateway, budget_values[1], created_at, requester_subject, requester_issuer FROM budget_request
WHERE target_kind = 'key' AND requester_issuer <> ''`

func (d *document) readKeyRequests(ctx context.Context, tx pgx.Tx, clusters []cluster) error {
	type row struct {
		Gateway, Key    string
		Asked           time.Time
		Subject, Issuer string
	}

	if len(d.person.Emails) == 0 {
		return nil
	}

	requests, err := collect[row](ctx, tx, "requests for keys", keyRequestsSQL)
	if err != nil {
		return err
	}

	for _, c := range clusters {
		_, history := ownership(c)

		for _, r := range requests {
			if o := history.at(r.Key, r.Asked); r.Gateway == c.gateway && o.Kind == identity.ContactPerson {
				d.contest([]holder{{email: o.Email, Subject: r.Subject, Issuer: r.Issuer}})
			}
		}
	}

	return nil
}

func (d *document) readLedger(ctx context.Context, tx pgx.Tx) error {
	subjects, issuers, ids := d.person.subjects(), d.person.issuers(), d.person.JournalIDs

	requests, err := collect[requestRow](ctx, tx, "budget requests", requestsSQL, subjects, issuers, ids)
	if err != nil {
		return err
	}

	mine, texts := []int64{}, []string{}

	for _, r := range requests {
		if d.person.signedIn(r.RequesterSubject, r.RequesterIssuer) {
			mine, texts = append(mine, r.ID), append(texts, strconv.FormatInt(r.ID, 10))
		}

		d.addRequest(r)
	}

	raises, err := collect[raiseRow](ctx, tx, "raises", raisesSQL, subjects, issuers, ids, mine)
	if err != nil {
		return err
	}

	for _, r := range raises {
		d.addRaise(r, mine)
	}

	audit, err := collect[auditRow](ctx, tx, "budget audit", auditSQL, subjects, issuers, ids, mine)
	if err != nil {
		return err
	}

	for _, r := range audit {
		d.addAudit(r, mine)
	}

	sent, err := collect[alertRow](ctx, tx, "alerts", alertsSQL, alerts.RuleBudgetRequest, texts)
	if err != nil {
		return err
	}

	for _, a := range sent {
		d.alerts = append(d.alerts, alertJSON{
			ID: a.ID, Rule: a.Rule, Gateway: a.Gateway, RequestID: a.RequestID, Month: a.Month[:len("2006-01")], Status: a.Status,
			Message: d.words.keep(a.Message), First: a.First.UTC(), Last: a.Last.UTC(),
		})
	}

	asked, err := collect[personRequestRow](ctx, tx, "person requests", personRequestsSQL, subjects, issuers)
	if err != nil {
		return err
	}

	for _, r := range asked {
		d.words.isOwn(r.Actor)
		d.personRequests = append(d.personRequests, personRequestJSON{
			ID: r.ID, Created: r.Created.UTC(), Kind: r.Kind, State: r.State, Done: utc(r.Done), ByName: d.words.keep(r.Actor),
			Reason: d.words.keep(r.Reason),
		})
	}

	return nil
}

func (d *document) readCarryOvers(ctx context.Context, tx pgx.Tx) error {
	rows, err := collect[carryOverRow](ctx, tx, "carry-overs", carryOversSQL, d.person.JournalIDs)
	if err != nil {
		return err
	}

	for _, r := range rows {
		d.carryOvers = append(d.carryOvers, carryOverJSON{
			ID: r.ID, Gateway: r.Gateway, Month: r.Month, Created: r.Created.UTC(), JournalID: r.Person,
			Dimension: budgets.DimensionID(r.Descriptor), Tier: r.Tier, Tiers: r.Tiers, Units: r.Units, Amount: d.amount(r.Gateway, r.Units),
			State: r.State, Done: utc(r.Done),
		})
	}

	return nil
}

func (d *document) removeOthers(ctx context.Context, tx pgx.Tx) error {
	known, err := collect[struct{ Term string }](ctx, tx, "names", knownSQL, d.words.joined())
	if err != nil {
		return err
	}

	for _, k := range known {
		d.words.isOther(k.Term)
	}

	d.words.removeOthers()

	return nil
}

func (d *document) addRequest(r requestRow) {
	asked := d.person.signedIn(r.RequesterSubject, r.RequesterIssuer)
	decided := d.person.signedIn(r.DeciderSubject, r.DeciderIssuer)

	if !asked && !decided && !d.names(r.Gateway, r.Kind, r.Descriptor, r.Values) {
		return
	}

	out := requestJSON{
		ID: r.ID, Gateway: r.Gateway, Month: r.Month, Created: r.Created.UTC(), Requester: partyOther,
		Target: d.target(r.Gateway, r.Kind, r.Descriptor, r.Values), Units: r.Units, Amount: d.amount(r.Gateway, r.Units),
		State: r.State, Decided: utc(r.Decided),
	}

	if asked {
		d.words.isOwn(r.Requester)
		out.Requester, out.RequesterName, out.Reason = partySelf, d.words.keep(r.Requester), d.words.keep(r.Reason)
	} else {
		out.ReasonWithheld = r.Reason != ""
	}

	switch {
	case r.Decided == nil:
	case decided:
		d.words.isOwn(r.Decider)
		out.Decider, out.DeciderName = partySelf, d.words.keep(r.Decider)
	default:
		out.Decider = partyAdmin
	}

	if asked || decided {
		out.Decision = d.words.keep(r.Decision)
	} else {
		out.DecisionWithheld = r.Decision != ""
	}

	d.requests = append(d.requests, out)
}

func (d *document) addRaise(r raiseRow, mine []int64) {
	own := d.person.signedIn(r.ActorSubject, r.ActorIssuer)
	forMine := r.RequestID != nil && slices.Contains(mine, *r.RequestID)

	if !own && !forMine && !d.names(r.Gateway, r.Kind, r.Descriptor, r.Values) {
		return
	}

	out := raiseJSON{
		ID: r.ID, Gateway: r.Gateway, Month: r.Month, Created: r.Created.UTC(), By: partyAdmin,
		Target: d.target(r.Gateway, r.Kind, r.Descriptor, r.Values), RequestedUnits: r.Requested, Units: r.Units,
		Amount: d.amount(r.Gateway, r.Units), RequestID: r.RequestID, State: r.State, Done: utc(r.Done),
	}

	if own {
		d.words.isOwn(r.Actor)
		out.By, out.ByName = partySelf, d.words.keep(r.Actor)
	}

	if own || forMine {
		out.Reason = d.words.keep(r.Reason)
	} else {
		out.ReasonWithheld = r.Reason != ""
	}

	d.raises = append(d.raises, out)
}

func (d *document) addAudit(r auditRow, mine []int64) {
	own := d.person.signedIn(r.ActorSubject, r.ActorIssuer)
	forMine := r.RequestID != nil && slices.Contains(mine, *r.RequestID)

	if !own && !forMine && !d.names(r.Gateway, r.TargetKind, r.Descriptor, r.Values) {
		return
	}

	out := budgetActionJSON{
		ID: r.ID, Time: r.At.UTC(), Gateway: r.Gateway, Action: r.Kind, By: partyAdmin,
		Target: d.target(r.Gateway, r.TargetKind, r.Descriptor, r.Values), Month: r.Month, Units: r.Units,
		PreviousUnits: r.PreviousUnits, RequestID: r.RequestID, RaiseID: r.RaiseID, Result: r.Result,
	}

	switch {
	case own:
		d.words.isOwn(r.Actor)
		out.By, out.ByName, out.Reason = partySelf, d.words.keep(r.Actor), d.words.keep(r.Reason)
	case r.Kind == budgets.KindRequest:
		out.By = partyOther
	case r.Kind == budgets.KindCarryOver:
		out.By, out.Reason = partyPortal, d.words.keep(r.Reason)
	case r.ActorSubject == "" && r.Actor == budgets.Outside.Name:
		out.By = partyOutside
	}

	out.ReasonWithheld = out.Reason == nil && r.Reason != ""
	d.budgetActions = append(d.budgetActions, out)
}

func (d *document) field(gateway, name string) budgets.Field {
	i := slices.IndexFunc(d.budgets, func(g BudgetGateway) bool { return g.Usage.Settings().Gateway == gateway })
	if i < 0 {
		return ""
	}

	return d.budgets[i].Usage.Settings().Entries[name].Field
}

func (d *document) names(gateway string, kind budgets.TargetKind, descriptor, values []string) bool {
	if kind == budgets.TargetKey {
		return false
	}

	for i, name := range descriptor[:min(len(descriptor), len(values))] {
		if d.isPerson(d.field(gateway, name), values[i]) {
			return true
		}
	}

	return false
}

func (d *document) isPerson(f budgets.Field, value string) bool {
	return (f == budgets.Caller || f == "") && slices.Contains(d.person.JournalIDs, value)
}

func (d *document) target(gateway string, kind budgets.TargetKind, descriptor, values []string) targetJSON {
	if kind == budgets.TargetKey {
		return targetJSON{Kind: kind, Key: strings.Join(values, "/")}
	}

	out := targetJSON{Kind: kind, Dimension: budgets.DimensionID(descriptor)}

	for i, name := range descriptor[:min(len(descriptor), len(values))] {
		f := d.field(gateway, name)
		v := valueJSON{Name: name}

		if f != budgets.Caller && f != "" || d.isPerson(f, values[i]) {
			v.Value = values[i]
		} else {
			v.Withheld = true
		}

		out.Values = append(out.Values, v)
	}

	return out
}

func (d *document) amount(gateway string, units int64) *money.Units {
	for _, g := range d.budgets {
		if g.Usage.Settings().Gateway != gateway {
			continue
		}

		if m, err := g.Usage.Amount(units); err == nil {
			return &m
		}
	}

	return nil
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}

	return new(t.UTC())
}
