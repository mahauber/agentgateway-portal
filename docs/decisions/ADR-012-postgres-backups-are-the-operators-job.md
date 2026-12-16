# ADR-012: Postgres backups are the operator's job

## Status

Accepted

## Date

2026-12-14

## Context

The portal needs a PostgreSQL database for the journal and the sessions, which the installation
provides ([Quick start](../quick-start.md)); the chart connects to it and runs none. Keys and their revisions are Kubernetes objects in the
keys namespace of each gateway (ADR-001, ADR-003), and the budget counters live in the rate limit
service's store (ADR-005).

Release 0.2.0 (pull request #118, 2026-12-14) lowered the default retention of single calls to one
month (ADR-006) and added two sections to [scale.md](../scale.md): "Sizing", with resources and
volumes for the database at three sizes, and "Backup", with what must be backed up, what is derived
and who does it.

## Decision

- **Backing up Postgres is the operator's job.** The chart runs no database and takes no backups;
  the portal ships no backup or restore tool of its own.
- **What to back up** is documented in [scale.md](../scale.md#backup): the database `portal`
  (journal, sessions, migration state), and the key Secrets and revision ConfigMaps of every keys
  namespace, in remote clusters too, which go with the cluster's backup of Kubernetes objects. The
  labels that select them are named there.
- **What is derived** needs no backup of its own: the FOCUS views, computed on every read; the
  monthly sums, kept from the daily sums by triggers and restored with the database. The rate limit
  counters are not rebuilt from anything.
- The documentation gives CloudNativePG as an example: WAL archiving and base backups to object
  storage, which allow a restore to a point in time.

## Rationale

Confirmed by the owner on 2026-12-16:

- Whoever runs Postgres already backs it up, for example with CloudNativePG and a WAL archive.
- The portal knows neither the storage target nor the retention; a backup of its own would be
  weaker than the operator's and a second one beside it.

## Alternatives considered

None are recorded.

## Consequences

- A downgrade across a release that added a migration needs the database restored from before the
  upgrade: a binary refuses a schema newer than its migrations
  ([compatibility.md](../compatibility.md#journal-schema-and-migrations)).
- A restore with triggers disabled leaves `journal_monthly` behind the daily sums; it is filled
  again as AGENTS.md describes (ADR-006).
- After a loss of the rate limit store, every budget counts from zero for the rest of the month,
  while the journal keeps the true spend ([scale.md](../scale.md#backup)).
- The database and the Kubernetes objects are backed up by different tools, at moments the operator
  chooses.
- Sizing the database, its volume and a read replica for Superset is part of the operator's
  planning; [scale.md](../scale.md#sizing) gives starting points, measured at one size and
  extrapolated at the others.
