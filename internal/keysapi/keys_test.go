package keysapi

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/money"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func TestKeyValue_onlyInIssueResponses(t *testing.T) {
	t.Parallel()

	s := newServer(t)

	created := s.admin(t, http.MethodPost, "/api/v1/keys", fmt.Sprintf(createBody, "team-a"), nil)
	rotated := s.admin(t, http.MethodPost, "/api/v1/keys/team-a/rotate", `{"overlap_days":1,"reason":"routine"}`, nil)
	values := []string{decodeBody[keyResponse](t, created).Secret, decodeBody[keyResponse](t, rotated).Secret}

	for i, w := range []*http.Response{created.Result(), rotated.Result()} {
		_ = w.Body.Close()

		expect(t, fmt.Sprintf("issue response %d", i), []any{w.Header.Get("Cache-Control"), strings.HasPrefix(values[i], "vk-")}, []any{"no-store", true})
	}

	s.admin(t, http.MethodPost, "/api/v1/keys", fmt.Sprintf(createBody, "team-a"), nil)
	s.admin(t, http.MethodPatch, "/api/v1/keys/team-a", `{"purpose":"x","reason":"r"}`, map[string]string{"If-Match": `"0"`})

	var seen []string
	for _, path := range []string{"/api/v1/keys", "/api/v1/keys/team-a", "/api/v1/audit", "/api/v1/audit.csv", "/api/v1/gateway"} {
		seen = append(seen, s.admin(t, http.MethodGet, path, "", nil).Body.String())
	}

	seen = append(seen, s.logs.String())

	if !strings.Contains(s.logs.String(), "api request refused") {
		t.Error("the refusals were not logged, so the log check proves nothing")
	}

	for _, v := range values {
		for i, out := range seen {
			if strings.Contains(out, v) {
				t.Errorf("a key value shows in output %d: %s", i, out)
			}
		}
	}
}

func TestListKeys(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	s.create(t, "team-a")
	s.create(t, "team-b")
	s.usage.totals["team-a"] = usage.Total{Spend: 15 * money.PerUnit, Calls: 3, LastCall: testNow.Add(-time.Hour)}
	s.usage.totals["team-b"] = usage.Total{Spend: 3 * money.PerUnit}

	type list struct {
		Namespace string `json:"namespace"`
		Limits    struct {
			MaxMonthlyBudget     *string `json:"max_monthly_budget"`
			DefaultMonthlyBudget string  `json:"default_monthly_budget"`
			MaxLifetimeDays      int     `json:"max_lifetime_days"`
			RemoveAfterDays      int     `json:"remove_after_days"`
			RotationOverlaps     []int   `json:"rotation_overlaps"`
		} `json:"limits"`
		Keys []struct {
			Name        string  `json:"name"`
			Status      string  `json:"status"`
			SpendMonth  *string `json:"spend_month"`
			UsedPercent *int    `json:"used_percent"`
			LastCall    *string `json:"last_call"`
		} `json:"keys"`
	}

	l := decodeBody[list](t, s.admin(t, http.MethodGet, "/api/v1/keys", "", nil))
	expect(t, "limits", []any{l.Namespace != "", *l.Limits.MaxMonthlyBudget, l.Limits.DefaultMonthlyBudget, l.Limits.MaxLifetimeDays, l.Limits.RemoveAfterDays, l.Limits.RotationOverlaps},
		[]any{true, "500.00", "250.00", 365, 30, []int{0, 1, 7, 14}})

	if len(l.Keys) != 2 {
		t.Fatalf("keys = %+v", l.Keys)
	}

	a, b := l.Keys[0], l.Keys[1]
	expect(t, "team-a", []any{a.Status, *a.SpendMonth, *a.UsedPercent, *a.LastCall}, []any{"budget_used", "15.00", 100, "2026-12-11T09:00:00Z"})
	expect(t, "team-b", []any{b.Status, *b.SpendMonth, *b.UsedPercent, b.LastCall == nil}, []any{"active", "3.00", 20, true})

	s.usage.mu.Lock()
	s.usage.err = errors.New("journal down")
	s.usage.mu.Unlock()

	w := s.admin(t, http.MethodGet, "/api/v1/keys", "", nil)
	l = decodeBody[list](t, w)
	expect(t, "without usage", []any{w.Code, len(l.Keys), l.Keys[0].SpendMonth == nil, l.Keys[0].Status}, []any{http.StatusOK, 2, true, "active"})
}

