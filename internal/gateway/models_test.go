package gateway

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func modelText(m ListenerModel) string {
	text := fmt.Sprintf("%s listener=%v internal=%v pattern=%v accepted=%v problems=%q provider=%s host=%s upstream=%s computed=%v",
		m.Name, m.OnListener, m.Internal, m.Pattern, m.Accepted, m.Problems, m.Provider, m.Host, m.UpstreamModel, m.UpstreamComputed)
	if m.Routing == nil {
		return text
	}

	var targets strings.Builder
	for _, t := range m.Routing.Targets {
		fmt.Fprintf(&targets, " %s found=%v priority=%d weight=%d when=%q;", t.Model, t.Resource != "", t.Priority, t.Weight, t.When)
	}

	return fmt.Sprintf("%s accepted=%v %s:%s", m.Name, m.Accepted, m.Routing.Kind, targets.String())
}

func TestChecker_ListenerModels(t *testing.T) {
	t.Parallel()

	c, ns := env.Client(t)
	ch := checker(t, c, ns)

	ref := func(section string) []any {
		return []any{map[string]any{"name": "ai", "namespace": "gw", "sectionName": section}}
	}
	add := func(name, section string, spec map[string]any) *unstructured.Unstructured {
		full := map[string]any{"parentRefs": ref(section)}
		maps.Copy(full, spec)

		u := object(t, "AgentgatewayModel", ns, name, full)
		create(t, c, u)

		return u
	}
	concrete := func(extra map[string]any) map[string]any {
		spec := map[string]any{"provider": "OpenAI"}
		maps.Copy(spec, extra)

		return spec
	}
	rename := func(expression string) map[string]any {
		return map[string]any{"transformations": []any{
			map[string]any{"field": "user", "expression": `"portal"`}, map[string]any{"field": "model", "expression": expression},
		}}
	}
	to := func(name string, extra map[string]any) any {
		target := map[string]any{"modelRef": map[string]any{"name": name}}
		maps.Copy(target, extra)

		return target
	}
	route := func(kind string, targets ...any) map[string]any {
		return map[string]any{"virtualModel": map[string]any{kind: map[string]any{"targets": targets}}}
	}

	large := add("large", "direct", concrete(map[string]any{"baseURL": "https://llm.example.com:8443/v1", "visibility": "Internal"}))
	large.Object["status"] = map[string]any{"parents": []any{map[string]any{
		"parentRef": ref("direct")[0], "controllerName": "agentgateway.dev/agentgateway",
		"conditions": []any{condition("Accepted", "True"), condition("ResolvedRefs", "False")},
	}}}

	if err := c.Status().Update(t.Context(), large); err != nil {
		t.Fatal(err)
	}

	add("small", "direct", concrete(map[string]any{"match": map[string]any{"model": "chat-small"}, "policies": rename(`"provider-small-2"`)}))
	add("computed", "direct", concrete(map[string]any{"policies": rename(`llmRequest.model + "-eu"`)}))
	add("any-gpt", "direct", concrete(map[string]any{"match": map[string]any{"model": "gpt-*"}}))
	add("elsewhere", "http", concrete(nil))
	add("unrelated", "http", concrete(nil))
	add("v-failover", "direct", route("failover",
		to("elsewhere", map[string]any{"priority": int64(20)}), to("small", map[string]any{"priority": int64(10)}), to("large", map[string]any{"priority": int64(10)})))
	add("v-weighted", "direct", route("weighted", to("large", map[string]any{"weight": int64(9)}), to("any-gpt", map[string]any{"model": "gpt-mini"})))
	add("v-conditional", "direct", route("conditional", to("v-weighted", map[string]any{"when": `request.headers["x-tier"] == "high"`}), to("missing", nil)))
	add("v-callout", "direct", map[string]any{"virtualModel": map[string]any{"callout": map[string]any{
		"url": "https://router.example.com/v1/route", "transformation": map[string]any{"model": "callout.body.model"},
		"fallback": map[string]any{"modelRef": map[string]any{"name": "small"}},
	}}})

	models, err := ch.ListenerModels(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	got := make([]string, len(models))
	for i, m := range models {
		got[i] = modelText(m)
	}

	want := []string{
		`chat-small listener=true internal=false pattern=false accepted=false problems=["Accepted: not reported"] provider=OpenAI host= upstream=provider-small-2 computed=false`,
		`computed listener=true internal=false pattern=false accepted=false problems=["Accepted: not reported"] provider=OpenAI host= upstream= computed=true`,
		`elsewhere listener=false internal=false pattern=false accepted=false problems=["Accepted: not reported"] provider=OpenAI host= upstream=elsewhere computed=false`,
		`gpt-* listener=true internal=false pattern=true accepted=false problems=["Accepted: not reported"] provider=OpenAI host= upstream= computed=false`,
		`large listener=true internal=true pattern=false accepted=true problems=["ResolvedRefs: Test"] provider=OpenAI host=llm.example.com:8443 upstream=large computed=false`,
		`v-callout accepted=false callout: chat-small found=true priority=0 weight=0 when="";`,
		`v-conditional accepted=false conditional: v-weighted found=true priority=0 weight=0 when="request.headers[\"x-tier\"] == \"high\""; missing found=false priority=0 weight=0 when="";`,
		`v-failover accepted=false failover: chat-small found=true priority=10 weight=0 when=""; large found=true priority=10 weight=0 when=""; elsewhere found=true priority=20 weight=0 when="";`,
		`v-weighted accepted=false weighted: large found=true priority=0 weight=9 when=""; gpt-mini found=true priority=0 weight=1 when="";`,
	}

	if len(got) != len(want) {
		t.Fatalf("ListenerModels() returned %d models, want %d: %q", len(got), len(want), got)
	}

	for i := range want {
		expect(t, "model", got[i], want[i])
	}
}
