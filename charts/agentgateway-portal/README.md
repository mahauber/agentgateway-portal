# agentgateway-portal chart

Installs Portal for agentgateway: one Deployment (two replicas by default, one of them holding the
leader Lease for the cleanup loop), three Services, RBAC, a NetworkPolicy, a PodDisruptionBudget,
optionally a ServiceMonitor and a PrometheusRule, a ValidatingAdmissionPolicy for the portal's own
writes, and optionally the AgentgatewayPolicies of a Gateway listener. The documentation of the
portal is at <https://mahauber.github.io/agentgateway-portal/>.

![The portal's key list with invented sample data: virtual keys with status, cost centre, models, budget used this month, expiry and last call](https://raw.githubusercontent.com/mahauber/agentgateway-portal/v0.5.0/docs/images/keys.webp)

## Before installing

- A Postgres database and a Secret in the release namespace with its connection string
  (`database.existingSecret`, key `url`).
- An OpenID Connect client of the portal with the redirect URL `<publicURL>/auth/callback` and a
  Secret with its client secret (`oidc.existingSecret`, key `client-secret`). The admin claim
  (`oidc.adminClaim`, default `realm_access.roles`) is read from the ID token: with Keycloak, add a
  mapper that puts the realm roles into the ID token. `oidc.roles` gives people and tools that only
  read a role of their own, reader or cost reader
  ([docs/install.md](https://github.com/mahauber/agentgateway-portal/blob/main/docs/install.md#roles)).
  For the page My usage, the portal and the gateway
  must trust the same issuer and the provider must give a person the same subject in the portal's
  ID token and in the token the gateway checks (Keycloak's default; not with pairwise subjects). A
  key owned by a group shows for a person whose groups claim (`oidc.groupsClaim`, default `groups`)
  carries the owner's group exactly, case and every `/` included; enter it in the
  key form's "Group as the groups claim carries it" exactly as the claim carries it. With Keycloak, the group name or, with `Full group path` on the groups mapper, the path such as
  `/platform/search`; Entra ID, the group's object ID, or its name when the app registration emits
  `sAMAccountName` or cloud group names; AD FS, the value its group claim rule emits, such as
  `EXAMPLE\Search Team`.
  The e-mail address of a sign-in names the person for key owners of the kind `person`
  and becomes a new key's default owner only when the token says it is verified:
  `oidc.emailVerifiedClaim` (default `email_verified`) must be `true` or `"true"`. Keycloak sends
  `email_verified` (`true` once the address is verified or an admin marks it so). Entra ID sends
  no such claim: add the optional claim `xms_edov` (and `email`) to the app registration and set
  `oidc.emailVerifiedClaim: xms_edov`. AD FS sends none either: emit one with a claim rule, or,
  where only admins set the `mail` attribute, set `oidc.trustUnverifiedEmail: true`, which takes
  the address when the claim is missing. Without a verified address the person is known by
  subject and issuer.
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
  --version 0.3.0 -n agentgateway-portal -f values.yaml
```

The chart runs the image `ghcr.io/mahauber/agentgateway-portal` of its own version, pinned by
digest. The release workflow builds the image and packages the chart in one run: it sets
`image.digest` of the published chart to the index digest of the image it built, scanned and
signed in that run, the digest in the release asset `image-digest.txt`, and names that image as
`ghcr.io/mahauber/agentgateway-portal:<version>@<digest>` in the annotation
`artifacthub.io/images`. The `values.yaml` in the repository leaves `image.digest` empty. The
Deployment names the image as `<repository>:<tag>@<digest>`, and containerd pulls such a
reference by its digest alone (`ParseDockerRef` in `internal/cri/server/images/image_pull.go` of
containerd v2.4.3, read, not tried), whatever the tag says. To run another tag, set
`image.digest` to that image's digest, or to `""` to pull by tag alone (an empty `image.tag` takes
the chart's `appVersion`). Each release signs the chart and the image keyless with cosign;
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
| Role in the keys namespace of each further gateway of this cluster (`gateways` without `kubeconfigSecret`) | `secrets`, `configmaps` | list, create, update, delete | its key Secrets and revision ConfigMaps |
| ClusterRole | `agentgatewaymodels` | list | the models of the listener |
| | `agentgatewaypolicies` | get, list | the status of the key policy; the policies on the listener's routes |
| | `httproutes` (`gateway.networking.k8s.io`) | list | the routes of the listener |
| | `tokenreviews` (`authentication.k8s.io`), only while `journal.intake.auth.collectors` lists one without `cluster` | create | the ServiceAccount tokens of OpenTelemetry Collectors at the OTLP intake |

There is no `get`, `watch` or `patch` on Secrets: the portal lists them by label and never reads
one by name. `list` still returns every Secret of the namespace with its data, so the portal's
service account can read whatever else lives there: no other credentials belong in the keys
namespace. The portal keeps no Secret or ConfigMap in a cache; it reads them from the API server
when it needs them. Anyone who can write Secrets in the keys
namespace can create keys the gateway accepts; keep that right to the portal and cluster admins.

A gateway in another cluster (`gateways` with `kubeconfigSecret`) gets its rights there from a
ServiceAccount of that cluster, not from this chart; see
[docs/remote-gateways.md](https://github.com/mahauber/agentgateway-portal/blob/main/docs/remote-gateways.md)
and `hack/remote-gateway.sh`.

### Admission policy (`admissionPolicy.enabled`)

On by default. A ValidatingAdmissionPolicy with its binding, both named
`<release namespace>-<fullname>`, applies to create, update and delete of Secrets and ConfigMaps
by the portal's service account only (`matchConditions` on
`system:serviceaccount:<release namespace>:<service account>`), in every namespace, and admits:

- Secrets named `vk-<name>-<generation>` (`^vk-[a-z0-9-]+-[0-9]+$`) of type `Opaque` with the
  label `app.kubernetes.io/managed-by: agentgateway-portal`;
- ConfigMaps named `vk-<name>.v<revision>` (`^vk-[a-z0-9-]+[.]v[0-9]+$`);
- with `budgets.enabled`, the ConfigMaps `budget-amounts-<gateway>` and
  `budget-ratelimit-<gateway>` in their namespaces, created or updated with the label
  `app.kubernetes.io/managed-by: agentgateway-portal` and never deleted; on update only the new
  object must pass, so that the portal takes over one made by hand or by Helm.

On update both the old and the new object must pass, on delete the old one. A compromised portal
can therefore not overwrite or delete the Gateway's TLS Secret or another Secret of the
namespace, adopt a hand-made key Secret, or create a `kubernetes.io/service-account-token` Secret
for a ServiceAccount of the namespace. It still reads them (`list`) and still writes keys within
its own names. The policy needs Kubernetes 1.30 or later (`admissionregistration.k8s.io/v1`) and
an installer that may create cluster-scoped admission objects; switch it off only where neither
holds. `failurePolicy` is `Fail`: an expression that cannot be evaluated refuses the write.
Switched off, only RBAC limits the portal: Kubernetes cannot limit `create` by name, so it may then
create any Secret in the keys namespace and any ConfigMap there and in the namespaces of
`budgets.namespace` and `budgets.rateLimit.namespace`, and update the budget ConfigMaps without the
label; the budgets work as before. `test/chart` checks the refusals and runs the keys service against the rendered RBAC and policy in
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

## Several gateways (`gateways`)

`gateway` and `keys.namespace` describe the gateway `default` in the portal's own cluster. Each
entry of `gateways` adds one more, in this cluster or, with a `kubeconfigSecret`, in another one;
the UI then shows a gateway switch. The chart writes the list into the ConfigMap
`<fullname>-gateways` and mounts each kubeconfig Secret whole, so the files it names beside it,
such as the token, are read from there.
[docs/remote-gateways.md](https://github.com/mahauber/agentgateway-portal/blob/main/docs/remote-gateways.md)
shows the values, the objects of a remote cluster and its policies. The chart renders the
AgentgatewayPolicies of `gatewayPolicy` for the default gateway only; its access log policy sets
the attribute `portal.gateway` to `"default"`.

## Gateway policies (`gatewayPolicy.enabled`)

Off by default. When on, the chart renders two AgentgatewayPolicies in the keys namespace that
target `gateway.name`, listener `gateway.listener`, and a third while `throttle` is offered:

- `<gateway.policyName>`: `apiKeyAuthentication` with the key selector (mode
  `gatewayPolicy.apiKeyMode`, default `Strict`), the authorization rule with the action `Require`
  `("*" in apiKey.models || llm.requestModel in apiKey.models) && request.startTime < timestamp(apiKey.expires)`,
  and a global rate limit with the descriptor `virtual_key = apiKey.name`, unit `Tokens`, cost
  `int(math.round(llm.cost.total * <keys.unitsPerCurrencyUnit>.0))` and a `limitOverride` of the key's
  `monthly_budget_units` per month, or of 4,294,967,295 units for a key whose `budget_mode` is
  `soft` or `throttle`. Optional descriptors count requests and tokens per minute with the key's
  `requests_per_minute` and `tokens_per_minute`; a key without them gets `unlimited`. While
  `keys.budgetModes` offers `throttle`, two more descriptors of unit `Requests` throttle a key in
  that mode once its budget is used up: `gatewayPolicy.rateLimit.throttleDescriptor` per minute
  with the key's `throttle_requests_per_minute`, and the budget descriptor again with a cost of 0.
  With `gatewayPolicy.rateLimit.organisationBudget.enabled`, a descriptor with one fixed value
  (`<organisationBudget.descriptor> = "all"`, unit `Tokens`, the same cost, no override) counts
  every call on the organisation-wide budget, whose amount the portal renders
  (`budgets`, `docs/budgets.md`); the template then adds the policy to `budgets.policies`.
- `<gateway.policyName>-retry-after`: in the phase `PreRouting`, a response transformation that
  sets `Retry-After` of a throttled key's 429 to `x-ratelimit-reset`, the end of the minute;
  agentgateway 1.8 would say the end of the month. Every other answer keeps its header. It owns
  `traffic.transformation` of the listener's `PreRouting` phase.
- `<gateway.policyName>-access-log`: the access log of the listener as OTLP/HTTP to
  `<fullname>-otlp` on `/v1/logs`, with the attributes of `gatewayPolicy.accessLog.attributes`,
  by default the caller attributes and the cost per direction of `docs/gateway.md`, and for each
  name of `keys.metadataNames` the attribute `portal.tags.<name>` with the expression
  `apiKey.tags["<name>"]`, the key's metadata, which the journal records and the FOCUS export
  writes as the tag `agentgateway/<name>`. Unless `gatewayPolicy.accessLog.callerNameClaim` is
  empty, it adds `portal.caller_name` with that claim of the caller's token
  (`jwt["preferred_username"]` by default), the name the page Usage shows for each person and application.
  Unless `people.idClaim` is `sub`, it adds `portal.person` with that claim (`jwt["oid"]` for
  `oid`), the id under which the journal records people and applications and My usage finds them.
- With `gatewayPolicy.accessLog.tokenSecret`, the AgentgatewayBackend `<fullname>-otlp` in the keys
  namespace, a static backend at the OTLP Service `<fullname>-otlp`, and the AgentgatewayPolicy
  `<gateway.policyName>-otlp-token` with `backend.auth.secretRef` on it: the access log goes to
  that backend and carries the default gateway's token for the OTLP intake (`journal.intake.auth`,
  [Sender credentials](https://github.com/mahauber/agentgateway-portal/blob/main/docs/gateway.md#sender-credentials)).
  The Secret, with the token under the key `Authorization`, comes from `hack/otlp-token.ts`.
  Before `journal.intake.auth.enabled`, set `AGW_BACKEND_REF_GRANT_MODE=route-and-policy` on the
  agentgateway controller: under its default `route`, a policy of another namespace may reference
  that backend without a ReferenceGrant.
- A ReferenceGrant from the AgentgatewayPolicies of the keys namespace for every reference of these
  policies to another namespace, so that they work whether or not the agentgateway controller runs
  with `AGW_BACKEND_REF_GRANT_MODE=route-and-policy`: `<fullname>-otlp-<keys namespace>` in the
  release namespace for the OTLP Service `<fullname>-otlp` while `gatewayPolicy.accessLog.tokenSecret`
  is empty and the namespaces differ, and `<fullname>-ratelimit-<keys namespace>` in
  `gatewayPolicy.rateLimit.backendRef.namespace` for the rate limit Service while that names another
  namespace. Helm creates the latter in a namespace the release does not own, so the installing user
  needs to be allowed to create ReferenceGrants there; the portal's own ServiceAccount needs nothing
  new.

Rules that come with them:

- A policy targets a Gateway of its own namespace, and `secretSelector` reads Secrets of the
  policy's namespace only. `gateway.namespace` must therefore be the keys namespace; the chart
  refuses to render otherwise.
- AgentgatewayPolicies merge field by field, and `traffic.rateLimit.global`, `frontend.accessLog`
  and `frontend.http` are one field each. These policies own `traffic.apiKeyAuthentication`,
  `traffic.authorization`, `traffic.rateLimit` and `frontend.accessLog` of the listener: another
  policy on the same listener that sets one of them replaces or is replaced by this one. Put every
  rate limit and access log attribute of that listener here, or leave the template off and add the
  snippets to your own policies.
  `traffic.authorization` is collected from every policy instead; the key policy's rule is a
  `Require` rule, so another `Allow` rule on the listener or the Gateway cannot admit past it.
- The key policy sets `strategy.inheritance: Override`, so a traffic policy on an HTTPRoute of the
  listener cannot replace the fields it sets (key check, authorization, rate limit), and its rule
  is a `Require` rule, which must hold whatever `Allow` rules other policies add. Tried on kind
  with 1.8.1: a route policy with the Allow rule `true` and a global rate limit of its own let an
  expired generation, a model the key does not name and a key over its budget through without both
  settings (200 each); `Require` alone refused the first two (403) but not the third; with both,
  the budget held as well (429). The access log policy is a frontend policy, which targets only a
  Gateway and takes no inheritance strategy; routes cannot change it.
- `accessLog.otlp.attributes` stays unset: once set, it replaces the attributes for the export.
- A model without an entry in agentgateway's model catalog costs nothing: budgets do not count its
  calls, and the journal records them at 0 marked as unpriced (the tag `agentgateway/unpriced` in
  the FOCUS export). Set a price for every model a key may call; give a deliberately free model an
  explicit price of 0. A key calls only the models it names, but a key with `*` also calls every
  model added to the listener later, priced or not.
- The rate limit service must know the domain and the descriptors; the per-key limits come from
  `limitOverride`.
- With `budgets.enabled`, the portal writes the ConfigMaps `budget-amounts-<gateway>` and
  `budget-ratelimit-<gateway>`, which the chart grants it by name and its admission policy admits
  with the portal's managed-by label only; the chart renders `budget-defaults-<gateway>` from
  `budgets.defaults`. Neither of the portal's ConfigMaps belongs in Git: an Argo CD or Flux
  application of this chart must not prune them. The rate limit service mounts
  `budget-ratelimit-<gateway>` as `docs/budgets.md` describes, and keeps its local cache off
  (`LOCAL_CACHE_SIZE_IN_BYTES=0`, its default): a counter over its limit in that cache keeps
  refusing calls until the month ends, even after a raise lowered it.
- Budget modes (`keys.budgetModes`, by default all three while this template is on): `soft` works
  with any rate limit service. `throttle` needs
  envoyproxy/ratelimit from commit `e91c104` (2026-11-21) on, with `quota_mode: true` on the
  descriptor keys `budgetDescriptor` and `throttleDescriptor` in its configuration; without it a
  throttled key is refused like a hard one once its budget is used up. The portal cannot see the
  rate limit service's configuration or image, so it does not warn about either; check both before
  offering `throttle`, or set `keys.budgetModes: [hard, soft]`. `docs/gateway.md`, "Budget
  modes", has the configuration, how to check the service, and what was read and tried.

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
  `translatePolicyInheritance` in `traffic_plugin.go`). The key policy of this chart sets it; on
  your own key policy it keeps route policies from changing the three fields as well.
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

## Alert on calls without a price (`prometheusRule.enabled`)

The PrometheusRule holds one alert, `AgentgatewayPortalUnpricedCalls`. It fires when the journal
received model calls without a price in the last 15 minutes and that stayed true for
`prometheusRule.for` (default 5 minutes):

```promql
sum by (namespace, job) (increase(journal_records_unpriced_total{namespace="<release namespace>", job="<fullname>-metrics"}[15m])) > 0
```

It reads the series that the chart's ServiceMonitor scrapes, whose job is the metrics Service;
enable `serviceMonitor` with it, or the alert never sees a series. A model meant to be free has
the price 0 in the gateway's catalog: its calls are priced at 0 and never counted. Every call
counted comes from a model without a price, either one that never had one or one that lost it,
for example because agentgateway fell back to its built-in catalog
([docs/gateway.md](https://github.com/mahauber/agentgateway-portal/blob/main/docs/gateway.md#a-price-catalog-that-fails-to-parse)).
The counter has no model label; the portal's cost page names the models that lost their price,
and the key pages show which models of a key had calls without one; with `alerts.adminChannel`
the portal also sends each such model to that channel once a month.

## Alerts (`alerts`)

`alerts.channels` defines channels by name: a signed webhook, a Slack incoming webhook, a Teams
webhook of the Workflows app or e-mail through SMTP, with its URL and, for a webhook, its signing
key, or for e-mail its SMTP server and optional credentials, from a Secret in the release
namespace. The chart mounts each as a file of its own and lists the channels in the ConfigMap
`<fullname>-alert-channels`; the UI and the API show names only. A key chooses one channel or none
and gets its budget thresholds, its expiry, its due rotations and the end of a rotation's overlap
there; `alerts.adminChannel` gets the models that lost their price and is not offered to keys. The
pods reach the channels only through `networkPolicy.egress.alerts`, which adds the SMTP ports of
e-mail channels to `ports`. The leader deletes alerts whose latest try is older than
`alerts.retentionMonths` (default 13).

```yaml
alerts:
  channels:
    - name: search-team
      type: slack
      url:
        secretKeyRef:
          name: agentgateway-portal-alerts
          key: search-team-url
    - name: platform-admins
      type: webhook
      url:
        secretKeyRef:
          name: agentgateway-portal-alerts
          key: admins-url
      signingKey:
        secretKeyRef:
          name: agentgateway-portal-alerts
          key: admins-signing-key
    - name: ops-mail
      type: email
      host: smtp.example.org
      port: 587
      from: portal@example.org
      to: [ops@example.org, oncall@example.org]
      tls: starttls
      username:
        secretKeyRef:
          name: agentgateway-portal-alerts
          key: mail-username
      password:
        secretKeyRef:
          name: agentgateway-portal-alerts
          key: mail-password
  adminChannel: platform-admins
networkPolicy:
  egress:
    alerts:
      to:
        - ipBlock:
            cidr: 0.0.0.0/0
            except: [10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16]
      ports: [443, 587]
```

The rules, the webhook's body and its signature check, and the Slack, Teams and e-mail setup are
in [docs/alerts.md](https://github.com/mahauber/agentgateway-portal/blob/main/docs/alerts.md).
Operations alerts on the metrics stay in Alertmanager, such as the PrometheusRule above.

## Checks

`hack/validate-chart.sh` runs `helm lint --strict` and `kubeconform -strict` on the output of each
`ci/*-values.yaml` and `examples/*-values.yaml`, the agentgateway resources against schemas built from
`internal/gateway/testdata/crds` by `hack/crd-schemas.ts`. It also checks that the NetworkPolicy of
`ci/minimal-values.yaml` has no `0.0.0.0/0`, and that the schema refuses an empty
`apiServer.cidrs`, `postgres.to` or `oidc.to` while the NetworkPolicy is enabled and accepts them
while it is disabled. `test/chart` renders the PrometheusRule, checks it with `promtool check rules`
and runs `promtool test rules` against series that rise, stay flat or belong to another job.

## Values

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| replicaCount | int | `2` | Pods of the portal. One holds the leader Lease and runs the cleanup loop; all serve. Above 1, the chart renders a PodDisruptionBudget. |
| image | object | see below | The portal's image, pinned by tag and digest. |
| image.repository | string | `"ghcr.io/mahauber/agentgateway-portal"` | Image repository. |
| image.tag | string | the chart's `appVersion` | Image tag; empty takes the chart's `appVersion`. |
| image.digest | string | the digest of the release's image; empty in the repository | Image digest (`sha256:` and 64 hex digits), appended to the tag to run exactly that image; empty pulls by tag alone. A released chart sets it to the digest of the image signed in the same release; to run another tag, set it to that image's digest or to empty. |
| image.pullPolicy | string | `"IfNotPresent"` | Image pull policy: `Always`, `IfNotPresent` or `Never`. |
| imagePullSecrets | list | `[]` | Pull secrets of the pod, as `name` references to Secrets in the release namespace. |
| publicURL | string | `""` | Origin under which browsers reach the portal (`PORTAL_URL`), scheme and host without a path. Required. Writes must come from it; cookies are Secure when it is https. |
| currency | string | `"USD"` | ISO 4217 code of the currency of every gateway's price catalog, in capital letters (`CURRENCY`). Costs, budgets, alerts and `BillingCurrency` of the FOCUS export are in it; nothing is converted, and the currency is not stored with the data, so a change relabels past months. Choose it once at installation. `USD` matches agentgateway's built-in model catalog. |
| logFormat | string | `"json"` | Log format (`LOG_FORMAT`): `json` or `text`. |
| hstsMaxAge | string | `""` | `Strict-Transport-Security` max-age as a duration, such as `8760h`; `0s` sends none; empty sends one year when `publicURL` is https and none otherwise (`HSTS_MAX_AGE`). |
| sessionMaxAge | string | `"10h"` | Longest session as a duration, at least `1m`; a session also ends with the identity provider's session and is never extended (`SESSION_MAX_AGE`). |
| database | object | see below | Postgres of the journal and the sessions. |
| database.existingSecret | string | `""` | Secret in the release namespace that holds the connection string. Required. |
| database.key | string | `"url"` | Key of the connection string in that Secret. |
| database.migrationTimeout | string | `"1h"` | Longest time the database migrations at start may take, the wait for another pod's migration included, as a duration of at least `1m`; a pod whose migrations take longer exits and starts again (`DATABASE_MIGRATION_TIMEOUT`). |
| oidc | object | see below | OpenID Connect sign-in (authorization code flow with PKCE) and bearer tokens of tools. |
| oidc.issuer | string | `""` | Issuer URL of the identity provider, an absolute http or https URL (`OIDC_ISSUER`). Required. |
| oidc.clientId | string | `""` | Client id of the portal (`OIDC_CLIENT_ID`). Required. |
| oidc.existingSecret | string | `""` | Secret in the release namespace that holds the client secret. Required. |
| oidc.key | string | `"client-secret"` | Key of the client secret in that Secret. |
| oidc.redirectURL | string | `publicURL` + `/auth/callback` | Redirect URL registered at the provider; empty takes `publicURL` + `/auth/callback` (`OIDC_REDIRECT_URL`). |
| oidc.scopes | list | `["openid","profile","email"]` | Scopes of the sign-in; must contain `openid` (`OIDC_SCOPES`). |
| oidc.adminClaim | string | `"realm_access.roles"` | Dotted path into the ID token's claims, or a bearer token's, whose value (a string or a list of strings) must hold `adminValue` (`OIDC_ADMIN_CLAIM`). |
| oidc.adminValue | string | `"platform-admin"` | Value of `adminClaim` that makes an admin (`OIDC_ADMIN_VALUE`). |
| oidc.roles | object | see below | Roles beside admin, which only read. A person holds every role whose value matches, from the next sign-in on. |
| oidc.roles.reader | object | see below | Reads everything an admin reads, people's names, single calls and the audit log included. |
| oidc.roles.reader.claim | string | `adminClaim` | Claim, or dotted path, that must hold `value`; empty takes `adminClaim`. Refused without a `value` (`OIDC_READER_CLAIM`). |
| oidc.roles.reader.value | string | `""` | Value that makes a reader, matched exactly; empty gives the role to nobody (`OIDC_READER_VALUE`). |
| oidc.roles.costReader | object | see below | Reads the cost data, the FOCUS export and the budgets. |
| oidc.roles.costReader.claim | string | `adminClaim` | Claim, or dotted path, that must hold `value`; empty takes `adminClaim`. Refused without a `value` (`OIDC_COST_READER_CLAIM`). |
| oidc.roles.costReader.value | string | `""` | Value that makes a cost reader, matched exactly; empty gives the role to nobody (`OIDC_COST_READER_VALUE`). |
| oidc.nameClaim | string | `"preferred_username"` | Claim, or dotted path, shown as the actor in the UI and in revisions; the subject when missing (`OIDC_NAME_CLAIM`). |
| oidc.groupsClaim | string | `"groups"` | Claim, or dotted path, of the ID token, or a bearer token's, whose value (a string or a list of strings) names the person's groups. The page My usage lists the keys whose owner is a group with exactly one of these values, case and every slash included (`OIDC_GROUPS_CLAIM`). |
| oidc.emailVerifiedClaim | string | `"email_verified"` | Claim, or dotted path, of the ID token, or a bearer token's, that says whether its `email` is verified; the address names the person (a key owner of the kind person) only when this claim is `true` or `"true"`. Keycloak: `email_verified`; Entra ID: `xms_edov`, added as an optional claim of the app registration (`OIDC_EMAIL_VERIFIED_CLAIM`). |
| oidc.trustUnverifiedEmail | bool | `false` | Take the `email` claim also when `emailVerifiedClaim` is missing, for providers that send no verification and whose admins alone set the address, such as AD FS. A claim that is `false` still drops the address (`OIDC_TRUST_UNVERIFIED_EMAIL`). |
| oidc.bearerAudience | string | `""` | Audience a bearer token of a tool must carry for the read-only API (GET and HEAD), such as the FOCUS export; empty refuses bearer tokens (`OIDC_BEARER_AUDIENCE`). Must differ from `clientId`: the portal refuses to start when both are equal, and refuses every bearer whose audience holds `clientId`. |
| people | object | see below | How the portal and the gateway name a person. |
| people.idClaim | string | `"sub"` | Claim, or dotted path, that names a person the same in the gateway's and the portal's tokens (`OIDC_PERSON_CLAIM`). The portal reads it from the ID token at sign-in and finds the person's calls and own budgets on My usage under it. Any other value than `sub` makes the chart's access log policy add it as the attribute `portal.person`, which the journal records as the caller of people and applications instead of `jwt.sub`; a gateway's own access log policy adds the same attribute. Entra ID: `oid`, since its `sub` differs per app registration. A budget policy's entry of the person must read the same claim, such as `default(jwt.oid, jwt.sub)`. Its value must never change or pass to another person, so not `email` or `preferred_username`. Calls recorded before a change stay under the old id. |
| keys | object | see below | Virtual keys as labelled Secrets. |
| keys.namespace | string | the release namespace | Namespace of the key Secrets, revisions and the leader Lease; must be the AgentgatewayPolicy's. Empty takes the release namespace (`KEYS_NAMESPACE`). |
| keys.selector | object | see below | Label the policy's `secretSelector` matches (`KEYS_SELECTOR`). |
| keys.selector.key | string | `"agentgateway-portal.dev/key"` | Label key. |
| keys.selector.value | string | `"true"` | Label value. |
| keys.maxLifetime | string | `"8760h"` | Latest expiry of a key from now, a duration of at least `24h`, for new keys and edits of the expiry; keys that expire later, as after lowering it, are listed in the key list's attention box (`KEYS_MAX_LIFETIME`). |
| keys.defaultMonthlyBudget | string | `"500"` | Monthly budget in `currency` that the new-key dialog suggests, a decimal string; positive and not above `maxMonthlyBudget` (`KEYS_DEFAULT_MONTHLY_BUDGET`). |
| keys.maxMonthlyBudget | string | `""` | Highest monthly budget of a key in `currency`, a decimal string; empty sets no limit (`KEYS_MAX_MONTHLY_BUDGET`). |
| keys.rotationOverlapDays | list | `[0,1,7,14]` | Days the old key keeps working after a rotation, offered in the rotate dialog, which preselects 7 when listed and the first entry otherwise (`KEYS_ROTATION_OVERLAP_DAYS`). |
| keys.rotationIntervalDays | list | `[30, 90, 180]`, those within `maxLifetime` | Days after which a key's rotation falls due, offered in the key forms besides none. A key with an interval shows "rotation due" in the key list and on its page once its current generation is that old, the cleanup loop records an audit row `rotation_due` once per generation, and the gauge `keys_rotation_due` counts such keys; the portal does not rotate by itself. Each must be at most `maxLifetime`, or the chart refuses to render. Empty offers 30, 90 and 180 days, those of them within `maxLifetime` (`KEYS_ROTATION_INTERVAL_DAYS`). |
| keys.budgetModes | list | `[hard, soft, throttle]` with `gatewayPolicy.enabled`, else `[hard]` | Budget modes offered for a key: `hard` refuses calls once the monthly budget is used up, `soft` never refuses calls for the budget and only warns, `throttle` lets calls go on at the key's requests per minute once the budget is used up. Empty offers all three while `gatewayPolicy.enabled` renders the key policy, and `hard` alone for an installation that keeps its own policies. `throttle` needs `quota_mode` on the budget and throttle descriptors in the rate limit service (chart README); while it is offered, the chart's key policy renders the throttle descriptors. The first entry is what the new-key form preselects (`KEYS_BUDGET_MODES`). |
| keys.defaultThrottleRequestsPerMinute | int | `2` | Requests per minute the new-key form suggests for a key in the budget mode `throttle` (`KEYS_DEFAULT_THROTTLE_REQUESTS_PER_MINUTE`). |
| keys.budgetWarnings | list | `[80,100]` | Shares of a key's monthly budget in percent, ascending, at which the portal warns: the key list and the key page mark the key, and the gauge `keys_budget_warning` counts the keys at each threshold (`KEYS_BUDGET_WARNINGS`). |
| keys.metadataNames | list | `[]` | Names of the metadata a key may carry, each 1 to 32 characters of `a-z`, `0-9` and `_`, starting with a letter, at most 16; not `caller`, `caller_kind`, `client`, `cost_center`, `gateway` or `unpriced`. The key forms offer one field per name; a key's metadata goes into its Secret (`apiKey.tags`), the access log, the journal and the FOCUS tags `agentgateway/<name>`. Empty offers none (`KEYS_METADATA_NAMES`). |
| keys.removeAfter | string | `"720h"` | How long after its expiry a key generation is deleted, a duration (`KEYS_REMOVE_AFTER`). |
| keys.auditRetentionMonths | int | `13` | Months the audit log is kept: key revisions, budget audit rows, budget requests, raises and the records of person exports and ended erasures (`AUDIT_RETENTION_MONTHS`). The newest revision of each key name and its newest successful one stay, without the people in them once the key has no Secret; the current month and the newest row of each budget amount in force stay. |
| keys.unitsPerCurrencyUnit | int | `100000` | Budget units per unit of `currency` in the key metadata and the rate limit cost expression (`BUDGET_UNITS_PER_CURRENCY_UNIT`). A key stores its budget in units, so a change rescales the budgets of existing keys. |
| gateway | object | see below | The Gateway, listener and AgentgatewayPolicy whose keys the portal manages: the default gateway, named `default` in the API, the journal and FOCUS, in the portal's own cluster. |
| gateway.displayName | string | `""` | Name of the default gateway in the UI's gateway switch, which shows with more than one gateway, and in `SubAccountName` of the FOCUS 1.5 export (`GATEWAY_DISPLAY_NAME`); empty shows `default`. At most 255 bytes of UTF-8, checked at start; the schema counts 255 characters. |
| gateway.policyName | string | `"agentgateway-portal-keys"` | Name of the AgentgatewayPolicy with `apiKeyAuthentication` in the keys namespace (`GATEWAY_POLICY_NAME`); with `gatewayPolicy.enabled`, the chart renders it under this name. |
| gateway.namespace | string | `""` | Namespace of the Gateway (`GATEWAY_NAMESPACE`). Required. |
| gateway.name | string | `""` | Name of the Gateway (`GATEWAY_NAME`). Required. |
| gateway.listener | string | `""` | Listener (`sectionName`) of the Gateway; empty means the whole Gateway (`GATEWAY_LISTENER`). |
| gateway.modelNamespace | string | `""` | Namespace of the AgentgatewayModels offered to keys; empty lists every namespace (`GATEWAY_MODEL_NAMESPACE`). |
| gateway.baseURL | string | `""` | Public OpenAI base URL of the gateway, shown with the keys; empty shows a placeholder (`GATEWAY_BASE_URL`). |
| gateways | list | `[]` | Further gateways beside `gateway`, in this cluster or in another one (docs/remote-gateways.md). Each has a `name` (1 to 32 characters of a-z, 0-9 and `-`, not `default`; it names the gateway in the API, in the journal and in the FOCUS tag `agentgateway/gateway`, so keep it), a `displayName` (the gateway switch and `SubAccountName` of FOCUS 1.5, at most 255 bytes, its name when empty), `keysNamespace`, `gatewayNamespace`, `gatewayName`, and optionally `listener`, `modelNamespace`, `baseURL`, `policyName` (default `gateway.policyName`) and `kubeconfigSecret` (`name` and `key`, default `kubeconfig`), a Secret in the release namespace with the kubeconfig of another cluster; without it the gateway is in this cluster and the chart grants the portal its keys namespace. Its access log policy adds the attribute `portal.gateway` with the gateway's name. Key settings, the selector and the limits are those of `keys`. A gateway in this cluster may carry `budgets` with the keys of the top-level `budgets`, its namespaces defaulting to its `keysNamespace`. |
| budgets | object | see below | Monthly budgets of people, cost centres, tiers, models and the organisation for the gateway `gateway`, beyond keys (ADR-016, docs/budgets.md): the portal reads the budget descriptors of `policies`, keeps the amounts set in it in the ConfigMap `budget-amounts-default` and renders them with `defaults` into the rate limit service's ConfigMap `budget-ratelimit-default` (`BUDGETS_FILE`). |
| budgets.enabled | bool | `false` | Control the budgets. |
| budgets.namespace | string | `""` | Namespace of the ConfigMaps `budget-amounts-default` and `budget-defaults-default`; empty is the keys namespace. |
| budgets.portalManaged | bool | `true` | Let admins set amounts in the portal; false applies `defaults` only and shows every amount read-only. |
| budgets.policies | list | `[]` | AgentgatewayPolicies, each a `namespace` and a `name`, whose global rate limit descriptors of unit `Tokens` with a `cost` and without a `limitOverride` are the budget dimensions; all must send to the same domain and rate limit service. At least one while `enabled` is true; `gatewayPolicy.rateLimit.organisationBudget` adds the key policy. |
| budgets.entries | object | `{}` | What each descriptor entry name means: `journal`, what its value is (`caller` for the person's subject, `cost_center` as in the journal, `model`, `tier` or `organisation`), and `label` in the UI. The entry of `caller` is the person's: an amount never names it. |
| budgets.defaults | list | `[]` | Amounts from Git, each a `descriptor` (its entry names), `values` (of its first entries, none for every value) and `amount` in `currency`, rendered into the ConfigMap `budget-defaults-default`; an amount set in the portal for the same descriptor and values takes precedence. |
| budgets.alerts | object | `{}` | Alerts of the budgets that many share, the organisation's and each cost centre's and model's (docs/alerts.md), by budget, its entry names joined by `/` as the page Budgets shows them: a `channel` of `alerts.channels`, and `thresholds`, shares of an amount in percent, ascending, at most 10. A budget without a channel alerts to `alerts.adminChannel`, one without thresholds at `alerts.budgetThresholds`; `thresholds: []` sends none. |
| budgets.rateLimit | object | see below | The rate limit service. |
| budgets.rateLimit.namespace | string | `""` | Namespace of the rendered ConfigMap `budget-ratelimit-default`, the rate limit service's; empty is the keys namespace. |
| budgets.rateLimit.address | string | `""` | gRPC address `host:port` at which the portal asks for the amounts it rendered; empty takes the policies' `backendRef`. Name a headless Service to ask every replica. |
| journal | object | see below | Retention of the journal and limits of its OTLP intake. |
| journal.eventRetentionMonths | int | `1` | Calendar months (UTC) of single calls kept before the current one (`JOURNAL_EVENT_RETENTION_MONTHS`). At 1 the journal keeps the current and the whole previous month, the months it still accepts records for; within the first hour of a month the month before them is dropped. The call log reaches back no further. The daily and monthly sums, the FOCUS export and the dashboards do not read single calls and keep `dailyRetentionMonths`. More months cost disk and index space (docs/scale.md, "Sizing"). |
| journal.dailyRetentionMonths | int | `13` | Months the daily sums are kept (`JOURNAL_DAILY_RETENTION_MONTHS`). |
| journal.intake | object | see below | Limits of the OTLP intake `/v1/logs` and the check of who sends to it. |
| journal.intake.auth | object | see below | Who may send to the intake (docs/gateway.md, "Sender credentials"). With `tokenHashesSecret` or `collectors` set and `enabled` false, the portal checks every request's bearer token, counts the requests without a known one and the calls of a gateway the credential may not write for, but takes and writes them all. |
| journal.intake.auth.enabled | bool | `false` | Refuse requests without a known credential with 401 and every model call of a gateway the credential may not write for (`OTLP_AUTH_ENABLED`); needs `tokenHashesSecret` or `collectors`, and `AGW_BACKEND_REF_GRANT_MODE=route-and-policy` on the agentgateway controller of every gateway that sends a token (docs/gateway.md, "A gateway's token"). |
| journal.intake.auth.tokenHashesSecret | string | `""` | Secret in the release namespace with one key per gateway, named after it (`default` for `gateway`), each line the SHA-256 of one token in lowercase hex; mounted and read again every ten seconds (`OTLP_TOKEN_HASHES_DIR`). `hack/otlp-token.ts` writes it. |
| journal.intake.auth.collectors | list | `[]` | OpenTelemetry Collectors that relay the access log, each with a `name` (1 to 32 characters of a-z, 0-9 and `-`), the `namespace` and `serviceAccount` whose projected token it sends, `gateways`, the gateways whose calls it may write, and `cluster`, the name of a gateway of `gateways` with a `kubeconfigSecret` in whose cluster it runs, empty for this cluster (`OTLP_COLLECTORS_FILE`). The portal checks the token with a TokenReview there; for this cluster the chart grants it `tokenreviews` `create`. |
| journal.intake.auth.tokenAudience | string | `"agentgateway-portal"` | Audience the collectors' tokens must carry, of this installation's own and never an audience of the Kubernetes API server (`OTLP_TOKEN_AUDIENCE`). |
| journal.intake.maxBodyMiB | int | `4` | Largest body of one export request in MiB, compressed and decoded; larger ones get 413 (`OTLP_MAX_BODY_MIB`). |
| journal.intake.maxRecords | int | `2048` | Most log records in one export request, with at most 128 protobuf messages per record allowed; more get 413. Keep the sender's batch size below it (`OTLP_MAX_RECORDS`). |
| journal.intake.maxConcurrentRequests | int | `4` | Most export requests read and written at once per pod; more get 503, which the sender retries (`OTLP_MAX_CONCURRENT_REQUESTS`). |
| focus | object | see below | Columns and limits of the FOCUS export. |
| focus.billingAccountId | string | `"agentgateway"` | `BillingAccountId` (`FOCUS_BILLING_ACCOUNT_ID`). At most 255 bytes of UTF-8, checked at start; the schema counts 255 characters. |
| focus.billingAccountName | string | `"agentgateway"` | `BillingAccountName` (`FOCUS_BILLING_ACCOUNT_NAME`). At most 255 bytes of UTF-8, checked at start; the schema counts 255 characters. |
| focus.providerName | string | `"agentgateway"` | Provider and invoice issuer names (`FOCUS_PROVIDER_NAME`). At most 255 bytes of UTF-8, checked at start; the schema counts 255 characters. |
| focus.maxRangeDays | int | `92` | Longest range of days of one export (`FOCUS_MAX_RANGE_DAYS`). |
| focus.maxConcurrentExports | int | `2` | Most exports running at once per pod, not counting previews, each holding a database connection; more get 429 (`FOCUS_MAX_CONCURRENT_EXPORTS`). Keep it below the pool size of the database URL (`pool_max_conns`). |
| alerts | object | see below | Alerts about keys and lost prices (docs/alerts.md): the leader sends each at most once per key or model, rule, threshold and month. Operations alerts on the metrics belong in Alertmanager. |
| alerts.channels | list | `[]` | Channels by name. Each has a `name` (1 to 32 characters of a-z, 0-9 and `-`), a `type` (`webhook`, a JSON body signed with HMAC-SHA256; `slack`, an incoming webhook; `teams`, a webhook of the Teams Workflows app; `email`, through SMTP), its `url` as `secretKeyRef` (`name` and `key` of a Secret in the release namespace) for `webhook`, `slack` and `teams`, and, for `webhook` only, its `signingKey` the same way. An `email` channel has `host`, `port`, `from`, `to` (at least one address) and `tls` (`starttls`, the default, or `implicit`), and optionally `username` and `password` as `secretKeyRef`, both or neither. The key forms offer every channel but `adminChannel` by name; URLs, keys and credentials never leave the pod (`ALERT_CHANNELS_FILE`). The pods need egress to them: `networkPolicy.egress.alerts`. |
| alerts.adminChannel | string | `""` | Name of the channel that receives a model that lost its price and the alerts of a budget whose `budgets.alerts` names no channel; empty sends neither. Keys cannot choose it (`ALERT_ADMIN_CHANNEL`). |
| alerts.budgetThresholds | list | `[80,100]` | Shares of a key's monthly budget in percent, ascending, at most 10, at which a key with a channel alerts, unless the key names its own, and of an amount at which a budget alerts, unless `budgets.alerts` names its own (`ALERT_BUDGET_THRESHOLDS`). |
| alerts.expiryDays | int | `7` | Days before its expiry a key with a channel alerts; 0 sends none (`ALERT_EXPIRY_DAYS`). |
| alerts.rotationOverlapEndingDays | int | `1` | Days before the previous value of a rotated key stops working that a key with a channel alerts; 0 sends none (`ALERT_ROTATION_OVERLAP_ENDING_DAYS`). |
| alerts.rotationDue | bool | `true` | Alert once per due date when the rotation reminder of a key with a channel falls due (`ALERT_ROTATION_DUE`). |
| alerts.retentionMonths | int | `13` | Months the history keeps an alert after its latest try; the leader deletes older ones (`ALERT_RETENTION_MONTHS`). |
| tracing | object | see below | Links from the call log to a tracing UI. |
| tracing.urlTemplate | string | `""` | URL of one trace in the tracing UI, with `{traceId}` where the call's trace id goes, such as Tempo's or Grafana's trace view; empty shows the trace id without a link (`TRACE_URL_TEMPLATE`). |
| leaderElectionId | string | `"agentgateway-portal"` | Name of the Lease in the keys namespace (`LEADER_ELECTION_ID`). |
| serviceAccount | object | see below | ServiceAccount of the pods. |
| serviceAccount.create | bool | `true` | Create the ServiceAccount; when false, `name` must name an existing one. |
| serviceAccount.name | string | the release's full name | Name; empty takes the release's full name. |
| serviceAccount.annotations | object | `{}` | Annotations of the ServiceAccount. |
| service | object | see below | Ports and Services: `<fullname>` for UI and API, `<fullname>-otlp` for the journal intake, `<fullname>-metrics` for metrics and probes. |
| service.type | string | `"ClusterIP"` | Type of the UI and API Service: `ClusterIP`, `NodePort` or `LoadBalancer`; the others are ClusterIP. |
| service.httpPort | int | `8080` | UI and API port. |
| service.otlpPort | int | `4318` | OTLP/HTTP port of `/v1/logs`. |
| service.metricsPort | int | `9090` | Port of `/metrics`, `/healthz` and `/readyz`. |
| resources | object | `{"limits":{"memory":"512Mi"},"requests":{"cpu":"50m","memory":"128Mi"}}` | Resources of the container; a CPU request and no CPU limit, a memory request and limit. `GOMEMLIMIT` follows the memory limit. |
| podAnnotations | object | `{}` | Extra annotations of the pods. |
| podLabels | object | `{}` | Extra labels of the pods. |
| nodeSelector | object | `{}` | Node selector of the pods. |
| tolerations | list | `[]` | Tolerations of the pods. |
| affinity | object | `{}` | Affinity of the pods. |
| priorityClassName | string | `""` | Priority class of the pods; empty sets none. |
| terminationGracePeriodSeconds | int | `40` | Grace period in seconds, at least 30; covers the preStop sleep, 20 seconds of draining and the manager's stop. |
| preStopSleepSeconds | int | `5` | Seconds the pod waits in preStop while the endpoints drop it. |
| topologySpreadConstraints | list | `[{"maxSkew":1,"topologyKey":"topology.kubernetes.io/zone","whenUnsatisfiable":"ScheduleAnyway"},{"maxSkew":1,"topologyKey":"kubernetes.io/hostname","whenUnsatisfiable":"ScheduleAnyway"}]` | Topology spread constraints; the chart adds the pods' `labelSelector` to each. |
| admissionPolicy | object | see below | A ValidatingAdmissionPolicy with its binding that lets the portal's ServiceAccount create, update and delete only Opaque Secrets named `vk-<name>-<generation>` with the label `app.kubernetes.io/managed-by=agentgateway-portal`, and ConfigMaps named `vk-<name>.v<revision>`. Needs Kubernetes 1.30 or later and the right to create cluster-scoped admission objects. |
| admissionPolicy.enabled | bool | `true` | Render the ValidatingAdmissionPolicy and its binding. |
| podDisruptionBudget | object | see below | PodDisruptionBudget, rendered when `replicaCount` is above 1. |
| podDisruptionBudget.enabled | bool | `true` | Render the PodDisruptionBudget. |
| podDisruptionBudget.minAvailable | int | `1` | Pods that must stay available, a number or a percentage. |
| serviceMonitor | object | see below | ServiceMonitor of the Prometheus Operator for the metrics Service. |
| serviceMonitor.enabled | bool | `false` | Render the ServiceMonitor. |
| serviceMonitor.interval | string | `"30s"` | Scrape interval. |
| serviceMonitor.labels | object | `{}` | Extra labels, such as the one the Prometheus selects. |
| prometheusRule | object | see below | PrometheusRule of the Prometheus Operator with the alert `AgentgatewayPortalUnpricedCalls`: the journal received model calls without a price in the last 15 minutes, read from `journal_records_unpriced_total` of the series the ServiceMonitor scrapes. |
| prometheusRule.enabled | bool | `false` | Render the PrometheusRule; it reads the job `<fullname>-metrics` in the release namespace, the series of `serviceMonitor`. |
| prometheusRule.for | string | `"5m"` | How long calls without a price must have been counted before the alert fires. |
| prometheusRule.alertLabels | object | `{"severity":"warning"}` | Labels of the alert, such as its severity. |
| prometheusRule.labels | object | `{}` | Extra labels of the PrometheusRule, such as the one the Prometheus selects. |
| networkPolicy | object | see below | One NetworkPolicy for the pods with a rule per port. |
| networkPolicy.enabled | bool | `true` | Render the NetworkPolicy; while true, `egress.apiServer.cidrs`, `egress.postgres.to` and `egress.oidc.to` need at least one entry each. |
| networkPolicy.ingress | object | see below | Who reaches each port, as NetworkPolicyPeer objects (`podSelector`, `namespaceSelector`, `ipBlock`). |
| networkPolicy.ingress.http | list | `[]` | Who reaches the UI and API port, such as the ingress or gateway proxy; empty admits everyone. |
| networkPolicy.ingress.otlp | list | `[]` | Who reaches the OTLP port: the agentgateway proxy or the collector; empty admits no one. |
| networkPolicy.ingress.metrics | list | `[]` | Who reaches the metrics port, such as Prometheus; empty admits no one. The kubelet's probes are not affected. |
| networkPolicy.egress | object | see below | Where the pods may connect: DNS, the API server, Postgres, the identity provider and the alert channels. |
| networkPolicy.egress.dns | object | see below | The cluster DNS on port 53. |
| networkPolicy.egress.dns.namespace | string | `"kube-system"` | Namespace of the DNS pods. |
| networkPolicy.egress.dns.podLabels | object | `{"k8s-app":"kube-dns"}` | Labels of the DNS pods. |
| networkPolicy.egress.apiServer | object | see below | The Kubernetes API server. Policies see the addresses behind the `kubernetes` Service, not the Service address. |
| networkPolicy.egress.apiServer.cidrs | list | `[]` | Addresses of the API server endpoints as CIDRs, at least one while the NetworkPolicy is enabled. |
| networkPolicy.egress.apiServer.ports | list | `[443,6443]` | Ports of the API server endpoints. |
| networkPolicy.egress.postgres | object | see below | Postgres. |
| networkPolicy.egress.postgres.to | list | `[]` | Peers of Postgres as NetworkPolicyPeer objects, at least one while the NetworkPolicy is enabled; `0.0.0.0/0` only if given here. |
| networkPolicy.egress.postgres.port | int | `5432` | Postgres port. |
| networkPolicy.egress.oidc | object | see below | The identity provider: discovery, keys and the token endpoint. |
| networkPolicy.egress.oidc.to | list | `[]` | Peers of the identity provider as NetworkPolicyPeer objects, at least one while the NetworkPolicy is enabled; `0.0.0.0/0` only if given here. |
| networkPolicy.egress.oidc.ports | list | `[443]` | Ports of the identity provider. |
| networkPolicy.egress.alerts | object | see below | The endpoints of `alerts.channels`, such as Slack, Teams or an SMTP server; rendered while `alerts.channels` and `to` are not empty. The SMTP ports of `email` channels are added to `ports`. Without it every send fails and shows on the alerts page. |
| networkPolicy.egress.alerts.to | list | `[]` | Peers of the channels' endpoints as NetworkPolicyPeer objects. |
| networkPolicy.egress.alerts.ports | list | `[443]` | Ports of the channels' endpoints; the SMTP ports of `email` channels are added. |
| networkPolicy.egress.rateLimit | object | see below | The rate limit service's gRPC port, which the portal asks for the budget amounts it rendered; rendered while budgets are enabled. |
| networkPolicy.egress.rateLimit.to | list | `[]` | Peers of the rate limit service as NetworkPolicyPeer objects, at least one while budgets are enabled. |
| networkPolicy.egress.rateLimit.ports | list | `[8081]` | Its gRPC port. |
| gatewayPolicy | object | see below | Optional AgentgatewayPolicies for the listener: one with `apiKeyAuthentication`, authorization and the global rate limit, one with the OTLP access log to the portal. They own `traffic.apiKeyAuthentication`, `traffic.rateLimit` and `frontend.accessLog` of that listener; see the chart README. |
| gatewayPolicy.enabled | bool | `false` | Render the policies; needs `gateway.namespace` to be the keys namespace. |
| gatewayPolicy.apiKeyMode | string | `"Strict"` | Mode of `apiKeyAuthentication`: `Strict`, `Optional` or `Permissive`. |
| gatewayPolicy.rateLimit | object | see below | The global rate limit service that counts budgets and per-minute limits. |
| gatewayPolicy.rateLimit.backendRef | object | see below | Service of the rate limit service. |
| gatewayPolicy.rateLimit.backendRef.name | string | `""` | Name of the Service; required while `gatewayPolicy.enabled` is true. |
| gatewayPolicy.rateLimit.backendRef.namespace | string | `""` | Its namespace; empty is the keys namespace. Another namespace gets a ReferenceGrant `<fullname>-ratelimit-<keys namespace>` there for the chart's policies. |
| gatewayPolicy.rateLimit.backendRef.port | int | `8081` | Its gRPC port. |
| gatewayPolicy.rateLimit.domain | string | `""` | Rate limit domain, which the rate limit service must know; required while `gatewayPolicy.enabled` is true. |
| gatewayPolicy.rateLimit.failureMode | string | `"FailClosed"` | What happens to calls while the rate limit service cannot be reached: `FailClosed` refuses them, `FailOpen` lets them through uncounted. |
| gatewayPolicy.rateLimit.budgetDescriptor | string | `"virtual_key"` | Descriptor entry name of the monthly budget per key; the portal's gateway check looks for it. |
| gatewayPolicy.rateLimit.throttleDescriptor | string | `"virtual_key_throttle"` | Descriptor entry name of the per-minute counter of keys in the budget mode `throttle`; rendered while `keys.budgetModes` offers `throttle`. |
| gatewayPolicy.rateLimit.costExpression | string | `"llm.cost.total"` | CEL expression of a call's cost in `currency`; the chart multiplies it by `keys.unitsPerCurrencyUnit` and rounds. |
| gatewayPolicy.rateLimit.organisationBudget | object | see below | The organisation-wide budget, an emergency cap that every call through the key policy counts on: a descriptor with one fixed value, whose amount the portal renders as "Organisation" (`budgets`); a policy of your own adds the same descriptor. |
| gatewayPolicy.rateLimit.organisationBudget.enabled | bool | `false` | Render the descriptor. |
| gatewayPolicy.rateLimit.organisationBudget.descriptor | string | `"organisation"` | Descriptor entry name. |
| gatewayPolicy.rateLimit.requestsPerMinute | object | see below | Descriptor for a key's `requests_per_minute`. |
| gatewayPolicy.rateLimit.requestsPerMinute.enabled | bool | `false` | Render the descriptor. |
| gatewayPolicy.rateLimit.requestsPerMinute.descriptor | string | `"virtual_key_requests"` | Descriptor entry name. |
| gatewayPolicy.rateLimit.requestsPerMinute.unlimited | int | `1000000000` | Limit of a key without `requests_per_minute`. |
| gatewayPolicy.rateLimit.tokensPerMinute | object | see below | Descriptor for a key's `tokens_per_minute`. |
| gatewayPolicy.rateLimit.tokensPerMinute.enabled | bool | `false` | Render the descriptor. |
| gatewayPolicy.rateLimit.tokensPerMinute.descriptor | string | `"virtual_key_tokens"` | Descriptor entry name. |
| gatewayPolicy.rateLimit.tokensPerMinute.unlimited | int | `1000000000000` | Limit of a key without `tokens_per_minute`. |
| gatewayPolicy.accessLog | object | see below | The access log export to the portal's OTLP Service. |
| gatewayPolicy.accessLog.filter | string | `"has(llm.requestModel)"` | CEL filter of the exported records; empty exports every record. |
| gatewayPolicy.accessLog.tokenSecret | string | `""` | Secret in the keys namespace whose key `Authorization` holds the default gateway's token for the OTLP intake. Set, the chart renders the AgentgatewayBackend `<fullname>-otlp` in the keys namespace, sends the access log there instead of to the Service, and puts the token on it with an AgentgatewayPolicy `<gateway.policyName>-otlp-token` (`backend.auth.secretRef`). `hack/otlp-token.ts` writes it. |
| gatewayPolicy.accessLog.callerNameClaim | string | `"preferred_username"` | Claim of the caller's token, or a dotted path to one, that the policy adds as the attribute `portal.caller_name`; the journal stores it with each call and the page Usage shows the newest one per person and application, the subject without it. Empty adds no attribute. |
| gatewayPolicy.accessLog.attributes | list | the caller and cost attributes of docs/gateway.md, listed in values.yaml | Attributes added to every record, each a `name` and a CEL `expression`: the caller attributes and the cost per direction that the journal reads (docs/gateway.md). |
