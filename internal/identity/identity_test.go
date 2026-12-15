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

	want := Actor{Name: "admin1", Subject: "0b6f3c1e-admin1", Issuer: "https://id.example", Admin: true}

	got, ok := ActorFrom(WithActor(context.Background(), want))
	if !ok || got != want {
		t.Fatalf("ActorFrom = %+v, %v; want %+v, true", got, ok, want)
	}
}

func TestActor_Contact(t *testing.T) {
	t.Parallel()

	withEmail := Actor{Name: "admin1", Subject: "0b6f3c1e-admin1", Issuer: "https://id.example", Email: "admin1@example.org"}
	if got, want := withEmail.Contact(), (Contact{Kind: ContactPerson, Email: "admin1@example.org", Name: "admin1"}); got != want {
		t.Errorf("Contact() = %+v, want %+v", got, want)
	}

	withoutEmail := Actor{Name: "admin2", Subject: "5d2a9e47-admin2", Issuer: "https://id.example"}
	if got, want := withoutEmail.Contact(), (Contact{Kind: ContactSubject, Subject: "5d2a9e47-admin2", Issuer: "https://id.example", Name: "admin2"}); got != want {
		t.Errorf("Contact() = %+v, want %+v", got, want)
	}

	if !(Actor{Name: "system"}).Contact().IsZero() || withoutEmail.Contact().IsZero() {
		t.Error("IsZero is wrong")
	}
}
