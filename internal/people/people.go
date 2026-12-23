// Package people answers what the portal holds about a person (RFC #242): it searches the ids a
// person is known by and exports everything stored under the ids an admin confirmed, or under those
// of the person's own sign-in, as one JSON document. In an export other people appear by role only.
package people

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

// SignIn identifies a person at the OIDC provider: the subject and the issuer of a sign-in.
type SignIn struct {
	Subject string `json:"subject"`
	Issuer  string `json:"issuer"`
}

// Person is the set of ids an export covers: the ids under which the journal records the person's
// calls, the sign-ins to the portal, and the e-mail addresses that name the person as a key's owner.
// Names are no ids: they are spellings of the person's name, beside those of the ids, with which such an
// owner is the person and not someone who was given the address.
type Person struct {
	JournalIDs []string `json:"journal_ids"`
	SignIns    []SignIn `json:"sign_ins"`
	Emails     []string `json:"emails"`
	Names      []string `json:"names,omitzero"`

	own bool
}

// Of returns the person signed in as a: the person id of the sign-in, its subject with its issuer
// and its e-mail address, each only when the sign-in has it. The groups of a are not taken over.
func Of(a identity.Actor) Person {
	p := Person{JournalIDs: []string{}, SignIns: []SignIn{}, Emails: []string{}, own: true}

	if a.Person != "" {
		p.JournalIDs = append(p.JournalIDs, a.Person)
	}

	if a.Subject != "" && a.Issuer != "" {
		p.SignIns = append(p.SignIns, SignIn{Subject: a.Subject, Issuer: a.Issuer})
	}

	if a.Email != "" {
		p.Emails = append(p.Emails, a.Email)
	}

	if a.Name != "" {
		p.Names = append(p.Names, a.Name)
	}

	return p
}

// The limits of a Person: the most ids of each kind and the most names, the most bytes of one, and the
// fewest characters of a name.
const (
	MaxIDs     = 20
	MaxIDBytes = 512
	MinName    = 2
)

// ErrNobody is returned by Check for a person without any id.
var ErrNobody = errors.New("name at least one journal id, sign-in or e-mail address")

// Check reports what keeps p from being exported.
func (p Person) Check() error {
	if len(p.JournalIDs)+len(p.SignIns)+len(p.Emails) == 0 {
		return ErrNobody
	}

	if max(len(p.JournalIDs), len(p.SignIns), len(p.Emails)) > MaxIDs {
		return fmt.Errorf("at most %d ids of each kind", MaxIDs)
	}

	ids := slices.Concat(p.JournalIDs, p.Emails)
	for _, in := range p.SignIns {
		ids = append(ids, in.Subject, in.Issuer)
	}

	if slices.ContainsFunc(ids, func(id string) bool {
		return strings.TrimSpace(id) == "" || len(id) > MaxIDBytes || strings.ContainsRune(id, 0)
	}) {
		return fmt.Errorf("an id must have 1 to %d bytes and no NUL, and a sign-in needs its subject and its issuer", MaxIDBytes)
	}

	if len(p.Names) > MaxIDs || slices.ContainsFunc(p.Names, func(name string) bool {
		return utf8.RuneCountInString(strings.TrimSpace(name)) < MinName || len(name) > MaxIDBytes || strings.ContainsFunc(name, unicode.IsControl)
	}) {
		return fmt.Errorf("at most %d names, each of %d characters to %d bytes without control characters", MaxIDs, MinName, MaxIDBytes)
	}

	return nil
}

func (p Person) signedIn(subject, issuer string) bool {
	return subject != "" && issuer != "" && slices.Contains(p.SignIns, SignIn{Subject: subject, Issuer: issuer})
}

func (p Person) hasEmail(email string) bool {
	return email != "" && slices.ContainsFunc(p.Emails, func(e string) bool { return strings.EqualFold(e, email) })
}

func (p Person) owns(c identity.Contact) bool {
	for _, in := range p.SignIns {
		if c.Includes(identity.Actor{Subject: in.Subject, Issuer: in.Issuer}) {
			return true
		}
	}

	return slices.ContainsFunc(p.Emails, func(e string) bool { return c.Includes(identity.Actor{Email: e}) })
}

func (p Person) reachesGroup(c identity.Contact) bool {
	return c.Kind == identity.ContactGroup && c.Group != "" && p.hasEmail(c.Email)
}

func (p Person) terms() []string {
	out := slices.Concat(p.JournalIDs, p.Emails)
	for _, name := range p.Names {
		out = append(out, strings.TrimSpace(name))
	}

	for _, in := range p.SignIns {
		out = append(out, in.Subject)
	}

	return out
}

func (p Person) subjects() []string {
	out := make([]string, 0, len(p.SignIns))
	for _, in := range p.SignIns {
		out = append(out, in.Subject)
	}

	return out
}

func (p Person) issuers() []string {
	out := make([]string, 0, len(p.SignIns))
	for _, in := range p.SignIns {
		out = append(out, in.Issuer)
	}

	return out
}
