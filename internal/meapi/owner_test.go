package meapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/kubetest"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

var env *kubetest.Env

func TestMain(m *testing.M) {
	e, err := kubetest.Start()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	env = e
	code := m.Run()

	if err := env.Stop(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}

	os.Exit(code)
}

var (
	keyValue = regexp.MustCompile(`^vk-[A-Za-z0-9_-]{43}$`)
	member   = identity.Actor{Name: "member", Subject: "sub-member", Issuer: issuer, Email: "member@example.org", Groups: []string{"employee", "search-team"}}
	member2  = identity.Actor{Name: "member2", Subject: "sub-member2", Issuer: issuer, Email: "member2@example.org", Groups: []string{"search-team"}}
	jane     = identity.Actor{Name: "jane", Subject: "sub-jane", Issuer: issuer, Email: "jane@example.org"}
	outsider = identity.Actor{Name: "outsider", Subject: "sub-outsider", Issuer: issuer, Email: "outsider@example.org", Groups: []string{"employee"}}
)

type gatedClient struct {
	client.Client

	mu   sync.Mutex
	gate func(obj client.Object)
}

func (g *gatedClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	g.mu.Lock()
	gate := g.gate
	g.mu.Unlock()

	if gate != nil {
		gate(obj)
	}

	return g.Client.Create(ctx, obj, opts...)
}

func (g *gatedClient) setGate(gate func(obj client.Object)) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.gate = gate
}

type ownerEnv struct {
	mux     *http.ServeMux
	writer  *gatedClient
	svc     map[string]*keys.Service
	clock   *clock
	created map[string]keys.Key
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.t
}

func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.t = t
}

func newOwnerEnv(t *testing.T) *ownerEnv {
	t.Helper()

	c, ns := env.Client(t)
	_, staging := env.Client(t)
	e := &ownerEnv{writer: &gatedClient{Client: c}, svc: map[string]*keys.Service{}, clock: &clock{t: now}, created: map[string]keys.Key{}}

	gateways := []Gateway{}

	for _, g := range []struct{ name, ns string }{{"default", ns}, {"staging", staging}} {
		svc, err := keys.New(e.writer, c, keys.Options{
			Namespace: g.ns, MaxMonthlyBudget: 500 * money.PerUnit, AlertChannels: []string{"team", "billing"}, Now: e.clock.Now,
		})
		if err != nil {
			t.Fatal(err)
		}

		e.svc[g.name] = svc
		gateways = append(gateways, Gateway{Name: g.name, BaseURL: "https://ai.example.org/v1", Keys: svc})
	}

	a := New(&fakeJournal{}, gateways, nil, slog.New(slog.DiscardHandler))
	a.now = e.clock.Now
	e.mux = http.NewServeMux()
	a.Register(e.mux)

	e.create(t, "default", "team-key", identity.Contact{Kind: identity.ContactGroup, Group: "search-team", Name: "Search team"})
	e.create(t, "default", "jane-key", identity.Contact{Kind: identity.ContactPerson, Email: "Jane@Example.org"})
	e.create(t, "default", "admin-key", identity.Contact{})
	e.create(t, "staging", "team-key", identity.Contact{Kind: identity.ContactGroup, Group: "billing-team"})

	return e
}

func (e *ownerEnv) create(t *testing.T, gateway, name string, owner identity.Contact) {
	t.Helper()

	in := keys.CreateInput{
		Name: name, Owner: owner, Purpose: "p", CostCenter: "CC-1", Models: []string{"low"}, MonthlyBudget: 10 * money.PerUnit,
		Expires: now.AddDate(0, 3, 0), Alerts: keys.Alerts{Channel: "team", BudgetThresholds: []int{50, 90}},
	}

	k, _, err := e.svc[gateway].Create(t.Context(), admin1, in)
	if err != nil {
		t.Fatal(err)
	}

	e.created[gateway+"/"+name] = k
}

