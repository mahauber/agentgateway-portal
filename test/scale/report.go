package main

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type writePhase struct {
	name string
	load writeLoad
}

type relation struct {
	name, kind string
	rows       int64
	bytes      int64
}

type check struct {
	name       string
	mismatches int64
}

type report struct {
	config          config
	server          string
	settings        string
	generated       time.Duration
	migrated        time.Duration
	laterMigrations string
	results         []result
	writes          []writePhase
	relations       []relation
	checks          []check
}

const sizesSQL = `
WITH tables AS (
    SELECT c.oid, c.relname
    FROM pg_class c
    JOIN pg_namespace s ON s.oid = c.relnamespace AND s.nspname = current_schema()
    WHERE c.relkind IN ('r', 'p', 'm') AND NOT c.relispartition AND c.relname NOT LIKE 'scale\_%'
        AND c.relname <> 'schema_migration'
), parts AS (
    SELECT t.relname, coalesce(i.inhrelid, t.oid) AS oid
    FROM tables t LEFT JOIN pg_inherits i ON i.inhparent = t.oid
)
SELECT p.relname, 'table', sum(greatest(c.reltuples, 0))::bigint, sum(pg_total_relation_size(p.oid))::bigint
FROM parts p JOIN pg_class c ON c.oid = p.oid
GROUP BY p.relname
UNION ALL
SELECT ix.relname, 'index', 0, sum(pg_relation_size(ci.oid))::bigint
FROM parts p
JOIN pg_index x ON x.indrelid = p.oid
JOIN pg_class ci ON ci.oid = x.indexrelid
JOIN pg_class ix ON ix.oid = coalesce((SELECT inhparent FROM pg_inherits WHERE inhrelid = ci.oid), ci.oid)
GROUP BY ix.relname
ORDER BY 2 DESC, 1`

func (r *report) measureSizes(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := pool.Exec(ctx, "ANALYZE"); err != nil {
		return err
	}

	rows, err := pool.Query(ctx, sizesSQL)
	if err != nil {
		return fmt.Errorf("sizes: %w", err)
	}

	r.relations, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (relation, error) {
		var rel relation

		return rel, row.Scan(&rel.name, &rel.kind, &rel.rows, &rel.bytes)
	})
	if err != nil {
		return fmt.Errorf("sizes: %w", err)
	}

	return pool.QueryRow(ctx, `SELECT string_agg(name || '=' || setting || coalesce(unit, ''), ', ' ORDER BY name)
		FROM pg_settings WHERE name IN ('shared_buffers', 'work_mem', 'effective_cache_size', 'maintenance_work_mem',
			'max_parallel_workers_per_gather', 'random_page_cost', 'jit')`).Scan(&r.settings)
}

func (r *report) failed() []string {
	var out []string

	for _, res := range r.results {
		if res.over() {
			out = append(out, fmt.Sprintf("%s %s: p95 %s over %s", res.group, res.name, ms(res.quantile(0.95)), ms(res.limit)))
		}
	}

	for _, c := range r.checks {
		if c.mismatches > 0 {
			out = append(out, fmt.Sprintf("check %s: %d mismatches", c.name, c.mismatches))
		}
	}

	return out
}

func ms(d time.Duration) string {
	switch {
	case d >= 10*time.Second:
		return fmt.Sprintf("%.0f s", d.Seconds())
	case d >= time.Second:
		return fmt.Sprintf("%.1f s", d.Seconds())
	default:
		return fmt.Sprintf("%.1f ms", float64(d.Microseconds())/1000)
	}
}

func mib(b int64) string {
	if b >= 1<<30 {
		return fmt.Sprintf("%.2f GiB", float64(b)/(1<<30))
	}

	return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20))
}

func (r *report) markdown() string {
	var b strings.Builder

	c := r.config
	fmt.Fprintf(&b, "# Load test\n\n- %s\n- %s\n", r.server, r.settings)
	fmt.Fprintf(&b, "- %d people (%d a day), %d cost centres, %d keys, %d machines, %d agents; %d months before %s\n",
		c.people, c.active, c.costCentres, c.keys, c.machines, c.agents, c.months, c.today.Format(time.DateOnly))
	fmt.Fprintf(&b, "- history written in %s; migrations %s took %s\n\n", ms(r.generated), r.laterMigrations, ms(r.migrated))

	b.WriteString("## Relations\n\n| Relation | Kind | Rows | Size |\n|---|---|--:|--:|\n")

	for _, rel := range r.relations {
		rows := ""
		if rel.kind == "table" {
			rows = strconv.FormatInt(rel.rows, 10)
		}

		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", rel.name, rel.kind, rows, mib(rel.bytes))
	}

	b.WriteString("\n## Queries\n\n| Group | Query | Rows | Runs | p50 | p95 | Max | Limit | Note |\n|---|---|--:|--:|--:|--:|--:|--:|---|\n")

	for _, res := range r.results {
		limit := ""
		if res.limit > 0 {
			limit = ms(res.limit)
		}

		p50, p95, top := ms(res.quantile(0.5)), ms(res.quantile(0.95)), ms(res.quantile(1))
		if res.timedOut {
			p50, p95, top = "", "", "> "+ms(res.quantile(1))+" (timeout)"
		}

		fmt.Fprintf(&b, "| %s | %s | %d | %d | %s | %s | %s | %s | %s |\n", res.group, res.name, res.rows, len(res.runs),
			p50, p95, top, limit, res.comment)
	}

	b.WriteString("\n## Writes\n\n| Phase | Entries | Entries/s | Batches | Reads during it |\n|---|--:|--:|--:|---|\n")

	for _, w := range r.writes {
		var reads []string

		for _, name := range slices.Sorted(maps.Keys(w.load.reads)) {
			runs := w.load.reads[name]
			res := result{runs: runs}
			reads = append(reads, fmt.Sprintf("%s: %d runs, p50 %s, p95 %s", name, len(runs), ms(res.quantile(0.5)), ms(res.quantile(0.95))))
		}

		fmt.Fprintf(&b, "| %s | %d | %.0f | %d | %s |\n", w.name, w.load.entries,
			float64(w.load.entries)/w.load.took.Seconds(), len(w.load.batches), strings.Join(reads, "; "))
	}

	if len(r.checks) > 0 {
		b.WriteString("\n## Checks\n\n| Check | Mismatches |\n|---|--:|\n")

		for _, ch := range r.checks {
			fmt.Fprintf(&b, "| %s | %d |\n", ch.name, ch.mismatches)
		}
	}

	return b.String()
}