func TestListKeys_revoked(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	s.create(t, "team-a")
	s.create(t, "team-b")
	s.create(t, "team-c")
	s.usage.totals["team-a"] = usage.Total{Spend: 116_000, Calls: 9}
	s.usage.totals["team-b"] = usage.Total{Spend: 8_000, Calls: 2, LastCall: testNow.Add(-time.Hour)}
	s.usage.totals["gone"] = usage.Total{Spend: 1}

	for _, name := range []string{"team-b", "team-c"} {
		body := fmt.Sprintf(`{"reason":"done","confirm_name":%q}`, name)
		if w := s.admin(t, http.MethodPost, "/api/v1/keys/"+name+"/revoke", body, nil); w.Code != http.StatusOK {
			t.Fatalf("revoke %s: %d %s", name, w.Code, w.Body)
		}
	}

	type list struct {
		SpendMonth        *string `json:"spend_month"`
		RevokedSpendMonth *string `json:"revoked_spend_month"`
		Keys              []struct {
			Name        string   `json:"name"`
			Status      string   `json:"status"`
			Managed     bool     `json:"managed"`
			CostCenter  string   `json:"cost_center"`
			Models      []string `json:"models"`
			SpendMonth  *string  `json:"spend_month"`
			UsedPercent *int     `json:"used_percent"`
			LastCall    *string  `json:"last_call"`
			RevokedAt   *string  `json:"revoked_at"`
			Generations []any    `json:"generations"`
		} `json:"keys"`
	}

	for _, path := range []string{"/api/v1/keys", "/api/v1/keys?revoked=false"} {
		l := decodeBody[list](t, s.admin(t, http.MethodGet, path, "", nil))
		expect(t, path, []any{len(l.Keys), l.Keys[0].Name, *l.SpendMonth, *l.RevokedSpendMonth}, []any{1, "team-a", "1.24001", "0.08001"})
	}

	l := decodeBody[list](t, s.admin(t, http.MethodGet, "/api/v1/keys?revoked=true", "", nil))
	expect(t, "totals with revoked", []any{*l.SpendMonth, *l.RevokedSpendMonth}, []any{"1.24001", "0.08001"})

	got := []string{}
	for _, k := range l.Keys {
		got = append(got, k.Name+":"+k.Status)
	}

	expect(t, "keys with revoked", got, []string{"gone:removed", "team-a:active", "team-b:revoked", "team-c:revoked"})

	gone, b, c := l.Keys[0], l.Keys[2], l.Keys[3]
	expect(t, "team-b", []any{b.Managed, b.CostCenter, b.Models, *b.SpendMonth, *b.UsedPercent, *b.LastCall, *b.RevokedAt, len(b.Generations)},
		[]any{true, "CC-1001", []string{"low", "medium"}, "0.08", 1, "2026-12-11T09:00:00Z", "2026-12-11T10:00:00Z", 0})
	expect(t, "team-c without spend", []any{*c.SpendMonth, c.LastCall == nil}, []any{"0.00", true})
	expect(t, "gone", []any{gone.Managed, gone.RevokedAt == nil, *gone.SpendMonth, len(gone.Models)}, []any{false, true, "0.00001", 0})

	s.usage.mu.Lock()
	s.usage.err = errors.New("journal down")
	s.usage.mu.Unlock()

	l = decodeBody[list](t, s.admin(t, http.MethodGet, "/api/v1/keys?revoked=true", "", nil))
	got = []string{}

	for _, k := range l.Keys {
		got = append(got, fmt.Sprintf("%s:%s:%v", k.Name, k.Status, k.SpendMonth == nil))
	}

	expect(t, "without usage", []any{l.SpendMonth == nil, l.RevokedSpendMonth == nil, got},
		[]any{true, true, []string{"team-a:active:true", "team-b:revoked:true", "team-c:revoked:true"}})

	w := s.admin(t, http.MethodGet, "/api/v1/keys?revoked=maybe", "", nil)
	expect(t, "revoked=maybe", []any{w.Code, decodeBody[errorBody](t, w).Error.Code}, []any{http.StatusBadRequest, "invalid"})
}

