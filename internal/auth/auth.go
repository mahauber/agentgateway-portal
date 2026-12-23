// Package auth signs people in to the portal with OpenID Connect, the authorization code flow
// with PKCE, keeps their sessions in Postgres and checks the bearer tokens of tools. Its
// middleware puts the identity.Actor of a request into its context.
package auth

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

const (
	flowLifetime    = 10 * time.Minute
	exchangeTimeout = 15 * time.Second
	failedSignIn    = "Sign-in failed. Please try again."
	startPath       = "/"
	maxReturnPath   = 1024
)

var (
	returnPathPattern  = regexp.MustCompile(`^/(?:alerts|audit|budgets|calls|costs|models|my-usage|personal-data|usage|keys/[a-z0-9-]{1,63})?$`)
	returnQueryPattern = regexp.MustCompile(`^[A-Za-z0-9._~%!$&'()*+,=:@/?-]*$`)
)

// RoleClaim gives a role to everyone whose claim Claim, a dotted path into the claims to a string or
// a list of strings, holds exactly Value. An empty Value gives it to nobody.
type RoleClaim struct {
	Role  identity.Role
	Claim string
	Value string
}

// Options names the provider, the portal's client and the claims the portal reads.
type Options struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	Scopes       []string
	// AdminClaim is a dotted path into the claims; its value, a string or a list of strings, must
	// hold AdminValue for an admin.
	AdminClaim string
	AdminValue string
	// Roles are the roles beside admin; a role it does not name is held by nobody, a session that
	// recorded it included.
	Roles []RoleClaim
	// NameClaim names the claim shown as the actor; the subject when it is missing.
	NameClaim string
	// GroupsClaim is a dotted path into the claims whose value, a string or a list of strings,
	// names the groups of the person; the groups are empty when it is missing.
	GroupsClaim string
	// PersonClaim is a dotted path into the claims whose string value is the actor's Person, the
	// id the journal records the person's own calls under; sub when empty.
	PersonClaim string
	// EmailVerifiedClaim is a dotted path into the claims that says whether the e-mail address is
	// verified, email_verified when empty. The address counts only when its value is true or
	// "true"; when the claim is missing or null, only with TrustUnverifiedEmail.
	EmailVerifiedClaim   string
	TrustUnverifiedEmail bool
	// BearerAudience is the audience a bearer token must carry; empty refuses bearer tokens. A
	// bearer token whose audience holds ClientID is refused.
	BearerAudience string
	// PublicURL is the portal's origin, where the browser returns after signing out.
	PublicURL *url.URL
	// SessionMaxAge caps a session; it also ends with the provider's session.
	SessionMaxAge time.Duration
	CookieSecure  bool
	HTTP          *http.Client
}

// Auth signs people in and out and authenticates requests.
type Auth struct {
	opts       Options
	sessions   SessionStore
	log        *slog.Logger
	now        func() time.Time
	cookies    cookies
	oauth      oauth2.Config
	idToken    *oidc.IDTokenVerifier
	bearer     *oidc.IDTokenVerifier
	endSession string
}

// New discovers the provider at opts.Issuer and returns the sign-in for it.
func New(ctx context.Context, opts Options, sessions SessionStore, log *slog.Logger) (*Auth, error) {
	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, opts.HTTP), opts.Issuer)
	if err != nil {
		return nil, fmt.Errorf("auth: discovery: %w", err)
	}

	var meta struct {
		EndSession string `json:"end_session_endpoint"`
	}

	if err := provider.Claims(&meta); err != nil {
		return nil, fmt.Errorf("auth: discovery: %w", err)
	}

	keysCtx := oidc.ClientContext(context.WithoutCancel(ctx), opts.HTTP)
	a := &Auth{
		opts:       opts,
		sessions:   sessions,
		log:        log,
		now:        time.Now,
		cookies:    cookies{secure: opts.CookieSecure},
		idToken:    provider.VerifierContext(keysCtx, &oidc.Config{ClientID: opts.ClientID}),
		endSession: meta.EndSession,
		oauth: oauth2.Config{
			ClientID:     opts.ClientID,
			ClientSecret: opts.ClientSecret,
			Endpoint:     provider.Endpoint(),
			RedirectURL:  opts.RedirectURL,
			Scopes:       opts.Scopes,
		},
	}

	if opts.BearerAudience != "" {
		a.bearer = provider.VerifierContext(keysCtx, &oidc.Config{ClientID: opts.BearerAudience})
	}

	return a, nil
}

