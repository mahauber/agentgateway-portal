package gateway

import (
	"context"
	"fmt"
	"maps"
	"os"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/kubetest"
)

var env *kubetest.Env

func TestMain(m *testing.M) {
	e, err := kubetest.Start("testdata/crds")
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

func expect(t *testing.T, what string, got, want any) {
	t.Helper()

	if g, w := fmt.Sprint(got), fmt.Sprint(want); g != w {
		t.Errorf("%s = %s, want %s", what, g, w)
	}
}

func checker(t *testing.T, c client.Client, ns string) *Checker {
	t.Helper()

	ch, err := New(c, Options{
		PolicyNamespace:  ns,
		PolicyName:       "virtual-keys",
		GatewayNamespace: "gw",
		GatewayName:      "ai",
		ListenerName:     "direct",
		ModelNamespace:   ns,
		SelectorKey:      "agentgateway-portal.dev/key",
		SelectorValue:    "true",
		BaseURL:          "https://ai.example.com/v1",
		Now:              func() time.Time { return testNow },
	})
	if err != nil {
		t.Fatal(err)
	}

	return ch
}

func create(t *testing.T, c client.Client, obj client.Object) {
	t.Helper()

	if err := c.Create(t.Context(), obj); err != nil {
		t.Fatalf("create %s: %v", obj.GetName(), err)
	}
}

func object(t *testing.T, kind, ns, name string, spec map[string]any) *unstructured.Unstructured {
	t.Helper()

	u := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	u.SetAPIVersion(group + "/" + version)
	u.SetKind(kind)
	u.SetNamespace(ns)
	u.SetName(name)

	return u
}

func condition(typ, status string) map[string]any {
	return map[string]any{
		"type": typ, "status": status, "reason": "Test", "message": "",
		"lastTransitionTime": testNow.Format(time.RFC3339),
	}
}

func TestNew(t *testing.T) {
	t.Parallel()

	if _, err := New(nil, Options{PolicyNamespace: "keys", PolicyName: "p", GatewayNamespace: "gw"}); err == nil {
		t.Error("New accepted options without a gateway name and selector")
	}
}

func TestChecker_Status_withoutPolicy(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	ch := checker(t, c, ns)
	sel := map[string]string{"agentgateway-portal.dev/key": "true"}

	create(t, c, &corev1.Secret{Name: "a", Namespace: ns, Labels: sel, Data: map[string][]byte{"x": nil, "y": nil}})
	create(t, c, &corev1.Secret{Name: "b", Namespace: ns, Labels: sel, Data: map[string][]byte{"z": nil}})
	create(t, c, &corev1.Secret{Name: "c", Namespace: ns, Data: map[string][]byte{"other": nil}})

	st, err := ch.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "status", []any{st.Found, st.Accepted, st.KeyEntries, st.Policy, st.CheckedAt, st.Gateway, st.Listener, st.Selector, st.BaseURL},
		[]any{false, false, 3, "virtual-keys", testNow, "gw/ai", "direct", "agentgateway-portal.dev/key=true", "https://ai.example.com/v1"})
	expect(t, "message", st.Message, "the AgentgatewayPolicy "+ns+"/virtual-keys does not exist")
}

func TestChecker_Status(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	ch := checker(t, c, ns)

	p := object(t, "AgentgatewayPolicy", ns, "virtual-keys", map[string]any{
		"targetRefs": []any{map[string]any{"group": gatewayGroup, "kind": "Gateway", "name": "ai", "sectionName": "direct"}},
		"traffic": map[string]any{
			"apiKeyAuthentication": map[string]any{
				"mode":           "Strict",
				"secretSelector": map[string]any{"matchLabels": map[string]any{"agentgateway-portal.dev/key": "true"}},
			},
			"rateLimit": map[string]any{"global": map[string]any{
				"backendRef": map[string]any{"name": "ratelimit", "port": int64(8081)},
				"domain":     "ai",
				"descriptors": []any{map[string]any{
					"entries":       []any{map[string]any{"name": "virtual_key", "expression": "apiKey.name"}},
					"unit":          "Tokens",
					"limitOverride": `{"unit":"month","requestsPerUnit": int(apiKey.monthly_budget_units)}`,
				}},
			}},
		},
	})
	create(t, c, p)

	ancestor := func(section string, conds ...any) map[string]any {
		return map[string]any{
			"ancestorRef":    map[string]any{"name": "ai", "namespace": "gw", "sectionName": section},
			"controllerName": "agentgateway.dev/agentgateway",
			"conditions":     conds,
		}
	}

	p.Object["status"] = map[string]any{"ancestors": []any{
		ancestor("direct", condition("Accepted", "True"), condition("Attached", "True")),
	}}
	if err := c.Status().Update(t.Context(), p); err != nil {
		t.Fatal(err)
	}

	st, err := ch.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "status", []any{st.Found, st.Accepted, st.Attached, st.SelectorMatches, len(st.Ancestors), st.BudgetDescriptor, st.Message, len(st.ModeWarnings)},
		[]any{true, true, true, true, 1, "virtual_key", "", 0})
	expect(t, "ancestor", []any{st.Ancestors[0].Kind, st.Ancestors[0].SectionName, st.Ancestors[0].Conditions[0].Type}, []any{"Gateway", "direct", "Accepted"})

	p.Object["status"] = map[string]any{"ancestors": []any{
		ancestor("direct", condition("Accepted", "True"), condition("Attached", "True")),
		ancestor("http", condition("Accepted", "False"), condition("Attached", "True")),
	}}
	if err := c.Status().Update(t.Context(), p); err != nil {
		t.Fatal(err)
	}

	st, err = ch.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "status with a refusing ancestor", []any{st.Accepted, st.Attached, st.Message}, []any{false, true, "Accepted: Test"})
}

