package keys

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

func TestRevision_withoutPeople(t *testing.T) {
	t.Parallel()

	person := &identity.Contact{Kind: identity.ContactPerson, Email: "anna@example.org", Subject: "sub-anna", Issuer: testIssuer, Name: "Anna", BoundAt: testNow}
	subject := &identity.Contact{Kind: identity.ContactSubject, Subject: "sub-ben", Issuer: testIssuer, Name: "Ben"}
	group := &identity.Contact{Kind: identity.ContactGroup, Group: "/platform/search", Email: "search@example.org", Name: "Search"}
	signIns := []SignIn{{Subject: "sub-anna", Issuer: testIssuer, Name: "Anna"}, {Subject: "sub-twin", Issuer: testIssuer}}

	tests := []struct {
		name     string
		in, want Revision
	}{
		{
			"a person's action keeps what it did, when and in which role",
			Revision{
				Key: "team-a", Number: 7, Time: testNow, Actor: "admin1", ActorSubject: "sub-admin1", ActorIssuer: testIssuer, ActorRole: RoleAdmin,
				Action: ActionUpdated, Result: ResultRefused, Count: 3, LastTime: testNow.Add(time.Hour),
				Change: Change{Before: &State{Owner: person, CostCenter: "CC-1"}, After: &State{Owner: subject, CostCenter: "CC-2", Metadata: map[string]string{"project": "search"}}},
				Reason: "moved", Message: "above 50.00 per key",
			},
			Revision{
				Key: "team-a", Number: 7, Time: testNow, ActorRole: RoleAdmin,
				Action: ActionUpdated, Result: ResultRefused, Count: 3, LastTime: testNow.Add(time.Hour),
				Change: Change{Before: &State{CostCenter: "CC-1"}, After: &State{CostCenter: "CC-2", Metadata: map[string]string{"project": "search"}}},
				Reason: "moved", Message: "above 50.00 per key",
			},
		},
		{
			"an actor recorded by name alone",
			Revision{Actor: "admin1", Action: ActionRevoked},
			Revision{Action: ActionRevoked},
		},
		{
			"the background loop stays, the sign-ins go",
			Revision{Actor: PortalActor, Action: ActionOwnerAmbiguous, Change: Change{After: &State{Owner: person, SignIns: signIns}}},
			Revision{Actor: PortalActor, Action: ActionOwnerAmbiguous, Change: Change{After: &State{}}},
		},
		{
			"a person with the name of the loop",
			Revision{Actor: SystemActor, ActorSubject: "sub-1", ActorIssuer: testIssuer},
			Revision{},
		},
		{
			"a group stays the owner",
			Revision{Actor: SystemActor, Change: Change{Before: &State{Owner: group}}},
			Revision{Actor: SystemActor, Change: Change{Before: &State{Owner: group}}},
		},
		{
			"e-mail addresses and the revision's subjects in its texts",
			Revision{
				Actor: SystemActor, Change: Change{After: &State{Purpose: "ask Anna.Berg@example.org.", SignIns: signIns}},
				Reason: "sub-twin left, see <ben.o'brien@example.org>, Anna knows", Message: "CC-1 @ 12:00",
			},
			Revision{
				Actor: SystemActor, Change: Change{After: &State{Purpose: "ask [removed]."}},
				Reason: "[removed] left, see <[removed]>, Anna knows", Message: "CC-1 @ 12:00",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			before, got := jsonOf(t, tt.in), tt.in.withoutPeople()
			expect(t, "revision", jsonOf(t, got), jsonOf(t, tt.want))
			expect(t, "a second time", jsonOf(t, got.withoutPeople()), jsonOf(t, tt.want))
			expect(t, "the revision it was taken from", jsonOf(t, tt.in), before)
		})
	}
}

