package people

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
)

const testIssuer = "https://id.example"

func signedInAs(subject, email string) identity.Actor {
	return identity.Actor{Name: "Anna", Subject: subject, Issuer: testIssuer, Email: email, Groups: []string{"team", "team@example.org"}}
}

func TestPerson_ownsAsMyUsageDoes(t *testing.T) {
	t.Parallel()

	now := time.Now()

	for _, c := range []identity.Contact{
		{},
		{Kind: identity.ContactPerson},
		{Kind: identity.ContactPerson, Email: "anna@example.org"},
		{Kind: identity.ContactPerson, Email: "Anna@Example.org", Subject: "s1", Issuer: testIssuer, BoundAt: now},
		{Kind: identity.ContactPerson, Email: "anna@example.org", Subject: "s2", Issuer: testIssuer, BoundAt: now},
		{Kind: identity.ContactPerson, Email: "anna@example.org", Subject: "s1", Issuer: "https://other.example", BoundAt: now},
		{Kind: identity.ContactPerson, Email: "anna@example.org", BoundAt: now},
		{Kind: identity.ContactPerson, Email: "anna@example.org", AmbiguousSince: now},
		{Kind: identity.ContactSubject, Subject: "s1", Issuer: testIssuer},
		{Kind: identity.ContactSubject, Subject: "s1"},
		{Kind: identity.ContactGroup, Email: "anna@example.org"},
		{Kind: identity.ContactGroup, Group: "team"},
		{Kind: identity.ContactGroup, Email: "team@example.org"},
	} {
		for _, a := range []identity.Actor{signedInAs("s1", "anna@example.org"), signedInAs("s1", ""), signedInAs("s2", "ANNA@example.org"), signedInAs("s3", "")} {
			expected := c.Kind != identity.ContactGroup && c.Includes(a)
			if got := Of(a).owns(c); got != expected {
				t.Errorf("Of(%s, %q).owns(%+v) = %t, want %t", a.Subject, a.Email, c, got, expected)
			}
		}
	}
}

func TestPerson_ofASignIn(t *testing.T) {
	t.Parallel()

	p := Of(identity.Actor{Name: "Anna", Subject: "s1", Issuer: testIssuer, Groups: []string{"team"}, Admin: true})
	if b, err := json.Marshal(p); err != nil || string(b) != `{"journal_ids":[],"sign_ins":[{"subject":"s1","issuer":"https://id.example"}],"emails":[],"names":["Anna"]}` {
		t.Errorf("Of() without a person id and an address = %s, %v", b, err)
	}

	if p := Of(identity.Actor{Name: "Anna", Subject: "s1"}); len(p.SignIns) != 0 {
		t.Errorf("a subject without an issuer is a sign-in: %+v", p)
	}
}

func TestPerson_Check(t *testing.T) {
	t.Parallel()

	many := slices.Repeat([]string{"x"}, MaxIDs+1)

	for name, tt := range map[string]struct {
		p  Person
		ok bool
	}{
		"nobody":           {Person{}, false},
		"a journal id":     {Person{JournalIDs: []string{"a"}}, true},
		"an address":       {Person{Emails: []string{"a@example.org"}}, true},
		"a sign-in":        {Person{SignIns: []SignIn{{Subject: "s", Issuer: "i"}}}, true},
		"no issuer":        {Person{SignIns: []SignIn{{Subject: "s"}}}, false},
		"no subject":       {Person{SignIns: []SignIn{{Issuer: "i"}}}, false},
		"an empty id":      {Person{JournalIDs: []string{"a", " "}}, false},
		"an empty address": {Person{JournalIDs: []string{"a"}, Emails: []string{""}}, false},
		"a NUL":            {Person{JournalIDs: []string{"a\x00"}}, false},
		"a long id":        {Person{JournalIDs: []string{strings.Repeat("a", MaxIDBytes+1)}}, false},
		"too many":         {Person{JournalIDs: many}, false},
		"a name":           {Person{JournalIDs: []string{"a"}, Names: []string{"Berg, Anna"}}, true},
		"only a name":      {Person{Names: []string{"Berg, Anna"}}, false},
		"a letter as name": {Person{JournalIDs: []string{"a"}, Names: []string{" B "}}, false},
		"a line break":     {Person{JournalIDs: []string{"a"}, Names: []string{"Berg\nAnna"}}, false},
		"a long name":      {Person{JournalIDs: []string{"a"}, Names: []string{strings.Repeat("a", MaxIDBytes+1)}}, false},
		"too many names":   {Person{JournalIDs: []string{"a"}, Names: slices.Repeat([]string{"Anna"}, MaxIDs+1)}, false},
	} {
		if err := tt.p.Check(); (err == nil) != tt.ok {
			t.Errorf("Check(%s) = %v", name, err)
		}
	}
}

