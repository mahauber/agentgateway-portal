package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

const origin = "https://portal.example.org"

type fakeAuth struct{}

func (fakeAuth) Login(w http.ResponseWriter, _ *http.Request)    { w.WriteHeader(http.StatusFound) }
func (fakeAuth) Callback(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusFound) }
func (fakeAuth) Logout(w http.ResponseWriter, _ *http.Request)   { w.WriteHeader(http.StatusSeeOther) }

func (fakeAuth) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name := r.Header.Get("X-Test-Actor"); name != "" {
			a := identity.Actor{Name: name, Subject: "sub-" + name, Issuer: "https://id.example", Admin: name == "admin1"}
			if a.Admin {
				a.Email = name + "@example.org"
			}

			switch name {
			case "reader1":
				a.Roles = []identity.Role{identity.Reader}
			case "costreader1":
				a.Roles = []identity.Role{identity.CostReader}
			}

			r = r.WithContext(identity.WithActor(r.Context(), a))
		}

		next.ServeHTTP(w, r)
	})
}

type fixture struct {
	handler  http.Handler
	metrics  *Metrics
	logs     *bytes.Buffer
	deadline time.Duration
}

func newFixture(t *testing.T, hsts time.Duration) *fixture {
	t.Helper()

	public, err := url.Parse(origin)
	if err != nil {
		t.Fatal(err)
	}

	f := &fixture{metrics: NewMetrics(), logs: &bytes.Buffer{}}
	register := func(mux *http.ServeMux) {
		mux.HandleFunc("POST /api/v1/keys", func(w http.ResponseWriter, r *http.Request) {
			if _, err := io.ReadAll(r.Body); err != nil {
				writeError(w, http.StatusRequestEntityTooLarge, "too_large", "too large")

				return
			}

			w.WriteHeader(http.StatusCreated)
		})
		mux.HandleFunc("GET /api/v1/keys/{name}", func(w http.ResponseWriter, r *http.Request) {
			if d, ok := r.Context().Deadline(); ok {
				f.deadline = time.Until(d).Round(time.Second)
			}

			w.WriteHeader(http.StatusOK)
		})

		for _, export := range []string{"GET /api/v1/focus", "GET /api/v1/me/export", "POST /api/v1/people/export"} {
			mux.HandleFunc(export, func(_ http.ResponseWriter, r *http.Request) {
				if d, ok := r.Context().Deadline(); ok {
					f.deadline = time.Until(d).Round(time.Second)
				}
			})
		}

		mux.HandleFunc("GET /api/v1/panic", func(http.ResponseWriter, *http.Request) {
			panic("the key is vk-secret")
		})
		mux.HandleFunc("GET /api/v1/abort", func(http.ResponseWriter, *http.Request) {
			panic(http.ErrAbortHandler)
		})
	}

	spa := SPA(fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}})
	f.handler = Handler(Options{
		PublicURL: public, FormOrigin: "https://id.example.org", HSTSMaxAge: hsts, Currency: "EUR",
		Log: slog.New(slog.NewTextHandler(f.logs, nil)), Metrics: f.metrics,
	}, fakeAuth{}, register, spa)

	return f
}

func (f *fixture) do(t *testing.T, method, target string, body io.Reader, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()

	r := httptest.NewRequestWithContext(t.Context(), method, target, body)
	for k, v := range header {
		r.Header.Set(k, v)
	}

	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)

	return w
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()

	var b errorBody
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}

	return b.Error.Code
}