func httpRoute(t *testing.T, ns, name, section string, labels map[string]string) *unstructured.Unstructured {
	t.Helper()

	ref := map[string]any{"name": "ai", "namespace": "gw"}
	if section != "" {
		ref["sectionName"] = section
	}

	u := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"parentRefs": []any{ref}}}}
	u.SetAPIVersion(gatewayGroup + "/v1")
	u.SetKind("HTTPRoute")
	u.SetNamespace(ns)
	u.SetName(name)
	u.SetLabels(labels)

	return u
}

func TestChecker_Status_routeOverrides(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	ch := checker(t, c, ns)
	selector := map[string]any{"matchLabels": map[string]any{"agentgateway-portal.dev/key": "true"}}
	global := map[string]any{
		"backendRef":  map[string]any{"name": "ratelimit", "port": int64(8081)},
		"domain":      "ai",
		"descriptors": []any{map[string]any{"entries": []any{map[string]any{"name": "team", "expression": "jwt.sub"}}, "unit": "Requests"}},
	}
	routeRef := func(name string) []any {
		return []any{map[string]any{"group": gatewayGroup, "kind": "HTTPRoute", "name": name}}
	}
	authz := func(action string) map[string]any {
		a := map[string]any{"policy": map[string]any{"matchExpressions": []any{"true"}}}
		if action != "" {
			a["action"] = action
		}

		return map[string]any{"authorization": a}
	}

	keyPolicy := object(t, "AgentgatewayPolicy", ns, "virtual-keys", map[string]any{
		"targetRefs": []any{map[string]any{"group": gatewayGroup, "kind": "Gateway", "name": "ai", "sectionName": "direct"}},
		"traffic":    map[string]any{"apiKeyAuthentication": map[string]any{"mode": "Strict", "secretSelector": selector}},
	})
	create(t, c, keyPolicy)

	create(t, c, httpRoute(t, ns, "chat", "direct", nil))
	create(t, c, httpRoute(t, ns, "all-listeners", "", map[string]string{"team": "a"}))
	create(t, c, httpRoute(t, ns, "other-listener", "http", nil))

	policies := map[string]map[string]any{
		"chat-limits":  {"targetRefs": routeRef("chat"), "traffic": map[string]any{"rateLimit": map[string]any{"global": global}}},
		"chat-allow":   {"targetRefs": routeRef("chat"), "traffic": authz("")},
		"chat-require": {"targetRefs": routeRef("chat"), "traffic": authz("Require")},
		"chat-deny":    {"targetRefs": routeRef("chat"), "traffic": authz("Deny")},
		"chat-local": {"targetRefs": routeRef("chat"), "traffic": map[string]any{"rateLimit": map[string]any{
			"local": []any{map[string]any{"requests": int64(10), "unit": "Minutes"}},
		}}},
		"team-a-keys": {
			"targetSelectors": []any{map[string]any{"group": gatewayGroup, "kind": "HTTPRoute", "matchLabels": map[string]any{"team": "a"}}},
			"traffic":         map[string]any{"apiKeyAuthentication": map[string]any{"mode": "Optional", "secretSelector": selector}},
		},
		"all-conditional": {"targetRefs": routeRef("all-listeners"), "traffic": map[string]any{"rateLimit": map[string]any{
			"conditional": []any{map[string]any{"condition": "true", "policy": map[string]any{"global": global}}},
		}}},
		"other-limits": {"targetRefs": routeRef("other-listener"), "traffic": map[string]any{"rateLimit": map[string]any{"global": global}}},
	}
	for name, spec := range policies {
		create(t, c, object(t, "AgentgatewayPolicy", ns, name, spec))
	}

	st, err := ch.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	at := func(policy, route string) string {
		return "the AgentgatewayPolicy " + ns + "/" + policy + " on the HTTPRoute " + ns + "/" + route + " sets "
	}
	allow := "traffic.authorization with action Allow, which can admit a key outside its models or after its expiry"
	limits := "traffic.rateLimit.global, which replaces the budget and per-minute limits for that route"
	keyCheck := "traffic.apiKeyAuthentication, which replaces the key check for that route"

	expect(t, "warnings", st.Warnings, []string{
		at("all-conditional", "all-listeners") + limits,
		at("chat-allow", "chat") + allow,
		at("chat-limits", "chat") + limits,
		at("team-a-keys", "all-listeners") + keyCheck,
	})

	if err := unstructured.SetNestedField(keyPolicy.Object, "Override", "spec", "strategy", "inheritance"); err != nil {
		t.Fatal(err)
	}

	if err := c.Update(t.Context(), keyPolicy); err != nil {
		t.Fatal(err)
	}

	st, err = ch.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "warnings with inheritance Override", len(st.Warnings), 0)
}

