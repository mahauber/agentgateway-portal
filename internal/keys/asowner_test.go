package keys

import (
	"errors"
	"strings"
	"testing"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

var (
	member   = identity.Actor{Name: "member", Subject: "sub-member", Issuer: testIssuer, Email: "member@example.org", Groups: []string{"search-team"}}
	jane     = identity.Actor{Name: "jane", Subject: "sub-jane", Issuer: testIssuer, Email: "Jane@Example.org"}
	outsider = identity.Actor{Name: "outsider", Subject: "sub-outsider", Issuer: testIssuer, Email: "outsider@example.org", Groups: []string{"other-team"}}
)

func ownerService(t *testing.T) (*Service, *clock) {
	t.Helper()

	c, ns := env.Client(t)
	clk := &clock{t: testNow}

	s, err := New(c, c, Options{Namespace: ns, MaxMonthlyBudget: 500 * money.PerUnit, AlertChannels: []string{"team", "billing"}, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}

	return s, clk
}

func ownedKey(t *testing.T, s *Service, name string, owner identity.Contact) Key {
	t.Helper()

	in := CreateInput{Name: name, Settings: validSettings()}
	in.Owner = owner
	in.Alerts = Alerts{Channel: "team", BudgetThresholds: []int{50, 90}}

	k, _, err := s.Create(t.Context(), admin1, in)
	if err != nil {
		t.Fatal(err)
	}

	return k
}

func ownerActions(t *testing.T, s *Service, actor identity.Actor, name, rv string) map[string]error {
	t.Helper()

	ctx := t.Context()
	_, _, rotate := s.Rotate(ctx, actor, name, RotateInput{Overlap: day, Reason: "r", AsOwner: true})
	_, previous := s.RevokePrevious(ctx, actor, name, rv, RevokePreviousInput{Reason: "r", AsOwner: true})
	_, noMatch := s.RevokePrevious(ctx, actor, name, "", RevokePreviousInput{Reason: "r", AsOwner: true})
	_, edit := s.Edit(ctx, actor, name, rv, EditInput{Alerts: &Alerts{}, Reason: "r", AsOwner: true})
	_, editNoMatch := s.Edit(ctx, actor, name, "", EditInput{Alerts: &Alerts{}, Reason: "r", AsOwner: true})
	revoke := s.Revoke(ctx, actor, name, RevokeInput{Reason: "r", ConfirmName: name, AsOwner: true})

	return map[string]error{
		"rotate": rotate, "revoke previous": previous, "revoke previous without If-Match": noMatch,
		"edit": edit, "edit without If-Match": editNoMatch, "revoke": revoke,
	}
}

func TestService_asOwner_notOwned(t *testing.T) {
	t.Parallel()

	s, _ := ownerService(t)
	group := identity.Contact{Kind: identity.ContactGroup, Group: "search-team", Name: "Search team"}
	k := ownedKey(t, s, "team-key", group)
	formerMember := member
	formerMember.Groups = nil
	otherSpelling := member
	otherSpelling.Name, otherSpelling.Groups = "other spelling", []string{"/search-team", "Search-Team"}

	for _, actor := range []identity.Actor{outsider, formerMember, otherSpelling, jane, {Name: "nobody"}} {
		for action, err := range ownerActions(t, s, actor, "team-key", k.ResourceVersion) {
			expectError(t, actor.Name+" "+action, err, ErrNotFound)
		}
	}

	expect(t, "revisions", len(revisionsOf(t, s, "team-key")), 1)
	expect(t, "secrets", len(secretsOf(t, s, "team-key")), 1)

	for action, err := range ownerActions(t, s, member, "no-such-key", k.ResourceVersion) {
		expectError(t, "missing key "+action, err, ErrNotFound)
	}
}

func TestService_asOwner_group(t *testing.T) {
	t.Parallel()

	s, _ := ownerService(t)
	ctx := t.Context()
	ownedKey(t, s, "team-key", identity.Contact{Kind: identity.ContactGroup, Group: "search-team", Name: "Search team"})

	k, value, err := s.Rotate(ctx, member, "team-key", RotateInput{Overlap: day, Reason: "leaked laptop", AsOwner: true})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "rotated", []any{value.Reveal() != "", generationsOf(k)},
		[]any{true, []string{gen(1, testNow.Add(day)), gen(2, testNow.AddDate(0, 3, 0))}})

	k, err = s.RevokePrevious(ctx, member, "team-key", k.ResourceVersion, RevokePreviousInput{Reason: "handed out", AsOwner: true})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "previous revoked", generationsOf(k), []string{gen(1, testNow), gen(2, testNow.AddDate(0, 3, 0))})

	k, err = s.Edit(ctx, member, "team-key", k.ResourceVersion, EditInput{Alerts: &Alerts{Channel: "billing"}, Reason: "to billing", AsOwner: true})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "alerts keep the thresholds", k.Alerts, Alerts{Channel: "billing", BudgetThresholds: []int{50, 90}})

	for _, tt := range []struct {
		name string
		in   EditInput
	}{
		{"budget", EditInput{Alerts: &Alerts{Channel: "team"}, MonthlyBudget: new(400 * money.PerUnit), Reason: "r", AsOwner: true}},
		{"thresholds", EditInput{Alerts: &Alerts{Channel: "team", BudgetThresholds: []int{10}}, Reason: "r", AsOwner: true}},
		{"owner", EditInput{Alerts: &Alerts{Channel: "team"}, Owner: &identity.Contact{Kind: identity.ContactPerson, Email: "member@example.org"}, Reason: "r", AsOwner: true}},
		{"expiry", EditInput{Expires: new(testNow.AddDate(0, 6, 0)), Reason: "r", AsOwner: true}},
		{"rotation interval", EditInput{RotationInterval: new(30 * day), Reason: "r", AsOwner: true}},
		{"metadata", EditInput{Metadata: map[string]string{}, Reason: "r", AsOwner: true}},
		{"a channel not offered", EditInput{Alerts: &Alerts{Channel: "admins"}, Reason: "r", AsOwner: true}},
		{"no reason", EditInput{Alerts: &Alerts{Channel: "team"}, AsOwner: true}},
	} {
		_, err := s.Edit(ctx, member, "team-key", k.ResourceVersion, tt.in)
		expectInvalid(t, tt.name, err)
	}

	k, err = s.Edit(ctx, member, "team-key", k.ResourceVersion, EditInput{Alerts: &Alerts{}, Reason: "quiet", AsOwner: true})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "alerts stopped", k.Alerts.IsZero(), true)

	_, err = s.Edit(ctx, member, "team-key", "1", EditInput{Alerts: &Alerts{Channel: "team"}, Reason: "stale", AsOwner: true})
	expectError(t, "a stale resource version", err, ErrConflict)

	if err := s.Revoke(ctx, member, "team-key", RevokeInput{Reason: "project ended", ConfirmName: "team-key", AsOwner: true}); err != nil {
		t.Fatal(err)
	}

	expect(t, "secrets after the revocation", len(secretsOf(t, s, "team-key")), 0)

	var done []string

	for _, r := range revisionsOf(t, s, "team-key") {
		if r.Result != ResultDone {
			continue
		}

		done = append(done, string(r.Action)+" by "+r.Actor+" "+r.ActorSubject+" "+r.ActorIssuer+" as "+string(r.ActorRole))
	}

	expect(t, "done revisions", done, []string{
		"created by admin1 sub-admin1 " + testIssuer + " as admin",
		"rotated by member sub-member " + testIssuer + " as owner",
		"previous_revoked by member sub-member " + testIssuer + " as owner",
		"updated by member sub-member " + testIssuer + " as owner",
		"updated by member sub-member " + testIssuer + " as owner",
		"revoked by member sub-member " + testIssuer + " as owner",
	})
}

