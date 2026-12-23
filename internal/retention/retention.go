// Package retention holds how a retention in months counts back from a time.
package retention

import "time"

// Cutoff returns the time months before now: the same day and time of the earlier month, or that
// month's last day when it is shorter.
func Cutoff(now time.Time, months int) time.Time {
	year, month, day := now.Date()
	last := time.Date(year, month-time.Month(months)+1, 0, 0, 0, 0, 0, time.UTC).Day()

	return now.AddDate(0, -months, min(day, last)-day)
}
