# agentgateway-portal chart

Installs agentgateway-portal: one Deployment (two replicas by default, one of them holding the
leader Lease for the cleanup loop), three Services, RBAC, a NetworkPolicy, a PodDisruptionBudget,
optionally a ServiceMonitor, and optionally the AgentgatewayPolicies of a Gateway listener.

Every key of the values is described in `values.schema.json`.

## Before installing

- A Postgres database and a Secret in the release namespace with its connection string
  (`database.existingSecret`, key `url`).
- An OpenID Connect client of the portal with the redirect URL `<publicURL>/auth/callback` and a
  Secret with its client secret (`oidc.existingSecret`, key `client-secret`). The admin claim
  (`oidc.adminClaim`, default `realm_access.roles`) is read from the ID token: with Keycloak, add a
  mapper that puts the realm roles into the ID token.
- agentgateway 1.8 or later in Kubernetes mode with its CRDs.

## Services

| Service | Port | Content |
|---|---|---|
| `<fullname>` | 8080 | UI, `/api/v1`, `/auth` |
| `<fullname>-otlp` | 4318 | OTLP/HTTP `/v1/logs`, the journal intake; no authentication |
| `<fullname>-metrics` | 9090 | `/metrics`, `/healthz`, `/readyz` |

The NetworkPolicy admits the OTLP port only from `networkPolicy.ingress.otlp` (the agentgateway
proxy or the collector) and the metrics port only from `networkPolicy.ingress.metrics`; with
either list empty, no one reaches that port. Egress is DNS, the API server, Postgres and the
identity provider; an empty peer list there allows the port to any address. Give the API server
by the addresses of its endpoints (`kubectl get endpointslices -n default -l
kubernetes.io/service-name=kubernetes`): a policy sees the address behind the Service.

## RBAC

A Role in the keys namespace (Secrets and ConfigMaps: get, list, watch, create, update, patch,
delete; Leases; Events) and a ClusterRole that reads AgentgatewayModels and AgentgatewayPolicies.
Anyone who can write Secrets in the keys namespace can create keys the gateway accepts; keep that
right to the portal and cluster admins.

## Gateway policies (`gatewayPolicy.enabled`)

Off by default. When on, the chart renders two AgentgatewayPolicies in the keys namespace that
target `gateway.name`, listener `gateway.listener`:

- `<gateway.policyName>`: `apiKeyAuthentication` with the key selector (mode
  `gatewayPolicy.apiKeyMode`, default `Strict`), the authorization rule with the action `Require`
  `("*" in apiKey.models || llm.requestModel in apiKey.models) && request.startTime < timestamp(apiKey.expires)`,
  and a global rate limit with the descriptor `virtual_key = apiKey.name`, unit `Tokens`, cost
  `int(math.round(llm.cost.total * <keys.unitsPerEuro>.0))` and the `limitOverride`
  `{"unit": "month", "requestsPerUnit": int(apiKey.monthly_budget_units)}`. Optional
  descriptors count requests and tokens per minute with the key's `requests_per_minute` and
  `tokens_per_minute`; a key without them gets `unlimited`. A response transformation refuses a
  virtual-key call to a model the gateway cannot price: when the response of a call that is not
  streamed has no `llm.costRates` (the model has no entry with rates in the price catalog), it
  answers 403 with the JSON error `model_not_priced` in place of the model's answer. A model meant
  to be free needs an entry with the price 0; its calls pass and are recorded with 0 €.
- `<gateway.policyName>-access-log`: the access log of the listener as OTLP/HTTP to
  `<fullname>-otlp` on `/v1/logs`, with the attributes of `gatewayPolicy.accessLog.attributes`,
  by default the caller attributes and the cost per direction of `docs/gateway.md`.

Rules that come with them:

- A policy targets a Gateway of its own namespace, and `secretSelector` reads Secrets of the
  policy's namespace only. `gateway.namespace` must therefore be the keys namespace; the chart
  refuses to render otherwise.
- AgentgatewayPolicies merge field by field, and `traffic.rateLimit`, `traffic.transformation`,
  `frontend.accessLog` and `frontend.http` are one field each. These policies own
  `traffic.apiKeyAuthentication`, `traffic.authorization`, `traffic.transformation`,
  `traffic.rateLimit` and `frontend.accessLog` of the listener: another policy on the same
  listener that sets one of them replaces or is replaced by this one. Put every rate limit,
  transformation and access log attribute of that listener here, or leave the template off and
  add the snippets to your own policies.
- The key policy sets `strategy.inheritance: Override`, so a traffic policy on an HTTPRoute of the
  listener cannot replace the fields it sets (key check, authorization, transformation, rate
  limit), and its rule is a `Require` rule, which must hold whatever `Allow` rules other policies
  add. Tried on kind with 1.8.1: a route policy with the Allow rule `true` and a global rate limit
  of its own let an expired generation, a model the key does not name and a key over its budget
  through without both settings (200 each); `Require` alone refused the first two (403) but not
  the third; with both, the budget held as well (429). The access log policy is a frontend policy,
  which targets only a Gateway and takes no inheritance strategy; routes cannot change it.
- `accessLog.otlp.attributes` stays unset: once set, it replaces the attributes for the export.
- The refusal of models without a price runs on the response: agentgateway 1.8 looks the model
  up in the price catalog only after the upstream answered (`LLMContext::from_llm_info` in
  `crates/agentgateway/src/cel/types.rs`), and no request-phase CEL variable holds the catalog.
  The upstream has served, and may have billed, the refused call. A streamed call is not refused:
  its response starts before the usage is known, and its CEL context has no catalog (read in
  `process_streaming`, `crates/agentgateway/src/llm/mod.rs`, at v1.8.1, not tried). A key with
  `*` or with a model missing from the catalog can still stream from it unpriced.
- The rate limit service must know the domain and the descriptors; the per-key limits come from
  `limitOverride`.

The rendered policies pass the CRDs' schemas and CEL rules of agentgateway 1.8.0 (checked with a
server-side dry run against envtest). `mise run test:kind` installs them on a running agentgateway
1.8.0 and 1.8.1 on kind and checks keys, models, expiry, budget, prices, revocation and the access
log through the gateway.

## Checks

`hack/validate-chart.sh` runs `helm lint --strict` and `kubeconform -strict` on the output of each
`ci/*-values.yaml`, the agentgateway resources against schemas built from
`internal/gateway/testdata/crds` by `hack/crd-schemas.ts`.
