package usageapi

import (
	"context"
	"encoding/csv"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

type fakeJournal struct {
	mu      sync.Mutex
	ranking journal.Ranking
	person  journal.Ranking
	err     error
	queries []journal.RankQuery
}

func (f *fakeJournal) Rank(_ context.Context, q journal.RankQuery) (journal.Ranking, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.queries = append(f.queries, q)

	if q.By == journal.ByPerson && q.Caller != "" && q.Limit == 1 {
		return f.person, f.err
	}

	r := f.ranking
	if r.Cost == "" {
		r.Cost = "0"
	}

	if q.Limit > 0 && len(r.Rows) > q.Limit {
		r.Rows = r.Rows[:q.Limit]
	}

	return r, f.err
}

func (f *fakeJournal) last() journal.RankQuery {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.queries[len(f.queries)-1]
}

type fakeKeys struct {
	list   []keys.Key
	err    error
	owners bool
}

func (f *fakeKeys) List(context.Context) ([]keys.Key, error) {
	return f.list, f.err
}

func (f *fakeKeys) WithOwners(_ context.Context, list []keys.Key) error {
	f.owners = true

	for i := range list {
		if list[i].Owner.IsZero() {
			list[i].Owner = identity.Contact{Kind: identity.ContactSubject, Subject: "sub-creator"}
		}
	}

	return nil
}

var (
	testNow  = time.Date(2026, time.December, 14, 9, 30, 0, 0, time.UTC)
	admin    = &identity.Actor{Name: "admin1", Admin: true, Issuer: "https://id.example"}
	employee = &identity.Actor{Name: "employee1"}
)

func key(name string, budget money.Units, owner identity.Contact) keys.Key {
	k := keys.Key{Name: name}
	k.MonthlyBudget, k.Owner = budget, owner

	return k
}

func newMux(j *fakeJournal, gateways ...Gateway) *http.ServeMux {
	mux := http.NewServeMux()
	a := New(j, gateways, nil, slog.New(slog.DiscardHandler))
	a.now = func() time.Time { return testNow }
	a.Register(mux)

	return mux
}

func get(t *testing.T, h http.Handler, path string, actor *identity.Actor) *httptest.ResponseRecorder {
	t.Helper()

	ctx := t.Context()
	if actor != nil {
		ctx = identity.WithActor(ctx, *actor)
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))

	return w
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()

	var e errorJSON
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("body %q is not an error: %v", w.Body.String(), err)
	}

	return e.Error.Code
}

func people() journal.Ranking {
	return journal.Ranking{
		Count: 3, Cost: "3.250004", Tokens: 440, Requests: 4,
		Rows: []journal.RankRow{
			{
				ID: "sub-ada", Name: "Ada Testperson", Cost: "2.000004", Tokens: 220, Requests: 2, PreviousCost: "1",
				TopModel: "high", LastCall: time.Date(2026, time.December, 3, 10, 0, 0, 0, time.UTC),
			},
			{ID: "sub-bob", Cost: "1", Tokens: 110, Requests: 1, PreviousCost: "3", TopModel: "low"},
			{ID: "=sub-cy", Cost: "0.25", Tokens: 110, Requests: 1, PreviousCost: "0", TopModel: "high"},
		},
	}
}

func TestUsage_authorization(t *testing.T) {
	t.Parallel()

	for _, path := range []string{"/api/v1/usage", "/api/v1/usage.csv"} {
		for _, tt := range []struct {
			name     string
			actor    *identity.Actor
			expected int
			code     string
		}{
			{name: "anonymous", expected: http.StatusUnauthorized, code: "unauthenticated"},
			{name: "non-admin", actor: employee, expected: http.StatusForbidden, code: "forbidden"},
			{name: "admin", actor: admin, expected: http.StatusOK},
		} {
			t.Run(path+" "+tt.name, func(t *testing.T) {
				t.Parallel()

				j := &fakeJournal{ranking: people()}
				w := get(t, newMux(j), path, tt.actor)

				if w.Code != tt.expected {
					t.Fatalf("status = %d, want %d", w.Code, tt.expected)
				}

				if tt.code != "" {
					if got := errorCode(t, w); got != tt.code {
						t.Errorf("code = %q, want %q", got, tt.code)
					}

					if len(j.queries) != 0 {
						t.Error("the journal was read for a refused request")
					}
				}
			})
		}
	}
}

