package keys

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/retention"
)

// Cleaner is the background loop: it records the expiry of keys and the rotations that fall due,
// removes generations long expired, binds person owners to the sign-ins of their e-mail address,
// trims old revisions and removes people from the old ones it keeps of names without a Secret. It
// runs on the elected leader only.
type Cleaner struct {
	s       *Service
	signIns SignIns
	log     *slog.Logger
}

var _ manager.LeaderElectionRunnable = (*Cleaner)(nil)

var _ manager.Runnable = (*Cleaner)(nil)

var systemActor = identity.Actor{Name: SystemActor}

// NewCleaner returns the background loop of s; it binds person owners to the sign-ins signIns
// returns that began after the owner's last change, and none when signIns is nil.
func NewCleaner(s *Service, signIns SignIns, log *slog.Logger) *Cleaner {
	return &Cleaner{s: s, signIns: signIns, log: log}
}

// NeedLeaderElection reports that the loop runs on the leader only.
func (*Cleaner) NeedLeaderElection() bool {
	return true
}

// Start runs the loop every CleanupInterval until ctx ends.
func (c *Cleaner) Start(ctx context.Context) error {
	t := time.NewTicker(c.s.opts.CleanupInterval)
	defer t.Stop()

	for {
		if err := c.RunOnce(ctx); err != nil && ctx.Err() == nil {
			c.log.ErrorContext(ctx, "key cleanup", "error", err)
		}

		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// RunOnce runs one pass of the loop. Running it again, or twice at once, changes nothing more.
func (c *Cleaner) RunOnce(ctx context.Context) error {
	s := c.s
	now := s.now()

	var list corev1.SecretList
	if err := s.r.List(ctx, &list, client.InNamespace(s.opts.Namespace), client.MatchingLabels{LabelManagedBy: ManagedByValue}, client.HasLabels{LabelName}); err != nil {
		return fmt.Errorf("keys: list secrets: %w", err)
	}

	revs, err := s.listRevisions(ctx, "")
	if err != nil {
		return err
	}

	byName := map[string][]generation{}
	withSecret := map[string]bool{}

	for i := range list.Items {
		withSecret[list.Items[i].Labels[LabelName]] = true

		if g, err := parseManaged(&list.Items[i]); err == nil {
			byName[g.meta.Name] = append(byName[g.meta.Name], g)
		}
	}

	revsOf := map[string][]Revision{}
	for _, r := range revs {
		revsOf[r.Key] = append(revsOf[r.Key], r)
	}

	var errs []error

	signIns := &signInsOnce{read: c.signIns}

	for _, name := range slices.Sorted(maps.Keys(byName)) {
		errs = append(errs, c.runKey(ctx, byName[name], revsOf[name], signIns, now)...)
	}

	if signIns.err != nil {
		errs = append(errs, fmt.Errorf("keys: read sign-ins: %w", signIns.err))
	}

	errs = append(errs, c.trim(ctx, revs, withSecret, now))

	return errors.Join(errs...)
}

type signInsOnce struct {
	read SignIns
	list []identity.SignIn
	err  error
	done bool
}

func (o *signInsOnce) get(ctx context.Context) ([]identity.SignIn, error) {
	if !o.done {
		o.list, o.err = o.read(ctx)
		o.done = true
	}

	return o.list, o.err
}

func (c *Cleaner) runKey(ctx context.Context, gens []generation, revs []Revision, signIns *signInsOnce, now time.Time) []error {
	var errs []error

	slices.SortFunc(gens, func(a, b generation) int { return a.number - b.number })

	newest := gens[len(gens)-1]
	name := newest.meta.Name

	if !newest.meta.Expires.After(now) && !slices.ContainsFunc(revs, expiredMark(name, newest)) {
		errs = append(errs, c.markExpired(ctx, newest))
	}

	k := c.s.managedKey(gens)
	if k.RotationDueAt(now) && !slices.ContainsFunc(revs, rotationDueMark(name, newest)) {
		errs = append(errs, c.markRotationDue(ctx, newest, k))
	}

	removed := false

	for _, g := range gens {
		if g.meta.Expires.Before(now.Add(-c.s.opts.RemoveAfter)) {
			errs = append(errs, c.remove(ctx, g))
			removed = removed || g.number == newest.number
		}
	}

	if removed || signIns.read == nil || !unboundPerson(k) {
		return errs
	}

	if list, err := signIns.get(ctx); err == nil {
		errs = append(errs, c.bindOwner(ctx, k, revs, list))
	}

	return errs
}

func (c *Cleaner) bindOwner(ctx context.Context, k Key, revs []Revision, signIns []identity.SignIn) error {
	amb := ambiguityOf(revs)
	holders := holdersOf(signIns, k.Owner.Email, amb.counts)

	var err error

	switch {
	case len(holders) > 1 && !k.Owner.Ambiguous():
		err = c.s.markOwnerAmbiguous(ctx, k.Name, k.ResourceVersion, signInsOf(holders))
	case len(holders) > 1:
		set := signInsOf(holders)
		if !slices.ContainsFunc(amb.sets, func(s []SignIn) bool { return sameSignIns(s, set) }) {
			err = c.markAmbiguous(ctx, k, set, amb.since)
		}
	case len(holders) == 1 && !k.Owner.Ambiguous():
		err = c.s.bindOwner(ctx, k.Name, k.ResourceVersion, holders[0])
	}

	if errors.Is(err, ErrConflict) {
		return nil
	}

	return err
}

func signInsOf(holders []identity.Actor) []SignIn {
	set := make([]SignIn, 0, len(holders))
	for _, h := range holders {
		set = append(set, signInOf(h))
	}

	return set
}

func (c *Cleaner) markAmbiguous(ctx context.Context, k Key, set []SignIn, since int) error {
	rev := c.s.newRevision(portalActor, "", k.Name, ActionOwnerAmbiguous, "")
	rev.Change.Before = &State{Owner: ownerState(k.Owner)}
	rev.Change.After = &State{Owner: ownerState(k.Owner), SignIns: set}

	return c.mark(ctx, rev, func(r Revision) bool {
		return r.Key == k.Name && r.Action == ActionOwnerAmbiguous && r.Number > since &&
			(r.Result == ResultDone || r.Result == ResultPending) &&
			r.Change.After != nil && sameSignIns(r.Change.After.SignIns, set)
	})
}

func expiredMark(name string, g generation) func(Revision) bool {
	return func(r Revision) bool {
		return r.Key == name && r.Action == ActionExpired &&
			(r.Result == ResultDone || r.Result == ResultPending) &&
			r.Change.After != nil && r.Change.After.Generation == g.number &&
			r.Change.After.Expires.Equal(g.meta.Expires)
	}
}

func rotationDueMark(name string, g generation) func(Revision) bool {
	return func(r Revision) bool {
		return r.Key == name && r.Action == ActionRotationDue &&
			(r.Result == ResultDone || r.Result == ResultPending) &&
			r.Change.After != nil && r.Change.After.Generation == g.number
	}
}

func (c *Cleaner) markExpired(ctx context.Context, g generation) error {
	rev := c.s.newRevision(systemActor, "", g.meta.Name, ActionExpired, "")
	rev.Change.After = &State{
		Expires:    g.meta.Expires.UTC(),
		Generation: g.number,
	}

	return c.mark(ctx, rev, expiredMark(g.meta.Name, g))
}

func (c *Cleaner) markRotationDue(ctx context.Context, g generation, k Key) error {
	days := int(k.RotationInterval / day)
	rev := c.s.newRevision(systemActor, "", g.meta.Name, ActionRotationDue, "")
	rev.Change.After = &State{
		Generation:           g.number,
		RotationIntervalDays: &days,
		RotationDue:          k.RotationDue().UTC(),
	}

	return c.mark(ctx, rev, rotationDueMark(g.meta.Name, g))
}

func (c *Cleaner) mark(ctx context.Context, rev *Revision, same func(Revision) bool) error {
	s := c.s
	rev.Result = ResultDone

	ctx, cancel, err := s.detach(ctx)
	if err != nil {
		return err
	}
	defer cancel()

	if err := s.writeRevision(ctx, rev); err != nil {
		return err
	}

	revs, err := s.listRevisions(ctx, rev.Key)
	if err != nil {
		return err
	}

	if first := slices.IndexFunc(revs, same); first >= 0 && revs[first].Number != rev.Number {
		return c.drop(ctx, rev)
	}

	return nil
}

func (c *Cleaner) remove(ctx context.Context, g generation) error {
	s := c.s
	rev := s.newRevision(systemActor, "", g.meta.Name, ActionRemoved, "")
	rev.Change.Before = &State{Generation: g.number, Expires: g.meta.Expires.UTC()}

	ctx, cancel, err := s.detach(ctx)
	if err != nil {
		return err
	}
	defer cancel()

	if err := s.writeRevision(ctx, rev); err != nil {
		return err
	}

	pre := preconditions(g.obj)
	if err := s.c.Delete(ctx, g.obj, pre); err != nil {
		if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
			return c.drop(ctx, rev)
		}

		return s.fail(ctx, rev, ResultFailed, fmt.Errorf("keys: delete %s: %w", g.obj.Name, err))
	}

	return s.finish(ctx, rev, ResultDone, nil)
}

func (c *Cleaner) drop(ctx context.Context, r *Revision) error {
	if err := c.s.c.Delete(ctx, r.obj); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("keys: drop revision %s: %w", r.obj.Name, err)
	}

	return nil
}