// LogoutOrigin returns the origin of the provider's end-session endpoint, where the sign-out form
// is redirected, or "" when the provider has none.
func (a *Auth) LogoutOrigin() string {
	u, err := url.Parse(a.endSession)
	if a.endSession == "" || err != nil {
		return ""
	}

	return u.Scheme + "://" + u.Host
}

// Login sends the browser to the provider with a fresh state, nonce and PKCE verifier, which it
// keeps in a short-lived cookie until the callback together with the page to return to: the query
// parameter return when it is a page of the portal, else the start page.
func (a *Auth) Login(w http.ResponseWriter, r *http.Request) {
	f := flow{
		state: newToken(), nonce: newToken(), verifier: oauth2.GenerateVerifier(),
		back: returnPath(r.URL.Query().Get("return")),
	}
	a.cookies.set(w, a.cookies.flow(), f.value(), flowLifetime)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, a.oauth.AuthCodeURL(f.state, oidc.Nonce(f.nonce), oauth2.S256ChallengeOption(f.verifier)), http.StatusFound)
}

// Callback completes the sign-in, starts a session and sends the browser to the page the sign-in
// started from.
func (a *Auth) Callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")

	var (
		sess    Session
		expires time.Time
	)

	f, err := a.flowOf(r)
	if err == nil {
		sess, expires, err = a.complete(r, f)
	}

	a.cookies.set(w, a.cookies.flow(), "", 0)

	if err != nil {
		a.log.WarnContext(r.Context(), "sign-in failed", "error", err)
		http.Error(w, failedSignIn, http.StatusBadRequest)

		return
	}

	if old, err := r.Cookie(a.cookies.session()); err == nil && old.Value != "" {
		if err := a.sessions.Delete(r.Context(), old.Value); err != nil {
			a.log.WarnContext(r.Context(), "old session not deleted", "error", err)
		}
	}

	token, err := a.sessions.Create(r.Context(), sess, expires)
	if err != nil {
		a.log.ErrorContext(r.Context(), "sign-in failed", "error", err)
		http.Error(w, failedSignIn, http.StatusInternalServerError)

		return
	}

	a.cookies.set(w, a.cookies.session(), token, expires.Sub(a.now()))
	a.log.InfoContext(r.Context(), "signed in", "subject", sess.Subject, "name", sess.Name, "admin", sess.Admin,
		"roles", a.actorOfSession(sess).RoleNames())
	http.Redirect(w, r, f.back, http.StatusFound)
}

// Logout deletes the session and its cookie and sends the browser to the provider's end-session
// endpoint with the ID token as hint, which sends it back to the portal's start page. It answers
// only a request whose Origin is the portal's.
func (a *Auth) Logout(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != a.opts.PublicURL.String() {
		http.Error(w, "Sign-out is accepted from the portal's own pages only.", http.StatusForbidden)

		return
	}

	var idToken string

	if c, err := r.Cookie(a.cookies.session()); err == nil && c.Value != "" {
		sess, ok, err := a.sessions.Lookup(r.Context(), c.Value)
		if err == nil && ok {
			idToken = sess.IDToken
		}

		if err == nil {
			err = a.sessions.Delete(r.Context(), c.Value)
		}

		if err != nil {
			a.log.ErrorContext(r.Context(), "sign-out failed", "error", err)
			http.Error(w, "Sign-out failed. Please try again.", http.StatusServiceUnavailable)

			return
		}
	}

	a.cookies.set(w, a.cookies.session(), "", 0)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, a.endSessionURL(idToken), http.StatusSeeOther)
}

func (a *Auth) start() string {
	return a.opts.PublicURL.String() + "/"
}

