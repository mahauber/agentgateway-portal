package journal

import (
	"testing"
	"time"
)

func TestMonthOf(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		at                time.Time
		expectedPartition string
		expectedStart     time.Time
	}{
		{name: "november", at: testNow, expectedPartition: "journal_event_2026_11", expectedStart: time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)},
		{name: "december", at: time.Date(2026, time.December, 31, 23, 59, 0, 0, time.UTC), expectedPartition: "journal_event_2026_12", expectedStart: time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)},
		{name: "january", at: time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC), expectedPartition: "journal_event_2027_01", expectedStart: time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)},
		{name: "local time east of utc", at: time.Date(2027, time.January, 1, 0, 30, 0, 0, time.FixedZone("CET", 3600)), expectedPartition: "journal_event_2026_12", expectedStart: time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			m := monthOf(tt.at)
			if m.partition() != tt.expectedPartition || !m.start().Equal(tt.expectedStart) {
				t.Errorf("monthOf(%v) = %s from %v, want %s from %v", tt.at, m.partition(), m.start(), tt.expectedPartition, tt.expectedStart)
			}

			if next := (m + 1).start(); !next.Equal(tt.expectedStart.AddDate(0, 1, 0)) {
				t.Errorf("next month starts %v, want %v", next, tt.expectedStart.AddDate(0, 1, 0))
			}
		})
	}
}
