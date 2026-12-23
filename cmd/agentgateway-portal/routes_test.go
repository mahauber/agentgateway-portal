package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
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
	"github.com/mahauber/agentgateway-portal/internal/auth"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/budgetsapi"
	"github.com/mahauber/agentgateway-portal/internal/callsapi"
	"github.com/mahauber/agentgateway-portal/internal/costsapi"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/keysapi"
	"github.com/mahauber/agentgateway-portal/internal/meapi"
	"github.com/mahauber/agentgateway-portal/internal/modelsapi"
	"github.com/mahauber/agentgateway-portal/internal/oidctest"
	"github.com/mahauber/agentgateway-portal/internal/people"
	"github.com/mahauber/agentgateway-portal/internal/peopleapi"
	"github.com/mahauber/agentgateway-portal/internal/server"
	"github.com/mahauber/agentgateway-portal/internal/usage"
	"github.com/mahauber/agentgateway-portal/internal/usageapi"
)

const (
	testOrigin = "https://portal.example.org"
	audience   = "agentgateway-portal-api"

	anonymous  = ""
	person     = "employee1"
	reader     = "reader1"
	costReader = "costreader1"
	both       = "bothroles1"
	admin      = "admin1"
	stubStatus = http.StatusTeapot
)

var (
	routePattern = regexp.MustCompile(`"((?:GET|HEAD|POST|PUT|PATCH|DELETE) /api/v1/[^"]*)"`)
	pathValue    = regexp.MustCompile(`\{[^}]+\}`)
	callers      = []string{anonymous, person, reader, costReader, both, admin}
	rolesHeld    = map[string][]identity.Role{
		reader:     {identity.Reader},
		costReader: {identity.CostReader},
		both:       {identity.Reader, identity.CostReader},
	}
	roleClaims = map[string][]string{
		person:     {"employee"},
		reader:     {oidctest.ReaderRole},
		costReader: {oidctest.CostReaderRole},
		both:       {oidctest.ReaderRole, oidctest.CostReaderRole},
		admin:      {oidctest.AdminRole},
	}

	anyMethodRoute = regexp.MustCompile(`Handle(?:Func)?\(\s*"([^" ]*/api/v1[^"]*)"`)
	registration   = regexp.MustCompile(`\w\.register\b`)

	// expectedRoutes names, for every route, the callers who may call it.
	expectedRoutes = map[string][]string{
		"GET /api/v1/alerts":                          {reader, both, admin},
		"GET /api/v1/audit":                           {reader, both, admin},
		"GET /api/v1/audit.csv":                       {reader, both, admin},
		"GET /api/v1/budget-requests":                 {reader, both, admin},
		"GET /api/v1/budgets":                         {reader, costReader, both, admin},
		"GET /api/v1/calls":                           {reader, both, admin},
		"GET /api/v1/costs/summary":                   {reader, costReader, both, admin},
		"GET /api/v1/erasures":                        {reader, both, admin},
		"GET /api/v1/focus":                           {reader, costReader, both, admin},
		"GET /api/v1/focus/preview":                   {reader, costReader, both, admin},
		"GET /api/v1/gateway":                         {reader, both, admin},
		"GET /api/v1/gateways":                        {reader, costReader, both, admin},
		"GET /api/v1/keys":                            {reader, both, admin},
		"GET /api/v1/keys/{name}":                     {reader, both, admin},
		"GET /api/v1/models":                          {reader, both, admin},
		"GET /api/v1/models/overview":                 {reader, both, admin},
		"GET /api/v1/usage":                           {reader, both, admin},
		"GET /api/v1/usage.csv":                       {reader, both, admin},
		"PATCH /api/v1/keys/{name}":                   {admin},
		"POST /api/v1/alerts/channels/{name}/test":    {admin},
		"POST /api/v1/budget-requests/{id}/decline":   {admin},
		"POST /api/v1/erasures":                       {admin},
		"POST /api/v1/keys":                           {admin},
		"POST /api/v1/keys/{name}/owner/unbind":       {admin},
		"POST /api/v1/keys/{name}/revoke":             {admin},
		"POST /api/v1/keys/{name}/revoke-previous":    {admin},
		"POST /api/v1/keys/{name}/rotate":             {admin},
		"POST /api/v1/people/export":                  {admin},
		"POST /api/v1/people/search":                  {admin},
		"POST /api/v1/raises":                         {admin},
		"PUT /api/v1/budgets/amounts":                 {admin},
		"GET /api/v1/me":                              {person, reader, costReader, both, admin},
		"GET /api/v1/me/budget-requests":              {person, reader, costReader, both, admin},
		"GET /api/v1/me/export":                       {person, reader, costReader, both, admin},
		"GET /api/v1/me/keys":                         {person, reader, costReader, both, admin},
		"GET /api/v1/me/usage":                        {person, reader, costReader, both, admin},
		"PATCH /api/v1/me/keys/{name}":                {person, reader, costReader, both, admin},
		"POST /api/v1/me/budget-requests":             {person, reader, costReader, both, admin},
		"POST /api/v1/me/keys/{name}/revoke":          {person, reader, costReader, both, admin},
		"POST /api/v1/me/keys/{name}/revoke-previous": {person, reader, costReader, both, admin},
		"POST /api/v1/me/keys/{name}/rotate":          {person, reader, costReader, both, admin},
	}
	ownerRoutes = map[string]string{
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

type noPeople struct{ peopleapi.People }

func (noPeople) Search(context.Context, string) (people.Found, error) {
	return people.Found{}, errors.New("not used")
}

func (noPeople) Export(_ context.Context, _ people.Person, _ bool, begin func() io.Writer) error {
	_, err := io.WriteString(begin(), "{}")

	return err
}

func (noPeople) ExportFor(context.Context, people.Person, identity.Actor, string, bool, func(int64) io.Writer) error {
	return errors.New("not used")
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
				Groups: []string{"team@example.org"}, Admin: name == admin, Roles: rolesHeld[name],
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

	internal := filepath.Join("..", "..", "internal")
	accessTable := filepath.Join(internal, "server", "access.go")

	err := filepath.WalkDir(internal, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || path == accessTable {
			return err
		}

		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		for _, m := range routePattern.FindAllStringSubmatch(string(src), -1) {
			found = append(found, m[1])
		}

		for _, m := range anyMethodRoute.FindAllStringSubmatch(string(src), -1) {
			t.Errorf("%s registers %s without a method: it would answer every method, and no test here sees it", path, m[1])
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	slices.Sort(found)

	found = slices.Compact(found)
	if len(found) < 20 {
		t.Fatalf("found only %d routes: %q", len(found), found)
	}

	return found
}

func realAPIs() apis {
	log := slog.New(slog.DiscardHandler)

	return apis{
		keys:    keysapi.Deps{Log: log},
		costs:   costsapi.New(nil, nil, nil, log),
		calls:   callsapi.New(nil, callsapi.Options{}, log),
		models:  modelsapi.New(nil, nil, log),
		alerts:  alertsapi.New(nil, log),
		mine:    meapi.New(emptyJournal{}, []meapi.Gateway{{Name: "default", Keys: noKeys{}}}, nil, log).WithRequests(noRequests{}),
		usage:   usageapi.New(nil, nil, nil, log),
		budgets: budgetsapi.New(nil, []string{"default"}, nil, log),
		people:  peopleapi.New(noPeople{}, log),
	}
}

func handlerOf(signIn server.Authenticator, register func(*http.ServeMux)) http.Handler {
	public, _ := url.Parse(testOrigin)

	return server.Handler(server.Options{PublicURL: public, Log: slog.New(slog.DiscardHandler), Metrics: server.NewMetrics()}, signIn, register,
		server.SPA(fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}}))
}

func uiHandler() http.Handler {
	return handlerOf(testAuth{}, realAPIs().register)
}

func stubs(routes []string) func(*http.ServeMux) {
	return func(mux *http.ServeMux) {
		for _, route := range routes {
			if route != "GET /api/v1/me" {
				mux.HandleFunc(route, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(stubStatus) })
			}
		}
	}
}

func target(route string) (method, path string) {
	method, pattern, _ := strings.Cut(route, " ")

	return method, pathValue.ReplaceAllString(pattern, "x")
}

func write(route string) bool {
	return !strings.HasPrefix(route, "GET ")
}

func headers(caller string) map[string]string {
	return map[string]string{"Origin": testOrigin, keysapi.CSRFHeader: "1", "Content-Type": "application/json", "X-Test-Actor": caller}
}

func mayCall(caller, route string) bool {
	if allowed, ok := expectedRoutes[route]; ok {
		return slices.Contains(allowed, caller)
	}

	return caller == admin
}

func refusal(caller string) (int, string) {
	if caller == anonymous {
		return http.StatusUnauthorized, "unauthenticated"
	}

	return http.StatusForbidden, "forbidden"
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

func TestRoutes_expectedTable(t *testing.T) {
	t.Parallel()

	routes := registeredRoutes(t)

	for _, route := range routes {
		if _, ok := expectedRoutes[route]; !ok {
			t.Errorf("%s has no entry in expectedRoutes: decide who may call it", route)
		}
	}

	for route := range expectedRoutes {
		if !slices.Contains(routes, route) {
			t.Errorf("%s is expected but not registered", route)
		}
	}
}

func TestRoutes_onlyBehindTheAccessTable(t *testing.T) {
	t.Parallel()

	reached := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(stubStatus) })
	listeners := map[string]http.Handler{
		"OTLP":   server.OTLP(reached, slog.New(slog.DiscardHandler)),
		"probes": server.Probes(server.NewMetrics(), http.NotFoundHandler()),
	}

	for name, h := range listeners {
		for route := range expectedRoutes {
			method, path := target(route)
			if status, body := call(t, h, method, path, headers(admin)); status != http.StatusNotFound {
				t.Errorf("%s on the %s listener = %d %s, want 404", route, name, status, body)
			}
		}
	}

	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}

	if uses := registration.FindAll(src, -1); len(uses) != 1 || !strings.Contains(string(src), "signIn, routes.register, server.SPA(") {
		t.Errorf("main.go registers the API %d times, want once, as the argument of server.Handler", len(uses))
	}
}

