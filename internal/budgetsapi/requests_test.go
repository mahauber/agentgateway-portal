package budgetsapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

type policyReader map[string]map[string]any

func (p policyReader) Get(_ context.Context, key client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	spec, ok := p[key.String()]
	u, isU := obj.(*unstructured.Unstructured)

	if !ok || !isU {
		return apierrors.NewNotFound(schema.GroupResource{Group: "agentgateway.dev", Resource: "agentgatewaypolicies"}, key.Name)
	}

	u.Object = map[string]any{"spec": spec}

	return nil
}

func (p policyReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return errors.New("not used")
}

func rateLimitOf(descriptors ...any) map[string]any {
	return map[string]any{"traffic": map[string]any{"rateLimit": map[string]any{"global": map[string]any{
		"backendRef": map[string]any{"kind": "Service", "name": "ratelimit", "namespace": "ai-gateway", "port": int64(8081)},
		"domain":     "agentgateway-portal", "descriptors": descriptors,
	}}}}
}

var raisePolicies = policyReader{
	"ai-gateway/people": rateLimitOf(map[string]any{
		"unit": "Tokens", "cost": "c",
		"entries": []any{map[string]any{"name": "tier", "expression": "t"}, map[string]any{"name": "user", "expression": "jwt.sub"}},
	}),
	"ai-keys/virtual-keys": rateLimitOf(map[string]any{
		"unit": "Tokens", "cost": "c", "limitOverride": `{"unit": "month", "requestsPerUnit": int(apiKey.monthly_budget_units)}`,
		"entries": []any{map[string]any{"name": "virtual_key", "expression": "apiKey.name"}},
	}),
}

type credited struct {
	d     ratelimit.Descriptor
	units uint64
}

type counterService struct {
	mu       sync.Mutex
	counter  uint32
	limit    uint32
	fail     error
	credited []credited
}

func (s *counterService) Addresses(context.Context) ([]string, error) {
	return []string{"10.0.0.1:8081"}, nil
}

func (s *counterService) answer() ratelimit.Answer {
	limit := s.limit

	return ratelimit.Answer{Limit: &limit, Monthly: true, Remaining: limit - min(s.counter, limit), OverLimit: s.counter > limit}
}

func (s *counterService) Read(context.Context, string, string, ratelimit.Descriptor) (ratelimit.Answer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.answer(), nil
}

func (s *counterService) Credit(_ context.Context, _, _ string, d ratelimit.Descriptor, units uint64) (ratelimit.Answer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.fail != nil {
		return ratelimit.Answer{}, s.fail
	}

	s.credited = append(s.credited, credited{d, units})
	s.counter -= min(s.counter, uint32(units))

	return s.answer(), nil
}

type memoryRequests struct {
	mu        sync.Mutex
	list      []budgets.Request
	raises    []budgets.Raise
	truncated bool
	extraOpen int
}

func (m *memoryRequests) List(_ context.Context, f budgets.RequestFilter) ([]budgets.Request, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out []budgets.Request

	for _, r := range m.list {
		if (f.Gateway == "" || r.Gateway == f.Gateway) && (f.Month == "" || r.Month == f.Month) {
			out = append(out, r)
		}
	}

	return out, m.truncated, nil
}

func (m *memoryRequests) CountOpen(_ context.Context, gateway, month string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	n := m.extraOpen

	for _, r := range m.list {
		if r.Gateway == gateway && r.Month == month && r.State == budgets.RequestOpen {
			n++
		}
	}

	return n, nil
}

func (m *memoryRequests) Get(_ context.Context, gateway string, id int64, _ string) (budgets.Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, r := range m.list {
		if r.Gateway == gateway && r.ID == id {
			return r, nil
		}
	}

	return budgets.Request{}, budgets.ErrRequestNotFound
}

func (m *memoryRequests) Decline(_ context.Context, gateway string, id int64, actor identity.Actor, reason, _ string) (budgets.Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for i, r := range m.list {
		if r.Gateway != gateway || r.ID != id {
			continue
		}

		if r.State != budgets.RequestOpen {
			return budgets.Request{}, budgets.ErrRequestDecided
		}

		m.list[i].State, m.list[i].Decider, m.list[i].Decision, m.list[i].Decided = budgets.RequestDeclined, actor, reason, testNow

		return m.list[i], nil
	}

	return budgets.Request{}, budgets.ErrRequestNotFound
}

