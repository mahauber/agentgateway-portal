package budgets

import (
	"context"
	"slices"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type policies map[string]map[string]any

func (p policies) Get(_ context.Context, key client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	spec, ok := p[key.String()]
	if !ok {
		return apierrors.NewNotFound(schema.GroupResource{Group: "agentgateway.dev", Resource: "agentgatewaypolicies"}, key.Name)
	}

	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		panic("not unstructured")
	}

	u.Object = map[string]any{"spec": spec}

	return nil
}

func (p policies) List(context.Context, client.ObjectList, ...client.ListOption) error {
	panic("not used")
}

func global(domain, service string, descriptors ...map[string]any) map[string]any {
	list := make([]any, 0, len(descriptors))
	for _, d := range descriptors {
		list = append(list, d)
	}

	return map[string]any{"traffic": map[string]any{"rateLimit": map[string]any{"global": map[string]any{
		"backendRef":  map[string]any{"kind": "Service", "name": service, "port": int64(8081)},
		"domain":      domain,
		"descriptors": list,
	}}}}
}

func descriptor(unit, cost, override string, names ...string) map[string]any {
	entries := make([]any, 0, len(names))
	for _, n := range names {
		expression := "x"
		if strings.HasPrefix(n, "user") {
			expression = "jwt.sub"
		}

		entries = append(entries, map[string]any{"name": n, "expression": expression})
	}

	d := map[string]any{"entries": entries, "unit": unit}
	if cost != "" {
		d["cost"] = cost
	}

	if override != "" {
		d["limitOverride"] = override
	}

	return d
}

var mapping = map[string]Mapping{
	"tier":        {Field: Tier, Label: "Tier"},
	"user":        {Field: Caller, Label: "Person"},
	"cost_center": {Field: CostCenter, Label: "Cost centre"},
}

func TestDiscover(t *testing.T) {
	t.Parallel()

	r := policies{
		"ai-gateway/keys": global("budgets", "ratelimit",
			descriptor("Tokens", "c", "o", "virtual_key"),
			descriptor("Requests", "", "", "virtual_key"),
		),
		"ai-gateway/people": global("budgets", "ratelimit",
			descriptor("Tokens", "c", "", "tier", "user"),
			descriptor("Tokens", "c", "", "cost_center"),
			descriptor("Tokens", "c", "", "cost_center", "user"),
			descriptor("Tokens", "c", "", "project"),
		),
		"ai-gateway/more": global("budgets", "ratelimit", descriptor("Tokens", "c", "", "tier", "user")),
	}

	d, err := Discover(t.Context(), r, []PolicyRef{{"ai-gateway", "keys"}, {"ai-gateway", "people"}, {"ai-gateway", "more"}}, mapping, "")
	if err != nil {
		t.Fatal(err)
	}

	if !d.Writable || d.Domain != "budgets" || d.Service.Address() != "ratelimit.ai-gateway.svc:8081" {
		t.Fatalf("Discover() = %+v", d)
	}

	var ids []string
	for _, dim := range d.Dimensions {
		ids = append(ids, dim.ID())
	}

	if want := []string{"tier/user", "cost_center", "cost_center/user", "project"}; !slices.Equal(ids, want) {
		t.Fatalf("dimensions = %v, want %v", ids, want)
	}

	checkDimensions(t, d)
}

func checkDimensions(t *testing.T, d Discovery) {
	t.Helper()

	tierUser := d.Dimensions[0]
	if len(tierUser.Policies) != 2 || tierUser.Person() != 1 || tierUser.MaxValues() != 1 || !tierUser.Mapped() {
		t.Fatalf("tier/user = %+v", tierUser)
	}

	if d.Dimensions[1].MaxValues() != 1 || d.Dimensions[3].Mapped() {
		t.Fatalf("dimensions = %+v", d.Dimensions)
	}

	if len(d.Warnings) != 1 || !strings.Contains(d.Warnings[0], `"project"`) {
		t.Fatalf("warnings = %v", d.Warnings)
	}
}