func TestChecker_Status_tokenReferences(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	_, other := env.Client(t)

	ch, err := New(c, Options{
		PolicyNamespace: ns, PolicyName: "virtual-keys", GatewayNamespace: ns, GatewayName: "ai",
		SelectorKey: "agentgateway-portal.dev/key", SelectorValue: "true", Now: func() time.Time { return testNow },
	})
	if err != nil {
		t.Fatal(err)
	}

	gatewayRef := []any{map[string]any{"group": gatewayGroup, "kind": "Gateway", "name": "ai"}}
	backend := func(name, namespace string) map[string]any {
		ref := map[string]any{"group": group, "kind": "AgentgatewayBackend", "name": name}
		if namespace != "" {
			ref["namespace"] = namespace
		}

		return ref
	}
	accessLog := func(ref map[string]any) map[string]any {
		return map[string]any{"accessLog": map[string]any{"otlp": map[string]any{"backendRef": ref, "protocol": "HTTP", "path": "/v1/logs"}}}
	}
	token := func(target string) map[string]any {
		return map[string]any{
			"targetRefs": []any{map[string]any{"group": group, "kind": "AgentgatewayBackend", "name": target}},
			"backend":    map[string]any{"auth": map[string]any{"secretRef": map[string]any{"name": "token"}}},
		}
	}

	for _, p := range []*unstructured.Unstructured{
		object(t, "AgentgatewayPolicy", ns, "virtual-keys", map[string]any{
			"targetRefs": gatewayRef,
			"strategy":   map[string]any{"inheritance": "Override"},
			"traffic": map[string]any{"apiKeyAuthentication": map[string]any{
				"mode": "Strict", "secretSelector": map[string]any{"matchLabels": map[string]any{"agentgateway-portal.dev/key": "true"}},
			}},
		}),
		object(t, "AgentgatewayPolicy", ns, "access-log", map[string]any{"targetRefs": gatewayRef, "frontend": accessLog(backend("portal-otlp", ""))}),
		object(t, "AgentgatewayPolicy", ns, "otlp-token", token("portal-otlp")),
		object(t, "AgentgatewayPolicy", ns, "provider-key", token("provider")),
		object(t, "AgentgatewayPolicy", other, "borrowed-log", map[string]any{"targetRefs": gatewayRef, "frontend": accessLog(backend("portal-otlp", ns))}),
		object(t, "AgentgatewayPolicy", other, "own-log", map[string]any{"targetRefs": gatewayRef, "frontend": accessLog(backend("portal-otlp", ""))}),
		object(t, "AgentgatewayPolicy", other, "provider-log", map[string]any{"targetRefs": gatewayRef, "frontend": accessLog(backend("provider", ns))}),
	} {
		create(t, c, p)
	}

	st, err := ch.Status(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "token reference warnings", st.TokenReferences, []string{
		"the AgentgatewayPolicy " + other + "/borrowed-log references the AgentgatewayBackend " + ns + "/portal-otlp, which carries this gateway's token for the OTLP intake; " +
			"it gets the token unless the agentgateway controller runs with AGW_BACKEND_REF_GRANT_MODE=route-and-policy and no ReferenceGrant admits the reference",
	})
}

