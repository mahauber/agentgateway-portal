package gateway

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// RoutingKind says how a virtual model chooses among its targets.
type RoutingKind string

// The routing kinds of a virtual model.
const (
	Failover    RoutingKind = "failover"
	Weighted    RoutingKind = "weighted"
	Conditional RoutingKind = "conditional"
	Callout     RoutingKind = "callout"
)

// ListenerModel is an AgentgatewayModel as the page Models shows it: an allow list of its fields,
// never its policies, credentials, headers or the messages of its status. Pattern is set when Name
// is a wildcard pattern. OnListener is false for a model that is attached elsewhere and listed only
// because a virtual model of the listener names it. Problems holds the conditions Accepted and
// ResolvedRefs that are not true at the listener, each with its reason.
//
// Of a concrete model, Host is the host of its base URL, empty without one, and UpstreamModel the
// name the provider is asked for, empty when it is the name the caller used (a pattern) or when a
// transformation computes it (UpstreamComputed). A virtual model has a Routing instead.
type ListenerModel struct {
	Name             string
	Resource         string
	OnListener       bool
	Internal         bool
	Pattern          bool
	Accepted         bool
	Problems         []string
	Provider         string
	Host             string
	UpstreamModel    string
	UpstreamComputed bool
	Routing          *Routing
}

// Routing is how a virtual model chooses, with its targets in the order the gateway tries them.
// The only target of a callout is its fallback, if it has one.
type Routing struct {
	Kind    RoutingKind
	Targets []Target
}

// Target is a model a virtual model chooses. Resource is empty when no such AgentgatewayModel
// exists. Priority belongs to a failover, Weight to a weighted choice, When, the CEL expression as
// it stands in the resource, to a conditional one; a conditional target without one is taken when
// no other matches.
type Target struct {
	Model    string
	Resource string
	Priority int64
	Weight   int64
	When     string
}

type modelTarget struct {
	ModelRef struct {
		Group string `json:"group"`
		Kind  string `json:"kind"`
		Name  string `json:"name"`
	} `json:"modelRef"`
	Model    string `json:"model"`
	Priority int64  `json:"priority"`
	Weight   int64  `json:"weight"`
	When     string `json:"when"`
}

type modelTargets struct {
	Targets []modelTarget `json:"targets"`
}

type virtualModel struct {
	Failover    *modelTargets `json:"failover"`
	Weighted    *modelTargets `json:"weighted"`
	Conditional *modelTargets `json:"conditional"`
	Callout     *struct {
		Fallback *modelTarget `json:"fallback"`
	} `json:"callout"`
}

type modelPolicies struct {
	Transformations []struct {
		Field      string `json:"field"`
		Expression string `json:"expression"`
	} `json:"transformations"`
}

