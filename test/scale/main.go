// Command scale fills an empty Postgres database with a synthetic journal at enterprise size and
// measures what the journal and its readers cost there: the journal's write statement with and
// without dashboard reads at the same time, the portal's cost summary, FOCUS preview, key list and
// key detail, the FOCUS 1.5 export of one month, and the SQL of every Superset chart. It needs
// TEST_DATABASE_URL and is run by mise run test:scale; it is not part of the portal's image.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mahauber/agentgateway-portal/internal/focus"
	"github.com/mahauber/agentgateway-portal/internal/journal"
	"github.com/mahauber/agentgateway-portal/internal/usage"
)

const historyAt = 9

type config struct {
	people, active, costCentres, keys, machines, agents, months int

	today           time.Time
	writers, batch  int
	readers         int
	writeFor        time.Duration
	runs, chartRuns int
	exportRuns      int
	slow, timeout   time.Duration
	reuse           bool
	charts, checks  string
	explain, out    string
	ratelimit       string

	maxPage, maxChart, maxExport, maxBatch time.Duration
}

func main() {
	os.Exit(run())
}

func run() int {
	var (
		c     config
		today string
	)

	flag.IntVar(&c.people, "people", 100_000, "people who call models")
	flag.IntVar(&c.active, "active", 30_000, "people who call models on a day, on average")
	flag.IntVar(&c.costCentres, "cost-centres", 10_000, "cost centres")
	flag.IntVar(&c.keys, "keys", 2_000, "virtual keys")
	flag.IntVar(&c.machines, "machines", 500, "machine callers")
	flag.IntVar(&c.agents, "agents", 50, "agent namespaces")
	flag.IntVar(&c.months, "months", 13, "months of history before today")
	flag.StringVar(&today, "today", "2026-12-15", "the day the load test pretends it is, in UTC")
	flag.IntVar(&c.writers, "writers", 4, "goroutines that write to the journal at once")
	flag.IntVar(&c.batch, "batch", 512, "entries per write, at most what agentgateway sends in one OTLP request")
	flag.IntVar(&c.readers, "readers", 2, "goroutines that run dashboard queries while the journal writes")
	flag.DurationVar(&c.writeFor, "write-for", 30*time.Second, "how long each write phase runs")
	flag.IntVar(&c.runs, "runs", 10, "runs of each portal query")
	flag.IntVar(&c.chartRuns, "chart-runs", 3, "runs of each chart query")
	flag.IntVar(&c.exportRuns, "export-runs", 2, "runs of the FOCUS export of one month")
	flag.DurationVar(&c.slow, "slow", 5*time.Second, "a query whose run takes longer is not run again")
	flag.DurationVar(&c.timeout, "timeout", time.Minute, "statement_timeout of the portal, chart and reader queries")
	flag.BoolVar(&c.reuse, "reuse", false, "measure the data a previous run left in the database instead of writing new data")
	flag.StringVar(&c.charts, "charts", "test/scale/charts", "folder of the chart queries, one .sql file each")
	flag.StringVar(&c.checks, "checks", "test/scale/checks", "folder of consistency checks, one .sql file each that must return no rows")
	flag.StringVar(&c.explain, "explain", "", "folder to write the plan of each chart query into")
	flag.StringVar(&c.out, "out", "", "file to write the report into besides stdout")
	flag.DurationVar(&c.maxPage, "max-page", 0, "largest p95 of a portal query; 0 checks none")
	flag.DurationVar(&c.maxChart, "max-chart", 0, "largest p95 of a chart query; 0 checks none")
	flag.DurationVar(&c.maxExport, "max-export", 0, "largest p95 of the export of one month; 0 checks none")
	flag.DurationVar(&c.maxBatch, "max-batch", 0, "largest p95 of one write while dashboards read; 0 checks none")

	var budgetConfigOut string

	flag.StringVar(&c.ratelimit, "ratelimit", "", "host:port of a rate limit service with the configuration of -ratelimit-config, to measure the budgets of a page; empty measures none")
	flag.StringVar(&budgetConfigOut, "ratelimit-config", "", "write the rate limit configuration of the budgets into this file and exit")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	if budgetConfigOut != "" {
		if err := writeBudgetConfig(context.Background(), budgetConfigOut); err != nil {
			log.Error("scale", "error", err)

			return 1
		}

		return 0
	}

	t, err := time.Parse(time.DateOnly, today)
	if err != nil {
		log.Error("scale", "error", err)

		return 2
	}

	c.today = t

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	rep, err := scale(ctx, log, c)
	if err != nil {
		log.Error("scale", "error", err)

		return 1
	}

	text := rep.markdown()
	fmt.Print(text)

	if c.out != "" {
		if err := os.WriteFile(c.out, []byte(text), 0o600); err != nil {
			log.Error("scale", "error", err)

			return 1
		}
	}

	if failed := rep.failed(); len(failed) > 0 {
		log.Error("over the limits or inconsistent", "results", failed)

		return 1
	}

	return 0
}

