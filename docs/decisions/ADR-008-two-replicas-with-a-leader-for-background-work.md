# ADR-008: Two replicas, with a leader for the background work

## Status

Accepted

## Date

2026-12-11

## Context

The portal is one process that serves the UI and API, takes the gateway's access log for the
journal and runs background loops (ADR-001). The gateway sends its access log all the time; a
batch the portal cannot take within the exporter's timeout is lost (ADR-004). Admins sign in
through OIDC and hold a session.

Issue [#9](https://github.com/mahauber/agentgateway-portal/issues/9) asked for "a controller-runtime
manager restricted to the keys namespace, with leader election for the cleanup loop" and for
sessions in Postgres. Pull request #10 (2026-12-11) built the binary and the chart with two
replicas, a PodDisruptionBudget and the rolling update below; pull request #50 documented the
values, the topology spread among them. The design names the owner's quality bar, "no
vulnerabilities, no races", and handles races by `resourceVersion`, the Lease, Postgres
constraints and tests that run actions concurrently ([design.md](../design.md#architecture)).

## Decision

- **Two replicas by default** (`replicaCount: 2`). Every pod serves the UI, the API and the OTLP
  intake.
- **One leader for the background work.** controller-runtime elects it by a Lease in the default
  gateway's keys namespace and releases the Lease on shutdown. Only the leader runs the cleanup
  loop of each gateway and the hourly journal maintenance; every pod also runs the maintenance once
  at start. Each write sequence of the loop, once started, runs to its end within 30 seconds, also
  when the leader shuts down or loses the Lease, and its revisions are written so that a second
  leader does not repeat them ([design.md](../design.md#background-loop)).
- **Sessions live in Postgres** (`auth_session`, under the SHA-256 of an opaque cookie), so any
  pod serves any signed-in request.
- **Journal writes are idempotent.** A record is identified by its trace and span id, or a hash of
  the record without them; a record already written is skipped, and only new ones reach the sums
  (ADR-006). A batch retried to another pod is counted once.
- **Key writes use optimistic concurrency**: `resourceVersion` on the Secrets and ConfigMaps, and
  `If-Match` on the API's writes.
- **The chart keeps pods available**: a PodDisruptionBudget with `minAvailable: 1` above one
  replica; topology spread over zones and nodes (`ScheduleAnyway`); a rolling update with
  `maxUnavailable: 0` and `maxSurge: 1`; a `preStop` sleep of 5 s while the endpoints drop the pod,
  and a grace period of 40 s for draining and the manager's stop. `/readyz` waits for Postgres and
  the Kubernetes cache.

## Rationale

Confirmed by the owner on 2026-12-16:

- The portal takes the gateway's access log, and the exporter drops a batch it cannot deliver
  after a few retries (ADR-004). With one pod, every rollout or eviction would lose calls and leave
  gaps in the cost data.
- The leader keeps the background loops, such as cleanup, from running twice.

## Alternatives considered

None are recorded.

## Consequences

- Postgres is shared by all replicas. While it is down, `/readyz` fails, the intake answers 503
  and the gateway retries within its timeout; the database's own availability and backups are the
  operator's (ADR-012).
- Two releases run side by side during a rolling upgrade. Each binary migrates the database at
  start, so a migration must keep the previous release working; migrations that change the keys of
  the sums are named exceptions ([compatibility.md](../compatibility.md#journal-schema-and-migrations)).
- Metrics are per process. A counter such as `journal_records_unpriced_total` counts only what that
  pod received; gauges that each pod computes on a scrape report the same values on every replica,
  so alerts take `max` over the replicas (AGENTS.md, Traps).
- The Lease needs `get`, `create` and `update` on Leases in the default gateway's keys namespace.
  Remote gateways hold no Lease; their cleanup loops run on the leader in the portal's cluster
  (ADR-003).
- With `replicaCount: 1` the chart renders no PodDisruptionBudget.
