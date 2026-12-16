# ADR-004: The journal reads the gateway's OTLP access log

## Status

Accepted

## Date

2026-12-14

## Context

The design approved on 2026-12-11 records every model call from the gateway's access log, sent
over OTLP/HTTP to the portal's port `:4318/v1/logs` and written to Postgres as the journal
([design.md](../design.md#journal-and-focus)). The journal was ported from the platform this
portal was extracted from, which received the same log. A priced call travels agentgateway →
OTLP/HTTP → (an OpenTelemetry Collector, optional) → the portal → Postgres.

RFC [#23](https://github.com/mahauber/agentgateway-portal/issues/23) (2026-12-11) named the costs
of that path:

- agentgateway's OTLP exporter retries 429, 502, 503 and 504 within its export timeout and then
  drops the batch (AGENTS.md, Traps). Without a collector in between, records the portal cannot
  take for longer than that are lost; a collector is one more component to run.
- The OTLP port is a surface of its own; the limits of
  [#15](https://github.com/mahauber/agentgateway-portal/issues/15) bound what one request may cost,
  and the port has no authentication (ADR-001, ADR-003).
- The attributes the journal needs are configured on the gateway's access log by hand
  ([gateway.md](../gateway.md)); a missing attribute degrades the data without an error.

agentgateway 1.8 also contains a request log store that writes every request to Postgres. The RFC
asked whether it could replace the OTLP intake. A spike on a throwaway kind cluster with
agentgateway 1.8.1 answered on 2026-12-14 (the RFC's comment "Spike result"; "read" means in the
source at `v1.8.1`, "tried" on that cluster):

- The store runs in Kubernetes mode (tried); it is switched on through
  `AgentgatewayParameters.spec.rawConfig`.
- It keeps everything the journal needs, the cost per direction without the journal's extra
  attributes, but as `double precision`. Cast to `numeric` per part, it matched the journal's sums
  to the last digit; summed as doubles, it drifted (tried).
- A batch that fails is dropped whole after the pool's 30 s timeout, without a retry or a metric
  (read; tried: 272 of 1230 calls lost in a 60 s freeze of Postgres, while the OTLP path lost 534).
  Killing a proxy lost nothing in the store and 16 of 4259 calls on the OTLP path.
- A proxy does not start while its log database is unreachable, and every start runs the store's
  migrations, which need `CREATE` on the schema and, for a later `ALTER TABLE`, the table's owner
  (tried).
- In Kubernetes mode there is no switch that keeps prompts out of the store: one access log
  attribute that reads the prompt made the store keep it (tried).
- The store deletes nothing and is not partitioned (read). A row takes about 2.9 KB with its
  indexes, against about 390 bytes in `journal_event` (tried). Refused calls are stored too.
- Nothing says the schema is stable (read); it changed once since June 2026, additively.

## Decision

- **The journal's source is the access log the gateway exports over OTLP/HTTP.** The portal takes
  protobuf records, plain or gzip, on `:4318/v1/logs`, with the attributes of
  [gateway.md](../gateway.md); the chart's optional access log policy renders that export. The
  bounds of #15 stay.
- **agentgateway's request log store is not used** while a supported agentgateway version lacks
  any of the three conditions the spike named:
  1. a proxy starts and serves while its log database is unreachable;
  2. a failed batch is retried or split instead of dropped whole, and dropped records show in a
     metric;
  3. `database.llm: metadata` can be set in Kubernetes mode, so that a policy attribute cannot put
     prompts into the store.
- Once they hold, a new RFC "journal import from agentgateway's request log" decides the switch.
  The spike outlined it: the portal reads `request_logs` with a read-only role and writes
  `journal_event` itself, so the journal's tables, the FOCUS views and
  [compatibility.md](../compatibility.md) stay as they are; the OTLP intake stays for one minor
  version beside the import.

RFC #23 stays open for that follow-up.

## Alternatives considered

### agentgateway's request log store as the source

- Pros: no OTLP port and no collector; no attributes for the cost per direction; in the spike it
  lost fewer calls than the OTLP path under a database outage and none when a proxy was killed.
- Cons: the three conditions above; the schema is internal to agentgateway, so the journal and
  the FOCUS views would depend on another project's internals; every proxy holds credentials of the
  billing database; costs arrive as doubles; about seven times the space per call, with no
  retention.
- Deferred, not rejected: the switch waits for the conditions.

### The store's analytics API

- Rejected by the spike: it is served only on the proxy's admin listener on the loopback address,
  without authentication, and needs read rights the least-privilege writer does not have. Reading
  the tables with SQL is the way, should the store be used.

### The proxies' stdout access log in Loki

- Named in #23 as an additional, complete request log beside the journal, not as its source; not
  pursued.

## Consequences

- Each gateway's access log policy must carry the journal's attributes. Setting
  `accessLog.otlp.attributes` replaces them for the export ([gateway.md](../gateway.md#export)).
- Calls are lost when a batch cannot be delivered within the exporter's timeout, for example while
  Postgres is down or no portal pod is ready; 400 and 413 are not retried at all. A collector with
  a queue in front of the portal narrows the gap; the chart does not ship one.
- A batch retried to another replica is written once: the journal deduplicates by trace and span
  id, with a hash of the record as fallback (ADR-008).
- The OTLP port stays without authentication, admitted by the NetworkPolicy only from the
  collector or the gateway; authenticating it is
  [#114](https://github.com/mahauber/agentgateway-portal/issues/114).
- The journal never sees a prompt or an answer: the export carries only the configured
  attributes.
- A change of the source later is a contract change under [compatibility.md](../compatibility.md)
  and needs its own RFC and ADR.