func TestGetKey_revoked(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	s.create(t, "team-a")
	s.usage.totals["team-a"] = usage.Total{Spend: 8_000, Calls: 2}
	s.usage.totals["gone"] = usage.Total{Spend: 1, Calls: 1}

	if w := s.admin(t, http.MethodPost, "/api/v1/keys/team-a/revoke", `{"reason":"done","confirm_name":"team-a"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("revoke: %d %s", w.Code, w.Body)
	}

	expect(t, "without the parameter", s.admin(t, http.MethodGet, "/api/v1/keys/team-a", "", nil).Code, http.StatusNotFound)

	type detail struct {
		Key struct {
			Name      string `json:"name"`
			Status    string `json:"status"`
			RevokedAt string `json:"revoked_at"`
		} `json:"key"`
		Usage struct {
			Spend string `json:"spend"`
		} `json:"usage"`
		Revisions []struct {
			Action string `json:"action"`
		} `json:"revisions"`
	}

	w := s.admin(t, http.MethodGet, "/api/v1/keys/team-a?revoked=true", "", nil)
	d := decodeBody[detail](t, w)
	expect(t, "revoked key", []any{w.Code, w.Header().Get("ETag"), d.Key.Status, d.Key.RevokedAt, d.Usage.Spend, len(d.Revisions), d.Revisions[0].Action},
		[]any{http.StatusOK, "", "revoked", "2026-12-11T10:00:00Z", "0.08", 2, "revoked"})

	w = s.admin(t, http.MethodGet, "/api/v1/keys/gone?revoked=true", "", nil)
	expect(t, "a caller without a Secret or revisions", []any{w.Code, decodeBody[detail](t, w).Key.Status}, []any{http.StatusOK, "removed"})

	for _, path := range []string{"/api/v1/keys/team-x?revoked=true", "/api/v1/keys/Team%20X?revoked=true"} {
		expect(t, path, s.admin(t, http.MethodGet, path, "", nil).Code, http.StatusNotFound)
	}

	expect(t, "revoked=maybe", s.admin(t, http.MethodGet, "/api/v1/keys/team-a?revoked=maybe", "", nil).Code, http.StatusBadRequest)

	s.create(t, "team-b")

	w = s.admin(t, http.MethodGet, "/api/v1/keys/team-b?revoked=true", "", nil)
	expect(t, "a live key with the parameter", []any{w.Code, w.Header().Get("ETag") != "", decodeBody[detail](t, w).Key.Status}, []any{http.StatusOK, true, "active"})
}

func TestListKeys_noBudgetLimit(t *testing.T) {
	t.Parallel()

	s := newServerWithLimit(t, 0)

	type list struct {
		Limits map[string]any `json:"limits"`
	}

	l := decodeBody[list](t, s.admin(t, http.MethodGet, "/api/v1/keys", "", nil))
	if v, ok := l.Limits["max_monthly_budget"]; !ok || v != nil {
		t.Errorf("max_monthly_budget = %v (present %v), want null", v, ok)
	}

	body := `{"name":"big","purpose":"p","cost_center":"CC-1","models":["low"],"monthly_budget":"100000.00","expires":"2027-01-01"}`
	if w := s.admin(t, http.MethodPost, "/api/v1/keys", body, nil); w.Code != http.StatusCreated {
		t.Errorf("create above any limit = %d %s, want 201", w.Code, w.Body.String())
	}
}

func TestListKeys_foreign(t *testing.T) {
	t.Parallel()

	s := newServer(t)

	secret := &corev1.Secret{
		Name: "manual", Namespace: s.ns, Labels: map[string]string{keys.DefaultSelectorKey: keys.DefaultSelectorValue},
		Data: map[string][]byte{"manual-test": []byte(`{"keyHash":"sha256:00","metadata":{"models":["*"]}}`)},
	}
	if err := s.c.Create(t.Context(), secret); err != nil {
		t.Fatal(err)
	}

	type list struct {
		Keys []map[string]any `json:"keys"`
	}

	l := decodeBody[list](t, s.admin(t, http.MethodGet, "/api/v1/keys", "", nil))
	if len(l.Keys) != 1 {
		t.Fatalf("keys = %v", l.Keys)
	}

	k := l.Keys[0]
	expect(t, "foreign key", []any{k["name"], k["status"], k["managed"], k["monthly_budget"], k["expires"], k["spend_month"]},
		[]any{"manual-test", "foreign", false, nil, nil, nil})
}

func TestGetKey(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	created := s.create(t, "team-a")
	s.usage.totals["team-a"] = usage.Total{Spend: 120, Calls: 2, Client: "opencode"}

	w := s.admin(t, http.MethodGet, "/api/v1/keys/team-a", "", nil)

	type detail struct {
		Key   keyResponse `json:"-"`
		Usage struct {
			Spend      string `json:"spend"`
			Calls      int    `json:"calls"`
			TokensIn   int    `json:"tokens_in"`
			LastClient string `json:"last_client"`
			ByModel    []struct {
				Model         string `json:"model"`
				Cost          string `json:"cost"`
				UnpricedCalls int    `json:"unpriced_calls"`
			} `json:"by_model"`
		} `json:"usage"`
		Revisions []struct {
			Name     string `json:"name"`
			Revision int    `json:"revision"`
			Action   string `json:"action"`
			Change   struct {
				After struct {
					MonthlyBudget string `json:"monthly_budget"`
				} `json:"after"`
			} `json:"change"`
		} `json:"revisions"`
	}

	d := decodeBody[detail](t, w)
	expect(t, "etag", w.Header().Get("ETag"), `"`+created.Key.ResourceVersion+`"`)
	expect(t, "usage", []any{d.Usage.Spend, d.Usage.Calls, d.Usage.TokensIn, d.Usage.LastClient, d.Usage.ByModel[0].Cost}, []any{"0.0012", 2, 10, "opencode", "0.0012"})
	expect(t, "unpriced by model", []any{d.Usage.ByModel[0].UnpricedCalls, d.Usage.ByModel[1].Model, d.Usage.ByModel[1].Cost, d.Usage.ByModel[1].UnpricedCalls}, []any{0, "free", "0.00", 1})
	expect(t, "revisions", []any{len(d.Revisions), d.Revisions[0].Name, d.Revisions[0].Action, d.Revisions[0].Change.After.MonthlyBudget}, []any{1, "team-a", "created", "15.00"})

	expect(t, "unknown key", s.admin(t, http.MethodGet, "/api/v1/keys/team-x", "", nil).Code, http.StatusNotFound)
	expect(t, "invalid name", s.admin(t, http.MethodGet, "/api/v1/keys/Team%20X", "", nil).Code, http.StatusNotFound)
}

func TestGetKey_priceLosses(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	s.create(t, "team-a")
	s.usage.totals["team-a"] = usage.Total{Spend: 120, Calls: 2}

	type detail struct {
		Key struct {
			SpendMonth *string `json:"spend_month"`
		} `json:"key"`
		Usage *struct {
			PriceLosses json.RawMessage `json:"price_losses"`
		} `json:"usage"`
	}

	d := decodeBody[detail](t, s.admin(t, http.MethodGet, "/api/v1/keys/team-a", "", nil))
	expect(t, "no price losses", string(d.Usage.PriceLosses), "[]")

	s.usage.mu.Lock()
	s.usage.losses = []usage.PriceLoss{{
		Model: "chat-large", RealModel: "chat-large", LastPriced: time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC),
		FirstUnpriced: time.Date(2026, 12, 10, 9, 31, 0, 0, time.UTC), Unpriced: 3,
	}}
	s.usage.mu.Unlock()

	d = decodeBody[detail](t, s.admin(t, http.MethodGet, "/api/v1/keys/team-a", "", nil))
	expect(t, "price losses", string(d.Usage.PriceLosses),
		`[{"model":"chat-large","real_model":"chat-large","last_priced":"2026-12-10T09:30:00Z","first_unpriced":"2026-12-10T09:31:00Z","unpriced_calls":3}]`)

	s.usage.mu.Lock()
	expect(t, "asked", s.usage.asked, []string{"2026-12-04T10:00:00Z virtual_key/team-a", "2026-12-04T10:00:00Z virtual_key/team-a"})
	s.usage.lossErr = errors.New("journal down")
	s.usage.mu.Unlock()

	w := s.admin(t, http.MethodGet, "/api/v1/keys/team-a", "", nil)
	d = decodeBody[detail](t, w)
	expect(t, "price losses unavailable", []any{w.Code, d.Usage == nil, *d.Key.SpendMonth}, []any{http.StatusOK, true, "0.0012"})
}

func TestEditKey(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	created := s.create(t, "team-a")
	etag := `"` + created.Key.ResourceVersion + `"`

	tests := []struct {
		name    string
		body    string
		ifMatch string
		status  int
		code    string
	}{
		{name: "without if-match", body: `{"purpose":"x","reason":"r"}`, status: http.StatusPreconditionRequired, code: "precondition_required"},
		{name: "stale if-match", body: `{"purpose":"x","reason":"r"}`, ifMatch: `"1"`, status: http.StatusConflict, code: "conflict"},
		{name: "budget as a number", body: `{"monthly_budget":20,"reason":"r"}`, ifMatch: etag, status: http.StatusBadRequest, code: "invalid"},
		{name: "unknown field", body: `{"budget":"20.00","reason":"r"}`, ifMatch: etag, status: http.StatusBadRequest, code: "invalid"},
		{name: "over the limit", body: `{"monthly_budget":"900.00","reason":"r"}`, ifMatch: etag, status: http.StatusBadRequest, code: "invalid"},
		{name: "no reason", body: `{"purpose":"x"}`, ifMatch: etag, status: http.StatusBadRequest, code: "invalid"},
	}

	for _, tt := range tests {
		w := s.admin(t, http.MethodPatch, "/api/v1/keys/team-a", tt.body, map[string]string{"If-Match": tt.ifMatch})
		expect(t, tt.name, []any{w.Code, decodeBody[errorBody](t, w).Error.Code}, []any{tt.status, tt.code})
	}

	w := s.admin(t, http.MethodPatch, "/api/v1/keys/team-a",
		`{"monthly_budget":"20.00","models":["high"],"limits":{"requests_per_minute":null,"tokens_per_minute":1000},"reason":"more"}`,
		map[string]string{"If-Match": etag})

	k := decodeBody[keyResponse](t, w)
	expect(t, "edited", []any{w.Code, k.Key.MonthlyBudget, k.Key.Models, w.Header().Get("ETag") != etag}, []any{http.StatusOK, "20.00", []string{"high"}, true})
	expect(t, "limits", strings.Contains(w.Body.String(), `"requests_per_minute"`), false)
}

func TestKeys_ownerAndMetadata(t *testing.T) {
	t.Parallel()

	s := newServer(t)

	type contact struct {
		Kind    string `json:"kind"`
		Email   string `json:"email"`
		Group   string `json:"group"`
		Subject string `json:"subject"`
		Issuer  string `json:"issuer"`
		Name    string `json:"name"`
	}

	type key struct {
		Name            string            `json:"name"`
		Owner           *contact          `json:"owner"`
		Metadata        map[string]string `json:"metadata"`
		ResourceVersion string            `json:"resource_version"`
	}

	body := func(name, extra string) string {
		return fmt.Sprintf(`{"name":%q,"purpose":"search","cost_center":"CC-1001","models":["low"],"monthly_budget":"15.00","expires":"2027-03-01"%s}`, name, extra)
	}

	w := s.admin(t, http.MethodPost, "/api/v1/keys", body("team-search", `,"owner":{"kind":"group","group":"/platform/search","email":"search@example.org","name":"Search team"},"metadata":{"project":"search","environment":"prod"}`), nil)
	created := decodeBody[struct{ Key key }](t, w).Key
	expect(t, "created", []any{w.Code, *created.Owner, created.Metadata},
		[]any{http.StatusCreated, contact{Kind: "group", Group: "/platform/search", Email: "search@example.org", Name: "Search team"}, map[string]string{"project": "search", "environment": "prod"}})

	w = s.admin(t, http.MethodPost, "/api/v1/keys", body("team-default", ""), nil)
	defaulted := decodeBody[struct{ Key key }](t, w).Key
	expect(t, "owner defaults to the creator", []any{w.Code, *defaulted.Owner, defaulted.Metadata},
		[]any{http.StatusCreated, contact{Kind: "subject", Subject: "sub-admin1", Issuer: "https://id.example", Name: "admin1"}, map[string]string{}})

	for _, tt := range []struct{ name, extra string }{
		{"empty owner", `,"owner":{}`},
		{"unknown owner field", `,"owner":{"kind":"person","mail":"a@example.org"}`},
		{"owner without address", `,"owner":{"kind":"person"}`},
		{"group by e-mail address only", `,"owner":{"kind":"group","email":"search@example.org"}`},
		{"group contact that is no e-mail address", `,"owner":{"kind":"group","group":"search","email":"/search"}`},
		{"metadata not allowed", `,"metadata":{"team":"a"}`},
		{"metadata value too long", `,"metadata":{"project":"` + strings.Repeat("a", 129) + `"}`},
		{"metadata value not text", `,"metadata":{"project":7}`},
	} {
		w := s.admin(t, http.MethodPost, "/api/v1/keys", body("refused", tt.extra), nil)
		expect(t, tt.name, []any{w.Code, decodeBody[errorBody](t, w).Error.Code}, []any{http.StatusBadRequest, "invalid"})
	}

	l := decodeBody[struct {
		Limits struct {
			MetadataNames []string `json:"metadata_names"`
		} `json:"limits"`
		Keys []key `json:"keys"`
	}](t, s.admin(t, http.MethodGet, "/api/v1/keys", "", nil))
	expect(t, "list", []any{l.Limits.MetadataNames, len(l.Keys), l.Keys[1].Name, l.Keys[1].Owner.Email, l.Keys[1].Metadata["project"]},
		[]any{[]string{"project", "environment"}, 2, "team-search", "search@example.org", "search"})

	w = s.admin(t, http.MethodPatch, "/api/v1/keys/team-search",
		`{"owner":{"kind":"person","email":"jane@example.org"},"metadata":{"project":"search-relaunch"},"reason":"handed over"}`,
		map[string]string{"If-Match": `"` + created.ResourceVersion + `"`})
	edited := decodeBody[struct{ Key key }](t, w).Key
	expect(t, "edited", []any{w.Code, *edited.Owner, edited.Metadata},
		[]any{http.StatusOK, contact{Kind: "person", Email: "jane@example.org"}, map[string]string{"project": "search-relaunch"}})

	got := decodeBody[struct{ Key key }](t, s.admin(t, http.MethodGet, "/api/v1/keys/team-search", "", nil)).Key
	expect(t, "detail", []any{got.Owner.Email, got.Metadata}, []any{"jane@example.org", map[string]string{"project": "search-relaunch"}})
}

func signedIn(actors ...identity.Actor) keys.SignIns {
	return func(context.Context) ([]identity.SignIn, error) {
		out := make([]identity.SignIn, 0, len(actors))
		for _, a := range actors {
			out = append(out, identity.SignIn{Actor: a, Since: testNow})
		}

		return out, nil
	}
}

type countingReader struct {
	client.Reader

	mu         sync.Mutex
	revisionLs int
}

func (c *countingReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if _, ok := list.(*corev1.ConfigMapList); ok {
		c.mu.Lock()
		c.revisionLs++
		c.mu.Unlock()
	}

	return c.Reader.List(ctx, list, opts...)
}

func (c *countingReader) reset() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	n := c.revisionLs
	c.revisionLs = 0

	return n
}

func TestListKeys_ambiguousOwnerFromTheAnnotation(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	reads := &countingReader{Reader: c}

	svc, err := keys.New(c, reads, keys.Options{Namespace: ns, MaxMonthlyBudget: 500 * money.PerUnit, Now: func() time.Time { return testNow }})
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	Register(mux, Deps{
		Gateways: []Gateway{{Name: "default", Keys: svc}}, Usage: &fakeUsage{totals: map[string]usage.Total{}},
		Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return testNow },
	})

	for _, owner := range []string{"twin", "jane"} {
		in := keys.CreateInput{
			Name:    owner + "-key",
			Owner:   identity.Contact{Kind: identity.ContactPerson, Email: owner + "@example.org"},
			Purpose: "p", CostCenter: "CC-1", Models: []string{"low"}, MonthlyBudget: money.PerUnit, Expires: testNow.AddDate(0, 1, 0),
		}
		if _, _, err := svc.Create(t.Context(), *admin, in); err != nil {
			t.Fatal(err)
		}
	}

	signIns := []identity.Actor{
		{Name: "twin", Subject: "sub-twin-1", Issuer: "https://id.example", Email: "twin@example.org"},
		{Name: "twin", Subject: "sub-twin-2", Issuer: "https://id.example", Email: "twin@example.org"},
	}

	if err := keys.NewCleaner(svc, signedIn(signIns...), slog.New(slog.DiscardHandler)).RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	reads.reset()

	type key struct {
		Name           string `json:"name"`
		OwnerAmbiguous bool   `json:"owner_ambiguous"`
		Owner          struct {
			AmbiguousSince time.Time `json:"ambiguous_since"`
		} `json:"owner"`
	}

	w := do(t, mux, call{method: http.MethodGet, path: "/api/v1/keys", actor: admin})
	list := decodeBody[struct{ Keys []key }](t, w).Keys
	expect(t, "list", []any{w.Code, list[0].Name, list[0].OwnerAmbiguous, list[1].Name, list[1].OwnerAmbiguous, list[1].Owner.AmbiguousSince},
		[]any{http.StatusOK, "jane-key", false, "twin-key", true, testNow})
	expect(t, "revision lists for the key list", reads.reset(), 0)
}

func TestKeys_ownerBinding(t *testing.T) {
	t.Parallel()

	s := newServer(t)

	type contact struct {
		Kind    string    `json:"kind"`
		Email   string    `json:"email"`
		Subject string    `json:"subject"`
		Issuer  string    `json:"issuer"`
		BoundAt time.Time `json:"bound_at"`
	}

	type key struct {
		Name            string  `json:"name"`
		Owner           contact `json:"owner"`
		OwnerAmbiguous  bool    `json:"owner_ambiguous"`
		ResourceVersion string  `json:"resource_version"`
	}

	body := func(name, owner string) string {
		return fmt.Sprintf(`{"name":%q,"purpose":"search","cost_center":"CC-1001","models":["low"],"monthly_budget":"15.00","expires":"2027-03-01","owner":%s}`, name, owner)
	}

	for _, tt := range []struct{ name, owner string }{
		{"subject of a person", `{"kind":"person","email":"jane@example.org","subject":"sub-jane","issuer":"https://id.example"}`},
		{"bound time", `{"kind":"person","email":"jane@example.org","bound_at":"2026-12-11T10:00:00Z"}`},
	} {
		w := s.admin(t, http.MethodPost, "/api/v1/keys", body("refused", tt.owner), nil)
		expect(t, tt.name, []any{w.Code, decodeBody[errorBody](t, w).Error.Code}, []any{http.StatusBadRequest, "invalid"})
	}

	for _, name := range []string{"jane-key", "twin-key"} {
		email := strings.TrimSuffix(name, "-key") + "@example.org"
		if w := s.admin(t, http.MethodPost, "/api/v1/keys", body(name, `{"kind":"person","email":"`+email+`"}`), nil); w.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", name, w.Code, w.Body)
		}
	}

	signIns := []identity.Actor{
		{Name: "jane", Subject: "sub-jane", Issuer: "https://id.example", Email: "jane@example.org"},
		{Name: "twin", Subject: "sub-twin-1", Issuer: "https://id.example", Email: "twin@example.org"},
		{Name: "twin", Subject: "sub-twin-2", Issuer: "https://id.example", Email: "twin@example.org"},
	}
	cleaner := keys.NewCleaner(s.deps.Gateways[0].Keys, signedIn(signIns...), slog.New(slog.DiscardHandler))

	if err := cleaner.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	list := decodeBody[struct{ Keys []key }](t, s.admin(t, http.MethodGet, "/api/v1/keys", "", nil)).Keys
	bound := contact{Kind: "person", Email: "jane@example.org", Subject: "sub-jane", Issuer: "https://id.example", BoundAt: testNow}
	expect(t, "list", []any{list[0].Owner, list[0].OwnerAmbiguous, list[1].Owner, list[1].OwnerAmbiguous},
		[]any{bound, false, contact{Kind: "person", Email: "twin@example.org"}, true})

	twin := decodeBody[struct{ Key key }](t, s.admin(t, http.MethodGet, "/api/v1/keys/twin-key", "", nil)).Key
	expect(t, "detail of the ambiguous key", twin.OwnerAmbiguous, true)

	path := "/api/v1/keys/jane-key/owner/unbind"
	etag := `"` + list[0].ResourceVersion + `"`

	for _, tt := range []struct {
		name, path, body, ifMatch string
		status                    int
		code                      string
	}{
		{name: "without if-match", path: path, body: `{"reason":"moved"}`, status: http.StatusPreconditionRequired, code: "precondition_required"},
		{name: "stale if-match", path: path, body: `{"reason":"moved"}`, ifMatch: `"1"`, status: http.StatusConflict, code: "conflict"},
		{name: "no reason", path: path, body: `{}`, ifMatch: etag, status: http.StatusBadRequest, code: "invalid"},
		{name: "unknown field", path: path, body: `{"reason":"moved","subject":"sub-other"}`, ifMatch: etag, status: http.StatusBadRequest, code: "invalid"},
		{name: "an owner not bound", path: "/api/v1/keys/twin-key/owner/unbind", body: `{"reason":"moved"}`, ifMatch: `"` + twin.ResourceVersion + `"`, status: http.StatusConflict, code: "conflict"},
		{name: "unknown key", path: "/api/v1/keys/team-z/owner/unbind", body: `{"reason":"moved"}`, ifMatch: etag, status: http.StatusNotFound, code: "not_found"},
	} {
		w := s.admin(t, http.MethodPost, tt.path, tt.body, map[string]string{"If-Match": tt.ifMatch})
		expect(t, tt.name, []any{w.Code, decodeBody[errorBody](t, w).Error.Code}, []any{tt.status, tt.code})
	}

	w := s.admin(t, http.MethodPost, path, `{"reason":"provider moved"}`, map[string]string{"If-Match": etag})
	unbound := decodeBody[struct{ Key key }](t, w).Key
	expect(t, "unbound", []any{w.Code, unbound.Owner, w.Header().Get("ETag")},
		[]any{http.StatusOK, contact{Kind: "person", Email: "jane@example.org"}, `"` + unbound.ResourceVersion + `"`})

	audit := decodeBody[[]map[string]any](t, s.admin(t, http.MethodGet, "/api/v1/audit?key=jane-key", "", nil))
	actions := []any{}

	for _, r := range audit {
		actions = append(actions, fmt.Sprint(r["action"], " ", r["result"], " ", r["actor"]))
	}

	expect(t, "audit", actions, []any{
		"owner_unbound done admin1", "owner_unbound refused admin1", "owner_unbound refused admin1", "owner_bound done portal", "created done admin1",
	})
}

func TestEditKey_concurrent(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	created := s.create(t, "team-a")
	etag := `"` + created.Key.ResourceVersion + `"`

	codes := make([]int, 2)

	var wg sync.WaitGroup

	for i := range codes {
		wg.Go(func() {
			body := fmt.Sprintf(`{"cost_center":"CC-%d","reason":"move"}`, i)
			codes[i] = s.admin(t, http.MethodPatch, "/api/v1/keys/team-a", body, map[string]string{"If-Match": etag}).Code
		})
	}

	wg.Wait()
	slices.Sort(codes)
	expect(t, "statuses", codes, []int{http.StatusOK, http.StatusConflict})
}

func TestCreateKey_concurrent(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	codes := make([]int, 2)

	var wg sync.WaitGroup

	for i := range codes {
		wg.Go(func() {
			codes[i] = s.admin(t, http.MethodPost, "/api/v1/keys", fmt.Sprintf(createBody, "team-a"), nil).Code
		})
	}

	wg.Wait()
	slices.Sort(codes)
	expect(t, "statuses", codes, []int{http.StatusCreated, http.StatusConflict})

	w := s.admin(t, http.MethodPost, "/api/v1/keys", fmt.Sprintf(createBody, "team-a"), nil)
	expect(t, "name taken", []any{w.Code, decodeBody[errorBody](t, w).Error.Code}, []any{http.StatusConflict, "name_taken"})
}

func TestRotateAndRevoke(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	s.create(t, "team-a")

	w := s.admin(t, http.MethodPost, "/api/v1/keys/team-a/rotate", `{"overlap_days":3,"reason":"r"}`, nil)
	expect(t, "overlap outside the set", w.Code, http.StatusBadRequest)

	w = s.admin(t, http.MethodPost, "/api/v1/keys/team-a/rotate", `{"overlap_days":-5,"reason":"r"}`, nil)
	expect(t, "negative overlap", w.Code, http.StatusBadRequest)

	w = s.admin(t, http.MethodPost, "/api/v1/keys/team-a/rotate", `{"reason":"default overlap"}`, nil)
	k := decodeBody[keyResponse](t, w)
	expect(t, "rotated", []any{w.Code, len(k.Key.Generations), k.Key.Status}, []any{http.StatusOK, 2, "rotating"})

	w = s.admin(t, http.MethodPost, "/api/v1/keys/team-a/revoke", `{"reason":"done","confirm_name":"team-b"}`, nil)
	expect(t, "wrong confirmation", w.Code, http.StatusBadRequest)

	w = s.admin(t, http.MethodPost, "/api/v1/keys/team-a/revoke", `{"reason":"done","confirm_name":"team-a"}`, nil)
	expect(t, "revoked", w.Code, http.StatusOK)
	expect(t, "after revoke", s.admin(t, http.MethodGet, "/api/v1/keys/team-a", "", nil).Code, http.StatusNotFound)
}

func TestRevokePrevious(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	created := s.create(t, "team-a")
	path := "/api/v1/keys/team-a/revoke-previous"

	w := s.admin(t, http.MethodPost, path, `{"reason":"leak"}`, map[string]string{"If-Match": `"` + created.Key.ResourceVersion + `"`})
	expect(t, "not rotating", []any{w.Code, decodeBody[errorBody](t, w).Error.Code}, []any{http.StatusConflict, "conflict"})

	rotated := decodeBody[keyResponse](t, s.admin(t, http.MethodPost, "/api/v1/keys/team-a/rotate", `{"overlap_days":7,"reason":"routine"}`, nil))
	etag := `"` + rotated.Key.ResourceVersion + `"`

	tests := []struct {
		name    string
		body    string
		ifMatch string
		status  int
		code    string
	}{
		{name: "without if-match", body: `{"reason":"leak"}`, status: http.StatusPreconditionRequired, code: "precondition_required"},
		{name: "stale if-match", body: `{"reason":"leak"}`, ifMatch: `"1"`, status: http.StatusConflict, code: "conflict"},
		{name: "no reason", body: `{}`, ifMatch: etag, status: http.StatusBadRequest, code: "invalid"},
		{name: "unknown field", body: `{"reason":"leak","overlap_days":0}`, ifMatch: etag, status: http.StatusBadRequest, code: "invalid"},
	}

	for _, tt := range tests {
		w := s.admin(t, http.MethodPost, path, tt.body, map[string]string{"If-Match": tt.ifMatch})
		expect(t, tt.name, []any{w.Code, decodeBody[errorBody](t, w).Error.Code}, []any{tt.status, tt.code})
	}

	expect(t, "unknown key", s.admin(t, http.MethodPost, "/api/v1/keys/team-z/revoke-previous", `{"reason":"leak"}`, map[string]string{"If-Match": etag}).Code,
		http.StatusNotFound)

	w = s.admin(t, http.MethodPost, path, `{"reason":"leak"}`, map[string]string{"If-Match": etag})
	k := decodeBody[keyResponse](t, w)
	expect(t, "revoked previous", []any{w.Code, k.Key.Status, len(k.Key.Generations), w.Header().Get("ETag")}, []any{http.StatusOK, "active", 2, etag})

	w = s.admin(t, http.MethodPost, path, `{"reason":"again"}`, map[string]string{"If-Match": etag})
	expect(t, "again", []any{w.Code, decodeBody[errorBody](t, w).Error.Code}, []any{http.StatusConflict, "conflict"})

	audit := decodeBody[[]map[string]any](t, s.admin(t, http.MethodGet, "/api/v1/audit?action=previous_revoked", "", nil))
	results := []any{}

	for _, r := range audit {
		results = append(results, r["result"])
	}

	expect(t, "audit", results, []any{"done", "refused", "refused", "refused"})
}

func TestRevokePrevious_concurrent(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	s.create(t, "team-a")

	rotated := decodeBody[keyResponse](t, s.admin(t, http.MethodPost, "/api/v1/keys/team-a/rotate", `{"overlap_days":7,"reason":"routine"}`, nil))
	etag := `"` + rotated.Key.ResourceVersion + `"`

	codes := make([]int, 3)

	var wg sync.WaitGroup

	for i := range 2 {
		wg.Go(func() {
			body := fmt.Sprintf(`{"reason":"leak %d"}`, i)
			codes[i] = s.admin(t, http.MethodPost, "/api/v1/keys/team-a/revoke-previous", body, map[string]string{"If-Match": etag}).Code
		})
	}

	wg.Go(func() {
		codes[2] = s.admin(t, http.MethodPost, "/api/v1/keys/team-a/rotate", `{"overlap_days":1,"reason":"again"}`, nil).Code
	})
	wg.Wait()

	for i, code := range codes {
		if code != http.StatusOK && code != http.StatusConflict {
			t.Errorf("call %d = %d, want 200 or 409", i, code)
		}
	}

	k := decodeBody[keyResponse](t, s.admin(t, http.MethodGet, "/api/v1/keys/team-a", "", nil))
	if codes[0] == http.StatusOK || codes[1] == http.StatusOK {
		expect(t, "status after a revoke of the previous key", k.Key.Status == "rotating", codes[2] == http.StatusOK)
	}
}

func TestAudit(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	s.create(t, "team-a")
	s.admin(t, http.MethodPost, "/api/v1/keys/team-a/rotate", `{"overlap_days":0,"reason":"=HYPERLINK(\"http://x\")"}`, nil)
	s.admin(t, http.MethodPost, "/api/v1/keys", fmt.Sprintf(createBody, "team-a"), nil)
	s.admin(t, http.MethodPost, "/api/v1/keys", fmt.Sprintf(createBody, "team-a"), nil)

	type revision struct {
		Name         string `json:"name"`
		Actor        string `json:"actor"`
		ActorSubject string `json:"actor_subject"`
		ActorIssuer  string `json:"actor_issuer"`
		ActorRole    string `json:"actor_role"`
		Action       string `json:"action"`
		Result       string `json:"result"`
		Message      string `json:"message"`
		Count        int    `json:"count"`
		LastTime     string `json:"last_time"`
	}

	revs := decodeBody[[]revision](t, s.admin(t, http.MethodGet, "/api/v1/audit?key=team&month=2026-12", "", nil))
	expect(t, "revisions", revs, []revision{
		{Name: "team-a", Actor: "admin1", ActorSubject: "sub-admin1", ActorIssuer: "https://id.example", ActorRole: "admin", Action: "created", Result: "refused", Message: "the name is taken", Count: 2, LastTime: "2026-12-11T10:00:00Z"},
		{Name: "team-a", Actor: "admin1", ActorSubject: "sub-admin1", ActorIssuer: "https://id.example", ActorRole: "admin", Action: "rotated", Result: "done"},
		{Name: "team-a", Actor: "admin1", ActorSubject: "sub-admin1", ActorIssuer: "https://id.example", ActorRole: "admin", Action: "created", Result: "done"},
	})

	refused := decodeBody[[]revision](t, s.admin(t, http.MethodGet, "/api/v1/audit?action=refused", "", nil))
	expect(t, "refused", len(refused), 1)

	expect(t, "bad month", s.admin(t, http.MethodGet, "/api/v1/audit?month=2026-13", "", nil).Code, http.StatusBadRequest)

	w := s.admin(t, http.MethodGet, "/api/v1/audit.csv", "", nil)
	body := w.Body.String()
	expect(t, "csv", []any{
		w.Header().Get("Content-Type"), strings.HasPrefix(body, "time,key,revision,actor,action,result,reason,change,actor_subject,actor_issuer,count,last_time,kind,budget,values,month,amount,previous_amount,request_id,raise_id,error,actor_role\n"),
		strings.Contains(body, ",sub-admin1,https://id.example,2,2026-12-11T10:00:00Z,key,,,,,,,,,admin\n"), strings.Contains(body, ",sub-admin1,https://id.example,1,,key,,,,,,,,,admin\n"),
	},
		[]any{"text/csv; charset=utf-8", true, true, true})

	if !strings.Contains(body, `'=HYPERLINK`) || strings.Contains(body, `,=HYPERLINK`) || strings.Contains(body, `,"=HYPERLINK`) {
		t.Errorf("the formula was not defused:\n%s", body)
	}
}

