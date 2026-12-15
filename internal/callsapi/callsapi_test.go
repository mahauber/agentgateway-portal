package callsapi

import (
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

type fakeJournal struct {
	calls []journal.Call
	err   error
	query journal.CallQuery
	asked int
}

func (f *fakeJournal) Calls(_ context.Context, q journal.CallQuery) ([]journal.Call, error) {
	f.query = q
	f.asked++

	return f.calls[:min(len(f.calls), q.Limit)], f.err
}

var (
	testNow  = time.Date(2026, time.December, 14, 9, 30, 0, 0, time.UTC)
	admin    = &identity.Actor{Name: "admin1", Admin: true}
	employee = &identity.Actor{Name: "employee1"}
)

const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"

func priced() journal.Call {
	return journal.Call{
		At: time.Date(2026, time.December, 14, 9, 12, 3, 456789000, time.UTC), RequestID: traceID + "-00f067aa0ba902b7",
		CallerKind: usage.VirtualKey, Caller: "team-search", CostCenter: "CC-1001", Model: "fast", RealModel: "mini-2026",
		Client: "openai-python", Gateway: "staging", Tokens: usage.Tokens{Input: 1200, Output: 80, CacheRead: 1000, CacheWrite: 0},
		Cost: "0.000412", Split: journal.Split{Input: "0.0002", Output: "0.0002", CacheRead: "0.000012", CacheWrite: "0"},
		HTTPStatus: 200, Duration: 1234 * time.Millisecond, HasDuration: true,
		Tags: map[string]string{"project": "search", "environment": "prod"},
	}
}

func bare() journal.Call {
	return journal.Call{
		At: time.Date(2026, time.December, 14, 8, 0, 0, 0, time.UTC), RequestID: "sha256-0011",
		CallerKind: usage.Person, Caller: "f3a1", Model: "chat-preview", RealModel: "chat-preview", Client: "unknown", Gateway: "default",
		Cost: "0.5",
	}
}

func newMux(j *fakeJournal, o Options) *http.ServeMux {
	mux := http.NewServeMux()
	a := New(j, o, slog.New(slog.DiscardHandler))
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

func TestCalls_authorization(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		actor        *identity.Actor
		expected     int
		expectedCode string
	}{
		{name: "anonymous", expected: http.StatusUnauthorized, expectedCode: "unauthenticated"},
		{name: "non-admin", actor: employee, expected: http.StatusForbidden, expectedCode: "forbidden"},
		{name: "admin", actor: admin, expected: http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			j := &fakeJournal{calls: []journal.Call{priced()}}
			w := get(t, newMux(j, Options{}), "/api/v1/calls", tt.actor)

			if w.Code != tt.expected {
				t.Fatalf("status = %d, want %d", w.Code, tt.expected)
			}

			if tt.expectedCode == "" {
				return
			}

			if errorCode(t, w) != tt.expectedCode {
				t.Errorf("code = %q, want %q", errorCode(t, w), tt.expectedCode)
			}

			if j.asked != 0 || strings.Contains(w.Body.String(), "team-search") {
				t.Error("the journal was read for a refused request")
			}
		})
	}
}

func TestCalls_rows(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{calls: []journal.Call{priced(), bare()}}
	w := get(t, newMux(j, Options{
		TraceURL:  "https://grafana.example.org/explore?trace={traceId}&again={traceId}",
		Retention: journal.Retention{EventMonths: 1, DailyMonths: 13},
	}), "/api/v1/calls", admin)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}

	expected := `{"from":"2026-12-13T09:30:00Z","to":"2026-12-14T09:30:00Z","kept_from":"2026-11-01T00:00:00Z","calls":[` +
		`{"type":"model","time":"2026-12-14T09:12:03.456789Z","request_id":"` + traceID + `-00f067aa0ba902b7",` +
		`"trace_id":"` + traceID + `","trace_url":"https://grafana.example.org/explore?trace=` + traceID + `&again=` + traceID + `",` +
		`"caller_kind":"virtual_key","caller":"team-search","cost_center":"CC-1001","client":"openai-python","gateway":"staging","status":200,` +
		`"duration_ms":1234,"model":"fast","real_model":"mini-2026","tokens":{"input":1200,"output":80,"cache_read":1000,"cache_write":0},` +
		`"cost":"0.000412","cost_by_direction":{"input":"0.0002","output":"0.0002","cache_read":"0.000012","cache_write":"0"},"unpriced":false,` +
		`"metadata":{"environment":"prod","project":"search"}},` +
		`{"type":"model","time":"2026-12-14T08:00:00Z","request_id":"sha256-0011","trace_id":null,"trace_url":null,` +
		`"caller_kind":"person","caller":"f3a1","cost_center":"","client":"unknown","gateway":"default","status":null,"duration_ms":null,` +
		`"model":"chat-preview","real_model":"chat-preview","tokens":{"input":0,"output":0,"cache_read":0,"cache_write":0},` +
		`"cost":"0.5","cost_by_direction":null,"unpriced":false,"metadata":{}}],"next_cursor":null}`

	if got := w.Body.String(); got != expected {
		t.Errorf("body =\n%s\nwant\n%s", got, expected)
	}

	if w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", w.Header().Get("Cache-Control"))
	}
}

