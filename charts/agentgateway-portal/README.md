# agentgateway-portal chart

Installs agentgateway-portal: one Deployment (two replicas by default, one of them holding the
leader Lease for the cleanup loop), three Services, RBAC, a NetworkPolicy, a PodDisruptionBudget,
optionally a ServiceMonitor, a ValidatingAdmissionPolicy for the portal's own writes, and optionally
the AgentgatewayPolicies of a Gateway listener.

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

Install from the registry with one of them as the start of your values:

```bash
helm install agentgateway-portal oci://ghcr.io/mahauber/charts/agentgateway-portal \
  --version 0.1.0 -n agentgateway-portal -f values.yaml
```

The chart runs the image `ghcr.io/mahauber/agentgateway-portal` of its own version (an empty
`image.tag` takes the chart's `appVersion`). Each release signs the chart and the image keyless
with cosign;
[SECURITY.md](https://github.com/mahauber/agentgateway-portal/blob/main/SECURITY.md#verifying-a-release)
says how to verify them.

## Services

| Service | Port | Content |
|---|---|---|
| `<fullname>` | 8080 | UI, `/api/v1`, `/auth` |
| `<fullname>-otlp` | 4318 | OTLP/HTTP `/v1/logs`, the journal intake; no authentication |
| `<fullname>-metrics` | 9090 | `/metrics`, `/healthz`, `/readyz` |

The NetworkPolicy admits the OTLP port only from `networkPolicy.ingress.otlp` (the agentgateway
proxy or the collector) and the metrics port only from `networkPolicy.ingress.metrics`; with
either list empty, no one reaches that port. Egress is DNS, the API server, Postgres and the
identity provider. While `networkPolicy.enabled` is true, the schema requires at least one peer
each in `networkPolicy.egress.apiServer.cidrs`, `.postgres.to` and `.oidc.to`; the chart has no
default for them and never allows a port to any address unless a peer says so, such as an
`ipBlock` of `0.0.0.0/0` for an identity provider on the internet. Give the API server by the
addresses of its endpoints (`kubectl get endpointslices -n default -l
kubernetes.io/service-name=kubernetes`): a policy sees the address behind the Service. Name an
in-cluster Postgres or identity provider by `namespaceSelector` and `podSelector`, not by an
`ipBlock` of the pod network: whether an `ipBlock` matches pod addresses depends on the network
plugin. Cilium, for one, matches neither pods nor nodes by CIDR unless its
`policy-cidr-match-mode` says so, which also affects an API server on the cluster's own nodes
(Cilium's documentation, not tried).

## RBAC

| Object | Resources | Verbs | Used for |
|---|---|---|---|
| Role in the keys namespace | `secrets`, `configmaps` | list, create, update, delete | key Secrets and revision ConfigMaps, read through the API server, not a cache |
| | `leases` | get, create, update | leader election |
| | `events` (core and `events.k8s.io`) | create, patch | leader election events |
| ClusterRole | `agentgatewaymodels` | list | the models of the listener |
| | `agentgatewaypolicies` | get, list | the status of the key policy; the policies on the listener's routes |
| | `httproutes` (`gateway.networking.k8s.io`) | list | the routes of the listener |

There is no `get`, `watch` or `patch` on Secrets: the portal lists them by label and never reads
one by name. `list` still returns every Secret of the namespace with its data, so the portal's
service account can read whatever else lives there. Anyone who can write Secrets in the keys
namespace can create keys the gateway accepts; keep that right to the portal and cluster admins.

### Admission policy (`admissionPolicy.enabled`)

On by default. A ValidatingAdmissionPolicy with its binding, both named
`<release namespace>-<fullname>`, applies to create, update and delete of Secrets and ConfigMaps
by the portal's service account only (`matchConditions` on
`system:serviceaccount:<release namespace>:<service account>`), in every namespace, and admits:

- Secrets named `vk-<name>-<generation>` (`^vk-[a-z0-9-]+-[0-9]+$`) of type `Opaque` with the
  label `app.kubernetes.io/managed-by: agentgateway-portal`;
- ConfigMaps named `vk-<name>.v<revision>` (`^vk-[a-z0-9-]+[.]v[0-9]+$`).

On update both the old and the new object must pass, on delete the old one. A compromised portal
can therefore not overwrite or delete the Gateway's TLS Secret or another Secret of the
namespace, adopt a hand-made key Secret, or create a `kubernetes.io/service-account-token` Secret
for a ServiceAccount of the namespace. It still reads them (`list`) and still writes keys within
its own names. The policy needs Kubernetes 1.30 or later (`admissionregistration.k8s.io/v1`) and
an installer that may create cluster-scoped admission objects; switch it off only where neither
holds. `failurePolicy` is `Fail`: an expression that cannot be evaluated refuses the write.
`test/chart` checks the refusals and runs the keys service against the rendered RBAC and policy in
envtest.

### TLS certificates in another namespace

The key policy must live in the Gateway's namespace, so by default the Gateway's TLS Secret does
too, and the portal's `list` on Secrets reads its private key. Keep the certificate in a namespace
of its own and let the Gateway reference it there with a ReferenceGrant:

```yaml
apiVersion: gateway.networking.k8s.io/v1beta1
kind: ReferenceGrant
metadata:
  name: ai-gateway-certificate
  namespace: gateway-certificates
spec:
  from:
    - group: gateway.networking.k8s.io
      kind: Gateway
      namespace: ai-gateway
  to:
    - group: ""
      kind: Secret
      name: ai-gateway-tls
```

and in the Gateway's listener `tls.certificateRefs: [{name: ai-gateway-tls, namespace:
gateway-certificates}]`. agentgateway 1.8.0 resolves such a reference only when a ReferenceGrant
allows it (`buildTLS` in `controller/pkg/agentgateway/translator/conversion.go` at tag
v1.8.0, read, not tried). cert-manager then writes the certificate into that namespace, not the
keys namespace.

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
- AgentgatewayPolicies merge field by field, and `traffic.rateLimit.global`, `traffic.transformation`,
  `frontend.accessLog` and `frontend.http` are one field each. These policies own
  `traffic.apiKeyAuthentication`, `traffic.authorization`, `traffic.transformation`,
  `traffic.rateLimit` and `frontend.accessLog` of the listener: another policy on the same
  listener that sets one of them replaces or is replaced by this one. Put every rate limit,
  transformation and access log attribute of that listener here, or leave the template off and
  add the snippets to your own policies.
  `traffic.authorization` is collected from every policy instead; the key policy's rule is a
  `Require` rule, so another `Allow` rule on the listener or the Gateway cannot admit past it.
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

### Policies on the listener's routes

The key policy of this chart sets `strategy.inheritance: Override` and a `Require` rule, which close
what follows (tried on kind, see above). Policies of your own that carry the key check can be undone
by a policy on an HTTPRoute of the listener for that route unless they do the same. How agentgateway 1.8.0 combines traffic policies, read in
its source at tag v1.8.0 and not tried against a running gateway:

- The proxy visits the policies on the Gateway, its ListenerSet, the listener and the Service, then
  those on the route and its rules, and within one attachment point the newest first. Each field
  is taken from the last policy that sets it (`Store::route_policies` in
  `crates/agentgateway/src/store/binds.rs`, `RequestPolicy::merge_with_inheritance` in
  `crates/agentgateway/src/store/policy.rs`). A route policy that sets `apiKeyAuthentication` or
  `rateLimit.global` therefore replaces the key check or the budget and per-minute descriptors on
  that route; of two policies on the listener, the older one wins.
- `rateLimit.local` and `rateLimit.global` become separate policies
  (`processRateLimitPolicy` in `controller/pkg/agentgateway/plugins/traffic_plugin.go`) and are
  merged as separate fields: a route policy with only a local limit leaves the descriptors alone.
- `authorization` is not replaced: the rules of every level are collected into one set
  (`Store::route_policies`), in which any matching `Deny` refuses, every `Require` must hold, and
  then any matching `Allow` admits (`RuleSets::validate` in
  `crates/agentgateway/src/http/authorization.rs`; an unset `action` is `Allow`,
  `TranslateAuthorization` in `traffic_plugin.go`). A route policy with an `Allow` rule thus admits
  a key outside its models or after its expiry when its own expression holds; `Require` and `Deny`
  only narrow. An `Allow` rule on the whole Gateway widens the same way.
- `strategy.inheritance: Override` on a policy locks each field it sets against more specific
  policies and stops collecting authorization rules after it (`merge_with_inheritance`,
  `translatePolicyInheritance` in `traffic_plugin.go`). The key policy of this chart does not set
  it; on your own key policy it keeps route policies from changing the three fields.
- An `authorization` in the `policies` of an AgentgatewayModel is checked by the model router on
  its own, besides the route's rules (`model_authorized` in
  `crates/agentgateway/src/llm/model_router.rs`), so it only narrows. AgentgatewayModel policies
  have no key check or rate limit.

The portal reports every AgentgatewayPolicy that targets an HTTPRoute attached to the listener
(through `targetRefs` or `targetSelectors`, a route rule included) and sets
`traffic.apiKeyAuthentication`, `traffic.rateLimit.global` (also under `conditional`) or
`traffic.authorization` with action `Allow`, as `warnings` of `GET /api/v1/gateway` and below the
gateway line of the key list. With `strategy.inheritance: Override` on the key policy it reports
none. It does not look at GRPCRoutes, ListenerSets, policies on a Service or on the whole Gateway,
or other policies on the listener.

## Checks

`hack/validate-chart.sh` runs `helm lint --strict` and `kubeconform -strict` on the output of each
`ci/*-values.yaml` and `examples/*-values.yaml`, the agentgateway resources against schemas built from
`internal/gateway/testdata/crds` by `hack/crd-schemas.ts`. It also checks that the NetworkPolicy of
`ci/minimal-values.yaml` has no `0.0.0.0/0`, and that the schema refuses an empty
`apiServer.cidrs`, `postgres.to` or `oidc.to` while the NetworkPolicy is enabled and accepts them
while it is disabled.
