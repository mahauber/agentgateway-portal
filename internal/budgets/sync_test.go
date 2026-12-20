package budgets

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

type memoryLog struct {
	mu   sync.Mutex
	rows []AuditRow
}

func (l *memoryLog) Latest(_ context.Context, gateway string) (map[string]*int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	out := map[string]*int64{}

	for _, r := range l.rows {
		if r.Gateway == gateway {
			out[Key(r.Descriptor, r.Values)] = r.Units
		}
	}

	return out, nil
}

func (l *memoryLog) Record(_ context.Context, r AuditRow) (AuditRow, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if r.Values == nil {
		r.Values = []string{}
	}

	l.rows = append(l.rows, r)

	return r, nil
}

type fakeService struct {
	mu      sync.Mutex
	loaded  *ratelimit.Config
	down    bool
	used    map[string]uint32
	asked   []string
	batches int
	failing map[string]bool
}

func counterKey(entries []ratelimit.Entry) string {
	parts := make([]string, 0, len(entries))
	for _, e := range entries {
		parts = append(parts, e.Key+"="+e.Value)
	}

	return strings.Join(parts, ",")
}

func (f *fakeService) Addresses(context.Context) ([]string, error) {
	if f.down {
		return nil, errors.New("connection refused")
	}

	return []string{"10.0.0.1:8081", "10.0.0.2:8081"}, nil
}

func (f *fakeService) Check(_ context.Context, _, _ string, entries []ratelimit.Entry) (ratelimit.Answer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.down {
		return ratelimit.Answer{}, errors.New("connection refused")
	}

	f.asked = append(f.asked, counterKey(entries))

	if f.loaded == nil {
		return ratelimit.Answer{}, nil
	}

	units, ok := f.loaded.Lookup(entries)
	if !ok {
		return ratelimit.Answer{}, nil
	}

	used := f.used[counterKey(entries)]

	return ratelimit.Answer{Limit: &units, Monthly: true, Remaining: units - min(used, units), OverLimit: used > units}, nil
}

func (f *fakeService) CheckMany(ctx context.Context, addr, domain string, descriptors [][]ratelimit.Entry) ([]ratelimit.Answer, error) {
	f.mu.Lock()
	f.batches++
	failing := f.failing[addr]
	f.mu.Unlock()

	if failing {
		return nil, errors.New("connection refused")
	}

	out := make([]ratelimit.Answer, 0, len(descriptors))

	for _, d := range descriptors {
		a, err := f.Check(ctx, addr, domain, d)
		if err != nil {
			return nil, err
		}

		out = append(out, a)
	}

	return out, nil
}

func (f *fakeService) load(t *testing.T, data []byte) {
	t.Helper()

	cfg, err := ratelimit.Parse(data)
	if err != nil {
		t.Fatal(err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.loaded = cfg
}

type syncFixture struct {
	c       client.Client
	ns      string
	syncer  *Syncer
	service *fakeService
	log     *memoryLog
	store   *Store
	now     time.Time
}

func newSyncFixture(t *testing.T, mutate func(*Settings)) *syncFixture {
	t.Helper()

	c, ns := env.Client(t)
	settings := storeSettings(ns)
	settings.Policies = []PolicyRef{{"ns", "people"}}
	settings.Entries = mapping

	if mutate != nil {
		mutate(&settings)
	}

	f := &syncFixture{c: c, ns: ns, service: &fakeService{}, log: &memoryLog{}, now: time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)}
	f.store = NewStore(settings, c, c)
	f.syncer = &Syncer{
		Settings: settings, Store: f.store, Log: f.log, Reader: c, Writer: c, Service: f.service,
		Policies: policies{"ns/people": global("budgets", "ratelimit",
			descriptor("Tokens", "c", "", "tier", "user"),
			descriptor("Tokens", "c", "", "cost_center"),
		)},
		Logger: slog.New(slog.DiscardHandler), Interval: time.Hour, Now: func() time.Time { return f.now },
	}

	return f
}

func (f *syncFixture) sync(t *testing.T) ([]byte, Status) {
	t.Helper()

	if err := f.syncer.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}

	data, st, err := ReadRendered(t.Context(), f.c, f.syncer.Settings.RateLimit)
	if err != nil {
		t.Fatal(err)
	}

	return data, st
}

