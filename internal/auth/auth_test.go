package auth

import (
	"cmp"
	"context"
	"encoding/base64"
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
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/oidctest"
)

const audience = "agentgateway-portal-api"

var testRoles = []RoleClaim{
	{Role: identity.Reader, Claim: "realm_access.roles", Value: oidctest.ReaderRole},
	{Role: identity.CostReader, Claim: "groups", Value: oidctest.CostReaderRole},
}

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

func startIssuer(t *testing.T, client oidctest.Client) *oidctest.Issuer {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	iss := oidctest.Start(ln, client)
	t.Cleanup(iss.Close)

	return iss
}

type portal struct {
	srv      *httptest.Server
	iss      *oidctest.Issuer
	auth     *Auth
	sessions *memSessions
	client   *http.Client
	now      time.Time
}

func newPortal(t *testing.T, secure bool) *portal {
	t.Helper()

	return newPortalWith(t, secure, "", t.Output())
}

func newPortalWith(t *testing.T, secure bool, personClaim string, log io.Writer) *portal {
	t.Helper()

	p := &portal{sessions: newMemSessions(), now: time.Date(2026, time.December, 11, 12, 0, 0, 0, time.UTC)}
	mux := http.NewServeMux()
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)

	p.iss = startIssuer(t, oidctest.Client{
		RedirectURIs:           []string{p.srv.URL + "/auth/callback"},
		PostLogoutRedirectURIs: []string{p.srv.URL + "/"},
	})

	public, err := url.Parse(p.srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	a, err := New(t.Context(), Options{
		Issuer: p.iss.URL(), ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret,
		RedirectURL: p.srv.URL + "/auth/callback", Scopes: []string{"openid", "profile"},
		AdminClaim: "realm_access.roles", AdminValue: oidctest.AdminRole, Roles: testRoles, NameClaim: "preferred_username",
		GroupsClaim: "groups", PersonClaim: personClaim, BearerAudience: audience, PublicURL: public, SessionMaxAge: 10 * time.Hour,
		CookieSecure: secure, HTTP: &http.Client{Timeout: 5 * time.Second},
	}, p.sessions, slog.New(slog.NewTextHandler(log, nil)))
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

	return p.signInFrom(t, username, p.srv.URL+"/auth/login")
}

func (p *portal) signInFrom(t *testing.T, username, loginURL string) hop {
	t.Helper()

	login := p.get(t, loginURL)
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

	tests := []struct {
		user     string
		expected identity.Actor
	}{
		{user: "admin1", expected: identity.Actor{Name: "admin1", Subject: "0b6f3c1e-admin1", Email: "admin1@example.org", Groups: []string{oidctest.AdminRole}, Admin: true, Person: "0b6f3c1e-admin1"}},
		{user: "admin2", expected: identity.Actor{Name: "admin2", Subject: "5d2a9e47-admin2", Groups: []string{oidctest.AdminRole, "employee"}, Admin: true, Person: "5d2a9e47-admin2"}},
		{user: "employee1", expected: identity.Actor{Name: "employee1", Subject: "9c4e1f20-employee1", Email: "employee1@example.org", Groups: []string{"employee"}, Admin: false, Person: "9c4e1f20-employee1"}},
		{user: "reader1", expected: identity.Actor{Name: "reader1", Subject: "3e8b7d52-reader1", Email: "reader1@example.org", Groups: []string{oidctest.ReaderRole}, Roles: []identity.Role{identity.Reader}, Person: "3e8b7d52-reader1"}},
		{user: "costreader1", expected: identity.Actor{Name: "costreader1", Subject: "7f1a4c96-costreader1", Email: "costreader1@example.org", Groups: []string{oidctest.CostReaderRole}, Roles: []identity.Role{identity.CostReader}, Person: "7f1a4c96-costreader1"}},
	}

	for _, tt := range tests {
		t.Run(tt.user, func(t *testing.T) {
			t.Parallel()

			p := newPortal(t, false)
			expected := tt.expected
			expected.Issuer = p.iss.URL()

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

			if actor, status := p.me(t, nil); status != http.StatusOK || !reflect.DeepEqual(actor, expected) {
				t.Errorf("me = %d %+v, want %+v", status, actor, expected)
			}

			if !p.sessions.expires[session.Value].Equal(p.now.Add(2 * time.Hour)) {
				t.Errorf("session ends %v, want with the provider's session", p.sessions.expires[session.Value])
			}
		})
	}
}