func (m *memoryRequests) BeginRaise(ctx context.Context, x budgets.Raise, read func(context.Context) (int64, error)) (budgets.Raise, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if x.IdempotencyKey != "" {
		if i := slices.IndexFunc(m.raises, func(r budgets.Raise) bool { return r.IdempotencyKey == x.IdempotencyKey }); i >= 0 {
			seen := m.raises[i]
			seen.Repeated = true

			return seen, nil
		}
	}

	if x.RequestID != nil {
		i := slices.IndexFunc(m.list, func(r budgets.Request) bool { return r.ID == *x.RequestID })

		switch {
		case m.list[i].State != budgets.RequestOpen:
			return budgets.Raise{}, budgets.ErrRequestDecided
		case x.Requested > m.list[i].Units:
			return budgets.Raise{}, budgets.ErrAboveRequest
		}
	}

	counter, err := read(ctx)
	if err != nil {
		return budgets.Raise{}, err
	}

	x.Counter = counter
	if x.Units, err = budgets.CreditOf(x.Requested, counter, 0); err != nil {
		return budgets.Raise{}, err
	}

	x.ID, x.State, x.Created = int64(len(m.raises)+1), budgets.RaisePending, testNow
	m.raises = append(m.raises, x)

	return x, nil
}

func (m *memoryRequests) FinishRaise(_ context.Context, x budgets.Raise, state budgets.RaiseState, remaining *int64, cause error) (budgets.Raise, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	x.State, x.Remaining, x.Done = state, remaining, testNow
	if cause != nil {
		x.Error = cause.Error()
	}

	if x.State == budgets.RaiseApplied && x.RequestID != nil {
		i := slices.IndexFunc(m.list, func(r budgets.Request) bool { return r.ID == *x.RequestID })
		m.list[i].State, m.list[i].Raise = budgets.RequestGranted, &x
	}

	m.raises[x.ID-1] = x

	return x, nil
}

type keyReader map[string]keys.Key

func (k keyReader) Get(_ context.Context, name string) (keys.Key, []keys.Revision, error) {
	if key, ok := k[name]; ok {
		return key, nil, nil
	}

	return keys.Key{}, nil, keys.ErrNotFound
}

type raiseEnv struct {
	*fixture

	requests *memoryRequests
	service  *counterService
}

func newRaiseEnv(t *testing.T) *raiseEnv {
	t.Helper()

	settings := budgets.Settings{
		Gateway: "default", PortalManaged: true, UnitsPerCurrencyUnit: 100_000,
		Policies:  []budgets.PolicyRef{{Namespace: "ai-gateway", Name: "people"}},
		KeyPolicy: budgets.PolicyRef{Namespace: "ai-keys", Name: "virtual-keys"},
		Entries:   map[string]budgets.Mapping{"tier": {Field: budgets.Tier, Label: "Tier"}, "user": {Field: budgets.Caller, Label: "Person"}},
	}

	e := &raiseEnv{
		fixture: &fixture{mux: http.NewServeMux(), audit: &audit{}},
		requests: &memoryRequests{list: []budgets.Request{{
			ID: 1, Gateway: "default", Month: "2026-12", Requester: identity.Actor{Name: "alice", Subject: "sub-alice"},
			Target: budgets.BudgetTarget([]string{"tier", "user"}, []string{"large", "sub-alice"}), Units: 500_000,
			Reason: "deadline", State: budgets.RequestOpen,
		}}},
		service: &counterService{limit: 2_000_000, counter: 1_500_000},
	}

	u := budgets.NewUsage(settings, raisePolicies, nil, noJournal{}, nil).WithCredit(e.service)
	k := keyReader{
		"ci":      {Name: "ci", Managed: true, MonthlyBudget: money.PerUnit * 20, BudgetMode: budget.Hard},
		"soft":    {Name: "soft", Managed: true, MonthlyBudget: money.PerUnit * 20, BudgetMode: budget.Soft},
		"revoked": {Name: "revoked", Ended: keys.ActionRevoked, MonthlyBudget: money.PerUnit},
	}

	a := New([]Gateway{{Name: "default", Usage: u, Keys: k}}, []string{"default", "staging"}, e.audit, slog.New(slog.DiscardHandler)).
		WithRequests(e.requests)
	a.now = func() time.Time { return testNow }
	a.Register(e.mux)

	return e
}

