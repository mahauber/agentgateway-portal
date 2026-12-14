package keys

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

func TestService_Create(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)

	k, v := createKey(t, s, "team-a")
	expect(t, "created key", []any{k.Managed, k.Name, len(k.Generations), k.ResourceVersion != ""}, []any{true, "team-a", 1, true})

	secrets := secretsOf(t, s, "team-a")
	if len(secrets) != 1 {
		t.Fatalf("secrets = %v", secrets)
	}

	obj := secrets[0]
	expect(t, "secret", []string{
		obj.Name, obj.Labels[DefaultSelectorKey], obj.Labels[LabelManagedBy], obj.Labels[LabelGeneration],
		obj.Annotations[AnnotationCreatedBy], obj.Annotations[AnnotationPurpose], obj.Annotations[AnnotationCreatedAt],
	}, []string{"vk-team-a-1", "true", ManagedByValue, "1", "admin1", "batch summaries", "2026-12-11T10:00:00Z"})

	e, err := decodeEntry(obj.Data["team-a"])
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "entry", []any{e.KeyHash == Hash(v.Reveal()), e.Metadata.MonthlyBudgetUnits, e.Metadata.Issued.Equal(testNow)}, []any{true, 1_500_000, true})
	expect(t, "value stored", strings.Contains(string(obj.Data["team-a"]), v.Reveal()), false)

	revs := revisionsOf(t, s, "team-a")
	if len(revs) != 1 {
		t.Fatalf("revisions = %+v", revs)
	}

	r := revs[0]
	expect(t, "revision", []any{r.obj.Name, r.Number, r.Action, r.Result, r.Actor, r.ActorSubject, r.ActorIssuer, len(r.obj.Labels)},
		[]any{"vk-team-a.v1", 1, ActionCreated, ResultDone, "admin1", "sub-admin1", testIssuer, 2})
	expect(t, "hash in revision", strings.Contains(r.obj.Data[revisionData], "sha256:"), false)
}

func TestService_Create_taken(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)
	createKey(t, s, "team-a")

	_, _, err := s.Create(t.Context(), admin2, CreateInput{Name: "team-a", Settings: validSettings()})
	expectError(t, "second Create", err, ErrConflict)
	expectError(t, "second Create", err, ErrNameTaken)

	revs := revisionsOf(t, s, "team-a")
	if len(revs) != 2 {
		t.Fatalf("revisions = %+v", revs)
	}

	expect(t, "refusal", []any{revs[1].Result, revs[1].Actor, revs[1].Message != ""}, []any{ResultRefused, "admin2", true})
}

func TestService_Create_refused(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)
	ctx := t.Context()

	over := validSettings()
	over.MonthlyBudget = 501 * money.PerEuro

	_, _, err := s.Create(ctx, admin1, CreateInput{Name: "team-b", Settings: over})

	var verr *ValidationError
	if !errors.As(err, &verr) {
		t.Fatalf("Create over budget = %v, want a ValidationError", err)
	}

	revs := revisionsOf(t, s, "team-b")
	if len(revs) != 1 || revs[0].Result != ResultRefused || revs[0].Action != ActionCreated {
		t.Fatalf("revisions = %+v", revs)
	}

	if len(secretsOf(t, s, "team-b")) != 0 {
		t.Fatal("a refused create wrote a secret")
	}

	createKey(t, s, "team-b")

	if _, _, err := s.Create(ctx, admin1, CreateInput{Name: "Team B", Settings: validSettings()}); !errors.As(err, &verr) {
		t.Errorf("Create with an invalid name = %v", err)
	}
}

