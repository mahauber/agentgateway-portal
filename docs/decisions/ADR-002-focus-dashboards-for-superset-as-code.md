# ADR-002: FOCUS dashboards for Superset as code

## Status

Accepted

## Date

2026-12-14

## Context

The portal records every priced model call in its journal and offers it as FOCUS 1.5 and 1.4,
through the views `focus_v1_5` and `focus_v1_4` and the export `/api/v1/focus`
([compatibility.md](../compatibility.md#focus-export)). Its own cost page shows one month at a
time; anything beyond that, such as trends over months, cost per cost centre or ad hoc questions,
belongs in a BI tool that the platform team already runs or will run. The design keeps "own
analytics beyond the screens listed" out of the portal.

The platforms this portal targets plan Apache Superset for that role. Issue
[#74](https://github.com/mahauber/agentgateway-portal/issues/74) asks for the FOCUS data to be
usable there as dashboards that live in this repository and are tested, while installing
Superset for real stays the job of whoever runs the platform.

The following was read in the sources at the versions named, on 2026-12-14:

- Superset's asset import, `POST /api/v1/assets/import/` (Superset 6.1.0,
  `superset/importexport/api.py`, `ImportAssetsCommand`), takes a ZIP of YAML files for
  databases, datasets, charts and dashboards and overwrites every asset of the bundle by UUID. A
  database whose URI carries the masked password `XXXXXXXXXX` needs the password in the request's
  `passwords` field when it is new.
- The Superset Kubernetes Operator v0.4.0 (API `superset.apache.org/v1alpha1`) runs the database
  migration and `superset init` as Jobs, takes raw Python for `superset_config.py` in
  `spec.config`, and composes the image as `repository:tag`, so a tag can carry a digest. Its
  docs call the API alpha: CRD schemas and behaviour may change.
- The image `apache/superset:6.1.0-dev` carries `psycopg2-binary` 2.9.9, Authlib 1.6.7 and
  Flask-AppBuilder 5.0.2 (tried: `pip show` and imports in the image); the lean image `6.1.0` has no
  database driver.
- Flask-AppBuilder 5.0.2 maps roles from the `role_keys` that `get_oauth_user_info` returns
  (`AUTH_ROLES_MAPPING`) and raises `OAuthProviderUnknown` for a provider name it does not know, so
  a generic OpenID provider needs a security manager that reads the ID token's claims.
- The Superset Helm chart 0.23.1 is marked `deprecated: true`; its README points new
  installations to the operator.

## Decision

- **Superset reads the views, not the export.** A Postgres role `focus_reader`
  ([`superset/focus-reader.sql`](https://github.com/mahauber/agentgateway-portal/blob/main/superset/focus-reader.sql)) may log in and select
  `focus_v1_5` and `focus_v1_4` and nothing else; the views run with their owner's rights, so the
  journal's tables stay closed to it. The FOCUS views are a stable contract, so the dashboards
  depend on nothing the portal may change within a major version.
- **The assets are code.** `superset/assets/` holds, in the format of Superset's asset import, the
  database connection without a password, a dataset on `focus_v1_5` with the metrics `cost` and
  `tokens` and calculated columns for the tags `agentgateway/caller`, `/caller_kind`,
  `/cost_center`, `/client` and `/unpriced`, five charts (cost per month, per model, per key, per
  cost centre, and calls without a price) and the dashboard `FOCUS costs` with filters for the
  charge period and the cost centre. Every chart carries its saved query, so its data can be read
  through the API. `mise run superset:pack` checks the references and writes the ZIP with the
  database URI of an installation; [docs/superset.md](../superset.md) says how to import it.
- **Calls without a price are visible.** The journal records a call to a model without a price at
  0 and tags every FOCUS row of its daily sum `agentgateway/unpriced: true` (migration 009); the
  chart "Calls without a price" lists their tokens per caller and model.
- **The kind test proves the interface.** `mise run test:kind -- --superset` installs the
  operator v0.4.0 and Superset from `apache/superset:6.1.0-dev`, both pinned by digest, with
  memory limits, signs in through OIDC against the test provider with the role taken from the
  `groups` claim, imports the assets with a Job through the REST API, and checks that the charts
  "Cost per key" and "Calls without a price" return exactly the FOCUS rows of the keys the test
  called the gateway with. CI runs it as the job `kind-superset`.

The portal's chart and image do not change; Superset is not part of a release.

## Alternatives considered

### An OpenCost plugin

- Pros: OpenCost already speaks FOCUS for custom costs, and a plugin would put model costs next to
  cluster costs.
- Cons: custom costs appear on a page of their own, not in the allocation view; the plugin
  protocol carries costs as `float` (`protos/customcost/messages.proto` of OpenCost, read on
  `develop`), where the journal keeps exact decimals; OpenCost shows them in USD; it keeps them in
  memory; and plugins ship as unsigned binaries downloaded at start.
- Rejected: it would lose precision the journal keeps exact, and it is a new subsystem with its
  own RFC (AGENTS.md).

### Grafana

- Pros: often already installed next to Prometheus; dashboards as JSON can be provisioned; a
  Postgres data source can read the views.
- Cons: AGPL-3.0, while this repository and Superset are Apache-2.0; built for operational time
  series, with no datasets, metrics or exploration for people outside operations.
- Rejected: the platforms plan Superset as their BI tool; the role and the views serve Grafana
  as well, should someone want it.

### An image of our own

- Pros: the lean image plus `psycopg2` and Authlib would be about a third of the size of `-dev`.
- Cons: this repository would build, scan, sign and update a Superset image with every Superset
  release, for a test.
- Rejected: the official `-dev` image carries what the test needs.

### The Superset Helm chart 0.23.1

- Pros: one `helm install`, widely used.
- Cons: deprecated by its maintainers in favour of the operator; its subcharts come from Bitnami.
- Rejected: a new integration should not start on a deprecated chart.

### A kustomize base with plain Deployments and Jobs

- Pros: no operator and no alpha CRD.
- Cons: the base would order migration, `superset init` and the web server itself and repeat that
  on every Superset upgrade, which the operator does.
- Rejected: the operator is the installation path Superset's maintainers name.

## Consequences

- The operator's API is `v1alpha1`. An operator upgrade may change the `Superset` resource of the
  kind test (`test/kind/superset.yaml`). The Superset and Bun images are stages of
  `test/versions/Dockerfile`, which Dependabot updates; the operator's chart and image digests are
  pinned in `hack/superset-kind.ts` and moved by hand.
- The `-dev` image is about 1.45 GB compressed for both architectures together and 2.6 GB
  unpacked on arm64; the kind job `kind-superset` pulls it on every run. A real installation
  should use an image with only the driver and Authlib it needs.
- The import overwrites every asset of the bundle, also changes made in Superset's UI to the
  dashboard, its charts, the dataset or the connection. Changes belong in `superset/assets/`.
- The import needs a Superset user that signs in to the API with a password (`provider: db`),
  which an installation with OAuth sign-in has to create on purpose; the kind test creates one in
  the `superset init` Job.
- The views read currency, billing account and provider name from session settings that the
  portal's export sets; a plain query sees the defaults (EUR, `agentgateway`). An installation with
  other values sets them on the role (`ALTER ROLE focus_reader SET …`, see
  [docs/superset.md](../superset.md)).
- A change to the FOCUS views that keeps their contract does not touch the dashboards; a new view
  version needs a new dataset.
- Installing Superset for real, with Redis, Celery, alerts and reports, is the platform's
  decision, with an ADR of its own there.
