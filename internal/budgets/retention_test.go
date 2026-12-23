package budgets

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

type trimmer struct {
	now    []time.Time
	months int
	done   Trimmed
	err    error
}

func (s *trimmer) Trim(_ context.Context, now time.Time, months int) (Trimmed, error) {
	s.now, s.months = append(s.now, now), months

	return s.done, s.err
}

func TestRetention_RunOnce(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	for name, tt := range map[string]struct {
		trimmer trimmer
		log     string
	}{
		"rows deleted":    {trimmer{done: Trimmed{Audit: 3, Raises: 2, Requests: 1, CarryOvers: 4}}, "level=INFO msg=\"budget rows beyond the retention deleted\" audit=3 requests=1 raises=2 carry_overs=4"},
		"nothing to do":   {trimmer{}, ""},
		"without a store": {trimmer{err: errors.New("no connection")}, "level=ERROR msg=\"budget retention\" error=\"no connection\""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			r := &Retention{Requests: &tt.trimmer, Months: 13, Interval: time.Hour, Now: func() time.Time { return now }, Logger: slog.New(slog.NewTextHandler(&out, nil))}
			r.RunOnce(t.Context())

			if len(tt.trimmer.now) != 1 || !tt.trimmer.now[0].Equal(now) || tt.trimmer.months != 13 {
				t.Errorf("Trim(%v, %d), want once with %v and 13", tt.trimmer.now, tt.trimmer.months, now)
			}

			if _, line, _ := strings.Cut(strings.TrimSpace(out.String()), " "); line != tt.log {
				t.Errorf("log = %q, want %q", line, tt.log)
			}

			if !r.NeedLeaderElection() {
				t.Error("the retention runs on every replica")
			}
		})
	}
}
