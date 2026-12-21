package keys

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

var (
	janeTwin = identity.Actor{Name: "jane (guest)", Subject: "sub-jane-guest", Issuer: testIssuer, Email: "Jane@example.org"}
	janeShop = identity.Actor{Name: "jane (shop)", Subject: "sub-jane-shop", Issuer: testIssuer, Email: "jane@example.org"}
)

func janeOwner() identity.Contact {
	return identity.Contact{Kind: identity.ContactPerson, Email: "jane@example.org", Name: "Jane"}
}

func boundJane() identity.Contact {
	o := janeOwner()
	o.Subject, o.Issuer, o.BoundAt = jane.Subject, jane.Issuer, testNow

	return o
}

func createOwned(t *testing.T, s *Service, name string, owner identity.Contact) Key {
	t.Helper()

	in := CreateInput{Name: name, Settings: validSettings()}
	in.Owner = owner

	k, _, err := s.Create(t.Context(), admin1, in)
	if err != nil {
		t.Fatalf("Create(%s): %v", name, err)
	}

	return k
}

func ownersOf(t *testing.T, s *Service, name string) []identity.Contact {
	t.Helper()

	var out []identity.Contact
	for _, obj := range secretsOf(t, s, name) {
		out = append(out, ownerOf(t, obj))
	}

	return out
}

func actionsOf(revs []Revision) []string {
	out := []string{}
	for _, r := range revs {
		out = append(out, string(r.Action)+" "+string(r.Result)+" "+r.Actor)
	}

	return out
}

func TestService_bindOwner(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)
	ctx := t.Context()

	createOwned(t, s, "team-a", janeOwner())

	k, _, err := s.Rotate(ctx, admin1, "team-a", RotateInput{Overlap: 7 * day, Reason: "two generations"})
	if err != nil {
		t.Fatal(err)
	}

	stale := k.ResourceVersion

	k, err = s.Edit(ctx, admin1, "team-a", k.ResourceVersion, EditInput{Purpose: new("new purpose"), Reason: "change"})
	if err != nil {
		t.Fatal(err)
	}

	before := revisionsOf(t, s, "team-a")

	expectError(t, "bind with a stale resource version", s.bindOwner(ctx, "team-a", stale, jane), ErrConflict)
	expectError(t, "bind to another address", s.bindOwner(ctx, "team-a", k.ResourceVersion, outsiderActor()), ErrConflict)
	expect(t, "after refused bindings", []any{ownersOf(t, s, "team-a"), len(revisionsOf(t, s, "team-a"))},
		[]any{[]identity.Contact{janeOwner(), janeOwner()}, len(before)})

	if err := s.bindOwner(ctx, "team-a", k.ResourceVersion, janeTwin); err != nil {
		t.Fatal(err)
	}

	twin := janeOwner()
	twin.Subject, twin.Issuer, twin.BoundAt = janeTwin.Subject, janeTwin.Issuer, testNow
	expect(t, "every generation", ownersOf(t, s, "team-a"), []identity.Contact{twin, twin})

	revs := revisionsOf(t, s, "team-a")
	last := revs[len(revs)-1]
	expect(t, "revision", []any{last.Action, last.Result, last.Actor, last.ActorSubject, *last.Change.Before.Owner, *last.Change.After.Owner, last.Change.After.SignIns},
		[]any{ActionOwnerBound, ResultDone, PortalActor, "", janeOwner(), twin, []SignIn{{Subject: janeTwin.Subject, Issuer: testIssuer, Name: janeTwin.Name}}})

	k, _, err = s.Get(ctx, "team-a")
	if err != nil {
		t.Fatal(err)
	}

	expectError(t, "bind a bound owner", s.bindOwner(ctx, "team-a", k.ResourceVersion, jane), ErrConflict)

	k, _, err = s.Rotate(ctx, admin1, "team-a", RotateInput{Overlap: 0, Reason: "rotation keeps it"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "owner after a rotation", k.Owner, twin)

	group := createOwned(t, s, "team-group", identity.Contact{Kind: identity.ContactGroup, Group: "search"})
	expectError(t, "bind a group", s.bindOwner(ctx, "team-group", group.ResourceVersion, jane), ErrConflict)
	expectError(t, "bind a missing key", s.bindOwner(ctx, "no-key", "1", jane), ErrNotFound)
}

