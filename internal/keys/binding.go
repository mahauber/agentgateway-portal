package keys

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

// SignIns returns the people signed in to the portal now, each with the subject and issuer of the
// sign-in, the name shown and the e-mail address the portal counts for the sign-in.
type SignIns func(ctx context.Context) ([]identity.Actor, error)

var portalActor = identity.Actor{Name: PortalActor}

// UnbindInput removes the binding of a key's person owner to a sign-in.
type UnbindInput struct {
	Reason string
}

// UnbindOwner removes the binding of the person owner of a key, whose newest generation must have
// resourceVersion, to a sign-in from every generation. The owner matches by e-mail address again
// until the cleanup loop binds it at the person's next sign-in.
func (s *Service) UnbindOwner(ctx context.Context, actor identity.Actor, name, resourceVersion string, in UnbindInput) (Key, error) {
	gens, err := s.lookup(ctx, name)
	if err != nil {
		return Key{}, err
	}

	if resourceVersion == "" {
		return Key{}, ErrPreconditionRequired
	}

	cur := s.managedKey(gens)
	unbound := cur.Owner.Unbound()
	rev := s.newRevision(actor, name, ActionOwnerUnbound, in.Reason)
	rev.Change.Before, rev.Change.After = &State{Owner: ownerState(cur.Owner)}, &State{Owner: ownerState(unbound)}

	if err := invalid(checkReason(in.Reason)); err != nil {
		return Key{}, s.refuse(ctx, rev, err)
	}

	if cur.ResourceVersion != resourceVersion {
		return Key{}, s.refuse(ctx, rev, conflict("the key was changed by someone else"))
	}

	if !cur.Owner.Bound() {
		return Key{}, s.refuse(ctx, rev, conflict("the owner is not bound to a sign-in"))
	}

	ctx, cancel, err := s.detach(ctx)
	if err != nil {
		return Key{}, err
	}
	defer cancel()

	if err := s.writeRevision(ctx, rev); err != nil {
		return Key{}, err
	}

	newest := gens[len(gens)-1]
	if _, err := s.updateGeneration(ctx, newest, ownerTo(unbound)); err != nil {
		result, cause := writeError(err, true)

		return Key{}, s.fail(ctx, rev, result, cause)
	}

	if err := s.updateOlder(ctx, name, newest.number, ownerTo(unbound)); err != nil {
		return Key{}, s.fail(ctx, rev, ResultFailed, err)
	}

	if err := s.finish(ctx, rev, ResultDone, nil); err != nil {
		return Key{}, err
	}

	return s.reload(ctx, name)
}

func (s *Service) bindOwner(ctx context.Context, name, resourceVersion string, to identity.Actor) error {
	gens, err := s.managedGenerations(ctx, name)
	if err != nil {
		return err
	}

	if len(gens) == 0 {
		return ErrNotFound
	}

	cur := s.managedKey(gens)

	bound, err := s.boundTo(cur, resourceVersion, to)
	if err != nil {
		return err
	}

	rev := s.newRevision(portalActor, name, ActionOwnerBound, "")
	rev.Change.Before = &State{Owner: ownerState(cur.Owner)}
	rev.Change.After = &State{Owner: ownerState(bound), SignIns: []SignIn{signInOf(to)}}

	ctx, cancel, err := s.detach(ctx)
	if err != nil {
		return err
	}
	defer cancel()

	if err := s.writeRevision(ctx, rev); err != nil {
		return err
	}

	if _, err := s.updateGeneration(ctx, gens[len(gens)-1], ownerTo(bound)); err != nil {
		return s.dropOrFail(ctx, rev, err)
	}

	if err := s.updateOlder(ctx, name, gens[len(gens)-1].number, ownerTo(bound)); err != nil {
		return s.fail(ctx, rev, ResultFailed, err)
	}

	return s.finish(ctx, rev, ResultDone, nil)
}