func TestRoutes_accessTable(t *testing.T) {
	t.Parallel()

	var wantRead, wantPersonal []string

	for _, route := range slices.Sorted(maps.Keys(expectedRoutes)) {
		switch {
		case mayCall(person, route):
			wantPersonal = append(wantPersonal, route)
		case !write(route):
			wantRead = append(wantRead, route)
		}
	}

	read, personal := server.ListedRoutes()
	if !slices.Equal(read, wantRead) {
		t.Errorf("the server's table of read routes = %q, want %q", read, wantRead)
	}

	if !slices.Equal(personal, wantPersonal) {
		t.Errorf("the server's list of personal routes = %q, want %q", personal, wantPersonal)
	}
}

func TestRoutes_matrix(t *testing.T) {
	t.Parallel()

	routes := registeredRoutes(t)
	h := handlerOf(testAuth{}, stubs(routes))

	for _, route := range routes {
		method, path := target(route)

		methods := []string{method}
		if !write(route) {
			methods = append(methods, http.MethodHead)
		}

		for _, caller := range callers {
			want, wantCode := refusal(caller)
			if mayCall(caller, route) {
				want, wantCode = stubStatus, ""
			}

			if want == stubStatus && route == "GET /api/v1/me" {
				want = http.StatusOK
			}

			for _, m := range methods {
				if status, code := call(t, h, m, path, headers(caller)); status != want || code != wantCode {
					t.Errorf("%s with %s as %q = %d %q, want %d %q", route, m, caller, status, code, want, wantCode)
				}
			}
		}
	}
}

