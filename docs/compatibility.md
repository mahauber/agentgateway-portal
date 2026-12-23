# Compatibility

What the portal keeps stable between releases, and how a change to it is made. Every pull
request answers the compatibility questions of its template against this page; a change to one of
the contracts below updates this page in the same pull request.

"Backwards compatible" means an existing installation keeps working after an upgrade without a
change on its side. "Forwards compatible" (downgrade-safe) means the previous release keeps
working with the data and objects the new one wrote.

## Versions

Releases follow [Semantic Versioning 2.0.0](https://semver.org/spec/v2.0.0.html). The version is
written without `v` (`1.2.0`, `1.2.0-rc.1`) on the image and the chart and with `v` on the git
tag and the GitHub release (`v1.2.0`). Build metadata (`+…`) is not used: OCI tags cannot carry
it.

From 1.0.0 on:

- **Major**: a change that breaks a contract below for an existing installation, or removes
  something deprecated.
- **Minor**: anything added within the contracts, a new deprecation, a new journal migration, a
  new FOCUS view version, and every release that drops support for a version of a dependency in
  [supported-versions.md](supported-versions.md).
- **Patch**: fixes that change no contract.

Before 1.0.0 a minor release may break a contract; it says so under `Changed` or `Removed` in
`CHANGELOG.md` together with the steps to take. Patch releases do not break contracts in either
range.

A pre-release (`1.2.0-rc.1`) gives no guarantee beyond the release it leads to.

## Contracts

### Key Secrets

agentgateway reads the key Secrets through the `secretSelector` and the CEL expressions of its
AgentgatewayPolicy; operators write those expressions against the names below (ADR-001). Stable:

- the name `vk-<name>-<generation>`;
- the selector label (configurable, default `agentgateway-portal.dev/key: "true"`) and the labels
  `agentgateway-portal.dev/name`, `agentgateway-portal.dev/generation` and
  `app.kubernetes.io/managed-by: agentgateway-portal`;
- the annotations `agentgateway-portal.dev/purpose`, `/created-by`, `/created-at`, `/reason` and
  `/rotation-interval-days` (since 0.3.0, the key's rotation interval in whole days);
  `/owner` (the key's owner as the JSON object `{"kind","email","group","subject","issuer","name"}`
  of [design.md](design.md#key-secret), since 0.3.0; `group`, the group as the groups claim
  carries it); `/alerts` (the key's alert channel and
  thresholds as the JSON object `{"channel","budget_thresholds"}`, absent without a channel, since
  0.3.0);
- for an owner of the kind `group`, `email` stays an e-mail address, now optional as the group's
  contact address, and `group` names the group. The portal reads group owners with `email` only,
  as releases before `group` wrote them, and matches them by that address; it does not rewrite
  them. A release before `group` ignores the field: it shows such a key's owner by its `email`
  or name, or nothing, and refuses an edit of a key whose group owner has no `email` until the
  owner is changed;
- for an owner of the kind `person`, the optional `subject`, `issuer` and `bound_at` (RFC #192,
  ADR-019, since 0.4.0) bind it to the sign-in the portal's background loop found for its e-mail
  address; such an owner matches by `subject` and `issuer` only. The optional `ambiguous_since`
  of a person owner not bound records that sign-ins of several people held its address; it stays
  until an edit names the owner, and meanwhile nobody matches the owner by e-mail address. This is
  a breaking change for a downgrade, allowed before 1.0.0 (owner decision on PR #196): release
  0.3.0 ignores these fields and matches the owner by e-mail address again; its UI sends the owner
  with every edit and so silently drops the binding and `ambiguous_since`, while its API refuses an
  edit of a bound key that leaves the owner alone (`owner of kind person takes no subject or
  issuer`);
- one data entry, key `<name>`, whose value is the JSON
  `{"keyHash":"sha256:<hex>","metadata":{…}}`, with the metadata keys `name`, `models`, `issued`,
  `expires`, `cost_center`, `monthly_budget_units`, `requests_per_minute`, `tokens_per_minute`,
  `budget_mode`, `throttle_requests_per_minute` and `tags` (an object of the key's metadata, names
  of `keys.metadataNames` to strings, absent without metadata, since 0.3.0) in the meaning and the
  types of [design.md](design.md#key-secret).

A new metadata key or annotation is a minor change. Renaming or removing one, or changing its type
or meaning, is a major change: a policy that reads it stops working without notice. A release
reads every key Secret that an earlier release of the same major version wrote. After a downgrade
the keys a newer release wrote keep working at the gateway, which reads only the hash and the
metadata; the older portal must read them too, so it may not refuse unknown metadata keys. A
release before 0.3.0 ignores the annotations `rotation-interval-days` and `alerts` and drops them
from the new generation of a rotation; its edits keep them.

### Revision ConfigMaps

The revisions `vk-<name>.v<N>`, labelled `agentgateway-portal.dev/revision: "true"` and
`agentgateway-portal.dev/name`, with the data key `revision.json` holding `revision`, `time`,
`actor`, `actor_subject`, `actor_issuer`, `action`, `result`, `change` (`before` and `after`),
`reason`, `message`, `count` and `last_time`, are the audit trail; since 0.3.0 `change.before` and
`change.after` also hold `owner`, `metadata` and `alerts`. A revision without
`actor_subject`, `actor_issuer`, `count` or `last_time`, as releases before them wrote it, stays
valid: it names its actor by `actor` alone and stands for one action. Since RFC #221 (unreleased)
the revision of a person's action holds `actor_role`, `admin` or `owner`; one without it is of the
background loop or from an earlier release and does not say the role. An earlier release ignores
the field, and drops it from a refused revision when it counts a further refusal there, so that a
revision never names a role that does not hold for all its refusals. A release reads every
revision an earlier release wrote. New fields and new values of `action` or `result` are minor
changes; a release must show a revision with an unknown value as it is, not fail on it, so that a
downgrade keeps the audit log readable. The action `previous_revoked`, written by
`POST /api/v1/keys/{name}/revoke-previous` since 0.2.0, is such a value: 0.1.0
shows it as it is. So is `rotation_due`, which the background loop writes since 0.3.0, with the
state fields `rotation_interval_days` and `rotation_due`. So are `owner_bound` and
`owner_ambiguous` (actor `portal`, the background loop) and `owner_unbound` (the admin) of
RFC #192, since 0.4.0, with the state field `sign_ins` (`[{"subject","issuer","name"}]`). A release before `count` shows a refused revision that
stands for several refusals as one.

Since RFC #242 (#243, unreleased) a revision is rewritten once: when it is older than
`keys.auditRetentionMonths`, its name has no Secret any more and it is kept only so that the name
stays taken. Then `actor` is empty and `actor_subject` and `actor_issuer` are absent unless the actor
was the background loop, `owner` is absent unless it was a group, `sign_ins` is absent, and `reason`,
`message` and `purpose` hold `[removed]` where an e-mail address or a subject of the revision stood.
Every other field stays. An earlier release reads such a revision and shows no name; the UI says
"name removed", and the API and the CSV carry the empty `actor`. An erasure (#256, unreleased) rewrites the
revisions that name the person, and the owner, purpose and reason in the key Secrets, at any age, as
[below](#http-api).

### HTTP API

`/api/v1` changes only by addition within v1: new routes, new optional request fields and query
parameters, new response fields, new values of documented enumerations (a key's `status`, a
revision's `action`). Entries that an earlier client would not expect come only behind a new query
parameter: `GET /keys` lists keys without a Secret, with the statuses `revoked` and `removed`, only
with `revoked=true`, and `GET /keys/{name}` answers such a name with 200 instead of 404 only then;
`GET /calls` returns rows of `type` `model` only, and rows of another type (such as tool calls)
only when a request names that type. The `cursor` of `GET /calls` is opaque: a client passes back
the `next_cursor` it got and never builds or reads one; its form may change in any release, and a
cursor from an older release may answer 400. Since 0.3.0 keys answer with `owner` and `metadata`,
`POST` and `PATCH /keys` take both as optional fields (a new key without `owner` belongs to its
creator), `GET /me` answers with `contact`, calls answer with `metadata`, and `GET /calls`,
`/costs/summary`, `/focus` and `/focus/preview` take the query parameters `metadata.<name>`, each
an exact value of a key's metadata. An owner carries the optional field `group`, which
`POST` and `PATCH /keys` require for an owner of the kind `group`; `email` stays an e-mail
address and is optional for a group. Since 0.4.0 (RFC #192) an owner of the kind `person` answers
with the read-only fields `subject`, `issuer` and `bound_at` once it is bound to a sign-in, and
`ambiguous_since` while it is ambiguous, which `POST` and `PATCH /keys` refuse (400); keys answer
with `owner_ambiguous`; and the admin route
`POST /keys/{name}/owner/unbind` (`{reason}` with `If-Match`) removes the binding.
The query parameter `gateway` of the key, audit, model and gateway routes selects a
gateway and defaults to the gateway `default`, so a client that does not send it keeps talking
to the gateway it always did; the cost routes and `GET /calls` take it as a filter over all
gateways. A client must ignore response fields it does not know. `/api/v1/audit.csv` adds
columns only at the
end, so a reader that picks columns by header or by position keeps working. Removing or renaming a route or a field,
changing a type, making an optional request field required, or changing the meaning of a status
code needs `/api/v2`; `/api/v1` then stays for at least one minor release beside it, marked
deprecated in `CHANGELOG.md`. Error bodies keep the shape `{"error":{"code","message"}}`; the
`message` text may change in any release, the `code` may not.

The key fields `beyond_max_lifetime`, `rotation_interval_days`, `rotation_due_at` and
`rotation_due`, the limit `rotation_intervals` and the optional request field
`rotation_interval_days` of create and edit were added in 0.3.0; a key's `status` keeps its
values, and a due rotation does not change it.

The routes `GET /alerts` and `POST /alerts/channels/{name}/test`, the key field `alerts`, the
limits `alert_channels` and `alert_budget_thresholds` and the optional request field `alerts` of
create and edit were added in 0.3.0. The values of an alert's `rule` (`budget`, `expiry`,
`rotation_overlap`, `rotation_due`, `price_loss`, `test`) and `status` (`sent`, `failed`) are documented
enumerations; a channel's `type` gains `email` in 0.3.0. The body of a signed webhook ([alerts.md](alerts.md#signed-webhook)), its signature
header `X-Portal-Signature-256` and the HMAC-SHA256 over the exact body follow the same rules as
`/api/v1`: fields are only added, and a receiver ignores fields it does not know. The rule `budget`
gains `currency` (RFC #189, 0.4.0) next to `spend` and `monthly_budget`. The texts of the
messages may change in any release. The alerts of budgets beyond keys (#177, 0.4.0) add the
`rule` values `organisation_budget`, `cost_center_budget` and `model_budget`, the fields `budget`
and `value` of an alert in `GET /alerts`, and the webhook fields `budget`, `value`, `amount`, `used`
and `currency`; a client that knows only the earlier rules shows such an alert by its `rule` and
`message`. The rule `budget_request` (#157, 0.4.0) is a new value of `rule` as well, with the
field `request_id` of an alert in `GET /alerts` and the webhook fields `request_id`, `requester`, `amount` (the amount asked for), `currency`, `reason`,
and `key` or `budget` and `values`.

The routes `GET /usage` and `GET /usage.csv` were added in 0.3.0. The values of `by` and `sort` are
documented enumerations; the `cursor` of `GET /usage` is opaque as that of `GET /calls`, and
`/usage.csv` adds columns only at the end. A person's `budget` and a cost centre's stay null. Budgets
beyond keys (#62, 0.4.0) come, for the current month, in the row field `budgets` of a person, an
application, a cost centre and a model, in the page's `budgets` for the person or cost centre the filter names, and in `organisation`;
`budgets_unavailable` says the rate limit service did not answer. `shared_budgets` (#209, 0.4.0)
holds, for the person or application the filter names, the budgets everyone in the cost centre of
their newest call shares; `budgets` keeps only those of the person or application.

The routes `GET /budgets` and `PUT /budgets/amounts` (#62, 0.4.0) are admin-only, the first also
open to the roles that read (RFC #221, unreleased, see below). The values of
an amount's `source` (`portal`, `default`) and `state` (`saved`, `active`, `not_confirmed`,
`not_applied`) and of an entry's `field` (`caller`, `cost_center`, `model`, `tier`,
`organisation`, empty) are documented enumerations. `GET /audit` and `/audit.csv` return rows of
`kind` `amount` beside the revisions of keys (`kind` `key`) unless `kind=key` asks for revisions
only; a client that reads revisions alone filters by `kind`. `/audit.csv` adds the columns `kind`,
`budget`, `values`, `month`, `amount` and `previous_amount` at the end. `GET /me/usage` gains
`budgets` and `budgets_unavailable`. `GET /me` gains `currency` (RFC #189, 0.4.0), the ISO 4217
code of every amount; amounts stay decimal strings without a currency in every other route. A
dimension of `GET /budgets` carries `alerts` (#177), its channel and thresholds, null for a dimension
that does not alert.

The route `GET /models/overview` (#254, unreleased) is new and open to admins and readers; `GET
/models` stays the list of names a key may hold. The values of a `routing`'s `kind` (`failover`,
`weighted`, `conditional`, `callout`), of `calls` (`seen`, `none`, `unclear`, `unknown`) and of
`last_state` (`priced`, `unsplit`, `unpriced`) are documented enumerations; the texts in `problems`
follow the gateway's conditions and may change in any release, and so may the length of the window,
whose first day `since` names.

`GET /me/usage` gains `person_id_missing` (#200, 0.4.0): true when the sign-in carried no
person id (the claim of `people.idClaim`), with an empty month and no budgets; false otherwise.
The route reads the person's calls and budgets under that id, which is the subject with the default
`people.idClaim: sub`, as before.

The admin routes `GET /budget-requests`, `POST /budget-requests/{id}/decline` and `POST /raises`
and the routes `GET` and `POST /me/budget-requests` (#157, 0.4.0) are new; the last two are
open to every signed-in person for the person's own budgets and keys, a minor change. The values
of a request's `state` (`open`, `granted`, `declined`, `expired`), a raise's `state` (`pending`,
`applied`, `failed`, `unknown`) and a target's `kind` (`budget`, `key`) are documented
enumerations; `POST /raises` takes the optional header `Idempotency-Key`, and the request lists
answer `truncated`. `GET /audit` gains the kinds `request`, `decline` and `raise` with the actions
`budget_requested`, `request_declined` and `budget_raised`, the results `pending`, `failed` and
`unknown` for a raise, the field `message` and the fields `target`, `key`, `request_id` and
`raise_id` of `budget`; a client that reads amounts alone filters by `kind`. `/audit.csv` adds the
columns `request_id`, `raise_id` and `error` at the end, and `actor_role` (#228, unreleased) after
them, empty for budget rows; `GET /audit` and `GET /keys/{name}` show it on revisions. Since #243
(unreleased) budget rows, requests and raises end after `keys.auditRetentionMonths`
([budgets.md](budgets.md#retention)): the routes no longer list them, a request's id answers 404, and
an `Idempotency-Key` of a deleted raise is free again. `GET /gateways` and the `gateways` of
`GET /me/keys` gain `budgets`. A key in `GET /keys`, `GET /keys/{name}` and `GET /me/keys` gains
`credited_month`; its `status`, `used_percent` and `budget_warning`, and the gauge
`keys_budget_warning`, take the month's applied raises off the journal's spend, while
`spend_month` stays the journal's sum. The Teams card of an alert carries its text in a
`RichTextBlock` instead of a `TextBlock`.

With the access log attribute `portal.tier` (#260, RFC #62, unreleased) a person's `budgets` in
`GET /me/usage` and `GET /usage` hold the budget of the tier of their newest call only, where they held
one per tier with use. A budget there gains `carried`, what was used in other tiers this month, left out
without; its `used` and `percent` then go beyond the amount. `GET /audit` and `/audit.csv` gain the kind
`carry_over` with the action `budget_carried_over`, whose `amount` is negative for units taken off the
counter. Without the attribute these answers stay as they were. With or without it, a raise reads a
counter above its amount to the end, so `counter` and the credit of `POST /raises` may exceed the amount. A
journal of an earlier release ignores the attribute.

The ConfigMaps of budgets ([budgets.md](budgets.md#the-configmaps)) are contracts like the key
Secrets: `amounts.yaml`, a list of `descriptor`, `values` and `units`, in
`budget-amounts-<gateway>` and `budget-defaults-<gateway>` keeps its format within a major version and
gains fields only; the rendered `budget-ratelimit-<gateway>` is the rate limit service's format, and
its status annotation is not a contract.

The routes `GET /me/usage` and `GET /me/keys` (RFC #48) were added in 0.3.0 and are the
first besides `GET /me` that a signed-in person who is not an admin may read; every other route
keeps answering such a person 403. Their fields follow the rules above; the parameter `month`
of `/me/usage` accepts the current month and the 12 before it, a range that may grow in a minor
release. Opening another route to people who are not admins is a minor change named in
`CHANGELOG.md`; closing one of these to them needs `/api/v2`.

The roles `reader` and `cost_reader` (RFC #221, ADR-024, unreleased) open the routes that read, those
[ADR-024](decisions/ADR-024-read-only-roles-beside-admin.md) lists for each, to people and bearer
tokens that hold them; nobody does until `oidc.roles` names a value, and every other caller gets the
answers it got before, with another `message` on some 403. `GET /me` gains `roles`, the roles held as a
list of `admin`, `reader` and `cost_reader`, a documented enumeration; `admin` stays. A new role, or
another route for one of these, is a minor change named in `CHANGELOG.md`; closing a route to a role
needs `/api/v2`. No role but admin writes outside `/me`.

The route `GET /me/export`, open to every signed-in person, and the admin routes
`POST /people/search` and `POST /people/export` (#245, RFC #242, unreleased) are new
([personal-data.md](personal-data.md)). The exported document names its version in `format`: 1 gains parts
and fields only, and a part or field that is removed or changes its meaning raises the number, which is a
minor change named in `CHANGELOG.md`. The values of `by`, `requester`, `decided_by` and `who` (`self`, `admin`,
`owner`, `other`, `group`, `portal`, `outside the portal`, `unknown`) are documented enumerations; the
sentences in `notes` and `incomplete` and what is withheld are not a contract. `"complete": true` stays the
last member of a whole document. The size at which an export answers 507 `too_large` may change. What a search finds may
grow in a minor release.

The admin route `POST /erasures`, and `GET /erasures`, which a reader may call too (#256, RFC #242,
unreleased), are new ([personal-data.md](personal-data.md#erase-a-person)). `state` (`open`, `done`, `failed`), `actions`
(`keep`, `replace`), the `code` of `blocked` (`working_key`, `open_request`) and the names in `counts` (`calls`,
`daily_sums`, `budget_tiers` and `carry_overs` (#260), `sessions`, `budget_requests`, `raises`, `budget_actions`,
`alerts`, `person_requests`, `keys`, `key_actions`, `calls_deleted`) and `left`
([what stays](personal-data.md#what-stays)) and `errors` (the codes of `blocked`, `gateway_unavailable`,
`changed_meanwhile`, `internal`) and the `kind` of the preview's `names` (`journal_id`, `sign_in`, `email`) are
documented enumerations. The optional `names` of `POST /people/export` and `POST /erasures` (#261, unreleased) are
spellings, no ids: a request without them works. A minor release may erase more places, refuse in
more cases, and change how often the leader passes.

An erasure changes data that is already there: `erased-` and 32 hex digits take the place of the person's id
in the journal, so in `PrincipalId` and the tag `agentgateway/caller` of the FOCUS views for closed months too. The
word `erased` takes it in key owners and revisions (`owner` of `kind` `subject`, and with `replace` `actor`,
`actor_subject` and `created_by`), and in `requester`, `actor`, `decider` and the values of budget rows, there
with `-` and the row's id where two rows would be the same. Texts then hold `[removed]`. Costs, calls and tokens
per month, cost centre, model, client, gateway and metadata stay equal, but where two ids of the person become one,
the tag `agentgateway/unpriced`, `ChargeDescription` and the `ConsumedQuantity` of uncached input tokens can change
([sums and late records](personal-data.md#sums-and-late-records)). `erased` and the prefix `erased-` are
reserved: no id of a person may be or start with them.

The owner actions `POST /me/keys/{name}/rotate`, `POST /me/keys/{name}/revoke-previous`,
`POST /me/keys/{name}/revoke` and `PATCH /me/keys/{name}` (#96) were added in 0.3.0 and are
open to every signed-in person for the keys that person owns; `GET /me/keys` gained `managed`,
`alerts`, `previous_expires`, `resource_version` and `gateways` with them. A key the person does
not own answers 404 on every one of them; the fields an owner may change are the alert channel
only, and adding one is a minor change named in `CHANGELOG.md`. The revisions these routes write
are those of the admin routes, with the owner as actor. Since RFC #192 (since 0.4.0) a person
owner bound to a sign-in owns the key by subject and issuer only, not by e-mail address, on these
routes and on `GET /me/keys`, whose `owner` shows `subject`, `issuer` and `bound_at`.

The OTLP intake `/v1/logs` follows the OTLP/HTTP specification. The health endpoints and the names
and labels of the metrics are stable within a major version; new metrics are minor changes, such as
the gauge `keys_rotation_due` (label `gateway`) of 0.3.0 and the counter `alerts_deferred_total`
(#177, 0.4.0), and the gauges `person_erasures_open` and `person_erasures_oldest_seconds` and the counter
`journal_write_repeats_total` (#256, unreleased).

The check of sender credentials at the intake (ADR-018) is off by default; without
`journal.intake.auth` an upgrade takes every request as before. Once it is enabled, a request
without a known credential gets 401 and a call of a gateway the credential may not write for is
refused with an OTLP partial success. It added the reason `gateway_mismatch` of
`journal_records_ignored_total` and the metrics `journal_records_gateway_mismatch_observed_total`,
`journal_intake_auth_mode`, `journal_intake_unauthenticated_total`,
`journal_intake_review_errors_total`, `journal_intake_review_fallbacks_total`,
`journal_intake_credential_last_used_timestamp_seconds` and
`journal_intake_token_hashes`, the fields `intake_warning` and `token_reference_warnings` of
`GET /api/v1/gateway`, and the values under `journal.intake.auth` and
`gatewayPolicy.accessLog.tokenSecret`, all minor changes. The layout of the token hash Secret
(one key per gateway, one SHA-256 in lowercase hex per line) is stable within a major version.
With `gatewayPolicy.enabled` the chart also renders ReferenceGrants for its policies' references to
other namespaces; an upgrade adds them and changes no value's meaning, but Helm then creates one in
the rate limit service's namespace when `gatewayPolicy.rateLimit.backendRef.namespace` names another.

### FOCUS export

Each FOCUS version is one view, and the export `/api/v1/focus` serves either, as CSV or Parquet
with the same columns in the same order:

| Version | View | Migrations | Golden files in `internal/focus/testdata/` |
|---|---|---|---|
| FOCUS 1.5 | `focus_v1_5` | 007, 009, 013, 015, 016, 020 | `focus_v1_5.golden`, `export_v1_5.csv.golden` |
| FOCUS 1.4 | `focus_v1_4` | 004, 006, 009, 013, 015, 016 | `focus_v1_4.golden`, `export_v1_4.csv.golden` |

The parameter `version` takes `1.5` or `1.4`; without it the export serves 1.5. Any other value
answers 400 `invalid_request`.

The preview `/api/v1/focus/preview` takes the same parameters and `limit` and returns the first
rows of the same export as JSON objects keyed by the column names of that version, with the
values the CSV carries (JSON columns as objects, empty columns as null, no leading `'` on text).
Its columns and values follow the view version as the export's do; its default and largest
`limit` (10 and 100) may grow in a minor release.

Both views return the same rows in the same order. Stable within a view version:

- `focus_v1_4`: the 33 columns of `export_v1_4.csv.golden`, from `BilledCost` to `Tags`;
  `SkuPriceDetails` with the keys `x_ModelId`, `x_TokenDirection` and `x_TokenCacheAction`,
  which FOCUS 1.4 does not define;
- `focus_v1_5`: the same 33 columns, then `CredentialId`, `PrincipalId` and `RequesterDetails`,
  then `SubAccountId`, `SubAccountName` and `SubAccountType`; `SkuPriceDetails` with the keys
  `ModelId`, `TokenDirection` and `TokenCacheAction`, which FOCUS 1.5 defines; `PrincipalId` as
  `<caller_kind>:<caller>`; `RequesterDetails` as one entry `Principal` with `Type` (`User`,
  `Service Account`, `API Key` or `Agent`) and, for keys and agents, `Name`; `CredentialId` null;
  `SubAccountId` the gateway's name, `SubAccountName` its display name from the portal's
  configuration (its name for a query that does not set the session setting
  `agentgateway_portal.gateway_display_names`, a JSON object of gateway names to display names)
  and `SubAccountType` `Gateway`;
- in both, `Tags` with the keys `agentgateway/caller`, `agentgateway/caller_kind`,
  `agentgateway/client`, `agentgateway/cost_center`, `agentgateway/gateway` and
  `agentgateway/unpriced`; `agentgateway/gateway` is the gateway's name, `default` for the
  portal's own cluster, on every row; `agentgateway/unpriced` is `true` on every row of a daily
  sum with at least one call without a price, and absent otherwise; since 0.3.0 also
  `agentgateway/<name>` for each pair of the metadata of a key's daily sum (migration 015), absent
  for calls without metadata. Since 0.3.0 the daily sums are kept per set of metadata
  (migration 016): calls of one day with different metadata give separate rows, which differ in
  these tags only. The names `caller`, `caller_kind`, `client`, `cost_center`,
  `gateway` and `unpriced` are refused in `keys.metadataNames`, so a metadata tag never replaces
  one of the portal's own; a new tag of the portal's own in a later release is a breaking change
  for installations whose allow list holds that name and is named in `CHANGELOG.md`.

Within a view version the column names, their order and types and the meaning of each value stay
as fixed by its golden files; a fix that changes a value for a correct reading of that FOCUS
version is a patch and is named in `CHANGELOG.md`. Support for a newer FOCUS version comes as a
new view in a minor release, offered by the export beside the older ones; an older view stays
until the next major release.

Migration 020 completed `focus_v1_5` with the three sub account columns before 1.0.0, by owner
decision of 2026-12-17, as a pre-1.0 breaking change named under `Changed` in `CHANGELOG.md`: the
columns before them keep their positions, and a consumer that reads the CSV by column position
takes the three new columns at the end into account or reads columns by their header. `focus_v1_4`
is unchanged.

Known deviation from FOCUS: `BilledCost` is an estimate from the gateway's price catalog, while FOCUS
defines it as the invoiced cost ([gateway.md](gateway.md#estimates-not-the-invoice)).

Known deviation from FOCUS: `SubAccountName` is the display name in the portal's configuration at
the time of the export, as `BillingAccountName` and the provider names are. A changed display name
therefore shows in the rows of past months too, while FOCUS StringHandling asks that records of a
period before a change keep the earlier value. When past months must keep the earlier display
name, set up the gateway under the new display name as a new gateway, with a `name` of its own.

### Monthly sums

The view `usage_monthly` (migration 010) is the journal summed per calendar month in UTC, caller
kind, caller, cost centre, model, upstream model and client, for dashboards and reports that do not
need the FOCUS columns; the Superset dashboard reads it ([superset.md](superset.md)). Stable within a
major version:

- the columns `month` (`date`, the first day of the month), `caller_kind`, `caller`, `cost_center`
  (empty when the calls had none), `model`, `real_model`, `client` (`text`), `calls`,
  `unpriced_calls`, `input_tokens`, `output_tokens`, `cache_read_tokens`, `cache_write_tokens`
  (`bigint`), `cost`, `cost_input`, `cost_output`, `cost_cache_read`, `cost_cache_write`
  (`numeric`, in the currency of the gateway's prices), `gateway` (`text`, migration 012) and
  `tags` (`jsonb`, the key's metadata as an object of names to values, `{}` without any;
  migration 016, since 0.3.0), one row per distinct combination of the first seven, `gateway` and
  `tags`;
- the meaning of each: the exact sums of the journal's daily sums of that month, so `cost` per
  month, caller and model equals the sum of `BilledCost` of the FOCUS views over the same rows,
  and `input_tokens + output_tokens` the sum of `ConsumedQuantity` wherever the input tokens include
  the cache tokens, as agentgateway logs them; `cost_input` and the other parts are 0 for calls
  without a cost per direction, whose cost is in `cost` alone. A row reflects every call once the
  journal's write of it has committed.

New columns come at the end, in a minor release. Renaming or removing a column or changing its type
or meaning is a major change.

### Journal schema and migrations

- Migrations only go forward. A released migration is never edited: a fix is a new migration.
  `TestMigrations_platformCompatible` pins the SHA-256 of 001 and 002, which stay byte-identical
  with those of the platform the journal was ported from, so that its database carries over.
- All migrations share one numbering under the app `journal` in `schema_migration`, the FOCUS
  views included: 004 creates `focus_v1_4`, 006 the shared view `focus_token_charge` and
  `focus_v1_4` again on top of it, 007 `focus_v1_5`, 008 the columns `journal_event.unpriced`
  and `journal_daily.unpriced_requests`, 009 `focus_token_charge` again with the tag
  `agentgateway/unpriced`, 010 the table `journal_monthly`, kept equal to the daily sums summed per
  month by triggers on `journal_daily`, and the view `usage_monthly` on it, 011 the column
  `journal_event.duration_ms` and the indexes of the call log on `journal_event`, 012 the column
  `gateway` in `journal_event` (with an index for the call log), `journal_daily`, `journal_monthly`
  (in the keys of the last two) and `usage_monthly`, 013 `focus_token_charge` again with the tag
  `agentgateway/gateway`, 014 the columns `journal_event.tags` (with a GIN index for the call log)
  and `journal_daily.tags` and `tags_at`, outside the keys, 015 the function `focus_key_tags` and
  `focus_token_charge` again with the tags `agentgateway/<name>` of key metadata, 016 a new column
  `tags` (`{}` without metadata) in the keys of `journal_daily` and `journal_monthly` and as the last
  column of `usage_monthly`, dropping `journal_daily.tags_at` and the column `tags` of 014, and
  `focus_token_charge` again on the new column, in the same transaction, 017 the table `alert` of
  the sent and failed alerts ([alerts.md](alerts.md#storage)), 018 the index
  `journal_daily_focus_period` on the start of the charge period as the FOCUS views compute it,
  for the range of the FOCUS export and its preview, 019 the columns `journal_event.caller_name`
  and `last_call_at` and `caller_name` in `journal_daily` and `journal_monthly`, outside their keys,
  the triggers of `journal_monthly` again to keep the last two, and the last call of each monthly
  sum from the single calls kept at the upgrade. A release before it writes neither column; its
  sums keep the time and name they had, and the triggers keep the monthly sums exact. 020 replaces
  `focus_v1_5` with the columns `SubAccountId`, `SubAccountName` and `SubAccountType` after
  `RequesterDetails`. 021 (0.4.0) the table `budget_audit` of the changes of budget amounts,
  append-only by trigger ([budgets.md](budgets.md)). 022 (0.4.0) the tables `budget_request`
  and `budget_raise` of requests for more budget and raises at the counter, and in `budget_audit`
  the kinds `request`, `decline` and `raise` and the columns `target_kind`, `request_id`,
  `raise_id`, `result` (`done` by default) and `error`
  ([budgets.md](budgets.md#requests-and-raises)). 023 (unreleased, #243) replaces the trigger's
  function of `budget_audit`, so that the retention can delete rows older than the time it names for
  its transaction in the setting `agentgateway_portal.audit_retention_before`; every other change
  stays refused. A release before it writes the tables as before and deletes nothing. 024
  (unreleased, #245) the table `person_request` of the exports of people's data by admins
  ([personal-data.md](personal-data.md#answer-a-request)), which no release before it reads or writes. 025 (unreleased, #256)
  adds the columns of an erasure to it (`erased_id`, `actions`, `own`, `ids`, `counts`, `remaining`, `errors`, `passes` and
  the times) and replaces the trigger's function of `budget_audit` again, so that a transaction with the
  setting `agentgateway_portal.erasure` can change `actor`, `actor_subject`, `budget_values` and `reason`,
  nothing else. 026 (unreleased, #260) the column `journal_event.tier`, the tables `journal_tier` of the budget tiers seen
  this month and `budget_carry_over` of what was carried over between them, and in `budget_audit` the
  kind `carry_over`, for which `units` may be negative ([budgets.md](budgets.md#a-change-of-tier)). A
  release before it records calls without their tier.
- A binary refuses to start on a database whose schema is newer than its own migrations
  ("schema is at version N, newer than the M migrations of this binary"). A downgrade across a
  release that added a migration therefore needs the database restored from before the upgrade.
  `CHANGELOG.md` names every release that adds a migration.
- The sessions have migrations of their own, numbered under the app `auth` in
  `schema_migration` (`internal/auth/migrations`): 001 creates `auth_session`, 002 adds `email`,
  003 the person's groups (`groups`, `text[]`, empty by default), 004 the issuer of the sign-in
  (`issuer`, empty by default; RFC #192), 005 (0.4.0) the person id of the sign-in
  (`person_id`, empty by default; #200), 006 (unreleased) the roles beside admin (`roles`, `text[]`,
  empty by default; RFC #221), of which a name the binary does not know is ignored. They follow the
  same rules: a binary refuses a newer
  session schema, and a session written by the previous release during a rolling upgrade has no
  groups, no roles, and no issuer, so it binds no key owner, until the person signs in again. A session
  stands for its subject and stores no person id while `people.idClaim` is `sub`; after a change to
  another claim My usage says the id is missing until the person signs in again.
- A migration must keep the previous release working while a rolling upgrade runs both: add
  columns and tables, do not drop or rename them in the same release that stops using them.
  Migrations 012 and 016 are exceptions, named in `CHANGELOG.md`: they add `gateway` and `tags` to
  the primary keys of `journal_daily` and `journal_monthly`, and the previous release's journal
  write names the old key, so its pods answer the OTLP intake with 503 until they are replaced.

### Helm values

Every key of the chart's `values.yaml` keeps its meaning within a major version. A key to be
removed or renamed is first deprecated: the release that deprecates it still honours it and says so
in `CHANGELOG.md` under `Deprecated`, and the key is removed no earlier than the next major
release. A new key has a default that keeps the previous behaviour: `keys.rotationIntervalDays`
(0.3.0) only offers intervals, by default those of 30, 90 and 180 days within `keys.maxLifetime`,
and no key has one until an admin chooses it. `alerts` (0.3.0) defines no channel by default, so no
alert is sent until channels are defined and a key chooses one or `alerts.adminChannel` names one.
The channel type `email` and its `host`, `port`, `from`, `to`, `tls`, `username` and `password`
keys of `alerts.channels` were added in 0.3.0.
`gatewayPolicy.accessLog.callerNameClaim` (0.3.0) adds the attribute `portal.caller_name` to the
chart's access log policy, `preferred_username` by default; a journal of an earlier release ignores
it, and an empty value leaves it out.
`gatewayPolicy.accessLog.attributes` (#207, 0.4.0) may no longer hold an attribute the chart's
access log policy adds itself ([gateway.md](gateway.md#export)): values that do fail `helm upgrade`
until the entry is removed.
`database.migrationTimeout` (0.3.0, `DATABASE_MIGRATION_TIMEOUT`) bounds the migrations at start,
one hour by default; before, they shared the one-minute start timeout, so every upgrade that
finished then finishes now.

`currency` replaced `focus.billingCurrency`, and `keys.unitsPerCurrencyUnit` replaced
`keys.unitsPerEuro`, before 1.0.0 without deprecation (RFC #189, ADR-020), as a pre-1.0 breaking
change named under `Changed` in `CHANGELOG.md`: the chart's schema refuses the old keys, so values
that still set them fail `helm upgrade` until they are renamed. `currency` defaults to `USD`, where
the export's `BillingCurrency` was `EUR` by default; an installation whose price catalogs are in
euro sets `currency: EUR`.

`budgets`, `gateways[].budgets`, `networkPolicy.egress.rateLimit` and
`gatewayPolicy.rateLimit.organisationBudget` (0.4.0) control nothing by default: `budgets.enabled`
and `organisationBudget.enabled` are false. `budgets.alerts` (#177, 0.4.0) is empty by default;
an installation with budgets and `alerts.adminChannel` then gets the alerts of the organisation's,
cost centres' and models' budgets there at `alerts.budgetThresholds`.

`oidc.groupsClaim` (0.3.0) defaults to `groups`; it only adds keys of a person's groups to the
page My usage and changes nothing an admin sees.

`people.idClaim` (#200, 0.4.0, `OIDC_PERSON_CLAIM`) defaults to `sub`, which keeps the
previous behaviour: the chart's access log policy adds nothing and the journal records `jwt.sub`.
Another value makes the policy add the access log attribute `portal.person`
([gateway.md](gateway.md#person-attribute)), which the journal reads before `jwt.sub` for people
and applications; a journal of an earlier release ignores it. The journal's rows from before a
change keep the old id.

`oidc.emailVerifiedClaim` (default `email_verified`) and `oidc.trustUnverifiedEmail` (default
`false`) are new since 0.4.0. Before, the portal took the `email` claim unless `email_verified` was
the boolean `false`; now it takes it only when the verification claim is `true` or `"true"`, or,
with `oidc.trustUnverifiedEmail`, missing. An installation whose provider sends no verification
claim (Entra ID, AD FS) sets one of the two, or its people are known by subject and issuer only and
no longer match key owners of the kind `person`. Stored owners do not change.

`oidc.roles` (RFC #221, unreleased; `OIDC_READER_VALUE`, `OIDC_READER_CLAIM`, `OIDC_COST_READER_VALUE`,
`OIDC_COST_READER_CLAIM`) gives nobody a role by default: each `value` is empty. `oidc.adminClaim` and
`oidc.adminValue` keep their meaning; a role's empty `claim` takes `oidc.adminClaim`.

### Configuration

Environment variables and flags of the binary follow the rules of the Helm values.
`CURRENCY` and `BUDGET_UNITS_PER_CURRENCY_UNIT` replaced `FOCUS_BILLING_CURRENCY` and
`BUDGET_UNITS_PER_EURO` with the Helm values above; the binary refuses to start while either old
variable is set and names the new one, so an installation without the chart does not switch to
`USD` unnoticed.

## Not covered

- The look and the wording of the UI, log messages and error message texts.
- Go packages: everything is under `internal/`; there is no Go API.
- The example CronJob in `focus-export/`, its scripts and its files' layout
  ([focus-export.md](focus-export.md)). `CHANGELOG.md` names its changes.
- Behaviour that is a bug. A fix may change it; `CHANGELOG.md` says when a fix changes something
  an installation could rely on.
- Versions of dependencies outside [supported-versions.md](supported-versions.md).
