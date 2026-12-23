package keys

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

type revision040 struct {
	Number       int       `json:"revision"`
	Time         time.Time `json:"time"`
	Actor        string    `json:"actor"`
	ActorSubject string    `json:"actor_subject,omitempty"`
	ActorIssuer  string    `json:"actor_issuer,omitempty"`
	Action       Action    `json:"action"`
	Result       Result    `json:"result"`
	Change       Change    `json:"change"`
	Reason       string    `json:"reason"`
	Message      string    `json:"message,omitempty"`
	Count        int       `json:"count,omitempty"`
	LastTime     time.Time `json:"last_time,omitzero"`
}

func rolesOf(revs []Revision) []string {
	out := make([]string, 0, len(revs))
	for _, r := range revs {
		out = append(out, fmt.Sprintf("%s %s as %q ×%d", r.Action, r.Result, r.ActorRole, max(r.Count, 1)))
	}

	return out
}

func misspelledRevoke(t *testing.T, s *Service, name string, asOwner bool) {
	t.Helper()

	expectInvalid(t, "Revoke with another name", s.Revoke(t.Context(), admin1, name, RevokeInput{Reason: "r", ConfirmName: "x", AsOwner: asOwner}))
}

func countAs040(t *testing.T, s *Service, r Revision) {
	t.Helper()

	var old revision040
	if err := json.Unmarshal([]byte(r.obj.Data[revisionData]), &old); err != nil {
		t.Fatal(err)
	}

	old.Count, old.LastTime = max(old.Count, 1)+1, s.now()

	b, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}

	r.obj.Data = map[string]string{revisionData: string(b)}
	if err := s.c.Update(t.Context(), r.obj); err != nil {
		t.Fatal(err)
	}
}

func TestService_actorRole(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		role    ActorRole
		asOwner bool
	}{{RoleAdmin, false}, {RoleOwner, true}} {
		t.Run(string(tt.role), func(t *testing.T) {
			t.Parallel()

			s, _ := ownerService(t)
			ctx := t.Context()
			ownedKey(t, s, "team-a", identity.Contact{})

			k, _, err := s.Rotate(ctx, admin1, "team-a", RotateInput{Overlap: day, Reason: "r", AsOwner: tt.asOwner})
			if err != nil {
				t.Fatal(err)
			}

			k, err = s.RevokePrevious(ctx, admin1, "team-a", k.ResourceVersion, RevokePreviousInput{Reason: "r", AsOwner: tt.asOwner})
			if err != nil {
				t.Fatal(err)
			}

			k, err = s.Edit(ctx, admin1, "team-a", k.ResourceVersion, EditInput{Alerts: &Alerts{Channel: "billing"}, Reason: "r", AsOwner: tt.asOwner})
			if err != nil {
				t.Fatal(err)
			}

			_, _, err = s.Rotate(ctx, admin1, "team-a", RotateInput{Overlap: day, AsOwner: tt.asOwner})
			expectInvalid(t, "Rotate without a reason", err)

			_, err = s.RevokePrevious(ctx, admin1, "team-a", k.ResourceVersion, RevokePreviousInput{Reason: "r", AsOwner: tt.asOwner})
			expectError(t, "RevokePrevious without a previous key", err, ErrConflict)

			_, err = s.Edit(ctx, admin1, "team-a", "1", EditInput{Alerts: &Alerts{}, Reason: "r", AsOwner: tt.asOwner})
			expectError(t, "Edit of a stale key", err, ErrConflict)

			misspelledRevoke(t, s, "team-a", tt.asOwner)

			if err := s.Revoke(ctx, admin1, "team-a", RevokeInput{Reason: "r", ConfirmName: "team-a", AsOwner: tt.asOwner}); err != nil {
				t.Fatal(err)
			}

			_, _, err = s.Create(ctx, admin1, CreateInput{Name: "team-a", Settings: validSettings()})
			expectError(t, "Create of a taken name", err, ErrConflict)

			as := func(what string) string { return fmt.Sprintf("%s as %q ×1", what, tt.role) }
			expect(t, "revisions", rolesOf(revisionsOf(t, s, "team-a")), []string{
				`created done as "admin" ×1`,
				as("rotated done"), as("previous_revoked done"), as("updated done"),
				as("rotated refused"), as("previous_revoked refused"), as("updated refused"), as("revoked refused"),
				as("revoked done"),
				`created refused as "admin" ×1`,
			})
		})
	}
}

func TestService_actorRole_background(t *testing.T) {
	t.Parallel()

	s, _, clk := envService(t)
	ctx := t.Context()

	in := CreateInput{Name: "bound", Settings: withInterval(30 * day)}
	in.Owner = janeOwner()

	k, _, err := s.Create(ctx, admin1, in)
	if err != nil {
		t.Fatal(err)
	}

	if err := s.bindOwner(ctx, "bound", k.ResourceVersion, jane); err != nil {
		t.Fatal(err)
	}

	k, _, err = s.Get(ctx, "bound")
	if err != nil {
		t.Fatal(err)
	}

	k, err = s.UnbindOwner(ctx, admin2, "bound", k.ResourceVersion, UnbindInput{Reason: "r"})
	if err != nil {
		t.Fatal(err)
	}

	if err := s.markOwnerAmbiguous(ctx, "bound", k.ResourceVersion, []SignIn{signInOf(jane), signInOf(janeTwin)}); err != nil {
		t.Fatal(err)
	}

	c := NewCleaner(s, noSignIns, slog.New(slog.DiscardHandler))

	for _, d := range []time.Duration{30 * day, k.Expires.Sub(testNow), 721 * time.Hour} {
		clk.Add(d)

		if err := c.RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}

	expectRolesByActor(t, revisionsOf(t, s, "bound"))
}