func TestService_Create_concurrent(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)

	const n = 4

	errs := make([]error, n)

	var wg sync.WaitGroup

	for i := range n {
		wg.Go(func() {
			_, _, errs[i] = s.Create(t.Context(), identity.Actor{Name: fmt.Sprintf("admin%d", i), Subject: fmt.Sprintf("sub-admin%d", i), Issuer: testIssuer}, CreateInput{Name: "race", Settings: validSettings()})
		})
	}

	wg.Wait()

	ok := 0

	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrConflict):
			t.Errorf("Create = %v, want nil or ErrConflict", err)
		}
	}

	if ok != 1 || len(secretsOf(t, s, "race")) != 1 {
		t.Errorf("%d creates succeeded, %d secrets; want 1 and 1", ok, len(secretsOf(t, s, "race")))
	}
}

func TestService_Edit(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)
	ctx := t.Context()
	k, _ := createKey(t, s, "team-c")

	models := []string{"high"}
	budget := 20 * money.PerEuro

	_, err := s.Edit(ctx, admin1, "team-c", "", EditInput{Models: models, Reason: "more"})
	expectError(t, "Edit without a version", err, ErrPreconditionRequired)

	_, err = s.Edit(ctx, admin1, "team-c", "1", EditInput{Models: models, Reason: "more"})
	expectError(t, "Edit with a stale version", err, ErrConflict)

	_, err = s.Edit(ctx, admin1, "team-c", k.ResourceVersion, EditInput{Reason: "nothing"})
	expectInvalid(t, "Edit without a change", err)

	got, err := s.Edit(ctx, admin1, "team-c", k.ResourceVersion, EditInput{
		Models: models, MonthlyBudget: &budget, Limits: &Limits{RequestsPerMinute: 30}, Reason: "more",
	})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "edited key", []any{got.Models, got.MonthlyBudget, got.RequestsPerMinute, got.ResourceVersion != k.ResourceVersion},
		[]any{models, budget, 30, true})

	revs := revisionsOf(t, s, "team-c")
	last := revs[len(revs)-1]
	expect(t, "last revision", []any{last.Action, last.Result, last.Reason, last.Change.Before.Models, last.Change.After.Models},
		[]any{ActionUpdated, ResultDone, "more", []string{"low", "medium"}, models})

	refused := 0

	for _, r := range revs {
		if r.Result == ResultRefused {
			refused++
		}
	}

	expect(t, "refused edits recorded", refused, 2)
}

