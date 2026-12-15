//go:build integration

package journal

import (
	"reflect"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

func TestStore_tags(t *testing.T) {
	t.Parallel()

	j, pool := openJournal(t, Retention{EventMonths: 13, DailyMonths: 13}, testNow)
	at := func(h int) time.Time { return time.Date(2026, time.November, 9, h, 0, 0, 0, time.UTC) }
	key := func(caller, id string, when time.Time, tags map[string]string) Entry {
		return Entry{
			OccurredAt: when, RequestID: id, CallerKind: usage.VirtualKey, CallerID: caller, CostCenter: "CC-1",
			Model: "low", RealModel: "spark-base", InputTokens: 100, OutputTokens: 10, CostEUR: "0.5", HTTPStatus: 200,
			Client: "openai", Tags: tags,
		}
	}

	alpha, beta := map[string]string{"project": "alpha", "environment": "prod"}, map[string]string{"project": "beta"}

	for _, batch := range [][]Entry{
		{key("team-a", "a2", at(10), beta), key("team-b", "b1", at(9), nil)},
		{key("team-a", "a1", at(8), alpha), key("team-a", "a0", at(7), nil)},
	} {
		if _, err := j.Write(t.Context(), batch); err != nil {
			t.Fatal(err)
		}
	}

	sumsMatchEvents(t, pool)
	monthlyMatchesDaily(t, pool)

	if got := scalar[string](t, pool, "SELECT string_agg(request_id || '=' || coalesce(tags::text, '-'), ' ' ORDER BY request_id) FROM journal_event"); got != `a0=- a1={"project": "alpha", "environment": "prod"} a2={"project": "beta"} b1=-` {
		t.Errorf("event tags = %s", got)
	}

	if got := scalar[string](t, pool, "SELECT coalesce(tags::text, '-') FROM journal_daily WHERE caller_id = 'team-a'"); got != `{"project": "beta"}` {
		t.Errorf("the daily sum of team-a carries %s, want the tags of its newest call", got)
	}

	if got := scalar[string](t, pool, "SELECT coalesce(tags::text, '-') FROM journal_daily WHERE caller_id = 'team-b'"); got != "-" {
		t.Errorf("the daily sum of team-b carries %s, want none", got)
	}

	day := at(0)

	for _, tt := range []struct {
		tags  map[string]string
		calls int64
	}{{nil, 4}, {beta, 3}, {map[string]string{"project": "alpha"}, 0}, {map[string]string{"project": "beta", "environment": "prod"}, 0}} {
		s, err := j.Summary(t.Context(), day, day, "", tt.tags)
		if err != nil || s.Calls != tt.calls {
			t.Errorf("Summary(%v) = %+v, %v; want %d calls", tt.tags, s, err, tt.calls)
		}
	}

	calls, err := j.Calls(t.Context(), CallQuery{From: day, To: day.Add(24 * time.Hour), Tags: map[string]string{"project": "alpha"}, Limit: 10})
	if err != nil || len(calls) != 1 || calls[0].RequestID != "a1" || !reflect.DeepEqual(calls[0].Tags, alpha) {
		t.Errorf("Calls(project=alpha) = %+v, %v; want a1 with its tags", calls, err)
	}

	calls, err = j.Calls(t.Context(), CallQuery{From: day, To: day.Add(24 * time.Hour), Limit: 10})
	if err != nil || len(calls) != 4 || calls[3].Tags != nil {
		t.Errorf("Calls() = %+v, %v; want four, the oldest without tags", calls, err)
	}

	if got := scalar[string](t, pool, `SELECT "Tags"::text FROM focus_v1_5 WHERE "PrincipalId" = 'virtual_key:team-a' LIMIT 1`); got != `{"agentgateway/caller": "team-a", "agentgateway/client": "openai", "agentgateway/gateway": "default", "agentgateway/project": "beta", "agentgateway/caller_kind": "virtual_key", "agentgateway/cost_center": "CC-1"}` {
		t.Errorf("FOCUS tags of team-a = %s", got)
	}

	if got := scalar[string](t, pool, `SELECT "Tags"::text FROM focus_v1_4 WHERE "Tags"->>'agentgateway/caller' = 'team-b' LIMIT 1`); got != `{"agentgateway/caller": "team-b", "agentgateway/client": "openai", "agentgateway/gateway": "default", "agentgateway/caller_kind": "virtual_key", "agentgateway/cost_center": "CC-1"}` {
		t.Errorf("FOCUS tags of team-b = %s", got)
	}
}
