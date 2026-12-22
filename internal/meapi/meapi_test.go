package meapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/budget"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const issuer = "https://id.example"

var (
	now      = time.Date(2026, time.December, 16, 10, 0, 0, 0, time.UTC)
	december = time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

	employee1 = identity.Actor{
		Name: "employee1", Subject: "9c4e1f20-employee1", Issuer: issuer, Email: "employee1@example.org",
		Groups: []string{"employee", "team-search@example.org"}, Person: "oid-employee1",
	}
	employee2 = identity.Actor{Name: "employee2", Subject: "1a2b3c4d-employee2", Issuer: issuer, Email: "employee2@example.org", Person: "oid-employee2"}
	admin1    = identity.Actor{Name: "admin1", Subject: "0b6f3c1e-admin1", Issuer: issuer, Email: "admin1@example.org", Admin: true, Person: "oid-admin1"}
)

type monthCall struct {
	kind   usage.CallerKind
	caller string
	month  time.Time
}

type totalsCall struct {
	gateway string
	kind    usage.CallerKind
	callers []string
}

type fakeJournal struct {
	mu        sync.Mutex
	months    []monthCall
	totals    []totalsCall
	byCaller  map[string]usage.Month
	keyTotals map[string]map[string]usage.Total
	monthErr  error
	totalsErr error
}

func (f *fakeJournal) CallerMonth(_ context.Context, kind usage.CallerKind, caller string, month time.Time) (usage.Month, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.months = append(f.months, monthCall{kind, caller, month})

	return f.byCaller[caller], f.monthErr
}

func (f *fakeJournal) TotalsOf(_ context.Context, gateway string, kind usage.CallerKind, callers []string, _ time.Time) (map[string]usage.Total, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.totals = append(f.totals, totalsCall{gateway, kind, slices.Clone(callers)})

	if f.totalsErr != nil {
		return nil, f.totalsErr
	}

	out := map[string]usage.Total{}

	for _, c := range callers {
		if t, ok := f.keyTotals[gateway][c]; ok {
			out[c] = t
		}
	}

	return out, nil
}

type fakeKeys struct {
	Keys

	list     []keys.Key
	creators map[string]identity.Contact
	err      error
}

func (f fakeKeys) Bounds() keys.Bounds {
	return keys.Bounds{RotationOverlaps: []time.Duration{0, 24 * time.Hour}, AlertChannels: []string{"team"}}
}

func (f fakeKeys) List(context.Context) ([]keys.Key, error) {
	return slices.Clone(f.list), f.err
}

func (f fakeKeys) WithOwners(_ context.Context, list []keys.Key) error {
	for i := range list {
		if list[i].Managed && list[i].Owner.IsZero() {
			list[i].Owner = f.creators[list[i].Name]
		}
	}

	return nil
}

func newAPI(j Journal, gateways ...Gateway) *http.ServeMux {
	a := New(j, gateways, nil, slog.New(slog.DiscardHandler))
	a.now = func() time.Time { return now }

	mux := http.NewServeMux()
	a.Register(mux)

	return mux
}

func get(t *testing.T, mux http.Handler, target string, actor *identity.Actor) *httptest.ResponseRecorder {
	t.Helper()

	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	if actor != nil {
		r = r.WithContext(identity.WithActor(r.Context(), *actor))
	}

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)

	return w
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()

	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}

	return v
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()

	return decode[errorJSON](t, w).Error.Code
}