func TestUsage_page(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{ranking: people()}
	w := get(t, newMux(j), "/api/v1/usage?limit=2", admin)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}

	want := `{"by":"person","from":"2026-12","next_cursor":"eyJ2IjoiMSIsImkiOiJzdWItYm9iIiwiZyI6IiJ9","previous_from":"2026-11",` +
		`"previous_to":"2026-11","rows":[{"budget":null,"budgets":[],"cost":"2.00",` +
		`"gateway":null,"id":"sub-ada","last_call":"2026-12-03T10:00:00Z","name":"Ada Testperson","previous_cost":"1.00",` +
		`"requests":2,"tokens":220,"top_model":"high"},{"budget":null,"budgets":[],"cost":"1.00","gateway":null,"id":"sub-bob",` +
		`"last_call":null,"name":null,"previous_cost":"3.00","requests":1,"tokens":110,"top_model":"low"}],` +
		`"organisation":[],"budgets":[],"shared_budgets":[],"budgets_unavailable":false,"to":"2026-12","total":{"cost":"3.25","requests":4,"rows":3,"tokens":440}}`

	var got, expected any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}

	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(got, expected) {
		t.Errorf("body\n got %s\nwant %s", w.Body, want)
	}

	q := j.last()
	if q.By != journal.ByPerson || q.Limit != 3 || q.Order != journal.MeasureCost || q.Ascending ||
		!q.From.Equal(time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)) || !q.To.Equal(q.From) {
		t.Errorf("query = %+v, want people of December by cost, one row more than the page", q)
	}
}

func TestUsage_cursor(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{ranking: people()}

	w := get(t, newMux(j), "/api/v1/usage?limit=2&cursor=eyJ2IjoiMSIsImkiOiJzdWItYm9iIiwiZyI6IiJ9", admin)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}

	if got := j.last().After; got == nil || *got != (journal.RankPosition{Value: "1", ID: "sub-bob"}) {
		t.Errorf("After = %+v, want the position of sub-bob", got)
	}
}

func TestUsage_query(t *testing.T) {
	t.Parallel()

	dec := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		path     string
		expected journal.RankQuery
	}{
		{
			name:     "defaults",
			path:     "",
			expected: journal.RankQuery{By: journal.ByPerson, From: dec, To: dec, Order: journal.MeasureCost, Limit: 51},
		},
		{
			name: "every filter",
			path: "by=model&from=2026-01&to=2026-12&gateway=remote&cost_center=CC-1&caller_kind=virtual_key&caller=team-a" +
				"&q=%20gpt%20&sort=tokens&dir=asc&limit=10",
			expected: journal.RankQuery{
				By: journal.ByModel, From: dec.AddDate(0, -11, 0), To: dec, Gateway: "remote", CostCenter: "CC-1",
				HasCostCenter: true, CallerKind: usage.VirtualKey, Caller: "team-a", Search: "gpt", Order: journal.MeasureTokens,
				Ascending: true, Limit: 11,
			},
		},
		{
			name: "without a cost centre",
			path: "by=cost_center&from=2026-11&to=2026-11&without_cost_center=true&sort=requests",
			expected: journal.RankQuery{
				By: journal.ByCostCenter, From: dec.AddDate(0, -1, 0), To: dec.AddDate(0, -1, 0), HasCostCenter: true,
				Order: journal.MeasureRequests, Limit: 51,
			},
		},
		{
			name:     "machines",
			path:     "by=machine&q=exporter",
			expected: journal.RankQuery{By: journal.ByMachine, From: dec, To: dec, Search: "exporter", Order: journal.MeasureCost, Limit: 51},
		},
		{
			name:     "agents and keys",
			path:     "by=agent",
			expected: journal.RankQuery{By: journal.ByAgent, From: dec, To: dec, Order: journal.MeasureCost, Limit: 51},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			j := &fakeJournal{}
			w := get(t, newMux(j), "/api/v1/usage?"+tt.path, admin)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", w.Code, w.Body)
			}

			if got := j.last(); !reflect.DeepEqual(got, tt.expected) {
				t.Errorf("query\n got %+v\nwant %+v", got, tt.expected)
			}
		})
	}
}