func TestService_markOwnerAmbiguous(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)
	ctx := t.Context()
	pair := []SignIn{{Subject: jane.Subject, Issuer: testIssuer}, {Subject: janeTwin.Subject, Issuer: testIssuer}}

	createOwned(t, s, "jane-key", janeOwner())

	k, _, err := s.Rotate(ctx, admin1, "jane-key", RotateInput{Overlap: 7 * day, Reason: "two generations"})
	if err != nil {
		t.Fatal(err)
	}

	expectError(t, "with a stale resource version", s.markOwnerAmbiguous(ctx, "jane-key", "1", pair), ErrConflict)

	if err := s.markOwnerAmbiguous(ctx, "jane-key", k.ResourceVersion, pair); err != nil {
		t.Fatal(err)
	}

	expect(t, "every generation", ownersOf(t, s, "jane-key"), []identity.Contact{ambiguousJane(), ambiguousJane()})

	k, _, err = s.Get(ctx, "jane-key")
	if err != nil {
		t.Fatal(err)
	}

	expectError(t, "mark an ambiguous owner again", s.markOwnerAmbiguous(ctx, "jane-key", k.ResourceVersion, pair), ErrConflict)
	expectError(t, "bind an ambiguous owner", s.bindOwner(ctx, "jane-key", k.ResourceVersion, jane), ErrConflict)

	in := ambiguousJane()
	_, err = s.Edit(ctx, admin1, "jane-key", k.ResourceVersion, EditInput{Owner: &in, Reason: "set by hand"})
	expectInvalid(t, "an edit that sends ambiguous_since", err)

	if k, err = s.Edit(ctx, admin1, "jane-key", k.ResourceVersion, EditInput{Purpose: new("other"), Reason: "not the owner"}); err != nil {
		t.Fatal(err)
	}

	expect(t, "after an edit of another field", k.Owner, ambiguousJane())

	if k, err = s.Edit(ctx, admin1, "jane-key", k.ResourceVersion, EditInput{Owner: new(janeOwner()), Reason: "checked"}); err != nil {
		t.Fatal(err)
	}

	expect(t, "after an edit of the owner", []any{k.Owner, ownersOf(t, s, "jane-key")}, []any{janeOwner(), []identity.Contact{janeOwner(), janeOwner()}})
}

func outsiderActor() identity.Actor {
	return identity.Actor{Name: "outsider", Subject: "sub-outsider", Issuer: testIssuer, Email: "outsider@example.org"}
}

func TestService_Edit_ownerBinding(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)
	ctx := t.Context()

	k := createOwned(t, s, "team-a", janeOwner())
	if err := s.bindOwner(ctx, "team-a", k.ResourceVersion, jane); err != nil {
		t.Fatal(err)
	}

	k, _, err := s.Get(ctx, "team-a")
	if err != nil {
		t.Fatal(err)
	}

	k, err = s.Edit(ctx, admin1, "team-a", k.ResourceVersion, EditInput{Purpose: new("other"), Reason: "owner left alone"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "owner left alone", k.Owner, boundJane())

	renamed := identity.Contact{Kind: identity.ContactPerson, Email: "JANE@example.org", Name: "Jane Doe"}
	if k, err = s.Edit(ctx, admin1, "team-a", k.ResourceVersion, EditInput{Owner: &renamed, Reason: "new name"}); err != nil {
		t.Fatal(err)
	}

	keptRenamed := renamed
	keptRenamed.Subject, keptRenamed.Issuer, keptRenamed.BoundAt = jane.Subject, jane.Issuer, testNow
	expect(t, "same address", []any{k.Owner, ownersOf(t, s, "team-a")}, []any{keptRenamed, []identity.Contact{keptRenamed}})

	for _, tt := range []struct {
		name  string
		owner identity.Contact
	}{
		{"subject of a person", identity.Contact{Kind: identity.ContactPerson, Email: "jane@example.org", Subject: "sub-other", Issuer: testIssuer}},
		{"issuer of a person", identity.Contact{Kind: identity.ContactPerson, Email: "jane@example.org", Issuer: testIssuer}},
		{"bound time", identity.Contact{Kind: identity.ContactPerson, Email: "jane@example.org", BoundAt: testNow}},
		{"bound time of a group", identity.Contact{Kind: identity.ContactGroup, Group: "search", BoundAt: testNow}},
	} {
		_, err := s.Edit(ctx, admin1, "team-a", k.ResourceVersion, EditInput{Owner: &tt.owner, Reason: "bind by hand"})
		expectInvalid(t, "edit with the "+tt.name, err)

		in := CreateInput{Name: "refused", Settings: validSettings()}
		in.Owner = tt.owner
		_, _, err = s.Create(ctx, admin1, in)
		expectInvalid(t, "create with the "+tt.name, err)
	}

	other := identity.Contact{Kind: identity.ContactPerson, Email: "john@example.org"}
	if k, err = s.Edit(ctx, admin1, "team-a", k.ResourceVersion, EditInput{Owner: &other, Reason: "new owner"}); err != nil {
		t.Fatal(err)
	}

	expect(t, "another address", []any{k.Owner, ownersOf(t, s, "team-a")}, []any{other, []identity.Contact{other}})
	expect(t, "jane after the change", k.Owner.Includes(jane), false)
}