func (a *Auth) endSessionURL(idToken string) string {
	u, err := url.Parse(a.endSession)
	if a.endSession == "" || err != nil {
		return a.start()
	}

	q := u.Query()
	q.Set("client_id", a.oauth.ClientID)
	q.Set("post_logout_redirect_uri", a.start())

	if idToken != "" {
		q.Set("id_token_hint", idToken)
	}

	u.RawQuery = q.Encode()

	return u.String()
}

type flow struct {
	state, nonce, verifier, back string
}

func (f flow) value() string {
	return strings.Join([]string{f.state, f.nonce, f.verifier, base64.RawURLEncoding.EncodeToString([]byte(f.back))}, ".")
}

func (a *Auth) flowOf(r *http.Request) (flow, error) {
	c, err := r.Cookie(a.cookies.flow())
	if err != nil {
		return flow{back: startPath}, errors.New("no sign-in in progress")
	}

	parts := strings.SplitN(c.Value, ".", 4)
	parts = append(parts, make([]string, 4-len(parts))...)

	back, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		back = []byte(startPath)
	}

	return flow{state: parts[0], nonce: parts[1], verifier: parts[2], back: returnPath(string(back))}, nil
}

func returnPath(target string) string {
	if len(target) > maxReturnPath {
		return startPath
	}

	path, query, _ := strings.Cut(target, "?")
	if !returnPathPattern.MatchString(path) || !returnQueryPattern.MatchString(query) {
		return startPath
	}

	if _, err := url.ParseQuery(query); err != nil {
		return startPath
	}

	return target
}

func (a *Auth) complete(r *http.Request, f flow) (Session, time.Time, error) {
	ctx, cancel := context.WithTimeout(oidc.ClientContext(r.Context(), a.opts.HTTP), exchangeTimeout)
	defer cancel()

	code, err := codeOf(r.URL.Query(), f.state)
	if err != nil {
		return Session{}, time.Time{}, err
	}

	token, err := a.oauth.Exchange(ctx, code, oauth2.VerifierOption(f.verifier))
	if err != nil {
		return Session{}, time.Time{}, fmt.Errorf("code exchange: %w", err)
	}

	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return Session{}, time.Time{}, errors.New("no id token")
	}

	idToken, err := a.idToken.Verify(ctx, raw)
	if err != nil {
		return Session{}, time.Time{}, fmt.Errorf("id token: %w", err)
	}

	if f.nonce == "" || idToken.Nonce != f.nonce {
		return Session{}, time.Time{}, errors.New("nonce does not match")
	}

	var claims map[string]any
	if err := idToken.Claims(&claims); err != nil {
		return Session{}, time.Time{}, fmt.Errorf("id token claims: %w", err)
	}

	actor := a.actorOf(idToken.Subject, idToken.Issuer, claims)
	if actor.Person == "" {
		a.log.WarnContext(r.Context(), "the ID token names no person id; My usage cannot find the person's calls",
			"claim", a.personClaim(), "subject", idToken.Subject)
	}

	sess := Session{
		Subject: idToken.Subject, Issuer: idToken.Issuer, Name: actor.Name, Email: actor.Email, Groups: actor.Groups,
		Admin: actor.Admin, Roles: actor.Roles, IDToken: raw,
	}
	if a.personClaim() != "sub" {
		sess.Person = actor.Person
	}

	return sess, a.sessionEnd(token, idToken.Expiry), nil
}

func (a *Auth) personClaim() string {
	return cmp.Or(a.opts.PersonClaim, "sub")
}

func (a *Auth) actorOf(subject, issuer string, claims map[string]any) identity.Actor {
	name := text(claims, a.opts.NameClaim)
	if name == "" {
		name = subject
	}

	return identity.Actor{
		Name: name, Subject: subject, Issuer: issuer,
		Email:  email(claims, cmp.Or(a.opts.EmailVerifiedClaim, "email_verified"), a.opts.TrustUnverifiedEmail),
		Groups: texts(claims, a.opts.GroupsClaim),
		Admin:  holds(claims, a.opts.AdminClaim, a.opts.AdminValue),
		Roles:  a.rolesWhere(func(c RoleClaim) bool { return holds(claims, c.Claim, c.Value) }),
		Person: text(claims, a.personClaim()),
	}
}

