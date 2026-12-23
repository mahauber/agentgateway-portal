package people

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

// The bounds of a search: the fewest and the most characters of its text, and the most results of
// each kind.
const (
	MinText    = 2
	MaxText    = 254
	MaxResults = 50
)

// ErrText is returned by Search for a text that is too short or too long or holds a NUL.
var ErrText = fmt.Errorf("text must have %d to %d characters, none of them NUL", MinText, MaxText)

// Found is what a search proposes; none of it is certain to be the same person. Truncated reports
// that a list had more than MaxResults.
type Found struct {
	JournalIDs []FoundJournalID `json:"journal_ids"`
	SignIns    []FoundSignIn    `json:"sign_ins"`
	Owners     []FoundOwner     `json:"owners"`
	Truncated  bool             `json:"truncated"`
}

// FoundJournalID is an id under which the journal records a person's calls, with the newest name
// recorded with it, empty when no call carried one.
type FoundJournalID struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	FirstMonth string `json:"first_month"`
	LastMonth  string `json:"last_month"`
	Calls      int64  `json:"calls"`
}

// FoundSignIn is a sign-in to the portal. JournalID is the person id of an open session, empty when
// none has one.
type FoundSignIn struct {
	SignIn

	Name      string `json:"name"`
	Email     string `json:"email"`
	JournalID string `json:"journal_id"`
}

// FoundOwner is a contact that is or was the owner of keys, each as <gateway>/<name>, or for the
// kind group the contact address of one. Names are the spellings recorded for a person.
type FoundOwner struct {
	Kind    identity.ContactKind `json:"kind"`
	Email   string               `json:"email,omitzero"`
	Subject string               `json:"subject,omitzero"`
	Issuer  string               `json:"issuer,omitzero"`
	Name    string               `json:"name,omitzero"`
	Names   []string             `json:"names,omitzero"`
	Keys    []string             `json:"keys"`
}

const unicodeRules = ` COLLATE "pg_c_utf8"`

const lowerText = `lower($1::text` + unicodeRules + `)`

const (
	contains = `position(` + lowerText + ` IN lower(`
	anywhere = unicodeRules + `)) > 0`
)

const searchSessionsSQL = `
SELECT DISTINCT ON (subject, issuer) subject, issuer, name, email, person_id
FROM auth_session
WHERE subject <> '' AND issuer <> '' AND (` + contains + `subject` + anywhere + ` OR ` + contains + `name` + anywhere + `
    OR ` + contains + `email` + anywhere + ` OR ` + contains + `person_id` + anywhere + `
    OR subject = ANY($2) OR lower(email` + unicodeRules + `) = ANY($3))
ORDER BY subject, issuer, created_at DESC`

const searchBudgetsSQL = `
SELECT DISTINCT ON (subject, issuer) subject, issuer, name, '', ''
FROM (
    SELECT requester_subject, requester_issuer, requester, created_at FROM budget_request
    UNION ALL SELECT decider_subject, decider_issuer, decider, decided_at FROM budget_request
    UNION ALL SELECT actor_subject, actor_issuer, actor, created_at FROM budget_raise
    UNION ALL SELECT actor_subject, actor_issuer, actor, at FROM budget_audit
    UNION ALL SELECT actor_subject, actor_issuer, actor, created_at FROM person_request
) AS acted (subject, issuer, name, at)
WHERE subject NOT IN ('', '` + ErasedPerson + `') AND issuer <> '' AND (` + contains + `subject` + anywhere + ` OR ` + contains + `name` + anywhere + `)
ORDER BY subject, issuer, at DESC`

const searchJournalSQL = `
SELECT caller_id, coalesce((array_agg(caller_name ORDER BY last_call_at DESC NULLS LAST) FILTER (WHERE caller_name IS NOT NULL))[1], ''),
    to_char(min(month), 'YYYY-MM'), to_char(max(month), 'YYYY-MM'), sum(requests)::bigint
FROM journal_monthly
WHERE caller_kind = 'person' AND caller_id IN (
    SELECT caller_id FROM journal_monthly
    WHERE caller_kind = 'person' AND (caller_id = ANY($2) OR ` + contains + `caller_id` + anywhere + `
        OR ` + contains + `caller_name` + anywhere + `))
GROUP BY caller_id
ORDER BY max(month) DESC, caller_id
LIMIT $3`

