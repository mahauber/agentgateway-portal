package costsapi

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

type fakeJournal struct {
	err         error
	lossErr     error
	losses      []usage.PriceLoss
	from, to    time.Time
	gateway     string
	tags        map[string]string
	since       time.Time
	lossGateway string
	lossKind    usage.CallerKind
	lossCaller  string
}

func (f *fakeJournal) PriceLosses(_ context.Context, since time.Time, gateway string, kind usage.CallerKind, caller string) ([]usage.PriceLoss, error) {
	f.since, f.lossGateway, f.lossKind, f.lossCaller = since, gateway, kind, caller

	return f.losses, f.lossErr
}

func (f *fakeJournal) Summary(_ context.Context, from, to time.Time, gateway string, tags map[string]string) (journal.Summary, error) {
	f.from, f.to, f.gateway, f.tags = from, to, gateway, tags
	start := time.Date(2026, time.November, 11, 0, 0, 0, 0, time.UTC)

	return journal.Summary{
		Cost: 41_236_000, Calls: 31904, Tokens: 248_000_000, Unpriced: 12, JournalStart: &start,
		ByCallerKind: []journal.KindSummary{
			{Kind: usage.Person, Cost: 24_410_000, Calls: 20410},
			{Kind: usage.Machine, Cost: 764_000, Calls: 364},
		},
		ByGateway: []journal.GatewaySummary{
			{Gateway: "default", Cost: 40_000_000, Calls: 30000},
			{Gateway: "staging", Cost: 1_236_000, Calls: 1904},
		},
	}, f.err
}

type fakeExporter struct {
	focus.Exporter

	failBefore error
	failAfter  error
	filter     focus.Filter
	version    focus.Version
	format     focus.Format
	limit      int
}

func newFakeExporter() *fakeExporter {
	e, err := focus.New(nil, focus.Options{})
	if err != nil {
		panic(err)
	}

	return &fakeExporter{Exporter: *e}
}

func (f *fakeExporter) Count(_ context.Context, filter focus.Filter) (int64, error) {
	f.filter = filter

	return 4812, nil
}

func (f *fakeExporter) Export(_ context.Context, filter focus.Filter, v focus.Version, format focus.Format, begin func() io.Writer) error {
	f.filter, f.version, f.format = filter, v, format
	if f.failBefore != nil {
		return f.failBefore
	}

	w := begin()
	_, _ = io.WriteString(w, "BilledCost,Tags\n0.5,{}\n")

	return f.failAfter
}

func (f *fakeExporter) Preview(_ context.Context, filter focus.Filter, v focus.Version, limit int) ([]focus.Row, error) {
	f.filter, f.version, f.limit = filter, v, limit
	if f.failBefore != nil {
		return nil, f.failBefore
	}

	tags := `{"agentgateway/caller": "team-a"}`
	start := time.Date(2026, time.November, 30, 0, 0, 0, 0, time.FixedZone("CET", 3600))

	return []focus.Row{{BilledCost: "1.2049", ChargePeriodStart: start, Tags: tags, SkuPriceDetails: "{}"}}, nil
}

type fakeCounter struct{}

func (fakeCounter) Unpriced() uint64 {
	return 17
}

var testNow = time.Date(2026, time.December, 11, 14, 10, 0, 0, time.UTC)