type raiseBody struct {
	Raise budgets.RaiseJSON `json:"raise"`
	Error struct {
		Code string `json:"code"`
	} `json:"error"`
}

func TestRaise(t *testing.T) {
	t.Parallel()

	budget := `{"kind":"budget","dimension":"tier/user","values":["large","sub-alice"]}`

	tests := []struct {
		name        string
		body        string
		counter     uint32
		fail        error
		want        int
		wantCode    string
		wantAmount  string
		wantCapped  bool
		wantEntries []ratelimit.Entry
		wantLimit   *uint32
	}{
		{
			name: "a person's budget", body: `{"target":` + budget + `,"amount":"10.00","reason":"conference"}`, counter: 1_500_000,
			want: http.StatusCreated, wantAmount: "10.00", wantEntries: []ratelimit.Entry{{Key: "tier", Value: "large"}, {Key: "user", Value: "sub-alice"}},
		},
		{
			name: "capped at the counter", body: `{"target":` + budget + `,"amount":"20.00","reason":"conference"}`, counter: 600_000,
			want: http.StatusCreated, wantAmount: "6.00", wantCapped: true, wantEntries: []ratelimit.Entry{{Key: "tier", Value: "large"}, {Key: "user", Value: "sub-alice"}},
		},
		{
			name: "a hard key", body: `{"target":{"kind":"key","key":"ci"},"amount":"3.00","reason":"release"}`, counter: 1_000_000,
			want: http.StatusCreated, wantAmount: "3.00", wantEntries: []ratelimit.Entry{{Key: "virtual_key", Value: "ci"}}, wantLimit: new(uint32(2_000_000)),
		},
		{
			name: "a soft key", body: `{"target":{"kind":"key","key":"soft"},"amount":"3.00","reason":"release"}`, counter: 1_000_000,
			want: http.StatusCreated, wantAmount: "3.00", wantEntries: []ratelimit.Entry{{Key: "virtual_key", Value: "soft"}}, wantLimit: new(uint32(ratelimit.MaxUnits)),
		},
		{name: "a revoked key", body: `{"target":{"kind":"key","key":"revoked"},"amount":"1.00","reason":"r"}`, want: http.StatusNotFound, wantCode: "not_found"},
		{name: "an unknown key", body: `{"target":{"kind":"key","key":"nope"},"amount":"1.00","reason":"r"}`, want: http.StatusNotFound, wantCode: "not_found"},
		{name: "nothing used", body: `{"target":` + budget + `,"amount":"1.00","reason":"r"}`, counter: 0, want: http.StatusConflict, wantCode: "nothing_to_credit"},
		{name: "no reason", body: `{"target":` + budget + `,"amount":"1.00"}`, counter: 10, want: http.StatusBadRequest, wantCode: "invalid"},
		{name: "no target", body: `{"amount":"1.00","reason":"r"}`, want: http.StatusBadRequest, wantCode: "invalid"},
		{name: "a value short", body: `{"target":{"kind":"budget","dimension":"tier/user","values":["large"]},"amount":"1.00","reason":"r"}`, counter: 10, want: http.StatusBadRequest, wantCode: "invalid"},
		{name: "a zero amount", body: `{"target":` + budget + `,"amount":"0.00","reason":"r"}`, counter: 10, want: http.StatusBadRequest, wantCode: "invalid"},
		{
			name: "the service does not answer", body: `{"target":` + budget + `,"amount":"1.00","reason":"r"}`, counter: 1_000_000, fail: errors.New("unavailable"),
			want: http.StatusBadGateway, wantCode: "credit_unknown",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := newRaiseEnv(t)
			e.service.counter, e.service.fail = tt.counter, tt.fail

			w := e.do(t, &admin1, http.MethodPost, "/api/v1/raises", tt.body)
			if w.Code != tt.want {
				t.Fatalf("POST = %d %s, want %d", w.Code, w.Body, tt.want)
			}

			got := decode[raiseBody](t, w)
			if got.Error.Code != tt.wantCode {
				t.Fatalf("code = %q, want %q", got.Error.Code, tt.wantCode)
			}

			if tt.want != http.StatusCreated {
				if tt.wantCode == "credit_unknown" && got.Raise.State != budgets.RaiseUnknown {
					t.Fatalf("raise = %+v, want unknown", got.Raise)
				}

				return
			}

			checkApplied(t, got.Raise, tt.wantAmount, tt.wantCapped)
			checkDescriptor(t, e.service.credited[0], tt.wantEntries, tt.wantLimit)
		})
	}
}

