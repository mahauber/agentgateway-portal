package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/oidctest"
)

const audience = "agentgateway-portal-api"

type memSessions struct {
	mu       sync.Mutex
	sessions map[string]Session
	expires  map[string]time.Time
}

func newMemSessions() *memSessions {
	return &memSessions{sessions: map[string]Session{}, expires: map[string]time.Time{}}
}

func (m *memSessions) Create(_ context.Context, s Session, expires time.Time) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	token := newToken()
	m.sessions[token], m.expires[token] = s, expires

	return token, nil
}

func (m *memSessions) Lookup(_ context.Context, token string) (Session, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	s, ok := m.sessions[token]

	return s, ok, nil
}

func (m *memSessions) Delete(_ context.Context, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	delete(m.sessions, token)

	return nil
}

func (m *memSessions) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()

	return len(m.sessions)
}

var errDown = errors.New("store down")

type failingSessions struct{}

func (failingSessions) Create(context.Context, Session, time.Time) (string, error) {
	return "", errDown
}

func (failingSessions) Lookup(context.Context, string) (Session, bool, error) {
	return Session{}, false, errDown
}

func (failingSessions) Delete(context.Context, string) error { return errDown }

func startIssuer(t *testing.T) *oidctest.Issuer {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	iss := oidctest.Start(ln)
	t.Cleanup(iss.Close)

	return iss
}

type portal struct {
	srv      *httptest.Server
	auth     *Auth
	sessions *memSessions
	client   *http.Client
	now      time.Time
}

func newPortal(t *testing.T, iss *oidctest.Issuer, secure bool) *portal {
	t.Helper()

	p := &portal{sessions: newMemSessions(), now: time.Date(2026, time.December, 11, 12, 0, 0, 0, time.UTC)}
	mux := http.NewServeMux()
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)

	public, err := url.Parse(p.srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	a, err := New(t.Context(), Options{
		Issuer: iss.URL(), ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret,
		RedirectURL: p.srv.URL + "/auth/callback", Scopes: []string{"openid", "profile"},
		AdminClaim: "realm_access.roles", AdminValue: oidctest.AdminRole, NameClaim: "preferred_username",
		BearerAudience: audience, PublicURL: public, SessionMaxAge: 10 * time.Hour, CookieSecure: secure,
		HTTP: &http.Client{Timeout: 5 * time.Second},
	}, p.sessions, slog.New(slog.NewTextHandler(t.Output(), nil)))
	if err != nil {
		t.Fatal(err)
	}

	a.now = func() time.Time { return p.now }
	p.auth = a

	mux.HandleFunc("GET /auth/login", a.Login)
	mux.HandleFunc("GET /auth/callback", a.Callback)
	mux.HandleFunc("POST /auth/logout", a.Logout)
	mux.Handle("/api/v1/me", a.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, ok := identity.ActorFrom(r.Context())
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)

			return
		}

		_ = json.NewEncoder(w).Encode(actor)
	})))

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}

	p.client = &http.Client{
		Jar: jar, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	return p
}

type hop struct {
	status   int
	location string
	body     string
	cookies  []*http.Cookie
}

func (p *portal) send(t *testing.T, method, target string, header http.Header) hop {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, target, nil)
	if err != nil {
		t.Fatal(err)
	}

	maps.Copy(req.Header, header)

	resp, err := p.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return hop{status: resp.StatusCode, location: resp.Header.Get("Location"), body: string(body), cookies: resp.Cookies()}
}

func (p *portal) get(t *testing.T, target string) hop {
	t.Helper()

	return p.send(t, http.MethodGet, target, nil)
}

func signInURL(redirect, username string) string {
	return redirect + "&login_hint=" + url.QueryEscape(username)
}

func (p *portal) signIn(t *testing.T, username string) hop {
	t.Helper()

	login := p.get(t, p.srv.URL+"/auth/login")
	if login.status != http.StatusFound {
		t.Fatalf("login = %d", login.status)
	}

	u, err := url.Parse(login.location)
	if err != nil {
		t.Fatal(err)
	}

	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("nonce") == "" || q.Get("state") == "" {
		t.Fatalf("the sign-in lacks PKCE, nonce or state: %s", login.location)
	}

	back := p.get(t, signInURL(login.location, username))

	return p.get(t, back.location)
}

