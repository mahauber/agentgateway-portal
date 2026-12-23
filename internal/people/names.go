package people

import (
	"context"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

// The kinds of a NamedID.
const (
	KindJournalID = "journal_id"
	KindSignIn    = "sign_in"
	KindEmail     = "email"
)

// NamedID is one of the ids of a Person with the names recorded for it. An e-mail address has those of
// the sign-ins and the key owners it stands with, so names of several people when it was given on.
type NamedID struct {
	Kind   string   `json:"kind"`
	ID     string   `json:"id"`
	Issuer string   `json:"issuer,omitzero"`
	Names  []string `json:"names"`
}

type nameRow struct{ Kind, ID, Issuer, Name string }

const personNamesSQL = `
SELECT '` + KindJournalID + `', caller_id, '', caller_name FROM journal_monthly
    WHERE caller_kind = 'person' AND caller_id = ANY($3) AND caller_name IS NOT NULL
UNION SELECT '` + KindSignIn + `', subject, issuer, name FROM auth_session WHERE (subject, issuer) ` + isPerson + `
UNION SELECT '` + KindSignIn + `', requester_subject, requester_issuer, requester FROM budget_request
    WHERE (requester_subject, requester_issuer) ` + isPerson + `
UNION SELECT '` + KindSignIn + `', decider_subject, decider_issuer, decider FROM budget_request
    WHERE (decider_subject, decider_issuer) ` + isPerson + `
UNION SELECT '` + KindSignIn + `', actor_subject, actor_issuer, actor FROM budget_raise WHERE (actor_subject, actor_issuer) ` + isPerson + `
UNION SELECT '` + KindSignIn + `', actor_subject, actor_issuer, actor FROM budget_audit WHERE (actor_subject, actor_issuer) ` + isPerson + `
UNION SELECT '` + KindSignIn + `', actor_subject, actor_issuer, actor FROM person_request WHERE (actor_subject, actor_issuer) ` + isPerson

const sessionNamesSQL = `
SELECT '` + KindJournalID + `', coalesce(nullif(person_id, ''), subject), '', name FROM auth_session
    WHERE coalesce(nullif(person_id, ''), subject) = ANY($1)
UNION SELECT '` + KindEmail + `', lower(email` + unicodeRules + `), '', name FROM auth_session WHERE lower(email` + unicodeRules + `) = ANY($2)`

func (d *document) personNames(ctx context.Context, tx pgx.Tx, clusters []cluster) ([]nameRow, error) {
	found, err := collect[nameRow](ctx, tx, "names", personNamesSQL, d.person.subjects(), d.person.issuers(), d.person.JournalIDs)
	if err != nil {
		return nil, err
	}

	for _, in := range signInsIn(clusters) {
		if d.person.signedIn(in.Subject, in.Issuer) {
			found = append(found, nameRow{Kind: KindSignIn, ID: in.Subject, Issuer: in.Issuer, Name: in.Name})
		}
	}

	return found, nil
}

func (d *document) readNames(ctx context.Context, tx pgx.Tx, clusters []cluster) error {
	found, err := d.personNames(ctx, tx, clusters)
	if err != nil {
		return err
	}

	for _, f := range found {
		d.recorded = withName(d.recorded, f.Name)
	}

	for _, name := range slices.Concat(d.person.Names, d.recorded) {
		d.spellings = withName(d.spellings, name)
	}

	return nil
}

func (d *document) checkReason(reason string, named []NamedID) error {
	names := slices.Clone(d.spellings)
	for _, n := range named {
		names = append(names, n.Names...)
	}

	if d.person.isIn(reason) || slices.ContainsFunc(names, func(name string) bool { return holdsName(reason, name) }) {
		return &InvalidError{Err: ErrReasonNames}
	}

	return nil
}

func (p Person) isIn(reason string) bool {
	ids := slices.Concat(p.JournalIDs, p.subjects(), p.Emails)

	return slices.ContainsFunc(ids, func(id string) bool { return strings.Contains(strings.ToLower(reason), strings.ToLower(id)) }) ||
		slices.ContainsFunc(p.Names, func(name string) bool { return holdsName(reason, name) })
}

func holdsName(text, name string) bool {
	words, wanted := wordsOf(text), wordsOf(name)
	slices.Sort(wanted)

	for at := 0; len(wanted) > 0 && at+len(wanted) <= len(words); at++ {
		if slices.Equal(slices.Sorted(slices.Values(words[at:at+len(wanted)])), wanted) {
			return true
		}
	}

	return false
}

func wordsOf(s string) []string {
	words := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !inWord(r) && !strings.ContainsRune("-_.'’@", r) })
	for i, w := range words {
		words[i] = strings.TrimFunc(w, func(r rune) bool { return !inWord(r) })
	}

	return slices.DeleteFunc(words, func(w string) bool { return w == "" })
}

func withName(names []string, name string) []string {
	if name = strings.TrimSpace(name); name == "" || containsFold(names, name) {
		return names
	}

	return append(names, name)
}

func isAddressOnly(c identity.Contact) bool { return c.Kind == identity.ContactPerson && !c.Bound() }

func (d *document) contestNames(clusters []cluster) {
	for _, c := range contactsIn(clusters) {
		name := strings.TrimSpace(c.Name)
		if isAddressOnly(c.Contact) && d.person.hasEmail(c.Email) && name != "" && !containsFold(d.spellings, name) && !d.person.hasEmail(name) {
			d.contested = append(d.contested, c.Email)
		}
	}
}

func (d *document) namesByID(ctx context.Context, tx pgx.Tx, clusters []cluster) ([]NamedID, error) {
	found, err := d.personNames(ctx, tx, clusters)
	if err != nil {
		return nil, err
	}

	sessions, err := collect[nameRow](ctx, tx, "names of sessions", sessionNamesSQL, d.person.JournalIDs, d.person.lowerEmails())
	if err != nil {
		return nil, err
	}

	found = append(found, sessions...)

	for _, c := range contactsIn(clusters) {
		if c.Kind == identity.ContactPerson && !d.person.hasEmail(c.Name) {
			found = append(found, nameRow{Kind: KindEmail, ID: strings.ToLower(c.Email), Name: c.Name})
		}
	}

	out := d.person.named()
	for i := range out {
		for _, f := range found {
			if out[i].holds(f) {
				out[i].Names = withName(out[i].Names, f.Name)
			}
		}

		slices.Sort(out[i].Names)
	}

	return out, nil
}

func (p Person) named() []NamedID {
	var out []NamedID
	for _, id := range p.JournalIDs {
		out = append(out, NamedID{Kind: KindJournalID, ID: id, Names: []string{}})
	}

	for _, in := range p.SignIns {
		out = append(out, NamedID{Kind: KindSignIn, ID: in.Subject, Issuer: in.Issuer, Names: []string{}})
	}

	for _, email := range p.Emails {
		out = append(out, NamedID{Kind: KindEmail, ID: email, Names: []string{}})
	}

	return out
}

func (n NamedID) holds(f nameRow) bool {
	return f.Kind == n.Kind && f.Issuer == n.Issuer && (f.ID == n.ID || n.Kind == KindEmail && strings.EqualFold(f.ID, n.ID))
}