func TestAudit_actorRole(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	if err := s.c.Create(t.Context(), &corev1.ConfigMap{
		Name: "vk-team-a.v1", Namespace: s.ns,
		Labels: map[string]string{keys.LabelRevision: "true", keys.LabelName: "team-a"},
		Data: map[string]string{"revision.json": `{"revision":1,"time":"2026-12-01T09:00:00Z","actor":"admin1",` +
			`"action":"created","result":"failed","change":{},"reason":""}`},
	}); err != nil {
		t.Fatal(err)
	}

	s.create(t, "team-a")

	if _, _, err := s.deps.Gateways[0].Keys.Rotate(t.Context(), *admin, "team-a", keys.RotateInput{Reason: "r", AsOwner: true}); err != nil {
		t.Fatal(err)
	}

	type revision struct {
		Action string  `json:"action"`
		Role   *string `json:"actor_role"`
	}

	type detail struct {
		Revisions []revision `json:"revisions"`
	}

	rolesOf := func(revs []revision) map[string]string {
		out := map[string]string{}

		for i, r := range revs {
			role := "absent"
			if r.Role != nil {
				role = *r.Role
			}

			out[fmt.Sprint(i, " ", r.Action)] = role
		}

		return out
	}

	want := map[string]string{"0 rotated": "owner", "1 created": "admin", "2 created": "absent"}
	expect(t, "audit", rolesOf(decodeBody[[]revision](t, s.admin(t, http.MethodGet, "/api/v1/audit", "", nil))), want)
	expect(t, "key page", rolesOf(decodeBody[detail](t, s.admin(t, http.MethodGet, "/api/v1/keys/team-a", "", nil)).Revisions), want)

	s.budgets.rows = []budgets.AuditRow{{
		At: testNow.Add(time.Hour), Gateway: "default", Kind: budgets.KindAmount, Actor: *admin, Descriptor: []string{"cost_center"},
		Values: []string{"CC-1"}, Month: "2026-12", Reason: "r",
	}}

	lines, err := csv.NewReader(s.admin(t, http.MethodGet, "/api/v1/audit.csv", "", nil).Body).ReadAll()
	if err != nil {
		t.Fatal(err)
	}

	last := make([]string, 0, len(lines))
	for _, line := range lines {
		last = append(last, line[4]+"="+line[len(line)-1])
	}

	expect(t, "last column of the csv", last, []string{"action=actor_role", "amount_removed=", "rotated=owner", "created=admin", "created="})
}

