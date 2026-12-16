# Portal for agentgateway

[![Licence](https://img.shields.io/github/license/mahauber/agentgateway-portal)](LICENSE)
[![Latest release](https://img.shields.io/github/v/release/mahauber/agentgateway-portal)](https://github.com/mahauber/agentgateway-portal/releases/latest)
[![ci](https://github.com/mahauber/agentgateway-portal/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/mahauber/agentgateway-portal/actions/workflows/ci.yml)
[![OpenSSF Scorecard](https://github.com/mahauber/agentgateway-portal/actions/workflows/scorecard.yml/badge.svg?branch=main)](https://github.com/mahauber/agentgateway-portal/actions/workflows/scorecard.yml)

Portal for agentgateway: virtual keys and FOCUS cost data for
[agentgateway](https://agentgateway.dev)™ in Kubernetes mode, a web portal for the admins who run
the gateway, one Go binary with an embedded UI, installed with a Helm chart. The repository, image
and chart are named `agentgateway-portal`.

![The key list: seven virtual keys with status, cost centre, models, budget used this month, expiry and last call, a notice for keys that need attention, and the gateway check below](docs/images/keys.webp)

## What it does

- **Virtual keys as Secrets the gateway reads.** Admins issue, edit, rotate, revoke and expire
  consumer keys. Each key is a labelled Secret that the gateway's AgentgatewayPolicy selects
  through its `secretSelector`: the gateway's own API key check reads them, and the portal adds
  no CRD ([ADR-001](docs/decisions/ADR-001-keys-as-labelled-secrets-without-a-crd.md)). Only the SHA-256
  hash of a key is stored; the value is shown once. A rotation can keep the old key working for a
  few days, and both count on one budget; "Revoke previous key" ends that overlap early. A key can
  carry a rotation interval: once it is due, the key list and the key page say so, the audit log
  records it and the gauge `keys_rotation_due` counts it. Keys whose expiry lies beyond the
  maximum lifetime, for example after it was lowered, are listed for attention.
- **Budgets and limits per key.** A key names its models, expiry and cost centre, a monthly budget
  in euro and optional requests and tokens per minute. The gateway enforces them with its rate
  limit service; the portal shows each key's spend against its budget.
- **Budgets beyond keys.** The budgets of people per tier or cost centre, of cost centres, models
  and the whole organisation are the rate limit descriptors of the gateway's policies. Admins set
  their monthly amounts on the page Budgets, amounts from Git come from the chart values, and the
  portal renders both into the rate limit service's configuration, which reloads without a restart,
  and confirms each amount at the service. Usage and My usage show what each budget allows this
  month; the audit log records every change ([docs/budgets.md](docs/budgets.md),
  [ADR-016](docs/decisions/ADR-016-budget-amounts-in-configmaps-rendered-for-the-rate-limit-service.md)).
- **A journal from the access log.** The portal receives the gateway's access log over OTLP/HTTP
  and records every priced model call in PostgreSQL with its exact cost per token direction
  (input, output, cache read, cache write), for virtual keys, people, applications and agents.
- **A call log without content.** Admins page through every model call of the journal, newest
  first, filtered by time, caller, key, cost centre, model, client or missing price, with tokens,
  cost per direction, status and duration, and a link to the call's trace when a tracing UI is
  configured. Prompts and answers are never recorded; they stay in the gateway's traces.
- **Usage by person, application, cost centre, key, agent and model.** Admins rank who used what in a month or
  a range of up to 13 months, by cost, tokens or requests, with the change against the period
  before, the top model, the last call and a key's budget, a top-10 chart, search and a CSV of the
  table. A cost centre opens its people, a person their models and the keys they own (a group's
  keys show under Keys only), an
  application (a caller of kind `machine`) its models. People and applications show with the name claim the
  gateway logs (`preferred_username` by default), else by subject.
- **FOCUS export.** The daily sums of the journal export as FOCUS 1.5 (the default) or FOCUS 1.4,
  as CSV or Parquet, in the UI with a preview of the first rows, or for tools with a bearer token.
  BI tools read the FOCUS views through a read-only role; a cost dashboard for Apache Superset
  comes as code ([docs/superset.md](docs/superset.md)).
- **Alerts.** A key can name a channel, a signed webhook, Slack or Microsoft Teams, that hears
  once a month when its spend crosses a share of its budget, when it is about to expire, when its
  rotation falls due, and when the previous value of a rotation stops working; a model that lost its price goes to an admin
  channel. Channels come from the chart values with their URLs in Secrets; the alerts page lists
  what was sent and tests each channel ([docs/alerts.md](docs/alerts.md)).
- **Audit log.** Every write to a key, refused and failed ones included, leaves a revision; the
  audit log lists them by month and downloads as CSV.
- **Gateway check.** The UI shows whether the AgentgatewayPolicy that reads the keys is accepted
  and attached, which models the configured listener offers, and policies on the listener's
  HTTPRoutes that override the key check or the limits.
- **My usage, for everyone who signs in.** Every signed-in person, admin or not, sees their own model
  calls of a month, up to 12 months back, by model and by day and model, and the keys they own,
  by e-mail address, sign-in or a group of theirs, with each key's spend against its budget,
  expiry and due rotation. The portal takes the person from the sign-in alone, never from the
  request ([ADR-014](docs/decisions/ADR-014-mine-a-read-only-page-for-every-signed-in-person.md)).
- **Owners keep their keys.** On My usage, a key's owner, or every member of the owning group, rotates
  it and sees the new value once, revokes the previous key, revokes the key and chooses its alert
  channel, without an admin. Budget, models, expiry and everything else stay with admins; the
  audit log names the owner
  ([ADR-015](docs/decisions/ADR-015-owners-keep-their-keys-on-mine.md)).
- **Several gateways.** One portal can manage the keys and record the costs of several
  gateways, in its own cluster or in others reached with a ServiceAccount token; the UI then
  shows a gateway switch ([docs/remote-gateways.md](docs/remote-gateways.md),
  [ADR-003](docs/decisions/ADR-003-one-portal-for-several-gateways-and-clusters.md)).

Sign-in is OpenID Connect; people with the configured admin claim manage keys and read every cost,
everyone else who signs in sees the page My usage only and does the upkeep of the keys they own there. The design is in [docs/design.md](docs/design.md).

## How it fits next to agentgateway

```mermaid
flowchart LR
  admin([Admin]) -- "sign-in, UI" --> portal[Portal for agentgateway]
  portal -- "writes" --> secrets[(Key Secrets)]
  secrets -- "secretSelector" --> agw[agentgateway]
  tool([Tool with a virtual key]) --> agw
  agw -- "budgets, limits" --> rls[Rate limit service]
  agw -- "access log, OTLP/HTTP" --> portal
  portal -- "journal" --> pg[(PostgreSQL)]
  pg -- "FOCUS 1.5 or 1.4" --> export[CSV, Parquet]
```

The portal never sits in the path of a model call. It writes the key Secrets, the gateway reads
them and checks every call, and the gateway's access log comes back to the portal, which keeps it
as the journal. [docs/gateway.md](docs/gateway.md) lists the access log attributes the journal
reads.

## Screenshots

The screenshots show invented sample data. `mise run screenshots` renders them again.

<details>
<summary>New key, key detail, rotation, call log, cost data, audit log, My usage, gateway check</summary>

### New key

![The drawer for a new virtual key with name, purpose, cost centre, monthly budget, expiry, models and an optional limit of requests per minute](docs/images/new-key.webp)

### The key value, shown once

![The created key with its value, a warning that it is shown only once, and the environment variables for an OpenAI-compatible client](docs/images/key-created.webp)

### Key detail with revisions

![The detail of the key team-search: spend, calls and tokens this month, its details, spend by model, its newest calls, and its revisions with a rotation and a refused budget raise](docs/images/key-detail.webp)

### Rotation

![The rotate dialog with the choice of how long the old key keeps working and a reason](docs/images/rotate-key.webp)

### Call log

![The call log of the last 24 hours: the toolbar with caller, time range, kind of caller, cost centre, model, client and a filter for calls without a price, and a table of calls newest first with caller, model, client, tokens, cost, status, duration and a link to the trace](docs/images/calls.webp)

![The drawer of one call with its time, caller, cost centre, client, model and the model that served it, status, duration, tokens by direction, cost by direction, request and trace id, and the note that prompts and answers are not recorded](docs/images/call-detail.webp)

### Usage

![The usage page of December: tabs for people, applications, cost centres, keys, agents and models, the range and a search, the organisation budget, a top-10 chart of the people by cost, and the table with each person's name and subject, cost, change against November, tokens, requests, top model, last call and tier budget](docs/images/usage.webp)

### Budgets

![The page Budgets: the tier budget per person with the large tier from Git and the small tier set in the portal, overriding Git's €20.00; the cost centres with a default from Git for every other cost centre and a pot for CC-1001 saved and waiting for the rate limit service; and the organisation budget, all active but the new pot](docs/images/budgets.webp)

### Cost data and FOCUS export

![The cost data page with the range, caller and format filters, the total of the month by caller kind, a preview of the first FOCUS rows and the curl command for tools](docs/images/costs.webp)

### Audit log

![The audit log of the month with created, updated, rotated, revoked, expired and refused revisions](docs/images/audit.webp)

### My usage

![The page My usage of a person who is not an admin: the month selector, spend, calls and tokens of December, the spend by model, the calls by day and model, and the key team-search that the person's group owns with its spend against its budget, expiry, rotation reminder and the owner's actions Rotate, Alerts and Revoke](docs/images/my-usage.webp)

### Gateway check

![The empty key list with the gateway check: the policy is accepted, the budget descriptor is found and three models are offered](docs/images/gateway-check.webp)

</details>

## Quick start

You need:

- agentgateway 1.8 or later in Kubernetes mode, with its CRDs; the supported versions are in
  [docs/supported-versions.md](docs/supported-versions.md).
- PostgreSQL for the journal and the sessions (tested with 18 and 19), and a database the portal may
  create tables in; it migrates the schema at start.
- An OpenID Connect provider with a confidential client for the portal.
- For budgets and per-minute limits: a global rate limit service that the gateway calls.

Create the Secrets with the database URL and the client secret, write the values (see
[Install](#install) for both), and install the chart:

```bash
helm install agentgateway-portal oci://ghcr.io/mahauber/charts/agentgateway-portal \
  --version 0.3.0 -n agentgateway-portal -f values.yaml
```

The chart's [README](charts/agentgateway-portal/README.md) describes every value and has example
values for a listener of the portal's own and for the portal alone.

## Try it locally

With [mise](https://mise.jdx.dev) and Docker, a clone of this repository brings up a demo on a
kind cluster of its own, `agp-demo`, with agentgateway, Postgres, a stub model upstream that never
calls a real model, and a test OpenID provider:

```bash
mise trust && mise install
mise run demo -- --release 0.3.0
```

`--release` installs the published chart and image of that version after verifying both with
cosign; without it the portal is built from the working tree. The task seeds a few keys (one
rotated, one revoked, one near its budget, one owned by a group and due for rotation, all with
metadata) and model calls through the gateway, defines two alert channels that point at an address
that does not exist, so that their alerts show as failed, adds calls of the previous month for the
cost page and calls of people and applications for the pages Usage and My usage straight to the
journal, then prints the URLs: the portal at
`http://localhost:31080`, where you sign in as `admin1` on the test provider's page without a
password, and the gateway at `http://localhost:31082/v1`. The provider runs at
`http://issuer.localtest.me:31081`, so the machine needs public DNS for `localtest.me`, and the
ports 31080 to 31083 must be free. The demo uses its own kubeconfig file and touches no other
cluster. `mise run demo:down` deletes it.

`mise run demo -- --superset` (also with `--release`) adds Apache Superset with the
[FOCUS dashboard](docs/superset.md) of `superset/assets`, reading the demo's FOCUS rows through the
role `focus_reader`. It opens at `http://localhost:31083/superset/dashboard/focus-costs/`: sign in
with OIDC on the same test provider as `admin1`, who gets Superset's role `Admin`. One demo key
also calls the model `chat-preview`, which has no price, so the chart "Calls without a price" has
rows. Superset pulls about 700 MB of image and needs about 1 GiB more memory; on a demo cluster
from before port 31083 was mapped, run `mise run demo:down` first.

The screenshots below are taken from `mise run demo -- --release 0.3.0 --superset`, the published
release against a real agentgateway, in the dark theme; the ones under [Screenshots](#screenshots)
are rendered from fixtures by `mise run screenshots`.

<details>
<summary>Key list, key page, calls, usage, audit log, cost data, alerts and My usage of the demo</summary>

The key list with owners, a rotation in progress, a due rotation, a budget at 89 % and the spend of
a revoked key:

![The key list of the demo in the dark theme: four virtual keys with their owners admin1, employee1 and the group Search team, a box that needs attention for ci-nightly rotating with the old key valid until 23 Dec 2026, support-triage at 89 % of its budget and team-search due for rotation since 11 Dec 2026, December spend €1.24 of it €0.08 by revoked keys, and the gateway check below](docs/images/demo/demo-keys.jpg)

The page of support-triage with its spend, calls and tokens of the month and its owner, metadata
and alert channel:

![The key page of support-triage in the dark theme: €0.89 of €1.00 spent in December, 50 calls, 55 k tokens split into uncached input, output, cache read and cache write, and the details with the owner employee1, the metadata environment production and project service-desk, a hard budget, no rotation reminder and alerts to service-desk at 80 and 100 % of the budget](docs/images/demo/demo-key-detail.jpg)

The call log, one row per model call from the journal:

![The Calls page of the demo in the dark theme: the newest model calls of ci-nightly to code-medium with caller, client, tokens, cost, status and duration, filters for time range, kind of caller, cost centre, model, client, project and environment](docs/images/demo/demo-calls.jpg)

The people who called the gateway in December, ranked by cost:

![The Usage page of the demo in the dark theme on the tab People for December 2026: five people, €0.63, 114 requests, a top-5 chart by cost led by employee2, and a table with name and subject, cost, change against November, tokens, requests, top model and last call](docs/images/demo/demo-usage.jpg)

The audit log of the seeded actions:

![The audit log of the demo in the dark theme: five keys created, a budget raised, a rotation and a revocation by admin1, and a rotation of team-search due by system](docs/images/demo/demo-audit.jpg)

The cost data of the synthetic November month with the FOCUS preview:

![The cost data page of the demo in the dark theme for November 2026: 1,464 rows, 787 calls and €5.64 from virtual keys, people and applications, 20 calls without a price, filters for project and environment, and the first FOCUS rows by token direction and cache action](docs/images/demo/demo-costs.jpg)

The alert channels and the alerts sent to them; the demo's channels point at an address that does
not exist:

![The Alerts page of the demo in the dark theme: the signed webhook channels search-team and service-desk with a test button each, and two failed alerts, the due rotation of team-search and the 80 % budget threshold of support-triage, with their messages and the lookup error](docs/images/demo/demo-alerts.jpg)

My usage, called Mine in 0.3.0, as employee1, who is not an admin, with the keys they own:

![The page Mine of the demo in the dark theme signed in as employee1: the last days of their own calls by day and model, and My keys with support-triage owned by employee1 at 89 % and team-search owned by the group Search team with its rotation due, each with Rotate, Alerts and Revoke](docs/images/demo/demo-mine.jpg)

</details>

The FOCUS dashboard in Superset from `mise run demo -- --superset`, signed in as `admin1`:

![The Superset dashboard FOCUS costs of the demo: filters for charge period, cost centre, gateway and key metadata, cost per month for November and December 2026, cost per cost centre as a donut, and tables of cost and tokens per model, chat-preview without a price at 0, and per key](docs/images/demo/superset.jpg)

## Install

Each release publishes the image `ghcr.io/mahauber/agentgateway-portal:<version>` (linux/amd64
and linux/arm64) and the chart `oci://ghcr.io/mahauber/charts/agentgateway-portal`, both signed
with cosign; [SECURITY.md](SECURITY.md) says how to verify them. The chart runs the image of its
own version unless `image.tag` or `image.digest` says otherwise. [CHANGELOG.md](CHANGELOG.md)
lists what each release changes.

To list the chart on Artifact Hub, add the Helm repository
`oci://ghcr.io/mahauber/charts/agentgateway-portal` in the Artifact Hub control panel and put the
repository ID it shows into `artifacthub-repo.yml`; the release workflow pushes that file to the
registry as the OCI artifact `ghcr.io/mahauber/charts/agentgateway-portal:artifacthub.io`.
Artifact Hub reads the `artifacthub.io/*` annotations of `Chart.yaml` (license, category, links,
image and changes) and the chart's README. It shows no cosign signature, as `artifacthub.io/signKey`
is for a PGP provenance key; verify the signature as [SECURITY.md](SECURITY.md) says.

### Namespaces

The key Secrets, the AgentgatewayPolicy that reads them and the Gateway it targets share one
namespace: `secretSelector` reads Secrets of the policy's namespace only, and a policy targets a
Gateway of its own namespace. Set `keys.namespace` (empty takes the release namespace) and
`gateway.namespace` to that namespace. The portal itself may run in another namespace; the chart
gives it a Role in the keys namespace for the Secrets, the revision ConfigMaps and the leader
Lease, a ClusterRole that reads AgentgatewayModels, AgentgatewayPolicies and HTTPRoutes, and a
ValidatingAdmissionPolicy (`admissionPolicy.enabled`, Kubernetes 1.30 or later) that lets it write
only its own key Secrets and revisions. Anyone who can write Secrets in the keys namespace can
create keys the gateway accepts; keep that right to the portal and cluster admins. The portal's
`list` on Secrets reads every Secret of the keys namespace: keep the Gateway's TLS certificate in
another namespace and reference it through a ReferenceGrant (see the chart's
[README](charts/agentgateway-portal/README.md#tls-certificates-in-another-namespace)).

### Steps

1. Create the database and, in the release namespace, a Secret with its connection string under
   the key `url`:

   ```bash
   kubectl create namespace agentgateway-portal
   kubectl create secret generic agentgateway-portal-database -n agentgateway-portal \
     --from-file=url=./database-url
   ```

2. Register the portal at the identity provider with the redirect URL
   `<publicURL>/auth/callback`, and put its client secret into a Secret under the key
   `client-secret`:

   ```bash
   kubectl create secret generic agentgateway-portal-oidc -n agentgateway-portal \
     --from-file=client-secret=./client-secret
   ```

   The admin claim (`oidc.adminClaim`, default `realm_access.roles`, with the value
   `oidc.adminValue`, default `platform-admin`) is read from the ID token at sign-in. Keycloak
   puts realm roles into the access token only; add a mapper that puts them into the ID token.

3. Write the values; the ones that matter:

   ```yaml
   publicURL: https://portal.example.org
   database:
     existingSecret: agentgateway-portal-database
   oidc:
     issuer: https://id.example.org/realms/example
     clientId: agentgateway-portal
     existingSecret: agentgateway-portal-oidc
     bearerAudience: agentgateway-portal-api
   keys:
     namespace: ai-gateway
   gateway:
     namespace: ai-gateway
     name: agentgateway
     listener: direct
     baseURL: https://ai.example.org/v1
   networkPolicy:
     ingress:
       otlp:
         - namespaceSelector:
             matchLabels:
               kubernetes.io/metadata.name: ai-gateway
           podSelector:
             matchLabels:
               app.kubernetes.io/name: agentgateway
     egress:
       apiServer:
         cidrs: [10.0.0.1/32]
       postgres:
         to:
           - namespaceSelector:
               matchLabels:
                 kubernetes.io/metadata.name: postgres
       oidc:
         to:
           - ipBlock:
               cidr: 0.0.0.0/0
               except: [10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16]
   ```

   `networkPolicy.ingress.otlp` must name the gateway's proxy pods, or the collector that
   forwards their access log: with the list empty, no one reaches the OTLP port. The egress to the
   API server, Postgres and the identity provider has no default: name each with
   `networkPolicy.egress` (the API server by the addresses of `kubectl get endpointslices -n
   default -l kubernetes.io/service-name=kubernetes`), or the chart refuses to render. The
   example allows the identity provider on any public address; narrow it where its addresses are
   known.
   `oidc.bearerAudience` lets tools read the API, such as the FOCUS export, with a bearer token
   of that audience; leave it empty to refuse bearer tokens.

4. Install the chart:

   ```bash
   helm install agentgateway-portal oci://ghcr.io/mahauber/charts/agentgateway-portal \
     --version 0.3.0 -n agentgateway-portal -f values.yaml
   ```

   To run an image you built yourself (`docker build -t <registry>/agentgateway-portal:<tag> .`),
   install the chart from this repository (`charts/agentgateway-portal`) instead and set
   `image.repository` and `image.tag`.

   The chart has no Ingress or HTTPRoute; publish the Service `agentgateway-portal` (the
   release name, port 8080) under `publicURL` with your own route. The portal refuses writes
   whose `Origin` is not exactly `publicURL`.

### Gateway policy

The gateway must read the key Secrets, enforce models, expiry and budgets, and send its access
log to the portal. Either let the chart render two AgentgatewayPolicies for the listener, or add
the same settings to your own policies.

With `gatewayPolicy.enabled: true` the chart renders, in the keys namespace:

- `<gateway.policyName>` (default `agentgateway-portal-keys`): `apiKeyAuthentication` with the
  key selector, the rule that admits a key's models until its expiry, and a global rate limit
  that counts each key's monthly budget in units of `keys.unitsPerEuro` and, when enabled, its
  requests and tokens per minute. Set `gatewayPolicy.rateLimit.backendRef.name` and
  `gatewayPolicy.rateLimit.domain` to the rate limit service; that service must know the domain
  and the descriptors, the per-key limits come from the key's metadata.
- `<gateway.policyName>-access-log`: the access log as OTLP/HTTP to the portal's OTLP Service,
  with the attributes the journal reads.

Those policies own `traffic.apiKeyAuthentication`, `traffic.rateLimit` and `frontend.accessLog`
of the listener: agentgateway takes each of these fields from one policy. Put every rate limit and
access log attribute of that listener there, or leave the template off and copy the snippets.
`traffic.authorization` rules are collected from every policy instead, so another `Allow` rule
widens access. A policy on an HTTPRoute of the listener can replace the key check or the rate
limits for that route; the portal shows such policies as warnings (see the chart's
[README](charts/agentgateway-portal/README.md#policies-on-the-listeners-routes)). The chart refuses to render the policies unless
`gateway.namespace` is the keys namespace. The policy name the portal checks is
`gateway.policyName` either way.

Details: the chart's [README](charts/agentgateway-portal/README.md) and
[docs/gateway.md](docs/gateway.md) (the access log attributes and their CEL expressions).

## Configuration

The binary reads its settings from environment variables and its secrets from the files that
`DATABASE_URL_FILE` and `OIDC_CLIENT_SECRET_FILE` name; it reports every problem at once and
exits. The chart sets every variable from its values, each described in
[values.schema.json](charts/agentgateway-portal/values.schema.json).

| Variable | Chart value | Default | Meaning |
|---|---|---|---|
| `PORTAL_URL` | `publicURL` | required | origin under which browsers reach the portal; writes must come from it |
| `DATABASE_URL_FILE` | `database.existingSecret`, `database.key` | required | file with the Postgres connection string |
| `DATABASE_MIGRATION_TIMEOUT` | `database.migrationTimeout` | `1h` | longest time the migrations at start may take, at least `1m`; waiting for another replica's migration counts against it |
| `OIDC_ISSUER` | `oidc.issuer` | required | issuer URL of the identity provider |
| `OIDC_CLIENT_ID` | `oidc.clientId` | required | client id of the portal |
| `OIDC_CLIENT_SECRET_FILE` | `oidc.existingSecret`, `oidc.key` | required | file with the client secret |
| `OIDC_REDIRECT_URL` | `oidc.redirectURL` | `PORTAL_URL` + `/auth/callback` | redirect URL registered at the provider |
| `OIDC_SCOPES` | `oidc.scopes` | `openid profile email` | scopes of the sign-in; must contain `openid` |
| `OIDC_ADMIN_CLAIM` | `oidc.adminClaim` | required (chart: `realm_access.roles`) | dotted path into the claims whose string or list must hold the admin value |
| `OIDC_ADMIN_VALUE` | `oidc.adminValue` | required (chart: `platform-admin`) | value that makes an admin |
| `OIDC_NAME_CLAIM` | `oidc.nameClaim` | `preferred_username` | claim recorded as the actor; the subject when missing |
| `OIDC_GROUPS_CLAIM` | `oidc.groupsClaim` | `groups` | dotted path into the claims whose string or list names the person's groups; a key whose owner is a group with one of these values, compared without regard to case and to one leading `/`, shows on the person's page My usage |
| `OIDC_BEARER_AUDIENCE` | `oidc.bearerAudience` | empty, refuses bearer tokens | audience of bearer tokens, accepted on GET and HEAD |
| `SESSION_MAX_AGE` | `sessionMaxAge` | `10h` | longest session; it also ends with the provider's session |
| `SESSION_COOKIE_SECURE` | none | `true` when `PORTAL_URL` is https | `Secure` on the cookies |
| `HSTS_MAX_AGE` | `hstsMaxAge` | `8760h` when `PORTAL_URL` is https, else none | `Strict-Transport-Security` max-age as a duration, without `includeSubDomains` or `preload`; `0s` sends none |
| `KEYS_NAMESPACE` | `keys.namespace` | required (chart: release namespace) | namespace of the key Secrets, revisions and the leader Lease |
| `KEYS_SELECTOR` | `keys.selector` | `agentgateway-portal.dev/key=true` | label the policy's `secretSelector` matches |
| `KEYS_MAX_LIFETIME` | `keys.maxLifetime` | `8760h` | latest expiry of a key from now for new keys and edits of the expiry, at least `24h`; keys that expire later are listed in the key list's attention box |
| `KEYS_DEFAULT_MONTHLY_BUDGET` | `keys.defaultMonthlyBudget` | `500` | monthly budget in euro that the new-key dialog suggests |
| `KEYS_MAX_MONTHLY_BUDGET` | `keys.maxMonthlyBudget` | none, no upper limit | highest monthly budget of a key in euro |
| `KEYS_ROTATION_OVERLAP_DAYS` | `keys.rotationOverlapDays` | `0,1,7,14` | days the old key keeps working after a rotation |
| `KEYS_ROTATION_INTERVAL_DAYS` | `keys.rotationIntervalDays` | `30,90,180`, those within `KEYS_MAX_LIFETIME` | rotation intervals in days a key may choose, each at most `KEYS_MAX_LIFETIME`; once its current generation is that old, the key is marked "rotation due" |
| `KEYS_REMOVE_AFTER` | `keys.removeAfter` | `720h` | how long after its expiry a key generation is deleted |
| `AUDIT_RETENTION_MONTHS` | `keys.auditRetentionMonths` | `13` | months revisions are kept; the newest of each name stays |
| `BUDGET_UNITS_PER_EURO` | `keys.unitsPerEuro` | `100000` | budget units per euro in the key metadata and the rate limit cost |
| `GATEWAY_POLICY_NAME` | `gateway.policyName` | required (chart: `agentgateway-portal-keys`) | AgentgatewayPolicy with `apiKeyAuthentication` in the keys namespace |
| `GATEWAY_POLICY_NAMESPACE` | none | `KEYS_NAMESPACE` | must equal `KEYS_NAMESPACE` |
| `GATEWAY_NAMESPACE` | `gateway.namespace` | required | namespace of the Gateway |
| `GATEWAY_NAME` | `gateway.name` | required | name of the Gateway |
| `GATEWAY_LISTENER` | `gateway.listener` | empty, the whole Gateway | listener (`sectionName`) whose models are offered |
| `GATEWAY_MODEL_NAMESPACE` | `gateway.modelNamespace` | empty, every namespace | namespace of the AgentgatewayModels offered to keys |
| `GATEWAY_BASE_URL` | `gateway.baseURL` | none | public OpenAI base URL of the gateway, shown with a new key |
| `JOURNAL_EVENT_RETENTION_MONTHS` | `journal.eventRetentionMonths` | `1` | calendar months (UTC) of single calls kept before the current one; at 1 the current and the previous month ([design](docs/design.md#journal-and-focus)) |
| `JOURNAL_DAILY_RETENTION_MONTHS` | `journal.dailyRetentionMonths` | `13` | months the daily sums are kept |
| `OTLP_MAX_BODY_MIB` | `journal.intake.maxBodyMiB` | `4` | largest body of one OTLP request in MiB, compressed and decoded; larger ones get 413 |
| `OTLP_MAX_RECORDS` | `journal.intake.maxRecords` | `2048` | most log records in one OTLP request, with at most 128 protobuf messages per record; more get 413 |
| `OTLP_MAX_CONCURRENT_REQUESTS` | `journal.intake.maxConcurrentRequests` | `4` | OTLP requests handled at once per pod; more get 503, which the sender retries |
| `FOCUS_BILLING_CURRENCY` | `focus.billingCurrency` | `EUR` | `BillingCurrency` of the export |
| `FOCUS_BILLING_ACCOUNT_ID` | `focus.billingAccountId` | `agentgateway` | `BillingAccountId` |
| `FOCUS_BILLING_ACCOUNT_NAME` | `focus.billingAccountName` | `agentgateway` | `BillingAccountName` |
| `FOCUS_PROVIDER_NAME` | `focus.providerName` | `agentgateway` | provider and invoice issuer names |
| `FOCUS_MAX_RANGE_DAYS` | `focus.maxRangeDays` | `92` | longest range of days of one export |
| `FOCUS_MAX_CONCURRENT_EXPORTS` | `focus.maxConcurrentExports` | `2` | exports running at once per pod, not counting previews; more get 429; keep it below the database pool size |
| `BUDGETS_FILE` | `budgets`, `gateways[].budgets` | none, no budgets beyond keys | JSON list of the budget settings of the gateways in the portal's own cluster whose budgets the portal controls ([docs/budgets.md](docs/budgets.md)) |
| `LEADER_ELECTION_ID` | `leaderElectionId` | `agentgateway-portal` | name of the Lease in the keys namespace |
| `LISTEN_ADDR` | `service.httpPort` | `:8080` | UI, API and sign-in |
| `OTLP_LISTEN_ADDR` | `service.otlpPort` | `:4318` | OTLP/HTTP `/v1/logs` |
| `METRICS_LISTEN_ADDR` | `service.metricsPort` | `:9090` | `/metrics`, `/healthz`, `/readyz` |
| `LOG_FORMAT` | `logFormat` | `json` | `json` or `text` |

The FOCUS export takes `version=1.5` (the default) or `version=1.4`. Bearer tokens read it like
this, with `$TOKEN` an access token of the audience `oidc.bearerAudience` that carries the admin
claim:

```bash
curl -H "Authorization: Bearer $TOKEN" -o focus.parquet \
  "https://portal.example.org/api/v1/focus?from=2026-11-01&to=2026-11-30&format=parquet"
```

## Layout

| Folder | Content |
|---|---|
| `cmd/agentgateway-portal/` | the binary, with the built frontend embedded from `dist/` |
| `internal/` | the binary's packages, one per component of the design |
| `frontend/` | the Svelte 5 frontend and its Playwright tests |
| `charts/agentgateway-portal/` | the Helm chart |
| `test/e2e-real/` | the driver of the end-to-end test against the real binary |
| `test/kind/` | the fixtures and manifests of the end-to-end test on kind |
| `superset/` | the read-only role `focus_reader` and the Superset dashboard as code |
| `hack/` | scripts behind the tasks, hooks and workflows |
| `docs/` | design, gateway configuration, compatibility, supported versions, decisions |

## Development

You need [mise](https://mise.jdx.dev), which installs every tool in the versions of `mise.lock`,
and Docker for the image and the tasks that start containers.

```bash
mise trust && mise bootstrap
mise run test
```

`mise bootstrap` installs the tools and the git hooks (`prek install`). `mise tasks` lists every
task:

| Task | Does |
|---|---|
| `mise run test` | every check CI runs: linters, spelling, Markdown, licences, Go tests with envtest, govulncheck, frontend checks, the chart |
| `mise run test:changed` | the same checks on the files changed since `origin/main`, as CI runs them for a pull request |
| `mise run build` | builds the frontend and `bin/agentgateway-portal` |
| `mise run test:e2e` | Playwright against the built frontend with API fixtures |
| `mise run test:e2e-real` | Playwright against the real binary with envtest, Postgres and a test OpenID provider; needs Docker |
| `mise run test:db` | the Postgres tests against a throwaway container; needs Docker |
| `mise run test:focus` | writes sample FOCUS exports and validates them with `focus-validator`; needs Docker |
| `mise run test:offline` | the Go tests in a container without network; needs Docker |
| `mise run test:fuzz` | every fuzz target for a fixed time |
| `mise run test:kind` | the portal, agentgateway 1.8.0 or 1.8.1 and Postgres together on a kind cluster of its own, checked through the gateway; `-- --release <version>` checks a published release; `-- --superset` adds Superset with the dashboard; needs Docker |
| `mise run superset:pack` | checks the Superset assets and packs them into a ZIP for Superset's asset import |
| `mise run demo` | the demo on the kind cluster `agp-demo` (see "Try it locally"); `mise run demo:down` deletes it; needs Docker |
| `mise run screenshots` | renders the screenshots in `docs/images/` from the built frontend with invented sample data; run it after a change to a screen they show |

Every pull request closes an issue. A change to a contract of
[docs/compatibility.md](docs/compatibility.md) or a new subsystem starts as an RFC (issue form
"RFC", [`03-rfc.yml`](.github/ISSUE_TEMPLATE/03-rfc.yml)); bugs and small features use the other
[issue forms](https://github.com/mahauber/agentgateway-portal/issues/new/choose). `main` takes changes through reviewed pull requests with signed commits only.
[AGENTS.md](AGENTS.md) holds the conventions and known traps.

## Documentation

- [docs/design.md](docs/design.md): storage formats, API, screens and quality bar
- [docs/gateway.md](docs/gateway.md): what the gateway's access log must carry for the journal
- [docs/remote-gateways.md](docs/remote-gateways.md): one portal for several gateways and clusters
- [docs/alerts.md](docs/alerts.md): alert channels and rules, the signed webhook, Slack and Teams
- [docs/budgets.md](docs/budgets.md): budgets beyond keys, their amounts and the rate limit service's setup
- [docs/compatibility.md](docs/compatibility.md): what stays stable between releases
- [docs/supported-versions.md](docs/supported-versions.md): agentgateway, Kubernetes and
  PostgreSQL versions
- [docs/superset.md](docs/superset.md): the FOCUS views in Apache Superset: role, dashboard,
  import
- [docs/decisions/](docs/decisions/): architecture decisions
- [charts/agentgateway-portal/README.md](charts/agentgateway-portal/README.md): the chart
- [CHANGELOG.md](CHANGELOG.md)
- [SECURITY.md](SECURITY.md): reporting a vulnerability and verifying the signatures of a release

## Licence

Apache-2.0, see [LICENSE](LICENSE). Report vulnerabilities as described in
[SECURITY.md](SECURITY.md).

Portal for agentgateway is not affiliated with or endorsed by the agentgateway or kagent projects.
agentgateway™ is a trademark of LF Projects, LLC.