func (f *syncFixture) set(t *testing.T, c Change) {
	t.Helper()

	prev, err := f.store.Set(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := f.log.Record(t.Context(), AuditRow{Gateway: "default", Kind: KindAmount, Descriptor: c.Descriptor, Values: c.Values, Units: c.Units, PreviousUnits: prev}); err != nil {
		t.Fatal(err)
	}
}

func (f *syncFixture) defaults(t *testing.T, yaml string) {
	t.Helper()

	cm := corev1.ConfigMap{
		Namespace: f.ns, Name: "budget-defaults-default", Labels: map[string]string{ManagedByLabel: "Helm"},
		Data: map[string]string{AmountsFile: yaml},
	}
	if err := f.c.Create(t.Context(), &cm); err != nil {
		t.Fatal(err)
	}
}

func TestSyncRendersAndConfirms(t *testing.T) {
	t.Parallel()

	f := newSyncFixture(t, nil)
	f.defaults(t, "- descriptor: [tier, user]\n  values: [small]\n  units: 2000\n- descriptor: [tier, user]\n  values: [large]\n  units: 9000\n")
	f.set(t, Change{Descriptor: tierUser, Values: []string{"small"}, Units: units(2500)})
	f.set(t, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(50)})

	data, st := f.sync(t)

	cfg, err := ratelimit.Parse(data)
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		names, values []string
		want          uint32
	}{{tierUser, []string{"small", "a"}, 2500}, {tierUser, []string{"large", "a"}, 9000}, {pot, []string{"CC-1"}, 50}} {
		if got, ok := lookup(t, cfg, c.names, c.values...); !ok || got != c.want {
			t.Fatalf("Lookup(%v) = %d, %t; want %d", c.values, got, ok, c.want)
		}
	}

	if st.Error != "" || len(st.Entries) != 3 || st.RenderedAt.IsZero() {
		t.Fatalf("status = %+v", st)
	}

	checkConfirmation(t, f, data, st)
}

func checkConfirmation(t *testing.T, f *syncFixture, data []byte, st Status) {
	t.Helper()

	small := st.Entries[Key(tierUser, []string{"small"})]
	if small.Units != 2500 || !small.ConfirmedAt.IsZero() || small.Message != "not yet loaded by 2 of 2 rate limit replicas" || !strings.Contains(small.Detail, "answers no limit") {
		t.Fatalf("small before the reload = %+v", small)
	}

	f.service.load(t, data)
	f.now = f.now.Add(time.Minute)

	_, st = f.sync(t)
	for key, e := range st.Entries {
		if !e.ConfirmedAt.Equal(f.now) || e.Message != "" {
			t.Fatalf("%q after the reload = %+v", key, e)
		}
	}
}

func TestSyncTakesOverAHandEdit(t *testing.T) {
	t.Parallel()

	f := newSyncFixture(t, nil)
	f.set(t, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(50)})
	f.set(t, Change{Descriptor: pot, Values: []string{"CC-2"}, Units: units(70)})
	f.sync(t)

	cm := getCM(t, f.c, f.ns, "budget-amounts-default")
	cm.Data[AmountsFile] = "- descriptor: [cost_center]\n  values: [CC-1]\n  units: 55\n- descriptor: [cost_center]\n  values: [CC-9]\n  units: 9\n"

	if err := f.c.Update(t.Context(), &cm); err != nil {
		t.Fatal(err)
	}

	data, _ := f.sync(t)

	var outside []string

	for _, r := range f.log.rows {
		if r.Actor.Name == Outside.Name {
			outside = append(outside, r.Values[0]+" "+text(r.PreviousUnits)+" "+text(r.Units))
		}
	}

	if strings.Join(outside, "; ") != "CC-1 50 55; CC-2 70 -; CC-9 - 9" {
		t.Fatalf("rows outside the portal = %q", outside)
	}

	st, err := f.store.Load(t.Context())
	if err != nil || st.HandEdited {
		t.Fatalf("Load() after the takeover = %+v, %v", st, err)
	}

	cfg, _ := ratelimit.Parse(data)
	if got, ok := lookup(t, cfg, pot, "CC-9"); !ok || got != 9 {
		t.Fatalf("CC-9 = %d, %t", got, ok)
	}

	f.sync(t)

	if len(f.log.rows) != 5 {
		t.Fatalf("a second sync wrote rows: %d", len(f.log.rows))
	}
}

func text(u *int64) string {
	if u == nil {
		return "-"
	}

	return strconv.FormatInt(*u, 10)
}