func TestCalls_noTraceURL(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{calls: []journal.Call{priced()}}
	w := get(t, newMux(j, Options{}), "/api/v1/calls", admin)

	if !strings.Contains(w.Body.String(), `"trace_id":"`+traceID+`","trace_url":null`) {
		t.Errorf("body = %s, want the trace id without a link", w.Body)
	}
}

func TestCalls_query(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	cursor := encodeCursor(journal.CallPosition{At: at.Add(time.Microsecond), RequestID: "r-1"})

	tests := []struct {
		name     string
		query    string
		expected journal.CallQuery
	}{
		{
			name:     "defaults",
			expected: journal.CallQuery{From: testNow.Add(-24 * time.Hour), To: testNow, Limit: defaultLimit + 1},
		},
		{
			name:     "only to",
			query:    "to=2026-12-01T00:00:00Z",
			expected: journal.CallQuery{From: at.Add(-24 * time.Hour), To: at, Limit: defaultLimit + 1},
		},
		{
			name:  "every filter",
			query: "type=model&from=2026-11-01T00:00:00%2B01:00&to=2026-12-01T00:00:00Z&caller_kind=person&caller=f3a1&cost_center=CC-1&model=fast&client=curl&gateway=staging&metadata.project=Search+relaunch&metadata.environment=prod&unpriced=true&dir=asc&limit=10&cursor=" + cursor,
			expected: journal.CallQuery{
				From: time.Date(2026, time.October, 31, 23, 0, 0, 0, time.UTC), To: at, CallerKind: usage.Person, Caller: "f3a1",
				CostCenter: "CC-1", Model: "fast", Client: "curl", Gateway: "staging", Unpriced: true, Oldest: true, Limit: 11,
				Tags:  map[string]string{"project": "Search relaunch", "environment": "prod"},
				After: &journal.CallPosition{At: at.Add(time.Microsecond), RequestID: "r-1"},
			},
		},
		{
			name:     "key",
			query:    "key=team-search&caller_kind=virtual_key&caller=team-search",
			expected: journal.CallQuery{From: testNow.Add(-24 * time.Hour), To: testNow, CallerKind: usage.VirtualKey, Caller: "team-search", Limit: defaultLimit + 1},
		},
		{
			name:     "newest first and priced too",
			query:    "dir=desc&unpriced=false&limit=200",
			expected: journal.CallQuery{From: testNow.Add(-24 * time.Hour), To: testNow, Limit: maxLimit + 1},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			j := &fakeJournal{}
			if w := get(t, newMux(j, Options{}), "/api/v1/calls?"+tt.query, admin); w.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", w.Code, w.Body)
			}

			got, want := j.query, tt.expected
			if (got.After == nil) != (want.After == nil) || got.After != nil && *got.After != *want.After {
				t.Errorf("After = %+v, want %+v", got.After, want.After)
			}

			got.After, want.After = nil, nil
			if !reflect.DeepEqual(got, want) {
				t.Errorf("query = %+v, want %+v", got, want)
			}
		})
	}
}

func TestCalls_invalid(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("a", maxText+1)
	queries := []string{
		"type=tool",
		"from=yesterday",
		"to=2026-12-01",
		"from=2026-12-01T00:00:00Z&to=2026-12-01T00:00:00Z",
		"from=2026-12-02T00:00:00Z&to=2026-12-01T00:00:00Z",
		"caller_kind=robot",
		"caller=" + long,
		"cost_center=%00",
		"model=%ff",
		"client=" + long,
		"gateway=ai-gateway/agw",
		"metadata.Project=a",
		"metadata.cost_center=CC-1",
		"metadata.project=",
		"metadata.project=+a",
		"metadata.project=a&metadata.project=b",
		"metadata.project=" + strings.Repeat("a", 129),
		"key=a&caller_kind=person",
		"key=a&caller=b",
		"unpriced=yes",
		"dir=up",
		"limit=0",
		"limit=201",
		"limit=ten",
		"cursor=%25%25",
		"cursor=" + rawCursor("2026-12-01T00:00:00Z"),
		"cursor=" + rawCursor("yesterday r-1"),
		"cursor=" + rawCursor("2026-12-01T00:00:00Z "),
		"cursor=" + strings.Repeat("A", maxCursor+1),
	}

	for _, q := range queries {
		t.Run(q, func(t *testing.T) {
			t.Parallel()

			j := &fakeJournal{}
			w := get(t, newMux(j, Options{}), "/api/v1/calls?"+q, admin)

			if w.Code != http.StatusBadRequest || errorCode(t, w) != "invalid_request" {
				t.Errorf("status = %d, body %s; want 400 invalid_request", w.Code, w.Body)
			}

			if j.asked != 0 {
				t.Error("the journal was read")
			}
		})
	}
}

