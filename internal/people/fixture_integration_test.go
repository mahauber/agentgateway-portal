//go:build integration

package people

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/mahauber/agentgateway-portal/internal/auth"
	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

const (
	issuer    = "https://id.example"
	namespace = "ai-gateway"
)

type marked struct{ prefix, name string }

var (
	anna  = marked{prefix: "anna", name: "Anna Eins"}
	bob   = marked{prefix: "bob", name: "Bob Zwei"}
	carla = marked{prefix: "carla", name: "Carla Drei"}
)

func (m marked) subject() string         { return m.prefix + "-subject" }
func (m marked) journalID() string       { return m.prefix + "-journal" }
func (m marked) email() string           { return m.prefix + "@example.org" }
func (m marked) mark(path string) string { return m.prefix + "." + strings.ToLower(path) }
func (m marked) everyID() string {
	return strings.Join([]string{m.name, m.subject(), m.journalID(), m.email()}, " ")
}

func (m marked) actor() identity.Actor {
	return identity.Actor{Name: m.name, Subject: m.subject(), Issuer: issuer, Email: m.email(), Person: m.journalID(), Groups: []string{"team"}}
}

func (m marked) confirmed() Person {
	return Person{JournalIDs: []string{m.journalID()}, SignIns: []SignIn{{Subject: m.subject(), Issuer: issuer}}, Emails: []string{m.email()}}
}

func adminExec(t *testing.T, admin, sql string) {
	t.Helper()

	ctx := context.Background()

	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}

	_, err = conn.Exec(ctx, sql)
	if err = errors.Join(err, conn.Close(ctx)); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func freshPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	return freshDatabase(t, "")
}

func freshDatabase(t *testing.T, options string) *pgxpool.Pool {
	t.Helper()

	admin := os.Getenv("TEST_DATABASE_URL")
	if admin == "" {
		t.Skip("TEST_DATABASE_URL is not set; run mise run test:db")
	}

	name := "people_test_" + strings.ToLower(rand.Text())
	adminExec(t, admin, "CREATE DATABASE "+name+options)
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

	log := slog.New(slog.DiscardHandler)
	if err := errors.Join(journal.Migrate(t.Context(), pool, log, focus.Migrations()), auth.Migrate(t.Context(), pool, log)); err != nil {
		t.Fatal(err)
	}

	if _, err := journal.New(pool, journal.Retention{EventMonths: 1, DailyMonths: 13}).Maintain(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}

	return pool
}

type values map[string]any

type column struct {
	name     string
	dataType string
	required bool
}

func columnsOf(t *testing.T, pool *pgxpool.Pool) map[string][]column {
	t.Helper()

	rows, err := pool.Query(t.Context(), `SELECT c.table_name, c.column_name, c.data_type, c.is_nullable = 'NO' AND c.column_default IS NULL
		FROM information_schema.columns c JOIN pg_class p ON p.oid = format('%I.%I', c.table_schema, c.table_name)::regclass
		WHERE c.table_schema = 'public' AND p.relkind IN ('r', 'p') AND NOT p.relispartition AND c.table_name <> 'schema_migration'
			AND c.is_identity = 'NO' AND c.is_generated = 'NEVER'
		ORDER BY c.table_name, c.ordinal_position`)
	if err != nil {
		t.Fatal(err)
	}

	out := map[string][]column{}

	var (
		table string
		c     column
	)

	if _, err := pgx.ForEachRow(rows, []any{&table, &c.name, &c.dataType, &c.required}, func() error {
		out[table] = append(out[table], c)

		return nil
	}); err != nil {
		t.Fatal(err)
	}

	return out
}