func TestSyncKeepsTheLastConfigurationOnAnInvalidHandEdit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, value, want string
	}{
		{"a wildcard", "CC-*", "wildcard"},
		{"a control character", `"CC\x85"`, "control characters"},
		{"a non-character", `"CC\uFDD0"`, "non-characters"},
		{"a non-character of another plane", `"CC\U0001FFFF"`, "non-characters"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newSyncFixture(t, nil)
			f.set(t, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(50)})
			before, _ := f.sync(t)

			cm := getCM(t, f.c, f.ns, "budget-amounts-default")
			cm.Data[AmountsFile] = "- descriptor: [cost_center]\n  values: [" + tt.value + "]\n  units: 1\n"

			if err := f.c.Update(t.Context(), &cm); err != nil {
				t.Fatal(err)
			}

			if err := f.syncer.Sync(t.Context()); err == nil {
				t.Fatal("Sync() of invalid amounts succeeded")
			}

			after, st, err := ReadRendered(t.Context(), f.c, f.syncer.Settings.RateLimit)
			if err != nil || string(after) != string(before) || !strings.Contains(st.Error, "budget-amounts-default is invalid") || !strings.Contains(st.Error, tt.want) {
				t.Fatalf("after an invalid edit: %s, %+v", after, st)
			}

			if len(f.log.rows) != 1 {
				t.Fatalf("the invalid edit was audited: %+v", f.log.rows)
			}
		})
	}
}

func TestSyncResetsDrift(t *testing.T) {
	t.Parallel()

	f := newSyncFixture(t, nil)
	f.set(t, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(50)})
	want, _ := f.sync(t)

	cm := getCM(t, f.c, f.ns, "budget-ratelimit-default")
	cm.Data[ConfigFile] = "{\"domain\":\"budgets\",\"descriptors\":[]}\n"
	cm.Data["extra.yaml"] = "x"

	if err := f.c.Update(t.Context(), &cm); err != nil {
		t.Fatal(err)
	}

	got, _ := f.sync(t)
	cm = getCM(t, f.c, f.ns, "budget-ratelimit-default")

	if string(got) != string(want) || len(cm.Data) != 1 || cm.Labels[ManagedByLabel] != ManagedByPortal {
		t.Fatalf("after drift: %+v", cm)
	}
}

func TestSyncWithoutPortalAmounts(t *testing.T) {
	t.Parallel()

	f := newSyncFixture(t, nil)
	f.defaults(t, "- descriptor: [tier, user]\n  values: [small]\n  units: 2000\n")
	f.set(t, Change{Descriptor: tierUser, Values: []string{"small"}, Units: units(2500)})

	f.syncer.Settings.PortalManaged = false
	data, _ := f.sync(t)

	cfg, _ := ratelimit.Parse(data)
	if got, ok := lookup(t, cfg, tierUser, "small", "a"); !ok || got != 2000 {
		t.Fatalf("with portalManaged false the small tier = %d, %t; want Git's 2000", got, ok)
	}
}

func TestSyncWritesNothingWithoutPolicies(t *testing.T) {
	t.Parallel()

	f := newSyncFixture(t, func(s *Settings) { s.Policies = []PolicyRef{{"ns", "missing"}} })
	f.set(t, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(50)})

	if err := f.syncer.Sync(t.Context()); err == nil {
		t.Fatal("Sync() without policies succeeded")
	}

	data, st, err := ReadRendered(t.Context(), f.c, f.syncer.Settings.RateLimit)
	if err != nil {
		t.Fatal(err)
	}

	if string(data) != "{\"domain\":\"agentgateway-portal-unset\",\"descriptors\":[]}\n" || !strings.Contains(st.Error, "does not exist") {
		t.Fatalf("without policies: %q, %+v", data, st)
	}
}

func TestSyncWritesAValidEmptyConfigurationFirst(t *testing.T) {
	t.Parallel()

	f := newSyncFixture(t, nil)
	cm := corev1.ConfigMap{
		Namespace: f.ns, Name: "budget-amounts-default", Labels: map[string]string{ManagedByLabel: ManagedByPortal},
		Data: map[string]string{AmountsFile: "- descriptor: [cost_center]\n  values: [CC-*]\n  units: 1\n"},
	}

	if err := f.c.Create(t.Context(), &cm); err != nil {
		t.Fatal(err)
	}

	if err := f.syncer.Sync(t.Context()); err == nil {
		t.Fatal("Sync() of invalid amounts succeeded")
	}

	data, st, err := ReadRendered(t.Context(), f.c, f.syncer.Settings.RateLimit)
	if err != nil {
		t.Fatal(err)
	}

	cfg, perr := ratelimit.Parse(data)
	if perr != nil || cfg.Domain() != "budgets" || !strings.Contains(st.Error, "wildcard") {
		t.Fatalf("first configuration %q (%v), status %+v", data, perr, st)
	}
}

type deniedWriter struct {
	client.Client
}