func (e *ownerEnv) current(t *testing.T, gateway, name string) keys.Key {
	t.Helper()

	list, err := e.svc[gateway].List(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	for _, k := range list {
		if k.Name == name {
			return k
		}
	}

	return keys.Key{}
}

func (e *ownerEnv) state(t *testing.T, gateway, name string) string {
	t.Helper()

	revs, err := e.svc[gateway].Audit(t.Context(), keys.AuditFilter{Key: name})
	if err != nil {
		t.Fatal(err)
	}

	k := e.current(t, gateway, name)

	return fmt.Sprintf("%d revisions %s %v %+v", len(revs), k.ResourceVersion, k.Generations, k.Alerts)
}

func (e *ownerEnv) audit(t *testing.T, name string) []string {
	t.Helper()

	revs, err := e.svc["default"].Audit(t.Context(), keys.AuditFilter{Key: name})
	if err != nil {
		t.Fatal(err)
	}

	rows := make([]string, 0, len(revs))
	for _, r := range slices.Backward(revs) {
		rows = append(rows, fmt.Sprintf("%s %s %s %s %s %q", r.Action, r.Result, r.Actor, r.ActorSubject, r.ActorIssuer, r.Reason))
	}

	return rows
}

type request struct {
	method, path, body string
	actor              *identity.Actor
	headers            map[string]string
}

func send(t *testing.T, mux http.Handler, req request) *httptest.ResponseRecorder {
	t.Helper()

	r := httptest.NewRequestWithContext(t.Context(), req.method, req.path, strings.NewReader(req.body))
	if req.actor != nil {
		r = r.WithContext(identity.WithActor(r.Context(), *req.actor))
	}

	r.Header.Set(CSRFHeader, "1")

	for k, v := range req.headers {
		if v == "" {
			r.Header.Del(k)
		} else {
			r.Header.Set(k, v)
		}
	}

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)

	return w
}

func ifMatchOf(rv string) map[string]string {
	return map[string]string{"If-Match": `"` + rv + `"`}
}

func expectCode(t *testing.T, what string, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()

	got := ""
	if w.Code >= http.StatusBadRequest {
		got = errorCode(t, w)
	}

	if w.Code != status || got != code {
		t.Errorf("%s = %d %s, want %d %s", what, w.Code, w.Body, status, code)
	}
}

type ownerAction struct {
	method, suffix, body string
}

func actions(name string) []ownerAction {
	return []ownerAction{
		{http.MethodPost, "/rotate", `{"overlap_days":0,"reason":"r"}`},
		{http.MethodPost, "/revoke-previous", `{"reason":"r"}`},
		{http.MethodPost, "/revoke", `{"reason":"r","confirm_name":"` + name + `"}`},
		{http.MethodPatch, "", `{"alerts":{"channel":""},"reason":"r"}`},
	}
}

func (e *ownerEnv) refused(t *testing.T, what, gateway, name string, req request, status int, code string) {
	t.Helper()

	before := e.state(t, gateway, name)
	w := send(t, e.mux, req)

	if code == "" {
		if w.Code == http.StatusOK {
			t.Errorf("%s = 200 %s, want a refusal", what, w.Body)
		}
	} else {
		expectCode(t, what, w, status, code)
	}

	if after := e.state(t, gateway, name); after != before {
		t.Errorf("%s changed the key: %s, then %s", what, before, after)
	}
}

func TestOwner_othersKeys(t *testing.T) {
	t.Parallel()

	e := newOwnerEnv(t)
	formerMember := member
	formerMember.Groups = []string{"employee"}
	adminNotOwner := admin1
	adminNotOwner.Email = "someone-else@example.org"

	tricks := []struct {
		name    string
		query   string
		headers map[string]string
	}{
		{name: "plain"},
		{name: "owner in the query", query: "?owner=member@example.org&subject=sub-member&groups=search-team&email=jane@example.org"},
		{name: "headers", headers: map[string]string{
			"X-Forwarded-User": "jane", "X-Forwarded-Email": "jane@example.org", "X-Portal-Actor": "jane",
			"X-Remote-Group": "search-team", "Authorization": "Bearer x",
		}},
		{name: "the key's resource version", headers: ifMatchOf(e.created["default/jane-key"].ResourceVersion)},
	}

	for _, actor := range []identity.Actor{outsider, formerMember, member2, adminNotOwner} {
		for _, name := range []string{"jane-key", "admin-key"} {
			for _, trick := range tricks {
				for _, act := range actions(name) {
					what := fmt.Sprintf("%s %s%s as %s (%s)", act.method, name, act.suffix, actor.Name, trick.name)
					req := request{method: act.method, path: "/api/v1/me/keys/" + name + act.suffix + trick.query, body: act.body, actor: &actor, headers: trick.headers}
					e.refused(t, what, "default", name, req, http.StatusNotFound, "not_found")
				}
			}
		}
	}
}

