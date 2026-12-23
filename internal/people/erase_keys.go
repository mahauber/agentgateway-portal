package people

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
)

const minIDInText = 8

func works(k keys.Key, now time.Time) bool {
	if k.Ended != "" {
		return false
	}

	return k.Expires.IsZero() || k.Expires.After(now) ||
		slices.ContainsFunc(k.Generations, func(g keys.Generation) bool { return g.Expires.IsZero() || g.Expires.After(now) })
}

func (e *erasure) text(s string) string {
	d := e.doc

	s = identity.EmailPattern.ReplaceAllStringFunc(s, func(email string) string {
		if d.person.hasEmail(email) && !containsFold(d.contested, email) && !e.unknown.hasEmail(email) {
			return removed
		}

		return email
	})

	for _, id := range e.idsInText() {
		s = replaceWhole(s, id)
	}

	return s
}

func (e *erasure) idsInText() []string {
	return slices.Concat(
		without(e.person().JournalIDs, func(id string) bool {
			return len([]rune(id)) < minIDInText || slices.Contains(e.unknown.JournalIDs, id)
		}),
		without(e.person().subjects(), func(id string) bool {
			return len([]rune(id)) < minIDInText || slices.Contains(e.unknown.subjects(), id)
		}),
	)
}

func replaceWhole(s, id string) string {
	text, word := []rune(s), []rune(id)

	var b strings.Builder

	for at := 0; at < len(text); {
		if end := at + len(word); hasPrefix(text[at:], word) && (at == 0 || !joins(text, at-1, -1)) && (end == len(text) || !joins(text, end, 1)) {
			b.WriteString(removed)

			at = end

			continue
		}

		b.WriteRune(text[at])

		at++
	}

	return b.String()
}

func joins(text []rune, at, step int) bool {
	r := text[at]
	if inWord(r) || strings.ContainsRune("-_@", r) {
		return true
	}

	next := at + step

	return strings.ContainsRune(".:/|", r) && next >= 0 && next < len(text) && (inWord(text[next]) || unicode.IsPunct(text[next]))
}

func (e *erasure) isShared(c identity.Contact) bool {
	d := e.doc
	if c.Ambiguous() {
		return d.person.hasEmail(c.Email)
	}

	return d.person.owns(c) && !d.owned(c) || d.person.reachesGroup(c) && !d.reachesGroup(c)
}

func (e *erasure) contact(c identity.Contact) identity.Contact {
	switch {
	case e.doc.owned(c):
		return identity.Contact{Kind: identity.ContactSubject, Subject: ErasedPerson}
	case e.doc.reachesGroup(c):
		c.Email = ""
	}

	return c
}

func (e *erasure) state(st *keys.State) *keys.State {
	if st == nil {
		return nil
	}

	out := *st
	out.Purpose = e.text(st.Purpose)

	if st.Owner != nil {
		out.Owner = new(e.contact(*st.Owner))
	}

	if st.SignIns != nil {
		out.SignIns = slices.Clone(st.SignIns)

		for i, in := range out.SignIns {
			if e.person().signedIn(in.Subject, in.Issuer) {
				out.SignIns[i].Subject, out.SignIns[i].Name = ErasedPerson, ""
			}
		}
	}

	return &out
}

func (e *erasure) revision(r keys.Revision) keys.Revision {
	r.Reason, r.Message = e.text(r.Reason), e.text(r.Message)
	r.Change = keys.Change{Before: e.state(r.Change.Before), After: e.state(r.Change.After)}

	if e.actions == ReplaceActions && e.person().signedIn(r.ActorSubject, r.ActorIssuer) {
		r.Actor, r.ActorSubject = ErasedPerson, ErasedPerson
	}

	return r
}

func (e *erasure) issued(revs []keys.Revision) map[string]map[int]bool {
	out := map[string]map[int]bool{}

	for _, r := range revs {
		if r.Result != keys.ResultDone || !e.person().signedIn(r.ActorSubject, r.ActorIssuer) && r.ActorSubject != ErasedPerson {
			continue
		}

		generation := 0

		switch {
		case r.Action == keys.ActionCreated:
			generation = 1
		case r.Action == keys.ActionRotated && r.Change.After != nil:
			generation = r.Change.After.Generation
		default:
			continue
		}

		if out[r.Key] == nil {
			out[r.Key] = map[int]bool{}
		}

		out[r.Key][generation] = true
	}

	return out
}

