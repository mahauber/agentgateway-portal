# ADR-001: Keys as labelled Secrets without a CRD

## Status

Accepted

Note of 2026-12-16: Postgres also holds the audit log of budget amounts, whose amounts are
ConfigMaps ([ADR-016](ADR-016-budget-amounts-in-configmaps-rendered-for-the-rate-limit-service.md)).

Amended by [ADR-026](ADR-026-export-and-erasure-of-a-person.md) on 2026-12-23: the retention and the
erasure of a person rewrite the people in revisions, and an erasure those in the key Secrets. What was done and when
stays.

Note of 2026-12-22 (issue [#223](https://github.com/mahauber/agentgateway-portal/issues/223), RFC
[#221](https://github.com/mahauber/agentgateway-portal/issues/221)): the threat model below says
that every `/api/v1` route refuses without the admin claim. That no longer holds for the routes
under `/api/v1/me`, which every signed-in person may call for their own data, keys and budget requests
([ADR-014](ADR-014-mine-a-read-only-page-for-every-signed-in-person.md),
[ADR-015](ADR-015-owners-keep-their-keys-on-mine.md),
[ADR-022](ADR-022-budget-requests-and-raises-at-the-counter.md)). One table in the server names them
and the routes the read-only roles reader and cost reader may read
([ADR-024](ADR-024-read-only-roles-beside-admin.md), which adds those roles to the actors below);
every other route, one the table does not name included, is for admins only.

## Date

2026-12-11

## Context

agentgateway in Kubernetes mode authenticates consumers with virtual keys through the
`apiKeyAuthentication` of an AgentgatewayPolicy, but offers no way to manage those keys besides
writing Kubernetes objects by hand. In issue #2665 (July 2026) its maintainers said that a
writable UI is not planned for Kubernetes mode and that analytics is not on the roadmap; Solo
Enterprise sells both commercially. The portal fills that gap for admins: issue, edit, rotate,
revoke and expire keys, and record what each key spends.

Where the keys live decides how many components the portal needs, who can change a key, and
what the gateway trusts. The following was verified on a kind cluster with agentgateway 1.8.0 on
2026-12-11:

- A new labelled Secret, a metadata change and a deletion take effect at the gateway within about
  one second, without a restart.
- Foreign labels and annotations on a key Secret are ignored.
- A `limitOverride` on a global rate limit descriptor reads key metadata
  (`'{"unit":"minute","requestsPerUnit": int(apiKey.limit)}'`: 3 calls, then 429, although the
  rate limit service's config said 1000).
- `apiKeyAuthentication.secretSelector` reads Secrets only from the policy's namespace.
- A policy reads keys from exactly one of `secretRef`, `secretSelector` and `configMapSelector`.
- A Secret entry is a data key of any name whose value is JSON
  `{"keyHash":"sha256:<hex>","metadata":{…}}`; a raw `key` is also accepted in Secrets.

## Decision

- **Labelled Secrets are the source of truth for keys.** Each key generation is one Secret
  `vk-<name>-<generation>` in the policy's namespace, carrying the selector label, the hash of
  the key value and its metadata (models, expiry, cost centre, budget and limits). The gateway
  reads them through `secretSelector`; the portal reads and writes the same objects. The raw key
  is never stored.
- **Revisions are ConfigMaps** `vk-<name>.v<N>` beside the Secrets, without the selector label or
  the hash, one per write action, refused and failed actions included. The revision is written
  before the Secret and completed after it.
- **One process.** The portal serves the UI and API, takes the OTLP access log for the journal
  and runs the cleanup loop in a single binary and image. There is no CRD and no separate
  controller.
- **controller-runtime** provides the cached client, restricted to the keys namespace, and leader
  election through a Lease, so that only one replica runs the cleanup loop. Writes use
  `resourceVersion` for optimistic concurrency.
- **Go**, not Rust.

Postgres holds the journal and the sessions only.

## Alternatives considered

### A VirtualKey CRD with a controller

- Pros: schema validation and status in the API server, `kubectl get virtualkeys`, a familiar
  operator pattern.
- Cons: the gateway still reads Secrets, so the controller would render a Secret per key and the
  same data would exist twice. Installing and upgrading a CRD needs cluster-admin rights and a
  conversion story for every schema change. A second component to run, watch and secure.
- Rejected: the labelled Secret already is the format the gateway reads, and the verified facts
  above show that changes reach the gateway in about a second without one.

### Postgres as the key store

- Pros: one store for keys, journal and audit; transactions across key and revision.
- Cons: the gateway in Kubernetes mode reads keys from Secrets or ConfigMaps only, so the portal
  would have to sync every key into a Secret anyway, and a failed sync leaves the two stores
  disagreeing about which keys are valid. A database outage would block key changes although the
  gateway does not need the database.
- Rejected: two sources of truth for the one thing that decides access.

### The key store of agentgateway's standalone mode

- Rejected: the product targets agentgateway in Kubernetes mode, where the AgentgatewayPolicy
  reads keys from Kubernetes objects; a store of the standalone mode does not reach that policy.

### LiteLLM or another gateway with built-in key management

- Pros: key management and spend tracking exist there today.
- Cons: they replace the gateway rather than complement it; an agentgateway user would run two
  gateways or migrate.
- Rejected: the product exists for clusters that run agentgateway.

### Rust

- Pros: the language of agentgateway itself.
- Cons: controller-runtime, client-go and envtest, which the Kubernetes side relies on, are Go;
  the journal to be ported from the platform's portal is Go with its tests.
- Rejected by the owner.

## Consequences

- Whoever can write Secrets in the keys namespace can create keys the gateway accepts, past the
  portal. The portal lists such Secrets as "not from portal" and does not edit them. RBAC on that
  namespace is part of the security of the product.
- The portal lists Secrets by label, but RBAC cannot grant `list` by label: its service account
  reads every Secret of the keys namespace. Its writes are narrowed to its own names by a
  ValidatingAdmissionPolicy in the chart; the Gateway's TLS certificate belongs in another
  namespace, referenced through a ReferenceGrant.
- A policy on an HTTPRoute of the listener can replace the key policy's fields for that route or
  widen its authorization. The portal reports such policies; it cannot refuse them.
- The keys namespace must be the namespace of the AgentgatewayPolicy; one portal instance serves
  one policy namespace.
- Revisions are only as tamper-proof as the RBAC on the ConfigMaps; they are an audit trail for
  admins, not evidence against cluster admins.
- The portal cannot merge its settings into an existing AgentgatewayPolicy (`traffic.rateLimit`
  and `frontend.http` are one field each): it owns the policy of a listener, or the operator adds
  the documented snippets.
- Expiry is enforced by the gateway's authorization rule
  (`request.startTime < timestamp(apiKey.expires)`). Without that rule an expired key works until
  the cleanup loop deletes its Secret (`keys.removeAfter`, default 30 days).
- There is no schema in the API server: the portal validates every key it writes, and tests with
  envtest cover all writes, concurrent edits included.
- A rotated key keeps its `metadata.name`, so budget counter and journal caller carry over.

## Threat model

### Assets

| Asset | Where | What matters |
|---|---|---|
| Key values | Shown once in the create or rotate response; nowhere else | Confidentiality: a key spends its budget on any allowed model |
| Key hashes and metadata | Key Secrets in the keys namespace | Integrity: models, expiry and budget decide what a key may do. The hash of 256 random bits does not reveal the key |
| Revisions | ConfigMaps in the keys namespace | Integrity of the audit trail |
| Journal | Postgres | Integrity: costs per caller and the FOCUS export are billed on it. Confidentiality: who used which model and how much |
| Sessions | Postgres | A stolen admin session can issue keys |
| OIDC client secret, database credentials | Secrets of the portal's release | Access to the identity provider's client and to the journal |
| Other Secrets of the keys namespace | The keys namespace, which is the Gateway's | Confidentiality and integrity: the Gateway's TLS private key lives there unless it is referenced from another namespace through a ReferenceGrant; a `kubernetes.io/service-account-token` Secret created there would hold a token of any ServiceAccount of the namespace |
| The key policy's fields on each route | AgentgatewayPolicies on the listener and on its HTTPRoutes | Integrity: the key check, the authorization rule (models, expiry) and the budget descriptors must apply to every route of the listener |

### Actors

| Actor | Can | Mitigations | Accepted risk |
|---|---|---|---|
| Admin (admin claim in the OIDC token) | Issue, edit, rotate and revoke keys; read audit and costs; export FOCUS | Limits `keys.maxLifetime` and `keys.maxMonthlyBudget`; every action leaves a revision with the actor; an admin never sees an existing key value | An admin is trusted to issue keys within the limits |
| Non-admin employee (valid OIDC sign-in, no admin claim) | Sign in | Every `/api/v1` route refuses without the admin claim, tested per route for admin, non-admin and anonymous; the claim is read from the verified token; CSRF protection on writes (`SameSite=Lax` cookie, `Origin` check, custom header) | None known |
| Anyone with Secret write in the keys namespace | Create, change or delete key Secrets directly, also with a raw `key`; change or delete revisions | RBAC: only the portal's service account and cluster admins should hold it; the portal lists unmanaged key Secrets as "not from portal" | Such a principal is as powerful as an admin of the portal and is not audited by it |
| Anyone who can write AgentgatewayPolicies in a namespace with an HTTPRoute on the listener | Replace the key check (`apiKeyAuthentication`) or the budget and per-minute limits (`rateLimit.global`) for that route, or add an `Allow` rule that admits keys outside their models or after their expiry; agentgateway 1.8.0 merges traffic fields by attachment point with the route last and collects authorization rules from every level (read in its source, see the chart's README) | The portal reports such policies as `warnings` of `/api/v1/gateway` and in the key list; `strategy.inheritance: Override` on the key policy locks its fields against route policies (read in source, not tried) | The portal does not prevent them; GRPCRoutes, ListenerSets, policies on the whole Gateway and other policies on the listener are not reported |
| Anything that can reach the OTLP port | Write journal rows for any caller, which falsifies costs and the FOCUS export | NetworkPolicy admits `:4318` only from the collector or the gateway; malformed records are refused (fuzzed decoder) | No authentication on the OTLP intake in v1 |
| Whoever can `kubectl port-forward` to the portal pod | Reach every port past the NetworkPolicy | The UI and API still need an OIDC session or a bearer JWT with the admin claim | The OTLP port is open to them; port-forward rights in the portal's namespace count as admin-equivalent |
| The portal's own process, if compromised | Everything its service account can do: list every Secret and ConfigMap of the keys namespace with its data; create, update and delete key Secrets and revisions; take the Lease; read AgentgatewayModels, AgentgatewayPolicies and HTTPRoutes cluster-wide; write the journal | RBAC without `get`, `watch` and `patch` on Secrets and ConfigMaps, limited to the keys namespace and its Lease; the chart's ValidatingAdmissionPolicy admits writes of the service account only to `Opaque` Secrets `vk-<name>-<generation>` labelled `app.kubernetes.io/managed-by: agentgateway-portal` and ConfigMaps `vk-<name>.v<revision>`, old and new object alike, so it cannot overwrite the TLS Secret, adopt a hand-made key or create a token Secret (tested in envtest); TLS certificates in another namespace through a ReferenceGrant; distroless static image, nonroot, read-only root file system; govulncheck and gosec in every check run | A compromise of the portal can issue keys and edit or revoke the portal's keys, and reads every other Secret of the keys namespace. With `admissionPolicy.enabled: false`, or on Kubernetes before 1.30, it can also write any Secret or ConfigMap there |

### Key handling

- Key values come from `crypto/rand` (32 bytes) and are stored only as SHA-256 hashes. Without a
  salt this is sound for 256-bit random values; it would not be for chosen passwords.
- The create and rotate responses carry `Cache-Control: no-store`; key values are never logged.
- A revoke deletes every generation's Secret; the gateway stops accepting the key within about
  one second (verified on kind).
- Rotation leaves the old generation valid until its new expiry (overlap of 0 to 14 days); a
  leaked key is revoked, not rotated.
- Note of 2026-12-14 (issue #116, pull request #117): the overlap can now end early. "Revoke
  previous key" (`POST /api/v1/keys/{name}/revoke-previous`) sets the expiry of every older
  generation to now and writes a `previous_revoked` revision; the gateway refuses the previous key
  value from then on through the expiry rule of the key policy, while the current one keeps
  working. A leaked previous key therefore no longer needs a revoke of the whole key; a leaked
  current key still does. Without the expiry rule the previous key works until the cleanup loop
  deletes its Secret, as described under Consequences.
