# ADR-016: Budget amounts in ConfigMaps, rendered for the rate limit service

## Status

Accepted

Amends [ADR-009](ADR-009-the-portal-writes-only-key-objects.md): besides keys, the portal writes the
ConfigMap of its budget amounts and the ConfigMap of the rate limit configuration it renders. Amends
[ADR-005](ADR-005-key-budgets-through-the-rate-limit-service.md), which said the portal neither reads
nor writes the rate limit service: it now asks the service which amount applies. Amends
[ADR-001](ADR-001-keys-as-labelled-secrets-without-a-crd.md) and
[ADR-008](ADR-008-two-replicas-with-a-leader-for-background-work.md) where they list what
Postgres holds: also the audit log of budget amounts.

Note of 2026-12-23 (issue [#243](https://github.com/mahauber/agentgateway-portal/issues/243), RFC
[#242](https://github.com/mahauber/agentgateway-portal/issues/242)): `budget_audit` stays append-only
but for the retention, which deletes its old rows, and those of the requests and raises of
[ADR-022](ADR-022-budget-requests-and-raises-at-the-counter.md), after `keys.auditRetentionMonths`
([budgets.md](../budgets.md#retention)).

Amended by [ADR-026](ADR-026-export-and-erasure-of-a-person.md) on 2026-12-23: the erasure of a person may
also change who acted, the budget's values and the reason in a row of `budget_audit`, nothing else.

Amended on 2026-12-23 (issue [#260](https://github.com/mahauber/agentgateway-portal/issues/260)) with
[A change of tier](#a-change-of-tier), the last slice of RFC #62: the portal debits a counter, too, and
takes a person's tier from an attribute of the access log where the gateway sets it. The owner dropped
the RFC's reconciliation of journal and counter the same day: the journal is the record of cost, and the
counter only decides when calls are refused.

## Date

2026-12-16

## Context

Until now the portal sized and counted budgets for virtual keys only, through a `limitOverride`
from key metadata (ADR-005). Budgets of people, cost centres, tiers and models lived in the
gateway's policies and in the rate limit service's configuration, and changed only with a deploy.
RFC [#62](https://github.com/mahauber/agentgateway-portal/issues/62) asked for amounts that admins
set without a deploy, raises at the counter, a reconciliation of journal and counter, and a
carry-over when a person's tier changes mid-month. The owner accepted it on 2026-12-16 with the
decisions recorded in the issue: the findings of 2026-12-12, the decisions and the spike of
2026-12-14, the tier change of 2026-12-14 and the decisions of 2026-12-16.

The spike of 2026-12-14 measured `envoyproxy/ratelimit` on kind: one domain may be split across files
with `MERGE_DOMAIN_CONFIG=true`, a change of a mounted ConfigMap reloads at run time without a
restart, a refused configuration shows only in the service's log, `requests_per_unit` is a `uint32`,
per-person counters work through nested descriptors without a `limitOverride`, and the service
answers the limit of a descriptor without counting when its `hits_addend` is 0. The owner later put
the scale at "max max max 500" cost centres, a handful of tiers and models.

## Decision

- **Budget dimensions come from the policies.** The portal reads the global rate limit descriptors
  of the AgentgatewayPolicies that `budgets.policies` names. Each descriptor of unit `Tokens` with a
  `cost` and without a `limitOverride` is a budget dimension; the key budget, which carries an
  override, stays on the key page. There are no fixed kinds of budgets: the chart value
  `budgets.entries` only says what each entry name stands for (`caller`, `cost_center`, `model`,
  `tier`, `organisation`) and how the UI labels it.
- **Amounts name values for a prefix of a descriptor's entries**, never the person's entry: an
  amount for `tier = large` sizes one counter per person of that tier. No values is the descriptor's
  default. A person gets more only through a raise in the current month or another tier in the
  identity provider.
- **Amounts live in ConfigMaps, not in Postgres and not in a CRD.** The portal keeps the amounts set
  in it in one ConfigMap per gateway, `budget-amounts-<gateway>`, with the labels
  `app.kubernetes.io/managed-by: agentgateway-portal` and `agentgateway-portal.dev/budget-amounts`,
  and a checksum annotation. It holds only the current amount of each budget; a change applies to
  the current month at once. Defaults from Git come from `budgets.defaults`, which the chart renders
  into `budget-defaults-<gateway>` with `managed-by: Helm`; the portal only reads it. The
  precedence, per descriptor and values:

  | Git (`budgets.defaults`) | Portal | Applies |
  |---|---|---|
  | an amount | none | Git's amount |
  | none | an amount | the portal's amount |
  | an amount | an amount | the portal's amount; the UI shows that it overrides Git's and Git's value |
  | none | none | no limit, unless the descriptor has a default (no values) from Git or the portal, with the same precedence for the default |

  Removing a portal amount brings back Git's value, if there is one. With `budgets.portalManaged:
  false` only Git applies and the UI is read-only.
- **The portal renders the rate limit service's configuration.** The leader renders the defaults and
  the portal's amounts into one ConfigMap per gateway, `budget-ratelimit-<gateway>`, in the service's
  namespace, every 15 seconds, so a change reaches it within 15 seconds, and sets back whatever
  anyone changed in it. It
  validates before writing: values without `*`, units within the `uint32` range, no entry of the
  person, unique keys on each level as the service builds them, and at most 900 KB. The operator
  mounts it beside the service's own file in one projected volume with `MERGE_DOMAIN_CONFIG=true`
  and `RUNTIME_IGNOREDOTFILES=true`; the service reloads it without a restart. Neither ConfigMap is
  ever in Git, so an Argo CD or Flux application must not manage or prune them.
- **The portal confirms each amount** by asking every address of the service, a headless Service's
  replicas, for the amount's limit with `hits_addend` 0, every amount in one request per replica
  and render. The UI shows an amount as saved, active once every replica answers it, or not
  confirmed after two minutes; an unreachable service keeps it not confirmed and the portal asks
  again.
- **Writes are optimistic.** A change reads the amounts, checks that the amount the admin saw is the
  one stored, and writes with the resourceVersion; a conflict caused by a change of another amount
  is tried again, a change of the same amount answers 409.
- **A hand edit of the amounts is taken over or refused.** When the checksum no longer matches, the
  leader checks the ConfigMap: a valid edit is recorded in the audit log, actor "outside the portal",
  for each amount that differs from the newest one the log records, and adopted; an invalid one is
  shown as an error, and the rendered configuration stays as it was.
- **Postgres is a log store only.** It holds the journal, the sessions, the sent alerts and, new, the
  audit log of budget amounts (`budget_audit`, append-only by trigger): who changed which amount,
  from what to what, and why. Raises and carry-overs between tiers are events and go there too.
  Amounts are configuration and stay out of it. Amounts from Git have Git's history.
- **One audit log.** `GET /api/v1/audit` and `/audit.csv` list key revisions and budget amount rows
  together, with a filter by kind.
- **An organisation-wide budget is optional**, an emergency cap: a descriptor with one fixed value
  (`gatewayPolicy.rateLimit.organisationBudget`) that every call through the key policy counts on,
  calls with keys included. The page Budgets shows it as "Organisation" with one amount.
- **Budget use comes from the rate limit service, not from the journal.** The portal asks the
  service for a budget's counter with `hits_addend` 0 and takes used as the limit less what
  remains, the number the gateway decides by. A person's tier is the tier whose counter the person
  used this month, found by asking for each tier value that has an amount of its own; a person
  without use of a tier shows none, and after a tier change each tier with use shows, unless the access
  log names the tier ([A change of tier](#a-change-of-tier)). My usage asks
  for the person's own budgets; Usage asks for the rows of the page it shows, people, applications,
  cost centres or models, in one request with a descriptor per row and budget, and for an opened
  person or cost centre. Past months show no budgets.
  When the service does not answer, the pages show the journal's costs and that the budget is not
  available right now. Decided by the owner on 2026-12-16; it replaced a tier attribute in the
  access log, which repeated the descriptor's tier rule and could drift from it.
- **Own cluster only.** Budgets of a gateway in another cluster (#175) are not controlled.
- **Configuration moves from Git into the portal only when it changes often and must change without
  a deploy.** Budget amounts meet that criterion; the key policy, alert channels, markups, export
  targets and exchange rates do not and stay in Helm values.

### A change of tier

Added on 2026-12-23 (#260), after the owner's decision of 2026-12-14: a person has one budget a month, and
the tier sets only its size. A counter's key holds the tier, so a new tier starts at zero.

- **The access log names the tier** of each call (`portal.tier`), and the journal keeps the tier of a
  person's newest call and those seen in the month (`journal_tier`). The attribute repeats the tier
  rule of the policy, which kept it out of the first decision. A copy that drifts to a name without an
  amount does no harm: such a tier gets nothing.
- **The leader adds what is missing** on the counter of the current tier, for each person with more than
  one tier: the sum over the other tiers of their counter less what was carried onto it, less what
  was carried onto the current tier before. It takes that sum anew every 15 seconds, so a tier someone
  comes back to, a call that ends late and a credit on the old tier all come out right, and it is zero once
  everything is carried. This is once per change, where the decision said once per person, month and
  tier, which would lose what is used in between by someone who comes back to a tier.
- **A counter above its limit is read again** with a limit override of the largest `uint32`. The counter's
  key does not hold the limit, so the answer tells the use beyond the tier's own limit. Raises do the same
  since then, so a credit can cover what came from a larger tier. Only these counters are read so,
  because the service keeps stats, some 2 KB, for every descriptor it ever got with an override.
- **Recorded first**: a carry-over is a row in `budget_carry_over` before it is sent, one unsettled at a
  time per budget, person and month. Without an answer the portal reads the counter a minute later
  and settles the row as applied when the counter holds the units, else as failed. Where the person's own
  calls could explain the counter as well, it counts as applied: adding twice would refuse a person who
  has budget left, leaving it out gives them at most the other tiers' use once more. A credit is
  settled as failed only when the counter stands exactly where it stood, the raises since then added; a
  lower counter shows it, and a higher one leaves it in doubt, so it is not given twice.
- **Refused calls count for the tier.** Someone who comes back to a used-up tier gets 429 there, and no
  call that the journal would record. It takes the tier from such a record, writes only when it is
  another one, and records no call. The operator's filter must export these records.
- **Lost counters are not credited.** Each row holds the person's whole use before credits. When the
  counters and the month's raises explain less than the last row, the store lost counters: the difference
  is recorded without being sent, and the sums go on from the counters as they are.
- **At most four an hour** per person and budget, because two listeners with different rules would
  otherwise change someone's tier with every call.
- **Not carried over**: budgets per tier and person that also have a cost centre or a model, and use from
  before the access log had the attribute.

## Rationale

Confirmed by the owner on 2026-12-16:

- Finance sets amounts monthly; a deploy per amount does not work.
- A CRD for a single use brings a cluster-scoped install, the loss of every amount when the CRD is
  removed, and API versioning. A labelled ConfigMap is the pattern of ADR-001, survives an
  uninstall, and is enough for at most about 500 entries.
- Postgres holds what happened, not what is configured: the audit log, not the amounts.
- One ConfigMap per gateway stays far below the 1 MiB limit at 500 entries, so neither the amounts
  nor the rendered configuration are split.

## Alternatives considered

### Amounts in Postgres

- Proposed in the RFC's body: a table of amounts per month.
- Rejected by the owner on 2026-12-16: Postgres is a log store; the amounts are configuration.

### A CRD `BudgetAmount`

- One custom resource per gateway, descriptor and values, with status conditions and hybrid
  ownership by Helm and the portal; designed and approved on 2026-12-16.
- Rejected by the owner the same day for the reasons above. Should a later configuration meet the
  criterion above and need a CRD, it follows these conventions: one API group
  `agentgateway-portal.dev`, typed resources per concern, ownership by `app.kubernetes.io/managed-by`
  (Helm read-only for the portal), status conditions with `observedGeneration`, the admission policy
  scoping the portal to its own objects, portal changes audited in Postgres and Git's history for
  Helm's, and the CRD as a chart template behind a switch.

### Amounts as CEL maps in the AgentgatewayPolicy

- Rejected on 2026-12-14 (ADR-009): an expression ends at 16384 characters, and Helm or the
  operator owns the policy.

### Sharding the rendered configuration, amounts per month with history

- Recommended by the spike for 10,000 and more values. Not needed at 500 entries; not built.

### Restarting the rate limit service's replicas after a change

- The decision of 2026-12-14. Replaced on 2026-12-16 by the reload at run time, which the spike
  showed to lose no call; the portal needs no rights on the service's Deployment.

## Consequences

- The portal writes two ConfigMaps per gateway besides keys: RBAC grants `get`, `create` and
  `update` on their names, and the admission policy admits only those names with the portal's
  managed-by label, so the portal cannot overwrite the defaults from Git or another ConfigMap.
- The portal talks to the rate limit service over plaintext gRPC and only asks: `hits_addend` 0
  never moves a counter. Its NetworkPolicy needs egress to the service's gRPC port.
- A rate limit service that does not mount the rendered ConfigMap, or whose domain differs from the
  policies', never confirms an amount; the page Budgets shows "not confirmed" and how many replicas
  have not loaded it, the replicas' answers in a tooltip.
- The amounts are as safe as the cluster's ConfigMaps: they are backed up with the cluster's
  Kubernetes backup, like keys, not with Postgres. The audit log is backed up with Postgres.
- The service matches a descriptor's entries level by level, the value before the key alone. The
  portal copies what a descriptor's default sets below a level into every value with an entry of
  its own on that level, so that a cost centre with a pot keeps the default per person.
- The tier rule lives in the descriptor and, for a change of tier within a month, a second time in the
  access log. The portal knows a person's tier only after the person used it this month, and without the
  attribute only for tier values with an amount of their own; a person whose tier changes mid-month then
  starts a new counter at zero.
- The use shown is the counter's, which rounds each call and is debited after the response; it can
  differ by cents from the journal's sum of the calls, and the pages say so under the bar.
- A page of Usage costs one query of the people's newest cost centres and one request to the
  service with a descriptor per row, budget dimension and tier value, at most 1,000 a request;
  about 5 ms a page load at the full size of [scale.md](../scale.md#budgets-beyond-keys-rfc-62).
