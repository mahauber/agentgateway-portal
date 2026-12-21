package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/alertsapi"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/budgetsapi"
	"github.com/mahauber/agentgateway-portal/internal/callsapi"
	"github.com/mahauber/agentgateway-portal/internal/costsapi"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/keysapi"
	"github.com/mahauber/agentgateway-portal/internal/meapi"
	"github.com/mahauber/agentgateway-portal/internal/server"
	"github.com/mahauber/agentgateway-portal/internal/usage"
	"github.com/mahauber/agentgateway-portal/internal/usageapi"
)

const testOrigin = "https://portal.example.org"

var (
	routePattern = regexp.MustCompile(`"((?:GET|HEAD|POST|PUT|PATCH|DELETE) /api/v1/[^"]*)"`)
	pathValue    = regexp.MustCompile(`\{[^}]+\}`)
	openRoutes   = []string{"GET /api/v1/me", "GET /api/v1/me/usage", "GET /api/v1/me/keys", "GET /api/v1/me/budget-requests"}
	ownerRoutes  = map[string]string{
		"POST /api/v1/me/keys/{name}/rotate":          `{"overlap_days":0,"reason":"r"}`,
		"POST /api/v1/me/keys/{name}/revoke-previous": `{"reason":"r"}`,
		"POST /api/v1/me/keys/{name}/revoke":          `{"reason":"r","confirm_name":"x"}`,
		"PATCH /api/v1/me/keys/{name}":                `{"alerts":{"channel":""},"reason":"r"}`,
		"POST /api/v1/me/budget-requests":             `{"target":{"kind":"key","key":"x"},"amount":"1.00","reason":"r"}`,
	}
)

type noRequests struct{}

func (noRequests) Open(context.Context, budgets.Request) (budgets.Request, error) {
	return budgets.Request{}, errors.New("not used")
}

func (noRequests) List(context.Context, budgets.RequestFilter) ([]budgets.Request, bool, error) {
	return []budgets.Request{}, false, nil
}

func (noRequests) KeyCredits(context.Context, string, string) (map[string]int64, error) {
	return map[string]int64{}, nil
}

type noKeys struct{}

func (noKeys) List(context.Context) ([]keys.Key, error)     { return nil, nil }
func (noKeys) WithOwners(context.Context, []keys.Key) error { return nil }
func (noKeys) Bounds() keys.Bounds                          { return keys.Bounds{} }

func (noKeys) Revoke(context.Context, identity.Actor, string, keys.RevokeInput) error {
	return keys.ErrNotFound
}

func (noKeys) Rotate(context.Context, identity.Actor, string, keys.RotateInput) (keys.Key, keys.Value, error) {
	return keys.Key{}, keys.Value{}, keys.ErrNotFound
}

func (noKeys) RevokePrevious(context.Context, identity.Actor, string, string, keys.RevokePreviousInput) (keys.Key, error) {
	return keys.Key{}, keys.ErrNotFound
}

func (noKeys) Edit(context.Context, identity.Actor, string, string, keys.EditInput) (keys.Key, error) {
	return keys.Key{}, keys.ErrNotFound
}

type testAuth struct{}

func (testAuth) Login(w http.ResponseWriter, _ *http.Request)    { w.WriteHeader(http.StatusFound) }
func (testAuth) Callback(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusFound) }
func (testAuth) Logout(w http.ResponseWriter, _ *http.Request)   { w.WriteHeader(http.StatusSeeOther) }

func (testAuth) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name := r.Header.Get("X-Test-Actor"); name != "" {
			r = r.WithContext(identity.WithActor(r.Context(), identity.Actor{
				Name: name, Subject: "sub-" + name, Issuer: "https://id.example", Email: name + "@example.org",
				Groups: []string{"team@example.org"}, Admin: name == "admin1",
			}))
		}

		next.ServeHTTP(w, r)
	})
}

type emptyJournal struct{}

func (emptyJournal) CallerMonth(context.Context, usage.CallerKind, string, time.Time) (usage.Month, error) {
	return usage.Month{}, nil
}

func (emptyJournal) TotalsOf(context.Context, string, usage.CallerKind, []string, time.Time) (map[string]usage.Total, error) {
	return map[string]usage.Total{}, nil
}

