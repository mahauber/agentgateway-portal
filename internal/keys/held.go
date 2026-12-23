package keys

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

// People are the annotations of a key's Secret that can name a person: the owner, zero for a key from
// before owners, the name of who issued this generation, why, and what the key is for.
type People struct {
	Owner     identity.Contact
	CreatedBy string
	Reason    string
	Purpose   string
}

// HeldSecret is the Secret of one generation of a key of the portal, with the people it names.
type HeldSecret struct {
	Key        string
	Generation int
	People     People

	obj *corev1.Secret
}

func heldSecrets(secrets []corev1.Secret) []HeldSecret {
	out := make([]HeldSecret, 0, len(secrets))

	for i := range secrets {
		obj := &secrets[i]
		if !isManaged(obj) {
			continue
		}

		g, err := parseManaged(obj)
		if err != nil {
			continue
		}

		out = append(out, HeldSecret{Key: g.meta.Name, Generation: g.number, obj: obj, People: People{
			Owner: decodeOwner(obj.Annotations[AnnotationOwner]), CreatedBy: obj.Annotations[AnnotationCreatedBy],
			Reason: obj.Annotations[AnnotationReason], Purpose: obj.Annotations[AnnotationPurpose],
		}})
	}

	return out
}

// ReplacePeople writes h.People, which the caller changed, into the annotations of its Secret and
// leaves everything else of it alone. It fails with ErrConflict when the Secret was changed or
// removed since Held read it.
func (s *Service) ReplacePeople(ctx context.Context, h HeldSecret) error {
	ctx, cancel, err := s.detach(ctx)
	if err != nil {
		return err
	}
	defer cancel()

	obj := h.obj.DeepCopy()
	for name, value := range map[string]string{
		AnnotationOwner: encodeOwner(h.People.Owner), AnnotationCreatedBy: h.People.CreatedBy,
		AnnotationReason: h.People.Reason, AnnotationPurpose: h.People.Purpose,
	} {
		obj.Annotations = withAnnotation(obj.Annotations, name, value)
	}

	return changedMeanwhile(s.c.Update(ctx, obj), "replace people in "+obj.Name)
}

// ReplaceRevision writes r, which the caller changed, over the revision it was read from. It fails
// with ErrConflict when that was changed or removed since.
func (s *Service) ReplaceRevision(ctx context.Context, r Revision) error {
	ctx, cancel, err := s.detach(ctx)
	if err != nil {
		return err
	}
	defer cancel()

	return changedMeanwhile(s.rewrite(ctx, r), "replace people in a revision")
}

func changedMeanwhile(err error, what string) error {
	switch {
	case err == nil:
		return nil
	case apierrors.IsConflict(err), apierrors.IsNotFound(err):
		return errors.Join(conflict("changed meanwhile"), err)
	default:
		return fmt.Errorf("keys: %s: %w", what, err)
	}
}
