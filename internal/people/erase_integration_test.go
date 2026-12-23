//go:build integration

package people

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/keys"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func quietLog() *slog.Logger { return slog.New(slog.DiscardHandler) }

func execAll(t *testing.T, pool *pgxpool.Pool, statements ...string) {
	t.Helper()

	for _, sql := range statements {
		if _, err := pool.Exec(t.Context(), sql); err != nil {
			t.Fatalf("%.80s: %v", sql, err)
		}
	}
}

func settleJournal(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()

	execAll(t, pool,
		`CREATE TABLE copied AS TABLE journal_daily`,
		`TRUNCATE journal_daily, journal_monthly`,
		`INSERT INTO journal_daily SELECT * FROM copied`,
		`UPDATE copied SET day = date_trunc('month', day::timestamp)::date - 3`,
		`INSERT INTO journal_daily SELECT * FROM copied`,
		`DROP TABLE copied`,
	)
}

type clocked struct {
	filled

	at time.Time
}

func (c *clocked) now() time.Time { return c.at }

func fillToErase(t *testing.T) *clocked {
	t.Helper()

	c := &clocked{filled: fill(t), at: time.Now().Add(48 * time.Hour)}
	settleJournal(t, c.pool)
	c.Service.now = c.now

	return c
}

func (c *clocked) start(t *testing.T, p Person, actions Actions) Erasure {
	t.Helper()

	e, err := c.StartErasure(t.Context(), p, actions, "Case 2026-114", carla.actor())
	if err != nil {
		t.Fatal(err)
	}

	return e
}

