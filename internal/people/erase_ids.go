package people

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
)

// UnknownError refuses an erasure because of ids that match no call, sign-in, owner or budget.
type UnknownError struct{ IDs Person }

// Error counts the ids.
func (e *UnknownError) Error() string {
	return fmt.Sprintf("people: %d ids match nothing the portal holds", len(e.IDs.JournalIDs)+len(e.IDs.SignIns)+len(e.IDs.Emails))
}

func (p Person) isNobody() bool { return len(p.JournalIDs)+len(p.SignIns)+len(p.Emails) == 0 }

func (p Person) isActor(a identity.Actor) bool {
	return a.Subject != "" && slices.Contains(p.subjects(), a.Subject) || a.Person != "" && slices.Contains(p.JournalIDs, a.Person) || p.hasEmail(a.Email)
}

const callersSQL = `
SELECT caller_id FROM journal_monthly WHERE caller_kind = 'person' AND caller_id = ANY($1)
UNION SELECT coalesce(nullif(person_id, ''), subject) FROM auth_session WHERE coalesce(nullif(person_id, ''), subject) = ANY($1)`

const signInsSQL = `
SELECT subject, issuer FROM auth_session WHERE (subject, issuer) ` + isPerson + `
UNION SELECT requester_subject, requester_issuer FROM budget_request WHERE (requester_subject, requester_issuer) ` + isPerson + `
UNION SELECT decider_subject, decider_issuer FROM budget_request WHERE (decider_subject, decider_issuer) ` + isPerson + `
UNION SELECT actor_subject, actor_issuer FROM budget_raise WHERE (actor_subject, actor_issuer) ` + isPerson + `
UNION SELECT actor_subject, actor_issuer FROM budget_audit WHERE (actor_subject, actor_issuer) ` + isPerson + `
UNION SELECT actor_subject, actor_issuer FROM person_request WHERE (actor_subject, actor_issuer) ` + isPerson

const targetsSQL = `
SELECT gateway, coalesce(target_kind, 'budget'), descriptor, budget_values FROM budget_request WHERE budget_values && $1
UNION SELECT gateway, coalesce(target_kind, 'budget'), descriptor, budget_values FROM budget_raise WHERE budget_values && $1
UNION SELECT gateway, coalesce(target_kind, 'budget'), descriptor, budget_values FROM budget_audit WHERE budget_values && $1`

const addressesSQL = `SELECT DISTINCT lower(email` + unicodeRules + `) FROM auth_session WHERE lower(email` + unicodeRules + `) = ANY($1)`

func (e *erasure) findUnknown(ctx context.Context, tx pgx.Tx, clusters []cluster) error {
	p := e.person()

	callers, err := e.callers(ctx, tx)
	if err != nil {
		return err
	}

	signIns, err := collect[SignIn](ctx, tx, "sign-ins", signInsSQL, p.subjects(), p.issuers())
	if err != nil {
		return err
	}

	for _, in := range signInsIn(clusters) {
		signIns = append(signIns, in.SignIn)
	}

	found, err := collect[struct{ Email string }](ctx, tx, "addresses", addressesSQL, p.lowerEmails())
	if err != nil {
		return err
	}

	emails := make([]string, 0, len(found))
	for _, f := range found {
		emails = append(emails, f.Email)
	}

	for _, c := range contactsIn(clusters) {
		emails = append(emails, c.Email)
	}

	e.unknown = Person{
		JournalIDs: without(p.JournalIDs, func(id string) bool { return slices.Contains(callers, id) }),
		SignIns:    without(p.SignIns, func(in SignIn) bool { return slices.Contains(signIns, in) }),
		Emails:     without(p.Emails, func(email string) bool { return containsFold(emails, email) }),
	}

	return nil
}

