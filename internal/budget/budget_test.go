package budget

import (
	"testing"

	"github.com/mahauber/agentgateway-portal/internal/money"
)

func TestParseModes(t *testing.T) {
	t.Parallel()

	got, err := ParseModes([]string{"hard", "throttle"})
	if err != nil || len(got) != 2 || got[0] != Hard || got[1] != Throttle {
		t.Fatalf("ParseModes = %v, %v", got, err)
	}

	for _, bad := range [][]string{nil, {"hard", "hard"}, {"loose"}, {""}} {
		if _, err := ParseModes(bad); err == nil {
			t.Errorf("ParseModes(%q) accepted", bad)
		}
	}
}

func TestParseThresholds(t *testing.T) {
	t.Parallel()

	if got, err := ParseThresholds([]int{80, 100}); err != nil || len(got) != 2 {
		t.Fatalf("ParseThresholds = %v, %v", got, err)
	}

	if got, err := ParseThresholds(nil); err != nil || len(got) != 0 {
		t.Fatalf("ParseThresholds(nil) = %v, %v", got, err)
	}

	for _, bad := range [][]int{{100, 80}, {80, 80}, {0}, {1001}} {
		if _, err := ParseThresholds(bad); err == nil {
			t.Errorf("ParseThresholds(%v) accepted", bad)
		}
	}
}

func TestThresholdsReached(t *testing.T) {
	t.Parallel()

	th := Thresholds{80, 100}
	limit := money.Units(1000)

	for _, tc := range []struct {
		spend money.Units
		limit money.Units
		want  int
	}{
		{0, limit, 0},
		{799, limit, 0},
		{800, limit, 80},
		{999, limit, 80},
		{1000, limit, 100},
		{5000, limit, 100},
		{5000, 0, 0},
	} {
		if got := th.Reached(tc.spend, tc.limit); got != tc.want {
			t.Errorf("Reached(%d, %d) = %d, want %d", tc.spend, tc.limit, got, tc.want)
		}
	}

	if got := Thresholds(nil).Reached(5000, limit); got != 0 {
		t.Errorf("no thresholds reached %d", got)
	}
}
