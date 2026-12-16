package identity

import (
	"context"
	"reflect"
	"testing"
)

func TestActorFrom(t *testing.T) {
	t.Parallel()

	if _, ok := ActorFrom(context.Background()); ok {
		t.Fatal("empty context has an actor")
	}

	want := Actor{Name: "admin1", Subject: "0b6f3c1e-admin1", Issuer: "https://id.example", Groups: []string{"team@example.org"}, Admin: true}

	got, ok := ActorFrom(WithActor(context.Background(), want))
	if !ok || !reflect.DeepEqual(got, want) {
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

func TestContact_Includes(t *testing.T) {
	t.Parallel()

	const issuer = "https://id.example"

	person := Actor{
		Name: "employee1", Subject: "9c4e1f20-employee1", Issuer: issuer, Email: "employee1@example.org",
		Groups: []string{"employee", "Team-Search@example.org"},
	}
	noEmail := Actor{Name: "employee2", Subject: "1a2b-employee2", Issuer: issuer}

	cases := []struct {
		name    string
		contact Contact
		actor   Actor
		want    bool
	}{
		{"own e-mail", Contact{Kind: ContactPerson, Email: "employee1@example.org"}, person, true},
		{"own e-mail in other case", Contact{Kind: ContactPerson, Email: "Employee1@Example.org"}, person, true},
		{"another person's e-mail", Contact{Kind: ContactPerson, Email: "employee2@example.org"}, person, false},
		{"person owner and an actor without e-mail", Contact{Kind: ContactPerson, Email: "employee1@example.org"}, noEmail, false},
		{"empty person owner and an actor without e-mail", Contact{Kind: ContactPerson}, noEmail, false},
		{"person owner named by a group of the actor", Contact{Kind: ContactPerson, Email: "team-search@example.org"}, person, false},
		{"group in the groups claim", Contact{Kind: ContactGroup, Email: "team-search@example.org"}, person, true},
		{"group not in the groups claim", Contact{Kind: ContactGroup, Email: "team-billing@example.org"}, person, false},
		{"group owner with the actor's own e-mail", Contact{Kind: ContactGroup, Email: "employee1@example.org"}, person, false},
		{"empty group owner", Contact{Kind: ContactGroup}, Actor{Groups: []string{""}}, false},
		{"own subject", Contact{Kind: ContactSubject, Subject: "9c4e1f20-employee1", Issuer: issuer}, person, true},
		{"own subject at another issuer", Contact{Kind: ContactSubject, Subject: "9c4e1f20-employee1", Issuer: "https://other.example"}, person, false},
		{"own subject without issuer", Contact{Kind: ContactSubject, Subject: "9c4e1f20-employee1"}, person, false},
		{"another subject", Contact{Kind: ContactSubject, Subject: "1a2b-employee2", Issuer: issuer}, person, false},
		{"empty subject owner and an empty actor", Contact{Kind: ContactSubject}, Actor{}, false},
		{"subject owner with the actor's e-mail", Contact{Kind: ContactSubject, Subject: "employee1@example.org", Issuer: issuer}, person, false},
		{"no owner", Contact{}, person, false},
		{"unknown kind", Contact{Kind: "team", Email: "employee1@example.org"}, person, false},
	}

	for _, c := range cases {
		if got := c.contact.Includes(c.actor); got != c.want {
			t.Errorf("%s: Includes = %v, want %v", c.name, got, c.want)
		}
	}
}
