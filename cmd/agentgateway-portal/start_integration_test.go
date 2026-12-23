//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/config"
	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/server"
)

const (
	testStartTimeout = time.Second
	blockerLock      = 0x626c6b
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

func freshDatabase(t *testing.T) string {
	t.Helper()

	admin := os.Getenv("TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("TEST_DATABASE_URL is not set; run mise run test:db")
	}

	name := "start_test_" + strings.ToLower(rand.Text())
	adminExec(t, admin, "CREATE DATABASE "+name)
	t.Cleanup(func() { adminExec(t, admin, "DROP DATABASE "+name+" WITH (FORCE)") })

	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}

	u.Path = "/" + name

	return u.String()
}

func testConfig(databaseURL string, migrationTimeout time.Duration) config.Config {
	return config.Config{
		DatabaseURL:      databaseURL,
		MigrationTimeout: migrationTimeout,
		JournalRetention: journal.Retention{EventMonths: 1, DailyMonths: 13},
	}
}

func blockedMigration(t *testing.T) (fs.FS, int) {
	t.Helper()

	n := 1

	for _, set := range []fs.FS{journal.Migrations(), focus.Migrations()} {
		names, err := fs.Glob(set, "*.sql")
		if err != nil {
			t.Fatal(err)
		}

		n += len(names)
	}

	body := fmt.Sprintf("SELECT pg_advisory_xact_lock(%d);\nCREATE TABLE blocked_migration (id integer);\n", blockerLock)

	return fstest.MapFS{fmt.Sprintf("%03d_blocked.sql", n): {Data: []byte(body)}}, n
}

type blocker struct {
	conn *pgx.Conn
}

func block(t *testing.T, databaseURL string) *blocker {
	t.Helper()

	conn, err := pgx.Connect(t.Context(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = conn.Close(context.Background()) })

	if _, err := conn.Exec(t.Context(), "SELECT pg_advisory_lock($1)", int64(blockerLock)); err != nil {
		t.Fatal(err)
	}

	return &blocker{conn: conn}
}

func (b *blocker) release(t *testing.T) {
	t.Helper()

	if _, err := b.conn.Exec(context.Background(), "SELECT pg_advisory_unlock($1)", int64(blockerLock)); err != nil {
		t.Error(err)
	}
}

func waitForMigration(t *testing.T, databaseURL string) {
	t.Helper()

	conn, err := pgx.Connect(t.Context(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	deadline := time.Now().Add(30 * time.Second)

	for time.Now().Before(deadline) {
		var waiting bool
		if err := conn.QueryRow(t.Context(),
			"SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted AND classid = 0 AND objid::bigint = $1)",
			int64(blockerLock),
		).Scan(&waiting); err != nil {
			t.Fatal(err)
		}

		if waiting {
			return
		}

		time.Sleep(50 * time.Millisecond)
	}

	t.Fatal("the blocked migration never started")
}

type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

func freeAddr(t *testing.T) string {
	t.Helper()

	var lc net.ListenConfig

	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}

	return addr
}

func probeStatus(t *testing.T, addr, path string) int {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)

	for {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+path, nil)
		if err != nil {
			t.Fatal(err)
		}

		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()

			return resp.StatusCode
		}

		if time.Now().After(deadline) {
			t.Fatalf("GET %s: %v", path, err)
		}

		time.Sleep(20 * time.Millisecond)
	}
}