func checkApplied(t *testing.T, got budgets.RaiseJSON, amount string, capped bool) {
	t.Helper()

	if got.State != budgets.RaiseApplied || got.Amount.String() != amount || got.Capped != capped ||
		got.UsedUp == nil || *got.UsedUp || got.Actor.Name != "admin1" {
		t.Fatalf("raise = %+v", got)
	}
}

func checkDescriptor(t *testing.T, c credited, entries []ratelimit.Entry, limit *uint32) {
	t.Helper()

	if !slices.Equal(c.d.Entries, entries) || (limit == nil) != (c.d.MonthlyLimit == nil) ||
		limit != nil && *limit != *c.d.MonthlyLimit {
		t.Fatalf("credited %+v", c)
	}
}

func TestRaise_grantsARequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		body       string
		want       int
		wantAmount string
	}{
		{name: "in full", body: `{"request_id":1}`, want: http.StatusCreated, wantAmount: "5.00"},
		{name: "in part with a reason", body: `{"request_id":1,"amount":"2.00","reason":"half now"}`, want: http.StatusCreated, wantAmount: "2.00"},
		{name: "in part without a reason", body: `{"request_id":1,"amount":"2.00"}`, want: http.StatusBadRequest},
		{name: "above the request", body: `{"request_id":1,"amount":"6.00","reason":"more"}`, want: http.StatusBadRequest},
		{
			name: "with another target", want: http.StatusBadRequest,
			body: `{"request_id":1,"target":{"kind":"key","key":"ci"},"reason":"r"}`,
		},
		{name: "an unknown request", body: `{"request_id":7}`, want: http.StatusNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := newRaiseEnv(t)

			w := e.do(t, &admin1, http.MethodPost, "/api/v1/raises", tt.body)
			if w.Code != tt.want {
				t.Fatalf("POST = %d %s, want %d", w.Code, w.Body, tt.want)
			}

			if tt.want != http.StatusCreated {
				return
			}

			if got := decode[raiseBody](t, w).Raise; got.Amount.String() != tt.wantAmount || got.RequestID == nil || *got.RequestID != 1 {
				t.Fatalf("raise = %+v", got)
			}

			list := decode[requestsJSON](t, e.do(t, &admin1, http.MethodGet, "/api/v1/budget-requests", ""))
			if list.Open != 0 || list.Requests[0].State != budgets.RequestGranted || list.Requests[0].Granted == nil ||
				list.Requests[0].Granted.String() != tt.wantAmount {
				t.Fatalf("requests = %+v", list)
			}

			if w := e.do(t, &admin1, http.MethodPost, "/api/v1/raises", `{"request_id":1}`); w.Code != http.StatusConflict {
				t.Fatalf("a second grant = %d %s, want 409", w.Code, w.Body)
			}
		})
	}
}

func TestRaise_idempotencyKey(t *testing.T) {
	t.Parallel()

	e := newRaiseEnv(t)
	body := `{"target":{"kind":"key","key":"ci"},"amount":"1.00","reason":"release"}`

	post := func(key string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/raises", strings.NewReader(body))
		r = r.WithContext(identity.WithActor(r.Context(), admin1))
		r.Header.Set(CSRFHeader, "1")
		r.Header.Set(IdempotencyHeader, key)

		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, r)

		return w
	}

	first, second := post("dialog-1"), post("dialog-1")
	if first.Code != http.StatusCreated || second.Code != http.StatusOK || len(e.service.credited) != 1 {
		t.Fatalf("first %d, repeated %d, %d credits; want 201, 200 and one credit", first.Code, second.Code, len(e.service.credited))
	}

	if a, b := decode[raiseBody](t, first).Raise, decode[raiseBody](t, second).Raise; a.ID != b.ID {
		t.Fatalf("the repeat answered raise %d, the first %d", b.ID, a.ID)
	}

	if w := post("not valid!"); w.Code != http.StatusBadRequest {
		t.Fatalf("an invalid key = %d", w.Code)
	}
}

