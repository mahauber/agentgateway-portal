package server

import (
	"cmp"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

const stubStatus = http.StatusTeapot

func stubHandler(t *testing.T, auth Authenticator, patterns ...string) http.Handler {
	t.Helper()

	public, err := url.Parse(origin)
	if err != nil {
		t.Fatal(err)
	}

	register := func(mux *http.ServeMux) {
		for _, p := range patterns {
			mux.HandleFunc(p, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(stubStatus) })
		}
	}

	return Handler(Options{PublicURL: public, Log: slog.New(slog.DiscardHandler), Metrics: NewMetrics()}, auth, register,
		SPA(fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}}))
}

func callAs(t *testing.T, h http.Handler, actor, method, target string) *httptest.ResponseRecorder {
	t.Helper()

	r := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader("{}"))
	r.Header.Set("Origin", origin)

	if actor != "" {
		r.Header.Set("X-Test-Actor", actor)
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	return w
}

func TestAccess_unlistedRoute(t *testing.T) {
	t.Parallel()

	prefix := "/api/v1/"
	h := stubHandler(t, fakeAuth{}, "GET "+prefix+"unlisted", "POST "+prefix+"unlisted", prefix+"any", "GET "+prefix+"tree/",
		"GET "+prefix+"me/unlisted", "GET example.com"+prefix+"host")

	for _, tt := range []struct{ method, target string }{
		{http.MethodGet, prefix + "unlisted"},
		{http.MethodHead, prefix + "unlisted"},
		{http.MethodPost, prefix + "unlisted"},
		{http.MethodGet, prefix + "any"},
		{http.MethodDelete, prefix + "any"},
		{http.MethodOptions, prefix + "any"},
		{"BREW", prefix + "any"},
		{http.MethodConnect, prefix + "any"},
		{http.MethodGet, prefix + "tree/"},
		{http.MethodGet, prefix + "tree/me"},
		{http.MethodGet, prefix + "me/unlisted"},
		{http.MethodGet, prefix + "host"},
	} {
		for _, c := range []struct {
			actor  string
			status int
		}{
			{"", http.StatusUnauthorized},
			{"employee1", http.StatusForbidden},
			{"reader1", http.StatusForbidden},
			{"costreader1", http.StatusForbidden},
			{"admin1", stubStatus},
		} {
			if w := callAs(t, h, c.actor, tt.method, tt.target); w.Code != c.status {
				t.Errorf("%s %s as %q = %d, want %d", tt.method, tt.target, c.actor, w.Code, c.status)
			}
		}
	}

	for _, actor := range []string{"", "employee1"} {
		if w := callAs(t, h, actor, http.MethodGet, prefix+"tree"); w.Code < http.StatusUnauthorized {
			t.Errorf("GET %stree as %q = %d, want no redirect", prefix, actor, w.Code)
		}
	}
}

