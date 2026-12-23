# Gateway configuration for the journal

The journal records one model call per OTLP log record of agentgateway's access log. This
page lists what the gateway must export so that the journal can attribute each call and split its
cost by token direction. The attribute names are fixed: `journal.DefaultMapping` reads exactly
these, and the Helm chart renders them. Read against agentgateway 1.8.0.

## Export

An AgentgatewayPolicy on the Gateway or listener sends the access log to the OTLP port of the
portal's Service, with every attribute of [Caller attributes](#caller-attributes) and
[Cost per direction](#cost-per-direction) under `attributes.add` (one shown; Service name and
namespace as installed):

```yaml
spec:
  frontend:
    accessLog:
      attributes:
        add:
          - name: caller_kind
            expression: 'default(apiKey.name, "") != "" ? "virtual_key" : "person"'
      otlp:
        backendRef:
          kind: Service
          name: agentgateway-portal
          namespace: agentgateway-portal
          port: 4318
        protocol: HTTP
        path: /v1/logs
        filter: has(llm.requestModel)
```

- The journal takes OTLP/HTTP with protobuf bodies (`application/x-protobuf`), plain or gzip, on
  `/v1/logs`. A record with a model but no cost is written at 0 and marked unpriced when its HTTP
  status is 2xx (see [Calls without a price](#calls-without-a-price)). A record without a model,
  or a failed call without a cost, counts as `no_cost` and is not written.
- One request may carry at most `OTLP_MAX_RECORDS` records (chart value
  `journal.intake.maxRecords`, default 2048) in at most `OTLP_MAX_BODY_MIB` MiB (default 4); a
  larger one gets 413, which the gateway does not retry. agentgateway 1.8.0 sends at most 512
  records per request unless `OTEL_BLRP_MAX_EXPORT_BATCH_SIZE` says otherwise. While
  `OTLP_MAX_CONCURRENT_REQUESTS` requests run, the journal answers 503, which the gateway retries.
- A record may carry at most 10^12 tokens in each direction (input, output, cache read, cache
  write). A record above that is not written and counts as `too_many_tokens`; a count that is not a
  whole number from 0 up counts as `invalid`.
- Put the attributes under `accessLog.attributes`. The OTLP export takes them as long as
  `accessLog.otlp.attributes` is not set; once it is set, it replaces them for the export, and
  every attribute below must be listed there instead (`crates/agentgateway/src/proxy/httpproxy.rs`,
  lines 215 to 224 at v1.8.0).
- The chart refuses to render when `gatewayPolicy.accessLog.attributes` holds an attribute that its
  access log policy adds itself: `portal.gateway`, `portal.caller_name` unless
  `gatewayPolicy.accessLog.callerNameClaim` is empty, `portal.person` unless `people.idClaim` is
  `sub`, and `portal.tags.<name>` for each name of `keys.metadataNames`. For an expression of your
  own for `portal.caller_name`, set `callerNameClaim` to an empty string.
- agentgateway leaves out an attribute whose expression fails or yields null, for example any
  `llm.cost.…` of a call the price catalog cannot price (`telemetry/log.rs`, lines 640 to 648).
  The journal treats a missing attribute as described in the tables.

## Sender credentials

Off by default, the intake takes every request that reaches its port. With
`journal.intake.auth` it checks who sends (ADR-018):

- **A gateway** sends a bearer token of its own. The portal holds only the token's SHA-256, in the
  Secret `journal.intake.auth.tokenHashesSecret` of the release namespace: one key per gateway,
  named after it (`default` for the gateway of `gateway`), one hash per line in lowercase hex. It
  reads the Secret again every ten seconds; the kubelet updates a mounted Secret within about a
  minute or two. A reload that is malformed, or that would leave a gateway that had a hash without
  any, is refused with a warning in the log and the previous hashes stay; removing a gateway's last
  token takes a restart. `journal_intake_token_hashes{gateway}` counts the hashes each pod has
  loaded.
- **An OpenTelemetry Collector** that relays the access log sends its projected ServiceAccount
  token for the audience `journal.intake.auth.tokenAudience` (default `agentgateway-portal`). It is
  listed in `journal.intake.auth.collectors` with its ServiceAccount, its cluster (empty for the
  portal's, or a gateway of `gateways` with a `kubeconfigSecret`) and the gateways it relays. The
  portal checks the token with a TokenReview in that cluster and caches a passed one for a minute.
  Give each installation an audience of its own, such as `agentgateway-portal.<release namespace>`,
  never one the Kubernetes API server accepts: the portal refuses the in-cluster names of the API
  server and, at start, the service account issuer of every cluster a Collector names. The review
  proves only which ServiceAccount sends; the gateways it may write for are those `collectors`
  lists, in any cluster, so a remote cluster's TokenReview vouches for whatever the values list.
  At most four reviews run at once, each for at most five seconds; a request that finds no free
  review slot gets 503 at once, which the sender retries, unless an earlier review of the same token
  passed and the token has not expired: then it is accepted and counts in
  `journal_intake_review_fallbacks_total`.
- **Every credential writes only for its gateways.** A model call whose `portal.gateway` (`default`
  without it) is not one of them is refused alone and counted as
  `journal_records_ignored_total{reason="gateway_mismatch"}`; the request gets 200 with an OTLP
  partial success that counts the refused records, and the other records are written.
- **A request without a known token gets 401**, which agentgateway does not retry: the batch is
  lost. It counts in `journal_intake_unauthenticated_total` (`reason` `missing` or `unknown`). A
  TokenReview that fails or finds no free slot gets 503, which the sender retries, and counts in
  `journal_intake_review_errors_total` (`reason` `failed` or `busy`).
- With `tokenHashesSecret` or `collectors` set and `enabled: false`, the portal checks and counts
  but takes every request and writes every call. A call whose gateway the credential may not write
  for counts in `journal_records_gateway_mismatch_observed_total` instead of being refused, and the
  log names the sender and the gateway. Use it to see that every sender's credential is accepted and
  claims only its own gateways before turning `enabled` on. `journal_intake_auth_mode` says which mode a pod is in, and
  `journal_intake_credential_last_used_timestamp_seconds{kind, name, id}` when the pod last
  accepted each loaded token (`id`: the first twelve hex characters of its hash) and each
  Collector (`id`: `<namespace>/<serviceAccount>`), 0 before the first.

### A gateway's token

The gateway sends the token through an AgentgatewayPolicy with `backend.auth.secretRef` on an
AgentgatewayBackend in its own namespace that points at the portal's OTLP Service, and its access
log policy sends to that backend instead of to the Service. For the default gateway the chart
renders both when `gatewayPolicy.accessLog.tokenSecret` names the Secret (key `Authorization`):

```yaml
apiVersion: agentgateway.dev/v1alpha1
kind: AgentgatewayBackend
metadata:
  name: agentgateway-portal-otlp
  namespace: ai-gateway
spec:
  static:
    host: agentgateway-portal-otlp.agentgateway-portal.svc.cluster.local
    port: 4318
---
apiVersion: agentgateway.dev/v1alpha1
kind: AgentgatewayPolicy
metadata:
  name: agentgateway-portal-keys-otlp-token
  namespace: ai-gateway
spec:
  targetRefs:
    - group: agentgateway.dev
      kind: AgentgatewayBackend
      name: agentgateway-portal-otlp
  backend:
    auth:
      secretRef:
        name: agentgateway-portal-otlp-token
```

and in the access log policy:

```yaml
      otlp:
        backendRef:
          group: agentgateway.dev
          kind: AgentgatewayBackend
          name: agentgateway-portal-otlp
```

The gateway check (`GET /api/v1/gateway` and the key list) names every AgentgatewayPolicy of another
namespace that references the backend carrying a gateway's token (`token_reference_warnings`), whatever
the controller's grant mode; a reference that `route-and-policy` refuses stays listed until it is
removed.

The token policy applies to all traffic to its backend, not only to the access log. An HTTPRoute of
the gateway's namespace whose backendRef is that backend sends with the gateway's token, and the
intake writes its records for that gateway; the copy of a request that the route's `RequestMirror`
filter sends there carries the token too, but no body (tried on kind with 1.8.0 and 1.8.1 on
2026-12-22; through a backend without the token policy the intake refused both). Whoever may create
HTTPRoutes in that namespace and call the gateway can therefore write calls for the gateway without
reading its Secret, and the NetworkPolicy of the OTLP port does not stop them, since the gateway's
proxy sends the request. Before turning `enabled` on, leave HTTPRoutes in that namespace to those who
may hold the token.
[ADR-018](decisions/ADR-018-a-credential-per-sender-at-the-otlp-intake.md) names two narrower
attachments that were tried; the chart renders neither.

Do not put the policy on the portal's OTLP Service instead: a policy on a Service applies to every
proxy that calls it, so another gateway that sends to the same Service would send this gateway's
token. For a gateway in another cluster, the backend's `host` and `port` are those of the ingress
that terminates TLS in front of the portal's OTLP Service; the token travels in a header and must
not cross a network in plain text.

Before turning `enabled` on, set `AGW_BACKEND_REF_GRANT_MODE=route-and-policy` on the agentgateway
controller of every cluster whose gateways send a token (with its Helm chart:
`controller.extraEnv.AGW_BACKEND_REF_GRANT_MODE`). Under the default `route`, an AgentgatewayPolicy
of any namespace may reference an AgentgatewayBackend of another namespace without a ReferenceGrant,
and the token on that backend goes with its calls; `route-and-policy` requires a ReferenceGrant in
the backend's namespace. The chart renders a ReferenceGrant for every reference of its own policies
to another namespace (the access log to the portal's OTLP Service without
`gatewayPolicy.accessLog.tokenSecret`, a rate limit Service in another namespace), so they work under
either mode; a policy of your own that references another namespace needs a ReferenceGrant there.

`hack/otlp-token.ts` issues and rotates the tokens:

```bash
bun run hack/otlp-token.ts issue --gateway staging \
  --portal-context production --portal-namespace agentgateway-portal \
  --sender-context staging --sender-namespace ai-gateway
```

`issue` generates a token, adds its hash to the portal's Secret (`--portal-secret`, default
`agentgateway-portal-otlp-tokens`) beside the ones there, waits until every running portal pod that
checks credentials has loaded it, and then writes the token into the gateway's Secret
(`--sender-secret`, default `agentgateway-portal-otlp-token`, key `Authorization`). It prints the
token's id; the token itself is never printed. Running it again is the rotation: both tokens work
until `retire --gateway staging --token <old id> --sender-namespace ai-gateway --confirm` removes the
old hash. It refuses while the gateway's Secret still holds that token, and while a portal pod has
accepted it within `--idle` seconds (default 300); the last-use gauges live in memory, so an idle
gateway or a restarted pod shows none, and the Secret is the check that holds then. `--dry-run` shows
what `issue` would change.

To turn the check on: issue a token per gateway, set `gatewayPolicy.accessLog.tokenSecret` and the
policies of the other gateways, set `route-and-policy` on the controllers, set `tokenHashesSecret`
with `enabled: false`, and once every
sender's last-use gauge moves and `journal_intake_unauthenticated_total` and
`journal_records_gateway_mismatch_observed_total` stay still, set `enabled: true`.

### A Collector's token

A Collector sends its projected token with the extension `bearertokenauth`, which reads the file
again when the kubelet renews it:

```yaml
extensions:
  bearertokenauth:
    filename: /var/run/secrets/portal/token
exporters:
  otlphttp/journal:
    endpoint: https://portal-otlp.example.org
    auth:
      authenticator: bearertokenauth
```

with a projected volume in the Collector's pod:

```yaml
volumes:
  - name: portal-token
    projected:
      sources:
        - serviceAccountToken:
            path: token
            audience: agentgateway-portal
            expirationSeconds: 3600
```

The portal needs `tokenreviews` `create` in the Collector's cluster: the chart grants it in its own
cluster when a Collector without `cluster` is listed, and `hack/remote-gateway.sh --token-review`
in a remote one. A Collector that receives the access log of gateways should itself admit only
those gateways (its own receiver's NetworkPolicy or authentication), since it speaks for every
gateway it lists.

## Attributes agentgateway writes itself

| Attribute | Journal field | Note |
|---|---|---|
| `agw.ai.usage.cost.total` | total cost | the exact decimal as a string; without it a call with HTTP status 2xx is recorded at 0 and marked unpriced, any other counts as `no_cost` |
| `agw.ai.original_model`, else `gen_ai.request.model` | model | the model the caller named |
| `gen_ai.request.model` | real model | the model that served the call |
| `gen_ai.usage.input_tokens` | input tokens | includes the tokens read from and written to the prompt cache |
| `gen_ai.usage.output_tokens` | output tokens | |
| `gen_ai.usage.cache_read.input_tokens` | cache read tokens | |
| `gen_ai.usage.cache_creation.input_tokens` | cache write tokens | |
| `http.response.status_code`, else `http.status` | HTTP status | |
| `duration` | duration | the time from the request to the end of the response as `<n>ms` (`telemetry/log.rs`, line 2259 at v1.8.0 and v1.8.1, read; recorded on kind with 1.8.0 and 1.8.1); shown in the call log, a record without it or with another form is recorded without a duration |
| `jwt.sub` | caller of a person or application | the subject of the validated JWT, read when the record has no [`portal.person`](#person-attribute) |

The journal identifies a call by the trace and span id of its log record, which the call log shows
as the trace id and links to the tracing UI of `tracing.urlTemplate`. On the kind test's stack,
which configures no tracing, every record came without them (agentgateway 1.8.1, tried
2026-12-14): the journal identified the calls by a hash of the record, and the call log showed no
trace id and no link. Trace links need the gateway's tracing; that it then fills the record's trace
and span id was not tried.

## Caller attributes

| Attribute | CEL expression | Journal use |
|---|---|---|
| `caller_kind` | `default(apiKey.name, "") != "" ? "virtual_key" : "person"` | `person`, `machine` or `virtual_key`; a record without it counts as `person`. A gateway with application callers sets `machine` from a claim of its identity provider. |
| `virtual_key` | `apiKey.name` | the caller of a call with `caller_kind` `virtual_key`: the key's name, which stays the same across rotations |
| `cost_center` | `apiKey.cost_center` | the cost centre; a gateway whose tokens carry one reads it with `default(jwt.<claim>, apiKey.cost_center)` |
| `user_agent` | `request.headers["user-agent"]` | the client, as the product token of the User-Agent |
| `agent_namespace` | an expression that yields the agent's namespace for agent calls only | optional; when present, the call is an agent's and the namespace its caller |

A record with `caller_kind` `person` or `machine` but neither `portal.person` nor `jwt.sub`, or
`virtual_key` but no `virtual_key`, counts as `no_caller` and is not written.

## Gateway attribute

| Attribute | CEL expression | Journal use |
|---|---|---|
| `portal.gateway` | the gateway's name as a string literal, such as `'"staging"'` | the gateway of the call, a name of `gateways` in the chart's values ([remote-gateways.md](remote-gateways.md)); a record without it belongs to `default`, the gateway in the portal's own cluster |

The chart's access log policy sets it to `"default"`. A value that is not 1 to 32 characters of
`a-z`, `0-9` and `-` makes the record `invalid`. agentgateway writes an attribute `gateway` of its
own with the Gateway's `<namespace>/<name>`; the journal does not read it, since two clusters can
have Gateways of the same name. A name that is not configured is recorded as it is: its costs
appear in the cost data and FOCUS, but no key page shows them.

## Caller name attribute

| Attribute | CEL expression | Journal use |
|---|---|---|
| `portal.caller_name` | a claim of the caller's token, such as `jwt["preferred_username"]` or `jwt["email"]` | the name of the caller, stored with each call (`journal_event.caller_name`) and, from the newest call, with the daily and monthly sums; the page Usage shows the newest name of each person and application (caller kind `machine`) and falls back to the subject |

The chart's access log policy renders it from `gatewayPolicy.accessLog.callerNameClaim` (default
`preferred_username`; a dotted path such as `realm.user_name` reads a nested claim, and an empty
value leaves the attribute out). A policy of your own adds it beside the others:

```yaml
spec:
  frontend:
    accessLog:
      attributes:
        add:
          - name: portal.caller_name
            expression: 'jwt["preferred_username"]'
```

- Calls with a virtual key carry no token, so the expression fails and agentgateway leaves the
  attribute out; they are shown by the key's name.
- The journal takes a value of 1 to 255 bytes of valid UTF-8 without control characters; any other
  value is left out and the call is recorded without a name, never refused.
- The portal never asks the identity provider for a name. A person whose token carries no such
  claim is shown by subject; a renamed person shows the new name from the first call after the
  change.
- Each gateway's access log policy needs the attribute; a gateway in another cluster
  ([remote-gateways.md](remote-gateways.md)) adds it to its own.

## Person attribute

| Attribute | CEL expression | Journal use |
|---|---|---|
| `portal.person` | the claim of `people.idClaim`, such as `jwt["oid"]` | the caller of a call with `caller_kind` `person` or `machine`, read before `jwt.sub` |

The portal finds a person's own calls on My usage under the id the journal records for them, and
reads that id from the portal's ID token with the claim of `people.idClaim` (`OIDC_PERSON_CLAIM`,
default `sub`). With the default the journal records `jwt.sub`, and both must be the same subject
of the same issuer. Entra ID issues a subject per app registration, so a gateway and a portal with
registrations of their own see two subjects of one person; its `oid` is the same in both. Set
`people.idClaim: oid` then: the portal reads `oid` at sign-in, and the chart's access log policy
adds the attribute, which it renders from the value as `jwt["oid"]` (a dotted path such as
`ext.person` as `jwt["ext"]["person"]`). With `sub` the chart adds nothing. A policy of your own,
such as that of a gateway in another cluster ([remote-gateways.md](remote-gateways.md)), adds it
beside the others:

```yaml
spec:
  frontend:
    accessLog:
      attributes:
        add:
          - name: portal.person
            expression: 'jwt["oid"]'
```

- The claim must never change for a person and never pass to another: whoever signs in with a value
  sees the usage and the budgets recorded under it. Do not use an e-mail address or a user name
  (`email`, `preferred_username`, `upn`), which a provider can change or give to someone else.
- The journal reads it for people and applications (caller kind `machine`) alike; an
  application's token of Entra ID carries the `oid` of its service principal.
- A token without the claim makes the expression fail; agentgateway leaves the attribute out, and
  the journal records the call under `jwt.sub`, never drops it. The same holds for a claim whose
  value is not a string of at most 255 bytes, such as a number; the portal's sign-in reads strings
  only, so My usage says the person id is missing then.
- Calls recorded before the change stay under the subject: they carry no `oid` and cannot be
  mapped. My usage shows a person's calls from the change on, and the page Usage lists the person
  under the subject for the time before it.
- A sign-in whose ID token lacks the claim still works; My usage then says that the person id is
  missing, and the portal's log names the claim (`the ID token names no person id`).
- Budgets per person ([budgets.md](budgets.md)) count under the value the budget policy's person
  entry reads; it must read the same claim, `default(jwt.oid, jwt.sub)` here. A change of the claim
  starts these counters again at zero, so make it at the start of a month.
- Key owners stay bound to the subject and issuer of the portal's sign-in (ADR-019), and the audit
  and sessions record the subject as before.

## Tier attribute

| Attribute | CEL expression | Journal use |
|---|---|---|
| `portal.tier` | the expression of the tier entry in the budget policy, such as `'"budget-large" in default(jwt.groups, []) ? "large" : "small"'` | the budget tier of a call with `caller_kind` `person` or `machine`, stored with the call (`journal_event.tier`); the tier of the person's newest call is their tier in the month |

Only installations with a budget per tier and person need it ([budgets.md](budgets.md#the-tier-in-the-access-log)):
with it the portal carries what a person used in one tier over to the next when the tier changes. The
chart does not add it, because the tier rule is in the operator's budget policy; a policy of your own
adds it beside the others, the chart's takes it in `gatewayPolicy.accessLog.attributes`. The journal takes
a value as it takes `portal.caller_name` and leaves out any other, never the call. Without the
attribute nothing changes.

The filter of that listener's export must let refused calls through,
`has(llm.requestModel) || response.code == 429`. The journal reads the tier from a record that it otherwise
ignores as `no_cost`, so that a person who is refused in their new tier is known to be in it.

## Key metadata attributes

A key's metadata (`keys.metadataNames` in the chart's values, `KEYS_METADATA_NAMES`) lives in its
Secret under `metadata.tags`, so the gateway's CEL sees it as `apiKey.tags`. For each name of the
allow list the access log carries one attribute:

| Attribute | CEL expression | Journal use |
|---|---|---|
| `portal.tags.<name>` | `apiKey.tags["<name>"]` | the value of that pair, recorded with the call (`journal_event.tags`), in the daily sums and in the FOCUS tag `agentgateway/<name>` |

The chart's access log policy renders one such attribute per name. A policy of your own adds them
beside the others, for example with `keys.metadataNames: [project, environment]`:

```yaml
spec:
  frontend:
    accessLog:
      attributes:
        add:
          - name: portal.tags.project
            expression: 'apiKey.tags["project"]'
          - name: portal.tags.environment
            expression: 'apiKey.tags["environment"]'
```

- A key without metadata, or without that name, has no such field; the expression fails, and
  agentgateway leaves the attribute out. Calls of people, applications and agents have no `apiKey` and
  carry none.
- The journal reads only the names of its allow list and only values the portal itself would
  write (1 to 128 characters, no control characters, no space at either end); any other attribute
  under `portal.tags.` is ignored, and the call is recorded without it, never refused.
- Every gateway of the portal shares the allow list; the access log policy of a gateway in another
  cluster ([remote-gateways.md](remote-gateways.md)) needs the same attributes.
- The daily sums are kept per set of metadata. On the day a key's metadata changes, the calls
  before and after the change sum into separate daily sums and FOCUS rows, each with its own
  values and exact cost, as the single calls in the call log do.

Tried on kind with agentgateway 1.8.1 (`mise run test:kind`): a key with two pairs made the journal
record both on every call and the FOCUS export tag its rows with them.

## Cost per direction

agentgateway 1.8.0 logs only the total cost; the cost of each direction reaches the access log only
through these attributes:

| Attribute | CEL expression |
|---|---|
| `agw.ai.usage.cost.output` | `llm.cost.output` |
| `agw.ai.usage.cost.reasoning` | `llm.cost.reasoning` |
| `agw.ai.usage.cost.output_audio` | `llm.cost.outputAudio` |
| `agw.ai.usage.cost.cache_read` | `llm.cost.cacheRead` |
| `agw.ai.usage.cost.cache_write` | `llm.cost.cacheWrite` |
| `agw.ai.usage.cost.cache_write_details.1h` | `"1h" in llm.cost.cacheWriteDetails ? llm.cost.cacheWriteDetails["1h"] : 0.0` |
| `agw.ai.usage.cost.cache_write_details.12h` | `"12h" in llm.cost.cacheWriteDetails ? llm.cost.cacheWriteDetails["12h"] : 0.0` |

The journal adds them up per direction in exact decimals:

- output: `output` + `reasoning` + `output_audio`;
- cache read: `cache_read`;
- cache write: `cache_write` + `cache_write_details.1h` + `cache_write_details.12h`;
- input: the total minus the three above, so it also holds the cost of input audio, pages and audio
  duration, and the four always add up to the total.

A record without at least one attribute of each of the three groups, with a part that is not a
non-negative decimal, or whose parts exceed the total, is written with all four parts 0 and counted
as `journal_records_unsplit_total`; the FOCUS export then puts its whole cost on the row of the
uncached input tokens.

What the source of v1.8.0 shows (read, not tried on a cluster):

- `llm.cost` is the `Breakdown` of the price catalog (`pub cost: Option<llm::catalog::Breakdown>`,
  `crates/agentgateway/src/cel/types.rs`, line 1722). CEL reads its fields `total`, `input`,
  `output`, `cacheRead`, `cacheWrite`, `reasoning`, `inputAudio`, `outputAudio`, `pages` and
  `audioDuration` as doubles, and `cacheWriteDetails` as a map that holds `1h` and `12h` only when
  they are not 0 (`DynamicType for Breakdown`, `crates/agentgateway/src/llm/catalog/mod.rs`, lines
  754 to 875).
- `total` is the sum of all of them, `cache_write_1h` and `cache_write_12h` included
  (`Breakdown::total`, `crates/agentgateway/src/llm/catalog/model.rs`, line 622). Reasoning and
  output audio tokens are taken out of the output tokens, input audio out of the input tokens, and
  priced at their own rate or that of their direction (`usage_for` in `llm/catalog/mod.rs`, line
  1012; `Rates::breakdown` in `llm/catalog/model.rs`, line 638).
- The access log carries the exact total as a string (`telemetry/log.rs`, lines 1857 and 2153); the
  parts as decimal strings go to trace spans only (lines 1858 to 1890). A double from CEL reaches
  OTLP as a number (`json_value_to_value_bag` and `to_any_value` in `telemetry/log.rs`); the
  journal reads doubles, integers and decimal strings.

Because CEL hands the parts over as doubles, a part with more than 15 significant digits comes
back rounded; the journal puts the difference on input, so the sum stays exact.

The price catalog decides what the cache parts hold: a model without a `cacheRead` or `cacheWrite`
rate has those tokens priced as input, so their cost is in `llm.cost.input`, and the cache part is
0 while the tokens are still counted. Give every model with prompt caching both rates.

## Currency

agentgateway logs a call's cost as a number without a currency (`agw.ai.usage.cost.total`,
`llm.cost.*`), priced from its model catalog. Its built-in catalog holds USD list prices ("Values
are USD per 1M tokens", `ui/src/pages/Costs.tsx` at v1.8.1, read); a catalog of your own
(`AgentgatewayParameters.spec.modelCatalog`) is in whatever currency its rates are written in. The
chart value `currency` (`CURRENCY`, ISO 4217 in capital letters, default `USD`) tells the portal
which one that is, for the whole installation (ADR-020):

- Every gateway, in the portal's own cluster or another, must price in that currency. The portal
  converts nothing and cannot check it: a gateway whose catalog is in another currency adds its
  costs to the others' as if they were in `currency`.
- The UI formats every amount in it, budgets of keys and [budgets beyond keys](budgets.md) are
  amounts in it, the cost expression of a budget multiplies the catalog's cost by
  `keys.unitsPerCurrencyUnit` (default 100,000 units per unit of `currency`), alert texts name its
  code after each amount, and the FOCUS export writes it as `BillingCurrency`. There are no
  `PricingCurrency…` columns: FOCUS 1.5 asks for them only when the pricing and the billing
  currency differ, which they never do without conversion.
- The journal stores the cost as the catalog yields it, in the columns `cost_eur…`, whose names
  stay for compatibility with the database of the platform the journal was ported from. The
  currency is not stored with it: a change of `currency` relabels every past month in the UI and in
  the export without converting it. Choose it once at installation: `USD` with agentgateway's
  built-in catalog, the currency of your rates with a catalog of your own.
- A client other than the portal that reads the FOCUS views directly, such as Superset, sees
  `BillingCurrency` `EUR` unless its role sets `agentgateway_portal.billing_currency`;
  `superset/focus-reader.sql` sets it on the role `focus_reader` to its `--set currency`, which
  must name the same code ([superset.md](superset.md)).

## Estimates, not the invoice

Every cost in the portal, in the FOCUS export and in the Superset dashboard is what agentgateway
calculates from the tokens of a call and the rates of its price catalog. It is an estimate, not what the
provider invoices: a discount, a commitment, a credit, a tax or a changed price is in it only as far as the
catalog's rates carry it, and a call [without a price](#calls-without-a-price) counts 0.

The export writes this estimate into `BilledCost`, as into `EffectiveCost`, `ListCost` and
`ContractedCost`. FOCUS 1.5 defines `BilledCost` as "the cost of a charge as invoiced by the invoice
issuer in a given billing period" and asks for invoiced amounts, not estimated ones
([Billed Cost](https://focus.finops.org/docs/specification/v1-5/columns/cost-and-usage/billed-cost/)).
The portal issues no invoice, so its `BilledCost` cannot be reconciled with one.

**Do not add the export to the provider's bill.** Both hold the cost of the same calls, so a report or
FinOps tool that loads both counts it twice. Take what you pay from the bill, and use the portal's rows,
whose `ServiceName` is `agentgateway`, beside it to see how the cost divides among people, keys, cost
centres and models.

## Calls without a price

A model without an entry in agentgateway's model catalog (`AgentgatewayParameters.spec.modelCatalog`)
has no `llm.cost`. Calls to it pass: the chart's policy does not refuse them, and they cost
nothing.

- The budget descriptor debits nothing, so they do not count on any budget, a key's included.
- The journal records each successful call (HTTP 2xx) at 0 in every direction and marks it
  unpriced: `journal_event.unpriced`, `journal_daily.unpriced_requests`, the FOCUS tag
  `agentgateway/unpriced`, `unpriced_calls` in `/api/v1/costs/summary` and in a key's
  `by_model[]`, and the counter `journal_records_unpriced_total`. The UI marks them "no price",
  and warns when a model that had a price lost it ([A price catalog that fails to
  parse](#a-price-catalog-that-fails-to-parse)).
- A model with an entry whose rates are 0 has `llm.cost` (`llm.costRates` is set also when the
  rates are 0, `project` in `crates/agentgateway/src/llm/catalog/mod.rs`); its calls are recorded
  at 0 and not marked.

Set a price in the model catalog for every model that should cost something, and give a
deliberately free model an explicit price of 0. Access to a model is controlled by model lists: a
key calls only the models of its `models`, and people and applications with tokens only those their
group's model list in the operator's own policies admits. A key with `*` calls every model of the
listener, also one added later without a price, and the UI warns about it.

Tried on kind with 1.8.0 and 1.8.1 (`mise run test:kind`): a call to a model missing from the
catalog answered 200, did not count on a budget of €0.00001 and was recorded at 0 marked
unpriced; a call to a model priced at 0 answered 200 and was recorded at 0 without the mark.

## A price catalog that fails to parse

agentgateway takes a configured price catalog whole or not at all: it must be valid JSON without a
field unknown to that version, and every rate, a price per million tokens, a decimal string that is
not negative and has at most six digits after the point (`"2.5"` passes, `"0.1234567"` fails;
`Money::parse` and `Catalog::validate` in `crates/agentgateway/src/llm/catalog/model.rs`). One bad rate fails the
whole catalog. What follows, read in `crates/agentgateway/src/llm/catalog/mod.rs` at v1.8.1
(`ModelCatalog::new`, `watch_catalog_files`), not tried:

- A proxy that starts with such a catalog logs the warning `model catalog overlay load failed;
  using built-in catalog until the configured sources become valid` and prices with its built-in
  catalog alone. Every model priced only in the configured catalog, each one of a `custom`
  provider among them, has no price on that proxy.
- A running proxy whose catalog file changes to one that fails logs `failed to reload model
  catalog; keeping last valid catalog` and keeps its prices. They are lost only when a proxy pod
  starts with the bad catalog: at a rollout, a restart, a rescheduled pod or a scale-up, possibly
  days after the change, and at first on some pods only.

Calls keep answering 200, and only the proxy log names the cause. In the portal:

- the journal records those calls at 0, marked unpriced, and budgets debit nothing for them (see
  [Calls without a price](#calls-without-a-price));
- the cost data page and the key detail warn about a model that had a price within the last 7
  days and whose last call with a price was followed by calls without one, with the time of that
  last call and the number of calls since (`price_losses` in `GET /api/v1/costs/summary` and in a
  key's `usage`); a model that never had a price in those 7 days gets no warning;
- the counter `journal_records_unpriced_total` rises. The chart's optional PrometheusRule
  (`prometheusRule.enabled`) fires the alert `AgentgatewayPortalUnpricedCalls` when it rose within
  the last 15 minutes. Calls to a model priced at 0 are not counted, so the alert fires for models
  without a price, whether they lost it or never had one: give a model that is meant to be free
  the price 0, not none.

Check the catalog after every change:

1. Before applying it, check every rate of the models you price yourself against the rules above.
2. Start a new proxy pod, for example by deleting one so that its Deployment replaces it, and read
   its log (`kubectl logs -n <gateway namespace> <new pod> | grep 'model catalog'`): `model catalog
   loaded` with the number of providers and models means the catalog was taken; `model catalog
   overlay load failed` means it was not and gives the reason.
3. Make a call with a virtual key to a model priced only in your catalog and open the key in the
   portal: the model
   must not be marked "no price", and neither the key page nor the cost data page may warn that a
   model lost its price.

## Prices on the page Models

The page Models shows what calls were charged at last, read from the journal, not from the price
catalog: agentgateway merges its built-in catalog with the configured ones on each proxy, and no
place outside the proxy holds the result. Per model and token direction the page takes the newest
call of the last 28 days with tokens of that direction and a cost per direction, and divides that
cost by those tokens. For a plain rate the result is the catalog's rate. It is the average of that
one call where the catalog has more than one rate for a direction:

- **Output** holds reasoning and output audio tokens, **input** everything the gateway charges outside
  the four directions, such as input audio or pages, and **cache write** the rates for 5 minutes, one
  hour and twelve hours.
- A **tier** by context size (`contextOver`) or by service tier shows as the tier of that call; the
  journal does not record which one it was.
- **Cached tokens without a rate** of their own in the catalog are charged as input
  ([Cost per direction](#cost-per-direction)). The page then says "in input" instead of a price, and
  takes the input price from a call without such tokens; without one it shows none.

A call is assigned by the model name the caller sent and the name the provider was asked for
(`agw.ai.original_model` and `gen_ai.request.model`). A call to a virtual model belongs to the target
whose upstream name it carries. Two targets with one upstream name, for example the same model at two
providers, cannot be told apart in the access log: the price then stands at the virtual model, and
its targets say "Calls cannot be told apart". A public target gets its own price once it is called by
its own name.

What the page says without a price:

| Text | Meaning |
|---|---|
| No calls since *day* | the journal has no call of the model in the last 28 days |
| No price | the gateway had no price for it: [Calls without a price](#calls-without-a-price) |
| No cost per direction | the access log carried the total cost only: [Cost per direction](#cost-per-direction) |
| newest call without a price | the price shown is from an earlier call; the model may have lost it: [A price catalog that fails to parse](#a-price-catalog-that-fails-to-parse) |

A new price in Git shows after the first call it was charged at.

## Budget modes

A key's metadata says what happens once its monthly budget is used up (`budget_mode`): `hard`
(the key has no `budget_mode`) refuses calls with 429 until the month ends, `soft` never refuses
calls for the budget, and `throttle` lets calls go on at `throttle_requests_per_minute` requests
per minute. The gateway enforces the mode; the portal only writes the metadata, as for every other
limit, and warns in the UI and with the gauge `keys_budget_warning` when a key's spend in the
journal reaches a threshold of `KEYS_BUDGET_WARNINGS` (chart value `keys.budgetWarnings`, default
80 and 100 %). The chart's key policy renders what follows; a policy of your own needs the same.

### Soft

The budget descriptor's `limitOverride` gives keys in another mode than `hard` the largest limit
`requestsPerUnit` takes, 4,294,967,295 units (a `u32` in agentgateway, `DescriptorLimitOverride`
in `crates/agentgateway/src/http/remoteratelimit.rs`, and in the rate limit service's
`RateLimitOverride`), so the counter keeps counting and never refuses below 42,949.67 in `currency` at
the default 100,000 units per currency unit:

```yaml
- entries:
    - name: virtual_key
      expression: apiKey.name
  unit: Tokens
  cost: 'int(math.round(llm.cost.total * 100000.0))'
  limitOverride: '{"unit": "month", "requestsPerUnit": default(apiKey.budget_mode, "hard") == "hard" ? int(apiKey.monthly_budget_units) : 4294967295}'
```

The counter is the same in every mode (its key is the domain, the entries and the month, not the
limit), so a key that changes its mode within a month keeps what it spent.

### Throttle

agentgateway 1.8 has no condition on a counter: CEL does not see the state of the rate limit
service, and every descriptor counts on its own. What makes throttling work is the rate limit
service's quota mode (`quota_mode` of envoyproxy/ratelimit; groups since commit `63c7e9c` of
2026-09-28, kept for a request with `limitOverride` since `e91c104` of 2026-11-21): it answers `OVER_LIMIT` for a request only when every group of
quota-mode descriptors in it is over its limit, and descriptors with different entries form
different groups (`shouldRateLimitWorker` and `quotaGroupKey` in `src/service/ratelimit.go`,
`GetLimit` in `src/config/config_impl.go`, which keeps a configured `quota_mode` when the request
carries an override; read at `372004f3`). Two more
descriptors of unit `Requests`, which agentgateway sends together in one request before the call
(`build_request` filters the descriptors by unit):

```yaml
- entries:
    - name: virtual_key_throttle
      expression: apiKey.name
  unit: Requests
  limitOverride: '{"unit": "minute", "requestsPerUnit": default(apiKey.budget_mode, "hard") == "throttle" ? int(apiKey.throttle_requests_per_minute) : -1}'
- entries:
    - name: virtual_key
      expression: apiKey.name
  unit: Requests
  cost: "0"
  limitOverride: '{"unit": "month", "requestsPerUnit": default(apiKey.budget_mode, "hard") == "throttle" ? int(apiKey.monthly_budget_units) : -1}'
```

- The first counts every call of a throttled key per minute. The second reads the budget counter
  with a cost of 0: it has the same entries and unit as the budget descriptor and so the same
  counter key, and its limit is the key's budget.
- For other keys both overrides are -1, which is not a `u32`; agentgateway then drops the
  descriptor without an error (`eval_limit_override` fails, `build_request` skips it).
- With `quota_mode` on both descriptor keys, a call of a throttled key is refused only when its
  budget is used up and it is over its requests of the minute. Below the budget the per-minute
  counter does not refuse. The budget descriptor of unit `Tokens` gives a throttled key the large
  limit of a soft one, so it never refuses.

The rate limit service needs `quota_mode` on both keys, with a `rate_limit` of any size (the
override replaces it):

```yaml
domain: agentgateway-portal
descriptors:
  - key: virtual_key
    quota_mode: true
    rate_limit: {unit: month, requests_per_unit: 1000000000}
  - key: virtual_key_throttle
    quota_mode: true
    rate_limit: {unit: minute, requests_per_unit: 1000000000}
```

Without `quota_mode`, or with an image of the rate limit service from before 2026-11-21, a
throttled key is refused like a hard one once its budget is used up (read). `quota_mode` on the
budget key changes nothing for hard and soft keys: their budget descriptor is the only quota-mode
descriptor in its request. Never set the global `QUOTA_MODE`: it puts every descriptor in quota
mode, and the per-minute limits of a key would then no longer refuse on their own.

Tried on kind with agentgateway 1.8.1 and the rate limit service at `372004f3`, a budget of
€0.02 and calls of €0.0098: a hard key answered 200 three times, then 429; a soft key answered 200
every time; a throttled key with 2 requests per minute answered 200 three times within its budget,
then 429 within the same minute, and in the next minute 200 twice and 429.

### Retry-After of a throttled refusal

agentgateway 1.8 sets `Retry-After` of a rate limit refusal to the longest reset of every
descriptor over its limit (`process_ratelimit_status_headers` in `remoteratelimit.rs`). For a
throttled key the budget check is one of them, so `Retry-After` says the end of the month, while
`x-ratelimit-limit` and `x-ratelimit-reset` describe the throttle: they come from the descriptor
with the fewest requests left, the first in the policy when several have none, and the throttle
descriptor comes before the second budget descriptor. A client that waited as long as
`Retry-After` says would wait for the month.

A response transformation puts it right, but only in the phase `PreRouting`: a refusal of the
rate limit returns before the policies of the listener's routes set their response transformation
(`apply_request_policies` in `crates/agentgateway/src/proxy/httpproxy.rs` takes the
transformation after the rate limit), while the transformation of a `PreRouting` policy is taken
before and runs on every answer, refusals and direct responses included (`apply_gateway_policies`,
`ResponsePolicies::apply`). While `throttle` is offered, the chart renders a third policy
`<gateway.policyName>-retry-after` on the same listener:

```yaml
spec:
  traffic:
    phase: PreRouting
    transformation:
      response:
        set:
          - name: retry-after
            value: 'response.code == 429 && default(apiKey.budget_mode, "hard") == "throttle" && "x-ratelimit-reset" in response.headers ? response.headers["x-ratelimit-reset"] : default(response.headers["retry-after"], null)'
```

Every other answer keeps its `Retry-After`, or has none: `set` with null removes a header, and
`default(…, null)` gives back the one that is there. The response CEL sees `apiKey` from the
request snapshot taken when the refusal is answered. `PreRouting` policies of a listener merge
field by field like the others, so this policy owns `traffic.transformation` of that phase; a
`PreRouting` transformation of your own on the same listener needs this rule in it instead.
Tried on kind with 1.8.1: a throttled refusal answered `Retry-After: 22` with
`x-ratelimit-reset: 22`, a hard key's refusal kept the end of the month (1,593,440 s), and the
answers with 200 kept their `Content-Type` and got no `Retry-After`. `mise run test:kind` checks
it on 1.8.0 and 1.8.1.

### Checking the rate limit service

The portal reads the AgentgatewayPolicy but not the rate limit service: it has no rights outside
the keys namespace, and the service's configuration is the operator's file. The gateway line warns
(`budget_mode_warnings` of `GET /api/v1/gateway`) when an offered mode is one no descriptor of
the key policy reads, `apiKey.budget_mode` for `soft` and `throttle`, and
`apiKey.throttle_requests_per_minute` for `throttle`. Check the service by hand before offering
`throttle`:

```sh
kubectl get configmap -n <namespace> <rate limit config> -o yaml | grep -B2 quota_mode
kubectl get deployment -n <namespace> <rate limit service> -o jsonpath='{.spec.template.spec.containers[*].image}'
```

Both descriptor keys need `quota_mode: true`, and the image tag, a commit of envoyproxy/ratelimit,
must contain `e91c104` (2026-11-21): `git merge-base --is-ancestor e91c104 <commit>` in a clone of
it. A throttled key of a service without them is refused like a hard one.

The throttle counts calls, not tokens or cost: a throttled key spends its per-minute calls at the
price of each call, and the budget counter and the journal go on counting what it spends. The
per-minute counter counts each call when it starts; the budget counter is debited only after the
response, so calls that start before the call that uses up the budget has answered still pass
unthrottled, as they pass a hard budget.
