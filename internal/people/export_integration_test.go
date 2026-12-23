//go:build integration

package people

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/keys"
)

func exportOf(t *testing.T, s *Service, p Person) string {
	t.Helper()

	var b bytes.Buffer
	if err := s.Export(t.Context(), p, false, func() io.Writer { return &b }); err != nil {
		t.Fatal(err)
	}

	if !json.Valid(b.Bytes()) || !strings.HasSuffix(b.String(), `,"complete":true}`) && !strings.HasSuffix(b.String(), ",\"complete\":true}\n") {
		t.Fatalf("the export is not valid JSON: %s", b.String())
	}

	return b.String()
}

func partOf(t *testing.T, export, name string) []map[string]any {
	t.Helper()

	var all map[string]json.RawMessage
	if err := json.Unmarshal([]byte(export), &all); err != nil {
		t.Fatal(err)
	}

	var out []map[string]any
	if err := json.Unmarshal(all[name], &out); err != nil {
		t.Fatalf("%s: %v in %s", name, err, all[name])
	}

	return out
}

func leftOut(m marked) []string {
	var out []string

	for _, path := range []string{
		"auth_session.id_token",
		"journal_event.tags", "journal_daily.tags", "journal_monthly.tags",
		"budget_raise.error", "budget_audit.error", "budget_carry_over.error",
		"alert.channel", "alert.error", "alert.real_model",
		"legacy", "group.purpose",
	} {
		out = append(out, m.mark(path))
	}

	for _, state := range []string{"revision.change.before", "revision.change.after"} {
		for _, field := range []string{"purpose", "costcenter", "models", "metadata", "alerts.channel"} {
			out = append(out, m.mark(state+"."+field))
		}
	}

	return out
}

func marksOf(m marked, text string) []string {
	found := regexp.MustCompile(m.prefix+`\.[a-z0-9_.]*[a-z0-9]`).FindAllString(text, -1)
	slices.Sort(found)

	return slices.Compact(found)
}

func TestExport_complete(t *testing.T) {
	t.Parallel()

	f := fill(t)
	stored := f.stored(t)

	for name, p := range map[string]struct {
		person    Person
		me, other marked
	}{
		"an admin's export of the first":  {anna.confirmed(), anna, bob},
		"the first's own export":          {Of(anna.actor()), anna, bob},
		"an admin's export of the second": {bob.confirmed(), bob, anna},
		"the second's own export":         {Of(bob.actor()), bob, anna},
	} {
		t.Run(name, func(t *testing.T) {
			export := exportOf(t, f.Service, p.person)
			marks := marksOf(p.me, stored)

			if len(marks) < 40 {
				t.Fatalf("only %d marks of the person are stored: %q", len(marks), marks)
			}

			for _, mark := range marks {
				quoted := regexp.MustCompile(regexp.QuoteMeta(mark) + `($|[^a-z0-9_.])`)

				switch held := quoted.MatchString(export); {
				case slices.Contains(leftOut(p.me), mark):
					if held {
						t.Errorf("%s is in the export, but belongs to what is left out", mark)
					}
				case !held:
					t.Errorf("%s is stored, but not in the export: export it, or add it to leftOut and to docs/personal-data.md", mark)
				}
			}

			for _, id := range []string{p.me.name, p.me.subject(), p.me.journalID(), p.me.email()} {
				if !strings.Contains(export, id) {
					t.Errorf("the export does not name %s", id)
				}
			}

			for _, other := range []marked{p.other, carla} {
				if i := strings.Index(strings.ToLower(export), other.prefix); i >= 0 {
					t.Errorf("the export names another person: …%s…", export[max(0, i-300):min(len(export), i+60)])
				}
			}

			for _, text := range []string{
				"the decision of [removed] [removed] [removed] [removed] for " + p.me.everyID(), "the decision of " + p.me.everyID() + " for [removed]",
				"the grant of [removed] [removed] [removed] [removed] for " + p.me.everyID(), "the grant of " + p.me.everyID() + " for [removed]",
			} {
				if !strings.Contains(export, text) {
					t.Errorf("the export does not hold %q", text)
				}
			}

			for _, secret := range []string{"sha256:", "keyHash", "token_hash", "id_token"} {
				if strings.Contains(export, secret) {
					t.Errorf("the export holds %s", secret)
				}
			}

			checkParts(t, export)
		})
	}
}

