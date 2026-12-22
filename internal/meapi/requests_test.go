package meapi

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

type fakeRequests struct {
	mu      sync.Mutex
	list    []budgets.Request
	filter  budgets.RequestFilter
	credits map[string]int64
}

func (f *fakeRequests) Open(_ context.Context, r budgets.Request) (budgets.Request, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, o := range f.list {
		if o.Gateway == r.Gateway && o.Month == r.Month && o.State == budgets.RequestOpen && o.Target.Equal(r.Target) {
			return budgets.Request{}, budgets.ErrRequestOpen
		}
	}

	r.ID, r.State, r.Created = int64(len(f.list)+1), budgets.RequestOpen, now
	f.list = append(f.list, r)

	return r, nil
}

func (f *fakeRequests) KeyCredits(_ context.Context, gateway, month string) (map[string]int64, error) {
	if gateway != "default" || month != "2026-12" {
		return map[string]int64{}, nil
	}

	return f.credits, nil
}

func (f *fakeRequests) List(_ context.Context, filter budgets.RequestFilter) ([]budgets.Request, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.filter = filter

	var out []budgets.Request

	for _, r := range f.list {
		if filter.Requester == nil || r.Requester.Subject == filter.Requester.Subject && r.Requester.Issuer == filter.Requester.Issuer {
			out = append(out, r)
		}
	}

	return out, false, nil
}

type requestEnv struct {
	mux      *http.ServeMux
	requests *fakeRequests
}

func newRequestEnv(t *testing.T) *requestEnv {
	t.Helper()

	cfg, err := ratelimit.Parse([]byte(rendered))
	if err != nil {
		t.Fatal(err)
	}

	service := &rateLimitService{cfg: cfg, used: map[string]uint32{"small/" + employee1.Person: 500_000, "large/" + employee2.Person: 100, "large/" + employee1.Subject: 100}}
	u := budgets.NewUsage(budgets.Settings{
		Gateway: "default", Policies: []budgets.PolicyRef{{Namespace: "ns", Name: "p"}}, UnitsPerCurrencyUnit: 100_000,
		Entries: map[string]budgets.Mapping{"tier": {Field: budgets.Tier, Label: "Tier"}, "user": {Field: budgets.Caller}},
	}, tierCluster{}, tierCluster{}, noFacts{}, service).WithClock(func() time.Time { return now })

	mine := identity.Contact{Kind: identity.ContactPerson, Email: employee1.Email, Name: "employee1"}
	theirs := identity.Contact{Kind: identity.ContactPerson, Email: employee2.Email, Name: "employee2"}
	k := fakeKeys{list: []keys.Key{
		{Name: "ci", Managed: true, Owner: mine, MonthlyBudget: money.PerUnit * 50, Expires: now.Add(30 * 24 * time.Hour)},
		{Name: "unbudgeted", Managed: true, Owner: mine},
		{Name: "expired", Managed: true, Owner: mine, MonthlyBudget: money.PerUnit, Expires: now.Add(-time.Hour)},
		{Name: "theirs", Managed: true, Owner: theirs, MonthlyBudget: money.PerUnit * 50},
	}}

	journal := &fakeJournal{keyTotals: map[string]map[string]usage.Total{"default": {"ci": {Spend: 50 * money.PerUnit, Calls: 9}}}}
	env := &requestEnv{mux: http.NewServeMux(), requests: &fakeRequests{}}
	a := New(journal, []Gateway{{Name: "default", Keys: k}, {Name: "remote", Keys: k}}, []*budgets.Usage{u}, slog.New(slog.DiscardHandler)).
		WithRequests(env.requests)
	a.now = func() time.Time { return now }
	a.Register(env.mux)

	return env
}

func (e *requestEnv) post(t *testing.T, path, body string, actor identity.Actor) *httptest.ResponseRecorder {
	t.Helper()

	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
	r = r.WithContext(identity.WithActor(r.Context(), actor))
	r.Header.Set(CSRFHeader, "1")

	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)

	return w
}