func TestAccess_paths(t *testing.T) {
	t.Parallel()

	read, personal := ListedRoutes()
	h := stubHandler(t, fakeAuth{}, slices.DeleteFunc(slices.Concat(read, personal), func(p string) bool { return p == "GET /api/v1/me" })...)

	for _, tt := range []struct {
		method, target             string
		anonymous, employee, admin int
		costReader                 int
		location                   string
	}{
		{method: http.MethodGet, target: "/api/v1/keys", anonymous: 401, employee: 403, admin: stubStatus},
		{method: http.MethodHead, target: "/api/v1/keys", anonymous: 401, employee: 403, admin: stubStatus},
		{method: http.MethodGet, target: "/api/v1/keys?gateway=me", anonymous: 401, employee: 403, admin: stubStatus},
		{method: http.MethodGet, target: "/api/v1/focus?format=parquet&version=1.4", anonymous: 401, employee: 403, costReader: stubStatus, admin: stubStatus},
		{method: http.MethodHead, target: "/api/v1/budgets", anonymous: 401, employee: 403, costReader: stubStatus, admin: stubStatus},
		{method: http.MethodGet, target: "/api/v1/budgets/", anonymous: 404, employee: 404, admin: 404},
		{method: http.MethodGet, target: "/api/v1/%6beys", anonymous: 401, employee: 403, admin: stubStatus},
		{method: http.MethodGet, target: "/api/v1/keys/a%2Fb", anonymous: 401, employee: 403, admin: stubStatus},
		{method: http.MethodGet, target: "/api/v1/keys/%2e%2e%2fme", anonymous: 401, employee: 403, admin: stubStatus},
		{method: http.MethodGet, target: "/api/v1/me/keys", anonymous: 401, employee: stubStatus, admin: stubStatus},
		{method: http.MethodHead, target: "/api/v1/me/keys", anonymous: 401, employee: stubStatus, admin: stubStatus},
		{method: http.MethodHead, target: "/api/v1/me", anonymous: 401, employee: 200, admin: 200},

		{method: http.MethodPost, target: "/api/v1/calls", anonymous: 404, employee: 404, admin: 404},
		{method: http.MethodOptions, target: "/api/v1/keys", anonymous: 404, employee: 404, admin: 404},
		{method: "get", target: "/api/v1/keys", anonymous: 404, employee: 404, admin: 404},
		{method: http.MethodConnect, target: "/api/v1/me/../keys", anonymous: 404, employee: 404, admin: 404},
		{method: http.MethodGet, target: "/api/v1/nothing", anonymous: 404, employee: 404, admin: 404},
		{method: http.MethodGet, target: "/api/v1/KEYS", anonymous: 404, employee: 404, admin: 404},
		{method: http.MethodGet, target: "/api/v1/calls/", anonymous: 404, employee: 404, admin: 404},
		{method: http.MethodGet, target: "/api/v1/keys/", anonymous: 404, employee: 404, admin: 404},
		{method: http.MethodGet, target: "/api/v1/me/", anonymous: 404, employee: 404, admin: 404},
		{method: http.MethodGet, target: "/api/v1/calls%2F", anonymous: 404, employee: 404, admin: 404},
		{method: http.MethodGet, target: "/api/v1%2Fkeys", anonymous: 404, employee: 404, admin: 404},
		{method: http.MethodGet, target: "/api/v1/me%2F..%2Fkeys", anonymous: 404, employee: 404, admin: 404},
		{method: http.MethodGet, target: "/api/v1/me/%2e%2e/keys", anonymous: 404, employee: 404, admin: 404},
		{method: http.MethodGet, target: "/api%2Fv1%2Fkeys", anonymous: 404, employee: 404, admin: 404},

		{method: http.MethodGet, target: "//api/v1/keys", anonymous: 307, employee: 307, admin: 307, location: "/api/v1/keys"},
		{method: http.MethodGet, target: "/api//v1/keys", anonymous: 307, employee: 307, admin: 307, location: "/api/v1/keys"},
		{method: http.MethodGet, target: "/api/v1//keys?x=1", anonymous: 307, employee: 307, admin: 307, location: "/api/v1/keys?x=1"},
		{method: http.MethodGet, target: "/api/v1/./keys", anonymous: 307, employee: 307, admin: 307, location: "/api/v1/keys"},
		{method: http.MethodGet, target: "/api/v1/me/../keys", anonymous: 307, employee: 307, admin: 307, location: "/api/v1/keys"},
		{method: http.MethodGet, target: "/auth/../api/v1/keys", anonymous: 307, employee: 307, admin: 307, location: "/api/v1/keys"},
	} {
		for actor, status := range map[string]int{
			"": tt.anonymous, "employee1": tt.employee, "reader1": tt.admin, "costreader1": cmp.Or(tt.costReader, tt.employee), "admin1": tt.admin,
		} {
			w := callAs(t, h, actor, tt.method, tt.target)
			if w.Code != status || w.Header().Get("Location") != tt.location {
				t.Errorf("%s %s as %q = %d to %q, want %d to %q", tt.method, tt.target, actor, w.Code, w.Header().Get("Location"), status, tt.location)
			}
		}
	}
}

type noNameAuth struct{ fakeAuth }

func (noNameAuth) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(identity.WithActor(r.Context(), identity.Actor{Admin: true})))
	})
}

func TestAccess_actorWithoutName(t *testing.T) {
	t.Parallel()

	h := stubHandler(t, noNameAuth{}, "GET /api/v1/keys", "GET /api/v1/me/keys")

	for _, target := range []string{"/api/v1/keys", "/api/v1/me", "/api/v1/me/keys"} {
		w := callAs(t, h, "", http.MethodGet, target)
		if w.Code != http.StatusUnauthorized || errorCode(t, w) != "unauthenticated" {
			t.Errorf("GET %s = %d %s, want 401 unauthenticated", target, w.Code, w.Body)
		}
	}
}

func TestAccess_order(t *testing.T) {
	t.Parallel()

	h := stubHandler(t, fakeAuth{}, "POST /api/v1/keys")

	for _, actor := range []string{"", "employee1", "reader1", "costreader1", "admin1"} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/keys", strings.NewReader("{}"))
		r.Header.Set("Origin", "https://evil.example")
		r.Header.Set("X-Test-Actor", actor)

		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)

		if w.Code != http.StatusForbidden || errorCode(t, w) != "cross_origin" {
			t.Errorf("a write from another origin as %q = %d, want 403 cross_origin before the access table", actor, w.Code)
		}
	}

	for _, actor := range []string{"employee1", "reader1", "costreader1"} {
		w := callAs(t, h, actor, http.MethodPost, "/api/v1/keys")
		if w.Code != http.StatusForbidden || errorCode(t, w) != "forbidden" {
			t.Errorf("a write as %s = %d, want 403 forbidden", actor, w.Code)
		}

		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("headers of a refusal = %v", w.Header())
		}
	}
}

func TestAccess_refusalNamesNoRole(t *testing.T) {
	t.Parallel()

	h := stubHandler(t, fakeAuth{}, "GET /api/v1/keys", "GET /api/v1/focus")

	for _, target := range []string{"/api/v1/keys", "/api/v1/focus"} {
		if w := callAs(t, h, "employee1", http.MethodGet, target); w.Code != http.StatusForbidden || strings.Contains(strings.ToLower(w.Body.String()), "admin") {
			t.Errorf("GET %s as employee1 = %d %s, want 403 without a claim that only admins may read it", target, w.Code, w.Body)
		}
	}
}