func (e *erasure) callers(ctx context.Context, tx pgx.Tx) ([]string, error) {
	found, err := collect[struct{ ID string }](ctx, tx, "callers", callersSQL, e.person().JournalIDs)
	if err != nil {
		return nil, err
	}

	targets, err := collect[struct {
		Gateway    string
		Kind       budgets.TargetKind
		Descriptor []string
		Values     []string
	}](ctx, tx, "budget values", targetsSQL, e.person().JournalIDs)
	if err != nil {
		return nil, err
	}

	out := make([]string, 0, len(found)+len(targets))
	for _, f := range found {
		out = append(out, f.ID)
	}

	for _, t := range targets {
		for i, name := range t.Descriptor[:min(len(t.Descriptor), len(t.Values))] {
			if t.Kind != budgets.TargetKey && e.doc.field(t.Gateway, name) == budgets.Caller {
				out = append(out, t.Values[i])
			}
		}
	}

	return out, nil
}

func without[T any](list []T, drop func(T) bool) []T {
	return slices.DeleteFunc(append([]T{}, list...), drop)
}

func (p Person) lowerEmails() []string {
	out := make([]string, 0, len(p.Emails))
	for _, e := range p.Emails {
		out = append(out, strings.ToLower(e))
	}

	return out
}

const personNamesSQL = `
SELECT name FROM auth_session WHERE (subject, issuer) ` + isPerson + `
UNION SELECT caller_name FROM journal_monthly WHERE caller_kind = 'person' AND caller_id = ANY($3) AND caller_name IS NOT NULL
UNION SELECT requester FROM budget_request WHERE (requester_subject, requester_issuer) ` + isPerson + `
UNION SELECT decider FROM budget_request WHERE (decider_subject, decider_issuer) ` + isPerson + `
UNION SELECT actor FROM budget_raise WHERE (actor_subject, actor_issuer) ` + isPerson + `
UNION SELECT actor FROM budget_audit WHERE (actor_subject, actor_issuer) ` + isPerson + `
UNION SELECT actor FROM person_request WHERE (actor_subject, actor_issuer) ` + isPerson

func (e *erasure) readNames(ctx context.Context, tx pgx.Tx, clusters []cluster) error {
	p := e.person()

	found, err := collect[struct{ Name string }](ctx, tx, "names", personNamesSQL, p.subjects(), p.issuers(), p.JournalIDs)
	if err != nil {
		return err
	}

	add := func(name string) {
		if name = strings.TrimSpace(name); name != "" && !containsFold(e.names, name) {
			e.names = append(e.names, name)
		}
	}

	for _, f := range found {
		add(f.Name)
	}

	for _, in := range signInsIn(clusters) {
		if p.signedIn(in.Subject, in.Issuer) {
			add(in.Name)
		}
	}

	return nil
}

func isAddressOnly(c identity.Contact) bool { return c.Kind == identity.ContactPerson && !c.Bound() }

func (e *erasure) contestNames(clusters []cluster) {
	for _, c := range contactsIn(clusters) {
		name := strings.TrimSpace(c.Name)
		if isAddressOnly(c.Contact) && e.person().hasEmail(c.Email) && name != "" && !containsFold(e.names, name) && !e.person().hasEmail(name) {
			e.doc.contested = append(e.doc.contested, c.Email)
		}
	}
}

// AddressKey is a key that only an e-mail address ties to the person: its owner, now or in a
// revision, has no name or an address in its place, or the address is the contact of a group.
type AddressKey struct {
	Gateway string `json:"gateway"`
	Key     string `json:"key"`
}

func (e *erasure) byAddress(clusters []cluster) []AddressKey {
	out := []AddressKey{}

	for _, c := range clusters {
		for _, f := range contactsIn([]cluster{c}) {
			name := strings.TrimSpace(f.Name)
			nameless := isAddressOnly(f.Contact) && (name == "" || e.person().hasEmail(name)) && e.doc.owned(f.Contact)
			key := AddressKey{Gateway: c.gateway, Key: strings.TrimPrefix(f.key, c.gateway+"/")}

			if (nameless || e.doc.reachesGroup(f.Contact)) && !slices.Contains(out, key) {
				out = append(out, key)
			}
		}
	}

	return out
}
