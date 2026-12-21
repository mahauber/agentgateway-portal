# ADR-021: Alerts for budgets beyond keys, per budget in the values

## Status

Accepted

Amends [ADR-013](ADR-013-alerts-to-channels-per-key.md), which sent alerts about keys to the key's
channel and only lost prices to the admin channel: the budgets that many share now alert as well, to
a channel their budget names in the values or to the admin channel.

## Date

2026-12-21

## Context

The alerts of [#91](https://github.com/mahauber/agentgateway-portal/issues/91) cover keys and lost
prices. RFC [#62](https://github.com/mahauber/agentgateway-portal/issues/62) added budgets beyond
keys ([ADR-016](ADR-016-budget-amounts-in-configmaps-rendered-for-the-rate-limit-service.md)): an
organisation-wide emergency cap, a pot per cost centre or model, and tiers per person, each counted
by the rate limit service. When the organisation's or a cost centre's pot nears its amount, everyone
counting on it is about to get 429, and nobody is told until it happens.
Issue [#177](https://github.com/mahauber/agentgateway-portal/issues/177) asked for alert rules for
those budgets, with thresholds as for keys, sent to the admin channel or a channel set per budget.
The owner approved the design on 2026-12-21.

## Decision

- **Three rules**: `organisation_budget`, `cost_center_budget` and `model_budget`, for the budget
  dimensions whose one entry is the organisation, a cost centre or a model. Tiers per person and
  budgets per person in a cost centre do not alert.
- **The counter is the truth**: the leader asks the rate limit service once a minute, in one batched
  `ShouldRateLimit` with `hits_addend` 0, for the organisation's counter, each value with an amount
  of its own and, when the dimension has a default ("every other cost centre"), each value with
  calls through the gateway this month in the journal. An alert fires when `used` reaches a
  threshold's share of the amount; an amount of 0 is a block, not a budget nearing its end, and
  never alerts.
- **Channel and thresholds per budget dimension in the Helm values**: `budgets.alerts` and
  `gateways[].budgets.alerts`, keyed by the dimension's entry names joined by `/`, each with an
  optional `channel` of `alerts.channels` and optional `thresholds`. A budget without a channel
  alerts to `alerts.adminChannel`, one without thresholds at `alerts.budgetThresholds`, and
  `thresholds: []` turns it off. The page Budgets shows the result read-only.
- **Dedup as for keys**: one alert per rule, gateway, budget and value, threshold and calendar month
  (UTC) of the leader's clock, recorded in the table `alert` with the subject
  `["<dimension>","<value>"]`, a JSON array that entry names and values of any characters cannot
  confuse; no migration.
- **No budget alerts in the first two minutes of a month (UTC)**: the rate limit service starts a
  new counter by its own clock, and a counter of the old month read just after midnight would count
  for the new month and keep its real crossings quiet.
- **One evaluation is bounded**: 50 seconds, at most 100 sends, none started with less than 15
  seconds left; the alerts of keys and lost prices go before those of budgets, and the rest waits for
  the next minute, counted in `alerts_deferred_total`.
- **When the service does not answer**, that gateway's budget alerts wait for the next minute; the
  key and price alerts are sent regardless, and the error is logged. A name in `budgets.alerts` that
  no budget has is logged once and shown on the page Budgets.

## Rationale

- ADR-016 keeps in the values what changes seldom and moves into the portal only what must change
  without a deploy. Where a budget's alerts go changes as seldom as the alert channels themselves;
  the amounts, which change often, stay on the page Budgets.
- A channel per budget dimension needs no API write, no audit row, no field in the ConfigMap of
  amounts and no migration, and keeps ADR-013's "no channel per cost centre": the cost-centre budget
  as a whole names one channel.
- The rate limit service decides whether a call gets 429, so the alert reads the same counter. The
  journal's sum differs from it by the rounding and the debit after the response.
- A tier budget is a counter per person; asking for each of 30,000 people a minute and sending
  admins a message per person would drown the channel, and a person has no channel of their own.

## Alternatives considered

### A channel and thresholds per amount, set on the page Budgets

- Pros: a cost centre's team can get its own channel; the setting lives beside the amount.
- Cons: fields in the ConfigMaps of amounts, the `PUT` body, the hand-edit takeover, and an audit
  kind with a migration; it reverses ADR-013's "no channel per cost centre".
- Not chosen.

### One setting for every budget

- Pros: the simplest configuration.
- Cons: the organisation's cap and a cost centre's pot often concern different people; #177 asks
  for a channel per budget.
- Not chosen; it remains the default, the admin channel at `alerts.budgetThresholds`.

### Alerts for tiers per person

- Pros: a person near the tier's amount would be warned.
- Cons: a counter per person and tier asked every minute, thousands of admin messages, no person
  channel. My usage already shows a person's own budgets.
- Not chosen.

### The journal's spend instead of the counter

- Pros: no request to the rate limit service.
- Cons: differs from what the gateway decides by, and a default amount covers cost centres the
  portal would have to reproduce.
- Not chosen.

## Consequences

- An installation with `alerts.adminChannel` and budgets gets budget alerts there without further
  configuration; `thresholds: []` per budget turns them off.
- Each minute the leader reads the cost centres and models of the month from `journal_monthly`
  for each dimension with a default, and asks the rate limit service for every such value; the load
  test measures both ([scale.md](../scale.md)).
- A crossing in the last minutes of a month may not alert: the counter starts again on the 1st, and
  the first two minutes of a month are left alone.
- With thousands of due alerts, for example cost centres under an "every other" amount whose
  channel fails, the alerts go out over several minutes, 100 a minute at most.
- The rule values and the webhook fields `budget`, `value`, `amount`, `used` and `currency` are contracts of
  [compatibility.md](../compatibility.md), and `budgets.alerts` a Helm value.