func TestBudgetRequests_openCountAndTruncation(t *testing.T) {
	t.Parallel()

	e := newRaiseEnv(t)
	e.requests.truncated, e.requests.extraOpen = true, 600

	list := decode[requestsJSON](t, e.do(t, &admin1, http.MethodGet, "/api/v1/budget-requests", ""))
	if list.Open != 601 || !list.Truncated {
		t.Fatalf("GET = open %d, truncated %t; want the count of every open request and the cut", list.Open, list.Truncated)
	}

	past := decode[requestsJSON](t, e.do(t, &admin1, http.MethodGet, "/api/v1/budget-requests?month=2026-11", ""))
	if past.Open != 0 {
		t.Fatalf("a past month counts %d open", past.Open)
	}
}

func TestBudgetRequests(t *testing.T) {
	t.Parallel()

	e := newRaiseEnv(t)

	list := decode[requestsJSON](t, e.do(t, &admin1, http.MethodGet, "/api/v1/budget-requests", ""))
	if list.Open != 1 || list.Month != "2026-12" || len(list.Months) != 13 || len(list.Requests) != 1 {
		t.Fatalf("GET = %+v", list)
	}

	checkListed(t, list.Requests[0])

	if w := e.do(t, &admin1, http.MethodGet, "/api/v1/budget-requests?month=2025-11", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("a month too far back = %d", w.Code)
	}

	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/budget-requests", ""},
		{http.MethodPost, "/api/v1/budget-requests/1/decline", `{"reason":"r"}`},
		{http.MethodPost, "/api/v1/raises", `{"request_id":1}`},
	} {
		if w := e.do(t, &employee1, c.method, c.path, c.body); w.Code != http.StatusForbidden {
			t.Errorf("%s %s as a person = %d, want 403", c.method, c.path, w.Code)
		}
	}
}

func checkListed(t *testing.T, r budgets.RequestJSON) {
	t.Helper()

	if r.Amount.String() != "5.00" || r.Requester.Name != "alice" || r.Target.Dimension != "tier/user" ||
		len(r.Target.Entries) != 2 || r.Target.Entries[0].Label != "Tier" || r.Target.Entries[1].Field != budgets.Caller {
		t.Fatalf("request = %+v", r)
	}
}

func TestBudgetRequests_decline(t *testing.T) {
	t.Parallel()

	e := newRaiseEnv(t)

	for name, c := range map[string]struct {
		path, body string
		want       int
	}{
		"no reason":       {"/api/v1/budget-requests/1/decline", `{"reason":""}`, http.StatusBadRequest},
		"unknown":         {"/api/v1/budget-requests/9/decline", `{"reason":"r"}`, http.StatusNotFound},
		"not a number":    {"/api/v1/budget-requests/x/decline", `{"reason":"r"}`, http.StatusNotFound},
		"another gateway": {"/api/v1/budget-requests/1/decline?gateway=staging", `{"reason":"r"}`, http.StatusNotFound},
	} {
		if w := e.do(t, &admin1, http.MethodPost, c.path, c.body); w.Code != c.want {
			t.Errorf("decline %s = %d %s, want %d", name, w.Code, w.Body, c.want)
		}
	}

	w := e.do(t, &admin1, http.MethodPost, "/api/v1/budget-requests/1/decline", `{"reason":"use the team budget"}`)
	if got := decode[map[string]budgets.RequestJSON](t, w)["request"]; w.Code != http.StatusOK || got.State != budgets.RequestDeclined ||
		got.Decision != "use the team budget" || got.Decider == nil || got.Decider.Name != "admin1" {
		t.Fatalf("decline = %d %s", w.Code, w.Body)
	}

	if w := e.do(t, &admin1, http.MethodPost, "/api/v1/budget-requests/1/decline", `{"reason":"again"}`); w.Code != http.StatusConflict {
		t.Fatalf("a second decline = %d", w.Code)
	}
}