func TestService_asOwner_personAndCreator(t *testing.T) {
	t.Parallel()

	s, _ := ownerService(t)
	ctx := t.Context()
	ownedKey(t, s, "jane-key", identity.Contact{Kind: identity.ContactPerson, Email: "jane@example.org"})

	if _, _, err := s.Rotate(ctx, jane, "jane-key", RotateInput{Overlap: 0, Reason: "routine", AsOwner: true}); err != nil {
		t.Fatalf("the person named as owner: %v", err)
	}

	legacy, _ := keysWithoutOwners(t, "legacy")
	creator := identity.Actor{Name: "admin1", Subject: "sub-admin1", Issuer: testIssuer}

	_, _, err := legacy.Rotate(ctx, outsider, "legacy", RotateInput{Overlap: 0, Reason: "r", AsOwner: true})
	expectError(t, "a key without an owner, not its creator", err, ErrNotFound)

	if _, _, err := legacy.Rotate(ctx, creator, "legacy", RotateInput{Overlap: 0, Reason: "r", AsOwner: true}); err != nil {
		t.Fatalf("the creator of a key without an owner: %v", err)
	}

	otherIssuer := creator
	otherIssuer.Issuer = "https://other.example"
	_, _, err = legacy.Rotate(ctx, otherIssuer, "legacy", RotateInput{Overlap: 0, Reason: "r", AsOwner: true})
	expectError(t, "the creator's subject at another issuer", err, ErrNotFound)
}

func TestService_asOwner_expired(t *testing.T) {
	t.Parallel()

	s, clk := ownerService(t)
	ctx := t.Context()
	k := ownedKey(t, s, "jane-key", identity.Contact{Kind: identity.ContactPerson, Email: "jane@example.org"})
	clk.Add(k.Expires.Sub(testNow))

	for action, err := range ownerActions(t, s, jane, "jane-key", k.ResourceVersion) {
		if strings.HasSuffix(action, "without If-Match") {
			expectError(t, action, err, ErrPreconditionRequired)

			continue
		}

		var c *ConflictError
		if !errors.As(err, &c) || c.Reason != "the key has expired" {
			t.Errorf("%s on an expired key = %v, want the conflict the key has expired", action, err)
		}
	}

	revs := revisionsOf(t, s, "jane-key")
	last := revs[len(revs)-1]
	expect(t, "refused revision", []any{last.Result, last.Actor, last.Message}, []any{ResultRefused, "jane", "the key has expired"})

	if err := s.Revoke(ctx, admin1, "jane-key", RevokeInput{Reason: "cleanup", ConfirmName: "jane-key"}); err != nil {
		t.Fatalf("an admin revokes an expired key: %v", err)
	}
}
