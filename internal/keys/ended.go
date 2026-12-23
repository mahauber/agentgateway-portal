package keys

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

// Ended returns the keys that have no Secret any more and either appear in spent, the callers
// with spend in the journal, or were revoked at or after since; sorted by name.
func (s *Service) Ended(ctx context.Context, spent []string, since time.Time) ([]Key, error) {
	live, err := s.List(ctx)
	if err != nil {
		return nil, err
	}

	revs, err := s.listRevisions(ctx, "")
	if err != nil {
		return nil, err
	}

	byName := map[string][]Revision{}
	names := map[string]bool{}

	for _, name := range spent {
		names[name] = true
	}

	for _, r := range revs {
		byName[r.Key] = append(byName[r.Key], r)

		if r.Action == ActionRevoked && r.Result == ResultDone && !r.Time.Before(since) {
			names[r.Key] = true
		}
	}

	for _, k := range live {
		delete(names, k.Name)
	}

	out := make([]Key, 0, len(names))
	for name := range names {
		out = append(out, s.endedKey(name, byName[name]))
	}

	slices.SortFunc(out, func(a, b Key) int { return strings.Compare(a.Name, b.Name) })

	return out, nil
}

// GetEnded returns a key that has no Secret any more and its revisions, newest first. A name
// with a Secret, or with neither a done revision nor spent, returns ErrNotFound.
func (s *Service) GetEnded(ctx context.Context, name string, spent bool) (Key, []Revision, error) {
	if !ValidName(name) {
		return Key{}, nil, ErrNotFound
	}

	all, err := s.List(ctx)
	if err != nil {
		return Key{}, nil, err
	}

	if slices.ContainsFunc(all, func(k Key) bool { return k.Name == name }) {
		return Key{}, nil, ErrNotFound
	}

	revs, err := s.listRevisions(ctx, name)
	if err != nil {
		return Key{}, nil, err
	}

	if !spent && !slices.ContainsFunc(revs, func(r Revision) bool { return r.Result == ResultDone }) {
		return Key{}, nil, ErrNotFound
	}

	k := s.endedKey(name, revs)
	slices.Reverse(revs)

	return k, revs, nil
}

var notEnding = []Action{ActionRotationDue, ActionOwnerBound, ActionOwnerUnbound, ActionOwnerAmbiguous}

func (s *Service) endedKey(name string, revs []Revision) Key {
	k := Key{Name: name, Managed: len(revs) > 0, Ended: ActionRemoved}
	decided, settled := false, false

	for _, r := range slices.Backward(revs) {
		if r.Result != ResultDone || slices.Contains(notEnding, r.Action) {
			continue
		}

		if !decided {
			decided = true

			if r.Action == ActionRevoked || r.Action == ActionRemoved {
				k.Ended, k.EndedAt = r.Action, r.Time
			}
		}

		if !settled && r.Change.After != nil && (r.Action == ActionCreated || r.Action == ActionUpdated) {
			settled = true
			k.Settings = settingsOf(*r.Change.After)
		}

		if r.Action == ActionCreated {
			k.CreatedBy, k.CreatedAt = r.Actor, r.Time
		}
	}

	if k.Owner.IsZero() {
		k.Owner = creator(revs)
	}

	return k
}

func creator(revs []Revision) identity.Contact {
	for _, r := range slices.Backward(revs) {
		if r.Action != ActionCreated || r.Result != ResultDone {
			continue
		}

		if r.ActorSubject == "" {
			return identity.Contact{}
		}

		return identity.Contact{Kind: identity.ContactSubject, Subject: r.ActorSubject, Issuer: r.ActorIssuer, Name: r.Actor}
	}

	return identity.Contact{}
}

func (s *Service) creatorOf(ctx context.Context, name string) (identity.Contact, error) {
	revs, err := s.listRevisions(ctx, name)
	if err != nil {
		return identity.Contact{}, err
	}

	return creator(revs), nil
}

