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

## Examples

Two values files in `examples/` cover the usual setups; the chart check renders both and
validates the output. They are in the chart package too (`helm pull --untar`). Names, namespaces
and addresses in them are placeholders: replace the Secrets, the issuer, the Gateway, the peers of
the NetworkPolicy and the API server address `192.0.2.10/32` with those of the cluster.

- [`examples/gateway-policy-values.yaml`](https://github.com/mahauber/agentgateway-portal/blob/main/charts/agentgateway-portal/examples/gateway-policy-values.yaml):
  the portal with the chart's AgentgatewayPolicies on a listener of its own, `virtual-keys` of
  the Gateway `agentgateway`, and budgets and per-minute limits counted by the rate limit service
  `ratelimit`. Use it when the virtual keys can have a listener that no other policy configures:
  the chart's policies then own its key authentication, authorization, rate limit and access log.
- [`examples/portal-only-values.yaml`](https://github.com/mahauber/agentgateway-portal/blob/main/charts/agentgateway-portal/examples/portal-only-values.yaml):
  the portal alone, `gatewayPolicy.enabled: false`. Use it when the listener already has policies
  that set those fields, such as people with JWTs and keys on one listener or rate limits of its
  own. `gateway.policyName` names the installation's policy with `apiKeyAuthentication`, which the
  portal checks. That installation adds to its own policies what the chart would render (see
  Gateway policies below): the key selector, the rule for models and expiry, the budget
  descriptor, and the access log to `<fullname>-otlp` with every attribute of
  [docs/gateway.md](https://github.com/mahauber/agentgateway-portal/blob/main/docs/gateway.md).

From the first release on, install from the registry with one of them as the start of your values:

```bash
helm install agentgateway-portal oci://ghcr.io/mahauber/charts/agentgateway-portal \
  --version <version> -n agentgateway-portal -f values.yaml
```

Each release signs the chart keyless with cosign;
[SECURITY.md](https://github.com/mahauber/agentgateway-portal/blob/main/SECURITY.md#helm-chart)
says how to verify it.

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
  `gatewayPolicy.apiKeyMode`, default `Strict`), the authorization rule
  `("*" in apiKey.models || llm.requestModel in apiKey.models) && request.startTime < timestamp(apiKey.expires)`,
  and a global rate limit with the descriptor `virtual_key = apiKey.name`, unit `Tokens`, cost
  `int(math.round(llm.cost.total * <keys.unitsPerEuro>.0))` and the `limitOverride`
  `{"unit": "month", "requestsPerUnit": int(apiKey.monthly_budget_units)}`. Optional
  descriptors count requests and tokens per minute with the key's `requests_per_minute` and
  `tokens_per_minute`; a key without them gets `unlimited`.
- `<gateway.policyName>-access-log`: the access log of the listener as OTLP/HTTP to
  `<fullname>-otlp` on `/v1/logs`, with the attributes of `gatewayPolicy.accessLog.attributes`,
  by default the caller attributes and the cost per direction of `docs/gateway.md`.

Rules that come with them:

- A policy targets a Gateway of its own namespace, and `secretSelector` reads Secrets of the
  policy's namespace only. `gateway.namespace` must therefore be the keys namespace; the chart
  refuses to render otherwise.
- AgentgatewayPolicies merge field by field, and `traffic.rateLimit`, `frontend.accessLog` and
  `frontend.http` are one field each. These policies own `traffic.apiKeyAuthentication`,
  `traffic.authorization`, `traffic.rateLimit` and `frontend.accessLog` of the listener: another
  policy on the same listener that sets one of them replaces or is replaced by this one. Put
  every rate limit and every access log attribute of that listener here, or leave the template
  off and add the snippets to your own policies.
- `accessLog.otlp.attributes` stays unset: once set, it replaces the attributes for the export.
- The rate limit service must know the domain and the descriptors; the per-key limits come from
  `limitOverride`.

The rendered policies pass the CRDs' schemas and CEL rules of agentgateway 1.8.0 (checked with a
server-side dry run against envtest); they were not tried against a running gateway.

## Checks

`hack/validate-chart.sh` runs `helm lint --strict` and `kubeconform -strict` on the output of each
`ci/*-values.yaml` and `examples/*-values.yaml`, the agentgateway resources against schemas
built from `internal/gateway/testdata/crds` by `hack/crd-schemas.ts`.
