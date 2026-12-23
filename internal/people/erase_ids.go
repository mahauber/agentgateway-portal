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

// UnknownError refuses an erasure because of ids that match no call, sign-in, owner or budget, and of
// e-mail addresses that no stored text holds either.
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

	inTexts, err := e.addressesInTexts(ctx, tx, clusters)
	if err != nil {
		return err
	}

	emails = append(emails, inTexts...)

	if e.named, err = e.doc.namesByID(ctx, tx, clusters); err != nil {
		return err
	}

	e.unknown = Person{
		JournalIDs: without(p.JournalIDs, func(id string) bool { return slices.Contains(callers, id) }),
		SignIns:    without(p.SignIns, func(in SignIn) bool { return slices.Contains(signIns, in) }),
		Emails:     without(p.Emails, func(email string) bool { return containsFold(emails, email) }),
	}

	return nil
}

func (e *erasure) addressesInTexts(ctx context.Context, tx pgx.Tx, clusters []cluster) ([]string, error) {
	if len(e.person().Emails) == 0 {
		return nil, nil
	}

	var texts []string

	for _, t := range textColumns {
		found, err := collect[struct{ Text string }](ctx, tx, "texts of "+t.table, `SELECT `+t.joined()+` FROM `+t.table+t.holding(), e.person().Emails)
		if err != nil {
			return nil, err
		}

		for _, f := range found {
			texts = append(texts, f.Text)
		}
	}

	for _, c := range clusters {
		for _, h := range c.Secrets {
			texts = append(texts, h.People.Reason, h.People.Purpose)
		}

		for _, r := range c.Revisions {
			texts = append(texts, r.Reason, r.Message)
			for _, st := range statesOf(r) {
				texts = append(texts, st.Purpose)
			}
		}
	}

	return identity.EmailPattern.FindAllString(strings.Join(texts, "\n"), -1), nil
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

// AddressKey is a key that only an e-mail address ties to the person: its owner, now or in a
// revision, has no name, an address in its place, or a name that is not recorded with the person's
// journal ids and sign-ins and that only the admin confirmed; or the address is the contact of a group.
type AddressKey struct {
	Gateway string `json:"gateway"`
	Key     string `json:"key"`
}

func (e *erasure) byAddress(clusters []cluster) []AddressKey {
	out := []AddressKey{}

	for _, c := range clusters {
		for _, f := range contactsIn([]cluster{c}) {
			name := strings.TrimSpace(f.Name)
			unproven := !containsFold(e.doc.recorded, name) || e.person().hasEmail(name)
			key := AddressKey{Gateway: c.gateway, Key: strings.TrimPrefix(f.key, c.gateway+"/")}

			if (isAddressOnly(f.Contact) && unproven && e.doc.owned(f.Contact) || e.doc.reachesGroup(f.Contact)) && !slices.Contains(out, key) {
				out = append(out, key)
			}
		}
	}

	return out
}