func TestRoutes_realHandlers(t *testing.T) {
	t.Parallel()

	h := uiHandler()

	for _, route := range registeredRoutes(t) {
		method, path := target(route)

		for _, caller := range callers {
			if mayCall(caller, route) {
				continue
			}

			want, wantCode := refusal(caller)
			if status, code := call(t, h, method, path, headers(caller)); status != want || code != wantCode {
				t.Errorf("%s as %q = %d %q, want %d %q", route, caller, status, code, want, wantCode)
			}
		}

		if mayCall(person, route) {
			for _, caller := range []string{person, reader, costReader, both} {
				checkPersonal(t, h, route, caller)
			}
		}

		if write(route) {
			checkForged(t, h, route)
		}
	}
}

func checkPersonal(t *testing.T, h http.Handler, route, caller string) {
	t.Helper()

	method, path := target(route)
	want, wantCode := http.StatusOK, ""

	body, owner := ownerRoutes[route]
	if owner {
		want, wantCode = http.StatusNotFound, "not_found"
	}

	if status, code := callWith(t, h, method, path, body, headers(caller)); status != want || code != wantCode {
		t.Errorf("%s as %q, who is not an admin = %d %q, want %d %q", route, caller, status, code, want, wantCode)
	}
}

func checkForged(t *testing.T, h http.Handler, route string) {
	t.Helper()

	method, path := target(route)

	for header, wantCode := range map[string]string{"Origin": "cross_origin", keysapi.CSRFHeader: "csrf"} {
		sent := headers(admin)
		delete(sent, header)

		if status, code := call(t, h, method, path, sent); status != http.StatusForbidden || code != wantCode {
			t.Errorf("%s without %s = %d %q, want 403 %s", route, header, status, code, wantCode)
		}
	}
}

