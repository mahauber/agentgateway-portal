# ADR-005: Key budgets through the rate limit service, sized per request

## Status

Accepted

Amended by [ADR-016](ADR-016-budget-amounts-in-configmaps-rendered-for-the-rate-limit-service.md) on
2026-12-16 for budgets beyond keys: the portal renders the rate limit service's configuration of
them and asks the service for their amounts. Key budgets stay as decided here.

## Date

2026-12-11

## Context

A virtual key carries a monthly budget in euro and optional requests and tokens per minute
(ADR-001). agentgateway enforces such limits with a global rate limit: for each request it sends
descriptors, built by CEL expressions of an AgentgatewayPolicy, to a rate limit service over gRPC
(`ShouldRateLimit`), and the service counts them in its store. The service the product works with
is `envoyproxy/ratelimit`. A descriptor of unit `Tokens` with a cost expression debits the
counter by a call's cost after the response.

The service's configuration, its domain and descriptors with their limits, is a file the operator
owns ([gateway.md](../gateway.md#checking-the-rate-limit-service)); the portal has no rights
outside the keys namespace. An entry there changes only with a change of that configuration
([#62](https://github.com/mahauber/agentgateway-portal/issues/62), Motivation).

Verified on kind with agentgateway 1.8.0 on 2026-12-11 ([design.md](../design.md#verified-on-kind-with-agentgateway-180-2026-12-11)):
a `limitOverride` on a global rate limit descriptor reads key metadata
(`'{"unit":"minute","requestsPerUnit": int(apiKey.limit)}'`: 3 calls, then 429, although the
service's configuration said 1000), and a metadata change of a key Secret reaches the gateway
within about one second.

## Decision

- **The limits travel with each request.** The key policy sends the descriptor
  `virtual_key = apiKey.name` with unit `Tokens`, the cost
  `int(math.round(llm.cost.total * <unitsPerEuro>.0))` and a `limitOverride` of unit month from
  the key's `monthly_budget_units`. Optional `Requests` and `Tokens` per-minute descriptors take
  their overrides from the key's limits, with a large `unlimited` value for keys without them. The
  details are in [design.md](../design.md#gateway-side) and [gateway.md](../gateway.md).
- **The rate limit service has no entry per key.** It needs the domain and the descriptor keys
  only; every amount comes from the key Secret's metadata. A new key or a changed budget takes
  effect as fast as the Secret reaches the gateway.
- **Budgets are counted in units** of `keys.unitsPerEuro` (default 100,000, one unit = €0.00001);
  a key stores its budget in units.
- **The gateway enforces, the portal writes metadata.** The portal neither reads nor writes the
  rate limit service or its store. It shows each key's spend from the journal.
- **The chart renders the key policy optionally** (`gatewayPolicy.enabled`, off by default), with
  `failureMode: FailClosed` by default; an operator who owns the policy copies the snippets.

The budget modes `soft` and `throttle` of
[#97](https://github.com/mahauber/agentgateway-portal/issues/97) (pull request #111, 2026-12-14)
use the same mechanism: `soft` sizes the override at the largest value, `throttle` adds two
`Requests` descriptors and needs the service's `quota_mode` ([gateway.md](../gateway.md#budget-modes)).

### Future work, not decided here

RFC #62 (open, `pending-decision`) extends budgets to people, cost centres and tiers, with
amounts set in the portal, raises as credits at the counter and a reconciliation. The owner's
decisions on 2026-12-14 in that RFC put raises through the rate limit service as negative hits and
the amounts into a configuration of the service that the portal renders; the RFC's spike of the
same day recommends nested descriptors without `limitOverride` for per-person counters, which also
avoids the service's memory per override value (below). That RFC gets its own ADR when it is
accepted; this decision covers keys.

## Rationale

Confirmed by the owner on 2026-12-16:

- A budget change takes effect at the gateway within about one second, with the key Secret
  (ADR-001), without writing and reloading the rate limit service's configuration.
- The portal writes nothing but the key to size its budget (ADR-009).

## Alternatives considered

### An entry per key in the rate limit service's configuration

- Cons, as recorded: every key change would be a change of the operator's file, which the portal
  has no rights to; a ConfigMap holds at most 1 MiB, about 9,300 plain entries, and a
  configuration that the service refuses at a reload shows only in its log (#62, spike of
  2026-12-14).
- Not chosen: the design of 2026-12-11 sizes keys by `limitOverride`, for the reasons above.

### The portal switches a key when the journal says its budget is used up

- Considered for the budget modes in pull request #111: the portal would flip key metadata from a
  loop when the journal shows the budget used up.
- Not chosen there: the journal lags behind the gateway, and the loop would write Secrets and
  audit rows. The gateway-only design needs the service's quota mode instead.

## Consequences

- A rate limit service is a requirement for budgets and per-minute limits. With `FailClosed`, every
  call through the key policy fails while the service cannot be reached; `FailOpen` lets calls
  through uncounted.
- `requestsPerUnit` is a `uint32` in agentgateway and in the service, so a key's monthly budget
  is at most 4,294,967,295 units, €42,949.67 at the default unit (#62 spike; `soft` uses that value).
- A descriptor whose entry or `limitOverride` fails to evaluate is dropped without an error, and
  the call is not counted on it (agentgateway v1.8.1, read in pull request #111). The chart's
  expressions guard the optional metadata they read with `default()`.
- The service keeps stats counters for each distinct descriptor value that carries an override,
  until it restarts: memory grows with the number of keys that call (#62 spike: 195 MiB of heap with
  50,000 distinct values and overrides, 77 MiB without).
- The counter is debited after the response with the cost rounded to whole units; the call that
  crosses the budget passes, and the counter runs a little ahead of the journal's exact sum. The
  portal's spend figures and statuses come from the journal; the gateway decides from the counter.
- The counters live only in the service's store; nothing rebuilds them from the journal
  ([scale.md](../scale.md#backup)).
- The portal cannot check the service's configuration; it warns when an offered budget mode is one
  no descriptor of the key policy reads, and the rest is a manual check
  ([gateway.md](../gateway.md#checking-the-rate-limit-service)).
