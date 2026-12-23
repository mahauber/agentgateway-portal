package journal

import (
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"

	"github.com/mahauber/agentgateway-portal/internal/usage"
)

var (
	testNow    = time.Date(2026, time.November, 10, 12, 0, 0, 0, time.UTC)
	testWindow = WindowAt(testNow)
	testTrace  = []byte{0x4b, 0xf9, 0x2f, 0x35, 0x77, 0xb3, 0x4d, 0xa6, 0xa3, 0xce, 0x92, 0x9d, 0x0e, 0x0e, 0x47, 0x36}
	testSpan   = []byte{0x00, 0xf0, 0x67, 0xaa, 0x0b, 0xa9, 0x02, 0xb7}
)

func str(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}}
}

func num(k string, v int64) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: v}}}
}

func dbl(k string, v float64) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: v}}}
}

func agentCall(extra ...*commonpb.KeyValue) *logspb.LogRecord {
	attrs := []*commonpb.KeyValue{
		str("gateway", "ai-gateway/ai-gateway"),
		str("trace.id", "4bf92f3577b34da6a3ce929d0e0e4736"),
		str("span.id", "00f067aa0ba902b7"),
		str("jwt.sub", "it-helpdesk/it-helpdesk"),
		num("http.response.status_code", 200),
		str("gen_ai.operation.name", "chat"),
		str("gen_ai.provider.name", "custom"),
		str("gen_ai.request.model", "spark-base"),
		str("agw.ai.original_model", "spark-base"),
		num("gen_ai.usage.input_tokens", 1834),
		num("gen_ai.usage.output_tokens", 212),
		str("agw.ai.usage.cost.total", "0.0020460"),
		str("duration", "2140ms"),
		str("agent_namespace", "it-helpdesk"),
	}

	return &logspb.LogRecord{
		ObservedTimeUnixNano: uint64(testNow.Add(-time.Minute).UnixNano()),
		SeverityNumber:       logspb.SeverityNumber_SEVERITY_NUMBER_INFO,
		SeverityText:         "INFO",
		Attributes:           append(attrs, extra...),
		TraceId:              testTrace,
		SpanId:               testSpan,
	}
}

func personCall(extra ...*commonpb.KeyValue) *logspb.LogRecord {
	rec := agentCall(extra...)
	rec.Attributes = without(rec.Attributes, "agent_namespace", "jwt.sub")
	rec.Attributes = append(rec.Attributes, str("jwt.sub", "6f1c2b9e-0d7a-4c55-9a51-2f4e8c1d3b70"))

	return rec
}

func keyCall(extra ...*commonpb.KeyValue) *logspb.LogRecord {
	rec := agentCall(extra...)
	rec.Attributes = without(rec.Attributes, "agent_namespace", "jwt.sub")
	rec.Attributes = append(rec.Attributes, str("caller_kind", "virtual_key"), str("virtual_key", "team-a"))

	return rec
}

func without(attrs []*commonpb.KeyValue, keys ...string) []*commonpb.KeyValue {
	kept := []*commonpb.KeyValue{}

	for _, kv := range attrs {
		drop := false

		for _, k := range keys {
			drop = drop || kv.GetKey() == k
		}

		if !drop {
			kept = append(kept, kv)
		}
	}

	return kept
}

func replaced(rec *logspb.LogRecord, kv *commonpb.KeyValue) *logspb.LogRecord {
	rec.Attributes = append(without(rec.Attributes, kv.GetKey()), kv)

	return rec
}

func TestWindowAt(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		now           time.Time
		expectedStart time.Time
	}{
		{name: "mid month", now: testNow, expectedStart: time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC)},
		{name: "january", now: time.Date(2027, time.January, 1, 0, 30, 0, 0, time.UTC), expectedStart: time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := WindowAt(tt.now)
			if !w.Start.Equal(tt.expectedStart) || !w.End.Equal(tt.now.Add(time.Hour)) {
				t.Errorf("WindowAt(%v) = %v, want start %v and end one hour later", tt.now, w, tt.expectedStart)
			}
		})
	}
}