func scale(ctx context.Context, log *slog.Logger, c config) (*report, error) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		return nil, errors.New("TEST_DATABASE_URL must be set; run mise run test:scale")
	}

	pool, err := journal.Open(ctx, url)
	if err != nil {
		return nil, err
	}
	defer pool.Close()

	rep := &report{config: c}

	if err := pool.QueryRow(ctx, "SELECT version()").Scan(&rep.server); err != nil {
		return nil, err
	}

	if !c.reuse {
		if err := setup(ctx, log, pool, c, rep); err != nil {
			return nil, err
		}
	}

	if err := migrate(ctx, log, pool, rep); err != nil {
		return nil, err
	}

	if err := tagKeys(ctx, log, pool, c.today); err != nil {
		return nil, err
	}

	if err := nameCallers(ctx, log, pool, c.today); err != nil {
		return nil, err
	}

	if err := tierCallers(ctx, log, pool, c.today); err != nil {
		return nil, err
	}

	capped, err := journal.Open(ctx, url+"&statement_timeout="+strconv.FormatInt(c.timeout.Milliseconds(), 10))
	if err != nil {
		return nil, err
	}
	defer capped.Close()

	if err := measure(ctx, log, pool, capped, c, rep); err != nil {
		return nil, err
	}

	return rep, runChecks(ctx, pool, c.checks, rep)
}

func measure(ctx context.Context, log *slog.Logger, pool, capped *pgxpool.Pool, c config, rep *report) error {
	store := journal.New(pool, journal.Retention{EventMonths: c.months, DailyMonths: c.months})
	reads := journal.New(capped, journal.Retention{EventMonths: c.months, DailyMonths: c.months})

	exporter, err := focus.New(pool, focus.Options{})
	if err != nil {
		return err
	}

	cappedExporter, err := focus.New(capped, focus.Options{})
	if err != nil {
		return err
	}

	charts, err := loadCharts(c.charts, c.today, "cc-00042")
	if err != nil {
		return err
	}

	log.Info("portal queries")

	if err := measurePortal(ctx, capped, reads, cappedExporter, c, rep); err != nil {
		return err
	}

	if err := measureCharts(ctx, log, capped, charts, c, rep); err != nil {
		return err
	}

	if err := measureExport(ctx, log, exporter, c, rep); err != nil {
		return err
	}

	if err := measureWrites(ctx, log, pool, capped, store, charts, c, rep); err != nil {
		return err
	}

	return rep.measureSizes(ctx, pool)
}

func setup(ctx context.Context, log *slog.Logger, pool *pgxpool.Pool, c config, rep *report) error {
	var exists bool
	if err := pool.QueryRow(ctx, "SELECT to_regclass('schema_migration') IS NOT NULL").Scan(&exists); err != nil {
		return err
	}

	if exists {
		return errors.New("the database is not empty; the load test needs a throwaway database")
	}

	if err := migrateTo(ctx, pool, historyAt); err != nil {
		return err
	}

	store := journal.New(pool, journal.Retention{EventMonths: c.months, DailyMonths: c.months})
	if _, err := store.Maintain(ctx, c.today); err != nil {
		return err
	}

	began := time.Now()

	if err := generate(ctx, log, pool, c); err != nil {
		return err
	}

	rep.generated = time.Since(began)

	log.Info("vacuum analyze")

	if _, err := pool.Exec(ctx, "VACUUM ANALYZE"); err != nil {
		return err
	}

	return nil
}

