package keys

import (
	"maps"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

func metadataService(t *testing.T, c client.Client, ns string, names ...string) *Service {
	t.Helper()

	s, err := New(c, c, Options{
		Namespace: ns, MaxMonthlyBudget: 500 * money.PerEuro, MetadataNames: names, Now: func() time.Time { return testNow },
	})
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func ownerOf(t *testing.T, obj corev1.Secret) identity.Contact {
	t.Helper()

	return decodeOwner(obj.Annotations[AnnotationOwner])
}

func tagsOf(t *testing.T, obj corev1.Secret) map[string]string {
	t.Helper()

	e, err := decodeEntry(obj.Data[obj.Labels[LabelName]])
	if err != nil {
		t.Fatal(err)
	}

	return e.Metadata.Tags
}

func TestService_Create_ownerAndMetadata(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	s := metadataService(t, c, ns, "project", "environment")
	ctx := t.Context()
	group := identity.Contact{Kind: identity.ContactGroup, Group: "/platform/search-team", Email: "search-team@example.org", Name: "Search team"}
	jane := identity.Actor{Name: "jane", Subject: "sub-jane", Issuer: testIssuer, Email: "jane@example.org"}

	in := CreateInput{Name: "by-subject", Settings: validSettings()}
	in.Metadata = map[string]string{"project": "search", "environment": "prod"}

	k, _, err := s.Create(ctx, admin1, in)
	if err != nil {
		t.Fatal(err)
	}

	creator := identity.Contact{Kind: identity.ContactSubject, Subject: "sub-admin1", Issuer: testIssuer, Name: "admin1"}
	expect(t, "key", []any{k.Owner, k.Metadata}, []any{creator, in.Metadata})

	obj := secretsOf(t, s, "by-subject")[0]
	expect(t, "secret", []any{ownerOf(t, obj), tagsOf(t, obj)}, []any{creator, in.Metadata})

	rev := revisionsOf(t, s, "by-subject")[0]
	expect(t, "revision", []any{*rev.Change.After.Owner, rev.Change.After.Metadata}, []any{creator, in.Metadata})

	in = CreateInput{Name: "by-email", Settings: validSettings()}
	if k, _, err = s.Create(ctx, jane, in); err != nil {
		t.Fatal(err)
	}

	expect(t, "owner from the e-mail address", k.Owner, identity.Contact{Kind: identity.ContactPerson, Email: "jane@example.org", Name: "jane"})
	expect(t, "no metadata", []any{len(k.Metadata), tagsOf(t, secretsOf(t, s, "by-email")[0]) == nil}, []any{0, true})

	in = CreateInput{Name: "for-a-group", Settings: validSettings()}
	in.Owner = group

	if k, _, err = s.Create(ctx, admin1, in); err != nil {
		t.Fatal(err)
	}

	expect(t, "group owner", []any{k.Owner, ownerOf(t, secretsOf(t, s, "for-a-group")[0])}, []any{group, group})

	in = CreateInput{Name: "for-a-subject", Settings: validSettings()}
	in.Owner = identity.Contact{Kind: identity.ContactSubject, Subject: "sub-jane"}

	if k, _, err = s.Create(ctx, admin1, in); err != nil {
		t.Fatal(err)
	}

	expect(t, "subject owner with the creator's issuer", k.Owner, identity.Contact{Kind: identity.ContactSubject, Subject: "sub-jane", Issuer: testIssuer})

	for _, tt := range []struct {
		name   string
		change func(*CreateInput)
	}{
		{name: "metadata not allowed", change: func(in *CreateInput) { in.Metadata = map[string]string{"team": "a"} }},
		{name: "empty value", change: func(in *CreateInput) { in.Metadata = map[string]string{"project": ""} }},
		{name: "owner without address", change: func(in *CreateInput) { in.Owner = identity.Contact{Kind: identity.ContactPerson} }},
		{name: "group by e-mail address only", change: func(in *CreateInput) {
			in.Owner = identity.Contact{Kind: identity.ContactGroup, Email: "search-team@example.org"}
		}},
	} {
		in := CreateInput{Name: "refused", Settings: validSettings()}
		tt.change(&in)

		_, _, err := s.Create(ctx, admin1, in)
		expectInvalid(t, tt.name, err)
	}
}

func TestService_Edit_ownerAndMetadata(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	s := metadataService(t, c, ns, "project", "team")
	ctx := t.Context()

	in := CreateInput{Name: "team-a", Settings: validSettings()}
	in.Metadata = map[string]string{"project": "search", "team": "a"}

	if _, _, err := s.Create(ctx, admin1, in); err != nil {
		t.Fatal(err)
	}

	k, _, err := s.Rotate(ctx, admin1, "team-a", RotateInput{Overlap: 7 * day, Reason: "two generations"})
	if err != nil {
		t.Fatal(err)
	}

	legacy := identity.Contact{Kind: identity.ContactGroup, Email: "search-team@example.org"}
	_, err = s.Edit(ctx, admin2, "team-a", k.ResourceVersion, EditInput{Owner: &legacy, Reason: "group by address"})
	expectInvalid(t, "a new group owner without group", err)

	group := identity.Contact{Kind: identity.ContactGroup, Group: "Search Team"}

	k, err = s.Edit(ctx, admin2, "team-a", k.ResourceVersion, EditInput{
		Owner: &group, Metadata: map[string]string{"project": "search-relaunch"}, Reason: "new project",
	})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "edited key", []any{k.Owner, k.Metadata}, []any{group, map[string]string{"project": "search-relaunch"}})

	for _, obj := range secretsOf(t, s, "team-a") {
		expect(t, obj.Name, []any{ownerOf(t, obj), tagsOf(t, obj)}, []any{group, map[string]string{"project": "search-relaunch"}})
	}

	revs := revisionsOf(t, s, "team-a")
	last := revs[len(revs)-1]
	expect(t, "revision", []any{last.Change.Before.Owner.Kind, last.Change.Before.Metadata["team"], *last.Change.After.Owner, last.Change.After.Metadata},
		[]any{identity.ContactSubject, "a", group, map[string]string{"project": "search-relaunch"}})

	narrower := metadataService(t, c, ns, "team")

	k, err = narrower.Edit(ctx, admin1, "team-a", k.ResourceVersion, EditInput{Purpose: new("still project"), Reason: "keeps a pair no longer offered"})
	if err != nil {
		t.Fatal(err)
	}

	_, err = narrower.Edit(ctx, admin1, "team-a", k.ResourceVersion, EditInput{Metadata: map[string]string{"project": "other"}, Reason: "changes it"})
	expectInvalid(t, "a changed pair no longer offered", err)

	_, err = narrower.Edit(ctx, admin1, "team-a", k.ResourceVersion, EditInput{Owner: &identity.Contact{}, Reason: "nobody"})
	expectInvalid(t, "an empty owner", err)

	k, err = narrower.Edit(ctx, admin1, "team-a", k.ResourceVersion, EditInput{Metadata: map[string]string{}, Reason: "no metadata"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "metadata removed", []any{len(k.Metadata), tagsOf(t, secretsOf(t, s, "team-a")[0]) == nil}, []any{0, true})
}

var creatorAdmin1 = identity.Contact{Kind: identity.ContactSubject, Subject: "sub-admin1", Issuer: testIssuer, Name: "admin1"}

func keysWithoutOwners(t *testing.T, names ...string) (*Service, client.Client) {
	t.Helper()

	s, c, _ := envService(t)
	ctx := t.Context()

	for _, name := range names {
		createKey(t, s, name)

		var list corev1.SecretList
		if err := c.List(ctx, &list, client.InNamespace(s.opts.Namespace), client.MatchingLabels{LabelName: name}); err != nil {
			t.Fatal(err)
		}

		for _, obj := range list.Items {
			delete(obj.Annotations, AnnotationOwner)

			if err := c.Update(ctx, &obj); err != nil {
				t.Fatal(err)
			}
		}
	}

	return s, c
}

func TestService_ownerOfOldKeys_read(t *testing.T) {
	t.Parallel()

	s, _ := keysWithoutOwners(t, "listed", "revoked")
	ctx := t.Context()

	list, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "listed without owners", list[0].Owner.IsZero(), true)

	if err := s.WithOwners(ctx, list); err != nil {
		t.Fatal(err)
	}

	for _, k := range list {
		expect(t, k.Name+" owner from its created revision", k.Owner, creatorAdmin1)
	}

	k, _, err := s.Get(ctx, "listed")
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "Get gives the creator", k.Owner, creatorAdmin1)

	if err := s.Revoke(ctx, admin1, "revoked", RevokeInput{Reason: "done", ConfirmName: "revoked"}); err != nil {
		t.Fatal(err)
	}

	ended, _, err := s.GetEnded(ctx, "revoked", false)
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "revoked key", ended.Owner, creatorAdmin1)
}

