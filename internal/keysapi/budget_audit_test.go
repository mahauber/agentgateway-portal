package keysapi

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
)

type fakeBudgetAudit struct {
	mu      sync.Mutex
	rows    []budgets.AuditRow
	filters []budgets.AuditFilter
}

func (f *fakeBudgetAudit) List(_ context.Context, filter budgets.AuditFilter) ([]budgets.AuditRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.filters = append(f.filters, filter)

	var out []budgets.AuditRow

	for _, r := range f.rows {
		if r.Gateway == filter.Gateway && (filter.Actor == "" || r.Actor.Name == filter.Actor) {
			out = append(out, r)
		}
	}

	return out, nil
}

func TestAudit_amounts(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	s.create(t, "team-a")

	at := testNow.Add(time.Hour)
	s.budgets.rows = []budgets.AuditRow{
		{
			At: at, Gateway: "default", Kind: budgets.KindAmount, Actor: identity.Actor{Name: "admin2", Subject: "sub-admin2"},
			Descriptor: []string{"cost_center"}, Values: []string{"=CC-1"}, Month: "2026-12", Units: new(int64(5_000_000)),
			PreviousUnits: new(int64(250)), Reason: "finance plan",
		},
		{
			At: at.Add(-2 * time.Hour), Gateway: "default", Kind: budgets.KindAmount, Actor: identity.Actor{Name: "admin1"},
			Descriptor: []string{"tier", "user"}, Values: []string{}, Month: "2027-01", Reason: "no default",
		},
		{At: at, Gateway: "staging", Kind: budgets.KindAmount, Actor: identity.Actor{Name: "admin1"}, Descriptor: []string{"x"}, Month: "2026-12"},
	}

	all := decodeBody[[]map[string]any](t, s.admin(t, http.MethodGet, "/api/v1/audit", "", nil))
	if len(all) < 3 || all[0]["kind"] != "amount" || all[0]["action"] != "amount_set" || all[len(all)-1]["kind"] != "amount" {
		t.Fatalf("audit = %v", all)
	}

	checkAmountRows(t, all)
	checkAmountFilters(t, s)
}

func checkAmountRows(t *testing.T, all []map[string]any) {
	t.Helper()

	budget, ok := all[0]["budget"].(map[string]any)
	if !ok || budget["dimension"] != "cost_center" || budget["amount"] != "50.00" || budget["previous_amount"] != "0.0025" || budget["month"] != "2026-12" {
		t.Fatalf("first row = %v", all[0])
	}

	last, ok := all[len(all)-1]["budget"].(map[string]any)
	if !ok || all[len(all)-1]["action"] != "amount_removed" || last["amount"] != nil || last["dimension"] != "tier/user" {
		t.Fatalf("last row = %v", all[len(all)-1])
	}
}

func checkAmountFilters(t *testing.T, s *server) {
	t.Helper()

	for query, want := range map[string]int{
		"kind=amount":                2,
		"kind=amount&actor=admin2":   1,
		"action=amount_removed":      1,
		"action=amount_set":          1,
		"action=created&kind=amount": 0,
		"key=team&kind=amount":       0,
	} {
		rows := decodeBody[[]map[string]any](t, s.admin(t, http.MethodGet, "/api/v1/audit?"+query, "", nil))
		if len(rows) != want {
			t.Errorf("%s: %d rows, want %d: %v", query, len(rows), want, rows)
		}
	}

	checkKindKey(t, s)
}

func checkKindKey(t *testing.T, s *server) {
	t.Helper()

	keyRows := decodeBody[[]map[string]any](t, s.admin(t, http.MethodGet, "/api/v1/audit?kind=key", "", nil))
	for _, r := range keyRows {
		if r["kind"] != "key" {
			t.Fatalf("kind=key returned %v", r)
		}
	}

	expect(t, "bad kind", s.admin(t, http.MethodGet, "/api/v1/audit?kind=raise", "", nil).Code, http.StatusBadRequest)

	body := s.admin(t, http.MethodGet, "/api/v1/audit.csv?kind=amount", "", nil).Body.String()
	if !strings.Contains(body, ",admin2,amount_set,done,finance plan,,sub-admin2,,1,,amount,cost_center,'=CC-1,2026-12,50.00,0.0025\n") {
		t.Fatalf("csv = %s", body)
	}
}