func TestMappingDecide(t *testing.T) {
	t.Parallel()

	m := DefaultMapping()
	at := testNow.Add(-time.Minute)
	took := 2140 * time.Millisecond

	tests := []struct {
		name     string
		rec      *logspb.LogRecord
		expected Decision
	}{
		{
			name: "agent call",
			rec:  agentCall(),
			expected: Decision{Entry: Entry{
				OccurredAt: at, RequestID: "4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7",
				CallerKind: usage.Agent, CallerID: "it-helpdesk", Model: "spark-base", RealModel: "spark-base",
				InputTokens: 1834, OutputTokens: 212, CostEUR: "0.0020460", HTTPStatus: 200, Duration: took, HasDuration: true, Client: "agent", Gateway: "default",
			}, Unsplit: true},
		},
		{
			name: "person call through a tier with cost centre",
			rec:  personCall(str("cost_center", "4711"), str("agw.ai.original_model", "low"), str("user_agent", "claude-cli/2.0.14 (external, cli)")),
			expected: Decision{Entry: Entry{
				OccurredAt: at, RequestID: "4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7",
				CallerKind: usage.Person, CallerID: "6f1c2b9e-0d7a-4c55-9a51-2f4e8c1d3b70", CostCenter: "4711",
				Model: "low", RealModel: "spark-base", InputTokens: 1834, OutputTokens: 212, CostEUR: "0.0020460",
				HTTPStatus: 200, Duration: took, HasDuration: true, Client: "claude-cli", Gateway: "default",
			}, Unsplit: true},
		},
		{
			name: "machine call",
			rec:  personCall(str("caller_kind", "machine")),
			expected: Decision{Entry: Entry{
				OccurredAt: at, RequestID: "4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7",
				CallerKind: usage.Machine, CallerID: "6f1c2b9e-0d7a-4c55-9a51-2f4e8c1d3b70",
				Model: "spark-base", RealModel: "spark-base", InputTokens: 1834, OutputTokens: 212,
				CostEUR: "0.0020460", HTTPStatus: 200, Duration: took, HasDuration: true, Client: "unknown", Gateway: "default",
			}, Unsplit: true},
		},
		{
			name: "call with prompt cache",
			rec:  agentCall(num("gen_ai.usage.cache_read.input_tokens", 1500), str("gen_ai.usage.cache_creation.input_tokens", "200")),
			expected: Decision{Entry: Entry{
				OccurredAt: at, RequestID: "4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7",
				CallerKind: usage.Agent, CallerID: "it-helpdesk", Model: "spark-base", RealModel: "spark-base",
				InputTokens: 1834, OutputTokens: 212, CacheRead: 1500, CacheWrite: 200, CostEUR: "0.0020460",
				HTTPStatus: 200, Duration: took, HasDuration: true, Client: "agent", Gateway: "default",
			}, Unsplit: true},
		},
		{
			name: "virtual key call",
			rec:  keyCall(str("cost_center", "CC-1001"), str("user_agent", "OpenAI/Python 1.109.1")),
			expected: Decision{Entry: Entry{
				OccurredAt: at, RequestID: "4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7",
				CallerKind: usage.VirtualKey, CallerID: "team-a", CostCenter: "CC-1001",
				Model: "spark-base", RealModel: "spark-base", InputTokens: 1834, OutputTokens: 212,
				CostEUR: "0.0020460", HTTPStatus: 200, Duration: took, HasDuration: true, Client: "openai", Gateway: "default",
			}, Unsplit: true},
		},
		{name: "virtual key call without the key name", rec: &logspb.LogRecord{Attributes: without(keyCall().GetAttributes(), "virtual_key")}, expected: Decision{Reason: ReasonNoCaller}},
		{name: "person call without subject", rec: &logspb.LogRecord{Attributes: without(personCall().GetAttributes(), "jwt.sub")}, expected: Decision{Reason: ReasonNoCaller}},
		{
			name: "cost as double and status from the stdout name",
			rec: &logspb.LogRecord{
				TimeUnixNano: uint64(at.UnixNano()) + 999,
				TraceId:      testTrace, SpanId: testSpan,
				Attributes: []*commonpb.KeyValue{
					str("agent_namespace", "hr"), str("gen_ai.request.model", "spark-base"),
					dbl("agw.ai.usage.cost.total", 0.25), num("http.status", 429),
				},
			},
			expected: Decision{Entry: Entry{
				OccurredAt: at, RequestID: "4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7",
				CallerKind: usage.Agent, CallerID: "hr", Model: "spark-base", RealModel: "spark-base",
				CostEUR: "0.25", HTTPStatus: 429, Client: "agent", Gateway: "default",
			}, Unsplit: true},
		},
		{name: "tool call", rec: replaced(&logspb.LogRecord{ObservedTimeUnixNano: 1}, str("mcp.method.name", "tools/call")), expected: Decision{Reason: ReasonNoCost}},
		{name: "no caller", rec: &logspb.LogRecord{Attributes: without(agentCall().GetAttributes(), "agent_namespace", "jwt.sub")}, expected: Decision{Reason: ReasonNoCaller}},
		{name: "cost not a decimal", rec: replaced(agentCall(), str("agw.ai.usage.cost.total", "1e-3")), expected: Decision{Reason: ReasonInvalid}},
		{name: "negative cost", rec: replaced(agentCall(), dbl("agw.ai.usage.cost.total", -1)), expected: Decision{Reason: ReasonInvalid}},
		{name: "negative tokens", rec: replaced(agentCall(), num("gen_ai.usage.input_tokens", -1)), expected: Decision{Reason: ReasonInvalid}},
		{name: "negative cache read tokens", rec: replaced(agentCall(), num("gen_ai.usage.cache_read.input_tokens", -1)), expected: Decision{Reason: ReasonInvalid}},
		{name: "cache write tokens not a number", rec: replaced(agentCall(), str("gen_ai.usage.cache_creation.input_tokens", "many")), expected: Decision{Reason: ReasonInvalid}},
		{name: "status below 100", rec: replaced(agentCall(), num("http.response.status_code", 42)), expected: Decision{Reason: ReasonInvalid}},
		{name: "unknown caller kind", rec: personCall(str("caller_kind", "agent")), expected: Decision{Reason: ReasonInvalid}},
		{name: "caller with nul byte", rec: replaced(agentCall(), str("agent_namespace", "a\x00b")), expected: Decision{Reason: ReasonInvalid}},
		{name: "caller too long", rec: replaced(agentCall(), str("agent_namespace", strings.Repeat("a", 256))), expected: Decision{Reason: ReasonInvalid}},
		{name: "no time", rec: func() *logspb.LogRecord { r := agentCall(); r.ObservedTimeUnixNano = 0; return r }(), expected: Decision{Reason: ReasonInvalid}},
		{name: "before the window", rec: func() *logspb.LogRecord {
			r := agentCall()
			r.TimeUnixNano = uint64(testWindow.Start.Add(-time.Nanosecond).UnixNano())

			return r
		}(), expected: Decision{Reason: ReasonOutOfRange}},
		{name: "after the window", rec: func() *logspb.LogRecord {
			r := agentCall()
			r.TimeUnixNano = uint64(testWindow.End.UnixNano())

			return r
		}(), expected: Decision{Reason: ReasonOutOfRange}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := m.Decide(tt.rec, &resourcepb.Resource{}, testWindow)
			if !reflect.DeepEqual(got, tt.expected) {
				t.Errorf("Decide() = %+v, want %+v", got, tt.expected)
			}
		})
	}
}