func TestAuth_signIn_recordsIssuer(t *testing.T) {
	t.Parallel()

	p := newPortal(t, false)
	p.signIn(t, "employee1")

	p.sessions.mu.Lock()
	defer p.sessions.mu.Unlock()

	if len(p.sessions.sessions) != 1 {
		t.Fatalf("%d sessions, want 1", len(p.sessions.sessions))
	}

	for _, s := range p.sessions.sessions {
		if s.Issuer != p.iss.URL() || s.Subject != "9c4e1f20-employee1" {
			t.Errorf("session = %q at %q, want employee1 at the ID token's issuer %q", s.Subject, s.Issuer, p.iss.URL())
		}

		if s.Person != "" {
			t.Errorf("session keeps the person %q, want none while the claim is sub", s.Person)
		}
	}
}

func TestAuth_signIn_personClaim(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, claim, expected string
		warns                 bool
	}{
		{name: "the default reads the subject", expected: "9c4e1f20-employee1"},
		{name: "oid", claim: "oid", expected: "oid-c5e8170a-employee1"},
		{name: "a claim the token lacks", claim: "extension.person", warns: true},
		{name: "a claim that is no string", claim: "realm_access", warns: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var log strings.Builder

			p := newPortalWith(t, false, tt.claim, &syncWriter{w: &log})

			if done := p.signIn(t, "employee1"); done.status != http.StatusFound {
				t.Fatalf("callback = %d %s, want a sign-in without the claim too", done.status, done.body)
			}

			if actor, status := p.me(t, nil); status != http.StatusOK || actor.Person != tt.expected || actor.Subject != "9c4e1f20-employee1" {
				t.Errorf("me = %d %+v, want the person %q and the subject kept", status, actor, tt.expected)
			}

			warned := strings.Contains(log.String(), "names no person id") && strings.Contains(log.String(), "claim="+tt.claim)
			if warned != tt.warns {
				t.Errorf("log = %q, want a warning naming the claim: %t", log.String(), tt.warns)
			}
		})
	}
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.w.Write(b)
}

func TestAuth_signIn_return(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		target   string
		expected string
	}{
		{name: "none", expected: "/"},
		{name: "key page", target: "/keys/team-a", expected: "/keys/team-a"},
		{name: "audit with filters", target: "/audit?month=2026-11&actor=admin1", expected: "/audit?month=2026-11&actor=admin1"},
		{name: "protocol-relative", target: "//evil.example/keys/team-a", expected: "/"},
		{name: "absolute", target: "https://evil.example/", expected: "/"},
		{name: "backslash", target: "/\\evil.example", expected: "/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p := newPortal(t, false)

			login := p.srv.URL + "/auth/login"
			if tt.target != "" {
				login += "?return=" + url.QueryEscape(tt.target)
			}

			if done := p.signInFrom(t, "admin1", login); done.status != http.StatusFound || done.location != tt.expected {
				t.Errorf("callback = %d to %q, want %q", done.status, done.location, tt.expected)
			}
		})
	}
}

func TestAuth_signIn_forgedReturn(t *testing.T) {
	t.Parallel()

	p := newPortal(t, false)

	login := p.get(t, p.srv.URL+"/auth/login?return="+url.QueryEscape("/audit"))

	srv, err := url.Parse(p.srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		back string
	}{
		{name: "protocol-relative", back: base64.RawURLEncoding.EncodeToString([]byte("//evil.example"))},
		{name: "not base64", back: "%%%"},
	}

	for _, tt := range tests {
		flowCookie := login.cookies[0]
		parts := strings.SplitN(flowCookie.Value, ".", 4)
		p.client.Jar.SetCookies(srv, []*http.Cookie{{Name: flowCookie.Name, Value: strings.Join(append(parts[:3], tt.back), "."), Path: "/"}})

		back := p.get(t, signInURL(login.location, "admin1"))
		if done := p.get(t, back.location); done.status != http.StatusFound || done.location != "/" {
			t.Errorf("%s: callback = %d to %q, want the start page", tt.name, done.status, done.location)
		}
	}
}

func TestReturnPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{name: "start", input: "/", expected: "/"},
		{name: "audit", input: "/audit", expected: "/audit"},
		{name: "costs", input: "/costs", expected: "/costs"},
		{name: "alerts", input: "/alerts", expected: "/alerts"},
		{name: "personal data", input: "/personal-data", expected: "/personal-data"},
		{name: "models", input: "/models?gateway=eu", expected: "/models?gateway=eu"},
		{name: "budgets", input: "/budgets?gateway=eu", expected: "/budgets?gateway=eu"},
		{name: "usage", input: "/usage?tab=person&cost_center=CC-1", expected: "/usage?tab=person&cost_center=CC-1"},
		{name: "my usage", input: "/my-usage?month=2026-11", expected: "/my-usage?month=2026-11"},
		{name: "budgets", input: "/budgets?gateway=staging", expected: "/budgets?gateway=staging"},
		{name: "below my usage", input: "/my-usage/keys", expected: "/"},
		{name: "old mine", input: "/mine?month=2026-11", expected: "/"},
		{name: "calls", input: "/calls?key=team-a-batch&range=7d", expected: "/calls?key=team-a-batch&range=7d"},
		{name: "key", input: "/keys/team-a-batch", expected: "/keys/team-a-batch"},
		{name: "query", input: "/audit?month=2026-11&action=created&actor=admin1", expected: "/audit?month=2026-11&action=created&actor=admin1"},
		{name: "encoded query", input: "/costs?caller=a%40b.example&from=2026-11-01", expected: "/costs?caller=a%40b.example&from=2026-11-01"},
		{name: "start with query", input: "/?q=team", expected: "/?q=team"},
		{name: "empty", input: "", expected: "/"},
		{name: "relative", input: "audit", expected: "/"},
		{name: "protocol-relative", input: "//evil.example", expected: "/"},
		{name: "protocol-relative with path", input: "//evil.example/keys/a", expected: "/"},
		{name: "triple slash", input: "///evil.example", expected: "/"},
		{name: "backslash", input: "/\\evil.example", expected: "/"},
		{name: "backslash slash", input: "/\\/evil.example", expected: "/"},
		{name: "two backslashes", input: "\\\\evil.example", expected: "/"},
		{name: "https", input: "https://evil.example/", expected: "/"},
		{name: "scheme without slashes", input: "https:evil.example", expected: "/"},
		{name: "javascript", input: "javascript:alert(1)", expected: "/"},
		{name: "data", input: "data:text/html,x", expected: "/"},
		{name: "encoded slashes", input: "/%2F%2Fevil.example", expected: "/"},
		{name: "encoded slash first", input: "%2F%2Fevil.example", expected: "/"},
		{name: "encoded backslash", input: "/%5Cevil.example", expected: "/"},
		{name: "double encoded", input: "/%252F%252Fevil.example", expected: "/"},
		{name: "encoded dots in key", input: "/keys/%2E%2E", expected: "/"},
		{name: "dot segments", input: "/keys/../audit", expected: "/"},
		{name: "user info", input: "/keys/a@evil.example", expected: "/"},
		{name: "tab", input: "/\t/evil.example", expected: "/"},
		{name: "encoded tab", input: "/%09/evil.example", expected: "/"},
		{name: "leading space", input: " /audit", expected: "/"},
		{name: "newline", input: "/audit\n", expected: "/"},
		{name: "header injection", input: "/audit?x=1\r\nSet-Cookie:x=y", expected: "/"},
		{name: "fragment", input: "/audit#x", expected: "/"},
		{name: "trailing slash", input: "/audit/", expected: "/"},
		{name: "unknown page", input: "/api/v1/keys", expected: "/"},
		{name: "sign-out", input: "/auth/logout", expected: "/"},
		{name: "nested key path", input: "/keys/a/b", expected: "/"},
		{name: "upper case key", input: "/keys/Team", expected: "/"},
		{name: "bad escape in query", input: "/audit?x=%zz", expected: "/"},
		{name: "semicolon in query", input: "/audit?a=b;c=d", expected: "/"},
		{name: "too long", input: "/audit?x=" + strings.Repeat("a", 1100), expected: "/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := returnPath(tt.input); got != tt.expected {
				t.Errorf("returnPath(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestAuth_secureCookies(t *testing.T) {
	t.Parallel()

	p := newPortal(t, true)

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

	p := newPortal(t, false)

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

	p := newPortal(t, false)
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

	p := newPortal(t, false)
	iss := p.iss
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

func TestAuth_actorOf_email(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		opts     Options
		claims   map[string]any
		expected string
	}{
		{name: "default claim", claims: map[string]any{"email": "jane@example.org", "email_verified": true}, expected: "jane@example.org"},
		{name: "default claim missing", claims: map[string]any{"email": "jane@example.org"}},
		{name: "configured claim", opts: Options{EmailVerifiedClaim: "xms_edov"}, claims: map[string]any{"email": "jane@example.org", "xms_edov": true}, expected: "jane@example.org"},
		{name: "configured claim missing", opts: Options{EmailVerifiedClaim: "xms_edov"}, claims: map[string]any{"email": "jane@example.org", "email_verified": true}},
		{name: "trusted", opts: Options{TrustUnverifiedEmail: true}, claims: map[string]any{"email": "jane@example.org"}, expected: "jane@example.org"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			a := &Auth{opts: tt.opts}
			if got := a.actorOf("sub-jane", "https://id.example.org", tt.claims).Email; got != tt.expected {
				t.Errorf("actorOf().Email = %q, want %q", got, tt.expected)
			}
		})
	}
}