func TestRoutes_signedInOnly(t *testing.T) {
	t.Parallel()

	mux := newAPI(&fakeJournal{}, Gateway{Name: "default", Keys: fakeKeys{}})
	cases := []struct {
		name  string
		actor *identity.Actor
	}{
		{name: "anonymous"},
		{name: "no name", actor: &identity.Actor{Subject: "9c4e1f20-employee1", Issuer: issuer}},
		{name: "no subject", actor: &identity.Actor{Name: "employee1", Issuer: issuer}},
	}

	for _, path := range []string{"/api/v1/me/usage", "/api/v1/me/keys"} {
		for _, c := range cases {
			w := get(t, mux, path, c.actor)
			if w.Code != http.StatusUnauthorized || errorCode(t, w) != "unauthenticated" {
				t.Errorf("%s %s = %d %s, want 401 unauthenticated", path, c.name, w.Code, w.Body)
			}
		}

		for _, a := range []identity.Actor{employee1, admin1} {
			w := get(t, mux, path, &a)
			if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/json" {
				t.Errorf("%s as %s = %d %v, want 200 JSON with no-store", path, a.Name, w.Code, w.Header())
			}
		}
	}
}

func TestUsage_personFromTheActorOnly(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{byCaller: map[string]usage.Month{
		employee1.Person:  {Spend: 12_345, Calls: 3},
		employee2.Person:  {Spend: 99_999, Calls: 9},
		employee1.Subject: {Spend: 77_777, Calls: 7},
	}}
	mux := newAPI(j)

	targets := []string{
		"/api/v1/me/usage",
		"/api/v1/me/usage?caller=" + employee2.Subject,
		"/api/v1/me/usage?subject=" + employee2.Subject + "&sub=" + employee2.Subject + "&user=employee2",
		"/api/v1/me/usage?caller_kind=virtual_key&caller=team-search&key=team-search&gateway=remote",
		"/api/v1/me/usage?caller=" + employee2.Subject + "&caller=" + employee1.Subject,
		"/api/v1/me/usage?email=employee2@example.org&issuer=https://other.example",
	}

	for _, target := range targets {
		w := get(t, mux, target, &employee1)
		if w.Code != http.StatusOK {
			t.Fatalf("%s = %d %s", target, w.Code, w.Body)
		}

		if got := decode[usageJSON](t, w); got.Spend != 12_345 || got.Calls != 3 {
			t.Errorf("%s answered %+v, want employee1's month", target, got)
		}
	}

	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/me/usage", nil)
	r.Header.Set("X-Forwarded-User", employee2.Subject)
	r.Header.Set("X-Portal-Subject", employee2.Subject)

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r.WithContext(identity.WithActor(r.Context(), employee1)))

	if got := decode[usageJSON](t, w); got.Spend != 12_345 {
		t.Errorf("with forwarded headers: %+v, want employee1's month", got)
	}

	for _, c := range j.months {
		if c.kind != usage.Person || c.caller != employee1.Person || !c.month.Equal(december) {
			t.Errorf("the journal was asked for %+v, want person %s in December", c, employee1.Person)
		}
	}

	if len(j.months) != len(targets)+1 {
		t.Errorf("%d reads of the journal, want %d", len(j.months), len(targets)+1)
	}
}

