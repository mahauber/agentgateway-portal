package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"time"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logspb "go.opentelemetry.io/proto/otlp/logs/v1"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func object(kind, ns, name string, spec map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	u.SetAPIVersion("agentgateway.dev/v1alpha1")
	u.SetKind(kind)
	u.SetNamespace(ns)
	u.SetName(name)

	return u
}

func accepted() []any {
	now := time.Now().UTC().Format(time.RFC3339)

	return []any{
		map[string]any{"type": "Accepted", "status": "True", "reason": "Accepted", "message": "", "lastTransitionTime": now},
		map[string]any{"type": "Attached", "status": "True", "reason": "Attached", "message": "", "lastTransitionTime": now},
	}
}

func listenerRef() map[string]any {
	return map[string]any{"name": "agentgateway", "namespace": gatewayNamespace, "sectionName": "direct"}
}

func seedCluster(ctx context.Context, c client.Client) error {
	for _, ns := range []string{keysNamespace, gatewayNamespace} {
		if err := c.Create(ctx, &corev1.Namespace{Name: ns}); err != nil {
			return fmt.Errorf("namespace %s: %w", ns, err)
		}
	}

	policy := object("AgentgatewayPolicy", keysNamespace, "virtual-keys", map[string]any{
		"targetRefs": []any{map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": "agentgateway", "sectionName": "direct"}},
		"traffic": map[string]any{
			"apiKeyAuthentication": map[string]any{
				"mode":           "Strict",
				"secretSelector": map[string]any{"matchLabels": map[string]any{"agentgateway-portal.dev/key": "true"}},
			},
			"rateLimit": map[string]any{"global": map[string]any{
				"backendRef": map[string]any{"name": "ratelimit", "port": int64(8081)},
				"domain":     "ai",
				"descriptors": []any{map[string]any{
					"entries":       []any{map[string]any{"name": "virtual_key", "expression": "apiKey.name"}},
					"unit":          "Tokens",
					"limitOverride": `{"unit":"month","requestsPerUnit": int(apiKey.monthly_budget_units)}`,
				}},
			}},
		},
	})
	if err := c.Create(ctx, policy); err != nil {
		return fmt.Errorf("policy: %w", err)
	}

	policy.Object["status"] = map[string]any{"ancestors": []any{map[string]any{
		"ancestorRef":    map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": "agentgateway", "namespace": gatewayNamespace, "sectionName": "direct"},
		"controllerName": "agentgateway.dev/agentgateway",
		"conditions":     accepted(),
	}}}
	if err := c.Status().Update(ctx, policy); err != nil {
		return fmt.Errorf("policy status: %w", err)
	}

	for _, name := range []string{"low", "medium", "high"} {
		m := object("AgentgatewayModel", gatewayNamespace, name, map[string]any{"parentRefs": []any{listenerRef()}, "provider": "OpenAI"})
		if err := c.Create(ctx, m); err != nil {
			return fmt.Errorf("model %s: %w", name, err)
		}

		m.Object["status"] = map[string]any{"parents": []any{map[string]any{
			"parentRef": listenerRef(), "controllerName": "agentgateway.dev/agentgateway", "conditions": accepted()[:1],
		}}}
		if err := c.Status().Update(ctx, m); err != nil {
			return fmt.Errorf("model status %s: %w", name, err)
		}
	}

	return nil
}

type call struct {
	at        time.Time
	attrs     map[string]any
	model     string
	cost      string
	in, out   int64
	userAgent string
}

func str(k, v string) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}}
}

func num(k string, v int64) *commonpb.KeyValue {
	return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: v}}}
}

func record(c call) *logspb.LogRecord {
	trace, span := make([]byte, 16), make([]byte, 8)
	_, _ = rand.Read(trace)
	_, _ = rand.Read(span)

	attrs := []*commonpb.KeyValue{
		str("gen_ai.request.model", c.model),
		str("agw.ai.usage.cost.total", c.cost),
		num("gen_ai.usage.input_tokens", c.in),
		num("gen_ai.usage.output_tokens", c.out),
		num("http.response.status_code", 200),
		str("duration", "1234ms"),
		str("user_agent", c.userAgent),
	}

	for k, v := range c.attrs {
		attrs = append(attrs, str(k, fmt.Sprint(v)))
	}

	return &logspb.LogRecord{TimeUnixNano: uint64(c.at.UnixNano()), TraceId: trace, SpanId: span, Attributes: attrs}
}

// seedJournal sends calls of the previous month, which the cost page shows by default, and one
// call of e2e-alpha this month, through the portal's OTLP intake.
func seedJournal(ctx context.Context, url string, now time.Time) error {
	prev := time.Date(now.Year(), now.Month()-1, 5, 10, 0, 0, 0, time.UTC)
	calls := []call{
		{at: prev, attrs: map[string]any{"caller_kind": "person", "jwt.sub": "employee-sub", "portal.caller_name": "Employee One", "cost_center": "CC-1002"}, model: "low", cost: "1.25", in: 1000, out: 200, userAgent: "curl/8.11"},
		{at: prev.Add(time.Hour), attrs: map[string]any{"agent_namespace": "it-helpdesk"}, model: "medium", cost: "2.5", in: 4000, out: 900, userAgent: "agent"},
		{at: prev.Add(2 * time.Hour), attrs: map[string]any{"caller_kind": "virtual_key", "virtual_key": "e2e-alpha", "cost_center": "CC-1001"}, model: "medium", cost: "0.75", in: 2500, out: 300, userAgent: "opencode/1.18"},
		{at: now.Add(-time.Second), attrs: map[string]any{"caller_kind": "virtual_key", "virtual_key": "e2e-alpha", "cost_center": "CC-1001"}, model: "high", cost: "0.4", in: 800, out: 100, userAgent: "opencode/1.18"},
	}

	var records []*logspb.LogRecord
	for _, c := range calls {
		records = append(records, record(c))
	}

	body, err := proto.Marshal(&logspb.LogsData{ResourceLogs: []*logspb.ResourceLogs{{ScopeLogs: []*logspb.ScopeLogs{{LogRecords: records}}}}})
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/x-protobuf")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("seed the journal: %w", err)
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("seed the journal: status %d", resp.StatusCode)
	}

	return nil
}
