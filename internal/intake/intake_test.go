package intake

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	authenticationv1 "k8s.io/api/authentication/v1"

	"github.com/mahauber/agentgateway-portal/internal/journal"
)

type entries struct {
	written []journal.Entry
}

func (e *entries) Write(_ context.Context, list []journal.Entry) (int, error) {
	e.written = append(e.written, list...)

	return len(list), nil
}

func (*entries) SeeTiers(context.Context, []journal.TierSighting) (int, error) { return 0, nil }

func call(gateway string, span byte) *logspb.LogRecord {
	kv := func(k string, v *commonpb.AnyValue) *commonpb.KeyValue { return &commonpb.KeyValue{Key: k, Value: v} }
	s := func(v string) *commonpb.AnyValue {
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}
	}
	n := func(v int64) *commonpb.AnyValue {
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: v}}
	}

	return &logspb.LogRecord{
		ObservedTimeUnixNano: uint64(time.Now().Add(-time.Minute).UnixNano()),
		TraceId:              bytes.Repeat([]byte{7}, 16),
		SpanId:               []byte{0, 0, 0, 0, 0, 0, 0, span},
		Attributes: []*commonpb.KeyValue{
			kv("caller_kind", s("virtual_key")), kv("virtual_key", s("team-a")), kv("http.response.status_code", n(200)),
			kv("gen_ai.request.model", s("spark-base")), kv("gen_ai.usage.input_tokens", n(10)),
			kv("gen_ai.usage.output_tokens", n(2)), kv("agw.ai.usage.cost.total", s("0.001")), kv("portal.gateway", s(gateway)),
		},
	}
}

func export(t *testing.T, records ...*logspb.LogRecord) []byte {
	t.Helper()

	b, err := proto.Marshal(&logspb.LogsData{ResourceLogs: []*logspb.ResourceLogs{{ScopeLogs: []*logspb.ScopeLogs{{LogRecords: records}}}}})
	if err != nil {
		t.Fatal(err)
	}

	return b
}

func send(t *testing.T, h http.Handler, authorization string, body []byte) *httptest.ResponseRecorder {
	t.Helper()

	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/logs", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/x-protobuf")

	if authorization != "" {
		r.Header.Set("Authorization", authorization)
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	return w
}

func rejected(t *testing.T, body []byte) uint64 {
	t.Helper()

	num, typ, n := protowire.ConsumeTag(body)
	if n < 0 || num != 1 || typ != protowire.BytesType {
		t.Fatalf("response %x is not an ExportLogsServiceResponse with a partial success", body)
	}

	inner, _ := protowire.ConsumeBytes(body[n:])
	num, typ, n = protowire.ConsumeTag(inner)

	if n < 0 || num != 1 || typ != protowire.VarintType {
		t.Fatalf("partial success %x does not start with rejected_log_records", inner)
	}

	v, _ := protowire.ConsumeVarint(inner[n:])

	return v
}

func guarded(t *testing.T, enforce bool, cluster *fakeCluster) (*Guard, http.Handler, *entries, *journal.Metrics) {
	t.Helper()

	dir := t.TempDir()
	mountSecret(t, dir, map[string]string{"default": hashOf("gw-default"), "staging": hashOf("gw-staging")})

	tokens, err := LoadTokens(dir, []string{"default", "staging", "lab"}, discard())
	if err != nil {
		t.Fatal(err)
	}

	accounts := newAccounts(t, cluster, &fakeCluster{})
	g := NewGuard(tokens, accounts, enforce, discard())
	g.now = func() time.Time { return testNow }
	w := &entries{}
	m := journal.NewMetrics()

	return g, g.Wrap(journal.NewIngest(w, journal.DefaultMapping(), m, slog.New(slog.DiscardHandler), journal.Limits{})), w, m
}