func TestOwner_otherGatewayAndMissingKeys(t *testing.T) {
	t.Parallel()

	e := newOwnerEnv(t)

	for _, act := range actions("team-key") {
		req := request{method: act.method, path: "/api/v1/me/keys/team-key" + act.suffix + "?gateway=staging", body: act.body, actor: &member}
		e.refused(t, act.method+act.suffix+" of the other gateway's key of that name", "staging", "team-key", req, http.StatusNotFound, "not_found")
	}

	for _, name := range []string{"no-such-key", "Team-Key", "team-key.v1", "vk-team-key-1"} {
		for _, act := range actions(name) {
			w := send(t, e.mux, request{method: act.method, path: "/api/v1/me/keys/" + name + act.suffix, body: act.body, actor: &member})
			expectCode(t, act.method+" "+name+act.suffix, w, http.StatusNotFound, "not_found")
		}
	}
}

func TestOwner_bodies(t *testing.T) {
	t.Parallel()

	e := newOwnerEnv(t)
	bodies := []string{
		`{"reason":"r","owner":{"kind":"person","email":"outsider@example.org"}}`,
		`{"reason":"r","actor":"jane"}`,
		`{"alerts":{"channel":"billing"},"monthly_budget":"400","reason":"r"}`,
		`{"alerts":{"channel":"billing","budget_thresholds":[1]},"reason":"r"}`,
		`{"alerts":{"channel":"billing"},"owner":{"kind":"group","group":"other"},"reason":"r"}`,
		`{"alerts":{"channel":"billing"},"Reason":"r","reason":"r"}`,
		`{"reason":"r"}{"reason":"r"}`,
		`{"alerts":{"channel":"billing"}`,
		`{"alerts":null,"reason":"r"}`,
	}

	for _, body := range bodies {
		for _, act := range actions("jane-key") {
			req := request{method: act.method, path: "/api/v1/me/keys/jane-key" + act.suffix, body: body, actor: &jane, headers: ifMatchOf(e.created["default/jane-key"].ResourceVersion)}
			e.refused(t, act.method+act.suffix+" with "+body, "default", "jane-key", req, 0, "")
		}
	}
}

