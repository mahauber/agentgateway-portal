package keys

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

// Service reads and writes keys and their revisions in the keys namespace. It writes through c
// and reads through r; r should read from the API server, not from a cache, so that the checks
// before a write see the writes of other replicas.
type Service struct {
	c    client.Client
	r    client.Reader
	opts Options
}

// New returns a service for the keys namespace of opts.
func New(c client.Client, r client.Reader, opts Options) (*Service, error) {
	o, err := opts.withDefaults()
	if err != nil {
		return nil, err
	}

	return &Service{c: c, r: r, opts: o}, nil
}

// Bounds are the namespace and the limits within which an admin issues and rotates keys. A
// MaxMonthlyBudget of zero is no limit.
type Bounds struct {
	Namespace         string
	MaxMonthlyBudget  money.Units
	MaxLifetime       time.Duration
	RemoveAfter       time.Duration
	RotationOverlaps  []time.Duration
	RotationIntervals []time.Duration
	BudgetModes       []budget.Mode
	MetadataNames     []string
	AlertChannels     []string
}

// Bounds returns the namespace and limits of the service.
func (s *Service) Bounds() Bounds {
	return Bounds{
		Namespace:         s.opts.Namespace,
		MaxMonthlyBudget:  s.opts.MaxMonthlyBudget,
		MaxLifetime:       s.opts.MaxLifetime,
		RemoveAfter:       s.opts.RemoveAfter,
		RotationOverlaps:  slices.Clone(s.opts.RotationOverlaps),
		RotationIntervals: slices.Clone(s.opts.RotationIntervals),
		BudgetModes:       slices.Clone(s.opts.BudgetModes),
		MetadataNames:     slices.Clone(s.opts.MetadataNames),
		AlertChannels:     slices.Clone(s.opts.AlertChannels),
	}
}

// BeyondMaxLifetime reports whether a key that has a Secret expires later than the maximum
// lifetime allows a new key or an edit at now, as a managed key does when the limit was lowered
// after it was issued or extended, or a key not from the portal that was written with a later
// expiry.
func (s *Service) BeyondMaxLifetime(k Key, now time.Time) bool {
	return k.Ended == "" && k.Expires.After(now.Add(s.opts.MaxLifetime))
}

func (s *Service) now() time.Time {
	return s.opts.Now().UTC().Truncate(time.Second)
}

// List returns every key in the namespace that carries the selector label, sorted by name.
func (s *Service) List(ctx context.Context) ([]Key, error) {
	secrets, err := s.listSecrets(ctx)
	if err != nil {
		return nil, err
	}

	return s.keysOf(secrets), nil
}

func (s *Service) listSecrets(ctx context.Context) ([]corev1.Secret, error) {
	var list corev1.SecretList
	if err := s.r.List(ctx, &list, client.InNamespace(s.opts.Namespace), client.MatchingLabels{s.opts.SelectorKey: s.opts.SelectorValue}); err != nil {
		return nil, fmt.Errorf("keys: list secrets: %w", err)
	}

	return list.Items, nil
}

func (s *Service) keysOf(secrets []corev1.Secret) []Key {
	managed := map[string][]generation{}

	var out []Key

	for i := range secrets {
		obj := &secrets[i]
		if isManaged(obj) {
			if g, err := parseManaged(obj); err == nil {
				managed[g.meta.Name] = append(managed[g.meta.Name], g)

				continue
			}
		}

		out = append(out, s.foreignKeys(obj)...)
	}

	for _, gens := range managed {
		out = append(out, s.managedKey(gens))
	}

	slices.SortStableFunc(out, func(a, b Key) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}

		if a.Managed != b.Managed {
			if a.Managed {
				return -1
			}

			return 1
		}

		return strings.Compare(a.Newest().Secret, b.Newest().Secret)
	})

	return out
}

// Get returns a key and its revisions, newest first. A name without a managed Secret returns
// the first foreign entry of that name. A managed key without an owner gets its creator, as
// WithOwners gives it.
func (s *Service) Get(ctx context.Context, name string) (Key, []Revision, error) {
	if !ValidName(name) {
		return Key{}, nil, ErrNotFound
	}

	all, err := s.List(ctx)
	if err != nil {
		return Key{}, nil, err
	}

	i := slices.IndexFunc(all, func(k Key) bool { return k.Name == name })
	if i < 0 {
		return Key{}, nil, ErrNotFound
	}

	revs, err := s.listRevisions(ctx, name)
	if err != nil {
		return Key{}, nil, err
	}

	k := all[i]
	if k.Managed && k.Owner.IsZero() {
		k.Owner = creator(revs)
	}

	slices.Reverse(revs)

	return k, revs, nil
}

