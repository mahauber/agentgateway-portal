package keys

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

// CreateInput is a new key. A zero Owner makes the actor the owner; an owner of the kind subject
// without an issuer gets the actor's.
type CreateInput struct {
	Settings

	Name string
}

// Create issues a key and returns it with its value, which exists nowhere else.
func (s *Service) Create(ctx context.Context, actor identity.Actor, in CreateInput) (Key, Value, error) {
	if !ValidName(in.Name) {
		return Key{}, Value{}, invalid([]string{"name must be 1 to 42 lower-case letters, digits or dashes, starting and ending with a letter or digit"})
	}

	now := s.now()
	in.Expires = in.Expires.UTC()
	in.Models = slices.Clone(in.Models)
	in.Metadata = maps.Clone(in.Metadata)
	in.Settings = in.normalized()

	in.Owner = ownerWithIssuer(in.Owner, actor)

	rev := s.newRevision(actor, RoleAdmin, in.Name, ActionCreated, "")
	rev.Change.After = stateOf(in.Settings)

	problems := append(s.checkSettings(in.Settings), s.checkOffered(in.BudgetMode)...)
	problems = append(problems, checkNamedOwner(in.Owner)...)
	problems = append(problems, checkOwnerInput(in.Owner)...)
	problems = append(problems, s.checkInterval(in.RotationInterval)...)
	problems = append(problems, s.checkMetadata(in.Metadata, nil)...)
	problems = append(problems, s.checkAlertChannel(in.Alerts)...)

	if err := invalid(append(problems, s.checkExpires(in.Expires, now)...)); err != nil {
		return Key{}, Value{}, s.refuse(ctx, rev, err)
	}

	taken, err := s.taken(ctx, in.Name)
	if err != nil {
		return Key{}, Value{}, err
	}

	if taken {
		return Key{}, Value{}, s.refuse(ctx, rev, nameTaken())
	}

	value, err := newValue()
	if err != nil {
		return Key{}, Value{}, err
	}

	ctx, cancel, err := s.detach(ctx)
	if err != nil {
		return Key{}, Value{}, err
	}
	defer cancel()

	if err := s.writeRevision(ctx, rev); err != nil {
		return Key{}, Value{}, err
	}

	units, _ := s.budgetUnits(in.MonthlyBudget)
	meta := Metadata{
		Name:                      in.Name,
		Models:                    in.Models,
		Issued:                    now,
		Expires:                   in.Expires,
		CostCenter:                in.CostCenter,
		MonthlyBudgetUnits:        units,
		RequestsPerMinute:         in.RequestsPerMinute,
		TokensPerMinute:           in.TokensPerMinute,
		BudgetMode:                metadataMode(in.BudgetMode),
		ThrottleRequestsPerMinute: in.ThrottleRequestsPerMinute,
		Tags:                      in.Metadata,
	}
	hash := Hash(value.Reveal())

	obj, err := s.newSecret(in.Name, 1, hash, meta, map[string]string{
		AnnotationPurpose:          in.Purpose,
		AnnotationOwner:            encodeOwner(in.Owner),
		AnnotationAlerts:           encodeAlerts(in.Alerts),
		AnnotationCreatedBy:        actor.Name,
		AnnotationCreatedAt:        now.Format(time.RFC3339),
		AnnotationRotationInterval: intervalText(in.RotationInterval),
	})
	if err != nil {
		return Key{}, Value{}, s.fail(ctx, rev, ResultFailed, err)
	}

	if err := s.c.Create(ctx, obj); err != nil {
		result, cause := writeError(err, false)

		return Key{}, Value{}, s.fail(ctx, rev, result, cause)
	}

	if err := s.finish(ctx, rev, ResultDone, nil); err != nil {
		return Key{}, Value{}, err
	}

	return s.managedKey([]generation{{obj: obj, number: 1, meta: meta, hash: hash}}), value, nil
}

func ownerWithIssuer(o identity.Contact, actor identity.Actor) identity.Contact {
	switch {
	case o.IsZero():
		return actor.Contact()
	case o.Kind == identity.ContactSubject && o.Issuer == "":
		o.Issuer = actor.Issuer
	}

	return o
}