func (s *Service) boundTo(cur Key, resourceVersion string, to identity.Actor) (identity.Contact, error) {
	if cur.ResourceVersion != resourceVersion {
		return identity.Contact{}, conflict("the key was changed by someone else")
	}

	o := cur.Owner
	if o.Kind != identity.ContactPerson || o.Bound() || !strings.EqualFold(o.Email, to.Email) {
		return identity.Contact{}, conflict("the owner is not an unbound person of that e-mail address")
	}

	o.Subject, o.Issuer, o.BoundAt = to.Subject, to.Issuer, s.now()

	return o, nil
}

func (s *Service) dropOrFail(ctx context.Context, rev *Revision, err error) error {
	if !apierrors.IsConflict(err) && !apierrors.IsNotFound(err) {
		return s.fail(ctx, rev, ResultFailed, fmt.Errorf("keys: write secret: %w", err))
	}

	if derr := s.c.Delete(ctx, rev.obj); derr != nil && !apierrors.IsNotFound(derr) {
		return fmt.Errorf("keys: drop revision %s: %w", rev.obj.Name, derr)
	}

	return conflict("the key was changed by someone else")
}

func ownerTo(owner identity.Contact) func(*corev1.Secret, *Metadata) {
	return func(obj *corev1.Secret, _ *Metadata) {
		obj.Annotations = withAnnotation(obj.Annotations, AnnotationOwner, encodeOwner(owner))
	}
}

func ownerState(o identity.Contact) *identity.Contact {
	if o.IsZero() {
		return nil
	}

	return &o
}

func signInOf(a identity.Actor) SignIn {
	return SignIn{Subject: a.Subject, Issuer: a.Issuer, Name: a.Name}
}

func mayBeAmbiguous(k Key) bool {
	return k.Managed && k.Ended == "" && k.Owner.Kind == identity.ContactPerson && !k.Owner.Bound()
}

type ambiguity struct {
	since int
	sets  [][]SignIn
}

func ambiguityOf(revs []Revision) ambiguity {
	var a ambiguity

	for _, r := range revs {
		switch {
		case r.Action == ActionOwnerAmbiguous && (r.Result == ResultDone || r.Result == ResultPending) && r.Change.After != nil:
			a.sets = append(a.sets, r.Change.After.SignIns)
		case r.Action == ActionUpdated && r.Result == ResultDone && ownerChanged(r.Change):
			a = ambiguity{since: r.Number}
		}
	}

	return a
}

func ownerChanged(c Change) bool {
	var before, after identity.Contact

	if c.Before != nil && c.Before.Owner != nil {
		before = *c.Before.Owner
	}

	if c.After != nil && c.After.Owner != nil {
		after = *c.After.Owner
	}

	return encodeOwner(before) != encodeOwner(after)
}

func holdersOf(signIns []identity.Actor, email string) []identity.Actor {
	var out []identity.Actor

	for _, a := range signIns {
		if a.Subject == "" || a.Email == "" || !strings.EqualFold(a.Email, email) {
			continue
		}

		if !slices.ContainsFunc(out, func(o identity.Actor) bool { return o.Subject == a.Subject && o.Issuer == a.Issuer }) {
			out = append(out, a)
		}
	}

	slices.SortFunc(out, func(a, b identity.Actor) int {
		return cmp.Or(strings.Compare(a.Subject, b.Subject), strings.Compare(a.Issuer, b.Issuer))
	})

	return out
}

func sameSignIns(a, b []SignIn) bool {
	return slices.EqualFunc(a, b, func(x, y SignIn) bool { return x.Subject == y.Subject && x.Issuer == y.Issuer })
}

// MarkAmbiguousOwners sets OwnerAmbiguous on each managed key in list whose person owner is not
// bound to a sign-in and was found ambiguous since its last edit. It reads the revisions only when
// such an owner is in list.
func (s *Service) MarkAmbiguousOwners(ctx context.Context, list []Key) error {
	if !slices.ContainsFunc(list, mayBeAmbiguous) {
		return nil
	}

	revs, err := s.listRevisions(ctx, "")
	if err != nil {
		return err
	}

	byName := map[string][]Revision{}
	for _, r := range revs {
		byName[r.Key] = append(byName[r.Key], r)
	}

	for i := range list {
		list[i].OwnerAmbiguous = mayBeAmbiguous(list[i]) && len(ambiguityOf(byName[list[i].Name]).sets) > 0
	}

	return nil
}
