# Changelog

All notable changes to Portal for agentgateway are documented in this file. The format follows
[Keep a Changelog 1.1.0](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html) as described in
[docs/compatibility.md](docs/compatibility.md).

A release is made from a section `## [<version>] - <date>`: rename `Unreleased` to the version
before running the release workflow, which takes the release notes from that section and fails
without it.

## [Unreleased]

## [0.5.0] - 2026-12-23

Roles that only read, the export and the erasure of a person's data, one budget a month when a
person's tier changes, the page Models, and a nightly upload of the FOCUS export. Read "Upgrading from
0.4.1" before upgrading: the upgrade ends old rows of the budget audit log, and a downgrade needs the
database from before it. The image is `ghcr.io/mahauber/agentgateway-portal:0.5.0`, the chart
`oci://ghcr.io/mahauber/charts/agentgateway-portal` version 0.5.0.

### Upgrading from 0.4.1

- Back up the database before the upgrade ([docs/scale.md](docs/scale.md#backup)). Session migration
  006 and journal migrations 023 to 026 are new, and a binary refuses a schema newer than its own: a
  downgrade to 0.4.1 needs the database restored from that backup, also where no role is configured.
- **Retention**: the first run after the upgrade deletes budget audit rows, budget requests and raises
  older than `keys.auditRetentionMonths` (13 months by default), and removes the people from the last
  revisions of keys without a Secret that are older than that. Raise the setting before the upgrade to
  keep them longer.
- **Tiers per person**: for one budget a month across tiers, add `portal.tier` to the access log of the
  listener with the budgets and let refused calls through its filter
  ([docs/gateway.md](docs/gateway.md#tier-attribute)), best at the start of a month. Without it, a
  change of tier gives a fresh budget as before.
- **Raises** can credit more than a budget's amount: all that its counter stands above zero.
- **FOCUS as Parquet** is compressed with Snappy; a tool that reads it needs Snappy support.
- Search and export of a person's data need a database with the encoding UTF8
  ([docs/personal-data.md](docs/personal-data.md)).
- The roles reader and cost reader are off until `oidc.roles` names their values, and people get a role
  at their next sign-in ([docs/install.md](docs/install.md#roles)).

### Added

- The roles reader and cost reader, which only read (#225, step 2 of RFC #221, ADR-024,
  [docs/install.md](docs/install.md#roles)). `oidc.roles.reader` and `oidc.roles.costReader` name the
  `value`, and optionally the `claim`, that gives the role. A reader reads every route an admin
  reads: keys with their owners, single calls, usage by name, budgets and requests, the audit log,
  alerts and costs. A cost reader reads `/gateways`, `/costs/summary`, `/focus`, `/focus/preview` and
  `/budgets`. Both hold for sessions and for the bearer tokens of tools, so a job that fetches the
  FOCUS export no longer needs the admin role. Neither writes anything. Without a value, the default,
  nobody holds a role and every route answers as before. People get a role at their next sign-in.
- The UI for these roles (#227, step 3 of RFC #221). A reader sees every page, a cost reader Budgets
  without the requests, Cost data and My usage; neither sees a button that changes something, but on
  My usage for their own keys and budgets. For a cost reader Cost data offers no cost centres to
  choose from and no filters by key metadata, because both come from the key list. The header names
  every role a person holds.
- `GET /api/v1/me` answers `roles`, the roles the person holds, and the log line `signed in` names
  them.
- The audit log records whether a person changed a key as admin or as its owner on My usage (#228,
  step 4 of RFC #221): `actor_role` (`admin` or `owner`) in a key's revisions, in `GET /audit` and
  `GET /keys/{name}`, and as the last column of `/audit.csv`. The audit log and the key page show
  "as owner" beside the name. An admin who acts on My usage is recorded as owner. Revisions from
  before and those of the background loop have no role.
- An example CronJob that uploads the FOCUS export to Amazon S3, other S3 storage, Google Cloud
  Storage or Azure Blob Storage every night (#98, RFC #239, ADR-025,
  [docs/focus-export.md](docs/focus-export.md)), in the folder
  [`focus-export/`](https://github.com/mahauber/agentgateway-portal/tree/main/focus-export): one
  Parquet or CSV file per month with a manifest, the running and the previous month replaced by each
  run. It runs beside the portal with a token of the cost reader; the portal and the chart stay as
  they are.
- Answers to "what do you hold about me" (#245, RFC #242, step 2,
  [docs/personal-data.md](docs/personal-data.md)). Every signed-in person downloads their own data on
  My usage (`GET /api/v1/me/export`), also with a bearer token. An admin searches for a person's ids
  (`POST /api/v1/people/search`) and exports the ids they confirm (`POST /api/v1/people/export`), which is
  recorded with who, when and why. Both give one JSON file with the person's calls, sums, sessions, keys,
  actions, budget requests and alerts from every gateway; other people appear by role only. A file holds up
  to about half a million calls. Exports take up to about 110 MiB of a pod's memory, and for a moment twice
  that; `GOMEMLIMIT` keeps it within the pod's limit. They need a database with the encoding UTF8. The new page also lists
  what the portal stores about people and for how long.
- The page Models under Access, for admins and readers (#254): every model on the gateway's listener
  with its provider, upstream name and status, what a virtual model fails over to or how it chooses
  otherwise, and the price per 1 million tokens and direction that calls were charged at last, with
  the day. Models without a price and without calls say so. The page is read-only and stores nothing:
  models and prices stay in Git, and the prices are read from the last 28 days of the journal
  ([docs/gateway.md](docs/gateway.md#prices-on-the-page-models)). The new route is
  `GET /api/v1/models/overview`; there is no migration and no new permission in the cluster.
- An admin erases a person (#256, RFC #242, step 3,
  [docs/personal-data.md](docs/personal-data.md#erase-a-person)): `POST /api/v1/erasures` with the ids they
  confirmed, first with `preview` to see what would change and what stays. The leader puts a random id
  (`erased-…`) in the person's place in the calls and sums and the word `erased` in the budgets, keys and
  revisions of every gateway, repeats that every hour for 24 hours, and at the end deletes the single calls and
  the ids. Costs, calls and tokens stay equal, but `PrincipalId` and the tag `agentgateway/caller` of the FOCUS
  export change in closed months too, where several ids become one also the tag `agentgateway/unpriced` and the
  quantity of uncached input tokens can, and a record sent again after the end counts twice
  ([docs/personal-data.md](docs/personal-data.md#sums-and-late-records)). It is refused while the person owns a
  working key or has an open budget request, and for ids that match nothing. What the person did as an
  admin stays in the audit log unless `actions` is `replace`, which nobody can ask for themselves. This cannot
  be undone, and a restored backup brings the person back. `GET /api/v1/erasures`, also for readers, and the gauges `person_erasures_open` and
  `person_erasures_oldest_seconds` show the progress.
- The page Personal data under Governance (#261, RFC #242, step 4,
  [ADR-026](docs/decisions/ADR-026-export-and-erasure-of-a-person.md)). An admin finds a person, ticks the ids that are
  theirs, downloads the data or erases the person after a preview that shows each id with the names recorded
  for it, what changes, what stays and why. Readers see the list of erasures only. An admin can confirm other
  spellings of the name (`names` in the export and the erasure), so that an owner recorded as "Berg, Anna" counts as
  the person. An export now treats an e-mail address that stands with another owner's name as doubtful and
  leaves out what only that address leads to, as an erasure does. The reason of either may not hold a name
  recorded for the ids. An e-mail address with an apostrophe, such as `o'brien@example.org`, is recognised whole in
  texts, there and by the retention of the audit log. An erased person shows as "Erased person".
- A person has one budget a month, also when their tier changes (#260, RFC #62,
  [docs/budgets.md](docs/budgets.md#a-change-of-tier)): what they used in one tier is carried over to the
  counter of the next, up or down and back again, some seconds after the first call there. Whoever has
  used more than a smaller tier allows gets 429 from then on. Usage and My usage show the new tier's
  budget alone, with what came from another tier, and the audit log lists each carry-over (kind
  `carry_over`, by `portal`). It needs the attribute `portal.tier` in the access log of the listener with
  the budgets and a filter that lets refused calls through
  ([docs/gateway.md](docs/gateway.md#tier-attribute)), best added at the start of a month; without the
  attribute everything stays as it was. The export of a person holds the tiers and carry-overs, and an
  erasure removes them.

### Changed

- A page a person may not open is titled "No access" instead of "Admins only", and Cost data says that
  a tool's token needs the cost reader, reader or admin role (#227).
- The sidebar's link "Documentation" opens the
  [documentation site](https://mahauber.github.io/agentgateway-portal/) instead of the README on
  GitHub (#238).
- The Parquet FOCUS export is compressed with Snappy (#236): a sample of 200,000 rows takes 20 MiB
  instead of 152 MiB, in about the same time and memory ([docs/scale.md](docs/scale.md)). Columns,
  types and values stay the same, and the CSV export is unchanged; a tool that reads Parquet needs
  Snappy support.
- `keys.auditRetentionMonths` (`AUDIT_RETENTION_MONTHS`, default 13) now also ends the rows of the
  budget audit log, budget requests and raises, which were kept for good (#243, RFC #242, step 1).
  Everything of the current month stays, and so does the newest row of each amount in force
  ([docs/budgets.md](docs/budgets.md#retention)). To keep them longer, raise the setting before the
  upgrade: what is deleted is only in the backup.
- The last revisions of a key without a Secret, which stay so that its name is not used again, lose
  the people in them after the same time (#243, RFC #242): the actor, owners that are people, the
  sign-ins, and e-mail addresses in reason, message and purpose. The audit log and the key page show
  "name removed", the API and the CSV an empty `actor`. A key that still has a Secret keeps its
  names. This cannot be undone, and it applies to old revisions at the first run after the upgrade
  ([docs/compatibility.md](docs/compatibility.md#revision-configmaps)).
- A raise of a budget whose counter stands above its amount can credit all of the use (#260). Until now
  it credited the amount at most, so the use beyond it stayed on the counter.
- The documentation says that the costs, `BilledCost` of the FOCUS export included, are estimates from
  the gateway's price catalog and not the provider's invoice, and that a report with both counts the
  same calls twice (#253, [docs/gateway.md](docs/gateway.md#estimates-not-the-invoice)).

### Fixed

- The key list fits a window 1440 pixels wide again (#238): the line that says when an owner was bound to a
  sign-in, and long owner names, wrap instead of widening the table beyond its card. A long owner
  name now shows in full instead of being cut off.
- A retention in months no longer deletes up to three days too early on the last days of some months
  (#252). On 31 March 2027 the default of 13 months reached back to 3 March 2026 only, now to
  28 February 2026. This concerns the daily sums (`journal.dailyRetentionMonths`), and with them the
  cost data and the FOCUS export, key revisions, budget rows (`keys.auditRetentionMonths`) and the
  alert history (`alerts.retentionMonths`).
- Two journal writes with calls of several days could end in a deadlock, and one of them answered 503 (#256).
  The portal now repeats such a write itself, up to four times, and counts that in
  `journal_write_repeats_total`.

## [0.4.1] - 2026-12-23

The page Budgets now opens by its address: in 0.4.0 a reload, a bookmark or the link of a budget
alert got 404. There is no migration and no change of the values, so an upgrade from 0.4.0 and a
downgrade to it need no further step. The image is `ghcr.io/mahauber/agentgateway-portal:0.4.1`, the
chart `oci://ghcr.io/mahauber/charts/agentgateway-portal` version 0.4.1. From 0.3.0 read
"Upgrading from 0.3.0" below first.

### Changed

- One table in the server decides who may call a route under `/api/v1`, and a route it does not name
  is for admins only (#223, step 1 of RFC #221). Who may call what stays the same but for one
  case: a bearer token with neither `sub` nor the claim of `oidc.nameClaim` gets 401 on `/focus`,
  `/costs/summary`, `/calls` and `/usage` too, as it did on every other route. The `message` of most
  401 and 403 answers is worded alike now, their `code` is unchanged.

### Fixed

- The page Budgets answers its address `/budgets`. In 0.4.0 a reload, a bookmark, a link in a budget
  alert and a sign-in that returns there got 404; only the sidebar opened it.
- The page Budgets says that budgets are not set up for a gateway without budget policies, instead
  of two errors.
- `HEAD` on `/api/v1/alerts`, `/api/v1/budgets` and `/api/v1/budget-requests` answers an admin as
  `GET` does, instead of 403 `csrf` without the header `X-Portal-Request`.
- `http_requests_total` and `http_request_duration_seconds` count a signed-in API request whose
  handler panicked under its route instead of `/api/`.

## [0.4.0] - 2026-12-22

Budgets beyond keys for tiers per person, cost centres, models and the organisation, requests for
more budget, a check of who sends to the OTLP intake, person owners bound to their sign-in, one
currency for the whole installation, and one claim that names a person at the gateway and the
portal. Read "Upgrading from 0.3.0" before upgrading: several changes need a look at your values,
and a downgrade needs the database from before the upgrade. The image is
`ghcr.io/mahauber/agentgateway-portal:0.4.0`, the chart
`oci://ghcr.io/mahauber/charts/agentgateway-portal` version 0.4.0.

### Upgrading from 0.3.0

- Back up the database before the upgrade ([docs/scale.md](docs/scale.md#backup)). The migrations
  020 (FOCUS views), 021 and 022 (tables for budgets) and the session migrations 004 and 005 are
  new, and a binary refuses a schema newer than its own: a downgrade to 0.3.0 needs the database
  restored from that backup.
- **Currency**: rename `focus.billingCurrency` to `currency` and `keys.unitsPerEuro` to
  `keys.unitsPerCurrencyUnit`; the chart refuses the old keys. The default is now `USD`: set
  `currency: EUR` if your price catalogs are in EUR.
- **E-mail addresses** count only when the token says they are verified. With Entra ID or AD FS set
  `oidc.emailVerifiedClaim` or `oidc.trustUnverifiedEmail` as described under Changed, or people no
  longer match their keys.
- **Group owners** match the groups claim exactly. Check the group owners of your keys, with
  Keycloak's full group path the leading `/`.
- **Access log attributes**: remove `portal.gateway`, `portal.caller_name` and the `portal.tags.`
  attributes of `keys.metadataNames` from `gatewayPolicy.accessLog.attributes`; the chart adds them
  itself and now refuses a second one.
- With Entra ID and app registrations of their own for gateway and portal, set `people.idClaim: oid`,
  or My usage stays empty as in 0.3.0. Calls recorded before stay under the old id
  ([docs/gateway.md](docs/gateway.md#person-attribute)).
- The page Mine is now `/my-usage`; `/mine` answers 404.
- With Superset, run `superset/focus-reader.sql` again with `--set currency=<currency>` and import
  the assets again ([docs/superset.md](docs/superset.md)).
- Budgets beyond keys and the check of the OTLP intake's senders are off until you configure them
  ([docs/budgets.md](docs/budgets.md), [docs/gateway.md](docs/gateway.md)).

### Added

- Budgets beyond keys (RFC #62, ADR-016, docs/budgets.md): the portal reads the budget descriptors
  of the AgentgatewayPolicies `budgets.policies` names, admins set the monthly amounts of tiers per
  person, cost centres, models and the organisation on the new page Budgets under Access, and
  `budgets.defaults` sets amounts from Git, which an amount set in the portal overrides. The leader
  renders them into the rate limit service's ConfigMap `budget-ratelimit-<gateway>`, which the
  service reloads without a restart, sets back any change of it, and confirms each amount by asking
  every replica with `hits_addend` 0; the page shows it as saved, active or not confirmed. The
  amounts live in the ConfigMap `budget-amounts-<gateway>`; a valid hand edit is taken over and
  audited, an invalid one keeps the last configuration. Off by default (`budgets.enabled`); the
  rate limit service needs the setup of docs/budgets.md, and the portal egress to its gRPC port
  (`networkPolicy.egress.rateLimit`).
- Usage shows the budgets of the current month of the people, applications, cost centres and
  models of a page, asked in one request, of an opened person, application or cost centre, and the
  organisation budget; My usage shows the person's own budgets. Amount, use and
  the person's tier come from the rate limit service, asked without counting; when it does not
  answer, the pages show the journal's costs and that the budget is not available right now.
- The audit log lists the changes of budget amounts with actor, reason, old and new amount beside
  the revisions of keys, and filters by kind; `/audit.csv` adds the columns `kind`, `budget`,
  `values`, `month`, `amount` and `previous_amount`.
- An optional organisation-wide budget, an emergency cap on every call through the key policy
  (`gatewayPolicy.rateLimit.organisationBudget`).
- Alerts for the budgets of the organisation, cost centres and models (#177, ADR-021,
  docs/alerts.md): the rules `organisation_budget`, `cost_center_budget` and `model_budget` fire
  once per threshold and month when a counter's use, as the rate limit service counts it, reaches a
  share of its amount, also for every cost centre or model with calls under an "every other" amount.
  They go to `alerts.adminChannel` at `alerts.budgetThresholds`, or to the channel and thresholds
  `budgets.alerts` names per budget; `thresholds: []` turns a budget's alerts off. The page Budgets
  shows where each budget's alerts go, the alerts page lists them, and the webhook body gains
  `budget`, `value`, `amount`, `used` and `currency`. Tiers per person do not alert, and budgets
  are left alone in the first two minutes of a month. An evaluation now sends the alerts of keys and
  lost prices first, at most 100 alerts and within 50 seconds; the rest waits for the next minute and
  counts in the new counter `alerts_deferred_total`.
- Budget requests and raises (#157, ADR-022, docs/budgets.md): a person asks for more on My usage
  for an own budget of the month or an own key, with an amount and a reason, and sees the answer
  there; the admin channel gets the new alert rule `budget_request`, sent before the alerts of
  shared budgets, and the alerts page lists it with the request's id (`request_id`). Admins grant a request on the
  page Budgets, in full or less with a reason, or decline it with a reason, and credit any budget
  of an opened person, application or cost centre on Usage or a key on its page. A raise lowers the
  month's counter at the rate limit service as negative hits (`is_negative_hits`), capped by what the
  counter stands at, so it never goes below zero, and ends with the month. Requests, declines and
  raises are in the audit log (`kind` `request`, `decline`, `raise`); `/audit.csv` adds the columns
  `request_id`, `raise_id` and `error`. The rate limit service must keep its local cache off
  (`LOCAL_CACHE_SIZE_IN_BYTES` 0, the default). A credit whose answer did not come is recorded as
  `unknown` and keeps counting against the cap; the leader marks a raise left pending as unknown;
  `POST /api/v1/raises` takes an `Idempotency-Key`, which the Credit dialog sends. A key's status,
  used share, budget warning and `keys_budget_warning` take the month's raises off the journal's
  spend, which the key pages show beside it as credited.
- Usage shows an opened person or application the budget of the cost centre of their newest call,
  marked as shared, and marks used-up budgets as blocking calls, so an admin sees which budget
  answers 429 (#209). Credit is offered there and on the budgets of the organisation and of models.
  `GET /api/v1/usage` gains `shared_budgets`; My usage stays as it is.
- Teams alerts carry their text in a `RichTextBlock`, so Markdown in a key name or a reason shows
  as written.
- Migration 022 is new, the tables `budget_request` and `budget_raise` and new columns of
  `budget_audit`: a downgrade to 0.3.0 needs the database from before the upgrade.
- Migration 021 is new, the table `budget_audit`: a downgrade to 0.3.0 needs the database from
  before the upgrade.
- `GET /api/v1/me` answers `currency`, and the UI formats every amount in it with the currency's
  symbol and fraction digits ("$12.50", "€12.50", "¥1,250"): the budget field is labelled
  "Monthly budget (USD)", calls without a price are "recorded at $0", and a budget may be typed with
  the currency's symbol or code in front (RFC #189).
- Alert texts carry the ISO code of `currency` after each amount ("8.00 USD of 10.00 USD",
  "recorded at 0 USD") instead of a euro sign, and the signed webhook body of the rule `budget`
  gains `currency` next to `spend` and `monthly_budget` (RFC #189).
- Key owners of the kind `person` are bound to the subject and issuer of their sign-in (RFC #192,
  ADR-019): once a person with the owner's e-mail address has signed in, the leader binds the key
  to that sign-in within a minute, and from then on the owner matches by subject and issuer only,
  so an address that moves to someone else no longer carries the key. Only sessions that began
  after the owner's last change (an unbinding or an admin's edit of the owner) count. When several
  people are signed in with the address, nothing is bound, nobody matches the owner by e-mail
  address any more (the key leaves My usage, only admins act on it), and the key list's attention
  box shows the owner as ambiguous until an admin edits it. The key list and the key page show
  whether an owner is bound; admins unbind it on the key page
  (`POST /api/v1/keys/{name}/owner/unbind`). The owner object gains the read-only fields `subject`,
  `issuer`, `bound_at` and `ambiguous_since`, keys gain `owner_ambiguous`, and the revisions
  `owner_bound`, `owner_unbound` and `owner_ambiguous` are new. With `oidc.trustUnverifiedEmail`
  nothing is bound. Session migration 004 is new and records each session's issuer; sessions from
  before it bind nothing until their person signs in again, and a downgrade to 0.3.0 needs the
  database from before the upgrade.
- A documentation site at <https://mahauber.github.io/agentgateway-portal/>, built from the
  Markdown of the repository with search, navigation by task and a light and dark theme (#178).
- The UI and API listener sends a `Permissions-Policy` header that turns off browser features the
  UI does not use, such as camera, microphone, geolocation, payment and USB.
- The OTLP intake can check who sends (#114, ADR-018), off by default: each gateway sends a bearer
  token of its own, whose SHA-256 the portal reads from a Secret without a restart
  (`journal.intake.auth.tokenHashesSecret`, `gatewayPolicy.accessLog.tokenSecret`), and an
  OpenTelemetry Collector its projected ServiceAccount token, checked with a TokenReview
  (`journal.intake.auth.collectors`). With `journal.intake.auth.enabled` a request without a
  known credential gets 401 and a call of a gateway the credential may not write for is refused
  alone and counted as `gateway_mismatch`; without it both are only counted. `hack/otlp-token.ts` issues, rotates and retires the tokens
  without losing records; `hack/remote-gateway.sh --token-review` lets the portal check Collectors
  in another cluster. Enforcing needs `AGW_BACKEND_REF_GRANT_MODE=route-and-policy` on the
  agentgateway controller of every gateway that sends a token (docs/gateway.md). While the check is not enforced and more than one gateway is configured, the
  gateway check and the log at start warn; the gateway check also names AgentgatewayPolicies of
  other namespaces that reference the backend carrying a gateway's token.
- With `gatewayPolicy.enabled` the chart renders a ReferenceGrant for every reference of its
  policies to another namespace: the access log to the portal's OTLP Service while
  `gatewayPolicy.accessLog.tokenSecret` is empty and the keys namespace is not the release
  namespace, and the rate limit Service when `gatewayPolicy.rateLimit.backendRef.namespace` names
  another namespace. The policies then also work when the agentgateway controller runs with
  `AGW_BACKEND_REF_GRANT_MODE=route-and-policy`; Helm needs to be allowed to create
  ReferenceGrants in that rate limit namespace.
- One claim names a person at the gateway and the portal (#200, ADR-023, docs/gateway.md): with
  `people.idClaim` (`OIDC_PERSON_CLAIM`, default `sub`) set to another claim, such as `oid` for
  Entra ID, whose `sub` differs per app registration, the chart's access log policy adds the
  attribute `portal.person` with it, the journal records people and applications under it instead
  of `jwt.sub`, and the portal reads it at sign-in, so that My usage, the person's own budgets and
  budget requests find the person's calls. A gateway with an access log policy of its own adds the
  same attribute, and a budget policy's person entry must read the same claim
  (`default(jwt.oid, jwt.sub)`); the page Budgets warns when it does not. Change the claim at the
  start of a month, since budgets per person start again at zero with it. A sign-in without the claim still works: My usage says that
  the person id is missing (`person_id_missing` in `GET /api/v1/me/usage`) instead of showing an
  empty month, and the log names the claim. Calls recorded before the change stay under the old
  subject; My usage shows a person's calls from the change on, and Usage lists the person under the
  old id for the time before it. Key owners, the audit and sessions keep the subject. Session
  migration 005 is new and records the person id; a downgrade to 0.3.0 needs the database from
  before the upgrade.

### Changed

- A person owner matches by the subject and issuer of the sign-in it is bound to, no longer by
  e-mail address, once the portal has bound it (RFC #192, ADR-019); a person whose subject changes
  at the identity provider no longer owns the key until an admin unbinds it. The binding and the
  ambiguity live in the owner annotation `agentgateway-portal.dev/owner`, which breaks a downgrade:
  0.3.0 matches such owners by e-mail address again; its UI sends the owner with every edit and so
  silently drops the binding, while an API client whose edit leaves the owner alone is refused
  (`owner of kind person takes no subject or issuer`).
- FOCUS 1.5 (`focus_v1_5`, and `GET /api/v1/focus` without `version` or with `version=1.5`) gains
  `SubAccountId` (the gateway's name), `SubAccountName` (its display name from `gateway.displayName`,
  `gateways[].displayName` or `GATEWAY_DISPLAY_NAME`, its name when none is set) and
  `SubAccountType` (`Gateway`) after `RequesterDetails` (migration 020, #115): before 1.0.0 the
  view is completed so that installations with several gateways are grouped as FOCUS 1.5 describes.
  The columns before them keep their positions; a consumer that reads the CSV by column position
  takes the three new columns at the end into account or reads columns by their header.
  `focus_v1_4` is unchanged. Import the Superset assets again for the new columns of the dataset
  `focus_v1_5` ([docs/superset.md](docs/superset.md)), and restore the database from before the
  upgrade to downgrade across migration 020. A display name longer than 255 bytes or with a NUL
  now stops the start with the other configuration problems, and the chart's schema refuses one
  longer than 255 characters. `SubAccountName` is the display name configured at the time of the
  export, also for past months, unlike what FOCUS asks for a renamed value
  ([docs/compatibility.md](docs/compatibility.md#focus-export)).
- `FOCUS_BILLING_ACCOUNT_ID`, `FOCUS_BILLING_ACCOUNT_NAME` and `FOCUS_PROVIDER_NAME`
  (`focus.billingAccountId`, `focus.billingAccountName`, `focus.providerName`) longer than 255
  bytes, with a NUL or not valid UTF-8 are reported with every other configuration problem at
  start instead of alone after the database migrations, and the chart's schema refuses values
  longer than 255 characters.
- The sidebar groups its pages into sections with headings (#169): Access (Keys, Budgets), Usage and costs
  (Usage, Calls, Cost data), Governance (Alerts, Audit log) and Personal (My usage). People who
  are not admins still see My usage alone; the collapsed sidebar shows a line between the sections.
- The page Mine is called My usage, and its address is `/my-usage` (#169). `/mine` answers 404,
  without a redirect; the routes under `/api/v1/me` are unchanged.
- `mise run demo` shows the features of 0.3.0: its keys carry owners (a person and a group),
  metadata and alert channels, one key's rotation is due, two webhook channels point at an address
  that does not exist so that the page Alerts lists failed alerts, and calls of people and
  applications go straight to the journal for the pages Usage and My usage.
- The README's demo screenshots are of release 0.3.0 and add the pages Usage, Alerts and Mine.
- The cost data page and the call log call machine callers applications, as the page Usage does.
- The portal has a logo of its own instead of a generic key (#179): a "P" whose bowl is a gateway
  arch with a coin in it, on the purple tile, in the header and as the favicon.
- The documentation site has a page of its own for each entry of the navigation, so the entry of
  the open page is the one marked (#183): Quick start, Try it locally, Install and Environment
  variables moved from the README to `docs/quick-start.md`, `docs/try-locally.md`,
  `docs/install.md` and `docs/configuration.md`, and the chart README is one entry, Helm chart,
  under Configuration reference. The site shows the portal's logo as its logo and favicon.
- The journal takes at most 10^12 tokens per direction (input, output, cache read, cache write) in
  one record; a record above that is not written and counts under the new reason
  `too_many_tokens` of `journal_records_ignored_total`.
- The chart refuses to render when `gatewayPolicy.accessLog.attributes` holds an attribute that its
  access log policy adds itself, and names the value that sets it (#207); before, it rendered the
  attribute twice. Remove the entry from the list; to keep an expression of your own for
  `portal.caller_name`, set `gatewayPolicy.accessLog.callerNameClaim` to an empty string.
- **Breaking**: a key's group owner matches a value of the groups claim exactly, case and every `/`
  included; before, case and one leading `/` were ignored. A group owner written without `group`
  matches by its `email` exactly as well. Step: check the group owners of your keys and enter each
  group exactly as the claim carries it (with Keycloak's full group path its leading `/`); a member
  of a group whose owner value differs no longer sees the key on My usage or acts on it as its
  owner until it is corrected.
- **Breaking**: the e-mail address of a sign-in or bearer token counts only when the token says it
  is verified: the claim of the new value `oidc.emailVerifiedClaim` (`OIDC_EMAIL_VERIFIED_CLAIM`,
  default `email_verified`) is `true` or `"true"`. Before, a missing claim or the string `"false"`
  passed. The new value `oidc.trustUnverifiedEmail` (`OIDC_TRUST_UNVERIFIED_EMAIL`, default
  `false`) takes the address when the claim is missing. Stored key owners do not change. Step for
  Entra ID: add the optional claim `xms_edov` to the app registration and set
  `oidc.emailVerifiedClaim: xms_edov`; for AD FS: emit a verification claim with a claim rule, or
  set `oidc.trustUnverifiedEmail: true` where only admins set the `mail` attribute. Without either,
  people of such providers no longer match key owners of the kind `person` by e-mail address.
- **Breaking**: one setting, `currency` (`CURRENCY`, ISO 4217, default `USD`), names the currency
  of every gateway's price catalog for the whole installation (RFC #189, ADR-020,
  [docs/gateway.md](docs/gateway.md#currency)). It replaces
  `focus.billingCurrency` (`FOCUS_BILLING_CURRENCY`, default `EUR`), and
  `keys.unitsPerCurrencyUnit` (`BUDGET_UNITS_PER_CURRENCY_UNIT`) replaces `keys.unitsPerEuro`
  (`BUDGET_UNITS_PER_EURO`); budgets of keys and beyond keys are amounts in `currency`. Nothing is
  converted, and the currency is not stored with the data: a change of `currency` relabels past
  months. The chart's schema refuses the old keys, and the binary refuses to start while an old
  variable is set. Steps: 1. rename `focus.billingCurrency` to `currency` and `keys.unitsPerEuro`
  to `keys.unitsPerCurrencyUnit` (without the chart: `FOCUS_BILLING_CURRENCY` to `CURRENCY`,
  `BUDGET_UNITS_PER_EURO` to `BUDGET_UNITS_PER_CURRENCY_UNIT`); 2. if your price catalogs are in
  EUR, set `currency: EUR`: the default is now `USD`, the currency of agentgateway's built-in model
  catalog; 3. with Superset, run `superset/focus-reader.sql` again with `--set currency=<currency>`:
  it now sets `BillingCurrency` on the role `focus_reader` (default `USD`), where Superset saw the
  views' `EUR` before ([docs/superset.md](docs/superset.md)). A downgrade needs the old keys back in
  the values. No journal migration, and the FOCUS views keep their columns.

## [0.3.0] - 2026-12-16

Key owners and metadata, rotation reminders, alerts to webhook, Slack, Teams and e-mail channels,
the page Mine where every signed-in person sees their own usage and the owners of a key keep it,
an admin view of usage by person, application, cost centre, key, agent and model, and a faster cost
page. Read "Upgrading from 0.2.0" before upgrading: eight database migrations are new, one of them
stops the journal writes of 0.2.0 pods during the rolling upgrade, a downgrade needs the database
from before the upgrade, and the pages Usage and Mine depend on the gateway's access log and the
sign-in as described there. The image is `ghcr.io/mahauber/agentgateway-portal:0.3.0`, the chart
`oci://ghcr.io/mahauber/charts/agentgateway-portal` version 0.3.0.

### Upgrading from 0.2.0

- Back up the database before the upgrade ([docs/scale.md](docs/scale.md#backup)). The migrations
  014 to 019 (journal: 014, 016, 017, 019; FOCUS views: 015, 018) and the session migrations 002
  and 003 are new, and a binary refuses a schema newer than its own: a downgrade to 0.2.0 needs the
  database restored from that backup. 0.2.0 also ignores the key annotations
  `agentgateway-portal.dev/rotation-interval-days` and `agentgateway-portal.dev/alerts` and drops
  them from the new generation when it rotates a key.
- The first pod of 0.3.0 runs the migrations at its start, each in a transaction of its own, before
  it turns ready, within the new value `database.migrationTimeout` (default `1h`; #166 below). Its
  liveness and startup probes pass while it migrates. `helm upgrade --wait` gives up after five
  minutes by default, and with `--atomic` rolls back and ends the migrating pod: give `--timeout`
  more than the migrations take ([docs/scale.md](docs/scale.md#upgrades)). The times are from
  [docs/scale.md](docs/scale.md), whose full size is 25 million daily sums and two weeks of single
  calls (6.9 million):
  - 014 adds `journal_event.tags` with a partial GIN index and `journal_daily.tags`, 015 the key
    metadata to the FOCUS `Tags`. The journal's writes and the reads of both tables wait while 014
    runs; 010 to 015 together took 18 s at a tenth of the people.
  - 016 puts the key metadata into the primary keys of `journal_daily` and `journal_monthly` and
    rebuilds both under an exclusive lock: the journal's writes and every read of the sums (key
    list, cost page, FOCUS export, Superset) wait. It took 4.2 s at a tenth of the people (about
    2.4 million daily sums) and was not measured at the full size.
  - 017 creates the table `alert`; nothing waits.
  - 018 builds the index `journal_daily_focus_period` on `journal_daily`; the journal's writes wait,
    5.6 s at the full size.
  - 019 adds the caller name and the time and name of the newest call to `journal_event`,
    `journal_daily` and `journal_monthly` without a rewrite and fills the last call of the monthly
    sums from the single calls kept; the journal's writes and the reads of those tables wait. Months
    whose single calls are gone show no last call. It was not timed alone: migrations 010 to 019
    together took 264 s and 393 s at the full size on a loaded host, 010 alone 144 s. The fill grows
    with the single calls kept (`journal.eventRetentionMonths`).
  - The session migrations 002 and 003 add `email` and `groups` to `auth_session`; nothing waits. A
    session from before 003, or written by a 0.2.0 pod during the upgrade, has no groups until the
    person signs in again.
- During the rolling upgrade, pods of 0.2.0 cannot write the journal once migration 016 has run,
  as with migration 012 in 0.2.0: they answer the OTLP intake with 503, which the gateway retries,
  until they are replaced.
- The chart's access log policy adds the attribute `portal.caller_name` from the new value
  `gatewayPolicy.accessLog.callerNameClaim` (default `preferred_username`; empty leaves it out).
  An access log policy the chart does not render, your own or that of a gateway in another cluster,
  needs the attribute added as in [docs/gateway.md](docs/gateway.md#caller-name-attribute); without
  it the page Usage shows that gateway's people and applications by subject. With
  `keys.metadataNames` set, such a policy also needs the attributes `portal.tags.<name>`
  ([docs/gateway.md](docs/gateway.md#key-metadata-attributes)).
- The page Mine shows a person's calls only when the gateway and the portal trust the same issuer
  and the identity provider gives the person the same subject in the tokens of both clients
  (Keycloak's default; pairwise subjects break it); the portal does not check this. Keys owned by a
  group show there only when the portal's ID token carries the person's groups in the claim of the
  new value `oidc.groupsClaim` (default `groups`).
- Alerts are optional: no alert is sent until `alerts.channels` defines a channel and a key chooses
  it or `alerts.adminChannel` names it. Open `networkPolicy.egress.alerts.to` to the channels'
  endpoints, or every send fails ([docs/alerts.md](docs/alerts.md)).
- Import the Superset assets again for the new columns and filters
  ([docs/superset.md](docs/superset.md)).

### Added

- Every key has an owner (#92), kept in the key Secret's annotation `agentgateway-portal.dev/owner`:
  a person by e-mail address, a group, or a person known only by OIDC subject and issuer. A group is
  named in the field `group` as the groups claim carries it (a Keycloak group name or path, an
  Entra ID object ID or name, an AD FS group such as `EXAMPLE\Search Team`, or an e-mail address,
  up to 256 characters), with an optional contact address in `email`. A new key's owner is the
  person who creates it, by the e-mail address of the sign-in, else by subject; the key forms
  prefill it, change it and ask a group owner for "Group as the groups claim carries it" and
  "Contact e-mail". A key from before owners shows its creator from its newest `created` revision
  and stores it at its next edit or rotation; a key whose creator is unknown shows no owner until an
  edit names one. `POST` and `PATCH /api/v1/keys` take an optional `owner` (with `group` required
  for a group), keys answer with `owner`, `GET /api/v1/me` with `contact`, and revisions record
  `owner` before and after.
- Keys carry metadata (#92), pairs whose names come from the new chart value `keys.metadataNames`
  (`KEYS_METADATA_NAMES`, empty by default), such as `project` or `environment`. They live in the
  key Secret under `metadata.tags`, so the gateway sees them as `apiKey.tags`; the chart's access
  log policy adds an attribute `portal.tags.<name>` per name, and
  [docs/gateway.md](docs/gateway.md#key-metadata-attributes) has the snippet for policies of your
  own. The journal records them with each call and keeps the daily and monthly sums per set of
  metadata (#132): when a key's metadata changes during a day, the calls before and after the
  change get daily sums, FOCUS rows and rows of `usage_monthly` of their own, so a chargeback by
  metadata is exact. The FOCUS views add them to `Tags` as `agentgateway/<name>`, and
  `usage_monthly` gains the column `tags` (`{}` without metadata). `POST` and `PATCH /api/v1/keys`
  take `metadata`, keys and calls answer with it, `limits` lists `metadata_names`, and
  `GET /api/v1/calls`, `/costs/summary`, `/focus` and `/focus/preview` filter by
  `metadata.<name>=<value>`. The key forms, the key list and page, the call log and the cost data
  page show and filter them.
- Rotation reminders (#95): a key may carry a rotation interval, one of the new chart value
  `keys.rotationIntervalDays` (`KEYS_ROTATION_INTERVAL_DAYS`, default 30, 90 and 180 days, those
  within `keys.maxLifetime`; a longer interval is refused by the chart and at start, #129), chosen
  in the key forms or with `rotation_interval_days` on `POST /api/v1/keys` and
  `PATCH /api/v1/keys/{name}` (0 ends it), and stored in the annotation
  `agentgateway-portal.dev/rotation-interval-days` of the key Secret. Once the current generation
  is that old, the key list, the key page and the attention box mark the key, the key gains
  `rotation_due` and `rotation_due_at`, the leader's cleanup loop writes one revision
  `rotation_due` (actor `system`) per generation, and the gauge `keys_rotation_due` counts such
  keys per gateway. The portal does not rotate on its own: a new key value is shown once and stored
  nowhere, so it cannot be handed to the key's users later. Existing keys have no interval.
- Keys whose expiry lies further ahead than `keys.maxLifetime` allows, for example after the limit
  was lowered, are marked `beyond_max_lifetime` and listed in the attention box; the key list and
  page say so. Keys not created in the portal are listed too and stay read-only (#129).
- Alerts (#91, #135, [docs/alerts.md](docs/alerts.md)): channels defined by name in the new chart
  value `alerts.channels` (`ALERT_CHANNELS_FILE`), each a signed webhook (HMAC-SHA256 in
  `X-Portal-Signature-256`), a Slack incoming webhook, a Teams webhook of the Workflows app or an
  e-mail address reached through SMTP, with URLs, signing keys and SMTP credentials from Secrets.
  An `email` channel has `host`, `port`, `from`, `to` and `tls` (`starttls` or `implicit`) and
  sends plain-text English alerts; the portal always uses TLS, verifies the certificate and refuses
  a server without STARTTLS when `starttls` is chosen. A key chooses one channel or none in the key
  forms or with `alerts` on `POST` and `PATCH /api/v1/keys`, and may name its own budget
  thresholds; it is stored in the key Secret's annotation `agentgateway-portal.dev/alerts`. The
  leader sends a key's budget thresholds (`alerts.budgetThresholds`, default 80 and 100 percent),
  its expiry (`alerts.expiryDays`, default 7), the end of a rotation's overlap
  (`alerts.rotationOverlapEndingDays`, default 1) and a due rotation reminder once per due date
  (`alerts.rotationDue`, default on) to its channel, and a model that lost its price to
  `alerts.adminChannel`, each at most once per key or model, rule, threshold and month. The page
  Alerts lists the channels with a test button and the sent and failed alerts
  (`GET /api/v1/alerts`, `POST /api/v1/alerts/channels/{name}/test`); the leader deletes alerts
  older than `alerts.retentionMonths` (default 13). The NetworkPolicy admits the channels'
  endpoints through `networkPolicy.egress.alerts` and adds the SMTP ports of `email` channels.
- The page Mine for every signed-in person (RFC #48,
  [ADR-014](docs/decisions/ADR-014-mine-a-read-only-page-for-every-signed-in-person.md)): the own
  model calls of a month, the current one or one of the 12 before it, in total, by model and by day
  and model (`GET /api/v1/me/usage`), and the keys the person owns by e-mail address, subject or a
  group, with their spend against their budget, expiry and due rotation (`GET /api/v1/me/keys`).
  Both routes take the person from the session alone. A person's calls are those the journal
  recorded under the subject of the portal's sign-in. The person's groups come from the new chart
  value `oidc.groupsClaim` (`OIDC_GROUPS_CLAIM`, default `groups`); a group owner matches a value
  of it without regard to case and to one leading `/`.
- Owners keep their keys on the page Mine (#96,
  [ADR-015](docs/decisions/ADR-015-owners-keep-their-keys-on-mine.md)): the person named as a key's
  owner, every member of the owning group and, for a key from before owners, its creator may rotate
  it with the overlaps of the admin dialog and see the new value once, revoke the previous key,
  revoke the key and choose its alert channel among those offered to keys, with a reason each
  (`POST /api/v1/me/keys/{name}/rotate`, `…/revoke-previous`, `…/revoke` and
  `PATCH /api/v1/me/keys/{name}`, each with `gateway` as on the admin routes). The portal checks the
  ownership on the key at the moment of the action, answers 404 for a key of someone else, takes no
  action on an expired key and records the owner as actor in the audit log. Budget, models, expiry,
  cost centre, metadata, the owner and the rotation interval stay with admins. `GET /api/v1/me/keys`
  adds `managed`, `alerts`, `previous_expires`, `resource_version` and the `gateways` with their
  overlaps and alert channels.
- The page Usage (#138), admins only: people, applications (callers of kind `machine`), cost
  centres, keys, agents and models of a month or a range of up to 13 months ranked by cost, tokens
  or requests, each with the change against the period before, the top model, the last call and,
  for a key in a single month, its budget used; a top-10 chart, search, drill-down from a cost
  centre to its people and from a person, application, key or agent to their models (a person also
  to the keys they own by subject or e-mail address; keys owned by a group appear under Keys, not
  under a person), and the table as CSV (`GET /api/v1/usage`, `GET /api/v1/usage.csv`). Calls
  without a cost centre are their own row. People and applications are named by the attribute
  `portal.caller_name` that the chart's access log policy adds from the new value
  `gatewayPolicy.accessLog.callerNameClaim` (default `preferred_username`); the journal stores it
  with each call and the newest one with the daily and monthly sums, and the page shows the
  subject without it.
- The Superset dataset `focus_v1_5` gains the calculated column `gateway` (`Tags` ->
  `agentgateway/gateway`, #147).

### Changed

- **Breaking**: `usage_monthly` has one row per month, caller, cost centre, model, upstream model,
  client, gateway and set of key metadata (`tags`), and the FOCUS views split a key's day into rows
  per set of metadata; a report that expects one row per gateway must sum over `tags`.
- People who are not admins see the page Mine instead of the page that the portal is for admins
  only. `GET /api/v1/me/usage`, `GET /api/v1/me/keys` and the owner actions under
  `/api/v1/me/keys/{name}` are open to them; every other route keeps answering them 403.
- The edit form checks the expiry against `keys.maxLifetime` only when it changes, as the API
  always did: a key beyond the limit, or an expired key, can be edited without moving its expiry.
- The cost data page counts the FOCUS rows from the daily sums, and its preview computes the FOCUS
  view only for the days and callers that hold the first rows instead of the whole range (#110): at
  100,000 people the count of a month takes 0.2 s instead of 6.4 s and the preview 0.5 s instead of
  19 s, with the export's order unchanged. The FOCUS export and preview read their range through
  the new index `journal_daily_focus_period`
  ([docs/scale.md](docs/scale.md#cost-page-and-follow-ups-issue-110)).

### Fixed

- The Superset dataset `usage_monthly` lacked the view's column `gateway` (#134). It now offers
  `gateway`, `tags` and the calculated column `key_metadata`, each set of key metadata as JSON
  text, and the dashboard `FOCUS costs` gains the filters Gateway and Key metadata
  ([docs/superset.md](docs/superset.md)).
- Migrations that run longer than a minute no longer loop (#166). They ran under the one-minute
  start timeout, and the probe endpoints opened only after them, so a large installation's upgrade
  was cancelled, rolled back and started again, and the startup probe ended a pod after three
  minutes. The migrations now run within the new value `database.migrationTimeout`
  (`DATABASE_MIGRATION_TIMEOUT`, default `1h`, at least `1m`), the wait for another pod's migration
  included, and the log names each migration with its start, end and duration in seconds, and a pod
  that waits for another's migration. The metrics port opens first: `/healthz` passes while the pod
  migrates, `/readyz` fails until it is ready. A migration that fails or runs out of time still
  makes the pod exit ([docs/scale.md](docs/scale.md#upgrades)).

## [0.2.0] - 2026-12-14

Several gateways in one portal, a call log, soft and throttled budgets, revoking the previous key
of a rotation, warnings for lost prices, monthly sums and a Superset dashboard for large
installations. Read the entries marked **Breaking** before upgrading from 0.1.0: the default
retention of single calls drops to one month, calls to models without a price are no longer
refused, a metric reason and the meaning of a cost summary field change, and the new migrations
rule out a downgrade without a database backup. The image is
`ghcr.io/mahauber/agentgateway-portal:0.2.0`, the chart
`oci://ghcr.io/mahauber/charts/agentgateway-portal` version 0.2.0.

### Added

- One portal manages the keys and records the costs of several gateways, in its own cluster or in
  others ([ADR-003](docs/decisions/ADR-003-one-portal-for-several-gateways-and-clusters.md),
  [docs/remote-gateways.md](docs/remote-gateways.md)). The existing `gateway` and `keys.namespace`
  values are the gateway `default`; the new chart value `gateways` adds further ones, each in this
  cluster or, with `kubeconfigSecret`, in another one reached with a ServiceAccount token, and
  `gateway.displayName` names the default in the UI. Existing installations need no change.
  `hack/remote-gateway.sh` creates the ServiceAccount, RBAC and admission policy in a remote
  cluster and the kubeconfig Secret beside the portal, and rotates its token.
- `GET /api/v1/gateways` lists the gateways. Every key, audit, model and gateway route takes the
  query parameter `gateway`, the default gateway without it; `GET /api/v1/keys` answers with
  `gateway`. `GET /api/v1/costs/summary`, `/focus` and `/focus/preview` filter by `gateway` and
  cover all gateways without it; the summary gains `by_gateway`, and a price loss names its
  `gateway`, since each gateway prices with its own catalog.
- The UI shows a gateway switch with more than one gateway; key pages and the audit log follow
  it, the call log and the cost data page filter by gateway or show all. `GET /api/v1/calls` takes
  `gateway` as a filter and names each call's `gateway`; migration 012 adds the index the filter
  reads.
- The journal records the gateway of each call from the access log attribute `portal.gateway`,
  which the chart's access log policy sets to `default`; a record without it counts under
  `default`. Migration 012 adds the column `gateway` to `journal_event`, `journal_daily`,
  `journal_monthly` and, as the last column, `usage_monthly`, with `default` on existing rows;
  migration 013 adds the tag `agentgateway/gateway` to every row of `focus_v1_5` and `focus_v1_4`.
- `mise run test:kind` runs a second gateway reached through a kubeconfig Secret, and with
  `--second-cluster` in a second kind cluster `agp-e2e-2`.
- A call log: the page "Calls" lists every model call of the journal, newest first, 50 at a time
  with "Load more", filtered by time range, caller, kind of caller, cost centre, model, client and
  calls without a price, all kept in the address; a call opens in a drawer with its tokens and cost
  per direction, status, duration, request and trace id. The key page shows the key's newest 10
  calls with a link to the call log filtered to it. No prompt, answer or body is recorded or shown.
  The new route `GET /api/v1/calls` (admin only) serves the log with cursor paging
  ([docs/design.md](docs/design.md#api)).
- The chart value `tracing.urlTemplate` (`TRACE_URL_TEMPLATE`), off by default, links each call to
  its trace in a tracing UI such as Tempo or Grafana, with `{traceId}` in the template.
- The journal records the duration of each call from the access log's `duration` attribute
  (migration 011: `journal_event.duration_ms`); calls recorded before have none.
- Budget modes per virtual key: `hard` refuses calls once the monthly budget is used up, as
  before and still the default; `soft` never refuses calls for the budget and only warns;
  `throttle` lets calls go on at the key's requests per minute until the month ends. The gateway
  enforces them from the key metadata `budget_mode` and `throttle_requests_per_minute` (new,
  absent for `hard`). The chart value `keys.budgetModes` names the modes the form offers, by
  default all three while the chart renders the key policy (`gatewayPolicy.enabled`) and `hard`
  alone otherwise; the gateway line warns when an offered mode is one the key policy does not read; `throttle` needs the rate limit service's `quota_mode` on the budget and
  throttle descriptors and an image from 2026-11-21 or later (docs/gateway.md, "Budget modes"),
  and `gatewayPolicy.rateLimit.throttleDescriptor` names its per-minute descriptor. While
  `throttle` is offered, the chart renders the policy `<gateway.policyName>-retry-after`, which
  gives a throttled key's 429 a `Retry-After` of the end of the minute instead of the end of the
  month. A change of the mode is a revision like any edit.
- Budget warnings: the key list's attention box and the key page warn when a key's spend in the
  month reaches a threshold of `keys.budgetWarnings` (default 80 and 100 %) and say what its mode
  does at 100 %; the gauge `keys_budget_warning` counts the keys per gateway, threshold and mode. The key
  list gains the statuses `over_budget` (soft) and `throttled`; `GET /api/v1/keys` gains
  `budget_mode`, `throttle_requests_per_minute` and `budget_warning` per key and
  `budget_modes`, `default_throttle_requests_per_minute` and `budget_warnings` in `limits`;
  `POST /api/v1/keys` and `PATCH /api/v1/keys/{name}` take `budget_mode` and
  `throttle_requests_per_minute`.
- The cost data page and the key page warn when a model lost its price: it had a price within the
  last 7 days, and calls without one followed its last priced call, as when agentgateway falls
  back to its built-in price catalog because it cannot parse the configured one. The warning names
  the model, the time of its last call with a price and the number of calls since, and points to
  the gateway's price catalog. `GET /api/v1/costs/summary` and a key's `usage` gain
  `price_losses`. A model priced at 0, or one that never had a price, gets no warning.
- The chart can render a PrometheusRule (`prometheusRule.enabled`, off by default) with the alert
  `AgentgatewayPortalUnpricedCalls` on `journal_records_unpriced_total`, for the series of its
  ServiceMonitor. [docs/gateway.md](docs/gateway.md#a-price-catalog-that-fails-to-parse) describes
  the failure mode and how to check the catalog after a change.
- The chart's `values.yaml` describes every key; its README lists them in a table from helm-docs.
- `mise run demo` brings up a demo with seeded keys and model calls on the kind cluster
  `agp-demo`, from the working tree or with `--release <version>` from a published release;
  `mise run demo:down` deletes it.
- `mise run test:kind -- --release <version>` runs the kind test against the published chart and
  image of a release, verified with cosign first.
- The README shows screenshots of every screen with invented data, the chart's README one of them;
  `mise run screenshots` renders them again.
- The README's "Try it locally" shows screenshots of the kind demo: key list, audit log and cost data.
- PostgreSQL 18 is supported besides 19; the journal's tests run against both.
- The journal records a successful call to a model without a price in agentgateway's model
  catalog at 0 in every direction and marks it unpriced (migration 008: `journal_event.unpriced`,
  `journal_daily.unpriced_requests`); the new metric `journal_records_unpriced_total` counts such
  calls. The FOCUS 1.5 and 1.4 exports tag every row of a daily sum with such a call
  `agentgateway/unpriced: true` (migration 009). `GET /api/v1/costs/summary` gains
  `unpriced_calls` for its range, and a key's `usage.by_model[]` gains `unpriced_calls`. The cost
  data page shows the number and marks preview rows "no price"; the key page marks models with such
  calls.
- The key page and the key dialog warn that a key with `*` calls every model, also one added
  later, and that a model without a price is free for it.
- The key list shows revoked keys with their spend of the month behind the filter "Revoked keys",
  off by default, and its header gives the journal's total of the month in either state, with the
  part of revoked keys ("spend €1.24, of it €0.08 by revoked keys"); before, the total left out the
  spend of revoked keys. A revoked key's page shows its spend and revisions, read-only.
  `GET /api/v1/keys` gains `spend_month` and `revoked_spend_month` and, with `?revoked=true`, the
  keys without a Secret that spent in the month or were revoked in it, with the new statuses
  `revoked` and `removed` and the field `revoked_at`; `GET /api/v1/keys/{name}?revoked=true`
  answers such a key instead of 404.
- A cost dashboard for Apache Superset as code (`superset/assets`): the dataset on `focus_v1_5`,
  charts of the cost per month, model, key and cost centre and of the calls without a price, and
  the dashboard `FOCUS costs`.
  `superset/focus-reader.sql` creates the role `focus_reader`, which reads only the FOCUS views;
  `mise run superset:pack` packs the assets for `POST /api/v1/assets/import/`
  ([docs/superset.md](docs/superset.md), ADR-002). `mise run test:kind -- --superset` checks them on
  kind with Superset 6.1.0 and the Superset Kubernetes Operator 0.4.0.
- The view `usage_monthly` (migration 010): the journal summed per month, caller, cost centre,
  model, upstream model and client, a stable contract beside the FOCUS views
  ([docs/compatibility.md](docs/compatibility.md#monthly-sums)). Its table `journal_monthly` is kept
  exact by triggers on `journal_daily`, so every writer of the daily sums keeps it current.
- `mise run test:scale` fills a throwaway Postgres with a synthetic journal of 100,000 people over
  13 months and measures the journal's writes, the portal's cost and key queries, the FOCUS export
  and every Superset chart query; CI runs a tenth of that size with limits on every pull request that
  touches Go or Superset, and the full size on Mondays. The numbers are in
  [docs/scale.md](docs/scale.md).
- `mise run demo -- --superset` adds Superset with that dashboard to the demo at
  `http://localhost:31083`, signed in through the demo's OpenID provider; the demo seeds calls to a
  model without a price, so every chart has data. The README shows a screenshot of the dashboard.
- A rotation's overlap can end early: "Revoke previous key" on the page of a rotating key sets the
  expiry of every older generation to now, so the previous key value stops working at the gateway
  within seconds while the current one keeps working; the cleanup loop removes the old Secrets as
  after any overlap. The new route `POST /api/v1/keys/{name}/revoke-previous` (admin only, with
  `If-Match`) answers 409 when the key has no older generation that still works, and writes a
  revision with the new action `previous_revoked`, which the audit log can filter by.

### Changed

- **Breaking**: `journal.eventRetentionMonths` (`JOURNAL_EVENT_RETENTION_MONTHS`) defaults to 1
  instead of 13. The journal keeps the single calls of the current and of the whole previous
  calendar month in UTC, the months it still accepts records for
  ([docs/design.md](docs/design.md#journal-and-focus)). **Warning**: an installation that did not
  set the value keeps only these newest single calls after the upgrade; the first maintenance drops
  every older monthly partition of `journal_event`, and nothing brings them back. Set
  `journal.eventRetentionMonths: 13` before upgrading to keep them. The daily and monthly sums
  (`journal.dailyRetentionMonths`, still 13), the cost data page, the key pages, the FOCUS export
  and the Superset dashboards are unaffected. The call log reaches back to the start of the
  previous month; `GET /api/v1/calls` names that time as `kept_from`, and the Calls page says so
  when the chosen range starts earlier. [docs/scale.md](docs/scale.md#sizing) sizes Postgres for
  both settings.
- **Breaking**: a call to a model without a price in agentgateway's model catalog is no longer
  refused: it passes, costs nothing, does not count on any budget and is journalled at 0 marked
  unpriced. Set a price in the model catalog (`AgentgatewayParameters.spec.modelCatalog`) for
  every model that should cost something, and an explicit price of 0 for a deliberately free one;
  which models a key calls is decided by its model list. See also "Removed".
- **Breaking**: the reason `unpriced` of `journal_records_ignored_total` is renamed `no_cost` and
  counts only records without a model and failed calls without a cost. Alerts and dashboards on
  `journal_records_ignored_total{reason="unpriced"}` must move to `reason="no_cost"`, or to
  `journal_records_unpriced_total` for the calls without a price.
- **Breaking**: `unpriced` in `GET /api/v1/costs/summary` counts the calls without a price this
  process received and recorded at 0, no longer the records it ignored.
- **Breaking**: the database migrations 008 to 013 are new (journal: 008, 010, 011, 012; FOCUS
  views: 009, 013). A downgrade to 0.1.0 needs the database restored from a backup taken before
  the upgrade ([docs/scale.md](docs/scale.md#backup)); 0.1.0 also drops a key's `budget_mode` and
  `throttle_requests_per_minute` when it edits or rotates that key.
- **Breaking**: during the rolling upgrade, pods of 0.1.0 cannot write the journal once migration
  012 has run: they answer the OTLP intake with 503, which the gateway retries, until they are
  replaced. The journal's writes also wait while these migrations run:
  - 010 sums `journal_daily` once into `journal_monthly`: about 144 s at 25 million daily sums
    ([docs/scale.md](docs/scale.md)).
  - 011 adds `journal_event.duration_ms` and builds four indexes on `journal_event` for the call
    log: up to about 90 s at two weeks of 500,000 calls a day, ten minutes or more at 13 months of
    such calls. The indexes take about 1.6 GiB per 6.8 million calls and slow the journal's writes
    ([docs/scale.md](docs/scale.md#call-log-issue-90)).
  - 012 adds `gateway` to the primary keys of `journal_daily` and `journal_monthly` and rebuilds
    both. At the size of `mise run test:scale -- --ci` (about 2.4 million daily sums) migrations
    010, 012 and 013 took 14 s together; the full size was not measured.
- The chart's key policy gives the budget descriptor's `limitOverride` a condition on
  `apiKey.budget_mode`; a key without it is counted and refused as before. A policy of your own
  honours the new modes only with the same change (docs/gateway.md, "Budget modes"); until then a
  soft or throttled key is refused like a hard one.
- The released chart runs the image of its own release by digest: the release workflow sets
  `image.digest` to the digest of the image it built and signed in the same run (the release
  asset `image-digest.txt`) and names `<image>:<version>@<digest>` in `artifacthub.io/images`. To
  run another tag, set `image.digest` to that image's digest or to `""`.
- The Superset charts read `usage_monthly` through a second dataset instead of `focus_v1_5`, whose
  dataset stays for charts of your own; the dashboard filters by month, and its cost centre filter
  searches all values. `superset/focus-reader.sql` also grants `usage_monthly` and sets a connection
  limit (10) and a `statement_timeout` (60 s) on `focus_reader`; run it again and import the assets
  again.
- The key list and key page read the month's sums from `journal_monthly` and look up each caller's
  newest call through the index instead of reading every call of the month: at 2,000 keys the key
  list took 3.1 s at p95 before and 1.2 s after, the key page up to 57 s before and 4 ms after.
- The UI and the documentation call the portal "Portal for agentgateway". The repository, Go
  module, image, chart, Helm release names, metrics, labels and URLs keep `agentgateway-portal`.
  The UI footer and the README say that the portal is not affiliated with or endorsed by the
  agentgateway or kagent projects.
- The UI follows the look and layout of the kagent UI (v1.0.2): its purple and its light and dark
  colours, its corner radius, the system font stack instead of Inter and Space Grotesk, lucide
  icons, a full-width header with the pages in a collapsible sidebar on the left, whose footer has a
  link to the documentation and a light and dark theme toggle (the choice is kept in the browser
  under `theme`; without one the portal follows the system as before), its page header,
  list pages with a toolbar of search and filters, the key detail as stat tiles and titled cards,
  bold table headers that sort the key list, the audit log and the
  spend by model (the order stays in the address as `sort` and `dir`), and the new key and edit
  forms in a side drawer instead of a centred dialog.
- The image is built with `github.com/go-logr/logr` 1.4.4 and `github.com/prometheus/common`
  0.74.0.

### Removed

- **Breaking**: the chart's gateway policy no longer sets `traffic.transformation`: the 403 with the error
  `model_not_priced` for a virtual-key call to a model without a price is gone, and the policy no
  longer owns `traffic.transformation` of its listener.

### Fixed

- The key page's card `Tokens in <month>` counted the cache tokens twice, once inside the input
  tokens and once on their own; it now equals the sum of the spend-by-model rows, and its
  breakdown names the input without the cache as uncached input.
- The OpenID provider of the demo and the kind test (`internal/oidctest`, not part of the image)
  redirected the browser to any `redirect_uri` and `post_logout_redirect_uri` on `localhost` or
  `127.0.0.1`; it now redirects only to the URIs registered at its start.

## [0.1.0] - 2026-12-11

The first release of the portal. The image is `ghcr.io/mahauber/agentgateway-portal:0.1.0`, the
chart `oci://ghcr.io/mahauber/charts/agentgateway-portal` version 0.1.0.

### Added

- One binary (`agentgateway-portal`) that serves the UI, the JSON API and the sign-in on `:8080`,
  the journal's OTLP/HTTP intake `/v1/logs` on `:4318`, and `/metrics`, `/healthz` and `/readyz`
  on `:9090`, configured from environment variables and secret files; it reports every
  configuration problem at once and migrates the database at start.
- Virtual keys as labelled Secrets `vk-<name>-<generation>` with revision ConfigMaps
  `vk-<name>.v<N>` (ADR-001): issue, edit, rotate with an overlap from
  `keys.rotationOverlapDays` (default 0, 1, 7 or 14 days), revoke, and a leader-elected loop that
  marks expiry, removes long-expired generations and trims revisions. Every write action, refused
  and failed ones included, leaves a revision. Only a successful create reserves a key name.
  Revisions record the actor's subject and issuer beside the display name. Repeated refusals of
  the same action, key, actor and message within 24 hours are counted in one revision (`count`,
  `last_time`), and an actor gets at most 50 new refused revisions within 24 hours; refusals
  beyond that are logged, not recorded. A write that has started finishes even when the client
  goes away, and a rotation that fails restores the expiry of the older generations it shortened.
- Key budgets in euro: no upper limit unless `keys.maxMonthlyBudget` is set; the new-key dialog
  suggests `keys.defaultMonthlyBudget` (default 500 EUR).
- The gateway check: the status of the AgentgatewayPolicy on the configured listener, what it
  lacks, its budget descriptor, and the AgentgatewayModels attached directly to the Gateway
  listener (not through a ListenerSet), which keys may list.
- `GET /api/v1/gateway` carries `warnings`: AgentgatewayPolicies on HTTPRoutes of the listener
  that replace the key check or the rate limits, or add an `Allow` rule, for their route; the key
  list shows them below the gateway line. The chart's ClusterRole lists HTTPRoutes and
  AgentgatewayPolicies for it.
- The admin API under `/api/v1`: keys, audit log as JSON and CSV (with the actor's
  subject and issuer and the count of repeated refusals), models, gateway status, the
  FOCUS export and the cost summary, admins only.
- OpenID Connect sign-in (authorization code flow with PKCE) with the admin role from a
  configurable claim of the ID token, sessions in Postgres that end with the provider's session,
  a return to the page that asked for the sign-in (the portal's own pages only), sign-out at the
  provider, and bearer JWTs of a configured audience for tools on GET and HEAD.
- Request protection: an `Origin` check on every write, the header `X-Portal-Request: 1` on API
  writes, `SameSite=Lax` cookies, a Content Security Policy without `'unsafe-inline'`,
  `Referrer-Policy: same-origin`, HSTS for one year by default when `publicURL` is https, body
  and time limits, and logs that mask key values, `Authorization` and cookies.
- The journal: OTLP/HTTP intake of the gateway's access log at `/v1/logs`, deduplicated by trace
  and span id, with cache read and cache write tokens (migration 003), usage per caller, and
  retention of single calls and daily sums (13 months each by default). Its migrations 001 and 002
  are those of the platform it was ported from.
- Exact cost per token direction (migration 005): the journal reads the cost of output, cache read
  and cache write from agentgateway's `llm.cost.*` through access log attributes and puts the rest
  of the total on input, so the four parts add up to the call's cost. Records without a usable
  split count as `journal_records_unsplit_total`; their cost, like that of calls recorded before
  migration 005, stays on the uncached input row of the FOCUS export. `docs/gateway.md` lists the
  attributes.
- FOCUS 1.5 and 1.4: the views `focus_v1_5` (migration 007) and `focus_v1_4` (migrations 004 and
  006) and their export as CSV or Parquet through `GET /api/v1/focus?version=1.5|1.4`, 1.5 by
  default. The 1.4 view is strictly conformant: `SkuPriceDetails` keys carry the `x_` prefix.
  Tags carry the prefix `agentgateway/`. The 1.5 view adds `PrincipalId`
  (`<caller_kind>:<caller>`), `RequesterDetails` and `CredentialId`, which stays empty. Both are
  validated with the FinOps Foundation's `focus-validator` 2.3.0 against the rules of 1.4
  (`mise run test:focus`).
- `GET /api/v1/focus/preview`: the first rows of an export as JSON (`limit`, 10 by default, at
  most 100), keyed by FOCUS column, with the export's filters and `version`. It does not count
  against `FOCUS_MAX_CONCURRENT_EXPORTS` and never answers `busy`; the cost data screen's preview
  reads it, so changing the filters there does not compete with downloads.
- The frontend (Svelte 5): key list, key detail, new key, one-time key display, rotate and revoke
  dialogs, audit log and cost data screens, with a dark mode; a repeated refusal shows how often
  and when last; tested with Playwright against API
  fixtures (`mise run test:e2e`) and against the real binary (`mise run test:e2e-real`).
- The Helm chart `agentgateway-portal`: a Deployment with two replicas and leader election, three
  Services, RBAC limited to the keys namespace, a NetworkPolicy per port whose egress to the API
  server, Postgres and the identity provider goes only to the peers the values name (there is no
  default), a PodDisruptionBudget, an optional ServiceMonitor, a values schema, and optional
  AgentgatewayPolicies for key authentication, budgets and per-minute limits and the access log
  export; example values in `examples/` for the policies on a listener of their own and for the
  portal alone, and Artifact Hub metadata.
- Checks: spelling (codespell), Markdown (markdownlint-cli2) and a licence allowlist for Go and
  npm dependencies in `mise run test`; Go tests without network in a container
  (`mise run test:offline`); an end-to-end test on kind with agentgateway 1.8.0 and 1.8.1 that
  checks keys, budgets, prices, revocation, the journal and the FOCUS export through the gateway
  (`mise run test:kind`); nightly fuzzing; a weekly scan of the image, the tree and the Go code;
  OpenSSF Scorecard.
- The release workflow: a multi-arch image and the Helm chart on GHCR, signed with cosign
  (keyless), with SPDX SBOMs, build provenance and signed checksums; see `SECURITY.md`.
- Documentation: the README with installation and configuration, the design, the gateway
  configuration, compatibility rules, supported versions, and an RFC process for contract changes
  and new subsystems.

### Security

- The chart's Role in the keys namespace grants only list, create, update and delete on Secrets
  and ConfigMaps and get, create and update on Leases; its ClusterRole only lists
  AgentgatewayModels, AgentgatewayPolicies and HTTPRoutes and gets AgentgatewayPolicies; it has no
  `get`, `watch` or `patch` on Secrets and ConfigMaps.
- A ValidatingAdmissionPolicy in the chart (`admissionPolicy.enabled`, on by default) lets the
  portal's service account create, update and delete only `Opaque` Secrets named
  `vk-<name>-<generation>` with the label `app.kubernetes.io/managed-by: agentgateway-portal` and
  ConfigMaps named `vk-<name>.v<revision>`. It needs Kubernetes 1.30 or later.
- A bearer token whose audience holds the portal's own client id is refused, and the configuration
  refuses `OIDC_BEARER_AUDIENCE` equal to `OIDC_CLIENT_ID`, so the portal's ID token never works
  as a bearer.
- The OTLP intake refuses bodies above 4 MiB, compressed or decoded (`OTLP_MAX_BODY_MIB`), more than
  2048 log records per request (`OTLP_MAX_RECORDS`) and more than 128 protobuf messages per allowed
  record, counted before the body is unmarshalled, with 413; beyond 4 requests at once per pod
  (`OTLP_MAX_CONCURRENT_REQUESTS`) it answers 503. A gzip bomb of 64 KiB that decodes to 63 MiB of
  empty records does not allocate gigabytes. The chart sets them under `journal.intake`.
- The FOCUS export runs at most 2 exports at once per pod (`FOCUS_MAX_CONCURRENT_EXPORTS`, chart
  value `focus.maxConcurrentExports`) and answers 429 with the code `busy` beyond that, so slow
  downloads cannot take every database connection.
- The chart's optional gateway policy refuses a virtual-key call to a model that has no price in
  the gateway's price catalog with 403 and the error `model_not_priced`, so such calls do not
  spend without a budget debit and without a journal row. A model meant to be free needs a
  catalog entry with the price 0. Streamed calls are not refused (see the chart's README).
- The chart's key policy is authoritative for its listener (`strategy.inheritance: Override`) and its
  models and expiry rule is a `Require` rule, so a policy on an HTTPRoute of that listener cannot
  widen the models, expiry or budget of a key. A route policy that set the key check,
  authorization, transformation or rate limit there does not take effect.
