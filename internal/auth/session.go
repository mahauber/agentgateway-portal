package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/identity"
)

// Session is a signed-in person as the ID token named them at sign-in. Issuer is the ID token's
// issuer; sessions from before it was recorded have none. Roles are the roles beside admin, empty in
// sessions from before they were recorded. Person is the value of a person
// claim other than sub, empty when that claim is sub, when the token had none and in sessions from
// before it was recorded.
type Session struct {
	Subject string
	Issuer  string
	Name    string
	Email   string
	Groups  []string
	Admin   bool
	Roles   []identity.Role
	IDToken string
	Person  string
}

// SessionStore keeps sessions under an opaque token.
type SessionStore interface {
	Create(ctx context.Context, s Session, expires time.Time) (string, error)
	Lookup(ctx context.Context, token string) (Session, bool, error)
	Delete(ctx context.Context, token string) error
}

// Sessions keeps sessions in the table auth_session, each under the SHA-256 hash of its token, so
// that every replica finds them and the database never holds a usable token.
type Sessions struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

var _ SessionStore = (*Sessions)(nil)

// NewSessions returns a store on pool. now defaults to time.Now.
func NewSessions(pool *pgxpool.Pool, now func() time.Time) *Sessions {
	if now == nil {
		now = time.Now
	}

	return &Sessions{pool: pool, now: now}
}

func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)

	return base64.RawURLEncoding.EncodeToString(b)
}

func hash(token string) []byte {
	sum := sha256.Sum256([]byte(token))

	return sum[:]
}

// Create stores a session that ends at expires and returns its token. It also deletes the
// sessions that have ended.
func (s *Sessions) Create(ctx context.Context, sess Session, expires time.Time) (string, error) {
	token := newToken()

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM auth_session WHERE expires_at <= $1", s.now()); err != nil {
			return err
		}

		_, err := tx.Exec(ctx, `INSERT INTO auth_session (token_hash, subject, issuer, name, email, groups, admin, roles, id_token, person_id, expires_at)
			VALUES ($1, $2, $3, $4, $5, coalesce($6, '{}'::text[]), $7, coalesce($8, '{}'::text[]), $9, $10, $11)`,
			hash(token), sess.Subject, sess.Issuer, sess.Name, sess.Email, sess.Groups, sess.Admin, sess.Roles, sess.IDToken, sess.Person, expires)

		return err
	})
	if err != nil {
		return "", fmt.Errorf("auth: create session: %w", err)
	}

	return token, nil
}

// Lookup returns the session of token unless it has ended or does not exist.
func (s *Sessions) Lookup(ctx context.Context, token string) (Session, bool, error) {
	var sess Session

	err := s.pool.QueryRow(ctx, `SELECT subject, issuer, name, email, groups, admin, roles, id_token, person_id FROM auth_session
		WHERE token_hash = $1 AND expires_at > $2`, hash(token), s.now(),
	).Scan(&sess.Subject, &sess.Issuer, &sess.Name, &sess.Email, &sess.Groups, &sess.Admin, &sess.Roles, &sess.IDToken, &sess.Person)

	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Session{}, false, nil
	case err != nil:
		return Session{}, false, fmt.Errorf("auth: look up session: %w", err)
	}

	return sess, true, nil
}

// SignedIn returns the people with a session of issuer that has not ended and an e-mail address:
// one per subject and address, with the name and the start of the newest such session. A session
// without a recorded issuer is never returned.
func (s *Sessions) SignedIn(ctx context.Context, issuer string) ([]identity.SignIn, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT ON (subject, email) subject, name, email, created_at FROM auth_session
		WHERE expires_at > $1 AND email <> '' AND issuer <> '' AND issuer = $2
		ORDER BY subject, email, created_at DESC`, s.now(), issuer)
	if err != nil {
		return nil, fmt.Errorf("auth: read sign-ins: %w", err)
	}

	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (identity.SignIn, error) {
		in := identity.SignIn{Actor: identity.Actor{Issuer: issuer}}
		err := row.Scan(&in.Actor.Subject, &in.Actor.Name, &in.Actor.Email, &in.Since)

		return in, err
	})
	if err != nil {
		return nil, fmt.Errorf("auth: read sign-ins: %w", err)
	}

	return out, nil
}

// Delete removes the session of token.
func (s *Sessions) Delete(ctx context.Context, token string) error {
	if _, err := s.pool.Exec(ctx, "DELETE FROM auth_session WHERE token_hash = $1", hash(token)); err != nil {
		return fmt.Errorf("auth: delete session: %w", err)
	}

	return nil
}

type cookies struct {
	secure bool
}

func (c cookies) session() string {
	if c.secure {
		return "__Host-agp_session"
	}

	return "agp_session"
}

func (c cookies) flow() string {
	if c.secure {
		return "__Host-agp_flow"
	}

	return "agp_flow"
}

func (c cookies) set(w http.ResponseWriter, name, value string, lifetime time.Duration) {
	cookie := &http.Cookie{ //nolint:gosec // Secure is SESSION_COOKIE_SECURE, off only for plain-http local runs
		Name: name, Value: value, Path: "/", HttpOnly: true, Secure: c.secure, SameSite: http.SameSiteLaxMode,
		MaxAge: int(lifetime / time.Second),
	}

	if cookie.MaxAge <= 0 {
		cookie.MaxAge = -1
	}

	http.SetCookie(w, cookie)
}
