package keys

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
)

func TestEncodeEntry(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		golden string
		meta   Metadata
	}{
		{
			name:   "every field",
			golden: "entry-full.json",
			meta: Metadata{
				Name:               "team-a-batch",
				Models:             []string{"low", "medium"},
				Issued:             time.Date(2026, 12, 11, 10, 0, 0, 123, time.FixedZone("CET", 3600)),
				Expires:            time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC),
				CostCenter:         "CC-1001",
				MonthlyBudgetUnits: 1_500_000,
				RequestsPerMinute:  60,
				TokensPerMinute:    200_000,
			},
		},
		{
			name:   "with tags",
			golden: "entry-tags.json",
			meta: Metadata{
				Name:               "team-search",
				Models:             []string{"low"},
				Issued:             time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC),
				Expires:            time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC),
				CostCenter:         "CC-1001",
				MonthlyBudgetUnits: 1_500_000,
				Tags:               map[string]string{"project": "search", "environment": "prod"},
			},
		},
		{
			name:   "limits unset",
			golden: "entry-minimal.json",
			meta: Metadata{
				Name:               "ci",
				Models:             []string{"*"},
				Issued:             time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC),
				Expires:            time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
				CostCenter:         "CC-2",
				MonthlyBudgetUnits: 1,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := encodeEntry("sha256:"+strings.Repeat("ab", 32), tt.meta)
			if err != nil {
				t.Fatal(err)
			}

			want, err := os.ReadFile(filepath.Join("testdata", tt.golden))
			if err != nil {
				t.Fatal(err)
			}

			if string(got) != strings.TrimSpace(string(want)) {
				t.Errorf("encodeEntry() =\n%s\nwant\n%s", got, want)
			}

			back, err := decodeEntry(got)
			if err != nil || back.Metadata.Name != tt.meta.Name || !back.Metadata.Expires.Equal(tt.meta.Expires) {
				t.Errorf("decodeEntry() = %+v, %v", back, err)
			}
		})
	}
}

func TestService_newSecret(t *testing.T) {
	t.Parallel()

	s := unitService(t, Options{SelectorKey: "example.com/vk", SelectorValue: "yes"})
	meta := Metadata{Name: "team-a", Models: []string{"low"}, Expires: testNow.Add(day), MonthlyBudgetUnits: 5}

	obj, err := s.newSecret("team-a", 3, Hash("vk-x"), meta, map[string]string{
		AnnotationPurpose:   "nightly",
		AnnotationCreatedBy: "admin1",
		AnnotationReason:    "",
	})
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "secret", []any{obj.Namespace, obj.Name, obj.Type, len(obj.Data)}, []any{"keys", "vk-team-a-3", corev1.SecretTypeOpaque, 1})
	expect(t, "labels", obj.Labels, map[string]string{
		"example.com/vk":                     "yes",
		"agentgateway-portal.dev/name":       "team-a",
		"agentgateway-portal.dev/generation": "3",
		"app.kubernetes.io/managed-by":       "agentgateway-portal",
	})
	expect(t, "annotations", obj.Annotations, map[string]string{
		"agentgateway-portal.dev/purpose":    "nightly",
		"agentgateway-portal.dev/created-by": "admin1",
	})

	g, err := parseManaged(obj)
	if err != nil {
		t.Fatal(err)
	}

	expect(t, "parsed", []any{g.number, g.hash, g.meta.Name}, []any{3, Hash("vk-x"), "team-a"})
}

func TestParseManaged(t *testing.T) {
	t.Parallel()

	s := unitService(t, Options{})
	meta := Metadata{Name: "team-a", Models: []string{"low"}, Expires: testNow.Add(day)}

	tests := []struct {
		name   string
		change func(*corev1.Secret)
	}{
		{name: "generation label missing", change: func(o *corev1.Secret) { delete(o.Labels, LabelGeneration) }},
		{name: "generation not in name", change: func(o *corev1.Secret) { o.Labels[LabelGeneration] = "2" }},
		{name: "name label invalid", change: func(o *corev1.Secret) { o.Labels[LabelName] = "Team" }},
		{name: "two entries", change: func(o *corev1.Secret) { o.Data["other"] = []byte("{}") }},
		{name: "entry of another name", change: func(o *corev1.Secret) {
			o.Data = map[string][]byte{"team-a": []byte(`{"keyHash":"sha256:00","metadata":{"name":"other"}}`)}
		}},
		{name: "raw key", change: func(o *corev1.Secret) {
			o.Data = map[string][]byte{"team-a": []byte(`{"key":"vk-x","metadata":{"name":"team-a"}}`)}
		}},
		{name: "not json", change: func(o *corev1.Secret) { o.Data = map[string][]byte{"team-a": []byte("vk-x")} }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			obj, err := s.newSecret("team-a", 1, Hash("vk-x"), meta, nil)
			if err != nil {
				t.Fatal(err)
			}

			tt.change(obj)

			if _, err := parseManaged(obj); err == nil {
				t.Error("parseManaged() accepted a malformed secret")
			}
		})
	}
}

func TestService_foreignKeys(t *testing.T) {
	t.Parallel()

	s := unitService(t, Options{})
	obj := &corev1.Secret{Data: map[string][]byte{
		"b": []byte(`{"key":"vk-raw","metadata":{"name":"legacy","models":["low"],"monthly_budget_units":100000}}`),
		"a": []byte(`not json`),
	}}
	obj.Name = "hand-made"

	got := s.foreignKeys(obj)
	if len(got) != 2 || got[0].Name != "a" || got[1].Name != "legacy" {
		t.Fatalf("foreignKeys() = %+v", got)
	}

	if got[1].Managed || got[1].MonthlyBudget != 100_000 || got[1].Newest().Secret != "hand-made" {
		t.Errorf("foreign key = %+v", got[1])
	}
}
