package retention

import (
	"testing"
	"time"
)

func TestCutoff(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		now      string
		months   int
		expected string
	}{
		{name: "same day", now: "2026-12-15T08:30:15Z", months: 13, expected: "2025-11-15T08:30:15Z"},
		{name: "first of a month", now: "2027-04-01T00:00:00Z", months: 13, expected: "2026-03-01T00:00:00Z"},
		{name: "last day both months have", now: "2027-03-28T12:00:00Z", months: 13, expected: "2026-02-28T12:00:00Z"},
		{name: "March 29 to February", now: "2027-03-29T12:00:00Z", months: 13, expected: "2026-02-28T12:00:00Z"},
		{name: "March 30 to February", now: "2027-03-30T12:00:00Z", months: 13, expected: "2026-02-28T12:00:00Z"},
		{name: "March 31 to February", now: "2027-03-31T23:59:59Z", months: 13, expected: "2026-02-28T23:59:59Z"},
		{name: "March 29 to February of a leap year", now: "2029-03-29T12:00:00Z", months: 13, expected: "2028-02-29T12:00:00Z"},
		{name: "March 31 to February of a leap year", now: "2029-03-31T12:00:00Z", months: 13, expected: "2028-02-29T12:00:00Z"},
		{name: "leap day to a common year", now: "2028-02-29T12:00:00Z", months: 12, expected: "2027-02-28T12:00:00Z"},
		{name: "leap day to a leap year", now: "2028-02-29T12:00:00Z", months: 48, expected: "2024-02-29T12:00:00Z"},
		{name: "May 31 to April", now: "2027-05-31T12:00:00Z", months: 13, expected: "2026-04-30T12:00:00Z"},
		{name: "July 31 to June", now: "2027-07-31T12:00:00Z", months: 1, expected: "2027-06-30T12:00:00Z"},
		{name: "October 31 to September", now: "2027-10-31T12:00:00Z", months: 13, expected: "2026-09-30T12:00:00Z"},
		{name: "December 31 to November", now: "2027-12-31T12:00:00Z", months: 13, expected: "2026-11-30T12:00:00Z"},
		{name: "January 31 to December", now: "2027-01-31T12:00:00Z", months: 1, expected: "2026-12-31T12:00:00Z"},
		{name: "longest retention", now: "2027-03-31T12:00:00Z", months: 1200, expected: "1927-03-31T12:00:00Z"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			now, err := time.Parse(time.RFC3339, tt.now)
			if err != nil {
				t.Fatal(err)
			}

			if got := Cutoff(now, tt.months).Format(time.RFC3339); got != tt.expected {
				t.Errorf("Cutoff(%s, %d) = %s, want %s", tt.now, tt.months, got, tt.expected)
			}
		})
	}
}

func TestCutoff_neverLaterThanAddDate(t *testing.T) {
	t.Parallel()

	start := time.Date(2027, time.January, 1, 12, 0, 0, 0, time.UTC)

	for day := range 4 * 366 {
		now := start.AddDate(0, 0, day)

		for months := 1; months <= 48; months++ {
			got, plain := Cutoff(now, months), now.AddDate(0, -months, 0)
			if got.After(plain) || plain.Sub(got) > 3*24*time.Hour {
				t.Fatalf("Cutoff(%v, %d) = %v, want at most three days before %v", now, months, got, plain)
			}
		}
	}
}
