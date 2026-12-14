# Supported versions

The versions of the systems around the portal that a release supports, and how that support is
tested. A supported version is one for which bug reports are accepted and fixed; the second table
shows which of them the tests cover. Other versions may work but are not checked. Dropping a supported version is a minor release (see [compatibility.md](compatibility.md)).

As of 2026-12-11, for release 0.1.0:

| System | Supported | Notes |
|---|---|---|
| agentgateway, Kubernetes mode | 1.8.0, 1.8.1 | The design asks for >= 1.8.0; the journal reads the cache token attributes that 1.8.0 writes into its access log. 1.8.1 (2026-12-01, the newest release) changes only the packaging of the CRD chart and three fixes outside the CRDs and the access log, read in its release notes. Both run end to end on kind (`mise run test:kind`) |
| Kubernetes | 1.37 | The tests run the API server 1.37.0 through envtest; the binary is built with client-go 0.37. agentgateway 1.8.1 is built with client-go 0.37.1 (its `go.mod`, read) |
| Gateway API | v1.7.0 | The portal reads the AgentgatewayPolicy and AgentgatewayModels of one Gateway listener and lists the HTTPRoutes of that listener (`gateway.networking.k8s.io/v1`) to find route policies that override the key policy. agentgateway 1.8.1 is built against Gateway API v1.7.0 (its `go.mod`, read) |
| PostgreSQL | 18, 19 | The journal's tests run against `postgres:18.7` and `postgres:19.0` (`mise run test:db 18`, `mise run test:db 19`). Older majors are not tested |

## How support is tested

| agentgateway | Kubernetes | Gateway API | PostgreSQL | Test | Since |
|---|---|---|---|---|---|
| 1.8.0 CRDs (`AgentgatewayPolicy`, `AgentgatewayModel`) | 1.37.0 (envtest) | v1.7.0 CRD `HTTPRoute` | none | `mise run test`: key writes and gateway reads against the API server with the CRDs of `internal/gateway/testdata/crds/`; the chart's RBAC and admission policy with the keys service and the gateway checker as the portal's service account (`test/chart`) | 2026-12-11 |
| none | none | none | 18.7, 19.0 | `mise run test:db <major>`, in CI on pull requests that change Go code and weekly (`ci.yml`, job `test-db` as a matrix over both): journal, FOCUS view and export against a throwaway container | 19.0: 2026-12-11; 18.7: 2026-12-12 |
| 1.8.0 | kind, by hand | not recorded | none | the facts in [ADR-001](decisions/ADR-001-keys-as-labelled-secrets-without-a-crd.md): key Secrets reach the gateway within a second, `limitOverride` reads key metadata, `secretSelector` reads the policy's namespace only | 2026-12-11, once |
| 1.8.0, 1.8.1 (charts and images pinned by digest in `hack/kind.ts`) | 1.37.0 (kind 0.33.0, one node) | v1.7.0, standard channel | 19.0 | `mise run test:kind`, in CI on pull requests that change Go code or the chart and weekly (`ci.yml`, job `kind`): keys issued through the API authenticate at the gateway; models, expiry, budget `limitOverride` and revocation hold, also against a route policy that allows everything; a model without a price passes, does not count on the budget and is recorded at 0 marked unpriced, a free one is recorded at 0; the access log reaches the journal with the cost per direction and the FOCUS 1.5 export | 2026-12-11 |

A version leaves the "Supported" table above only with a release that says so in `CHANGELOG.md`.

## Updating this page

- A new agentgateway release: put its CRDs into the tests, add its controller and proxy digests to
  `VERSIONS` in `hack/kind.ts` and the version to the matrix of the job `kind` in `ci.yml`, run both, then
  add it here.
- A new Kubernetes minor: move the envtest version in the `go-test` and `chart-test` hooks of
  `.pre-commit-config.yaml`, in `hack/test-offline.sh` and in the skip message of
  `internal/kubetest` together, then here.
- A new PostgreSQL major or patch release: add or move its image, pinned by digest, in
  `hack/test-db.sh` and the major in the matrix of the job `test-db` in `ci.yml`, run both, then
  here.