func TestService_ownerOfOldKeys_write(t *testing.T) {
	t.Parallel()

	s, _ := keysWithoutOwners(t, "edited", "rotated")
	ctx := t.Context()

	k, _, err := s.Get(ctx, "edited")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.Edit(ctx, admin2, "edited", k.ResourceVersion, EditInput{Purpose: new("new purpose"), Reason: "first edit"}); err != nil {
		t.Fatal(err)
	}

	expect(t, "stored at the first edit", ownerOf(t, secretsOf(t, s, "edited")[0]), creatorAdmin1)

	revs := revisionsOf(t, s, "edited")
	last := revs[len(revs)-1]
	expect(t, "edit revision", []any{last.Change.Before.Owner == nil, *last.Change.After.Owner}, []any{true, creatorAdmin1})

	if _, _, err := s.Rotate(ctx, admin2, "rotated", RotateInput{Overlap: day, Reason: "rotation"}); err != nil {
		t.Fatal(err)
	}

	for _, obj := range secretsOf(t, s, "rotated") {
		want := identity.Contact{}
		if obj.Labels[LabelGeneration] == "2" {
			want = creatorAdmin1
		}

		expect(t, obj.Name+" owner", ownerOf(t, obj), want)
	}
}

func TestEndedKey_ownerOfLegacyRevisions(t *testing.T) {
	t.Parallel()

	s := unitService(t, Options{})
	at := testNow.Add(-time.Hour)
	after := stateOf(validSettings())

	k := s.endedKey("old", []Revision{
		{Key: "old", Number: 1, Time: at, Actor: "admin1", Action: ActionCreated, Result: ResultDone, Change: Change{After: after}},
	})
	expect(t, "creator without a subject", k.Owner.IsZero(), true)

	stored := identity.Contact{Kind: identity.ContactGroup, Email: "team@example.org"}
	withOwner := *after
	withOwner.Owner, withOwner.Metadata = &stored, map[string]string{"project": "search"}

	k = s.endedKey("new", []Revision{
		{Key: "new", Number: 1, Time: at, Actor: "admin1", ActorSubject: "sub-admin1", Action: ActionCreated, Result: ResultDone, Change: Change{After: &withOwner}},
	})
	expect(t, "stored owner", []any{k.Owner, maps.Clone(k.Metadata)}, []any{stored, map[string]string{"project": "search"}})
}