func insert(t *testing.T, pool *pgxpool.Pool, columns map[string][]column, m marked, table string, given values) string {
	t.Helper()

	var (
		names, places []string
		args          []any
	)

	for _, c := range columns[table] {
		v, ok := given[c.name]

		if !ok {
			mark := m.mark(table + "." + c.name)

			switch {
			case c.dataType == "text":
				v = mark
			case c.dataType == "ARRAY":
				v = []string{mark}
			case c.dataType == "jsonb":
				v = map[string]string{"project": mark}
			case !c.required:
				continue
			case strings.Contains(c.dataType, "timestamp"):
				v = time.Now()
			default:
				v = 1
			}
		}

		args = append(args, v)
		names, places = append(names, c.name), append(places, "$"+strconv.Itoa(len(args)))
	}

	row := ""

	if err := pool.QueryRow(t.Context(), fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) RETURNING to_jsonb(%s)->>'id'",
		table, strings.Join(names, ", "), strings.Join(places, ", "), table), args...).Scan(&nullable{&row}); err != nil {
		t.Fatalf("insert into %s: %v", table, err)
	}

	return row
}

type nullable struct{ s *string }

func (n *nullable) Scan(v any) error {
	if s, ok := v.(string); ok {
		*n.s = s
	}

	return nil
}

func with(base, more values) values {
	out := maps.Clone(base)
	maps.Copy(out, more)

	return out
}

func number(t *testing.T, id string) int64 {
	t.Helper()

	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		t.Fatal(err)
	}

	return n
}

func actedBy(prefix string, m marked) values {
	return values{prefix: m.name, prefix + "_subject": m.subject(), prefix + "_issuer": issuer}
}

