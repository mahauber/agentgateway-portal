//go:build integration

package costsapi

import (
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func adminExec(ctx context.Context, t *testing.T, database, sql string) {
	t.Helper()

	conn, err := pgx.Connect(ctx, database)
	if err != nil {
		t.Fatal(err)
	}

	_, err = conn.Exec(ctx, sql)
	if err = errors.Join(err, conn.Close(ctx)); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func seededStore(t *testing.T) (*journal.Store, *pgxpool.Pool) {
	t.Helper()

	database := os.Getenv("TEST_DATABASE_URL")
	if database == "" {
		t.Skip("TEST_DATABASE_URL is not set; run mise run test:db")
	}

	name := "costsapi_test_" + strings.ToLower(rand.Text())
	adminExec(t.Context(), t, database, "CREATE DATABASE "+name)
	t.Cleanup(func() { adminExec(context.Background(), t, database, "DROP DATABASE "+name+" WITH (FORCE)") })

	u, err := url.Parse(database)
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

	store := journal.New(pool, journal.Retention{EventMonths: 13, DailyMonths: 13})
	if _, err := store.Maintain(t.Context(), time.Date(2026, time.November, 20, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}

	if _, err := store.Write(t.Context(), []journal.Entry{{
		OccurredAt: time.Date(2026, time.November, 2, 10, 0, 0, 0, time.UTC), RequestID: "k1", CallerKind: usage.VirtualKey,
		CallerID: "team-a", CostCenter: "CC-1001", Model: "medium", RealModel: "claude-sonnet", InputTokens: 12000,
		OutputTokens: 800, CacheRead: 10000, CacheWrite: 1500, CostEUR: "0.0342", HTTPStatus: 200, Client: "openai",
		Split: journal.Split{Input: "0.0135", Output: "0.016", CacheRead: "0.003", CacheWrite: "0.0017"},
	}}); err != nil {
		t.Fatal(err)
	}

	return store, pool
}

func TestRoutes_endToEnd(t *testing.T) {
	t.Parallel()

	store, pool := seededStore(t)

	exporter, err := focus.New(pool, focus.Options{})
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	New(store, exporter, journal.NewMetrics(), slog.New(slog.DiscardHandler)).Register(mux)

	w := get(t, mux, "/api/v1/costs/summary?from=2026-11-01&to=2026-11-30", admin)

	var s map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil || w.Code != http.StatusOK {
		t.Fatalf("summary = %d %s", w.Code, w.Body.String())
	}

	if s["cost"] != "0.0342" || s["rows"] != float64(4) || s["journal_start"] != "2026-11-02T00:00:00Z" {
		t.Errorf("summary = %v", s)
	}

	if losses, ok := s["price_losses"].([]any); !ok || len(losses) != 0 {
		t.Errorf("price_losses = %#v, want an empty list", s["price_losses"])
	}

	for _, tt := range []struct {
		query        string
		expectedLast string
	}{
		{query: "", expectedLast: "SubAccountType"},
		{query: "&version=1.5", expectedLast: "SubAccountType"},
		{query: "&version=1.4", expectedLast: "Tags"},
	} {
		checkExport(t, mux, tt.query, tt.expectedLast)
	}

	checkPreview(t, mux)
}

func checkPreview(t *testing.T, mux *http.ServeMux) {
	t.Helper()

	w := get(t, mux, "/api/v1/focus/preview?from=2026-11-01&to=2026-11-30&limit=3", admin)

	var out struct {
		Version string `json:"version"`
		Rows    []struct {
			BilledCost      string            `json:"BilledCost"`
			BillingCurrency string            `json:"BillingCurrency"`
			PrincipalID     string            `json:"PrincipalId"`
			SubAccountID    string            `json:"SubAccountId"`
			SubAccountName  string            `json:"SubAccountName"`
			SubAccountType  string            `json:"SubAccountType"`
			Tags            map[string]string `json:"Tags"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
		t.Fatalf("preview = %d %s: %v", w.Code, w.Body.String(), err)
	}

	var costs []string
	for _, r := range out.Rows {
		costs = append(costs, r.BilledCost)

		if r.BillingCurrency != "EUR" || r.PrincipalID != "virtual_key:team-a" || r.Tags["agentgateway/caller"] != "team-a" ||
			r.SubAccountID != "default" || r.SubAccountName != "default" || r.SubAccountType != "Gateway" {
			t.Errorf("preview row %+v", r)
		}
	}

	if expected := []string{"0.0135", "0.003", "0.0017"}; out.Version != "1.5" || !slices.Equal(costs, expected) {
		t.Errorf("preview %s: BilledCost %q, want %q", out.Version, costs, expected)
	}
}

func checkExport(t *testing.T, mux *http.ServeMux, query, expectedLast string) {
	t.Helper()

	w := get(t, mux, "/api/v1/focus?from=2026-11-01&to=2026-11-30"+query, admin)

	records, err := csv.NewReader(w.Body).ReadAll()
	if err != nil || w.Code != http.StatusOK || len(records) != 5 {
		t.Fatalf("focus%s = %d, %d records, %v", query, w.Code, len(records), err)
	}

	if last := records[0][len(records[0])-1]; last != expectedLast {
		t.Errorf("focus%s: last column %s, want %s", query, last, expectedLast)
	}

	var costs []string
	for _, r := range records[1:] {
		costs = append(costs, r[0])
	}

	if expected := []string{"0.0135", "0.003", "0.0017", "0.016"}; !slices.Equal(costs, expected) {
		t.Errorf("focus%s: BilledCost %q, want %q", query, costs, expected)
	}
}
