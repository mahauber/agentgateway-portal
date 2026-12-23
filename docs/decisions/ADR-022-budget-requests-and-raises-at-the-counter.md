# ADR-022: Budget requests and raises at the counter

## Status

Accepted

Amends [ADR-016](ADR-016-budget-amounts-in-configmaps-rendered-for-the-rate-limit-service.md),
whose portal only asked the rate limit service without counting: the portal now also lowers a
counter, as negative hits, for an admin's raise. Amends
[ADR-014](ADR-014-mine-a-read-only-page-for-every-signed-in-person.md) and
[ADR-015](ADR-015-owners-keep-their-keys-on-mine.md): My usage lets a person ask for more budget.

## Date

2026-12-21

## Context

RFC [#62](https://github.com/mahauber/agentgateway-portal/issues/62) listed budget requests by
people and raises at the gateway's counter as features; the first release of it (ADR-016) built
the amounts. The owner's amendment of 2026-12-21 on RFC #62 decided slices 2 and 3, implemented
under [#157](https://github.com/mahauber/agentgateway-portal/issues/157): a person who used up a
budget on the 20th asks for more on My usage, an admin grants it as a credit for the rest of the
month or declines it, and every step is in the audit log.

The Envoy rate limit API has `RateLimitDescriptor.is_negative_hits`: the descriptor's
`hits_addend` is taken off the counter instead of added. envoyproxy/ratelimit implements it since
commit `17b1956` (2026-08-12), which the required minimum `ce84dae` contains. In its Redis cache
(`src/redis/fixed_cache_impl.go`, `limiter.DecrementScript`, read at `1a27121a`) a negative hit
runs a Lua script that subtracts and floors at zero, leaves a counter that does not exist alone,
skips the local over-limit cache, and answers OK with the limit and what remains. The counter key
is the domain, every entry's key and value and the window, never the limit. The Go types of
go-control-plane v1.40.0, which the portal uses, carry the field.

## Decision

- **A request** names the person's own budget of the current month, as My usage lists it (a
  descriptor with the person's entry, such as the tier per person), or a key the person owns
  (`identity.Contact.Includes`, the key not ended or expired, with a monthly budget), with an amount
  and a reason. The person comes from the sign-in alone. One open request per counter and month;
  open requests of a past month show as expired and can no longer be granted or declined.
  Cost-centre and organisation budgets are raised by admins directly.
- **An admin decides**: declines with a reason, or grants as a raise, the full amount or less with
  a reason. A raise without a request credits any budget of the policies (each entry's value) or a
  key, with a reason. All of it is admin-only.
- **A raise is one `ShouldRateLimit`** with the target's descriptor exactly as the gateway sends
  it and `is_negative_hits` with `hits_addend` the credit in budget units. A budget of the policies
  sends its entries; a key sends the key policy's budget descriptor (the one entry `apiKey.name`, the
  limitOverride of `monthly_budget_units`) with the override the chart's expression yields: the
  key's units for a hard budget, the largest counter otherwise. The key policy is
  `gateway.policyName`; its rate limit Service gets the budgets' configured address when it is the
  budget policies' Service. The counter lives in the service's shared store, so one replica takes
  the credit: the one that answered the read.
- **The cap is the counter.** The portal reads the counter first (`hits_addend` 0): the limit less
  what remains. When the counter stands above the limit it reads again with the largest limit as an
  override (since 2026-12-23, #260; before, the limit was the cap then). The credit is the smaller of what
  the admin asked and that counter less the credits of the same counter and month still pending,
  so the counter never goes below zero; with nothing left the raise is refused (409
  `nothing_to_credit`). A credit above the cap is cut to it and the answer says so (`capped`). The
  check and the pending row are one transaction under an advisory lock per counter and month, so
  two admins at once cannot both pass the cap.
- **States**: a raise is `pending` from the check until the service answers, then `applied` (with
  what remains), `failed` when nothing was credited (an answer without a limit, or the month ended
  before the credit was sent, which the portal checks and then does not send), or `unknown` when
  the call failed after the credit may have been sent. From the pending row on, the write runs under
  `context.WithoutCancel` and a timeout. The leader marks a raise still pending a minute after it
  began as `unknown` (the portal stopped, or could not record the answer). Unknown units keep being
  subtracted from the cap of that counter and month, as pending ones are, so a second raise cannot
  take the counter below what it would be had both landed. An applied raise for a request grants the
  request; a failed or unknown one leaves it open for another grant or a decline.
- **Repeats**: `POST /api/v1/raises` takes an optional `Idempotency-Key`; the same key on the
  gateway answers the first raise and credits nothing. The UI sends one per Credit dialog and keeps
  it after an unknown outcome. Chosen over refusing an identical raise within a window, which would
  also refuse a deliberate second credit of the same amount.
- **A key's status after a raise**: `spend_month` stays the journal's sum; `credited_month` shows the
  applied raises of the month, and the status, used share, budget warning and the gauge
  `keys_budget_warning` take them off the spend, as the counter does. Chosen over showing the
  journal's status with a separate credit, because the status then says what the gateway does.
- **Storage** (journal migration 022): the tables `budget_request` and `budget_raise` are events,
  not configuration (ADR-016). The audit log `budget_audit` gains the kinds `request`, `decline`
  and `raise`, the columns `target_kind`, `request_id`, `raise_id`, `result` and `error`, and stays
  append-only. A raise's row records the credit and, as the previous amount, the counter before it;
  a failed raise has its row with the result `failed`.
- **Notification**: a new open request of the current month alerts the admin channel once (rule
  `budget_request`), linking to the page Budgets. The person sees the state on My usage; there are
  no personal notifications.
- **A raise ends with the month**, because the next month's counter has another key. Amounts, the
  journal and FOCUS stay as they are.

## Rationale

- Decided by the owner on 2026-12-21: own budget and own keys, admin channel and the state on My
  usage, a credit for the rest of the month capped by this month's use, an admin may grant less.
- Negative hits change the counter the gateway decides by through the service's API; direct writes
  into the store would need its key format, which is not an interface, and access past its
  NetworkPolicy (RFC #62, decisions of 2026-12-14).
- Reading the counter before the credit makes the cap exact for what the gateway counts, including
  earlier raises, which already lowered it.

## Alternatives considered

### A permanent personal amount

- GitHub's request flow raises a person's budget for good. Rejected by the owner: an exception for
  one person is a raise that ends with the month; a person gets more for good through another tier.

### The cap from the journal

- The RFC's body capped by the journal's use of the month minus earlier raises. The journal rounds
  differently and does not see the counter's overshoot; the amendment reads the counter instead.

### Refusing a credit above the cap

- Cutting it to the cap and saying so lets an admin grant as much as possible in one step; the raise
  records both what was asked and what was credited.

## Consequences

- The portal can lower any counter of the domain at the rate limit service; only admins can make it,
  and every credit has an audit row.
- The service must not use its local cache (`LOCAL_CACHE_SIZE_IN_BYTES`, 0 by default): an
  over-limit entry there keeps refusing calls until the window ends, a credit notwithstanding (read
  in `fixed_cache_impl.go`).
- A credit for a person sends the tier the person used, as My usage shows it; a person whose tier
  changed gets the credit on the tier the request named.
- An unknown raise may have credited nothing; its units still lower the cap for the rest of the
  month, which errs on the side of the counter never going below zero.
- The alert rule `budget` keeps the journal's spend; a threshold that alerted this month does not
  alert again after a raise.
- A raise of a key needs the gateway's budgets to be controlled by the portal (`budgets.enabled`),
  for the rate limit service's address and NetworkPolicy, and a key policy whose budget descriptor
  the portal can send.