func rawCursor(s string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(s))
}

func TestCalls_paging(t *testing.T) {
	t.Parallel()

	first, second, third := priced(), bare(), bare()
	third.RequestID = "sha256-0010"

	tests := []struct {
		name     string
		calls    []journal.Call
		limit    string
		rows     int
		expected *journal.CallPosition
	}{
		{name: "more than a page", calls: []journal.Call{first, second, third}, limit: "2", rows: 2, expected: &second.CallPosition},
		{name: "exactly a page", calls: []journal.Call{first, second}, limit: "2", rows: 2},
		{name: "less than a page", calls: []journal.Call{first}, limit: "2", rows: 1},
		{name: "empty", limit: "2"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			j := &fakeJournal{calls: tt.calls}
			w := get(t, newMux(j, Options{}), "/api/v1/calls?limit="+tt.limit, admin)

			var out struct {
				Calls      []jsontext.Value `json:"calls"`
				NextCursor *string          `json:"next_cursor"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}

			if len(out.Calls) != tt.rows || out.Calls == nil {
				t.Errorf("calls = %d (%v), want %d and never null", len(out.Calls), out.Calls, tt.rows)
			}

			if tt.expected == nil {
				if out.NextCursor != nil {
					t.Errorf("next_cursor = %q, want null", *out.NextCursor)
				}

				return
			}

			if out.NextCursor == nil {
				t.Fatal("next_cursor = null, want one")
			}

			p, err := decodeCursor(*out.NextCursor)
			if err != nil || p != *tt.expected {
				t.Errorf("next_cursor = %+v, %v; want %+v", p, err, *tt.expected)
			}

			next := get(t, newMux(j, Options{}), "/api/v1/calls?limit=2&cursor="+url.QueryEscape(*out.NextCursor), admin)
			if next.Code != http.StatusOK || j.query.After == nil || *j.query.After != *tt.expected {
				t.Errorf("following the cursor: %d, After %+v", next.Code, j.query.After)
			}
		})
	}
}

func TestCalls_unavailable(t *testing.T) {
	t.Parallel()

	w := get(t, newMux(&fakeJournal{err: errors.New("down")}, Options{}), "/api/v1/calls", admin)
	if w.Code != http.StatusServiceUnavailable || errorCode(t, w) != "unavailable" {
		t.Errorf("status = %d, body %s; want 503 unavailable", w.Code, w.Body)
	}
}

func TestCursor_roundTrip(t *testing.T) {
	t.Parallel()

	for _, p := range []journal.CallPosition{
		{At: time.Date(2026, time.December, 14, 9, 12, 3, 456789000, time.UTC), RequestID: traceID + "-00f067aa0ba902b7"},
		{At: time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC), RequestID: "sha256-00 with space"},
	} {
		got, err := decodeCursor(encodeCursor(p))
		if err != nil || got != p {
			t.Errorf("decodeCursor(encodeCursor(%+v)) = %+v, %v", p, got, err)
		}
	}
}

func TestCheckTraceURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		template string
		valid    bool
	}{
		{"https://tempo.example.org/trace/{traceId}", true},
		{`https://grafana.example.org/explore?left={"queries":[{"query":"{traceId}"}]}`, true},
		{"http://jaeger.example.org:16686/trace/{traceId}", true},
		{"https://tempo.example.org/trace/", false},
		{"https://tempo.example.org/trace/{traceID}", false},
		{"/trace/{traceId}", false},
		{"javascript:alert('{traceId}')", false},
		{"ftp://tempo.example.org/{traceId}", false},
		{"https://user:pw@tempo.example.org/{traceId}", false},
	}

	for _, tt := range tests {
		if err := CheckTraceURL(tt.template); (err == nil) != tt.valid {
			t.Errorf("CheckTraceURL(%q) = %v, want valid %v", tt.template, err, tt.valid)
		}
	}
}