func TestHandler_securityHeaders(t *testing.T) {
	t.Parallel()

	for _, path := range []string{"/", "/api/v1/me", "/auth/login", "/nope.js"} {
		w := newFixture(t, 0).do(t, http.MethodGet, path, nil, nil)
		h := w.Header()

		if csp := h.Get("Content-Security-Policy"); csp != "default-src 'self'; form-action 'self' https://id.example.org; frame-ancestors 'none'; base-uri 'none'" {
			t.Errorf("%s: CSP = %q", path, csp)
		}

		if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "same-origin" || h.Get("Strict-Transport-Security") != "" {
			t.Errorf("%s: headers = %v", path, h)
		}

		if pp := h.Get("Permissions-Policy"); pp != "accelerometer=(), camera=(), display-capture=(), geolocation=(), gyroscope=(), hid=(), "+
			"magnetometer=(), microphone=(), midi=(), payment=(), serial=(), usb=()" {
			t.Errorf("%s: Permissions-Policy = %q", path, pp)
		}
	}

	if hsts := newFixture(t, 365*24*time.Hour).do(t, http.MethodGet, "/", nil, nil).Header().Get("Strict-Transport-Security"); hsts != "max-age=31536000" {
		t.Errorf("HSTS = %q", hsts)
	}
}

func TestHandler_sameOrigin(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		path           string
		origin         string
		expectedStatus int
	}{
		{name: "same origin", path: "/api/v1/keys", origin: origin, expectedStatus: http.StatusCreated},
		{name: "no origin", path: "/api/v1/keys", expectedStatus: http.StatusForbidden},
		{name: "other origin", path: "/api/v1/keys", origin: "https://evil.example", expectedStatus: http.StatusForbidden},
		{name: "other scheme", path: "/api/v1/keys", origin: "http://portal.example.org", expectedStatus: http.StatusForbidden},
		{name: "null", path: "/api/v1/keys", origin: "null", expectedStatus: http.StatusForbidden},
		{name: "logout same origin", path: "/auth/logout", origin: origin, expectedStatus: http.StatusSeeOther},
		{name: "logout other origin", path: "/auth/logout", origin: "https://evil.example", expectedStatus: http.StatusForbidden},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			header := map[string]string{"X-Test-Actor": "admin1"}
			if tt.origin != "" {
				header["Origin"] = tt.origin
			}

			w := newFixture(t, 0).do(t, http.MethodPost, tt.path, strings.NewReader("{}"), header)
			if w.Code != tt.expectedStatus {
				t.Fatalf("status = %d, want %d", w.Code, tt.expectedStatus)
			}

			if w.Code == http.StatusForbidden && errorCode(t, w) != "cross_origin" {
				t.Errorf("code = %s, want cross_origin", errorCode(t, w))
			}
		})
	}
}

func TestHandler_me(t *testing.T) {
	t.Parallel()

	f := newFixture(t, 0)

	if w := f.do(t, http.MethodGet, "/api/v1/me", nil, nil); w.Code != http.StatusUnauthorized || errorCode(t, w) != "unauthenticated" {
		t.Errorf("anonymous me = %d %s", w.Code, w.Body.String())
	}

	for _, tt := range []struct{ actor, expected string }{
		{"admin1", `{"name":"admin1","admin":true,"roles":["admin"],"contact":{"kind":"person","email":"admin1@example.org","name":"admin1"},"currency":"EUR"}`},
		{"reader1", `{"name":"reader1","admin":false,"roles":["reader"],"contact":{"kind":"subject","subject":"sub-reader1","issuer":"https://id.example","name":"reader1"},"currency":"EUR"}`},
		{"costreader1", `{"name":"costreader1","admin":false,"roles":["cost_reader"],"contact":{"kind":"subject","subject":"sub-costreader1","issuer":"https://id.example","name":"costreader1"},"currency":"EUR"}`},
		{"employee1", `{"name":"employee1","admin":false,"roles":[],"contact":{"kind":"subject","subject":"sub-employee1","issuer":"https://id.example","name":"employee1"},"currency":"EUR"}`},
	} {
		w := f.do(t, http.MethodGet, "/api/v1/me", nil, map[string]string{"X-Test-Actor": tt.actor})
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != tt.expected || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("me of %s = %d %s", tt.actor, w.Code, w.Body.String())
		}
	}

	if w := f.do(t, http.MethodGet, "/api/v1/nothing", nil, nil); w.Code != http.StatusNotFound || errorCode(t, w) != "not_found" {
		t.Errorf("unknown API route = %d %s", w.Code, w.Body.String())
	}
}

