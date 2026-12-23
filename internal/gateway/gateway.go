// Package gateway reads what agentgateway reports about the AgentgatewayPolicy that admits the
// portal's keys and which AgentgatewayModels the configured listener offers.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budget"
)

const (
	group        = "agentgateway.dev"
	version      = "v1alpha1"
	gatewayGroup = "gateway.networking.k8s.io"
	gatewayKind  = "Gateway"
	modelKind    = "AgentgatewayModel"
)

var (
	policyKind     = schema.GroupVersionKind{Group: group, Version: version, Kind: "AgentgatewayPolicy"}
	policyListKind = schema.GroupVersionKind{Group: group, Version: version, Kind: "AgentgatewayPolicyList"}
	modelListKind  = schema.GroupVersionKind{Group: group, Version: version, Kind: "AgentgatewayModelList"}
	routeListKind  = schema.GroupVersionKind{Group: gatewayGroup, Version: "v1", Kind: "HTTPRouteList"}
)

// Options names the policy, the listener and the key selector. ModelNamespace empty lists
// AgentgatewayModels in every namespace. BaseURL is the public OpenAI base URL of the gateway,
// shown to admins as it is. BudgetModes are the budget modes the portal offers; the status warns
// when the policy cannot enforce one of them.
type Options struct {
	BudgetModes      []budget.Mode
	PolicyNamespace  string
	PolicyName       string
	GatewayNamespace string
	GatewayName      string
	ListenerName     string
	ModelNamespace   string
	SelectorKey      string
	SelectorValue    string
	BaseURL          string
	Now              func() time.Time
}

// Checker reads the gateway side. It holds no state between calls.
type Checker struct {
	r    client.Reader
	opts Options
}

// New returns a checker that reads through r.
func New(r client.Reader, opts Options) (*Checker, error) {
	var errs []error

	if opts.PolicyNamespace == "" || opts.PolicyName == "" {
		errs = append(errs, errors.New("policy namespace and name are required"))
	}

	if opts.GatewayNamespace == "" || opts.GatewayName == "" {
		errs = append(errs, errors.New("gateway namespace and name are required"))
	}

	if opts.SelectorKey == "" || opts.SelectorValue == "" {
		errs = append(errs, errors.New("selector key and value are required"))
	}

	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("gateway: options: %w", err)
	}

	if opts.Now == nil {
		opts.Now = time.Now
	}

	return &Checker{r: r, opts: opts}, nil
}

// Condition is a status condition as the gateway's controller wrote it.
type Condition struct {
	Type               string    `json:"type"`
	Status             string    `json:"status"`
	Reason             string    `json:"reason"`
	Message            string    `json:"message"`
	LastTransitionTime time.Time `json:"last_transition_time"`
}

// Ancestor is the status of the policy at one of the objects it attaches to.
type Ancestor struct {
	Kind        string      `json:"kind"`
	Namespace   string      `json:"namespace"`
	Name        string      `json:"name"`
	SectionName string      `json:"section_name,omitempty"`
	Controller  string      `json:"controller"`
	Conditions  []Condition `json:"conditions"`
}