// Search proposes ids for text, which it looks for in the ids, names and e-mail addresses of the
// monthly sums, the sessions, the owners and revisions of keys and the budget audit log, without
// regard to case. From a sign-in it finds it goes on to the owners with its e-mail address or
// subject and to the calls under its person id or subject, and from an owner to its sign-ins. A
// gateway that cannot be read returns an UnavailableError.
func (s *Service) Search(ctx context.Context, text string) (Found, error) {
	text = strings.TrimSpace(text)
	if n := utf8.RuneCountInString(text); n < MinText || n > MaxText || strings.ContainsRune(text, 0) {
		return Found{}, ErrText
	}

	clusters, err := s.readClusters(ctx)
	if err != nil {
		return Found{}, err
	}

	h := hunt{text: strings.ToLower(text), contacts: contactsIn(clusters)}
	h.addSignIns(signInsIn(clusters))
	h.addOwners()

	var out Found

	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		sessions, err := collect[foundRow](ctx, tx, "sessions", searchSessionsSQL, text, h.subjects(), h.emails())
		if err != nil {
			return err
		}

		acted, err := collect[foundRow](ctx, tx, "budget audit", searchBudgetsSQL, text)
		if err != nil {
			return err
		}

		h.merge(sessions)
		h.merge(acted)
		h.addSignIns(signInsIn(clusters))
		h.addOwners()

		out.JournalIDs, err = collect[FoundJournalID](ctx, tx, "monthly sums", searchJournalSQL, text, h.journalIDs(), MaxResults+1)

		return err
	})
	if err != nil {
		return Found{}, databaseError(err)
	}

	out.JournalIDs = cut(out.JournalIDs, &out.Truncated)
	out.SignIns = cut(h.signIns, &out.Truncated)
	out.Owners = cut(h.owners, &out.Truncated)

	return out, nil
}

type foundRow struct{ Subject, Issuer, Name, Email, PersonID string }

type hunt struct {
	text     string
	contacts []contactFound
	signIns  []FoundSignIn
	owners   []FoundOwner
}

func (h *hunt) matches(values ...string) bool {
	return slices.ContainsFunc(values, func(v string) bool { return strings.Contains(strings.ToLower(v), h.text) })
}

func (h *hunt) merge(rows []foundRow) {
	for _, r := range rows {
		h.addSignIn(FoundSignIn{Subject: r.Subject, Issuer: r.Issuer, Name: r.Name, Email: r.Email, JournalID: r.PersonID})
	}
}

func (h *hunt) addSignIn(in FoundSignIn) {
	i := slices.IndexFunc(h.signIns, func(f FoundSignIn) bool { return f.SignIn == in.SignIn })
	if i < 0 {
		h.signIns = append(h.signIns, in)

		return
	}

	f := &h.signIns[i]
	if in.JournalID != "" {
		f.JournalID = in.JournalID
	}

	if f.Name == "" {
		f.Name = in.Name
	}

	if f.Email == "" {
		f.Email = in.Email
	}
}

func (h *hunt) addSignIns(list []FoundSignIn) {
	for _, in := range list {
		known := slices.ContainsFunc(h.signIns, func(f FoundSignIn) bool { return f.SignIn == in.SignIn })
		if known || h.matches(in.Subject, in.Name, in.Email) || in.Email != "" && slices.Contains(h.emails(), strings.ToLower(in.Email)) {
			h.addSignIn(in)
		}
	}
}

func (h *hunt) addOwners() {
	h.owners = nil
	subjects, emails := h.subjects(), h.emails()

	for _, c := range h.contacts {
		if !h.matches(c.Email, c.Subject, c.Name) && !slices.Contains(subjects, c.Subject) && !slices.Contains(emails, strings.ToLower(c.Email)) {
			continue
		}

		if c.Kind == identity.ContactGroup {
			c.Name = ""
		}

		i := slices.IndexFunc(h.owners, func(o FoundOwner) bool {
			return o.Kind == c.Kind && strings.EqualFold(o.Email, c.Email) && o.Subject == c.Subject && o.Issuer == c.Issuer
		})
		if i < 0 {
			i = len(h.owners)
			h.owners = append(h.owners, FoundOwner{Kind: c.Kind, Email: c.Email, Subject: c.Subject, Issuer: c.Issuer, Name: c.Name, Keys: []string{}})
		}

		o := &h.owners[i]
		if !slices.Contains(o.Keys, c.key) {
			o.Keys = append(o.Keys, c.key)
		}

		if c.Name != "" && !containsFold(o.Names, c.Name) {
			o.Names = append(o.Names, c.Name)
		}
	}

	slices.SortStableFunc(h.owners, func(a, b FoundOwner) int { return compareFold(a.Email+a.Subject, b.Email+b.Subject) })
}

func (h *hunt) subjects() []string {
	out := make([]string, 0, len(h.signIns))
	for _, in := range h.signIns {
		out = append(out, in.Subject)
	}

	return out
}

func (h *hunt) emails() []string {
	out := []string{}

	for _, in := range h.signIns {
		if in.Email != "" {
			out = append(out, strings.ToLower(in.Email))
		}
	}

	for _, o := range h.owners {
		if o.Email != "" {
			out = append(out, strings.ToLower(o.Email))
		}
	}

	return out
}

func (h *hunt) journalIDs() []string {
	out := h.subjects()

	for _, in := range h.signIns {
		if in.JournalID != "" {
			out = append(out, in.JournalID)
		}
	}

	return out
}

func cut[T any](list []T, truncated *bool) []T {
	if len(list) <= MaxResults {
		return list
	}

	*truncated = true

	return list[:MaxResults]
}
