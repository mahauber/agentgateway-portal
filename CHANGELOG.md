# Changelog

All notable changes to agentgateway-portal are documented in this file. The format follows
[Keep a Changelog 1.1.0](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html) as described in
[docs/compatibility.md](docs/compatibility.md).

A release is made from a section `## [<version>] - <date>`: rename `Unreleased` to the version
before running the release workflow, which takes the release notes from that section and fails
without it.

## [Unreleased]

Not yet released. The packages below are built and tested; the binary does not wire them yet and
serves only `/healthz` and the frontend's shell.

### Added

- Virtual keys as labelled Secrets `vk-<name>-<generation>` with revision ConfigMaps
  `vk-<name>.v<N>` (ADR-001): issue, edit, rotate with an overlap of 0, 1, 7 or 14 days, revoke,
  and a leader-elected loop that marks expiry, removes long-expired generations and trims
  revisions. Every write action, refused and failed ones included, leaves a revision.
- The gateway check: the status of the AgentgatewayPolicy on the configured listener, what it
  lacks, its budget descriptor and the AgentgatewayModels attached to the listener.
- `GET /api/v1/gateway` carries `warnings`: AgentgatewayPolicies on HTTPRoutes of the listener
  that replace the key check or the rate limits, or add an `Allow` rule, for their route; the key
  list shows them below the gateway line. The chart's ClusterRole lists HTTPRoutes and
  AgentgatewayPolicies for it.
- The admin API under `/api/v1`: keys, audit log as JSON and CSV, models, gateway status, the
  FOCUS export and the cost summary, admins only, with a custom header required on writes.
- The journal: OTLP/HTTP intake of the gateway's access log at `/v1/logs`, deduplicated by trace
  and span id, with cache read and cache write tokens (migration 003) and usage per caller. Its
  migrations 001 and 002 are those of the platform it was ported from.
- FOCUS 1.4: the view `focus_v1_4` over the daily sums (migration 004) and its export as CSV or
  Parquet, validated with the FinOps Foundation's `focus-validator` 2.3.0 (`mise run test:focus`).
- The frontend (Svelte 5): key list, key detail, new key, one-time key display, rotate and revoke
  dialogs, audit log and cost data screens, with a dark mode; tested with Playwright against API
  fixtures (`mise run test:e2e`).
- Checks: spelling (codespell), Markdown (markdownlint-cli2) and a licence allowlist for Go and
  npm dependencies in `mise run test`; Go tests without network in a container
  (`mise run test:offline`); nightly fuzzing; a weekly scan of the image, the tree and the Go code;
  OpenSSF Scorecard.
- The release workflow: a multi-arch image and the Helm chart on GHCR, signed with cosign
  (keyless), with SPDX SBOMs, build provenance and signed checksums; see `SECURITY.md`.

### Security

- The chart's Role in the keys namespace grants only list, create, update and delete on Secrets
  and ConfigMaps and get, create and update on Leases; its ClusterRole only lists
  AgentgatewayModels, AgentgatewayPolicies and HTTPRoutes and gets AgentgatewayPolicies. `get`,
  `watch` and `patch` on Secrets and ConfigMaps are gone.
- A ValidatingAdmissionPolicy in the chart (`admissionPolicy.enabled`, on by default) lets the
  portal's service account create, update and delete only `Opaque` Secrets named
  `vk-<name>-<generation>` with the label `app.kubernetes.io/managed-by: agentgateway-portal` and
  ConfigMaps named `vk-<name>.v<revision>`. It needs Kubernetes 1.30 or later.
