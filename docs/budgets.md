# Budgets beyond keys

The portal controls the monthly budgets of people, cost centres, tiers, models and the organisation
for a gateway in its own cluster ([ADR-016](decisions/ADR-016-budget-amounts-in-configmaps-rendered-for-the-rate-limit-service.md),
RFC [#62](https://github.com/mahauber/agentgateway-portal/issues/62)). The budget of a key stays on
the key page ([gateway.md](gateway.md)).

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

- The factor of the cost expression must be `keys.unitsPerEuro` (default 100,000): the portal converts
  amounts in euro with it. At 100,000 the largest amount is €42,949.67295 a counter and month, the
  largest `uint32`; an installation with larger pots sets 10,000 (largest €429,496.72, smallest debit
  €0.0001). The portal refuses an amount above the largest.
- Wrap every claim an entry reads in `default()`. A descriptor whose entry fails to evaluate is
  dropped without an error, and the call is not counted on that budget (agentgateway 1.8.1, read).
- `traffic.rateLimit` is one field: a listener has the descriptors of one policy. To put budgets on
  the key policy's listener, copy its descriptors into your policy or use the organisation budget
  below.

### What each entry means

`budgets.entries` says which field of the journal an entry's value corresponds to, and how the UI
labels it:

| `journal` | The entry's value is | Used for |
|---|---|---|
| `caller` | the person's or machine's subject, `jwt.sub` | the entry of the person: an amount never names it, each person gets a counter of its own |
| `cost_center` | the cost centre of the journal's attribute `cost_center` | the use of a cost centre's pot and the cost centre of a person |
| `model` | the model the caller named | the use of a model's budget |
| `tier` | the budget tier of the access log attribute `portal.budget_tier` | the amount of a person's tier |
| `organisation` | one fixed value | the organisation-wide budget, which counts every call |

An entry without a mapping still gets amounts; the portal shows no use for its budgets.

### The tier in the access log

The journal records each call's budget tier from the attribute `portal.budget_tier`, which must use
the same expression as the descriptor's tier entry:

```yaml
spec:
  frontend:
    accessLog:
      attributes:
        add:
          - name: portal.budget_tier
            expression: '"budget-large" in default(jwt.groups, []) ? "large" : "small"'
```

The chart's access log policy adds it when `gatewayPolicy.accessLog.attributes` lists it.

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

## Amounts

An amount names values for the first entries of a descriptor, never the person's: `tier = large`
gives each person of the large tier that amount, `cost_center = CC-1` is the pot of CC-1,
`cost_center = CC-1, user` each person in CC-1. No values is the descriptor's default for every value
without an amount of its own. A person gets more only through a raise or another tier in the identity
provider.

The page Budgets lists each budget with its amounts. An amount holds for the current month at once;
there are no future amounts and no history in the ConfigMaps. The audit log keeps every change.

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
| Not confirmed | not answered for more than two minutes; the page says what the service answers. The portal keeps asking |
| Not applied | not rendered: no budget descriptor has these entries, the amount names a person, or it is invalid |

The leader renders on every change and every 15 seconds, and sets back any change of the rendered
ConfigMap. What keeps it from rendering, an invalid ConfigMap or policies that do not agree, shows at
the top of the page; the rate limit service keeps the last configuration.

### The ConfigMaps

| ConfigMap | Written by | Content |
|---|---|---|
| `budget-amounts-<gateway>` in `budgets.namespace` | the portal | `amounts.yaml`: a list of `descriptor`, `values`, `units`, with the checksum annotation `agentgateway-portal.dev/checksum` |
| `budget-defaults-<gateway>` in `budgets.namespace` | Helm, from `budgets.defaults` | the same format, in units of `keys.unitsPerEuro` |
| `budget-ratelimit-<gateway>` in `budgets.rateLimit.namespace` | the portal, rendered | the rate limit configuration of the domain, with the status annotation `agentgateway-portal.dev/status` |

The portal's ConfigMaps are never in Git. An Argo CD or Flux application that renders the chart must
not manage or prune them.

A hand edit of `budget-amounts-<gateway>` changes its checksum. A valid one is taken over: the audit
log records each amount that differs from the newest one it holds, by "outside the portal", and the
portal adopts the ConfigMap. An invalid one is shown as an error, and the rendered configuration stays
as it was. A deleted ConfigMap counts as an edit that removes every amount.

To move an amount from the portal to Git, add it to `budgets.defaults`, deploy, and remove it on the
page Budgets, which brings Git's value back.

### Backup

The amounts are backed up with the cluster's Kubernetes backup, like keys; the audit log with
Postgres ([scale.md](scale.md#backup)).

## Use

Usage shows, for the current month, the budgets of each person and application, each cost centre
and each model where the entries' mapping allows it, and the organisation budget at the top; My usage
shows the person's own: amount, used, remaining and since when it is used up. Used is the journal's
exact spend of the budget's calls, so the gateway's counter, which rounds each call and is debited
after the response, runs a little ahead. "Used up since" is the time of the newest call counted on
the budget once the journal's spend reached the amount.

- A person's budget takes the cost centre and the tier of the person's newest call this month.
- A person whose tier changes mid-month starts a new counter at zero until the carry-over of a later
  release; the page shows the budget of the newest tier.

## The organisation-wide budget

`gatewayPolicy.rateLimit.organisationBudget.enabled` adds to the key policy a descriptor with one
fixed value, `{name: organisation, expression: '"all"'}`, that every call through it counts on, calls
with keys included. A policy of your own adds the same descriptor. It is an emergency cap: the page
Budgets shows it as "Organisation" with one amount, which applies to every call once set; Usage shows
how much of it is used.

## Not here yet

Raises at the counter, the reconciliation of journal and counter and the carry-over at a tier change
follow in later releases of #62; budget requests by people are #157; budgets of gateways in another
cluster are #175.