func TestHandler_limits(t *testing.T) {
	t.Parallel()

	f := newFixture(t, 0)

	admin := map[string]string{"Origin": origin, "X-Test-Actor": "admin1"}

	big := strings.NewReader(strings.Repeat("x", maxBody+1))
	if w := f.do(t, http.MethodPost, "/api/v1/keys", big, admin); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a body over the limit = %d, want the handler to fail reading it", w.Code)
	}

	f.do(t, http.MethodGet, "/api/v1/keys/a", nil, admin)

	if f.deadline != requestDeadline {
		t.Errorf("API deadline = %v, want %v", f.deadline, requestDeadline)
	}

	for method, path := range map[string]string{http.MethodGet: "/api/v1/me/export", http.MethodPost: "/api/v1/people/export", http.MethodHead: "/api/v1/focus"} {
		f.deadline = 0
		f.do(t, method, path, nil, admin)

		if f.deadline != exportDeadline {
			t.Errorf("deadline of %s %s = %v, want %v", method, path, f.deadline, exportDeadline)
		}
	}
}

func TestHandler_panic(t *testing.T) {
	t.Parallel()

	f := newFixture(t, 0)
	admin := map[string]string{"X-Test-Actor": "admin1"}

	w := f.do(t, http.MethodGet, "/api/v1/panic", nil, admin)
	if w.Code != http.StatusInternalServerError || errorCode(t, w) != "internal" || strings.Contains(w.Body.String(), "vk-secret") {
		t.Errorf("panic = %d %s", w.Code, w.Body.String())
	}

	if !strings.Contains(f.logs.String(), "handler panicked") {
		t.Errorf("the panic is not logged: %s", f.logs.String())
	}

	defer func() {
		if v := recover(); v != http.ErrAbortHandler { //nolint:errorlint // the panic value itself is compared
			t.Errorf("recover() = %v, want http.ErrAbortHandler to pass through", v)
		}
	}()

	f.do(t, http.MethodGet, "/api/v1/abort", nil, admin)
}

func TestHandler_metrics(t *testing.T) {
	t.Parallel()

	f := newFixture(t, 0)
	admin := map[string]string{"X-Test-Actor": "admin1"}
	f.do(t, http.MethodGet, "/api/v1/keys/team-a", nil, admin)
	f.do(t, http.MethodGet, "/api/v1/keys/team-b", nil, admin)
	f.do(t, http.MethodGet, "/api/v1/keys/team-c", nil, map[string]string{"X-Test-Actor": "employee1"})
	f.do(t, http.MethodGet, "/api/v1/keys/team-c", nil, nil)
	f.do(t, http.MethodGet, "/audit", nil, nil)
	f.do(t, http.MethodGet, "/api/v1/panic", nil, admin)
	f.do(t, "BREW", "/", nil, map[string]string{"Origin": origin})

	journal := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "# HELP journal_records_accepted_total Records.\n# TYPE journal_records_accepted_total counter\njournal_records_accepted_total 7\n")
	})

	w := httptest.NewRecorder()
	Probes(f.metrics, journal).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))

	body := w.Body.String()
	for _, want := range []string{
		`http_requests_total{code="200",method="GET",route="GET /api/v1/keys/{name}"} 2`,
		`http_requests_total{code="403",method="GET",route="GET /api/v1/keys/{name}"} 1`,
		`http_requests_total{code="401",method="GET",route="GET /api/v1/keys/{name}"} 1`,
		`http_requests_total{code="200",method="GET",route="/"} 1`,
		`http_requests_total{code="500",method="GET",route="GET /api/v1/panic"} 1`,
		`http_requests_total{code="405",method="other",route="/"} 1`,
		`http_request_duration_seconds_bucket{method="GET",route="GET /api/v1/keys/{name}",le="+Inf"} 4`,
		"journal_records_accepted_total 7",
		"go_goroutines",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics lack %q:\n%s", want, body)
		}
	}
}