func TestModelsAndGateway(t *testing.T) {
	t.Parallel()

	s := newServer(t)
	s.create(t, "team-a")

	w := s.admin(t, http.MethodGet, "/api/v1/models", "", nil)
	expect(t, "models", []any{w.Code, strings.TrimSpace(w.Body.String())}, []any{http.StatusOK, "[]"})

	type status struct {
		Found      bool   `json:"found"`
		Selector   string `json:"selector"`
		KeyEntries int    `json:"key_entries"`
	}

	w = s.admin(t, http.MethodGet, "/api/v1/gateway", "", nil)
	if !strings.Contains(w.Body.String(), `"warnings":[]`) {
		t.Errorf("gateway without warnings = %s, want an empty warnings array", w.Body.String())
	}

	if strings.Contains(w.Body.String(), "intake_warning") {
		t.Errorf("gateway check without an intake warning = %s, want no intake_warning", w.Body.String())
	}

	st := decodeBody[status](t, w)
	expect(t, "gateway", st, status{Found: false, Selector: "agentgateway-portal.dev/key=true", KeyEntries: 1})

	deps := s.deps
	deps.IntakeWarning = "the intake does not check senders"
	mux := http.NewServeMux()
	Register(mux, deps)

	type warned struct {
		Selector      string `json:"selector"`
		IntakeWarning string `json:"intake_warning"`
	}

	w = do(t, mux, call{method: http.MethodGet, path: "/api/v1/gateway?gateway=staging", actor: admin})
	expect(t, "gateway with an intake warning", decodeBody[warned](t, w),
		warned{Selector: "agentgateway-portal.dev/key=true", IntakeWarning: "the intake does not check senders"})
}

