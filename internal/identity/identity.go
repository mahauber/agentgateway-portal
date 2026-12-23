// Package identity carries the signed-in person through a request.
package identity

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Role is a role beside admin. It only reads.
type Role string

// The roles beside admin: Reader reads everything an admin reads, CostReader the cost data, the
// FOCUS export and the budgets.
const (
	Reader     Role = "reader"
	CostReader Role = "cost_reader"
)

const adminRole = "admin"

// Actor is the person on whose behalf a request runs. Subject and Issuer identify the person
// stably; Name is what the portal shows and may change at the provider. Email is the address the
// provider gave at sign-in, empty when it gave none. Groups are the values of the groups claim at
// sign-in. Admin and Roles are what the person may do beside their own usage and keys, as the
// claims at sign-in gave it. Person is the id under which the journal records the person's own
// calls, the value of the person claim at sign-in (the subject by default), empty when the token
// carried none.
type Actor struct {
	Name    string
	Subject string
	Issuer  string
	Email   string
	Groups  []string
	Admin   bool
	Roles   []Role
	Person  string
}

// HoldsAny reports whether the actor holds one of roles. Admin is none of them.
func (a Actor) HoldsAny(roles []Role) bool {
	return slices.ContainsFunc(roles, func(r Role) bool { return slices.Contains(a.Roles, r) })
}

// RoleNames returns every role the actor holds as the API names it, admin first; it is empty, never
// nil, for an actor without a role.
func (a Actor) RoleNames() []string {
	names := make([]string, 0, len(a.Roles)+1)
	if a.Admin {
		names = append(names, adminRole)
	}

	for _, r := range a.Roles {
		names = append(names, string(r))
	}

	return names
}

// SignIn is a session of the portal that has not ended: the person as its sign-in named them, with
// the subject and issuer of the ID token, and when the session began.
type SignIn struct {
	Actor Actor
	Since time.Time
}

// ContactKind says how a contact is reached.
type ContactKind string

// The kinds of contacts: a person's e-mail address, a group's e-mail address, or a person's
// subject at the OIDC provider.
const (
	ContactPerson  ContactKind = "person"
	ContactGroup   ContactKind = "group"
	ContactSubject ContactKind = "subject"
)

// Contact is a person or group the portal can name and reach, such as the owner of a key. Email is
// an e-mail address: a person's for the kind person, the group's optional contact address for the
// kind group. Group is the group as the identity provider's groups claim carries it (a name, a
// path, an ID, DOMAIN\group or an e-mail address), for the kind group; groups from before it have
// an Email only. Subject and Issuer are set for the kind subject, and for a person once the person
// is bound to a sign-in, at BoundAt. AmbiguousSince is when sign-ins of several people were found
// with the e-mail address of a person not bound, which then is bound to none of them. Name is shown
// for it and may be empty.
type Contact struct {
	Kind           ContactKind `json:"kind"`
	Email          string      `json:"email,omitempty"`
	Group          string      `json:"group,omitempty"`
	Subject        string      `json:"subject,omitempty"`
	Issuer         string      `json:"issuer,omitempty"`
	Name           string      `json:"name,omitempty"`
	BoundAt        time.Time   `json:"bound_at,omitzero"`
	AmbiguousSince time.Time   `json:"ambiguous_since,omitzero"`
}

// IsZero reports whether c names no one.
func (c Contact) IsZero() bool {
	return c == Contact{}
}

// Bound reports whether c is a person bound to the subject and issuer of a sign-in.
func (c Contact) Bound() bool {
	return c.Kind == ContactPerson && (c.Subject != "" || c.Issuer != "" || !c.BoundAt.IsZero())
}

// Ambiguous reports whether c is a person not bound to a sign-in whose e-mail address sign-ins of
// several people were found with.
func (c Contact) Ambiguous() bool {
	return c.Kind == ContactPerson && !c.Bound() && !c.AmbiguousSince.IsZero()
}

// Unbound returns c without the binding of a person to a sign-in; any other contact as it is.
func (c Contact) Unbound() Contact {
	if c.Kind == ContactPerson {
		c.Subject, c.Issuer, c.BoundAt = "", "", time.Time{}
	}

	return c
}

const (
	inAddress = `[^\s@<>()\[\]{}"',;:]`
	inWord    = `[\p{L}\p{N}]`
)

// EmailPattern finds the e-mail addresses in a text, without the quotes or brackets around one. An
// apostrophe belongs to the local part between two letters or digits only, as in o'brien@example.org.
var EmailPattern = regexp.MustCompile(
	`(?:` + inAddress + `*` + inWord + `'(?:` + inWord + `(?:` + inAddress + `*` + inWord + `)?')*` + inWord + inAddress + `*|` +
		inAddress + `+)@` + inAddress + `*` + inWord)

// Contact returns how the actor is reached: by the e-mail address of the sign-in, else by subject
// and issuer, and nobody for an actor with neither.
func (a Actor) Contact() Contact {
	switch {
	case a.Email != "":
		return Contact{Kind: ContactPerson, Email: a.Email, Name: a.Name}
	case a.Subject != "":
		return Contact{Kind: ContactSubject, Subject: a.Subject, Issuer: a.Issuer, Name: a.Name}
	default:
		return Contact{}
	}
}

// Includes reports whether the actor is c or belongs to it: a person bound to a sign-in by subject
// and issuer only, an ambiguous person not at all, another person by the e-mail address of the
// sign-in, a group by its Group among the actor's groups, or by its Email when it has no Group, a
// subject by subject and issuer. A person's e-mail address compares without regard to case; a group
// compares exactly with a value of the groups claim, case and every "/" included. An empty address,
// group, subject or issuer matches nothing.
func (c Contact) Includes(a Actor) bool {
	switch c.Kind {
	case ContactPerson:
		if c.Bound() {
			return c.sameSubject(a)
		}

		return c.AmbiguousSince.IsZero() && c.Email != "" && strings.EqualFold(c.Email, a.Email)
	case ContactGroup:
		group := c.Group
		if group == "" {
			group = c.Email
		}

		return group != "" && slices.Contains(a.Groups, group)
	case ContactSubject:
		return c.sameSubject(a)
	default:
		return false
	}
}

func (c Contact) sameSubject(a Actor) bool {
	return c.Subject != "" && c.Issuer != "" && c.Subject == a.Subject && c.Issuer == a.Issuer
}

type actorKey struct{}

// WithActor returns a context that carries the actor.
func WithActor(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, a)
}

// ActorFrom returns the actor of the context and whether there is one.
func ActorFrom(ctx context.Context) (Actor, bool) {
	a, ok := ctx.Value(actorKey{}).(Actor)

	return a, ok
}