func TestService_Edit_groupOwnerFromBeforeTheFieldGroup(t *testing.T) {
	t.Parallel()

	s, c, _ := envService(t)
	ctx := t.Context()
	legacy := identity.Contact{Kind: identity.ContactGroup, Email: "search-team@example.org", Name: "Search team"}

	createKey(t, s, "legacy-group")

	var list corev1.SecretList
	if err := c.List(ctx, &list, client.InNamespace(s.opts.Namespace), client.MatchingLabels{LabelName: "legacy-group"}); err != nil {
		t.Fatal(err)
	}

	for _, obj := range list.Items {
		obj.Annotations[AnnotationOwner] = `{"kind":"group","email":"search-team@example.org","name":"Search team"}`

		if err := c.Update(ctx, &obj); err != nil {
			t.Fatal(err)
		}
	}

	k, _, err := s.Get(ctx, "legacy-group")
	if err != nil {
		t.Fatal(err)
	}

	member := identity.Actor{Subject: "sub-x", Issuer: testIssuer, Groups: []string{"Search-Team@example.org"}}
	expect(t, "read", []any{k.Owner, k.Owner.Includes(member)}, []any{legacy, true})

	k, err = s.Edit(ctx, admin1, "legacy-group", k.ResourceVersion, EditInput{Purpose: new("other purpose"), Reason: "keeps its owner"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "an edit that keeps the owner", []any{k.Owner, ownerOf(t, secretsOf(t, s, "legacy-group")[0])}, []any{legacy, legacy})

	named := identity.Contact{Kind: identity.ContactGroup, Group: "search-team@example.org", Email: "search-team@example.org", Name: "Search team"}

	k, err = s.Edit(ctx, admin1, "legacy-group", k.ResourceVersion, EditInput{Owner: &named, Reason: "now with its group"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "an edit that names the group", []any{k.Owner, k.Owner.Includes(member)}, []any{named, true})
}
