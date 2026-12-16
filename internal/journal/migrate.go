package journal

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	migrationTable       = "schema_migration"
	migrationApp         = "journal"
	migrationLock  int64 = 0x706f7274616c01
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

var migrationName = regexp.MustCompile(`^(\d{3})_[a-z0-9_]+\.sql$`)

type migration struct {
	name  string
	files fs.FS
}

// Migrations returns the embedded migrations of the journal.
func Migrations() fs.FS {
	sub, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err)
	}

	return sub
}

// Migrate applies the journal's migrations and then those in more that the database lacks, in
// order and each in its own transaction, and records each in the table schema_migration under the
// app journal, as the journal of the platform it came from does. The numbers of all migrations
// together must run from 001 without gaps. Every binary that migrates one database must pass the
// same more. A session advisory lock makes replicas that start at once wait for each other, so
// every migration runs exactly once; the wait counts against ctx. It logs to log when it waits for
// that lock and when each migration starts and ends, with its duration.
func Migrate(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger, more ...fs.FS) error {
	list, err := checkMigrations(append([]fs.FS{Migrations()}, more...)...)
	if err != nil {
		return err
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("journal: acquire: %w", err)
	}
	defer conn.Release()

	if err := LockMigrations(ctx, conn.Conn(), migrationLock, migrationApp, log); err != nil {
		return fmt.Errorf("journal: migration lock: %w", err)
	}

	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", migrationLock)
	}()

	return apply(ctx, conn.Conn(), list, log)
}

// LockMigrations takes the session advisory lock key on conn for the migrations of app. When
// another session holds it, it logs that it waits for the migration of another instance and waits
// until the lock is free or ctx ends.
func LockMigrations(ctx context.Context, conn *pgx.Conn, key int64, app string, log *slog.Logger) error {
	var locked bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&locked); err != nil || locked {
		return err
	}

	began := time.Now()

	log.InfoContext(ctx, "waiting for the migration of another instance", "app", app)

	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", key); err != nil {
		return err
	}

	log.InfoContext(ctx, "migration lock acquired", "app", app, "waited_seconds", Seconds(time.Since(began)))

	return nil
}

// Seconds returns d in seconds, rounded to tenths, as the migration logs show it.
func Seconds(d time.Duration) float64 {
	return math.Round(d.Seconds()*10) / 10
}

func apply(ctx context.Context, conn *pgx.Conn, list []migration, log *slog.Logger) error {
	table := pgx.Identifier{migrationTable}.Sanitize()

	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+table+` (
		app text NOT NULL,
		version integer NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT now(),
		PRIMARY KEY (app, version)
	)`); err != nil {
		return fmt.Errorf("journal: migration table: %w", err)
	}

	var version int
	if err := conn.QueryRow(ctx,
		"SELECT coalesce(max(version), 0) FROM "+table+" WHERE app = $1", migrationApp,
	).Scan(&version); err != nil {
		return fmt.Errorf("journal: migration version: %w", err)
	}

	if version > len(list) {
		return fmt.Errorf("journal: schema is at version %d, newer than the %d migrations of this binary",
			version, len(list))
	}

	for i, m := range list[version:] {
		body, err := fs.ReadFile(m.files, m.name)
		if err != nil {
			return fmt.Errorf("journal: read %s: %w", m.name, err)
		}

		began := time.Now()

		log.InfoContext(ctx, "migration started", "app", migrationApp, "migration", m.name)

		if err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(body)); err != nil {
				return err
			}

			_, err := tx.Exec(ctx, "INSERT INTO "+table+" (app, version) VALUES ($1, $2)", migrationApp, version+i+1)

			return err
		}); err != nil {
			return fmt.Errorf("journal: migration %s failed after %.1f s: %w", m.name, Seconds(time.Since(began)), err)
		}

		log.InfoContext(ctx, "migration finished", "app", migrationApp, "migration", m.name, "seconds", Seconds(time.Since(began)))
	}

	return nil
}

func checkMigrations(sets ...fs.FS) ([]migration, error) {
	var list []migration

	for _, files := range sets {
		names, err := fs.Glob(files, "*.sql")
		if err != nil {
			return nil, fmt.Errorf("journal: list migrations: %w", err)
		}

		for _, name := range names {
			list = append(list, migration{name: name, files: files})
		}
	}

	if len(list) == 0 {
		return nil, errors.New("journal: no migrations")
	}

	slices.SortStableFunc(list, func(a, b migration) int { return strings.Compare(a.name, b.name) })

	for i, m := range list {
		match := migrationName.FindStringSubmatch(m.name)
		if match == nil {
			return nil, fmt.Errorf("journal: migration %s: name must look like 001_name.sql", m.name)
		}

		if n, _ := strconv.Atoi(match[1]); n != i+1 {
			return nil, fmt.Errorf("journal: migration %s: expected number %03d", m.name, i+1)
		}
	}

	return list, nil
}