func TestService_budgetMode(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)

	s, err := New(c, c, Options{Namespace: ns, BudgetModes: []budget.Mode{budget.Hard, budget.Throttle}, Now: (&clock{t: testNow}).Now})
	if err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	soft := validSettings()
	soft.BudgetMode = budget.Soft

	_, _, err = s.Create(ctx, admin1, CreateInput{Name: "team-soft", Settings: soft})
	expectInvalid(t, "Create in a mode not offered", err)

	k, _ := createKey(t, s, "team-t")
	expect(t, "default mode", k.BudgetMode, budget.Hard)
	expect(t, "hard metadata", entryOf(t, s, "team-t").Metadata.BudgetMode, "")

	mode, rate := budget.Throttle, int64(3)

	k, err = s.Edit(ctx, admin1, "team-t", k.ResourceVersion, EditInput{BudgetMode: &mode, ThrottleRequestsPerMinute: &rate, Reason: "keep it running"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "throttled key", []any{k.BudgetMode, k.ThrottleRequestsPerMinute}, []any{budget.Throttle, 3})

	e := entryOf(t, s, "team-t")
	expect(t, "throttle metadata", []any{e.Metadata.BudgetMode, e.Metadata.ThrottleRequestsPerMinute}, []any{"throttle", 3})

	revs := revisionsOf(t, s, "team-t")
	last := revs[len(revs)-1]
	expect(t, "mode change revision", []any{last.Action, last.Change.Before.BudgetMode, last.Change.After.BudgetMode, last.Change.After.ThrottleRequestsPerMinute},
		[]any{ActionUpdated, budget.Hard, budget.Throttle, 3})

	_, v, err := s.Rotate(ctx, admin1, "team-t", RotateInput{Overlap: day, Reason: "rotate"})
	if err != nil || v.Reveal() == "" {
		t.Fatal(err)
	}

	k, _, err = s.Get(ctx, "team-t")
	if err != nil {
		t.Fatal(err)
	}

	hard := budget.Hard

	k, err = s.Edit(ctx, admin1, "team-t", k.ResourceVersion, EditInput{BudgetMode: &hard, Reason: "stop"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "back to hard", []any{k.BudgetMode, k.ThrottleRequestsPerMinute}, []any{budget.Hard, 0})

	for _, obj := range secretsOf(t, s, "team-t") {
		data := string(obj.Data["team-t"])
		expect(t, obj.Name+" without a mode", strings.Contains(data, "budget_mode") || strings.Contains(data, "throttle"), false)
	}
}

func TestService_Edit_olderGenerations(t *testing.T) {
	t.Parallel()

	s, _, clk := envService(t)
	ctx := t.Context()
	createKey(t, s, "team-c")

	cur, _, err := s.Rotate(ctx, admin1, "team-c", RotateInput{Overlap: 7 * day, Reason: "leak drill"})
	if err != nil {
		t.Fatal(err)
	}

	clk.Add(time.Hour)

	expires := testNow.Add(3 * day)
	models := []string{"low"}

	got, err := s.Edit(ctx, admin1, "team-c", cur.ResourceVersion, EditInput{Expires: &expires, Models: models, Reason: "shorter"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "generations", generationsOf(got), []string{gen(1, expires), gen(2, expires)})

	for _, obj := range secretsOf(t, s, "team-c") {
		e, err := decodeEntry(obj.Data["team-c"])
		if err != nil {
			t.Fatal(err)
		}

		expect(t, obj.Name+" models", e.Metadata.Models, models)
	}

	later := testNow.Add(20 * day)

	got, err = s.Edit(ctx, admin1, "team-c", got.ResourceVersion, EditInput{Expires: &later, Reason: "longer"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "generations after extension", generationsOf(got), []string{gen(1, expires), gen(2, later)})
}

func TestService_Edit_concurrent(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)
	k, _ := createKey(t, s, "team-d")

	errs := make([]error, 2)

	var wg sync.WaitGroup

	for i := range errs {
		wg.Go(func() {
			cc := fmt.Sprintf("CC-%d", i)
			_, errs[i] = s.Edit(t.Context(), admin1, "team-d", k.ResourceVersion, EditInput{CostCenter: &cc, Reason: "move"})
		})
	}

	wg.Wait()

	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("edits = %v; want exactly one to succeed", errs)
	}

	for _, err := range errs {
		if err != nil && !errors.Is(err, ErrConflict) {
			t.Errorf("losing edit = %v, want ErrConflict", err)
		}
	}
}

func TestService_Rotate(t *testing.T) {
	t.Parallel()

	s, _, clk := envService(t)
	ctx := t.Context()
	old, oldValue := createKey(t, s, "team-e")

	clk.Add(time.Hour)

	_, _, err := s.Rotate(ctx, admin1, "team-e", RotateInput{Overlap: 3 * day, Reason: "x"})
	expectInvalid(t, "Rotate with an overlap outside the allowed set", err)

	k, v, err := s.Rotate(ctx, admin1, "team-e", RotateInput{Overlap: day, Reason: "routine"})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "new value differs", v.Reveal() != oldValue.Reveal(), true)
	expect(t, "generations", generationsOf(k), []string{gen(1, clk.Now().Add(day)), gen(2, old.Expires)})
	expect(t, "status", StatusOf(k, 0, true, clk.Now()), StatusRotating)

	revs := revisionsOf(t, s, "team-e")
	last := revs[len(revs)-1]
	expect(t, "rotation revision", []any{last.Change.Before.Generation, last.Change.After.Generation, last.Change.After.OldKeyExpires.Equal(clk.Now().Add(day))},
		[]any{1, 2, true})

	for _, obj := range secretsOf(t, s, "team-e") {
		e, err := decodeEntry(obj.Data["team-e"])
		if err != nil {
			t.Fatal(err)
		}

		expect(t, obj.Name+" entry", []any{e.Metadata.Name, e.Metadata.Models, e.Metadata.Expires.Equal(old.Expires)},
			[]any{"team-e", old.Models, obj.Name == "vk-team-e-2"})

		if obj.Name == "vk-team-e-2" {
			expect(t, "new generation", []any{e.KeyHash == Hash(v.Reveal()), obj.Annotations[AnnotationReason]}, []any{true, "routine"})
		}
	}

	clk.Add(200 * day)

	_, _, err = s.Rotate(ctx, admin1, "team-e", RotateInput{Overlap: 0, Reason: "late"})
	expectInvalid(t, "Rotate of an expired key", err)
}