func TestMappingDecide_tokens(t *testing.T) {
	t.Parallel()

	m := DefaultMapping()
	bound := num("gen_ai.usage.input_tokens", 1_000_000_000_000)
	above := int64(1_000_000_000_001)

	tests := []struct {
		name     string
		rec      *logspb.LogRecord
		expected Reason
	}{
		{name: "input tokens at the bound", rec: replaced(agentCall(), bound)},
		{name: "input tokens above the bound", rec: replaced(agentCall(), num("gen_ai.usage.input_tokens", above)), expected: ReasonTooManyTokens},
		{name: "output tokens at the largest int64", rec: replaced(agentCall(), str("gen_ai.usage.output_tokens", "9223372036854775807")), expected: ReasonTooManyTokens},
		{name: "cache read tokens above the bound", rec: replaced(agentCall(), num("gen_ai.usage.cache_read.input_tokens", above)), expected: ReasonTooManyTokens},
		{name: "cache write tokens above the bound", rec: replaced(agentCall(), num("gen_ai.usage.cache_creation.input_tokens", above)), expected: ReasonTooManyTokens},
		{name: "tokens beyond int64", rec: replaced(agentCall(), str("gen_ai.usage.input_tokens", "9223372036854775808")), expected: ReasonInvalid},
		{name: "invalid record above the bound", rec: replaced(replaced(agentCall(), num("gen_ai.usage.output_tokens", above)), num("http.response.status_code", 42)), expected: ReasonInvalid},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := m.Decide(tt.rec, &resourcepb.Resource{}, testWindow)
			if got.Reason != tt.expected {
				t.Errorf("Decide() reason = %q, want %q", got.Reason, tt.expected)
			}

			if tt.expected == "" && got.Entry.InputTokens != 1_000_000_000_000 {
				t.Errorf("Decide() input tokens = %d, want 1000000000000", got.Entry.InputTokens)
			}
		})
	}
}