func TestOwner_groupMember(t *testing.T) {
	t.Parallel()

	e := newOwnerEnv(t)
	path := "/api/v1/me/keys/team-key"

	otherSpelling := identity.Actor{Name: "other spelling", Subject: "sub-other", Issuer: issuer, Groups: []string{"Search-Team", "/search-team"}}
	for _, act := range actions("team-key") {
		req := request{method: act.method, path: path + act.suffix, body: act.body, actor: &otherSpelling}
		e.refused(t, act.method+act.suffix+" as "+otherSpelling.Name, "default", "team-key", req, http.StatusNotFound, "not_found")
	}

	w := send(t, e.mux, request{method: http.MethodPost, path: path + "/rotate", body: `{"overlap_days":1,"reason":"leaked laptop"}`, actor: &member})
	expectCode(t, "rotate", w, http.StatusOK, "")

	rotated := decode[issuedJSON](t, w)
	tomorrow := now.Add(24 * time.Hour)

	if got := []any{keyValue.MatchString(rotated.Secret), rotated.Key.Previous, rotated.Key.Owner.Group, rotated.Key.SpendMonth}; fmt.Sprint(got) != fmt.Sprint([]any{true, &tomorrow, "search-team", (*money.Units)(nil)}) {
		t.Errorf("rotate = %+v, want a new value, the previous key until tomorrow and the group as owner", rotated.Key)
	}

	w = send(t, e.mux, request{method: http.MethodPost, path: path + "/revoke-previous", body: `{"reason":"handed out"}`, actor: &member})
	expectCode(t, "revoke-previous without If-Match", w, http.StatusPreconditionRequired, "precondition_required")

	w = send(t, e.mux, request{method: http.MethodPost, path: path + "/revoke-previous", body: `{"reason":"handed out"}`, actor: &member2, headers: ifMatchOf(rotated.Key.Version)})
	expectCode(t, "revoke-previous by another member", w, http.StatusOK, "")

	if decode[map[string]keyJSON](t, w)["key"].Previous != nil {
		t.Errorf("revoke-previous = %s, want no previous key", w.Body)
	}

	rv := strings.Trim(w.Header().Get("ETag"), `"`)

	w = send(t, e.mux, request{method: http.MethodPatch, path: path, body: `{"alerts":{"channel":"team"},"reason":"stale"}`, actor: &member, headers: ifMatchOf(e.created["default/team-key"].ResourceVersion)})
	expectCode(t, "a stale If-Match", w, http.StatusConflict, "conflict")

	for _, body := range []string{`{"alerts":{"channel":"admins"},"reason":"r"}`, `{"alerts":{"channel":"billing"}}`} {
		w = send(t, e.mux, request{method: http.MethodPatch, path: path, body: body, actor: &member, headers: ifMatchOf(rv)})
		expectCode(t, "PATCH "+body, w, http.StatusBadRequest, "invalid")
	}

	rv = expectAlerts(t, e, rv, "billing", "to billing", &keys.Alerts{Channel: "billing", BudgetThresholds: []int{50, 90}})
	rv = expectAlerts(t, e, rv, "", "quiet", nil)

	formerMember := member
	formerMember.Groups = []string{"employee"}

	w = send(t, e.mux, request{method: http.MethodPost, path: path + "/revoke", body: `{"reason":"r","confirm_name":"team-key"}`, actor: &formerMember})
	expectCode(t, "revoke after leaving the group", w, http.StatusNotFound, "not_found")

	w = send(t, e.mux, request{method: http.MethodPost, path: path + "/revoke", body: `{"reason":"project ended","confirm_name":"team-key"}`, actor: &member})
	expectCode(t, "revoke", w, http.StatusOK, "")

	for _, act := range actions("team-key") {
		w = send(t, e.mux, request{method: act.method, path: path + act.suffix, body: act.body, actor: &member, headers: ifMatchOf(rv)})
		expectCode(t, act.method+act.suffix+" on the revoked key", w, http.StatusNotFound, "not_found")
	}

	want := []string{
		fmt.Sprintf("created done admin1 %s %s %q", admin1.Subject, issuer, ""),
		fmt.Sprintf("rotated done member sub-member %s %q", issuer, "leaked laptop"),
		fmt.Sprintf("previous_revoked done member2 sub-member2 %s %q", issuer, "handed out"),
		fmt.Sprintf("updated refused member sub-member %s %q", issuer, "stale"),
		fmt.Sprintf("updated refused member sub-member %s %q", issuer, "r"),
		fmt.Sprintf("updated refused member sub-member %s %q", issuer, ""),
		fmt.Sprintf("updated done member sub-member %s %q", issuer, "to billing"),
		fmt.Sprintf("updated done member sub-member %s %q", issuer, "quiet"),
		fmt.Sprintf("revoked done member sub-member %s %q", issuer, "project ended"),
	}

	if rows := e.audit(t, "team-key"); !slices.Equal(rows, want) {
		t.Errorf("audit =\n%s\nwant\n%s", strings.Join(rows, "\n"), strings.Join(want, "\n"))
	}
}

func expectAlerts(t *testing.T, e *ownerEnv, rv, channel, reason string, want *keys.Alerts) string {
	t.Helper()

	body := fmt.Sprintf(`{"alerts":{"channel":%q},"reason":%q}`, channel, reason)
	w := send(t, e.mux, request{method: http.MethodPatch, path: "/api/v1/me/keys/team-key", body: body, actor: &member, headers: ifMatchOf(rv)})
	expectCode(t, "PATCH "+body, w, http.StatusOK, "")

	if got := decode[map[string]keyJSON](t, w)["key"].Alerts; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("PATCH %s alerts = %+v, want %+v", body, got, want)
	}

	return strings.Trim(w.Header().Get("ETag"), `"`)
}

