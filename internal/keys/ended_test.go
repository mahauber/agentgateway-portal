package keys

import (
	"errors"
	"fmt"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/mahauber/agentgateway-portal/internal/money"
)

func TestService_Ended(t *testing.T) {
	t.Parallel()

	s, c, clk := envService(t)
	ctx := t.Context()

	revoke := func(name string) {
		t.Helper()

		if err := s.Revoke(ctx, admin2, name, RevokeInput{Reason: "done", ConfirmName: name}); err != nil {
			t.Fatal(err)
		}
	}

	createKey(t, s, "early")
	revoke("early")
	clk.Add(time.Hour)
	since := clk.Now()

	k, _ := createKey(t, s, "team-a")
	if _, err := s.Edit(ctx, admin1, "team-a", k.ResourceVersion, EditInput{CostCenter: new("CC-2002"), Reason: "moved"}); err != nil {
		t.Fatal(err)
	}

	clk.Add(time.Hour)
	revoke("team-a")
	createKey(t, s, "live")
	createKey(t, s, "by-hand")

	for _, obj := range secretsOf(t, s, "by-hand") {
		if err := c.Delete(ctx, &obj); err != nil {
			t.Fatal(err)
		}
	}

	ended, err := s.Ended(ctx, []string{"by-hand", "ghost", "live"}, since)
	if err != nil {
		t.Fatal(err)
	}

	got := []string{}
	for _, k := range ended {
		got = append(got, fmt.Sprintf("%s:%s:%v:%s", k.Name, StatusOf(k, 0, true, clk.Now()), k.Managed, k.EndedAt.Format(time.RFC3339)))
	}

	at := testNow.Add(2 * time.Hour).Format(time.RFC3339)
	expect(t, "Ended()", got, []string{
		"by-hand:removed:true:0001-01-01T00:00:00Z",
		"ghost:removed:false:0001-01-01T00:00:00Z",
		"team-a:revoked:true:" + at,
	})

	a := ended[2]
	expect(t, "settings of team-a", []any{a.CostCenter, a.Purpose, a.Models, a.MonthlyBudget, a.Expires.Equal(validSettings().Expires), a.CreatedBy, a.CreatedAt.Equal(since)},
		[]any{"CC-2002", "batch summaries", []string{"low", "medium"}, 15 * money.PerUnit, true, "admin1", true})

	ended, err = s.Ended(ctx, []string{"early"}, since)
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "spent before since", len(ended), 2)
}

