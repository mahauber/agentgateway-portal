package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type result struct {
	group    string
	name     string
	rows     int64
	runs     []time.Duration
	timedOut bool
	limit    time.Duration
	comment  string
}

func (r result) quantile(q float64) time.Duration {
	if len(r.runs) == 0 {
		return 0
	}

	s := slices.Clone(r.runs)
	slices.Sort(s)

	i := int(q*float64(len(s))+0.999999) - 1

	return s[max(0, min(i, len(s)-1))]
}

func (r result) over() bool {
	return r.limit > 0 && (r.timedOut || r.quantile(0.95) > r.limit)
}

type timing struct {
	runs     []time.Duration
	rows     int64
	timedOut bool
}

func timedOut(err error) bool {
	var pgErr *pgconn.PgError

	return errors.As(err, &pgErr) && pgErr.Code == "57014"
}

// timed runs f up to runs times. It stops after the first run that takes longer than slow, and
// after a run that the statement timeout cancelled, which counts as taking timeout.
func timed(ctx context.Context, runs int, slow, timeout time.Duration, f func(context.Context) (int64, error)) (timing, error) {
	var t timing

	for range runs {
		began := time.Now()

		n, err := f(ctx)
		if timedOut(err) {
			t.runs = append(t.runs, timeout)
			t.timedOut = true

			return t, nil
		}

		if err != nil {
			return t, err
		}

		took := time.Since(began)
		t.runs = append(t.runs, took)
		t.rows = n

		if slow > 0 && took > slow {
			break
		}
	}

	return t, nil
}

type chart struct {
	name string
	sql  string
}

// loadCharts reads the chart queries of dir, one file per query, and fills in the month before
// today and a cost centre.
func loadCharts(dir string, today time.Time, costCentre string) ([]chart, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil {
		return nil, err
	}

	monthStart := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	replacer := strings.NewReplacer(
		"{{month}}", monthStart.AddDate(0, -1, 0).Format(time.DateOnly),
		"{{next_month}}", monthStart.Format(time.DateOnly),
		"{{cost_centre}}", costCentre,
	)

	var out []chart

	for _, f := range files {
		body, err := os.ReadFile(filepath.Clean(f))
		if err != nil {
			return nil, err
		}

		out = append(out, chart{name: strings.TrimSuffix(filepath.Base(f), ".sql"), sql: replacer.Replace(string(body))})
	}

	return out, nil
}

func queryRows(ctx context.Context, pool *pgxpool.Pool, sql string) (int64, error) {
	rows, err := pool.Query(ctx, sql)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var n int64
	for rows.Next() {
		n++
	}

	return n, rows.Err()
}

func explain(ctx context.Context, pool *pgxpool.Pool, dir, name, sql string, args ...any) error {
	if dir == "" {
		return nil
	}

	rows, err := pool.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+sql, args...)
	if err != nil {
		return fmt.Errorf("explain %s: %w", name, err)
	}
	defer rows.Close()

	var b strings.Builder

	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return err
		}

		b.WriteString(line + "\n")
	}

	if err := rows.Err(); timedOut(err) {
		b.WriteString("cancelled by statement_timeout\n")
	} else if err != nil {
		return fmt.Errorf("explain %s: %w", name, err)
	}

	return os.WriteFile(filepath.Join(dir, name+".txt"), []byte(b.String()), 0o600)
}

type countingWriter struct {
	bytes, lines int64
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.bytes += int64(len(p))
	w.lines += int64(strings.Count(string(p), "\n"))

	return len(p), nil
}

var _ io.Writer = (*countingWriter)(nil)
