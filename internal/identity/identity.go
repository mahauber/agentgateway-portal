// Package identity carries the signed-in person through a request.
package identity

import "context"

// Actor is the person on whose behalf a request runs. Subject and Issuer identify the person
// stably; Name is what the portal shows and may change at the provider.
type Actor struct {
	Name    string
	Subject string
	Issuer  string
	Admin   bool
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