func TestUsage_invalid(t *testing.T) {
	t.Parallel()

	for _, path := range []string{
		"by=caller",
		"from=2026-13",
		"to=December",
		"from=2026-12&to=2026-11",
		"from=2025-11&to=2026-12",
		"gateway=Remote",
		"cost_center=CC-1&without_cost_center=true",
		"without_cost_center=yes",
		"caller_kind=robot",
		"caller=" + strings.Repeat("a", 256),
		"sort=name",
		"dir=up",
		"limit=0",
		"limit=201",
		"cursor=x",
		"cursor=eyJ2IjoiYWJjIiwiaSI6IngiLCJnIjoiIn0",
	} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()

			j := &fakeJournal{}
			w := get(t, newMux(j), "/api/v1/usage?"+path, admin)

			if w.Code != http.StatusBadRequest || errorCode(t, w) != "invalid_request" {
				t.Errorf("status = %d, body %s; want 400 invalid_request", w.Code, w.Body)
			}
		})
	}

	j := &fakeJournal{}
	if w := get(t, newMux(j), "/api/v1/usage?from=2025-12&to=2026-12", admin); w.Code != http.StatusOK {
		t.Errorf("13 months: status = %d, want 200", w.Code)
	}
}

func TestUsage_journalDown(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{err: errors.New("connection refused")}

	for _, path := range []string{"/api/v1/usage", "/api/v1/usage.csv"} {
		w := get(t, newMux(j), path, admin)
		if w.Code != http.StatusServiceUnavailable || errorCode(t, w) != "unavailable" {
			t.Errorf("%s: status = %d, body %s; want 503 unavailable", path, w.Code, w.Body)
		}
	}
}

func keyRanking() journal.Ranking {
	return journal.Ranking{
		Count: 3, Cost: "6.5", Tokens: 330, Requests: 3,
		Rows: []journal.RankRow{
			{ID: "team-a", Gateway: "default", Cost: "4", Tokens: 110, Requests: 1, PreviousCost: "0", TopModel: "low"},
			{ID: "team-a", Gateway: "remote", Cost: "2", Tokens: 110, Requests: 1, PreviousCost: "0", TopModel: "low"},
			{ID: "gone", Gateway: "default", Cost: "0.5", Tokens: 110, Requests: 1, PreviousCost: "0", TopModel: "low"},
		},
	}
}

func TestUsage_keyBudgets(t *testing.T) {
	t.Parallel()

	local := &fakeKeys{list: []keys.Key{key("team-a", 5*money.PerUnit, identity.Contact{})}}
	remote := &fakeKeys{list: []keys.Key{key("team-a", 0, identity.Contact{})}}
	j := &fakeJournal{ranking: keyRanking()}
	mux := newMux(j, Gateway{Name: "default", Keys: local}, Gateway{Name: "remote", Keys: remote})

	var page pageJSON

	w := get(t, mux, "/api/v1/usage?by=key", admin)
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatalf("status %d, body %s: %v", w.Code, w.Body, err)
	}

	budgets := make([]*budgetJSON, len(page.Rows))
	for i, r := range page.Rows {
		budgets[i] = r.Budget
	}

	want := []*budgetJSON{{Used: 4 * money.PerUnit, Limit: 5 * money.PerUnit, Percent: 80}, nil, nil}
	if !reflect.DeepEqual(budgets, want) {
		t.Errorf("budgets = %v, want 80 %% of team-a on default only", budgets)
	}

	if *page.Rows[1].Gateway != "remote" {
		t.Errorf("gateway of the second row = %q", *page.Rows[1].Gateway)
	}

	if local.owners {
		t.Error("owners were read without a person")
	}

	w = get(t, mux, "/api/v1/usage?by=key&from=2026-11", admin)
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}

	if page.Rows[0].Budget != nil {
		t.Errorf("a range of two months has a budget %+v, want none", page.Rows[0].Budget)
	}

	down := newMux(j, Gateway{Name: "default", Keys: &fakeKeys{err: errors.New("forbidden")}})
	if w := get(t, down, "/api/v1/usage?by=key", admin); w.Code != http.StatusOK {
		t.Errorf("keys unavailable: status = %d, want 200 without budgets", w.Code)
	}
}

