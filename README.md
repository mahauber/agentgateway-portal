# Portal for agentgateway

[![Licence](https://img.shields.io/github/license/mahauber/agentgateway-portal)](https://github.com/mahauber/agentgateway-portal/blob/main/LICENSE)
[![Latest release](https://img.shields.io/github/v/release/mahauber/agentgateway-portal)](https://github.com/mahauber/agentgateway-portal/releases/latest)
[![ci](https://github.com/mahauber/agentgateway-portal/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/mahauber/agentgateway-portal/actions/workflows/ci.yml)
[![OpenSSF Scorecard](https://github.com/mahauber/agentgateway-portal/actions/workflows/scorecard.yml/badge.svg?branch=main)](https://github.com/mahauber/agentgateway-portal/actions/workflows/scorecard.yml)

Portal for agentgateway: virtual keys and FOCUS cost data for
[agentgateway](https://agentgateway.dev)™ in Kubernetes mode, a web portal for the admins who run
the gateway, one Go binary with an embedded UI, installed with a Helm chart. The repository, image
and chart are named `agentgateway-portal`. The documentation is also published as a site at
<https://mahauber.github.io/agentgateway-portal/>.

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
  in the installation's currency and optional requests and tokens per minute. The gateway enforces them with its rate
  limit service; the portal shows each key's spend against its budget.
- **Budgets beyond keys.** The budgets of people per tier or cost centre, of cost centres, models
  and the whole organisation are the rate limit descriptors of the gateway's policies. Admins set
  their monthly amounts on the page Budgets, amounts from Git come from the chart values, and the
  portal renders both into the rate limit service's configuration, which reloads without a restart,
  and confirms each amount at the service. A person whose tier changes keeps one budget for the month.
  Usage and My usage show what each budget allows this month; the audit log records every change ([docs/budgets.md](docs/budgets.md),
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
  An example CronJob uploads each month's file to S3, Google Cloud Storage or Azure Blob every night
  ([docs/focus-export.md](docs/focus-export.md)).
  BI tools read the FOCUS views through a read-only role; a cost dashboard for Apache Superset
  comes as code ([docs/superset.md](docs/superset.md)). The costs are
  [estimates from the gateway's price catalog, not the provider's invoice](docs/gateway.md#estimates-not-the-invoice).
- **Alerts.** A key can name a channel, a signed webhook, Slack or Microsoft Teams, that hears
  once a month when its spend crosses a share of its budget, when it is about to expire, when its
  rotation falls due, and when the previous value of a rotation stops working; a model that lost its price goes to an admin
  channel. Channels come from the chart values with their URLs in Secrets; the alerts page lists
  what was sent and tests each channel ([docs/alerts.md](docs/alerts.md)).
- **Audit log.** Every write to a key, refused and failed ones included, leaves a revision; the
  audit log lists them by month and downloads as CSV. It is kept 13 months by default.
- **Personal data, handed over or erased.** Everyone downloads what the portal holds about them. An admin
  finds a person, exports their data and erases them: a random id takes their place, and the costs stay
  ([docs/personal-data.md](docs/personal-data.md),
  [ADR-026](docs/decisions/ADR-026-export-and-erasure-of-a-person.md)).
- **Models at a glance.** A read-only page lists the models of the gateway's listener, what each
  virtual model fails over to or how it chooses, and the price per 1 million tokens that calls were
  charged at last ([docs/gateway.md](docs/gateway.md#prices-on-the-page-models)).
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
people without a role see the page My usage only and do the upkeep of the keys they own there.
Two roles that only read, reader and cost reader, open pages and the API's reads to people and tools
that need no more ([docs/install.md](docs/install.md#roles)). The design is in [docs/design.md](docs/design.md).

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

<details markdown="1">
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

### Models

![The page Models: the virtual models high, a failover of three models in order, low, which chooses by a condition, and medium, which splits calls 90 to 10 percent, each target with provider and the price per 1 million tokens of its newest call; below, the concrete models, among them one without a price and one without calls](docs/images/models.webp)

### Cost data and FOCUS export

![The cost data page with the range, caller and format filters, the total of the month by caller kind, a preview of the first FOCUS rows and the curl command for tools](docs/images/costs.webp)

### Audit log

![The audit log of the month with created, updated, rotated, revoked, expired and refused revisions](docs/images/audit.webp)

### My usage

![The page My usage of a person who is not an admin: the month selector, spend, calls and tokens of December, the spend by model, the calls by day and model, and the key team-search that the person's group owns with its spend against its budget, expiry, rotation reminder and the owner's actions Rotate, Alerts and Revoke](docs/images/my-usage.webp)

### Gateway check

![The empty key list with the gateway check: the policy is accepted, the budget descriptor is found and three models are offered](docs/images/gateway-check.webp)

</details>

## Getting started

- [Quick start](docs/quick-start.md): what the portal needs and the one `helm install`
- [Try it locally](docs/try-locally.md): the demo on a kind cluster of its own with `mise run
  demo`, and its screenshots
- [Install](docs/install.md): the published image and chart, namespaces, the steps and the gateway
  policy
- [Environment variables](docs/configuration.md): every setting of the binary and the chart value
  that sets it
- [Helm chart](charts/agentgateway-portal/README.md): the chart's objects, its policies and every
  value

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
| `docs/` | quick start, demo, installation, environment variables, design, gateway configuration, compatibility, supported versions, decisions |
| `website/` | the configuration, landing page and assets of the documentation site |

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
| `mise run demo` | the demo on the kind cluster `agp-demo` (see [Try it locally](docs/try-locally.md)); `mise run demo:down` deletes it; needs Docker |
| `mise run screenshots` | renders the screenshots in `docs/images/` from the built frontend with invented sample data; run it after a change to a screen they show |
| `mise run docs:build` | builds the documentation site into `website/build/agentgateway-portal` and checks its links; `mise run docs:serve` serves it on `http://localhost:8000/agentgateway-portal/` |

Every pull request closes an issue. A change to a contract of
[docs/compatibility.md](docs/compatibility.md) or a new subsystem starts as an RFC (issue form
"RFC", [`03-rfc.yml`](https://github.com/mahauber/agentgateway-portal/blob/main/.github/ISSUE_TEMPLATE/03-rfc.yml)); bugs and small features use the other
[issue forms](https://github.com/mahauber/agentgateway-portal/issues/new/choose). `main` takes changes through reviewed pull requests with signed commits only.
[AGENTS.md](https://github.com/mahauber/agentgateway-portal/blob/main/AGENTS.md) holds the conventions and known traps.

## Documentation

The site <https://mahauber.github.io/agentgateway-portal/> shows these pages, built from `main`:

- [docs/quick-start.md](docs/quick-start.md): what the portal needs and how to install it
- [docs/try-locally.md](docs/try-locally.md): the demo on kind
- [docs/install.md](docs/install.md): the published artifacts, namespaces, steps and gateway policy
- [docs/configuration.md](docs/configuration.md): the environment variables and their chart values
- [docs/design.md](docs/design.md): storage formats, API, screens and quality bar
- [docs/gateway.md](docs/gateway.md): what the gateway's access log must carry for the journal
- [docs/remote-gateways.md](docs/remote-gateways.md): one portal for several gateways and clusters
- [docs/alerts.md](docs/alerts.md): alert channels and rules, the signed webhook, Slack and Teams
- [docs/budgets.md](docs/budgets.md): budgets beyond keys, their amounts and the rate limit service's setup
- [docs/personal-data.md](docs/personal-data.md): what the portal holds about a person, how to
  answer a request for it, and how to erase someone
- [docs/compatibility.md](docs/compatibility.md): what stays stable between releases
- [docs/supported-versions.md](docs/supported-versions.md): agentgateway, Kubernetes and
  PostgreSQL versions
- [docs/focus-export.md](docs/focus-export.md): the FOCUS export to object storage every night:
  setup per identity provider and store, first fill and repair, personal data
- [docs/superset.md](docs/superset.md): the FOCUS views in Apache Superset: role, dashboard,
  import
- [docs/decisions/](docs/decisions/): architecture decisions
- [charts/agentgateway-portal/README.md](charts/agentgateway-portal/README.md): the chart
- [CHANGELOG.md](CHANGELOG.md)
- [SECURITY.md](SECURITY.md): reporting a vulnerability and verifying the signatures of a release

## Licence

Apache-2.0, see [LICENSE](https://github.com/mahauber/agentgateway-portal/blob/main/LICENSE). Report vulnerabilities as described in
[SECURITY.md](SECURITY.md).

Portal for agentgateway is not affiliated with or endorsed by the agentgateway or kagent projects.
agentgateway™ is a trademark of LF Projects, LLC.