func fillDatabase(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()

	columns := columnsOf(t, pool)
	now := time.Now().UTC()
	month := now.Format("2006-01")
	filled := map[string]bool{}

	add := func(m marked, table string, given values) string {
		filled[table] = true

		return insert(t, pool, columns, m, table, given)
	}

	for _, p := range [][2]marked{{anna, bob}, {bob, anna}} {
		me, other := p[0], p[1]
		about := func(path string) string { return me.mark(path) + " for " + other.everyID() }
		target := values{"gateway": "default", "month": month, "target_kind": "budget", "descriptor": []string{"tier", "user"}}
		mine := with(target, values{"budget_values": []string{"small", me.journalID()}})

		hash := make([]byte, 32)
		copy(hash, me.prefix)
		add(me, "auth_session", values{
			"token_hash": hash, "subject": me.subject(), "issuer": issuer, "name": me.name, "email": me.email(), "admin": false,
			"person_id": me.journalID(), "expires_at": now.Add(time.Hour),
		})

		caller := values{"caller_kind": "person", "caller_id": me.journalID(), "caller_name": me.name}
		add(me, "journal_event", with(caller, values{"occurred_at": now}))
		add(me, "journal_daily", with(caller, values{"day": now}))
		add(me, "journal_monthly", with(caller, values{"month": time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)}))

		for _, kind := range []string{"virtual_key", "agent"} {
			same := values{"caller_kind": kind, "caller_id": me.journalID()}
			add(carla, "journal_event", with(same, values{"occurred_at": now, "request_id": carla.mark(kind) + me.prefix}))
			add(carla, "journal_daily", with(same, values{"day": now}))
			add(carla, "journal_monthly", with(same, values{"month": time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)}))
		}

		for _, entry := range []string{"tier", "cost_center"} {
			foreign := with(target, values{"descriptor": []string{entry, "user"}, "budget_values": []string{me.journalID(), carla.journalID()}})
			add(carla, "budget_request", with(with(foreign, actedBy("requester", carla)), values{
				"units": 1, "state": "open", "decided_at": nil, "decider": "", "decider_subject": "", "decider_issuer": "", "decision": "",
			}))
			add(carla, "budget_raise", with(with(foreign, actedBy("actor", carla)), values{
				"requested_units": 1, "units": 1, "counter_units": 1, "state": "applied", "done_at": now, "idempotency_key": nil, "request_id": nil,
			}))
			add(carla, "budget_audit", with(with(foreign, actedBy("actor", carla)), values{
				"kind": "amount", "target_kind": nil, "result": "done", "request_id": nil,
			}))
		}

		asked := with(with(mine, actedBy("requester", me)), values{
			"units": 100_000, "state": "declined", "decided_at": now, "reason": about("budget_request.reason"),
			"decision": "the decision of " + other.everyID() + " for " + me.everyID(),
		})
		request := add(me, "budget_request", with(asked, actedBy("decider", other)))
		requestID := number(t, request)

		raise := with(with(mine, actedBy("actor", other)), values{"requested_units": 1, "units": 1, "counter_units": 1, "state": "applied", "done_at": now, "idempotency_key": nil})
		add(me, "budget_raise", with(raise, values{"request_id": requestID, "reason": "the grant of " + other.everyID() + " for " + me.everyID()}))
		add(me, "budget_raise", with(raise, values{"request_id": nil, "reason": other.mark("budget_raise.on_the_person")}))
		add(me, "budget_raise", with(with(raise, actedBy("actor", me)), values{
			"request_id": nil, "budget_values": []string{"small", other.journalID()}, "reason": about("budget_raise.own"),
		}))

		audit := with(mine, values{"kind": "request", "result": "done", "request_id": requestID})
		add(me, "budget_audit", with(with(audit, actedBy("actor", me)), values{"reason": about("budget_audit.reason")}))
		add(me, "budget_audit", with(with(audit, actedBy("actor", other)), values{"kind": "decline", "reason": other.mark("budget_audit.decline")}))
		add(me, "budget_audit", with(with(audit, actedBy("actor", other)), values{
			"kind": "amount", "target_kind": nil, "request_id": nil, "reason": other.mark("budget_audit.amount"),
		}))

		add(me, "budget_audit", with(audit, values{
			"kind": "carry_over", "actor": "portal", "actor_subject": "", "actor_issuer": "", "request_id": nil,
			"reason": me.mark("budget_audit.carry_over"),
		}))
		add(me, "budget_carry_over", values{
			"gateway": "default", "month": month, "person": me.journalID(), "units": 1, "counter_units": 0, "state": "applied", "done_at": now,
		})
		add(me, "journal_tier", values{
			"month": time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC), "caller_id": me.journalID(),
		})

		add(carla, "budget_request", with(target, with(actedBy("requester", carla), values{
			"target_kind": "key", "descriptor": []string{}, "budget_values": []string{me.journalID()}, "units": 1, "state": "open", "decided_at": nil,
			"decider": "", "decider_subject": "", "decider_issuer": "", "decision": "",
		})))

		add(me, "alert", values{
			"rule": "budget_request", "subject": request, "month": now, "status": "sent",
			"message": me.name + " asks for more, " + about("alert.message"),
		})
		add(me, "person_request", with(actedBy("actor", me), values{
			"kind": "export", "state": "done", "done_at": now, "reason": about("person_request.reason"),
			"erased_id": nil, "actions": nil, "ids": nil, "counts": struct{}{}, "remaining": struct{}{}, "errors": struct{}{},
		}))
	}

	for table := range columns {
		if !filled[table] {
			t.Errorf("the table %s is not filled here: decide whether it can name a person, and add it to the export", table)
		}
	}
}

func newClient(t *testing.T) client.Client {
	t.Helper()

	return fake.NewClientBuilder().Build()
}