func TestUsage_keysOfAPerson(t *testing.T) {
	t.Parallel()

	local := &fakeKeys{list: []keys.Key{
		key("by-subject", 0, identity.Contact{Kind: identity.ContactSubject, Subject: "sub-ada", Issuer: "https://id.example"}),
		key("by-email", 0, identity.Contact{Kind: identity.ContactPerson, Email: "Ada@Example.org"}),
		key("bound-elsewhere", 0, identity.Contact{
			Kind: identity.ContactPerson, Email: "ada@example.org", Subject: "portal-sub-ada", Issuer: "https://id.example", BoundAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		}),
		key("ambiguous", 0, identity.Contact{Kind: identity.ContactPerson, Email: "ada@example.org", AmbiguousSince: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}),
		key("bound-bob", 0, identity.Contact{Kind: identity.ContactPerson, Email: "bob@example.org", Subject: "sub-ada", Issuer: "https://id.example"}),
		key("group", 0, identity.Contact{Kind: identity.ContactGroup, Group: "ada@example.org"}),
		key("other-issuer", 0, identity.Contact{Kind: identity.ContactSubject, Subject: "sub-ada", Issuer: "https://other.example"}),
		key("other", 0, identity.Contact{Kind: identity.ContactSubject, Subject: "sub-bob"}),
		key("created", 0, identity.Contact{}),
	}}
	remote := &fakeKeys{list: []keys.Key{key("remote-ada", 0, identity.Contact{Kind: identity.ContactSubject, Subject: "sub-ada", Issuer: "https://id.example"})}}
	j := &fakeJournal{
		ranking: keyRanking(),
		person:  journal.Ranking{Rows: []journal.RankRow{{ID: "sub-ada", Name: "ada@example.org"}}},
	}

	w := get(t, newMux(j, Gateway{Name: "default", Keys: local}, Gateway{Name: "remote", Keys: remote}),
		"/api/v1/usage?by=key&caller_kind=person&caller=sub-ada", admin)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}

	q := j.last()
	if q.CallerKind != "" || q.Caller != "" || !q.OnlyKeys {
		t.Errorf("query = %+v, want the person's keys instead of the person as caller", q)
	}

	got := map[journal.KeyRef]bool{}
	for _, k := range q.Keys {
		got[k] = true
	}

	want := map[journal.KeyRef]bool{
		{Gateway: "default", Name: "by-subject"}: true, {Gateway: "default", Name: "by-email"}: true,
		{Gateway: "default", Name: "bound-elsewhere"}: true, {Gateway: "default", Name: "ambiguous"}: true,
		{Gateway: "remote", Name: "remote-ada"}: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("keys = %v, want those owned by subject, and every person owner by e-mail, bound or not", got)
	}

	if !local.owners || !remote.owners {
		t.Error("the owners of keys from before owners were not read")
	}
}

func TestUsage_keysOfAPersonUnavailable(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{ranking: keyRanking()}

	down := newMux(j, Gateway{Name: "default", Keys: &fakeKeys{err: errors.New("forbidden")}})
	if w := get(t, down, "/api/v1/usage?by=key&caller_kind=person&caller=sub-ada", admin); w.Code != http.StatusServiceUnavailable {
		t.Errorf("keys unavailable: status = %d, want 503", w.Code)
	}

	w := get(t, newMux(j), "/api/v1/usage?by=model&caller_kind=person&caller=sub-ada", admin)
	if q := j.last(); w.Code != http.StatusOK || q.CallerKind != usage.Person || q.Caller != "sub-ada" || q.OnlyKeys {
		t.Errorf("models of a person: status %d, query %+v", w.Code, q)
	}
}

func TestUsage_csv(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{ranking: people()}
	w := get(t, newMux(j), "/api/v1/usage.csv?limit=1&cursor=x&from=2026-11", admin)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}

	if got := w.Header().Get("Content-Disposition"); got != `attachment; filename="usage-person-2026-11-2026-12.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}

	if q := j.last(); q.Limit != 0 || q.After != nil {
		t.Errorf("query = %+v, want every row", q)
	}

	lines, err := csv.NewReader(w.Body).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	want := [][]string{
		{"person", "gateway", "name", "cost", "tokens", "requests", "previous_cost", "top_model", "last_call", "budget_used", "budget_limit", "budget_percent"},
		{"sub-ada", "", "Ada Testperson", "2.00", "220", "2", "1.00", "high", "2026-12-03T10:00:00Z", "", "", ""},
		{"sub-bob", "", "", "1.00", "110", "1", "3.00", "low", "", "", "", ""},
		{"'=sub-cy", "", "", "0.25", "110", "1", "0.00", "high", "", "", "", ""},
	}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("CSV\n got %q\nwant %q", lines, want)
	}
}
