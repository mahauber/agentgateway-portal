package journal

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

type fakeWriter struct {
	seen    map[string]bool
	err     error
	batches [][]Entry
	tiers   []TierSighting
	tierErr error
}

func (f *fakeWriter) SeeTiers(_ context.Context, seen []TierSighting) (int, error) {
	f.tiers = append(f.tiers, seen...)

	return len(seen), f.tierErr
}

func (f *fakeWriter) Write(_ context.Context, entries []Entry) (int, error) {
	if f.err != nil {
		return 0, f.err
	}

	f.batches = append(f.batches, entries)
	n := 0

	for _, e := range entries {
		if !f.seen[e.RequestID] {
			f.seen[e.RequestID] = true
			n++
		}
	}

	return n, nil
}

func newIngest(w Writer) *Ingest {
	return newLimitedIngest(w, Limits{})
}

func newLimitedIngest(w Writer, l Limits) *Ingest {
	h := NewIngest(w, DefaultMapping(), NewMetrics(), slog.New(slog.DiscardHandler), l)
	h.Now = func() time.Time { return testNow }

	return h
}

func export(tb testing.TB, records ...*logspb.LogRecord) []byte {
	tb.Helper()

	body, err := proto.Marshal(&logspb.LogsData{ResourceLogs: []*logspb.ResourceLogs{{
		Resource:  &resourcepb.Resource{Attributes: nil},
		ScopeLogs: []*logspb.ScopeLogs{{LogRecords: records}},
	}}})
	if err != nil {
		tb.Fatal(err)
	}

	return body
}

func post(h http.Handler, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/logs", bytes.NewReader(body))
	r.Header.Set("Content-Type", protobufType)

	for k, v := range headers {
		r.Header.Set(k, v)
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	return w
}

func zipped(tb testing.TB, body []byte) []byte {
	tb.Helper()

	var b bytes.Buffer

	gz := gzip.NewWriter(&b)
	if _, err := gz.Write(body); err != nil {
		tb.Fatal(err)
	}

	if err := gz.Close(); err != nil {
		tb.Fatal(err)
	}

	return b.Bytes()
}

func statusMessage(t *testing.T, body []byte) (uint64, string) {
	t.Helper()

	var (
		code uint64
		msg  string
	)

	for len(body) > 0 {
		num, typ, n := protowire.ConsumeTag(body)
		if n < 0 {
			t.Fatalf("response is not a google.rpc.Status: %x", body)
		}

		body = body[n:]

		switch {
		case num == 1 && typ == protowire.VarintType:
			code, n = protowire.ConsumeVarint(body)
		case num == 2 && typ == protowire.BytesType:
			msg, n = protowire.ConsumeString(body)
		default:
			t.Fatalf("unexpected field %d in google.rpc.Status", num)
		}

		body = body[n:]
	}

	return code, msg
}

func TestIngestServeHTTP(t *testing.T) {
	t.Parallel()

	tool := &logspb.LogRecord{ObservedTimeUnixNano: 1}
	invalid := replaced(agentCall(), str("agw.ai.usage.cost.total", "free"))
	other := agentCall()
	other.SpanId = []byte{1, 2, 3, 4, 5, 6, 7, 8}

	tests := []struct {
		name              string
		body              []byte
		headers           map[string]string
		expectedStatus    int
		expectedCode      uint64
		expectedAccepted  uint64
		expectedDuplicate uint64
	}{
		{name: "plain", body: export(t, agentCall(), tool, invalid, other), expectedStatus: http.StatusOK, expectedAccepted: 2},
		{name: "gzip", body: zipped(t, export(t, agentCall(), agentCall())), headers: map[string]string{"Content-Encoding": "gzip"}, expectedStatus: http.StatusOK, expectedAccepted: 1, expectedDuplicate: 1},
		{name: "only ignored records", body: export(t, tool), expectedStatus: http.StatusOK},
		{name: "json", body: []byte(`{}`), headers: map[string]string{"Content-Type": "application/json"}, expectedStatus: http.StatusUnsupportedMediaType, expectedCode: codeInvalidArgument},
		{name: "unknown encoding", body: export(t), headers: map[string]string{"Content-Encoding": "zstd"}, expectedStatus: http.StatusUnsupportedMediaType, expectedCode: codeInvalidArgument},
		{name: "broken gzip", body: []byte("plain"), headers: map[string]string{"Content-Encoding": "gzip"}, expectedStatus: http.StatusBadRequest, expectedCode: codeInvalidArgument},
		{name: "not protobuf", body: []byte{0xff, 0xff, 0xff}, expectedStatus: http.StatusBadRequest, expectedCode: codeInvalidArgument},
		{name: "too large", body: zipped(t, make([]byte, defaultMaxBodyBytes+1)), headers: map[string]string{"Content-Encoding": "gzip"}, expectedStatus: http.StatusRequestEntityTooLarge, expectedCode: codeInvalidArgument},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newIngest(&fakeWriter{seen: map[string]bool{}})
			w := post(h, tt.body, tt.headers)

			if w.Code != tt.expectedStatus {
				t.Fatalf("status = %d, want %d", w.Code, tt.expectedStatus)
			}

			if tt.expectedStatus == http.StatusOK && w.Body.Len() != 0 {
				t.Errorf("body = %x, want an empty ExportLogsServiceResponse", w.Body.Bytes())
			}

			if tt.expectedCode != 0 {
				if code, _ := statusMessage(t, w.Body.Bytes()); code != tt.expectedCode {
					t.Errorf("status code = %d, want %d", code, tt.expectedCode)
				}
			}

			if got := h.Metrics.accepted.Load(); got != tt.expectedAccepted {
				t.Errorf("accepted = %d, want %d", got, tt.expectedAccepted)
			}

			if got := h.Metrics.duplicate.Load(); got != tt.expectedDuplicate {
				t.Errorf("duplicate = %d, want %d", got, tt.expectedDuplicate)
			}
		})
	}
}