func migrate(ctx context.Context, log *slog.Logger, pool *pgxpool.Pool, rep *report) error {
	var before int
	if err := pool.QueryRow(ctx, "SELECT max(version) FROM schema_migration").Scan(&before); err != nil {
		return err
	}

	began := time.Now()

	if err := journal.Migrate(ctx, pool, log, focus.Migrations()); err != nil {
		return err
	}

	rep.migrated = time.Since(began)

	if err := pool.QueryRow(ctx, "SELECT coalesce(string_agg(version::text, ', ' ORDER BY version), '') FROM schema_migration WHERE version > $1", before).Scan(&rep.laterMigrations); err != nil {
		return err
	}

	_, err := pool.Exec(ctx, "ANALYZE")

	return err
}

func monthOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func measurePortal(ctx context.Context, pool *pgxpool.Pool, store *journal.Store, exporter *focus.Exporter, c config, rep *report) error {
	current := monthOf(c.today)
	previous := current.AddDate(0, -1, 0)
	lastMonth := focus.Filter{From: previous, To: current.AddDate(0, 0, -1)}

	var busiestKey, busiestPerson string
	if err := pool.QueryRow(ctx, `SELECT caller_id FROM journal_daily WHERE caller_kind = 'virtual_key' AND day >= $1
		GROUP BY caller_id ORDER BY sum(requests) DESC LIMIT 1`, current).Scan(&busiestKey); err != nil {
		return fmt.Errorf("busiest key: %w", err)
	}

	if err := pool.QueryRow(ctx, `SELECT caller_id FROM journal_daily WHERE caller_kind = 'person' AND day >= $1
		GROUP BY caller_id ORDER BY sum(requests) DESC LIMIT 1`, current).Scan(&busiestPerson); err != nil {
		return fmt.Errorf("busiest person: %w", err)
	}

	queries := []portalQuery{
		{"cost summary: sums", "Summary of the previous month", func(ctx context.Context) (int64, error) {
			s, err := store.Summary(ctx, lastMonth.From, lastMonth.To, "", nil)

			return int64(len(s.ByCallerKind)), err
		}},
		{"cost summary: FOCUS rows", "Count of the previous month", func(ctx context.Context) (int64, error) {
			return exporter.Count(ctx, lastMonth)
		}},
		{"cost page: FOCUS preview", "10 rows of the previous month", func(ctx context.Context) (int64, error) {
			rows, err := exporter.Preview(ctx, lastMonth, focus.Version15, 10)

			return int64(len(rows)), err
		}},
		{"key list", "Totals of every key, current month", func(ctx context.Context) (int64, error) {
			t, err := store.Totals(ctx, usage.DefaultGateway, usage.VirtualKey, current)

			return int64(len(t)), err
		}},
		{"key detail", "Detail of the busiest key, current month", func(ctx context.Context) (int64, error) {
			d, err := store.Detail(ctx, usage.DefaultGateway, usage.VirtualKey, busiestKey, current)

			return int64(len(d.ByModel)), err
		}},
		{"people (RFC #48)", "Totals of every person, current month", func(ctx context.Context) (int64, error) {
			t, err := store.Totals(ctx, "", usage.Person, current)

			return int64(len(t)), err
		}},
		{"person detail (RFC #48)", "Detail of the busiest person, current month", func(ctx context.Context) (int64, error) {
			d, err := store.Detail(ctx, "", usage.Person, busiestPerson, current)

			return int64(len(d.ByModel)), err
		}},
		{"models: prices of calls", "Newest price per model and direction, last 28 days", func(ctx context.Context) (int64, error) {
			p, err := store.Prices(ctx, usage.DefaultGateway, c.today.Add(-usage.PriceWindow))

			return int64(len(p)), err
		}},
		{"My usage: by day and model", "Busiest person by day and model, current month", func(ctx context.Context) (int64, error) {
			m, err := store.CallerMonth(ctx, usage.Person, busiestPerson, current)

			return int64(len(m.Days)), err
		}},
		{"My usage: by day and model, 12 months back", "Busiest person of the current month by day and model, 12 months before", func(ctx context.Context) (int64, error) {
			m, err := store.CallerMonth(ctx, usage.Person, busiestPerson, current.AddDate(0, -12, 0))

			return int64(len(m.Days)), err
		}},
		{"My usage: keys", "Totals of three keys, the busiest among them, current month", func(ctx context.Context) (int64, error) {
			t, err := store.TotalsOf(ctx, usage.DefaultGateway, usage.VirtualKey, []string{busiestKey, "key-00001", "key-00002"}, current)

			return int64(len(t)), err
		}},
	}

	calls, err := callLogQueries(ctx, pool, store, c.today, busiestKey, busiestPerson)
	if err != nil {
		return err
	}

	queries = append(queries, calls...)
	queries = append(queries, usageQueries(store, c.today, busiestPerson)...)

	budgetQs, err := budgetQueries(ctx, pool, store, c.today, busiestPerson, c.ratelimit)
	if err != nil {
		return err
	}

	queries = append(queries, budgetQs...)

	for _, q := range queries {
		t, err := timed(ctx, c.runs, c.slow, c.timeout, q.run)
		if err != nil {
			return fmt.Errorf("%s: %w", q.name, err)
		}

		rep.results = append(rep.results, result{
			group: "portal", name: q.name, rows: t.rows, runs: t.runs, timedOut: t.timedOut, limit: c.maxPage, comment: q.comment,
		})
	}

	return nil
}