func checkParts(t *testing.T, export string) {
	t.Helper()

	for name, expected := range map[string]int{
		"sessions": 1, "keys": 6, "budget_requests": 2, "raises": 6, "budget_actions": 6, "carry_overs": 1, "budget_tiers": 1, "budget_amounts": 1, "budget_counters": 1,
		"alerts": 1, "person_requests": 1, "monthly_sums": 2, "daily_sums": 1, "calls": 1,
	} {
		if got := partOf(t, export, name); len(got) != expected {
			t.Errorf("%s = %d entries, want %d: %v", name, len(got), expected, got)
		}
	}

	seen := map[string]int{}
	for _, a := range partOf(t, export, "key_actions") {
		seen[fmt.Sprintf("%s by %s in %s", a["action"], a["by"], a["gateway"])]++
	}

	for _, gateway := range []string{"default", "remote"} {
		for action, n := range map[string]int{
			"created by admin in ": 3, "created by self in ": 3, "rotated by self in ": 1, "updated by self in ": 3, "updated by admin in ": 2,
			"owner_bound by portal in ": 1,
		} {
			if seen[action+gateway] != n {
				t.Errorf("%s%s = %d, want %d of %v", action, gateway, seen[action+gateway], n, seen)
			}
		}
	}

	if !strings.Contains(export, `"withheld":true`) || !strings.Contains(export, `"reason_withheld":true`) || !strings.Contains(export, `"texts_withheld":true`) {
		t.Error("the export does not mark what it withholds")
	}
}

type deadCluster struct{ Keys }

func (deadCluster) Held(context.Context) (keys.Held, error) {
	return keys.Held{}, errors.New("connection refused")
}

type stuckCluster struct {
	Keys

	entered, leave chan struct{}
}

func (c stuckCluster) Held(context.Context) (keys.Held, error) {
	close(c.entered)
	<-c.leave

	return keys.Held{}, nil
}

func neverBegins(t *testing.T) func() io.Writer {
	t.Helper()

	return func() io.Writer {
		t.Error("the answer began")

		return io.Discard
	}
}

type brokenPipe struct{ after int }

func (w *brokenPipe) Write(b []byte) (int, error) {
	if w.after -= len(b); w.after < 0 {
		return 0, io.ErrClosedPipe
	}

	return len(b), nil
}

func TestExport_incomplete(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	fillDatabase(t, pool)

	log := slog.New(slog.DiscardHandler)
	local := Gateway{Name: "default", Keys: keyService(t, newClient(t))}

	t.Run("a cluster does not answer", func(t *testing.T) {
		s := New(pool, []Gateway{local, {Name: "remote", Keys: deadCluster{}}}, nil, "EUR", log)

		err := s.Export(t.Context(), Of(anna.actor()), true, neverBegins(t))
		if u, ok := errors.AsType[*UnavailableError](err); !ok || u.Gateway != "remote" {
			t.Errorf("Export() = %v, want the gateway remote unavailable", err)
		}

		if _, err := s.Search(t.Context(), "anna"); err == nil {
			t.Error("Search() without a cluster succeeded")
		}

		before := recorded(t, s)
		if err := s.ExportFor(t.Context(), anna.confirmed(), bob.actor(), "case 1", true, func(int64) io.Writer { return neverBegins(t)() }); err == nil {
			t.Error("ExportFor() without a cluster succeeded")
		}

		if after := recorded(t, s); len(after) != len(before) {
			t.Errorf("an export that never began was recorded: %v", after)
		}
	})

	t.Run("the rate limit service does not answer", func(t *testing.T) {
		s := New(pool, []Gateway{local}, []BudgetGateway{budgetGateway(t, pool, "", true)}, "EUR", log)
		if _, ok := errors.AsType[*UnavailableError](s.Export(t.Context(), Of(anna.actor()), true, neverBegins(t))); !ok {
			t.Error("Export() did not report the gateway")
		}
	})

	t.Run("an object cannot be read", func(t *testing.T) {
		c := newClient(t)
		cm := &corev1.ConfigMap{Data: map[string]string{"revision.json": "{"}}
		cm.Name, cm.Namespace, cm.Labels = "vk-x.v1", namespace, map[string]string{keys.LabelRevision: "true", keys.LabelName: "x"}

		service := keyService(t, c)
		owner := identity.Contact{Kind: identity.ContactPerson, Email: anna.email()}
		_, _, err := service.Create(t.Context(), bob.actor(), keys.CreateInput{Name: "laptop", Settings: settings(owner, "p")})

		var secret corev1.Secret

		if err = errors.Join(err, c.Create(t.Context(), cm), c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: "vk-laptop-1"}, &secret)); err != nil {
			t.Fatal(err)
		}

		secret.Annotations[keys.AnnotationOwner] = `{"kind":"person","email":"anna@example.org"`
		if err := c.Update(t.Context(), &secret); err != nil {
			t.Fatal(err)
		}

		s := New(pool, []Gateway{{Name: "default", Keys: service}}, []BudgetGateway{budgetGateway(t, pool, "- units: x", false)}, "EUR", log)

		for _, m := range []marked{anna, bob} {
			export := exportOf(t, s, Of(m.actor()))

			for _, text := range []string{
				"1 revisions of gateway default cannot be read", "1 key Secrets of gateway default cannot be read",
				"The budget amounts of gateway default cannot be read",
			} {
				if !strings.Contains(export, text) {
					t.Errorf("the export of %s does not say %q: %s", m.name, text, export)
				}
			}

			if owned := partOf(t, export, "keys"); len(owned) > 0 {
				t.Errorf("a key whose owner cannot be read belongs to %s: %v", m.name, owned)
			}
		}
	})

	t.Run("the client goes away", func(t *testing.T) {
		s := New(pool, []Gateway{local}, nil, "EUR", log)

		if err := s.Export(t.Context(), Of(anna.actor()), false, func() io.Writer { return &brokenPipe{after: 100} }); !errors.Is(err, io.ErrClosedPipe) {
			t.Errorf("Export() = %v, want the write error", err)
		}

		err := s.ExportFor(t.Context(), anna.confirmed(), bob.actor(), "case 2", true, func(int64) io.Writer { return &brokenPipe{after: 100} })
		if last := recorded(t, s)[0]; err == nil || last.Reason != "case 2" || last.State != "failed" || last.Done == nil {
			t.Errorf("ExportFor() = %v, recorded %+v; want it failed", err, last)
		}
	})
}

