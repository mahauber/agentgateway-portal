package budgets

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

type answers struct {
	mu    sync.Mutex
	by    map[string]map[string]ratelimit.Answer
	calls int
}

func (a *answers) CheckMany(_ context.Context, addr, domain string, descriptors [][]ratelimit.Entry) ([]ratelimit.Answer, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.calls++

	out := make([]ratelimit.Answer, 0, len(descriptors))

	for _, entries := range descriptors {
		if domain != "budgets" || (len(entries) > 1 && len(entries[len(entries)-1].Value) <= MaxValueLength) {
			panic("unexpected question")
		}

		out = append(out, a.by[addr][entries[0].Value])
	}

	return out, nil
}

func limit(n uint32) *uint32 { return new(n) }

func TestConfirm(t *testing.T) {
	t.Parallel()

	large := amount(tierUser, []string{"large"}, 10000)
	cfg, _ := Render("budgets", dims, nil, []Amount{large})
	none, _ := Render("budgets", dims, nil, nil)
	addrs := []string{"10.0.0.1:8081", "10.0.0.2:8081"}
	month := ratelimit.Answer{Limit: limit(10000), Monthly: true}
	each := func(a, b ratelimit.Answer) map[string]map[string]ratelimit.Answer {
		return map[string]map[string]ratelimit.Answer{addrs[0]: {"large": a}, addrs[1]: {"large": b}}
	}

	tests := []struct {
		name   string
		cfg    *ratelimit.Config
		by     map[string]map[string]ratelimit.Answer
		ok     bool
		msg    string
		detail string
	}{
		{"both agree", cfg, each(month, month), true, "", ""},
		{"one is behind", cfg, each(month, ratelimit.Answer{Limit: limit(5000), Monthly: true}), false, "not yet loaded by 1 of 2", "10.0.0.2:8081 answers 5000 units"},
		{"other unit", cfg, each(ratelimit.Answer{Limit: limit(10000)}, month), false, "1 of 2", "another period"},
		{"not loaded", cfg, each(ratelimit.Answer{}, ratelimit.Answer{}), false, "2 of 2", "answers no limit"},
		{"removed", none, each(ratelimit.Answer{}, ratelimit.Answer{}), true, "", ""},
		{"removal not loaded", none, each(month, ratelimit.Answer{}), false, "1 of 2", "holds no limit"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			found, err := Confirm(t.Context(), &answers{by: tt.by}, addrs, tt.cfg, []Amount{large})
			if err != nil || len(found) != 1 {
				t.Fatalf("Confirm() = %+v, %v", found, err)
			}

			if c := found[0]; c.Confirmed != tt.ok || !strings.Contains(c.Message, tt.msg) || !strings.Contains(c.Detail, tt.detail) {
				t.Fatalf("Confirm() = %+v; want %t, %q, %q", c, tt.ok, tt.msg, tt.detail)
			}
		})
	}
}

func TestConfirmAsksOncePerAddress(t *testing.T) {
	t.Parallel()

	list := []Amount{
		amount(tierUser, []string{"large"}, 10000),
		amount(pot, []string{"CC-1"}, 500),
		amount(pot, []string{"CC-2"}, 700),
	}
	cfg, _ := Render("budgets", dims, nil, list)
	addrs := []string{"10.0.0.1:8081", "10.0.0.2:8081"}
	answer := func(n uint32) ratelimit.Answer { return ratelimit.Answer{Limit: limit(n), Monthly: true} }
	a := &answers{by: map[string]map[string]ratelimit.Answer{
		addrs[0]: {"large": answer(10000), "CC-1": answer(500), "CC-2": answer(700)},
		addrs[1]: {"large": answer(10000), "CC-1": answer(400), "CC-2": answer(700)},
	}}

	found, err := Confirm(t.Context(), a, addrs, cfg, list)
	if err != nil || len(found) != 3 {
		t.Fatalf("Confirm() = %+v, %v", found, err)
	}

	if !found[0].Confirmed || found[1].Confirmed || !strings.Contains(found[1].Detail, "10.0.0.2:8081 answers 400 units") || !found[2].Confirmed {
		t.Fatalf("Confirm() = %+v", found)
	}

	if a.calls != len(addrs) {
		t.Fatalf("%d requests, want one per address", a.calls)
	}
}