// Limits are the optional request and token limits of a key; 0 is unset.
type Limits struct {
	RequestsPerMinute int64
	TokensPerMinute   int64
}

// EditInput changes a key. Nil fields stay as they are. A ThrottleRequestsPerMinute applies in
// the budget mode budget.Throttle only; a RotationInterval of 0 ends scheduled rotation. A Metadata
// that is not nil replaces every pair of the key; an empty one removes them. Alerts that are not nil
// replace the key's; a zero Alerts stops them. An Owner of the kind person with the e-mail address
// of a person owner bound to a sign-in keeps the binding; any other Owner drops it. AsOwner makes it
// an owner's edit, taken as an owner's rotation is (RotateInput): it may set the alert channel
// only, and the key keeps its budget thresholds.
type EditInput struct {
	Owner                     *identity.Contact
	Metadata                  map[string]string
	Alerts                    *Alerts
	Purpose                   *string
	CostCenter                *string
	Models                    []string
	MonthlyBudget             *money.Units
	BudgetMode                *budget.Mode
	ThrottleRequestsPerMinute *int64
	Expires                   *time.Time
	Limits                    *Limits
	RotationInterval          *time.Duration
	Reason                    string
	AsOwner                   bool
}

func (in EditInput) ownerProblems() []string {
	if !in.AsOwner {
		return nil
	}

	other := in
	other.Alerts, other.Reason, other.AsOwner = nil, "", false

	if in.Alerts == nil || in.Alerts.BudgetThresholds != nil || !other.isEmpty() {
		return []string{"an owner changes only the alert channel"}
	}

	return nil
}

func (in EditInput) alerts(cur Alerts) Alerts {
	thresholds := in.Alerts.BudgetThresholds
	if in.AsOwner {
		thresholds = cur.BudgetThresholds
	}

	return Alerts{Channel: in.Alerts.Channel, BudgetThresholds: slices.Clone(thresholds)}
}

func (in EditInput) isEmpty() bool {
	return in.Purpose == nil && in.CostCenter == nil && in.Models == nil && in.MonthlyBudget == nil &&
		in.BudgetMode == nil && in.ThrottleRequestsPerMinute == nil && in.Expires == nil && in.Limits == nil &&
		in.RotationInterval == nil && in.Owner == nil && in.Metadata == nil && in.Alerts == nil
}

func (in EditInput) apply(v Settings) Settings {
	v.Models = slices.Clone(v.Models)
	v.Metadata = maps.Clone(v.Metadata)

	if in.Owner != nil {
		v.Owner = keptBinding(v.Owner, *in.Owner)
	}

	if in.Metadata != nil {
		v.Metadata = maps.Clone(in.Metadata)
	}

	if in.Alerts != nil {
		v.Alerts = in.alerts(v.Alerts)
	}

	if in.Purpose != nil {
		v.Purpose = *in.Purpose
	}

	if in.CostCenter != nil {
		v.CostCenter = *in.CostCenter
	}

	if in.Models != nil {
		v.Models = slices.Clone(in.Models)
	}

	if in.MonthlyBudget != nil {
		v.MonthlyBudget = *in.MonthlyBudget
	}

	if in.BudgetMode != nil {
		v.BudgetMode = *in.BudgetMode
	}

	if in.ThrottleRequestsPerMinute != nil {
		v.ThrottleRequestsPerMinute = *in.ThrottleRequestsPerMinute
	}

	if in.Expires != nil {
		v.Expires = in.Expires.UTC()
	}

	if in.Limits != nil {
		v.RequestsPerMinute, v.TokensPerMinute = in.Limits.RequestsPerMinute, in.Limits.TokensPerMinute
	}

	if in.RotationInterval != nil {
		v.RotationInterval = *in.RotationInterval
	}

	return v.normalized()
}

