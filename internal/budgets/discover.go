// Package budgets controls the monthly budgets of a gateway beyond virtual keys (ADR-016): it reads
// the budget dimensions from the rate limit descriptors of the gateway's policies, keeps their
// amounts in BudgetAmount resources, renders them into the rate limit service's configuration,
// confirms them at the service, and tells people and cost centres what their budgets allow.
package budgets

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Field is the journal field a descriptor entry's value corresponds to.
type Field string

// The fields of the journal an entry can map to. Caller is the person's or machine's subject and
// marks the entry of the person. Organisation marks an entry with one fixed value that every call
// sends, the organisation-wide budget, which counts every call of the gateway.
const (
	Caller       Field = "caller"
	CostCenter   Field = "cost_center"
	Model        Field = "model"
	Tier         Field = "tier"
	Organisation Field = "organisation"
)

// Fields lists every Field.
var Fields = []Field{Caller, CostCenter, Model, Tier, Organisation}

// Mapping says what an entry name means: its journal field, "" when none, and its label in the UI.
type Mapping struct {
	Field Field
	Label string
}

// PolicyRef names an AgentgatewayPolicy.
type PolicyRef struct {
	Namespace string
	Name      string
}

func (p PolicyRef) String() string { return p.Namespace + "/" + p.Name }

// Entry is one entry of a dimension. Value is the value of an entry whose expression is a string
// literal, such as that of the organisation-wide budget, empty otherwise.
type Entry struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Field Field  `json:"field"`
	Value string `json:"-"`
}

// Dimension is a budget descriptor: one counter per distinct set of entry values, each sized by
// the amounts of the rendered configuration.
type Dimension struct {
	Entries  []Entry  `json:"entries"`
	Policies []string `json:"policies"`
}

// Names returns the entry names in order.
func (d Dimension) Names() []string {
	out := make([]string, 0, len(d.Entries))
	for _, e := range d.Entries {
		out = append(out, e.Name)
	}

	return out
}

// ID identifies the dimension: its entry names joined by "/".
func (d Dimension) ID() string { return DimensionID(d.Names()) }

// DimensionID is the ID of the dimension with the entry names.
func DimensionID(names []string) string { return strings.Join(names, "/") }

// Person returns the index of the entry of the person, -1 when the dimension has none.
func (d Dimension) Person() int {
	return slices.IndexFunc(d.Entries, func(e Entry) bool { return e.Field == Caller })
}

// MaxValues is the number of values an amount may name: the entries before the first of the
// person or of the organisation, or all.
func (d Dimension) MaxValues() int {
	if i := slices.IndexFunc(d.Entries, func(e Entry) bool { return e.Field == Caller || e.Field == Organisation }); i >= 0 {
		return i
	}

	return len(d.Entries)
}

// Organisation reports whether the dimension is the organisation-wide budget: its one entry has
// a fixed value.
func (d Dimension) Organisation() bool {
	return len(d.Entries) == 1 && d.Entries[0].Field == Organisation
}

// Mapped reports whether every entry corresponds to a journal field.
func (d Dimension) Mapped() bool {
	return !slices.ContainsFunc(d.Entries, func(e Entry) bool { return e.Field == "" })
}

// RateLimitService is the rate limit service the policies send their descriptors to.
type RateLimitService struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Port      int64  `json:"port"`
}

// Address returns the service's address inside the cluster.
func (s RateLimitService) Address() string {
	return fmt.Sprintf("%s.%s.svc:%d", s.Name, s.Namespace, s.Port)
}

// Discovery is what the policies say about the gateway's budgets.
type Discovery struct {
	Domain     string           `json:"domain"`
	Service    RateLimitService `json:"service"`
	Dimensions []Dimension      `json:"dimensions"`
	// Warnings name what keeps the portal from writing the configuration or what it cannot show.
	Warnings []string `json:"warnings"`
	// Writable reports that the policies agree on one domain and service, so that the portal
	// may write the configuration.
	Writable bool `json:"writable"`
}

// Dimension returns the dimension with the entry names.
func (d Discovery) Dimension(names []string) (Dimension, bool) {
	for _, dim := range d.Dimensions {
		if slices.Equal(dim.Names(), names) {
			return dim, true
		}
	}

	return Dimension{}, false
}

var policyKind = schema.GroupVersionKind{Group: "agentgateway.dev", Version: "v1alpha1", Kind: "AgentgatewayPolicy"}

type policySpec struct {
	Spec struct {
		Traffic struct {
			RateLimit struct {
				Global *struct {
					BackendRef struct {
						Kind      string `json:"kind"`
						Name      string `json:"name"`
						Namespace string `json:"namespace"`
						Port      int64  `json:"port"`
					} `json:"backendRef"`
					Domain      string `json:"domain"`
					Descriptors []struct {
						Entries []struct {
							Name       string `json:"name"`
							Expression string `json:"expression"`
						} `json:"entries"`
						Unit          string `json:"unit"`
						Cost          string `json:"cost"`
						LimitOverride string `json:"limitOverride"`
					} `json:"descriptors"`
				} `json:"global"`
			} `json:"rateLimit"`
		} `json:"traffic"`
	} `json:"spec"`
}