func TestProbes(t *testing.T) {
	t.Parallel()

	down := errors.New("down")
	none := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})

	tests := []struct {
		name           string
		path           string
		checks         []Check
		expectedStatus int
	}{
		{name: "healthz", path: "/healthz", checks: []Check{func(context.Context) error { return down }}, expectedStatus: http.StatusOK},
		{name: "ready", path: "/readyz", checks: []Check{func(context.Context) error { return nil }}, expectedStatus: http.StatusOK},
		{name: "not ready", path: "/readyz", checks: []Check{func(context.Context) error { return nil }, func(context.Context) error { return down }}, expectedStatus: http.StatusServiceUnavailable},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := httptest.NewRecorder()
			Probes(NewMetrics(), none, tt.checks...).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, tt.path, nil))

			if w.Code != tt.expectedStatus {
				t.Errorf("%s = %d, want %d", tt.path, w.Code, tt.expectedStatus)
			}
		})
	}
}

func TestGate(t *testing.T) {
	t.Parallel()

	var gate Gate

	probes := Probes(NewMetrics(), http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), gate.Check)
	status := func(path string) int {
		w := httptest.NewRecorder()
		probes.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))

		return w.Code
	}

	if got := status("/readyz"); got != http.StatusServiceUnavailable {
		t.Errorf("/readyz of a closed gate = %d, want 503", got)
	}

	if got := status("/healthz"); got != http.StatusOK {
		t.Errorf("/healthz of a closed gate = %d, want 200", got)
	}

	down := false

	gate.Open(func(context.Context) error { return nil }, func(context.Context) error {
		if down {
			return errors.New("down")
		}

		return nil
	})

	if got := status("/readyz"); got != http.StatusOK {
		t.Errorf("/readyz of an open gate = %d, want 200", got)
	}

	down = true

	if got := status("/readyz"); got != http.StatusServiceUnavailable {
		t.Errorf("/readyz of an open gate with a failing check = %d, want 503", got)
	}
}