func TestGuard_enforce(t *testing.T) {
	t.Parallel()

	collector := saToken(t, "otel", "collector", time.Time{}, "1")
	broken := saToken(t, "otel", "collector", time.Time{}, "broken")
	cluster := &fakeCluster{valid: map[string]authenticationv1.TokenReviewStatus{
		collector: passed("system:serviceaccount:otel:collector", "agentgateway-portal"),
	}}

	tests := []struct {
		name          string
		authorization string
		records       []*logspb.LogRecord
		status        int
		written       []string
		rejected      uint64
	}{
		{name: "no credential", records: []*logspb.LogRecord{call("default", 1)}, status: http.StatusUnauthorized},
		{name: "not a bearer token", authorization: "Basic Z3c6ZGVmYXVsdA==", records: []*logspb.LogRecord{call("default", 1)}, status: http.StatusUnauthorized},
		{name: "unknown token", authorization: "Bearer gw-other", records: []*logspb.LogRecord{call("default", 1)}, status: http.StatusUnauthorized},
		{name: "token of the gateway", authorization: "Bearer gw-default", records: []*logspb.LogRecord{call("default", 1)}, status: http.StatusOK, written: []string{"default"}},
		{name: "lower-case scheme", authorization: "bearer gw-staging", records: []*logspb.LogRecord{call("staging", 1)}, status: http.StatusOK, written: []string{"staging"}},
		{
			name: "records of another gateway are refused alone", authorization: "Bearer gw-staging",
			records: []*logspb.LogRecord{call("staging", 1), call("default", 2), call("lab", 3)},
			status:  http.StatusOK, written: []string{"staging"}, rejected: 2,
		},
		{name: "collector for its gateways", authorization: "Bearer " + collector, records: []*logspb.LogRecord{call("default", 1), call("staging", 2)}, status: http.StatusOK, written: []string{"default"}, rejected: 1},
		{name: "collector token the cluster refuses", authorization: "Bearer " + broken, records: []*logspb.LogRecord{call("default", 1)}, status: http.StatusUnauthorized},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, h, w, _ := guarded(t, true, cluster)
			res := send(t, h, tt.authorization, export(t, tt.records...))

			if res.Code != tt.status {
				t.Fatalf("status = %d, want %d: %x", res.Code, tt.status, res.Body.Bytes())
			}

			if tt.status == http.StatusUnauthorized && res.Header().Get("WWW-Authenticate") != "Bearer" {
				t.Errorf("401 without WWW-Authenticate: Bearer")
			}

			var got []string
			for _, e := range w.written {
				got = append(got, e.Gateway)
			}

			if strings.Join(got, ",") != strings.Join(tt.written, ",") {
				t.Errorf("written gateways = %v, want %v", got, tt.written)
			}

			switch {
			case tt.rejected > 0:
				if n := rejected(t, res.Body.Bytes()); n != tt.rejected {
					t.Errorf("rejected_log_records = %d, want %d", n, tt.rejected)
				}
			case tt.status == http.StatusOK && res.Body.Len() != 0:
				t.Errorf("body = %x, want an empty ExportLogsServiceResponse", res.Body.Bytes())
			}
		})
	}
}

func TestGuard_reviewUnavailable(t *testing.T) {
	t.Parallel()

	_, h, w, _ := guarded(t, true, &fakeCluster{err: errors.New("connection refused")})
	res := send(t, h, "Bearer "+saToken(t, "otel", "collector", time.Time{}, "1"), export(t, call("default", 1)))

	if res.Code != http.StatusServiceUnavailable || len(w.written) != 0 {
		t.Errorf("status = %d with %d written, want 503, which the sender retries, and nothing written", res.Code, len(w.written))
	}
}