// Discover reads the policies through r. A budget dimension is a descriptor of unit Tokens with a
// cost and without a limitOverride; descriptors with an override, such as the key budget, are
// left out. The same entry names in several policies are one dimension. An entry of the person
// whose expression does not read personClaim (sub when empty) gets a warning.
func Discover(ctx context.Context, r client.Reader, policies []PolicyRef, entries map[string]Mapping, personClaim string) (Discovery, error) {
	d := Discovery{Dimensions: []Dimension{}, Warnings: []string{}}
	agree := true

	for _, ref := range policies {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(policyKind)

		err := r.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, u)
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			d.Warnings = append(d.Warnings, fmt.Sprintf("the AgentgatewayPolicy %s does not exist", ref))
			agree = false

			continue
		}

		if err != nil {
			return Discovery{}, fmt.Errorf("budgets: get policy %s: %w", ref, err)
		}

		if !d.read(ref, u, entries, cmp.Or(personClaim, "sub")) {
			agree = false
		}
	}

	if len(policies) == 0 {
		d.Warnings = append(d.Warnings, "no budget policies are configured")
	}

	d.Writable = agree && d.Domain != "" && len(d.Dimensions) > 0
	if agree && d.Domain != "" && len(d.Dimensions) == 0 {
		d.Warnings = append(d.Warnings, "no descriptor of the budget policies is a budget: unit Tokens with a cost and without a limitOverride")
	}

	return d, nil
}

func (d *Discovery) read(ref PolicyRef, u *unstructured.Unstructured, entries map[string]Mapping, personClaim string) bool {
	var p policySpec

	b, err := json.Marshal(u.Object)
	if err == nil {
		err = json.Unmarshal(b, &p)
	}

	g := p.Spec.Traffic.RateLimit.Global

	if err != nil || g == nil {
		d.Warnings = append(d.Warnings, fmt.Sprintf("the AgentgatewayPolicy %s has no global rate limit", ref))

		return false
	}

	svc := RateLimitService{Namespace: g.BackendRef.Namespace, Name: g.BackendRef.Name, Port: g.BackendRef.Port}
	if svc.Namespace == "" {
		svc.Namespace = ref.Namespace
	}

	switch {
	case d.Domain == "":
		d.Domain, d.Service = g.Domain, svc
	case d.Domain != g.Domain || d.Service != svc:
		d.Warnings = append(d.Warnings, fmt.Sprintf(
			"the AgentgatewayPolicy %s sends to domain %q at %s, the others to %q at %s; the portal writes no configuration",
			ref, g.Domain, svc.Address(), d.Domain, d.Service.Address()))

		return false
	}

	for _, desc := range budgetDescriptors(p) {
		d.add(ref, desc, entries, personClaim)
	}

	return true
}

type descriptorEntry struct {
	name, expression string
}

func budgetDescriptors(p policySpec) [][]descriptorEntry {
	var out [][]descriptorEntry

	for _, desc := range p.Spec.Traffic.RateLimit.Global.Descriptors {
		if desc.Unit != "Tokens" || desc.Cost == "" || desc.LimitOverride != "" || len(desc.Entries) == 0 {
			continue
		}

		entries := make([]descriptorEntry, 0, len(desc.Entries))
		for _, e := range desc.Entries {
			entries = append(entries, descriptorEntry{name: e.Name, expression: e.Expression})
		}

		out = append(out, entries)
	}

	return out
}

func (d *Discovery) add(ref PolicyRef, desc []descriptorEntry, entries map[string]Mapping, personClaim string) {
	names := make([]string, 0, len(desc))
	for _, e := range desc {
		names = append(names, e.name)
	}

	for _, e := range desc {
		if entries[e.name].Field == Caller && !readsClaim(e.expression, personClaim) {
			d.Warnings = append(d.Warnings, fmt.Sprintf(
				"the entry %q of %s in %s does not read the claim %s that names people (people.idClaim): the portal finds no person's budget of it",
				e.name, DimensionID(names), ref, personClaim))
		}
	}

	for i := range d.Dimensions {
		if slices.Equal(d.Dimensions[i].Names(), names) {
			d.Dimensions[i].Policies = append(d.Dimensions[i].Policies, ref.String())

			return
		}
	}

	dim := Dimension{Policies: []string{ref.String()}}
	persons := 0

	for _, e := range desc {
		n, m := e.name, entries[e.name]
		dim.Entries = append(dim.Entries, Entry{Name: n, Label: labelOf(n, m), Field: m.Field, Value: fixedValue(e.expression)})

		if m.Field == Caller {
			persons++
		}

		if m.Field == "" {
			d.Warnings = append(d.Warnings, fmt.Sprintf("the entry %q is not in budgets.entries: the portal shows no usage for the budgets of %s", n, DimensionID(names)))
		}
	}

	if persons > 1 {
		d.Warnings = append(d.Warnings, fmt.Sprintf("the descriptor %s has %s entries of the person; it is left out", DimensionID(names), strconv.Itoa(persons)))

		return
	}

	d.Dimensions = append(d.Dimensions, dim)
}

func fixedValue(expression string) string {
	s := strings.TrimSpace(expression)

	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		if inner := s[1 : len(s)-1]; !strings.ContainsAny(inner, `'\`) {
			return inner
		}

		return ""
	}

	var v string
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return ""
	}

	return v
}

func labelOf(name string, m Mapping) string {
	if m.Label != "" {
		return m.Label
	}

	return name
}

func readsClaim(expression, claim string) bool {
	var double, single strings.Builder

	double.WriteString("jwt")
	single.WriteString("jwt")

	for part := range strings.SplitSeq(claim, ".") {
		double.WriteString(`["` + part + `"]`)
		single.WriteString("['" + part + "']")
	}

	if strings.Contains(expression, double.String()) || strings.Contains(expression, single.String()) {
		return true
	}

	dotted := "jwt." + claim

	for rest := expression; ; {
		i := strings.Index(rest, dotted)
		if i < 0 {
			return false
		}

		rest = rest[i+len(dotted):]
		if rest == "" || !identifier(rest[0]) {
			return true
		}
	}
}

func identifier(c byte) bool {
	return c == '_' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}
