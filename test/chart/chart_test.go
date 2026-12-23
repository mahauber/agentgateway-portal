// Package chart tests the RBAC and the admission policy of the Helm chart against an API server:
// what they refuse, and that the portal's own writes and reads pass them.
package chart

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/gateway"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/kubetest"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

const (
	chartDir       = "../../charts/agentgateway-portal"
	release        = "agentgateway-portal"
	serviceAccount = "agentgateway-portal"
	refusedByVAP   = "ValidatingAdmissionPolicy"
)

var env *kubetest.Env

func TestMain(m *testing.M) {
	e, err := kubetest.Start("../../internal/gateway/testdata/crds")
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

var testNow = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.t
}

func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.t = t
}

func render(t *testing.T, ns string, extra ...string) []*unstructured.Unstructured {
	t.Helper()

	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm missing: run the tests through mise, for example with `mise run test`")
	}

	args := []string{
		"template", release, chartDir, "--namespace", ns,
		"-f", chartDir + "/ci/minimal-values.yaml",
		"--set", "keys.namespace=" + ns, "--set", "gateway.namespace=" + ns,
	}
	args = append(args, extra...)

	var stderr bytes.Buffer

	cmd := exec.CommandContext(t.Context(), helm, args...)
	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helm template: %v: %s", err, stderr.String())
	}

	var objs []*unstructured.Unstructured

	dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(out), 4096)

	for {
		u := &unstructured.Unstructured{}
		if err := dec.Decode(&u.Object); err != nil {
			if errors.Is(err, io.EOF) {
				return objs
			}

			t.Fatal(err)
		}

		if len(u.Object) > 0 {
			objs = append(objs, u)
		}
	}
}

func install(t *testing.T, admin client.Client, objs []*unstructured.Unstructured) {
	t.Helper()

	cleanup := context.WithoutCancel(t.Context())

	for _, o := range objs {
		if err := admin.Create(t.Context(), o); err != nil {
			t.Fatalf("create %s %s: %v", o.GetKind(), o.GetName(), err)
		}

		if o.GetNamespace() == "" {
			t.Cleanup(func() {
				if err := admin.Delete(cleanup, o); err != nil && !apierrors.IsNotFound(err) {
					t.Errorf("delete %s %s: %v", o.GetKind(), o.GetName(), err)
				}
			})
		}
	}
}

func setUp(t *testing.T) (admin, portal client.Client, ns string) {
	t.Helper()

	admin, ns = env.Client(t)
	install(t, admin, render(t, ns, "--show-only", "templates/rbac.yaml", "--show-only", "templates/admissionpolicy.yaml"))
	portal = env.ClientAs(t, ns, serviceAccount)

	return admin, portal, ns
}

func eventually(t *testing.T, what string, check func() error) {
	t.Helper()

	deadline := time.Now().Add(30 * time.Second)

	for {
		err := check()
		if err == nil {
			return
		}

		if time.Now().After(deadline) {
			t.Fatalf("%s within 30s: %v", what, err)
		}

		time.Sleep(200 * time.Millisecond)
	}
}

func waitForPolicy(t *testing.T, admin, portal client.Client, ns string) {
	t.Helper()

	eventually(t, "the admission policy refused a ConfigMap of the portal", func() error {
		probe := &corev1.ConfigMap{Name: "probe", Namespace: ns}

		err := portal.Create(t.Context(), probe)
		if err != nil && strings.Contains(err.Error(), refusedByVAP) {
			return nil
		}

		if err == nil {
			if err := admin.Delete(t.Context(), probe); err != nil {
				t.Fatal(err)
			}

			return errors.New("accepted")
		}

		return err
	})
}

func expectRefused(t *testing.T, what string, err error, by string) {
	t.Helper()

	switch {
	case err == nil:
		t.Errorf("%s: accepted, want refused", what)
	case !apierrors.IsForbidden(err):
		t.Errorf("%s: %v, want forbidden", what, err)
	case by == refusedByVAP && !strings.Contains(err.Error(), refusedByVAP):
		t.Errorf("%s: %v, want refused by the admission policy", what, err)
	case by == "RBAC" && strings.Contains(err.Error(), refusedByVAP):
		t.Errorf("%s: %v, want refused by RBAC", what, err)
	}
}

func keySecret(ns, name string, typ corev1.SecretType, labels map[string]string) *corev1.Secret {
	data := map[string][]byte{"x": []byte("{}")}
	if typ == corev1.SecretTypeTLS {
		data = map[string][]byte{corev1.TLSCertKey: nil, corev1.TLSPrivateKeyKey: nil}
	}

	return &corev1.Secret{Name: name, Namespace: ns, Labels: labels, Type: typ, Data: data}
}