func jsonOf(t *testing.T, r Revision) string {
	t.Helper()

	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

func storedRevisions(t *testing.T, s *Service, name string) map[string]string {
	t.Helper()

	out := map[string]string{}
	for _, r := range revisionsOf(t, s, name) {
		out[r.obj.Name] = r.obj.ResourceVersion + " " + r.obj.Data[revisionData]
	}

	return out
}

type agedKeys struct {
	*Service

	clk *clock
}

func longLived() Settings {
	v := validSettings()
	v.Expires = testNow.AddDate(4, 0, 0)

	return v
}

func keysOfPeople(t *testing.T, c client.Client, ns string) agedKeys {
	t.Helper()

	clk := &clock{t: testNow}

	s, err := New(c, c, Options{Namespace: ns, MaxMonthlyBudget: 500 * money.PerUnit, MaxLifetime: 5 * 365 * day, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"ended", "live", "foreign", "unselected"} {
		in := CreateInput{Name: name, Settings: longLived()}
		in.Owner = identity.Contact{Kind: identity.ContactPerson, Email: "anna@example.org", Name: "Anna"}

		if _, _, err := s.Create(t.Context(), admin1, in); err != nil {
			t.Fatal(err)
		}

		_, _, err := s.Create(t.Context(), admin2, in)
		expectError(t, "a second "+name, err, ErrNameTaken)
	}

	if err := s.Revoke(t.Context(), admin1, "ended", RevokeInput{Reason: "anna@example.org left", ConfirmName: "ended"}); err != nil {
		t.Fatal(err)
	}

	_, _, err = s.Create(t.Context(), admin1, CreateInput{Name: "ended", Settings: longLived()})
	expectError(t, "a revoked name", err, ErrNameTaken)

	for name, label := range map[string]string{"foreign": LabelManagedBy, "unselected": s.opts.SelectorKey} {
		secret := secretsOf(t, s, name)[0]
		if _, ok := secret.Labels[label]; !ok {
			t.Fatalf("the Secret of %s has no label %s", name, label)
		}

		delete(secret.Labels, label)

		if err := c.Update(t.Context(), &secret); err != nil {
			t.Fatal(err)
		}
	}

	return agedKeys{Service: s, clk: clk}
}

func TestCleaner_removesPeople(t *testing.T) {
	t.Parallel()

	for name, concurrently := range map[string]bool{"one leader": false, "two leaders": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, ns := env.Client(t)
			s := keysOfPeople(t, c, ns)
			loop := NewCleaner(s.Service, noSignIns, slog.New(slog.DiscardHandler))

			s.clk.Set(testNow.AddDate(0, 13, 0))
			runTwice(t, loop, concurrently)

			young := storedRevisions(t, s.Service, "ended")
			if all := fmt.Sprint(young); len(young) != 4 || strings.Count(all, `"actor_subject":"sub-admin1"`) != 3 || !strings.Contains(all, "anna@example.org") {
				t.Fatalf("revisions of an ended key within the retention = %s; want them as written", all)
			}

			s.clk.Set(testNow.AddDate(0, 13, 0).Add(time.Second))
			runTwice(t, loop, concurrently)

			for _, name := range []string{"live", "foreign", "unselected"} {
				if all := fmt.Sprint(storedRevisions(t, s.Service, name)); !strings.Contains(all, "sub-admin1") || !strings.Contains(all, "sub-admin2") || !strings.Contains(all, "anna@example.org") {
					t.Errorf("revisions of the key %s, which still has a Secret = %s; want its people", name, all)
				}
			}

			old := storedRevisions(t, s.Service, "ended")
			for _, person := range []string{"admin", "anna", "Anna", testIssuer} {
				if all := strings.ReplaceAll(fmt.Sprint(old), `"actor_role":"admin"`, ""); strings.Contains(all, person) {
					t.Errorf("revisions of an ended key beyond the retention name %q: %s", person, all)
				}
			}

			revs := revisionsOf(t, s.Service, "ended")
			expect(t, "revisions left", rolesOf(revs), []string{`revoked done as "admin" ×1`, `created refused as "admin" ×1`})
			expect(t, "reasons left", []any{revs[0].Reason, revs[0].Time}, []any{"[removed] left", testNow})

			runTwice(t, loop, concurrently)

			if again := storedRevisions(t, s.Service, "ended"); !maps.Equal(again, old) {
				t.Errorf("another run wrote the revisions again: %v, before %v", again, old)
			}

			readAfterRemoval(t, s.Service)
		})
	}
}

