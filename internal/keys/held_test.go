package keys

import (
	"maps"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

func TestService_ReplacePeople(t *testing.T) {
	t.Parallel()

	s, c, _ := envService(t)
	createKey(t, s, "alpha")

	if _, _, err := s.Rotate(t.Context(), admin2, "alpha", RotateInput{Overlap: 24 * time.Hour, Reason: "new laptop"}); err != nil {
		t.Fatal(err)
	}

	h, err := s.Held(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if len(h.Secrets) != 2 || h.Secrets[1].Generation != 2 || h.Secrets[1].People.CreatedBy != "admin2" || h.Secrets[1].People.Reason != "new laptop" {
		t.Fatalf("Held() Secrets = %+v", h.Secrets)
	}

	before := secretsOf(t, s, "alpha")[1]
	next := h.Secrets[1]
	next.People = People{Owner: identity.Contact{Kind: identity.ContactSubject, Subject: "erased-1"}, CreatedBy: "erased-1"}

	if err := s.ReplacePeople(t.Context(), next); err != nil {
		t.Fatal(err)
	}

	after := secretsOf(t, s, "alpha")[1]
	expect(t, "data", string(after.Data["alpha"]), string(before.Data["alpha"]))
	expect(t, "labels", after.Labels, before.Labels)

	expected := maps.Clone(before.Annotations)
	expected[AnnotationOwner], expected[AnnotationCreatedBy] = `{"kind":"subject","subject":"erased-1"}`, "erased-1"
	delete(expected, AnnotationReason)
	delete(expected, AnnotationPurpose)
	expect(t, "annotations", after.Annotations, expected)

	expectError(t, "a second write over what was read before", s.ReplacePeople(t.Context(), next), ErrConflict)

	if err := c.Delete(t.Context(), &corev1.Secret{Name: after.Name, Namespace: after.Namespace}); err != nil {
		t.Fatal(err)
	}

	expectError(t, "a Secret removed meanwhile", s.ReplacePeople(t.Context(), next), ErrConflict)
}

func TestService_ReplaceRevision(t *testing.T) {
	t.Parallel()

	s, _, _ := envService(t)
	createKey(t, s, "alpha")

	r := revisionsOf(t, s, "alpha")[0]
	r.Actor, r.ActorSubject = "erased-1", "erased-1"

	if err := s.ReplaceRevision(t.Context(), r); err != nil {
		t.Fatal(err)
	}

	got := revisionsOf(t, s, "alpha")[0]
	expect(t, "actor", []any{got.Actor, got.ActorSubject, got.ActorIssuer, got.Action, got.Time}, []any{"erased-1", "erased-1", testIssuer, r.Action, r.Time})
	expectError(t, "a second write over what was read before", s.ReplaceRevision(t.Context(), r), ErrConflict)
}
