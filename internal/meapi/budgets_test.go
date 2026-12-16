package meapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/journal"
)

type tierCluster struct {
	client.Reader

	rendered string
}

func (c tierCluster) Get(_ context.Context, _ client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	if cm, ok := obj.(*corev1.ConfigMap); ok {
		cm.Data = map[string]string{budgets.ConfigFile: c.rendered}

		return nil
	}

	if u, ok := obj.(*unstructured.Unstructured); ok {
		u.Object = map[string]any{"spec": map[string]any{"traffic": map[string]any{"rateLimit": map[string]any{"global": map[string]any{
			"backendRef": map[string]any{"name": "ratelimit", "port": int64(8081)}, "domain": "budgets",
			"descriptors": []any{map[string]any{"unit": "Tokens", "cost": "c", "entries": []any{
				map[string]any{"name": "tier", "expression": "t"}, map[string]any{"name": "user", "expression": "jwt.sub"},
			}}},
		}}}}}
	}

	return nil
}

type tierJournal struct{ asked []string }

func (j *tierJournal) CallerFacts(_ context.Context, _ string, _ time.Time, callers []string) (map[string]journal.CallerFacts, error) {
	j.asked = append(j.asked, callers...)

	return map[string]journal.CallerFacts{callers[0]: {Tier: "small"}}, nil
}

func (*tierJournal) BudgetSpend(_ context.Context, _ string, _ time.Time, f []journal.SpendFilter) ([]journal.Spend, error) {
	return make([]journal.Spend, len(f)), nil
}

func TestUsage_ownBudgets(t *testing.T) {
	t.Parallel()

	rendered := `{"domain":"budgets","descriptors":[{"key":"tier","value":"small","descriptors":[{"key":"user","rate_limit":{"unit":"month","requests_per_unit":2000000}}]}]}`
	c := tierCluster{rendered: rendered}
	tj := &tierJournal{}
	u := budgets.NewUsage(budgets.Settings{
		Gateway: "default", Policies: []budgets.PolicyRef{{Namespace: "ns", Name: "p"}}, UnitsPerEuro: 100_000,
		Entries: map[string]budgets.Mapping{"tier": {Field: budgets.Tier, Label: "Tier"}, "user": {Field: budgets.Caller}},
	}, c, c, tj).WithClock(func() time.Time { return now })

	a := New(&fakeJournal{}, nil, []*budgets.Usage{u}, slog.New(slog.DiscardHandler))
	a.now = func() time.Time { return now }

	mux := http.NewServeMux()
	a.Register(mux)

	w := get(t, mux, "/api/v1/me/usage?gateway=other&caller=sub-admin1", &employee1)

	var body struct {
		Budgets []struct {
			Dimension string `json:"dimension"`
			Amount    string `json:"amount"`
			Entries   []struct{ Label, Value string }
		} `json:"budgets"`
	}

	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%d %s: %v", w.Code, w.Body, err)
	}

	if len(body.Budgets) != 1 || body.Budgets[0].Amount != "20.00" || body.Budgets[0].Entries[0].Value != "small" {
		t.Fatalf("budgets = %+v", body.Budgets)
	}

	if len(tj.asked) != 1 || tj.asked[0] != employee1.Subject {
		t.Fatalf("asked for %v, want only the signed-in person", tj.asked)
	}
}