func keyService(t *testing.T, c client.Client) *keys.Service {
	t.Helper()

	s, err := keys.New(c, c, keys.Options{Namespace: namespace, MetadataNames: []string{"project"}, AlertChannels: []string{"team"}})
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func settings(owner identity.Contact, purpose string) keys.Settings {
	return keys.Settings{
		Owner: owner, Purpose: purpose, Models: []string{"high"}, MonthlyBudget: 100_000, Expires: time.Now().Add(24 * time.Hour),
		RequestsPerMinute: 1, TokensPerMinute: 1, Metadata: map[string]string{"project": "neutral"}, CostCenter: "cc",
	}
}

func fillText(v reflect.Value, given map[string]string, m marked, path string) {
	switch v.Kind() { //nolint:exhaustive // the default stops on a kind no field has today
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fillText(v.Elem(), given, m, path)
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[time.Time]() {
			v.Set(reflect.ValueOf(time.Now().UTC().Truncate(time.Second)))

			return
		}

		for i := range v.NumField() {
			if f := v.Type().Field(i); f.IsExported() {
				fillText(v.Field(i), given, m, path+"."+strings.ToLower(f.Name))
			}
		}
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Int {
			return
		}

		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillText(v.Index(0), given, m, path)
	case reflect.Map:
		v.Set(reflect.ValueOf(map[string]string{"project": m.mark(path)}))
	case reflect.String:
		text, ok := given[path]
		if !ok {
			text = m.mark(path)
		}

		v.SetString(text)
	case reflect.Int, reflect.Int64:
		v.SetInt(1)
	default:
		panic("fill " + path + " of kind " + v.Kind().String())
	}
}

func addRevision(t *testing.T, c client.Client, number int, m marked, given map[string]string) {
	t.Helper()

	var r keys.Revision

	fillText(reflect.ValueOf(&r).Elem(), given, m, "revision")

	r.Number = number

	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}

	cm := &corev1.ConfigMap{Data: map[string]string{"revision.json": string(b)}}
	cm.Name, cm.Namespace = fmt.Sprintf("vk-filled.v%d", number), namespace
	cm.Labels = map[string]string{keys.LabelRevision: "true", keys.LabelName: "filled"}

	if err := c.Create(t.Context(), cm); err != nil {
		t.Fatal(err)
	}
}

func revisionOf(actor, before, after marked, reason string) map[string]string {
	given := map[string]string{
		"revision.actor": actor.name, "revision.actorsubject": actor.subject(), "revision.actorissuer": issuer,
		"revision.actorrole": "admin", "revision.action": "updated", "revision.result": "done",
		"revision.reason": reason, "revision.message": strings.Replace(reason, ".reason", ".message", 1),
	}

	for state, m := range map[string]marked{"revision.change.before": before, "revision.change.after": after} {
		given[state+".budgetmode"] = "hard"

		given[state+".owner.kind"], given[state+".owner.group"] = "person", ""
		given[state+".owner.email"], given[state+".owner.name"] = m.email(), m.name
		given[state+".owner.subject"], given[state+".owner.issuer"] = m.subject(), issuer
		given[state+".signins.subject"], given[state+".signins.issuer"], given[state+".signins.name"] = m.subject(), issuer, m.name
	}

	return given
}

func fillCluster(t *testing.T, c client.Client, gateway string) {
	t.Helper()

	s := keyService(t, c)
	ctx := t.Context()

	must := func(err error) {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}
	}

	for i, p := range [][2]marked{{anna, bob}, {bob, anna}} {
		me, other := p[0], p[1]
		name := []string{"laptop", "desktop"}[i]
		about := func(path string) string { return me.mark(gateway+"."+path) + " for " + other.everyID() }
		owner := identity.Contact{Kind: identity.ContactPerson, Email: me.email(), Name: me.name}

		_, _, err := s.Create(ctx, other.actor(), keys.CreateInput{Name: name, Settings: settings(owner, about("purpose"))})
		must(err)

		_, _, err = s.Rotate(ctx, me.actor(), name, keys.RotateInput{Overlap: 24 * time.Hour, Reason: about("rotate.reason"), AsOwner: true})
		must(err)

		_, err = s.Edit(ctx, me.actor(), name, "stale", keys.EditInput{Reason: about("refused.reason"), Purpose: new("x")})
		if err == nil {
			t.Fatal("an edit of a stale key was not refused")
		}

		_, _, err = s.Create(ctx, me.actor(), keys.CreateInput{
			Name: name + "-legacy", Settings: settings(identity.Contact{Kind: identity.ContactPerson, Email: other.email()}, other.mark("legacy")),
		})
		must(err)

		var legacy corev1.Secret

		must(c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: "vk-" + name + "-legacy-1"}, &legacy))
		delete(legacy.Annotations, keys.AnnotationOwner)
		legacy.Annotations[keys.AnnotationPurpose] = about("legacy.purpose")
		must(c.Update(ctx, &legacy))

		_, _, err = s.Create(ctx, other.actor(), keys.CreateInput{
			Name:     name + "-group",
			Settings: settings(identity.Contact{Kind: identity.ContactGroup, Group: "team", Email: me.email()}, other.mark("group.purpose")),
		})
		must(err)

		addRevision(t, c, 10*i+1, me, revisionOf(me, me, other, about(gateway+".filled.own.reason")))
		addRevision(t, c, 10*i+2, other, revisionOf(other, other, me, other.mark("filled.reason")))
	}

	loop := keys.NewCleaner(s, func(context.Context) ([]identity.SignIn, error) {
		since := time.Now().Add(time.Hour)

		return []identity.SignIn{{Actor: anna.actor(), Since: since}, {Actor: bob.actor(), Since: since}}, nil
	}, slog.New(slog.DiscardHandler))
	must(loop.RunOnce(ctx))
	checkSecretFields(t, c)
}