func recorded(t *testing.T, s *Service) []personRequestRow {
	t.Helper()

	tx, err := s.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = tx.Rollback(context.WithoutCancel(t.Context())) }()

	out, err := collect[personRequestRow](t.Context(), tx, "records", "SELECT id, created_at, kind, state, done_at, actor, reason FROM person_request ORDER BY id DESC")
	if err != nil {
		t.Fatal(err)
	}

	return out
}

func TestExportFor_records(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	s := New(pool, []Gateway{{Name: "default", Keys: keyService(t, newClient(t))}}, nil, "EUR", slog.New(slog.DiscardHandler))

	var id int64

	if err := s.ExportFor(t.Context(), anna.confirmed(), bob.actor(), "case 2026-114", true, func(n int64) io.Writer {
		id = n

		return io.Discard
	}); err != nil {
		t.Fatal(err)
	}

	list := recorded(t, s)
	if len(list) != 1 || list[0].ID != id || list[0].State != "done" || list[0].Actor != bob.name || list[0].Reason != "case 2026-114" || list[0].Kind != "export" {
		t.Fatalf("recorded = %+v", list)
	}

	var row string
	if err := pool.QueryRow(t.Context(), "SELECT to_jsonb(p)::text FROM person_request p").Scan(&row); err != nil {
		t.Fatal(err)
	}

	if strings.Contains(row, "anna") {
		t.Errorf("the record names the person: %s", row)
	}

	if err := s.Export(t.Context(), Of(anna.actor()), true, func() io.Writer { return io.Discard }); err != nil || len(recorded(t, s)) != 1 {
		t.Errorf("an own export = %v, recorded %+v; want no record", err, recorded(t, s))
	}

	now := time.Now()
	if n, err := s.Trim(t.Context(), now, 13); err != nil || n != 0 {
		t.Errorf("Trim() of a new record = %d, %v", n, err)
	}

	if n, err := s.Trim(t.Context(), now.AddDate(0, 13, 1), 13); err != nil || n != 1 {
		t.Errorf("Trim() after 13 months = %d, %v; want 1", n, err)
	}
}

func TestExport_oneAtATime(t *testing.T) {
	t.Parallel()

	stuck := stuckCluster{entered: make(chan struct{}), leave: make(chan struct{})}
	s := New(freshPool(t), []Gateway{{Name: "default", Keys: stuck}}, nil, "EUR", slog.New(slog.DiscardHandler))
	first := make(chan error, 1)

	go func() { first <- s.Export(t.Context(), Of(anna.actor()), true, func() io.Writer { return io.Discard }) }()

	<-stuck.entered

	if err := s.Export(t.Context(), Of(bob.actor()), true, neverBegins(t)); !errors.Is(err, ErrBusy) {
		t.Errorf("a second export = %v, want ErrBusy", err)
	}

	s.gateways = nil
	if err := s.ExportFor(t.Context(), bob.confirmed(), anna.actor(), "r", true, func(int64) io.Writer { return io.Discard }); err != nil {
		t.Errorf("an admin's export beside one's own = %v", err)
	}

	close(stuck.leave)

	if err := <-first; err != nil {
		t.Errorf("the first export = %v", err)
	}
}