// Status is what the gateway reports about the policy and how many key entries its selector
// finds. Accepted and Attached hold when every ancestor reports the condition as true; Message
// says what is missing when they do not, or when the policy selects other Secrets.
// BudgetDescriptor names the rate limit descriptor entry that counts budgets per key. Warnings
// name the AgentgatewayPolicies on HTTPRoutes of the listener that replace or widen the
// policy's key check, authorization or rate limits for their route; there are none when the
// policy sets strategy.inheritance to Override. TokenReferences name the AgentgatewayPolicies of
// other namespaces that reference a backend of the gateway's namespace that the gateway's access
// log goes to and on which a policy of that namespace sets backend.auth, the way the gateway's
// token for the OTLP intake travels; such a reference sends the token along unless the agentgateway
// controller requires a ReferenceGrant for it and none admits it.
type Status struct {
	Policy           string     `json:"policy"`
	Found            bool       `json:"found"`
	Accepted         bool       `json:"accepted"`
	Attached         bool       `json:"attached"`
	Message          string     `json:"message"`
	Gateway          string     `json:"gateway"`
	Listener         string     `json:"listener"`
	Selector         string     `json:"selector"`
	SelectorMatches  bool       `json:"selector_matches"`
	KeyEntries       int        `json:"key_entries"`
	BudgetDescriptor string     `json:"budget_descriptor"`
	ModeWarnings     []string   `json:"budget_mode_warnings"`
	CheckedAt        time.Time  `json:"checked_at"`
	BaseURL          string     `json:"base_url,omitempty"`
	Ancestors        []Ancestor `json:"ancestors"`
	Warnings         []string   `json:"warnings"`
	TokenReferences  []string   `json:"token_reference_warnings"`
}

type parentRef struct {
	Group       *string `json:"group,omitempty"`
	Kind        *string `json:"kind,omitempty"`
	Namespace   string  `json:"namespace,omitempty"`
	Name        string  `json:"name"`
	SectionName string  `json:"sectionName,omitempty"`
}

type descriptor struct {
	Entries []struct {
		Name       string `json:"name"`
		Expression string `json:"expression"`
	} `json:"entries"`
	LimitOverride string `json:"limitOverride"`
}

type targetRef struct {
	Group       string            `json:"group"`
	Kind        string            `json:"kind"`
	Name        string            `json:"name"`
	MatchLabels map[string]string `json:"matchLabels"`
}

type globalRateLimit struct {
	Descriptors []descriptor `json:"descriptors"`
}

type conditionalRateLimit struct {
	Policy struct {
		Global *globalRateLimit `json:"global"`
	} `json:"policy"`
}

type policy struct {
	Metadata metav1.ObjectMeta `json:"metadata"`
	Spec     struct {
		TargetRefs      []targetRef `json:"targetRefs"`
		TargetSelectors []targetRef `json:"targetSelectors"`
		Strategy        struct {
			Inheritance string `json:"inheritance"`
		} `json:"strategy"`
		Traffic struct {
			APIKeyAuthentication *struct {
				SecretSelector struct {
					MatchLabels map[string]string `json:"matchLabels"`
				} `json:"secretSelector"`
			} `json:"apiKeyAuthentication"`
			Authorization *struct {
				Action string `json:"action"`
			} `json:"authorization"`
			RateLimit struct {
				Global      *globalRateLimit       `json:"global"`
				Conditional []conditionalRateLimit `json:"conditional"`
			} `json:"rateLimit"`
		} `json:"traffic"`
	} `json:"spec"`
	Status struct {
		Ancestors []struct {
			AncestorRef    parentRef          `json:"ancestorRef"`
			ControllerName string             `json:"controllerName"`
			Conditions     []metav1.Condition `json:"conditions"`
		} `json:"ancestors"`
	} `json:"status"`
}

