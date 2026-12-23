// Package oidctest is an OpenID provider for tests: it signs people in without a password, issues
// RS256 tokens and has an end-session endpoint. It is never part of the portal's binary.
package oidctest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"
)

// The client the issuer knows.
const (
	ClientID     = "agentgateway-portal"
	ClientSecret = "test-client-secret"
	AdminRole    = "platform-admin"

	ReaderRole     = "portal-reader"
	CostReaderRole = "portal-cost-reader"
)

// Client holds the URIs registered for the client ClientID. The issuer sends the browser back only
// to one of them, compared as exact strings.
type Client struct {
	// RedirectURIs are the redirect_uri values the authorization endpoint accepts.
	RedirectURIs []string
	// PostLogoutRedirectURIs are the post_logout_redirect_uri values the end-session endpoint accepts.
	PostLogoutRedirectURIs []string
}

// User is a person the issuer signs in. ObjectID is sent as the claim oid, as Entra ID names a
// person the same in every application's tokens while the subject differs per application.
type User struct {
	Subject  string
	ObjectID string
	Username string
	Email    string
	Roles    []string
}

// Users returns the people of the tests: admin1 and admin2 hold AdminRole, reader1 ReaderRole,
// costreader1 CostReaderRole and employee1 none of them. Their tokens carry the roles twice, in
// realm_access.roles and in groups, and an oid that differs from the subject; all but admin2's carry
// an e-mail address.
func Users() []User {
	return []User{
		{Subject: "0b6f3c1e-admin1", ObjectID: "oid-7a41c2e8-admin1", Username: "admin1", Email: "admin1@example.org", Roles: []string{AdminRole}},
		{Subject: "5d2a9e47-admin2", ObjectID: "oid-2f93d6b0-admin2", Username: "admin2", Roles: []string{AdminRole, "employee"}},
		{Subject: "9c4e1f20-employee1", ObjectID: "oid-c5e8170a-employee1", Username: "employee1", Email: "employee1@example.org", Roles: []string{"employee"}},
		{Subject: "3e8b7d52-reader1", ObjectID: "oid-91d4b6f3-reader1", Username: "reader1", Email: "reader1@example.org", Roles: []string{ReaderRole}},
		{Subject: "7f1a4c96-costreader1", ObjectID: "oid-e02c58a7-costreader1", Username: "costreader1", Email: "costreader1@example.org", Roles: []string{CostReaderRole}},
	}
}

// BearerAudience is the audience of the tokens that Machines get.
const BearerAudience = "agentgateway-portal-api"

// Machines returns the clients that sign in as themselves with the grant client_credentials, their
// client ID as Username and ClientSecret as their secret: focus-export holds CostReaderRole,
// focus-export-no-role no role. Their access tokens carry the claims of Users and BearerAudience.
func Machines() []User {
	return []User{
		{Subject: "61d0a7f4-focus-export", ObjectID: "oid-b84e09c1-focus-export", Username: "focus-export", Roles: []string{CostReaderRole}},
		{Subject: "c27f5e38-focus-export-no-role", ObjectID: "oid-46a3f7d2-focus-export-no-role", Username: "focus-export-no-role", Roles: []string{}},
	}
}

type grant struct {
	user      User
	nonce     string
	challenge string
	redirect  string
}

// Issuer is the provider. Its zero value is not usable; start one with Start.
type Issuer struct {
	// RefreshExpiresIn is sent as refresh_expires_in with every code exchange; 0 leaves it out.
	RefreshExpiresIn int

	key    *rsa.PrivateKey
	srv    *http.Server
	url    string
	client Client
	mu     sync.Mutex
	codes  map[string]grant
	users  []User
	logout []string
}