func TestAuth_actorOf_roles(t *testing.T) {
	t.Parallel()

	const claim = "realm_access.roles"

	roles := func(v any) map[string]any { return map[string]any{"realm_access": map[string]any{"roles": v}} }
	defaults := []RoleClaim{
		{Role: identity.Reader, Claim: claim, Value: "portal-reader"},
		{Role: identity.CostReader, Claim: claim, Value: "portal-cost-reader"},
	}
	reader, costReader := []identity.Role{identity.Reader}, []identity.Role{identity.CostReader}
	readerAndCostReader := []identity.Role{identity.Reader, identity.CostReader}

	tests := []struct {
		name     string
		config   []RoleClaim
		claims   map[string]any
		expected []identity.Role
		admin    bool
	}{
		{name: "a list", config: defaults, claims: roles([]any{"employee", "portal-reader"}), expected: reader},
		{name: "a string", config: defaults, claims: roles("portal-cost-reader"), expected: costReader},
		{name: "both roles", config: defaults, claims: roles([]any{"portal-cost-reader", "portal-reader"}), expected: readerAndCostReader},
		{name: "a role twice", config: defaults, claims: roles([]any{"portal-reader", "portal-reader"}), expected: reader},
		{name: "an admin with a role", config: defaults, claims: roles([]any{"platform-admin", "portal-reader"}), expected: reader, admin: true},
		{name: "an admin without a role", config: defaults, claims: roles([]any{"platform-admin"}), admin: true},
		{name: "a missing claim", config: defaults, claims: map[string]any{}},
		{name: "a missing end of the path", config: defaults, claims: map[string]any{"realm_access": map[string]any{}}},
		{name: "a string on the path", config: defaults, claims: map[string]any{"realm_access": "portal-reader"}},
		{name: "a claim named like the path", config: defaults, claims: map[string]any{claim: []any{"portal-reader"}}},
		{name: "null", config: defaults, claims: roles(nil)},
		{name: "a number", config: defaults, claims: roles(float64(1))},
		{name: "true", config: defaults, claims: roles(true)},
		{name: "an object", config: defaults, claims: roles(map[string]any{"portal-reader": true})},
		{name: "a list of other types", config: defaults, claims: roles([]any{float64(1), nil, []any{"portal-reader"}})},
		{name: "another case", config: defaults, claims: roles([]any{"Portal-Reader"})},
		{name: "a longer value", config: defaults, claims: roles([]any{"portal-reader-eu", "/portal-reader"})},
		{name: "two values in one string", config: defaults, claims: roles("portal-reader portal-cost-reader")},
		{name: "no role configured", claims: roles([]any{"portal-reader", ""})},
		{
			name:   "an empty value and empty claims",
			config: []RoleClaim{{Role: identity.Reader, Claim: claim}, {Role: identity.CostReader, Claim: "groups"}},
			claims: map[string]any{"realm_access": map[string]any{"roles": []any{"", "x"}}, "groups": ""},
		},
		{
			name:   "a role's value in another claim only",
			config: []RoleClaim{{Role: identity.Reader, Claim: claim, Value: "portal-reader"}, {Role: identity.CostReader, Claim: "groups", Value: "finance"}},
			claims: map[string]any{"realm_access": map[string]any{"roles": []any{"finance"}}, "groups": []any{"portal-reader"}},
		},
		{
			name:     "one value for two roles",
			config:   []RoleClaim{{Role: identity.Reader, Claim: claim, Value: "staff"}, {Role: identity.CostReader, Claim: claim, Value: "staff"}},
			claims:   roles([]any{"staff"}),
			expected: readerAndCostReader,
		},
		{
			name:     "one value for a role and the admin",
			config:   []RoleClaim{{Role: identity.Reader, Claim: claim, Value: "platform-admin"}},
			claims:   roles([]any{"platform-admin"}),
			expected: reader,
			admin:    true,
		},
		{
			name:     "the admin's value in the role's claim",
			config:   []RoleClaim{{Role: identity.Reader, Claim: "groups", Value: "platform-admin"}},
			claims:   map[string]any{"groups": []any{"platform-admin"}},
			expected: reader,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			a := &Auth{opts: Options{AdminClaim: claim, AdminValue: "platform-admin", Roles: tt.config}}
			if got := a.actorOf("sub-1", "https://id.example.org", tt.claims); !reflect.DeepEqual(got.Roles, tt.expected) || got.Admin != tt.admin {
				t.Errorf("actorOf(): roles %q, admin %v; want %q, %v", got.Roles, got.Admin, tt.expected, tt.admin)
			}
		})
	}
}

