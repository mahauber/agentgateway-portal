package people

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

const personNamesSQL = `
SELECT name FROM auth_session WHERE (subject, issuer) ` + isPerson + `
UNION SELECT caller_name FROM journal_monthly WHERE caller_kind = 'person' AND caller_id = ANY($3) AND caller_name IS NOT NULL
UNION SELECT requester FROM budget_request WHERE (requester_subject, requester_issuer) ` + isPerson + `
UNION SELECT decider FROM budget_request WHERE (decider_subject, decider_issuer) ` + isPerson + `
UNION SELECT actor FROM budget_raise WHERE (actor_subject, actor_issuer) ` + isPerson + `
UNION SELECT actor FROM budget_audit WHERE (actor_subject, actor_issuer) ` + isPerson + `
UNION SELECT actor FROM person_request WHERE (actor_subject, actor_issuer) ` + isPerson

func (d *document) readNames(ctx context.Context, tx pgx.Tx, clusters []cluster) error {
	p := d.person

	found, err := collect[struct{ Name string }](ctx, tx, "names", personNamesSQL, p.subjects(), p.issuers(), p.JournalIDs)
	if err != nil {
		return err
	}

	d.addNames(p.Names...)

	for _, f := range found {
		d.addNames(f.Name)
	}

	for _, in := range signInsIn(clusters) {
		if p.signedIn(in.Subject, in.Issuer) {
			d.addNames(in.Name)
		}
	}

	return nil
}

func (d *document) addNames(names ...string) {
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" && !containsFold(d.spellings, name) {
			d.spellings = append(d.spellings, name)
		}
	}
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
