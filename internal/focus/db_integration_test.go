//go:build integration

package focus

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

var update = flag.Bool("update", false, "write the golden files")

var fixtureNow = time.Date(2026, time.November, 20, 12, 0, 0, 0, time.UTC)

func adminExec(t *testing.T, admin, sql string) {
	t.Helper()

	ctx := t.Context()
	if strings.HasPrefix(sql, "DROP") {
		ctx = context.WithoutCancel(ctx)
	}

	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}

	_, err = conn.Exec(ctx, sql)
	if err = errors.Join(err, conn.Close(ctx)); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func openFocus(t *testing.T) *pgxpool.Pool {
	t.Helper()

	admin := os.Getenv("TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("TEST_DATABASE_URL is not set; run mise run test:db")
	}

	name := "focus_test_" + strings.ToLower(rand.Text())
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

	if err := journal.Migrate(t.Context(), pool, slog.New(slog.DiscardHandler), Migrations()); err != nil {
		t.Fatal(err)
	}

	j := journal.New(pool, journal.Retention{EventMonths: 13, DailyMonths: 13})
	if _, err := j.Maintain(t.Context(), fixtureNow); err != nil {
		t.Fatal(err)
	}

	if _, err := j.Write(t.Context(), fixtureEntries()); err != nil {
		t.Fatal(err)
	}

	return pool
}

func fixtureEntries() []journal.Entry {
	at := func(day, hour int) time.Time { return time.Date(2026, time.November, day, hour, 0, 0, 0, time.UTC) }
	entry := func(at time.Time, id string, kind usage.CallerKind, caller, cc, model, realModel, client, cost string, in, out, read, write int64, split journal.Split) journal.Entry {
		return journal.Entry{
			OccurredAt: at, RequestID: id, CallerKind: kind, CallerID: caller, CostCenter: cc, Model: model,
			RealModel: realModel, InputTokens: in, OutputTokens: out, CacheRead: read, CacheWrite: write,
			CostEUR: cost, HTTPStatus: 200, Client: client, Split: split,
		}
	}

	free := entry(at(3, 12), "k3", usage.VirtualKey, "team-a", "CC-1001", "free", "free-model", "openai", "0", 40, 4, 0, 0,
		journal.Split{Input: "0", Output: "0", CacheRead: "0", CacheWrite: "0"})
	free.Unpriced = true
	staging := entry(at(4, 7), "s1", usage.Machine, "eval-runner", "", "low", "spark-base", "unknown", "0.0004", 50, 0, 0, 0, journal.Split{})
	staging.Gateway = "staging"

	return []journal.Entry{
		free,
		staging,
		entry(at(2, 8), "a1", usage.Agent, "it-helpdesk", "", "spark-base", "spark-base", "agent", "0.0020460", 1834, 212, 0, 0,
			journal.Split{Input: "0.0005460", Output: "0.0015000", CacheRead: "0", CacheWrite: "0"}),
		entry(at(2, 9), "a2", usage.Agent, "it-helpdesk", "", "spark-base", "spark-base", "agent", "0.0011", 900, 100, 0, 0, journal.Split{}),
		entry(at(2, 10), "k1", usage.VirtualKey, "team-a", "CC-1001", "medium", "claude-sonnet", "openai", "0.0342", 12000, 800, 10000, 1500,
			journal.Split{Input: "0.0135", Output: "0.016", CacheRead: "0.003", CacheWrite: "0.0017"}),
		entry(at(3, 23), "p1", usage.Person, "6f1c2b9e", "4711", "low", "spark-base", "claude-cli", "0.000000000000000000000000000001", 10, 0, 0, 0, journal.Split{}),
		entry(at(3, 23), "m1", usage.Machine, "batch-job", "4711", "bge-m3", "bge-m3", "unknown", "0.0000005", 7, 0, 0, 0, journal.Split{}),
		entry(at(30, 23), "k2", usage.VirtualKey, "=cmd|' /C calc'!A0", "+CC", "@model", "-real", "openai", "1.5", 100, 10, 120, 0,
			journal.Split{Input: "1.2", Output: "0.2", CacheRead: "0.1", CacheWrite: "0"}),
	}
}
