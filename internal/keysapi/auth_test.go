package keysapi

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

type route struct {
	method, path, body string
	ok                 int
}

var routes = []route{
	{method: http.MethodGet, path: "/api/v1/gateways", ok: http.StatusOK},
	{method: http.MethodGet, path: "/api/v1/keys", ok: http.StatusOK},
	{method: http.MethodPost, path: "/api/v1/keys", body: `{"name":"route-test","purpose":"p","cost_center":"CC-1","models":["low"],"monthly_budget":"1.00","expires":"2027-01-01"}`, ok: http.StatusCreated},
	{method: http.MethodGet, path: "/api/v1/keys/route-test", ok: http.StatusOK},
	{method: http.MethodPatch, path: "/api/v1/keys/route-test", body: `{"purpose":"q","reason":"r"}`, ok: http.StatusOK},
	{method: http.MethodPost, path: "/api/v1/keys/route-test/rotate", body: `{"overlap_days":1,"reason":"r"}`, ok: http.StatusOK},
	{method: http.MethodPost, path: "/api/v1/keys/route-test/revoke-previous", body: `{"reason":"r"}`, ok: http.StatusOK},
	{method: http.MethodPost, path: "/api/v1/keys/route-test/revoke", body: `{"reason":"r","confirm_name":"route-test"}`, ok: http.StatusOK},
	{method: http.MethodGet, path: "/api/v1/audit", ok: http.StatusOK},
	{method: http.MethodGet, path: "/api/v1/audit.csv", ok: http.StatusOK},
	{method: http.MethodGet, path: "/api/v1/models", ok: http.StatusOK},
	{method: http.MethodGet, path: "/api/v1/gateway", ok: http.StatusOK},
}

func TestRegister_refused(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	Register(mux, Deps{Log: slog.New(slog.DiscardHandler)})

	for _, rt := range routes {
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			t.Parallel()

			cases := []struct {
				name    string
				actor   *identity.Actor
				headers map[string]string
				status  int
				code    string
				write   bool
			}{
				{name: "anonymous", status: http.StatusUnauthorized, code: "unauthenticated"},
				{name: "non-admin", actor: employee, status: http.StatusForbidden, code: "forbidden"},
				{name: "admin without csrf header", actor: admin, headers: map[string]string{CSRFHeader: ""}, status: http.StatusForbidden, code: "csrf", write: true},
				{name: "admin with a wrong csrf header", actor: admin, headers: map[string]string{CSRFHeader: "true"}, status: http.StatusForbidden, code: "csrf", write: true},
			}

			for _, c := range cases {
				if c.write && rt.method == http.MethodGet {
					continue
				}

				w := do(t, mux, call{method: rt.method, path: rt.path, body: rt.body, actor: c.actor, headers: c.headers})

				var body errorBody
				if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
					t.Fatalf("%s: body %q: %v", c.name, w.Body, err)
				}

				expect(t, c.name, []any{w.Code, body.Error.Code}, []any{c.status, c.code})
			}
		})
	}
}

func TestRegister_admin(t *testing.T) {
	t.Parallel()

	s := newServer(t)

	for _, rt := range routes {
		w := s.admin(t, rt.method, rt.path, rt.body, map[string]string{"If-Match": ifMatchFor(t, s, rt)})
		if w.Code != rt.ok {
			t.Errorf("%s %s = %d %s, want %d", rt.method, rt.path, w.Code, w.Body, rt.ok)
		}

		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: Cache-Control = %q", rt.method, rt.path, w.Header().Get("Cache-Control"))
		}
	}
}

func ifMatchFor(t *testing.T, s *server, rt route) string {
	t.Helper()

	if rt.method != http.MethodPatch && !strings.HasSuffix(rt.path, "/revoke-previous") {
		return ""
	}

	w := s.admin(t, http.MethodGet, "/api/v1/keys/route-test", "", nil)

	return w.Header().Get("ETag")
}
