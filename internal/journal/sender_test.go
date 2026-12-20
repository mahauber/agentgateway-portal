package journal

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/encoding/protowire"
)

func postAs(ctx context.Context, h http.Handler, body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/logs", bytes.NewReader(body))
	r.Header.Set("Content-Type", protobufType)

	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	return w
}

func partialSuccessOf(t *testing.T, body []byte) (uint64, string) {
	t.Helper()

	num, typ, n := protowire.ConsumeTag(body)
	if n < 0 || num != 1 || typ != protowire.BytesType {
		t.Fatalf("response %x is not an ExportLogsServiceResponse with partial_success", body)
	}

	inner, m := protowire.ConsumeBytes(body[n:])
	if m < 0 || m != len(body)-n {
		t.Fatalf("response %x has more than partial_success", body)
	}

	var (
		rejected uint64
		msg      string
	)

	for len(inner) > 0 {
		num, typ, n := protowire.ConsumeTag(inner)
		inner = inner[n:]

		switch {
		case num == 1 && typ == protowire.VarintType:
			rejected, n = protowire.ConsumeVarint(inner)
		case num == 2 && typ == protowire.BytesType:
			msg, n = protowire.ConsumeString(inner)
		default:
			t.Fatalf("unexpected field %d in ExportLogsPartialSuccess", num)
		}

		inner = inner[n:]
	}

	return rejected, msg
}

func TestWithGateways(t *testing.T) {
	t.Parallel()

	span := func(rec *logspb.LogRecord, b byte) *logspb.LogRecord {
		rec.SpanId = []byte{0, 0, 0, 0, 0, 0, 0, b}

		return rec
	}
	body := export(t,
		span(agentCall(), 1),
		span(replaced(agentCall(), str("portal.gateway", "default")), 2),
		span(replaced(agentCall(), str("portal.gateway", "staging")), 3),
		span(replaced(agentCall(), str("portal.gateway", "lab")), 4),
	)

	tests := []struct {
		name     string
		ctx      func(context.Context) context.Context
		written  []string
		rejected uint64
		observed uint64
	}{
		{name: "no sender", ctx: func(c context.Context) context.Context { return c }, written: []string{"default", "default", "staging", "lab"}},
		{name: "sender of the default gateway", ctx: func(c context.Context) context.Context { return WithGateways(c, "token/default", []string{"default"}) }, written: []string{"default", "default"}, rejected: 2},
		{name: "sender of two gateways", ctx: func(c context.Context) context.Context {
			return WithGateways(c, "serviceaccount/relay", []string{"staging", "lab"})
		}, written: []string{"staging", "lab"}, rejected: 2},
		{name: "sender of no gateway", ctx: func(c context.Context) context.Context { return WithGateways(c, "nobody", nil) }, rejected: 4},
		{name: "observed sender of the default gateway", ctx: func(c context.Context) context.Context {
			return ObserveGateways(c, "token/default", []string{"default"})
		}, written: []string{"default", "default", "staging", "lab"}, observed: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fw := &fakeWriter{seen: map[string]bool{}}
			h := newIngest(fw)
			w := postAs(tt.ctx(t.Context()), h, body)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", w.Code)
			}

			var got []string

			for _, b := range fw.batches {
				for _, e := range b {
					got = append(got, e.Gateway)
				}
			}

			if !slices.Equal(got, tt.written) {
				t.Errorf("written gateways = %v, want %v", got, tt.written)
			}

			if got := h.Metrics.Ignored(ReasonGatewayMismatch); got != tt.rejected {
				t.Errorf("gateway_mismatch = %d, want %d", got, tt.rejected)
			}

			if got := h.Metrics.MismatchObserved(); got != tt.observed {
				t.Errorf("observed mismatches = %d, want %d", got, tt.observed)
			}

			if tt.rejected == 0 {
				if w.Body.Len() != 0 {
					t.Errorf("body = %x, want an empty ExportLogsServiceResponse", w.Body.Bytes())
				}

				return
			}

			if n, msg := partialSuccessOf(t, w.Body.Bytes()); n != tt.rejected || msg == "" {
				t.Errorf("partial success = %d %q, want %d with a message", n, msg, tt.rejected)
			}
		})
	}
}