func (c *clocked) byID(t *testing.T, id int64) Erasure {
	t.Helper()

	list, err := c.Erasures(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	i := slices.IndexFunc(list, func(e Erasure) bool { return e.ID == id })
	if i < 0 {
		t.Fatalf("erasure %d is not in the list", id)
	}

	if list[i].ErasedID != "" {
		t.Errorf("the list shows the random id of erasure %d", id)
	}

	return list[i]
}

func (c *clocked) toTheEnd(t *testing.T, id int64) Erasure {
	t.Helper()

	for range 40 {
		if err := c.Erase(t.Context()); err != nil {
			t.Fatal(err)
		}

		if e := c.byID(t, id); e.State != "open" {
			return e
		}

		c.at = c.at.Add(time.Hour)
	}

	t.Fatal("the erasure does not end")

	return Erasure{}
}

func totals(t *testing.T, pool *pgxpool.Pool, merged bool) map[string][]string {
	t.Helper()

	out := map[string][]string{}

	for _, view := range []string{"journal_daily", "journal_monthly", "usage_monthly", "focus_v1_4", "focus_v1_5"} {
		numbers := listOf[string](t, pool, `SELECT column_name FROM information_schema.columns
			WHERE table_name = $1 AND data_type IN ('numeric', 'bigint') ORDER BY 1`, view)

		sums := make([]string, 0, len(numbers))
		for _, n := range numbers {
			sums = append(sums, `sum("`+n+`")::numeric::text`)
		}

		drop := append(slices.Clone(numbers), "caller_id", "caller", "caller_name", "last_call_at", "PrincipalId", "Tags")
		if merged {
			drop = append(drop, "ChargeDescription")
		}

		tags := `('' || '')`
		if strings.HasPrefix(view, "focus") {
			tags = `("Tags"::jsonb - 'agentgateway/caller')::text`
			if merged {
				tags = `("Tags"::jsonb - 'agentgateway/caller' - 'agentgateway/unpriced')::text`
			}
		}

		out[view] = listOf[string](t, pool, `SELECT concat_ws(' | ', (to_jsonb(v) - $1::text[])::text, `+tags+`, `+strings.Join(sums, ", ")+`)
			FROM `+view+` v GROUP BY to_jsonb(v) - $1::text[], `+tags+` ORDER BY 1`, drop)
		if len(out[view]) == 0 {
			t.Fatalf("%s is empty", view)
		}
	}

	return out
}

func listOf[T any](t *testing.T, pool *pgxpool.Pool, sql string, args ...any) []T {
	t.Helper()

	rows, err := pool.Query(t.Context(), sql, args...)
	if err != nil {
		t.Fatal(err)
	}

	out, err := pgx.CollectRows(rows, pgx.RowTo[T])
	if err != nil {
		t.Fatalf("%.80s: %v", sql, err)
	}

	return out
}

func number1(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int64 {
	t.Helper()

	return listOf[int64](t, pool, sql, args...)[0]
}

func sameTotals(t *testing.T, pool *pgxpool.Pool, before map[string][]string, merged bool) {
	t.Helper()

	after := totals(t, pool, merged)

	for view, rows := range before {
		if slices.Equal(rows, after[view]) {
			continue
		}

		for i := range max(len(rows), len(after[view])) {
			if i >= len(rows) || i >= len(after[view]) || rows[i] != after[view][i] {
				t.Errorf("%s changed: %d rows before, %d after, first difference\n%s\n%s", view, len(rows), len(after[view]), at(rows, i), at(after[view], i))

				break
			}
		}
	}

	if n := number1(t, pool, `SELECT count(*) FROM (
		(SELECT date_trunc('month', day::timestamp)::date, caller_kind, caller_id, cost_center, model, real_model, client, gateway, tags,
			sum(requests), sum(input_tokens), sum(cost_eur), max(last_call_at) FROM journal_daily GROUP BY 1, 2, 3, 4, 5, 6, 7, 8, 9)
		EXCEPT SELECT month, caller_kind, caller_id, cost_center, model, real_model, client, gateway, tags, requests, input_tokens, cost_eur, last_call_at
			FROM journal_monthly) d`); n != 0 {
		t.Errorf("%d monthly sums differ from the daily ones", n)
	}
}

func at(rows []string, i int) string {
	if i < len(rows) {
		return rows[i]
	}

	return "(none)"
}

func staysOnPurpose() map[string]string {
	const (
		dimension = "a total by this dimension would change"
		content   = "names no person: the texts of a revision keep what was done, without ids and addresses"
		others    = "written by or about someone else"
	)

	stays := map[string]string{
		"legacy": others, "group.purpose": others, "legacy.purpose": content, "purpose": content,
		"budget_raise.error": "the rate limit service's error", "budget_audit.error": "the rate limit service's error",
		"budget_audit.carry_over": "the portal's own words", "budget_carry_over.descriptor": "a budget", "budget_carry_over.tier": "a tier",
		"budget_carry_over.tiers": "tiers", "budget_carry_over.error": "the rate limit service's error",
		"budget_raise.own": "the reason of an own action", "person_request.reason": "the reason of an own export",
		"budget_raise.on_the_person": others, "budget_audit.decline": others, "budget_audit.amount": others,
		"alert.gateway": "where the alert came from", "alert.channel": "where the alert went", "alert.error": "why it failed",
		"alert.real_model": "a model", "rotate.reason": content, "refused.reason": content,
		"filled.own.reason": content, "filled.own.message": content, "filled.reason": others, "filled.message": others,
	}

	for _, column := range []string{"cost_center", "model", "real_model", "client", "gateway", "tags"} {
		stays["journal_daily."+column], stays["journal_monthly."+column] = dimension, dimension
	}

	for _, state := range []string{"revision.change.before", "revision.change.after"} {
		for _, field := range []string{"purpose", "costcenter", "models", "metadata", "alerts.channel"} {
			stays[state+"."+field] = "a setting of the key"
		}
	}

	return stays
}

func checkApart(t *testing.T, c *clocked, m marked) {
	t.Helper()

	randomID := regexp.MustCompile(ErasedPrefix + "[0-9a-f]{32}")

	for line := range strings.SplitSeq(c.stored(t), "\n") {
		if !randomID.MatchString(line) || strings.Contains(line, `"kind": "erasure"`) && strings.Contains(line, `"state": "open"`) {
			continue
		}

		if !strings.Contains(line, `"caller_kind": "person"`) && !strings.Contains(line, `"kind": "erasure"`) {
			t.Errorf("the random id stands outside the journal: %s", line)
		}

		for _, id := range []string{m.name, m.subject(), m.journalID(), m.email()} {
			if strings.Contains(line, id) {
				t.Errorf("the random id stands beside %s: %s", id, line)
			}
		}
	}
}

func checkErased(t *testing.T, c *clocked, m marked, actions Actions) {
	t.Helper()

	lines := slices.DeleteFunc(strings.Split(c.stored(t), "\n"), func(l string) bool {
		return strings.Contains(l, "carla") || strings.Contains(l, `"kind": "erasure"`) && strings.Contains(l, `"state": "open"`)
	})
	stored := strings.Join(lines, "\n")
	stays := staysOnPurpose()

	checkApart(t, c, m)

	open := number1(t, c.pool, `SELECT count(*) FROM person_request WHERE kind = 'erasure' AND state = 'open'`) > 0

	for _, mark := range marksOf(m, stored) {
		if open && strings.Contains(mark, ".journal_event.") {
			continue
		}

		path := strings.TrimPrefix(mark, m.prefix+".")
		path = strings.TrimPrefix(strings.TrimPrefix(path, "default."), "remote.")
		path = strings.TrimPrefix(strings.TrimPrefix(path, "default."), "remote.")

		if _, ok := stays[path]; !ok {
			t.Errorf("%s is still stored: erase it, or add it to staysOnPurpose with its reason", mark)
		}
	}

	for _, id := range []string{m.journalID(), m.email()} {
		if i := strings.Index(strings.ToLower(stored), id); i >= 0 {
			t.Errorf("%s is still stored: …%s…", id, stored[max(0, i-200):min(len(stored), i+60)])
		}
	}

	if actions == KeepActions {
		return
	}

	if i := strings.Index(stored, m.subject()); i >= 0 {
		t.Errorf("the subject is still stored: …%s…", stored[max(0, i-200):min(len(stored), i+60)])
	}
}

func fixedExport(t *testing.T, c *clocked, m marked) string {
	t.Helper()

	return exportOf(t, c.Service, m.confirmed())
}

func TestErasure_complete(t *testing.T) {
	t.Parallel()

	for _, actions := range []Actions{KeepActions, ReplaceActions} {
		t.Run(string(actions), func(t *testing.T) {
			t.Parallel()

			c := fillToErase(t)
			before, began := totals(t, c.pool, false), c.at
			other := fixedExport(t, c, bob)

			preview, err := c.PreviewErasure(t.Context(), anna.confirmed(), actions, "", carla.actor())
			if err != nil {
				t.Fatal(err)
			}

			if again := fixedExport(t, c, bob); again != other || len(preview.Blocked) != 0 || !preview.Unknown.isNobody() {
				t.Fatalf("the preview changed something, or is refused: %+v", preview)
			}

			contacts := []AddressKey{
				{Gateway: "default", Key: "laptop-group"},
				{Gateway: "default", Key: "desktop-legacy"},
				{Gateway: "remote", Key: "laptop-group"},
				{Gateway: "remote", Key: "desktop-legacy"},
			}
			if !reflect.DeepEqual(preview.ByAddress, contacts) {
				t.Errorf("keys only the address leads to = %v, want %v", preview.ByAddress, contacts)
			}

			e := c.start(t, anna.confirmed(), actions)

			if err := c.Erase(t.Context()); err != nil {
				t.Fatal(err)
			}

			first := c.byID(t, e.ID)
			if first.State != "open" || first.Passes != 1 || !reflect.DeepEqual(first.Counts, preview.Counts) || !reflect.DeepEqual(first.Left, preview.Left) {
				t.Errorf("after the first pass %+v, want what the preview said: %+v", first, preview)
			}

			sameTotals(t, c.pool, before, false)
			checkErased(t, c, anna, actions)

			if n := number1(t, c.pool, `SELECT count(*) FROM journal_event WHERE caller_id = $1 AND caller_name IS NULL`, e.ErasedID); n != 1 {
				t.Errorf("%d calls under the random id, want 1 until the last pass", n)
			}

			done := c.toTheEnd(t, e.ID)
			if done.State != "done" || len(done.Errors) != 0 || done.Passes != 25 || done.Counts["calls_deleted"] != 1 || done.NextPass != nil || done.Done == nil {
				t.Errorf("at the end %+v", done)
			}

			sameTotals(t, c.pool, before, false)
			checkErased(t, c, anna, actions)
			checkRow(t, c, e.ID)

			c.at = began
			own := fixedExport(t, c, anna)

			decided, issued := 1, 2
			if actions == ReplaceActions {
				decided, issued = 0, 0
			}

			for part, n := range map[string]int{
				"sessions": 0, "keys": issued, "budget_requests": decided, "budget_counters": 1, "budget_amounts": 1, "alerts": 0,
				"monthly_sums": 0, "daily_sums": 0, "calls": 0, "budget_tiers": 0, "carry_overs": 0,
			} {
				if got := partOf(t, own, part); len(got) != n {
					t.Errorf("%s of the export for the erased ids = %v, want %d", part, got, n)
				}
			}

			for _, part := range []string{"key_actions", "raises", "budget_actions", "person_requests"} {
				if got := partOf(t, own, part); actions == ReplaceActions && len(got) > 0 {
					t.Errorf("%s of the export for the erased ids = %v, want none", part, got)
				} else if actions == KeepActions && len(got) == 0 {
					t.Errorf("the own actions in %s are gone", part)
				}
			}

			after := fixedExport(t, c, bob)
			if actions == ReplaceActions {
				after = strings.ReplaceAll(after, anna.name, removed)
			}

			if after != other {
				t.Errorf("the other person's export changed near …%s…", difference(other, after))
			}
		})
	}
}

func difference(a, b string) string {
	i := 0
	for i < min(len(a), len(b)) && a[i] == b[i] {
		i++
	}

	return a[max(0, i-150):min(len(a), i+100)] + "… to …" + b[max(0, i-50):min(len(b), i+100)]
}

func checkRow(t *testing.T, c *clocked, id int64) {
	t.Helper()

	row := listOf[string](t, c.pool, `SELECT to_jsonb(p)::text FROM person_request p WHERE id = $1`, id)[0]
	if !strings.Contains(row, `"ids": null`) || strings.Contains(row, "anna") {
		t.Errorf("the record still names the person: %s", row)
	}
}

func TestErasure_stopsAnywhere(t *testing.T) {
	t.Parallel()

	steps := []string{
		"begin", "calls", "daily sums", "budget tiers", "sessions", "alerts", "budget requests", "own actions", "budget values", "texts", "keys", "revisions", "delete calls",
	}

	for _, actions := range []Actions{KeepActions, ReplaceActions} {
		for _, name := range steps {
			t.Run(string(actions)+" after "+name, func(t *testing.T) {
				t.Parallel()

				c := fillToErase(t)
				before := totals(t, c.pool, false)
				e := c.start(t, anna.confirmed(), actions)
				crash := errors.New("the pod was killed")
				hits := 0

				if name == "delete calls" {
					if err := c.Erase(t.Context()); err != nil {
						t.Fatal(err)
					}

					c.at = c.at.Add(ErasureLasts)
				}

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				c.stop = func(step string) error {
					if step != name {
						return nil
					}

					hits++

					cancel()

					_, _ = c.pool.Exec(t.Context(), `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`)

					return crash
				}

				if err := c.Erase(ctx); err == nil || hits != 1 {
					t.Fatalf("Erase() = %v, stopped %d times", err, hits)
				}

				sameTotals(t, c.pool, before, false)

				c.stop = nil

				if got := c.byID(t, e.ID); got.State != "open" {
					t.Fatalf("after the stop %+v", got)
				}

				if done := c.toTheEnd(t, e.ID); done.State != "done" || done.Counts["calls"] != 1 || done.Counts["daily_sums"] != 2 {
					t.Errorf("at the end %+v", done)
				}

				sameTotals(t, c.pool, before, false)
				checkErased(t, c, anna, actions)
				checkRow(t, c, e.ID)
			})
		}
	}
}

type flaky struct {
	Keys

	down     atomic.Bool
	conflict atomic.Bool
}

func (f *flaky) Held(ctx context.Context) (keys.Held, error) {
	if f.down.Load() {
		return keys.Held{}, errors.New("connection refused for anna@example.org")
	}

	return f.Keys.Held(ctx)
}

func (f *flaky) ReplaceRevision(ctx context.Context, r keys.Revision) error {
	if f.conflict.CompareAndSwap(true, false) {
		return &keys.ConflictError{Reason: "changed meanwhile"}
	}

	return f.Keys.ReplaceRevision(ctx, r)
}

func TestErasure_unreachableCluster(t *testing.T) {
	t.Parallel()

	c := fillToErase(t)
	before := totals(t, c.pool, false)
	remote := &flaky{Keys: c.gateways[1].Keys}
	c.gateways[1].Keys = remote
	e := c.start(t, anna.confirmed(), KeepActions)
	stored := c.stored(t)

	remote.down.Store(true)

	if err := c.Erase(t.Context()); err == nil {
		t.Error("a pass without a cluster succeeded")
	}

	got := c.byID(t, e.ID)
	if got.State != "open" || got.FirstPass != nil || len(got.Counts) != 0 || !reflect.DeepEqual(got.Errors, Counts{"gateway_unavailable": 1}) {
		t.Errorf("before the first check with a cluster down %+v", got)
	}

	if again := c.stored(t); withoutRecords(again) != withoutRecords(stored) {
		t.Error("something changed before every cluster was checked")
	}

	remote.down.Store(false)
	remote.conflict.Store(true)

	c.at = c.at.Add(RetryAfter)

	if err := c.Erase(t.Context()); err == nil {
		t.Error("a pass with a conflict succeeded")
	}

	if got := c.byID(t, e.ID); !reflect.DeepEqual(got.Errors, Counts{"changed_meanwhile": 1}) {
		t.Errorf("after a conflict %v", got.Errors)
	}

	remote.down.Store(true)

	for range 40 {
		c.at = c.at.Add(time.Hour)
		_ = c.Erase(t.Context())
	}

	if got := c.byID(t, e.ID); got.State != "open" || got.Counts["daily_sums"] != 2 || got.Counts["calls_deleted"] != 0 {
		t.Errorf("40 hours without a cluster %+v, want it still open with the calls kept", got)
	}

	remote.down.Store(false)

	c.at = c.at.Add(time.Hour)

	if done := c.toTheEnd(t, e.ID); done.State != "done" || done.Passes < 40 {
		t.Errorf("once the cluster is back %+v", done)
	}

	sameTotals(t, c.pool, before, false)
	checkErased(t, c, anna, KeepActions)
}

func withoutRecords(stored string) string {
	lines := slices.DeleteFunc(strings.Split(stored, "\n"), func(l string) bool { return strings.Contains(l, `"kind": "erasure"`) })

	return strings.Join(lines, "\n")
}

func TestErasure_refused(t *testing.T) {
	t.Parallel()

	c := fillToErase(t)
	real := c.at
	c.at = time.Now()

	_, err := c.StartErasure(t.Context(), anna.confirmed(), KeepActions, "Case 1", bob.actor())

	blocked, ok := errors.AsType[*BlockedError](err)
	if !ok || !slices.Contains(blocked.Blockers, Blocker{Code: BlockedByKey, Gateway: "remote", Key: "laptop"}) || len(blocked.Blockers) != 4 {
		t.Fatalf("StartErasure() with working keys = %v", err)
	}

	preview, err := c.PreviewErasure(t.Context(), anna.confirmed(), KeepActions, "", bob.actor())
	if err != nil || !reflect.DeepEqual(preview.Blocked, blocked.Blockers) || preview.Counts["daily_sums"] != 2 {
		t.Errorf("PreviewErasure() = %+v, %v", preview, err)
	}

	c.at = real

	ask := func(state string) {
		execAll(t, c.pool, `INSERT INTO budget_request (gateway, month, requester, requester_subject, requester_issuer, target_kind, descriptor,
				budget_values, units, reason, state) VALUES ('default', '`+c.at.UTC().Format("2006-01")+`', 'Anna', 'anna-subject', '`+issuer+`',
				'key', '{}', ARRAY['x'], 1, 'more', '`+state+`')`)
	}

	ask("open")

	if _, err := c.StartErasure(t.Context(), anna.confirmed(), KeepActions, "Case 1", bob.actor()); !strings.Contains(fmt.Sprint(err), "is open") {
		t.Errorf("StartErasure() with an open request = %v", err)
	}

	execAll(t, c.pool, `DELETE FROM budget_request WHERE reason = 'more'`)

	e := c.start(t, anna.confirmed(), KeepActions)

	ask("open")

	given := settings(identity.Contact{Kind: identity.ContactPerson, Email: anna.email(), Name: anna.name}, "p")
	given.Expires = c.at.Add(100 * 24 * time.Hour)

	if _, _, err := keyService(t, c.objects[0]).Create(t.Context(), bob.actor(), keys.CreateInput{Name: "anna-eins-tablet", Settings: given}); err != nil {
		t.Fatal(err)
	}

	stored := withoutRecords(c.stored(t))

	if err := c.Erase(t.Context()); err != nil {
		t.Fatal(err)
	}

	if got := c.byID(t, e.ID); got.State != "failed" || got.Done == nil || !reflect.DeepEqual(got.Errors, Counts{"working_key": 1, "open_request": 1}) || len(got.Counts) != 0 {
		t.Errorf("refused by the leader = %+v", got)
	}

	checkRow(t, c, e.ID)

	if withoutRecords(c.stored(t)) != stored {
		t.Error("an erasure the leader refused changed something")
	}
}

func TestErasure_invalid(t *testing.T) {
	t.Parallel()

	c := fillToErase(t)

	for name, tt := range map[string]struct {
		p       Person
		actions Actions
		reason  string
	}{
		"nobody":             {Person{}, KeepActions, "r"},
		"unknown actions":    {anna.confirmed(), "drop", "r"},
		"an erased person":   {Person{JournalIDs: []string{ErasedPrefix + "1"}}, KeepActions, "r"},
		"every erased one":   {Person{SignIns: []SignIn{{Subject: ErasedPerson, Issuer: issuer}}}, KeepActions, "r"},
		"the reason has ids": {anna.confirmed(), KeepActions, "for ANNA@example.org"},
		"the reason has a name": {
			Person{JournalIDs: []string{anna.journalID()}, Names: []string{"Berg, Anna"}}, KeepActions, "asked by berg, anna",
		},
		"own sign-in":    {Person{SignIns: bob.confirmed().SignIns}, ReplaceActions, "r"},
		"own journal id": {Person{JournalIDs: []string{bob.journalID()}}, ReplaceActions, "r"},
		"own address":    {Person{Emails: []string{"BOB@example.org"}}, ReplaceActions, "r"},
	} {
		if _, err := c.StartErasure(t.Context(), tt.p, tt.actions, tt.reason, bob.actor()); err == nil {
			t.Errorf("StartErasure(%s) succeeded", name)
		} else if _, ok := errors.AsType[*InvalidError](err); !ok {
			t.Errorf("StartErasure(%s) = %v, want an InvalidError", name, err)
		}
	}

	c.start(t, anna.confirmed(), KeepActions)

	for name, p := range map[string]Person{
		"the same journal id": {JournalIDs: []string{anna.journalID()}},
		"the same sign-in":    {SignIns: anna.confirmed().SignIns},
		"the same address":    {Emails: []string{strings.ToUpper(anna.email())}},
	} {
		if _, err := c.StartErasure(t.Context(), p, KeepActions, "r", bob.actor()); !errors.Is(err, ErrErasureOpen) {
			t.Errorf("a second erasure for %s = %v, want ErrErasureOpen", name, err)
		}
	}

	if _, err := c.StartErasure(t.Context(), bob.confirmed(), KeepActions, "r", bob.actor()); err != nil {
		t.Errorf("an erasure of someone else = %v", err)
	}
}

func TestErasure_leaves(t *testing.T) {
	t.Parallel()

	c := fillToErase(t)

	execAll(t, c.pool,
		`CREATE TABLE twins (what text, row text)`,
		`INSERT INTO budget_request (gateway, month, requester, requester_subject, requester_issuer, target_kind, descriptor, budget_values, units, reason,
			state, decided_at, decider, decider_subject, decider_issuer)
			VALUES ('default', '2026-01', 'Twin', 'anna-subject', 'https://twin.example', 'key', '{}', '{anna-journal}', 1, 'a twin', 'declined', now(),
				'Twin', 'anna-subject', 'https://twin.example')`,
		`INSERT INTO budget_raise (gateway, month, actor, actor_subject, actor_issuer, target_kind, descriptor, budget_values, requested_units, units,
			counter_units, reason) VALUES ('gone', '2026-01', 'Twin', 'anna-subject', 'https://twin.example', 'budget', '{person}', '{anna-journal}', 1, 1, 1, 'a twin')`,
		`INSERT INTO budget_audit (gateway, kind, actor, actor_subject, actor_issuer, descriptor, budget_values, month, reason)
			VALUES ('default', 'amount', 'Twin', 'anna-subject', 'https://twin.example', '{cost_center}', '{anna-journal}', '2026-01', 'a twin')`,
		`INSERT INTO person_request (kind, actor, actor_subject, actor_issuer, reason) VALUES ('export', 'Twin', 'anna-subject', 'https://twin.example', 'a twin')`,
		`INSERT INTO auth_session (token_hash, subject, issuer, name, admin, id_token, expires_at, person_id)
			VALUES (sha256('twin'), 'anna-subject', 'https://twin.example', 'Twin', false, 'x', now(), 'anna-journal')`,
		`INSERT INTO journal_monthly (month, caller_kind, caller_id, cost_center, model, real_model, client, requests, unpriced_requests, input_tokens,
			output_tokens, cache_read_tokens, cache_write_tokens, cost_eur, cost_input_eur, cost_output_eur, cost_cache_read_eur, cost_cache_write_eur)
			VALUES ('2026-01-01', 'person', 'anna-journal', 'twin', 'm', 'm', 'c', 1, 0, 1, 1, 0, 0, 1, 1, 0, 0, 0)`,
	)

	twins := func() string {
		return listOf[string](t, c.pool, `SELECT string_agg(r, E'\n' ORDER BY r) FROM (
			SELECT to_jsonb(x)::text AS r FROM budget_request x UNION ALL SELECT to_jsonb(x)::text FROM budget_raise x
			UNION ALL SELECT to_jsonb(x)::text FROM budget_audit x UNION ALL SELECT to_jsonb(x)::text FROM person_request x
			UNION ALL SELECT to_jsonb(x)::text FROM auth_session x UNION ALL SELECT to_jsonb(x)::text FROM journal_monthly x) d WHERE r LIKE '%twin%'`)[0]
	}
	before := twins()

	addRevision(t, c.objects[0], 90, carla, twinRevision())

	twin := func() string {
		return strings.Join(slices.DeleteFunc(strings.Split(c.objectsStored(t), "\n"), func(l string) bool { return !strings.Contains(l, "twin.example") }), "\n")
	}
	revision := twin()

	for i, id := range []string{"anna-journal", "anna-older-id"} {
		execAll(t, c.pool, fmt.Sprintf(`INSERT INTO budget_request (gateway, month, requester, requester_subject, requester_issuer, target_kind, descriptor,
			budget_values, units, reason) VALUES ('default', '2026-02', 'Anna', 'anna-subject', '%s', 'budget', '{tier,user}', '{small,%s}', 1, 'expired %d')`, issuer, id, i))
	}

	p := anna.confirmed()
	p.JournalIDs = append(p.JournalIDs, "anna-older-id")
	e := c.start(t, p, ReplaceActions)

	if err := c.Erase(t.Context()); err != nil {
		t.Fatal(err)
	}

	service := keyService(t, c.objects[0])
	later := settings(identity.Contact{Kind: identity.ContactPerson, Email: anna.email(), Name: anna.name}, "given later")
	later.Expires = c.at.Add(100 * 24 * time.Hour)

	if _, _, err := service.Create(t.Context(), bob.actor(), keys.CreateInput{Name: "later", Settings: later}); err != nil {
		t.Fatal(err)
	}

	done := c.toTheEnd(t, e.ID)
	expected := Counts{"working_keys": 1, "monthly_sums": 1, "unknown_budget_entries": 1, "other_sign_ins": 1, "budget_amounts": 1}

	if done.State != "done" || !reflect.DeepEqual(done.Left, expected) {
		t.Errorf("left = %v (%s), want %v", done.Left, done.State, expected)
	}

	if after := twins(); after != before {
		t.Errorf("rows of the same ids at another issuer or in another place changed: %s", difference(before, after))
	}

	if after := twin(); after != revision {
		t.Errorf("a revision by the same subject at another issuer changed: %s", difference(revision, after))
	}

	if n := number1(t, c.pool, `SELECT count(DISTINCT budget_values[2]) FROM budget_request WHERE month = '2026-02' AND budget_values[2] ~ '^erased(-[0-9]+)?$'`); n != 2 {
		t.Errorf("%d values of two open requests of one past month, want both replaced and apart", n)
	}

	held, err := service.Held(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if i := slices.IndexFunc(held.Keys, func(k keys.Key) bool { return k.Name == "later" }); i < 0 || !strings.EqualFold(held.Keys[i].Owner.Email, anna.email()) {
		t.Error("the owner of a key that works was replaced")
	}
}

func twinRevision() map[string]string {
	given := revisionOf(carla, carla, carla, "a twin")
	given["revision.actorsubject"], given["revision.actorissuer"] = anna.subject(), "https://twin.example"
	given["revision.change.after.signins.subject"], given["revision.change.after.signins.issuer"] = anna.subject(), "https://twin.example"

	return given
}

func TestErasure_records(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	s := New(pool, nil, nil, "EUR", quietLog())
	asked := time.Now()
	collector := NewCollector(s)

	if n := testutil.CollectAndCount(collector); n != 2 {
		t.Errorf("%d gauges, want 2", n)
	}

	execAll(t, pool, `INSERT INTO auth_session (token_hash, subject, issuer, name, admin, id_token, expires_at)
		VALUES (sha256('x'), 'anna-subject', '`+issuer+`', 'Anna', false, 'x', now())`)

	if _, err := s.StartErasure(t.Context(), Person{SignIns: anna.confirmed().SignIns}, KeepActions, "r", bob.actor()); err != nil {
		t.Fatal(err)
	}

	s.now = func() time.Time { return asked.Add(time.Hour) }

	if n, oldest, err := s.OpenErasures(t.Context()); err != nil || n != 1 || oldest.Before(asked.Add(-time.Minute)) {
		t.Errorf("OpenErasures() = %d, %s, %v", n, oldest, err)
	}

	if n, err := s.Trim(t.Context(), asked.AddDate(5, 0, 0), 13); err != nil || n != 0 {
		t.Errorf("Trim() of an open erasure = %d, %v", n, err)
	}

	for range 2 {
		if err := s.Erase(t.Context()); err != nil {
			t.Fatal(err)
		}

		s.now = func() time.Time { return asked.Add(26 * time.Hour) }
	}

	if n, _, err := s.OpenErasures(t.Context()); err != nil || n != 0 {
		t.Errorf("OpenErasures() at the end = %d, %v", n, err)
	}

	if n, err := s.Trim(t.Context(), asked, 13); err != nil || n != 0 {
		t.Errorf("Trim() of a new erasure = %d, %v", n, err)
	}

	if n, err := s.Trim(t.Context(), asked.AddDate(0, 14, 0), 13); err != nil || n != 1 {
		t.Errorf("Trim() after 14 months = %d, %v; want 1", n, err)
	}
}

func TestBudgetAudit_admitsAnErasureOnly(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	execAll(t, pool, `INSERT INTO budget_audit (gateway, kind, actor, actor_subject, descriptor, budget_values, month, units, reason)
		VALUES ('default', 'amount', 'Anna', 's', '{user}', '{a}', '2026-12', 5, 'r')`)

	for sql, admitted := range map[string]bool{
		`UPDATE budget_audit SET actor = 'x', actor_subject = 'x', budget_values = '{x}', reason = ''`: true,
		`UPDATE budget_audit SET actor = 'x', units = 6`:                                               false,
		`UPDATE budget_audit SET at = now()`:                                                           false,
		`UPDATE budget_audit SET month = '2026-11'`:                                                    false,
		`UPDATE budget_audit SET kind = 'raise', target_kind = 'key'`:                                  false,
		`UPDATE budget_audit SET result = 'failed'`:                                                    false,
		`DELETE FROM budget_audit`:                                                                     false,
	} {
		for _, erasing := range []bool{true, false} {
			err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
				if erasing {
					if _, err := tx.Exec(t.Context(), admitSQL, "erased-1"); err != nil {
						return err
					}
				}

				_, err := tx.Exec(t.Context(), sql)

				return err
			})
			if (err == nil) != (admitted && erasing) {
				t.Errorf("%s inside an erasure (%t) = %v", sql, erasing, err)
			}
		}
	}
}

func call(at time.Time, id, caller string, kind usage.CallerKind, extra int) journal.Entry {
	e := journal.Entry{
		OccurredAt: at, RequestID: id, CallerKind: kind, CallerID: caller, CallerName: "Name of " + caller, CostCenter: fmt.Sprintf("cc%d", extra%3),
		Model: fmt.Sprintf("m%d", extra%2), RealModel: "real", InputTokens: 100, OutputTokens: 7, CacheRead: 11, CacheWrite: 13, HTTPStatus: 200,
		CostEUR: "0.000000000000000000000000000123", Client: "cli", Gateway: []string{"default", "remote"}[extra%2],
		Split: journal.Split{
			Input: "0.000000000000000000000000000100", Output: "0.000000000000000000000000000003",
			CacheRead: "0.000000000000000000000000000007", CacheWrite: "0.000000000000000000000000000013",
		},
	}

	switch extra % 4 {
	case 1:
		e.Split = journal.Split{}
	case 2:
		e.CostEUR, e.Split, e.Unpriced = "0", journal.Split{}, true
	case 3:
		e.Tags = map[string]string{"project": "beta"}
	}

	return e
}

func write(t *testing.T, store *journal.Store, entries ...journal.Entry) {
	t.Helper()

	if n, err := store.Write(t.Context(), entries); err != nil || n != len(entries) {
		t.Fatalf("Write() = %d of %d, %v", n, len(entries), err)
	}
}

func TestErasure_mergesIDsAndLateCalls(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	store := journal.New(pool, journal.Retention{EventMonths: 1, DailyMonths: 13})
	now := time.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	c := &clocked{filled: filled{Service: New(pool, nil, nil, "EUR", quietLog()), pool: pool}, at: now}
	c.Service.now = c.now

	n := 0
	calls := func(callers map[string]usage.CallerKind, evenAreOlder bool) []journal.Entry {
		var out []journal.Entry

		for _, caller := range slices.Sorted(maps.Keys(callers)) {
			for _, day := range []int{-20, -2, -1, 0} {
				for range 8 {
					n++
					id, _, _ := strings.Cut(caller, "/")

					second := time.Duration(n) * time.Second
					if evenAreOlder && n%2 == 0 {
						second = 0
					}

					out = append(out, call(month.AddDate(0, 0, day).Add(second), fmt.Sprint("r", n), id, callers[caller], n))
				}
			}
		}

		return out
	}

	everyone := map[string]usage.CallerKind{
		"old-id-1": usage.Person, "old-id-2": usage.Person, "someone": usage.Person,
		"old-id-1/key": usage.VirtualKey, "old-id-1/agent": usage.Agent, "old-id-2/app": usage.Machine, "old-id-11": usage.Person,
	}
	write(t, store, calls(everyone, false)...)

	p := Person{JournalIDs: []string{"old-id-1", "old-id-2"}}
	others := `SELECT coalesce(string_agg(to_jsonb(d)::text, E'\n' ORDER BY to_jsonb(d)::text), '') FROM journal_daily d
		WHERE caller_kind <> 'person' OR caller_id NOT IN ('old-id-1', 'old-id-2') AND caller_id NOT LIKE 'erased-%'`
	kept := listOf[string](t, pool, others)[0]
	e := c.start(t, p, KeepActions)
	before := totals(t, pool, true)

	if err := c.Erase(t.Context()); err != nil {
		t.Fatal(err)
	}

	sameTotals(t, pool, before, true)

	late := map[string]usage.CallerKind{"old-id-1": usage.Person, "old-id-2": usage.Person}
	write(t, store, calls(late, true)...)

	const newestSQL = `
SELECT concat_ws(' | ', day, cost_center, model, client, gateway, tags, max(last_call_at)) FROM (
    SELECT * FROM journal_daily WHERE caller_kind = 'person' AND (caller_id LIKE 'erased-%' OR caller_id LIKE 'old-id-_')) d
GROUP BY day, cost_center, model, client, gateway, tags ORDER BY 1`

	before = totals(t, pool, true)
	newest := listOf[string](t, pool, newestSQL)

	c.at = c.at.Add(time.Hour)

	if err := c.Erase(t.Context()); err != nil {
		t.Fatal(err)
	}

	sameTotals(t, pool, before, true)

	if got := listOf[string](t, pool, newestSQL); !slices.Equal(got, newest) {
		t.Errorf("the newest calls under the random id\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(newest, "\n"))
	}

	if left := number1(t, pool, `SELECT (SELECT count(*) FROM journal_daily WHERE caller_kind = 'person' AND (caller_id = ANY($1) OR caller_id = $2 AND caller_name IS NOT NULL))
		+ (SELECT count(*) FROM journal_monthly WHERE caller_kind = 'person' AND (caller_id = ANY($1) OR caller_id = $2 AND caller_name IS NOT NULL))
		+ (SELECT count(*) FROM journal_event WHERE caller_kind = 'person' AND (caller_id = ANY($1) OR caller_id = $2 AND caller_name IS NOT NULL))`, p.JournalIDs, e.ErasedID); left != 0 {
		t.Errorf("%d rows still hold an id or a name", left)
	}

	if again := listOf[string](t, pool, others)[0]; again != kept {
		t.Error("the sums of keys, agents, applications or people with a similar id changed")
	}

	if got := c.toTheEnd(t, e.ID); got.Counts["calls"] != 128 {
		t.Errorf("calls renamed = %d", got.Counts["calls"])
	}

	if n := number1(t, pool, `SELECT count(*) FROM journal_event WHERE caller_kind = 'person' AND caller_id LIKE 'erased-%'`); n != 0 {
		t.Errorf("%d single calls are left after the last pass", n)
	}

	sameTotals(t, pool, before, true)

	_, err := c.StartErasure(t.Context(), p, KeepActions, "again", carla.actor())

	if unknown, ok := errors.AsType[*UnknownError](err); !ok || !slices.Equal(unknown.IDs.JournalIDs, p.JournalIDs) {
		t.Errorf("a second erasure of the same ids = %v, want both unknown", err)
	}

	write(t, store, calls(map[string]usage.CallerKind{"old-id-1": usage.Person}, false)...)

	before = totals(t, pool, true)
	second := c.start(t, Person{JournalIDs: []string{"old-id-1"}}, KeepActions)

	if done := c.toTheEnd(t, second.ID); done.State != "done" || done.Counts["calls"] != 32 || second.ErasedID == e.ErasedID {
		t.Errorf("an erasure of calls after the end %+v", done)
	}

	sameTotals(t, pool, before, true)
}

func TestErasure_besideWriters(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	store := journal.New(pool, journal.Retention{EventMonths: 1, DailyMonths: 13})
	now := time.Now().UTC()
	c := &clocked{filled: filled{Service: New(pool, nil, nil, "EUR", quietLog()), pool: pool}, at: now}
	c.Service.now = c.now

	var (
		n       atomic.Int64
		writers sync.WaitGroup
	)

	mixed := func(who string, i int) []journal.Entry {
		entries := make([]journal.Entry, 0, 6)
		for k, caller := range []string{"old-id-1", "old-id-2", "someone", "old-id-1", "old-id-2", "another"} {
			entries = append(entries, call(now.AddDate(0, 0, -(i/12%2)), fmt.Sprintf("%s-%d-%d", who, i, k), caller, usage.Person, i+k))
		}

		return entries
	}

	for i := range 24 {
		write(t, store, mixed("first", i)...)
	}

	e := c.start(t, Person{JournalIDs: []string{"old-id-1", "old-id-2"}}, KeepActions)
	stop := make(chan struct{})

	for w := range 4 {
		writers.Go(func() {
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}

				written, err := store.Write(t.Context(), mixed(fmt.Sprintf("w%d", w), i))
				if err != nil {
					t.Errorf("a write beside the erasure = %v", err)

					return
				}

				n.Add(int64(written))
			}
		})
	}

	writers.Go(func() {
		for range 5 {
			if _, err := store.Maintain(t.Context(), now); err != nil {
				t.Errorf("Maintain beside the erasure = %v", err)
			}

			time.Sleep(200 * time.Millisecond)
		}
	})

	for end := time.Now().Add(4 * time.Second); time.Now().Before(end); {
		var leaders sync.WaitGroup

		for range 2 {
			leaders.Go(func() {
				if err := c.Erase(t.Context()); err != nil {
					t.Errorf("Erase() beside writers = %v", err)
				}
			})
		}

		leaders.Wait()
		execAll(t, pool, `UPDATE person_request SET next_pass_at = now() - interval '1 day' WHERE state = 'open'`)
	}

	close(stop)
	writers.Wait()

	before := totals(t, pool, true)

	if err := c.Erase(t.Context()); err != nil {
		t.Fatal(err)
	}

	sameTotals(t, pool, before, true)

	if got := number1(t, pool, `SELECT sum(requests)::bigint FROM journal_monthly`); got != n.Load()+24*6 {
		t.Errorf("%d calls in the monthly sums, want the %d written", got, n.Load()+24*6)
	}

	if got := number1(t, pool, `SELECT count(*) FROM journal_daily WHERE caller_id LIKE 'old-id-%'`); got != 0 {
		t.Errorf("%d daily sums are still under the old ids", got)
	}

	if got := number1(t, pool, `SELECT count(*) FROM journal_event WHERE caller_id = $1`, e.ErasedID); got == 0 || n.Load() < 100 {
		t.Errorf("%d calls under the random id of %d written: the test does not run beside writers", got, n.Load())
	}
}