func (p *portal) me(t *testing.T, header http.Header) (identity.Actor, int) {
	t.Helper()

	h := p.send(t, http.MethodGet, p.srv.URL+"/api/v1/me", header)

	var a identity.Actor
	if h.status == http.StatusOK {
		if err := json.Unmarshal([]byte(h.body), &a); err != nil {
			t.Fatal(err)
		}
	}

	return a, h.status
}

func TestAuth_signIn(t *testing.T) {
	t.Parallel()

	iss := startIssuer(t)

	tests := []struct {
		user     string
		expected identity.Actor
	}{
		{user: "admin1", expected: identity.Actor{Name: "admin1", Subject: "0b6f3c1e-admin1", Issuer: iss.URL(), Admin: true}},
		{user: "employee1", expected: identity.Actor{Name: "employee1", Subject: "9c4e1f20-employee1", Issuer: iss.URL(), Admin: false}},
	}

	for _, tt := range tests {
		t.Run(tt.user, func(t *testing.T) {
			t.Parallel()

			p := newPortal(t, iss, false)

			done := p.signIn(t, tt.user)
			if done.status != http.StatusFound || done.location != "/" {
				t.Fatalf("callback = %d to %q", done.status, done.location)
			}

			var session *http.Cookie

			for _, c := range done.cookies {
				if c.Name == "agp_session" {
					session = c
				}
			}

			if session == nil || !session.HttpOnly || session.SameSite != http.SameSiteLaxMode || session.MaxAge != 7200 {
				t.Fatalf("session cookie = %+v, want HttpOnly, Lax and two hours", session)
			}

			if actor, status := p.me(t, nil); status != http.StatusOK || actor != tt.expected {
				t.Errorf("me = %d %+v, want %+v", status, actor, tt.expected)
			}

			if !p.sessions.expires[session.Value].Equal(p.now.Add(2 * time.Hour)) {
				t.Errorf("session ends %v, want with the provider's session", p.sessions.expires[session.Value])
			}
		})
	}
}

func TestAuth_secureCookies(t *testing.T) {
	t.Parallel()

	iss := startIssuer(t)
	p := newPortal(t, iss, true)

	login := p.get(t, p.srv.URL+"/auth/login")
	if len(login.cookies) != 1 || login.cookies[0].Name != "__Host-agp_flow" || !login.cookies[0].Secure {
		t.Errorf("flow cookie = %+v, want __Host-agp_flow, Secure", login.cookies)
	}

	if p.auth.cookies.session() != "__Host-agp_session" {
		t.Error("the session cookie lacks the __Host- prefix")
	}
}

func TestAuth_callbackRefused(t *testing.T) {
	t.Parallel()

	iss := startIssuer(t)
	p := newPortal(t, iss, false)

	if h := p.get(t, p.srv.URL+"/auth/callback?code=x&state=y"); h.status != http.StatusBadRequest {
		t.Errorf("callback without a sign-in = %d, want 400", h.status)
	}

	login := p.get(t, p.srv.URL+"/auth/login")
	back := p.get(t, signInURL(login.location, "admin1"))

	forged := strings.Replace(back.location, "state=", "state=x", 1)
	if h := p.get(t, forged); h.status != http.StatusBadRequest {
		t.Errorf("callback with another state = %d, want 400", h.status)
	}

	if h := p.get(t, back.location); h.status != http.StatusBadRequest {
		t.Errorf("callback after the flow cookie was cleared = %d, want 400", h.status)
	}

	if h := p.get(t, p.srv.URL+"/auth/callback?error=access_denied"); h.status != http.StatusBadRequest {
		t.Errorf("callback with an error = %d, want 400", h.status)
	}

	if n := p.sessions.count(); n != 0 {
		t.Errorf("%d sessions after refused callbacks, want 0", n)
	}
}

func TestAuth_logout_otherOrigin(t *testing.T) {
	t.Parallel()

	iss := startIssuer(t)
	p := newPortal(t, iss, false)
	p.signIn(t, "admin1")

	tests := []struct {
		name   string
		origin string
	}{
		{name: "no origin"},
		{name: "other origin", origin: "https://evil.example"},
		{name: "null origin", origin: "null"},
	}

	for _, tt := range tests {
		h := http.Header{}
		if tt.origin != "" {
			h.Set("Origin", tt.origin)
		}

		if out := p.send(t, http.MethodPost, p.srv.URL+"/auth/logout", h); out.status != http.StatusForbidden || p.sessions.count() != 1 {
			t.Errorf("%s: logout = %d with %d sessions, want 403 and the session kept", tt.name, out.status, p.sessions.count())
		}
	}
}

