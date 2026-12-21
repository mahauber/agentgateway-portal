package keysapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/gateway"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/kubetest"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

var env *kubetest.Env

func TestMain(m *testing.M) {
	e, err := kubetest.Start("../gateway/testdata/crds")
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

var (
	testNow  = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	admin    = &identity.Actor{Name: "admin1", Subject: "sub-admin1", Issuer: "https://id.example", Admin: true}
	employee = &identity.Actor{Name: "employee1"}
)

type fakeUsage struct {
	mu      sync.Mutex
	totals  map[string]usage.Total
	err     error
	losses  []usage.PriceLoss
	lossErr error
	asked   []string
	gateway []string
}

func (f *fakeUsage) PriceLosses(_ context.Context, since time.Time, gateway string, kind usage.CallerKind, caller string) ([]usage.PriceLoss, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.asked = append(f.asked, fmt.Sprintf("%s %s/%s", since.Format(time.RFC3339), kind, caller))
	f.gateway = append(f.gateway, gateway)

	return f.losses, f.lossErr
}

func (f *fakeUsage) Totals(_ context.Context, gateway string, kind usage.CallerKind, month time.Time) (map[string]usage.Total, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if kind != usage.VirtualKey || !month.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		return nil, errors.New("unexpected query")
	}

	f.gateway = append(f.gateway, gateway)

	return f.totals, f.err
}

func (f *fakeUsage) Detail(_ context.Context, gateway string, _ usage.CallerKind, caller string, _ time.Time) (usage.Detail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.gateway = append(f.gateway, gateway)
	t := f.totals[caller]

	return usage.Detail{
		Total:  t,
		Tokens: usage.Tokens{Input: 10, Output: 5},
		ByModel: []usage.ModelSpend{
			{Model: "low", RealModel: "qwen", Calls: t.Calls, Tokens: 15, Spend: t.Spend},
			{Model: "free", RealModel: "free", Calls: 1, Tokens: 4, Unpriced: 1},
		},
	}, f.err
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

type server struct {
	mux     *http.ServeMux
	logs    *syncBuffer
	usage   *fakeUsage
	deps    Deps
	c       client.Client
	ns      string
	staging string
	budgets *fakeBudgetAudit
}

func newServer(t *testing.T) *server {
	t.Helper()

	return newServerWithLimit(t, 500*money.PerUnit)
}

func newServerWithLimit(t *testing.T, maxBudget money.Units) *server {
	t.Helper()

	c, ns := env.Client(t)
	_, staging := env.Client(t)
	now := func() time.Time { return testNow }

	gateways := make([]Gateway, 0, 2)

	for _, g := range []struct{ name, display, ns string }{{"default", "Production", ns}, {"staging", "Staging", staging}} {
		svc, err := keys.New(c, c, keys.Options{
			Namespace: g.ns, MaxMonthlyBudget: maxBudget, BudgetModes: []budget.Mode{budget.Hard, budget.Soft},
			MetadataNames: []string{"project", "environment"}, AlertChannels: []string{"team", "billing"}, Now: now,
		})
		if err != nil {
			t.Fatal(err)
		}

		checker, err := gateway.New(c, gateway.Options{
			PolicyNamespace: g.ns, PolicyName: "virtual-keys", GatewayNamespace: "gw", GatewayName: "ai",
			ModelNamespace: g.ns, SelectorKey: keys.DefaultSelectorKey, SelectorValue: keys.DefaultSelectorValue, Now: now,
		})
		if err != nil {
			t.Fatal(err)
		}

		gateways = append(gateways, Gateway{Name: g.name, DisplayName: g.display, Keys: svc, Checker: checker})
	}

	s := &server{mux: http.NewServeMux(), logs: &syncBuffer{}, usage: &fakeUsage{totals: map[string]usage.Total{}}, c: c, ns: ns, staging: staging, budgets: &fakeBudgetAudit{}}
	log := slog.New(slog.NewJSONHandler(s.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s.deps = Deps{
		Gateways: gateways, Usage: s.usage, Log: log, DefaultMonthlyBudget: 250 * money.PerUnit,
		DefaultThrottleRequestsPerMinute: 2, BudgetWarnings: budget.Thresholds{80, 100},
		AlertBudgetThresholds: budget.Thresholds{75, 100}, BudgetAudit: s.budgets, UnitsPerCurrencyUnit: 100_000, BudgetGateways: []string{"staging"}, Now: now,
	}
	Register(s.mux, s.deps)

	return s
}

type call struct {
	method, path, body string
	actor              *identity.Actor
	headers            map[string]string
}

func do(t *testing.T, h http.Handler, c call) *httptest.ResponseRecorder {
	t.Helper()

	r := httptest.NewRequestWithContext(t.Context(), c.method, c.path, strings.NewReader(c.body))
	if c.actor != nil {
		r = r.WithContext(identity.WithActor(r.Context(), *c.actor))
	}

	if c.method != http.MethodGet {
		r.Header.Set(CSRFHeader, "1")
	}

	for k, v := range c.headers {
		if v == "" {
			r.Header.Del(k)
		} else {
			r.Header.Set(k, v)
		}
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	return w
}

func (s *server) admin(t *testing.T, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()

	return do(t, s.mux, call{method: method, path: path, body: body, actor: admin, headers: headers})
}

func decodeBody[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()

	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %s: %v", w.Body.String(), err)
	}

	return v
}

type keyResponse struct {
	Key struct {
		Name            string   `json:"name"`
		Status          string   `json:"status"`
		MonthlyBudget   string   `json:"monthly_budget"`
		SpendMonth      *string  `json:"spend_month"`
		UsedPercent     *int     `json:"used_percent"`
		Models          []string `json:"models"`
		ResourceVersion string   `json:"resource_version"`
		Generations     []struct {
			Generation int `json:"generation"`
		} `json:"generations"`
	} `json:"key"`
	Secret string `json:"secret"`
}

const createBody = `{"name":%q,"purpose":"nightly batch","cost_center":"CC-1001","models":["low","medium"],` +
	`"monthly_budget":"15.00","expires":"2027-03-01","requests_per_minute":60}`

func (s *server) create(t *testing.T, name string) keyResponse {
	t.Helper()

	w := s.admin(t, http.MethodPost, "/api/v1/keys", fmt.Sprintf(createBody, name), nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create %s: %d %s", name, w.Code, w.Body)
	}

	return decodeBody[keyResponse](t, w)
}

func expect(t *testing.T, what string, got, want any) {
	t.Helper()

	if g, w := fmt.Sprint(got), fmt.Sprint(want); g != w {
		t.Errorf("%s = %s, want %s", what, g, w)
	}
}