func TestAuth_signIn_logsRoles(t *testing.T) {
	t.Parallel()

	for user, expected := range map[string]string{
		"admin1":      "admin=true roles=[admin]",
		"reader1":     "admin=false roles=[reader]",
		"costreader1": "admin=false roles=[cost_reader]",
		"employee1":   "admin=false roles=[]",
	} {
		t.Run(user, func(t *testing.T) {
			t.Parallel()

			var log strings.Builder

			p := newPortalWith(t, false, "", &syncWriter{w: &log})
			p.signIn(t, user)

			if !strings.Contains(log.String(), expected) {
				t.Errorf("log = %q, want %q", log.String(), expected)
			}
		})
	}
}

func TestAuth_Middleware_sessionRoles(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		config   []RoleClaim
		recorded []identity.Role
		expected []string
	}{
		{name: "recorded", config: testRoles, recorded: []identity.Role{identity.CostReader, identity.Reader}, expected: []string{"reader", "cost_reader"}},
		{name: "from before the roles", config: testRoles, expected: []string{}},
		{name: "none", config: testRoles, recorded: []identity.Role{}, expected: []string{}},
		{name: "unknown names", config: testRoles, recorded: []identity.Role{"viewer", "", "Reader", "admin", identity.CostReader}, expected: []string{"cost_reader"}},
		{name: "a role no longer configured", config: testRoles[1:], recorded: []identity.Role{identity.Reader, identity.CostReader}, expected: []string{"cost_reader"}},
		{name: "a role configured without a value", config: []RoleClaim{{Role: identity.Reader, Claim: "groups"}}, recorded: []identity.Role{identity.Reader}, expected: []string{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sessions := newMemSessions()
			token, _ := sessions.Create(t.Context(), Session{Subject: "sub-1", Name: "person1", Roles: tt.recorded}, time.Now().Add(time.Hour))
			a := &Auth{sessions: sessions, log: slog.New(slog.DiscardHandler), opts: Options{Roles: tt.config}}

			var got identity.Actor

			h := a.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got, _ = identity.ActorFrom(r.Context())
			}))

			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/me", nil)
			r.AddCookie(&http.Cookie{Name: "agp_session", Value: token})
			h.ServeHTTP(httptest.NewRecorder(), r)

			if got.Name != "person1" || got.Admin || !reflect.DeepEqual(got.RoleNames(), tt.expected) {
				t.Errorf("actor = %+v, want the roles %q", got, tt.expected)
			}
		})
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

	p := newPortal(t, false)
	iss := p.iss

	expired := iss.Sign(map[string]any{
		"iss": iss.URL(), "aud": audience, "sub": "x", "exp": time.Now().Add(-time.Hour).Unix(),
		"realm_access": map[string]any{"roles": []string{oidctest.AdminRole}},
	})
	otherIssuer := startIssuer(t, oidctest.Client{})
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
		{name: "admin", token: iss.AccessToken("admin1", audience, time.Minute), expectedStatus: http.StatusOK, expected: identity.Actor{Name: "admin1", Subject: "0b6f3c1e-admin1", Issuer: iss.URL(), Email: "admin1@example.org", Groups: []string{oidctest.AdminRole}, Admin: true, Person: "0b6f3c1e-admin1"}},
		{name: "not an admin", token: iss.AccessToken("employee1", audience, time.Minute), expectedStatus: http.StatusOK, expected: identity.Actor{Name: "employee1", Subject: "9c4e1f20-employee1", Issuer: iss.URL(), Email: "employee1@example.org", Groups: []string{"employee"}, Person: "9c4e1f20-employee1"}},
		{name: "reader", token: iss.AccessToken("reader1", audience, time.Minute), expectedStatus: http.StatusOK, expected: identity.Actor{Name: "reader1", Subject: "3e8b7d52-reader1", Issuer: iss.URL(), Email: "reader1@example.org", Groups: []string{oidctest.ReaderRole}, Roles: []identity.Role{identity.Reader}, Person: "3e8b7d52-reader1"}},
		{name: "cost reader", token: iss.AccessToken("costreader1", audience, time.Minute), expectedStatus: http.StatusOK, expected: identity.Actor{Name: "costreader1", Subject: "7f1a4c96-costreader1", Issuer: iss.URL(), Email: "costreader1@example.org", Groups: []string{oidctest.CostReaderRole}, Roles: []identity.Role{identity.CostReader}, Person: "7f1a4c96-costreader1"}},
		{name: "write as a reader", method: http.MethodPost, token: iss.AccessToken("reader1", audience, time.Minute), expectedStatus: http.StatusUnauthorized},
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
			if err := json.Unmarshal([]byte(h.body), &a); err != nil || !reflect.DeepEqual(a, tt.expected) {
				t.Errorf("actor = %+v (%v), want %+v", a, err, tt.expected)
			}
		})
	}
}