// Edit changes a key whose newest generation has resourceVersion. Older generations get the same
// settings but keep an expiry that is earlier than the new one.
func (s *Service) Edit(ctx context.Context, actor identity.Actor, name, resourceVersion string, in EditInput) (Key, error) {
	gens, err := s.lookup(ctx, name)
	if err != nil {
		return Key{}, err
	}

	cur := s.managedKey(gens)

	if err := s.ownedBy(ctx, actor, cur, in.AsOwner); err != nil {
		return Key{}, err
	}

	if resourceVersion == "" {
		return Key{}, ErrPreconditionRequired
	}

	next, err := s.owned(ctx, actor, name, in, in.apply(cur.Settings))
	if err != nil {
		return Key{}, err
	}

	rev := s.newRevision(actor, roleOf(in.AsOwner), name, ActionUpdated, in.Reason)
	rev.Change.Before, rev.Change.After = stateOf(cur.Settings), stateOf(next)

	err = expiredFor(in.AsOwner, cur, s.now())
	if err == nil {
		err = invalid(append(in.ownerProblems(), s.checkEdit(in, cur.Settings, next)...))
	}

	if err != nil {
		return Key{}, s.refuse(ctx, rev, err)
	}

	if cur.ResourceVersion != resourceVersion {
		return Key{}, s.refuse(ctx, rev, conflict("the key was changed by someone else"))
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
	newest.obj.ResourceVersion = resourceVersion

	if _, err := s.updateGeneration(ctx, newest, func(obj *corev1.Secret, m *Metadata) {
		obj.Annotations = withSettings(obj.Annotations, next)
		*m = s.settingsOf(newest, next, next.Expires)
	}); err != nil {
		result, cause := writeError(err, true)

		return Key{}, s.fail(ctx, rev, result, cause)
	}

	if err := s.updateOlder(ctx, name, newest.number, func(obj *corev1.Secret, m *Metadata) {
		obj.Annotations = withSettings(obj.Annotations, next)
		*m = s.settingsOf(generation{meta: *m}, next, earlier(m.Expires, next.Expires))
	}); err != nil {
		return Key{}, s.fail(ctx, rev, ResultFailed, err)
	}

	if err := s.finish(ctx, rev, ResultDone, nil); err != nil {
		return Key{}, err
	}

	return s.reload(ctx, name)
}

func (s *Service) owned(ctx context.Context, actor identity.Actor, name string, in EditInput, next Settings) (Settings, error) {
	if in.Owner != nil && !in.Owner.IsZero() {
		next.Owner = ownerWithIssuer(next.Owner, actor)
	}

	if next.Owner.IsZero() {
		creator, err := s.creatorOf(ctx, name)
		if err != nil {
			return Settings{}, err
		}

		next.Owner = creator
	}

	return next, nil
}

func (s *Service) ownedBy(ctx context.Context, actor identity.Actor, k Key, asOwner bool) error {
	if !asOwner {
		return nil
	}

	owner := k.Owner
	if owner.IsZero() {
		creator, err := s.creatorOf(ctx, k.Name)
		if err != nil {
			return err
		}

		owner = creator
	}

	if !owner.Includes(actor) {
		return ErrNotFound
	}

	return nil
}

func expiredFor(asOwner bool, k Key, now time.Time) error {
	if asOwner && !k.Expires.After(now) {
		return conflict("the key has expired")
	}

	return nil
}

func (s *Service) checkEdit(in EditInput, cur, next Settings) []string {
	problems := append(checkReason(in.Reason), s.checkSettings(next)...)
	problems = append(problems, s.checkMetadata(next.Metadata, cur.Metadata)...)

	if in.Owner != nil && in.Owner.IsZero() {
		problems = append(problems, "owner must name someone")
	}

	if in.Owner != nil && !in.Owner.IsZero() {
		problems = append(problems, checkNamedOwner(next.Owner)...)
		problems = append(problems, checkOwnerInput(*in.Owner)...)
	}

	problems = append(problems, s.checkChanged(cur, next)...)

	if in.isEmpty() {
		problems = append(problems, "nothing to change")
	}

	if in.Expires != nil {
		problems = append(problems, s.checkExpires(next.Expires, s.now())...)
	}

	return problems
}

// RotateInput rotates a key: the old generations stay valid for Overlap. AsOwner makes it the
// action of the key's owner on the page My usage: it is taken only when the owner of the key as read
// for the action, or for a key without an owner its creator, includes the actor
// (identity.Contact.Includes); a key the actor does not own answers ErrNotFound and an expired one
// is refused as a conflict.
type RotateInput struct {
	Overlap time.Duration
	Reason  string
	AsOwner bool
}

// Rotate issues a new generation of a key with the same metadata and returns its value.
func (s *Service) Rotate(ctx context.Context, actor identity.Actor, name string, in RotateInput) (Key, Value, error) {
	gens, err := s.lookup(ctx, name)
	if err != nil {
		return Key{}, Value{}, err
	}

	now := s.now()
	cur := s.managedKey(gens)

	if err := s.ownedBy(ctx, actor, cur, in.AsOwner); err != nil {
		return Key{}, Value{}, err
	}

	rev := s.newRevision(actor, roleOf(in.AsOwner), name, ActionRotated, in.Reason)
	rev.Change.Before = &State{Generation: cur.Newest().Number}

	if err := expiredFor(in.AsOwner, cur, now); err != nil {
		return Key{}, Value{}, s.refuse(ctx, rev, err)
	}

	problems := checkReason(in.Reason)
	if !slices.Contains(s.opts.RotationOverlaps, in.Overlap) {
		problems = append(problems, fmt.Sprintf("overlap must be one of %v", s.opts.RotationOverlaps))
	}

	if !cur.Expires.After(now) {
		problems = append(problems, "the key has expired; extend it before rotating")
	}

	if err := invalid(problems); err != nil {
		return Key{}, Value{}, s.refuse(ctx, rev, err)
	}

	value, err := newValue()
	if err != nil {
		return Key{}, Value{}, err
	}

	newest := gens[len(gens)-1]
	oldExpires := now.Add(in.Overlap)
	rev.Change.After = &State{Generation: newest.number + 1, OldKeyExpires: earlier(cur.Expires, oldExpires)}

	ctx, cancel, err := s.detach(ctx)
	if err != nil {
		return Key{}, Value{}, err
	}
	defer cancel()

	if err := s.writeRevision(ctx, rev); err != nil {
		return Key{}, Value{}, err
	}

	if err := s.rotate(ctx, actor, newest, value, now, oldExpires, in.Reason); err != nil {
		result, cause := writeError(err, true)
		if errors.Is(err, ErrConflict) {
			result, cause = ResultRefused, err
		}

		return Key{}, Value{}, s.fail(ctx, rev, result, cause)
	}

	if err := s.finish(ctx, rev, ResultDone, nil); err != nil {
		return Key{}, Value{}, err
	}

	k, err := s.reload(ctx, name)

	return k, value, err
}

func (s *Service) rotate(ctx context.Context, actor identity.Actor, newest generation, value Value, now, oldExpires time.Time, reason string) error {
	name := newest.meta.Name
	meta := newest.meta
	meta.Issued = now
	hash := Hash(value.Reveal())

	owner := newest.obj.Annotations[AnnotationOwner]
	if decodeOwner(owner).IsZero() {
		creator, err := s.creatorOf(ctx, name)
		if err != nil {
			return err
		}

		owner = encodeOwner(creator)
	}

	obj, err := s.newSecret(name, newest.number+1, hash, meta, map[string]string{
		AnnotationPurpose:          newest.obj.Annotations[AnnotationPurpose],
		AnnotationOwner:            owner,
		AnnotationCreatedBy:        actor.Name,
		AnnotationCreatedAt:        now.Format(time.RFC3339),
		AnnotationReason:           reason,
		AnnotationRotationInterval: newest.obj.Annotations[AnnotationRotationInterval],
		AnnotationAlerts:           newest.obj.Annotations[AnnotationAlerts],
	})
	if err != nil {
		return err
	}

	if err := s.c.Create(ctx, obj); err != nil {
		return err
	}

	cut := map[string]shortened{}
	shorten := shortenTo(oldExpires, cut)
	undo := func(cause error) error {
		return s.undoRotation(ctx, name, obj, cut, cause)
	}

	if revoked, err := s.revoking(ctx, name); err != nil || revoked {
		if err == nil {
			err = conflict("the key is being revoked")
		}

		return undo(err)
	}

	if _, err := s.updateGeneration(ctx, newest, shorten); err != nil {
		if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
			err = conflict("the key was changed during the rotation")
		}

		return undo(err)
	}

	if err := s.updateOlder(ctx, name, newest.number, shorten); err != nil {
		return undo(err)
	}

	return nil
}