type portalQuery struct {
	name, comment string
	run           func(context.Context) (int64, error)
}

const callPage = 50

func callLogQueries(ctx context.Context, pool *pgxpool.Pool, store *journal.Store, today time.Time, busiestKey, busiestPerson string) ([]portalQuery, error) {
	day := journal.CallQuery{From: today.Add(-24 * time.Hour), To: today, Limit: callPage + 1}
	anyTime := journal.CallQuery{From: time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC), To: today, Limit: callPage + 1}
	month := journal.CallQuery{From: today.AddDate(0, 0, -30), To: today, Limit: callPage + 1}

	var (
		quietKey string
		deep     journal.CallPosition
	)

	if err := pool.QueryRow(ctx, `SELECT caller_id FROM journal_daily WHERE caller_kind = 'virtual_key' AND day >= $1
		GROUP BY caller_id ORDER BY sum(requests), caller_id LIMIT 1`, monthOf(today)).Scan(&quietKey); err != nil {
		return nil, fmt.Errorf("quietest key: %w", err)
	}

	if err := pool.QueryRow(ctx, `SELECT occurred_at, request_id FROM journal_event WHERE occurred_at >= $1 AND occurred_at < $2
		ORDER BY occurred_at DESC, request_id DESC OFFSET 10000 LIMIT 1`, day.From, day.To).Scan(&deep.At, &deep.RequestID); err != nil {
		return nil, fmt.Errorf("deep cursor: %w", err)
	}

	with := func(q journal.CallQuery, change func(*journal.CallQuery)) journal.CallQuery {
		change(&q)

		return q
	}

	list := func(name, comment string, q journal.CallQuery) portalQuery {
		return portalQuery{"call log: " + name, comment, func(ctx context.Context) (int64, error) {
			calls, err := store.Calls(ctx, q)

			return int64(len(calls)), err
		}}
	}

	return []portalQuery{
		list("newest", "First page of the last 24 hours", day),
		list("page 201", "The page after the 10,000 newest calls of the last 24 hours", with(day, func(q *journal.CallQuery) { q.After = &deep })),
		list("oldest", "First page of the last 24 hours, oldest first", with(day, func(q *journal.CallQuery) { q.Oldest = true })),
		list("busiest key", "Busiest key, any time", with(anyTime, func(q *journal.CallQuery) { q.CallerKind, q.Caller = usage.VirtualKey, busiestKey })),
		list("key page", "Newest 10 calls of the quietest key, any time", with(anyTime, func(q *journal.CallQuery) {
			q.CallerKind, q.Caller, q.Limit = usage.VirtualKey, quietKey, 10
		})),
		list("busiest person", "Busiest person, last 30 days", with(month, func(q *journal.CallQuery) { q.CallerKind, q.Caller = usage.Person, busiestPerson })),
		list("cost centre, a day", "One cost centre, last 24 hours", with(day, func(q *journal.CallQuery) { q.CostCenter = "cc-00042" })),
		list("cost centre, any time", "One cost centre, any time", with(anyTime, func(q *journal.CallQuery) { q.CostCenter = "cc-00042" })),
		list("model", "One model, last 24 hours", with(day, func(q *journal.CallQuery) { q.Model = "small" })),
		list("client", "One client, last 24 hours", with(day, func(q *journal.CallQuery) { q.Client = "codex" })),
		list("model and client", "One model and client, last 30 days", with(month, func(q *journal.CallQuery) { q.Model, q.Client = "large", "opencode" })),
		list("unpriced, a day", "Calls without a price, last 24 hours", with(day, func(q *journal.CallQuery) { q.Unpriced = true })),
		list("unpriced, any time", "Calls without a price, any time", with(anyTime, func(q *journal.CallQuery) { q.Unpriced = true })),
		list("no match, cost centre", "A cost centre without calls, any time", with(anyTime, func(q *journal.CallQuery) { q.CostCenter = "cc-none" })),
		list("no match, model", "A model without calls, any time", with(anyTime, func(q *journal.CallQuery) { q.Model = "none" })),
		list("no match, client", "A client without calls, any time", with(anyTime, func(q *journal.CallQuery) { q.Client = "none" })),
		list("metadata, a day", "One project of keys' metadata, last 24 hours", with(day, func(q *journal.CallQuery) { q.Tags = map[string]string{"project": "p-3"} })),
		list("metadata, any time", "One project of keys' metadata, any time", with(anyTime, func(q *journal.CallQuery) { q.Tags = map[string]string{"project": "p-3"} })),
		list("no match, metadata", "A project without calls, any time", with(anyTime, func(q *journal.CallQuery) { q.Tags = map[string]string{"project": "none"} })),
	}, nil
}