func TestErasure_budgetTiers(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	store := journal.New(pool, journal.Retention{EventMonths: 1, DailyMonths: 13})
	s := New(pool, nil, nil, "EUR", quietLog())
	now := time.Now().UTC()

	for i, id := range []string{"anna-1", "anna-2", "bob-1"} {
		c := call(now, fmt.Sprintf("r%d", i), id, usage.Person, 0)
		c.Tier = "large"
		write(t, store, c)
	}

	execAll(t, pool, `INSERT INTO budget_carry_over (gateway, month, descriptor, person, tier, units, counter_units, total_units, state, done_at)
		SELECT 'default', '2026-12', '{tier,user}', person, 'large', 5, 0, 5, state, CASE WHEN state <> 'pending' THEN now() END
		FROM (VALUES ('anna-1', 'pending'), ('anna-2', 'unknown'), ('anna-1', 'applied'), ('anna-2', 'applied'), ('bob-1', 'pending')) AS v (person, state)`)

	p := Person{JournalIDs: []string{"anna-1", "anna-2"}}

	preview, err := s.PreviewErasure(t.Context(), p, KeepActions, "Case 2026-114", bob.actor())
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.StartErasure(t.Context(), p, KeepActions, "Case 2026-114", bob.actor()); err != nil {
		t.Fatal(err)
	}

	if err := s.Erase(t.Context()); err != nil {
		t.Fatal(err)
	}

	list, err := s.Erasures(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatalf("Erasures() = %+v, %v", list, err)
	}

	for name, counts := range map[string]Counts{"preview": preview.Counts, "erasure": list[0].Counts} {
		if counts["budget_tiers"] != 2 || counts["carry_overs"] != 4 {
			t.Errorf("counts of the %s = %v, want 2 budget_tiers and 4 carry_overs", name, counts)
		}
	}

	if got := listOf[string](t, pool, `SELECT person FROM budget_carry_over ORDER BY id`); !slices.Equal(got, []string{"erased-1", "erased-2", "erased", "erased", "bob-1"}) {
		t.Errorf("people of the carry-overs = %q", got)
	}

	if got := listOf[string](t, pool, `SELECT caller_id FROM journal_tier`); !slices.Equal(got, []string{"bob-1"}) {
		t.Errorf("people with a tier = %q", got)
	}
}