func readAfterRemoval(t *testing.T, s *Service) {
	t.Helper()

	ctx := t.Context()

	_, _, err := s.Create(ctx, admin1, CreateInput{Name: "ended", Settings: longLived()})
	expectError(t, "the name of an ended key without people", err, ErrNameTaken)

	k, _, err := s.GetEnded(ctx, "ended", false)
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "the ended key", []any{k.Ended, k.EndedAt, k.Owner, k.CreatedBy}, []any{ActionRevoked, testNow, identity.Contact{}, ""})

	ended, err := s.Ended(ctx, []string{"ended"}, testNow.AddDate(1, 0, 0))
	if err != nil || len(ended) != 1 {
		t.Errorf("Ended = %v, %v; want the ended key", ended, err)
	}

	for actor, want := range map[string]int{"": 2, "admin1": 0} {
		revs, err := s.Audit(ctx, AuditFilter{Key: "ended", Actor: actor, Month: testNow.Format("2006-01")})
		if err != nil || len(revs) != want {
			t.Errorf("audit of the ended key by %q = %d revisions, %v; want %d", actor, len(revs), err, want)
		}
	}

	var old revision040
	if err := json.Unmarshal([]byte(revisionsOf(t, s, "ended")[0].obj.Data[revisionData]), &old); err != nil || old.Action != ActionRevoked || old.Result != ResultDone {
		t.Errorf("read as release 0.4.1 reads it = %+v, %v; want the revocation", old, err)
	}
}

func TestCleaner_removesPeople_createdOnly(t *testing.T) {
	t.Parallel()

	s, c, clk := envService(t)
	loop := NewCleaner(s, noSignIns, slog.New(slog.DiscardHandler))

	createKey(t, s, "deleted-by-hand")

	for _, obj := range secretsOf(t, s, "deleted-by-hand") {
		if err := c.Delete(t.Context(), &obj); err != nil {
			t.Fatal(err)
		}
	}

	clk.Set(testNow.AddDate(0, 14, 0))
	runTwice(t, loop, false)

	k, revs, err := s.GetEnded(t.Context(), "deleted-by-hand", false)
	if err != nil || len(revs) != 1 {
		t.Fatalf("GetEnded = %+v, %v; want the created revision", revs, err)
	}

	expect(t, "owner and creator", []any{k.Owner, k.CreatedBy, revs[0].Actor}, []any{identity.Contact{}, "", ""})

	list := []Key{{Name: "deleted-by-hand", Managed: true}}
	if err := s.WithOwners(t.Context(), list); err != nil || !list[0].Owner.IsZero() {
		t.Errorf("WithOwners = %+v, %v; want no owner", list[0].Owner, err)
	}
}

type unreadableKeys struct {
	client.Reader

	selector string
}

func (u unreadableKeys) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	o := (&client.ListOptions{}).ApplyOptions(opts)
	if _, ok := list.(*corev1.SecretList); ok && o.LabelSelector != nil && strings.Contains(o.LabelSelector.String(), u.selector) {
		return apierrors.NewServiceUnavailable("the keys cannot be read")
	}

	return u.Reader.List(ctx, list, opts...)
}

func TestCleaner_removesPeople_keysUnreadable(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	s := keysOfPeople(t, c, ns)
	s.clk.Set(testNow.AddDate(0, 14, 0))

	s.r = unreadableKeys{Reader: c, selector: s.opts.SelectorKey}
	loop := NewCleaner(s.Service, noSignIns, slog.New(slog.DiscardHandler))

	if err := loop.RunOnce(t.Context()); !apierrors.IsServiceUnavailable(err) {
		t.Errorf("RunOnce without the list of keys = %v; want its error", err)
	}

	s.r = c

	if all := fmt.Sprint(storedRevisions(t, s.Service, "ended")); !strings.Contains(all, "sub-admin1") {
		t.Errorf("people removed without knowing the keys: %s", all)
	}
}

type conflictingUpdates struct {
	client.Client
}

func (conflictingUpdates) Update(context.Context, client.Object, ...client.UpdateOption) error {
	return apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, "vk-ended.v4", nil)
}

func TestCleaner_removesPeople_conflict(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	s := keysOfPeople(t, c, ns)
	s.clk.Set(testNow.AddDate(0, 14, 0))

	s.c = conflictingUpdates{c}
	loop := NewCleaner(s.Service, noSignIns, slog.New(slog.DiscardHandler))

	if err := loop.RunOnce(t.Context()); err != nil {
		t.Errorf("RunOnce on revisions changed meanwhile = %v; want them left to the next run", err)
	}

	s.c = c

	runTwice(t, loop, false)

	if all := fmt.Sprint(storedRevisions(t, s.Service, "ended")); strings.Contains(all, "sub-admin") {
		t.Errorf("the next run left people in %s", all)
	}
}