// Status reads the policy and counts the key entries in the Secrets the selector matches.
func (c *Checker) Status(ctx context.Context) (Status, error) {
	selector := map[string]string{c.opts.SelectorKey: c.opts.SelectorValue}
	st := Status{
		Policy:          c.opts.PolicyName,
		Gateway:         c.opts.GatewayNamespace + "/" + c.opts.GatewayName,
		Listener:        c.opts.ListenerName,
		Selector:        c.opts.SelectorKey + "=" + c.opts.SelectorValue,
		BaseURL:         c.opts.BaseURL,
		Ancestors:       []Ancestor{},
		Warnings:        []string{},
		ModeWarnings:    []string{},
		TokenReferences: []string{},
		CheckedAt:       c.opts.Now().UTC(),
	}

	var secrets corev1.SecretList
	if err := c.r.List(ctx, &secrets, client.InNamespace(c.opts.PolicyNamespace), client.MatchingLabels(selector)); err != nil {
		return Status{}, fmt.Errorf("gateway: list key secrets: %w", err)
	}

	for i := range secrets.Items {
		st.KeyEntries += len(secrets.Items[i].Data)
	}

	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(policyKind)

	err := c.r.Get(ctx, client.ObjectKey{Namespace: c.opts.PolicyNamespace, Name: c.opts.PolicyName}, u)
	if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
		st.Message = fmt.Sprintf("the AgentgatewayPolicy %s/%s does not exist", c.opts.PolicyNamespace, c.opts.PolicyName)

		return st, nil
	}

	if err != nil {
		return Status{}, fmt.Errorf("gateway: get policy: %w", err)
	}

	var p policy
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &p); err != nil {
		return Status{}, fmt.Errorf("gateway: decode policy: %w", err)
	}

	st.Found = true
	st.SelectorMatches = p.Spec.Traffic.APIKeyAuthentication != nil &&
		maps.Equal(p.Spec.Traffic.APIKeyAuthentication.SecretSelector.MatchLabels, selector)

	var descriptors []descriptor
	if g := p.Spec.Traffic.RateLimit.Global; g != nil {
		descriptors = g.Descriptors
		st.BudgetDescriptor = budgetDescriptor(descriptors)
	}

	st.ModeWarnings = modeWarnings(c.opts.BudgetModes, descriptors)

	problems := st.readAncestors(p)
	if !st.SelectorMatches {
		problems = append(problems, "the policy's secretSelector does not select "+st.Selector)
	}

	st.Message = strings.Join(problems, "; ")

	if p.Spec.Strategy.Inheritance != "Override" {
		if st.Warnings, err = c.routeOverrides(ctx); err != nil {
			return Status{}, err
		}
	}

	if st.TokenReferences, err = c.tokenReferences(ctx); err != nil {
		return Status{}, err
	}

	return st, nil
}

type backendKey struct {
	kind string
	name string
}

func (c *Checker) tokenReferences(ctx context.Context) ([]string, error) {
	policies := &unstructured.UnstructuredList{}
	policies.SetGroupVersionKind(policyListKind)

	if err := c.r.List(ctx, policies); err != nil {
		return nil, fmt.Errorf("gateway: list policies: %w", err)
	}

	ns := c.opts.GatewayNamespace
	carrying := tokenBackends(policies.Items, ns)
	out := []string{}

	for i := range policies.Items {
		other := policies.Items[i].GetNamespace()
		if other == ns {
			continue
		}

		for k := range references(policies.Items[i].Object["spec"], ns, other) {
			if carrying[k] {
				out = append(out, fmt.Sprintf("the AgentgatewayPolicy %s/%s references the %s %s/%s, which carries this gateway's token for the OTLP intake; "+
					"it gets the token unless the agentgateway controller runs with AGW_BACKEND_REF_GRANT_MODE=route-and-policy and no ReferenceGrant admits the reference",
					other, policies.Items[i].GetName(), k.kind, ns, k.name))
			}
		}
	}

	slices.Sort(out)

	return slices.Compact(out), nil
}

func tokenBackends(items []unstructured.Unstructured, ns string) map[backendKey]bool {
	logged := map[backendKey]bool{}
	authed := map[backendKey]bool{}

	for i := range items {
		if items[i].GetNamespace() != ns {
			continue
		}

		u := items[i].Object
		if ref, ok, _ := unstructured.NestedMap(u, "spec", "frontend", "accessLog", "otlp", "backendRef"); ok {
			if k, inNS := refKey(ref, ns, ns); inNS {
				logged[k] = true
			}
		}

		if _, ok, _ := unstructured.NestedMap(u, "spec", "backend", "auth"); !ok {
			continue
		}

		targetRefs, _, _ := unstructured.NestedSlice(u, "spec", "targetRefs")
		for _, t := range targetRefs {
			if m, ok := t.(map[string]any); ok {
				if k, inNS := refKey(m, ns, ns); inNS {
					authed[k] = true
				}
			}
		}
	}

	out := map[backendKey]bool{}

	for k := range logged {
		if authed[k] {
			out[k] = true
		}
	}

	return out
}

