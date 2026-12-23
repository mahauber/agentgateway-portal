package people

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
)

func TestErasure_text(t *testing.T) {
	t.Parallel()

	e := (&Service{}).newErasure(Person{
		JournalIDs: []string{"anna-journal", "short", "marketing"},
		SignIns:    []SignIn{{Subject: "anna-subject", Issuer: testIssuer}},
		Emails:     []string{"anna@example.org", "desk@example.org", "info@example.org"},
	}, ErasedPrefix+"1", KeepActions)
	e.doc.contested = []string{"Desk@example.org"}
	e.unknown = Person{JournalIDs: []string{"marketing"}, Emails: []string{"info@example.org"}}

	for text, expected := range map[string]string{
		"for anna-journal":                    "for [removed]",
		"(anna-journal), anna-subject.":       "([removed]), [removed].",
		"xanna-journal":                       "xanna-journal",
		"joanna-journal and ann-anna-journal": "joanna-journal and ann-anna-journal",
		"a_anna-journal":                      "a_anna-journal",
		"team.anna-journal":                   "team.anna-journal",
		"anna-journal-2":                      "anna-journal-2",
		"anna-journals":                       "anna-journals",
		"Anna-journal":                        "Anna-journal",
		"a short word of marketing":           "a short word of marketing",
		"ANNA@example.org, joanna@example.org, desk@example.org, info@example.org": "[removed], joanna@example.org, desk@example.org, info@example.org",
	} {
		if got := e.text(text); got != expected {
			t.Errorf("text(%q) = %q, want %q", text, got, expected)
		}
	}
}

func TestErasure_textWithAnApostrophe(t *testing.T) {
	t.Parallel()

	for email, expected := range map[string]string{
		"brien@x.org":   "ask o'brien@x.org or '[removed]'",
		"o'brien@x.org": "ask [removed] or 'brien@x.org'",
	} {
		e := (&Service{}).newErasure(Person{Emails: []string{email}}, ErasedPrefix+"1", KeepActions)

		if got := e.text("ask o'brien@x.org or 'brien@x.org'"); got != expected {
			t.Errorf("without %s = %q, want %q", email, got, expected)
		}
	}
}

func TestHoldsName(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		text, name string
		expected   bool
	}{
		{"Olga Alt left the company", "olga alt", true},
		{"Olga Alt left the company", "Alt, Olga", true},
		{"(olga-maria alt)", "Olga-Maria Alt", true},
		{"asked by o'brien.", "O'Brien", true},
		{"Olgas case", "Olga", false},
		{"Alternative for Olga", "Olga Alt", false},
		{"Olga asked, Alt wrote", "Olga Alt", false},
		{"Case 7", "Al", false},
		{"Al asked", "Al", true},
		{"Case 7", "-", false},
		{"", "Olga", false},
	} {
		if got := holdsName(tt.text, tt.name); got != tt.expected {
			t.Errorf("holdsName(%q, %q) = %t", tt.text, tt.name, got)
		}
	}
}

func TestDocument_contestByAnErasedPerson(t *testing.T) {
	t.Parallel()

	holders := []holder{{email: "Desk@example.org", Subject: ErasedPerson, Issuer: testIssuer}}

	for _, resumed := range []bool{false, true} {
		d := &document{person: Person{Emails: []string{"desk@example.org"}}, resumed: resumed}
		d.contest(holders)

		if contested := len(d.contested) > 0; contested == resumed {
			t.Errorf("contested by someone erased before: %t in an erasure resumed: %t", contested, resumed)
		}
	}
}

func TestPerson_isActor(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		person   Person
		actor    identity.Actor
		expected bool
	}{
		{Person{SignIns: []SignIn{{Subject: "s", Issuer: testIssuer}}}, identity.Actor{Subject: "s", Issuer: testIssuer}, true},
		{Person{SignIns: []SignIn{{Subject: "s", Issuer: "https://other"}}}, identity.Actor{Subject: "s", Issuer: testIssuer}, true},
		{Person{SignIns: []SignIn{{Subject: "t", Issuer: testIssuer}}}, identity.Actor{Subject: "s", Issuer: testIssuer}, false},
		{Person{SignIns: []SignIn{{Subject: "", Issuer: testIssuer}}}, identity.Actor{Issuer: testIssuer}, false},
		{Person{JournalIDs: []string{"p"}}, identity.Actor{Subject: "s", Issuer: testIssuer, Person: "p"}, true},
		{Person{JournalIDs: []string{""}}, identity.Actor{Subject: "s", Issuer: testIssuer}, false},
		{Person{Emails: []string{"A@example.org"}}, identity.Actor{Email: "a@example.org"}, true},
		{Person{Emails: []string{"b@example.org"}}, identity.Actor{Email: "a@example.org"}, false},
	} {
		if got := tt.person.isActor(tt.actor); got != tt.expected {
			t.Errorf("%+v isActor(%+v) = %t", tt.person, tt.actor, got)
		}
	}
}

func TestErrorsOf(t *testing.T) {
	t.Parallel()

	down := &UnavailableError{Gateway: "remote", Err: errors.New("refused for anna@example.org")}
	changed := &UnavailableError{Gateway: "remote", Err: errors.Join(&keys.ConflictError{Reason: "x"}, errors.New("y"))}

	for name, tt := range map[string]struct {
		err      error
		expected Counts
	}{
		"nothing": {nil, Counts{}},
		"blocked": {
			&BlockedError{Blockers: []Blocker{{Code: BlockedByKey, Key: "anna-laptop"}, {Code: BlockedByKey}, {Code: BlockedByRequest}}},
			Counts{"working_key": 2, "open_request": 1},
		},
		"gateways": {
			errors.Join(down, fmt.Errorf("keys: %w", errors.Join(down, changed))),
			Counts{"gateway_unavailable": 2, "changed_meanwhile": 1},
		},
		"the rest": {errors.Join(context.Canceled, fmt.Errorf("people: %w", errors.New("x"))), Counts{"internal": 2}},
	} {
		if got := errorsOf(tt.err); !reflect.DeepEqual(got, tt.expected) {
			t.Errorf("errorsOf(%s) = %v, want %v", name, got, tt.expected)
		}
	}
}