func TestWhileProbed_migrationOutlastsStartTimeout(t *testing.T) {
	t.Parallel()

	databaseURL := freshDatabase(t)
	blocked, version := blockedMigration(t)
	b := block(t, databaseURL)

	addr := freeAddr(t)
	ready := &server.Gate{}
	probeServer := server.New(addr, server.Probes(server.NewMetrics(), journal.NewMetrics(), ready.Check), slog.New(slog.DiscardHandler))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	started := make(chan *pgxpool.Pool, 1)
	done := make(chan error, 1)

	go func() {
		done <- whileProbed(ctx, slog.New(slog.DiscardHandler), probeServer, func(ctx context.Context) error {
			pool, err := openDatabase(ctx, testConfig(databaseURL, time.Minute), slog.New(slog.DiscardHandler),
				testStartTimeout, focus.Migrations(), blocked)
			if err != nil {
				return err
			}
			defer pool.Close()

			ready.Open(journal.New(pool, journal.Retention{EventMonths: 1, DailyMonths: 13}).Ping)

			started <- pool

			<-ctx.Done()

			return nil
		})
	}()

	waitForMigration(t, databaseURL)

	if got := probeStatus(t, addr, "/healthz"); got != http.StatusOK {
		t.Errorf("/healthz while migrating = %d, want 200", got)
	}

	if got := probeStatus(t, addr, "/readyz"); got != http.StatusServiceUnavailable {
		t.Errorf("/readyz while migrating = %d, want 503", got)
	}

	time.Sleep(3 * testStartTimeout)

	if got := probeStatus(t, addr, "/healthz"); got != http.StatusOK {
		t.Errorf("/healthz after the start timeout = %d, want 200", got)
	}

	b.release(t)

	var pool *pgxpool.Pool

	select {
	case pool = <-started:
	case err := <-done:
		t.Fatalf("whileProbed() = %v before the database was ready", err)
	case <-time.After(30 * time.Second):
		t.Fatal("the database was not ready 30 s after the migration was released")
	}

	var applied int
	if err := pool.QueryRow(t.Context(),
		"SELECT count(*) FROM schema_migration WHERE app = 'journal' AND version = $1", version,
	).Scan(&applied); err != nil {
		t.Fatal(err)
	}

	if applied != 1 {
		t.Errorf("migration %03d recorded %d times, want once", version, applied)
	}

	if got := probeStatus(t, addr, "/readyz"); got != http.StatusOK {
		t.Errorf("/readyz once started = %d, want 200", got)
	}

	cancel()

	if err := <-done; err != nil {
		t.Errorf("whileProbed() = %v", err)
	}
}

func TestOpenDatabase_secondInstanceWaits(t *testing.T) {
	t.Parallel()

	databaseURL := freshDatabase(t)
	blocked, _ := blockedMigration(t)
	b := block(t, databaseURL)

	var logs [2]safeBuffer

	errs := make(chan error, 2)

	for i := range logs {
		log := slog.New(slog.NewTextHandler(&logs[i], nil))

		go func() {
			pool, err := openDatabase(t.Context(), testConfig(databaseURL, time.Minute), log, testStartTimeout, focus.Migrations(), blocked)
			if err == nil {
				pool.Close()
			}

			errs <- err
		}()
	}

	waitForMigration(t, databaseURL)
	time.Sleep(3 * testStartTimeout)
	b.release(t)

	for range logs {
		if err := <-errs; err != nil {
			t.Fatalf("openDatabase() = %v", err)
		}
	}

	var waited int

	for i := range logs {
		out := logs[i].String()
		if strings.Contains(out, "msg=\"waiting for the migration of another instance\" app=journal") && strings.Contains(out, "msg=\"migration lock acquired\" app=journal") {
			waited++

			if strings.Contains(out, "msg=\"migration started\" app=journal") {
				t.Errorf("the instance that waited ran migrations itself:\n%s", out)
			}

			continue
		}

		if !strings.Contains(out, "msg=\"migration finished\" app=journal migration=001_journal.sql seconds=") {
			t.Errorf("the instance that migrated did not log migration 001:\n%s", out)
		}
	}

	if waited != 1 {
		t.Errorf("%d instances waited for the other's migration, want 1:\n%s\n%s", waited, logs[0].String(), logs[1].String())
	}
}

func TestOpenDatabase_migrationTimeout(t *testing.T) {
	t.Parallel()

	databaseURL := freshDatabase(t)
	log := slog.New(slog.DiscardHandler)

	migrated, err := openDatabase(t.Context(), testConfig(databaseURL, time.Minute), log, testStartTimeout, focus.Migrations())
	if err != nil {
		t.Fatal(err)
	}

	migrated.Close()

	blocked, version := blockedMigration(t)
	block(t, databaseURL)

	_, err = openDatabase(t.Context(), testConfig(databaseURL, 2*time.Second), log, testStartTimeout, focus.Migrations(), blocked)
	if err == nil || !strings.Contains(err.Error(), "DATABASE_MIGRATION_TIMEOUT") || !strings.Contains(err.Error(), fmt.Sprintf("%03d_blocked.sql", version)) {
		t.Fatalf("openDatabase() = %v, want the migration timeout naming the blocked migration", err)
	}

	pool, err := journal.Open(t.Context(), databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var latest int
	if err := pool.QueryRow(t.Context(), "SELECT max(version) FROM schema_migration WHERE app = 'journal'").Scan(&latest); err != nil {
		t.Fatal(err)
	}

	if latest != version-1 {
		t.Errorf("journal schema at version %d after the timeout, want %d", latest, version-1)
	}
}