func usageQueries(store *journal.Store, today time.Time, busiestPerson string) []portalQuery {
	current := monthOf(today)
	month := journal.RankQuery{From: current, To: current, Order: journal.MeasureCost, Limit: 51}

	with := func(change func(*journal.RankQuery)) journal.RankQuery {
		q := month
		change(&q)

		return q
	}

	rank := func(name, comment string, q journal.RankQuery) portalQuery {
		return portalQuery{"usage: " + name, comment, func(ctx context.Context) (int64, error) {
			r, err := store.Rank(ctx, q)

			return r.Count, err
		}}
	}

	return []portalQuery{
		rank("people", "People, current month, first page by cost", with(func(q *journal.RankQuery) { q.By = journal.ByPerson })),
		rank("people, page 201", "People, current month, the page after 10,000 rows by cost", with(func(q *journal.RankQuery) {
			q.By, q.After = journal.ByPerson, &journal.RankPosition{Value: "0.5", ID: ""}
		})),
		rank("people by requests", "People, current month, fewest requests first", with(func(q *journal.RankQuery) {
			q.By, q.Order, q.Ascending = journal.ByPerson, journal.MeasureRequests, true
		})),
		rank("people, previous month", "People, previous month", with(func(q *journal.RankQuery) {
			q.By, q.From, q.To = journal.ByPerson, current.AddDate(0, -1, 0), current.AddDate(0, -1, 0)
		})),
		rank("people, 13 months", "People, the 13 months to the current one", with(func(q *journal.RankQuery) {
			q.By, q.From = journal.ByPerson, current.AddDate(0, -12, 0)
		})),
		rank("people, search", "People whose name or subject holds 0042, current month", with(func(q *journal.RankQuery) {
			q.By, q.Search = journal.ByPerson, "0042"
		})),
		rank("people of a cost centre", "People of one cost centre, current month", with(func(q *journal.RankQuery) {
			q.By, q.CostCenter, q.HasCostCenter = journal.ByPerson, "cc-00042", true
		})),
		rank("people, every row", "Every person, current month (the CSV)", with(func(q *journal.RankQuery) { q.By, q.Limit = journal.ByPerson, 0 })),
		rank("cost centres", "Cost centres, current month", with(func(q *journal.RankQuery) { q.By = journal.ByCostCenter })),
		rank("cost centres, 13 months", "Cost centres, the 13 months to the current one", with(func(q *journal.RankQuery) {
			q.By, q.From = journal.ByCostCenter, current.AddDate(0, -12, 0)
		})),
		rank("keys", "Keys, current month", with(func(q *journal.RankQuery) { q.By = journal.ByKey })),
		rank("keys, 13 months", "Keys, the 13 months to the current one", with(func(q *journal.RankQuery) {
			q.By, q.From = journal.ByKey, current.AddDate(0, -12, 0)
		})),
		rank("agents", "Agents, current month", with(func(q *journal.RankQuery) { q.By = journal.ByAgent })),
		rank("applications", "Machines, current month", with(func(q *journal.RankQuery) { q.By = journal.ByMachine })),
		rank("models", "Models, current month", with(func(q *journal.RankQuery) { q.By = journal.ByModel })),
		rank("models, 13 months", "Models, the 13 months to the current one", with(func(q *journal.RankQuery) {
			q.By, q.From = journal.ByModel, current.AddDate(0, -12, 0)
		})),
		rank("models of a person", "Models of the busiest person, current month", with(func(q *journal.RankQuery) {
			q.By, q.CallerKind, q.Caller = journal.ByModel, usage.Person, busiestPerson
		})),
	}
}

