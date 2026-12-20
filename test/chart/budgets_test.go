package chart

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
)

func setUpBudgets(t *testing.T) (admin, portal client.Client, ns string) {
	t.Helper()

	admin, ns = env.Client(t)
	install(t, admin, render(t, ns,
		"--set", "budgets.enabled=true",
		"--set-json", `budgets.policies=[{"namespace":"`+ns+`","name":"people"}]`,
		"--set-json", `budgets.defaults=[{"descriptor":["tier","user"],"values":["small"],"amount":"20"}]`,
		"--set-json", `networkPolicy.egress.rateLimit.to=[{"podSelector":{}}]`,
		"--show-only", "templates/rbac.yaml", "--show-only", "templates/admissionpolicy.yaml", "--show-only", "templates/budgets.yaml",
	))
	portal = env.ClientAs(t, ns, serviceAccount)
	waitForPolicy(t, admin, portal, ns)

	return admin, portal, ns
}

func TestBudgets_thePortalWritesItsConfigMaps(t *testing.T) {
	t.Parallel()

	_, portal, ns := setUpBudgets(t)
	ctx := t.Context()
	s := budgets.Settings{
		Gateway: "default", Namespace: ns, PortalManaged: true,
		RateLimit: budgets.RateLimit{Namespace: ns, Name: "budget-ratelimit-default"},
	}
	store := budgets.NewStore(s, portal, portal)

	for _, units := range []int64{500, 600} {
		if _, err := store.Set(ctx, budgets.Change{Descriptor: []string{"cost_center"}, Values: []string{"CC-1"}, Units: new(units), Seen: seen(units)}); err != nil {
			t.Fatalf("set %d as the portal: %v", units, err)
		}
	}

	st, err := store.Load(ctx)
	if err != nil || len(st.Defaults) != 1 || st.Defaults[0].Units != 2_000_000 || len(st.Portal) != 1 {
		t.Fatalf("load as the portal = %+v, %v", st, err)
	}

	for range 2 {
		if _, err := budgets.WriteRendered(ctx, portal, portal, s.RateLimit, []byte("{}\n"), nil, budgets.Status{}); err != nil {
			t.Fatalf("write the rendered configuration as the portal: %v", err)
		}
	}

	if _, _, err := budgets.ReadRendered(ctx, portal, s.RateLimit); err != nil {
		t.Fatalf("read the rendered configuration as the portal: %v", err)
	}
}

func seen(units int64) *int64 {
	if units == 500 {
		return nil
	}

	return new(int64(500))
}

func TestBudgets_refused(t *testing.T) {
	t.Parallel()

	admin, portal, ns := setUpBudgets(t)
	ctx := t.Context()
	portalLabel := map[string]string{budgets.ManagedByLabel: budgets.ManagedByPortal}

	var defaults corev1.ConfigMap
	if err := admin.Get(ctx, client.ObjectKey{Namespace: ns, Name: "budget-defaults-default"}, &defaults); err != nil {
		t.Fatal(err)
	}

	defaults.Data[budgets.AmountsFile] = "[]"
	expectRefused(t, "update the defaults from Git", portal.Update(ctx, &defaults), refusedByVAP)

	expectRefused(t, "create the amounts without the portal's label",
		portal.Create(ctx, &corev1.ConfigMap{Name: "budget-amounts-default", Namespace: ns}), refusedByVAP)
	expectRefused(t, "create another gateway's amounts",
		portal.Create(ctx, &corev1.ConfigMap{Name: "budget-amounts-other", Namespace: ns, Labels: portalLabel}), refusedByVAP)
	expectRefused(t, "create a ConfigMap of defaults",
		portal.Create(ctx, &corev1.ConfigMap{Name: "budget-defaults-other", Namespace: ns, Labels: portalLabel}), refusedByVAP)
	expectRefused(t, "read another ConfigMap", portal.Get(ctx, client.ObjectKey{Namespace: ns, Name: "kube-root-ca.crt"}, &corev1.ConfigMap{}), "RBAC")

	if err := admin.Create(ctx, &corev1.ConfigMap{Name: "budget-amounts-default", Namespace: ns, Labels: portalLabel}); err != nil {
		t.Fatal(err)
	}

	expectRefused(t, "delete its own amounts", portal.Delete(ctx, &corev1.ConfigMap{Name: "budget-amounts-default", Namespace: ns}), refusedByVAP)
}

func TestBudgets_thePortalTakesOverItsConfigMapsMadeByHand(t *testing.T) {
	t.Parallel()

	admin, portal, ns := setUpBudgets(t)
	ctx := t.Context()

	hand := &corev1.ConfigMap{
		Name: "budget-amounts-default", Namespace: ns,
		Data: map[string]string{budgets.AmountsFile: "- descriptor: [cost_center]\n  values: [CC-1]\n  units: 5\n"},
	}
	if err := admin.Create(ctx, hand); err != nil {
		t.Fatal(err)
	}

	s := budgets.Settings{Gateway: "default", Namespace: ns, PortalManaged: true}
	store := budgets.NewStore(s, portal, portal)

	st, err := store.Load(ctx)
	if err != nil || !st.HandEdited {
		t.Fatalf("Load() = %+v, %v", st, err)
	}

	if err := store.Adopt(ctx, st); err != nil {
		t.Fatalf("adopt a ConfigMap made by hand as the portal: %v", err)
	}

	rendered := &corev1.ConfigMap{Name: "budget-ratelimit-default", Namespace: ns, Labels: map[string]string{budgets.ManagedByLabel: "Helm"}}
	if err := admin.Create(ctx, rendered); err != nil {
		t.Fatal(err)
	}

	if _, err := budgets.WriteRendered(ctx, portal, portal, budgets.RateLimit{Namespace: ns, Name: "budget-ratelimit-default"}, []byte("{}\n"), nil, budgets.Status{}); err != nil {
		t.Fatalf("take over the rendered ConfigMap as the portal: %v", err)
	}
}
