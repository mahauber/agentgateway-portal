package modelsapi

import (
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/mahauber/agentgateway-portal/internal/gateway"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

type journalStub struct {
	prices  []usage.ModelPrice
	err     error
	gateway *string
}

func (j journalStub) Prices(_ context.Context, gateway string, since time.Time) ([]usage.ModelPrice, error) {
	if j.gateway != nil {
		*j.gateway = gateway + " since " + since.Format(time.DateOnly)
	}

	return j.prices, j.err
}

type modelsStub struct {
	models []gateway.ListenerModel
	err    error
}

func (m modelsStub) ListenerModels(context.Context) ([]gateway.ListenerModel, error) {
	return m.models, m.err
}

func get(t *testing.T, j Journal, gateways []Gateway, path string) *httptest.ResponseRecorder {
	t.Helper()

	api := New(j, gateways, slog.New(slog.DiscardHandler))
	api.now = func() time.Time { return testNow }

	mux := http.NewServeMux()
	api.Register(mux)

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, http.NoBody))

	return w
}

func overviewOf(t *testing.T, w *httptest.ResponseRecorder) overviewJSON {
	t.Helper()

	var out overviewJSON
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
		t.Fatalf("answer = %d %s, %v", w.Code, w.Body, err)
	}

	return out
}

func TestOverview(t *testing.T) {
	t.Parallel()

	failover := virtual("smart", gateway.Failover, "large", "gone")
	failover.Routing.Targets[0].Priority, failover.Routing.Targets[1].Priority = 0, 1
	failover.Routing.Targets[1].Resource = ""

	var asked string

	w := get(t, journalStub{gateway: &asked, prices: []usage.ModelPrice{{
		Model: "smart", RealModel: "large", LastCall: testNow, LastState: usage.Priced,
		Input:     &usage.Price{PerMillion: "3", At: testNow},
		CacheRead: &usage.Price{PerMillion: "0", At: testNow, InInput: true},
	}}}, []Gateway{
		{Name: "default", Models: modelsStub{err: errors.New("not asked")}},
		{Name: "remote", Models: modelsStub{models: []gateway.ListenerModel{concrete("large"), concrete("quiet"), failover}}},
	}, "/api/v1/models/overview?gateway=remote")

	if asked != "remote since 2026-11-17" {
		t.Errorf("asked the journal for %q", asked)
	}

	want := `{"since":"2026-11-17","prices_available":true,"models":[
		{"name":"large","resource":"ai/large","on_listener":true,"internal":false,"pattern":false,"accepted":true,"problems":[],
			"provider":"OpenAI","host":"","upstream_model":"large","upstream_computed":false,"routing":null,"calls":"seen","prices":[
				{"upstream_model":"large","last_call":"2026-12-14T12:00:00Z","last_state":"priced",
					"input":{"per_million":"3","at":"2026-12-14T12:00:00Z","in_input":false},"output":null,
					"cache_read":{"per_million":"0","at":"2026-12-14T12:00:00Z","in_input":true},"cache_write":null}]},
		{"name":"quiet","resource":"ai/quiet","on_listener":true,"internal":false,"pattern":false,"accepted":true,"problems":[],
			"provider":"OpenAI","host":"","upstream_model":"quiet","upstream_computed":false,"routing":null,"calls":"none","prices":[]},
		{"name":"smart","resource":"ai/smart","on_listener":true,"internal":false,"pattern":false,"accepted":true,"problems":[],
			"provider":"","host":"","upstream_model":"","upstream_computed":false,"routing":{"kind":"failover","targets":[
				{"model":"large","resource":"ai/large","priority":0,"weight":null,"when":""},
				{"model":"gone","resource":"","priority":1,"weight":null,"when":""}]},"calls":null,"prices":[]}]}`

	if got, wanted := strings.TrimSpace(w.Body.String()), strings.Join(strings.Fields(want), ""); w.Code != http.StatusOK || got != wanted {
		t.Errorf("answer = %d\n%s\nwant\n%s", w.Code, got, wanted)
	}
}

func TestOverview_journalUnavailable(t *testing.T) {
	t.Parallel()

	out := overviewOf(t, get(t, journalStub{err: errors.New("no connection")},
		[]Gateway{{Name: "default", Models: modelsStub{models: []gateway.ListenerModel{concrete("large")}}}}, "/api/v1/models/overview"))

	if out.PricesAvailable || len(out.Models) != 1 || *out.Models[0].Calls != Unknown {
		t.Errorf("overview without a journal = %+v, want the models with unknown calls", out)
	}
}