func TestMappingDecide_tags(t *testing.T) {
	t.Parallel()

	m := DefaultMapping()
	m.MetadataNames = []string{"project", "environment", "team"}

	tests := []struct {
		name     string
		rec      *logspb.LogRecord
		expected map[string]string
	}{
		{name: "none", rec: keyCall()},
		{
			name:     "allowed names",
			rec:      keyCall(str("portal.tags.project", "Search relaunch"), str("portal.tags.environment", "prod")),
			expected: map[string]string{"project": "Search relaunch", "environment": "prod"},
		},
		{
			name:     "names outside the allow list are left out",
			rec:      keyCall(str("portal.tags.project", "search"), str("portal.tags.secret", "x"), str("tags.team", "a")),
			expected: map[string]string{"project": "search"},
		},
		{
			name: "invalid values are left out",
			rec: keyCall(str("portal.tags.project", " search"), str("portal.tags.environment", strings.Repeat("a", 129)),
				num("portal.tags.team", 7), str("portal.tags.team", "")),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := m.Decide(tt.rec, &resourcepb.Resource{}, testWindow)
			if got.Reason != "" || !reflect.DeepEqual(got.Entry.Tags, tt.expected) {
				t.Errorf("Decide() = %q with tags %v, want tags %v", got.Reason, got.Entry.Tags, tt.expected)
			}
		})
	}

	if got := DefaultMapping().Decide(keyCall(str("portal.tags.project", "search")), &resourcepb.Resource{}, testWindow); got.Entry.Tags != nil {
		t.Errorf("Decide() without metadata names = %v, want no tags", got.Entry.Tags)
	}
}

func TestMappingDecide_callerName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		rec      *logspb.LogRecord
		expected string
	}{
		{name: "none", rec: personCall()},
		{name: "a name", rec: personCall(str("portal.caller_name", "Ada Testperson")), expected: "Ada Testperson"},
		{name: "an e-mail address", rec: personCall(str("portal.caller_name", "ada@example.org")), expected: "ada@example.org"},
		{name: "not a string", rec: personCall(num("portal.caller_name", 7))},
		{name: "blank", rec: personCall(str("portal.caller_name", "  "))},
		{name: "a control character", rec: personCall(str("portal.caller_name", "ada\ntestperson"))},
		{name: "too long", rec: personCall(str("portal.caller_name", strings.Repeat("a", 256)))},
		{name: "not UTF-8", rec: personCall(str("portal.caller_name", "ada\xff"))},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := DefaultMapping().Decide(tt.rec, &resourcepb.Resource{}, testWindow)
			if got.Reason != "" || got.Entry.CallerName != tt.expected {
				t.Errorf("Decide() = %q with caller name %q, want %q", got.Reason, got.Entry.CallerName, tt.expected)
			}
		})
	}
}

func TestMappingDecide_tier(t *testing.T) {
	t.Parallel()

	tier := func(v string) *commonpb.KeyValue { return str("portal.tier", v) }

	for name, tt := range map[string]struct {
		rec      *logspb.LogRecord
		expected string
	}{
		"none":            {personCall(), ""},
		"a person":        {personCall(tier("large")), "large"},
		"an application":  {personCall(tier("large"), str("caller_kind", "machine")), "large"},
		"a key":           {keyCall(tier("large")), ""},
		"an agent":        {agentCall(tier("large")), ""},
		"not a string":    {personCall(num("portal.tier", 7)), ""},
		"too long":        {personCall(tier(strings.Repeat("a", 256))), ""},
		"a control":       {personCall(tier("lar\nge")), ""},
		"another's value": {personCall(str("tier", "large")), ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := DefaultMapping().Decide(tt.rec, &resourcepb.Resource{}, testWindow)
			if got.Reason != "" || got.Entry.Tier != tt.expected {
				t.Errorf("Decide() = %q with tier %q, want %q", got.Reason, got.Entry.Tier, tt.expected)
			}
		})
	}
}