func TestGuard_observe(t *testing.T) {
	t.Parallel()

	g, h, w, m := guarded(t, false, &fakeCluster{err: errors.New("connection refused")})

	for _, authorization := range []string{"", "Bearer gw-other", "Bearer " + saToken(t, "otel", "collector", time.Time{}, "1"), "Bearer gw-staging"} {
		if res := send(t, h, authorization, export(t, call("default", 1))); res.Code != http.StatusOK || res.Body.Len() != 0 {
			t.Errorf("%q: status = %d, body %x; want 200 without a partial success while not enforced", authorization, res.Code, res.Body.Bytes())
		}
	}

	if len(w.written) != 4 {
		t.Errorf("%d records written, want the call of every request", len(w.written))
	}

	if n := m.MismatchObserved(); n != 1 {
		t.Errorf("observed mismatches = %d, want 1: the call of default sent with the token of staging", n)
	}

	if n := m.Ignored(journal.ReasonGatewayMismatch); n != 0 {
		t.Errorf("gateway_mismatch = %d, want 0 while not enforced", n)
	}

	expected := `
# HELP journal_intake_auth_mode 1 for the mode of the OTLP intake's credential check: enforce refuses requests without a known credential, observe only counts them.
# TYPE journal_intake_auth_mode gauge
journal_intake_auth_mode{mode="observe"} 1
# HELP journal_intake_credential_last_used_timestamp_seconds Unix time this pod last accepted an export request with the credential, 0 before the first; one series per loaded token hash and configured collector.
# TYPE journal_intake_credential_last_used_timestamp_seconds gauge
journal_intake_credential_last_used_timestamp_seconds{id="` + hashOf("gw-default")[:12] + `",kind="token",name="default"} 0
journal_intake_credential_last_used_timestamp_seconds{id="` + hashOf("gw-staging")[:12] + `",kind="token",name="staging"} ` + strconv.FormatInt(testNow.Unix(), 10) + `
journal_intake_credential_last_used_timestamp_seconds{id="otel/collector",kind="serviceaccount",name="local"} 0
journal_intake_credential_last_used_timestamp_seconds{id="otel/relay",kind="serviceaccount",name="staging"} 0
# HELP journal_intake_review_errors_total Export requests whose ServiceAccount token could not be checked, because a TokenReview failed or timed out (failed) or every review slot was taken (busy); refused with 503 in the mode enforce.
# TYPE journal_intake_review_errors_total counter
journal_intake_review_errors_total{reason="busy"} 0
journal_intake_review_errors_total{reason="failed"} 1
# HELP journal_intake_review_fallbacks_total Export requests whose ServiceAccount token was accepted on an earlier passed TokenReview, before the token expired, because every review slot was taken.
# TYPE journal_intake_review_fallbacks_total counter
journal_intake_review_fallbacks_total 0
# HELP journal_intake_token_hashes Token hashes this pod has loaded per gateway; a reload that would leave a gateway that had one without any is refused.
# TYPE journal_intake_token_hashes gauge
journal_intake_token_hashes{gateway="default"} 1
journal_intake_token_hashes{gateway="lab"} 0
journal_intake_token_hashes{gateway="staging"} 1
# HELP journal_intake_unauthenticated_total Export requests without a bearer token (missing) or with one that no credential matches (unknown); refused with 401 in the mode enforce.
# TYPE journal_intake_unauthenticated_total counter
journal_intake_unauthenticated_total{reason="missing"} 1
journal_intake_unauthenticated_total{reason="unknown"} 1
`
	if err := testutil.CollectAndCompare(g, strings.NewReader(expected)); err != nil {
		t.Error(err)
	}
}

func TestBearer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		header   string
		expected string
	}{
		{header: "Bearer abc", expected: "abc"},
		{header: "BEARER abc", expected: "abc"},
		{header: "Bearer  abc ", expected: "abc"},
		{header: "Bearer"},
		{header: "Bearer "},
		{header: "Bearer a b"},
		{header: "Token abc"},
		{header: ""},
	}

	for _, tt := range tests {
		t.Run(tt.header, func(t *testing.T) {
			t.Parallel()

			got, ok := bearer(tt.header)
			if ok != (tt.expected != "") || got != tt.expected && ok {
				t.Errorf("bearer(%q) = %q, %v; want %q", tt.header, got, ok, tt.expected)
			}
		})
	}
}