func TestService_UnbindOwner(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)
	ctx := t.Context()

	k := createOwned(t, s, "team-a", janeOwner())

	_, err := s.UnbindOwner(ctx, admin2, "team-a", "", UnbindInput{Reason: "r"})
	expectError(t, "without a resource version", err, ErrPreconditionRequired)

	_, err = s.UnbindOwner(ctx, admin2, "team-a", k.ResourceVersion, UnbindInput{Reason: "r"})
	expectError(t, "an owner not bound", err, ErrConflict)

	if _, _, err = s.Rotate(ctx, admin1, "team-a", RotateInput{Overlap: 7 * day, Reason: "two generations"}); err != nil {
		t.Fatal(err)
	}

	k, _, err = s.Get(ctx, "team-a")
	if err != nil {
		t.Fatal(err)
	}

	if err := s.bindOwner(ctx, "team-a", k.ResourceVersion, jane); err != nil {
		t.Fatal(err)
	}

	_, err = s.UnbindOwner(ctx, admin2, "team-a", k.ResourceVersion, UnbindInput{Reason: "r"})
	expectError(t, "a stale resource version", err, ErrConflict)

	k, _, err = s.Get(ctx, "team-a")
	if err != nil {
		t.Fatal(err)
	}

	_, err = s.UnbindOwner(ctx, admin2, "team-a", k.ResourceVersion, UnbindInput{})
	expectInvalid(t, "without a reason", err)

	_, err = s.UnbindOwner(ctx, admin2, "no-key", "1", UnbindInput{Reason: "r"})
	expectError(t, "a missing key", err, ErrNotFound)

	expect(t, "before unbinding", ownersOf(t, s, "team-a"), []identity.Contact{boundJane(), boundJane()})

	k, err = s.UnbindOwner(ctx, admin2, "team-a", k.ResourceVersion, UnbindInput{Reason: "provider moved"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "after unbinding", []any{k.Owner, ownersOf(t, s, "team-a")}, []any{janeOwner(), []identity.Contact{janeOwner(), janeOwner()}})

	revs := revisionsOf(t, s, "team-a")
	expect(t, "revisions", actionsOf(revs), []string{
		"created done admin1", "owner_unbound refused admin2", "rotated done admin1", "owner_bound done portal",
		"owner_unbound refused admin2", "owner_unbound refused admin2", "owner_unbound done admin2",
	})

	last := revs[len(revs)-1]
	expect(t, "unbound revision", []any{*last.Change.Before.Owner, *last.Change.After.Owner, last.Reason, last.ActorSubject},
		[]any{boundJane(), janeOwner(), "provider moved", admin2.Subject})
}

type signInSource struct {
	mu    sync.Mutex
	list  []identity.SignIn
	err   error
	reads int
}

func (f *signInSource) set(list ...identity.Actor) {
	f.setSince(testNow.Add(-time.Hour), list...)
}

func (f *signInSource) setSince(since time.Time, list ...identity.Actor) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.list = signedIn(since, list...)
}

func signedIn(since time.Time, list ...identity.Actor) []identity.SignIn {
	out := make([]identity.SignIn, 0, len(list))
	for _, a := range list {
		out = append(out, identity.SignIn{Actor: a, Since: since})
	}

	return out
}

func (f *signInSource) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.err = err
}

func (f *signInSource) read(context.Context) ([]identity.SignIn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.reads++

	return slices.Clone(f.list), f.err
}

func (f *signInSource) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.reads
}

func ambiguousOf(t *testing.T, s *Service, name string) bool {
	t.Helper()

	list, err := s.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	i := slices.IndexFunc(list, func(l Key) bool { return l.Name == name })
	if i < 0 {
		t.Fatalf("%s is not listed", name)
	}

	return list[i].Owner.Ambiguous()
}

func ambiguousJane() identity.Contact {
	o := janeOwner()
	o.AmbiguousSince = testNow

	return o
}