func TestService_Revoke(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)
	ctx := t.Context()
	createKey(t, s, "team-f")

	if _, _, err := s.Rotate(ctx, admin1, "team-f", RotateInput{Overlap: 7 * day, Reason: "routine"}); err != nil {
		t.Fatal(err)
	}

	var verr *ValidationError
	if err := s.Revoke(ctx, admin1, "team-f", RevokeInput{Reason: "leak", ConfirmName: "team-g"}); !errors.As(err, &verr) {
		t.Fatalf("Revoke with a wrong confirmation = %v", err)
	}

	if err := s.Revoke(ctx, admin1, "team-f", RevokeInput{Reason: "leak", ConfirmName: "team-f"}); err != nil {
		t.Fatal(err)
	}

	if n := len(secretsOf(t, s, "team-f")); n != 0 {
		t.Errorf("%d secrets left after revoke", n)
	}

	if _, _, err := s.Get(ctx, "team-f"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after revoke = %v", err)
	}

	if err := s.Revoke(ctx, admin1, "team-f", RevokeInput{Reason: "again", ConfirmName: "team-f"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("second Revoke = %v", err)
	}

	if _, _, err := s.Create(ctx, admin1, CreateInput{Name: "team-f", Settings: validSettings()}); !errors.Is(err, ErrConflict) {
		t.Errorf("Create of a revoked name = %v, want ErrConflict", err)
	}

	actions := []Action{}
	for _, r := range revisionsOf(t, s, "team-f") {
		actions = append(actions, r.Action)
	}

	want := []Action{ActionCreated, ActionRotated, ActionRevoked, ActionRevoked, ActionCreated}
	if !slices.Equal(actions, want) {
		t.Errorf("actions = %v, want %v", actions, want)
	}
}

func TestService_RotateDuringRevoke(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)

	for i := range 8 {
		name := fmt.Sprintf("rr-%d", i)
		createKey(t, s, name)

		var rotateErr, revokeErr error

		var wg sync.WaitGroup

		wg.Go(func() {
			_, _, rotateErr = s.Rotate(t.Context(), admin1, name, RotateInput{Overlap: day, Reason: "rotate"})
		})
		wg.Go(func() {
			revokeErr = s.Revoke(t.Context(), admin2, name, RevokeInput{Reason: "revoke", ConfirmName: name})
		})
		wg.Wait()

		if rotateErr != nil && !errors.Is(rotateErr, ErrConflict) && !errors.Is(rotateErr, ErrNotFound) {
			t.Errorf("%s: Rotate = %v", name, rotateErr)
		}

		if revokeErr != nil {
			t.Errorf("%s: Revoke = %v", name, revokeErr)
		}

		if left := secretsOf(t, s, name); len(left) != 0 {
			t.Errorf("%s: %d secrets survived the revoke (rotate: %v)", name, len(left), rotateErr)
		}

		for _, r := range revisionsOf(t, s, name) {
			if r.Result == ResultPending {
				t.Errorf("%s: revision %d stayed pending", name, r.Number)
			}
		}
	}
}