func TestMappingDecide_person(t *testing.T) {
	t.Parallel()

	const (
		subject = "6f1c2b9e-0d7a-4c55-9a51-2f4e8c1d3b70"
		oid     = "3d9e7a41-5c2b-4f80-b1e6-7a0c9d2e4f13"
	)

	machine := func(extra ...*commonpb.KeyValue) *logspb.LogRecord {
		return replaced(personCall(extra...), str("caller_kind", "machine"))
	}

	withoutSubject := func(rec *logspb.LogRecord) *logspb.LogRecord {
		rec.Attributes = without(rec.Attributes, "jwt.sub")

		return rec
	}

	tests := []struct {
		name   string
		rec    *logspb.LogRecord
		kind   usage.CallerKind
		caller string
		reason Reason
	}{
		{name: "the subject without the attribute", rec: personCall(), kind: usage.Person, caller: subject},
		{name: "the attribute before the subject", rec: personCall(str("portal.person", oid)), kind: usage.Person, caller: oid},
		{name: "an application by the attribute", rec: machine(str("portal.person", oid)), kind: usage.Machine, caller: oid},
		{name: "the subject when the attribute is empty", rec: personCall(str("portal.person", "")), kind: usage.Person, caller: subject},
		{name: "the attribute alone", rec: withoutSubject(personCall(str("portal.person", oid))), kind: usage.Person, caller: oid},
		{name: "neither", rec: withoutSubject(personCall()), reason: ReasonNoCaller},
		{name: "the subject when the attribute is no string", rec: personCall(num("portal.person", 7)), kind: usage.Person, caller: subject},
		{name: "the subject when the attribute is too long", rec: personCall(str("portal.person", strings.Repeat("a", maxText+1))), kind: usage.Person, caller: subject},
		{name: "no string and no subject", rec: withoutSubject(personCall(num("portal.person", 7))), reason: ReasonNoCaller},
		{name: "a key ignores it", rec: keyCall(str("portal.person", oid)), kind: usage.VirtualKey, caller: "team-a"},
		{name: "an agent ignores it", rec: agentCall(str("portal.person", oid)), kind: usage.Agent, caller: "it-helpdesk"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := DefaultMapping().Decide(tt.rec, &resourcepb.Resource{}, testWindow)
			if got.Reason != tt.reason || tt.reason == "" && (got.Entry.CallerKind != tt.kind || got.Entry.CallerID != tt.caller) {
				t.Errorf("Decide() = %q with caller %s %q, want %q with %s %q",
					got.Reason, got.Entry.CallerKind, got.Entry.CallerID, tt.reason, tt.kind, tt.caller)
			}
		})
	}
}

func TestMappingDecide_unpriced(t *testing.T) {
	t.Parallel()

	m := DefaultMapping()
	at := testNow.Add(-time.Minute)
	took := 2140 * time.Millisecond

	tests := []struct {
		name     string
		rec      *logspb.LogRecord
		expected Decision
	}{
		{
			name: "virtual key call without price",
			rec:  unpriced(keyCall(str("user_agent", "OpenAI/Python 1.109.1"))),
			expected: Decision{Entry: Entry{
				OccurredAt: at, RequestID: "4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7",
				CallerKind: usage.VirtualKey, CallerID: "team-a", Model: "spark-base", RealModel: "spark-base",
				InputTokens: 1834, OutputTokens: 212, CostEUR: "0", HTTPStatus: 200, Duration: took, HasDuration: true, Client: "openai", Gateway: "default",
				Split: Split{Input: "0", Output: "0", CacheRead: "0", CacheWrite: "0"}, Unpriced: true,
			}},
		},
		{name: "refused call without cost", rec: unpriced(replaced(keyCall(), num("http.response.status_code", 403))), expected: Decision{Reason: ReasonNoCost}},
		{name: "call without cost or status", rec: unpriced(&logspb.LogRecord{ObservedTimeUnixNano: 1, Attributes: without(agentCall().GetAttributes(), "http.response.status_code")}), expected: Decision{Reason: ReasonNoCost}},
		{name: "call without price or caller", rec: unpriced(&logspb.LogRecord{ObservedTimeUnixNano: 1, Attributes: without(agentCall().GetAttributes(), "agent_namespace", "jwt.sub")}), expected: Decision{Reason: ReasonNoCaller}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := m.Decide(tt.rec, &resourcepb.Resource{}, testWindow)
			if !reflect.DeepEqual(got, tt.expected) {
				t.Errorf("Decide() = %+v, want %+v", got, tt.expected)
			}
		})
	}
}

