package identity

import (
	"context"
	"reflect"
	"testing"
	"time"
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

func TestActor_roles(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                       string
		actor                      Actor
		names                      []string
		reader, costReader, either bool
	}{
		{name: "none", names: []string{}},
		{name: "admin holds no other role", actor: Actor{Admin: true}, names: []string{"admin"}},
		{name: "reader", actor: Actor{Roles: []Role{Reader}}, names: []string{"reader"}, reader: true, either: true},
		{name: "cost reader", actor: Actor{Roles: []Role{CostReader}}, names: []string{"cost_reader"}, costReader: true, either: true},
		{
			name: "admin with both", actor: Actor{Admin: true, Roles: []Role{Reader, CostReader}},
			names: []string{"admin", "reader", "cost_reader"}, reader: true, costReader: true, either: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.actor.RoleNames(); !reflect.DeepEqual(got, tt.names) {
				t.Errorf("RoleNames() = %#v, want %#v", got, tt.names)
			}

			for _, c := range []struct {
				roles    []Role
				expected bool
			}{{nil, false}, {[]Role{Reader}, tt.reader}, {[]Role{CostReader}, tt.costReader}, {[]Role{Reader, CostReader}, tt.either}} {
				if got := tt.actor.HoldsAny(c.roles); got != c.expected {
					t.Errorf("HoldsAny(%q) = %v, want %v", c.roles, got, c.expected)
				}
			}
		})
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

func TestContact_Unbound(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	bound := Contact{Kind: ContactPerson, Email: "employee1@example.org", Name: "Employee 1", Subject: "s1", Issuer: "https://id.example", BoundAt: at}
	unbound := Contact{Kind: ContactPerson, Email: "employee1@example.org", Name: "Employee 1"}
	subject := Contact{Kind: ContactSubject, Subject: "s1", Issuer: "https://id.example"}

	if !bound.Bound() || unbound.Bound() || subject.Bound() {
		t.Errorf("Bound = %v, %v, %v; want true, false, false", bound.Bound(), unbound.Bound(), subject.Bound())
	}

	if got := bound.Unbound(); got != unbound {
		t.Errorf("Unbound() = %+v, want %+v", got, unbound)
	}

	if got := subject.Unbound(); got != subject {
		t.Errorf("Unbound() of a subject = %+v, want it unchanged", got)
	}

	ambiguous := unbound
	ambiguous.AmbiguousSince = at

	if !ambiguous.Ambiguous() || unbound.Ambiguous() || bound.Ambiguous() {
		t.Errorf("Ambiguous = %v, %v, %v; want true, false, false", ambiguous.Ambiguous(), unbound.Ambiguous(), bound.Ambiguous())
	}

	for _, a := range []Actor{
		{Subject: "s1", Issuer: "https://id.example", Email: "employee1@example.org"},
		{Subject: "s2", Issuer: "https://id.example", Email: "Employee1@example.org"},
	} {
		if ambiguous.Includes(a) {
			t.Errorf("an ambiguous owner matches %+v", a)
		}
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
	keycloak := Actor{Subject: "k1", Issuer: issuer, Groups: []string{"/platform/search-team", "/billing"}}
	keycloakNames := Actor{Subject: "k2", Issuer: issuer, Groups: []string{"search-team", "billing"}}
	entra := Actor{Subject: "e1", Issuer: issuer, Groups: []string{"3f2c8a1e-5b7d-4c0e-9a61-2d4f8b9c0e17", "Search Team"}}
	adfs := Actor{Subject: "a1", Issuer: issuer, Groups: []string{`EXAMPLE\Search Team`, `EXAMPLE\Domain Users`}}
	sameEmail := Actor{Name: "employee1b", Subject: "7f1d-employee1b", Issuer: issuer, Email: "Employee1@example.org"}
	boundAt := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	bound := Contact{Kind: ContactPerson, Email: "employee1@example.org", Subject: person.Subject, Issuer: issuer, BoundAt: boundAt}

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
		{"group from before the field group, by its e-mail in the claim", Contact{Kind: ContactGroup, Email: "Team-Search@example.org"}, person, true},
		{"group from before the field group, by its e-mail in another case", Contact{Kind: ContactGroup, Email: "team-search@example.org"}, person, false},
		{"group from before the field group, e-mail not in the claim", Contact{Kind: ContactGroup, Email: "team-billing@example.org"}, person, false},
		{"group by its e-mail as group", Contact{Kind: ContactGroup, Group: "Team-Search@example.org"}, person, true},
		{"group by its e-mail as group in another case", Contact{Kind: ContactGroup, Group: "team-search@example.org"}, person, false},
		{"group whose contact e-mail is in the claim but not its group", Contact{Kind: ContactGroup, Group: "team-billing", Email: "team-search@example.org"}, person, false},
		{"group in the claim with another contact e-mail", Contact{Kind: ContactGroup, Group: "employee", Email: "team-billing@example.org"}, person, true},
		{"group owner with the actor's own e-mail", Contact{Kind: ContactGroup, Group: "employee1@example.org"}, person, false},
		{"empty group owner", Contact{Kind: ContactGroup}, Actor{Groups: []string{""}}, false},
		{"group of a slash only", Contact{Kind: ContactGroup, Group: "/"}, Actor{Groups: []string{""}}, false},
		{"Keycloak path", Contact{Kind: ContactGroup, Group: "/platform/search-team"}, keycloak, true},
		{"Keycloak path without its leading slash", Contact{Kind: ContactGroup, Group: "platform/search-team"}, keycloak, false},
		{"Keycloak top group by path", Contact{Kind: ContactGroup, Group: "/billing"}, keycloak, true},
		{"Keycloak top group by name for a path claim", Contact{Kind: ContactGroup, Group: "billing"}, keycloak, false},
		{"Keycloak top group by path for a name claim", Contact{Kind: ContactGroup, Group: "/billing"}, keycloakNames, false},
		{"Keycloak top group by name for a name claim", Contact{Kind: ContactGroup, Group: "billing"}, keycloakNames, true},
		{"Keycloak top group in other case", Contact{Kind: ContactGroup, Group: "/BILLING"}, keycloak, false},
		{"Keycloak subgroup by its last segment", Contact{Kind: ContactGroup, Group: "search-team"}, keycloak, false},
		{"Keycloak path with two leading slashes", Contact{Kind: ContactGroup, Group: "//billing"}, keycloak, false},
		{"Entra object ID", Contact{Kind: ContactGroup, Group: "3f2c8a1e-5b7d-4c0e-9a61-2d4f8b9c0e17"}, entra, true},
		{"Entra object ID in upper case", Contact{Kind: ContactGroup, Group: "3F2C8A1E-5B7D-4C0E-9A61-2D4F8B9C0E17"}, entra, false},
		{"Entra cloud name", Contact{Kind: ContactGroup, Group: "Search Team"}, entra, true},
		{"Entra cloud name in other case", Contact{Kind: ContactGroup, Group: "search team"}, entra, false},
		{"Entra name with space at the end", Contact{Kind: ContactGroup, Group: "Search Team "}, entra, false},
		{"AD FS name with its domain", Contact{Kind: ContactGroup, Group: `EXAMPLE\Search Team`}, adfs, true},
		{"AD FS name with its domain in other case", Contact{Kind: ContactGroup, Group: `example\search team`}, adfs, false},
		{"AD FS name without its domain", Contact{Kind: ContactGroup, Group: "Search Team"}, adfs, false},
		{"AD FS name with another domain", Contact{Kind: ContactGroup, Group: `OTHER\Search Team`}, adfs, false},
		{"group value as a person's e-mail", Contact{Kind: ContactPerson, Email: "/billing"}, keycloak, false},
		{"group value of a person", Contact{Kind: ContactPerson, Group: "/billing"}, keycloak, false},
		{"own subject", Contact{Kind: ContactSubject, Subject: "9c4e1f20-employee1", Issuer: issuer}, person, true},
		{"own subject at another issuer", Contact{Kind: ContactSubject, Subject: "9c4e1f20-employee1", Issuer: "https://other.example"}, person, false},
		{"own subject without issuer", Contact{Kind: ContactSubject, Subject: "9c4e1f20-employee1"}, person, false},
		{"another subject", Contact{Kind: ContactSubject, Subject: "1a2b-employee2", Issuer: issuer}, person, false},
		{"empty subject owner and an empty actor", Contact{Kind: ContactSubject}, Actor{}, false},
		{"subject owner with the actor's e-mail", Contact{Kind: ContactSubject, Subject: "employee1@example.org", Issuer: issuer}, person, false},
		{"bound person by subject and issuer", bound, person, true},
		{"bound person and a second person with the same e-mail", bound, sameEmail, false},
		{"bound person and the same subject at another issuer", bound, Actor{Subject: person.Subject, Issuer: "https://other.example", Email: person.Email}, false},
		{"bound person and the same subject without e-mail", bound, Actor{Subject: person.Subject, Issuer: issuer}, true},
		{"unbound person and a second person with the same e-mail", Contact{Kind: ContactPerson, Email: "employee1@example.org"}, sameEmail, true},
		{"person bound without issuer", Contact{Kind: ContactPerson, Email: "employee1@example.org", Subject: person.Subject}, person, false},
		{"person bound without subject", Contact{Kind: ContactPerson, Email: "employee1@example.org", Issuer: issuer}, person, false},
		{"person with a bound time only", Contact{Kind: ContactPerson, Email: "employee1@example.org", BoundAt: boundAt}, person, false},
		{"no owner", Contact{}, person, false},
		{"unknown kind", Contact{Kind: "team", Email: "employee1@example.org"}, person, false},
	}

	for _, c := range cases {
		if got := c.contact.Includes(c.actor); got != c.want {
			t.Errorf("%s: Includes = %v, want %v", c.name, got, c.want)
		}
	}
}