func TestIngestServeHTTP_writeFails(t *testing.T) {
	t.Parallel()

	h := newIngest(&fakeWriter{err: errors.New("connection refused")})
	w := post(h, export(t, agentCall(), &logspb.LogRecord{ObservedTimeUnixNano: 1}), nil)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 so that the collector retries", w.Code)
	}

	code, msg := statusMessage(t, w.Body.Bytes())
	if code != codeUnavailable || strings.Contains(msg, "refused") {
		t.Errorf("status = %d %q, want UNAVAILABLE without the database error", code, msg)
	}

	if h.Metrics.failed.Load() != 1 || h.Metrics.ignoredOf(ReasonNoCost).Load() != 0 {
		t.Errorf("failed = %d and no_cost = %d, want 1 and 0 until the retry succeeds",
			h.Metrics.failed.Load(), h.Metrics.ignoredOf(ReasonNoCost).Load())
	}
}

func TestIngestServeHTTP_countsIgnored(t *testing.T) {
	t.Parallel()

	h := newIngest(&fakeWriter{seen: map[string]bool{}})
	old := agentCall()
	old.ObservedTimeUnixNano = uint64(testNow.AddDate(0, -3, 0).UnixNano())
	records := []*logspb.LogRecord{
		{ObservedTimeUnixNano: 1},
		replaced(agentCall(), str("agw.ai.usage.cost.total", "free")),
		{Attributes: without(agentCall().GetAttributes(), "agent_namespace", "jwt.sub")},
		old,
		replaced(agentCall(), num("gen_ai.usage.output_tokens", 1_000_000_000_001)),
		replaced(agentCall(), str("portal.gateway", "staging")),
	}

	if w := postAs(WithGateways(t.Context(), "test", []string{"default"}), h, export(t, records...)); w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	for _, r := range Reasons() {
		if got := h.Metrics.ignoredOf(r).Load(); got != 1 {
			t.Errorf("ignored %s = %d, want 1", r, got)
		}
	}
}

func TestIngestServeHTTP_countsUnsplit(t *testing.T) {
	t.Parallel()

	h := newIngest(&fakeWriter{seen: map[string]bool{}})
	split := agentCall(dbl("agw.ai.usage.cost.output", 0.001), dbl("agw.ai.usage.cost.cache_read", 0),
		dbl("agw.ai.usage.cost.cache_write", 0))
	unsplit := agentCall()
	unsplit.SpanId = []byte{1, 2, 3, 4, 5, 6, 7, 8}

	if w := post(h, export(t, split, unsplit, &logspb.LogRecord{ObservedTimeUnixNano: 1}), nil); w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	if a, u := h.Metrics.accepted.Load(), h.Metrics.unsplit.Load(); a != 2 || u != 1 {
		t.Errorf("accepted %d, unsplit %d; want 2 and 1", a, u)
	}
}

func TestIngestServeHTTP_bodyLimit(t *testing.T) {
	t.Parallel()

	h := newIngest(&fakeWriter{seen: map[string]bool{}})
	r := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/logs",
		io.LimitReader(zeroReader{}, defaultMaxBodyBytes+1))
	r.Header.Set("Content-Type", protobufType)

	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", w.Code)
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)

	return len(p), nil
}