func TestOwner_adminActsAsOwner(t *testing.T) {
	t.Parallel()

	e := newOwnerEnv(t)
	path := "/api/v1/me/keys/admin-key"

	w := send(t, e.mux, request{method: http.MethodPost, path: path + "/revoke", body: `{"reason":"r","confirm_name":"x"}`, actor: &admin1})
	expectCode(t, "revoke with another name", w, http.StatusBadRequest, "invalid")

	for _, act := range []ownerAction{
		{http.MethodPost, "/rotate", `{"overlap_days":1,"reason":"r"}`},
		{http.MethodPost, "/revoke-previous", `{"reason":"r"}`},
		{http.MethodPatch, "", `{"alerts":{"channel":"billing"},"reason":"r"}`},
		{http.MethodPost, "/revoke", `{"reason":"r","confirm_name":"admin-key"}`},
	} {
		rv := e.current(t, "default", "admin-key").ResourceVersion
		w = send(t, e.mux, request{method: act.method, path: path + act.suffix, body: act.body, actor: &admin1, headers: ifMatchOf(rv)})
		expectCode(t, act.method+act.suffix, w, http.StatusOK, "")
	}

	revs, err := e.svc["default"].Audit(t.Context(), keys.AuditFilter{Key: "admin-key"})
	if err != nil {
		t.Fatal(err)
	}

	got := make([]string, 0, len(revs))
	for _, r := range slices.Backward(revs) {
		got = append(got, fmt.Sprintf("%s %s %s as %s", r.Action, r.Result, r.Actor, r.ActorRole))
	}

	want := []string{
		"created done admin1 as admin", "revoked refused admin1 as owner", "rotated done admin1 as owner",
		"previous_revoked done admin1 as owner", "updated done admin1 as owner", "revoked done admin1 as owner",
	}
	if !slices.Equal(got, want) {
		t.Errorf("audit =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestOwner_person(t *testing.T) {
	t.Parallel()

	e := newOwnerEnv(t)
	revoke := `{"reason":"r","confirm_name":"jane-key"}`

	w := send(t, e.mux, request{method: http.MethodPost, path: "/api/v1/me/keys/jane-key/rotate", body: `{"reason":"routine"}`, actor: &jane})
	expectCode(t, "rotate with the default overlap", w, http.StatusOK, "")

	week := now.AddDate(0, 0, 7)
	if got := decode[issuedJSON](t, w); !keyValue.MatchString(got.Secret) || fmt.Sprint(got.Key.Previous) != fmt.Sprint(&week) {
		t.Errorf("rotate = %+v, want a value and the previous key for the default overlap of seven days", got.Key)
	}

	cases := []struct {
		what, path, body string
		actor            *identity.Actor
		headers          map[string]string
		status           int
		code             string
	}{
		{"an overlap not offered", "/rotate", `{"overlap_days":3,"reason":"r"}`, &jane, nil, http.StatusBadRequest, "invalid"},
		{"revoke without the name", "/revoke", `{"reason":"r","confirm_name":"jane"}`, &jane, nil, http.StatusBadRequest, "invalid"},
		{"without " + CSRFHeader, "/revoke", revoke, &jane, map[string]string{CSRFHeader: ""}, http.StatusForbidden, "csrf"},
		{"an unknown gateway", "/revoke?gateway=nowhere", revoke, &jane, nil, http.StatusNotFound, "unknown_gateway"},
		{"anonymous", "/revoke", revoke, nil, nil, http.StatusUnauthorized, "unauthenticated"},
		{"without a subject", "/revoke", revoke, &identity.Actor{Name: "jane", Email: "jane@example.org"}, nil, http.StatusUnauthorized, "unauthenticated"},
	}

	before := e.current(t, "default", "jane-key")

	for _, c := range cases {
		w = send(t, e.mux, request{method: http.MethodPost, path: "/api/v1/me/keys/jane-key" + c.path, body: c.body, actor: c.actor, headers: c.headers})
		expectCode(t, c.what, w, c.status, c.code)
	}

	if after := e.current(t, "default", "jane-key"); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("the refusals changed the key: %+v, then %+v", before, after)
	}

	e.clock.Set(now.AddDate(0, 3, 0))

	for _, act := range actions("jane-key") {
		rv := e.current(t, "default", "jane-key").ResourceVersion
		w = send(t, e.mux, request{method: act.method, path: "/api/v1/me/keys/jane-key" + act.suffix, body: act.body, actor: &jane, headers: ifMatchOf(rv)})
		expectCode(t, act.method+act.suffix+" on the expired key", w, http.StatusConflict, "conflict")

		if !strings.Contains(w.Body.String(), "the key has expired") {
			t.Errorf("%s on the expired key = %s, want it to say so", act.method+act.suffix, w.Body)
		}
	}
}

func TestOwner_concurrentRotations(t *testing.T) {
	t.Parallel()

	e := newOwnerEnv(t)
	arrived := make(chan struct{}, 2)
	both := make(chan struct{})

	var once sync.Once

	e.writer.setGate(func(obj client.Object) {
		if obj.GetName() != "vk-team-key-2" {
			return
		}

		arrived <- struct{}{}

		if len(arrived) == 2 {
			once.Do(func() { close(both) })
		}

		select {
		case <-both:
		case <-time.After(10 * time.Second):
		}
	})

	codes := make(chan int, 2)

	for _, actor := range []identity.Actor{member, member2} {
		go func() {
			w := send(t, e.mux, request{method: http.MethodPost, path: "/api/v1/me/keys/team-key/rotate", body: `{"overlap_days":0,"reason":"at once"}`, actor: &actor})
			codes <- w.Code
		}()
	}

	got := []int{<-codes, <-codes}
	slices.Sort(got)

	if !slices.Equal(got, []int{http.StatusOK, http.StatusConflict}) {
		t.Errorf("two owners rotating at once = %v, want one 200 and one 409", got)
	}

	if gens := e.current(t, "default", "team-key").Generations; len(gens) != 2 {
		t.Errorf("generations = %v, want the first and the one rotation that won", gens)
	}
}

func TestOwner_boundPerson(t *testing.T) {
	t.Parallel()

	e := newOwnerEnv(t)
	twin := identity.Actor{Name: "jane (guest)", Subject: "sub-jane-guest", Issuer: issuer, Email: "jane@example.org"}
	cleaner := keys.NewCleaner(e.svc["default"], func(context.Context) ([]identity.SignIn, error) {
		return []identity.SignIn{{Actor: jane, Since: now}}, nil
	}, slog.New(slog.DiscardHandler))

	if err := cleaner.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	k := e.current(t, "default", "jane-key")
	if k.Owner.Subject != jane.Subject || k.Owner.Issuer != issuer {
		t.Fatalf("owner = %+v, want it bound to jane's sign-in", k.Owner)
	}

	for _, act := range actions("jane-key") {
		req := request{method: act.method, path: "/api/v1/me/keys/jane-key" + act.suffix, body: act.body, actor: &twin, headers: ifMatchOf(k.ResourceVersion)}
		e.refused(t, act.method+act.suffix+" by another person with jane's e-mail address", "default", "jane-key", req, http.StatusNotFound, "not_found")
	}

	listed := func(a identity.Actor) []string {
		w := send(t, e.mux, request{method: http.MethodGet, path: "/api/v1/me/keys", actor: &a})
		expectCode(t, "GET /api/v1/me/keys as "+a.Name, w, http.StatusOK, "")

		return keyNames(decode[map[string][]keyJSON](t, w)["keys"])
	}

	renamed := jane
	renamed.Email = "jane.doe@example.org"

	if got := listed(twin); slices.Contains(got, "default/jane-key") {
		t.Errorf("keys of another person with jane's e-mail address = %v, want no jane-key", got)
	}

	if got := listed(renamed); !slices.Contains(got, "default/jane-key") {
		t.Errorf("keys of jane with a new e-mail address = %v, want jane-key", got)
	}

	w := send(t, e.mux, request{
		method: http.MethodPatch, path: "/api/v1/me/keys/jane-key", body: `{"alerts":{"channel":"billing"},"reason":"r"}`,
		actor: &renamed, headers: ifMatchOf(k.ResourceVersion),
	})
	expectCode(t, "PATCH by jane with a new e-mail address", w, http.StatusOK, "")
}

func TestOwner_ambiguousPerson(t *testing.T) {
	t.Parallel()

	e := newOwnerEnv(t)
	twin := identity.Actor{Name: "jane (guest)", Subject: "sub-jane-guest", Issuer: issuer, Email: "jane@example.org"}
	cleaner := keys.NewCleaner(e.svc["default"], func(context.Context) ([]identity.SignIn, error) {
		return []identity.SignIn{{Actor: jane, Since: now}, {Actor: twin, Since: now}}, nil
	}, slog.New(slog.DiscardHandler))

	if err := cleaner.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	k := e.current(t, "default", "jane-key")
	if !k.Owner.Ambiguous() {
		t.Fatalf("owner = %+v, want it marked ambiguous", k.Owner)
	}

	for _, actor := range []identity.Actor{jane, twin} {
		for _, act := range actions("jane-key") {
			req := request{method: act.method, path: "/api/v1/me/keys/jane-key" + act.suffix, body: act.body, actor: &actor, headers: ifMatchOf(k.ResourceVersion)}
			e.refused(t, act.method+act.suffix+" of the ambiguous key as "+actor.Name, "default", "jane-key", req, http.StatusNotFound, "not_found")
		}

		w := send(t, e.mux, request{method: http.MethodGet, path: "/api/v1/me/keys", actor: &actor})
		if got := keyNames(decode[map[string][]keyJSON](t, w)["keys"]); slices.Contains(got, "default/jane-key") {
			t.Errorf("keys of %s = %v, want no ambiguous jane-key", actor.Name, got)
		}
	}
}
