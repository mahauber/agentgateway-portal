package budgets

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

const unreachable = "the rate limit service cannot be reached"

// Outside is the actor of audit rows for amounts written outside the portal.
var Outside = identity.Actor{Name: "outside the portal"}

// Log is the audit log the syncer writes when it takes over amounts written outside the portal;
// *AuditLog is one.
type Log interface {
	Latest(ctx context.Context, gateway string) (map[string]*int64, error)
	Record(ctx context.Context, r AuditRow) (AuditRow, error)
}

// RateLimitClient asks the rate limit service; *ratelimit.Client is one.
type RateLimitClient interface {
	Asker
	Addresses(ctx context.Context) ([]string, error)
}

// Syncer renders the budgets of one gateway into the rate limit service's configuration and
// confirms them at the service. Run it on the leader only.
type Syncer struct {
	Settings Settings
	Store    *Store
	Log      Log
	// Policies reads the AgentgatewayPolicies; Reader reads the ConfigMaps without a cache.
	Policies client.Reader
	Reader   client.Reader
	Writer   client.Writer
	// Service is the rate limit service; nil asks the address of the policies' backendRef.
	Service  RateLimitClient
	Logger   *slog.Logger
	Interval time.Duration
	Now      func() time.Time
}

// Start syncs at once and then every Interval until ctx ends.
func (s *Syncer) Start(ctx context.Context) error {
	tick := time.NewTicker(s.Interval)
	defer tick.Stop()

	for {
		if err := s.Sync(ctx); err != nil && ctx.Err() == nil {
			s.Logger.WarnContext(ctx, "budgets: sync failed", "gateway", s.Settings.Gateway, "error", err)
		}

		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// Sync takes over amounts written outside the portal, renders the defaults and the amounts, writes
// the configuration unless something keeps it from doing so, and asks the service for each amount
// again. What fails it is recorded as the status's error, which the page Budgets shows.
func (s *Syncer) Sync(ctx context.Context) error {
	_, old, err := ReadRendered(ctx, s.Reader, s.Settings.RateLimit)
	if err != nil {
		return err
	}

	d, err := Discover(ctx, s.Policies, s.Settings.Policies, s.Settings.Entries, s.Settings.PersonClaim)
	if err != nil {
		return err
	}

	fallback, err := ratelimit.New(cmp.Or(d.Domain, UnsetDomain)).File()
	if err != nil {
		return err
	}

	if err := s.sync(ctx, d, old, fallback); err != nil {
		old.Error = err.Error() + "; the last configuration stays"
		_, werr := WriteRendered(ctx, s.Reader, s.Writer, s.Settings.RateLimit, nil, fallback, old)

		return errors.Join(err, werr)
	}

	return nil
}

func (s *Syncer) sync(ctx context.Context, d Discovery, old Status, fallback []byte) error {
	st, err := s.Store.Load(ctx)
	if err != nil {
		return err
	}

	if st.HandEdited && st.Invalid == nil {
		if err := s.takeOver(ctx, st); err != nil {
			return fmt.Errorf("the amounts in the ConfigMap %s/%s cannot be taken over: %w", s.Settings.Namespace, s.Settings.AmountsName(), err)
		}
	}

	if problem := s.problem(d, st); problem != "" {
		return errors.New(problem)
	}

	portal := st.Portal
	if !s.Settings.PortalManaged {
		portal = nil
	}

	cfg, outcomes := Render(d.Domain, d.Dimensions, st.Defaults, portal)

	file, err := cfg.File()
	if err != nil {
		return err
	}

	status := Status{RenderedAt: old.RenderedAt, Entries: s.entries(old, outcomes)}

	changed, err := WriteRendered(ctx, s.Reader, s.Writer, s.Settings.RateLimit, file, fallback, status)
	if err != nil {
		return err
	}

	if changed {
		status.RenderedAt = s.Now().UTC()
	}

	s.confirm(ctx, d, cfg, outcomes, &status)

	_, err = WriteRendered(ctx, s.Reader, s.Writer, s.Settings.RateLimit, file, fallback, status)

	return err
}

func (s *Syncer) problem(d Discovery, st State) string {
	var out []string

	if !d.Writable {
		out = append(out, "the budget policies do not allow a configuration: "+strings.Join(d.Warnings, "; "))
	}

	if st.Invalid != nil {
		out = append(out, fmt.Sprintf("the ConfigMap %s/%s is invalid: %v", s.Settings.Namespace, s.Settings.AmountsName(), st.Invalid))
	}

	if st.DefaultsInvalid != nil {
		out = append(out, fmt.Sprintf("the ConfigMap %s/%s is invalid: %v", s.Settings.Namespace, s.Settings.DefaultsName(), st.DefaultsInvalid))
	}

	return strings.Join(out, "; ")
}

func (s *Syncer) entries(old Status, outcomes []Outcome) map[string]EntryStatus {
	out := map[string]EntryStatus{}

	for _, o := range outcomes {
		if !o.Rendered() {
			continue
		}

		key := o.Amount.Key()
		if prev, ok := old.Entries[key]; ok && prev.Units == o.Amount.Units {
			out[key] = prev

			continue
		}

		out[key] = EntryStatus{Units: o.Amount.Units, Since: s.Now().UTC()}
	}

	return out
}

func serviceOf(settings Settings, d Discovery) *ratelimit.Client {
	return &ratelimit.Client{Target: cmp.Or(settings.RateLimit.Address, d.Service.Address())}
}

func (s *Syncer) confirm(ctx context.Context, d Discovery, cfg *ratelimit.Config, outcomes []Outcome, status *Status) {
	svc := s.Service
	if svc == nil {
		svc = serviceOf(s.Settings, d)
	}

	var amounts []Amount

	for _, o := range outcomes {
		if _, ok := status.Entries[o.Amount.Key()]; ok {
			amounts = append(amounts, o.Amount)
		}
	}

	addrs, err := svc.Addresses(ctx)
	if err == nil && len(addrs) == 0 {
		err = errors.New("the rate limit service has no address")
	}

	var found []Confirmation
	if err == nil {
		found, err = Confirm(ctx, svc, addrs, cfg, amounts)
	}

	now := s.Now().UTC()

	for i, a := range amounts {
		key := a.Key()
		e := status.Entries[key]

		c := Confirmation{Message: unreachable}
		if err != nil {
			c.Detail = err.Error()
		} else {
			c = found[i]
		}

		switch {
		case c.Confirmed:
			if e.ConfirmedAt.IsZero() {
				e.ConfirmedAt = now
			}

			e.UnconfirmedSince, e.Message, e.Detail = time.Time{}, "", ""
		default:
			if !e.ConfirmedAt.IsZero() && e.UnconfirmedSince.IsZero() {
				e.UnconfirmedSince = now
			}

			e.Message, e.Detail = c.Message, c.Detail
		}

		status.Entries[key] = e
	}
}

func (s *Syncer) takeOver(ctx context.Context, st State) error {
	latest, err := s.Log.Latest(ctx, s.Settings.Gateway)
	if err != nil {
		return err
	}

	if !st.Exists && !slices.ContainsFunc(mapValues(latest), func(u *int64) bool { return u != nil }) {
		return nil
	}

	now := map[string]Amount{}
	for _, a := range st.Portal {
		now[a.Key()] = a
	}

	month := s.Now().UTC().Format("2006-01")

	for _, row := range diff(latest, now) {
		row.Gateway, row.Kind, row.Actor, row.Month = s.Settings.Gateway, KindAmount, Outside, month
		row.Reason = fmt.Sprintf("changed in the ConfigMap %s/%s outside the portal", s.Settings.Namespace, s.Settings.AmountsName())

		if _, err := s.Log.Record(ctx, row); err != nil {
			return err
		}
	}

	return s.Store.Adopt(ctx, st)
}

func diff(latest map[string]*int64, now map[string]Amount) []AuditRow {
	var out []AuditRow

	for key, a := range now {
		if prev, ok := latest[key]; !ok || prev == nil || *prev != a.Units {
			out = append(out, AuditRow{Descriptor: a.Descriptor, Values: a.Values, Units: new(a.Units), PreviousUnits: latest[key]})
		}
	}

	for key, prev := range latest {
		if _, ok := now[key]; !ok && prev != nil {
			names, values := splitKey(key)
			out = append(out, AuditRow{Descriptor: names, Values: values, PreviousUnits: prev})
		}
	}

	slices.SortFunc(out, func(a, b AuditRow) int {
		return strings.Compare(Key(a.Descriptor, a.Values), Key(b.Descriptor, b.Values))
	})

	return out
}

func splitKey(key string) ([]string, []string) {
	names, values, _ := strings.Cut(key, "\x00")

	split := func(s string) []string {
		if s == "" {
			return []string{}
		}

		return strings.Split(s, "\x1f")
	}

	return split(names), split(values)
}

func mapValues[K comparable, V any](m map[K]V) []V {
	out := make([]V, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}

	return out
}