var (
	quotedModelName = regexp.MustCompile(`^(?:"([A-Za-z0-9][A-Za-z0-9._:/@+-]{0,254})"|'([A-Za-z0-9][A-Za-z0-9._:/@+-]{0,254})')$`)
	reasonPattern   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,99}$`)
)

// ListenerModels returns every AgentgatewayModel on the configured listener, internal models and
// wildcard patterns included, with the models their virtual models name, sorted by name.
func (c *Checker) ListenerModels(ctx context.Context) ([]ListenerModel, error) {
	list, err := c.listModels(ctx)
	if err != nil {
		return nil, err
	}

	byResource := make(map[string]model, len(list))
	for _, m := range list {
		byResource[m.resource()] = m
	}

	out := []ListenerModel{}
	listed := map[string]bool{}

	var pending []model

	for _, m := range list {
		if c.onListener(m) {
			pending = append(pending, m)
			listed[m.resource()] = true
		}
	}

	for len(pending) > 0 {
		m := pending[0]
		pending = pending[1:]

		lm := c.listenerModel(m, byResource)
		out = append(out, lm)

		if lm.Routing == nil {
			continue
		}

		for _, t := range lm.Routing.Targets {
			if t.Resource != "" && !listed[t.Resource] {
				listed[t.Resource] = true
				pending = append(pending, byResource[t.Resource])
			}
		}
	}

	slices.SortFunc(out, func(a, b ListenerModel) int {
		if n := strings.Compare(a.Name, b.Name); n != 0 {
			return n
		}

		return strings.Compare(a.Resource, b.Resource)
	})

	return out, nil
}

func (c *Checker) listenerModel(m model, byResource map[string]model) ListenerModel {
	out := ListenerModel{
		Name: m.name(), Resource: m.resource(), OnListener: c.onListener(m), Internal: m.Spec.Visibility == "Internal",
		Pattern: strings.Contains(m.name(), "*"), Accepted: c.accepted(m), Problems: c.modelProblems(m),
	}

	if m.Spec.VirtualModel != nil {
		out.Routing = m.routing(byResource)

		return out
	}

	out.Provider = m.Spec.Provider

	if u, err := url.Parse(m.Spec.BaseURL); err == nil {
		out.Host = u.Host
	}

	if !out.Pattern {
		out.UpstreamModel = out.Name
	}

	for _, t := range m.Spec.Policies.Transformations {
		if t.Field != "model" {
			continue
		}

		out.UpstreamModel = ""
		if name := quotedModelName.FindStringSubmatch(t.Expression); name != nil {
			out.UpstreamModel = name[1] + name[2]
		}

		out.UpstreamComputed = out.UpstreamModel == ""
	}

	return out
}

func (c *Checker) modelProblems(m model) []string {
	out := []string{}
	reported := false

	for _, p := range m.Status.Parents {
		if !c.isListener(p.ParentRef, m.Metadata.Namespace) {
			continue
		}

		for _, cond := range p.Conditions {
			reported = reported || cond.Type == "Accepted"

			if cond.Status == metav1.ConditionTrue || (cond.Type != "Accepted" && cond.Type != "ResolvedRefs") {
				continue
			}

			reason := cond.Reason
			if !reasonPattern.MatchString(reason) {
				reason = string(cond.Status)
			}

			if text := cond.Type + ": " + reason; !slices.Contains(out, text) {
				out = append(out, text)
			}
		}
	}

	if !reported {
		out = append(out, "Accepted: not reported")
	}

	return out
}

func (t modelTarget) resolve(ns string, byResource map[string]model) Target {
	out := Target{Model: t.Model, When: t.When, Priority: t.Priority, Weight: t.Weight}
	name := t.ModelRef.Name

	ref, found := byResource[ns+"/"+name]
	if found && (t.ModelRef.Kind == "" || (t.ModelRef.Group == group && t.ModelRef.Kind == modelKind)) {
		out.Resource, name = ref.resource(), ref.name()
	}

	if out.Model == "" {
		out.Model = name
	}

	return out
}

func (m model) routing(byResource map[string]model) *Routing {
	v := m.Spec.VirtualModel
	r := &Routing{Targets: []Target{}}

	var targets []modelTarget

	switch {
	case v.Failover != nil:
		r.Kind, targets = Failover, v.Failover.Targets
	case v.Weighted != nil:
		r.Kind, targets = Weighted, v.Weighted.Targets
	case v.Conditional != nil:
		r.Kind, targets = Conditional, v.Conditional.Targets
	default:
		r.Kind = Callout

		if v.Callout != nil && v.Callout.Fallback != nil {
			targets = []modelTarget{*v.Callout.Fallback}
		}
	}

	for _, t := range targets {
		if r.Kind == Weighted && t.Weight == 0 {
			t.Weight = 1
		}

		r.Targets = append(r.Targets, t.resolve(m.Metadata.Namespace, byResource))
	}

	if r.Kind == Failover {
		slices.SortStableFunc(r.Targets, func(a, b Target) int { return int(a.Priority - b.Priority) })
	}

	return r
}