func emptyRecords(tb testing.TB, n int) []byte {
	tb.Helper()

	scope := 2 * n
	resource := 1 + protowire.SizeVarint(uint64(scope)) + scope

	head := protowire.AppendTag(nil, 1, protowire.BytesType)
	head = protowire.AppendVarint(head, uint64(resource))
	head = protowire.AppendTag(head, 2, protowire.BytesType)
	head = protowire.AppendVarint(head, uint64(scope))

	chunk := bytes.Repeat([]byte{0x12, 0x00}, 32<<10)

	var b bytes.Buffer

	gz, err := gzip.NewWriterLevel(&b, gzip.BestCompression)
	if err != nil {
		tb.Fatal(err)
	}

	if _, err := gz.Write(head); err != nil {
		tb.Fatal(err)
	}

	for left := n; left > 0; left -= len(chunk) / 2 {
		if _, err := gz.Write(chunk[:2*min(left, len(chunk)/2)]); err != nil {
			tb.Fatal(err)
		}
	}

	if err := gz.Close(); err != nil {
		tb.Fatal(err)
	}

	return b.Bytes()
}

func allocated(f func()) uint64 {
	var before, after runtime.MemStats

	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)

	return after.TotalAlloc - before.TotalAlloc
}

func TestIngestServeHTTP_gzipBomb(t *testing.T) { //nolint:paralleltest // TotalAlloc counts the allocations of every running test
	const bound = 8 * defaultMaxBodyBytes

	bombs := []struct {
		name    string
		records int
	}{
		{name: "63 MiB decoded", records: 63 << 20 / 2},
		{name: "within the body limit", records: (defaultMaxBodyBytes - 16) / 2},
	}

	for _, bomb := range bombs {
		body := emptyRecords(t, bomb.records)
		h := newIngest(&fakeWriter{seen: map[string]bool{}})

		var w *httptest.ResponseRecorder

		n := allocated(func() { w = post(h, body, map[string]string{"Content-Encoding": "gzip"}) })

		if w.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s: status = %d, want 413", bomb.name, w.Code)
		}

		if n > bound {
			t.Errorf("%s: a request of %d bytes allocated %d bytes, want at most %d", bomb.name, len(body), n, bound)
		}

		t.Logf("%s: %d bytes gzip, %d bytes allocated", bomb.name, len(body), n)
	}
}

func TestIngestServeHTTP_largestAccepted(t *testing.T) { //nolint:paralleltest // TotalAlloc counts the allocations of every running test
	const bound = 64 << 20

	records := make([]*logspb.LogRecord, defaultMaxRecords)
	for i := range records {
		records[i] = &logspb.LogRecord{Attributes: make([]*commonpb.KeyValue, messagesPerRecord-2)}
		for j := range records[i].Attributes {
			records[i].Attributes[j] = &commonpb.KeyValue{}
		}
	}

	body := export(t, records...)
	h := newIngest(&fakeWriter{seen: map[string]bool{}})

	var w *httptest.ResponseRecorder

	n := allocated(func() { w = post(h, body, nil) })

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}

	if n > bound {
		t.Errorf("a request of %d bytes allocated %d bytes, want at most %d", len(body), n, bound)
	}

	t.Logf("%d bytes, %d bytes allocated", len(body), n)
}

func nested(depth int) *commonpb.AnyValue {
	v := &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "leaf"}}
	for range depth {
		v = &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: []*commonpb.AnyValue{v}}}}
	}

	return v
}

func TestIngestServeHTTP_limits(t *testing.T) {
	t.Parallel()

	many := func(n int) []*commonpb.KeyValue {
		kv := make([]*commonpb.KeyValue, n)
		for i := range kv {
			kv[i] = str("k", "v")
		}

		return kv
	}

	other := agentCall()
	other.SpanId = []byte{1, 2, 3, 4, 5, 6, 7, 8}

	resource := func(attrs []*commonpb.KeyValue, records ...*logspb.LogRecord) []byte {
		b, err := proto.Marshal(&logspb.LogsData{ResourceLogs: []*logspb.ResourceLogs{{
			Resource:  &resourcepb.Resource{Attributes: attrs},
			ScopeLogs: []*logspb.ScopeLogs{{LogRecords: records}},
		}}})
		if err != nil {
			t.Fatal(err)
		}

		return b
	}

	tests := []struct {
		name           string
		limits         Limits
		body           []byte
		expectedStatus int
	}{
		{name: "at the record limit", limits: Limits{MaxRecords: 2}, body: export(t, agentCall(), other), expectedStatus: http.StatusOK},
		{name: "above the record limit", limits: Limits{MaxRecords: 2}, body: export(t, agentCall(), other, agentCall()), expectedStatus: http.StatusRequestEntityTooLarge},
		{name: "too many attributes", limits: Limits{MaxRecords: 1}, body: export(t, &logspb.LogRecord{Attributes: many(64)}), expectedStatus: http.StatusRequestEntityTooLarge},
		{name: "too many resource attributes", limits: Limits{MaxRecords: 1}, body: resource(many(64), agentCall()), expectedStatus: http.StatusRequestEntityTooLarge},
		{name: "nested values", body: export(t, &logspb.LogRecord{Body: nested((maxDepth - 4) / 2)}), expectedStatus: http.StatusOK},
		{name: "values nested too deeply", body: export(t, &logspb.LogRecord{Body: nested((maxDepth-4)/2 + 1)}), expectedStatus: http.StatusBadRequest},
		{name: "above the body limit", limits: Limits{MaxBodyBytes: 64}, body: export(t, agentCall()), expectedStatus: http.StatusRequestEntityTooLarge},
		{name: "truncated record", body: export(t, agentCall())[:100], expectedStatus: http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := post(newLimitedIngest(&fakeWriter{seen: map[string]bool{}}, tt.limits), tt.body, nil)
			if w.Code != tt.expectedStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.expectedStatus)
			}

			if tt.expectedStatus != http.StatusOK {
				if code, _ := statusMessage(t, w.Body.Bytes()); code != codeInvalidArgument {
					t.Errorf("status code = %d, want INVALID_ARGUMENT", code)
				}
			}
		})
	}
}