func TestRequest(t *testing.T) {
	t.Parallel()

	own := `{"kind":"budget","dimension":"tier/user","values":["small","` + employee1.Person + `"]}`

	tests := []struct {
		name     string
		path     string
		body     string
		want     int
		wantCode string
	}{
		{name: "own tier budget", body: `{"target":` + own + `,"amount":"10.00","reason":"deadline"}`, want: http.StatusCreated},
		{name: "own key", body: `{"target":{"kind":"key","key":"ci"},"amount":"5.00","reason":"release"}`, want: http.StatusCreated},
		{
			name: "someone else's budget", want: http.StatusNotFound, wantCode: "not_found",
			body: `{"target":{"kind":"budget","dimension":"tier/user","values":["large","` + employee2.Person + `"]},"amount":"1.00","reason":"r"}`,
		},
		{
			name: "a tier the person did not use", want: http.StatusNotFound, wantCode: "not_found",
			body: `{"target":{"kind":"budget","dimension":"tier/user","values":["large","` + employee1.Person + `"]},"amount":"1.00","reason":"r"}`,
		},
		{
			name: "a budget under the person's subject", want: http.StatusNotFound, wantCode: "not_found",
			body: `{"target":{"kind":"budget","dimension":"tier/user","values":["large","` + employee1.Subject + `"]},"amount":"1.00","reason":"r"}`,
		},
		{name: "someone else's key", body: `{"target":{"kind":"key","key":"theirs"},"amount":"1.00","reason":"r"}`, want: http.StatusNotFound, wantCode: "not_found"},
		{name: "an expired key", body: `{"target":{"kind":"key","key":"expired"},"amount":"1.00","reason":"r"}`, want: http.StatusNotFound, wantCode: "not_found"},
		{name: "a key without a budget", body: `{"target":{"kind":"key","key":"unbudgeted"},"amount":"1.00","reason":"r"}`, want: http.StatusNotFound, wantCode: "not_found"},
		{
			name: "a gateway without budgets", path: "?gateway=remote", want: http.StatusNotFound, wantCode: "budgets_off",
			body: `{"target":{"kind":"key","key":"ci"},"amount":"1.00","reason":"r"}`,
		},
		{name: "no reason", body: `{"target":` + own + `,"amount":"1.00","reason":" "}`, want: http.StatusBadRequest, wantCode: "invalid"},
		{name: "no amount", body: `{"target":` + own + `,"reason":"r"}`, want: http.StatusBadRequest, wantCode: "invalid"},
		{name: "a negative amount", body: `{"target":` + own + `,"amount":"-1.00","reason":"r"}`, want: http.StatusBadRequest, wantCode: "invalid"},
		{name: "above the largest counter", body: `{"target":` + own + `,"amount":"50000.00","reason":"r"}`, want: http.StatusBadRequest, wantCode: "invalid"},
		{name: "a requester in the body", body: `{"target":` + own + `,"amount":"1.00","reason":"r","requester":"employee2"}`, want: http.StatusBadRequest, wantCode: "invalid"},
		{name: "an unknown kind", body: `{"target":{"kind":"person"},"amount":"1.00","reason":"r"}`, want: http.StatusBadRequest, wantCode: "invalid"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := newRequestEnv(t)

			w := e.post(t, "/api/v1/me/budget-requests"+tt.path, tt.body, employee1)
			if w.Code != tt.want {
				t.Fatalf("POST = %d %s, want %d", w.Code, w.Body, tt.want)
			}

			if tt.want != http.StatusCreated {
				if body := decode[errorJSON](t, w); body.Error.Code != tt.wantCode || len(e.requests.list) != 0 {
					t.Fatalf("POST = %s, %d stored; want %s and nothing stored", w.Body, len(e.requests.list), tt.wantCode)
				}

				return
			}

			checkStored(t, decode[map[string]budgets.RequestJSON](t, w)["request"], e.requests.list[0])

			if w := e.post(t, "/api/v1/me/budget-requests"+tt.path, tt.body, employee1); w.Code != http.StatusConflict {
				t.Fatalf("a second open request = %d %s, want 409", w.Code, w.Body)
			}
		})
	}
}

func checkStored(t *testing.T, got budgets.RequestJSON, stored budgets.Request) {
	t.Helper()

	if got.State != budgets.RequestOpen || got.Month != "2026-12" || stored.Requester.Subject != employee1.Subject ||
		stored.Requester.Issuer != employee1.Issuer || stored.Gateway != "default" {
		t.Fatalf("request = %+v, stored %+v", got, stored)
	}

	if stored.Target.Kind == budgets.TargetBudget && (stored.Units != 1_000_000 || !slices.Equal(got.Target.Values, []string{"small", employee1.Person})) {
		t.Fatalf("stored %+v, answered %+v", stored, got)
	}
}

func TestRequest_withoutPersonID(t *testing.T) {
	t.Parallel()

	e := newRequestEnv(t)
	nobody := employee1
	nobody.Person = ""

	for _, values := range [][]string{{"small", ""}, {"small", employee1.Person}, {"small", employee1.Subject}} {
		body := `{"target":{"kind":"budget","dimension":"tier/user","values":["` + strings.Join(values, `","`) + `"]},"amount":"1.00","reason":"r"}`
		if w := e.post(t, "/api/v1/me/budget-requests", body, nobody); w.Code != http.StatusNotFound {
			t.Errorf("%v = %d %s, want 404 without a person id", values, w.Code, w.Body)
		}
	}

	if w := e.post(t, "/api/v1/me/budget-requests", `{"target":{"kind":"key","key":"ci"},"amount":"1.00","reason":"r"}`, nobody); w.Code != http.StatusCreated {
		t.Errorf("own key = %d %s, want 201: keys are owned by the sign-in", w.Code, w.Body)
	}
}