func TestGateways(t *testing.T) {
	t.Parallel()

	s := newServer(t)

	w := s.admin(t, http.MethodGet, "/api/v1/gateways", "", nil)
	expect(t, "gateways", []any{w.Code, strings.TrimSpace(w.Body.String())}, []any{
		http.StatusOK,
		`{"gateways":[{"name":"default","display_name":"Production","default":true,"budgets":false},{"name":"staging","display_name":"Staging","default":false,"budgets":true}]}`,
	})

	w = s.admin(t, http.MethodPost, "/api/v1/keys?gateway=staging", fmt.Sprintf(createBody, "team-a"), nil)
	expect(t, "create on staging", w.Code, http.StatusCreated)

	var secrets corev1.SecretList
	if err := s.c.List(t.Context(), &secrets, client.InNamespace(s.staging)); err != nil || len(secrets.Items) != 1 || secrets.Items[0].Name != "vk-team-a-1" {
		t.Errorf("secrets of staging = %v, %v; want vk-team-a-1", secrets.Items, err)
	}

	type list struct {
		Gateway   string `json:"gateway"`
		Namespace string `json:"namespace"`
		Keys      []struct {
			Name string `json:"name"`
		} `json:"keys"`
	}

	def := decodeBody[list](t, s.admin(t, http.MethodGet, "/api/v1/keys", "", nil))
	expect(t, "default list", []any{def.Gateway, def.Namespace, len(def.Keys)}, []any{"default", s.ns, 0})

	stage := decodeBody[list](t, s.admin(t, http.MethodGet, "/api/v1/keys?revoked=true&gateway=staging", "", nil))
	expect(t, "staging list", []any{stage.Gateway, stage.Namespace, len(stage.Keys)}, []any{"staging", s.staging, 1})

	w = s.admin(t, http.MethodPost, "/api/v1/keys", fmt.Sprintf(createBody, "team-a"), nil)
	expect(t, "the same name on the default gateway", w.Code, http.StatusCreated)

	expect(t, "detail on staging", s.admin(t, http.MethodGet, "/api/v1/keys/team-a?gateway=staging", "", nil).Code, http.StatusOK)

	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/keys?gateway=nope", ""},
		{http.MethodGet, "/api/v1/keys/team-a?gateway=nope", ""},
		{http.MethodPost, "/api/v1/keys?gateway=nope", fmt.Sprintf(createBody, "team-b")},
		{http.MethodPost, "/api/v1/keys/team-a/revoke?gateway=nope", `{"reason":"r","confirm_name":"team-a"}`},
		{http.MethodPost, "/api/v1/keys/team-a/revoke-previous?gateway=nope", `{"reason":"r"}`},
		{http.MethodGet, "/api/v1/audit?gateway=nope", ""},
		{http.MethodGet, "/api/v1/gateway?gateway=nope", ""},
	} {
		w := s.admin(t, c.method, c.path, c.body, nil)
		expect(t, c.method+" "+c.path, []any{w.Code, decodeBody[errorBody](t, w).Error.Code}, []any{http.StatusNotFound, "unknown_gateway"})
	}

	audit := decodeBody[[]map[string]any](t, s.admin(t, http.MethodGet, "/api/v1/audit?gateway=staging", "", nil))
	expect(t, "audit of staging", len(audit), 1)

	s.usage.mu.Lock()
	asked := slices.Clone(s.usage.gateway)
	s.usage.mu.Unlock()

	if !slices.Contains(asked, "staging") || !slices.Contains(asked, "default") || slices.Contains(asked, "") {
		t.Errorf("usage asked for gateways %q, want default and staging and never all", asked)
	}
}

func TestDefuse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input, expected string
	}{
		{input: "=1+1", expected: "'=1+1"},
		{input: "+1", expected: "'+1"},
		{input: "-1", expected: "'-1"},
		{input: "@SUM(A1)", expected: "'@SUM(A1)"},
		{input: "\tx", expected: "'\tx"},
		{input: "team-a", expected: "team-a"},
		{input: "", expected: ""},
	}

	for _, tt := range tests {
		if got := defuse(tt.input); got != tt.expected {
			t.Errorf("defuse(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}