type shortened struct {
	from, to time.Time
}

func shortenTo(until time.Time, cut map[string]shortened) func(*corev1.Secret, *Metadata) {
	return func(obj *corev1.Secret, m *Metadata) {
		to := earlier(m.Expires, until)
		if to.Equal(m.Expires) {
			delete(cut, obj.Name)

			return
		}

		cut[obj.Name] = shortened{from: m.Expires, to: to}
		m.Expires = to
	}
}

func (s *Service) undoRotation(ctx context.Context, name string, obj *corev1.Secret, cut map[string]shortened, cause error) error {
	errs := []error{cause}
	if err := s.restore(ctx, name, cut); err != nil {
		errs = append(errs, fmt.Errorf("restore the old expiry: %w", err))
	}

	if err := s.c.Delete(ctx, obj); err != nil && !apierrors.IsNotFound(err) {
		errs = append(errs, fmt.Errorf("remove the new generation: %w", err))
	}

	if len(errs) == 1 {
		return cause
	}

	return errors.Join(errs...)
}

func (s *Service) restore(ctx context.Context, name string, cut map[string]shortened) error {
	if len(cut) == 0 {
		return nil
	}

	for range revisionAttempts {
		gens, err := s.managedGenerations(ctx, name)
		if err != nil {
			return err
		}

		retry := false

		for _, g := range gens {
			c, ok := cut[g.obj.Name]
			if !ok || !g.meta.Expires.Equal(c.to) {
				continue
			}

			if _, err := s.updateGeneration(ctx, g, func(_ *corev1.Secret, m *Metadata) {
				m.Expires = c.from
			}); err != nil {
				if apierrors.IsConflict(err) {
					retry = true

					continue
				}

				if !apierrors.IsNotFound(err) {
					return fmt.Errorf("keys: restore %s: %w", g.obj.Name, err)
				}
			}
		}

		if !retry {
			return nil
		}
	}

	return fmt.Errorf("keys: restore older generations of %s: %w", name, ErrConflict)
}