var chooser = template.Must(template.New("chooser").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Test identity provider</title></head>
<body><h1>Test identity provider</h1><ul>
{{range .}}<li><a href="{{.URL}}">{{.Name}}</a></li>{{end}}
</ul></body></html>
`))

// Start serves the issuer for client on listener ln until Close, under the URL http:// and the
// listener's address.
func Start(ln net.Listener, client Client) *Issuer {
	return StartAt(ln, "http://"+ln.Addr().String(), client)
}

// StartAt serves the issuer for client on listener ln until Close, under issuerURL, the address its
// clients reach it at.
func StartAt(ln net.Listener, issuerURL string, client Client) *Issuer {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}

	i := &Issuer{key: key, codes: map[string]grant{}, users: Users(), RefreshExpiresIn: 7200, url: issuerURL, client: client}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", i.discovery)
	mux.HandleFunc("GET /authorize", i.authorize)
	mux.HandleFunc("POST /token", i.token)
	mux.HandleFunc("GET /keys", i.jwks)
	mux.HandleFunc("GET /logout", i.endSession)

	i.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	go func() { _ = i.srv.Serve(ln) }()

	return i
}

// URL returns the issuer URL.
func (i *Issuer) URL() string { return i.url }

// Close stops the issuer.
func (i *Issuer) Close() { _ = i.srv.Close() }

// Logouts returns the id_token_hint of every end-session request so far.
func (i *Issuer) Logouts() []string {
	i.mu.Lock()
	defer i.mu.Unlock()

	return slices.Clone(i.logout)
}

func random() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)

	return base64.RawURLEncoding.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func registered(uris []string, requested string) (string, *url.URL, bool) {
	for _, uri := range uris {
		if uri != requested {
			continue
		}

		back, err := url.Parse(uri)
		if err != nil {
			return "", nil, false
		}

		return uri, back, true
	}

	return "", nil, false
}

func (i *Issuer) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                i.url,
		"authorization_endpoint":                i.url + "/authorize",
		"token_endpoint":                        i.url + "/token",
		"jwks_uri":                              i.url + "/keys",
		"end_session_endpoint":                  i.url + "/logout",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "client_credentials"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
	})
}

func (i *Issuer) user(name string) (User, bool) {
	for _, u := range i.users {
		if u.Username == name {
			return u, true
		}
	}

	return User{}, false
}

// authorize signs in the user named by login_hint at once and sends the browser back with a
// code; without login_hint it shows a page with a link per user.
func (i *Issuer) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	redirect, back, ok := registered(i.client.RedirectURIs, q.Get("redirect_uri"))
	if !ok || q.Get("client_id") != ClientID || q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" {
		http.Error(w, "unknown client, a redirect URI that is not registered, or no PKCE", http.StatusBadRequest)

		return
	}

	if q.Get("login_hint") == "" {
		type choice struct{ Name, URL string }

		var choices []choice

		for _, u := range i.users {
			v := r.URL.Query()
			v.Set("login_hint", u.Username)
			choices = append(choices, choice{Name: u.Username, URL: "/authorize?" + v.Encode()})
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = chooser.Execute(w, choices)

		return
	}

	u, ok := i.user(q.Get("login_hint"))
	if !ok {
		http.Error(w, "unknown user", http.StatusBadRequest)

		return
	}

	code := random()

	i.mu.Lock()
	i.codes[code] = grant{user: u, nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), redirect: redirect}
	i.mu.Unlock()

	back.RawQuery = url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

func credentials(r *http.Request) (id, secret string) {
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}

	id, _ = url.QueryUnescape(id)
	secret, _ = url.QueryUnescape(secret)

	return id, secret
}

func machine(clientID string) (User, bool) {
	for _, m := range Machines() {
		if m.Username == clientID {
			return m, true
		}
	}

	return User{}, false
}

func (i *Issuer) token(w http.ResponseWriter, r *http.Request) {
	err := r.ParseForm()
	id, secret := credentials(r)
	m, isMachine := machine(id)

	if err != nil || secret != ClientSecret || id != ClientID && !isMachine {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})

		return
	}

	if clientCredentials := r.PostForm.Get("grant_type") == "client_credentials"; clientCredentials != isMachine {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unauthorized_client"})

		return
	}

	if isMachine {
		writeJSON(w, http.StatusOK, map[string]any{
			"access_token": i.Sign(i.claims(m, BearerAudience, 5*time.Minute)), "token_type": "Bearer", "expires_in": 300,
		})

		return
	}

	i.mu.Lock()
	g, ok := i.codes[r.PostForm.Get("code")]
	delete(i.codes, r.PostForm.Get("code"))
	i.mu.Unlock()

	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if r.PostForm.Get("grant_type") != "authorization_code" || !ok ||
		base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge || r.PostForm.Get("redirect_uri") != g.redirect {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})

		return
	}

	claims := i.claims(g.user, ClientID, 5*time.Minute)
	claims["nonce"] = g.nonce

	body := map[string]any{
		"access_token": random(), "token_type": "Bearer", "expires_in": 300, "id_token": i.Sign(claims),
	}

	if i.RefreshExpiresIn > 0 {
		body["refresh_expires_in"] = i.RefreshExpiresIn
	}

	writeJSON(w, http.StatusOK, body)
}

func (i *Issuer) claims(u User, audience string, lifetime time.Duration) map[string]any {
	now := time.Now()

	claims := map[string]any{
		"iss": i.url, "aud": audience, "sub": u.Subject, "oid": u.ObjectID, "iat": now.Unix(), "exp": now.Add(lifetime).Unix(),
		"preferred_username": u.Username, "realm_access": map[string]any{"roles": u.Roles}, "groups": u.Roles,
	}

	if u.Email != "" {
		claims["email"], claims["email_verified"] = u.Email, true
	}

	return claims
}

// AccessToken returns a signed token of the user for audience, as a tool would send it.
func (i *Issuer) AccessToken(username, audience string, lifetime time.Duration) string {
	u, ok := i.user(username)
	if !ok {
		panic("oidctest: unknown user " + username)
	}

	return i.Sign(i.claims(u, audience, lifetime))
}

// Sign returns claims as a JWT signed with the issuer's key.
func (i *Issuer) Sign(claims map[string]any) string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)

		return base64.RawURLEncoding.EncodeToString(b)
	}

	input := enc(map[string]string{"alg": "RS256", "typ": "JWT", "kid": "test"}) + "." + enc(claims)
	digest := sha256.Sum256([]byte(input))

	sig, err := rsa.SignPKCS1v15(rand.Reader, i.key, crypto.SHA256, digest[:])
	if err != nil {
		panic(err)
	}

	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (i *Issuer) jwks(w http.ResponseWriter, _ *http.Request) {
	pub := i.key.PublicKey
	writeJSON(w, http.StatusOK, map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "test",
		"n": base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
	}}})
}

func (i *Issuer) endSession(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	_, back, ok := registered(i.client.PostLogoutRedirectURIs, q.Get("post_logout_redirect_uri"))
	if !ok || q.Get("client_id") != ClientID || q.Get("id_token_hint") == "" {
		http.Error(w, "unknown client, no ID token hint, or a redirect URI that is not registered", http.StatusBadRequest)

		return
	}

	i.mu.Lock()
	i.logout = append(i.logout, q.Get("id_token_hint"))
	i.mu.Unlock()

	http.Redirect(w, r, back.String(), http.StatusFound)
}