func measureCharts(ctx context.Context, log *slog.Logger, pool *pgxpool.Pool, charts []chart, c config, rep *report) error {
	log.Info("chart queries", "charts", len(charts))

	for _, ch := range charts {
		if err := explain(ctx, pool, c.explain, ch.name, ch.sql); err != nil {
			return err
		}

		t, err := timed(ctx, c.chartRuns, c.slow, c.timeout, func(ctx context.Context) (int64, error) { return queryRows(ctx, pool, ch.sql) })
		if err != nil {
			return fmt.Errorf("chart %s: %w", ch.name, err)
		}

		rep.results = append(rep.results, result{group: "chart", name: ch.name, rows: t.rows, runs: t.runs, timedOut: t.timedOut, limit: c.maxChart})
	}

	return nil
}

func measureExport(ctx context.Context, log *slog.Logger, exporter *focus.Exporter, c config, rep *report) error {
	current := monthOf(c.today)
	f := focus.Filter{From: current.AddDate(0, -1, 0), To: current.AddDate(0, 0, -1)}

	for _, format := range []focus.Format{focus.CSV, focus.Parquet} {
		log.Info("export", "format", format)

		var w countingWriter

		t, err := timed(ctx, c.exportRuns, c.slow, 0, func(ctx context.Context) (int64, error) {
			w = countingWriter{}

			return 0, exporter.Export(ctx, f, focus.Version15, format, func() io.Writer { return &w })
		})
		if err != nil {
			return fmt.Errorf("export %s: %w", format, err)
		}

		r := result{
			group: "export", name: "FOCUS 1.5 " + string(format) + ", previous month", runs: t.runs, limit: c.maxExport,
			comment: fmt.Sprintf("%.1f MiB", float64(w.bytes)/(1<<20)),
		}
		if format == focus.CSV {
			r.rows = w.lines - 1
		}

		rep.results = append(rep.results, r)
	}

	return nil
}

func measureWrites(ctx context.Context, log *slog.Logger, pool, capped *pgxpool.Pool, store *journal.Store, charts []chart, c config, rep *report) error {
	callers, err := loadCallers(ctx, pool)
	if err != nil {
		return err
	}

	var shipped []chart

	for _, ch := range charts {
		if !strings.Contains(ch.name, "@") {
			shipped = append(shipped, ch)
		}
	}

	var readers []reader

	for i := range c.readers {
		if len(shipped) == 0 {
			break
		}

		ch := shipped[i%len(shipped)]
		readers = append(readers, reader{name: ch.name, run: func(ctx context.Context) (int64, error) { return queryRows(ctx, capped, ch.sql) }})
	}

	for _, phase := range []struct {
		name    string
		readers []reader
	}{{"writes alone", nil}, {fmt.Sprintf("writes with %d dashboard readers", len(readers)), readers}} {
		log.Info("write load", "phase", phase.name, "for", c.writeFor)

		res, err := load(ctx, store, callers, c, phase.readers)
		if err != nil {
			return fmt.Errorf("%s: %w", phase.name, err)
		}

		rep.writes = append(rep.writes, writePhase{name: phase.name, load: res})

		limit := time.Duration(0)
		if phase.readers != nil {
			limit = c.maxBatch
		}

		rep.results = append(rep.results, result{
			group: "write", name: phase.name + ": one write of " + strconv.Itoa(c.batch),
			rows: res.entries, runs: res.batches, limit: limit,
		})
	}

	return nil
}

func runChecks(ctx context.Context, pool *pgxpool.Pool, dir string, rep *report) error {
	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil {
		return err
	}

	for _, f := range files {
		body, err := os.ReadFile(filepath.Clean(f))
		if err != nil {
			return err
		}

		n, err := queryRows(ctx, pool, string(body))
		if err != nil {
			return fmt.Errorf("check %s: %w", f, err)
		}

		rep.checks = append(rep.checks, check{name: strings.TrimSuffix(filepath.Base(f), ".sql"), mismatches: n})
	}

	return nil
}
