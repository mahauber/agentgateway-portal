# Scale

What the journal, the FOCUS views and the Superset dashboard cost at enterprise size, measured with
`mise run test:scale` (`test/scale`, `hack/test-scale.sh`) before and after the monthly sums of
migration 010 (issue #88).

## Setup

- **Data**: 100,000 people, of whom 30,000 call models on a given day; 10,000 cost centres (one in
  fifty people has none); 2,000 virtual keys, 500 applications and 50 agent namespaces; six models (one
  without a price) and six clients. Each active person uses one to three model and client pairs a
  day, each key and application one or two, each agent namespace up to four. 13 months of daily sums
  before the pretended day 2026-12-15 (25.1 million rows of `journal_daily`) and the single calls of
  December 1 to 14 (6.9 million rows of `journal_event`), written in SQL that sums as the journal's
  write statement does; the live writes go through `journal.Store.Write` in batches of 512, the
  most agentgateway 1.8 sends in one OTLP request.
- **Database**: PostgreSQL 19.0 (`postgres:19.0-trixie` of `test/versions`) in a Docker container
  limited to 4 GiB of memory and 4 CPUs, with `shared_buffers=1GB`, `effective_cache_size=3GB`,
  `work_mem=32MB`, `maintenance_work_mem=512MB`, `max_wal_size=4GB` and `random_page_cost=1.1`;
  otherwise the defaults (2 parallel workers per query, JIT off).
- **Hardware**: an Apple M4 Max (14 cores, 36 GB) running Docker in a Linux VM with 10 CPUs and
  24 GB, measured on 2026-12-14 while three kind clusters ran in the same VM. Expect noise of a few
  tens of percent between runs; the differences below are factors, not percents.
- **Queries**: the portal's own code (`journal.Store`, `focus.Exporter`) for the portal's pages; for
  the charts, the SQL that Superset 6.1.0 sends for each chart of `superset/assets`, taken from its
  chart data API (`test/scale/charts`): as shipped (no time filter, 13 months), with one month's time
  range (`@month`), with the cost centre filter (`@cost-centre`) and the value lists of the dashboard
  filters (`cost-centre-filter-values`, `gateway-filter-values`, `key-metadata-filter-values`). Every
  query ran with a `statement_timeout` of 60 s; a query that took longer than 5 s ran once.
- Writing the history took 16.5 minutes; migration 010 took 144 s on it.

## Before and after

Times are p50 / p95 where a query ran several times, else one run.

| Query | Before | After |
|---|--:|--:|
| Chart "Cost per month", 13 months | 34 s | 0.45 / 0.52 s |
| Chart "Cost per cost centre", 13 months | > 60 s (timeout) | 0.58 / 0.84 s |
| Chart "Cost per model", 13 months | 36 s | 0.38 / 0.49 s |
| Chart "Cost per key", 13 months | 17 s | 0.09 / 0.33 s |
| Chart "Calls without a price", 13 months | 14 s | 0.28 / 0.82 s |
| The same charts with one month or one cost centre | | 0.005 to 2.3 s (p95); "Calls without a price" of one cost centre 9.7 s, one run |
| Value list of the cost centre filter | | 0.30 / 0.46 s |
| Key list (2,000 keys, current month) | 1.1 / 3.1 s | 0.04 / 1.2 s |
| Key page (busiest key) | 0.01 / 57 s | 0.002 / 0.004 s |
| Cost page: summary sums (previous month) | 0.27 / 1.9 s | 0.24 / 2.3 s |
| Cost page: FOCUS row count (previous month) | 16 s | 7.3 s |
| Cost page: FOCUS preview, 10 rows (previous month) | 28 s | 21 s |
| FOCUS 1.5 export of one month, CSV (6.5 million rows, 5.4 GiB) | 81 s | unchanged, not measured again |
| FOCUS 1.5 export of one month, Parquet (4.5 GiB, before [compression](#compression-of-the-parquet-export)) | 80 s | unchanged, not measured again |
| Totals of every person, current month (for RFC #48) | 48 s | 33 s |
| One person's detail, current month (for RFC #48) | 33 s | 0.002 / 0.011 s |
| Journal writes alone, entries per second (4 writers) | 6,349 | 3,021 |
| One write of 512 entries alone, p50 / p95 | 0.28 / 0.64 s | 0.52 / 1.4 s |
| One write of 512 entries while two dashboard queries run, p50 / p95 | 0.64 / 2.0 s | 1.4 / 3.0 s |
| Journal writes while two dashboard queries run, entries per second | 2,253 | 1,357 |

What changed between the columns: migration 010 (`journal_monthly`, its triggers, the view
`usage_monthly`), the charts on `usage_monthly`, and the key list and key page reading the month's sums
from `journal_monthly` and each caller's newest call through the index `journal_event_caller`, one
caller at a time, instead of every call of the month. The "before" key page was fast for its first
runs and took 57 s once Postgres switched to a generic plan for its statement, in which
`($2 = '' OR caller_id = $2)` no longer uses the index; the query for one caller is now its own
statement.

## Sizes

| Relation | Rows | Size with indexes |
|---|--:|--:|
| `journal_daily` | 25.1 million | 9.4 GiB, of it 4.4 GiB primary key and 157 MiB `journal_daily_day` |
| `journal_event` (two weeks) | 7.0 million | 2.6 GiB, of it 583 MiB primary key and 656 MiB `journal_event_caller` |
| `journal_monthly` | 4.2 million | 1.5 GiB, of it 602 MiB primary key and 129 MiB `journal_monthly_caller` |

13 months of single calls at this rate would be about 73 GiB (2.6 GiB per two weeks, linear in the
calls), before the call log's indexes; the dashboard and the portal's pages read only the current
and the previous month of them.

## The design and why

The dashboard reads `usage_monthly`, a view on the table `journal_monthly`: the daily sums summed per
calendar month, caller, cost centre, model, upstream model and client, every sum of `journal_daily`
included. At this size that is 4.2 million rows for 13 months instead of 25 million daily sums and
about 80 million FOCUS rows that the view computes with JSON for each. The grain keeps the caller,
because the chart "Calls without a price" and the admin view of RFC #48 need people one by one; a
grain without people (month × cost centre × model × caller kind × key) would be smaller still, but
could serve neither.

`journal_monthly` is kept by statement-level triggers on `journal_daily` rather than by a third step
in the journal's write statement or a refresh job:

- Every writer of `journal_daily` keeps it exact: during a rolling upgrade the pods of the previous
  release still write with their own statement, and the platform this journal was ported from
  writes the same table. A step in the write statement would miss both; the sums would drift until a
  repair.
- A refresh job (re-summing the current and the previous month, for example hourly) leaves the
  dashboard up to an hour behind, rewrites about a million rows each time and needs a leader-only
  runnable; the triggers make each write a little more expensive instead.
- Retention follows by itself: deleting old daily sums lowers the monthly sums and removes the rows
  that reach zero calls.

The cost is measured above: the triggers roughly halve the journal's write throughput on this
machine (6,349 to 3,021 entries a second with four writers; one batch of 512 from 0.28 to 0.52 s at
p50). The synthetic December has about 500,000 calls a day, six a second on average; even at ten times
that at peak the journal keeps more than fifty times the headroom it needs. Dashboard queries
on the same database slow the writes more than the triggers do (2,253 a second before, 1,357 after,
with two dashboard queries running all the time); a read replica for Superset
([superset.md](superset.md#5-in-production)) removes that.

The migration sums `journal_daily` once, after creating the triggers, which takes a lock that makes
the journal's writes wait until the migration commits: 144 s at 25 million daily sums here.

## Call log (issue #90)

The call log reads `journal_event` page by page: `ORDER BY occurred_at, request_id` with a limit of
the page size plus one, the filters as equality conditions written only when set, and the cursor as
a row comparison on `(occurred_at, request_id)`. Migration 011 adds the indexes the filters need,
each ending in `occurred_at, request_id` so that a page is read in index order: `cost_center`,
`model`, `client`, and the calls without a price as a partial index. A caller or key uses the
existing `journal_event_caller`, the time range alone the primary key.

Measured at the full size above on 2026-12-14, one run of `mise run test:scale` with ten runs per
query, while other jobs loaded the host (load average about 12 on 14 cores; the unchanged queries
took 1.2 to 1.5 times as long as in the table above, the FOCUS export 1.4 to 1.8 times):

| Call log query | p50 | p95 |
|---|--:|--:|
| First page of the last 24 hours, newest first | 1.9 ms | 52 ms |
| The page after the 10,000 newest calls of the last 24 hours | 2.2 ms | 65 ms |
| First page of the last 24 hours, oldest first | 2.5 ms | 20 ms |
| Busiest key, any time | 2.3 ms | 4.2 ms |
| Newest 10 calls of the quietest key, any time (key page) | 1.0 ms | 8.0 ms |
| Busiest person, last 30 days | 1.1 ms | 9.0 ms |
| One cost centre, last 24 hours / any time | 1.2 / 1.0 ms | 3.6 / 1.1 ms |
| One model, last 24 hours | 2.6 ms | 23 ms |
| One client, last 24 hours | 1.9 ms | 6.7 ms |
| One model and client, last 30 days | 1.6 ms | 23 ms |
| Calls without a price, last 24 hours / any time | 0.7 / 1.6 ms | 4.1 / 20 ms |
| A cost centre, model or client without calls, any time | 0.8 to 1.1 ms | 2.4 to 5.2 ms |

Without the four indexes, at a tenth of the size (0.96 million calls), the same queries took under
25 ms where a page filled quickly, but a cost centre, model or client without calls in the range
read every call of it: 0.26 to 0.74 s at p95, so about 2 to 5 s for the two weeks of the full size
and minutes for 13 months of single calls.

What the indexes cost:

- **Size**: 558 MiB (`cost_center`), 522 MiB (`model`), 519 MiB (`client`) and 2.5 MiB (calls
  without a price) beside 565 MiB for the primary key, at 6.8 million calls; about 1.6 GiB more per
  two weeks, so about 45 GiB more for 13 months of single calls at this rate.
- **Writes**: at a tenth of the size, four writers wrote 12,901 entries a second instead of 15,768
  (-18 %), and 7,526 instead of 13,054 with two dashboard readers. At the full size on the loaded
  host: 700 entries a second alone (the first phase, with the new indexes not yet in the cache;
  3,021 in the table above) and 1,075 with two dashboard readers (1,357 above), one write of 512 at
  1.8 s p50 and 3.9 s p95 while dashboards read. Both are within the limits below, the throughput
  barely.
- **Migration**: migration 011 adds the column (no rewrite) and builds the four indexes, which
  makes the journal's writes wait until it commits. Migrations 010 and 011 together took 234 s at
  the full size on the loaded host (010 alone 144 s on a quiet one); at a tenth of the size the
  indexes added about 3 s. Building them scales with the single calls kept: for 13 months of them
  at this rate expect ten minutes or more, over the 5 minutes proposed below.

## Key metadata (issue #92)

Migration 014 adds `journal_event.tags` (null for calls without key metadata) with a partial GIN
index (`jsonb_path_ops`, `WHERE tags IS NOT NULL`) for the call log's filter, and
`journal_daily.tags` and `tags_at` outside the key of the daily sums; migration 015 adds the pairs to
the FOCUS `Tags` through the parallel-safe function `focus_key_tags`, called only for daily sums with
metadata. The load test tags the current month's calls and daily sums of every fifth key after the
migrations, and every key's writes carry two pairs (20 % of the written calls).

Measured with `mise run test:scale -- --ci` on 2026-12-15 on an Apple M4 Max shared with other
work, `origin/main` and this branch one after the other:

| Query or phase | main p50 / p95 | with metadata p50 / p95 |
|---|--:|--:|
| Writes alone, one write of 512 | 68 / 174 ms (24,678 entries/s) | 72 / 188 ms (23,550 entries/s) |
| Writes with two dashboard readers | 175 / 408 ms (10,235 entries/s) | 182 / 534 ms (9,676 entries/s) |
| Cost summary of the previous month | 78 / 145 ms | 56 / 97 ms |
| FOCUS preview, previous month | 1.7 / 1.8 s | 1.6 / 2.2 s |
| FOCUS 1.5 export, previous month, CSV / Parquet | 8.5 / 7.7 s | 7.0 / 7.3 s |
| Call log, one project, last 24 hours / any time | | 3.6 / 9.2 ms, 2.2 / 5.4 ms |
| Call log, a project without calls, any time | | 290 / 765 ms |
| Migrations 014 and 015 | | within the 18 s of migrations 010 to 015 |

The writes lose about 5 % of their throughput. A project without calls is not answered from the
GIN index alone: the planner reads the range by time and filters, which stays under a second at a
tenth of the size but grows with the single calls kept. The history of the load test carries no
metadata, so the FOCUS numbers show the cost of the view for daily sums without it; daily sums with
metadata call `focus_key_tags` once each. A first version that merged the pairs in a subquery of the
view made the preview 2.7 times and the export about twice as slow, because the correlated subquery
kept Postgres from planning the view in parallel.

## Daily sums by key metadata (issue #132)

Migration 016 puts `tags` into the primary keys of `journal_daily` and `journal_monthly`, so a change
of a key's metadata during a day gives a daily sum of its own; calls without metadata sum under `{}`.
It adds `journal_daily.tags` as a new column with that default, copies the pairs of the daily sums
that migration 014 tagged, drops the old column and `tags_at`, and rebuilds both primary keys;
`focus_token_charge` moves to the new column in the same transaction and calls `focus_key_tags` only
for daily sums whose `tags` are not `{}`. The FOCUS export orders by `Tags` last, so rows that differ
in their metadata alone keep one order.

Measured with `mise run test:scale -- --ci` on 2026-12-15 on an Apple M4 Max shared with other
work, `origin/main` and this branch one after the other:

| Query or phase | main p50 / p95 | by metadata p50 / p95 |
|---|--:|--:|
| Writes alone, one write of 512 | 75 / 187 ms (21,554 entries/s) | 64 / 141 ms (26,776 entries/s) |
| Writes with two dashboard readers | 139 / 247 ms (13,310 entries/s) | 181 / 327 ms (10,751 entries/s) |
| Cost summary of the previous month | 53 / 77 ms | 53 / 77 ms |
| FOCUS row count, previous month | 399 / 466 ms | 280 / 486 ms |
| FOCUS preview, previous month | 1.7 / 2.0 s | 1.7 / 2.5 s |
| FOCUS 1.5 export, previous month, CSV / Parquet | 7.3 / 7.6 s | 6.7 / 7.2 s |
| Key list, current month | 4.2 / 16 ms | 3.9 / 18 ms |
| `journal_daily` / its primary key | 810 / 296 MiB | 825 / 311 MiB |
| Migrations | 18 s for 010 to 015 | 21 s for 010 to 016 |

The writes moved by about a fifth in either direction between the two phases, which is the noise of
the shared host; the write statement and the triggers group by one more column and do no other
work. The primary key grows by the empty object in every entry, about 5 %. Migration 016 alone took
4.2 s on the same history after the load test of `origin/main` had written and tagged the current
month at migration 015 (a second run, `-reuse`), and the monthly sums matched the daily sums
afterwards. A first version that filled the column with an `UPDATE` of every daily sum doubled
`journal_daily` (1.66 GiB) and its primary key (630 MiB), because the key, rebuilt in the same
transaction, kept the old versions of the rows; with the view in a migration 017 of its own, 010
to 017 took 50 s.

## Cost page and follow-ups (issue #110)

The cost page's row count sums the FOCUS rows from `journal_daily` (one per daily sum for the
uncached input, one more for each other token direction with tokens or cost, the rule of the view)
instead of counting the view. The preview keeps the export's order and reads the view only where its
first rows are: a query on `journal_daily` finds the last day, and on it the last caller kind and
caller, that the first rows need, and the preview's query ends there. Migration 018 adds the index
`journal_daily_focus_period` on the views' expression for `"ChargePeriodStart"`
(`day::timestamp AT TIME ZONE 'UTC'`), through which every read of a range of the views reaches
`journal_daily`; before, each one scanned all 13 months of daily sums.

Measured at the full size of the setup above on 2026-12-16 on the Apple M4 Max while other jobs
loaded the host (load average 6 to 22 on 14 cores): one run of `mise run test:scale` on
`origin/main` (15fa9a1), then this branch on the same database (`-reuse`), ten runs per portal
query:

| Query or phase | main p50 / p95 | this branch p50 / p95 |
|---|--:|--:|
| Cost page: FOCUS row count (previous month) | 6.4 s, one run | 85 / 160 ms |
| Cost page: FOCUS preview, 10 rows (previous month) | 19 s, one run | 286 / 489 ms |
| Cost page: summary sums (previous month) | 0.97 / 2.3 s | 0.37 / 0.63 s |
| FOCUS 1.5 export of one month, CSV / Parquet | 109 / 95 s | 50 / 52 s |
| Migration 018 (the index) | | 5.6 s |
| `journal_daily_focus_period` | | 167 MiB |

The export's numbers move with the load of the host: by hand on the same database, without the
index, it took 59 s (CSV) and 53 s (Parquet). Count and preview with filters, ten runs each by hand
on the same database (p50, highest run):

| Filter, previous month | Count | Preview, 10 rows |
|---|--:|--:|
| None | 169 ms, 755 ms | 341 ms, 489 ms |
| One cost centre (804 rows) | 105 ms, 132 ms | 250 ms, 259 ms |
| Keys (232,772 rows) | 97 ms, 121 ms | 239 ms, 243 ms |
| A cost centre without calls | 104 ms, 118 ms | 102 ms, 104 ms |
| A metadata pair, current month (5,786 rows) | 138 ms, 690 ms | 292 ms, 354 ms |

Two alternatives were measured and left: `focus_token_charge` without its `WITH` clause lets
Postgres flatten the view into the query, so the index serves the export's order directly (the
preview in 0.17 s, 0.06 s when ordered by model second), but every `"Tags"->>…` of the order then
builds `Tags` again: the export of one month took 110 s instead of 50 s. With the tags as a
function in `FROM` instead it took 72 s. The preview bounded by day alone, without the caller, took
1.4 s, because it built and sorted every FOCUS row of the first day.

### Index on `journal_monthly (cost_center, month)`

Not added. The chart "Calls without a price" of one cost centre, which took 9.7 s in its one run
in #109, and the other charts with the cost centre filter, ten runs each by hand on the same
database:

| Chart, one cost centre | without the index: runs | with the index: runs |
|---|--:|--:|
| Calls without a price | 0.12 to 0.14 s, first run 1.2 s | 0.2 to 0.3 ms, first run 2.7 ms |
| Cost per cost centre | 0.12 to 0.15 s | 0.2 to 0.5 ms |
| Cost per model | 0.12 to 0.15 s | 0.3 ms, first run 3.9 ms |
| Cost per month | 0.12 to 0.15 s | 0.3 to 0.7 ms |
| Cost per key | 1.5 to 8.2 ms | 0.2 to 0.5 ms |

After a restart of Postgres, without the index, the first run of "Calls without a price" took 1.2 s
again and the others 0.1 s. In the load test runs, three runs per chart, the highest p95 of these
charts was 2.0 s on `main` and 0.88 s, 3.1 s and 1.7 s in three runs of this branch, each time
"Calls without a price" in its first run; the 3.1 s came while the host's load average was over 20.
On GitHub's runner it was 1.0 s. The 9.7 s of #109 did not come back, and every run on a host that
was not overloaded stayed under the limit of 3 s, so the index is not needed to hold it. The index
(31 MiB, 2.7 s to build) would make these charts a thousand times faster but cost a write on every
new monthly sum; add it when a chart with the cost centre filter nears the limit on the database's
own hardware.

### Write path

No change. The capacity measured in #109 stands: 3,021 entries a second with four writers alone
and 1,357 while two dashboard queries run, on the database of the setup above. The enterprise size
writes about 500,000 calls a day, six a second on average. Measure the write path again, with
`mise run test:scale` and the writers and batch size of the installation, before sustained peaks
reach about 500 calls a second, well under the 1,357 with dashboards reading and half of the
1,000 a second proposed as the limit below. A read replica for Superset
([superset.md](superset.md#5-in-production)) takes the dashboards' share off the primary.

The write phases of the runs above (4 writers, 30 s each) moved with the load of the host rather
than with the branch: 1,434 and 666 entries a second on `main`, 3,737 and 1,314 on this branch,
whose index adds one entry for each new daily sum.

### Weekly full-size run

The first scheduled run on GitHub's `ubuntu-24.04` runner, on 2026-12-14 at commit 42a9c73
(migrations up to 013), passed in 28 minutes of the job's 150; writing the history took 771 s and
the migrations 275 s. Against the full size above it measured the cost page's row count at 13 s and
the preview at 31 s, the FOCUS export of one month at 122 s (CSV) and 124 s (Parquet), over the
120 s proposed, the charts at p95 1.3 s at most, and the writes at 5,956 entries a second alone and
3,140 with dashboards reading. The run has no limits; read its report in the job's summary.

## Usage view (issue #138)

The page Usage ranks the monthly sums of a range of months by person, cost centre, key, agent or
model (`journal.Store.Rank`): one aggregation of `journal_monthly` per row of the dimension, the
totals over it and a page of 51 rows by cost, tokens or requests behind a keyset cursor; then, for
the page's rows only, the previous period's cost and the top model in one query and, for people,
the newest name. Migration 019 keeps the time and name of the newest call in `journal_daily` and
`journal_monthly`, so the people tab no longer looks up each person's newest call in
`journal_event` (the 19 to 33 s of "Totals of every person" below). The load test names the people of the current and the previous month's
monthly sums after the migrations, and its writes carry a name for every person.

Measured at the full size of the setup above on 2026-12-16 on the Apple M4 Max while other work
loaded the host (load average 7 to 11 on 14 cores, a second Postgres container of another task
beside it): one run of `mise run test:scale` on this branch, ten runs per query; a query that took
longer than 5 s ran once:

| Usage query (first page of 50, by cost unless named) | p50 | p95 |
|---|--:|--:|
| People, current month (99,284 rows) | 174 ms | 508 ms |
| People, current month, the page after 10,000 rows | 230 ms | 442 ms |
| People, current month, fewest requests first | 223 ms | 347 ms |
| People, previous month | 306 ms | 1.6 s |
| People whose name or subject holds a text, current month | 225 ms | 1.3 s |
| People of one cost centre, current month | 19 ms | 24 ms |
| Every person, current month (the CSV) | 1.2 s | 2.5 s |
| Cost centres, current month (10,001 rows) | 363 ms | 1.1 s |
| Keys, current month / 13 months | 3.7 / 48 ms | 5.8 / 93 ms |
| Agents, current month | 1.3 ms | 1.7 ms |
| Models, current month | 348 ms | 425 ms |
| Models of the busiest person, current month | 0.8 ms | 2.5 ms |
| People, the 13 months to the current one | 11 s, one run | |
| Cost centres, the 13 months to the current one | 9.0 s, one run | |
| Models, the 13 months to the current one | 6.7 s, one run | |
| Migrations 010 to 019 | 393 s | |

Every tab of one month stays under the limit of 2 s. The limit applies to one month; the ranges of
up to 13 months are accepted as measured here (the owner's decision of 2026-12-16 on #162). The
ranges of 13 months ran once each, cold
and on the loaded host; run again five times each by hand right afterwards on the same database
through `journal.Store.Rank`, with the host's load average at 2 to 6, they took 1.2 s (p50, highest
of five 2.0 s) for people, 0.62 s (0.77 s) for cost centres, 0.56 s (0.59 s) for models, and three
months of people 0.66 s (1.1 s). Their `EXPLAIN ANALYZE` showed the aggregation of 3.9 million monthly
sums in parallel at about 1 s and the query of the page's rows at 0.3 s. The CSV of every person
needs the name, the previous cost and the top model of all of them at once. Migration 019 adds
three columns without a rewrite and fills the last call of the monthly sums from the two weeks of
single calls; the run timed 010 to 019 together, 393 s here and 20 s in a run of
`mise run test:scale -- --ci` the same day. The writes measured 5,410 entries a second alone and 1,894 with two dashboard
readers (one write of 512 at 0.31 / 0.90 s and 0.90 / 2.2 s), within the limits below.

## My usage (RFC #48)

The page My usage reads one person's month with `journal.Store.CallerMonth`: one query on
`journal_daily` for the caller kind `person` and the person's subject within the month, grouped
by day and model, by day, by model and in total (`GROUPING SETS`). The primary key of
`journal_daily` starts with caller kind, caller and day, so the query reads one range of it;
no index or migration was added. "My keys" reads the month's totals of the person's keys only
(`journal.Store.TotalsOf`, `caller_id = ANY(…)` on `journal_monthly` and the newest call of each
through `journal_event_caller`), not those of all 2,000 keys as the key list does.

Measured at the full size of the setup above on 2026-12-16 on the Apple M4 Max, one fresh run of
`mise run test:scale` on this branch (load average 6 to 9 on 14 cores, another Postgres container
of a test beside it), ten runs per query:

| Query | p50 | p95 |
|---|--:|--:|
| My usage: the busiest person by day and model, current month (13 days) | 0.7 ms | 21 ms |
| My usage: the same person 12 months before (14 days) | 1.1 ms | 16 ms |
| My usage: totals of three keys, the busiest among them, current month | 0.9 ms | 6.4 ms |

All three stay far below the 2 s proposed for a page below. The rest of that run: key list 24 ms /
1.7 s, key page 1.3 / 12 ms, cost page summary 0.68 / 3.8 s (one slow run of ten, over the 3 s of the cost page; this branch does
not touch it), row count
0.15 / 0.23 s, preview 0.36 / 0.59 s, totals of every person 36 s (one run); history 917 s,
migrations 264 s; `monthly-equals-daily` without mismatches.

## Filter value lists (issue #148)

The dashboard's filters Gateway and Key metadata read their values from `usage_monthly` as the
cost centre filter does: each groups every monthly sum by `gateway` or by the calculated column
`key_metadata` (`tags::text`) and returns at most 1,000 values. `test/scale/charts` now holds both
queries as Superset 6.1.0 issues them (`gateway-filter-values.sql`, `key-metadata-filter-values.sql`)
beside `cost-centre-filter-values.sql`.

Measured at the full size of the setup above on 2026-12-16 on the Apple M4 Max in one run of
`mise run test:scale`, three runs per chart:

| Filter value list | p50 | p95 |
|---|--:|--:|
| Cost centre (1,000 values) | 606 ms | 890 ms |
| Gateway (1 value) | 1.3 s | 1.4 s |
| Key metadata (8 values) | 624 ms | 625 ms |

All three stay under the 3 s limit for a chart, and no index was added. The synthetic data has one
gateway (`default`), so the Gateway filter returns one row, but its query reads every monthly sum,
as the key metadata list does for its eight sets of metadata.

## Budgets beyond keys (RFC #62)

The Budget column of Usage shows, for the rows of the current page, what the rate limit service
counts this month. For a page of people or applications the portal reads the newest cost centre of
the page's callers from `journal_monthly` (`journal.Store.CallerFacts`, one query) and asks the
service in one `ShouldRateLimit` request with `hits_addend` 0, a descriptor per row, budget
dimension and tier with an amount; a page of cost centres or models needs no journal query. The
service takes any number of descriptors in one request and gRPC's default of 4 MiB a message;
`ratelimit.Client.CheckMany` splits at 1,000 descriptors or 1 MiB, so a page of 50 rows always fits
in one. `hack/test-scale.sh` runs Valkey and envoyproxy/ratelimit `1a27121a` beside Postgres, with
a configuration `test/scale` renders through `budgets.Render`: tiers small and large per person, a
default and 500 cost centre pots, and a default per person in a cost centre, so each person of a page
costs three descriptors.

Measured at the full size of the setup above on 2026-12-20 on the Apple M4 Max in one run of
`mise run test:scale`, ten runs per query, while two kind clusters of other work ran in the same VM
(load average 6 to 8 on 14 cores):

| Query | p50 | p95 |
|---|--:|--:|
| Newest cost centre of the busiest person, current month | 0.5 ms | 4.1 ms |
| Newest cost centre of the first 50 people by cost, current month | 1.0 ms | 9.8 ms |
| Budgets of the first 50 people: their cost centres and the one request (150 descriptors) | 5.2 ms | 7.1 ms |
| Usage, people, current month, first page by cost, without budgets | 213 ms | 330 ms |
| The same page with the budgets of its 50 people | 238 ms | 309 ms |
| Usage, cost centres, current month, first page by cost, without budgets | 525 ms | 1.3 s |
| The same page with the pots of its 49 cost centres | 510 ms | 608 ms |

The Budget column costs about 5 ms a page load beside the page's own query, well within the 2 s of a
month's tab, and runs only for a range of the current month. The load test reads the rendered
configuration from memory, so these numbers leave out what a replica of the portal does once every
15 seconds, when it reads the policies, the ConfigMap `budget-ratelimit-<gateway>` through the API
server and the service's addresses from DNS again: parsing the configuration took 0.5 ms at 500
cost centres (95 KB) and 1.9 ms at 2,000 (380 KB) on the same machine
(`BenchmarkParseRendered`); the read of the ConfigMap was not measured. Since that run a page
asks the service once for its rows, the opened person or cost centre and the organisation budget;
the run above asked for the organisation budget in a request of its own. A rate limit service that does not
answer costs at most one second (`budgets.AskWithin`) before the page shows "not available right
now". The rest of the run: migrations 010 to 021 339 s, history 689 s, FOCUS 1.5 export of one
month 88 s (CSV) and 85 s (Parquet), writes 2,645 entries a second alone and 1,655 with two
dashboard readers; `monthly-equals-daily` without mismatches.

### Budget alerts (#177)

Once a minute the leader reads the cost centres of the month from `journal_monthly` when the
cost-centre budget has an amount for every other cost centre (`journal.Store.MonthCostCenters`), and
asks the rate limit service for every such cost centre's counter, besides the pots with an amount of
their own and the organisation's (`budgets.Usage.Shared`, [alerts.md](alerts.md#budgets-beyond-keys)).
Measured on 2026-12-21 on the Apple M4 Max in one run of `mise run test:scale -- --ci` (a tenth of
the people and cost centres), five runs per query, while other work ran in the same VM:

| Query | p50 | p95 |
|---|--:|--:|
| Cost centres of the month (999) | 5.3 ms | 6.1 ms |
| The leader's minute of budget alerts: those cost centres and 999 counters in one request | 14.6 ms | 16.7 ms |

The full size, 10,000 cost centres, was not run for this; the service gets ten requests of 1,000
descriptors (`ratelimit.Client.CheckMany`) a minute.

### Change of tier (#260)

Every 15 seconds the leader looks for people whose calls of the month name more than one tier. It reads no
calls: the journal's write statement keeps one row per caller, gateway and month in `journal_tier`, and a
partial index holds only the rows with more than one tier. For each such person it asks the rate limit
service for the counters of the other tiers, in as few requests as the pages, and writes only where
something is missing.

Measured on 2026-12-23 on the Apple M4 Max with `mise run test:scale -- --ci` (10,000 people with calls this
month, 100 of them with two tiers), while other work ran on the machine:

| Query | p50 | p95 |
|---|--:|--:|
| The people whose tier changed this month (100 rows) | 0.4 ms | 1.1 ms |
| The leader's round with nothing left to carry over | 3.2 ms | 3.8 ms |

On 100,000 synthetic rows a month, 1,000 of them with two tiers, the first query took 1.1 ms (`EXPLAIN ANALYZE`,
PostgreSQL 19). A carry-over itself is two transactions and two or three requests to the service, one
person after the other; a day on which thousands of people change tier at once was not measured. The write
path showed no cost above the noise of the runs: 24,164 entries a second with a tier on every person's
call, 22,222 without.

## Prices of the page Models (issue #254)

The page reads the prices of the last 28 days (`journal.Store.Prices`): one scan of the daily sums of
those days finds, per model, upstream model and token direction, when the newest call with such
tokens was, and the index `journal_event_model` then leads to that single call. Measured on
2026-12-23 on the Apple M4 Max on a throwaway Postgres with the limits and settings of the setup
above, holding only 28 days of synthetic rows: 840,000 daily sums and 2.8 million calls of six models,
one of them virtual with a target that one call in 20,000 reached until two weeks before. Eight runs
took 77 to 118 ms, all but a few milliseconds of it the scan. At the full size the same days hold
about 1.8 million daily sums among those of 13 months; expect two to three times as long there, not
measured. `mise run test:scale` measures the query as "models: prices of calls".

## Compression of the Parquet export

The Parquet export compresses every column with Snappy. Measured on 2026-12-23 on the Apple M4 Max
beside other work: 200,000 synthetic FOCUS 1.5 rows of people in the shape of the load test, written
in row groups of 10,000 rows without Postgres, three runs per codec in a process of its own. Time is
the median and includes making the rows; the peak is the highest of the three:

| Codec | File | Time | Allocated | Peak heap in use | Peak heap, two exports at once (one run) |
|---|--:|--:|--:|--:|--:|
| None (before) | 152 MiB | 0.58 s | 561 to 571 MiB | 43 MiB | 77 MiB |
| Snappy | 19.7 MiB | 0.61 s | 650 to 692 MiB | 38 MiB | 65 MiB |
| Zstd, fastest level | 9.7 MiB | 0.63 s | 820 to 990 MiB | 101 MiB | not measured |
| Zstd, default level | 9.7 MiB | 0.66 s | 860 to 955 MiB | 173 MiB | 246 MiB |

Zstd halves the file again, but two exports at once, the default of `focus.maxConcurrentExports`,
then take about half of the chart's memory limit of 512Mi. Snappy needs no more memory than before.
DuckDB 2.0.1, pyarrow 27.0.0 and Polars 2.2.0 read all three files with the same rows and sums. The
export at the full size above was not measured again.

## Limits proposed

For the owner to agree, at the size above on a database of 4 CPUs and 4 GiB:

| What | Limit (p95) |
|---|--:|
| A chart of the shipped dashboard, any time range or cost centre | 3 s |
| Value list of a dashboard filter | 3 s |
| Key list and key page | 2 s |
| Usage page, each tab, one month | 2 s |
| Call log page, any filter and time range | 2 s |
| Cost page: summary, row count and preview together | 3 s |
| FOCUS export of one month | 120 s |
| One journal write of 512 entries while dashboards read | 5 s |
| Journal write throughput with dashboards reading | 1,000 entries a second |
| Migration that rewrites a large table | 5 minutes, named in `CHANGELOG.md` |

`mise run test:scale -- --ci` runs a tenth of the people, cost centres and keys (13 months all the
same) and fails when a p95 is over 10 s for a portal query, 2 s for a chart, 60 s for the export or
5 s for one write while dashboards read, or when `journal_monthly` differs from the daily sums. CI
runs it on every pull request that touches Go or Superset, and the full size, without limits, every
Monday (28 minutes in its first run, see "Weekly full-size run"); its report is in the job's
summary.

## Upgrades

A new pod runs the migrations of a release at start, within `database.migrationTimeout` (one hour by
default, `DATABASE_MIGRATION_TIMEOUT`), and logs each one's start and end with its duration in
seconds. Meanwhile `/healthz` passes, so neither the startup nor the liveness probe ends it, and
`/readyz` fails, so the old pods keep serving. A second new pod waits for that migration within the
same time and logs `waiting for the migration of another instance`. At the full size above,
migrations 010 to 019 took 393 s; raise the timeout for a database far beyond it. `helm upgrade
--wait` gives up after five minutes unless `--timeout` is longer than the release's migrations, and
with `--atomic` it then rolls back and ends the migrating pod; the Deployment reports
`ProgressDeadlineExceeded` after ten minutes without stopping it.

## Sizing

Three sizes for the portal's Postgres, each with the default `journal.eventRetentionMonths` of 1
and, as an option, 13 months of single calls; the daily and monthly sums are kept 13 months in
both (`journal.dailyRetentionMonths`).

The calls a day follow the load test's ratio of about 17 calls per active person, keys,
applications and agents included.

| Size | Active people a day | Calls a day |
|---|--:|--:|
| Small | about 1,000 | about 17,000 |
| Medium | about 10,000 | about 170,000 |
| Enterprise | about 30,000 of 100,000 | about 500,000 |

**Measured** is only the enterprise size of the setup above: 4 CPUs and 4 GiB with
`shared_buffers=1GB` met the proposed limits with 13 months of daily sums and two weeks of single
calls. The sizes of the three relations at that size are measured too (see "Sizes").
**Extrapolated** is everything else: single calls of a whole month from two weeks, linear in the
calls; small and medium as a thirtieth and a third of enterprise, linear in the active people; CPU,
memory and `shared_buffers` beyond the measured point by judgement, not by a run. The load test
runs only at the enterprise size and a tenth of it, so treat small and medium as starting points
and watch the database.

Data in Postgres, from 2.6 GiB of `journal_event` with its primary key and caller index plus
1.6 GiB of the call log's indexes per two weeks, that is about 9 GiB per month of single calls at
enterprise size. At 1 month the journal holds at most two months of single calls (the whole
previous month and, at the end of a month, nearly the whole current one); at 13 it holds up to 14:

| Size | `journal_daily` | `journal_monthly` | Single calls, 1 month | Single calls, 13 months | Total, 1 month | Total, 13 months |
|---|--:|--:|--:|--:|--:|--:|
| Small | 0.3 GiB | 0.05 GiB | 0.6 GiB | 4.2 GiB | 1 GiB | 5 GiB |
| Medium | 3.1 GiB | 0.5 GiB | 6 GiB | 42 GiB | 10 GiB | 46 GiB |
| Enterprise | 9.4 GiB (measured) | 1.5 GiB (measured) | 18 GiB | 126 GiB | 29 GiB | 137 GiB |

Proposed resources for the primary. Requests equal the memory limit, so the database is not
evicted first under memory pressure; the CPU limit leaves room for migrations and exports. The PVC
leaves room for the WAL (`max_wal_size=4GB` above), for a migration that rebuilds `journal_daily`
(012 did) and for temporary files of the FOCUS export:

| Size, retention | CPU request / limit | Memory request / limit | `shared_buffers` | PVC |
|---|--:|--:|--:|--:|
| Small, 1 month | 1 / 2 | 2 / 2 GiB | 512MB | 10 GiB |
| Small, 13 months | 1 / 2 | 2 / 2 GiB | 512MB | 20 GiB |
| Medium, 1 month | 2 / 4 | 4 / 4 GiB | 1GB | 32 GiB |
| Medium, 13 months | 2 / 4 | 8 / 8 GiB | 2GB | 80 GiB |
| Enterprise, 1 month | 4 / 8 | 8 / 8 GiB | 2GB | 64 GiB |
| Enterprise, 13 months | 4 / 8 | 16 / 16 GiB | 4GB | 200 GiB |

Keep the other settings of the setup above in proportion: `effective_cache_size` about three
quarters of the memory, `work_mem=32MB`, `maintenance_work_mem` 512MB from medium on and
`random_page_cost=1.1` on SSDs. At 13 months of single calls, a migration that builds an index on
`journal_event` takes ten minutes or more at enterprise size (see "Call log"); plan the upgrade
window for it.

**Read replica for Superset** at medium and enterprise size, as
[superset.md](superset.md#5-in-production) describes: the dashboard reads only `usage_monthly`,
but its queries on the primary halved the journal's write throughput in the measurement above. A
streaming replica holds the same data, so give it the same PVC as the primary; 1 CPU and 2 GiB
(medium) or 2 CPUs and 4 GiB (enterprise) are enough for the shipped charts, which read the
monthly sums (extrapolated). At small size Superset may read the primary.

## Backup

Back up:

- the Postgres database `portal`: the journal (single calls, daily sums), the sessions and the
  schema's migration state;
- the key Secrets `vk-<name>-<generation>` and the revision ConfigMaps `vk-<name>.v<N>` of the keys
  namespace of every gateway, in remote clusters too. They are the keys and the audit log; the
  Secrets hold hashes of the keys, not the key values, which the portal shows once and never stores.

Derived, no backup of their own:

- the counters of the rate limit store: they hold the spend of the current month and the
  per-minute windows. Nothing rebuilds them from the journal; after their loss every budget counts
  from zero for the rest of the month, while the journal keeps the true spend.
- the FOCUS views `focus_v1_5` and `focus_v1_4`, computed from `journal_daily` on every read;
- the monthly sums `journal_monthly` and `usage_monthly`, kept from `journal_daily` by triggers.
  They are in the database `portal` and come back with it.

Backing up Postgres is the operator's job; the chart runs no database and takes no backups. With
CloudNativePG, for example, archive the WAL and take base backups to object storage
(`spec.backup.barmanObjectStore` or the Barman Cloud plugin), which allows a restore to a point in
time. The key Secrets and ConfigMaps go with the cluster's backup of Kubernetes objects (etcd or a
tool such as Velero); in the keys namespaces, the Secrets carry the label
`app.kubernetes.io/managed-by: agentgateway-portal` and the ConfigMaps
`agentgateway-portal.dev/revision: "true"`.

## Not done here

- Totals of every person (`journal.Store.Totals` of all people, the measurement "people (RFC #48)")
  still looks up the newest call of 100,000 callers one by one (19 s in the run of "Usage view";
  13 to 33 s before). The page Usage does not use it: it reads the last call that migration 019
  keeps in the monthly sums. The key list keeps `Totals`, which also returns the client of each
  key's newest call; at 2,000 keys it stays fast.
