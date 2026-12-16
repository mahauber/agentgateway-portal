package budgets

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/kubetest"
)

var env *kubetest.Env

func TestMain(m *testing.M) {
	e, err := kubetest.Start()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	env = e
	code := m.Run()

	if err := env.Stop(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}

	os.Exit(code)
}

func storeSettings(ns string) Settings {
	return Settings{
		Gateway: "default", Namespace: ns, PortalManaged: true,
		RateLimit: RateLimit{Namespace: ns, Name: "budget-ratelimit-default"},
	}
}

func getCM(t *testing.T, c client.Client, ns, name string) corev1.ConfigMap {
	t.Helper()

	var cm corev1.ConfigMap
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: name}, &cm); err != nil {
		t.Fatal(err)
	}

	return cm
}

func TestStoreSet(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	ctx := t.Context()
	s := NewStore(storeSettings(ns), c, c)

	prev, err := s.Set(ctx, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(500)})
	if err != nil || prev != nil {
		t.Fatalf("first Set() = %v, %v", prev, err)
	}

	if _, err := s.Set(ctx, Change{Descriptor: pot, Values: []string{"CC-2"}, Units: units(700)}); err != nil {
		t.Fatal(err)
	}

	prev, err = s.Set(ctx, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(600), Seen: units(500)})
	if err != nil || prev == nil || *prev != 500 {
		t.Fatalf("change = %v, %v", prev, err)
	}

	checkSetChanges(t, s)

	cm := getCM(t, c, ns, "budget-amounts-default")
	if cm.Labels[ManagedByLabel] != ManagedByPortal || cm.Labels[AmountsLabel] != "true" ||
		cm.Data[AmountsFile] != "- descriptor:\n  - cost_center\n  units: 600\n  values:\n  - CC-1\n" {
		t.Fatalf("ConfigMap = %+v", cm)
	}
}

func checkSetChanges(t *testing.T, s *Store) {
	t.Helper()

	ctx := t.Context()

	if _, err := s.Set(ctx, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(9), Seen: units(500)}); !errors.Is(err, ErrChanged) {
		t.Fatalf("a change of what someone else changed = %v, want ErrChanged", err)
	}

	if _, err := s.Set(ctx, Change{Descriptor: pot, Values: []string{"CC-2"}, Seen: units(700)}); err != nil {
		t.Fatal(err)
	}

	st, err := s.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if st.HandEdited || st.Invalid != nil || len(st.Portal) != 1 || st.Portal[0].Units != 600 {
		t.Fatalf("Load() = %+v", st)
	}
}

func TestStoreRefuses(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	ctx := t.Context()
	s := NewStore(storeSettings(ns), c, c)

	var invalid *InvalidError
	if _, err := s.Set(ctx, Change{Descriptor: pot, Values: []string{"CC-*"}, Units: units(1)}); !errors.As(err, &invalid) {
		t.Fatalf("a wildcard = %v, want InvalidError", err)
	}

	if _, err := s.Set(ctx, Change{Descriptor: pot, Values: []string{"CC\u0085"}, Units: units(1)}); !errors.As(err, &invalid) {
		t.Fatalf("a control character = %v, want InvalidError", err)
	}

	if _, err := s.Set(ctx, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(1 << 33)}); !errors.As(err, &invalid) {
		t.Fatalf("too many units = %v, want InvalidError", err)
	}

	readOnly := storeSettings(ns)
	readOnly.PortalManaged = false

	if _, err := NewStore(readOnly, c, c).Set(ctx, Change{Descriptor: pot, Units: units(1)}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("Set() with portalManaged false = %v", err)
	}

	if _, err := s.Set(ctx, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(1)}); err != nil {
		t.Fatal(err)
	}

	cm := getCM(t, c, ns, "budget-amounts-default")
	cm.Data[AmountsFile] += "- descriptor: [cost_center]\n  values: [CC-9]\n  units: 9\n"

	if err := c.Update(ctx, &cm); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Set(ctx, Change{Descriptor: pot, Values: []string{"CC-2"}, Units: units(2)}); !errors.Is(err, ErrHandEdited) {
		t.Fatalf("Set() after a hand edit = %v, want ErrHandEdited", err)
	}

	st, err := s.Load(ctx)
	if err != nil || !st.HandEdited || len(st.Portal) != 2 {
		t.Fatalf("Load() after a hand edit = %+v, %v", st, err)
	}
}

