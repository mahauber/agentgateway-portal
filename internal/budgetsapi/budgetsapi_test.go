package budgetsapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/kubetest"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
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

var testNow = time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)

type cluster struct {
	client.Client
}

func (c cluster) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		return c.Client.Get(ctx, key, obj, opts...)
	}

	if key.Name != "people" {
		return apierrors.NewNotFound(schema.GroupResource{Group: "agentgateway.dev", Resource: "agentgatewaypolicies"}, key.Name)
	}

	descriptor := func(names ...string) any {
		entries := []any{}

		for _, n := range names {
			expression := "x"
			if n == "user" {
				expression = "jwt.sub"
			}

			entries = append(entries, map[string]any{"name": n, "expression": expression})
		}

		return map[string]any{"entries": entries, "unit": "Tokens", "cost": "c"}
	}

	u.Object = map[string]any{"spec": map[string]any{"traffic": map[string]any{"rateLimit": map[string]any{"global": map[string]any{
		"backendRef": map[string]any{"name": "ratelimit", "port": int64(8081)},
		"domain":     "budgets",
		"descriptors": []any{
			descriptor("tier", "user"), descriptor("cost_center"), descriptor("org"),
		},
	}}}}}

	return nil
}

type audit struct {
	mu       sync.Mutex
	rows     []budgets.AuditRow
	err      error
	onRecord func()
}

func (a *audit) Record(ctx context.Context, r budgets.AuditRow) (budgets.AuditRow, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.onRecord != nil {
		a.onRecord()
	}

	if err := cmp.Or(a.err, ctx.Err()); err != nil {
		return budgets.AuditRow{}, err
	}

	a.rows = append(a.rows, r)

	return r, nil
}

type noJournal struct{}

func (noJournal) CallerFacts(context.Context, string, time.Time, []string) (map[string]journal.CallerFacts, error) {
	return map[string]journal.CallerFacts{}, nil
}

func (noJournal) MonthCostCenters(context.Context, string, time.Time) ([]string, error) {
	return nil, nil
}

func (noJournal) MonthModels(context.Context, string, time.Time) ([]string, error) {
	return nil, nil
}

type rateLimitService struct {
	mu   sync.Mutex
	cfg  *ratelimit.Config
	used map[string]uint32
	down bool
}

func (s *rateLimitService) Addresses(context.Context) ([]string, error) {
	return []string{"10.0.0.1:8081"}, nil
}

func (s *rateLimitService) Check(_ context.Context, _, _ string, entries []ratelimit.Entry) (ratelimit.Answer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.down {
		return ratelimit.Answer{}, errors.New("connection refused")
	}

	if s.cfg == nil {
		return ratelimit.Answer{}, nil
	}

	limit, ok := s.cfg.Lookup(entries)
	if !ok {
		return ratelimit.Answer{}, nil
	}

	used := s.used[entries[0].Key+"="+entries[0].Value]

	return ratelimit.Answer{Limit: &limit, Monthly: true, Remaining: limit - min(used, limit)}, nil
}

func (s *rateLimitService) CheckMany(ctx context.Context, addr, domain string, descriptors [][]ratelimit.Entry) ([]ratelimit.Answer, error) {
	out := make([]ratelimit.Answer, 0, len(descriptors))

	for _, d := range descriptors {
		a, err := s.Check(ctx, addr, domain, d)
		if err != nil {
			return nil, err
		}

		out = append(out, a)
	}

	return out, nil
}

type fixture struct {
	mux      *http.ServeMux
	c        client.Client
	ns       string
	audit    *audit
	settings budgets.Settings
	service  *rateLimitService
}