func TestTexts_removeOthers(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ text, expected string }{
		{"for bob zwei and BOB@example.org", "for [removed] and [removed]"},
		{"Bob Zweis laptop", "[removed]s laptop"},
		{"Anna Berg asked", "Anna Berg asked"},
		{"Anna Bergmann asked", "[removed] asked"},
		{"mail anna@example.org or unknown@example.org", "mail anna@example.org or [removed]"},
		{"Al also calls Al", "[removed] also calls [removed]"},
		{"subject 7f-bob.", "subject [removed]."},
		{"a+b (x", "a+b (x"},
		{"X x", "X x"},
		{"FÜR ÖZLEM AY und ilker", "FÜR [removed] und [removed]"},
	} {
		words := texts{}
		words.isOwn("Anna Berg", "anna@example.org", "")
		words.isOther("Bob Zwei", "Anna Bergmann", "Al", "7f-bob", "anna berg", "x", "", "nobody (else", "Özlem Ay", "İlker")
		got := words.keep(tt.text)
		words.removeOthers()

		if *got != tt.expected {
			t.Errorf("%q became %q, want %q", tt.text, *got, tt.expected)
		}
	}

	if words := (&texts{}); words.keep("") != nil {
		t.Error("an empty text is kept")
	}
}

func revision(number int, owner identity.Contact, signIns ...keys.SignIn) keys.Revision {
	return keys.Revision{
		Key: "k", Number: number, Actor: "Admin", ActorSubject: "admin", ActorIssuer: testIssuer, ActorRole: keys.RoleAdmin, Action: keys.ActionUpdated,
		Result: keys.ResultDone, Change: keys.Change{After: &keys.State{Owner: &owner, SignIns: signIns}}, Reason: "a reason",
	}
}

func acted(number int, subject string, action keys.Action, role keys.ActorRole) keys.Revision {
	return keys.Revision{
		Key: "k", Number: number, Actor: "Actor " + subject, ActorSubject: subject, ActorIssuer: testIssuer, ActorRole: role, Action: action, Result: keys.ResultDone,
		Change: keys.Change{Before: &keys.State{Generation: 1}},
	}
}

func named(r keys.Revision) keys.Revision {
	r.Actor = "The Desk"

	return r
}

func otherKey(owner identity.Contact) keys.Revision {
	r := revision(1, owner)
	r.Key = "other"

	return r
}

func alertsChanged(owner identity.Contact) keys.Revision {
	r := acted(2, "s2", keys.ActionUpdated, "")
	r.Change = keys.Change{Before: &keys.State{Purpose: "p", Owner: &owner}, After: &keys.State{Purpose: "p", Owner: &owner, Alerts: &keys.Alerts{Channel: "team"}}}

	return r
}

func createdFor(subject string, owner identity.Contact) keys.Revision {
	r := otherKey(owner)
	r.Action, r.Actor, r.ActorSubject, r.Reason = keys.ActionCreated, "THE DESK", subject, ""

	return r
}