func refKey(ref map[string]any, ns, policyNS string) (backendKey, bool) {
	name, _ := ref["name"].(string)
	if name == "" {
		return backendKey{}, false
	}

	kind, _ := ref["kind"].(string)
	if kind == "" {
		kind = "Service"
	}

	refNS, _ := ref["namespace"].(string)
	if refNS == "" {
		refNS = policyNS
	}

	return backendKey{kind: kind, name: name}, refNS == ns
}

func references(v any, ns, policyNS string) map[backendKey]bool {
	out := map[backendKey]bool{}

	var walk func(any)

	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			if _, named := t["name"].(string); named {
				if _, hasNS := t["namespace"].(string); hasNS {
					if k, inNS := refKey(t, ns, policyNS); inNS {
						out[k] = true
					}
				}
			}

			for _, child := range t {
				walk(child)
			}
		case []any:
			for _, child := range t {
				walk(child)
			}
		}
	}

	walk(v)

	return out
}

func (st *Status) readAncestors(p policy) []string {
	var problems []string

	st.Accepted, st.Attached = len(p.Status.Ancestors) > 0, len(p.Status.Ancestors) > 0
	if len(p.Status.Ancestors) == 0 {
		problems = append(problems, "the gateway has not reported a status for the policy")
	}

	for _, a := range p.Status.Ancestors {
		st.Accepted = st.Accepted && meta.IsStatusConditionTrue(a.Conditions, "Accepted")
		st.Attached = st.Attached && meta.IsStatusConditionTrue(a.Conditions, "Attached")
		problems = append(problems, notTrue(a.Conditions, "Accepted", "Attached")...)
		st.Ancestors = append(st.Ancestors, Ancestor{
			Kind:        deref(a.AncestorRef.Kind, gatewayKind),
			Namespace:   a.AncestorRef.Namespace,
			Name:        a.AncestorRef.Name,
			SectionName: a.AncestorRef.SectionName,
			Controller:  a.ControllerName,
			Conditions:  conditions(a.Conditions),
		})
	}

	return problems
}

type route struct {
	Metadata metav1.ObjectMeta `json:"metadata"`
	Spec     struct {
		ParentRefs []parentRef `json:"parentRefs"`
	} `json:"spec"`
}