func checkSecretFields(t *testing.T, c client.Client) {
	t.Helper()

	known := []string{
		keys.AnnotationPurpose, keys.AnnotationCreatedBy, keys.AnnotationCreatedAt, keys.AnnotationReason, keys.AnnotationOwner,
		keys.AnnotationAlerts, keys.AnnotationRotationInterval,
		"name", "models", "issued", "expires", "cost_center", "monthly_budget_units", "requests_per_minute", "tokens_per_minute",
		"budget_mode", "throttle_requests_per_minute", "tags",
	}

	var list corev1.SecretList
	if err := c.List(t.Context(), &list); err != nil {
		t.Fatal(err)
	}

	for _, s := range list.Items {
		fields := slices.Collect(maps.Keys(s.Annotations))

		for _, data := range s.Data {
			var entry struct {
				Metadata map[string]any `json:"metadata"`
			}

			if err := json.Unmarshal(data, &entry); err != nil {
				t.Fatal(err)
			}

			fields = slices.AppendSeq(fields, maps.Keys(entry.Metadata))
		}

		for _, f := range fields {
			if !slices.Contains(known, f) {
				t.Errorf("the key Secret holds %s: decide whether it can name a person, and add it to the export", f)
			}
		}
	}
}

type budgetCluster struct{ configMaps map[string]corev1.ConfigMap }

func (b budgetCluster) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return errors.New("not used")
}

func (b budgetCluster) Get(_ context.Context, key client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	if u, ok := obj.(*unstructured.Unstructured); ok {
		u.Object = map[string]any{"spec": map[string]any{"traffic": map[string]any{"rateLimit": map[string]any{"global": map[string]any{
			"backendRef": map[string]any{"kind": "Service", "name": "ratelimit", "port": int64(8081)}, "domain": "budgets",
			"descriptors": []any{map[string]any{"unit": "Tokens", "cost": "c", "entries": []any{
				map[string]any{"name": "tier", "expression": "tier"}, map[string]any{"name": "user", "expression": "jwt.sub"},
			}}},
		}}}}}

		return nil
	}

	cm, ok := b.configMaps[key.Name]
	if !ok {
		return apierrors.NewNotFound(corev1.Resource("configmaps"), key.Name)
	}

	if out, ok := obj.(*corev1.ConfigMap); ok {
		*out = cm
	}

	return nil
}

type counters struct {
	down bool
}

func (c counters) Addresses(context.Context) ([]string, error) {
	if c.down {
		return nil, errors.New("connection refused")
	}

	return []string{"10.0.0.1:8081"}, nil
}

func (counters) Check(context.Context, string, string, []ratelimit.Entry) (ratelimit.Answer, error) {
	return ratelimit.Answer{}, errors.New("not used")
}

func (counters) CheckMany(_ context.Context, _, _ string, descriptors [][]ratelimit.Entry) ([]ratelimit.Answer, error) {
	out := make([]ratelimit.Answer, len(descriptors))
	for i := range out {
		out[i] = ratelimit.Answer{Limit: new(uint32(500_000)), Monthly: true, Remaining: 123_000}
	}

	return out, nil
}