func (c *Cleaner) trim(ctx context.Context, revs []Revision, withSecret map[string]bool, now time.Time) error {
	cutoff := retention.Cutoff(now, c.s.opts.AuditRetentionMonths)
	keep := map[string]int{}
	keepDone := map[string]int{}

	for _, r := range revs {
		keep[r.Key] = max(keep[r.Key], r.Number)
		if r.Result == ResultDone {
			keepDone[r.Key] = max(keepDone[r.Key], r.Number)
		}
	}

	var (
		errs []error
		kept []Revision
	)

	for i := range revs {
		r := &revs[i]
		if !r.Time.Before(cutoff) {
			continue
		}

		if r.Number == keep[r.Key] || r.Number == keepDone[r.Key] {
			if !withSecret[r.Key] {
				kept = append(kept, *r)
			}

			continue
		}

		if err := c.trimOne(ctx, r); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(append(errs, c.removePeople(ctx, kept))...)
}

func (c *Cleaner) removePeople(ctx context.Context, revs []Revision) error {
	revs = slices.DeleteFunc(revs, func(r Revision) bool { return reflect.DeepEqual(r, r.withoutPeople()) })
	if len(revs) == 0 {
		return nil
	}

	live, err := c.s.List(ctx)
	if err != nil {
		return err
	}

	var errs []error

	for _, r := range revs {
		if slices.ContainsFunc(live, func(k Key) bool { return k.Name == r.Key }) {
			continue
		}

		if err := c.removePeopleFrom(ctx, r); err != nil && !apierrors.IsConflict(err) && !apierrors.IsNotFound(err) {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

func (c *Cleaner) removePeopleFrom(ctx context.Context, r Revision) error {
	ctx, cancel, err := c.s.detach(ctx)
	if err != nil {
		return err
	}
	defer cancel()

	return c.s.rewrite(ctx, r.withoutPeople())
}

func (c *Cleaner) trimOne(ctx context.Context, r *Revision) error {
	ctx, cancel, err := c.s.detach(ctx)
	if err != nil {
		return err
	}
	defer cancel()

	if err := c.s.c.Delete(ctx, r.obj); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("keys: trim %s: %w", r.obj.Name, err)
	}

	return nil
}
