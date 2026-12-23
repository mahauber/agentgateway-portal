package oidctest_test

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/oidctest"
)

const (
	callback  = "http://localhost:31080/auth/callback"
	superset  = "http://localhost:31083/oauth-authorized/oidc"
	signedOut = "http://localhost:31080/"
)

func startIssuer(t *testing.T) *oidctest.Issuer {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	iss := oidctest.Start(ln, oidctest.Client{
		RedirectURIs:           []string{callback, superset},
		PostLogoutRedirectURIs: []string{signedOut},
	})
	t.Cleanup(iss.Close)

	return iss
}

type hop struct {
	status   int
	location string
}

func get(t *testing.T, target string) hop {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}

	client := &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}

	_ = res.Body.Close()

	return hop{status: res.StatusCode, location: res.Header.Get("Location")}
}

func authorizeURL(iss *oidctest.Issuer, redirect string) string {
	return iss.URL() + "/authorize?" + url.Values{
		"client_id": {oidctest.ClientID}, "response_type": {"code"}, "redirect_uri": {redirect},
		"code_challenge": {"challenge"}, "code_challenge_method": {"S256"}, "state": {"st"}, "login_hint": {"admin1"},
	}.Encode()
}

func refusedRedirects(registered string) []struct{ name, redirect string } {
	return []struct{ name, redirect string }{
		{name: "foreign host", redirect: "https://evil.example/auth/callback"},
		{name: "unregistered loopback", redirect: "http://127.0.0.1:31080/auth/callback"},
		{name: "other port", redirect: strings.Replace(registered, ":3108", ":4108", 1)},
		{name: "longer path", redirect: registered + "x"},
		{name: "with a query", redirect: registered + "?next=https://evil.example"},
		{name: "userinfo", redirect: strings.Replace(registered, "localhost", "localhost@evil.example", 1)},
		{name: "empty"},
	}
}

func TestIssuer_authorize(t *testing.T) {
	t.Parallel()

	iss := startIssuer(t)

	for _, registered := range []string{callback, superset} {
		res := get(t, authorizeURL(iss, registered))

		back, err := url.Parse(res.location)
		if err != nil {
			t.Fatal(err)
		}

		q := back.Query()
		if res.status != http.StatusFound || !strings.HasPrefix(res.location, registered+"?") || q.Get("code") == "" || q.Get("state") != "st" {
			t.Errorf("authorize to %s = %d to %q, want 302 to it with a code and the state", registered, res.status, res.location)
		}
	}

	for _, tt := range refusedRedirects(callback) {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if res := get(t, authorizeURL(iss, tt.redirect)); res.status != http.StatusBadRequest || res.location != "" {
				t.Errorf("authorize to %q = %d to %q, want 400", tt.redirect, res.status, res.location)
			}
		})
	}
}

func TestIssuer_endSession(t *testing.T) {
	t.Parallel()

	iss := startIssuer(t)
	end := func(redirect, hint string) string {
		return iss.URL() + "/logout?" + url.Values{
			"client_id": {oidctest.ClientID}, "post_logout_redirect_uri": {redirect}, "id_token_hint": {hint},
		}.Encode()
	}

	for _, tt := range refusedRedirects(signedOut) {
		if res := get(t, end(tt.redirect, "refused")); res.status != http.StatusBadRequest || res.location != "" {
			t.Errorf("%s: end-session to %q = %d to %q, want 400", tt.name, tt.redirect, res.status, res.location)
		}
	}

	if res := get(t, end(signedOut, "accepted")); res.status != http.StatusFound || res.location != signedOut {
		t.Errorf("end-session to %s = %d to %q, want 302 to it", signedOut, res.status, res.location)
	}

	if got := iss.Logouts(); !slices.Equal(got, []string{"accepted"}) {
		t.Errorf("Logouts() = %q, want only the accepted one", got)
	}
}

func TestIssuer_clientCredentials(t *testing.T) {
	t.Parallel()

	iss := startIssuer(t)
	form := func(grant, id, secret string) url.Values {
		return url.Values{"grant_type": {grant}, "client_id": {id}, "client_secret": {secret}}
	}

	for _, tt := range []struct {
		name   string
		form   url.Values
		status int
		roles  []string
	}{
		{"cost reader", form("client_credentials", "focus-export", oidctest.ClientSecret), http.StatusOK, []string{oidctest.CostReaderRole}},
		{"no role", form("client_credentials", "focus-export-no-role", oidctest.ClientSecret), http.StatusOK, []string{}},
		{"wrong secret", form("client_credentials", "focus-export", "other"), http.StatusUnauthorized, nil},
		{"unknown client", form("client_credentials", "other", oidctest.ClientSecret), http.StatusUnauthorized, nil},
		{"the portal's client", form("client_credentials", oidctest.ClientID, oidctest.ClientSecret), http.StatusBadRequest, nil},
		{"a machine with a code", form("authorization_code", "focus-export", oidctest.ClientSecret), http.StatusBadRequest, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, iss.URL()+"/token", strings.NewReader(tt.form.Encode()))
			if err != nil {
				t.Fatal(err)
			}

			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}

			defer func() { _ = res.Body.Close() }()

			if res.StatusCode != tt.status {
				t.Fatalf("status = %d, want %d", res.StatusCode, tt.status)
			}

			if tt.status != http.StatusOK {
				return
			}

			var body struct {
				AccessToken string `json:"access_token"`
			}
			if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}

			var claims struct {
				Audience string   `json:"aud"`
				Username string   `json:"preferred_username"`
				Groups   []string `json:"groups"`
			}

			payload, err := base64.RawURLEncoding.DecodeString(strings.Split(body.AccessToken, ".")[1])
			if err != nil {
				t.Fatal(err)
			}

			if err := json.Unmarshal(payload, &claims); err != nil {
				t.Fatal(err)
			}

			if claims.Audience != oidctest.BearerAudience || claims.Username != tt.form.Get("client_id") || !slices.Equal(claims.Groups, tt.roles) {
				t.Errorf("claims = %+v, want the audience %q and the roles %q", claims, oidctest.BearerAudience, tt.roles)
			}
		})
	}
}

func TestIssuer_AccessToken_objectID(t *testing.T) {
	t.Parallel()

	iss := startIssuer(t)
	seen := map[string]bool{}

	for _, u := range oidctest.Users() {
		parts := strings.Split(iss.AccessToken(u.Username, "agentgateway", time.Minute), ".")
		if len(parts) != 3 {
			t.Fatalf("token of %s has %d parts", u.Username, len(parts))
		}

		payload, err := base64.RawURLEncoding.DecodeString(parts[1])
		if err != nil {
			t.Fatal(err)
		}

		var claims struct {
			Sub string `json:"sub"`
			OID string `json:"oid"`
		}

		if err := json.Unmarshal(payload, &claims); err != nil {
			t.Fatal(err)
		}

		if claims.Sub != u.Subject || claims.OID != u.ObjectID || claims.OID == "" || claims.OID == claims.Sub || seen[claims.OID] {
			t.Errorf("claims of %s = %+v, want the subject %q and a unique oid %q that differs from it", u.Username, claims, u.Subject, u.ObjectID)
		}

		seen[claims.OID] = true
	}
}