func (e *erasure) secrets(ctx context.Context, clusters []cluster) error {
	var errs []error

	for i, c := range clusters {
		e.left.add(leftUnreadable, c.UnreadableSecrets+c.UnreadableRevisions)

		working := map[string]bool{}

		for _, k := range c.Keys {
			working[k.Name] = working[k.Name] || works(k, e.s.now())
			e.countLeftKey(k)
		}

		issued := e.issued(c.Revisions)

		for _, h := range c.Secrets {
			next := e.secret(h, working[h.Key], issued[h.Key][h.Generation])
			if next.People == h.People {
				continue
			}

			if err := e.replace(ctx, countKeys, func(ctx context.Context) error { return e.s.gateways[i].Keys.ReplacePeople(ctx, next) }); err != nil {
				errs = append(errs, &UnavailableError{Gateway: c.gateway, Err: err})
			}
		}
	}

	return errors.Join(errs...)
}

func (e *erasure) countLeftKey(k keys.Key) {
	switch {
	case e.isShared(k.Owner):
		e.left.add(leftSharedAddress, 1)
	case e.doc.owned(k.Owner) && works(k, e.s.now()):
		e.left.add(leftWorkingKeys, 1)
	case !k.Managed && (e.doc.owned(k.Owner) || e.doc.reachesGroup(k.Owner)):
		e.left.add(leftForeignKeys, 1)
	}
}

func (e *erasure) secret(h keys.HeldSecret, working, issued bool) keys.HeldSecret {
	if !working || !e.doc.owned(h.People.Owner) {
		h.People.Owner = e.contact(h.People.Owner)
	}

	h.People.Reason, h.People.Purpose = e.text(h.People.Reason), e.text(h.People.Purpose)

	if issued && e.actions == ReplaceActions {
		h.People.CreatedBy = ErasedPerson
	}

	return h
}

func (e *erasure) revisions(ctx context.Context, clusters []cluster) error {
	var errs []error

	for i, c := range clusters {
		for _, r := range c.Revisions {
			e.countLeftRevision(r)

			next := e.revision(r)
			if reflect.DeepEqual(next, r) {
				continue
			}

			if err := e.replace(ctx, countKeyActions, func(ctx context.Context) error { return e.s.gateways[i].Keys.ReplaceRevision(ctx, next) }); err != nil {
				errs = append(errs, &UnavailableError{Gateway: c.gateway, Err: err})
			}
		}
	}

	return errors.Join(errs...)
}

func (e *erasure) countLeftRevision(r keys.Revision) {
	if e.actions == KeepActions && e.person().signedIn(r.ActorSubject, r.ActorIssuer) {
		e.left.add(leftOwnActions, 1)
	}

	if slices.ContainsFunc(statesOf(r), func(st keys.State) bool { return st.Owner != nil && e.isShared(*st.Owner) }) {
		e.left.add(leftSharedAddress, 1)
	}
}

func (e *erasure) replace(ctx context.Context, what string, write func(context.Context) error) error {
	if !e.dry {
		if err := write(ctx); err != nil {
			return err
		}

		if _, err := e.change(ctx, what, one); err != nil {
			return err
		}

		return nil
	}

	e.counts.add(what, 1)

	return nil
}

func (c Counts) add(what string, n int) {
	if n > 0 {
		c[what] += int64(n)
	}
}

func (e *erasure) readAmounts(ctx context.Context) error {
	for _, g := range e.s.budgets {
		name := g.Usage.Settings().Gateway

		st, err := g.Amounts.Load(ctx)
		if err != nil {
			return &UnavailableError{Gateway: name, Err: err}
		}

		if st.Invalid != nil || st.DefaultsInvalid != nil {
			e.left.add(leftUnreadable, 1)
		}

		for _, a := range slices.Concat(st.Portal, st.Defaults) {
			if e.doc.names(name, budgets.TargetBudget, a.Descriptor, a.Values) {
				e.left.add(leftAmounts, 1)
			}
		}
	}

	return nil
}