func TestAuth_logout(t *testing.T) {
	t.Parallel()

	iss := startIssuer(t)
	p := newPortal(t, iss, false)
	p.signIn(t, "admin1")

	out := p.send(t, http.MethodPost, p.srv.URL+"/auth/logout", http.Header{"Origin": {p.srv.URL}})
	if out.status != http.StatusSeeOther || p.sessions.count() != 0 {
		t.Fatalf("logout = %d with %d sessions left", out.status, p.sessions.count())
	}

	end, err := url.Parse(out.location)
	if err != nil {
		t.Fatal(err)
	}

	q := end.Query()
	if !strings.HasPrefix(out.location, iss.URL()+"/logout?") || q.Get("client_id") != oidctest.ClientID ||
		q.Get("post_logout_redirect_uri") != p.srv.URL+"/" || strings.Count(q.Get("id_token_hint"), ".") != 2 {
		t.Errorf("logout sends the browser to %q", out.location)
	}

	if back := p.get(t, out.location); back.status != http.StatusFound || back.location != p.srv.URL+"/" {
		t.Errorf("end-session = %d to %q, want the portal's start", back.status, back.location)
	}

	if _, status := p.me(t, nil); status != http.StatusUnauthorized {
		t.Errorf("after logout me = %d, want 401", status)
	}

	if p.auth.LogoutOrigin() != iss.URL() {
		t.Errorf("LogoutOrigin() = %q, want %q", p.auth.LogoutOrigin(), iss.URL())
	}
}

func TestAuth_sessionEnd(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 11, 12, 0, 0, 0, time.UTC)
	a := &Auth{now: func() time.Time { return now }, opts: Options{SessionMaxAge: 10 * time.Hour}}
	idExpiry := now.Add(5 * time.Minute)

	tests := []struct {
		name     string
		extra    map[string]any
		expected time.Time
	}{
		{name: "provider session", extra: map[string]any{"refresh_expires_in": float64(7200)}, expected: now.Add(2 * time.Hour)},
		{name: "capped", extra: map[string]any{"refresh_expires_in": float64(86400)}, expected: now.Add(10 * time.Hour)},
		{name: "no provider session", extra: map[string]any{}, expected: idExpiry},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			token := (&oauth2.Token{AccessToken: "a"}).WithExtra(tt.extra)
			if got := a.sessionEnd(token, idExpiry); !got.Equal(tt.expected) {
				t.Errorf("sessionEnd() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestAuth_Middleware_bearer(t *testing.T) {
	t.Parallel()

	iss := startIssuer(t)
	p := newPortal(t, iss, false)

	expired := iss.Sign(map[string]any{
		"iss": iss.URL(), "aud": audience, "sub": "x", "exp": time.Now().Add(-time.Hour).Unix(),
		"realm_access": map[string]any{"roles": []string{oidctest.AdminRole}},
	})
	otherIssuer := startIssuer(t)
	alsoPortal := iss.Sign(map[string]any{
		"iss": iss.URL(), "aud": []string{audience, oidctest.ClientID}, "sub": "x", "exp": time.Now().Add(time.Minute).Unix(),
		"preferred_username": "admin1", "realm_access": map[string]any{"roles": []string{oidctest.AdminRole}},
	})

	tests := []struct {
		name           string
		method         string
		token          string
		expectedStatus int
		expected       identity.Actor
	}{
		{name: "admin", token: iss.AccessToken("admin1", audience, time.Minute), expectedStatus: http.StatusOK, expected: identity.Actor{Name: "admin1", Subject: "0b6f3c1e-admin1", Issuer: iss.URL(), Admin: true}},
		{name: "not an admin", token: iss.AccessToken("employee1", audience, time.Minute), expectedStatus: http.StatusOK, expected: identity.Actor{Name: "employee1", Subject: "9c4e1f20-employee1", Issuer: iss.URL()}},
		{name: "other audience", token: iss.AccessToken("admin1", "account", time.Minute), expectedStatus: http.StatusUnauthorized},
		{name: "the portal's client in the audience", token: alsoPortal, expectedStatus: http.StatusUnauthorized},
		{name: "expired", token: expired, expectedStatus: http.StatusUnauthorized},
		{name: "other issuer", token: otherIssuer.AccessToken("admin1", audience, time.Minute), expectedStatus: http.StatusUnauthorized},
		{name: "garbage", token: "not-a-jwt", expectedStatus: http.StatusUnauthorized},
		{name: "write", method: http.MethodPost, token: iss.AccessToken("admin1", audience, time.Minute), expectedStatus: http.StatusUnauthorized},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			method := tt.method
			if method == "" {
				method = http.MethodGet
			}

			h := p.send(t, method, p.srv.URL+"/api/v1/me", http.Header{"Authorization": {"Bearer " + tt.token}})
			if h.status != tt.expectedStatus {
				t.Fatalf("status = %d %s, want %d", h.status, h.body, tt.expectedStatus)
			}

			if tt.expectedStatus != http.StatusOK {
				if !strings.Contains(h.body, `"unauthenticated"`) {
					t.Errorf("body = %s, want the error code unauthenticated", h.body)
				}

				return
			}

			var a identity.Actor
			if err := json.Unmarshal([]byte(h.body), &a); err != nil || a != tt.expected {
				t.Errorf("actor = %+v (%v), want %+v", a, err, tt.expected)
			}
		})
	}
}

