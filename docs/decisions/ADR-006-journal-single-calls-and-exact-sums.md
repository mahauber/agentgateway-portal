# ADR-006: Journal of single calls by month, with exact daily and monthly sums

## Status

Accepted

Amended by [ADR-026](ADR-026-export-and-erasure-of-a-person.md) on 2026-12-23: the erasure of a person
moves their daily sums to a random id, and with the triggers the monthly ones, and deletes their single calls. The
sums stay equal; the single calls of an erased person no longer add up to them.

## Date

2026-12-16

## Context

The journal holds what the gateway's access log says about each priced model call (ADR-004).
Its first two migrations come from the platform this portal was extracted from and stay
byte-identical, so that the platform's database carries over
([compatibility.md](../compatibility.md#journal-schema-and-migrations)): `journal_event`, one row
per call, partitioned by range on `occurred_at` with the primary key `(occurred_at, request_id)`,
and `journal_daily`, one row per day and caller, cost centre and model.

Its readers differ in what they need. The FOCUS views, the cost page, the key pages and the
Superset dashboard need sums; the call log, the key page's newest calls and the price losses of
the last seven days need single calls.

The decision grew in four steps:

- [#88](https://github.com/mahauber/agentgateway-portal/issues/88) (pull request #109,
  2026-12-14) measured the journal at 100,000 people, 10,000 cost centres, 2,000 keys and 13
  months, 25.1 million daily sums. The dashboard's charts took 14 s to more than 60 s on the daily
  sums and the FOCUS view. Numbers, hardware and limits are in [scale.md](../scale.md).
- Release 0.2.0 (pull request #118, 2026-12-14) lowered the default retention of single calls
  from 13 months to 1. At enterprise size single calls take about 9 GiB a month with the call
  log's indexes ([scale.md](../scale.md#sizing)).
- [#132](https://github.com/mahauber/agentgateway-portal/issues/132) (pull request #133,
  2026-12-15): since key metadata reached the journal (#92), a daily sum carried the metadata of
  the day's newest call, so a key whose metadata changed during a day charged the whole day to the
  new values in FOCUS and the cost filter.
- [#110](https://github.com/mahauber/agentgateway-portal/issues/110): the triggers of the monthly
  sums roughly halved the write throughput, to 3,021 entries a second alone and 1,357 with two
  dashboard queries running all the time. On 2026-12-16 the owner agreed to keep the write path
  as it is.

## Decision

- **Single calls in `journal_event`, one partition per calendar month in UTC.** The maintenance,
  at each pod's start and hourly on the leader, creates the partitions from the previous month to
  two months ahead and drops those older than `journal.eventRetentionMonths`. The default is 1
  since 0.2.0: the current and the whole previous month, exactly the range the journal still
  accepts records for, so no late record lands in a month about to be dropped
  ([design.md](../design.md#journal-and-focus), Retention).
- **Daily sums in the same statement as the single calls.** The journal's write inserts the calls,
  skips those it already has (`ON CONFLICT DO NOTHING` on the request identity) and adds only the
  inserted ones to `journal_daily`, so the daily sums equal the single calls in exact decimals.
  They are kept `journal.dailyRetentionMonths` (default 13).
- **Monthly sums by triggers.** `journal_monthly` (migration 010) is kept equal to the daily sums
  of each month by statement-level triggers on `journal_daily`, and read through the view
  `usage_monthly`, a stable contract ([compatibility.md](../compatibility.md#monthly-sums)). The
  reasons for triggers over the alternatives below are in
  [scale.md](../scale.md#the-design-and-why).
- **The grain of the sums** is caller kind, caller, cost centre, model, upstream model, client,
  gateway (migration 012, ADR-003) and key metadata. **The metadata is part of the primary key**
  of `journal_daily` and `journal_monthly` (migration 016, `{}` without metadata): a change of a
  key's metadata during a day gives a sum of its own, and the cost of each set of metadata is exact
  in FOCUS, the cost summary and `usage_monthly`.
- **The write path stays as measured.** Its capacity is recorded in [scale.md](../scale.md); it is
  measured again when sustained peaks come above about 500 calls a second (#110).

## Alternatives considered

### Monthly sums as a step of the journal's write statement

- Pros: no trigger; the write costs less.
- Cons: during a rolling upgrade the pods of the previous release write the daily sums with their
  own statement, and the platform's journal writes the same table; a step in the statement misses
  both, and the sums drift until a repair.
- Rejected ([scale.md](../scale.md#the-design-and-why)).

### A refresh job

- Cons: the dashboard is up to an hour behind; each run rewrites about a million rows and needs a
  leader-only runnable.
- Rejected ([scale.md](../scale.md#the-design-and-why)).

### A coarser grain without people

- Pros: month × cost centre × model × caller kind × key would be smaller still.
- Cons: neither the chart "Calls without a price" nor the admin view of RFC #48 could be served.
- Rejected.

### The metadata of the day's newest call on the daily sum

- What migration 014 did. Rejected by #132: chargeback by a metadata tag was wrong for every day
  with a change.

### A cheaper write path

- Pull request #109 named the same upsert as a step of the write statement, or a lighter trigger;
  either loses the guarantee for rolling upgrades.
- Not pursued: the measured capacity is kept (#110).

### Thirteen months of single calls by default

- The default of 0.1.0. Kept as an option (`journal.eventRetentionMonths: 13`) at about seven
  times the space of single calls: up to fourteen months held instead of two
  ([scale.md](../scale.md#sizing)).

## Consequences

- The synthetic month of the load test averages about six calls a second; [scale.md](../scale.md)
  puts the journal's write capacity at more than fifty times a peak of ten times that. Dashboard
  queries on the same database slow its writes more than the triggers do, so a read replica for
  Superset is advised from medium size on ([superset.md](../superset.md#5-in-production)).
- A migration that adds a column to the keys of the sums (012, 016) stops the previous release's
  journal writes during a rolling upgrade: its pods answer the OTLP intake with 503 until they are
  replaced. Migration 010 made writes wait while it summed the daily sums (144 s at 25 million).
  Each such migration is named in `CHANGELOG.md`.
- `TRUNCATE journal_daily`, `session_replication_role = replica` or a restore with triggers off
  bypass the triggers; `journal_monthly` must then be filled again (AGENTS.md, Traps).
- `journal_daily` changes only through the journal's write statement; a hand edit of
  `journal_event` leaves the sums as they were.
- The call log reaches back to the start of the previous month at the default; its answer names
  that time as `kept_from`. Lowering the retention drops partitions at the next maintenance, and
  raising it brings nothing back. An upgrade to 0.2.0 without the value set drops older single
  calls.
- Each set of a key's metadata adds rows to the sums; the empty object in every key grew the
  primary key of `journal_daily` by about 5 % ([scale.md](../scale.md#daily-sums-by-key-metadata-issue-132)).