func TestService_Held(t *testing.T) {
	t.Parallel()

	s, c, _ := envService(t)
	createKey(t, s, "alpha")
	createKey(t, s, "gone")

	if err := s.Revoke(t.Context(), admin2, "gone", RevokeInput{Reason: "over", ConfirmName: "gone"}); err != nil {
		t.Fatal(err)
	}

	secret := secretsOf(t, s, "alpha")[0]
	delete(secret.Annotations, AnnotationOwner)

	broken := &corev1.ConfigMap{Data: map[string]string{revisionData: "{"}}
	broken.Name, broken.Namespace, broken.Labels = "vk-broken.v1", secret.Namespace, map[string]string{LabelRevision: "true", LabelName: "broken"}

	if err := errors.Join(c.Update(t.Context(), &secret), c.Create(t.Context(), broken)); err != nil {
		t.Fatal(err)
	}

	h, err := s.Held(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if len(h.Keys) != 1 || h.Keys[0].Name != "alpha" || h.Keys[0].Owner.Subject != admin1.Subject {
		t.Errorf("Held() keys = %+v, want alpha owned by its creator", h.Keys)
	}

	if len(h.Revisions) != 3 || h.UnreadableRevisions != 1 || h.UnreadableSecrets != 0 {
		t.Errorf("Held() = %d revisions, %d and %d Secrets unreadable, want 3, 1 and none", len(h.Revisions), h.UnreadableRevisions, h.UnreadableSecrets)
	}
}

func TestService_Held_unreadableSecrets(t *testing.T) {
	t.Parallel()

	s, c, _ := envService(t)
	createKey(t, s, "alpha")
	createKey(t, s, "good")

	if _, _, err := s.Rotate(t.Context(), admin1, "alpha", RotateInput{Overlap: 24 * time.Hour, Reason: "new laptop"}); err != nil {
		t.Fatal(err)
	}

	newest := secretsOf(t, s, "alpha")[1]
	intact := *newest.DeepCopy()

	for name, damage := range map[string]func(*corev1.Secret){
		"an owner that is no JSON":  func(o *corev1.Secret) { o.Annotations[AnnotationOwner] = `{"kind":"person"` },
		"an owner of no known kind": func(o *corev1.Secret) { o.Annotations[AnnotationOwner] = `{"kind":"robot","email":"a@example.org"}` },
		"an entry that is no JSON":  func(o *corev1.Secret) { o.Data = map[string][]byte{"alpha": []byte("{")} },
		"no entry":                  func(o *corev1.Secret) { o.Data = nil },
		"not of the portal, with an owner that is no JSON": func(o *corev1.Secret) {
			delete(o.Labels, LabelManagedBy)
			o.Annotations[AnnotationOwner] = "x"
		},
	} {
		damaged := *intact.DeepCopy()
		damage(&damaged)
		damaged.ResourceVersion = ""

		if err := c.Update(t.Context(), &damaged); err != nil {
			t.Fatal(err)
		}

		h, err := s.Held(t.Context())
		if err != nil {
			t.Fatal(err)
		}

		names := []string{}
		for _, k := range h.Keys {
			names = append(names, k.Name)
		}

		expected := "[good]"
		if damaged.Labels[LabelManagedBy] == "" {
			expected = "[alpha good]"
		}

		if h.UnreadableSecrets != 1 || fmt.Sprint(names) != expected {
			t.Errorf("%s: Held() = %d unreadable, keys %v, want 1 and %s", name, h.UnreadableSecrets, names, expected)
		}
	}
}

func TestService_GetEnded(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)
	ctx := t.Context()

	createKey(t, s, "team-a")

	if err := s.Revoke(ctx, admin1, "team-a", RevokeInput{Reason: "done", ConfirmName: "team-a"}); err != nil {
		t.Fatal(err)
	}

	createKey(t, s, "live")

	if _, _, err := s.Create(ctx, admin1, CreateInput{Name: "refused", Settings: Settings{}}); err == nil {
		t.Fatal("Create without settings passed")
	}

	k, revs, err := s.GetEnded(ctx, "team-a", false)
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "revoked key", []any{k.Name, StatusOf(k, 0, true, testNow), len(revs), revs[0].Action}, []any{"team-a", StatusRevoked, 2, ActionRevoked})

	for _, tt := range []struct {
		name  string
		spent bool
		found bool
	}{
		{name: "live", spent: true},
		{name: "refused"},
		{name: "refused", spent: true, found: true},
		{name: "ghost"},
		{name: "ghost", spent: true, found: true},
		{name: "Not A Name", spent: true},
	} {
		_, _, err := s.GetEnded(ctx, tt.name, tt.spent)
		if found := err == nil; found != tt.found || (err != nil && !errors.Is(err, ErrNotFound)) {
			t.Errorf("GetEnded(%s, %v) = %v, want found %v", tt.name, tt.spent, err, tt.found)
		}
	}
}

func TestService_endedKey_rotationDueAfterRevoke(t *testing.T) {
	t.Parallel()

	s := unitService(t, Options{})
	days := 30
	revs := []Revision{
		{Number: 1, Action: ActionCreated, Result: ResultDone, Time: testNow, Change: Change{After: stateOf(withInterval(30 * day))}},
		{Number: 2, Action: ActionRevoked, Result: ResultDone, Time: testNow.Add(time.Hour)},
		{Number: 3, Action: ActionRotationDue, Result: ResultDone, Time: testNow.Add(2 * time.Hour), Change: Change{After: &State{Generation: 1, RotationIntervalDays: &days}}},
	}

	k := s.endedKey("team-a", revs)
	expect(t, "ended key", []any{k.Ended, k.EndedAt.Equal(testNow.Add(time.Hour)), k.RotationInterval}, []any{ActionRevoked, true, 30 * day})
}
