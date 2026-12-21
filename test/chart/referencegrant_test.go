package chart

import (
	"fmt"
	"slices"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestReferenceGrants(t *testing.T) {
	t.Parallel()

	policies := []string{
		"--set", "gatewayPolicy.enabled=true", "--set", "gatewayPolicy.rateLimit.backendRef.name=ratelimit",
		"--set", "gatewayPolicy.rateLimit.domain=agentgateway-portal",
	}
	keysIn := func(ns string) []string {
		return []string{"--set", "keys.namespace=" + ns, "--set", "gateway.namespace=" + ns}
	}

	tests := []struct {
		name     string
		set      []string
		expected []string
	}{
		{name: "everything in one namespace", set: policies},
		{
			name:     "access log to the portal in another namespace",
			set:      append(slices.Clone(policies), keysIn("ai-gateway")...),
			expected: []string{"portal/agentgateway-portal-otlp-ai-gateway: AgentgatewayPolicy ai-gateway -> Service agentgateway-portal-otlp"},
		},
		{
			name: "access log through the token backend",
			set:  append(append(slices.Clone(policies), keysIn("ai-gateway")...), "--set", "gatewayPolicy.accessLog.tokenSecret=otlp-token"),
		},
		{
			name: "rate limit service in another namespace",
			set:  append(slices.Clone(policies), "--set", "gatewayPolicy.rateLimit.backendRef.namespace=ratelimit"),
			expected: []string{
				"ratelimit/agentgateway-portal-ratelimit-portal: AgentgatewayPolicy portal -> Service ratelimit",
			},
		},
		{
			name: "rate limit service named in the policy's own namespace",
			set:  append(slices.Clone(policies), "--set", "gatewayPolicy.rateLimit.backendRef.namespace=portal"),
		},
		{name: "without gateway policies", set: keysIn("ai-gateway")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var got []string

			for _, o := range render(t, "portal", tt.set...) {
				if o.GetKind() == "ReferenceGrant" {
					got = append(got, describeGrant(t, o))
				}
			}

			if !slices.Equal(got, tt.expected) {
				t.Errorf("ReferenceGrants = %q, want %q", got, tt.expected)
			}
		})
	}
}

func describeGrant(t *testing.T, o *unstructured.Unstructured) string {
	t.Helper()

	from, _, _ := unstructured.NestedSlice(o.Object, "spec", "from")
	to, _, _ := unstructured.NestedSlice(o.Object, "spec", "to")

	if len(from) != 1 || len(to) != 1 {
		t.Fatalf("ReferenceGrant %s: %d from and %d to entries, want one each", o.GetName(), len(from), len(to))
	}

	f, _ := from[0].(map[string]any)
	d, _ := to[0].(map[string]any)

	if f["group"] != "agentgateway.dev" || d["group"] != "" {
		t.Errorf("ReferenceGrant %s: groups %v -> %v, want agentgateway.dev -> core", o.GetName(), f["group"], d["group"])
	}

	return fmt.Sprintf("%s/%s: %s %s -> %s %s", o.GetNamespace(), o.GetName(), f["kind"], f["namespace"], d["kind"], d["name"])
}