func TestMappingDecide_gateway(t *testing.T) {
	t.Parallel()

	m := DefaultMapping()

	tests := []struct {
		name     string
		rec      *logspb.LogRecord
		expected string
		reason   Reason
	}{
		{name: "named", rec: keyCall(str("portal.gateway", "staging")), expected: "staging"},
		{name: "not named", rec: keyCall(), expected: "default"},
		{name: "empty", rec: keyCall(str("portal.gateway", "")), expected: "default"},
		{name: "agentgateway's own gateway attribute is not read", rec: replaced(keyCall(), str("gateway", "other/agw")), expected: "default"},
		{name: "not a name", rec: keyCall(str("portal.gateway", "ai-gateway/agentgateway")), reason: ReasonInvalid},
		{name: "too long", rec: keyCall(str("portal.gateway", strings.Repeat("a", 33))), reason: ReasonInvalid},
		{name: "not a string", rec: keyCall(num("portal.gateway", 2)), reason: ReasonInvalid},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := m.Decide(tt.rec, &resourcepb.Resource{}, testWindow)
			if got.Entry.Gateway != tt.expected || got.Reason != tt.reason {
				t.Errorf("Decide() = gateway %q, reason %q; want %q, %q", got.Entry.Gateway, got.Reason, tt.expected, tt.reason)
			}
		})
	}
}

func unpriced(rec *logspb.LogRecord) *logspb.LogRecord {
	rec.Attributes = without(rec.Attributes, "agw.ai.usage.cost.total")

	return rec
}

func splitCall(total string, extra ...*commonpb.KeyValue) *logspb.LogRecord {
	rec := agentCall(extra...)
	rec.Attributes = append(without(rec.Attributes, "agw.ai.usage.cost.total"), str("agw.ai.usage.cost.total", total))

	return rec
}