// WithOwners gives each managed key in list that has no owner its creator, from the newest done
// created revision of its name, as Edit and Rotate store it at the key's next write. It reads the
// revisions only when a key lacks an owner.
func (s *Service) WithOwners(ctx context.Context, list []Key) error {
	if !slices.ContainsFunc(list, func(k Key) bool { return k.Managed && k.Owner.IsZero() }) {
		return nil
	}

	revs, err := s.listRevisions(ctx, "")
	if err != nil {
		return err
	}

	giveOwners(list, revs)

	return nil
}

func giveOwners(list []Key, revs []Revision) {
	byName := map[string][]Revision{}
	for _, r := range revs {
		byName[r.Key] = append(byName[r.Key], r)
	}

	for i := range list {
		if list[i].Managed && list[i].Owner.IsZero() {
			list[i].Owner = creator(byName[list[i].Name])
		}
	}
}

// Held is everything the key objects of a gateway hold: the keys that have a Secret, each with its
// owner as WithOwners gives it, and every revision by key and number. UnreadableSecrets counts the
// Secrets whose entry or owner cannot be read, the keys of which are not in Keys, and
// UnreadableRevisions the revisions that cannot be. Secrets are the Secrets of the portal's keys in
// Keys, one per generation.
type Held struct {
	Keys                []Key
	Secrets             []HeldSecret
	Revisions           []Revision
	UnreadableSecrets   int
	UnreadableRevisions int
}

// Held returns everything the key objects of the gateway hold.
func (s *Service) Held(ctx context.Context) (Held, error) {
	secrets, err := s.listSecrets(ctx)
	if err != nil {
		return Held{}, err
	}

	revs, unreadable, err := s.readRevisions(ctx, "")
	if err != nil {
		return Held{}, err
	}

	h := Held{Revisions: revs, UnreadableRevisions: unreadable}
	broken := map[string]bool{}

	for i := range secrets {
		if obj := &secrets[i]; !readable(obj) {
			h.UnreadableSecrets++
			broken[obj.Labels[LabelName]] = isManaged(obj)
		}
	}

	secrets = slices.DeleteFunc(secrets, func(obj corev1.Secret) bool {
		return !readable(&obj) || isManaged(&obj) && broken[obj.Labels[LabelName]]
	})
	h.Keys, h.Secrets = s.keysOf(secrets), heldSecrets(secrets)
	giveOwners(h.Keys, revs)

	return h, nil
}

func readable(obj *corev1.Secret) bool {
	if isManaged(obj) {
		if _, err := parseManaged(obj); err != nil {
			return false
		}
	}

	owner := obj.Annotations[AnnotationOwner]
	if owner == "" {
		return true
	}

	switch decodeOwner(owner).Kind {
	case identity.ContactPerson, identity.ContactGroup, identity.ContactSubject:
		return true
	}

	return false
}

func settingsOf(st State) Settings {
	v := Settings{
		Purpose:                   st.Purpose,
		CostCenter:                st.CostCenter,
		Models:                    slices.Clone(st.Models),
		Expires:                   st.Expires,
		RequestsPerMinute:         st.RequestsPerMinute,
		TokensPerMinute:           st.TokensPerMinute,
		BudgetMode:                st.BudgetMode,
		ThrottleRequestsPerMinute: st.ThrottleRequestsPerMinute,
		Metadata:                  maps.Clone(st.Metadata),
	}

	if st.Owner != nil {
		v.Owner = *st.Owner
	}

	if st.MonthlyBudget != nil {
		v.MonthlyBudget = *st.MonthlyBudget
	}

	if st.Alerts != nil {
		v.Alerts = Alerts{Channel: st.Alerts.Channel, BudgetThresholds: slices.Clone(st.Alerts.BudgetThresholds)}
	}

	if st.RotationIntervalDays != nil {
		v.RotationInterval = time.Duration(*st.RotationIntervalDays) * day
	}

	return v.normalized()
}
