package budgets

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mahauber/agentgateway-portal/internal/money"
)

type creditReader struct {
	units map[string]int64
	err   error
	month string
}

func (c *creditReader) KeyCredits(_ context.Context, _, month string) (map[string]int64, error) {
	c.month = month

	return c.units, c.err
}

func TestKeyCreditsOf(t *testing.T) {
	t.Parallel()

	r := &creditReader{units: map[string]int64{"ci": 250_000}}

	got, err := KeyCreditsOf(t.Context(), r, "default", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), 100_000)
	if err != nil || got["ci"] != 2*money.PerUnit+money.PerUnit/2 || r.month != "2026-12" {
		t.Fatalf("KeyCreditsOf() = %v, %v (month %s)", got, err, r.month)
	}

	if got, err := KeyCreditsOf(t.Context(), nil, "default", time.Now(), 100_000); err != nil || len(got) != 0 {
		t.Fatalf("KeyCreditsOf(nil) = %v, %v", got, err)
	}

	if got, err := KeyCreditsOf(t.Context(), &creditReader{err: errors.New("down")}, "default", time.Now(), 100_000); err == nil || len(got) != 0 {
		t.Fatalf("KeyCreditsOf(failing) = %v, %v", got, err)
	}
}

func TestEffective(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name                  string
		spend, credited, want money.Units
	}{
		{name: "no credit", spend: 500, want: 500},
		{name: "part credited", spend: 500, credited: 200, want: 300},
		{name: "more credited than spent", spend: 500, credited: 900, want: 0},
	} {
		if got := Effective(tt.spend, tt.credited); got != tt.want {
			t.Errorf("%s: Effective() = %d, want %d", tt.name, got, tt.want)
		}
	}
}