func registeredRoutes(t *testing.T) []string {
	t.Helper()

	var found []string

	err := filepath.WalkDir(filepath.Join("..", "..", "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}

		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		for _, m := range routePattern.FindAllStringSubmatch(string(src), -1) {
			found = append(found, m[1])
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	slices.Sort(found)

	return slices.Compact(found)
}

func uiHandler() http.Handler {
	log := slog.New(slog.DiscardHandler)
	public, _ := url.Parse(testOrigin)
	routes := apis{
		keys:    keysapi.Deps{Log: log},
		costs:   costsapi.New(nil, nil, nil, log),
		calls:   callsapi.New(nil, callsapi.Options{}, log),
		alerts:  alertsapi.New(nil, log),
		mine:    meapi.New(emptyJournal{}, []meapi.Gateway{{Name: "default", Keys: noKeys{}}}, nil, log).WithRequests(noRequests{}),
		usage:   usageapi.New(nil, nil, nil, log),
		budgets: budgetsapi.New(nil, []string{"default"}, nil, log),
	}

	return server.Handler(server.Options{PublicURL: public, Log: log, Metrics: server.NewMetrics()}, testAuth{}, routes.register,
		server.SPA(fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}}))
}

func call(t *testing.T, h http.Handler, method, path string, header map[string]string) (int, string) {
	t.Helper()

	body := ""
	if method != http.MethodGet && method != http.MethodHead {
		body = `{"reason":"r","confirm_name":"x"}`
	}

	return callWith(t, h, method, path, body, header)
}

func callWith(t *testing.T, h http.Handler, method, path, body string, header map[string]string) (int, string) {
	t.Helper()

	r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	for k, v := range header {
		r.Header.Set(k, v)
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	var e struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}

	_ = json.Unmarshal(w.Body.Bytes(), &e)

	return w.Code, e.Error.Code
}

func TestRoutes_adminOnlyButMine(t *testing.T) {
	t.Parallel()

	routes := registeredRoutes(t)
	for _, open := range append(slices.Collect(maps.Keys(ownerRoutes)), openRoutes...) {
		if !slices.Contains(routes, open) {
			t.Errorf("%s is not registered", open)
		}
	}

	if len(routes) < 20 {
		t.Fatalf("found only %d routes: %q", len(routes), routes)
	}

	h := uiHandler()

	for _, route := range routes {
		checkRoute(t, h, route)
	}
}

func checkRoute(t *testing.T, h http.Handler, route string) {
	t.Helper()

	method, pattern, _ := strings.Cut(route, " ")
	path := pathValue.ReplaceAllString(pattern, "x")
	sent := map[string]string{"Origin": testOrigin, keysapi.CSRFHeader: "1", "Content-Type": "application/json"}

	if status, code := call(t, h, method, path, sent); status != http.StatusUnauthorized || code != "unauthenticated" {
		t.Errorf("%s anonymous = %d %s, want 401 unauthenticated", route, status, code)
	}

	sent["X-Test-Actor"] = "employee1"
	status, code := call(t, h, method, path, sent)

	want, wantCode := http.StatusForbidden, "forbidden"
	if slices.Contains(openRoutes, route) {
		want, wantCode = http.StatusOK, ""
	}

	if body, ok := ownerRoutes[route]; ok {
		status, code = callWith(t, h, method, path, body, sent)
		want, wantCode = http.StatusNotFound, "not_found"
	}

	if status != want || code != wantCode {
		t.Errorf("%s as a person who is not an admin = %d %q, want %d %q", route, status, code, want, wantCode)
	}

	if method == http.MethodGet || method == http.MethodHead {
		return
	}

	delete(sent, "Origin")

	if status, code := call(t, h, method, path, sent); status != http.StatusForbidden || code != "cross_origin" {
		t.Errorf("%s without Origin = %d %s, want 403 cross_origin", route, status, code)
	}
}

func TestRoutes_mineTakesNoWrites(t *testing.T) {
	t.Parallel()

	h := uiHandler()
	sent := map[string]string{"Origin": testOrigin, keysapi.CSRFHeader: "1", "X-Test-Actor": "employee1"}

	for _, path := range []string{"/api/v1/me", "/api/v1/me/usage", "/api/v1/me/keys"} {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			if status, code := call(t, h, method, path, sent); status != http.StatusNotFound || code != "not_found" {
				t.Errorf("%s %s = %d %s, want 404 not_found", method, path, status, code)
			}
		}
	}

	for _, path := range []string{"/api/v1/me/usage/sub-admin1", "/api/v1/me/keys/x", "/api/v1/me/other", "/api/v1/me/usage.csv"} {
		if status, code := call(t, h, http.MethodGet, path, sent); status != http.StatusNotFound || code != "not_found" {
			t.Errorf("GET %s = %d %s, want 404 not_found", path, status, code)
		}
	}
}

func TestRoutes_ownerActionsTakeTheirMethodOnly(t *testing.T) {
	t.Parallel()

	h := uiHandler()
	sent := map[string]string{"Origin": testOrigin, keysapi.CSRFHeader: "1", "X-Test-Actor": "employee1"}

	for _, path := range []string{"/api/v1/me/keys/x/rotate", "/api/v1/me/keys/x/revoke", "/api/v1/me/keys/x/revoke-previous", "/api/v1/me/keys/x/edit"} {
		for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
			if status, code := call(t, h, method, path, sent); status != http.StatusNotFound || code != "not_found" {
				t.Errorf("%s %s = %d %s, want 404 not_found", method, path, status, code)
			}
		}
	}

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		if status, code := call(t, h, method, "/api/v1/me/keys/x", sent); status != http.StatusNotFound || code != "not_found" {
			t.Errorf("%s /api/v1/me/keys/x = %d %s, want 404 not_found", method, status, code)
		}
	}
}
