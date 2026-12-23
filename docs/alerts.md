# Alerts

The portal tells the people behind a key before something breaks, the admins when a model lost
its price or a person asks for more budget, and the admins or a channel of their choice when a
budget that many share nears its amount. Alerts go to channels: a signed webhook, a Slack incoming webhook, a Microsoft Teams
webhook of the Workflows app or e-mail through SMTP. Channels are defined by name in the chart
values; their URLs, signing keys and SMTP credentials come from Kubernetes Secrets and never reach
the UI, the API or the log. The decisions and their alternatives are in
[ADR-013](decisions/ADR-013-alerts-to-channels-per-key.md) and, for budgets beyond keys,
[ADR-021](decisions/ADR-021-alerts-for-budgets-beyond-keys.md).

Operations alerts on the portal's and the gateway's metrics, such as calls without a price
(`journal_records_unpriced_total`, the chart's `prometheusRule`), keys at a budget warning
(`keys_budget_warning`), due rotations (`keys_rotation_due`), the OTLP intake, the rate limit
service or the pods' health, stay in Prometheus and Alertmanager. The alerts here are about single
keys, models and budgets and go to the people who own them.

## Rules

| Rule | When | To |
|---|---|---|
| `budget` | a key's spend of the month (UTC), as the journal records it, reaches a share of its monthly budget: `alerts.budgetThresholds` (default 80 and 100 percent), or the key's own thresholds | the key's channel |
| `expiry` | a key expires within `alerts.expiryDays` (default 7) | the key's channel |
| `rotation_overlap` | after a rotation with overlap, the previous value stops working within `alerts.rotationOverlapEndingDays` (default 1) | the key's channel |
| `rotation_due` | the key's rotation reminder falls due: its current generation is as old as its rotation interval and the key has not expired, as the key list shows "rotation due" (`alerts.rotationDue`, default on) | the key's channel |
| `price_loss` | a model whose calls had a price has calls without one, as the cost page warns (`price_losses`, the last 7 days) | `alerts.adminChannel` |
| `organisation_budget` | the organisation-wide budget's use of the month, as the rate limit service counts it, reaches a share of its amount ([Budgets beyond keys](#budgets-beyond-keys)) | the budget's channel, else `alerts.adminChannel` |
| `cost_center_budget` | a cost centre's budget, the same way | the budget's channel, else `alerts.adminChannel` |
| `model_budget` | a model's budget, the same way | the budget's channel, else `alerts.adminChannel` |
| `budget_request` | a person asks for more budget on My usage and the request of the current month is still open ([budgets.md](budgets.md#requests-and-raises)) | `alerts.adminChannel` |

Each alert is sent at most once per key, model, budget value or request, rule, threshold and month:
the month of the spend for `budget` and of the counter for the budgets beyond keys, the month of the
expiry for `expiry` and `rotation_overlap` (one per generation whose
overlap ends), the month of the due date for `rotation_due` (one per due date, so the date the next
rotation falls due alerts again; the history stores the due date as the threshold `YYYYMMDD`), and
the month of the first call without a price for `price_loss`, and the request's month for
`budget_request`, whose subject is the request's id. The person who asked gets no alert; My usage
shows the request's state. The portal does not rotate on its
own ([ADR-010](decisions/ADR-010-rotation-reminders-not-automatic-rotation.md)); the alert reminds
the key's channel to rotate and hand the new value to its users. A budget that
crosses 80 and 100 percent between two evaluations sends both. A key whose channel changes keeps
what was sent; a key without a channel gets no alerts. Key alerts never go to the admin channel,
and there is no channel per cost centre.

The leader evaluates the rules once a minute, the replica that holds the Lease, so replicas do not
send twice. A send that fails (an answer other than 2xx, a redirect, a timeout of 15 seconds, a
URL, key or credential that cannot be read, an SMTP error) is recorded with its reason and tried
again at every evaluation until it is sent. A leader that stops between a send and its record
sends that alert again.

An evaluation takes at most five sixths of the minute (50 seconds). It sends the alerts of keys and
lost prices first and those of budgets after them, tries at most 100 sends, and starts none once
less than 15 seconds, the timeout of one send, are left. Due alerts beyond that wait for the next
evaluation and count in the counter `alerts_deferred_total`, so thousands of alerts at once, or
channels that keep failing, delay the rest by minutes instead of stalling the loop.

At every evaluation the leader also deletes the alerts and test messages whose latest try is older
than `alerts.retentionMonths` (default 13). Since every rule counts for the month of its event, a
deleted alert is not sent again.

## Budgets beyond keys

The budgets of [budgets.md](budgets.md) that many callers share alert: the organisation-wide
budget, and each cost centre's and each model's, from the budget dimensions whose one entry is the
organisation, a cost centre or a model. A tier per person and a cost centre per person do not: each
person has a counter of their own, and their alerts would reach admins by the thousand; My usage
shows a person's own budgets.

Once a minute the leader asks the rate limit service, without counting (`hits_addend` 0), in as few
requests as it allows, for the counter of the organisation, of each value with an amount of its
own, and, when a dimension has an amount for every other value, of each cost centre or model that
the journal has calls of this month through the gateway. A counter alerts when its use reaches a
threshold's share of its amount, and counts for the calendar month (UTC) of the leader's clock; an
amount of 0 blocks every call and never alerts. The counter rounds each call to a unit and is
debited after the response, so it can differ by cents from the journal's sum. The rate limit
service starts a new counter on the 1st by its own clock, so in the first two minutes of a month the
leader leaves the budgets alone: a counter of the old month read late would otherwise count for the
new one and keep its real crossings quiet. A crossing in the last minutes of a month may therefore
not alert.

When the rate limit service does not answer within 10 seconds, that gateway's budget alerts wait for
the next minute, and the log says why; key and price alerts are sent regardless. Calls whose
descriptor fell back to a literal such as `"(none)"` count on that value's counter, which alerts
only when the value has an amount of its own. Budgets of a gateway in another cluster are not
controlled yet (#175) and do not alert.

Each budget, by its entry names joined by `/` as the page Budgets shows them, may name a channel and
thresholds of its own under `budgets.alerts` (`gateways[].budgets.alerts` for a further gateway):

```yaml
budgets:
  alerts:
    organisation: {channel: platform-admins, thresholds: [50, 80, 100]}
    cost_center: {channel: finops}
    model: {thresholds: []}
```

A budget without a channel alerts to `alerts.adminChannel`; without that, it sends nothing. A budget
without thresholds alerts at `alerts.budgetThresholds`, and `thresholds: []` turns its alerts off.
The page Budgets shows under each budget where its alerts go, and warns about a name in
`budgets.alerts` that no budget policy has or that does not alert; the leader logs the same warning
once per gateway and name. The alerts page shows a budget's alert by the budget and its value, such
as `cost_center · CC-1`, and a budget request's alert as `Request <id>`, linking to the page Budgets.

## Configuration

```yaml
alerts:
  channels:
    - name: search-team
      type: slack
      url:
        secretKeyRef:
          name: agentgateway-portal-alerts
          key: search-team-url
    - name: finops
      type: teams
      url:
        secretKeyRef:
          name: agentgateway-portal-alerts
          key: finops-url
    - name: platform-admins
      type: webhook
      url:
        secretKeyRef:
          name: agentgateway-portal-alerts
          key: admins-url
      signingKey:
        secretKeyRef:
          name: agentgateway-portal-alerts
          key: admins-signing-key
    - name: ops-mail
      type: email
      host: smtp.example.org
      port: 587
      from: portal@example.org
      to: [ops@example.org, oncall@example.org]
      tls: starttls
      username:
        secretKeyRef:
          name: agentgateway-portal-alerts
          key: mail-username
      password:
        secretKeyRef:
          name: agentgateway-portal-alerts
          key: mail-password
  adminChannel: platform-admins
  budgetThresholds: [80, 100]
  expiryDays: 7
  rotationOverlapEndingDays: 1
  rotationDue: true
  retentionMonths: 13
networkPolicy:
  egress:
    alerts:
      to:
        - ipBlock:
            cidr: 0.0.0.0/0
            except: [10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16]
      ports: [443, 587]
```

```bash
kubectl -n agentgateway-portal create secret generic agentgateway-portal-alerts \
  --from-literal=search-team-url="$SLACK_WEBHOOK_URL" \
  --from-literal=finops-url="$TEAMS_WEBHOOK_URL" \
  --from-literal=admins-url=https://hooks.example.org/agentgateway-portal \
  --from-literal=admins-signing-key="$(openssl rand -hex 32)" \
  --from-literal=mail-username="$SMTP_USERNAME" \
  --from-literal=mail-password="$SMTP_PASSWORD"
```

The chart mounts each URL, signing key and SMTP credential as a file, and the portal reads them at
every send, so a changed Secret takes effect within the kubelet's sync period without a restart. At
start the portal refuses a channel whose files are missing or empty or whose URL is not an absolute
http or https URL; for an email channel it refuses a missing or empty credential file, an invalid
address, a port outside 1 to 65535, an unknown TLS mode, or username without password. The pods
reach the endpoints only through `networkPolicy.egress.alerts`; without it, every send fails and the
alerts page shows why.

A key chooses its channel in the new-key and edit forms: every channel but the admin channel, by
name. The form also takes thresholds of the key's own, such as `50, 90`; empty takes
`alerts.budgetThresholds`. The API takes the same as `alerts`:
`{"channel": "search-team", "budget_thresholds": [50, 90]}` on `POST` and `PATCH /api/v1/keys`,
`{"channel": ""}` stops them. A key keeps a channel that left the values until an edit changes it;
its alerts then fail as "not configured" on the alerts page.

The page **Alerts** lists the channels by name and type with a button that sends a test message,
and the newest 200 alerts and tests, sent or failed, with the number of tries. It is open to
admins and readers; only an admin sees the button.

## Slack

1. Create a Slack app for the workspace, turn on **Incoming Webhooks** and add a webhook to the
   channel ([Slack's guide](https://api.slack.com/messaging/webhooks)).
2. Put the webhook URL (`https://hooks.slack.com/services/…`) into the Secret and name the channel
   with `type: slack`.
3. Send a test message from the alerts page.

The portal posts `{"text": "<message> <link|Open in the portal>"}`; `&`, `<` and `>` in the
message are escaped as Slack asks.

## Microsoft Teams

Office 365 connectors, and with them the classic incoming webhooks, were retired in May 2026.
Teams receives webhooks through the Workflows app:

1. In the Teams channel, open **Workflows** and choose the template **Send webhook alerts to a
   channel** (or a flow with the trigger **When a Teams webhook request is received** that posts
   the card).
2. Copy the webhook URL of the workflow into the Secret and name the channel with `type: teams`.
3. Send a test message from the alerts page.

The portal posts an Adaptive Card 1.4 with the message as a `TextRun` of a `RichTextBlock` and a
button **Open in the portal**. A `TextRun` is not read as Markdown (the Adaptive Cards schema 1.5:
"Markdown is not supported"), so a reason that a person wrote shows as it is; the card was not
tried in Teams with this body.

```json
{"type":"message","attachments":[{"contentType":"application/vnd.microsoft.card.adaptive","content":{"$schema":"http://adaptivecards.io/schemas/adaptive-card.json","type":"AdaptiveCard","version":"1.4","body":[{"type":"RichTextBlock","inlines":[{"type":"TextRun","text":"…"}]}],"actions":[{"type":"Action.OpenUrl","title":"Open in the portal","url":"https://portal.example.org/keys/team-a"}]}}]}
```

## E-mail

1. Name an SMTP server under `alerts.channels` with `type: email`, `host`, `port`, a `from`
   address, one or more `to` addresses and `tls`, `starttls` (the default) or `implicit`. When the
   server authenticates, put the username and password into the Secret and name them as
   `username` and `password`; both or neither.
2. Add the SMTP port to `networkPolicy.egress.alerts.ports` if it is not 443. The chart also adds
   the ports of email channels.
3. Send a test message from the alerts page.

The portal sends a plain-text UTF-8 message in English, with the subject
`Portal for agentgateway: <alert text>` and a body with the alert text and the link to the
portal (the key page, the cost page, the page Budgets or the alerts page). It always uses TLS and verifies the
server's certificate: `starttls` refuses a server that does not offer STARTTLS, and `implicit`
connects with TLS from the start. It authenticates with PLAIN only when username and password are
set. The connection and the whole send time out after 15 seconds. CR and LF in header values are
stripped.

## Signed webhook

The portal posts a JSON body with `Content-Type: application/json`, `User-Agent:
agentgateway-portal` and the header `X-Portal-Signature-256: sha256=<hex>`, the HMAC-SHA256 of the
exact body with the channel's signing key. Any 2xx answer counts as delivered.

```json
{
  "rule": "budget",
  "gateway": "default",
  "key": "team-a",
  "channel": "finops",
  "threshold": 80,
  "month": "2026-12",
  "text": "Key team-a on gateway default has used 80% of its monthly budget: 8.00 USD of 10.00 USD in December 2026.",
  "url": "https://portal.example.org/keys/team-a",
  "spend": "8.00",
  "currency": "USD",
  "monthly_budget": "10.00",
  "sent_at": "2026-12-16T10:00:00Z"
}
```

| Field | Rules | Content |
|---|---|---|
| `rule` | all | `budget`, `expiry`, `rotation_overlap`, `rotation_due`, `price_loss`, `organisation_budget`, `cost_center_budget`, `model_budget`, `budget_request` or `test` |
| `gateway` | all but `test` | the gateway's name, `default` for the portal's own cluster |
| `key` | `budget`, `expiry`, `rotation_overlap`, `rotation_due`; `budget_request` for a key | the key's name |
| `request_id`, `requester`, `amount`, `reason` | `budget_request` | the request's id, the person's display name, the amount asked for, a decimal string in `currency`, and the person's reason |
| `budget`, `values` | `budget_request` for a budget of the policies | the budget's dimension and the value of each entry, the person's id (the claim of `people.idClaim`, the subject by default) included |
| `model`, `real_model` | `price_loss` | the model as callers named it and the model that served it |
| `channel` | all | the channel's name |
| `threshold` | `budget` and the budgets beyond keys | the share of the budget or amount in percent |
| `generation` | `rotation_overlap` | the generation whose overlap ends |
| `month` | all | the month the alert counts for, `YYYY-MM` |
| `text` | all | the message in English |
| `url` | all | the page of the portal it is about |
| `spend`, `monthly_budget` | `budget` | decimal strings in `currency` |
| `currency` | `budget`, the budgets beyond keys and `budget_request` | the ISO 4217 code of the installation's currency (`currency`, `CURRENCY`), which the texts also name after each amount |
| `expires` | `expiry`, `rotation_overlap` | when the key or the previous value stops working, RFC 3339 |
| `due_at`, `rotation_interval_days` | `rotation_due` | when the rotation fell due, RFC 3339, and the key's rotation interval |
| `last_priced`, `first_unpriced`, `unpriced_calls` | `price_loss` | the last call with a price, the first without, and how many followed |
| `budget` | `organisation_budget`, `cost_center_budget`, `model_budget` | the budget, its entry names joined by `/` as `budgets.alerts` and the page Budgets name it |
| `value` | `cost_center_budget`, `model_budget` | the cost centre or the model whose counter it is |
| `amount`, `used` | `organisation_budget`, `cost_center_budget`, `model_budget` | the amount and its use this month as the rate limit service counts them, decimal strings in `currency` |
| `sent_at` | all | when the portal sent it, RFC 3339 |

A field that does not apply is left out. New fields may come in a minor release; a receiver
ignores fields it does not know. A failed alert is sent again with the content of the minute it is
tried in (a budget's `used` may have grown) and a new `sent_at`, so a receiver that must not act
twice keys on `rule`, `gateway`, `key`, `model`, `budget` and `value`, or `request_id`,
`threshold`, `generation` or `due_at`, and `month`.

A cost centre's alert, for example:

```json
{
  "rule": "cost_center_budget",
  "gateway": "default",
  "budget": "cost_center",
  "value": "CC-1",
  "channel": "finops",
  "threshold": 80,
  "month": "2026-12",
  "text": "The budget Cost centre CC-1 on gateway default has reached 80%: 800.00 USD of 1000.00 USD used in December 2026, as the rate limit service counts it. At 100% the gateway refuses the calls that count on it.",
  "url": "https://portal.example.org/budgets",
  "amount": "1000.00",
  "used": "800.00",
  "currency": "USD",
  "sent_at": "2026-12-16T10:00:00Z"
}
```

Check the signature over the raw body, before parsing it, with a comparison in constant time, and
refuse a body whose `sent_at` is older than a few minutes:

```go
func verify(key, body []byte, header string) bool {
    mac := hmac.New(sha256.New, key)
    mac.Write(body)

    return hmac.Equal([]byte(header), []byte("sha256="+hex.EncodeToString(mac.Sum(nil))))
}
```

```bash
printf '%s' "$BODY" | openssl dgst -sha256 -hmac "$SIGNING_KEY" | sed 's/^.* /sha256=/'
```

## Storage

Sent and failed alerts are rows of the table `alert` in the portal's Postgres (migration 017): one
row per rule, gateway, subject (the key, the model, or for a budget beyond keys the JSON array of
its budget and value, such as `["cost_center","CC-1"]`, which entry names and values of any
characters cannot confuse),
upstream model, threshold and month, which holds the status,
the number of tries, the last error, the message and the times of the first and the latest try, and
one row per test message. The leader deletes rows whose latest try is older than
`alerts.retentionMonths` (`ALERT_RETENTION_MONTHS`, default 13).