func expectRolesByActor(t *testing.T, revs []Revision) {
	t.Helper()

	seen := map[Action]bool{}

	for _, r := range revs {
		seen[r.Action] = true
		want := ActorRole("")

		if r.Actor == admin1.Name || r.Actor == admin2.Name {
			want = RoleAdmin
		}

		if r.ActorRole != want || strings.Contains(r.obj.Data[revisionData], "actor_role") != (want != "") {
			t.Errorf("%s by %s = %s, want the role %q", r.Action, r.Actor, r.obj.Data[revisionData], want)
		}
	}

	for _, a := range []Action{ActionOwnerBound, ActionOwnerUnbound, ActionOwnerAmbiguous, ActionRotationDue, ActionExpired, ActionRemoved} {
		if !seen[a] {
			t.Errorf("no revision %s in %v", a, rolesOf(revs))
		}
	}
}

func TestService_refuse_role(t *testing.T) {
	t.Parallel()

	s, _ := ownerService(t)
	ownedKey(t, s, "team-a", identity.Contact{})

	for range 2 {
		misspelledRevoke(t, s, "team-a", false)
		misspelledRevoke(t, s, "team-a", true)
	}

	refused := refusalsOf(t, s, "team-a")
	expect(t, "merged per role", rolesOf(refused), []string{`revoked refused as "admin" ×2`, `revoked refused as "owner" ×2`})

	countAs040(t, s, refused[0])
	expect(t, "counted by an old pod", rolesOf(refusalsOf(t, s, "team-a")), []string{`revoked refused as "" ×3`, `revoked refused as "owner" ×2`})

	for range 2 {
		misspelledRevoke(t, s, "team-a", false)
		misspelledRevoke(t, s, "team-a", true)
	}

	expect(t, "after the old pod", rolesOf(refusalsOf(t, s, "team-a")),
		[]string{`revoked refused as "" ×3`, `revoked refused as "owner" ×4`, `revoked refused as "admin" ×2`})
}

func TestService_refuse_roleOfOldRevision(t *testing.T) {
	t.Parallel()

	s, _ := ownerService(t)
	ownedKey(t, s, "team-a", identity.Contact{})

	b, err := json.Marshal(revision040{
		Number: 2, Time: testNow, Actor: admin1.Name, ActorSubject: admin1.Subject, ActorIssuer: admin1.Issuer,
		Action: ActionRevoked, Result: ResultRefused, Reason: "r", Message: "confirm_name must repeat the name of the key",
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := s.c.Create(t.Context(), &corev1.ConfigMap{
		Name: revisionName("team-a", 2), Namespace: s.opts.Namespace,
		Labels: map[string]string{LabelRevision: "true", LabelName: "team-a"},
		Data:   map[string]string{revisionData: string(b)},
	}); err != nil {
		t.Fatal(err)
	}

	misspelledRevoke(t, s, "team-a", false)
	misspelledRevoke(t, s, "team-a", true)

	refused := refusalsOf(t, s, "team-a")
	expect(t, "refusals", rolesOf(refused), []string{`revoked refused as "" ×1`, `revoked refused as "admin" ×1`, `revoked refused as "owner" ×1`})

	if len(refused) > 1 {
		expect(t, "the same refusal but for the role", refused[0].Message, refused[1].Message)
	}
}

func TestRevision_recentRefusals_acrossRoles(t *testing.T) {
	t.Parallel()

	r := Revision{ActorSubject: "s", ActorIssuer: testIssuer, ActorRole: RoleOwner, Result: ResultRefused, Time: testNow}
	admin, old, other := r, r, r
	admin.ActorRole, old.ActorRole, other.ActorSubject = RoleAdmin, "", "t"

	expect(t, "refusals of the person", r.recentRefusals([]Revision{r, admin, old, other}), 3)
}

func TestRevision_readBy040(t *testing.T) {
	t.Parallel()

	s, _ := ownerService(t)
	ownedKey(t, s, "team-a", identity.Contact{})
	misspelledRevoke(t, s, "team-a", true)
	misspelledRevoke(t, s, "team-a", true)

	for _, r := range revisionsOf(t, s, "team-a") {
		var old revision040
		if err := json.Unmarshal([]byte(r.obj.Data[revisionData]), &old); err != nil {
			t.Fatal(err)
		}

		b, err := json.Marshal(old)
		if err != nil {
			t.Fatal(err)
		}

		want := strings.Replace(r.obj.Data[revisionData], `"actor_role":"`+string(r.ActorRole)+`",`, "", 1)
		expect(t, fmt.Sprintf("revision %d as 0.4.0 reads it", r.Number), string(b), want)
	}
}