func TestAuth_verifyBearer_portalClient(t *testing.T) {
	t.Parallel()

	iss := startIssuer(t, oidctest.Client{})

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

func TestAuth_Middleware_sessionPerson(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, claim, recorded, expected string
	}{
		{name: "recorded", claim: "oid", recorded: "oid-1", expected: "oid-1"},
		{name: "recorded under another claim before the default", recorded: "oid-1", expected: "sub-1"},
		{name: "not recorded with the default", expected: "sub-1"},
		{name: "not recorded with sub", claim: "sub", expected: "sub-1"},
		{name: "not recorded with another claim", claim: "oid", expected: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sessions := newMemSessions()
			token, _ := sessions.Create(t.Context(), Session{Subject: "sub-1", Name: "employee1", Person: tt.recorded}, time.Now().Add(time.Hour))
			a := &Auth{sessions: sessions, log: slog.New(slog.DiscardHandler), opts: Options{PersonClaim: tt.claim}}

			var got identity.Actor

			h := a.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got, _ = identity.ActorFrom(r.Context())
			}))

			r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/me/usage", nil)
			r.AddCookie(&http.Cookie{Name: "agp_session", Value: token})
			h.ServeHTTP(httptest.NewRecorder(), r)

			if got.Person != tt.expected || got.Subject != "sub-1" {
				t.Errorf("actor = %+v, want the person %q", got, tt.expected)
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
		"empty":        "",
		"empties":      []any{"", "x"},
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
		{name: "an empty value in an empty string", path: "empty", value: ""},
		{name: "an empty value in a list", path: "empties", value: ""},
		{name: "an empty value in a missing claim", path: "groups", value: ""},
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

func TestTexts(t *testing.T) {
	t.Parallel()

	claims := map[string]any{
		"groups": []any{"team-search@example.org", 7, "", "employee"},
		"group":  "admins@example.org",
		"empty":  "",
		"nested": map[string]any{"groups": []any{"x@example.org"}},
		"number": 3,
	}

	tests := []struct {
		path     string
		expected []string
	}{
		{path: "groups", expected: []string{"team-search@example.org", "employee"}},
		{path: "group", expected: []string{"admins@example.org"}},
		{path: "nested.groups", expected: []string{"x@example.org"}},
		{path: "empty"},
		{path: "number"},
		{path: "nested"},
		{path: "missing"},
		{path: ""},
	}

	for _, tt := range tests {
		if got := texts(claims, tt.path); !reflect.DeepEqual(got, tt.expected) {
			t.Errorf("texts(%q) = %q, want %q", tt.path, got, tt.expected)
		}
	}
}

func TestEmail(t *testing.T) {
	t.Parallel()

	const jane = "jane@example.org"

	tests := []struct {
		name          string
		claims        map[string]any
		verifiedClaim string
		trust         bool
		expected      string
	}{
		{name: "verified", claims: map[string]any{"email": jane, "email_verified": true}, expected: jane},
		{name: "verified as a string", claims: map[string]any{"email": jane, "email_verified": "true"}, expected: jane},
		{name: "without verified", claims: map[string]any{"email": jane}},
		{name: "verified null", claims: map[string]any{"email": jane, "email_verified": nil}},
		{name: "not verified", claims: map[string]any{"email": jane, "email_verified": false}},
		{name: "not verified as a string", claims: map[string]any{"email": jane, "email_verified": "false"}},
		{name: "verified as another string", claims: map[string]any{"email": jane, "email_verified": "True"}},
		{name: "verified as a number", claims: map[string]any{"email": jane, "email_verified": 1}},
		{name: "trusted without verified", claims: map[string]any{"email": jane}, trust: true, expected: jane},
		{name: "trusted with verified null", claims: map[string]any{"email": jane, "email_verified": nil}, trust: true, expected: jane},
		{name: "trusted but not verified", claims: map[string]any{"email": jane, "email_verified": false}, trust: true},
		{name: "trusted but not verified as a string", claims: map[string]any{"email": jane, "email_verified": "false"}, trust: true},
		{name: "trusted and verified", claims: map[string]any{"email": jane, "email_verified": true}, trust: true, expected: jane},
		{name: "another verified claim", claims: map[string]any{"email": jane, "xms_edov": true}, verifiedClaim: "xms_edov", expected: jane},
		{name: "another verified claim, false", claims: map[string]any{"email": jane, "xms_edov": false, "email_verified": true}, verifiedClaim: "xms_edov"},
		{name: "another verified claim, missing", claims: map[string]any{"email": jane, "email_verified": true}, verifiedClaim: "xms_edov"},
		{name: "a dotted verified claim", claims: map[string]any{"email": jane, "ext": map[string]any{"verified": true}}, verifiedClaim: "ext.verified", expected: jane},
		{name: "missing", claims: map[string]any{"email_verified": true}},
		{name: "with a display name", claims: map[string]any{"email": "Jane <jane@example.org>", "email_verified": true}},
		{name: "not an address", claims: map[string]any{"email": "jane", "email_verified": true}},
		{name: "not a string", claims: map[string]any{"email": 7, "email_verified": true}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			claim := cmp.Or(tt.verifiedClaim, "email_verified")
			if got := email(tt.claims, claim, tt.trust); got != tt.expected {
				t.Errorf("email(%v, %q, %v) = %q, want %q", tt.claims, claim, tt.trust, got, tt.expected)
			}
		})
	}
}