func TestExport_foreignIDs(t *testing.T) {
	t.Parallel()

	f := fill(t)

	for name, a := range map[string]identity.Actor{
		"another issuer":            {Name: "Eve", Subject: bob.subject(), Issuer: "https://other.example"},
		"an unverified address":     {Name: "Eve", Subject: "eve", Issuer: issuer},
		"a group of the keys":       {Name: "Eve", Subject: "eve", Issuer: issuer, Groups: []string{"team", bob.email()}},
		"an address of others too":  {Name: "Eve", Subject: "eve", Issuer: issuer, Email: strings.ToUpper(bob.email())},
		"a person id of a key name": {Name: "Eve", Subject: "eve", Issuer: issuer, Person: "laptop"},
	} {
		t.Run(name, func(t *testing.T) {
			export := exportOf(t, f.Service, Of(a))

			for _, part := range []string{
				"sessions", "budget_requests", "raises", "budget_actions", "budget_amounts", "alerts", "person_requests",
				"monthly_sums", "daily_sums", "calls",
			} {
				if got := partOf(t, export, part); len(got) > 0 {
					t.Errorf("%s = %v, want none", part, got)
				}
			}

			if strings.Contains(export, `"owner":{"who":"self"`) || strings.Contains(export, `"owner_before":{"who":"self"`) || strings.Contains(export, `"owner_after":{"who":"self"`) {
				t.Errorf("the export takes another person's keys for its own: %s", export)
			}

			for _, id := range []string{bob.name, bob.journalID(), bob.mark("")} {
				if strings.Contains(export, id) {
					t.Errorf("the export names %s: %s", id, export)
				}
			}
		})
	}
}

func TestSearch(t *testing.T) {
	t.Parallel()

	f := fill(t)

	for _, text := range []string{"ANNA@example.org", "anna ei", anna.subject(), anna.journalID()} {
		found, err := f.Search(t.Context(), " "+text+" ")
		if err != nil {
			t.Fatal(err)
		}

		if len(found.JournalIDs) != 1 || found.JournalIDs[0].ID != anna.journalID() || found.JournalIDs[0].Name != anna.name || found.JournalIDs[0].Calls != 2 ||
			found.JournalIDs[0].FirstMonth >= found.JournalIDs[0].LastMonth {
			t.Errorf("Search(%q) journal ids = %+v", text, found.JournalIDs)
		}

		if len(found.SignIns) != 1 || found.SignIns[0] != (FoundSignIn{
			Subject: anna.subject(), Issuer: issuer, Name: anna.name, Email: anna.email(), JournalID: anna.journalID(),
		}) {
			t.Errorf("Search(%q) sign-ins = %+v", text, found.SignIns)
		}

		var owned []string
		for _, o := range found.Owners {
			owned = append(owned, string(o.Kind)+" "+strings.Join(o.Keys, ","))
		}

		for _, key := range []string{"default/laptop", "remote/laptop", "default/filled", "default/laptop-group"} {
			if !strings.Contains(strings.Join(owned, " ")+",", key) {
				t.Errorf("Search(%q) owners = %q, want %s among them", text, owned, key)
			}
		}

		if found.Truncated {
			t.Errorf("Search(%q) is truncated", text)
		}
	}

	if found, err := f.Search(t.Context(), "nobody"); err != nil || len(found.JournalIDs)+len(found.SignIns)+len(found.Owners) != 0 {
		t.Errorf("Search(nobody) = %+v, %v", found, err)
	}

	for _, text := range []string{"", " a ", "an\x00na", strings.Repeat("a", MaxText+1)} {
		if _, err := f.Search(t.Context(), text); !errors.Is(err, ErrText) {
			t.Errorf("Search(%q) = %v, want ErrText", text, err)
		}
	}

	if _, err := f.pool.Exec(t.Context(), `INSERT INTO auth_session (token_hash, subject, issuer, name, admin, id_token, expires_at)
		SELECT sha256(n::text::bytea), 'many-' || n, 'https://id.example', 'Many', false, 'x', now() FROM generate_series(1, 60) n`); err != nil {
		t.Fatal(err)
	}

	if found, err := f.Search(t.Context(), "many"); err != nil || len(found.SignIns) != MaxResults || !found.Truncated {
		t.Errorf("Search(many) = %d sign-ins, truncated %t, %v", len(found.SignIns), found.Truncated, err)
	}
}

var _ client.Reader = budgetCluster{}
