//go:build integration

package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/journal"
)

func adminExec(t *testing.T, admin, sql string) {
	t.Helper()

	ctx := context.Background()

	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}

	_, err = conn.Exec(ctx, sql)
	if err = errors.Join(err, conn.Close(ctx)); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func freshPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	admin := os.Getenv("TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("TEST_DATABASE_URL is not set; run mise run test:db")
	}

	name := "auth_test_" + strings.ToLower(rand.Text())
	adminExec(t, admin, "CREATE DATABASE "+name)
	t.Cleanup(func() { adminExec(t, admin, "DROP DATABASE "+name+" WITH (FORCE)") })

	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}

	u.Path = "/" + name

	pool, err := journal.Open(t.Context(), u.String())
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(pool.Close)

	if err := journal.Migrate(t.Context(), pool, slog.New(slog.DiscardHandler), focus.Migrations()); err != nil {
		t.Fatal(err)
	}

	return pool
}

func TestMigrate(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	before := count(t, pool, "SELECT count(*) FROM schema_migration WHERE app = 'journal'")

	var wg sync.WaitGroup

	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() { errs[i] = Migrate(t.Context(), pool, slog.New(slog.DiscardHandler)) })
	}

	wg.Wait()

	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}

	auth := count(t, pool, "SELECT count(*) FROM schema_migration WHERE app = 'auth'")
	jrnl := count(t, pool, "SELECT count(*) FROM schema_migration WHERE app = 'journal'")

	if auth != 5 || jrnl != before {
		t.Errorf("schema_migration holds %d auth and %d journal rows, want 5 and %d", auth, jrnl, before)
	}

	if err := journal.Migrate(t.Context(), pool, slog.New(slog.DiscardHandler), focus.Migrations()); err != nil {
		t.Errorf("the journal refuses the database after the session migration: %v", err)
	}
}

func count(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()

	var n int
	if err := pool.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}

	return n
}

func mustCreate(t *testing.T, s *Sessions, sess Session, expires time.Time) string {
	t.Helper()

	token, err := s.Create(t.Context(), sess, expires)
	if err != nil {
		t.Fatal(err)
	}

	return token
}

func found(t *testing.T, s *Sessions, token string) (Session, bool) {
	t.Helper()

	sess, ok, err := s.Lookup(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}

	return sess, ok
}

func TestSessions(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	if err := Migrate(t.Context(), pool, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, time.December, 11, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	s := NewSessions(pool, func() time.Time { return clock() })

	want := Session{
		Subject: "sub-1", Issuer: "https://id.example", Name: "admin1", Email: "admin1@example.org", Groups: []string{"platform-admin", "team@example.org"},
		Admin: true, IDToken: "a.b.c", Person: "oid-1",
	}
	token := mustCreate(t, s, want, now.Add(time.Hour))
	short := mustCreate(t, s, Session{Subject: "sub-2", Name: "employee1"}, now.Add(time.Minute))

	if got, ok := found(t, s, token); !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("Lookup = %+v %v, want %+v", got, ok, want)
	}

	if got, ok := found(t, s, short); !ok || got.Groups == nil || len(got.Groups) != 0 {
		t.Errorf("Lookup of a session without groups = %+v %v, want empty groups", got, ok)
	}

	if n := count(t, pool, "SELECT count(*) FROM auth_session WHERE token_hash = $1", []byte(token)); n != 0 {
		t.Error("the token itself is stored")
	}

	if _, err := pool.Exec(t.Context(), `INSERT INTO auth_session (token_hash, subject, name, admin, id_token, expires_at)
		VALUES ($1, 'sub-old', 'before the person id', false, '', $2)`, hash("old"), now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	if got, ok := found(t, s, "old"); !ok || got.Person != "" || got.Subject != "sub-old" {
		t.Errorf("Lookup of a session from before the person id = %+v %v, want no person id", got, ok)
	}

	clock = func() time.Time { return now.Add(2 * time.Minute) }

	if _, ok := found(t, s, short); ok {
		t.Error("Lookup found an ended session")
	}

	mustCreate(t, s, Session{Subject: "sub-3", Name: "admin2"}, now.Add(time.Hour))

	if n := count(t, pool, "SELECT count(*) FROM auth_session"); n != 3 {
		t.Errorf("%d sessions after the ended one was cleaned up, want 3", n)
	}

	if err := s.Delete(t.Context(), token); err != nil {
		t.Fatal(err)
	}

	if _, ok := found(t, s, token); ok {
		t.Error("Lookup found a deleted session")
	}

	if _, ok := found(t, s, "unknown"); ok {
		t.Error("Lookup found an unknown token")
	}
}

func TestSessions_SignedIn(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	if err := Migrate(t.Context(), pool, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, time.December, 20, 9, 0, 0, 0, time.UTC)

	var mu sync.Mutex

	at := now
	s := NewSessions(pool, func() time.Time {
		mu.Lock()
		defer mu.Unlock()

		return at
	})

	const iss = "https://id.example"

	mustCreate(t, s, Session{Subject: "sub-1", Issuer: iss, Name: "Employee One", Email: "employee1@example.org"}, now.Add(time.Hour))
	mustCreate(t, s, Session{Subject: "sub-1", Issuer: iss, Name: "employee1", Email: "employee1@example.org"}, now.Add(2*time.Hour))
	mustCreate(t, s, Session{Subject: "sub-2", Issuer: iss, Name: "other", Email: "employee1@example.org"}, now.Add(time.Hour))
	mustCreate(t, s, Session{Subject: "sub-3", Issuer: iss, Name: "no address"}, now.Add(time.Hour))
	mustCreate(t, s, Session{Subject: "sub-4", Issuer: iss, Name: "short", Email: "short@example.org"}, now.Add(time.Minute))
	mustCreate(t, s, Session{Subject: "sub-5", Issuer: "https://old.example", Name: "old issuer", Email: "employee1@example.org"}, now.Add(time.Hour))
	mustCreate(t, s, Session{Subject: "sub-6", Name: "before issuers were recorded", Email: "employee1@example.org"}, now.Add(time.Hour))

	var newest time.Time
	if err := pool.QueryRow(t.Context(), "SELECT max(created_at) FROM auth_session WHERE subject = 'sub-1'").Scan(&newest); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	at = now.Add(2 * time.Minute)
	mu.Unlock()

	got, err := s.SignedIn(t.Context(), iss)
	if err != nil {
		t.Fatal(err)
	}

	if len(got) != 2 || got[0].Since.IsZero() || !got[0].Since.Equal(newest) || got[1].Since.IsZero() {
		t.Fatalf("SignedIn = %+v, want two sign-ins, the first since %s", got, newest)
	}

	actors := []identity.Actor{got[0].Actor, got[1].Actor}
	want := []identity.Actor{
		{Name: "employee1", Subject: "sub-1", Issuer: iss, Email: "employee1@example.org"},
		{Name: "other", Subject: "sub-2", Issuer: iss, Email: "employee1@example.org"},
	}
	if !reflect.DeepEqual(actors, want) {
		t.Errorf("SignedIn = %+v, want %+v", actors, want)
	}

	if none, err := s.SignedIn(t.Context(), ""); err != nil || len(none) != 0 {
		t.Errorf("SignedIn of no issuer = %+v, %v; want none", none, err)
	}
}