var managed = map[string]string{keys.LabelManagedBy: keys.ManagedByValue}

func TestAdmissionPolicy_refusesCreates(t *testing.T) {
	t.Parallel()

	admin, portal, ns := setUp(t)
	waitForPolicy(t, admin, portal, ns)

	tests := []struct {
		name string
		obj  client.Object
	}{
		{"a Secret not named vk-", keySecret(ns, "gateway-tls", corev1.SecretTypeOpaque, managed)},
		{"a key Secret without the managed-by label", keySecret(ns, "vk-team-a-1", corev1.SecretTypeOpaque, nil)},
		{"a key Secret of another managed-by", keySecret(ns, "vk-team-a-2", corev1.SecretTypeOpaque, map[string]string{keys.LabelManagedBy: "Helm"})},
		{"a key Secret of type TLS", keySecret(ns, "vk-team-a-3", corev1.SecretTypeTLS, managed)},
		{"a service account token Secret", &corev1.Secret{
			Name: "vk-team-a-4", Namespace: ns, Labels: managed, Type: corev1.SecretTypeServiceAccountToken,
			Annotations: map[string]string{corev1.ServiceAccountNameKey: "default"},
		}},
		{"a ConfigMap not named vk-<name>.v<N>", &corev1.ConfigMap{Name: "settings", Namespace: ns}},
		{"a ConfigMap named like a key Secret", &corev1.ConfigMap{Name: "vk-team-a-1", Namespace: ns}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			expectRefused(t, "create", portal.Create(t.Context(), tt.obj), refusedByVAP)
		})
	}
}

func TestAdmissionPolicy_refusesForeignObjects(t *testing.T) {
	t.Parallel()

	admin, portal, ns := setUp(t)
	waitForPolicy(t, admin, portal, ns)

	ctx := t.Context()
	tls := keySecret(ns, "gateway-tls", corev1.SecretTypeOpaque, nil)
	foreignKey := keySecret(ns, "vk-hand-made-1", corev1.SecretTypeOpaque, nil)
	other := &corev1.ConfigMap{Name: "gateway-settings", Namespace: ns}

	for _, o := range []client.Object{tls, foreignKey, other} {
		if err := admin.Create(ctx, o); err != nil {
			t.Fatalf("the admin was refused, the policy must name only the portal: %v", err)
		}
	}

	tls.Labels = managed
	foreignKey.Labels = managed

	expectRefused(t, "update a foreign Secret", portal.Update(ctx, tls), refusedByVAP)
	expectRefused(t, "adopt a foreign key Secret", portal.Update(ctx, foreignKey), refusedByVAP)
	expectRefused(t, "delete a foreign Secret", portal.Delete(ctx, keySecret(ns, "gateway-tls", "", nil)), refusedByVAP)
	expectRefused(t, "delete a foreign key Secret", portal.Delete(ctx, keySecret(ns, "vk-hand-made-1", "", nil)), refusedByVAP)
	expectRefused(t, "delete a foreign ConfigMap", portal.Delete(ctx, &corev1.ConfigMap{Name: "gateway-settings", Namespace: ns}), refusedByVAP)
	expectRefused(t, "get a Secret", portal.Get(ctx, client.ObjectKeyFromObject(tls), &corev1.Secret{}), "RBAC")
	expectRefused(t, "patch a Secret", portal.Patch(ctx, tls, client.Merge), "RBAC")
	expectRefused(t, "write in another namespace", portal.Create(ctx, keySecret("default", "vk-team-a-1", corev1.SecretTypeOpaque, managed)), "RBAC")
}

func TestAdmissionPolicy_admitsThePortal(t *testing.T) {
	t.Parallel()

	admin, portal, ns := setUp(t)
	waitForPolicy(t, admin, portal, ns)

	t.Run("keys", func(t *testing.T) {
		t.Parallel()
		runKeys(t, admin, portal, ns)
	})
	t.Run("gateway", func(t *testing.T) {
		t.Parallel()
		runGateway(t, admin, portal, ns)
	})
	t.Run("lease", func(t *testing.T) {
		t.Parallel()
		runLease(t, portal, ns)
	})
}

func replacePeople(ctx context.Context, s *keys.Service) error {
	h, err := s.Held(ctx)
	if err != nil || len(h.Secrets) == 0 || len(h.Revisions) == 0 {
		return errors.Join(fmt.Errorf("held %d Secrets and %d revisions", len(h.Secrets), len(h.Revisions)), err)
	}

	h.Secrets[0].People.CreatedBy, h.Revisions[0].Actor = "erased-1", "erased-1"

	return errors.Join(s.ReplacePeople(ctx, h.Secrets[0]), s.ReplaceRevision(ctx, h.Revisions[0]))
}