func TestRoutes_writesCheckTheCallerThemselves(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	realAPIs().register(mux)
	h := testAuth{}.Middleware(mux)

	for _, route := range registeredRoutes(t) {
		if !write(route) {
			continue
		}

		method, path := target(route)

		for _, caller := range callers {
			if mayCall(caller, route) {
				continue
			}

			want, wantCode := refusal(caller)
			if status, code := call(t, h, method, path, headers(caller)); status != want || code != wantCode {
				t.Errorf("%s without the access table as %q = %d %q, want %d %q", route, caller, status, code, want, wantCode)
			}
		}
	}
}

type callerSessions struct{}

func (callerSessions) Create(context.Context, auth.Session, time.Time) (string, error) {
	return "", errors.New("not used")
}

func (callerSessions) Lookup(_ context.Context, token string) (auth.Session, bool, error) {
	if !slices.Contains(callers, token) || token == anonymous {
		return auth.Session{}, false, nil
	}

	return auth.Session{Name: token, Subject: "sub-" + token, Admin: token == admin, Roles: rolesHeld[token]}, true, nil
}

func (callerSessions) Delete(context.Context, string) error { return nil }

func realSignIn(t *testing.T) (*auth.Auth, *oidctest.Issuer) {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	iss := oidctest.Start(ln, oidctest.Client{})
	t.Cleanup(iss.Close)

	signIn, err := auth.New(t.Context(), auth.Options{
		Issuer: iss.URL(), ClientID: oidctest.ClientID, AdminClaim: "realm_access.roles", AdminValue: oidctest.AdminRole,
		Roles: []auth.RoleClaim{
			{Role: identity.Reader, Claim: "realm_access.roles", Value: oidctest.ReaderRole},
			{Role: identity.CostReader, Claim: "groups", Value: oidctest.CostReaderRole},
		},
		NameClaim: "preferred_username", BearerAudience: audience, HTTP: &http.Client{Timeout: 5 * time.Second},
	}, callerSessions{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}

	return signIn, iss
}

func TestRoutes_session(t *testing.T) {
	t.Parallel()

	signIn, _ := realSignIn(t)
	routes := registeredRoutes(t)
	h := handlerOf(signIn, stubs(routes))

	for _, caller := range callers {
		sent := headers(caller)
		sent["Cookie"] = "agp_session=" + caller

		for _, route := range routes {
			method, path := target(route)
			want, wantCode := refusal(caller)

			switch {
			case mayCall(caller, route) && route == "GET /api/v1/me":
				want, wantCode = http.StatusOK, ""
			case mayCall(caller, route):
				want, wantCode = stubStatus, ""
			}

			if status, code := call(t, h, method, path, sent); status != want || code != wantCode {
				t.Errorf("%s with a session of %q = %d %q, want %d %q", route, caller, status, code, want, wantCode)
			}
		}
	}
}

func TestRoutes_bearer(t *testing.T) {
	t.Parallel()

	signIn, iss := realSignIn(t)
	routes := registeredRoutes(t)
	h := handlerOf(signIn, stubs(routes))

	for _, caller := range []string{person, reader, costReader, both, admin} {
		sent := headers(caller)
		sent["Authorization"] = "Bearer " + iss.Sign(map[string]any{
			"iss": iss.URL(), "aud": audience, "sub": "sub-" + caller, "exp": time.Now().Add(time.Minute).Unix(), "preferred_username": caller,
			"realm_access": map[string]any{"roles": roleClaims[caller]}, "groups": roleClaims[caller],
		})

		for _, route := range routes {
			method, path := target(route)

			want, wantCode := refusal(caller)

			switch {
			case write(route):
				want, wantCode = refusal(anonymous)
			case route == "GET /api/v1/me":
				want, wantCode = http.StatusOK, ""
			case mayCall(caller, route):
				want, wantCode = stubStatus, ""
			}

			if status, code := call(t, h, method, path, sent); status != want || code != wantCode {
				t.Errorf("%s with a bearer token of %s = %d %q, want %d %q", route, caller, status, code, want, wantCode)
			}
		}
	}

	forged := map[string]string{"Authorization": "Bearer forged.token.value"}
	if status, code := call(t, h, http.MethodGet, "/api/v1/keys", forged); status != http.StatusUnauthorized || code != "unauthenticated" {
		t.Errorf("a forged bearer token = %d %q, want 401 unauthenticated", status, code)
	}
}

func TestRoutes_mineTakesNoWrites(t *testing.T) {
	t.Parallel()

	h := uiHandler()
	sent := map[string]string{"Origin": testOrigin, keysapi.CSRFHeader: "1", "X-Test-Actor": "employee1"}

	for _, path := range []string{"/api/v1/me", "/api/v1/me/export", "/api/v1/me/usage", "/api/v1/me/keys"} {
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
