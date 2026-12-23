# Portal for agentgateway v1: design

Approved by the owner on 2026-12-11 and brought in line with the decisions the owner made during
the build and with the code on `main`; several gateways and clusters were added on the owner's
decision of 2026-12-14 ([ADR-003](decisions/ADR-003-one-portal-for-several-gateways-and-clusters.md)). A change to this design needs the owner's word; the reasons
behind the main decisions are in [docs/decisions/](decisions/).

## Product

A standalone product for any agentgateway (>= 1.8.0) in **Kubernetes mode** (controller + CRDs).
GitHub `mahauber/agentgateway-portal`, public, licence Apache-2.0, UI and docs in English.

Two jobs:

1. **Virtual key management**: admins issue, edit, rotate, revoke and expire keys; a key is
   shown once. A key's owners do its upkeep on the page My usage: rotate, revoke the previous key,
   revoke and choose its alert channel (#96,
   [ADR-015](decisions/ADR-015-owners-keep-their-keys-on-mine.md)).
2. **Cost data**: record every model call from the gateway's OTLP access log in Postgres
   (the "journal"), with its exact cost per token direction, and export it as **FOCUS 1.5** (the
   default) or **FOCUS 1.4** (CSV, Parquet) for other tools.

Beside them, every signed-in person reads their own usage, budgets and keys on the page **My usage** (RFC #48,
[ADR-014](decisions/ADR-014-mine-a-read-only-page-for-every-signed-in-person.md)); besides the
owner's actions on their keys it changes nothing. There they also download everything the portal holds
about them; an admin exports that for anyone, and erases a person while the sums stay
(RFC #242, [personal-data.md](personal-data.md)).

Admins also set the monthly amounts of budgets beyond keys, of people per tier or cost centre, of
cost centres, models and the organisation, which the gateway's policies name as rate limit
descriptors; the portal renders them into the rate limit service's configuration (RFC #62,
[ADR-016](decisions/ADR-016-budget-amounts-in-configmaps-rendered-for-the-rate-limit-service.md),
[budgets.md](budgets.md)). A person asks for more of an own budget or key on My usage, and admins
grant that or credit any budget for the rest of the month (#157,
[ADR-022](decisions/ADR-022-budget-requests-and-raises-at-the-counter.md)). When a person's tier changes
within a month, the portal carries what they used over to the new tier's counter
([budgets.md](budgets.md#a-change-of-tier), #260).

One portal serves several gateways, in its own cluster or in others (see "Several gateways"
below).

Not in v1: self-service beyond the page My usage (no keys created by their owners), approval flow, per-key routing or guardrails, own
analytics beyond the screens listed under UI, OpenCost plugin (after v1), models
attached through a ListenerSet (later).

Why it exists: the agentgateway maintainers said in issue #2665 (July 2026) that a writable UI is
not planned for Kubernetes mode and that analytics is not on the roadmap; Solo Enterprise sells
this commercially. `kevin-shelaga/agentgateway-console` is a CRD CRUD UI whose "API keys" are
upstream provider credentials, not consumer keys; there is no overlap.

How changes are made: every pull request closes an issue; a change to a contract of
[compatibility.md](compatibility.md) or a new subsystem (self-service, an OpenCost plugin,
ListenerSet support) starts as an RFC and is built only once the owner accepts it. `main` is
protected: changes arrive through pull requests with a review and the check `test`, linear
history, and signed commits.

## Architecture

- **One Go binary, one process, one image**: `cmd/agentgateway-portal`. The Svelte 5 frontend is
  embedded with `go:embed`. Listeners: `:8080` UI, JSON API and sign-in, `:4318` OTLP/HTTP
  `/v1/logs` (journal intake), `:9090` `/metrics`, `/healthz`, `/readyz`. A NetworkPolicy
  separates the ports (OTLP only from the collector or the gateway); with `journal.intake.auth`
  the intake also checks each sender's bearer token (ADR-018).
- **Kubernetes objects are the source of truth for keys** (Helm-style: data in labelled objects).
  No CRD, no separate controller. Postgres is a log store: the journal, the sessions, the sent
  alerts and the audit log of budget amounts; the amounts themselves are ConfigMaps (ADR-016).
- **controller-runtime** for a cached client (restricted to the keys namespace) and the
  leader-only runnables, elected by a Lease in the default gateway's keys namespace: the key
  cleanup loop of each gateway, the journal maintenance (partitions and retention), the alerts
  ([alerts.md](alerts.md)), the render of each gateway's budgets and the retention of the budget
  rows ([budgets.md](budgets.md)). A gateway
  in another cluster gets a `cluster.Cluster` of its own, reached through a kubeconfig.
- Generic **OIDC** sign-in (authorization code flow with PKCE, state and nonce); admin from a
  configurable claim (dotted path and value) of the ID token, the read-only roles `reader` and
  `cost_reader` from a value each (`oidc.roles`, in the admin's claim unless they name another; off
  without a value, [ADR-024](decisions/ADR-024-read-only-roles-beside-admin.md)), and the person's
  groups from another claim (`oidc.groupsClaim`, default `groups`), all read at sign-in and kept with
  the session. Tools read the API with a bearer JWT, whose claims give the same roles.
- At start the binary first opens the metrics listener: `/healthz` answers from then on, `/readyz`
  answers 503 until the portal is ready. Then it connects to the database within one minute,
  migrates it within `DATABASE_MIGRATION_TIMEOUT` (default one hour, the wait for another replica's
  migration included; the log names each migration with its duration), and discovers the provider
  within one minute, before the UI and OTLP listeners open; any of these failing makes it exit.
  `/readyz` then waits for Postgres and the Kubernetes cache.
- Language: **Go**, not Rust. Logic races are handled by `resourceVersion` optimistic
  concurrency, the Lease, Postgres constraints and tests that run actions concurrently;
  `go test -race` everywhere.
- All settings come from environment variables, secrets from files they name; the binary reports
  every problem at once. The Helm chart sets them from its values.

## Verified on kind with agentgateway 1.8.0 (2026-12-11)

- A new labelled Secret, a metadata change and a deletion take effect at the gateway within about
  one second, without a restart.
- Foreign labels and annotations on a key Secret are ignored.
- `limitOverride: '{"unit":"minute","requestsPerUnit": int(apiKey.limit)}'` on a global rate
  limit descriptor reads key metadata (3 calls, then 429, although the service config said 1000).
- `apiKeyAuthentication.secretSelector` reads Secrets **only from the policy's namespace**.
- A policy reads keys from exactly one of `secretRef`, `secretSelector`, `configMapSelector`.
- Secret entry format: data key = arbitrary id; value = JSON
  `{"keyHash":"sha256:<hex>","metadata":{…}}` (a raw `key` is also allowed in Secrets; the portal
  never stores raw keys).

## Key storage

Keys namespace: configurable (`keys.namespace`, default the release namespace); it must be the
namespace of the AgentgatewayPolicy. The binary refuses a policy namespace other than the keys
namespace.

### Key Secret

Name `vk-<name>-<generation>`, generation starting at 1.

- labels: the selector label (configurable, default `agentgateway-portal.dev/key: "true"`),
  `agentgateway-portal.dev/name: <name>`, `agentgateway-portal.dev/generation: "<n>"`,
  `app.kubernetes.io/managed-by: agentgateway-portal`
- annotations: `agentgateway-portal.dev/purpose`, `agentgateway-portal.dev/created-by`,
  `agentgateway-portal.dev/created-at`, `agentgateway-portal.dev/reason` (the reason of the
  rotation that created the generation), `agentgateway-portal.dev/rotation-interval-days` (the
  key's rotation interval in whole days, absent without one; the gateway does not read it), `agentgateway-portal.dev/owner` (the owner, see below), `agentgateway-portal.dev/alerts` (the key's alert channel and thresholds, see "Alerts" below)
- exactly one data entry, key `<name>`, value:

  ```json
  {"keyHash":"sha256:<hex>","metadata":{"name":"<name>","models":["low","medium"],"issued":"<RFC3339>","expires":"<RFC3339>","cost_center":"CC-1001","monthly_budget_units":1500000,"requests_per_minute":60,"tokens_per_minute":200000}}
  ```

  `requests_per_minute` and `tokens_per_minute` are omitted when unset. `budget_mode` says what
  happens once the monthly budget is used up: absent for `hard` (calls get 429 until the month
  ends), `soft` (calls go on, the portal only warns) or `throttle` (calls go on at
  `throttle_requests_per_minute` requests per minute, which is present in that mode only). Budget units = amount in `currency` ×
  `keys.unitsPerCurrencyUnit` (default 100000, matching a cost expression `math.round(cost * 100000)`);
  a budget must come out as whole units. `tags` holds the key's metadata, absent without any:
  pairs whose names come from the allow list `keys.metadataNames` (1 to 32 characters of `a-z`,
  `0-9` and `_`, starting with a letter, at most 16 names, none of `caller`, `caller_kind`,
  `client`, `cost_center`, `gateway` and `unpriced`) and whose values are 1 to 128 characters
  without control characters or space at either end. A key keeps a pair whose name has left the
  allow list until an edit changes that pair. The gateway sees them as `apiKey.tags`.
- **Owner** (issue #92): who answers for the key and receives its notices, as the JSON object
  `{"kind":"person"|"group"|"subject","email":"…","group":"…","subject":"…","issuer":"…","name":"…","bound_at":"…","ambiguous_since":"…"}`:
  `email` an e-mail address, a person's (required) or a group's contact address (optional);
  `group` for a group, the group as the identity provider's groups claim carries it (a name, a
  path, an ID, `DOMAIN\group` or an e-mail address; 1 to 256 characters without control characters
  or space at either end), required whenever a create or an edit names a group owner; `subject` and
  `issuer` of the OIDC provider for a person known only by subject, `name` the optional name
  shown. A person owner bound to a sign-in (RFC #192, ADR-019) also carries the `subject` and
  `issuer` of that sign-in and `bound_at`, the time of the binding; a person owner not bound whose
  address sign-ins of several people hold carries `ambiguous_since`, the time this was found. No
  create or edit accepts `subject` and `issuer` for a person, nor `bound_at` or `ambiguous_since`
  for any owner (see "Owner binding" below). A group owner from before `group` (RFC #48) has an `email` only; it stays valid until an
  edit names the owner again. A new key's owner defaults to its creator: the
  e-mail address of the sign-in (the ID token's `email` when `oidc.emailVerifiedClaim`, default
  `email_verified`, is `true` or `"true"`, or, with `oidc.trustUnverifiedEmail`, missing), else
  the subject and issuer; a subject owner without an issuer gets the editor's. Every generation
  carries it; a rotation copies it. A key from before owners has none: the API shows the creator
  of its newest `created` revision with result `done`, by subject and issuer, and an edit or a
  rotation stores that; a key whose created revision is gone or names no subject shows none until
  an edit names one. A signed-in person owns a key (the page My usage) when its owner is of the kind
  `person` bound to the subject and issuer of the sign-in, of the kind `person` neither bound nor
  ambiguous and with the e-mail address of the sign-in, of the kind `group` whose `group` equals one of
  the values of the person's groups claim (a group owner without `group`: whose `email` does, as
  before), or of the kind `subject` with the subject and issuer
  of the sign-in; a person's e-mail address compares without regard to case, a group exactly, case
  and every `/` included, and nothing else matches (`identity.Contact.Includes`): no last path
  segment, no domain stripped. An admin enters a group exactly as the claim carries it: with
  Keycloak, the group name or, with `Full group path` on the groups mapper, the path such as
  `/platform/search` with its leading `/`; Entra ID, the group's object ID, or its name when the app registration emits
  `sAMAccountName` or cloud group names; AD FS, the value its group claim rule emits, such as
  `EXAMPLE\Search Team`. Whoever owns a key in this sense, a key without an owner by its creator,
  may rotate it, revoke its previous key, revoke it and choose its alert channel on My usage, and
  nothing else; the key service checks it on the key as it reads it for the action (see API,
  "Owner actions").
- **Owner binding** (RFC #192, ADR-019): an e-mail address is no stable name of a person, so the
  background loop binds every person owner that is not bound to the sign-in that holds its
  address. Once a minute it reads the sessions that have not ended, carry an e-mail address and
  were signed in at the configured issuer (`auth_session`: subject, issuer, the address the portal
  counts for the sign-in, see Owner above, and when the session began; sessions from before session
  migration 004 have no issuer and never count). For a key it takes only the sessions that began at
  least a second after the newest change of its owner, an `owner_unbound` revision or an `updated`
  revision whose owner differs before and after, so a session that was open at an unbinding or an
  owner edit binds nothing. For a person owner whose address (without regard to case) belongs to
  exactly one subject among them it writes `subject`, `issuer` and `bound_at` into the owner
  annotation of every generation through the key service, with the `resourceVersion` it read and
  an `owner_bound` revision (actor `portal`, `change.after.sign_ins` the sign-in with the name of
  its newest session); a key changed in between is left for the next pass. Two or more subjects
  with that address at once bind nothing: the loop writes `ambiguous_since` into the owner
  annotation of every generation in the same way, with an `owner_ambiguous` revision (actor
  `portal`, `change.after.sign_ins` all of them), and one more `owner_ambiguous` revision for each
  further set of subjects. The key shows `owner_ambiguous` in the API, the attention box of the key
  list and on its page, read from the annotation alone, and is not bound until an edit that names
  the owner, which drops `ambiguous_since`. While it is ambiguous nobody matches the owner by
  e-mail address (owner decision on PR #196): the key is missing from My usage, its owner actions
  answer 404, and only admins act on it. The
  subjects the journal records from the gateway's tokens are never a source: Entra ID issues
  pairwise subjects per application. With `oidc.trustUnverifiedEmail` the loop binds nothing and
  person owners keep matching by e-mail address, since the address of such a sign-in may not be
  verified. Until a key is bound its owner matches by e-mail address as
  before; sign-in itself writes nothing. A key without an owner annotation belongs to its creator
  by subject and issuer (see Owner above) and is never bound; it gets a person owner, and with it a
  binding, only when an edit names one. An edit that names a person owner with the bound
  address (without regard to case) keeps the binding; one that changes the address or the kind
  drops it. A rotation copies it. An admin removes it with `POST /keys/{name}/owner/unbind`
  (revision `owner_unbound`, the admin as actor), for example after a provider migration changed
  the subjects; the loop binds it again once exactly one session of the address began after the
  unbinding. A person whose subject changes
  at the provider no longer owns the key until an admin unbinds it.

Life cycle:

- **Rotation**: a new Secret of generation n+1 with the **same `metadata.name`**, models, budget
  and expiry; the older generations' `metadata.expires` is set to now + overlap, or kept when it
  is earlier. The overlap is one of `keys.rotationOverlapDays` (default 0, 1, 7 or 14 days; the
  API's default is 7). An expired key is extended before it can be rotated. The same name keeps
  the same budget counter and the same journal caller. When a step fails after the new
  generation was created, every older generation the rotation shortened gets its previous expiry
  back, the new generation is deleted and the revision ends `failed` with the reason.
- **Revoke the previous key**: end the overlap of a rotation at once, when the new value is in
  place everywhere or the old one leaked: every older generation that still works gets
  `metadata.expires` = now; the newest generation is untouched. The cleanup loop removes the older
  Secrets as for any ended overlap, after `keys.removeAfter`. A failure leaves the generations it
  already ended ended.
- **Revoke**: delete the Secret of every generation.
- **Rotation interval**: optional, one of `keys.rotationIntervalDays` (default 30, 90 and 180 days,
  those within `keys.maxLifetime`; a configured interval longer than `keys.maxLifetime` is refused
  by the chart and at start, since a key could not live long enough to fall due), chosen at create or edit and kept by a rotation; a key keeps an interval that is no longer
  offered until an edit changes it. The rotation of the newest generation falls due at its
  `metadata.issued` plus the interval, for a managed key that has not expired. The portal does not
  rotate on its own: a rotation makes a value that must reach the key's users, and the value is
  shown once and stored nowhere. It reminds instead: the key list, the key page and the attention
  box mark the key, the background loop records it once per generation, and the gauge
  `keys_rotation_due` counts such keys per gateway. With an alert channel, the alerts
  ([alerts.md](alerts.md)) also send it there once per due date (`alerts.rotationDue`).
- **Alerts**: optional, one channel of `alerts.channels` other than `alerts.adminChannel`, by
  name, and optional budget thresholds of the key's own, chosen at create or edit and kept by a
  rotation; a key keeps a channel that is no longer offered until an edit changes it. Stored as
  the JSON object `{"channel":"…","budget_thresholds":[…]}` in the annotation
  `agentgateway-portal.dev/alerts` of every generation, absent without a channel; the gateway does
  not read it.
- **Lifetime**: a new key and an edit of the expiry must expire within `keys.maxLifetime` from
  now; an edit that leaves the expiry alone is not checked. A key that expires later, as a managed
  key after the limit was lowered or a key not from the portal written with a later expiry, is
  marked `beyond_max_lifetime` and listed in the attention box until its expiry is shortened, by
  an edit or, for a key not from the portal, where it was written; the portal does not change it.
- **Names**: `^[a-z0-9]([a-z0-9-]{0,40}[a-z0-9])?$`, never reused: a name is taken while a key
  Secret of it exists or a revision of it with result `done` exists. Only a successful create
  reserves a name; a refused or failed create does not.
- **Key value**: `vk-` + base64url of 32 bytes from `crypto/rand`; shown once in the API response
  of create and rotate, never logged, never stored, sent with `Cache-Control: no-store`.
- Secrets that carry the selector label but no `managed-by` label are listed as "not from
  portal" (read-only in the UI and the API).

### Revision ConfigMap

Name `vk-<name>.v<N>`; no selector label, no hash.

- labels `agentgateway-portal.dev/revision: "true"`, `agentgateway-portal.dev/name: <name>`
- data `revision.json`:

  ```json
  {"revision":N,"time":"…","actor":"admin1","actor_subject":"…","actor_issuer":"https://…","actor_role":"admin|owner","action":"created|updated|rotated|previous_revoked|revoked|expired|removed|rotation_due|owner_bound|owner_unbound|owner_ambiguous","result":"pending|done|refused|failed","change":{"before":{…},"after":{…}},"reason":"…","message":"…","count":N,"last_time":"…"}
  ```

  `message` says why an action was refused or failed. `actor` is the name shown for the person
  (the claim `oidc.nameClaim`, the subject without it); `actor_subject` and `actor_issuer` are the
  ID token's `sub` and `iss` and identify the person, also when the name changes or is not unique.
  Both are missing in revisions of the background loop (actor `system`, and `portal` for
  `owner_bound` and `owner_ambiguous`) and in revisions written before they were recorded; such a
  revision shows its `actor` alone. `actor_role` is the role the person acted in: `owner` on the
  owner actions under `/me/keys/{name}`, also when the person is an admin, `admin` on every other
  route. It is missing in revisions of the background loop and in those from before it was
  recorded. `actor` is empty once the background loop removed the people from the revision, see
  there. `count` and `last_time` are set on refused revisions only, see below.
  `previous_revoked` records a revoke of the previous key: `change.before` and `change.after` hold
  the newest `generation` and `old_key_expires`, the latest expiry of the older generations before
  and now after. `rotation_due` (actor `system`, result `done`) records that the rotation of a
  generation fell due: `change.after` holds that `generation`, `rotation_interval_days` and
  `rotation_due`, the time it fell due. The state of `created` and `updated` revisions carries
  `rotation_interval_days`, 0 for none. `owner_bound` (actor `portal`, result `done`) holds the
  owner before and after the binding and in `change.after.sign_ins` the sign-in
  (`{"subject","issuer","name"}`) it was bound to; `owner_unbound` the owner before and after;
  `owner_ambiguous` (actor `portal`, result `done`) the owner before and after `ambiguous_since`
  was set (both the same for a further set of subjects) and in `change.after.sign_ins` the
  sign-ins that share its e-mail address (see Key Secret, Owner binding).
- Order of writes: the revision first (result `pending`), then the Secret, then the revision
  updated to `done` or `failed`. The key value is returned only when all of them succeeded.
  From the first write on, the sequence no longer follows the request: a client that goes away
  does not stop it, and it runs to the end within 30 seconds.
- Every write action gets a revision; a refused one is written directly with result `refused`.
  Refusals are bounded: a refusal of the same action on the same key by the same person (subject
  and issuer, or `actor` for revisions without them) in the same `actor_role` (a revision without
  one matches neither role) with the same `message` within 24 hours of
  an existing refused revision does not write a new one but raises its `count` (absent means 1)
  and sets `last_time` to the time of the latest refusal; `time`, `change` and `reason` stay those
  of the first. A person gets at most 50 new refused revisions within 24 hours across all keys and
  both roles;
  a refusal beyond that is still answered as a refusal and logged with the person's name and
  subject (`api request refused`), but leaves no revision.

### Background loop

Runs on the leader only:

- delete key Secrets whose `expires` lies more than `keys.removeAfter` (default 30 days) in the
  past (revision `removed`, actor `system`);
- write an `expired` revision once when a key passes its expiry;
- write a `rotation_due` revision once per generation when its rotation falls due;
- bind person owners to the one sign-in of their e-mail address, or record that several share
  it (revisions `owner_bound` and `owner_ambiguous`, actor `portal`; see Key Secret, Owner
  binding); the sessions are read only while a key has a person owner that is not bound;
- trim revisions older than `keys.auditRetentionMonths` (default 13 months), but keep the newest
  revision and the newest `done` revision of each name, so that a revoked name stays taken;
- remove the people from those kept revisions once they are older than that and the name has no
  Secret (managed or not): the actor with subject and issuer unless it is `system` or `portal`, an
  owner that is a person or a subject, the sign-ins, and e-mail addresses and the revision's subjects
  inside `reason`, `message` and `purpose`, which then read `[removed]` (RFC #242). A group owner,
  `actor_role` and what was done and when stay. Names in free text, in the key name, the cost centre
  and the metadata stay too. A key that still has a Secret keeps its people.

Each of these write sequences, once its first write is made, runs to the end within 30 seconds,
also when the leader shuts down or loses its lease in between.

The leader also evaluates the alert rules once a minute and sends each alert at most once per key
or model, rule, threshold and month, recording sent and failed alerts in the table `alert`
(migration 017), and deletes the rows whose latest try is older than `alerts.retentionMonths`
(default 13); see [alerts.md](alerts.md). Every hour it deletes the rows of the budget audit log, the
budget requests, the raises and the carry-overs between tiers older than `keys.auditRetentionMonths`, but for those of the current
month and the newest row of each amount in force; see [budgets.md](budgets.md#retention). The records
of person exports, and of erasures counted from their end, are deleted after the same time. Every 15 seconds
it runs the passes of erasures that are due ("Erasure of a person").

Limits configured in the values: `keys.maxLifetime` (default 8760h), `keys.maxMonthlyBudget`
(in `currency`; empty, the default, sets no upper limit), `keys.defaultMonthlyBudget` (in `currency`, default 500,
the budget the new-key dialog suggests; at most `keys.maxMonthlyBudget` when that is set),
`keys.rotationOverlapDays`, `keys.rotationIntervalDays` (the rotation intervals a key may choose,
default 30, 90 and 180 days within `keys.maxLifetime`), `keys.budgetModes` (the modes a new key or an edit may choose, the
first preselected; by default all three while the chart renders the key policy and `hard` alone
otherwise; `throttle` works only where the rate limit service has quota mode, see Gateway side;
a key keeps a mode that is no longer offered until an edit changes it), `keys.defaultThrottleRequestsPerMinute` (default 2) and `keys.budgetWarnings` (shares of the
budget in percent at which the UI and the gauge `keys_budget_warning` warn, default 80 and 100).

## Gateway side

Shipped as an optional template in the chart (`gatewayPolicy.enabled`, off by default) and
documented as snippets in the chart's README and in [gateway.md](gateway.md). Two
AgentgatewayPolicies in the keys namespace on the configured Gateway listener, and a third while
`throttle` is offered:

- `<gateway.policyName>`:
  - `apiKeyAuthentication: {mode: <gatewayPolicy.apiKeyMode, default Strict>, secretSelector: {matchLabels: <selector>}}`
  - the authorization rule
    `("*" in apiKey.models || llm.requestModel in apiKey.models) && request.startTime < timestamp(apiKey.expires)`
  - global rate limit descriptors: `virtual_key = apiKey.name`, unit `Tokens`, cost =
    `int(math.round(llm.cost.total * <unitsPerCurrencyUnit>.0))`, `limitOverride` from
    `apiKey.monthly_budget_units` (unit month), or 4,294,967,295 units for a key whose
    `budget_mode` is `soft` or `throttle`; optional `Requests` per minute and `Tokens` per
    minute descriptors with overrides from the key's limits, a large `unlimited` value for keys
    without them; while `keys.budgetModes` offers `throttle`, a `Requests` descriptor per minute
    with `apiKey.throttle_requests_per_minute` and the budget descriptor again as `Requests` with
    a cost of 0, both for throttled keys only. With `quota_mode` on both in the rate limit
    service, a throttled key is refused only when its budget is used up and it is over its rate
    ([gateway.md](gateway.md#budget-modes)). The gateway enforces every mode; the portal only
    writes the key's metadata.
- `<gateway.policyName>-retry-after`: a `PreRouting` response transformation that sets
  `Retry-After` of a throttled key's 429 to `x-ratelimit-reset`, the end of the minute, instead of
  the end of the month that agentgateway 1.8 takes from the budget check; every other answer keeps
  its header ([gateway.md](gateway.md#retry-after-of-a-throttled-refusal)).
- `<gateway.policyName>-access-log`: the access log as OTLP/HTTP to the portal's OTLP Service,
  with the attributes the journal reads: caller kind, `virtual_key`, cost centre, user agent, the
  cost per direction from `llm.cost.*` and, per name of `keys.metadataNames`, `portal.tags.<name>`
  from `apiKey.tags["<name>"]` ([gateway.md](gateway.md)).

A policy targets a Gateway of its own namespace, so the template needs `gateway.namespace` equal
to the keys namespace and refuses to render otherwise.

The product cannot merge into existing policies (`traffic.rateLimit`, `frontend.accessLog` and
`frontend.http` are one field each); it either owns these fields for a listener or documents the
snippets.

The portal offers only AgentgatewayModels whose `parentRefs` name the configured Gateway directly,
with the configured listener or no `sectionName`; models attached through a ListenerSet are not
offered yet. Models with `visibility: Internal` and models that match a wildcard are left out,
since a key lists exact names.

## Several gateways

The gateway of `keys.namespace` and `gateway` in the values is the gateway `default`, in the
portal's own cluster, reached with the pod's ServiceAccount. `gateways` adds further ones, each
with a `name` (1 to 32 characters of `a-z`, `0-9` and `-`), a display name, its keys namespace,
Gateway, listener and key policy, and either no cluster access (the portal's own cluster; the chart
grants the keys namespace) or a kubeconfig Secret of another cluster with a ServiceAccount token
([remote-gateways.md](remote-gateways.md)). Keys belong to one gateway; a key name is unique per
gateway. Key settings, the selector and the limits are shared. The binary reads the list from the
JSON file `GATEWAYS_FILE`.

## Journal and FOCUS

- Port the journal of the platform this portal was extracted from (Go,
  tested). Its migrations 001 and 002 must stay compatible, so that the platform's existing
  database carries over. Migration 003 adds cache read and cache write token columns
  (agentgateway 1.8 prices them), 005 the cost per direction, 008 the mark of calls without a
  price.
- OTLP/HTTP intake on `:4318/v1/logs` (protobuf, plain or gzip), deduplication by trace and span
  id (hash fallback), 503 when Postgres is down so that the collector retries. A write that Postgres ends because of a
  deadlock is repeated up to four times at once; `journal_write_repeats_total` counts the repeats. The OTLP decoding
  is fuzzed. Callers are people and applications (`portal.person`, else `jwt.sub`), virtual keys (`virtual_key`) and agents
  (`agent_namespace`).
- **Gateway**: each call is recorded under the gateway the access log attribute `portal.gateway`
  names, `default` without it (migration 012: `gateway` in `journal_event`, `journal_daily`,
  `journal_monthly` and `usage_monthly`). Price losses are found per gateway.
- **Sender credentials** (ADR-018, off by default): a gateway sends a bearer token of its own,
  whose SHA-256 the portal reads from a mounted Secret every ten seconds; an OpenTelemetry Collector
  sends its projected ServiceAccount token, checked with a TokenReview in its cluster. Each
  credential may write the calls of its gateways only: a call of another gateway is refused alone
  as `gateway_mismatch` with an OTLP partial success, a request without a known credential gets 401.
  With credentials configured but `journal.intake.auth.enabled` false the intake only counts: it
  takes every request and writes every call, and counts the calls of another gateway as observed
  mismatches.
- **Key metadata** (migrations 014 and 016): the pairs of `portal.tags.<name>` attributes whose
  names are in `keys.metadataNames` and whose values are valid, in `journal_event.tags` (a GIN index
  serves the call log's filter) and, as the last column of their keys, in `journal_daily.tags` and
  `journal_monthly.tags`, `{}` for calls without metadata. A change of a key's metadata during a
  day gives a second daily sum, so the cost of each set of metadata is exact in FOCUS, the cost
  summary and `usage_monthly` (column `tags`). An attribute that is missing or not valid leaves the
  pair out, never the call.
- **Budget tier** (#260): the access log attribute `portal.tier` of a person's or application's call, in
  `journal_event.tier`. The write statement keeps a row per caller, gateway and month in `journal_tier` with
  the tier of the newest call and every tier seen, so that the leader finds changes of tier without
  reading calls; a refused call, which is not recorded, changes that row only when it names another tier; the hourly maintenance deletes the rows of past months.
- **Calls without a price**: a successful call (HTTP 2xx) with a model but no cost, because its
  model has no entry in agentgateway's model catalog, is recorded at 0 in every direction with
  `journal_event.unpriced` set and counted in `journal_daily.unpriced_requests`. Metrics:
  `journal_records_unpriced_total` counts these calls, `journal_records_ignored_total` the records
  not written by reason: `no_cost` (no model, or a failed call without a cost), `no_caller`,
  `invalid`, `out_of_range` and `too_many_tokens` (more than 10^12 tokens in one direction).
- **Exact cost per token direction**: the journal reads the cost of each direction from
  agentgateway's `llm.cost.*` through access log attributes and adds the parts up in exact
  decimals: output (with reasoning and output audio), cache read, cache write (with its one- and
  twelve-hour parts), and input as the total minus the other three, so the four parts of every
  call add up to its total. A record without a usable split keeps all four parts at 0 and is
  counted as `journal_records_unsplit_total`; its whole cost, like that of every call recorded
  before migration 005, stays on the row of the uncached input tokens, and the
  `ChargeDescription` of that day's rows says so.
- **No content**: the journal records who called which model, when, with which client, tokens,
  cost, HTTP status and duration, never a prompt, an answer or a body; the content stays in the
  gateway's traces, if it keeps them. The call log links each call to its trace by trace id.
- Migration 011 adds the duration of each call (`journal_event.duration_ms`, from the access log's
  `duration`, which agentgateway 1.8 writes as `<n>ms`; a record without it or with another form is
  recorded without a duration) and the indexes the call log filters by: cost centre, model and
  client, each with time and request identity, and the calls without a price. The HTTP status was
  recorded from the start (`journal_event.http_status`).
- **Retention**: `journal_event` has one partition per calendar month in UTC. The maintenance,
  run at each pod's start and hourly by the leader, keeps the partitions of the current month and
  of the `journal.eventRetentionMonths` months before it and drops older ones; it creates the
  partitions from the previous month to two months ahead. At the default of 1, single calls of the
  current and of the whole previous month are kept: on December 14 those from November 1, on
  January 1 those from December 1, and within the first hour of January the November partition
  goes. That is exactly the range the journal still accepts records for (`out_of_range` refuses
  anything older than the start of the previous month), so no late record ever lands in a month
  that is about to be dropped, and every reader of single calls stays covered: the key list's and
  key page's newest call of the current month, the price losses of the last 7 days and the key
  page's newest calls. The call log reaches back to the start of the previous month only; its
  answer names that time as `kept_from`, and the page says so when a range starts earlier. The
  daily sums are kept for `journal.dailyRetentionMonths` (default 13), counted back from now by
  day, and the monthly sums follow them; the cost data page, the FOCUS export and the dashboards
  read only those. A larger `journal.eventRetentionMonths` lengthens the call log at the cost of
  disk and index space ([scale.md](scale.md#sizing)). Lowering it drops the older partitions at the
  next maintenance; raising it brings nothing back.
- Monthly sums (migration 010): `journal_monthly`, one row per month, caller, cost centre, model,
  upstream model, client, gateway and key metadata, kept equal to the daily sums of that month by
  triggers on `journal_daily` and read through the view `usage_monthly` by the Superset dashboard;
  the key list and key page read the month from it. Sized and measured at 100,000 people in
  [scale.md](scale.md).
- FOCUS views over `journal_daily` (through the shared view `focus_token_charge`): one row per
  daily sum and token direction (uncached input, output, cache read, cache write); a row is written
  when it has tokens or cost, the uncached input row always. Both versions return the
  same rows in the same order.
  - `focus_v1_4`, strict FOCUS 1.4. Columns: `BilledCost`, `EffectiveCost`, `ListCost`,
    `ContractedCost` (= cost), `BillingCurrency` (`currency`, default USD; [gateway.md](gateway.md#currency)), `BillingAccountId`
    and `BillingAccountName` (configured), `ChargePeriodStart`/`End`,
    `BillingPeriodStart`/`End`, `ChargeCategory` `Usage`, `ServiceCategory`
    `AI and Machine Learning`, `ServiceSubcategory` `Generative AI`, `ServiceName`
    `agentgateway`, `ResourceId` and `ResourceName` = the model the caller named,
    `ConsumedQuantity` = tokens, `ConsumedUnit` `Tokens`, `SkuId` and `SkuPriceId` = the real
    model and the direction, `SkuPriceDetails` JSON with `x_ModelId` (the real model),
    `x_TokenDirection` and `x_TokenCacheAction` (FOCUS 1.4 defines none of these keys, so they
    carry the `x_` prefix), `Tags` JSON with `agentgateway/caller`, `agentgateway/caller_kind`,
    `agentgateway/client`, `agentgateway/cost_center`, `agentgateway/gateway` and
    `agentgateway/unpriced` (provider-defined tags carry a prefix; `agentgateway/unpriced` is `true`
    on every row of a daily sum with at least one call without a price and absent otherwise), and
    `agentgateway/<name>` for each pair of the daily sum's key metadata (migration 015).
    Every mandatory column of FOCUS 1.4 and of "FOCUS for AI"
    (<https://focus.finops.org/technology-categories/focus-for-ai/>) is filled.
  - `focus_v1_5`, FOCUS 1.5: the same columns, `SkuPriceDetails` with the keys `ModelId`,
    `TokenDirection` and `TokenCacheAction` that 1.5 defines, and the requester columns after
    them: `CredentialId` stays null (the journal records neither the key generation nor a
    session), `PrincipalId` is `<caller_kind>:<caller>`, `RequesterDetails` holds one `Principal`
    of type `User`, `Service Account`, `API Key` or `Agent`; then the sub account columns:
    `SubAccountId` is the gateway's name, `SubAccountName` its display name (its name when none is
    set) and `SubAccountType` `Gateway`.
- Export `GET /api/v1/focus?from=YYYY-MM-DD&to=YYYY-MM-DD[&version=1.5|1.4][&format=csv|parquet][&caller_kind=…][&cost_center=…][&gateway=…][&metadata.<name>=…]`,
  version 1.5 and format CSV by default, streamed, range limited (`focus.maxRangeDays`, default
  92 days), for admins, readers and cost readers (session or bearer JWT). Sums of `BilledCost`
  equal the journal's. The output is validated with the FinOps Foundation's `focus-validator`
  2.3.0 in a test task (`mise run test:focus`): the 1.4 export against the rules of 1.4, the 1.5
  export against the same rules, because 2.3.0 cannot load those of 1.5 yet.

## API

JSON under `/api/v1`, admin only but for `GET /me`, `GET /me/usage`, `GET /me/keys` and
`GET /me/export`, which every signed-in person may read, and the owner actions `POST /me/keys/{name}/rotate`,
`POST /me/keys/{name}/revoke-previous`, `POST /me/keys/{name}/revoke` and
`PATCH /me/keys/{name}`, which every signed-in person may send for the keys they own, and
`GET` and `POST /me/budget-requests`, a person's own requests for more budget, and but for the two
roles that only read ([ADR-024](decisions/ADR-024-read-only-roles-beside-admin.md)): a `reader` may
call every `GET` route, a `cost_reader` `GET /gateways`, `/costs/summary`, `/focus`,
`/focus/preview` and `/budgets`. On any other
route a signed-in person gets 403 `forbidden`, a role on every write outside `/me`. A request
without a session or bearer gets 401 on every route. One table in the server decides this before a
route's handler runs (RFC #221): it lists the routes that read with the roles that may call them and,
apart from them, those under
`/me`, and a route in neither list is for admins only. The routes that write, those under `/me`
included, check the caller once more themselves. A path or method that matches no route answers 404
`not_found` to everyone. The routes under `/me` take the person from the
session or bearer alone, never from a query parameter, header or body. CSRF protection: a `SameSite=Lax`, `HttpOnly` session cookie (`__Host-` prefixed and
`Secure` under https), an `Origin` check that refuses every request but GET, HEAD and OPTIONS
whose `Origin` is not exactly the portal's URL (sign-out included), and the header
`X-Portal-Request: 1` on writes. Bearer JWTs with the audience `oidc.bearerAudience` are accepted
on GET and HEAD only; a bearer that fails its checks answers 401.

Every route of keys, owner actions, audit, models and the gateway check takes the query parameter `gateway`, the
name of a gateway; without it the default gateway answers, and an unknown name answers 404
`unknown_gateway`. The cost routes take `gateway` as a filter and cover every gateway without it.

| Method and path | Request | Response |
|---|---|---|
| `GET /me` | | `{name, admin, roles, contact, currency}`; `roles` lists the roles the person holds, `admin`, `reader` and `cost_reader`, empty without one; `contact` is the owner a new key gets by default (see Key Secret), `currency` the ISO 4217 code of every amount (`CURRENCY`), in which the UI formats them |
| `GET /budgets` | `gateway` | the budgets of the gateway (404 `budgets_off` for one whose budgets the portal does not control): `{gateway, portal_managed, units_per_currency_unit, max_amount, domain, writable, warnings, error, rendered_at, dimensions: [{id, entries: [{name, label, field}], policies, max_values, per_person, organisation, alerts: {channel, thresholds}}], amounts: [{dimension, values, amount, source, git_amount, state, message, confirmed_at, used}]}`; `alerts` where the dimension's alerts go ([alerts.md](alerts.md#budgets-beyond-keys)), `channel` null when none, `thresholds` empty when off, `alerts` null for a dimension that does not alert; `source` is `portal` or `default` (from Git), `git_amount` Git's amount that a portal amount overrides, else null, `state` `saved`, `active`, `not_confirmed` or `not_applied`, `message` a sentence for the UI and `detail` each replica's answer, `used` this month's use of a cost centre's, a model's or the organisation's pot as the rate limit service counts it, else null; [budgets.md](budgets.md) |
| `PUT /budgets/amounts` | `{dimension, values, amount (in the currency, null removes the portal's amount), seen (the portal's amount the admin saw, null for none), reason}`, `gateway` | 200 `{dimension, values, amount, state: "saved"}` and a row of the audit log; 400 `invalid` for an unknown descriptor, values that name the person or the organisation's value, contain `*`, an amount above `max_amount` or not a whole number of units, or a missing reason; 409 `conflict` when the amount changed meanwhile or the ConfigMap was edited by hand and is being taken over, 409 `read_only` with `budgets.portalManaged` false |
| `GET /budget-requests?month=` | `gateway`, `month` (`YYYY-MM`, the current month or one of the 12 before it, default the current one) | `{gateway, month, months, open, requests: [request]}`, newest first; a request is `{id, gateway, month, created, requester: {name, subject}, target, amount, reason, state, pending, decided_at, decided_by, decision, granted, raise}`, `target` `{kind: "budget", dimension, values, entries}` (every entry's value, the person's included, `entries` labelled as in `GET /budgets`) or `{kind: "key", key}`, `state` `open`, `granted`, `declined` or `expired` (open in a past month), `pending` true while a raise for it is being applied, `granted` the amount credited, `raise` the newest raise for it; `open` counts every open request of the current month (0 for a past month), `truncated` says the list holds the newest 500 of more; 404 `budgets_off`; [budgets.md](budgets.md#requests-and-raises) |
| `POST /budget-requests/{id}/decline` | `{reason}`, `gateway` | 200 `{request}` and a row of the audit log; 400 without a reason; 404 for an unknown request; 409 `conflict` for one granted, declined or being granted, 409 `expired` for one of a past month |
| `POST /raises` | `{target?, amount?, reason, request_id?}`, `gateway`, optional header `Idempotency-Key` (1 to 128 of `A-Za-z0-9_-`) | 201 `{raise}`: `{id, gateway, month, created, actor, target, requested, amount, counter, capped, reason, request_id, state, error, remaining, used_up, done_at}`, `amount` the credit, at most `counter` (the counter before it less credits still pending or unknown), `capped` when that is less than `requested`, `state` `applied`; with `request_id` the request's target and amount (`amount` less needs a reason, more answers 400) and the request is granted; 200 with the first raise for a repeated `Idempotency-Key`, crediting nothing; 502 `credit_failed` with `raise` in state `failed` when nothing was credited (an answer without a limit, or the month ended before the credit was sent); 502 `credit_unknown` with `raise` in state `unknown` when the call failed after the credit may have been sent; 409 `nothing_to_credit` when the counter is at zero, `no_counter` when the service has no monthly limit for the descriptor, `key_policy` when the key policy names no key budget the portal can send, `conflict` or `expired` as for decline; 404 for an unknown key or request; 503 when the service does not answer |
| `GET /me/budget-requests` | | `{requests: [request], truncated}`: the person's requests of the current month and the 12 before it, the newest 500, in the shape of `GET /budget-requests` but with the deciding admin's name only, without the subject, and without the `error` of a raise, on the gateways whose budgets the portal controls |
| `POST /me/budget-requests` | `{target, amount, reason}`, `gateway` | 201 `{request}` and a row of the audit log; `target` one of the person's own budgets of the current month as `GET /me/usage` lists them (with the person's entry) or `{kind: "key", key}` of a key the person owns with a monthly budget that has not expired; 404 `not_found` for anything else, 404 `budgets_off` for a gateway whose budgets the portal does not control, 409 `conflict` while an open request of the month names the same counter, 400 for a missing reason or an amount not above 0 or above the largest counter |
| `POST /people/search` | `{text}`, 2 to 254 characters | `{journal_ids: [{id, name, first_month, last_month, calls}], sign_ins: [{subject, issuer, name, email, journal_id}], owners: [{kind, email, subject, issuer, name, names, keys}], truncated}`, `names` every spelling recorded for that owner, at most 50 of each; 503 `unavailable` naming a gateway that cannot be read |
| `POST /people/export` | `{journal_ids, sign_ins: [{subject, issuer}], emails, names, reason}`, at least one id and at most 20 of each kind; `names` optional, further spellings of the person's name, at most 20 of 2 characters to 512 bytes | the document of "Export of a person" below as a download, and a row of `person_request`; 400 without an id or a reason, and for a reason that holds an id or a name of the person; 429 `busy` with `Retry-After` while another admin's export is built on the pod or an own one is still sent; 501 `unsupported_database`, as for the search; 503 `unavailable` naming a gateway that cannot be read; 507 `too_large` |
| `POST /erasures` | `{journal_ids, sign_ins, emails, names, actions, reason, preview}`: the ids and names as for the export, `actions` `keep` (default) or `replace` | 202 `{erasure}` in state `open`; with `preview: true` 200 `{counts, left, blocked: [{code, gateway, key, request}], unknown: {journal_ids, sign_ins, emails}, by_address: [{gateway, key}], names: [{kind, id, issuer, names}]}`, `names` every id of the request (`kind` `journal_id`, `sign_in` or `email`) with the names recorded for it, nothing changed and `reason` optional; 400 `unknown_ids` with `unknown` for ids that match no call, sign-in, owner or budget, and for e-mail addresses that no stored text holds either; 409 `blocked` with the same list while the person owns a working key (`working_key`) or has an open request of the month (`open_request`); 409 `conflict` while an erasure of one of the ids is open; 400 `invalid` also for a reason that holds an id, a confirmed name or one recorded for the ids, for the id `erased` or one that starts with `erased-`, and for `replace` with an id of the admin who asks; 501 and 503 as for the search |
| `GET /erasures` | | `{erasures: [{id, created, by: {name, subject}, reason, state, actions, counts, left, passes, first_pass_at, last_pass_at, next_pass_at, done_at, errors}]}`, the newest 200, `state` `open`, `done` or `failed`; never the ids, nor the random id `erased_id`, which only the answer to the start carries, and not when `by` is the erased person, whose `counts` also lack `calls`, `calls_deleted` and `daily_sums`: whoever compares the list with Usage could tell whose id it is; `errors` numbers by code, never a text, because readers see it; open to readers |
| `GET /me/export` | | the same document for the ids of the sign-in, without a row; 429 while another person's own export is built on the pod or one's own is still sent; 501, 503 and 507 as above |
| `GET /me/usage?month=` | `month` (`YYYY-MM`, the current month in UTC or one of the 12 before it, 13 in all, as the admin view of #138; default the current month, anything else 400 `invalid_request`) | the calls whose journal caller is the person's id (caller kind `person`), the claim of `people.idClaim` at sign-in (the subject by default), through every gateway in that month: `{month, months, spend, calls, unpriced_calls, tokens_in, tokens_out, cache_read, cache_write, by_model[{model, calls, tokens, cost, unpriced_calls}], by_day[{day, calls, tokens, cost, unpriced_calls, by_model[]}]}`; `months` lists the months that may be asked for, newest first; `by_model` the most expensive first, `by_day` the days with calls, oldest first; `model` as the caller named it; costs the journal's exact sums rounded to 0.00001; 503 `unavailable` when the journal cannot be read. `budgets`: the person's budgets of the current month on every gateway whose budgets the portal controls, as the rate limit service counts them, `[{gateway, dimension, entries: [{name, label, field, value}], amount, used, remaining, percent, used_up, carried}]`, a tier budget only for the tier of the person's newest call, or for each tier with use this month when no call names its tier, `carried` what was used in other tiers and `used` holds too (left out without), empty for another month; `budgets_unavailable` true, with `budgets` empty, when the service does not answer; `person_id_missing` true, with a month without calls and `budgets` empty, when the sign-in carried no person id |
| `GET /me/keys` | | `{keys: [{gateway, name, owner, status, purpose, cost_center, models, monthly_budget, budget_mode, spend_month, credited_month, calls_month, used_percent, last_call, expires, rotation_due, rotation_due_at, managed, alerts, previous_expires, resource_version}], gateways: [{name, base_url, rotation_overlaps, alert_channels, budgets}]}`: the keys with a Secret on every gateway, the default first, that the person owns (see Key Secret, Owner), in the meaning of `GET /keys`; `spend_month`, `calls_month`, `used_percent` and `last_call` null when the journal cannot be read; `alerts` as in `GET /keys`; `previous_expires` the latest expiry of an older generation that still works, null without one; `resource_version` empty for a key not from the portal; `gateways` lists every gateway with its OpenAI base URL (absent without one), the overlaps a rotation may choose and the alert channels a key may choose; 503 `unavailable` when the keys of a gateway cannot be read |
| `POST /me/keys/{name}/rotate` | `{overlap_days?, reason}`, as `POST /keys/{name}/rotate` | `{key, secret}`, `key` in the shape of `GET /me/keys` |
| `POST /me/keys/{name}/revoke-previous` | `{reason}` with `If-Match` = `resource_version` | 200 `{key}` with the `ETag`; 428 without `If-Match`; 409 when changed meanwhile or without an older generation that still works |
| `POST /me/keys/{name}/revoke` | `{reason, confirm_name}` | `{name, revoked: true}` |
| `PATCH /me/keys/{name}` | `{alerts: {channel}, reason}` with `If-Match` = `resource_version`; `channel` one of `alert_channels` or `""` for none; any other field answers 400 | 200 `{key}` with the `ETag`; the key keeps its budget thresholds; 428 without `If-Match`; 409 when changed meanwhile |
| `GET /gateways` | | `{gateways: [{name, display_name, default, budgets}]}`, the default gateway first; `budgets` true for a gateway whose budgets the portal controls |
| `GET /keys?revoked=` | `revoked` (`true` or `false`, default `false`) | `{gateway, namespace, limits, keys, spend_month, revoked_spend_month}`; `limits`: `max_monthly_budget` (null without a limit), `default_monthly_budget`, `max_lifetime_days`, `remove_after_days`, `rotation_overlaps`, `rotation_intervals`, `budget_modes`, `default_throttle_requests_per_minute`, `budget_warnings`, `metadata_names`, `alert_channels` (the names a key may choose), `alert_budget_thresholds` (the default thresholds); each key: `name`, `owner` (null without one; a person owner bound to a sign-in with `subject`, `issuer` and `bound_at`), `owner_ambiguous` (bool: the owner is a person not bound with `ambiguous_since`, as the background loop sets it when it finds sign-ins of several people with the owner's e-mail address), `metadata` (an object, empty without any), `alerts` (`{channel, budget_thresholds}`, thresholds absent for the defaults; null without a channel), `status` (`active`, `budget_used`, `over_budget` (a soft budget used up), `throttled` (a throttled key's budget used up), `rotating`, `expiring`, `expired`, `foreign`, and with `revoked=true` `revoked` or `removed`), `managed` (bool), `purpose`, `cost_center`, `models`, `monthly_budget`, `budget_mode` (`hard`, `soft` or `throttle`), `throttle_requests_per_minute` (with `throttle` only), `budget_warning` (the highest threshold of `keys.budgetWarnings` the month's spend reached, null when none or unknown), `requests_per_minute`, `tokens_per_minute`, `issued`, `expires`, `beyond_max_lifetime` (bool: a key with a Secret, from the portal or not, that expires later than `keys.maxLifetime` from now), `rotation_interval_days` (absent without an interval), `rotation_due_at` (when the newest generation's rotation falls due, absent without an interval), `rotation_due` (bool: due now and not expired), `created_by`, `generations` `[{generation, expires, secret}]`, `spend_month`, `used_percent`, `last_call` (the last three null when the journal cannot be read), `credited_month` (what applied raises credited the key this month, absent without), `resource_version`, `revoked_at`; the status, `used_percent` and `budget_warning` take `credited_month` off the spend; `spend_month` at the top is the journal's spend of every virtual key in the month and `revoked_spend_month` the part of names without a key Secret, both null when the journal cannot be read. See "Revoked keys" below |
| `POST /keys` | `{name, owner?, metadata?, alerts? ({channel, budget_thresholds?}; a channel not in alert_channels answers 400), purpose, cost_center, models, monthly_budget (decimal string), expires (date), requests_per_minute?, tokens_per_minute?, budget_mode? (default hard), throttle_requests_per_minute? (required with throttle), rotation_interval_days? (one of rotation_intervals, 0 or absent for none)}`; a mode not in `budget_modes` or a metadata name not in `metadata_names` answers 400; without `owner` the creator owns the key | 201 `{key, secret: "vk-…"}`; 409 `name_taken` |
| `GET /keys/{name}?revoked=` | `revoked` as for `GET /keys` | `{key, usage, revisions[]}` with `ETag` = `resource_version` for managed keys that have a Secret; with `revoked=true` a name without a key Secret that has a revision with result `done` or calls in the month answers as a revoked key instead of 404; `usage` is the month `{spend, calls, tokens_in, tokens_out, cache_read, cache_write, by_model[{model, real_model, calls, tokens, cost, unpriced_calls}], last_client, last_call}`, null when the journal cannot be read; `by_model[].unpriced_calls` counts the calls of that model without a price, recorded at 0 and included in `calls`; `usage.price_losses` lists the price losses (see "Price losses" below) whose calls without a price include calls of this key, with `unpriced_calls` counting only those |
| `PATCH /keys/{name}` | `{owner?, metadata? (replaces every pair; {} removes them), alerts? (replaces them; {"channel": ""} stops them), purpose?, models?, monthly_budget?, budget_mode?, throttle_requests_per_minute?, expires?, cost_center?, limits?: {requests_per_minute, tokens_per_minute}, rotation_interval_days? (0 ends it), reason}` with `If-Match` = `resource_version`; a change of the mode writes an `updated` revision with `budget_mode` before and after | 200 `{key}` with the new `ETag`; 428 without `If-Match`; 409 when changed meanwhile or not from the portal |
| `POST /keys/{name}/rotate` | `{overlap_days?, reason}` | `{key, secret}` |
| `POST /keys/{name}/revoke-previous` | `{reason}` with `If-Match` = `resource_version` | 200 `{key}` with the `ETag`; 428 without `If-Match`; 409 when changed meanwhile, not from the portal, or without an older generation that still works |
| `POST /keys/{name}/owner/unbind` | `{reason}` with `If-Match` = `resource_version` | 200 `{key}` with the `ETag`; removes the binding of the key's person owner to a sign-in from every generation (revision `owner_unbound`); 428 without `If-Match`; 409 when changed meanwhile, not from the portal, or when the owner is not bound |
| `POST /keys/{name}/revoke` | `{reason, confirm_name}` | `{name, revoked: true}` |
| `GET /audit?kind=&month=YYYY-MM&action=&actor=&key=` | | revisions (`kind` `key`), changes of budget amounts (`kind` `amount`), requests for more budget (`request`), declines (`decline`), raises (`raise`) and carry-overs between tiers (`carry_over`), newest first; a revision with its key `name` and the fields of `revision.json`, a budget row with `time`, `actor`, `actor_subject`, `actor_issuer`, `action` (`amount_set`, `amount_removed`, `budget_requested`, `request_declined`, `budget_raised` or `budget_carried_over`), `result` (`done`; for a raise `pending` when its cap is checked, then `done`, `failed` when nothing was credited or `unknown` when the outcome is not known; for a carry-over the last three, and a second row once an unknown one is settled), `reason`, `message` (the error of a failed raise or carry-over) and `budget: {dimension, values, month, amount, previous_amount, target, key, request_id, raise_id}` (for a raise `amount` the credit, for a carry-over what was added to the counter, negative for what was taken off, and `previous_amount` the counter before it, `target` `budget` or `key`); `kind` keeps one of them; `key` keeps revisions and the budget rows of keys whose name contains it; `actor` matches the display name |
| `GET /audit.csv` | same filters | revisions as CSV with the columns `time`, `key`, `revision`, `actor`, `action`, `result`, `reason`, `change`, `actor_subject`, `actor_issuer`, `count` (1 for a single action), `last_time`, `kind`, `budget`, `values` (joined by `/`), `month`, `amount`, `previous_amount`, `request_id`, `raise_id`, `error` and `actor_role` (empty for budget rows); a budget row of a key has the key's name in `key` |
| `GET /models` | | offered models `[{name, resource, virtual, accepted}]` (see Gateway side) |
| `GET /models/overview` | `gateway` | the page Models: `{since, prices_available, models: [{name, resource, on_listener, internal, pattern, accepted, problems, provider, host, upstream_model, upstream_computed, routing: {kind, targets: [{model, resource, priority, weight, when}]}, calls, prices: [{upstream_model, last_call, last_state, input, output, cache_read, cache_write}]}]}` (see Models overview); 503 `unavailable` when the gateway's models cannot be read |
| `GET /alerts` | | `{channels: [{name, type, admin}], alerts: [{id, rule, gateway, key, model, real_model, budget, value, request_id, threshold, month, channel, status, attempts, error, message, first_at, last_at}]}`: the channels by name and type (`webhook`, `slack`, `teams`), never their URLs; the newest 200 alerts and test messages, the latest try first, `status` `sent` or `failed`, `budget` and `value` the budget beyond keys and its cost centre or model (`value` null for the organisation), `request_id` the request of a `budget_request` alert, fields that do not apply null ([alerts.md](alerts.md)) |
| `POST /alerts/channels/{name}/test` | | sends a test message to the channel and records it: 200 `{alert}` whether it was sent or failed; 404 `unknown_channel` |
| `GET /gateway` | | policy status: `policy`, `found`, `accepted`, `attached`, `message`, `gateway`, `listener`, `selector`, `selector_matches`, `key_entries`, `budget_descriptor`, `budget_mode_warnings` (an offered mode that no descriptor of the policy reads: `apiKey.budget_mode` for soft and throttle, `apiKey.throttle_requests_per_minute` for throttle), `checked_at`, `base_url`, `ancestors[]`, `intake_warning` (only while the OTLP intake does not enforce sender credentials and more than one gateway is configured), `token_reference_warnings` (AgentgatewayPolicies of other namespaces that reference the backend carrying the gateway's token for the OTLP intake) |
| `GET /costs/summary?from=&to=&gateway=&metadata.<name>=` | | `{from, to, currency, cost, calls, tokens, rows, by_caller_kind[], by_gateway[], unpriced, unpriced_calls, journal_start}`; `by_gateway` is `[{gateway, cost, calls}]`, the most expensive first; `unpriced_calls` is the stored number of calls without a price in the range, recorded at 0 and included in `calls`; `unpriced` counts the calls without a price this process received since it started (`journal_records_unpriced_total`); `price_losses` lists the price losses of every caller, independent of `from` and `to` (see "Price losses" below) |
| `GET /calls` | `from`, `to` (RFC 3339; default the 24 hours before now), `caller_kind`, `caller`, `key` (shorthand for `caller_kind=virtual_key&caller=<key>`), `cost_center`, `model`, `client`, `gateway`, `metadata.<name>` (each an exact value), `unpriced` (`true` for the calls without a price only), `type` (`model`, the default and the only type yet), `dir` (`desc`, the default, newest first, or `asc`), `limit` (1 to 200, default 50), `cursor` | `{from, to, kept_from, calls[], next_cursor}`; see "Call log" below |
| `GET /usage` | `by` (`person`, the default, `machine`, `cost_center`, `key`, `agent` or `model`), `from`, `to` (`YYYY-MM`, at most 13 months; default the current month), `gateway`, `cost_center` or `without_cost_center=true`, `caller_kind` and `caller` (each an exact value), `q` (search), `sort` (`cost`, the default, `tokens` or `requests`), `dir` (`desc`, the default, or `asc`), `limit` (1 to 200, default 50), `cursor` | `{by, from, to, previous_from, previous_to, total, rows[], next_cursor, organisation, budgets, shared_budgets, budgets_unavailable}`; see "Usage" below |
| `GET /usage.csv` | the parameters of `/usage` but `limit` and `cursor` | every row of that table as CSV with the columns `<by>`, `gateway`, `name`, `cost`, `tokens`, `requests`, `previous_cost`, `top_model`, `last_call`, `budget_used`, `budget_limit` and `budget_percent` |
| `GET /focus` | see above | CSV or Parquet stream |
| `GET /focus/preview` | the filters and `version` of `/focus`, `limit` (1 to 100, default 10) | `{version, rows[]}`, the first `limit` rows of that export in its order, each an object keyed by FOCUS column: decimals and text as strings, times in RFC 3339, `SkuPriceDetails`, `Tags` and `RequesterDetails` as JSON objects, empty columns null; not counted against the export limit |

**My usage and the journal's caller.** `GET /me/usage` reads the journal's calls of the caller kind
`person` whose caller is the person id of the portal's sign-in: the value of the claim
`people.idClaim` (`OIDC_PERSON_CLAIM`, default `sub`) in the ID token, stored with the session when
it is not `sub` (ADR-023, #200). The journal records a person's call under the access log attribute `portal.person`,
which the chart's access log policy adds with the same claim when it is not `sub`, else under the
`jwt.sub` of the token the gateway checked. Both must name the person alike: with `sub` the
gateway and the portal trust the same issuer and the provider gives the person the same subject in
both clients' tokens (Keycloak's default); a provider with subjects per client, such as Entra ID,
needs a claim that is the same in both, `oid` there. The portal does not check this; with
different ids a person sees no calls. A sign-in without the claim still works, and the route then
answers `person_id_missing` instead of a month that only looks empty. The person's own budgets and
budget requests use the same id; key owners, the audit and the sessions keep the subject. The calls of keys, applications and agents are not a person's
usage; a person's keys show on `GET /me/keys` instead. A group owner matches when its value is
one of the values the groups claim carries (see Key Secret, Owner).

**Export of a person.** (RFC #242, #245, [personal-data.md](personal-data.md)) One JSON object with `format`,
`created`, `currency`, `ids`, `notes`, `incomplete` and one list per place that holds people: `sessions`, `keys`,
`key_actions`, `budget_requests`, `raises`, `carry_overs`, `budget_actions`, `budget_amounts`, `budget_counters`,
`alerts`, `person_requests`, `budget_tiers`, `monthly_sums`, `daily_sums` and `calls`. `/me/export` takes the ids from the actor alone:
the person id for calls and budget values, subject and issuer for sessions, actions and requests, and for
owners the rule of My usage (`identity.Contact.Includes`) without the person's groups. An admin's export
follows the same rules with the ids of the body. Other people appear by role. A text by someone else is
withheld unless My usage shows it to the person, and in the texts shown the names, ids and e-mail addresses
of other people the portal knows read `[removed]`. An owner that is only an e-mail address counts in past
revisions while nothing shows another sign-in with it: a session, a binding, a key someone created for
themselves, an action as the key's owner (before roles were recorded, any action an owner may take), a
request for more budget on the key, or an action by someone with the owner's recorded name; and while no key or
revision names an owner with it whose name is none of the person's or of the confirmed `names` (#261). In an
admin's export the same holds for keys that name only the address; `/me/export` shows what My usage shows.
Every gateway is read and the whole document, from one snapshot of the database, is built in memory,
compressed with gzip, before the first byte. The transaction ends before that, after a minute at the
latest, so that no slow client keeps its locks: they would hold up the monthly maintenance of the
partitions and every journal write behind it. A document of more than 16 MiB compressed, about half a
million calls, answers 507 `too_large`. A failure while sending aborts the connection, and `"complete": true`
is the last member of a whole document. Per pod and kind, for people themselves and for admins, one export
is built at a time, each person has one built or sent, and there are at most 32 of them, together no more than
48 MiB with 16 MiB reserved for the one being built; beyond that the answer is 429 before anything is read.
The client has the 15 minutes of the FOCUS export, and is cut off when it takes nothing for 45 seconds. An admin's export is
recorded in `person_request` before its first byte with who, when, the reason and its outcome, never with
the ids, and the leader deletes the record after `keys.auditRetentionMonths`.

**Erasure of a person.** (RFC #242, #256, [personal-data.md](personal-data.md#erase-a-person)) `POST /erasures`
writes one row of `person_request` with the ids, the person's names, the addresses found contested, the names of
the gateways and a random id, `erased-` and 32 hex digits. The leader does the work: a pass at once, one every
hour, or 10 minutes after one that failed, and a last one that begins 24 hours or more after the first. The ids
are matched by the rules of the export; where the export withholds because of doubt, the erasure changes
nothing and counts it in `left`.

The random id replaces the person in the journal only. Everywhere else the fixed word `erased` stands, the
same for everyone, so that no key, revision or budget row links a name that stays to the sums. For the same
reason the row of an admin who erases themselves loses its random id at the end, and the API never shows it.

A pass takes the places one after the other, in transactions of at most 5,000 calls, 31 days of daily sums or
500 other rows, each with its count in the same transaction. Nothing records how far it got: what was replaced
no longer matches, so the next pass goes on after a stop anywhere, and two leaders at once do no harm. Daily
sums are locked in key order, deleted and added to the rows of the random id, so the triggers move the
monthly sums in the same transaction. The transactions on the journal take the lock of the hourly
maintenance, and none is open while an API server is asked. The trigger of `budget_audit` admits an update of
`actor`, `actor_subject`, `budget_values` and `reason` alone, in a transaction with the setting
`agentgateway_portal.erasure`.

Before its first change the leader reads every gateway and checks for working keys and open requests again;
one found ends the erasure as `failed`. After it an erasure stays open until a last pass has reached every
gateway. That pass deletes the single calls of the random id, and the state `done` or `failed` deletes the ids
from the row, which a constraint of the table enforces. The gauges `person_erasures_open` and
`person_erasures_oldest_seconds` come from every replica with the same values.

**Owner actions.** The routes under `/me/keys/{name}` take the same path as an admin's action
through the key service, with one more check: the service takes the action only when the owner of
the key as it reads it for the action, or for a key without an owner its creator, includes the
person (`identity.Contact.Includes`). A key the person does not own answers 404 `not_found`, as a
key that does not exist, before the body or `If-Match` is looked at by the service, and writes no
revision; a key not from the portal answers 404 too. An expired key takes no owner action: 409
`conflict` ("the key has expired") and a refused revision. Everything else is the admin path:
the revision names the person as actor with subject and issuer and `actor_role` `owner`, which the
audit log and the key page show as "as owner" beside the name, refusals and failures are
recorded, a change in between ends in 409 `conflict`, and the gateway and the alerts see the same
writes. A rotation updates the generation it checked under that generation's `resourceVersion`,
and an edit and the revocation of the previous key compare `If-Match` with the generation they
checked, so an owner change between the check and the write ends in a conflict. An admin is an
owner like anyone else on these routes. Owners change no other field and create no keys
([ADR-015](decisions/ADR-015-owners-keep-their-keys-on-mine.md)).

**Revoked keys.** Revoking deletes a key's Secrets; its calls stay in the journal. With
`revoked=true` the key list adds every name that has no key Secret and either has spend in the
journal's month or a `revoked` revision with result `done` in that month. Its `status` is
`revoked` when its newest `done` revision is a revocation and `removed` otherwise (the cleanup loop
removed it, or its Secret was deleted outside the portal); `revoked_at` is the time of that
revocation or removal, absent when no revision records one; `managed` says whether it has
revisions; `purpose`, `cost_center`, `models`, `monthly_budget`, the limits and `expires` are those
of its newest `done` `created` or `updated` revision; `generations` is empty and
`resource_version` empty. Such a key takes no writes. Without `revoked=true` both routes answer as
before, so a client that does not ask sees only keys that have a Secret.

**Price losses.** A model whose calls had a price and then stopped having one, as when the
gateway falls back to its built-in price catalog: within the last 7 days a call of it, as the
caller named it with the model that served it, had a price, and calls without a price followed
the last such call. Each entry is `{gateway, model, real_model, last_priced, first_unpriced,
unpriced_calls}` in the cost summary and `{model, real_model, last_priced, first_unpriced,
unpriced_calls}` in a key's `usage`, which looks at the key's gateway only: the time of that last call with a price, the first call without one after it,
and how many followed; the newest loss comes first, an empty list means none. A model priced at
0 has a price and never appears, nor does a model that never had a price in those 7 days.

**Models overview.** `GET /models/overview` returns every AgentgatewayModel on the listener, internal
ones and wildcard patterns (`pattern`) included, and those a virtual model of the listener names
although they are attached elsewhere (`on_listener` false). It is a list of allowed fields: a model's
policies, credentials, headers, the path and user info of its base URL (`host` is all that shows)
and the messages of its status never leave the server. `problems` names the conditions `Accepted`
and `ResolvedRefs` that are not true, with their reason. `upstream_model` is the name the provider
is asked for: the model's own, or the text a transformation of the field `model` sets; it is empty
for a pattern, and with `upstream_computed` when that transformation is more than a quoted name.
`routing`, null for a concrete model, has the `kind` `failover`, `weighted`, `conditional` or
`callout` and the targets in the order the gateway tries them: `priority` of a failover, `weight`
of a weighted choice, else null, and `when`, a condition's CEL expression as it stands in Git, empty
for the last target; a callout has its fallback as the only target, and neither its URL nor its
expressions show. A target's `resource` is empty when no such model exists.
`prices` are what the journal saw, never a copy of the catalog: per name the provider was asked for,
the newest call since `since` (28 days, today included) with `last_state` `priced`, `unsplit` (a
total cost only) or `unpriced`, and per direction `{per_million, at, in_input}` of the newest call
with tokens and a cost of that direction, null without one: that call's cost divided by its tokens,
per one million tokens in `CURRENCY`, a decimal string with at most six digits after the point.
`input` counts the uncached tokens; `in_input` marks cached tokens that cost nothing on their own in
a call whose input cost something, because the gateway charges them as input when the catalog has no
rate for them. `calls` of a concrete model is `seen`, `none`, `unclear` (a virtual model's calls were
served under a name that does not tell its targets apart, this model among them) or `unknown` (the
journal could not be read; `prices_available` is then false and the models are answered all the
same); null for a virtual model, whose `prices` hold only such calls that belong to no target.

**Call log.** `GET /calls` returns the journal's single calls in the range, `from` included and
`to` excluded, ordered by time and then by request identity, one page of `limit` calls. Each call:
`type` (`model`), `time` (RFC 3339 with microseconds), `request_id` (the record's trace and span id
as `<trace>-<span>`, or `sha256-…` for a record without them), `trace_id` (null without one),
`trace_url` (the configured `tracing.urlTemplate` with the trace id, null without a template or a
trace id), `caller_kind`, `caller` (a key's name, a person's or application's subject, an agent's
namespace), `cost_center` (empty when the call had none), `client`, `gateway`, `status` and `duration_ms`
(null when the record carried none), `model` (as the caller named it), `real_model`, `tokens`
`{input, output, cache_read, cache_write}` (input includes the cache tokens, as agentgateway logs
them), `cost` (the exact decimal), `cost_by_direction` `{input, output, cache_read, cache_write}`
(null when the record carried no usable cost per direction), `unpriced` and `metadata` (the key's
metadata the access log carried, empty without any). `next_cursor` is
opaque and null on the last page; passed back as `cursor` with the same filters and the `from` and
`to` of the answer, it continues after the last call of the page, so calls written meanwhile do not
shift the pages. A row of another `type` (tool calls, issue #106) will come only behind a new
value of `type`, so a client that does not ask sees model calls only.

**Usage** (issue #138). `GET /usage` ranks the journal's monthly sums of the months from `from` to
`to` by one dimension: `person` (callers of kind `person`, by subject), `machine` (callers of kind `machine`, by
subject; the UI calls them applications), `cost_center` (the cost
centre recorded on each call, so each call counts once and the rows add up to the range's total; the
calls without one are the row with the empty `id`), `key` (by key name and gateway), `agent` (by
namespace) or `model` (as the caller named it). Each row: `id`, `gateway` (keys only, else null),
`name` (the newest name the calls of a person or application in the range carried, see [gateway.md](gateway.md#caller-name-attribute),
else null), `cost`, `tokens` (input and output), `requests`, `previous_cost` (the same number of
months right before `from`, named by `previous_from` and `previous_to`), `top_model` (the model of
the highest cost, null for models), `last_call` (null when the journal does not know it) and
`budget` (`{used, limit, percent}` for a key with a budget and a range of one month, null
otherwise) and `budgets` (for a range of the current month, the budgets of a person, application, cost centre or
model in the format of `/me/usage`, tightest first, asked for the rows of the page in one request;
empty otherwise). For a range of the current month, `budgets` holds the
budgets of the person or application that `caller` names, else of the cost centre that
`cost_center` names, on each gateway whose budgets the portal controls, as the rate limit service
counts them; `shared_budgets` holds, for the person or application that `caller` names, the pots of
the cost centre of their newest call through each such gateway this month, which count everyone in the
cost centre, in the same format, and is empty otherwise; `organisation` the organisation budget of
each such gateway; `budgets_unavailable` is
true when the service does not answer ([budgets.md](budgets.md#use)). `total` sums every row the filters select
(`{rows, cost, tokens, requests}`). The filters stack: `cost_center` or `without_cost_center`
keeps the calls of that cost centre, `caller_kind` and `caller` the calls of that caller, and for
`by=key` with `caller_kind=person` the calls of the keys that person owns instead, for the person
the journal knows: an owner of the kind `person` by the newest recorded name as e-mail address,
bound to a sign-in or not (so it matches when the name claim carries the address; the journal's
subject is the gateway's, which Entra ID issues per application and which then differs from the
portal's), an owner of the kind `subject` by the subject with the issuer of the admin's sign-in. The journal holds no groups of a person, so
keys owned by a group appear under Keys, never under a person. `q` keeps
the rows whose identity, or a person's name, holds it, ignoring case. Rows are ordered by `sort`,
then by identity; `next_cursor` is opaque, null on the last page, and continues behind the page's
last row when passed back with the same parameters. Rows, totals and the CSV are summed in Postgres;
the browser only shows them.

Money: decimal strings in JSON, `numeric` in SQL, all in the one `currency` of the installation,
which only `GET /me` names; the UI formats them with its symbol and fraction digits. Errors: `{error: {code, message}}`. An export
that fails before its first byte answers 503; one that fails later breaks the download.

Sign-in routes beside the API: `GET /auth/login`, `GET /auth/callback`, `POST /auth/logout`
(ends the session and goes to the provider's end-session endpoint with `id_token_hint`). A
session ends with the provider's session or at `sessionMaxAge` (default 10h), whichever comes
first, and is never extended.

`GET /auth/login?return=<target>` names the page to come back to; when an API call answers 401,
the UI sends the browser there with the page it was on (path and query, URL-encoded, left out on
`/`). The login keeps the target with state, nonce and PKCE verifier in the flow cookie (ten
minutes), and a successful `/auth/callback` answers 302 to it. A target passes only with at most
1024 characters, the path `/`, `/alerts`, `/audit`, `/calls`, `/costs`, `/my-usage`, `/personal-data`, `/usage` or `/keys/<name>` (`a-z`, `0-9` and `-`, 1 to
63 characters), and an optional query of URL characters that parses as one: no fragment, scheme
or host. Anything else, a missing `return` included, returns to `/`. A failed callback answers
with an error and sends the browser nowhere. A new route of the UI returns to `/` until that
pattern admits it.

Response headers of the UI and API listener: `Content-Security-Policy: default-src 'self';
form-action 'self' <provider>; frame-ancestors 'none'; base-uri 'none'`,
`X-Content-Type-Options: nosniff`, `Referrer-Policy: same-origin` (with `no-referrer`, browsers
send `Origin: null` on same-origin form posts, and the `Origin` check refuses them),
`Permissions-Policy` with an empty allowlist for `accelerometer`, `camera`, `display-capture`,
`geolocation`, `gyroscope`, `hid`, `magnetometer`, `microphone`, `midi`, `payment`, `serial` and
`usb`, none of which the UI uses (it keeps the clipboard, which copies a new key), and
`Strict-Transport-Security: max-age=<hstsMaxAge>`, by default one year when `publicURL` is https
and none over http; `hstsMaxAge: 0s` turns it off.

## UI

Screens, from the approved HTML mock: key list (attention box, filters, table with budget bars,
gateway status line), empty state with gateway check, new key form (budget prefilled with the
configured default, with optional requests per minute and tokens per minute fields, and the budget
mode with the throttle rate when more than one mode is offered; the owner, prefilled with the
person who signs in, and a field per metadata name of `keys.metadataNames`), one-time key
display, key detail (spend, calls, tokens, details with the owner and the metadata, each pair a
link to the call log filtered by it, spend by model, the newest 10 calls with a link
to the call log filtered to the key, revisions), edit form, rotate dialog, "Revoke previous key"
dialog (shown while the key is rotating: "The previous key stops working now. The current key keeps
working." and a reason), revoke dialog (type the name to confirm), call log, audit log, cost data
(FOCUS export, summary, preview, curl example),
phone list, and the page My usage for every signed-in person. My usage, last in the sidebar under Personal, shows a
month (selector of `months`, kept in the address as `month`, left out for the current month):
stat tiles for spend, calls and tokens, a card with the spend by model, a card by day and model,
newest day first, each day with its total, and the card "My keys", a table with each
key's owner, gateway (when one of them is not on the default gateway), status and "Rotation due",
budget bar with spend and calls, budget and mode, expiry and last call, and the owner's actions
of a key from the portal that has not expired: Rotate (the admin's rotate dialog with the
gateway's overlaps and the one-time key display), Revoke previous key (while an older generation
still works), "Alerts:" with the key's channel or "none" (a dialog with None and the channels offered to keys, and a
reason; shown when a channel is offered or set) and Revoke (the admin's revoke dialog); a 409 to
Revoke previous key or Alerts closes the dialog, reloads the table and says that the key was changed meanwhile,
other refusals show in the dialog. In the current month, "Request more" beside each own budget with
the person's entry and among the actions of an own key with a monthly budget that has not expired,
on a gateway whose budgets the portal controls, opens a dialog with an amount and a reason; while a
request for that counter is open the button reads "Requested". The card "My requests for more budget" lists the
person's requests with their state, the amount credited and the admin's reason. The page Budgets
shows a card "Requests" with the number of open ones and the month's requests, each with Grant (the
credit dialog with the request's amount; less needs a reason) and Decline (a reason) while it is
open. Usage offers "Credit" on each budget of an opened person, application or cost centre, the
shared pot of an opened person's cost centre among them, on the organisation budget and on a model's
budget in the Budget column, each for the budget it names, and the key page "Credit" for a key with a monthly budget on such a gateway: a dialog with an amount and a
reason that afterwards says what was credited and, when the counter cut it, why. Nothing of the
admin's edit form shows there. The key names link to the key page for whoever may open it.

What a person sees follows from `roles` of `GET /me` (`accessOf` in `frontend/src/lib/access.ts`); the
server refuses regardless:

| Page | reader | cost reader | no role |
|---|---|---|---|
| Keys (`/`), key page | without New key, Edit, Rotate, Revoke, Revoke previous key, Unbind owner and Credit | – | – |
| Budgets | without Set amount, change, remove, Grant and Decline | the amounts only, without the card "Requests" | – |
| Models | as an admin | – | – |
| Usage | without Credit | – | – |
| Calls, Audit log | as an admin | – | – |
| Cost data | as an admin | without suggested cost centres and without metadata filters, which come from the key list | – |
| Alerts | without Send test | – | – |
| Personal data | the list of erasures only | – | – |
| My usage | with its actions | with its actions | with its actions |

An admin sees every page with every action, and a person with both roles what a reader sees. The
sidebar lists the pages a person may open; `/` is My usage for whoever may not open Keys. Any other
address says "No access" and links to My usage, without calling a route of that page. The header names the roles
beside the person's name. With more than one gateway, for everyone with a role, a
gateway switch in kagent's look sits at the top of the sidebar; the key list, the key detail, the
dialogs, the pages Budgets and Models and the audit log follow it, and the address keeps it as `gateway=<name>` (left out for the
default gateway). The call log and the cost data page filter by gateway, all gateways by default;
the call log then shows each call's gateway, the cost data page the spend per gateway. With one
gateway nothing of this shows. The cost
data page and the key detail warn about price losses above their stat tiles, the key detail about
those of its own calls: which model had a price until when, how many calls since have none, and
to check the gateway's price catalog. The key list's attention box and the key detail warn about
a key whose month's spend reached a threshold of `keys.budgetWarnings`, and say what its mode does
at 100 %; the key list shows a soft or throttled key's mode below its budget. The key forms offer
the rotation reminder (none or one of `rotation_intervals`); the key list marks a key whose
rotation is due beside its status and one beyond the maximum lifetime below its expiry, the key
page shows both as notices and the reminder in its details, and the attention box lists both.
A person owner shows "bound to a sign-in on" and the date of the binding, or "not yet bound" below the owner in the key
list and beside it on the key page; a key with `owner_ambiguous` shows "owner ambiguous" in the
key list instead, a notice on its page and an entry in the attention box. The key page of a bound owner
offers admins "Unbind owner", a dialog that says the owner matches by its e-mail address again and
asks for a reason; a 409 closes it and says that the key was changed meanwhile.
While `alert_channels` names any, the key forms offer the alert channel (none or one of them, by
name) and, with a channel, the key's own thresholds in percent (empty takes
`alert_budget_thresholds`); the key page shows both in its details. The page Usage, first under Usage and
costs in the sidebar, has a tab each for people, applications (callers of kind `machine`), cost centres, keys, agents and
models (`GET /usage`), the range
as From and To among the last 13 months (the current month by default), a search, a top-10 chart
of the first rows above the table, and "Download CSV" of the whole table in the page header; the
columns Cost, Tokens and Requests sort on the server, "Load more" fetches the next page. A cost
centre opens its people, a person, application, key or agent their models, and a breadcrumb leads back; the
drill-down and the other filters stay in the address. The page Alerts, first under Governance in
the sidebar, lists the channels by name and type with a button per channel that sends a test message
and says whether it was sent, and below them the alerts and tests the portal sent or failed to
send, newest first, each linking to its key, to the cost data page or to the page Budgets. The page
Budgets, under Access after Keys, shows a card per budget descriptor of the gateway's policies,
titled by its entries' labels ("Tier, per person", "Cost centre", "Organisation") with, for a budget
that alerts, where its alerts go ("Alerts to finops at 90 %, 100 % of each amount" or "No alerts"),
and a table of its amounts:
the values or "Every other" and the first entry's label (such as "Every other cost centre"), the amount, From (Portal, with "overrides Git's" and Git's value,
or Git), this month's use of a pot, and the state with how many replicas of the rate limit service have not
loaded the amount yet (their answers in a tooltip); Set
amount, Change and Remove (portal amounts only) open a dialog with the values, the amount and a
reason. The page Models, under Access after Budgets, is read-only: one table with, first, each virtual
model, how it chooses (Failover, Weighted, Conditional or Callout) and below it its targets in
order, numbered by priority, with their share of the calls or with their condition; then the
concrete models. Each target and concrete model shows its provider, the upstream name when it
differs, the host of its base URL, the last price of input, output, cache read and cache write per
one million tokens and the day of the call it comes from; a direction from another day names that
day below its price. "No price", "No cost per direction", "No calls since" with the first day of the
window and "Calls cannot be told apart" stand in place of prices, and a model whose newest call had
no price says so beside its last one. Internal models, patterns and models of another listener are
marked, a pattern lists the names called below it, six at first, and the status names what the
gateway did not accept. When the journal cannot be read the models still show, with a notice.
Usage shows the organisation budget above the chart, the tightest budget of the
current month of each person, application, cost centre or model in the Budget column ("Not
available right now" when the service does not answer), and the card "Budgets this month" for an opened person,
application or cost centre. For a person or application that card also lists the pot of the cost
centre of their newest call; a pot says "Shared: counts everyone in the cost centre", there and in
its credit dialog. A used-up budget of the card and of the organisation says "Used up · blocks
calls". My usage shows the card "My budgets this month", with the person's own budgets only. Both cards say under
the table that the use is the gateway's counter and can differ by cents from the sum of the calls,
and "Budget not available right now" when the rate limit service does not answer. After a change of tier
they show the new tier's budget alone, with "Tier changed: includes … used in another tier this month",
also beyond the amount. The audit
log filters by kind (keys, budget amounts, budget requests, declined requests, raises or changes of tier) and says that amounts from Git are in Git's history.

The page Personal data (#261, ADR-026), last under Governance, has three cards. "Find the person" searches on
Enter and shows one frame per group of ids that the portal ties together (a session's person id and address, an
owner's address and sign-in, never a name alone), with a checkbox per id and per spelling of the name; a
frame whose name another frame has too says so, and so does one with different names. "Confirmed ids" lists what is
ticked, takes ids and names by hand and offers Download data and Erase…. It is emptied after a download and
after the start of an erasure; a new search while something is confirmed says so and empties it on a click. "Erasures" lists them with state, passes, what changed, what stays and why,
and errors in sentences, and reminds of the bucket's files once one is done. Both dialogs ask for a reason and
refuse one that holds an id or a name, whole words in any order; the server checks the names recorded for the ids
too. The erase dialog shows the preview first, each id with the names recorded for it and a warning when different
names stand with them, but for case, order and commas, and enables its button only once the word "erase" is typed. The
random id shows once, in the message after the start. The search text, ids and names live in the page's state only:
never in the address, the history, the browser's storage or its form history (`autocomplete="off"`). An erased
person shows as "Erased person" as the owner of a key, in the audit log, in budget requests and on Usage.

The UI carries the display name "Portal for agentgateway" and its own logo, and a footer line that
it is not affiliated with or endorsed by the agentgateway or kagent projects. Look and layout follow
the kagent UI at v1.0.2 (`ui/src/theme/theme.ts`, `ui/src/components/Structure/`): its purple
primary and its light and dark colour tokens as CSS variables in `app.css`, light or dark as the
system prefers until the person picks one with the theme toggle (the choice alone is kept in
`localStorage` under `theme` and applied by the script `/theme.js` before the first paint), corner radii of 8, 10 and 12 px, the system font stack and lucide icons
(`@lucide/svelte`). The shell is kagent's: a sticky full-width header of 56 px with the logo, the
name, the person and sign-out; below it a sticky sidebar on the left with the pages and their icons
(240 px, the current page highlighted, its background down to the end of the page) in sections
with a heading each, as `frontend/src/lib/nav.ts` lists them: Access (Keys, Budgets, Models), Usage and costs
(Usage, Calls, Cost data), Governance (Alerts, Audit log, Personal data) and Personal (My usage), and in its
footer a link to the documentation in a new tab, the theme toggle and the Collapse button; it
collapses to a 68 px rail of icons below 992 px and by that button, the headings hidden there and
a line between the sections; the content uses the full width with 24 px padding. Every page starts with
kagent's page header: title, description and the page's actions on the right. The key list and the
audit log follow kagent's list pages (`ModelsPage`, `AgentsPage`): a toolbar with a search field,
filters and a count, then the table, whose empty text sits in the table; the empty key list keeps
its first-key panel and gateway check. The key list's filter "Revoked keys", off by default and
kept in the address as `revoked=1`, adds the revoked keys with the status Revoked or Removed, their
spend of the month in place of the budget bar and the date of the revocation in place of the
expiry; their names open the key page read-only, with a notice and without Edit, Rotate,
Revoke previous key and Revoke. The list's header gives the journal's spend of all keys in the month whether the filter is
on or off, and names the part of revoked keys when there is one ("spend €1.24, of it €0.08 by
revoked keys" with `currency: EUR`); the empty key list says so too when revoked keys spent in the month. The key detail follows kagent's detail pages
(`EgressPolicyDetailsPage`, the stat tiles of `DashboardPage`): actions and a way back in the page
header, then stat tiles, and titled cards for the details (a bordered description list), the spend
by model and the revisions. The cost data page puts its filters in the toolbar, the download in the
page header, then stat tiles and titled cards; a field per metadata name filters the summary, the
preview and the export. The key list shows each key's owner below its name and searches it. The call log, under Usage and costs in the sidebar, follows the
list pages: a toolbar with the caller (an exact ID or key name), the time range (last hour, 24
hours, 7, 30 or 90 days, any time), the kind of caller, cost centre, model and client, a field per
metadata name, and "Without a price", all kept in the address (`caller`, `range`, `caller_kind`,
`cost_center`, `model`, `client`, `metadata.<name>`, `unpriced=1`); a table of 50 calls, newest first, whose time column turns to oldest first
on the server (`sort=time`); "Load more" for the next page; the empty text in the table. A call's
time opens a drawer with all its fields and the note that prompts and answers are not recorded; the
trace column links to the tracing UI when a template is configured. Tables have bold headers; the key list,
the audit log and the spend by model sort by a column (a button in the header, `aria-sort` on it,
ascending, descending, then the original order, kept in the address as `sort` and `dir`). The new
key and edit forms open in a drawer on the right, rotate, revoke previous key and revoke in a
centred dialog; all are modal `<dialog>` elements that keep the focus inside, close with Escape and the close button
unless a key is shown that is not yet marked as stored, and return the focus to the button that
opened them. No kagent or agentgateway logo, image or code is used. The UI works under
`default-src 'self'` without `'unsafe-inline'`.

## Quality bar

The owner's requirement: no vulnerabilities, no races.

- `go test -race ./...`, golangci-lint with gosec, govulncheck, fuzz tests for parsers (nightly
  in CI), envtest for all Kubernetes writes including concurrent edits, Postgres tests in a
  throwaway container, Go tests without network, authorization tests per route (admin,
  non-admin, anonymous), CSRF tests.
- Frontend: svelte-check, vitest, Playwright against fixtures, and Playwright against the real
  binary with envtest, Postgres and a test OpenID provider.
- Image: multi-stage, static, distroless nonroot, read-only root file system; SBOM, SLSA
  provenance and cosign keyless signing on every release; the Helm chart as a signed OCI
  artefact. Releases are cut by hand from `main` by a workflow that creates the tag.
- Dependabot (gomod, npm, github-actions, docker), and the mise tool pins raised by hand in a
  pull request; actions pinned by SHA; a weekly scan of the image and the tree; OpenSSF
  Scorecard; a licence allowlist for Go and npm dependencies; `SECURITY.md`.
- An independent security review before v1.
