# ADR-007: FOCUS as the only export format

## Status

Accepted

## Date

2026-12-12

## Context

The portal's second job is cost data: the journal records every priced model call with its exact
cost per token direction, and exports it for other tools ([design.md](../design.md#product)); the
portal's own pages show keys and one month of cost data at a time.

FOCUS, the FinOps Open Cost and Usage Specification, defines a common column set for cost and
usage data. Issue [#4](https://github.com/mahauber/agentgateway-portal/issues/4) (2026-12-11)
asked for FOCUS 1.4, strictly conformant, and FOCUS 1.5 with 1.5 as the default: 1.5, released on
2026-12-03, defines token columns that 1.4 lacks. The FinOps Foundation's `focus-validator` 2.3.0
cannot load the rules of 1.5 yet.

RFC [#48](https://github.com/mahauber/agentgateway-portal/issues/48), in its first, wider version,
also asked for billing. On 2026-12-12 the owner split it and decided that the FOCUS export is
enough for now, with no separate billing CSV (the RFC's comment of that day and its Proposal,
point 4).

## Decision

- **The export is FOCUS.** Each FOCUS version is one view over the daily sums: `focus_v1_5`
  (migration 007) and `focus_v1_4` (004, 006). `GET /api/v1/focus` serves either as CSV or Parquet;
  without `version` it serves 1.5, with `version=1.4` the strict 1.4 view (#4, pull request #2,
  2026-12-11). Both return the same rows in the same order.
- **One row per daily sum and token direction**: uncached input, output, cache read and cache
  write, with `BilledCost` summing to the journal's exact cost. The column mapping is in
  [design.md](../design.md#journal-and-focus).
- **1.4 stays strict.** Keys that 1.4 does not define carry the `x_` prefix in `SkuPriceDetails`;
  1.5 uses its own keys `ModelId`, `TokenDirection` and `TokenCacheAction`, adds `CredentialId`,
  `PrincipalId` and `RequesterDetails` and, since migration 020, the sub account columns
  `SubAccountId`, `SubAccountName` and `SubAccountType` of the gateway (ADR-003).
- **What FOCUS has no column for goes into `Tags`** under the prefix `agentgateway/`: caller, caller
  kind, client, cost centre, gateway, calls without a price and the key metadata.
- **No separate billing CSV** (owner, 2026-12-12). Tools that need other shapes read the views or
  `usage_monthly` through the read-only role `focus_reader` (ADR-002).
- **Versions are contracts.** Within a view version the columns, their order, types and meaning
  stay fixed by golden files; a newer FOCUS version comes as a new view in a minor release, beside
  the older ones, and an older view stays until the next major release
  ([compatibility.md](../compatibility.md#focus-export)). Before 1.0.0 a minor release may break a
  contract and names the steps under `Changed` in `CHANGELOG.md`; the owner used this on
  2026-12-17 to complete `focus_v1_5` with the sub account columns before it freezes at 1.0.0
  (ADR-003, [#115](https://github.com/mahauber/agentgateway-portal/issues/115)).

## Rationale

Confirmed by the owner on 2026-12-16:

- FOCUS is the FinOps standard that cost tools already read.
- A format of the portal's own would be a second contract to keep stable over releases.

## Alternatives considered

### A billing CSV of the portal's own

- Decided against by the owner on 2026-12-12 in #48: the FOCUS export is enough for now, for the
  reasons above.

### FOCUS 1.4 only

- Rejected in #4: it lacks the token columns of 1.5.

### An OpenCost plugin

- Out of v1 ([design.md](../design.md#product)); ADR-002 records why it was not taken for the
  dashboards.

## Consequences

- The 1.5 export is validated against the rules of 1.4 (`mise run test:focus`) until the validator
  can load those of 1.5.
- The column list of `focus_v1_4` is frozen. `focus_v1_5` was completed before 1.0.0 with
  `SubAccountId`, `SubAccountName` and `SubAccountType` for the gateway by owner decision of
  2026-12-17 (ADR-003, [#115](https://github.com/mahauber/agentgateway-portal/issues/115),
  migration 020), appended after `RequesterDetails`, and is frozen from 1.0.0 on; `CredentialId`
  stays null, since the journal records neither the key generation nor a session.
- A new tag of the portal's own is a breaking change for installations whose
  `keys.metadataNames` hold that name; the current names are refused there.
- Currency, billing account, provider name and gateway display names come from the portal's
  configuration; the views read them from session settings, so a plain query sees the defaults
  (ADR-002).
- Parquet stores costs as `DECIMAL(38, 18)`, rounded; the CSV carries the exact decimal text. The
  export's range is limited by `focus.maxRangeDays` (default 92 days), and concurrent exports are
  bounded ([#15](https://github.com/mahauber/agentgateway-portal/issues/15)).