func newFixture(t *testing.T, portalManaged bool, mutate ...func(*budgets.Settings)) *fixture {
	t.Helper()

	c, ns := env.Client(t)
	cl := cluster{Client: c}
	settings := budgets.Settings{
		Gateway: "default", Namespace: ns, PortalManaged: portalManaged, UnitsPerCurrencyUnit: 100_000,
		Policies: []budgets.PolicyRef{{Namespace: ns, Name: "people"}},
		Entries: map[string]budgets.Mapping{
			"tier": {Field: budgets.Tier, Label: "Tier"}, "user": {Field: budgets.Caller, Label: "Person"},
			"cost_center": {Field: budgets.CostCenter, Label: "Cost centre"}, "org": {Field: budgets.Organisation, Label: "Organisation"},
		},
		RateLimit: budgets.RateLimit{Namespace: ns, Name: "budget-ratelimit-default"},
	}

	for _, m := range mutate {
		m(&settings)
	}

	f := &fixture{mux: http.NewServeMux(), c: c, ns: ns, audit: &audit{}, settings: settings, service: &rateLimitService{}}
	a := New([]Gateway{{
		Name: "default", Store: budgets.NewStore(settings, cl, cl), Usage: budgets.NewUsage(settings, cl, cl, noJournal{}, f.service),
	}}, []string{"default", "staging"}, f.audit, slog.New(slog.DiscardHandler)).WithAlerts("admins", budget.Thresholds{80, 100})
	a.now = func() time.Time { return testNow }
	a.Register(f.mux)

	return f
}

var (
	admin1    = identity.Actor{Name: "admin1", Subject: "sub-admin1", Admin: true}
	employee1 = identity.Actor{Name: "employee1", Subject: "sub-employee1"}
)

func (f *fixture) do(t *testing.T, actor *identity.Actor, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()

	r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	if actor != nil {
		r = r.WithContext(identity.WithActor(r.Context(), *actor))
	}

	if method != http.MethodGet {
		r.Header.Set(CSRFHeader, "1")
	}

	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)

	return w
}

func (f *fixture) defaults(t *testing.T, yaml string) {
	t.Helper()

	cm := corev1.ConfigMap{
		Namespace: f.ns, Name: "budget-defaults-default", Labels: map[string]string{budgets.ManagedByLabel: "Helm"},
		Data: map[string]string{budgets.AmountsFile: yaml},
	}
	if err := f.c.Create(t.Context(), &cm); err != nil {
		t.Fatal(err)
	}
}

type page struct {
	PortalManaged bool   `json:"portal_managed"`
	MaxAmount     string `json:"max_amount"`
	Writable      bool   `json:"writable"`
	Dimensions    []struct {
		ID           string `json:"id"`
		MaxValues    int    `json:"max_values"`
		PerPerson    bool   `json:"per_person"`
		Organisation bool   `json:"organisation"`
	} `json:"dimensions"`
	Amounts []struct {
		Dimension string   `json:"dimension"`
		Values    []string `json:"values"`
		Amount    string   `json:"amount"`
		Source    string   `json:"source"`
		GitAmount *string  `json:"git_amount"`
		Used      *string  `json:"used"`
		State     string   `json:"state"`
		Message   string   `json:"message"`
	} `json:"amounts"`
	UsedUnavailable bool `json:"used_unavailable"`
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()

	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("%d %s: %v", w.Code, w.Body, err)
	}

	return v
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()

	return decode[struct {
		Error struct{ Code, Message string } `json:"error"`
	}](t, w).Error.Code
}

