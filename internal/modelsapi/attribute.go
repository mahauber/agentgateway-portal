package modelsapi

import (
	"cmp"
	"slices"
	"strings"

	"github.com/mahauber/agentgateway-portal/internal/gateway"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

type charged struct {
	prices  []usage.ModelPrice
	unclear bool
}

type choice struct {
	index    int
	selected string
}

type catalog []gateway.ListenerModel

func attribute(models []gateway.ListenerModel, prices []usage.ModelPrice) []charged {
	c := catalog(models)
	out := make([]charged, len(models))

	for _, p := range prices {
		virtual := slices.IndexFunc(c, func(m gateway.ListenerModel) bool { return m.Routing != nil && m.OnListener && m.Name == p.Model })

		candidates := c.requested(p.Model)
		if virtual >= 0 {
			candidates = c.reachable(virtual)
		}

		served := candidates
		if virtual >= 0 {
			served = c.serving(candidates, p.RealModel)
		}

		if len(served) == 1 {
			out[served[0].index].add(p)

			continue
		}

		if len(served) == 0 {
			served = candidates
		}

		for _, s := range served {
			out[s.index].unclear = true
		}

		if virtual >= 0 {
			out[virtual].add(p)
		}
	}

	for i := range out {
		slices.SortFunc(out[i].prices, func(a, b usage.ModelPrice) int {
			return cmp.Or(b.LastCall.Compare(a.LastCall), strings.Compare(a.RealModel, b.RealModel))
		})
	}

	return out
}

func (c catalog) requested(name string) []choice {
	var exact, matching []choice

	best := -1

	for i, m := range c {
		switch {
		case m.Routing != nil || !m.OnListener:
		case m.Name == name:
			exact = append(exact, choice{index: i})
		case m.Pattern && !m.Internal && matches(m.Name, name):
			if n := len(m.Name); n > best {
				best, matching = n, nil
			}

			if len(m.Name) == best {
				matching = append(matching, choice{index: i})
			}
		}
	}

	if len(exact) > 0 {
		return exact
	}

	return matching
}

func (c catalog) reachable(virtual int) []choice {
	var out []choice

	visited := map[int]bool{virtual: true}
	pending := []int{virtual}

	for len(pending) > 0 {
		m := c[pending[0]]
		pending = pending[1:]

		if m.Routing.Kind == gateway.Callout {
			return c.concrete()
		}

		for _, t := range m.Routing.Targets {
			i := slices.IndexFunc(c, func(m gateway.ListenerModel) bool { return m.Resource == t.Resource })

			switch {
			case i < 0:
			case c[i].Routing == nil:
				out = append(out, choice{index: i, selected: t.Model})
			case !visited[i]:
				visited[i] = true
				pending = append(pending, i)
			}
		}
	}

	return out
}

func (c catalog) concrete() []choice {
	var out []choice

	for i, m := range c {
		if m.Routing == nil && m.OnListener {
			out = append(out, choice{index: i, selected: m.Name})
		}
	}

	return out
}

func (c catalog) serving(candidates []choice, realModel string) []choice {
	var named, wild, computed []choice

	for _, s := range candidates {
		m := c[s.index]
		name := cmp.Or(m.UpstreamModel, s.selected)

		if name == m.Name {
			name = s.selected
		}

		switch {
		case m.UpstreamComputed:
			computed = append(computed, s)
		case name == realModel:
			named = append(named, s)
		case matches(name, realModel):
			wild = append(wild, s)
		}
	}

	if len(named) == 0 {
		named = wild
	}

	if len(named) == 0 {
		named = computed
	}

	slices.SortFunc(named, func(a, b choice) int { return a.index - b.index })

	return slices.CompactFunc(named, func(a, b choice) bool { return a.index == b.index })
}

func matches(pattern, name string) bool {
	if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
		return strings.HasPrefix(name, prefix)
	}

	if suffix, ok := strings.CutPrefix(pattern, "*"); ok {
		return strings.HasSuffix(name, suffix)
	}

	return pattern == name
}

func (c *charged) add(p usage.ModelPrice) {
	i := slices.IndexFunc(c.prices, func(have usage.ModelPrice) bool { return have.RealModel == p.RealModel })
	if i < 0 {
		c.prices = append(c.prices, p)

		return
	}

	have := &c.prices[i]
	if p.LastCall.After(have.LastCall) {
		have.LastCall, have.LastState = p.LastCall, p.LastState
	}

	have.Input = newer(have.Input, p.Input)
	have.Output = newer(have.Output, p.Output)
	have.CacheRead = newer(have.CacheRead, p.CacheRead)
	have.CacheWrite = newer(have.CacheWrite, p.CacheWrite)
}

func newer(a, b *usage.Price) *usage.Price {
	if a == nil || (b != nil && b.At.After(a.At)) {
		return b
	}

	return a
}