func TestOverview_refused(t *testing.T) {
	t.Parallel()

	gateways := []Gateway{{Name: "default", Models: modelsStub{err: errors.New("get https://10.0.0.1: refused")}}}

	for path, want := range map[string]int{
		"/api/v1/models/overview?gateway=none": http.StatusNotFound,
		"/api/v1/models/overview":              http.StatusServiceUnavailable,
	} {
		w := get(t, journalStub{}, gateways, path)
		if w.Code != want || strings.Contains(w.Body.String(), "10.0.0.1") {
			t.Errorf("%s = %d %s, want %d without the cause", path, w.Code, w.Body, want)
		}
	}
}

const secretModels = `{"items": [
{
	"metadata": {"name": "large", "namespace": "ai", "annotations": {"note": "SECRET-annotation"}, "labels": {"l": "SECRET-label"}},
	"spec": {
		"parentRefs": [{"name": "gw", "namespace": "ai"}],
		"provider": "Custom",
		"custom": {"formats": [{"type": "Completions", "path": "/SECRET-path"}], "providerOverride": "SECRET-override"},
		"azure": {"resourceName": "SECRET-azure", "projectName": "SECRET-project"},
		"baseURL": "https://user:SECRET-password@llm.example.com:8443/SECRET-base?key=SECRET-query#SECRET-fragment",
		"policies": {
			"auth": {"key": "SECRET-inline", "secretRef": {"name": "SECRET-ref"}},
			"headers": {"request": {"set": [{"name": "X-Key", "value": "SECRET-header"}]}},
			"transformations": [
				{"field": "user", "expression": "\"SECRET-field\""},
				{"field": "model", "expression": "\"large-2026\" + \"SECRET-expression\""}
			],
			"finalTransformations": [{"field": "metadata", "expression": "\"SECRET-final\""}],
			"tunnel": {"backendRef": {"name": "SECRET-tunnel"}}
		}
	},
	"status": {"parents": [{
		"parentRef": {"name": "gw", "namespace": "ai"}, "controllerName": "SECRET-controller",
		"conditions": [
			{"type": "Accepted", "status": "True", "reason": "Accepted", "message": "SECRET-message", "lastTransitionTime": "2026-12-01T00:00:00Z"},
			{"type": "ResolvedRefs", "status": "False", "reason": "SECRET reason", "message": "SECRET-cause", "lastTransitionTime": "2026-12-01T00:00:00Z"}
		]
	}]}
},
{
	"metadata": {"name": "router", "namespace": "ai"},
	"spec": {
		"parentRefs": [{"name": "gw", "namespace": "ai"}],
		"virtualModel": {"callout": {
			"url": "https://user:SECRET-callout@router.example.com/?token=SECRET-token",
			"headers": {"authorization": "\"SECRET-bearer\""},
			"body": "\"SECRET-body\"",
			"transformation": {"model": "\"SECRET-chosen\""},
			"cache": {"key": ["\"SECRET-cache\""], "ttl": "5m"},
			"fallback": {"modelRef": {"name": "large"}}
		}}
	}
}
]}`

func secretChecker(t *testing.T) *gateway.Checker {
	t.Helper()

	var list struct {
		Items []map[string]any `json:"items"`
	}

	if err := json.Unmarshal([]byte(secretModels), &list); err != nil {
		t.Fatal(err)
	}

	b := fake.NewClientBuilder()

	for _, item := range list.Items {
		u := &unstructured.Unstructured{Object: item}
		u.SetAPIVersion("agentgateway.dev/v1alpha1")
		u.SetKind("AgentgatewayModel")
		b = b.WithObjects(u)
	}

	checker, err := gateway.New(b.Build(), gateway.Options{
		PolicyNamespace: "ai", PolicyName: "keys", GatewayNamespace: "ai", GatewayName: "gw", SelectorKey: "k", SelectorValue: "v",
	})
	if err != nil {
		t.Fatal(err)
	}

	return checker
}

func TestOverview_showsNoSecrets(t *testing.T) {
	t.Parallel()

	body := get(t, journalStub{}, []Gateway{{Name: "default", Models: secretChecker(t)}}, "/api/v1/models/overview").Body.String()
	if strings.Contains(body, "SECRET") {
		t.Errorf("the answer holds a secret of the resources: %s", body)
	}

	for _, shown := range []string{
		`"host":"llm.example.com:8443"`, `"upstream_model":"","upstream_computed":true`, `"accepted":true,"problems":["ResolvedRefs: False"]`,
		`"routing":{"kind":"callout","targets":[{"model":"large","resource":"ai/large","priority":null,"weight":null,"when":""}]}`,
	} {
		if !strings.Contains(body, shown) {
			t.Errorf("the answer lacks %s: %s", shown, body)
		}
	}
}