func TestStoreRefusesALargeFile(t *testing.T) {
	t.Parallel()

	list := make([]Amount, 0, 5000)
	for i := range 5000 {
		list = append(list, amount(pot, []string{fmt.Sprintf("%05d %s", i, strings.Repeat("x", 200))}, 1))
	}

	var invalid *InvalidError
	if _, err := encodeAmounts(list); !errors.As(err, &invalid) || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("encodeAmounts() = %v", err)
	}
}

type racingWriter struct {
	client.Client

	ns    string
	races atomic.Int32
}

func (w *racingWriter) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if w.races.Add(-1) >= 0 {
		var cm corev1.ConfigMap
		if err := w.Get(ctx, client.ObjectKey{Namespace: w.ns, Name: "budget-amounts-default"}, &cm); err != nil {
			return err
		}

		other := NewStore(storeSettings(w.ns), w.Client, w.Client)

		st, err := other.Load(ctx)
		if err != nil {
			return err
		}

		var seen *int64

		for _, a := range st.Portal {
			if a.Values[0] == "CC-2" {
				seen = new(a.Units)
			}
		}

		if _, err := other.Set(ctx, Change{Descriptor: pot, Values: []string{"CC-2"}, Units: units(int64(w.races.Load()) + 100), Seen: seen}); err != nil {
			return err
		}
	}

	return w.Client.Update(ctx, obj, opts...)
}

func TestStoreRetriesAConflictOnAnotherAmount(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	ctx := t.Context()

	if _, err := NewStore(storeSettings(ns), c, c).Set(ctx, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(1)}); err != nil {
		t.Fatal(err)
	}

	w := &racingWriter{Client: c, ns: ns}
	w.races.Store(2)

	if _, err := NewStore(storeSettings(ns), c, w).Set(ctx, Change{Descriptor: pot, Values: []string{"CC-1"}, Units: units(5), Seen: units(1)}); err != nil {
		t.Fatalf("Set() racing with changes of another amount = %v", err)
	}

	st, err := NewStore(storeSettings(ns), c, c).Load(ctx)
	if err != nil || len(st.Portal) != 2 || st.Portal[0].Units != 5 || st.HandEdited {
		t.Fatalf("Load() = %+v, %v", st, err)
	}
}

func TestStoreDefaults(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	ctx := t.Context()

	cm := corev1.ConfigMap{
		Namespace: ns, Name: "budget-defaults-default", Labels: map[string]string{ManagedByLabel: "Helm"},
		Data: map[string]string{AmountsFile: "- descriptor: [tier, user]\n  values: [small]\n  units: 2000000\n"},
	}
	if err := c.Create(ctx, &cm); err != nil {
		t.Fatal(err)
	}

	st, err := NewStore(storeSettings(ns), c, c).Load(ctx)
	if err != nil || st.DefaultsInvalid != nil || st.Exists || len(st.Defaults) != 1 || st.Defaults[0].Units != 2_000_000 {
		t.Fatalf("Load() = %+v, %v", st, err)
	}

	cm.Data[AmountsFile] = "- descriptor: [tier, user]\n  value: [small]\n"
	if err := c.Update(ctx, &cm); err != nil {
		t.Fatal(err)
	}

	st, err = NewStore(storeSettings(ns), c, c).Load(ctx)
	if err != nil || st.DefaultsInvalid == nil {
		t.Fatalf("Load() of an unknown field = %+v, %v", st, err)
	}
}