// RevokeInput revokes a key; ConfirmName must repeat its name. AsOwner makes it an owner's
// revocation, taken as an owner's rotation is (RotateInput).
type RevokeInput struct {
	Reason      string
	ConfirmName string
	AsOwner     bool
}

// Revoke deletes every generation of a key.
func (s *Service) Revoke(ctx context.Context, actor identity.Actor, name string, in RevokeInput) error {
	gens, err := s.lookup(ctx, name)
	if err != nil {
		return err
	}

	cur := s.managedKey(gens)

	if err := s.ownedBy(ctx, actor, cur, in.AsOwner); err != nil {
		return err
	}

	rev := s.newRevision(actor, roleOf(in.AsOwner), name, ActionRevoked, in.Reason)
	rev.Change.Before = &State{Generation: gens[len(gens)-1].number}

	if err := expiredFor(in.AsOwner, cur, s.now()); err != nil {
		return s.refuse(ctx, rev, err)
	}

	problems := checkReason(in.Reason)
	if in.ConfirmName != name {
		problems = append(problems, "confirm_name must repeat the name of the key")
	}

	if err := invalid(problems); err != nil {
		return s.refuse(ctx, rev, err)
	}

	ctx, cancel, err := s.detach(ctx)
	if err != nil {
		return err
	}
	defer cancel()

	if err := s.writeRevision(ctx, rev); err != nil {
		return err
	}

	if err := s.deleteAll(ctx, name); err != nil {
		return s.fail(ctx, rev, ResultFailed, err)
	}

	return s.finish(ctx, rev, ResultDone, nil)
}

// RevokePreviousInput ends the overlap of a rotation at once. AsOwner makes it the owner's action,
// taken as an owner's rotation is (RotateInput).
type RevokePreviousInput struct {
	Reason  string
	AsOwner bool
}

