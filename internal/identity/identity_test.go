package identity

import (
	"context"
	"testing"
)

func TestActorFrom(t *testing.T) {
	t.Parallel()

	if _, ok := ActorFrom(context.Background()); ok {
		t.Fatal("empty context has an actor")
	}

	want := Actor{Name: "admin1", Admin: true}

	got, ok := ActorFrom(WithActor(context.Background(), want))
	if !ok || got != want {
		t.Fatalf("ActorFrom = %+v, %v; want %+v, true", got, ok, want)
	}
}