func runKeys(t *testing.T, admin, portal client.Client, ns string) {
	t.Helper()

	ctx := t.Context()
	clk := &clock{t: testNow}

	s, err := keys.New(portal, portal, keys.Options{Namespace: ns, MaxMonthlyBudget: 500 * money.PerUnit, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}

	settings := keys.Settings{
		Purpose: "batch summaries", CostCenter: "CC-1001", Models: []string{"low"},
		MonthlyBudget: 15 * money.PerUnit, Expires: testNow.AddDate(0, 3, 0),
	}
	actor := identity.Actor{Name: "admin1", Subject: "sub-admin1", Issuer: "https://id.example"}

	k, _, err := s.Create(ctx, actor, keys.CreateInput{Name: "team-a", Settings: settings})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	refuse := func() error {
		_, _, err := s.Create(ctx, actor, keys.CreateInput{Name: "team-a", Settings: settings})
		if !errors.Is(err, keys.ErrNameTaken) || strings.Contains(err.Error(), "record refusal") {
			return fmt.Errorf("a taken name: %w", err)
		}

		return nil
	}

	steps := []struct {
		name string
		run  func() error
	}{
		{"refused create", refuse},
		{"repeated refused create", refuse},
		{"edit", func() error {
			_, err := s.Edit(ctx, actor, "team-a", k.ResourceVersion, keys.EditInput{Models: []string{"low", "medium"}, Reason: "more models"})

			return err
		}},
		{"rotate", func() error {
			_, _, err := s.Rotate(ctx, actor, "team-a", keys.RotateInput{Overlap: 0, Reason: "leak"})

			return err
		}},
		{"replace the people in Secrets and revisions", func() error { return replacePeople(ctx, s) }},
		{"revoke", func() error {
			return s.Revoke(ctx, actor, "team-a", keys.RevokeInput{Reason: "done", ConfirmName: "team-a"})
		}},
		{"create", func() error {
			_, _, err := s.Create(ctx, actor, keys.CreateInput{Name: "team-b", Settings: settings})

			return err
		}},
	}

	for _, step := range steps {
		if err := step.run(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
	}

	cleaner := bindAndUnbind(t, s, actor, settings)

	for _, at := range []time.Time{settings.Expires.Add(time.Minute), settings.Expires.Add(721 * time.Hour), testNow.AddDate(0, 14, 0)} {
		clk.Set(at)

		if err := cleaner.RunOnce(ctx); err != nil {
			t.Fatalf("cleanup at %s: %v", at, err)
		}
	}

	var secrets corev1.SecretList
	if err := admin.List(ctx, &secrets, client.InNamespace(ns)); err != nil {
		t.Fatal(err)
	}

	var revisions corev1.ConfigMapList
	if err := admin.List(ctx, &revisions, client.InNamespace(ns), client.MatchingLabels{keys.LabelRevision: "true"}); err != nil {
		t.Fatal(err)
	}

	if len(secrets.Items) != 0 || len(revisions.Items) != 5 {
		t.Errorf("after cleanup: %d Secrets and %d revisions, want 0 and 5", len(secrets.Items), len(revisions.Items))
	}

	expectUnnamed(t, revisions.Items, actor)
}

func expectUnnamed(t *testing.T, revisions []corev1.ConfigMap, actor identity.Actor) {
	t.Helper()

	for _, rev := range revisions {
		if data := rev.Data["revision.json"]; strings.Contains(data, actor.Subject) {
			t.Errorf("after cleanup: %s = %s; want it without the admin", rev.Name, data)
		}
	}
}

func bindAndUnbind(t *testing.T, s *keys.Service, actor identity.Actor, settings keys.Settings) *keys.Cleaner {
	t.Helper()

	ctx := t.Context()
	person := keys.CreateInput{Name: "team-c", Settings: settings}
	person.Owner = identity.Contact{Kind: identity.ContactPerson, Email: "employee1@example.org"}

	if _, _, err := s.Create(ctx, actor, person); err != nil {
		t.Fatalf("create with a person owner: %v", err)
	}

	employee1 := identity.Actor{Name: "employee1", Subject: "sub-employee1", Issuer: "https://id.example", Email: "employee1@example.org"}
	cleaner := keys.NewCleaner(s, func(context.Context) ([]identity.SignIn, error) {
		return []identity.SignIn{{Actor: employee1, Since: testNow}}, nil
	}, slog.New(slog.DiscardHandler))

	if err := cleaner.RunOnce(ctx); err != nil {
		t.Fatalf("bind the owner: %v", err)
	}

	bound, _, err := s.Get(ctx, "team-c")
	if err != nil || !bound.Owner.Bound() {
		t.Fatalf("after binding: %+v, %v; want a bound owner", bound.Owner, err)
	}

	if _, err := s.UnbindOwner(ctx, actor, "team-c", bound.ResourceVersion, keys.UnbindInput{Reason: "provider moved"}); err != nil {
		t.Fatalf("unbind: %v", err)
	}

	return cleaner
}

func runGateway(t *testing.T, admin, portal client.Client, ns string) {
	t.Helper()

	gatewayRef := map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": "agentgateway"}

	for _, o := range []*unstructured.Unstructured{
		object("agentgateway.dev/v1alpha1", "AgentgatewayPolicy", ns, "agentgateway-portal-keys", map[string]any{
			"targetRefs": []any{gatewayRef},
			"traffic": map[string]any{"apiKeyAuthentication": map[string]any{
				"mode": "Strict", "secretSelector": map[string]any{"matchLabels": map[string]any{keys.DefaultSelectorKey: keys.DefaultSelectorValue}},
			}},
		}),
		object("gateway.networking.k8s.io/v1", "HTTPRoute", ns, "chat", map[string]any{"parentRefs": []any{map[string]any{"name": "agentgateway"}}}),
	} {
		if err := admin.Create(t.Context(), o); err != nil {
			t.Fatalf("create %s: %v", o.GetKind(), err)
		}
	}

	ch, err := gateway.New(portal, gateway.Options{
		PolicyNamespace: ns, PolicyName: "agentgateway-portal-keys", GatewayNamespace: ns, GatewayName: "agentgateway",
		SelectorKey: keys.DefaultSelectorKey, SelectorValue: keys.DefaultSelectorValue,
	})
	if err != nil {
		t.Fatal(err)
	}

	if st, err := ch.Status(t.Context()); err != nil || !st.Found {
		t.Errorf("gateway status: found %v, %v", st.Found, err)
	}

	if _, err := ch.Models(t.Context()); err != nil {
		t.Errorf("gateway models: %v", err)
	}
}

func object(apiVersion, kind, ns, name string, spec map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	u.SetAPIVersion(apiVersion)
	u.SetKind(kind)
	u.SetNamespace(ns)
	u.SetName(name)

	return u
}

func runLease(t *testing.T, portal client.Client, ns string) {
	t.Helper()

	ctx := t.Context()

	lease := &coordinationv1.Lease{Name: "agentgateway-portal", Namespace: ns}
	if err := portal.Create(ctx, lease); err != nil {
		t.Fatalf("create lease: %v", err)
	}

	if err := portal.Get(ctx, client.ObjectKeyFromObject(lease), lease); err != nil {
		t.Fatalf("get lease: %v", err)
	}

	holder := "portal-0"
	lease.Spec.HolderIdentity = &holder

	if err := portal.Update(ctx, lease); err != nil {
		t.Fatalf("update lease: %v", err)
	}
}

func TestAdmissionPolicy_disabled(t *testing.T) {
	t.Parallel()

	_, ns := env.Client(t)

	for _, o := range render(t, ns, "--set", "admissionPolicy.enabled=false") {
		if strings.HasPrefix(o.GetKind(), "ValidatingAdmissionPolicy") {
			t.Errorf("admissionPolicy.enabled=false rendered %s", o.GetKind())
		}
	}
}

func TestRBAC_gateways(t *testing.T) {
	t.Parallel()

	admin, ns := env.Client(t)
	_, local := env.Client(t)
	_, remote := env.Client(t)

	gateways := fmt.Sprintf(`gateways=[`+
		`{"name":"lab","keysNamespace":%q,"gatewayNamespace":%[1]q,"gatewayName":"agw"},`+
		`{"name":"lab-2","keysNamespace":%[1]q,"gatewayNamespace":%[1]q,"gatewayName":"agw-2"},`+
		`{"name":"staging","kubeconfigSecret":{"name":"staging"},"keysNamespace":%q,"gatewayNamespace":%[2]q,"gatewayName":"agw"}]`,
		local, remote)

	install(t, admin, render(t, ns, "--set-json", gateways, "--show-only", "templates/rbac.yaml", "--show-only", "templates/admissionpolicy.yaml"))
	portal := env.ClientAs(t, ns, serviceAccount)
	waitForPolicy(t, admin, portal, ns)

	runKeys(t, admin, portal, local)

	var secrets corev1.SecretList
	expectRefused(t, "list the Secrets of a remote gateway's namespace in this cluster",
		portal.List(t.Context(), &secrets, client.InNamespace(remote)), "RBAC")
	expectRefused(t, "write a Secret into the keys namespace of a local gateway that the admission policy refuses",
		portal.Create(t.Context(), keySecret(local, "gateway-tls", corev1.SecretTypeOpaque, managed)), refusedByVAP)
}
