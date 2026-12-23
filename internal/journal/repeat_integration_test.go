//go:build integration

package journal

import (
	"testing"
	"time"
)

func TestStoreWrite_repeatsAfterADeadlock(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name               string
		deadlocks, written int
		repeats            uint64
	}{
		{"none", 0, 1, 0},
		{"two", 2, 1, 2},
		{"always", 100, 0, writeAttempts - 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			now := time.Now().UTC()
			j, pool := openJournal(t, Retention{EventMonths: 1, DailyMonths: 13}, now)
			m := NewMetrics()
			j.WithMetrics(m)

			for _, sql := range []string{
				`CREATE SEQUENCE attempts`,
				`CREATE TABLE deadlocks AS SELECT 0 AS n`,
				`CREATE FUNCTION deadlock() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
					IF nextval('attempts') <= (SELECT n FROM deadlocks) THEN RAISE EXCEPTION 'deadlock' USING ERRCODE = '40P01'; END IF;
					RETURN NULL;
				END; $$`,
				`CREATE TRIGGER deadlock BEFORE INSERT ON journal_daily FOR EACH STATEMENT EXECUTE FUNCTION deadlock()`,
			} {
				if _, err := pool.Exec(t.Context(), sql); err != nil {
					t.Fatal(err)
				}
			}

			if _, err := pool.Exec(t.Context(), `UPDATE deadlocks SET n = $1`, tt.deadlocks); err != nil {
				t.Fatal(err)
			}

			n, err := j.Write(t.Context(), []Entry{entryAt(now, "r1", "ns", "m", "1")})
			if n != tt.written || (err == nil) != (tt.written == 1) || m.repeated.Load() != tt.repeats {
				t.Errorf("Write() = %d, %v after %d repeats; want %d after %d", n, err, m.repeated.Load(), tt.written, tt.repeats)
			}

			if got := scalar[int64](t, pool, `SELECT coalesce(sum(requests), 0)::bigint FROM journal_daily`); got != int64(tt.written) {
				t.Errorf("%d calls in the daily sums, want %d", got, tt.written)
			}
		})
	}
}
