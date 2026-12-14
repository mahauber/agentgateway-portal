package keys

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mahauber/agentgateway-portal/internal/money"
)

type steps struct {
	client.Client

	calls      int
	at         int
	cancel     context.CancelFunc
	failUpdate string
}

func (c *steps) arm(at int, cancel context.CancelFunc) {
	c.calls, c.at, c.cancel, c.failUpdate = 0, at, cancel, ""
	if at == 0 {
		cancel()
	}
}

func (c *steps) disarm() {
	c.at, c.failUpdate = -1, ""
}

func (c *steps) step(err error) error {
	c.calls++
	if c.calls == c.at {
		c.cancel()
	}

	return err
}

func (c *steps) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	return c.step(c.Client.Get(ctx, key, obj, opts...))
}

func (c *steps) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	return c.step(c.Client.List(ctx, list, opts...))
}

func (c *steps) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	return c.step(c.Client.Create(ctx, obj, opts...))
}

func (c *steps) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if _, ok := obj.(*corev1.Secret); ok && c.failUpdate != "" && obj.GetName() == c.failUpdate {
		c.cancel()

		return c.step(errors.New("injected update failure"))
	}

	return c.step(c.Client.Update(ctx, obj, opts...))
}

func (c *steps) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	return c.step(c.Client.Delete(ctx, obj, opts...))
}

func stepService(t *testing.T) (*Service, *steps, *clock) {
	t.Helper()

	c, ns := env.Client(t)
	st := &steps{Client: c, at: -1}
	clk := &clock{t: testNow}

	s, err := New(st, st, Options{Namespace: ns, MaxMonthlyBudget: 500 * money.PerEuro, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}

	return s, st, clk
}

func works(t *testing.T, s *Service, clk *clock, name string, v Value) bool {
	t.Helper()

	for _, obj := range secretsOf(t, s, name) {
		e, err := decodeEntry(obj.Data[name])
		if err != nil {
			t.Fatal(err)
		}

		if e.KeyHash == Hash(v.Reveal()) && e.Metadata.Expires.After(clk.Now()) {
			return true
		}
	}

	return false
}

type existing struct {
	key     Key
	value   Value
	current Value
}

type writeCase struct {
	name     string
	action   Action
	existing bool
	rotated  bool
	run      func(ctx context.Context, s *Service, name string, old existing) (Value, error)
	done     func(t *testing.T, s *Service, clk *clock, name string, old existing, v Value)
	kept     func(t *testing.T, s *Service, clk *clock, name string, old existing)
}

func costCentreAndKey(t *testing.T, s *Service, clk *clock, name string, old existing, want string) {
	t.Helper()

	k, err := s.reload(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}

	expect(t, name+": cost centre and key", []any{k.CostCenter, works(t, s, clk, name, old.value)}, []any{want, true})
}

func writeCases() []writeCase {
	moved := "CC-2002"

	return []writeCase{
		{
			name:   "create",
			action: ActionCreated,
			run: func(ctx context.Context, s *Service, name string, _ existing) (Value, error) {
				_, v, err := s.Create(ctx, admin1, CreateInput{Name: name, Settings: validSettings()})

				return v, err
			},
			done: func(t *testing.T, s *Service, clk *clock, name string, _ existing, v Value) {
				t.Helper()
				expect(t, name+": returned value works", works(t, s, clk, name, v), true)
			},
			kept: func(t *testing.T, s *Service, _ *clock, name string, _ existing) {
				t.Helper()
				expect(t, name+": secrets", len(secretsOf(t, s, name)), 0)
			},
		},
		{
			name:     "edit",
			action:   ActionUpdated,
			existing: true,
			run: func(ctx context.Context, s *Service, name string, old existing) (Value, error) {
				_, err := s.Edit(ctx, admin1, name, old.key.ResourceVersion, EditInput{CostCenter: &moved, Reason: "move"})

				return Value{}, err
			},
			done: func(t *testing.T, s *Service, clk *clock, name string, old existing, _ Value) {
				t.Helper()
				costCentreAndKey(t, s, clk, name, old, moved)
			},
			kept: func(t *testing.T, s *Service, clk *clock, name string, old existing) {
				t.Helper()
				costCentreAndKey(t, s, clk, name, old, old.key.CostCenter)
			},
		},
		{
			name:     "rotate",
			action:   ActionRotated,
			existing: true,
			run: func(ctx context.Context, s *Service, name string, _ existing) (Value, error) {
				_, v, err := s.Rotate(ctx, admin1, name, RotateInput{Overlap: 0, Reason: "leak"})

				return v, err
			},
			done: func(t *testing.T, s *Service, clk *clock, name string, old existing, v Value) {
				t.Helper()
				expect(t, name+": old key, new key", []any{works(t, s, clk, name, old.value), works(t, s, clk, name, v)}, []any{false, true})
			},
			kept: func(t *testing.T, s *Service, clk *clock, name string, old existing) {
				t.Helper()
				expect(t, name+": secrets, old key", []any{len(secretsOf(t, s, name)), works(t, s, clk, name, old.value)}, []any{1, true})
			},
		},
		{
			name:     "revoke",
			action:   ActionRevoked,
			existing: true,
			run: func(ctx context.Context, s *Service, name string, _ existing) (Value, error) {
				return Value{}, s.Revoke(ctx, admin1, name, RevokeInput{Reason: "leak", ConfirmName: name})
			},
			done: func(t *testing.T, s *Service, _ *clock, name string, _ existing, _ Value) {
				t.Helper()
				expect(t, name+": secrets", len(secretsOf(t, s, name)), 0)
			},
			kept: func(t *testing.T, s *Service, clk *clock, name string, old existing) {
				t.Helper()
				expect(t, name+": old key", works(t, s, clk, name, old.value), true)
			},
		},
		{
			name:     "revoke-previous",
			action:   ActionPreviousRevoked,
			existing: true,
			rotated:  true,
			run: func(ctx context.Context, s *Service, name string, old existing) (Value, error) {
				_, err := s.RevokePrevious(ctx, admin1, name, old.key.ResourceVersion, RevokePreviousInput{Reason: "leak"})

				return Value{}, err
			},
			done: func(t *testing.T, s *Service, clk *clock, name string, old existing, _ Value) {
				t.Helper()
				expect(t, name+": old key, current key", []any{works(t, s, clk, name, old.value), works(t, s, clk, name, old.current)}, []any{false, true})
			},
			kept: func(t *testing.T, s *Service, clk *clock, name string, old existing) {
				t.Helper()
				expect(t, name+": old key, current key", []any{works(t, s, clk, name, old.value), works(t, s, clk, name, old.current)}, []any{true, true})
			},
		},
	}
}

func (tt writeCase) prepare(t *testing.T, s *Service, name string) existing {
	t.Helper()

	if !tt.existing {
		return existing{}
	}

	k, v := createKey(t, s, name)
	if !tt.rotated {
		return existing{key: k, value: v}
	}

	k, current, err := s.Rotate(t.Context(), admin1, name, RotateInput{Overlap: 7 * day, Reason: "routine"})
	if err != nil {
		t.Fatal(err)
	}

	return existing{key: k, value: v, current: current}
}

func (tt writeCase) cancelAfter(t *testing.T, s *Service, st *steps, clk *clock, at int) string {
	t.Helper()

	name := fmt.Sprintf("%s-%d", tt.name, at)
	old := tt.prepare(t, s, name)
	before := len(revisionsOf(t, s, name))

	ctx, cancel := context.WithCancel(t.Context())
	st.arm(at, cancel)

	v, err := tt.run(ctx, s, name, old)

	st.disarm()
	cancel()

	revs := revisionsOf(t, s, name)
	for _, r := range revs {
		if r.Result == ResultPending {
			t.Errorf("%s: revision %d stayed pending", name, r.Number)
		}
	}

	switch {
	case err == nil:
		last := revs[len(revs)-1]
		expect(t, name+": last revision", []any{last.Action, last.Result}, []any{tt.action, ResultDone})
		tt.done(t, s, clk, name, old, v)

		return "done"
	case errors.Is(err, context.Canceled):
		expect(t, name+": revisions after a cancelled request", len(revs), before)
		tt.kept(t, s, clk, name, old)

		return "cancelled"
	default:
		t.Errorf("%s: %v, want nil or context.Canceled", name, err)

		return "failed"
	}
}

func TestService_writesOutliveTheRequest(t *testing.T) {
	t.Parallel()

	for _, tt := range writeCases() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s, st, clk := stepService(t)
			base := tt.name + "-base"
			old := tt.prepare(t, s, base)

			st.arm(-1, nil)

			if _, err := tt.run(t.Context(), s, base, old); err != nil {
				t.Fatal(err)
			}

			calls := st.calls
			st.disarm()

			outcomes := map[string]int{}
			for at := 0; at <= calls; at++ {
				outcomes[tt.cancelAfter(t, s, st, clk, at)]++
			}

			if outcomes["done"] == 0 || outcomes["cancelled"] == 0 || len(outcomes) != 2 {
				t.Errorf("outcomes = %v; want done and cancelled only", outcomes)
			}
		})
	}
}