func TestRequest_needsTheCSRFHeader(t *testing.T) {
	t.Parallel()

	e := newRequestEnv(t)
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/me/budget-requests",
		strings.NewReader(`{"target":{"kind":"key","key":"ci"},"amount":"1.00","reason":"r"}`))
	r = r.WithContext(identity.WithActor(r.Context(), employee1))

	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)

	if w.Code != http.StatusForbidden || len(e.requests.list) != 0 {
		t.Fatalf("POST without the header = %d", w.Code)
	}
}

func TestKeys_creditedSpend(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name         string
		credits      map[string]int64
		wantStatus   keys.Status
		wantPercent  int
		wantCredited string
	}{
		{name: "without a credit", wantStatus: keys.StatusBudgetUsed, wantPercent: 100},
		{name: "with a credit", credits: map[string]int64{"ci": 2_000_000}, wantStatus: keys.StatusActive, wantPercent: 60, wantCredited: "20.00"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := newRequestEnv(t)
			e.requests.credits = tt.credits

			got := decode[keysJSON](t, get(t, e.mux, "/api/v1/me/keys", &employee1))
			i := slices.IndexFunc(got.Keys, func(k keyJSON) bool { return k.Gateway == "default" && k.Name == "ci" })
			k := got.Keys[i]

			credited := ""
			if k.CreditedMonth != nil {
				credited = k.CreditedMonth.String()
			}

			if k.Status != tt.wantStatus || *k.UsedPercent != tt.wantPercent || k.SpendMonth.String() != "50.00" || credited != tt.wantCredited {
				t.Fatalf("key = status %s, used %d %%, spend %s, credited %q", k.Status, *k.UsedPercent, k.SpendMonth, credited)
			}
		})
	}
}

func TestMyRequests(t *testing.T) {
	t.Parallel()

	e := newRequestEnv(t)

	for _, actor := range []identity.Actor{employee1, employee2} {
		if w := e.post(t, "/api/v1/me/budget-requests", `{"target":{"kind":"key","key":"ci"},"amount":"1.00","reason":"r"}`, actor); actor.Subject == employee1.Subject && w.Code != http.StatusCreated {
			t.Fatalf("POST = %d %s", w.Code, w.Body)
		}
	}

	e.requests.list = append(e.requests.list, budgets.Request{
		ID: 9, Gateway: "default", Month: "2026-11", Requester: employee2, Target: budgets.KeyTarget("theirs"), Units: 1, State: budgets.RequestOpen,
	})

	w := get(t, e.mux, "/api/v1/me/budget-requests?subject="+employee2.Subject, &employee1)
	if w.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", w.Code, w.Body)
	}

	got := decode[myRequestsJSON](t, w)
	if len(got.Requests) != 1 || got.Requests[0].Target.Key != "ci" || got.Requests[0].Amount != money.PerUnit {
		t.Fatalf("GET = %+v", got)
	}

	if f := e.requests.filter; f.Requester == nil || f.Requester.Subject != employee1.Subject || f.Since != "2025-12" || f.Current != "2026-12" {
		t.Fatalf("filter = %+v", f)
	}
}

func TestMyRequests_hidesTheAdminsSubject(t *testing.T) {
	t.Parallel()

	admin := identity.Actor{Name: "Ada Admin", Subject: "sub-of-the-admin", Issuer: employee1.Issuer, Admin: true}
	target := budgets.KeyTarget("ci")

	e := newRequestEnv(t)
	e.requests.list = []budgets.Request{{
		ID: 1, Gateway: "default", Month: "2026-12", Requester: employee1, Target: target, Units: 1,
		State: budgets.RequestGranted, Decided: now, Decider: admin,
		Raise: &budgets.Raise{
			ID: 1, Gateway: "default", Month: "2026-12", Actor: admin, Target: target, Requested: 1, Units: 1,
			State: budgets.RaiseFailed, Error: "ask 10.0.0.7:8081",
		},
	}}

	w := get(t, e.mux, "/api/v1/me/budget-requests", &employee1)
	if w.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", w.Code, w.Body)
	}

	body := w.Body.String()
	if strings.Contains(body, admin.Subject) || strings.Contains(body, "10.0.0.7") {
		t.Errorf("GET = %s, want neither the admin's subject nor the raise's error", body)
	}

	got := decode[myRequestsJSON](t, w)
	if len(got.Requests) != 1 || got.Requests[0].Decider == nil || got.Requests[0].Decider.Name != admin.Name || got.Requests[0].Requester.Subject != employee1.Subject {
		t.Errorf("GET = %s, want the admin's name and the person's own subject", body)
	}
}
