package identity

import (
	"reflect"
	"testing"
)

func TestEmailPattern(t *testing.T) {
	t.Parallel()

	for text, expected := range map[string][]string{
		"ask anna.berg+x@example.org.":           {"anna.berg+x@example.org"},
		"<ann@x.org>, (bob@x.org); \"cy@x.org\"": {"ann@x.org", "bob@x.org", "cy@x.org"},
		"o'brien@x.org and d'a'b.c'd-e@x.org":    {"o'brien@x.org", "d'a'b.c'd-e@x.org"},
		"'anna@x.org' and owner='bob@x.org'":     {"anna@x.org", "bob@x.org"},
		"'o'brien@x.org'":                        {"o'brien@x.org"},
		"it's anna@x.org's desk":                 {"anna@x.org"},
		"ann@x.org'bob@x.org":                    {"ann@x.org", "bob@x.org"},
		"ü'öz@müller.example":                    {"ü'öz@müller.example"},
		"CC-1 @ 12:00, @team, a@":                nil,
	} {
		if got := EmailPattern.FindAllString(text, -1); !reflect.DeepEqual(got, expected) {
			t.Errorf("addresses in %q = %q, want %q", text, got, expected)
		}
	}
}