func (s *Service) managedGenerations(ctx context.Context, name string) ([]generation, error) {
	var list corev1.SecretList
	if err := s.r.List(ctx, &list, client.InNamespace(s.opts.Namespace), client.MatchingLabels{LabelName: name, LabelManagedBy: ManagedByValue}); err != nil {
		return nil, fmt.Errorf("keys: list secrets of %s: %w", name, err)
	}

	var gens []generation

	for i := range list.Items {
		if g, err := parseManaged(&list.Items[i]); err == nil && g.meta.Name == name {
			gens = append(gens, g)
		}
	}

	slices.SortFunc(gens, func(a, b generation) int { return a.number - b.number })

	return gens, nil
}

func (s *Service) lookup(ctx context.Context, name string) ([]generation, error) {
	if !ValidName(name) {
		return nil, ErrNotFound
	}

	gens, err := s.managedGenerations(ctx, name)
	if err != nil || len(gens) > 0 {
		return gens, err
	}

	all, err := s.List(ctx)
	if err != nil {
		return nil, err
	}

	if slices.ContainsFunc(all, func(k Key) bool { return k.Name == name }) {
		return nil, ErrForeign
	}

	return nil, ErrNotFound
}

func (s *Service) taken(ctx context.Context, name string) (bool, error) {
	all, err := s.List(ctx)
	if err != nil {
		return false, err
	}

	if slices.ContainsFunc(all, func(k Key) bool { return k.Name == name }) {
		return true, nil
	}

	var list corev1.SecretList
	if err := s.r.List(ctx, &list, client.InNamespace(s.opts.Namespace), client.MatchingLabels{LabelName: name}); err != nil {
		return false, fmt.Errorf("keys: list secrets of %s: %w", name, err)
	}

	if len(list.Items) > 0 {
		return true, nil
	}

	revs, err := s.listRevisions(ctx, name)
	if err != nil {
		return false, err
	}

	return slices.ContainsFunc(revs, func(r Revision) bool { return r.Result == ResultDone }), nil
}

func (s *Service) revoking(ctx context.Context, name string) (bool, error) {
	revs, err := s.listRevisions(ctx, name)
	if err != nil {
		return false, err
	}

	return slices.ContainsFunc(revs, func(r Revision) bool {
		return r.Action == ActionRevoked && (r.Result == ResultPending || r.Result == ResultDone)
	}), nil
}

func conflict(msg string) error {
	return &ConflictError{Reason: msg}
}

func nameTaken() error {
	return &ConflictError{Reason: "the name is taken", NameTaken: true}
}

func writeError(err error, rv bool) (Result, error) {
	switch {
	case apierrors.IsAlreadyExists(err) && !rv:
		return ResultRefused, nameTaken()
	case apierrors.IsAlreadyExists(err):
		return ResultRefused, conflict("the generation exists already")
	case rv && apierrors.IsConflict(err):
		return ResultRefused, conflict("the key was changed by someone else")
	case apierrors.IsNotFound(err):
		return ResultRefused, ErrNotFound
	default:
		return ResultFailed, fmt.Errorf("keys: write secret: %w", err)
	}
}

func (s *Service) settingsOf(g generation, next Settings, expires time.Time) Metadata {
	units, _ := s.budgetUnits(next.MonthlyBudget)

	return Metadata{
		Name:                      g.meta.Name,
		Models:                    next.Models,
		Issued:                    g.meta.Issued,
		Expires:                   expires,
		CostCenter:                next.CostCenter,
		MonthlyBudgetUnits:        units,
		RequestsPerMinute:         next.RequestsPerMinute,
		TokensPerMinute:           next.TokensPerMinute,
		BudgetMode:                metadataMode(next.BudgetMode),
		ThrottleRequestsPerMinute: next.ThrottleRequestsPerMinute,
		Tags:                      maps.Clone(next.Metadata),
	}
}

func metadataMode(m budget.Mode) string {
	if m == budget.Hard {
		return ""
	}

	return string(m)
}

func (s *Service) updateGeneration(ctx context.Context, g generation, change func(*corev1.Secret, *Metadata)) (generation, error) {
	obj := g.obj.DeepCopy()
	meta := g.meta
	change(obj, &meta)

	if err := setEntry(obj, meta.Name, g.hash, meta); err != nil {
		return generation{}, err
	}

	if err := s.c.Update(ctx, obj); err != nil {
		return generation{}, err
	}

	return generation{obj: obj, number: g.number, meta: meta, hash: g.hash}, nil
}

func (s *Service) updateOlder(ctx context.Context, name string, below int, change func(*corev1.Secret, *Metadata)) error {
	for range revisionAttempts {
		gens, err := s.managedGenerations(ctx, name)
		if err != nil {
			return err
		}

		retry := false

		for _, g := range gens {
			if g.number >= below {
				continue
			}

			if _, err := s.updateGeneration(ctx, g, change); err != nil {
				if apierrors.IsConflict(err) {
					retry = true

					continue
				}

				if !apierrors.IsNotFound(err) {
					return fmt.Errorf("keys: update %s: %w", g.obj.Name, err)
				}
			}
		}

		if !retry {
			return nil
		}
	}

	return fmt.Errorf("keys: update older generations of %s: %w", name, ErrConflict)
}
