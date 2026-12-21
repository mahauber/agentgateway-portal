# ADR-013: Alerts to channels per key, configured in values

## Status

Accepted

Amended by [ADR-021](ADR-021-alerts-for-budgets-beyond-keys.md) on 2026-12-21: the budgets of the
organisation, cost centres and models alert too, to a channel their budget names in the values or
to the admin channel. Key alerts still never go to the admin channel.

## Date

2026-12-16

## Context

Before alerts, the portal said what was about to break only to someone who opened it: the key
list's attention box for budget warnings, near expiries and due rotations, and the cost page and
key page for models that lost their price
([#87](https://github.com/mahauber/agentgateway-portal/issues/87)). Gauges such as
`keys_budget_warning` and `keys_rotation_due`, and the chart's PrometheusRule on
`journal_records_unpriced_total`, reach whoever runs Prometheus and Alertmanager, by gateway, not
the people behind a single key. ADR-010 left sending the rotation reminder to the key's owner to
alerts.

Issue [#91](https://github.com/mahauber/agentgateway-portal/issues/91) asked for alerts on budget
thresholds, keys about to expire, the end of a rotation's overlap and lost prices, to webhooks,
Slack, Microsoft Teams and e-mail, with a channel per cost centre and an admin channel, each alert
once per subject, threshold and month, evaluated on the leader, with a history page and a test
button per channel; it compared LiteLLM (budget alerts in open source) and Bifrost (CEL alert rules
in Enterprise). The owner agreed a first version in the issue on 2026-12-16 and moved e-mail to
[#135](https://github.com/mahauber/agentgateway-portal/issues/135). Pull request
[#144](https://github.com/mahauber/agentgateway-portal/pull/144) built it the same day; the
owner's review of it added the rule `rotation_due` and a retention of the history, and accepted
the decisions the pull request had to make on points the agreed design left open.

## Decision

- **Channels are defined by name in the Helm values** (`alerts.channels`): a webhook whose JSON
  body is signed with HMAC-SHA256, a Slack incoming webhook, or a Microsoft Teams webhook of the
  Workflows app. URLs and signing keys come from Kubernetes Secrets (`secretKeyRef`), are mounted as
  files and read at every send; the UI and the API show channel names and types only. No e-mail for
  now (#135).
- **Rules and their defaults are values**: budget thresholds of a key (`alerts.budgetThresholds`,
  80 and 100 percent), its expiry within `alerts.expiryDays` (7), the end of a rotation's overlap
  within `alerts.rotationOverlapEndingDays` (1), and a due rotation reminder
  (`alerts.rotationDue`, on); each can be turned off.
- **A key chooses its channel.** Whoever creates or edits a key picks one channel or none and may
  set the key's own budget thresholds; no other rule has a per-key override. The choice is stored
  with the key's metadata, in the annotation `agentgateway-portal.dev/alerts` of every generation,
  and copied by a rotation (ADR-001).
- **No channel per cost centre, and key alerts never go to admins.** A model that lost its price
  goes to the optional `alerts.adminChannel`, which keys cannot choose.
- **Each alert is sent at most once per key or model, rule, threshold and month**, the month being
  that of the event: the spend for a budget threshold, the expiry for the expiry and the end of an
  overlap, the due date for a due rotation (one alert per due date, so the next due date alerts
  again), the first call without a price for a lost price. A budget that crosses two thresholds
  between two evaluations sends both.
- **The leader evaluates once a minute** (ADR-008). It sends, then records the outcome in the table
  `alert` (migration 017), whose unique index on rule, gateway, subject, upstream model, threshold
  and month holds one row per alert; only a row with status `sent` stops a send. A failed send is
  recorded with its reason and tried again every minute until it is sent.
- **The webhook carries its signature** in `X-Portal-Signature-256: sha256=<hex>`, the HMAC-SHA256
  of the exact body, and the body carries `sent_at` so that a receiver can refuse a replay. Teams
  gets an Adaptive Card through a Workflows webhook, since Office 365 connectors were retired in May
  2026.
- **An admin page lists the history and tests each channel**: the newest 200 alerts and test
  messages, sent or failed, and a button per channel that sends a test message.
- **The history is kept for 13 months** after an alert's latest try (`alerts.retentionMonths`); the
  leader deletes older rows.
- **Operations alerts stay in Alertmanager**: alerts on the portal's and the gateway's metrics, such
  as calls without a price, keys at a budget warning or the intake's health, are Prometheus rules,
  not portal alerts ([alerts.md](../alerts.md)).

## Rationale

Given by the owner for the agreed design and its later decisions:

- The configuration stays GitOps: rules and channels are Helm values and the URLs are Secrets, while
  the people who own a key choose its channel.
- E-mail needs SMTP, which is tedious to configure, so not now (#135).
- Admins do not care about a single key expiring; that goes to the key's channel, not to them.

## Alternatives considered

### E-mail in the first version

- Pros: reaches a key's owner by the address the portal already stores (the owner of #92).
- Cons: needs an SMTP server, its credentials and templates in every installation.
- Moved to #135.

### Channels per cost centre

- Pros: a cost centre's manager hears about every key charged to it without each key naming a
  channel.
- Cons: a second place that decides where a key's alerts go, beside the key itself.
- Not chosen; a key names its channel.

### Rules and channels in the UI only

- Pros: an admin changes them without a deployment.
- Cons: the configuration leaves Git, and channel URLs would have to be stored and shown by the
  portal instead of living in Secrets.
- Not chosen; only a key's channel and its thresholds are chosen in the UI.

### Record, then send (at most once)

- Pros: an alert is never sent twice, even when the leader stops in between.
- Cons: an alert whose send fails or is cut off is never sent at all.
- Not chosen; the portal sends, then records, and a leader that stops between the two sends that
  alert once more.

## Consequences

- A receiver may get an alert twice after a leader change or a retried send; the webhook's fields
  (`rule`, `gateway`, `key` or `model`, `threshold`, `generation` or `due_at`, `month`) let it
  recognise a repeat ([alerts.md](../alerts.md#signed-webhook)).
- A channel that keeps failing is tried every minute until it works or the key changes its channel;
  the alerts page shows the tries and the last error.
- A key whose channel left the values keeps it until an edit, and its alerts fail as "not
  configured".
- The pods need egress to the channels' endpoints (`networkPolicy.egress.alerts`); without it every
  send fails.
- Postgres now holds the sent alerts besides the journal and the sessions; a downgrade across
  migration 017 needs the database from before the upgrade
  ([compatibility.md](../compatibility.md#journal-schema-and-migrations)).
- The annotation, the API routes and fields, the webhook body and its signature header are
  contracts of [compatibility.md](../compatibility.md).
- Issue #135 added the e-mail channel through SMTP.