func TestAuth_verifyBearer_portalClient(t *testing.T) {
	t.Parallel()

	iss := startIssuer(t)

	a, err := New(t.Context(), Options{
		Issuer: iss.URL(), ClientID: oidctest.ClientID, BearerAudience: oidctest.ClientID,
		HTTP: &http.Client{Timeout: 5 * time.Second},
	}, newMemSessions(), slog.New(slog.NewTextHandler(t.Output(), nil)))
	if err != nil {
		t.Fatal(err)
	}

	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/me", nil)
	if _, err := a.verifyBearer(r, iss.AccessToken("admin1", oidctest.ClientID, time.Minute)); err == nil {
		t.Error("a token for the portal's own client was accepted as bearer")
	}
}

func TestAuth_Middleware_session(t *testing.T) {
	t.Parallel()

	sessions := newMemSessions()
	token, _ := sessions.Create(t.Context(), Session{Name: "admin1", Admin: true}, time.Now().Add(time.Hour))

	handler := func(store SessionStore) http.Handler {
		a := &Auth{sessions: store, log: slog.New(slog.DiscardHandler)}

		return a.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if actor, ok := identity.ActorFrom(r.Context()); !ok || actor.Name != "admin1" || !actor.Admin {
				w.WriteHeader(http.StatusUnauthorized)
			}
		}))
	}

	tests := []struct {
		name           string
		store          SessionStore
		cookie         string
		bearerDisabled bool
		expectedStatus int
	}{
		{name: "session", store: sessions, cookie: token, expectedStatus: http.StatusOK},
		{name: "no cookie", store: sessions, expectedStatus: http.StatusUnauthorized},
		{name: "unknown token", store: sessions, cookie: "nope", expectedStatus: http.StatusUnauthorized},
		{name: "store down", store: failingSessions{}, cookie: token, expectedStatus: http.StatusServiceUnavailable},
		{name: "bearer not enabled", store: sessions, cookie: token, bearerDisabled: true, expectedStatus: http.StatusUnauthorized},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/me", nil)
			if tt.cookie != "" {
				r.AddCookie(&http.Cookie{Name: "agp_session", Value: tt.cookie})
			}

			if tt.bearerDisabled {
				r.Header.Set("Authorization", "Bearer x.y.z")
			}

			w := httptest.NewRecorder()
			handler(tt.store).ServeHTTP(w, r)

			if w.Code != tt.expectedStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.expectedStatus)
			}
		})
	}
}

func TestHolds(t *testing.T) {
	t.Parallel()

	claims := map[string]any{
		"realm_access": map[string]any{"roles": []any{"employee", "platform-admin"}},
		"group":        "admins",
		"nested":       map[string]any{"list": []any{1, "x"}},
	}

	tests := []struct {
		name     string
		path     string
		value    string
		expected bool
	}{
		{name: "list", path: "realm_access.roles", value: "platform-admin", expected: true},
		{name: "list without", path: "realm_access.roles", value: "admin"},
		{name: "string", path: "group", value: "admins", expected: true},
		{name: "missing", path: "groups", value: "admins"},
		{name: "through a string", path: "group.x", value: "admins"},
		{name: "mixed list", path: "nested.list", value: "x", expected: true},
		{name: "not a string", path: "nested", value: "x"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := holds(claims, tt.path, tt.value); got != tt.expected {
				t.Errorf("holds(%q, %q) = %v, want %v", tt.path, tt.value, got, tt.expected)
			}
		})
	}
}