func (w deniedWriter) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if obj.GetName() == "budget-amounts-default" {
		return errors.New("denied by the admission policy")
	}

	return w.Client.Update(ctx, obj, opts...)
}

func TestSyncShowsAFailedTakeOver(t *testing.T) {
	t.Parallel()

	f := newSyncFixture(t, nil)
	f.set(t, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(50)})
	f.sync(t)

	cm := getCM(t, f.c, f.ns, "budget-amounts-default")
	cm.Labels = nil
	cm.Data[AmountsFile] = "- descriptor: [cost_center]\n  values: [CC-1]\n  units: 60\n"

	if err := f.c.Update(t.Context(), &cm); err != nil {
		t.Fatal(err)
	}

	f.syncer.Store = NewStore(f.syncer.Settings, f.c, deniedWriter{f.c})
	if err := f.syncer.Sync(t.Context()); err == nil {
		t.Fatal("Sync() succeeded although the takeover failed")
	}

	_, st, err := ReadRendered(t.Context(), f.c, f.syncer.Settings.RateLimit)
	if err != nil || !strings.Contains(st.Error, "cannot be taken over") || !strings.Contains(st.Error, "denied") {
		t.Fatalf("status = %+v, %v", st, err)
	}
}

func TestSyncConfirmsAgain(t *testing.T) {
	t.Parallel()

	f := newSyncFixture(t, nil)
	f.set(t, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(50)})

	data, _ := f.sync(t)
	f.service.load(t, data)

	_, st := f.sync(t)
	key := Key(pot, []string{"CC-1"})
	first := st.Entries[key].ConfirmedAt

	if first.IsZero() {
		t.Fatalf("not confirmed: %+v", st.Entries[key])
	}

	f.now = f.now.Add(time.Minute)
	_, st = f.sync(t)

	if !st.Entries[key].ConfirmedAt.Equal(first) {
		t.Fatalf("a confirmed amount moved its time: %+v", st.Entries[key])
	}

	f.service.load(t, []byte("{\"domain\":\"budgets\",\"descriptors\":[]}"))
	_, st = f.sync(t)

	lost := f.now
	if e := st.Entries[key]; !e.ConfirmedAt.Equal(first) || !e.UnconfirmedSince.Equal(lost) || e.Message != "not yet loaded by 2 of 2 rate limit replicas" {
		t.Fatalf("an amount the service lost = %+v, want it unconfirmed since now", e)
	}

	f.now = f.now.Add(time.Minute)
	f.service.down = true
	_, st = f.sync(t)

	if e := st.Entries[key]; !e.UnconfirmedSince.Equal(lost) || e.Message != unreachable {
		t.Fatalf("a second failed round = %+v, want the grace counted from the first", e)
	}

	f.service.down = false
	f.service.load(t, data)
	_, st = f.sync(t)

	if e := st.Entries[key]; !e.ConfirmedAt.Equal(first) || !e.UnconfirmedSince.IsZero() || e.Message != "" {
		t.Fatalf("an amount answered again = %+v", e)
	}
}

func TestSyncWithTheServiceDown(t *testing.T) {
	t.Parallel()

	f := newSyncFixture(t, nil)
	f.service.down = true
	f.set(t, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(50)})

	_, st := f.sync(t)
	if e := st.Entries[Key(pot, []string{"CC-1"})]; !e.ConfirmedAt.IsZero() || e.Message != "the rate limit service cannot be reached" || !strings.Contains(e.Detail, "connection refused") {
		t.Fatalf("with the service down = %+v", e)
	}
}

func TestSyncTakesOverADeletedConfigMap(t *testing.T) {
	t.Parallel()

	f := newSyncFixture(t, nil)
	f.set(t, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(50)})
	f.sync(t)

	cm := getCM(t, f.c, f.ns, "budget-amounts-default")
	if err := f.c.Delete(t.Context(), &cm); err != nil {
		t.Fatal(err)
	}

	data, _ := f.sync(t)

	last := f.log.rows[len(f.log.rows)-1]
	if last.Actor.Name != Outside.Name || last.Units != nil || *last.PreviousUnits != 50 {
		t.Fatalf("the deletion was audited as %+v", last)
	}

	cfg, _ := ratelimit.Parse(data)
	if _, ok := lookup(t, cfg, pot, "CC-1"); ok {
		t.Fatal("CC-1 keeps its amount after its ConfigMap was deleted")
	}

	if st, err := f.store.Load(t.Context()); err != nil || !st.Exists || st.HandEdited {
		t.Fatalf("Load() = %+v, %v; want an empty ConfigMap of the portal", st, err)
	}
}