func TestService_Rotate_undo(t *testing.T) {
	t.Parallel()

	for _, failing := range []int{1, 2, 3} {
		t.Run(fmt.Sprintf("generation %d fails", failing), func(t *testing.T) {
			t.Parallel()

			s, st, clk := stepService(t)
			name := fmt.Sprintf("undo-%d", failing)
			_, v1 := createKey(t, s, name)
			values := []Value{v1}

			for _, overlap := range []time.Duration{7 * day, 14 * day} {
				_, v, err := s.Rotate(t.Context(), admin1, name, RotateInput{Overlap: overlap, Reason: "planned"})
				if err != nil {
					t.Fatal(err)
				}

				values = append(values, v)
			}

			before, err := s.reload(t.Context(), name)
			if err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			st.arm(-1, cancel)
			st.failUpdate = fmt.Sprintf("vk-%s-%d", name, failing)

			_, v, err := s.Rotate(ctx, admin1, name, RotateInput{Overlap: 0, Reason: "leak"})

			st.disarm()

			if err == nil || errors.Is(err, context.Canceled) {
				t.Fatalf("Rotate = %v, want the injected failure", err)
			}

			after, err := s.reload(t.Context(), name)
			if err != nil {
				t.Fatal(err)
			}

			expect(t, "value", v.Reveal(), "")
			expect(t, "generations", generationsOf(after), generationsOf(before))

			for i, old := range values {
				expect(t, fmt.Sprintf("generation %d works", i+1), works(t, s, clk, name, old), true)
			}

			revs := revisionsOf(t, s, name)
			for _, r := range revs {
				if r.Result == ResultPending {
					t.Errorf("revision %d stayed pending", r.Number)
				}
			}

			last := revs[len(revs)-1]
			expect(t, "last revision", []any{last.Action, last.Result, strings.Contains(last.Message, "injected update failure")}, []any{ActionRotated, ResultFailed, true})
		})
	}
}
