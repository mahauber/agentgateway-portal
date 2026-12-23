package journal

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mahauber/agentgateway-portal/internal/retention"
)

const (
	maintenanceLock  int64 = 0x706f7274616c02
	monthsAhead            = 2
	maintenanceEvery       = time.Hour
)

var partitionName = regexp.MustCompile(`^journal_event_(\d{4})_(\d{2})$`)

// Maintenance reports what one maintenance run changed.
type Maintenance struct {
	Created     []string
	Dropped     []string
	DeletedDays int64
}

// LockMaintenance keeps Maintain and others that take this lock out until tx ends. Take it before
// any other lock of tx.
func LockMaintenance(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", maintenanceLock); err != nil {
		return fmt.Errorf("lock: %w", err)
	}

	return nil
}

// Maintain creates the monthly partitions from the previous month to monthsAhead months after
// the month of now, drops the partitions and deletes the daily sums that retention no longer
// keeps, all in one transaction under an advisory lock that makes concurrent runs wait.
func (s *Store) Maintain(ctx context.Context, now time.Time) (Maintenance, error) {
	var done Maintenance

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := LockMaintenance(ctx, tx); err != nil {
			return err
		}

		existing, err := partitions(ctx, tx)
		if err != nil {
			return err
		}

		current := monthOf(now)

		for m := current - 1; m <= current+monthsAhead; m++ {
			if _, ok := existing[m]; ok {
				continue
			}

			if err := createPartition(ctx, tx, m); err != nil {
				return err
			}

			done.Created = append(done.Created, m.partition())
		}

		for m := range existing {
			if m >= monthOf(s.retention.EventsKeptFrom(now)) {
				continue
			}

			if _, err := tx.Exec(ctx, "DROP TABLE "+pgx.Identifier{m.partition()}.Sanitize()); err != nil {
				return fmt.Errorf("drop %s: %w", m.partition(), err)
			}

			done.Dropped = append(done.Dropped, m.partition())
		}

		cutoff := retention.Cutoff(now.UTC(), s.retention.DailyMonths)

		tag, err := tx.Exec(ctx, "DELETE FROM journal_daily WHERE day < $1::date", cutoff.Format(time.DateOnly))
		if err != nil {
			return fmt.Errorf("delete daily sums: %w", err)
		}

		done.DeletedDays = tag.RowsAffected()

		return nil
	})
	if err != nil {
		return Maintenance{}, fmt.Errorf("journal: maintain: %w", err)
	}

	return done, nil
}

// EventsKeptFrom returns the start of the oldest month whose single calls Maintain keeps at now:
// EventMonths months before the month of now in UTC. Older months are dropped by the next run.
func (r Retention) EventsKeptFrom(now time.Time) time.Time {
	return (monthOf(now) - month(r.EventMonths)).start()
}

// TrimTiers deletes the budget tiers of callers in months before the one of now, which nothing reads.
func (s *Store) TrimTiers(ctx context.Context, now time.Time) error {
	if _, err := s.pool.Exec(ctx, "DELETE FROM journal_tier WHERE month < $1::date", monthOf(now).start().Format(time.DateOnly)); err != nil {
		return fmt.Errorf("journal: delete tiers of past months: %w", err)
	}

	return nil
}

// KeepMaintained runs Maintain and TrimTiers every hour until ctx is cancelled and logs what each run
// of Maintain changed.
func (s *Store) KeepMaintained(ctx context.Context, log *slog.Logger) {
	ticker := time.NewTicker(maintenanceEvery)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := s.TrimTiers(ctx, now); err != nil {
				log.Error("maintenance failed", "error", err)
			}

			done, err := s.Maintain(ctx, now)
			if err != nil {
				log.Error("maintenance failed", "error", err)

				continue
			}

			done.log(log)
		}
	}
}

func (m Maintenance) log(log *slog.Logger) {
	if len(m.Created) > 0 || len(m.Dropped) > 0 || m.DeletedDays > 0 {
		log.Info("maintenance", "created", m.Created, "dropped", m.Dropped, "deleted_daily_rows", m.DeletedDays)
	}
}

type month int

func monthOf(t time.Time) month {
	t = t.UTC()

	return month(t.Year()*12 + int(t.Month()) - 1)
}

func (m month) start() time.Time {
	return time.Date(int(m)/12, time.Month(int(m)%12+1), 1, 0, 0, 0, 0, time.UTC)
}

func (m month) partition() string {
	return fmt.Sprintf("journal_event_%04d_%02d", int(m)/12, int(m)%12+1)
}

func partitions(ctx context.Context, tx pgx.Tx) (map[month]struct{}, error) {
	rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = 'journal_event'::regclass`)
	if err != nil {
		return nil, fmt.Errorf("list partitions: %w", err)
	}

	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("list partitions: %w", err)
	}

	found := make(map[month]struct{}, len(names))

	for _, name := range names {
		p := partitionName.FindStringSubmatch(name)
		if p == nil {
			continue
		}

		year, _ := strconv.Atoi(p[1])
		mon, _ := strconv.Atoi(p[2])
		found[month(year*12+mon-1)] = struct{}{}
	}

	return found, nil
}

func createPartition(ctx context.Context, tx pgx.Tx, m month) error {
	ddl := fmt.Sprintf("CREATE TABLE %s PARTITION OF journal_event FOR VALUES FROM ('%s') TO ('%s')",
		pgx.Identifier{m.partition()}.Sanitize(),
		m.start().Format(time.RFC3339),
		(m + 1).start().Format(time.RFC3339),
	)

	if _, err := tx.Exec(ctx, ddl); err != nil {
		return fmt.Errorf("create %s: %w", m.partition(), err)
	}

	return nil
}
