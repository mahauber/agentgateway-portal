package auth

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/journal"
)

const (
	migrationApp        = "auth"
	migrationLock int64 = 0x706f7274616c10
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

var migrationName = regexp.MustCompile(`^(\d{3})_[a-z0-9_]+\.sql$`)

// Migrate applies the session migrations the database lacks, each in its own transaction, and
// records them in the table schema_migration under the app auth, numbered on their own. Run it
// after journal.Migrate, which creates that table. A session advisory lock makes replicas that
// start at once wait for each other; the wait counts against ctx. It logs to log as
// journal.Migrate does.
func Migrate(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger) error {
	names, err := fs.Glob(migrationFiles, "migrations/*.sql")
	if err != nil {
		return fmt.Errorf("auth: list migrations: %w", err)
	}

	slices.Sort(names)

	for i, name := range names {
		m := migrationName.FindStringSubmatch(name[len("migrations/"):])
		if m == nil {
			return fmt.Errorf("auth: migration %s: name must look like 001_name.sql", name)
		}

		if n, _ := strconv.Atoi(m[1]); n != i+1 {
			return fmt.Errorf("auth: migration %s: expected number %03d", name, i+1)
		}
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("auth: acquire: %w", err)
	}
	defer conn.Release()

	if err := journal.LockMigrations(ctx, conn.Conn(), migrationLock, migrationApp, log); err != nil {
		return fmt.Errorf("auth: migration lock: %w", err)
	}

	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", migrationLock)
	}()

	var version int
	if err := conn.QueryRow(ctx,
		"SELECT coalesce(max(version), 0) FROM schema_migration WHERE app = $1", migrationApp,
	).Scan(&version); err != nil {
		return fmt.Errorf("auth: migration version: %w", err)
	}

	if version > len(names) {
		return fmt.Errorf("auth: schema is at version %d, newer than the %d migrations of this binary", version, len(names))
	}

	for i, name := range names[version:] {
		body, err := migrationFiles.ReadFile(name)
		if err != nil {
			return fmt.Errorf("auth: read %s: %w", name, err)
		}

		file := path.Base(name)
		began := time.Now()

		log.InfoContext(ctx, "migration started", "app", migrationApp, "migration", file)

		if err := pgx.BeginFunc(ctx, conn.Conn(), func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, string(body)); err != nil {
				return err
			}

			_, err := tx.Exec(ctx, "INSERT INTO schema_migration (app, version) VALUES ($1, $2)", migrationApp, version+i+1)

			return err
		}); err != nil {
			return fmt.Errorf("auth: migration %s failed after %.1f s: %w", name, journal.Seconds(time.Since(began)), err)
		}

		log.InfoContext(ctx, "migration finished", "app", migrationApp, "migration", file, "seconds", journal.Seconds(time.Since(began)))
	}

	return nil
}