func TestCleaner_bindsOwners(t *testing.T) {
	t.Parallel()

	for _, concurrently := range []bool{false, true} {
		name := "one after another"
		if concurrently {
			name = "at once"
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s, _, _ := envService(t)
			src := &signInSource{}
			c := NewCleaner(s, src.read, slog.New(slog.DiscardHandler))

			createKey(t, s, "by-subject")
			createOwned(t, s, "by-group", identity.Contact{Kind: identity.ContactGroup, Group: "search"})
			runTwice(t, c, concurrently)
			expect(t, "sign-ins read without a person owner", src.count(), 0)

			createOwned(t, s, "jane-key", janeOwner())
			src.set(jane, outsiderActor(), identity.Actor{Name: "no address", Subject: "sub-none", Issuer: testIssuer})
			runTwice(t, c, concurrently)

			expect(t, "bound owner", ownersOf(t, s, "jane-key"), []identity.Contact{boundJane()})
			expect(t, "revisions", actionsOf(revisionsOf(t, s, "jane-key")), []string{"created done admin1", "owner_bound done portal"})
			expect(t, "ambiguous", ambiguousOf(t, s, "jane-key"), false)

			reads := src.count()

			runTwice(t, c, concurrently)
			expect(t, "sign-ins read once every key is bound", src.count(), reads)
			expect(t, "revisions after more runs", len(revisionsOf(t, s, "jane-key")), 2)
		})
	}
}

func TestCleaner_ambiguousOwner(t *testing.T) {
	t.Parallel()

	for _, concurrently := range []bool{false, true} {
		name := "one after another"
		if concurrently {
			name = "at once"
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s, _, _ := envService(t)
			src := &signInSource{}
			c := NewCleaner(s, src.read, slog.New(slog.DiscardHandler))

			k := createOwned(t, s, "jane-key", janeOwner())

			src.set(jane, janeTwin, jane)
			runTwice(t, c, concurrently)

			expect(t, "owner", ownersOf(t, s, "jane-key"), []identity.Contact{ambiguousJane()})
			expect(t, "revisions", actionsOf(revisionsOf(t, s, "jane-key")), []string{"created done admin1", "owner_ambiguous done portal"})
			expect(t, "ambiguous", ambiguousOf(t, s, "jane-key"), true)

			revs := revisionsOf(t, s, "jane-key")
			pair := []SignIn{{Subject: jane.Subject, Issuer: testIssuer, Name: jane.Name}, {Subject: janeTwin.Subject, Issuer: testIssuer, Name: janeTwin.Name}}
			expect(t, "recorded sign-ins", []any{revs[1].Change.After.SignIns, *revs[1].Change.Before.Owner, *revs[1].Change.After.Owner},
				[]any{pair, janeOwner(), ambiguousJane()})

			src.set(jane)
			runTwice(t, c, concurrently)
			expect(t, "one sign-in left", []any{ownersOf(t, s, "jane-key"), len(revisionsOf(t, s, "jane-key"))}, []any{[]identity.Contact{ambiguousJane()}, 2})

			src.set(janeTwin, jane)
			runTwice(t, c, concurrently)
			expect(t, "the same pair again", len(revisionsOf(t, s, "jane-key")), 2)

			src.set(jane, janeTwin, janeShop)
			runTwice(t, c, concurrently)
			expect(t, "a third sign-in", actionsOf(revisionsOf(t, s, "jane-key")),
				[]string{"created done admin1", "owner_ambiguous done portal", "owner_ambiguous done portal"})

			k, _, err := s.Get(t.Context(), k.Name)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := s.Edit(t.Context(), admin1, "jane-key", k.ResourceVersion, EditInput{Purpose: new("other"), Reason: "not the owner"}); err != nil {
				t.Fatal(err)
			}

			expect(t, "ambiguous after an edit of another field", ambiguousOf(t, s, "jane-key"), true)

			k, _, err = s.Get(t.Context(), k.Name)
			if err != nil {
				t.Fatal(err)
			}

			named := janeOwner()
			named.Name = "Jane Doe"

			if _, err := s.Edit(t.Context(), admin1, "jane-key", k.ResourceVersion, EditInput{Owner: &named, Reason: "checked the owner"}); err != nil {
				t.Fatal(err)
			}

			expect(t, "ambiguous after an edit of the owner", []any{ambiguousOf(t, s, "jane-key"), ownersOf(t, s, "jane-key")},
				[]any{false, []identity.Contact{named}})

			src.set(jane, janeTwin)
			runTwice(t, c, concurrently)
			expect(t, "sessions from before the edit", []any{countRevisions(revisionsOf(t, s, "jane-key"), ActionOwnerAmbiguous), ambiguousOf(t, s, "jane-key")},
				[]any{2, false})

			src.setSince(testNow.Add(time.Second), jane, janeTwin)
			runTwice(t, c, concurrently)
			expect(t, "the first pair after the edit", []any{countRevisions(revisionsOf(t, s, "jane-key"), ActionOwnerAmbiguous), ambiguousOf(t, s, "jane-key")},
				[]any{3, true})

			if k, _, err = s.Get(t.Context(), k.Name); err != nil {
				t.Fatal(err)
			}

			if _, err := s.Edit(t.Context(), admin1, "jane-key", k.ResourceVersion, EditInput{Owner: new(janeOwner()), Reason: "checked again"}); err != nil {
				t.Fatal(err)
			}

			src.setSince(testNow.Add(time.Second), jane)
			runTwice(t, c, concurrently)

			bound := janeOwner()
			bound.Subject, bound.Issuer, bound.BoundAt = jane.Subject, jane.Issuer, testNow
			expect(t, "bound after the edit", ownersOf(t, s, "jane-key"), []identity.Contact{bound})
		})
	}
}

