package journal

import (
	"testing"
	"time"
)

func TestStoreRank_unknownOrder(t *testing.T) {
	t.Parallel()

	nov := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name  string
		order Measure
	}{
		{name: "another column", order: "last_call"},
		{name: "upper case", order: "COST"},
		{name: "an expression", order: "cost DESC, (SELECT 1)"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			j := New(nil, Retention{})
			if _, err := j.Rank(t.Context(), RankQuery{By: ByModel, From: nov, To: nov, Order: tt.order}); err == nil {
				t.Errorf("Rank ordered by %q succeeded", tt.order)
			}
		})
	}
}
