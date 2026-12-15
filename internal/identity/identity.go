// Package identity carries the signed-in person through a request.
package identity

import "context"

// Actor is the person on whose behalf a request runs. Subject and Issuer identify the person
// stably; Name is what the portal shows and may change at the provider. Email is the address the
// provider gave at sign-in, empty when it gave none.
type Actor struct {
	Name    string
	Subject string
	Issuer  string
	Email   string
	Admin   bool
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
// set for the kinds person and group, Subject and Issuer for the kind subject; Name is shown for
// it and may be empty.
type Contact struct {
	Kind    ContactKind `json:"kind"`
	Email   string      `json:"email,omitempty"`
	Subject string      `json:"subject,omitempty"`
	Issuer  string      `json:"issuer,omitempty"`
	Name    string      `json:"name,omitempty"`
}

// IsZero reports whether c names no one.
func (c Contact) IsZero() bool {
	return c == Contact{}
}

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