func TestDiscoverRefusesToWrite(t *testing.T) {
	t.Parallel()

	people := global("budgets", "ratelimit", descriptor("Tokens", "c", "", "cost_center"))

	tests := []struct {
		name string
		r    policies
		want string
	}{
		{"missing policy", policies{"ns/a": people}, "does not exist"},
		{"other domain", policies{"ns/a": people, "ns/b": global("other", "ratelimit", descriptor("Tokens", "c", "", "tier"))}, "domain"},
		{"other service", policies{"ns/a": people, "ns/b": global("budgets", "rl2", descriptor("Tokens", "c", "", "tier"))}, "rl2"},
		{"no rate limit", policies{"ns/a": people, "ns/b": map[string]any{}}, "no global rate limit"},
		{"no budget", policies{"ns/a": global("budgets", "ratelimit", descriptor("Requests", "", "", "x")), "ns/b": global("budgets", "ratelimit")}, "no descriptor"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			d, err := Discover(t.Context(), tt.r, []PolicyRef{{"ns", "a"}, {"ns", "b"}}, mapping, "")
			if err != nil {
				t.Fatal(err)
			}

			if d.Writable || !strings.Contains(strings.Join(d.Warnings, "\n"), tt.want) {
				t.Fatalf("Discover() = %+v, want not writable with %q", d, tt.want)
			}
		})
	}
}

func TestDiscoverLeavesOutTwoPersonEntries(t *testing.T) {
	t.Parallel()

	r := policies{"ns/a": global("budgets", "ratelimit",
		descriptor("Tokens", "c", "", "user", "user2"),
		descriptor("Tokens", "c", "", "cost_center"),
	)}

	d, err := Discover(t.Context(), r, []PolicyRef{{"ns", "a"}}, map[string]Mapping{
		"user": {Field: Caller}, "user2": {Field: Caller}, "cost_center": {Field: CostCenter},
	}, "")
	if err != nil {
		t.Fatal(err)
	}

	if len(d.Dimensions) != 1 || d.Dimensions[0].ID() != "cost_center" || d.Dimensions[0].Entries[0].Label != "cost_center" {
		t.Fatalf("dimensions = %+v", d.Dimensions)
	}
}

func TestDiscoverReadsTheValueOfAStringLiteral(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		expression, want string
	}{
		{`"all"`, "all"},
		{`'all'`, "all"},
		{` 'all' `, "all"},
		{`"a\"b"`, `a"b`},
		{`'a\'b'`, ""},
		{`'all`, ""},
		{`"all" + ""`, ""},
		{`jwt.org`, ""},
	} {
		t.Run(tt.expression, func(t *testing.T) {
			t.Parallel()

			d := descriptor("Tokens", "c", "", "org")
			d["entries"] = []any{map[string]any{"name": "org", "expression": tt.expression}}

			found, err := Discover(t.Context(), policies{"ns/a": global("budgets", "ratelimit", d)}, []PolicyRef{{"ns", "a"}}, map[string]Mapping{"org": {Field: Organisation}}, "")
			if err != nil || len(found.Dimensions) != 1 || found.Dimensions[0].Entries[0].Value != tt.want {
				t.Fatalf("Discover() = %+v, %v; want the value %q", found.Dimensions, err, tt.want)
			}
		})
	}
}

func TestDiscoverWarnsWhenThePersonEntryReadsAnotherClaim(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, claim, expression string
		warns                   bool
	}{
		{"default claim, dotted", "", "jwt.sub", false},
		{"default claim, other claim", "", "jwt.oid", true},
		{"oid, dotted", "oid", "jwt.oid", false},
		{"oid, double quoted index", "oid", `jwt["oid"]`, false},
		{"oid, single quoted index", "oid", `jwt['oid']`, false},
		{"oid, inside a call", "oid", `default(jwt.oid, "")`, false},
		{"oid, the subject", "oid", "jwt.sub", true},
		{"oid, a longer name", "oid", "jwt.oidx", true},
		{"oid, a header", "oid", `request.headers["x-oid"]`, true},
		{"dotted path", "ext.person", `jwt["ext"]["person"]`, false},
		{"dotted path, dotted", "ext.person", "jwt.ext.person", false},
		{"dotted path, its parent", "ext.person", "jwt.ext", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			d := descriptor("Tokens", "c", "", "tier", "user")
			d["entries"] = []any{
				map[string]any{"name": "tier", "expression": `"small"`},
				map[string]any{"name": "user", "expression": tt.expression},
			}

			found, err := Discover(t.Context(), policies{"ns/a": global("budgets", "ratelimit", d)}, []PolicyRef{{"ns", "a"}}, mapping, tt.claim)
			if err != nil || len(found.Dimensions) != 1 {
				t.Fatalf("Discover() = %+v, %v", found, err)
			}

			warned := slices.ContainsFunc(found.Warnings, func(w string) bool {
				return strings.Contains(w, `"user" of tier/user in ns/a`) && strings.Contains(w, "people.idClaim")
			})
			if warned != tt.warns || len(found.Warnings) > 1 {
				t.Fatalf("warnings = %q, want a warning on the person entry: %t", found.Warnings, tt.warns)
			}
		})
	}
}