func TestService_foreign(t *testing.T) {
	t.Parallel()

	s, c, _ := envService(t)
	ctx := t.Context()

	obj := &corev1.Secret{
		Name: "hand-made", Namespace: s.opts.Namespace, Labels: map[string]string{DefaultSelectorKey: "true"},
		Data: map[string][]byte{"x": []byte(`{"key":"vk-raw","metadata":{"name":"legacy","models":["low"]}}`)},
	}
	if err := c.Create(ctx, obj); err != nil {
		t.Fatal(err)
	}

	createKey(t, s, "team-h")

	list, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}

	names := []string{}
	for _, k := range list {
		names = append(names, fmt.Sprintf("%s:%v", k.Name, k.Managed))
	}

	expect(t, "List()", names, []string{"legacy:false", "team-h:true"})

	_, err = s.Edit(ctx, admin1, "legacy", obj.ResourceVersion, EditInput{Reason: "x", Purpose: new("y")})
	expectError(t, "Edit of a foreign key", err, ErrForeign)

	_, _, err = s.Rotate(ctx, admin1, "legacy", RotateInput{Reason: "x"})
	expectError(t, "Rotate of a foreign key", err, ErrForeign)

	err = s.Revoke(ctx, admin1, "legacy", RevokeInput{Reason: "x", ConfirmName: "legacy"})
	expectError(t, "Revoke of a foreign key", err, ErrForeign)

	_, _, err = s.Create(ctx, admin1, CreateInput{Name: "legacy", Settings: validSettings()})
	expectError(t, "Create over a foreign name", err, ErrConflict)

	k, _, err := s.Get(ctx, "legacy")
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "status of a foreign key", StatusOf(k, 0, true, testNow), StatusForeign)
	expect(t, "revisions of a foreign name", len(revisionsOf(t, s, "legacy")), 1)
}

func TestService_Audit(t *testing.T) {
	t.Parallel()

	s, _, clk := envService(t)
	ctx := t.Context()
	createKey(t, s, "team-i")
	clk.Add(40 * day)
	createKey(t, s, "team-j")

	if _, _, err := s.Create(ctx, admin2, CreateInput{Name: "team-j", Settings: validSettings()}); err == nil {
		t.Fatal("duplicate create succeeded")
	}

	tests := []struct {
		name     string
		filter   AuditFilter
		expected []string
	}{
		{name: "all, newest first", expected: []string{"team-j.2", "team-j.1", "team-i.1"}},
		{name: "month", filter: AuditFilter{Month: "2026-12"}, expected: []string{"team-i.1"}},
		{name: "key", filter: AuditFilter{Key: "team-j"}, expected: []string{"team-j.2", "team-j.1"}},
		{name: "actor", filter: AuditFilter{Actor: "admin2"}, expected: []string{"team-j.2"}},
		{name: "refused", filter: AuditFilter{Action: "refused"}, expected: []string{"team-j.2"}},
		{name: "created", filter: AuditFilter{Action: "created"}, expected: []string{"team-j.2", "team-j.1", "team-i.1"}},
		{name: "invalid key", filter: AuditFilter{Key: "../x"}, expected: []string{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			revs, err := s.Audit(t.Context(), tt.filter)
			if err != nil {
				t.Fatal(err)
			}

			got := []string{}
			for _, r := range revs {
				got = append(got, fmt.Sprintf("%s.%d", r.Key, r.Number))
			}

			if !slices.Equal(got, tt.expected) {
				t.Errorf("Audit(%+v) = %v, want %v", tt.filter, got, tt.expected)
			}
		})
	}
}

func entryOf(t *testing.T, s *Service, name string) entry {
	t.Helper()

	secrets := secretsOf(t, s, name)
	if len(secrets) == 0 {
		t.Fatalf("no secret of %s", name)
	}

	e, err := decodeEntry(secrets[len(secrets)-1].Data[name])
	if err != nil {
		t.Fatal(err)
	}

	return e
}