func TestCleaner_signInsUnavailable(t *testing.T) {
	t.Parallel()

	s, _, clk := envService(t)
	src := &signInSource{}
	src.fail(errors.New("database down"))

	c := NewCleaner(s, src.read, slog.New(slog.DiscardHandler))
	createOwned(t, s, "jane-key", janeOwner())
	createOwned(t, s, "john-key", identity.Contact{Kind: identity.ContactPerson, Email: "john@example.org"})
	clk.Set(validSettings().Expires.Add(time.Minute))

	if err := c.RunOnce(t.Context()); err == nil {
		t.Fatal("RunOnce = nil, want the error of the sign-ins")
	}

	expect(t, "reads", src.count(), 1)
	expect(t, "expired marked all the same", []any{
		countRevisions(revisionsOf(t, s, "jane-key"), ActionExpired), countRevisions(revisionsOf(t, s, "john-key"), ActionExpired),
	}, []any{1, 1})
}

func TestCleaner_eachGateway(t *testing.T) {
	t.Parallel()

	src := &signInSource{}
	src.set(jane)

	for _, gateway := range []string{"default", "remote"} {
		s, _, _ := envService(t)
		createOwned(t, s, "jane-key", janeOwner())

		if err := NewCleaner(s, src.read, slog.New(slog.DiscardHandler)).RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}

		expect(t, gateway, ownersOf(t, s, "jane-key"), []identity.Contact{boundJane()})
	}
}

func TestCleaner_bindsOnlySessionsAfterTheOwnerChanged(t *testing.T) {
	t.Parallel()

	s, _, clk := envService(t)
	src := &signInSource{}
	c := NewCleaner(s, src.read, slog.New(slog.DiscardHandler))

	createOwned(t, s, "jane-key", janeOwner())
	src.set(jane)

	if err := c.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	k, _, err := s.Get(t.Context(), "jane-key")
	if err != nil {
		t.Fatal(err)
	}

	clk.Add(time.Hour)

	if _, err := s.UnbindOwner(t.Context(), admin2, "jane-key", k.ResourceVersion, UnbindInput{Reason: "provider moved"}); err != nil {
		t.Fatal(err)
	}

	unbound := clk.Now()

	for _, since := range []time.Time{testNow, unbound, unbound.Add(999 * time.Millisecond)} {
		src.setSince(since, jane)

		if err := c.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}

		expect(t, "owner with a session from "+since.Format(time.RFC3339Nano), ownersOf(t, s, "jane-key"), []identity.Contact{janeOwner()})
	}

	src.setSince(unbound.Add(time.Second), janeTwin)

	if err := c.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	rebound := janeOwner()
	rebound.Subject, rebound.Issuer, rebound.BoundAt = janeTwin.Subject, janeTwin.Issuer, unbound
	expect(t, "owner with a session after the unbinding", ownersOf(t, s, "jane-key"), []identity.Contact{rebound})
}

func TestCleaner_withoutSignIns(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)
	createOwned(t, s, "jane-key", janeOwner())

	if err := NewCleaner(s, nil, slog.New(slog.DiscardHandler)).RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	expect(t, "owner", ownersOf(t, s, "jane-key"), []identity.Contact{janeOwner()})
	expect(t, "revisions", actionsOf(revisionsOf(t, s, "jane-key")), []string{"created done admin1"})
}

func TestCleaner_signInsWithoutIssuer(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)
	createOwned(t, s, "jane-key", janeOwner())

	src := &signInSource{}
	noIssuer := jane
	noIssuer.Issuer = ""
	src.set(noIssuer)

	if err := NewCleaner(s, src.read, slog.New(slog.DiscardHandler)).RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	expect(t, "owner", ownersOf(t, s, "jane-key"), []identity.Contact{janeOwner()})
}
