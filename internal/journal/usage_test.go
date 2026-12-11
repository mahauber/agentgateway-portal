package journal

import (
	"testing"
	"time"
)

func TestMonthDays(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		month         time.Time
		expectedStart string
		expectedEnd   string
	}{
		{name: "first instant", month: time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC), expectedStart: "2026-11-01", expectedEnd: "2026-12-01"},
		{name: "inside the month", month: time.Date(2026, time.December, 17, 13, 0, 0, 0, time.UTC), expectedStart: "2026-12-01", expectedEnd: "2027-01-01"},
		{name: "east of utc", month: time.Date(2027, time.January, 1, 0, 30, 0, 0, time.FixedZone("CET", 3600)), expectedStart: "2026-12-01", expectedEnd: "2027-01-01"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if start, end := monthDays(tt.month); start != tt.expectedStart || end != tt.expectedEnd {
				t.Errorf("monthDays(%v) = %s, %s; want %s, %s", tt.month, start, end, tt.expectedStart, tt.expectedEnd)
			}
		})
	}
}
