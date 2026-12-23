# Budgets beyond keys

The portal controls the monthly budgets of people, cost centres, tiers, models and the organisation
for a gateway in its own cluster ([ADR-016](decisions/ADR-016-budget-amounts-in-configmaps-rendered-for-the-rate-limit-service.md),
RFC [#62](https://github.com/mahauber/agentgateway-portal/issues/62)). The budget of a key stays on
the key page, with its [budget modes](gateway.md#budget-modes).

Who belongs where lives in the identity provider, which sets the claims of the token the gateway
checks, such as `cost_center` and `groups`. Which budgets exist lives in the gateway's policies: each
global rate limit descriptor is a budget dimension. How much lives in the portal and in Git: the page
Budgets sets amounts, `budgets.defaults` holds amounts from Git.

## What the portal needs

### The budget policies

`budgets.policies` names the AgentgatewayPolicies whose descriptors are budgets. A descriptor of unit
`Tokens` with a `cost` and without a `limitOverride` is a budget dimension; the others, the key budget
with its override and the per-minute limits, are left out. All the policies must send to the same
rate limit service and domain, or the portal writes no configuration and the page says why.

```yaml
apiVersion: agentgateway.dev/v1alpha1
kind: AgentgatewayPolicy
metadata:
  name: people-budgets
  namespace: ai-gateway
spec:
  targetRefs:
    - {group: gateway.networking.k8s.io, kind: Gateway, name: agentgateway, sectionName: people}
  traffic:
    jwtAuthentication: { ... }
    rateLimit:
      global:
        backendRef: {kind: Service, name: ratelimit, port: 8081}
        domain: agentgateway-portal
        failureMode: FailClosed
        descriptors:
          - entries:
              - {name: tier, expression: '"budget-large" in default(jwt.groups, []) ? "large" : "small"'}
              - {name: user, expression: jwt.sub}
            unit: Tokens
            cost: 'int(math.round(llm.cost.total * 100000.0))'
          - entries:
              - {name: cost_center, expression: 'default(jwt.cost_center, "(none)")'}
            unit: Tokens
            cost: 'int(math.round(llm.cost.total * 100000.0))'
          - entries:
              - {name: cost_center, expression: 'default(jwt.cost_center, "(none)")'}
              - {name: user, expression: jwt.sub}
            unit: Tokens
            cost: 'int(math.round(llm.cost.total * 100000.0))'
```

- The factor of the cost expression must be `keys.unitsPerCurrencyUnit` (default 100,000): the
  portal converts amounts in `currency` ([gateway.md](gateway.md#currency)) with it. At 100,000
  the largest amount is 42,949.67295 a counter and month, the largest `uint32`; an installation
  with larger pots sets 10,000 (largest 429,496.72, smallest debit 0.0001). The portal refuses an
  amount above the largest.
- Wrap every claim an entry reads in `default()`. A descriptor whose entry fails to evaluate is
  dropped without an error, and the call is not counted on that budget (agentgateway 1.8.1, read).
- A budget policy that names a rate limit Service in another namespace needs a ReferenceGrant
  there when the agentgateway controller runs with `AGW_BACKEND_REF_GRANT_MODE=route-and-policy`,
  which enforcing the OTLP intake's credentials asks for ([A gateway's token](gateway.md#a-gateways-token)).
  The chart renders one only for its own policies; a grant from `AgentgatewayPolicy` in the policy's
  namespace to the Service covers yours as well, since a grant names a namespace, not a policy.
- `traffic.rateLimit` is one field: a listener has the descriptors of one policy. To put budgets on
  the key policy's listener, copy its descriptors into your policy or use the organisation budget
  below.

### What each entry means

`budgets.entries` says what an entry's value is, and how the UI labels it:

| `journal` | The entry's value is | Used for |
|---|---|---|
| `caller` | the person's or machine's id, `jwt.sub`, or the claim of `people.idClaim`, such as `default(jwt.oid, jwt.sub)` | the entry of the person: an amount never names it, each person gets a counter of its own |
| `cost_center` | the cost centre, as in the journal's attribute `cost_center` | a cost centre's pot; for a person's budget, the cost centre of the person's newest call in the journal |
| `model` | the model the caller named | a model's budget |
| `tier` | a budget tier, such as `small` or `large` | the amount of each tier; the portal asks the rate limit service for every tier that has an amount of its own to find the person's |
| `organisation` | one fixed value, a CEL string literal in double or single quotes, such as `'"all"'` in YAML | the organisation-wide budget, which counts every call |

An entry without a mapping still gets amounts; the portal shows no use for its budgets.

The entry of the person must read the claim of `people.idClaim` (default `sub`), the id under
which the journal records the person's calls and My usage finds them ([gateway.md](gateway.md#person-attribute)).
With Entra ID, whose subject differs per app registration, that is `people.idClaim: oid` and
`{name: user, expression: 'default(jwt.oid, jwt.sub)'}`. Keep `jwt.sub` as the default, as the
journal does: with `jwt.oid` alone a token without the claim is not counted on the budget at all, so
nothing limits that person, and with `default(jwt.oid, "")` everyone without the claim shares one
counter. The page Budgets warns when the expression of a person entry
does not read that claim: it looks for `jwt.<claim>`, `jwt["<claim>"]` or `jwt['<claim>']` in
the text of the expression and does not parse the CEL, so it does not warn about either of these,
and an expression that reaches the claim another way warns although it works. A person's budget whose
entry reads another claim counts at the gateway, but neither My usage nor a request for more finds
it.

Change the claim at the start of a month. The counter of a person belongs to the value of the entry,
so everyone starts again at zero with the new claim and can spend the amount a second time that
month. Decline the open requests for budgets per person first: a grant afterwards credits the old
counter, which no call uses any more.

### The tier in the access log

A budget per tier and person has a counter per tier. For it to stay one budget when a person's tier
changes ([below](#a-change-of-tier)), the access log of the listener names the tier of each call in the
attribute `portal.tier`, with the expression of the tier entry:

```yaml
apiVersion: agentgateway.dev/v1alpha1
kind: AgentgatewayPolicy
metadata:
  name: people-access-log
  namespace: ai-gateway
spec:
  frontend:
    accessLog:
      attributes:
        add:
          - name: portal.tier
            expression: '"budget-large" in default(jwt.groups, []) ? "large" : "small"'
      otlp:
        filter: has(llm.requestModel) || response.code == 429
```

**The filter matters too.** A call that the budget refuses has no model in the access log, so
`has(llm.requestModel)` alone keeps it from the portal (agentgateway 1.8.1, tried on 2026-12-23; with the
longer filter 1.8.0 and 1.8.1 send it, with `portal.tier`). Without it, someone who comes back to a tier
that is used up already is refused there, while the pages still show the other tier, and a raise lands on
the wrong counter. The journal does not record a refused call and counts it as `no_cost`; it only takes the
tier from it, and writes only when that is another one.

**One rule per gateway.** All listeners whose calls carry the same `portal.gateway` need the same rule and the
same attribute. With two rules a person seems to change tier with every call.

Copy the expression whenever the tier rule changes: with a value that has no amount nothing is carried over. The
chart cannot add it, because the rule is in your budget policy; when people call through the chart's own
access log policy, add it to `gatewayPolicy.accessLog.attributes`, beside the entries of `values.yaml`,
which a list in your values replaces, and set `gatewayPolicy.accessLog.filter`. Add it at the start of a month: the
portal carries over only between tiers that the journal has seen in calls of the month. Without the
attribute each tier keeps a counter of its own, and a person who changes to another tier starts there
at zero.

### Entra ID: app roles instead of groups

A tier rule on `jwt.groups` needs the groups' object IDs in Entra ID, and a person in more than 200
groups gets no `groups` claim at all (group overage). App roles avoid both:

1. Define an app role, such as `budget-large`, on the app registration whose tokens the gateway
   checks.
2. Assign the group to that role under Enterprise applications; assigning a group needs Entra ID P1,
   single users work without.
3. The token then carries `"roles": ["budget-large"]`, a readable name, whatever the number of
   groups.

The tier entry reads it with `'"budget-large" in default(jwt.roles, []) ? "large" : "small"'`.
Other providers carry roles under other claims. Keycloak puts realm roles into `realm_access.roles`
of the access token (`default(jwt.realm_access.roles, [])`) unless a mapper writes them to a claim
of their own. AD FS issues the role claim type its claim rules map
(`http://schemas.microsoft.com/ws/2008/06/identity/claims/role`); decode an access token to see the
claim's name in the JWT and whether a single role comes as a list, since `in` needs a list (not
tried here).

### The rate limit service

The portal renders the configuration of the domain into the ConfigMap `budget-ratelimit-<gateway>`
in `budgets.rateLimit.namespace` (default the keys namespace) and asks the service for each amount
over gRPC. Mount the ConfigMap beside the service's own file in one projected volume; a `subPath`
mount never gets updates:

```yaml
containers:
  - name: ratelimit
    image: docker.io/envoyproxy/ratelimit:1a27121a@sha256:2eaa3f1e1d01f22352fc058624a6e98637f708e8bd6d53d6ef74a857afe8d6c2
    env:
      - {name: RUNTIME_ROOT, value: /data}
      - {name: RUNTIME_SUBDIRECTORY, value: ratelimit}
      - {name: RUNTIME_WATCH_ROOT, value: "false"}
      - {name: MERGE_DOMAIN_CONFIG, value: "true"}
      - {name: RUNTIME_IGNOREDOTFILES, value: "true"}
      - {name: HEALTHY_WITH_AT_LEAST_ONE_CONFIG_LOADED, value: "true"}
      - {name: USE_CALENDAR_MONTH_RATE_LIMIT, value: "true"}
      - {name: DISABLE_STATS, value: "true"}
    lifecycle:
      preStop: {sleep: {seconds: 5}}
    volumeMounts:
      - {name: config, mountPath: /data/ratelimit/config, readOnly: true}
volumes:
  - name: config
    projected:
      sources:
        - configMap: {name: ratelimit, items: [{key: config.yaml, path: static.yaml}]}
        - configMap:
            name: budget-ratelimit-default
            optional: true
            items: [{key: config.yaml, path: budgets.yaml}]
```

- `MERGE_DOMAIN_CONFIG` merges the two files of one domain; a descriptor key in both is refused and
  the whole new configuration with it. Keep the budget descriptors out of the static file, which
  holds the entries of keys such as `virtual_key` with `quota_mode`.
- `RUNTIME_IGNOREDOTFILES` keeps the service from reading the timestamped copy of the volume twice.
- `HEALTHY_WITH_AT_LEAST_ONE_CONFIG_LOADED` keeps a pod that loaded nothing out of the Service; with
  `FailClosed` such a pod refuses every call.
- `USE_CALENDAR_MONTH_RATE_LIMIT` makes a monthly counter start on the 1st (UTC).
- `DISABLE_STATS` stops the stdout sink, which writes a line per changed counter every 10 seconds.
- `budgets.rateLimit.address` names a headless Service of the pods, so that the portal asks every
  replica; with a ClusterIP Service it asks one. The service's NetworkPolicy must admit the portal on
  the gRPC port, and `networkPolicy.egress.rateLimit.to` names the service's pods.

A change of the ConfigMap reaches a pod with the kubelet's sync, within about a minute, and the
service reloads it without a restart (spike of 2026-12-14). Restart the replicas only for an image or
environment change, one by one with `maxUnavailable: 0`.

The service's image, a commit of envoyproxy/ratelimit, must contain `ce84dae` (2026-08-19), which
added `USE_CALENDAR_MONTH_RATE_LIMIT`; check it as [gateway.md](gateway.md#checking-the-rate-limit-service) shows for
`e91c104`, which contains it. It also has the `hits_addend` per descriptor of `38500fe`
(2024-12-27) that the portal's reads rely on: a service before it takes the request's `hits_addend`,
for which 0 means 1, and counts every read of the portal as a call (read in its source, not
tried). Raises rely on `is_negative_hits` of `17b1956` (2026-08-12), which `ce84dae` contains. Leave
`LOCAL_CACHE_SIZE_IN_BYTES` at 0: a counter over its limit in the local cache keeps refusing calls
until the window ends, a raise notwithstanding, and the portal cannot read where it stands: it then
refuses the raise as unavailable and carries nothing over between tiers, with an error in its log.

The counters live in the service's Redis or Valkey only. Make it persistent: when it loses them, everyone
starts the month again at zero.

## Amounts

An amount names values for the first entries of a descriptor, never the person's: `tier = large`
gives each person of the large tier that amount, `cost_center = CC-1` is the pot of CC-1,
`cost_center = CC-1, user` each person in CC-1. No values is the descriptor's default for every value
without an amount of its own; the page Budgets calls it "Every other" and the first entry's label, such as
"Every other cost centre". A person gets more only through a raise or another tier in the identity
provider. A value has 1 to 255 bytes of UTF-8 without `*`, control characters or Unicode
non-characters such as U+FFFE; the page, a hand edit and `budgets.defaults` are checked alike.

The page Budgets lists each budget with its amounts. An amount holds for the current month at once;
there are no future amounts and no history in the ConfigMaps. The audit log records every change and
keeps it for `keys.auditRetentionMonths` ([Retention](#retention)).

### Git and the portal

Per descriptor and values:

| Git (`budgets.defaults`) | Portal | Applies |
|---|---|---|
| an amount | none | Git's amount |
| none | an amount | the portal's amount |
| an amount | an amount | the portal's amount; the page shows that it overrides Git's, and Git's value |
| none | none | no limit, unless the descriptor has a default (no values) from Git or the portal, with the same precedence for the default |

Removing a portal amount brings back Git's value, if there is one. With `budgets.portalManaged: false`
only Git applies and the page is read-only.

A value with an amount of its own on one level keeps what the descriptor's default sets further down:
the portal copies a default's entries below each value that has an entry of its own, because the rate
limit service looks below the value's entry only.

### States

| State | Meaning |
|---|---|
| Saved | written; the rate limit service has not answered it yet |
| Active | every address of the service answers the amount, asked with `hits_addend` 0, which counts nothing |
| Not confirmed | not answered for more than two minutes, or an active amount no longer answered for more than two minutes; the page says how many replicas have not loaded it, or that the service cannot be reached, and its tooltip what each answers. The portal keeps asking |
| Not applied | not rendered: no budget descriptor has these entries, the amount names a person, or it is invalid |

The leader renders every 15 seconds, so a change reaches the rendered ConfigMap within 15 seconds,
and sets back any change of the rendered ConfigMap. What keeps it from rendering, an invalid ConfigMap or policies that do not agree, shows at
the top of the page; the rate limit service keeps the last configuration.

### The ConfigMaps

| ConfigMap | Written by | Content |
|---|---|---|
| `budget-amounts-<gateway>` in `budgets.namespace` | the portal | `amounts.yaml`: a list of `descriptor`, `values`, `units`, with the checksum annotation `agentgateway-portal.dev/checksum` |
| `budget-defaults-<gateway>` in `budgets.namespace` | Helm, from `budgets.defaults` | the same format, in units of `keys.unitsPerCurrencyUnit` |
| `budget-ratelimit-<gateway>` in `budgets.rateLimit.namespace` | the portal, rendered | the rate limit configuration of the domain, with the status annotation `agentgateway-portal.dev/status` |

The portal's ConfigMaps are never in Git. An Argo CD or Flux application that renders the chart must
not manage or prune them.

The chart's admission policy lets the portal write its two ConfigMaps only with its managed-by label
and never delete them. With `admissionPolicy.enabled: false` only RBAC limits it, which cannot limit
`create` by name; the budgets work the same ([chart README](../charts/agentgateway-portal/README.md#admission-policy-admissionpolicyenabled)).

A hand edit of `budget-amounts-<gateway>` changes its checksum. A valid one is taken over: the audit
log records each amount that differs from the newest one it holds, by "outside the portal", and the
portal adopts the ConfigMap. An invalid one is shown as an error, and the rendered configuration stays
as it was. A deleted ConfigMap counts as an edit that removes every amount.

To move an amount from the portal to Git, add it to `budgets.defaults`, deploy, and remove it on the
page Budgets, which brings Git's value back.

### Retention

Every hour the leader deletes what is older than `keys.auditRetentionMonths` (default 13), the setting
of the key revisions: rows of the audit log by their time, requests by their decision, or by when they
were made if nobody decided, and raises and carry-overs between tiers by their outcome. These stay longer:

- everything of the current month, also with a retention of one month, because raises and carry-overs
  count until the month ends;
- the newest row of each amount set in the portal that is still in force, with the name of the admin
  who set it: a hand edit is compared with it. It goes once the amount has been changed or removed and
  that row is old enough itself;
- a raise still pending, and a request as long as one of its raises stays.

The audit log, the page Budgets and My usage no longer show what was deleted, and the
`Idempotency-Key` of a deleted raise can be used again.

### Backup

The amounts are backed up with the cluster's Kubernetes backup, like keys; the audit log with
Postgres ([scale.md](scale.md#backup)).

## Use

Amount and use of the current month come from the rate limit service, the counter the gateway
decides by: the portal asks it with `hits_addend` 0, which counts nothing, and takes used as the
limit less what remains. The counter rounds each call to a unit and is debited after the response,
so it can differ by cents from the journal's sum of the calls; the pages say so under the bar.

- My usage shows the person's own budgets. Usage shows in its Budget column the tightest budget of
  each person, application, cost centre and model of the page, the budgets of an opened person,
  application or cost centre in a card, and the organisation budget at the top, all asked in one
  request a page, about 5 ms a page load ([scale.md](scale.md#budgets-beyond-keys-rfc-62)). When the
  service does not answer, the column, the card and the page Budgets say "not available right now".
- The card of an opened person or application on Usage also shows the pot of the cost centre of their
  newest call, marked as shared because it counts everyone in the cost centre. A used-up budget there
  says that it blocks calls, so an admin sees whether a person gets 429 from an own budget or from
  the pot. My usage does not show the pot.
- Each replica of the portal keeps the policies, the rendered configuration and the service's
  addresses for 15 seconds; a page asks one address and the next when it fails.
- A person's tier is the one of their newest call in the journal that names it
  ([The tier in the access log](#the-tier-in-the-access-log)), and the page shows that tier's budget
  alone. Without the attribute it is the tier whose counter the person used this month: the portal asks
  for each tier with an amount of its own, shows each with use, and does not ask for a tier that only
  a default covers. A person without use of a tier then shows no tier.
- A person's budgets per cost centre take the cost centre of the person's newest call in the
  journal. After a cost centre is renamed in the identity provider, new calls count on the new
  name's counter and amount, and the page shows them from the person's first call under the new
  name; earlier calls stay under the old name in the journal and the FOCUS export, and the old
  name's counter keeps its use for the month.
- Past months show no budgets; the counters hold the current month only.
- When the service does not answer within a second, the pages show the journal's costs and "Budget
  not available right now".

## A change of tier

A person has one budget a month, and the tier sets only its size (RFC
[#62](https://github.com/mahauber/agentgateway-portal/issues/62), #260). When a person's calls of a month
name more than one tier, the portal adds what the person used in the other tiers to the counter of the
tier of the newest call:

| | Counter of small | Counter of large |
|---|---|---|
| 4.00 used in small | 4.00 | |
| the tier changes to large, 3.00 used there | 4.00 | 3.00 + **4.00** = 7.00 |
| back to small, 2.00 used there | 6.00 + **3.00** = 9.00 | 7.00 |

- **When**: the leader looks every 15 seconds, so the carry-over lands some seconds after the journal has
  the first call in the new tier. Until then the new counter is below the month's use, and the person can
  spend up to the new tier's amount for that moment. It rests for two minutes on both sides of the end of
  a month.
- **A smaller tier**: whoever has used more than the new tier's amount gets 429 as soon as the carry-over
  lands, until the month ends or an admin raises the budget. Usage and My usage show the use beyond the
  amount and how much of it came from another tier.
- **How much**: what the counters of the other tiers hold, also beyond their limit, less what was carried
  onto them before. So nothing counts twice however often the tier changes, and a call that ends after
  the change, on the old tier's counter, follows. Credits stay: a raise in one tier counts in the
  next, also one granted on the old tier after the change.
- **Which tier**: the one of the newest call by its time at the gateway, refused ones included
  ([the filter](#the-tier-in-the-access-log)), so a call that arrives late does not change it. A person
  gets at most four carry-overs of a budget in an hour, so two tokens with different tiers in turn, or two
  listeners with different rules, do not fill the audit log. Later ones wait, and the use is not lost.
- **Once**: every carry-over is recorded as pending before the rate limit service gets it, and a person
  has one per budget at a time that is not settled, so two leaders or a crash do not add it twice. Without
  an answer it is `unknown`. A minute later the portal reads the counter: if it holds the units, the
  carry-over counts as done, else as failed, and what is missing is carried over anew. A credit counts as
  failed only when the counter stands exactly where it stood before. Calls in this tier since then can hide
  what happened; it then counts as done. A use that got lost that way gives the person more, where adding
  it twice would block them wrongly; a credit that got lost needs another raise.
- **Audit**: the audit log has a row per outcome (`kind` `carry_over`, by `portal`), with the units added,
  negative for a credit, and the counter before.
- **When counters are lost**: the store of the rate limit service (Redis or Valkey) must persist. Lost
  counters give everyone their whole amount again, with or without tiers. The portal notices when a
  person's counters stand lower than their use and raises explain, records it once in the audit log as
  failed ("lost counters"), and goes on from the counters as they are: it neither adds nor credits what was
  carried over before.
- **Which budgets**: each descriptor whose entries are one tier, the person and else fixed values only. A
  descriptor with a cost centre or a model beside them keeps a counter per tier. So do all when
  `budgets.entries` maps several entry names to `tier`, since a call names one tier only. A tier without an
  amount counts nothing, so calls there are not carried over.
- Each gateway has its own budgets: nothing is carried over between gateways.

## The organisation-wide budget

`gatewayPolicy.rateLimit.organisationBudget.enabled` adds to the key policy a descriptor with one
fixed value, `{name: organisation, expression: '"all"'}`, that every call through it counts on, calls
with keys included. A policy of your own adds the same descriptor. It is an emergency cap: the page
Budgets shows it as "Organisation" with one amount, which applies to every call once set; Usage shows
how much of it is used and offers Credit.

## Requests and raises

A person who needs more asks on My usage, an admin grants it as a raise for the rest of the month
or declines it, and an admin can raise any budget directly
([ADR-022](decisions/ADR-022-budget-requests-and-raises-at-the-counter.md), #157).

### Requests

- My usage offers "Request more" on each of the person's own budgets of the current month, those
  with the person's entry such as the tier per person, and on each key the person owns that has a
  monthly budget and has not expired, on a gateway whose budgets the portal controls. A request has
  an amount and a reason; the person comes from the sign-in alone.
- A counter has one open request per month. A new open request goes once to the admin channel
  (rule `budget_request`, [alerts.md](alerts.md)), linking to the page Budgets.
- The page Budgets lists the month's requests under Requests with the number of open ones. An admin
  grants one, the full amount or less with a reason, or declines it with a reason. My usage lists
  the person's requests of the last 13 months, or of a shorter [retention](#retention), with their
  state, the amount credited and the admin's reason. Both lists show the newest 500 and say when there are more; the number of open
  requests and the alerts count every one.
- An open request of a past month has expired: nobody can grant or decline it any more.

### Raises

A raise credits a counter for the rest of the month: the portal sends one request to the rate limit
service with the counter's descriptor exactly as the gateway sends it and `is_negative_hits`, with
`hits_addend` the credit in budget units. The counter lives in the service's store, so every replica
sees it at once; the raise ends with the month, because the next month's counter has another key.
Amounts, the journal and the FOCUS export stay as they are.

- **What can be raised**: any budget of the policies, by its descriptor and the value of each
  entry (Usage offers Credit on the budgets of an opened person, application or cost centre, on the
  pot of an opened person's cost centre, on the organisation budget and, on the tab Models, on a
  model's budget, the tightest when it has several), and a key's budget (Credit on the key's page). A key's raise sends the key policy's budget descriptor,
  the one entry `apiKey.name` with the limitOverride of `monthly_budget_units`, with the override
  the chart's expression yields: the key's units for a hard budget, the largest counter otherwise.
  The key policy must send to the budgets' rate limit service.
- **Cap**: the portal reads the counter first, as the limit less what remains, a second time with the
  largest limit when the counter stands above its own, and credits at most that less the credits of the
  same counter still being applied. A larger credit is cut to the cap and the answer says so; with nothing left the raise
  is refused. The counter therefore never goes below zero; the service floors it at zero as well.
- **States**: `pending` from the check until the service answers, then `applied` with what remains,
  `failed` when nothing was credited (the service answered without a limit, or the month ended
  between the read and the credit, so nothing was sent), or `unknown` when the call failed after the
  credit may have been sent, or the portal stopped before it recorded an answer: the leader marks a
  raise still pending a minute after it began as unknown. An unknown credit keeps counting against
  the cap of its counter for the rest of the month, as a pending one does, so a second raise never
  takes the counter below what it would be had both landed. A failed or unknown grant leaves the
  request open for another grant or a decline; the Budgets page says the last grant's outcome is
  unknown.
- **Repeats**: `POST /api/v1/raises` takes an optional header `Idempotency-Key`; a second raise with
  the same key on the gateway answers the first raise and credits nothing. The Credit dialog sends
  one key per dialog and keeps it after an unknown outcome, so trying again cannot credit twice.
- **Reads**: the read of the counter has at most a second (`AskWithin`), split across the
  service's addresses, while the raise holds its lock.
- **Audit**: every request, decline and raise has a row in the audit log (`kind` `request`,
  `decline`, `raise`). A raise has a row with the result `pending` when its cap is checked and one
  with its outcome: `done`, `failed` or `unknown` with the error. Its amount is the credit and its
  previous amount the counter before it.
- A raise touches only the counter it names: a person blocked by a cost centre's pot needs a raise
  of that pot, which Usage offers on the opened person and which gives everyone in the cost centre
  more.
- **A key's status after a raise**: the key's spend stays the journal's sum (`spend_month`), and the
  applied raises of the month show beside it (`credited_month`). The status, the used share, the
  budget warning and the gauge `keys_budget_warning` take the credits off the spend, as the counter
  does, so a credited key that may call again shows as active. The alert rule `budget` keeps the
  journal's spend; a threshold it alerted once this month does not alert again.
- The alerts of the organisation's, a cost centre's and a model's budget read the counter, so they
  see a raise at once; a threshold that alerted once this month does not alert again after a raise
  takes the counter below it and the use climbs past it again.

## Alerts

The organisation-wide budget and each cost centre's and model's budget alert when their counter's
use reaches a share of the amount: to `alerts.adminChannel` at `alerts.budgetThresholds`, or to the
channel and at the thresholds that `budgets.alerts` names for the budget. The page Budgets shows
where each budget's alerts go. Tiers per person do not alert. Details are in
[alerts.md](alerts.md#budgets-beyond-keys).

## Not here yet

Budgets of gateways in another cluster are #175.
