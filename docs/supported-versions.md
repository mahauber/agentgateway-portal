# Supported versions

The versions of the systems around the portal that a release supports, and how that support is
tested. A supported version is one for which bug reports are accepted and fixed; the second table
shows which of them the tests cover. Other versions may work but are not checked. Dropping a supported version is a minor release (see [compatibility.md](compatibility.md)).

As of 2026-12-23, for release 0.4.1:

| System | Supported | Notes |
|---|---|---|
| agentgateway, Kubernetes mode | 1.8.0, 1.8.1 | The design asks for >= 1.8.0; the journal reads the cache token attributes that 1.8.0 writes into its access log. 1.8.1 (2026-12-01, the newest release) changes only the packaging of the CRD chart and three fixes outside the CRDs and the access log, read in its release notes. Both run end to end on kind (`mise run test:kind`) |
| Kubernetes | 1.37 | The tests run the API server 1.37.0 through envtest; the binary is built with client-go 0.37. agentgateway 1.8.1 is built with client-go 0.37.1 (its `go.mod`, read) |
| Gateway API | v1.7.0 | The portal reads the AgentgatewayPolicy and AgentgatewayModels of one Gateway listener and lists the HTTPRoutes of that listener (`gateway.networking.k8s.io/v1`) to find route policies that override the key policy. agentgateway 1.8.1 is built against Gateway API v1.7.0 (its `go.mod`, read) |
| PostgreSQL | 18, 19 | The journal's tests run against `postgres:18.7` and `postgres:19.0` (`mise run test:db 18`, `mise run test:db 19`). Older majors are not tested |
| Apache Superset, for the assets of `superset/assets` | 6.1.0 | The asset import format and the chart queries of 6.1.0; tested with the image `apache/superset:6.1.0-dev` on the Superset Kubernetes Operator 0.4.0 (API `v1alpha1`), which only the test uses ([superset.md](superset.md)) |

## How support is tested

| agentgateway | Kubernetes | Gateway API | PostgreSQL | Test | Since |
|---|---|---|---|---|---|
| 1.8.0 CRDs (`AgentgatewayPolicy`, `AgentgatewayModel`) | 1.37.0 (envtest) | v1.7.0 CRD `HTTPRoute` | none | `mise run test`: key writes and gateway reads against the API server with the CRDs of `internal/gateway/testdata/crds/`; the chart's RBAC and admission policy with the keys service and the gateway checker as the portal's service account (`test/chart`) | 2026-12-11 |
| none | none | none | 18.7, 19.0 | `mise run test:db <major>`, in CI on pull requests that change Go code and weekly (`ci.yml`, job `test-db` as a matrix over both): journal, FOCUS view and export against a throwaway container | 19.0: 2026-12-11; 18.7: 2026-12-12 |
| 1.8.0 | kind, by hand | not recorded | none | the facts in [ADR-001](decisions/ADR-001-keys-as-labelled-secrets-without-a-crd.md): key Secrets reach the gateway within a second, `limitOverride` reads key metadata, `secretSelector` reads the policy's namespace only | 2026-12-11, once |
| 1.8.0, 1.8.1 (images pinned by digest in `test/versions`, charts of the same version) | 1.37.0 (kind 0.33.0, one node) | v1.7.0, standard channel | 19.0 | `mise run test:kind`, in CI on pull requests that change Go code or the chart and weekly (`ci.yml`, job `kind`): keys issued through the API authenticate at the gateway; models, expiry, budget `limitOverride` and revocation hold, also against a route policy that allows everything; a model without a price passes, does not count on the budget and is recorded at 0 marked unpriced, a free one is recorded at 0; the access log reaches the journal with the cost per direction and the FOCUS 1.5 export | 2026-12-11 |
| 1.8.1, the newest of `test/versions` | 1.37.0 (kind 0.33.0, one node) | v1.7.0, standard channel | 19.0 | `mise run test:kind -- --superset`, in CI on pull requests that change `superset/`, its test, the FOCUS views (`internal/focus/`) or `test/versions/`, and weekly (`ci.yml`, job `kind-superset`): additionally Superset 6.1.0 (`apache/superset:6.1.0-dev`, stage `superset` of `test/versions`) on the Superset Kubernetes Operator 0.4.0 (chart and image pinned by digest in `hack/superset-kind.ts`); the role `focus_reader` reads the FOCUS views and not the journal, sign-in through OIDC maps the `groups` claim to roles, the assets import through `POST /api/v1/assets/import/`, every chart of the dashboard answers its saved query, and the charts "Cost per key" and "Calls without a price" equal the view | 2026-12-14 |

A version leaves the "Supported" table above only with a release that says so in `CHANGELOG.md`.

## Updating this page

The tested versions live in `test/versions`: `Dockerfile` holds the newest supported image of
PostgreSQL, the kind node and the agentgateway controller and proxy, `older.txt` the older
supported ones. The scripts, the hooks and the CI matrices read them through `hack/versions.sh`;
the envtest version is the minor of the kind node (`1.37.x`).

- Dependabot reads `test/versions/Dockerfile` weekly and opens a pull request with the new tag and
  digest of a newer version, the two agentgateway images together. That pull request runs the Go
  tests with the envtest of the node's minor, `test-db` for each PostgreSQL major, `test-offline`
  and the kind test for each agentgateway version.
- When it passes and the old version stays supported, move the old line into `older.txt` in that
  pull request; otherwise the old version leaves the tests. Then change the tables above.
- A new agentgateway release also needs its CRDs in `internal/gateway/testdata/crds/` before the
  envtest tests cover it, and a new kind node may need a newer `kind` in `mise.toml`.
- Dropping a version: delete its line from `older.txt` with a release that says so in
  `CHANGELOG.md`.
- Superset and Bun, used only by `mise run test:kind -- --superset`, are the stages `superset` and
  `bun` of `test/versions/Dockerfile`; Dependabot proposes new tags of them like of the others,
  keeping the suffixes `-dev` and `-distroless`, and the pull request runs the job `kind-superset`.
- curl and rclone, the images of the example CronJob ([focus-export.md](focus-export.md)), are the
  stages `curl` and `rclone` and stand in `focus-export/cronjob.yaml` too; a test fails when the two
  differ. Dependabot is set up to move both files in one pull request, which runs the kind test. Name
  the new versions in `CHANGELOG.md`, since operators copy the file.
- A new Superset Kubernetes Operator release: move the chart digest and the operator image digest
  in `SUPERSET` of `hack/superset-kind.ts` by hand, since Dependabot does not read that file, run
  `mise run test:kind -- --superset`, then change the tables above.
