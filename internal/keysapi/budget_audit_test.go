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
		if r.Gateway == filter.Gateway && (filter.Actor == "" || r.Actor.Name == filter.Actor) && (filter.Kind == "" || r.Kind == filter.Kind) {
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

	expect(t, "bad kind", s.admin(t, http.MethodGet, "/api/v1/audit?kind=other", "", nil).Code, http.StatusBadRequest)

	body := s.admin(t, http.MethodGet, "/api/v1/audit.csv?kind=amount", "", nil).Body.String()
	if !strings.Contains(body, ",admin2,amount_set,done,finance plan,,sub-admin2,,1,,amount,cost_center,'=CC-1,2026-12,50.00,0.0025,,,,\n") {
		t.Fatalf("csv = %s", body)
	}
}

func TestAudit_requestsAndRaises(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	at := testNow.Add(time.Hour)
	s.budgets.rows = []budgets.AuditRow{
		{
			At: at, Gateway: "default", Kind: budgets.KindRaise, Actor: identity.Actor{Name: "admin1"}, TargetKind: budgets.TargetKey,
			Descriptor: []string{}, Values: []string{"ci-nightly"}, Month: "2026-12", Units: new(int64(300_000)),
			PreviousUnits: new(int64(900_000)), Reason: "release", RequestID: new(int64(4)), RaiseID: new(int64(9)), Result: budgets.ResultDone,
		},
		{
			At: at.Add(-time.Minute), Gateway: "default", Kind: budgets.KindRaise, Actor: identity.Actor{Name: "admin1"}, TargetKind: budgets.TargetKey,
			Descriptor: []string{}, Values: []string{"ci-nightly"}, Month: "2026-12", Units: new(int64(300_000)),
			PreviousUnits: new(int64(900_000)), Reason: "release", RaiseID: new(int64(8)), Result: budgets.ResultFailed, Error: "deadline exceeded",
		},
		{
			At: at.Add(-time.Hour), Gateway: "default", Kind: budgets.KindRequest, Actor: identity.Actor{Name: "alice", Subject: "sub-alice"},
			TargetKind: budgets.TargetBudget, Descriptor: []string{"tier", "user"}, Values: []string{"large", "sub-alice"}, Month: "2026-12",
			Units: new(int64(500_000)), Reason: "deadline", RequestID: new(int64(4)), Result: budgets.ResultDone,
		},
	}

	checkRaiseRows(t, decodeBody[[]map[string]any](t, s.admin(t, http.MethodGet, "/api/v1/audit?kind=raise", "", nil)))

	for query, want := range map[string]int{
		"kind=request":             1,
		"action=budget_requested":  1,
		"action=failed&kind=raise": 1,
		"key=nightly&kind=raise":   2,
		"kind=decline":             0,
	} {
		if rows := decodeBody[[]map[string]any](t, s.admin(t, http.MethodGet, "/api/v1/audit?"+query, "", nil)); len(rows) != want {
			t.Errorf("%s: %d rows, want %d: %v", query, len(rows), want, rows)
		}
	}

	body := s.admin(t, http.MethodGet, "/api/v1/audit.csv?kind=raise", "", nil).Body.String()
	if !strings.Contains(body, ",ci-nightly,,admin1,budget_raised,failed,release,,,,1,,raise,,ci-nightly,2026-12,3.00,9.00,,8,deadline exceeded,\n") {
		t.Fatalf("csv = %s", body)
	}
}

func TestAudit_carryOvers(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	row := budgets.AuditRow{
		At: testNow.Add(time.Hour), Gateway: "default", Kind: budgets.KindCarryOver, Actor: budgets.Portal, TargetKind: budgets.TargetBudget,
		Descriptor: []string{"tier", "user"}, Values: []string{"large", "sub-alice"}, Month: "2026-12", Units: new(int64(400_000)),
		PreviousUnits: new(int64(10_000)), Reason: "used in tier small, counts in tier large too", Result: budgets.ResultDone,
	}
	back := row
	back.At, back.Units, back.Result, back.Error = row.At.Add(-time.Minute), new(int64(-300_000)), budgets.ResultUnknown, "deadline exceeded"
	s.budgets.rows = []budgets.AuditRow{row, back}

	rows := decodeBody[[]map[string]any](t, s.admin(t, http.MethodGet, "/api/v1/audit?kind=carry_over", "", nil))
	if len(rows) != 2 || rows[0]["action"] != "budget_carried_over" || rows[0]["actor"] != "portal" || rows[0]["result"] != "done" ||
		rows[1]["result"] != "unknown" || rows[1]["message"] != "deadline exceeded" {
		t.Fatalf("rows = %v", rows)
	}

	for i, amount := range []string{"4.00", "-3.00"} {
		if b, ok := rows[i]["budget"].(map[string]any); !ok || b["amount"] != amount || b["previous_amount"] != "0.10" || b["target"] != "budget" {
			t.Errorf("budget of row %d = %v, want %s", i, rows[i]["budget"], amount)
		}
	}
}

func checkRaiseRows(t *testing.T, raises []map[string]any) {
	t.Helper()

	if len(raises) != 2 || raises[0]["action"] != "budget_raised" || raises[0]["result"] != "done" || raises[1]["result"] != "failed" ||
		raises[1]["message"] != "deadline exceeded" {
		t.Fatalf("raises = %v", raises)
	}

	budget, ok := raises[0]["budget"].(map[string]any)
	if !ok || budget["key"] != "ci-nightly" || budget["target"] != "key" || budget["amount"] != "3.00" || budget["previous_amount"] != "9.00" ||
		budget["request_id"] != float64(4) || budget["raise_id"] != float64(9) {
		t.Fatalf("raise = %v", raises[0])
	}
}