func TestChecker_Status_withoutCRDs(t *testing.T) {
	t.Parallel()

	noMatch := &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: group, Kind: "AgentgatewayPolicy"}}
	c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*unstructured.Unstructured); ok {
				return noMatch
			}

			return c.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*unstructured.UnstructuredList); ok {
				return noMatch
			}

			return c.List(ctx, list, opts...)
		},
	}).Build()

	st, err := checker(t, c, "ai").Status(t.Context())
	if err != nil {
		t.Fatalf("Status() without the agentgateway CRDs = %v, want a status that says what is missing", err)
	}

	expect(t, "message", st.Message, "the AgentgatewayPolicy ai/virtual-keys does not exist")
	expect(t, "token reference warnings", len(st.TokenReferences), 0)
}

func TestChecker_Models(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	ch := checker(t, c, ns)

	ref := func(name, section string) []any {
		r := map[string]any{"name": name, "namespace": "gw"}
		if section != "" {
			r["sectionName"] = section
		}

		return []any{r}
	}
	concrete := func(refs []any, extra map[string]any) map[string]any {
		spec := map[string]any{"parentRefs": refs, "provider": "OpenAI"}
		maps.Copy(spec, extra)

		return spec
	}

	create(t, c, object(t, "AgentgatewayModel", ns, "low", concrete(ref("ai", "direct"), nil)))
	create(t, c, object(t, "AgentgatewayModel", ns, "medium-model", concrete(ref("ai", ""), map[string]any{"match": map[string]any{"model": "medium"}})))
	create(t, c, object(t, "AgentgatewayModel", ns, "other-listener", concrete(ref("ai", "http"), nil)))
	create(t, c, object(t, "AgentgatewayModel", ns, "other-gateway", concrete(ref("web", "direct"), nil)))
	create(t, c, object(t, "AgentgatewayModel", ns, "internal", concrete(ref("ai", "direct"), map[string]any{"visibility": "Internal"})))
	create(t, c, object(t, "AgentgatewayModel", ns, "gpt", concrete(ref("ai", "direct"), map[string]any{"match": map[string]any{"model": "gpt-*"}})))

	tier := object(t, "AgentgatewayModel", ns, "high", map[string]any{
		"parentRefs":   ref("ai", "direct"),
		"virtualModel": map[string]any{"weighted": map[string]any{"targets": []any{map[string]any{"modelRef": map[string]any{"name": "low"}}}}},
	})
	create(t, c, tier)

	tier.Object["status"] = map[string]any{"parents": []any{map[string]any{
		"parentRef":      ref("ai", "direct")[0],
		"controllerName": "agentgateway.dev/agentgateway",
		"conditions":     []any{condition("Accepted", "True")},
	}}}
	if err := c.Status().Update(t.Context(), tier); err != nil {
		t.Fatal(err)
	}

	models, err := ch.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	got := []string{}
	for _, m := range models {
		got = append(got, fmt.Sprintf("%s virtual=%v accepted=%v", m.Name, m.Virtual, m.Accepted))
	}

	expect(t, "models", got, []string{"high virtual=true accepted=true", "low virtual=false accepted=false", "medium virtual=false accepted=false"})
}

func TestModeWarnings(t *testing.T) {
	t.Parallel()

	d := func(override string) descriptor { return descriptor{LimitOverride: override} }
	hardOnly := []descriptor{d(`{"unit":"month","requestsPerUnit": int(apiKey.monthly_budget_units)}`)}
	soft := []descriptor{d(`{"unit":"month","requestsPerUnit": default(apiKey.budget_mode, "hard") == "hard" ? int(apiKey.monthly_budget_units) : 4294967295}`)}
	throttle := []descriptor{soft[0], d(`{"unit":"minute","requestsPerUnit": int(apiKey.throttle_requests_per_minute)}`)}
	all := []budget.Mode{budget.Hard, budget.Soft, budget.Throttle}

	for _, tc := range []struct {
		name    string
		offered []budget.Mode
		ds      []descriptor
		want    int
	}{
		{"hard only", []budget.Mode{budget.Hard}, hardOnly, 0},
		{"soft on an old policy", []budget.Mode{budget.Hard, budget.Soft}, hardOnly, 1},
		{"soft", []budget.Mode{budget.Hard, budget.Soft}, soft, 0},
		{"throttle without its descriptor", all, soft, 1},
		{"throttle on an old policy", all, hardOnly, 2},
		{"throttle", all, throttle, 0},
		{"no rate limit", all, nil, 2},
	} {
		if got := modeWarnings(tc.offered, tc.ds); len(got) != tc.want {
			t.Errorf("%s: %v, want %d warnings", tc.name, got, tc.want)
		}
	}
}