func TestGetShowsGitAndPortalAmounts(t *testing.T) {
	t.Parallel()

	f := newFixture(t, true)
	f.defaults(t, "- descriptor: [tier, user]\n  values: [small]\n  units: 2000000\n- descriptor: [tier, user]\n  values: [large]\n  units: 9000000\n- descriptor: [project]\n  values: [p]\n  units: 1\n")

	w := f.do(t, &admin1, http.MethodPut, "/api/v1/budgets/amounts", `{"dimension":"tier/user","values":["small"],"amount":"25.00","reason":"more for small"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s", w.Code, w.Body)
	}

	p := decode[page](t, f.do(t, &admin1, http.MethodGet, "/api/v1/budgets", ""))
	if !p.PortalManaged || !p.Writable || p.MaxAmount != "42949.67295" || len(p.Dimensions) != 3 {
		t.Fatalf("page = %+v", p)
	}

	got := map[string]string{}

	for _, a := range p.Amounts {
		git := "-"
		if a.GitAmount != nil {
			git = *a.GitAmount
		}

		got[a.Dimension+" "+strings.Join(a.Values, ",")] = strings.Join([]string{a.Source, a.Amount, git, a.State}, " ")
	}

	want := map[string]string{
		"tier/user small": "portal 25.00 20.00 saved",
		"tier/user large": "default 90.00 - saved",
		"project p":       "default 0.00001 - not_applied",
	}

	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("amounts = %v, want %v", got, want)
	}
}

func TestGetShowsWhereAlertsGo(t *testing.T) {
	t.Parallel()

	f := newFixture(t, true, func(s *budgets.Settings) {
		s.Alerts = map[string]budgets.Alerting{
			"cost_center": {Channel: "finops", Thresholds: budget.Thresholds{90}},
			"org":         {Thresholds: budget.Thresholds{}},
			"tier/user":   {Channel: "finops"},
			"project":     {Channel: "finops"},
		}
	})

	w := f.do(t, &admin1, http.MethodGet, "/api/v1/budgets", "")

	p := decode[struct {
		Warnings   []string `json:"warnings"`
		Dimensions []struct {
			ID     string          `json:"id"`
			Alerts json.RawMessage `json:"alerts"`
		} `json:"dimensions"`
	}](t, w)

	got := map[string]string{}
	for _, d := range p.Dimensions {
		got[d.ID] = string(d.Alerts)
	}

	want := map[string]string{
		"tier/user":   "null",
		"cost_center": `{"channel":"finops","thresholds":[90]}`,
		"org":         `{"channel":"admins","thresholds":[]}`,
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("alerts = %v, want %v", got, want)
	}

	wantWarnings := []string{
		"The alert settings name the budget project, which the budget policies do not have.",
		"The alert settings name the budget tier/user, which does not alert: only the organisation's, a cost centre's and a model's budgets do.",
	}
	if !slices.Equal(p.Warnings, wantWarnings) {
		t.Errorf("warnings = %q, want %q", p.Warnings, wantWarnings)
	}
}

func TestPutAuditsTheChange(t *testing.T) {
	t.Parallel()

	f := newFixture(t, true)

	for _, body := range []string{
		`{"dimension":"cost_center","values":["CC-1"],"amount":"500","reason":"plan"}`,
		`{"dimension":"cost_center","values":["CC-1"],"amount":"600","seen":"500","reason":"more"}`,
		`{"dimension":"cost_center","values":["CC-1"],"amount":null,"seen":"600","reason":"back to the default"}`,
		`{"dimension":"org","values":[],"amount":"10000","reason":"emergency cap"}`,
	} {
		if w := f.do(t, &admin1, http.MethodPut, "/api/v1/budgets/amounts", body); w.Code != http.StatusOK {
			t.Fatalf("PUT %s = %d %s", body, w.Code, w.Body)
		}
	}

	var rows []string
	for _, r := range f.audit.rows {
		rows = append(rows, fmt.Sprintf("%s %s %v %s %s %s", r.Actor.Name, budgets.DimensionID(r.Descriptor), r.Values, unitsText(r.PreviousUnits), unitsText(r.Units), r.Reason))
	}

	want := "admin1 cost_center [CC-1] - 50000000 plan; admin1 cost_center [CC-1] 50000000 60000000 more; " +
		"admin1 cost_center [CC-1] 60000000 - back to the default; admin1 org [] - 1000000000 emergency cap"
	if strings.Join(rows, "; ") != want || f.audit.rows[0].Month != "2026-12" {
		t.Fatalf("audit = %q", rows)
	}
}

func unitsText(u *int64) string {
	if u == nil {
		return "-"
	}

	return strconv.FormatInt(*u, 10)
}

func TestPutRefuses(t *testing.T) {
	t.Parallel()

	f := newFixture(t, true)
	if w := f.do(t, &admin1, http.MethodPut, "/api/v1/budgets/amounts", `{"dimension":"cost_center","values":["CC-1"],"amount":"5","reason":"r"}`); w.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s", w.Code, w.Body)
	}

	tests := []struct {
		name, body string
		status     int
		code, msg  string
	}{
		{"stale", `{"dimension":"cost_center","values":["CC-1"],"amount":"6","seen":"4","reason":"r"}`, http.StatusConflict, "conflict", "someone else"},
		{"no reason", `{"dimension":"cost_center","values":["CC-2"],"amount":"6"}`, http.StatusBadRequest, "invalid", "reason"},
		{"unknown dimension", `{"dimension":"project","values":["p"],"amount":"6","reason":"r"}`, http.StatusBadRequest, "invalid", "project"},
		{"a person", `{"dimension":"tier/user","values":["large","alice"],"amount":"6","reason":"r"}`, http.StatusBadRequest, "invalid", "Person"},
		{"a wildcard", `{"dimension":"cost_center","values":["CC-*"],"amount":"6","reason":"r"}`, http.StatusBadRequest, "invalid", "wildcard"},
		{"a control character", `{"dimension":"cost_center","values":["CC\u0085"],"amount":"6","reason":"r"}`, http.StatusBadRequest, "invalid", "control"},
		{"a non-character", `{"dimension":"cost_center","values":["CC\ufdd0"],"amount":"6","reason":"r"}`, http.StatusBadRequest, "invalid", "non-characters"},
		{"a non-character of another plane", `{"dimension":"cost_center","values":["CC\ud83f\udffe"],"amount":"6","reason":"r"}`, http.StatusBadRequest, "invalid", "non-characters"},
		{"too much", `{"dimension":"cost_center","values":["CC-2"],"amount":"42949.67296","reason":"r"}`, http.StatusBadRequest, "invalid", "at most 42949.67295"},
		{"organisation value", `{"dimension":"org","values":["all"],"amount":"6","reason":"r"}`, http.StatusBadRequest, "invalid", "organisation"},
		{"unknown field", `{"dimension":"org","amount":"6","reason":"r","month":"2027-01"}`, http.StatusBadRequest, "invalid", "JSON"},
	}

	for _, tt := range tests {
		w := f.do(t, &admin1, http.MethodPut, "/api/v1/budgets/amounts", tt.body)
		if w.Code != tt.status || errorCode(t, w) != tt.code || !strings.Contains(w.Body.String(), tt.msg) {
			t.Errorf("%s = %d %s, want %d %s with %q", tt.name, w.Code, w.Body, tt.status, tt.code, tt.msg)
		}
	}

	if len(f.audit.rows) != 1 {
		t.Fatalf("refused changes were audited: %+v", f.audit.rows)
	}
}

func TestReadOnlyWithoutPortalAmounts(t *testing.T) {
	t.Parallel()

	f := newFixture(t, false)

	w := f.do(t, &admin1, http.MethodPut, "/api/v1/budgets/amounts", `{"dimension":"cost_center","values":["CC-1"],"amount":"5","reason":"r"}`)
	if w.Code != http.StatusConflict || errorCode(t, w) != "read_only" {
		t.Fatalf("PUT = %d %s", w.Code, w.Body)
	}

	if p := decode[page](t, f.do(t, &admin1, http.MethodGet, "/api/v1/budgets", "")); p.PortalManaged {
		t.Fatalf("page = %+v", p)
	}
}

func TestStates(t *testing.T) {
	t.Parallel()

	f := newFixture(t, true)
	f.defaults(t, "- descriptor: [cost_center]\n  values: [CC-1]\n  units: 1\n- descriptor: [cost_center]\n  values: [CC-2]\n  units: 2\n- descriptor: [cost_center]\n  values: [CC-3]\n  units: 3\n"+
		"- descriptor: [cost_center]\n  values: [CC-4]\n  units: 4\n- descriptor: [cost_center]\n  values: [CC-5]\n  units: 5\n")

	unreachable := "the rate limit service cannot be reached"
	status := budgets.Status{RenderedAt: testNow, Entries: map[string]budgets.EntryStatus{
		budgets.Key([]string{"cost_center"}, []string{"CC-1"}): {Units: 1, Since: testNow.Add(-time.Hour), ConfirmedAt: testNow.Add(-50 * time.Minute)},
		budgets.Key([]string{"cost_center"}, []string{"CC-2"}): {Units: 2, Since: testNow.Add(-3 * time.Minute), Message: "not yet loaded by 1 of 2 rate limit replicas", Detail: "10.0.0.1:8081 answers no limit"},
		budgets.Key([]string{"cost_center"}, []string{"CC-3"}): {Units: 3, Since: testNow.Add(-time.Minute)},
		budgets.Key([]string{"cost_center"}, []string{"CC-4"}): {
			Units: 4, Since: testNow.Add(-time.Hour), ConfirmedAt: testNow.Add(-50 * time.Minute), UnconfirmedSince: testNow.Add(-time.Minute), Message: unreachable,
		},
		budgets.Key([]string{"cost_center"}, []string{"CC-5"}): {
			Units: 5, Since: testNow.Add(-time.Hour), ConfirmedAt: testNow.Add(-50 * time.Minute), UnconfirmedSince: testNow.Add(-3 * time.Minute), Message: unreachable,
		},
	}}

	if _, err := budgets.WriteRendered(t.Context(), f.c, f.c, f.settings.RateLimit, []byte("{}\n"), nil, status); err != nil {
		t.Fatal(err)
	}

	p := decode[page](t, f.do(t, &admin1, http.MethodGet, "/api/v1/budgets", ""))

	got := map[string]string{}
	for _, a := range p.Amounts {
		got[a.Values[0]] = a.State + " " + a.Message
	}

	if got["CC-1"] != "active " || got["CC-2"] != "not_confirmed not yet loaded by 1 of 2 rate limit replicas" || got["CC-3"] != "saved " ||
		got["CC-4"] != "active " || got["CC-5"] != "not_confirmed "+unreachable {
		t.Fatalf("states = %q", got)
	}
}

func TestGetShowsTheUseOfTheRateLimitService(t *testing.T) {
	t.Parallel()

	f := newFixture(t, true)
	f.defaults(t, "- descriptor: [cost_center]\n  values: [CC-1]\n  units: 50000000\n")

	rendered := []byte(`{"domain":"budgets","descriptors":[{"key":"cost_center","value":"CC-1","rate_limit":{"unit":"month","requests_per_unit":50000000}}]}`)
	if _, err := budgets.WriteRendered(t.Context(), f.c, f.c, f.settings.RateLimit, rendered, nil, budgets.Status{}); err != nil {
		t.Fatal(err)
	}

	cfg, err := ratelimit.Parse(rendered)
	if err != nil {
		t.Fatal(err)
	}

	f.service.mu.Lock()
	f.service.cfg, f.service.used = cfg, map[string]uint32{"cost_center=CC-1": 12_500_000}
	f.service.mu.Unlock()

	p := decode[page](t, f.do(t, &admin1, http.MethodGet, "/api/v1/budgets", ""))
	if len(p.Amounts) != 1 || p.Amounts[0].Used == nil || *p.Amounts[0].Used != "125.00" {
		t.Fatalf("amounts = %+v", p.Amounts)
	}
}

func TestAccess(t *testing.T) {
	t.Parallel()

	f := newFixture(t, true)

	tests := []struct {
		actor        *identity.Actor
		method, path string
		status       int
		code         string
	}{
		{nil, http.MethodPut, "/api/v1/budgets/amounts", http.StatusUnauthorized, "unauthenticated"},
		{&employee1, http.MethodPut, "/api/v1/budgets/amounts", http.StatusForbidden, "forbidden"},
		{&admin1, http.MethodGet, "/api/v1/budgets?gateway=staging", http.StatusNotFound, "budgets_off"},
		{&admin1, http.MethodGet, "/api/v1/budgets?gateway=nope", http.StatusNotFound, "unknown_gateway"},
	}

	for _, tt := range tests {
		if w := f.do(t, tt.actor, tt.method, tt.path, "{}"); w.Code != tt.status || errorCode(t, w) != tt.code {
			t.Errorf("%s %s = %d %s, want %d %s", tt.method, tt.path, w.Code, w.Body, tt.status, tt.code)
		}
	}

	r := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1/budgets/amounts", strings.NewReader("{}"))
	r = r.WithContext(identity.WithActor(r.Context(), admin1))
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)

	if w.Code != http.StatusForbidden || errorCode(t, w) != "csrf" {
		t.Fatalf("PUT without the header = %d %s", w.Code, w.Body)
	}
}

func headWithoutHeader(t *testing.T, mux http.Handler, path string) int {
	t.Helper()

	r := httptest.NewRequestWithContext(t.Context(), http.MethodHead, path, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r.WithContext(identity.WithActor(r.Context(), admin1)))

	return w.Code
}

func TestReads_headNeedsNoCSRFHeader(t *testing.T) {
	t.Parallel()

	if code := headWithoutHeader(t, newFixture(t, true).mux, "/api/v1/budgets"); code != http.StatusOK {
		t.Errorf("HEAD /api/v1/budgets = %d, want 200", code)
	}

	if code := headWithoutHeader(t, newRaiseEnv(t).mux, "/api/v1/budget-requests"); code != http.StatusOK {
		t.Errorf("HEAD /api/v1/budget-requests = %d, want 200", code)
	}
}

func TestPutWithoutAuditRow(t *testing.T) {
	t.Parallel()

	f := newFixture(t, true)
	f.audit.err = errors.New("connection refused")

	w := f.do(t, &admin1, http.MethodPut, "/api/v1/budgets/amounts", `{"dimension":"cost_center","values":["CC-1"],"amount":"5","reason":"r"}`)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "not saved") {
		t.Fatalf("PUT = %d %s", w.Code, w.Body)
	}

	if p := decode[page](t, f.do(t, &admin1, http.MethodGet, "/api/v1/budgets", "")); len(p.Amounts) != 0 {
		t.Fatalf("the amount stayed without its audit row: %+v", p.Amounts)
	}

	st, err := budgets.NewStore(f.settings, f.c, f.c).Load(t.Context())
	if err != nil || st.HandEdited || len(st.Portal) != 0 {
		t.Fatalf("Load() after the undo = %+v, %v", st, err)
	}
}

func TestPutOutlivesTheRequest(t *testing.T) {
	t.Parallel()

	f := newFixture(t, true)
	ctx, cancel := context.WithCancel(identity.WithActor(t.Context(), admin1))
	f.audit.onRecord = cancel

	r := httptest.NewRequestWithContext(ctx, http.MethodPut, "/api/v1/budgets/amounts",
		strings.NewReader(`{"dimension":"cost_center","values":["CC-1"],"amount":"5","reason":"r"}`))
	r.Header.Set(CSRFHeader, "1")

	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)

	if w.Code != http.StatusOK || len(f.audit.rows) != 1 {
		t.Fatalf("PUT with the client gone after the write = %d %s, audit rows %+v", w.Code, w.Body, f.audit.rows)
	}

	st, err := budgets.NewStore(f.settings, f.c, f.c).Load(t.Context())
	if err != nil || st.HandEdited || len(st.Portal) != 1 {
		t.Fatalf("Load() = %+v, %v", st, err)
	}
}

func TestGetWithTheRateLimitServiceDown(t *testing.T) {
	t.Parallel()

	f := newFixture(t, true)
	f.defaults(t, "- descriptor: [cost_center]\n  values: [CC-1]\n  units: 50000000\n")

	rendered := []byte(`{"domain":"budgets","descriptors":[{"key":"cost_center","value":"CC-1","rate_limit":{"unit":"month","requests_per_unit":50000000}}]}`)
	if _, err := budgets.WriteRendered(t.Context(), f.c, f.c, f.settings.RateLimit, rendered, nil, budgets.Status{}); err != nil {
		t.Fatal(err)
	}

	f.service.mu.Lock()
	f.service.down = true
	f.service.mu.Unlock()

	w := f.do(t, &admin1, http.MethodGet, "/api/v1/budgets", "")
	if p := decode[page](t, w); w.Code != http.StatusOK || !p.UsedUnavailable || len(p.Amounts) != 1 || p.Amounts[0].Used != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
