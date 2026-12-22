package meapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/budgets"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

const rendered = `{"domain":"budgets","descriptors":[{"key":"tier","value":"small","descriptors":[{"key":"user","rate_limit":{"unit":"month","requests_per_unit":2000000}}]},` +
	`{"key":"tier","value":"large","descriptors":[{"key":"user","rate_limit":{"unit":"month","requests_per_unit":9000000}}]}]}`

type tierCluster struct {
	client.Reader
}

func (tierCluster) Get(_ context.Context, _ client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	if cm, ok := obj.(*corev1.ConfigMap); ok {
		cm.Data = map[string]string{budgets.ConfigFile: rendered}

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

type noFacts struct{}

func (noFacts) CallerFacts(context.Context, string, time.Time, []string) (map[string]journal.CallerFacts, error) {
	return map[string]journal.CallerFacts{}, nil
}

func (noFacts) MonthCostCenters(context.Context, string, time.Time) ([]string, error) {
	return nil, nil
}

func (noFacts) MonthModels(context.Context, string, time.Time) ([]string, error) {
	return nil, nil
}

type rateLimitService struct {
	mu    sync.Mutex
	cfg   *ratelimit.Config
	used  map[string]uint32
	down  bool
	asked []string
}

func (s *rateLimitService) Addresses(context.Context) ([]string, error) {
	return []string{"10.0.0.1:8081"}, nil
}

func (s *rateLimitService) Check(_ context.Context, _, _ string, entries []ratelimit.Entry) (ratelimit.Answer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.down {
		return ratelimit.Answer{}, errors.New("connection refused")
	}

	s.asked = append(s.asked, entries[1].Value)

	limit, ok := s.cfg.Lookup(entries)
	if !ok {
		return ratelimit.Answer{}, nil
	}

	used := s.used[entries[0].Value+"/"+entries[1].Value]

	return ratelimit.Answer{Limit: &limit, Monthly: true, Remaining: limit - min(used, limit)}, nil
}

func (s *rateLimitService) CheckMany(ctx context.Context, addr, domain string, descriptors [][]ratelimit.Entry) ([]ratelimit.Answer, error) {
	out := make([]ratelimit.Answer, 0, len(descriptors))

	for _, d := range descriptors {
		a, err := s.Check(ctx, addr, domain, d)
		if err != nil {
			return nil, err
		}

		out = append(out, a)
	}

	return out, nil
}

type ownUsage struct {
	Budgets []struct {
		Dimension string `json:"dimension"`
		Amount    string `json:"amount"`
		Used      string `json:"used"`
		Entries   []struct{ Label, Value string }
	} `json:"budgets"`
	BudgetsUnavailable bool `json:"budgets_unavailable"`
}

func ownBudgets(t *testing.T, service *rateLimitService) (ownUsage, int) {
	t.Helper()

	cfg, err := ratelimit.Parse([]byte(rendered))
	if err != nil {
		t.Fatal(err)
	}

	service.cfg = cfg

	u := budgets.NewUsage(budgets.Settings{
		Gateway: "default", Policies: []budgets.PolicyRef{{Namespace: "ns", Name: "p"}}, UnitsPerCurrencyUnit: 100_000,
		Entries: map[string]budgets.Mapping{"tier": {Field: budgets.Tier, Label: "Tier"}, "user": {Field: budgets.Caller}},
	}, tierCluster{}, tierCluster{}, noFacts{}, service).WithClock(func() time.Time { return now })

	a := New(&fakeJournal{}, nil, []*budgets.Usage{u}, slog.New(slog.DiscardHandler))
	a.now = func() time.Time { return now }

	mux := http.NewServeMux()
	a.Register(mux)

	w := get(t, mux, "/api/v1/me/usage?gateway=other&caller=sub-admin1", &employee1)

	var body ownUsage
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("%d %s: %v", w.Code, w.Body, err)
	}

	return body, w.Code
}

func TestUsage_ownBudgets(t *testing.T) {
	t.Parallel()

	service := &rateLimitService{used: map[string]uint32{"small/" + employee1.Person: 500_000, "small/" + employee1.Subject: 900_000}}

	body, code := ownBudgets(t, service)
	if code != http.StatusOK || body.BudgetsUnavailable {
		t.Fatalf("%d %+v", code, body)
	}

	if len(body.Budgets) != 1 || body.Budgets[0].Amount != "20.00" || body.Budgets[0].Used != "5.00" || body.Budgets[0].Entries[0].Value != "small" {
		t.Fatalf("budgets = %+v", body.Budgets)
	}

	for _, subject := range service.asked {
		if subject != employee1.Person {
			t.Fatalf("asked for %v, want only the signed-in person", service.asked)
		}
	}
}

func TestUsage_ownBudgetsWithTheServiceDown(t *testing.T) {
	t.Parallel()

	body, code := ownBudgets(t, &rateLimitService{down: true})
	if code != http.StatusOK || !body.BudgetsUnavailable || len(body.Budgets) != 0 {
		t.Fatalf("%d %+v", code, body)
	}
}