func TestUsage_months(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{}
	mux := newAPI(j)

	w := get(t, mux, "/api/v1/me/usage", &employee1)
	got := decode[usageJSON](t, w)

	if got.Month != "2026-12" || len(got.Months) != MonthsBack+1 || got.Months[0] != "2026-12" || got.Months[MonthsBack] != "2025-12" {
		t.Errorf("month %q, months %q; want 2026-12 and the 12 months before it back to 2025-12", got.Month, got.Months)
	}

	for _, ok := range []string{"2026-12", "2026-01", "2025-12"} {
		w := get(t, mux, "/api/v1/me/usage?month="+ok, &employee1)
		if w.Code != http.StatusOK || decode[usageJSON](t, w).Month != ok {
			t.Errorf("month=%s = %d %s", ok, w.Code, w.Body)
		}
	}

	asked := j.months[len(j.months)-1].month
	if !asked.Equal(time.Date(2025, time.December, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("month=2025-12 read %v", asked)
	}

	for _, bad := range []string{"2025-11", "2025-10", "2027-01", "2026-13", "2026-1", "2026-12-01", "december", "%00"} {
		w := get(t, mux, "/api/v1/me/usage?month="+bad, &employee1)
		if w.Code != http.StatusBadRequest || errorCode(t, w) != "invalid_request" {
			t.Errorf("month=%s = %d %s, want 400 invalid_request", bad, w.Code, w.Body)
		}
	}
}

func TestUsage_body(t *testing.T) {
	t.Parallel()

	day := func(d int) time.Time { return time.Date(2026, time.December, d, 0, 0, 0, 0, time.UTC) }
	j := &fakeJournal{byCaller: map[string]usage.Month{employee1.Person: {
		Spend: 25_001, Calls: 3, Unpriced: 1, Tokens: usage.Tokens{Input: 300, Output: 30, CacheRead: 40, CacheWrite: 20},
		ByModel: []usage.ModelSpend{{Model: "high", Calls: 1, Tokens: 220, Spend: 25_000}, {Model: "low", Calls: 2, Tokens: 110, Spend: 1, Unpriced: 1}},
		Days: []usage.Day{
			{Day: day(2), Calls: 1, Tokens: 220, Spend: 25_000, ByModel: []usage.ModelSpend{{Model: "high", Calls: 1, Tokens: 220, Spend: 25_000}}},
			{Day: day(3), Calls: 2, Tokens: 110, Spend: 1, Unpriced: 1, ByModel: []usage.ModelSpend{{Model: "low", Calls: 2, Tokens: 110, Spend: 1, Unpriced: 1}}},
		},
	}}}

	w := get(t, newAPI(j), "/api/v1/me/usage", &employee1)
	body := strings.TrimSpace(w.Body.String())
	want := `{"month":"2026-12","months":["2026-12","2026-11","2026-10","2026-09","2026-08","2026-07","2026-06","2026-05","2026-04","2026-03","2026-02","2026-01","2025-12"],` +
		`"spend":"0.25001","calls":3,"unpriced_calls":1,"tokens_in":300,"tokens_out":30,"cache_read":40,"cache_write":20,` +
		`"by_model":[{"model":"high","calls":1,"tokens":220,"cost":"0.25","unpriced_calls":0},{"model":"low","calls":2,"tokens":110,"cost":"0.00001","unpriced_calls":1}],` +
		`"by_day":[{"day":"2026-12-02","calls":1,"tokens":220,"cost":"0.25","unpriced_calls":0,"by_model":[{"model":"high","calls":1,"tokens":220,"cost":"0.25","unpriced_calls":0}]},` +
		`{"day":"2026-12-03","calls":2,"tokens":110,"cost":"0.00001","unpriced_calls":1,"by_model":[{"model":"low","calls":2,"tokens":110,"cost":"0.00001","unpriced_calls":1}]}],"budgets":[],"budgets_unavailable":false,"person_id_missing":false}`

	if body != want {
		t.Errorf("body =\n%s\nwant\n%s", body, want)
	}

	empty := get(t, newAPI(&fakeJournal{}), "/api/v1/me/usage", &employee1)
	if !strings.Contains(empty.Body.String(), `"spend":"0.00","calls":0`) || !strings.Contains(empty.Body.String(), `"by_model":[],"by_day":[]`) {
		t.Errorf("a month without calls = %s, want zeros and empty lists", empty.Body)
	}
}

func TestUsage_personIDMissing(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{byCaller: map[string]usage.Month{"": {Spend: 1, Calls: 1}, employee1.Subject: {Spend: 2, Calls: 2}}}
	nobody := employee1
	nobody.Person = ""

	for _, target := range []string{"/api/v1/me/usage", "/api/v1/me/usage?month=2026-11"} {
		w := get(t, newAPI(j), target, &nobody)
		got := decode[usageJSON](t, w)

		if w.Code != http.StatusOK || !got.PersonIDMissing || got.Calls != 0 || got.Spend != 0 || len(got.ByDay) != 0 ||
			len(got.Budgets) != 0 || got.BudgetsUnavailable || len(got.Months) != MonthsBack+1 {
			t.Errorf("%s = %d %s, want an empty month that says the person id is missing", target, w.Code, w.Body)
		}
	}

	if len(j.months) != 0 {
		t.Errorf("the journal was asked for %+v, want no read without a person id", j.months)
	}

	if w := get(t, newAPI(j), "/api/v1/me/usage", &employee1); decode[usageJSON](t, w).PersonIDMissing {
		t.Errorf("with a person id = %s, want person_id_missing false", w.Body)
	}
}

func TestUsage_unavailable(t *testing.T) {
	t.Parallel()

	w := get(t, newAPI(&fakeJournal{monthErr: errors.New("connection refused")}), "/api/v1/me/usage", &employee1)
	if w.Code != http.StatusServiceUnavailable || errorCode(t, w) != "unavailable" || strings.Contains(w.Body.String(), "refused") {
		t.Errorf("= %d %s, want 503 unavailable without the cause", w.Code, w.Body)
	}
}

func key(name string, owner identity.Contact) keys.Key {
	return keys.Key{
		Name: name, Managed: true, Issued: now.Add(-24 * time.Hour),
		Generations: []keys.Generation{{Number: 1, Expires: now.Add(90 * 24 * time.Hour), Secret: "vk-" + name + "-1"}},
		Owner:       owner, Purpose: "p " + name, CostCenter: "CC-1", Models: []string{"low"},
		MonthlyBudget: 10 * money.PerUnit, BudgetMode: budget.Hard, Expires: now.Add(90 * 24 * time.Hour),
	}
}

func ownedGateways() (*fakeJournal, []Gateway) {
	person := identity.Contact{Kind: identity.ContactPerson, Email: "Employee1@example.org", Name: "employee1"}
	group := identity.Contact{Kind: identity.ContactGroup, Email: "team-search@example.org"}
	subject := identity.Contact{Kind: identity.ContactSubject, Subject: employee1.Subject, Issuer: issuer}

	due := key("due-by-subject", subject)
	due.RotationInterval = 12 * time.Hour

	foreign := key("foreign", identity.Contact{})
	foreign.Managed = false

	rotating := key("by-group-name", identity.Contact{Kind: identity.ContactGroup, Group: "employee", Email: "staff@example.org"})
	rotating.Generations = append([]keys.Generation{
		{Number: 1, Expires: now.Add(-time.Hour)}, {Number: 2, Expires: now.Add(24 * time.Hour)},
	}, keys.Generation{Number: 3, Expires: rotating.Expires})
	rotating.Alerts = keys.Alerts{Channel: "team", BudgetThresholds: []int{50}}
	rotating.ResourceVersion = "42"

	def := fakeKeys{
		list: []keys.Key{
			key("by-email", person),
			key("by-group", group),
			rotating,
			due,
			key("other-person", identity.Contact{Kind: identity.ContactPerson, Email: "employee2@example.org"}),
			key("other-group", identity.Contact{Kind: identity.ContactGroup, Email: "team-billing@example.org"}),
			key("other-spelling", identity.Contact{Kind: identity.ContactGroup, Group: "/Employee"}),
			key("other-subject", identity.Contact{Kind: identity.ContactSubject, Subject: employee2.Subject, Issuer: issuer}),
			key("other-issuer", identity.Contact{Kind: identity.ContactSubject, Subject: employee1.Subject, Issuer: "https://other.example"}),
			key("group-named-like-a-person", identity.Contact{Kind: identity.ContactPerson, Email: "team-search@example.org"}),
			key("created-by-me", identity.Contact{}),
			key("created-by-admin", identity.Contact{}),
			foreign,
		},
		creators: map[string]identity.Contact{
			"created-by-me":    {Kind: identity.ContactSubject, Subject: employee1.Subject, Issuer: issuer, Name: "employee1"},
			"created-by-admin": {Kind: identity.ContactSubject, Subject: admin1.Subject, Issuer: issuer, Name: "admin1"},
		},
	}
	remote := fakeKeys{list: []keys.Key{key("by-email", person), key("theirs", identity.Contact{Kind: identity.ContactPerson, Email: "admin1@example.org"})}}

	j := &fakeJournal{keyTotals: map[string]map[string]usage.Total{
		"default": {
			"by-email":     {Spend: 2 * money.PerUnit, Calls: 4, LastCall: now.Add(-time.Hour)},
			"by-group":     {Spend: 10 * money.PerUnit, Calls: 9},
			"other-person": {Spend: 3 * money.PerUnit, Calls: 1},
		},
		"remote": {"by-email": {Spend: money.PerUnit / 2, Calls: 1}, "theirs": {Spend: money.PerUnit, Calls: 1}},
	}}

	return j, []Gateway{{Name: "default", Keys: def}, {Name: "remote", Keys: remote}}
}

func keyNames(list []keyJSON) []string {
	out := make([]string, 0, len(list))
	for _, k := range list {
		out = append(out, k.Gateway+"/"+k.Name)
	}

	return out
}

func TestKeys_ownedOnly(t *testing.T) {
	t.Parallel()

	j, gateways := ownedGateways()
	mux := newAPI(j, gateways...)

	targets := []string{
		"/api/v1/me/keys",
		"/api/v1/me/keys?owner=employee2@example.org",
		"/api/v1/me/keys?email=employee2@example.org&subject=" + employee2.Subject + "&groups=team-billing@example.org",
		"/api/v1/me/keys?gateway=remote&key=other-person&name=theirs",
	}

	want := []string{"default/by-email", "default/by-group", "default/by-group-name", "default/due-by-subject", "default/created-by-me", "remote/by-email"}

	for _, target := range targets {
		w := get(t, mux, target, &employee1)
		if w.Code != http.StatusOK {
			t.Fatalf("%s = %d %s", target, w.Code, w.Body)
		}

		if got := keyNames(decode[map[string][]keyJSON](t, w)["keys"]); !slices.Equal(got, want) {
			t.Errorf("%s listed %q, want %q", target, got, want)
		}
	}

	for _, c := range j.totals {
		for _, name := range c.callers {
			if !slices.Contains([]string{"by-email", "by-group", "by-group-name", "due-by-subject", "created-by-me"}, name) {
				t.Errorf("the journal was asked for the key %s/%s", c.gateway, name)
			}
		}

		if c.kind != usage.VirtualKey {
			t.Errorf("the journal was asked for %s", c.kind)
		}
	}

	other := decode[map[string][]keyJSON](t, get(t, mux, "/api/v1/me/keys", &employee2))["keys"]
	if got := keyNames(other); !slices.Equal(got, []string{"default/other-person", "default/other-subject"}) {
		t.Errorf("employee2 sees %q, want only default/other-person and default/other-subject", got)
	}

	nobody := identity.Actor{Name: "visitor", Subject: "visitor-sub", Issuer: issuer}
	if got := decode[map[string][]keyJSON](t, get(t, mux, "/api/v1/me/keys", &nobody))["keys"]; len(got) != 0 {
		t.Errorf("a person who owns nothing sees %q", keyNames(got))
	}
}

func TestKeys_fields(t *testing.T) {
	t.Parallel()

	j, gateways := ownedGateways()
	list := decode[map[string][]keyJSON](t, get(t, newAPI(j, gateways...), "/api/v1/me/keys", &employee1))["keys"]

	byName := map[string]keyJSON{}
	for _, k := range list {
		byName[k.Gateway+"/"+k.Name] = k
	}

	spend, calls, pct, budgetOf, last, expires := 2*money.PerUnit, int64(4), 20, 10*money.PerUnit, now.Add(-time.Hour), now.Add(90*24*time.Hour)
	expected := keyJSON{
		Gateway: "default", Name: "by-email", Status: keys.StatusActive,
		Owner:   identity.Contact{Kind: identity.ContactPerson, Email: "Employee1@example.org", Name: "employee1"},
		Purpose: "p by-email", CostCenter: "CC-1", Models: []string{"low"}, MonthlyBudget: &budgetOf, BudgetMode: budget.Hard,
		SpendMonth: &spend, CallsMonth: &calls, UsedPercent: &pct, LastCall: &last, Expires: &expires, Managed: true,
	}

	if email := byName["default/by-email"]; !reflect.DeepEqual(email, expected) {
		t.Errorf("by-email = %+v, want %+v", email, expected)
	}

	if g := byName["default/by-group"]; g.Status != keys.StatusBudgetUsed || *g.UsedPercent != 100 {
		t.Errorf("by-group = %+v, want its budget used up", g)
	}

	due := byName["default/due-by-subject"]
	if !due.RotationDue || due.RotationDueAt == nil || !due.RotationDueAt.Equal(now.Add(-12*time.Hour)) || *due.SpendMonth != 0 || due.LastCall != nil {
		t.Errorf("due-by-subject = %+v, want its rotation due and no spend", due)
	}

	if c := byName["default/created-by-me"]; c.Owner.Kind != identity.ContactSubject || c.Owner.Subject != employee1.Subject {
		t.Errorf("created-by-me = %+v, want its creator as owner", c)
	}

	if r := byName["remote/by-email"]; *r.SpendMonth != money.PerUnit/2 {
		t.Errorf("remote/by-email = %+v, want the spend at remote only", r)
	}
}

func TestKeys_ownerFields(t *testing.T) {
	t.Parallel()

	j, gateways := ownedGateways()
	body := decode[keysJSON](t, get(t, newAPI(j, gateways...), "/api/v1/me/keys", &employee1))

	var r keyJSON

	for _, k := range body.Keys {
		if k.Gateway == "default" && k.Name == "by-group-name" {
			r = k
		}
	}

	previous := now.Add(24 * time.Hour)
	if !reflect.DeepEqual([]any{r.Previous, r.Version, r.Alerts}, []any{&previous, "42", &keys.Alerts{Channel: "team", BudgetThresholds: []int{50}}}) {
		t.Errorf("by-group-name = %+v, want the previous key's expiry, its resource version and alerts", r)
	}

	want := []gatewayJSON{
		{Name: "default", RotationOverlaps: []int{0, 1}, AlertChannels: []string{"team"}},
		{Name: "remote", RotationOverlaps: []int{0, 1}, AlertChannels: []string{"team"}},
	}

	if !reflect.DeepEqual(body.Gateways, want) {
		t.Errorf("gateways = %+v, want %+v", body.Gateways, want)
	}
}

func TestKeys_journalUnavailable(t *testing.T) {
	t.Parallel()

	j, gateways := ownedGateways()
	j.totalsErr = errors.New("connection refused")

	w := get(t, newAPI(j, gateways...), "/api/v1/me/keys", &employee1)
	list := decode[map[string][]keyJSON](t, w)["keys"]

	if w.Code != http.StatusOK || len(list) != 6 {
		t.Fatalf("= %d %s, want the six keys", w.Code, w.Body)
	}

	for _, k := range list {
		want := keys.StatusActive
		if k.Name == "by-group-name" {
			want = keys.StatusRotating
		}

		if k.SpendMonth != nil || k.CallsMonth != nil || k.UsedPercent != nil || k.Status != want {
			t.Errorf("%s = %+v, want no usage and the status without it", k.Name, k)
		}
	}
}

func TestKeys_listUnavailable(t *testing.T) {
	t.Parallel()

	j, gateways := ownedGateways()
	gateways[1].Keys = fakeKeys{err: errors.New("remote cluster unreachable")}

	w := get(t, newAPI(j, gateways...), "/api/v1/me/keys", &employee1)
	if w.Code != http.StatusServiceUnavailable || errorCode(t, w) != "unavailable" || strings.Contains(w.Body.String(), "unreachable") {
		t.Errorf("= %d %s, want 503 unavailable without the cause", w.Code, w.Body)
	}
}
