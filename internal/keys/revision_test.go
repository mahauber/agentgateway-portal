package keys

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

func editNothing(t *testing.T, s *Service, actor identity.Actor, name string) {
	t.Helper()

	k, err := s.reload(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}

	_, err = s.Edit(t.Context(), actor, name, k.ResourceVersion, EditInput{Reason: "nothing"})
	expectInvalid(t, "Edit without a change", err)
}

func refusalsOf(t *testing.T, s *Service, name string) []Revision {
	t.Helper()

	var out []Revision

	for _, r := range revisionsOf(t, s, name) {
		if r.Result == ResultRefused {
			out = append(out, r)
		}
	}

	return out
}

func timesOf(revs []Revision) int {
	n := 0
	for _, r := range revs {
		n += max(r.Count, 1)
	}

	return n
}

func TestService_refuse_repeated(t *testing.T) {
	t.Parallel()

	s, _, clk := envService(t)
	createKey(t, s, "team-a")

	first := clk.Now()

	for range 30 {
		editNothing(t, s, admin1, "team-a")

		clk.Add(time.Minute)
	}

	refused := refusalsOf(t, s, "team-a")
	if len(refused) != 1 {
		t.Fatalf("refused revisions = %d, want 1", len(refused))
	}

	r := refused[0]
	expect(t, "repeated refusal",
		[]any{r.Count, r.Time.Equal(first), r.LastTime.Equal(first.Add(29 * time.Minute)), r.Actor, r.ActorSubject, r.ActorIssuer, r.Message},
		[]any{30, true, true, "admin1", "sub-admin1", testIssuer, "nothing to change"})

	renamed := admin1
	renamed.Name = "Admin One"
	editNothing(t, s, renamed, "team-a")
	expect(t, "refusal under a new display name", []any{len(refusalsOf(t, s, "team-a")), refusalsOf(t, s, "team-a")[0].Count}, []any{1, 31})

	editNothing(t, s, admin2, "team-a")
	editNothing(t, s, identity.Actor{Name: "admin1", Subject: "sub-other", Issuer: testIssuer}, "team-a")
	editNothing(t, s, identity.Actor{Name: "admin1", Subject: "sub-admin1", Issuer: "https://other.example"}, "team-a")

	if _, _, err := s.Rotate(t.Context(), admin1, "team-a", RotateInput{Overlap: 0}); err == nil {
		t.Fatal("Rotate without a reason succeeded")
	}

	k, _ := s.reload(t.Context(), "team-a")
	if _, err := s.Edit(t.Context(), admin1, "team-a", k.ResourceVersion, EditInput{Purpose: new(""), Reason: "x"}); err == nil {
		t.Fatal("Edit to an empty purpose succeeded")
	}

	expect(t, "refused revisions of other actors, actions and messages", len(refusalsOf(t, s, "team-a")), 6)

	clk.Add(refusalWindow)

	editNothing(t, s, admin1, "team-a")
	expect(t, "refused revisions after the window", len(refusalsOf(t, s, "team-a")), 7)
}

func TestService_refuse_perActor(t *testing.T) {
	t.Parallel()

	s, _, clk := envService(t)
	ctx := t.Context()

	bad := validSettings()
	bad.Purpose = ""

	for i := range refusalsPerActor + 10 {
		_, _, err := s.Create(ctx, admin1, CreateInput{Name: fmt.Sprintf("fresh-%d", i), Settings: bad})
		expectInvalid(t, "Create without a purpose", err)

		if i >= refusalsPerActor && !errors.Is(err, ErrRefusalNotRecorded) {
			t.Errorf("Create %d = %v, want it not recorded", i, err)
		}

		clk.Add(time.Second)
	}

	all, err := s.Audit(ctx, AuditFilter{})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "recorded refusals", len(all), refusalsPerActor)

	_, _, err = s.Create(ctx, admin1, CreateInput{Name: "fresh-0", Settings: bad})
	expect(t, "repeat of a recorded refusal", []any{errors.Is(err, ErrRefusalNotRecorded), timesOf(refusalsOf(t, s, "fresh-0"))}, []any{false, 2})

	_, _, err = s.Create(ctx, admin2, CreateInput{Name: "fresh-x", Settings: bad})
	expect(t, "refusal of another actor recorded", []any{errors.Is(err, ErrRefusalNotRecorded), len(refusalsOf(t, s, "fresh-x"))}, []any{false, 1})

	createKey(t, s, "team-b")
	expect(t, "write after the limit", len(revisionsOf(t, s, "team-b")), 1)

	clk.Add(refusalWindow)

	_, _, err = s.Create(ctx, admin1, CreateInput{Name: "fresh-y", Settings: bad})
	expect(t, "refusal after the window recorded", []any{errors.Is(err, ErrRefusalNotRecorded), len(refusalsOf(t, s, "fresh-y"))}, []any{false, 1})
}

func TestService_refuse_concurrent(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)
	createKey(t, s, "team-c")

	const n = 8

	var wg sync.WaitGroup

	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			k, err := s.reload(t.Context(), "team-c")
			if err != nil {
				errs[i] = err

				return
			}

			_, errs[i] = s.Edit(t.Context(), admin1, "team-c", k.ResourceVersion, EditInput{Reason: "nothing"})
		})
	}

	wg.Wait()

	for i, err := range errs {
		if _, ok := errors.AsType[*ValidationError](err); !ok || strings.Contains(err.Error(), "record refusal") {
			t.Errorf("Edit %d = %v, want only the refusal", i, err)
		}
	}

	expect(t, "refusals counted", timesOf(refusalsOf(t, s, "team-c")), n)
}

func TestService_Audit_legacyRevision(t *testing.T) {
	t.Parallel()

	s, c, _ := envService(t)
	ctx := t.Context()

	legacy := &corev1.ConfigMap{
		Name:      revisionName("old-key", 1),
		Namespace: s.opts.Namespace,
		Labels:    map[string]string{LabelRevision: "true", LabelName: "old-key"},
		Data: map[string]string{revisionData: `{"revision":1,"time":"2026-12-01T09:00:00Z","actor":"admin1",` +
			`"action":"updated","result":"refused","change":{},"reason":"x","message":"nothing to change"}`},
	}
	if err := c.Create(ctx, legacy); err != nil {
		t.Fatal(err)
	}

	revs, err := s.Audit(ctx, AuditFilter{Key: "old-key"})
	if err != nil || len(revs) != 1 {
		t.Fatalf("Audit = %+v, %v", revs, err)
	}

	r := revs[0]
	expect(t, "legacy revision", []any{r.Actor, r.ActorSubject, r.ActorIssuer, r.Count, r.LastTime.IsZero()}, []any{"admin1", "", "", 0, true})
}