// RevokePrevious sets the expiry of every older generation of a key that still works to now. The
// newest generation, which must have resourceVersion, stays as it is.
func (s *Service) RevokePrevious(ctx context.Context, actor identity.Actor, name, resourceVersion string, in RevokePreviousInput) (Key, error) {
	gens, err := s.lookup(ctx, name)
	if err != nil {
		return Key{}, err
	}

	cur := s.managedKey(gens)

	if err := s.ownedBy(ctx, actor, cur, in.AsOwner); err != nil {
		return Key{}, err
	}

	if resourceVersion == "" {
		return Key{}, ErrPreconditionRequired
	}

	now := s.now()
	newest := gens[len(gens)-1]
	rev := s.newRevision(actor, roleOf(in.AsOwner), name, ActionPreviousRevoked, in.Reason)
	rev.Change.Before = &State{Generation: newest.number, OldKeyExpires: previousExpiry(gens, now)}
	rev.Change.After = &State{Generation: newest.number, OldKeyExpires: now}

	if err := expiredFor(in.AsOwner, cur, now); err != nil {
		return Key{}, s.refuse(ctx, rev, err)
	}

	if err := invalid(checkReason(in.Reason)); err != nil {
		return Key{}, s.refuse(ctx, rev, err)
	}

	if newest.obj.ResourceVersion != resourceVersion {
		return Key{}, s.refuse(ctx, rev, conflict("the key was changed by someone else"))
	}

	if rev.Change.Before.OldKeyExpires.IsZero() {
		return Key{}, s.refuse(ctx, rev, conflict("the key has no previous key that still works"))
	}

	ctx, cancel, err := s.detach(ctx)
	if err != nil {
		return Key{}, err
	}
	defer cancel()

	if err := s.writeRevision(ctx, rev); err != nil {
		return Key{}, err
	}

	if err := s.updateOlder(ctx, name, newest.number, func(_ *corev1.Secret, m *Metadata) {
		m.Expires = earlier(m.Expires, now)
	}); err != nil {
		return Key{}, s.fail(ctx, rev, ResultFailed, err)
	}

	if err := s.finish(ctx, rev, ResultDone, nil); err != nil {
		return Key{}, err
	}

	return s.reload(ctx, name)
}

func previousExpiry(gens []generation, now time.Time) time.Time {
	var latest time.Time

	for _, g := range gens[:len(gens)-1] {
		if g.meta.Expires.After(now) && g.meta.Expires.After(latest) {
			latest = g.meta.Expires
		}
	}

	return latest
}

func (s *Service) deleteAll(ctx context.Context, name string) error {
	for range revisionAttempts {
		var list corev1.SecretList
		if err := s.r.List(ctx, &list, client.InNamespace(s.opts.Namespace), client.MatchingLabels{LabelName: name, LabelManagedBy: ManagedByValue}); err != nil {
			return fmt.Errorf("keys: list secrets of %s: %w", name, err)
		}

		if len(list.Items) == 0 {
			return nil
		}

		for i := range list.Items {
			if err := s.c.Delete(ctx, &list.Items[i]); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("keys: delete %s: %w", list.Items[i].Name, err)
			}
		}
	}

	return fmt.Errorf("keys: generations of %s keep appearing", name)
}

func (s *Service) detach(ctx context.Context) (context.Context, context.CancelFunc, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("keys: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.opts.WriteTimeout)

	return ctx, cancel, nil
}

func (s *Service) reload(ctx context.Context, name string) (Key, error) {
	gens, err := s.managedGenerations(ctx, name)
	if err != nil {
		return Key{}, err
	}

	if len(gens) == 0 {
		return Key{}, ErrNotFound
	}

	return s.managedKey(gens), nil
}

func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}

	return a
}

func withSettings(ann map[string]string, v Settings) map[string]string {
	ann = withAnnotation(withAnnotation(ann, AnnotationPurpose, v.Purpose), AnnotationRotationInterval, intervalText(v.RotationInterval))

	ann = withAnnotation(ann, AnnotationAlerts, encodeAlerts(v.Alerts))

	return withAnnotation(ann, AnnotationOwner, encodeOwner(v.Owner))
}

func intervalText(d time.Duration) string {
	if d <= 0 {
		return ""
	}

	return strconv.Itoa(int(d / day))
}

func parseInterval(s string) time.Duration {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > maxIntervalDays {
		return 0
	}

	return time.Duration(n) * day
}

func withAnnotation(ann map[string]string, key, value string) map[string]string {
	if ann == nil {
		ann = map[string]string{}
	}

	if value == "" {
		delete(ann, key)
	} else {
		ann[key] = value
	}

	return ann
}