func TestDocument_sharedAddress(t *testing.T) {
	t.Parallel()

	now := time.Now()
	unbound := identity.Contact{Kind: identity.ContactPerson, Email: "info@example.org", Name: "The desk"}
	desk := identity.Contact{Kind: identity.ContactGroup, Group: "desk", Email: "info@example.org", Name: "The desk"}
	ambiguous, bound, foreign := unbound, unbound, unbound
	ambiguous.AmbiguousSince = now
	bound.Subject, bound.Issuer, bound.BoundAt = "s1", testIssuer, now
	foreign.Subject, foreign.Issuer, foreign.BoundAt = "s2", testIssuer, now

	both := []keys.SignIn{{Subject: "s1", Issuer: testIssuer, Name: "Anna"}, {Subject: "s2", Issuer: testIssuer, Name: "Bob"}}

	for name, tt := range map[string]struct {
		held     keys.Held
		expected string
	}{
		"nobody else has the address": {
			keys.Held{Keys: []keys.Key{{Name: "a", Owner: unbound}}, Revisions: []keys.Revision{revision(1, unbound)}},
			"keys [a self] actions [1 self]",
		},
		"another key is bound to someone else": {
			keys.Held{Keys: []keys.Key{{Name: "a", Owner: unbound}, {Name: "b", Owner: foreign}}, Revisions: []keys.Revision{revision(1, unbound), revision(2, bound)}},
			"keys [a self] actions [2 self]",
		},
		"someone else acted as its owner": {
			keys.Held{Revisions: []keys.Revision{revision(1, unbound), acted(2, "s2", keys.ActionRotated, keys.RoleOwner), otherKey(unbound)}},
			"keys [] actions []",
		},
		"the person acted as its owner": {
			keys.Held{Revisions: []keys.Revision{revision(1, unbound), acted(2, "s1", keys.ActionRotated, keys.RoleOwner), otherKey(unbound)}},
			"keys [] actions [1 self 2 other 1 self]",
		},
		"an admin acted on it": {
			keys.Held{Revisions: []keys.Revision{revision(1, unbound), acted(2, "s2", keys.ActionRevoked, keys.RoleAdmin), otherKey(unbound)}},
			"keys [] actions [1 self 1 self]",
		},
		"someone acted on it before roles were recorded": {
			keys.Held{Revisions: []keys.Revision{revision(1, unbound), acted(2, "s2", keys.ActionRevoked, ""), otherKey(unbound)}},
			"keys [] actions []",
		},
		"someone else chose the alert channel before roles were recorded": {
			keys.Held{Revisions: []keys.Revision{revision(1, unbound), alertsChanged(unbound), otherKey(unbound)}},
			"keys [] actions []",
		},
		"someone else acted as the owner of a live key before its first revision left": {
			keys.Held{
				Keys:      []keys.Key{{Name: "k", Owner: unbound}},
				Revisions: []keys.Revision{acted(2, "s2", keys.ActionRotated, keys.RoleOwner), otherKey(unbound)},
			},
			"keys [k self] actions []",
		},
		"someone else acted as a later owner": {
			keys.Held{Revisions: []keys.Revision{revision(1, unbound), revision(2, foreign), acted(3, "s2", keys.ActionRotated, keys.RoleOwner)}},
			"keys [] actions []",
		},
		"someone acted as an owner of another address": {
			keys.Held{Revisions: []keys.Revision{
				revision(1, unbound), revision(2, identity.Contact{Kind: identity.ContactPerson, Email: "bob@example.org"}),
				acted(3, "s2", keys.ActionRotated, keys.RoleOwner),
			}},
			"keys [] actions [1 self]",
		},
		"someone else created a key for themselves": {
			keys.Held{Revisions: []keys.Revision{revision(1, unbound), createdFor("s2", unbound)}},
			"keys [] actions []",
		},
		"the person created a key for themselves": {
			keys.Held{Revisions: []keys.Revision{revision(1, unbound), createdFor("s1", unbound)}},
			"keys [] actions [1 self 1 self]",
		},
		"an admin of the owner's name acted on it": {
			keys.Held{Revisions: []keys.Revision{revision(1, unbound), named(acted(2, "s2", keys.ActionRotated, keys.RoleAdmin)), otherKey(unbound)}},
			"keys [] actions []",
		},
		"someone of the name of a group's contact acted on its key": {
			keys.Held{Revisions: []keys.Revision{revision(1, desk), named(acted(2, "s2", keys.ActionRotated, keys.RoleOwner)), otherKey(unbound)}},
			"keys [] actions []",
		},
		"a member of the group acted on its key": {
			keys.Held{Revisions: []keys.Revision{revision(1, desk), acted(2, "s2", keys.ActionRotated, keys.RoleOwner), otherKey(unbound)}},
			"keys [] actions [1 group 1 self]",
		},
		"a group's contact address of someone else": {
			keys.Held{
				Keys: []keys.Key{{Name: "a", Owner: identity.Contact{Kind: identity.ContactGroup, Group: "desk", Email: "info@example.org"}}, {Name: "b", Owner: foreign}},
			},
			"keys [] actions []",
		},
		"ambiguous": {
			keys.Held{Keys: []keys.Key{{Name: "a", Owner: ambiguous}}, Revisions: []keys.Revision{revision(1, unbound), revision(2, ambiguous, both...)}},
			"keys [] actions [2 other]",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			d := &document{person: Of(signedInAs("s1", "info@example.org"))}
			d.words.isOwn(d.person.terms()...)

			clusters := []cluster{{gateway: "default", Held: tt.held}}
			d.contest(holdersIn(clusters))
			d.readKeys(clusters)
			d.words.removeOthers()

			if got := summaryOf(d); got != tt.expected {
				t.Errorf("got %s, want %s", got, tt.expected)
			}

			if b, err := json.Marshal(d.keyActions); err != nil || strings.Contains(string(b), "Bob") || strings.Contains(string(b), "s2") || strings.Contains(string(b), "a reason") {
				t.Errorf("the actions name another person or show an admin's reason: %s, %v", b, err)
			}
		})
	}
}

func summaryOf(d *document) string {
	owned, actions := []string{}, []string{}
	for _, k := range d.keys {
		owned = append(owned, k.Name+" "+k.Owner.Who)
	}

	for _, a := range d.keyActions {
		actions = append(actions, fmt.Sprintf("%d %s", a.Revision, ownerAfter(a)))
	}

	return fmt.Sprintf("keys %v actions %v", owned, actions)
}

func ownerAfter(a keyActionJSON) string {
	if a.OwnerAfter == nil {
		return partyOther
	}

	return a.OwnerAfter.Who
}
