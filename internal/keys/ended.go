package keys

import (
	"context"
	"slices"
	"strings"
	"time"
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

func (s *Service) endedKey(name string, revs []Revision) Key {
	k := Key{Name: name, Managed: len(revs) > 0, Ended: ActionRemoved}
	decided, settled := false, false

	for _, r := range slices.Backward(revs) {
		if r.Result != ResultDone || r.Action == ActionRotationDue {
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

	return k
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
	}

	if st.MonthlyBudget != nil {
		v.MonthlyBudget = *st.MonthlyBudget
	}

	if st.RotationIntervalDays != nil {
		v.RotationInterval = time.Duration(*st.RotationIntervalDays) * day
	}

	return v.normalized()
}