func newMux(j *fakeJournal, e *fakeExporter) *http.ServeMux {
	mux := http.NewServeMux()
	a := New(j, e, fakeCounter{}, slog.New(slog.DiscardHandler))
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

var (
	admin    = &identity.Actor{Name: "admin1", Admin: true}
	employee = &identity.Actor{Name: "employee1"}
)

func TestRoutes_authorization(t *testing.T) {
	t.Parallel()

	paths := []string{
		"/api/v1/focus?from=2026-11-01&to=2026-11-30",
		"/api/v1/focus?from=2026-11-01&to=2026-11-30&format=parquet",
		"/api/v1/focus?from=2026-11-01&to=2026-11-30&version=1.4",
		"/api/v1/focus/preview?from=2026-11-01&to=2026-11-30",
		"/api/v1/costs/summary?from=2026-11-01&to=2026-11-30",
	}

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

	for _, path := range paths {
		for _, tt := range tests {
			t.Run(tt.name+" "+path, func(t *testing.T) {
				t.Parallel()

				w := get(t, newMux(&fakeJournal{}, newFakeExporter()), path, tt.actor)
				if w.Code != tt.expected {
					t.Fatalf("status = %d, want %d", w.Code, tt.expected)
				}

				if tt.expectedCode != "" && errorCode(t, w) != tt.expectedCode {
					t.Errorf("code = %q, want %q", errorCode(t, w), tt.expectedCode)
				}

				if tt.expectedCode != "" && strings.Contains(w.Body.String(), "BilledCost") {
					t.Error("cost data in a refused answer")
				}
			})
		}
	}
}

func TestSummary(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{}
	w := get(t, newMux(j, newFakeExporter()), "/api/v1/costs/summary?from=2026-11-01&to=2026-11-30", admin)

	expected := `{"from":"2026-11-01","to":"2026-11-30","currency":"EUR","cost":"412.36","calls":31904,"tokens":248000000,` +
		`"rows":4812,"by_caller_kind":[{"caller_kind":"person","cost":"244.10","calls":20410},` +
		`{"caller_kind":"machine","cost":"7.64","calls":364}],"by_gateway":[{"gateway":"default","cost":"400.00","calls":30000},` +
		`{"gateway":"staging","cost":"12.36","calls":1904}],"unpriced":17,"unpriced_calls":12,"journal_start":"2026-11-11T00:00:00Z",` +
		`"price_losses":[]}`

	if w.Code != http.StatusOK || w.Body.String() != expected {
		t.Errorf("summary = %d %s\nwant %s", w.Code, w.Body.String(), expected)
	}

	if !j.from.Equal(time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)) || !j.to.Equal(time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("summary range %v to %v", j.from, j.to)
	}

	if j.gateway != "" || j.lossGateway != "" {
		t.Errorf("summary of gateway %q, price losses of %q; want every gateway", j.gateway, j.lossGateway)
	}
}

func TestSummary_metadata(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{}
	e := newFakeExporter()

	w := get(t, newMux(j, e), "/api/v1/costs/summary?from=2026-11-01&to=2026-11-30&metadata.project=search&metadata.environment=prod", admin)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}

	expected := map[string]string{"project": "search", "environment": "prod"}
	if !reflect.DeepEqual(j.tags, expected) || !reflect.DeepEqual(e.filter.Metadata, expected) {
		t.Errorf("summary of tags %v, rows of %v; want %v", j.tags, e.filter.Metadata, expected)
	}

	w = get(t, newMux(&fakeJournal{}, newFakeExporter()), "/api/v1/costs/summary?from=2026-11-01&to=2026-11-30&metadata.gateway=staging", admin)
	if w.Code != http.StatusBadRequest || errorCode(t, w) != "invalid_request" {
		t.Errorf("reserved name: status = %d, body %s; want 400 invalid_request", w.Code, w.Body)
	}
}

func TestSummary_gateway(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{}

	w := get(t, newMux(j, newFakeExporter()), "/api/v1/costs/summary?from=2026-11-01&to=2026-11-30&gateway=staging", admin)
	if w.Code != http.StatusOK || j.gateway != "staging" || j.lossGateway != "staging" {
		t.Errorf("summary = %d, gateway %q, price losses of %q; want 200 for staging", w.Code, j.gateway, j.lossGateway)
	}

	w = get(t, newMux(&fakeJournal{}, newFakeExporter()), "/api/v1/costs/summary?from=2026-11-01&to=2026-11-30&gateway=Not_A_Name", admin)
	if w.Code != http.StatusBadRequest || errorCode(t, w) != "invalid_request" {
		t.Errorf("summary with a bad gateway = %d %s, want 400 invalid_request", w.Code, w.Body.String())
	}
}