func (a *Auth) rolesWhere(held func(RoleClaim) bool) []identity.Role {
	var roles []identity.Role

	for _, c := range a.opts.Roles {
		if c.Value != "" && held(c) {
			roles = append(roles, c.Role)
		}
	}

	return roles
}

func codeOf(q url.Values, state string) (string, error) {
	switch {
	case q.Get("error") != "":
		return "", fmt.Errorf("provider answered %q", q.Get("error"))
	case state == "" || q.Get("state") != state:
		return "", errors.New("state does not match")
	case q.Get("code") == "":
		return "", errors.New("no code")
	}

	return q.Get("code"), nil
}

func (a *Auth) sessionEnd(token *oauth2.Token, idExpiry time.Time) time.Time {
	now := a.now()
	end := now.Add(a.opts.SessionMaxAge)

	limit := idExpiry
	if v, ok := token.Extra("refresh_expires_in").(float64); ok && v > 0 {
		limit = now.Add(time.Duration(v) * time.Second)
	}

	if limit.Before(end) {
		return limit
	}

	return end
}

// Middleware puts the actor of the request into its context: from a bearer token on GET and HEAD
// requests, else from the session cookie. A request with neither passes without an actor; a
// bearer token that fails its checks answers 401, a session store that fails answers 503.
func (a *Auth) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if raw, ok := bearerToken(r); ok {
			actor, err := a.verifyBearer(r, raw)
			if err != nil {
				a.log.InfoContext(r.Context(), "bearer token refused", "error", err)
				writeError(w, http.StatusUnauthorized, "unauthenticated", "The bearer token is not accepted.")

				return
			}

			next.ServeHTTP(w, r.WithContext(identity.WithActor(r.Context(), actor)))

			return
		}

		c, err := r.Cookie(a.cookies.session())
		if err != nil || c.Value == "" {
			next.ServeHTTP(w, r)

			return
		}

		sess, ok, err := a.sessions.Lookup(r.Context(), c.Value)
		if err != nil {
			a.log.ErrorContext(r.Context(), "session lookup failed", "error", err)
			writeError(w, http.StatusServiceUnavailable, "unavailable", "Sessions cannot be read right now.")

			return
		}

		if ok {
			r = r.WithContext(identity.WithActor(r.Context(), a.actorOfSession(sess)))
		}

		next.ServeHTTP(w, r)
	})
}

func (a *Auth) actorOfSession(sess Session) identity.Actor {
	return identity.Actor{
		Name: sess.Name, Subject: sess.Subject, Issuer: a.opts.Issuer, Email: sess.Email, Groups: sess.Groups, Admin: sess.Admin,
		Roles:  a.rolesWhere(func(c RoleClaim) bool { return slices.Contains(sess.Roles, c.Role) }),
		Person: a.personOf(sess),
	}
}

func (a *Auth) personOf(sess Session) string {
	if a.personClaim() == "sub" {
		return sess.Subject
	}

	return sess.Person
}

func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if h == "" {
		return "", false
	}

	scheme, token, _ := strings.Cut(h, " ")

	return strings.TrimSpace(token), strings.EqualFold(scheme, "Bearer")
}

func (a *Auth) verifyBearer(r *http.Request, raw string) (identity.Actor, error) {
	switch {
	case a.bearer == nil:
		return identity.Actor{}, errors.New("bearer tokens are not enabled")
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		return identity.Actor{}, errors.New("bearer tokens are accepted for reading only")
	case raw == "":
		return identity.Actor{}, errors.New("empty bearer token")
	}

	tok, err := a.bearer.Verify(r.Context(), raw)
	if err != nil {
		return identity.Actor{}, fmt.Errorf("verify: %w", err)
	}

	if slices.Contains(tok.Audience, a.opts.ClientID) {
		return identity.Actor{}, errors.New("the token is issued to the portal's own client")
	}

	var claims map[string]any
	if err := tok.Claims(&claims); err != nil {
		return identity.Actor{}, fmt.Errorf("claims: %w", err)
	}

	return a.actorOf(tok.Subject, tok.Issuer, claims), nil
}

type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	var b errorBody

	b.Error.Code, b.Error.Message = code, message

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(b)
}
