package keys

import (
	"regexp"
	"strings"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

const removedText = "[removed]"

var emailPattern = regexp.MustCompile(`[^\s@<>()\[\]{}"',;:]+@[^\s@<>()\[\]{}"',;:]*[\p{L}\p{N}]`)

func (r Revision) withoutPeople() Revision {
	text := textWithout(r.subjects())

	if r.ActorSubject != "" || (r.Actor != SystemActor && r.Actor != PortalActor) {
		r.Actor, r.ActorSubject, r.ActorIssuer = "", "", ""
	}

	r.Change = Change{Before: r.Change.Before.withoutPeople(text), After: r.Change.After.withoutPeople(text)}
	r.Reason, r.Message = text(r.Reason), text(r.Message)

	return r
}

func (r Revision) subjects() []string {
	out := []string{r.ActorSubject}

	for _, st := range []*State{r.Change.Before, r.Change.After} {
		if st == nil {
			continue
		}

		if st.Owner != nil {
			out = append(out, st.Owner.Subject)
		}

		for _, in := range st.SignIns {
			out = append(out, in.Subject)
		}
	}

	return out
}

func (st *State) withoutPeople(text func(string) string) *State {
	if st == nil {
		return nil
	}

	out := *st
	out.Purpose, out.SignIns = text(st.Purpose), nil

	if st.Owner != nil && st.Owner.Kind != identity.ContactGroup {
		out.Owner = nil
	}

	return &out
}

func textWithout(subjects []string) func(string) string {
	var pairs []string

	for _, s := range subjects {
		if s != "" {
			pairs = append(pairs, s, removedText)
		}
	}

	ids := strings.NewReplacer(pairs...)

	return func(s string) string { return ids.Replace(emailPattern.ReplaceAllString(s, removedText)) }
}