func (c *Checker) routesOnListener(ctx context.Context) ([]route, error) {
	routes := &unstructured.UnstructuredList{}
	routes.SetGroupVersionKind(routeListKind)

	if err := c.r.List(ctx, routes); err != nil {
		if meta.IsNoMatchError(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("gateway: list HTTPRoutes: %w", err)
	}

	var out []route

	for i := range routes.Items {
		var r route
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(routes.Items[i].Object, &r); err != nil {
			return nil, fmt.Errorf("gateway: decode HTTPRoute %s: %w", routes.Items[i].GetName(), err)
		}

		if slices.ContainsFunc(r.Spec.ParentRefs, func(p parentRef) bool { return c.isListener(p, r.Metadata.Namespace) }) {
			out = append(out, r)
		}
	}

	return out, nil
}

func (c *Checker) routeOverrides(ctx context.Context) ([]string, error) {
	onListener, err := c.routesOnListener(ctx)
	if err != nil || len(onListener) == 0 {
		return []string{}, err
	}

	policies := &unstructured.UnstructuredList{}
	policies.SetGroupVersionKind(policyListKind)

	if err := c.r.List(ctx, policies); err != nil {
		return nil, fmt.Errorf("gateway: list policies: %w", err)
	}

	out := []string{}

	for i := range policies.Items {
		var p policy
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(policies.Items[i].Object, &p); err != nil {
			return nil, fmt.Errorf("gateway: decode policy %s: %w", policies.Items[i].GetName(), err)
		}

		fields := overriddenFields(p)
		if len(fields) == 0 {
			continue
		}

		for _, r := range onListener {
			if r.Metadata.Namespace == p.Metadata.Namespace && targets(p, r) {
				out = append(out, fmt.Sprintf("the AgentgatewayPolicy %s/%s on the HTTPRoute %s/%s sets %s",
					p.Metadata.Namespace, p.Metadata.Name, r.Metadata.Namespace, r.Metadata.Name, strings.Join(fields, "; ")))
			}
		}
	}

	slices.Sort(out)

	return out, nil
}

func overriddenFields(p policy) []string {
	var out []string

	tr := p.Spec.Traffic

	if tr.APIKeyAuthentication != nil {
		out = append(out, "traffic.apiKeyAuthentication, which replaces the key check for that route")
	}

	if tr.Authorization != nil && (tr.Authorization.Action == "" || tr.Authorization.Action == "Allow") {
		out = append(out, "traffic.authorization with action Allow, which can admit a key outside its models or after its expiry")
	}

	if tr.RateLimit.Global != nil || slices.ContainsFunc(tr.RateLimit.Conditional, func(c conditionalRateLimit) bool { return c.Policy.Global != nil }) {
		out = append(out, "traffic.rateLimit.global, which replaces the budget and per-minute limits for that route")
	}

	return out
}

func targets(p policy, r route) bool {
	isRoute := func(t targetRef) bool { return t.Group == gatewayGroup && t.Kind == "HTTPRoute" }

	return slices.ContainsFunc(p.Spec.TargetRefs, func(t targetRef) bool { return isRoute(t) && t.Name == r.Metadata.Name }) ||
		slices.ContainsFunc(p.Spec.TargetSelectors, func(t targetRef) bool {
			return isRoute(t) && labels.SelectorFromSet(t.MatchLabels).Matches(labels.Set(r.Metadata.Labels))
		})
}

func notTrue(conds []metav1.Condition, types ...string) []string {
	var out []string

	for _, t := range types {
		c := meta.FindStatusCondition(conds, t)
		if c == nil {
			out = append(out, t+": not reported")
		} else if c.Status != metav1.ConditionTrue {
			out = append(out, strings.TrimSpace(fmt.Sprintf("%s: %s %s", t, c.Reason, c.Message)))
		}
	}

	return out
}

func modeWarnings(offered []budget.Mode, ds []descriptor) []string {
	reads := func(field string) bool {
		return slices.ContainsFunc(ds, func(d descriptor) bool { return strings.Contains(d.LimitOverride, field) })
	}

	out := []string{}

	if (slices.Contains(offered, budget.Soft) || slices.Contains(offered, budget.Throttle)) && !reads("apiKey.budget_mode") {
		out = append(out, "no rate limit descriptor reads apiKey.budget_mode; soft and throttled keys are refused like hard ones once their budget is used up")
	}

	if slices.Contains(offered, budget.Throttle) && !reads("apiKey.throttle_requests_per_minute") {
		out = append(out, "throttle is offered, but no rate limit descriptor reads apiKey.throttle_requests_per_minute; throttled keys are refused like hard ones once their budget is used up")
	}

	return out
}

func budgetDescriptor(ds []descriptor) string {
	for _, d := range ds {
		if !strings.Contains(d.LimitOverride, "monthly_budget_units") {
			continue
		}

		for _, e := range d.Entries {
			if strings.Contains(e.Expression, "apiKey.name") {
				return e.Name
			}
		}
	}

	return ""
}

func conditions(in []metav1.Condition) []Condition {
	out := make([]Condition, 0, len(in))
	for _, c := range in {
		out = append(out, Condition{
			Type:               c.Type,
			Status:             string(c.Status),
			Reason:             c.Reason,
			Message:            c.Message,
			LastTransitionTime: c.LastTransitionTime.UTC(),
		})
	}

	return out
}

// Model is a model name a key may list, from an AgentgatewayModel on the configured listener.
type Model struct {
	Name     string `json:"name"`
	Resource string `json:"resource"`
	Virtual  bool   `json:"virtual"`
	Accepted bool   `json:"accepted"`
}

type model struct {
	Metadata metav1.ObjectMeta `json:"metadata"`
	Spec     struct {
		ParentRefs []parentRef `json:"parentRefs"`
		Match      struct {
			Model string `json:"model"`
		} `json:"match"`
		Visibility   string        `json:"visibility"`
		Provider     string        `json:"provider"`
		BaseURL      string        `json:"baseURL"`
		Policies     modelPolicies `json:"policies"`
		VirtualModel *virtualModel `json:"virtualModel"`
	} `json:"spec"`
	Status struct {
		Parents []struct {
			ParentRef  parentRef          `json:"parentRef"`
			Conditions []metav1.Condition `json:"conditions"`
		} `json:"parents"`
	} `json:"status"`
}

func (m model) name() string {
	if m.Spec.Match.Model != "" {
		return m.Spec.Match.Model
	}

	return m.Metadata.Name
}

func (m model) resource() string {
	return m.Metadata.Namespace + "/" + m.Metadata.Name
}

func (c *Checker) listModels(ctx context.Context) ([]model, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(modelListKind)

	var opts []client.ListOption
	if c.opts.ModelNamespace != "" {
		opts = append(opts, client.InNamespace(c.opts.ModelNamespace))
	}

	if err := c.r.List(ctx, list, opts...); err != nil {
		if meta.IsNoMatchError(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("gateway: list models: %w", err)
	}

	out := make([]model, len(list.Items))

	for i := range list.Items {
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(list.Items[i].Object, &out[i]); err != nil {
			return nil, fmt.Errorf("gateway: decode model %s: %w", list.Items[i].GetName(), err)
		}
	}

	return out, nil
}

// Models lists the public AgentgatewayModels whose parentRefs name the configured Gateway and
// listener, or the Gateway without a listener, sorted by name. Models that match a wildcard
// pattern are left out, since a key lists exact names.
func (c *Checker) Models(ctx context.Context) ([]Model, error) {
	list, err := c.listModels(ctx)
	if err != nil {
		return nil, err
	}

	out := []Model{}

	for _, m := range list {
		if mod, ok := c.offered(m); ok {
			out = append(out, mod)
		}
	}

	slices.SortFunc(out, func(a, b Model) int {
		if n := strings.Compare(a.Name, b.Name); n != 0 {
			return n
		}

		return strings.Compare(a.Resource, b.Resource)
	})

	return out, nil
}

func (c *Checker) offered(m model) (Model, bool) {
	if m.Spec.Visibility == "Internal" || strings.Contains(m.name(), "*") || !c.onListener(m) {
		return Model{}, false
	}

	return Model{
		Name:     m.name(),
		Resource: m.resource(),
		Virtual:  m.Spec.VirtualModel != nil,
		Accepted: c.accepted(m),
	}, true
}

func (c *Checker) onListener(m model) bool {
	return slices.ContainsFunc(m.Spec.ParentRefs, func(p parentRef) bool { return c.isListener(p, m.Metadata.Namespace) })
}

func (c *Checker) accepted(m model) bool {
	for _, p := range m.Status.Parents {
		if c.isListener(p.ParentRef, m.Metadata.Namespace) && meta.IsStatusConditionTrue(p.Conditions, "Accepted") {
			return true
		}
	}

	return false
}

func (c *Checker) isListener(p parentRef, ns string) bool {
	if p.Namespace != "" {
		ns = p.Namespace
	}

	return deref(p.Group, gatewayGroup) == gatewayGroup && deref(p.Kind, gatewayKind) == gatewayKind &&
		ns == c.opts.GatewayNamespace && p.Name == c.opts.GatewayName &&
		(p.SectionName == "" || c.opts.ListenerName == "" || p.SectionName == c.opts.ListenerName)
}

func deref(s *string, fallback string) string {
	if s == nil {
		return fallback
	}

	return *s
}