func TestMappingDecide_split(t *testing.T) {
	t.Parallel()

	m := DefaultMapping()

	tests := []struct {
		name            string
		rec             *logspb.LogRecord
		expected        Split
		expectedUnsplit bool
	}{
		{
			name: "every direction with reasoning and a cache write of one hour",
			rec: splitCall("0.0342000",
				dbl("agw.ai.usage.cost.output", 0.012), dbl("agw.ai.usage.cost.reasoning", 0.004),
				dbl("agw.ai.usage.cost.output_audio", 0), dbl("agw.ai.usage.cost.cache_read", 0.003),
				str("agw.ai.usage.cost.cache_write", "0.0015"), dbl("agw.ai.usage.cost.cache_write_details.1h", 0.0002),
				dbl("agw.ai.usage.cost.cache_write_details.12h", 0)),
			expected: Split{Input: "0.0135000", Output: "0.0160000", CacheRead: "0.0030000", CacheWrite: "0.0017000"},
		},
		{
			name: "rounding remainder of a double on the input",
			rec: splitCall("0.33345678901234567891",
				dbl("agw.ai.usage.cost.output", 0.12345678901234567891), dbl("agw.ai.usage.cost.cache_read", 0),
				dbl("agw.ai.usage.cost.cache_write", 0)),
			expected: Split{
				Input: "0.20999999999999999891", Output: "0.12345678901234568000",
				CacheRead: "0.00000000000000000000", CacheWrite: "0.00000000000000000000",
			},
		},
		{
			name: "whole euros",
			rec: splitCall("3", num("agw.ai.usage.cost.output", 2), num("agw.ai.usage.cost.cache_read", 0),
				num("agw.ai.usage.cost.cache_write", 1)),
			expected: Split{Input: "0", Output: "2", CacheRead: "0", CacheWrite: "1"},
		},
		{
			name: "free call",
			rec: splitCall("0", dbl("agw.ai.usage.cost.output", 0), dbl("agw.ai.usage.cost.cache_read", 0),
				dbl("agw.ai.usage.cost.cache_write", 0)),
			expected: Split{Input: "0", Output: "0", CacheRead: "0", CacheWrite: "0"},
		},
		{
			name:            "no cost per direction",
			rec:             splitCall("0.0342000"),
			expectedUnsplit: true,
		},
		{
			name: "no cache write attribute",
			rec: splitCall("0.0342000", dbl("agw.ai.usage.cost.output", 0.012),
				dbl("agw.ai.usage.cost.cache_read", 0.003)),
			expectedUnsplit: true,
		},
		{
			name: "parts above the total",
			rec: splitCall("0.01", dbl("agw.ai.usage.cost.output", 0.012), dbl("agw.ai.usage.cost.cache_read", 0),
				dbl("agw.ai.usage.cost.cache_write", 0)),
			expectedUnsplit: true,
		},
		{
			name: "part not a decimal",
			rec: splitCall("0.01", str("agw.ai.usage.cost.output", "free"), dbl("agw.ai.usage.cost.cache_read", 0),
				dbl("agw.ai.usage.cost.cache_write", 0)),
			expectedUnsplit: true,
		},
		{
			name: "part not a number",
			rec: splitCall("0.01", dbl("agw.ai.usage.cost.output", math.NaN()), dbl("agw.ai.usage.cost.cache_read", 0),
				dbl("agw.ai.usage.cost.cache_write", 0)),
			expectedUnsplit: true,
		},
		{
			name: "negative part",
			rec: splitCall("0.01", dbl("agw.ai.usage.cost.output", 0.001), dbl("agw.ai.usage.cost.cache_read", -0.001),
				dbl("agw.ai.usage.cost.cache_write", 0)),
			expectedUnsplit: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := m.Decide(tt.rec, &resourcepb.Resource{}, testWindow)
			if got.Reason != "" {
				t.Fatalf("Decide() ignored the record: %s", got.Reason)
			}

			if got.Entry.Split != tt.expected || got.Unsplit != tt.expectedUnsplit {
				t.Errorf("split = %+v, unsplit %t; want %+v, unsplit %t", got.Entry.Split, got.Unsplit, tt.expected, tt.expectedUnsplit)
			}

			checkSplit(t, got.Entry)
		})
	}
}

func TestMappingDecide_requestIDWithoutSpan(t *testing.T) {
	t.Parallel()

	m := DefaultMapping()
	res := &resourcepb.Resource{Attributes: []*commonpb.KeyValue{str("service.name", "ai-gateway")}}

	unsampled := func() *logspb.LogRecord {
		r := agentCall()
		r.SpanId = nil

		return r
	}

	first := m.Decide(unsampled(), res, testWindow).Entry.RequestID
	again := m.Decide(unsampled(), res, testWindow).Entry.RequestID

	other := unsampled()
	other.ObservedTimeUnixNano++

	if !strings.HasPrefix(first, "sha256-") || len(first) != len("sha256-")+32 {
		t.Fatalf("request id = %q, want sha256- and 32 hex digits", first)
	}

	if first != again {
		t.Errorf("the same record got request ids %q and %q", first, again)
	}

	if id := m.Decide(other, res, testWindow).Entry.RequestID; id == first {
		t.Errorf("two different records got the same request id %q", id)
	}
}