func TestSPA(t *testing.T) {
	t.Parallel()

	files := fstest.MapFS{
		"index.html":           {Data: []byte("<!doctype html>")},
		"icon.svg":             {Data: []byte("<svg/>")},
		"assets/index-a1b2.js": {Data: []byte("console.log(1)")},
	}

	tests := []struct {
		name           string
		method         string
		path           string
		expectedStatus int
		expectedBody   string
		expectedCache  string
	}{
		{name: "start", path: "/", expectedStatus: http.StatusOK, expectedBody: "<!doctype html>", expectedCache: "no-cache"},
		{name: "index", path: "/index.html", expectedStatus: http.StatusOK, expectedBody: "<!doctype html>", expectedCache: "no-cache"},
		{name: "key", path: "/keys/team-a", expectedStatus: http.StatusOK, expectedBody: "<!doctype html>", expectedCache: "no-cache"},
		{name: "audit", path: "/audit", expectedStatus: http.StatusOK, expectedBody: "<!doctype html>", expectedCache: "no-cache"},
		{name: "costs", path: "/costs", expectedStatus: http.StatusOK, expectedBody: "<!doctype html>", expectedCache: "no-cache"},
		{name: "models", path: "/models", expectedStatus: http.StatusOK, expectedBody: "<!doctype html>", expectedCache: "no-cache"},
		{name: "calls", path: "/calls", expectedStatus: http.StatusOK, expectedBody: "<!doctype html>", expectedCache: "no-cache"},
		{name: "usage", path: "/usage", expectedStatus: http.StatusOK, expectedBody: "<!doctype html>", expectedCache: "no-cache"},
		{name: "my usage", path: "/my-usage", expectedStatus: http.StatusOK, expectedBody: "<!doctype html>", expectedCache: "no-cache"},
		{name: "alerts", path: "/alerts", expectedStatus: http.StatusOK, expectedBody: "<!doctype html>", expectedCache: "no-cache"},
		{name: "personal data", path: "/personal-data", expectedStatus: http.StatusOK, expectedBody: "<!doctype html>", expectedCache: "no-cache"},
		{name: "budgets", path: "/budgets", expectedStatus: http.StatusOK, expectedBody: "<!doctype html>", expectedCache: "no-cache"},
		{name: "asset", path: "/assets/index-a1b2.js", expectedStatus: http.StatusOK, expectedBody: "console.log(1)", expectedCache: "public, max-age=31536000, immutable"},
		{name: "icon", path: "/icon.svg", expectedStatus: http.StatusOK, expectedBody: "<svg/>", expectedCache: "no-cache"},
		{name: "unknown page", path: "/admin", expectedStatus: http.StatusNotFound},
		{name: "old mine", path: "/mine", expectedStatus: http.StatusNotFound},
		{name: "keys list path", path: "/keys/", expectedStatus: http.StatusNotFound},
		{name: "nested key", path: "/keys/a/b", expectedStatus: http.StatusNotFound},
		{name: "missing asset", path: "/assets/gone.js", expectedStatus: http.StatusNotFound},
		{name: "traversal", path: "/../../etc/passwd", expectedStatus: http.StatusNotFound},
		{name: "post", method: http.MethodPost, path: "/", expectedStatus: http.StatusMethodNotAllowed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			method := tt.method
			if method == "" {
				method = http.MethodGet
			}

			w := httptest.NewRecorder()
			SPA(files).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, tt.path, nil))

			if w.Code != tt.expectedStatus {
				t.Fatalf("status = %d, want %d", w.Code, tt.expectedStatus)
			}

			if tt.expectedBody != "" && w.Body.String() != tt.expectedBody {
				t.Errorf("body = %q, want %q", w.Body.String(), tt.expectedBody)
			}

			if got := w.Header().Get("Cache-Control"); tt.expectedCache != "" && got != tt.expectedCache {
				t.Errorf("Cache-Control = %q, want %q", got, tt.expectedCache)
			}
		})
	}
}

func TestServe(t *testing.T) {
	t.Parallel()

	log := slog.New(slog.DiscardHandler)

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	addr := ln.Addr().String()
	_ = ln.Close()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)

	go func() {
		done <- Serve(ctx, log, New(addr, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTeapot)
		}), log))
	}()

	var status int

	for range 50 {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/", nil)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			status = resp.StatusCode
			_ = resp.Body.Close()

			break
		}

		time.Sleep(20 * time.Millisecond)
	}

	if status != http.StatusTeapot {
		t.Fatalf("server answered %d", status)
	}

	cancel()

	if err := <-done; err != nil {
		t.Errorf("Serve() = %v after cancel, want nil", err)
	}

	if err := Serve(t.Context(), log, New("127.0.0.1:-1", http.NotFoundHandler(), log)); err == nil {
		t.Error("Serve() on a bad address returned nil")
	}
}

func TestOTLP(t *testing.T) {
	t.Parallel()

	ingest := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) })
	h := OTLP(ingest, slog.New(slog.DiscardHandler))

	tests := []struct {
		method, path   string
		expectedStatus int
	}{
		{http.MethodPost, "/v1/logs", http.StatusAccepted},
		{http.MethodGet, "/v1/logs", http.StatusMethodNotAllowed},
		{http.MethodPost, "/v1/traces", http.StatusNotFound},
	}

	for _, tt := range tests {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), tt.method, tt.path, nil))

		if w.Code != tt.expectedStatus {
			t.Errorf("%s %s = %d, want %d", tt.method, tt.path, w.Code, tt.expectedStatus)
		}
	}
}