func TestErasure_ofOneself(t *testing.T) {
	t.Parallel()

	c := fillToErase(t)

	e, err := c.StartErasure(t.Context(), anna.confirmed(), KeepActions, "My own case", anna.actor())
	if err != nil {
		t.Fatal(err)
	}

	reading := make(chan struct{})
	slow := stopped{reached: make(chan struct{}), leave: reading}
	exported := make(chan error, 1)

	go func() { exported <- c.Export(t.Context(), Of(anna.actor()), false, func() io.Writer { return slow }) }()

	<-slow.reached

	if err := c.Erase(t.Context()); err != nil {
		t.Fatal(err)
	}

	if first := c.byID(t, e.ID); e.ErasedID != "" || first.ErasedID != "" || first.Actor != anna.name {
		t.Errorf("the random id stands beside the name in the answers: %+v, then %+v", e, first)
	}

	done := c.toTheEnd(t, e.ID)

	close(reading)

	if err := <-exported; err != nil {
		t.Errorf("an export beside the erasure = %v", err)
	}

	if done.State != "done" || done.Actor != anna.name || done.ErasedID != "" {
		t.Errorf("an admin erased themselves: %+v", done)
	}

	for _, count := range []string{"calls", "calls_deleted", "daily_sums"} {
		if n, ok := done.Counts[count]; ok {
			t.Errorf("the list shows %d %s beside the name of who erased themselves", n, count)
		}
	}

	if n := number1(t, c.pool, `SELECT count(*) FROM person_request WHERE own AND counts ? 'calls' AND counts ? 'daily_sums'`); n != 1 {
		t.Errorf("%d rows of the erasure hold what the list leaves out, want 1", n)
	}

	if n := number1(t, c.pool, `SELECT (SELECT count(*) FROM auth_session WHERE subject = 'anna-subject')
		+ (SELECT count(*) FROM person_request WHERE own AND erased_id IS NOT NULL)`); n != 0 {
		t.Errorf("%d sessions, or the random id in the row, are left", n)
	}

	if n := number1(t, c.pool, `SELECT count(DISTINCT caller_id) FROM journal_daily WHERE caller_id LIKE 'erased-%'`); n != 1 {
		t.Errorf("%d random ids in the daily sums, want 1", n)
	}

	checkErased(t, c, anna, KeepActions)

	again, err := c.StartErasure(t.Context(), Person{SignIns: anna.confirmed().SignIns}, ReplaceActions, "Case 2", carla.actor())
	if err != nil {
		t.Fatal(err)
	}

	c.toTheEnd(t, again.ID)
	checkErased(t, c, anna, ReplaceActions)
}