func TestSummary_priceLosses(t *testing.T) {
	t.Parallel()

	j := &fakeJournal{losses: []usage.PriceLoss{{
		Gateway: "default", Model: "chat-large", RealModel: "chat-large-2026", LastPriced: time.Date(2026, time.December, 10, 9, 30, 0, 0, time.UTC),
		FirstUnpriced: time.Date(2026, time.December, 10, 9, 31, 5, 0, time.UTC), Unpriced: 37,
	}}}
	w := get(t, newMux(j, newFakeExporter()), "/api/v1/costs/summary?from=2026-11-01&to=2026-11-30", admin)

	var out struct {
		PriceLosses jsontext.Value `json:"price_losses"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
		t.Fatalf("summary = %d %s: %v", w.Code, w.Body.String(), err)
	}

	expected := `[{"gateway":"default","model":"chat-large","real_model":"chat-large-2026","last_priced":"2026-12-10T09:30:00Z",` +
		`"first_unpriced":"2026-12-10T09:31:05Z","unpriced_calls":37}]`
	if string(out.PriceLosses) != expected {
		t.Errorf("price_losses = %s, want %s", out.PriceLosses, expected)
	}

	if !j.since.Equal(testNow.Add(-7*24*time.Hour)) || j.lossKind != "" || j.lossCaller != "" {
		t.Errorf("price losses asked since %v for %q/%q, want since %v for every caller", j.since, j.lossKind, j.lossCaller, testNow.Add(-7*24*time.Hour))
	}
}

func TestSummary_errors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		path         string
		journal      *fakeJournal
		expected     int
		expectedCode string
	}{
		{name: "no range", path: "/api/v1/costs/summary", journal: &fakeJournal{}, expected: http.StatusBadRequest, expectedCode: "invalid_request"},
		{name: "to before from", path: "/api/v1/costs/summary?from=2026-11-02&to=2026-11-01", journal: &fakeJournal{}, expected: http.StatusBadRequest, expectedCode: "invalid_request"},
		{name: "not a day", path: "/api/v1/costs/summary?from=2026-11-01T00:00:00Z&to=2026-11-30", journal: &fakeJournal{}, expected: http.StatusBadRequest, expectedCode: "invalid_request"},
		{name: "database down", path: "/api/v1/costs/summary?from=2026-11-01&to=2026-11-30", journal: &fakeJournal{err: errors.New("connection refused")}, expected: http.StatusServiceUnavailable, expectedCode: "unavailable"},
		{name: "price losses fail", path: "/api/v1/costs/summary?from=2026-11-01&to=2026-11-30", journal: &fakeJournal{lossErr: errors.New("connection refused")}, expected: http.StatusServiceUnavailable, expectedCode: "unavailable"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := get(t, newMux(tt.journal, newFakeExporter()), tt.path, admin)
			if w.Code != tt.expected || errorCode(t, w) != tt.expectedCode {
				t.Errorf("= %d %s, want %d %s", w.Code, w.Body.String(), tt.expected, tt.expectedCode)
			}

			if strings.Contains(w.Body.String(), "refused") {
				t.Error("the database error reached the client")
			}
		})
	}
}

func TestFocus(t *testing.T) {
	t.Parallel()

	e := newFakeExporter()
	w := get(t, newMux(&fakeJournal{}, e), "/api/v1/focus?from=2026-11-01&to=2026-11-30&caller_kind=virtual_key&cost_center=CC-1&gateway=staging&metadata.project=search", admin)

	if w.Code != http.StatusOK || w.Body.String() != "BilledCost,Tags\n0.5,{}\n" {
		t.Fatalf("focus = %d %q", w.Code, w.Body.String())
	}

	for header, value := range map[string]string{
		"Content-Type":        "text/csv; charset=utf-8",
		"Content-Disposition": `attachment; filename="focus-2026-11-01-2026-11-30.csv"`,
		"Cache-Control":       "no-store",
	} {
		if got := w.Header().Get(header); got != value {
			t.Errorf("%s = %q, want %q", header, got, value)
		}
	}

	if e.format != focus.CSV || e.version != focus.Version15 || e.filter.CallerKind != usage.VirtualKey || e.filter.CostCenter != "CC-1" ||
		e.filter.Gateway != "staging" || e.filter.Metadata["project"] != "search" {
		t.Errorf("export of %+v as %s %s", e.filter, e.version, e.format)
	}
}

func TestFocus_version(t *testing.T) {
	t.Parallel()

	tests := []struct {
		query           string
		expectedVersion focus.Version
		expectedFormat  focus.Format
		expectedType    string
	}{
		{query: "", expectedVersion: focus.Version15, expectedFormat: focus.CSV, expectedType: "text/csv; charset=utf-8"},
		{query: "&version=1.5", expectedVersion: focus.Version15, expectedFormat: focus.CSV, expectedType: "text/csv; charset=utf-8"},
		{query: "&version=1.4", expectedVersion: focus.Version14, expectedFormat: focus.CSV, expectedType: "text/csv; charset=utf-8"},
		{query: "&format=parquet&version=1.4", expectedVersion: focus.Version14, expectedFormat: focus.Parquet, expectedType: "application/vnd.apache.parquet"},
		{query: "&format=parquet", expectedVersion: focus.Version15, expectedFormat: focus.Parquet, expectedType: "application/vnd.apache.parquet"},
	}

	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			t.Parallel()

			e := newFakeExporter()
			w := get(t, newMux(&fakeJournal{}, e), "/api/v1/focus?from=2026-11-01&to=2026-11-30"+tt.query, admin)

			if w.Code != http.StatusOK || w.Header().Get("Content-Type") != tt.expectedType {
				t.Errorf("= %d %q, want 200 %q", w.Code, w.Header().Get("Content-Type"), tt.expectedType)
			}

			if e.version != tt.expectedVersion || e.format != tt.expectedFormat {
				t.Errorf("export of %s as %s, want %s as %s", e.version, e.format, tt.expectedVersion, tt.expectedFormat)
			}
		})
	}
}

func TestFocus_errors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		path         string
		failBefore   error
		expected     int
		expectedCode string
	}{
		{name: "93 days", path: "/api/v1/focus?from=2026-09-01&to=2026-12-02", expected: http.StatusBadRequest, expectedCode: "range_too_long"},
		{name: "unknown format", path: "/api/v1/focus?from=2026-11-01&to=2026-11-30&format=xlsx", expected: http.StatusBadRequest, expectedCode: "invalid_request"},
		{name: "unknown caller kind", path: "/api/v1/focus?from=2026-11-01&to=2026-11-30&caller_kind=robot", expected: http.StatusBadRequest, expectedCode: "invalid_request"},
		{name: "missing to", path: "/api/v1/focus?from=2026-11-01", expected: http.StatusBadRequest, expectedCode: "invalid_request"},
		{name: "version 1.3", path: "/api/v1/focus?from=2026-11-01&to=2026-11-30&version=1.3", expected: http.StatusBadRequest, expectedCode: "invalid_request"},
		{name: "version with v", path: "/api/v1/focus?from=2026-11-01&to=2026-11-30&version=v1.5", expected: http.StatusBadRequest, expectedCode: "invalid_request"},
		{name: "version 1.50", path: "/api/v1/focus?from=2026-11-01&to=2026-11-30&version=1.50", expected: http.StatusBadRequest, expectedCode: "invalid_request"},
		{name: "database down", path: "/api/v1/focus?from=2026-11-01&to=2026-11-30", failBefore: errors.New("connection refused"), expected: http.StatusServiceUnavailable, expectedCode: "unavailable"},
		{name: "busy", path: "/api/v1/focus?from=2026-11-01&to=2026-11-30", failBefore: focus.ErrBusy, expected: http.StatusTooManyRequests, expectedCode: "busy"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := newFakeExporter()
			e.failBefore = tt.failBefore

			w := get(t, newMux(&fakeJournal{}, e), tt.path, admin)
			if w.Code != tt.expected || errorCode(t, w) != tt.expectedCode {
				t.Errorf("= %d %s, want %d %s", w.Code, w.Body.String(), tt.expected, tt.expectedCode)
			}
		})
	}
}

func TestFocus_cutShort(t *testing.T) {
	t.Parallel()

	e := newFakeExporter()
	e.failAfter = errors.New("connection reset")

	mux := newMux(&fakeJournal{}, e)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(identity.WithActor(r.Context(), *admin)))
	}))
	defer srv.Close()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/api/v1/focus?from=2026-11-01&to=2026-11-30", nil)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := srv.Client().Do(req)
	if err != nil {
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Error("a cut short export read as complete")
	}
}

func TestPreview(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		query           string
		expectedVersion focus.Version
		expectedLimit   int
	}{
		{name: "defaults", query: "", expectedVersion: focus.Version15, expectedLimit: 10},
		{name: "four rows of 1.4", query: "&limit=4&version=1.4", expectedVersion: focus.Version14, expectedLimit: 4},
		{name: "the most rows", query: "&limit=100", expectedVersion: focus.Version15, expectedLimit: focus.MaxPreviewRows},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := newFakeExporter()
			w := get(t, newMux(&fakeJournal{}, e), "/api/v1/focus/preview?from=2026-11-01&to=2026-11-30&caller_kind=virtual_key&cost_center=CC-1"+tt.query, admin)

			if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("preview = %d %q %q", w.Code, w.Header().Get("Content-Type"), w.Header().Get("Cache-Control"))
			}

			if e.version != tt.expectedVersion || e.limit != tt.expectedLimit || e.filter.CallerKind != usage.VirtualKey || e.filter.CostCenter != "CC-1" {
				t.Errorf("preview of %+v as %s, %d rows", e.filter, e.version, e.limit)
			}

			checkPreviewBody(t, w.Body.Bytes(), tt.expectedVersion)
		})
	}
}

func checkPreviewBody(t *testing.T, body []byte, version focus.Version) {
	t.Helper()

	var out struct {
		Version string                      `json:"version"`
		Rows    []map[string]jsontext.Value `json:"rows"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Version != string(version) || len(out.Rows) != 1 {
		t.Fatalf("body %s: %v", body, err)
	}

	for column, expected := range map[string]string{
		"BilledCost":        `"1.2049"`,
		"ChargePeriodStart": `"2026-11-29T23:00:00Z"`,
		"ChargeClass":       `null`,
		"Tags":              `{"agentgateway/caller":"team-a"}`,
	} {
		if got := string(out.Rows[0][column]); got != expected {
			t.Errorf("%s = %s, want %s", column, got, expected)
		}
	}

	for _, column := range []string{"PrincipalId", "SubAccountId", "SubAccountName", "SubAccountType"} {
		if _, ok := out.Rows[0][column]; ok != (version == focus.Version15) {
			t.Errorf("%s in version %s: %t", column, version, ok)
		}
	}
}

func TestPreview_errors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		query        string
		failBefore   error
		expected     int
		expectedCode string
	}{
		{name: "limit 0", query: "from=2026-11-01&to=2026-11-30&limit=0", expected: http.StatusBadRequest, expectedCode: "invalid_request"},
		{name: "limit over the most", query: "from=2026-11-01&to=2026-11-30&limit=101", expected: http.StatusBadRequest, expectedCode: "invalid_request"},
		{name: "limit not a number", query: "from=2026-11-01&to=2026-11-30&limit=4x", expected: http.StatusBadRequest, expectedCode: "invalid_request"},
		{name: "93 days", query: "from=2026-09-01&to=2026-12-02", expected: http.StatusBadRequest, expectedCode: "range_too_long"},
		{name: "unknown caller kind", query: "from=2026-11-01&to=2026-11-30&caller_kind=robot", expected: http.StatusBadRequest, expectedCode: "invalid_request"},
		{name: "version 1.3", query: "from=2026-11-01&to=2026-11-30&version=1.3", expected: http.StatusBadRequest, expectedCode: "invalid_request"},
		{name: "missing from", query: "to=2026-11-30", expected: http.StatusBadRequest, expectedCode: "invalid_request"},
		{name: "database down", query: "from=2026-11-01&to=2026-11-30", failBefore: errors.New("connection refused"), expected: http.StatusServiceUnavailable, expectedCode: "unavailable"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e := newFakeExporter()
			e.failBefore = tt.failBefore

			w := get(t, newMux(&fakeJournal{}, e), "/api/v1/focus/preview?"+tt.query, admin)
			if w.Code != tt.expected || errorCode(t, w) != tt.expectedCode {
				t.Errorf("= %d %s, want %d %s", w.Code, w.Body.String(), tt.expected, tt.expectedCode)
			}

			if strings.Contains(w.Body.String(), "refused") {
				t.Error("the database error reached the client")
			}
		})
	}
}
