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
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	group        = "agentgateway.dev"
	version      = "v1alpha1"
	gatewayGroup = "gateway.networking.k8s.io"
	gatewayKind  = "Gateway"
)

var (
	policyKind    = schema.GroupVersionKind{Group: group, Version: version, Kind: "AgentgatewayPolicy"}
	modelListKind = schema.GroupVersionKind{Group: group, Version: version, Kind: "AgentgatewayModelList"}
)

// Options names the policy, the listener and the key selector. ModelNamespace empty lists
// AgentgatewayModels in every namespace. BaseURL is the public OpenAI base URL of the gateway,
// shown to admins as it is.
type Options struct {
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
// BudgetDescriptor names the rate limit descriptor entry that counts budgets per key.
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
	CheckedAt        time.Time  `json:"checked_at"`
	BaseURL          string     `json:"base_url,omitempty"`
	Ancestors        []Ancestor `json:"ancestors"`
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

type policy struct {
	Spec struct {
		Traffic struct {
			APIKeyAuthentication struct {
				SecretSelector struct {
					MatchLabels map[string]string `json:"matchLabels"`
				} `json:"secretSelector"`
			} `json:"apiKeyAuthentication"`
			RateLimit struct {
				Global struct {
					Descriptors []descriptor `json:"descriptors"`
				} `json:"global"`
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
		Policy:    c.opts.PolicyName,
		Gateway:   c.opts.GatewayNamespace + "/" + c.opts.GatewayName,
		Listener:  c.opts.ListenerName,
		Selector:  c.opts.SelectorKey + "=" + c.opts.SelectorValue,
		BaseURL:   c.opts.BaseURL,
		Ancestors: []Ancestor{},
		CheckedAt: c.opts.Now().UTC(),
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
	st.SelectorMatches = maps.Equal(p.Spec.Traffic.APIKeyAuthentication.SecretSelector.MatchLabels, selector)
	st.BudgetDescriptor = budgetDescriptor(p.Spec.Traffic.RateLimit.Global.Descriptors)
	st.Accepted, st.Attached = len(p.Status.Ancestors) > 0, len(p.Status.Ancestors) > 0

	var problems []string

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

	if !st.SelectorMatches {
		problems = append(problems, "the policy's secretSelector does not select "+st.Selector)
	}

	st.Message = strings.Join(problems, "; ")

	return st, nil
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
		Visibility   string         `json:"visibility"`
		VirtualModel map[string]any `json:"virtualModel"`
	} `json:"spec"`
	Status struct {
		Parents []struct {
			ParentRef  parentRef          `json:"parentRef"`
			Conditions []metav1.Condition `json:"conditions"`
		} `json:"parents"`
	} `json:"status"`
}

// Models lists the public AgentgatewayModels whose parentRefs name the configured Gateway and
// listener, or the Gateway without a listener, sorted by name. Models that match a wildcard
// pattern are left out, since a key lists exact names.
func (c *Checker) Models(ctx context.Context) ([]Model, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(modelListKind)

	var opts []client.ListOption
	if c.opts.ModelNamespace != "" {
		opts = append(opts, client.InNamespace(c.opts.ModelNamespace))
	}

	if err := c.r.List(ctx, list, opts...); err != nil {
		if meta.IsNoMatchError(err) {
			return []Model{}, nil
		}

		return nil, fmt.Errorf("gateway: list models: %w", err)
	}

	out := []Model{}

	for i := range list.Items {
		var m model
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(list.Items[i].Object, &m); err != nil {
			return nil, fmt.Errorf("gateway: decode model %s: %w", list.Items[i].GetName(), err)
		}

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
	name := m.Spec.Match.Model
	if name == "" {
		name = m.Metadata.Name
	}

	if m.Spec.Visibility == "Internal" || strings.Contains(name, "*") ||
		!slices.ContainsFunc(m.Spec.ParentRefs, func(p parentRef) bool { return c.isListener(p, m.Metadata.Namespace) }) {
		return Model{}, false
	}

	accepted := false

	for _, p := range m.Status.Parents {
		if c.isListener(p.ParentRef, m.Metadata.Namespace) && meta.IsStatusConditionTrue(p.Conditions, "Accepted") {
			accepted = true
		}
	}

	return Model{
		Name:     name,
		Resource: m.Metadata.Namespace + "/" + m.Metadata.Name,
		Virtual:  m.Spec.VirtualModel != nil,
		Accepted: accepted,
	}, true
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