func TestErasure_sharedAddress(t *testing.T) {
	t.Parallel()

	pool := freshPool(t)
	client := newClient(t)
	service := keyService(t, client)
	owner := identity.Contact{Kind: identity.ContactPerson, Email: anna.email(), Name: "The desk"}
	_, _, err := service.Create(t.Context(), bob.actor(), keys.CreateInput{Name: "former", Settings: settings(owner, "p of anna@example.org")})

	if err = errors.Join(err, service.Revoke(t.Context(), bob.actor(), "former", keys.RevokeInput{Reason: "asked by anna@example.org", ConfirmName: "former"})); err != nil {
		t.Fatal(err)
	}

	c := &clocked{at: time.Now()}
	c.filled = filled{Service: New(pool, []Gateway{{Name: "default", Keys: service}}, nil, "EUR", quietLog()), pool: pool}
	c.objects = append(c.objects, client)
	c.Service.now = c.now

	execAll(t, pool, `INSERT INTO auth_session (token_hash, subject, issuer, name, admin, id_token, expires_at, email)
		VALUES (sha256('x'), 'predecessor', '`+issuer+`', 'Dora', false, 'x', now(), 'Anna@Example.org')`)

	e := c.start(t, Person{Emails: anna.confirmed().Emails}, ReplaceActions)
	stored := c.objectsStored(t)

	if err := c.Erase(t.Context()); err != nil {
		t.Fatal(err)
	}

	if got := c.byID(t, e.ID); got.Left["shared_address"] != 1 || len(got.Counts) != 0 {
		t.Errorf("an address of two people = %+v, want one revision left and nothing changed", got)
	}

	execAll(t, pool, `DELETE FROM auth_session`)

	done := c.toTheEnd(t, e.ID)
	if done.Left["shared_address"] != 1 || len(done.Counts) != 0 {
		t.Errorf("after the other sign-in's session ended %+v, want the doubt to stay", done)
	}

	if after := c.objectsStored(t); after != stored || !strings.Contains(after, "asked by anna@example.org") {
		t.Errorf("what names only a shared address changed: %s", after)
	}
}