func TestMappingDecide_duration(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		value    *commonpb.KeyValue
		expected time.Duration
		timed    bool
	}{
		{name: "milliseconds", value: str("duration", "2140ms"), expected: 2140 * time.Millisecond, timed: true},
		{name: "zero", value: str("duration", "0ms"), timed: true},
		{name: "longest", value: str("duration", "999999999ms"), expected: 999_999_999 * time.Millisecond, timed: true},
		{name: "too long", value: str("duration", "1000000000ms")},
		{name: "seconds", value: str("duration", "2s")},
		{name: "negative", value: str("duration", "-5ms")},
		{name: "fraction", value: str("duration", "1.5ms")},
		{name: "number", value: num("duration", 2140)},
		{name: "empty", value: str("duration", "")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			d := DefaultMapping().Decide(replaced(agentCall(), tt.value), &resourcepb.Resource{}, testWindow)
			if d.Reason != "" || d.Entry.Duration != tt.expected || d.Entry.HasDuration != tt.timed {
				t.Errorf("Decide() = %s, %v, %v; want %v, %v and the call recorded", d.Reason, d.Entry.Duration, d.Entry.HasDuration, tt.expected, tt.timed)
			}
		})
	}

	d := DefaultMapping().Decide(&logspb.LogRecord{ObservedTimeUnixNano: agentCall().GetObservedTimeUnixNano(), Attributes: without(agentCall().GetAttributes(), "duration")}, &resourcepb.Resource{}, testWindow)
	if d.Reason != "" || d.Entry.HasDuration {
		t.Errorf("Decide() without duration = %s, %v; want the call recorded without one", d.Reason, d.Entry.HasDuration)
	}
}

func TestMappingDecide_client(t *testing.T) {
	t.Parallel()

	m := DefaultMapping()
	renamed := DefaultMapping()
	renamed.UserAgent = []string{"http.user_agent"}

	tests := []struct {
		name     string
		mapping  Mapping
		rec      *logspb.LogRecord
		expected string
	}{
		{name: "agent with a user agent", mapping: m, rec: agentCall(str("user_agent", "kagent-adk/1.0")), expected: "agent"},
		{name: "person with codex", mapping: m, rec: personCall(str("user_agent", "codex_cli_rs/0.53.0 (Mac OS 26.1.0; arm64)")), expected: "codex_cli_rs"},
		{name: "person without the attribute", mapping: m, rec: personCall(), expected: "unknown"},
		{name: "user agent not a string", mapping: m, rec: personCall(num("user_agent", 7)), expected: "unknown"},
		{name: "user agent longer than any other text", mapping: m, rec: personCall(str("user_agent", "opencode/"+strings.Repeat("x", 300))), expected: "opencode"},
		{name: "renamed attribute", mapping: renamed, rec: personCall(str("http.user_agent", "opencode/0.15.3")), expected: "opencode"},
		{name: "default name ignored after renaming", mapping: renamed, rec: personCall(str("user_agent", "opencode/0.15.3")), expected: "unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			d := tt.mapping.Decide(tt.rec, &resourcepb.Resource{}, testWindow)
			if d.Reason != "" || d.Entry.Client != tt.expected {
				t.Errorf("Decide() = client %q, reason %q; want client %q", d.Entry.Client, d.Reason, tt.expected)
			}
		})
	}
}

func TestClientName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		userAgent string
		expected  string
	}{
		{name: "claude code", userAgent: "claude-cli/2.0.14 (external, cli)", expected: "claude-cli"},
		{name: "copilot", userAgent: "copilot/0.0.354 (darwin v24.3.0) term/unknown", expected: "copilot"},
		{name: "upper case", userAgent: "OpenAI/Python 1.109.1", expected: "openai"},
		{name: "space before slash", userAgent: "Go-http-client 1.1/x", expected: "go-http-client"},
		{name: "leading space", userAgent: "  opencode/0.15", expected: "opencode"},
		{name: "other characters dropped", userAgent: "my+tool€(beta)/1", expected: "mytoolbeta"},
		{name: "dots and underscores kept", userAgent: "a.b_c-d/1", expected: "a.b_c-d"},
		{name: "cut to forty", userAgent: strings.Repeat("x", 50) + "/1", expected: strings.Repeat("x", 40)},
		{name: "cut after dropping", userAgent: strings.Repeat("x+", 45), expected: strings.Repeat("x", 40)},
		{name: "empty", userAgent: "", expected: "unknown"},
		{name: "nothing left", userAgent: "€€€/1.0", expected: "unknown"},
		{name: "starts with a slash", userAgent: "/1.0", expected: "unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := ClientName(tt.userAgent); got != tt.expected {
				t.Errorf("ClientName(%q) = %q, want %q", tt.userAgent, got, tt.expected)
			}
		})
	}
}