func budgetGateway(t *testing.T, pool *pgxpool.Pool, amounts string, down bool) BudgetGateway {
	t.Helper()

	descriptor := []string{"tier", "user"}
	set := budgets.Settings{
		Gateway: "default", Namespace: namespace, Policies: []budgets.PolicyRef{{Namespace: namespace, Name: "people"}}, UnitsPerCurrencyUnit: 100_000,
		Entries:   map[string]budgets.Mapping{"tier": {Field: budgets.Tier}, "user": {Field: budgets.Caller}, "cost_center": {Field: budgets.CostCenter}},
		RateLimit: budgets.RateLimit{Namespace: namespace, Name: "rendered"},
	}

	dims := []budgets.Dimension{{Entries: []budgets.Entry{{Name: "tier", Field: budgets.Tier}, {Name: "user", Field: budgets.Caller}}}}
	cfg, _ := budgets.Render("budgets", dims, nil, []budgets.Amount{{Descriptor: descriptor, Values: []string{"small"}, Units: 500_000}})

	file, err := cfg.File()
	if err != nil {
		t.Fatal(err)
	}

	r := budgetCluster{configMaps: map[string]corev1.ConfigMap{
		"rendered":         {Data: map[string]string{budgets.ConfigFile: string(file)}},
		set.DefaultsName(): {Data: map[string]string{budgets.AmountsFile: amounts}},
	}}
	store := journal.New(pool, journal.Retention{EventMonths: 1, DailyMonths: 13})

	return BudgetGateway{Usage: budgets.NewUsage(set, r, r, store, counters{down: down}), Amounts: budgets.NewStore(set, r, nil)}
}

func amountsOf(people ...marked) string {
	var b strings.Builder

	for i, m := range people {
		fmt.Fprintf(&b, "- descriptor: [tier, user]\n  values: [small, %s]\n  units: %d\n", m.journalID(), 777_000+i)
	}

	return b.String()
}

type filled struct {
	*Service

	pool    *pgxpool.Pool
	objects []client.Client
}

func fill(t *testing.T) filled {
	t.Helper()

	pool := freshPool(t)
	fillDatabase(t, pool)

	local, remote := newClient(t), newClient(t)
	fillCluster(t, local, "default")
	fillCluster(t, remote, "remote")

	s := New(pool, []Gateway{{Name: "default", Keys: keyService(t, local)}, {Name: "remote", Keys: keyService(t, remote)}},
		[]BudgetGateway{budgetGateway(t, pool, amountsOf(anna, bob), false)}, "EUR", slog.New(slog.DiscardHandler))

	return filled{Service: s, pool: pool, objects: []client.Client{local, remote}}
}

func (f filled) stored(t *testing.T) string {
	t.Helper()

	var b strings.Builder

	for _, table := range slices.Sorted(maps.Keys(columnsOf(t, f.pool))) {
		rows, err := f.pool.Query(t.Context(), "SELECT to_jsonb(t)::text FROM "+table+" t")
		if err != nil {
			t.Fatal(err)
		}

		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}

		slices.Sort(lines)
		b.WriteString(strings.Join(append(lines, ""), "\n"))
	}

	return b.String() + f.objectsStored(t)
}

func (f filled) objectsStored(t *testing.T) string {
	t.Helper()

	var b strings.Builder

	for _, c := range f.objects {
		var (
			secrets   corev1.SecretList
			revisions corev1.ConfigMapList
		)

		if err := errors.Join(c.List(t.Context(), &secrets), c.List(t.Context(), &revisions)); err != nil {
			t.Fatal(err)
		}

		for _, s := range secrets.Items {
			for _, k := range slices.Sorted(maps.Keys(s.Annotations)) {
				fmt.Fprintf(&b, "%s %s\n", k, s.Annotations[k])
			}

			for _, v := range s.Data {
				b.Write(append(v, '\n'))
			}
		}

		for _, cm := range revisions.Items {
			b.WriteString(cm.Data["revision.json"] + "\n")
		}
	}

	return b.String()
}
