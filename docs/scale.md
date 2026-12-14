# Scale

What the journal, the FOCUS views and the Superset dashboard cost at enterprise size, measured with
`mise run test:scale` (`test/scale`, `hack/test-scale.sh`) before and after the monthly sums of
migration 010 (issue #88).

## Setup

- **Data**: 100,000 people, of whom 30,000 call models on a given day; 10,000 cost centres (one in
  fifty people has none); 2,000 virtual keys, 500 machines and 50 agent namespaces; six models (one
  without a price) and six clients. Each active person uses one to three model and client pairs a
  day, each key and machine one or two, each agent namespace up to four. 13 months of daily sums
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
  range (`@month`) and with the cost centre filter (`@cost-centre`). Every query ran with a
  `statement_timeout` of 60 s; a query that took longer than 5 s ran once.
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
| FOCUS 1.5 export of one month, Parquet (4.5 GiB) | 80 s | unchanged, not measured again |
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

13 months of single calls at this rate would be about 60 GiB; the dashboard and the portal's pages
read only the current and the previous month of them.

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

## Limits proposed

For the owner to agree, at the size above on a database of 4 CPUs and 4 GiB:

| What | Limit (p95) |
|---|--:|
| A chart of the shipped dashboard, any time range or cost centre | 3 s |
| Key list and key page | 2 s |
| Call log page, any filter and time range | 2 s |
| Cost page: summary, row count and preview together | 30 s now, 3 s after the follow-up below |
| FOCUS export of one month | 120 s |
| One journal write of 512 entries while dashboards read | 5 s |
| Journal write throughput with dashboards reading | 1,000 entries a second |
| Migration that rewrites a large table | 5 minutes, named in `CHANGELOG.md` |

`mise run test:scale -- --ci` runs a tenth of the people, cost centres and keys (13 months all the
same) and fails when a p95 is over 10 s for a portal query, 2 s for a chart, 60 s for the export or
5 s for one write while dashboards read, or when `journal_monthly` differs from the daily sums. CI
runs it on every pull request that touches Go or Superset, and the full size, without limits, every
Monday; its report is in the job's summary.

## Not done here

- The cost page computes the FOCUS view for the whole month twice, for the row count and for the
  first rows of the preview in export order (7 s and 21 s). Counting from `journal_daily` and an
  export order the planner can take from an index would bring both under a second; both touch the
  export's contract and are left to a follow-up.
- Totals of every person (the admin view of RFC #48) looks up the newest call of 100,000 callers one
  by one (33 s). Keeping the time and client of the newest call in `journal_monthly` would make it a
  read of one month of monthly sums.
- "Calls without a price" of one cost centre took 9.7 s in its one run; an index on
  `journal_monthly (cost_center, month)` would serve every chart filtered by cost centre, at a write
  cost still to be measured.
- The weekly full run on GitHub's runners has not run yet; its numbers will differ from these.
