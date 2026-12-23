package modelsapi

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/gateway"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

var testNow = time.Date(2026, time.December, 14, 12, 0, 0, 0, time.UTC)

func concrete(name string, change ...func(*gateway.ListenerModel)) gateway.ListenerModel {
	m := gateway.ListenerModel{
		Name: name, Resource: "ai/" + strings.ReplaceAll(name, "*", "any"), OnListener: true, Pattern: strings.Contains(name, "*"),
		Accepted: true, Provider: "OpenAI", UpstreamModel: name,
	}
	if m.Pattern {
		m.UpstreamModel = ""
	}

	for _, c := range change {
		c(&m)
	}

	return m
}

func upstream(name string) func(*gateway.ListenerModel) {
	return func(m *gateway.ListenerModel) { m.UpstreamModel = name }
}

func computed(m *gateway.ListenerModel) { m.UpstreamModel, m.UpstreamComputed = "", true }

func internal(m *gateway.ListenerModel) { m.Internal = true }

func virtual(name string, kind gateway.RoutingKind, targets ...string) gateway.ListenerModel {
	m := gateway.ListenerModel{Name: name, Resource: "ai/" + name, OnListener: true, Accepted: true, Routing: &gateway.Routing{Kind: kind}}

	for _, t := range targets {
		resource, model, selected := strings.Cut(t, "=")
		if !selected {
			model = resource
		}

		m.Routing.Targets = append(m.Routing.Targets, gateway.Target{Model: model, Resource: "ai/" + resource})
	}

	return m
}

func TestAttribute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		models []gateway.ListenerModel
		calls  []string
		want   string
	}{
		{
			name:   "a model called by its name",
			models: []gateway.ListenerModel{concrete("large"), concrete("small", upstream("small-2026"))},
			calls:  []string{"large>large", "small>small-2026", "small>small-2025", "gone>gone"},
			want:   "large[large] small[small-2026 small-2025]",
		},
		{
			name:   "a virtual model's calls belong to its targets",
			models: []gateway.ListenerModel{concrete("large", internal), concrete("small", internal, upstream("small-2026")), virtual("smart", gateway.Failover, "large", "small")},
			calls:  []string{"smart>large", "smart>small-2026"},
			want:   "large[large] small[small-2026] smart[]",
		},
		{
			name:   "the newest call of a direct and a routed one wins",
			models: []gateway.ListenerModel{concrete("large"), virtual("smart", gateway.Weighted, "large")},
			calls:  []string{"large>large", "smart>large"},
			want:   "large[large] smart[]",
		},
		{
			name:   "virtual models behind a virtual model",
			models: []gateway.ListenerModel{concrete("large"), virtual("inner", gateway.Failover, "large"), virtual("outer", gateway.Conditional, "inner", "outer")},
			calls:  []string{"outer>large"},
			want:   "large[large] inner[] outer[]",
		},
		{
			name:   "a pattern takes what no exact name does, the longest first",
			models: []gateway.ListenerModel{concrete("*"), concrete("gpt-*"), concrete("gpt-mini"), concrete("gpt-secret-*", internal)},
			calls:  []string{"gpt-mini>gpt-mini", "gpt-large>gpt-large", "gpt-secret-1>gpt-secret-1", "other>other"},
			want:   "*[other] gpt-*[gpt-large gpt-secret-1] gpt-mini[gpt-mini] gpt-secret-*[]",
		},
		{
			name:   "a target selects a name of a pattern",
			models: []gateway.ListenerModel{concrete("gpt-*", internal), concrete("claude-*", internal), virtual("smart", gateway.Weighted, "gpt-any=gpt-large", "claude-any=claude-one")},
			calls:  []string{"smart>claude-one"},
			want:   "gpt-*[] claude-*[claude-one] smart[]",
		},
		{
			name:   "the only target with a computed name gets what no other explains",
			models: []gateway.ListenerModel{concrete("large"), concrete("alias", computed), virtual("smart", gateway.Failover, "large", "alias")},
			calls:  []string{"smart>large", "smart>unknown"},
			want:   "large[large] alias[unknown] smart[]",
		},
		{
			name:   "two targets of one upstream name cannot be told apart",
			models: []gateway.ListenerModel{concrete("east", upstream("large")), concrete("west", upstream("large")), concrete("small"), virtual("smart", gateway.Failover, "east", "west", "small")},
			calls:  []string{"smart>large"},
			want:   "east[]? west[]? small[] smart[large]",
		},
		{
			name:   "a name no target explains leaves every target unclear",
			models: []gateway.ListenerModel{concrete("large"), virtual("smart", gateway.Failover, "large")},
			calls:  []string{"smart>renamed"},
			want:   "large[]? smart[renamed]",
		},
		{
			name:   "a callout may choose any model",
			models: []gateway.ListenerModel{concrete("large"), concrete("*"), virtual("router", gateway.Callout)},
			calls:  []string{"router>large", "router>other"},
			want:   "large[large] *[other] router[]",
		},
		{
			name:   "two resources of one name cannot be told apart",
			models: []gateway.ListenerModel{concrete("large"), concrete("small"), concrete("large", func(m *gateway.ListenerModel) { m.Resource = "ai/second" })},
			calls:  []string{"large>large"},
			want:   "large[]? small[] large[]?",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var prices []usage.ModelPrice

			for i, call := range tt.calls {
				model, realModel, _ := strings.Cut(call, ">")
				prices = append(prices, usage.ModelPrice{Model: model, RealModel: realModel, LastCall: testNow.Add(-time.Duration(i) * time.Hour)})
			}

			var got []string

			for i, c := range attribute(tt.models, prices) {
				names := make([]string, len(c.prices))
				for j, p := range c.prices {
					names[j] = p.RealModel
				}

				text := fmt.Sprintf("%s%v", tt.models[i].Name, names)
				if c.unclear {
					text += "?"
				}

				got = append(got, text)
			}

			if text := strings.Join(got, " "); text != tt.want {
				t.Errorf("attribute() = %s, want %s", text, tt.want)
			}
		})
	}
}

func TestAttribute_mergesDirections(t *testing.T) {
	t.Parallel()

	price := func(amount string, ago time.Duration) *usage.Price {
		return &usage.Price{PerMillion: amount, At: testNow.Add(-ago)}
	}

	got := attribute(
		[]gateway.ListenerModel{concrete("large"), virtual("smart", gateway.Failover, "large")},
		[]usage.ModelPrice{
			{Model: "large", RealModel: "large", LastCall: testNow.Add(-time.Hour), LastState: usage.Priced, Input: price("3", time.Hour), CacheRead: price("0.3", 9*time.Hour)},
			{Model: "smart", RealModel: "large", LastCall: testNow, LastState: usage.Unpriced, Input: price("2", 5*time.Hour), Output: price("15", 5*time.Hour)},
		},
	)[0].prices

	if len(got) != 1 {
		t.Fatalf("prices = %+v, want one", got)
	}

	p := got[0]
	if !p.LastCall.Equal(testNow) || p.LastState != usage.Unpriced {
		t.Errorf("newest call = %s %s, want %s unpriced", p.LastCall, p.LastState, testNow)
	}

	if p.Input.PerMillion != "3" || p.Output.PerMillion != "15" || p.CacheRead.PerMillion != "0.3" || p.CacheWrite != nil {
		t.Errorf("prices = %+v %+v %+v %+v, want the newest of each direction", p.Input, p.Output, p.CacheRead, p.CacheWrite)
	}
}
