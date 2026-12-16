package budgets

import (
	"context"
	"strings"
	"testing"

	"github.com/mahauber/agentgateway-portal/internal/ratelimit"
)

type answers map[string]ratelimit.Answer

func (a answers) Check(_ context.Context, addr, domain string, entries []ratelimit.Entry) (ratelimit.Answer, error) {
	if domain != "budgets" || len(entries) != 2 || entries[0].Value != "large" || len(entries[1].Value) <= MaxValueLength {
		panic("unexpected question")
	}

	return a[addr], nil
}

func limit(n uint32) *uint32 { return new(n) }

func TestConfirm(t *testing.T) {
	t.Parallel()

	large := amount(tierUser, []string{"large"}, 10000)
	cfg, _ := Render("budgets", dims, nil, []Amount{large})
	none, _ := Render("budgets", dims, nil, nil)
	addrs := []string{"10.0.0.1:8081", "10.0.0.2:8081"}
	month := ratelimit.Answer{Limit: limit(10000), Monthly: true}

	tests := []struct {
		name   string
		cfg    *ratelimit.Config
		a      answers
		ok     bool
		msg    string
		detail string
	}{
		{"both agree", cfg, answers{addrs[0]: month, addrs[1]: month}, true, "", ""},
		{"one is behind", cfg, answers{addrs[0]: month, addrs[1]: {Limit: limit(5000), Monthly: true}}, false, "not yet loaded by 1 of 2", "10.0.0.2:8081 answers 5000 units"},
		{"other unit", cfg, answers{addrs[0]: {Limit: limit(10000)}, addrs[1]: month}, false, "1 of 2", "another period"},
		{"not loaded", cfg, answers{addrs[0]: {}, addrs[1]: {}}, false, "2 of 2", "answers no limit"},
		{"removed", none, answers{addrs[0]: {}, addrs[1]: {}}, true, "", ""},
		{"removal not loaded", none, answers{addrs[0]: month, addrs[1]: {}}, false, "1 of 2", "holds no limit"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c, err := Confirm(t.Context(), tt.a, addrs, tt.cfg, large)
			if err != nil || c.Confirmed != tt.ok || !strings.Contains(c.Message, tt.msg) || !strings.Contains(c.Detail, tt.detail) {
				t.Fatalf("Confirm() = %+v, %v; want %t, %q, %q", c, err, tt.ok, tt.msg, tt.detail)
			}
		})
	}
}
