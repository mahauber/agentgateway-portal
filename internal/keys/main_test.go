package keys

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/identity"
	"github.com/mahauber/agentgateway-portal/internal/kubetest"
	"github.com/mahauber/agentgateway-portal/internal/money"
)

var env *kubetest.Env

const testIssuer = "https://id.example"

var (
	admin1 = identity.Actor{Name: "admin1", Subject: "sub-admin1", Issuer: testIssuer}
	admin2 = identity.Actor{Name: "admin2", Subject: "sub-admin2", Issuer: testIssuer}
)

func TestMain(m *testing.M) {
	e, err := kubetest.Start()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	env = e
	code := m.Run()

	if err := env.Stop(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}

	os.Exit(code)
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.t
}

func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.t = c.t.Add(d)
}

func envService(t *testing.T) (*Service, client.Client, *clock) {
	t.Helper()

	c, ns := env.Client(t)
	clk := &clock{t: testNow}

	s, err := New(c, c, Options{Namespace: ns, MaxMonthlyBudget: 500 * money.PerEuro, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}

	return s, c, clk
}

func createKey(t *testing.T, s *Service, name string) (Key, Value) {
	t.Helper()

	k, v, err := s.Create(t.Context(), admin1, CreateInput{Name: name, Settings: validSettings()})
	if err != nil {
		t.Fatalf("Create(%s): %v", name, err)
	}

	return k, v
}

func revisionsOf(t *testing.T, s *Service, name string) []Revision {
	t.Helper()

	revs, err := s.listRevisions(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}

	return revs
}

func secretsOf(t *testing.T, s *Service, name string) []corev1.Secret {
	t.Helper()

	var list corev1.SecretList
	if err := s.r.List(t.Context(), &list, client.InNamespace(s.opts.Namespace), client.MatchingLabels{LabelName: name}); err != nil {
		t.Fatal(err)
	}

	return list.Items
}

func expect(t *testing.T, what string, got, want any) {
	t.Helper()

	if g, w := fmt.Sprint(got), fmt.Sprint(want); g != w {
		t.Errorf("%s = %s, want %s", what, g, w)
	}
}

func expectError(t *testing.T, what string, err, target error) {
	t.Helper()

	if !errors.Is(err, target) {
		t.Errorf("%s = %v, want %v", what, err, target)
	}
}

func expectInvalid(t *testing.T, what string, err error) {
	t.Helper()

	if _, ok := errors.AsType[*ValidationError](err); !ok {
		t.Errorf("%s = %v, want a ValidationError", what, err)
	}
}

func gen(n int, expires time.Time) string {
	return fmt.Sprintf("%d@%s", n, expires.UTC().Format(time.RFC3339))
}

func generationsOf(k Key) []string {
	out := []string{}
	for _, g := range k.Generations {
		out = append(out, gen(g.Number, g.Expires))
	}

	return out
}