type blockingWriter struct {
	entered chan struct{}
	release chan struct{}
}

func (b *blockingWriter) Write(_ context.Context, entries []Entry) (int, error) {
	select {
	case b.entered <- struct{}{}:
		<-b.release
	case <-b.release:
	}

	return len(entries), nil
}

func TestIngestServeHTTP_refusedCallsNameATier(t *testing.T) {
	t.Parallel()

	refused := func(millis uint64, more ...*commonpb.KeyValue) *logspb.LogRecord {
		rec := personCall()
		rec.Attributes = append(without(rec.Attributes, "gen_ai.request.model", "agw.ai.original_model", "agw.ai.usage.cost.total",
			"http.response.status_code"), num("http.status", 429))
		rec.Attributes = append(rec.Attributes, more...)
		rec.ObservedTimeUnixNano += millis * uint64(time.Millisecond)

		return rec
	}
	small, large := str("portal.tier", "small"), str("portal.tier", "large")
	other := str("portal.gateway", "staging")

	body := export(t, refused(1, small), refused(3, large), refused(2, small), refused(1), refused(1, small, other),
		refused(9, small, str("caller_kind", "virtual_key"), str("virtual_key", "k")), refused(1, small, str("portal.gateway", "Not A Name")))

	for name, tt := range map[string]struct {
		limit func(context.Context, string, []string) context.Context
		err   error
		want  []string
	}{
		"any gateway":       {nil, nil, []string{"default large", "staging small"}},
		"one gateway":       {WithGateways, nil, []string{"default large"}},
		"only observed":     {ObserveGateways, nil, []string{"default large", "staging small"}},
		"the write failing": {nil, errors.New("no connection"), []string{"default large", "staging small"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fw := &fakeWriter{seen: map[string]bool{}, tierErr: tt.err}
			h := newIngest(fw)

			ctx := t.Context()
			if tt.limit != nil {
				ctx = tt.limit(ctx, "token/default", []string{"default"})
			}

			if w := postAs(ctx, h, body); w.Code != http.StatusOK || len(fw.batches) != 0 {
				t.Fatalf("status = %d with %d batches, want 200 and no call recorded", w.Code, len(fw.batches))
			}

			var got []string
			for _, s := range fw.tiers {
				got = append(got, s.Gateway+" "+s.Tier)
			}

			slices.Sort(got)

			if !slices.Equal(got, tt.want) {
				t.Errorf("tiers = %q, want the newest per caller and gateway: %q", got, tt.want)
			}

			if n := h.Metrics.ignoredOf(ReasonNoCost).Load(); n != 7 {
				t.Errorf("%d records ignored as no_cost, want all 7", n)
			}
		})
	}
}

func (*blockingWriter) SeeTiers(context.Context, []TierSighting) (int, error) { return 0, nil }

func TestIngestServeHTTP_concurrency(t *testing.T) {
	t.Parallel()

	const limit = 2

	bw := &blockingWriter{entered: make(chan struct{}), release: make(chan struct{})}
	h := newLimitedIngest(bw, Limits{MaxConcurrent: limit})
	body := export(t, agentCall())

	codes := make(chan int, limit)

	for range limit {
		go func() { codes <- post(h, body, nil).Code }()
	}

	for range limit {
		<-bw.entered
	}

	w := post(h, body, nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status beyond the limit = %d, want 503 so that the sender retries", w.Code)
	}

	if code, _ := statusMessage(t, w.Body.Bytes()); code != codeUnavailable {
		t.Errorf("status code = %d, want UNAVAILABLE", code)
	}

	close(bw.release)

	for range limit {
		if code := <-codes; code != http.StatusOK {
			t.Errorf("status within the limit = %d, want 200", code)
		}
	}

	if w := post(h, body, nil); w.Code != http.StatusOK {
		t.Errorf("status after the others finished = %d, want 200", w.Code)
	}
}
