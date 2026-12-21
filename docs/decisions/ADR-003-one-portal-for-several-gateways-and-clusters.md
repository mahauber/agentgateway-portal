# ADR-003: One portal for several gateways and clusters

## Status

Accepted (2026-12-14, the owner's decision; amended 2026-12-17 for the sub account columns)

## Date

2026-12-14 (amended 2026-12-17)

## Context

Until now one portal served one gateway: the keys namespace of one AgentgatewayPolicy in the
portal's own cluster (ADR-001). Platforms run more than one agentgateway, for staging and
production, per region, or per cluster. Issue
[#102](https://github.com/mahauber/agentgateway-portal/issues/102) asks for one portal over several
of them, with keys that belong to one gateway, a gateway switch in the UI, the gateway of each
call in the journal, and costs and FOCUS by gateway. It left open whether that is one portal per
cluster with a shared database, or one portal that reaches into several clusters; the owner
decided the latter on 2026-12-14.

What holds, read or tried on the versions named:

- A key policy reads key Secrets only from its own namespace (ADR-001), so each gateway has its
  keys namespace, and a key name is unique per gateway, not across gateways.
- The keys service reads through the API server, never through a cache (AGENTS.md, Traps), so a
  remote cluster needs no `watch` right for it.
- client-go 0.37 reads a kubeconfig's `tokenFile` again every minute (`NewCachedFileTokenSource`
  in `transport/token_source.go`), so a token mounted from a Secret is rotated without a restart;
  a relative `tokenFile` is resolved against the kubeconfig's folder by
  `clientcmd.ResolveLocalPaths` (both read in its source, the rotation not tried).
- agentgateway 1.8 writes its own attribute `gateway` (`<namespace>/<name>` of the Gateway) into
  the access log (seen in the journal's test fixtures, taken from real records). Two clusters can
  have Gateways of the same namespace and name, so that attribute does not identify a gateway.
- An access log attribute added by the AgentgatewayPolicy carries any CEL value, a string literal
  among them, into the OTLP record.
- FOCUS 1.5 defines `SubAccountId`, `SubAccountName` and `SubAccountType` for "a grouping of
  resources or services, often used to manage access and/or cost", required when the operating
  model includes sub accounts (`IncludesSubAccounts`, new in 1.5) and null otherwise
  (`specification/datasets/cost_and_usage/columns/subaccountid.md` at tag v1.5, read).
  [compatibility.md](../compatibility.md#focus-export) fixes the column list of `focus_v1_5` and
  `focus_v1_4` within their view version. Issue
  [#115](https://github.com/mahauber/agentgateway-portal/issues/115) asks for the gateway's name
  and display name in `SubAccountId` and `SubAccountName`, and its type where FOCUS 1.5 defines it
  (`SubAccountType`, new in 1.2).

## Decision

- **One portal, one database, several gateways.** The portal keeps one Deployment, one Postgres,
  one sign-in and one leader election (the Lease in the default gateway's keys namespace). It
  manages a list of gateways; each has a name, a display name, its cluster access, its keys
  namespace, its Gateway and listener, and its key policy.
- **The portal's own cluster is a gateway.** The existing values (`keys.namespace`, `gateway`)
  are the gateway `default`, reached with the pod's own ServiceAccount as before. An installation
  that sets nothing new keeps working unchanged.
- **Further gateways come from `gateways` in the values** (`GATEWAYS_FILE`, JSON, for the
  binary). One without `kubeconfigSecret` is in the portal's cluster; the chart grants the portal's
  ServiceAccount its keys namespace. One with `kubeconfigSecret` is in another cluster: the Secret
  holds a kubeconfig and the token file it names, for a ServiceAccount there with the least rights
  the portal needs (below). `hack/remote-gateway.sh` creates that side and the Secret;
  [docs/remote-gateways.md](../remote-gateways.md) shows the objects.
- **The portal accepts only a bearer token over verified TLS.** It refuses a kubeconfig with an
  `exec` or `auth-provider` plugin, client certificates, basic authentication, impersonation, a
  proxy, a server that is not https, or `insecure-skip-tls-verify` (`internal/kubeconfig`).
- **One key service, gateway check and cleanup loop per gateway.** For a remote cluster the
  portal starts a controller-runtime `cluster.Cluster` (client, uncached reader and a cache
  restricted to that keys namespace, which holds no informers since nothing reads through it);
  the cleanup loops of all gateways run on the one leader.
- **The API takes the gateway as a parameter.** Every route of keys, audit, models and the
  gateway check takes `gateway=<name>`, the default gateway without it; an unknown name answers
  404 `unknown_gateway`. `GET /api/v1/gateways` lists them. The cost routes and the call log take
  `gateway` as a filter, all gateways without it, and the call log names each call's gateway.
- **The journal records the gateway of each call** from the access log attribute
  `portal.gateway`, which each gateway's access log policy sets to the gateway's name; a record
  without it belongs to `default`, so the policies of existing installations need no change.
  Migration 012 adds `gateway` to `journal_event`, `journal_daily`, `journal_monthly` (both keys
  included) and, as the last column, to `usage_monthly`; existing rows get `default`.
  Price losses are found per gateway, since each gateway prices with its own catalog.
- **FOCUS carries the gateway as the tag `agentgateway/gateway`** (migration 013), on every row.
  Migration 020 completes `focus_v1_5` with the sub account columns of FOCUS 1.5:
  `SubAccountId` is the gateway's name, `SubAccountName` its display name (its name when none is
  set) and `SubAccountType` `Gateway`, after `RequesterDetails`; `focus_v1_4` stays unchanged.
  Owner decision of 2026-12-17: complete `focus_v1_5` before 1.0.0 freezes the view contract, as a
  pre-1.0 breaking change named in `CHANGELOG.md`, rather than wait for a next view version: FOCUS
  1.5 is the latest version and defines these columns for installations with several gateways, so
  the grouping belongs into the view that 1.5 serves while its contract may still change.
- **The UI has a gateway switch** in the sidebar, shown with more than one gateway; the key pages
  and the audit log follow it, the cost page filters by it or shows all gateways.

## Options considered

### One portal per cluster with a shared database

Each cluster runs its own portal with in-cluster RBAC only; all write the same journal.

- Pros: no credentials of one cluster in another; each portal is as today; a cluster outage
  touches only its own portal.
- Cons: several URLs, sign-ins and OIDC clients for one admin task; the database must be reachable
  from every cluster, so its credentials sit in every cluster instead of one; the journal's
  maintenance, migrations and leader election run in several Deployments against one schema, and a
  rolling upgrade in one cluster meets older binaries in the others; costs across gateways need a
  tool outside the portals.
- Rejected by the owner: one UI over all gateways is the point of #102.

### Several gateways in one cluster only

The portal manages several keys namespaces of its own cluster, nothing outside.

- Pros: no cross-cluster credentials, the chart's RBAC and admission policy cover everything.
- Cons: does not serve the platforms that run staging and production, or regions, in separate
  clusters.
- Kept as a case of the decision: a gateway without `kubeconfigSecret` is exactly this.

### A CRD or a controller per remote cluster that pushes keys

- Rejected: ADR-001 keeps Kubernetes objects as the only store of keys, without a CRD or a second
  controller.

## Consequences

- An existing installation sees no change in its values. Its journal gains the column `gateway`
  with `default` on every row, its FOCUS rows the tag `agentgateway/gateway: default`, and the chart's
  access log policy the attribute `portal.gateway`.
- Migration 012 changes the primary keys of `journal_daily` and `journal_monthly`. A binary of an
  earlier release cannot write the journal once the migration ran: its write names the old key.
  During the rolling upgrade, until the old pods are gone, their intake answers 503, and the gateway
  retries the batch within its export timeout. The migration rebuilds both keys, which takes time
  in proportion to the daily sums (see `CHANGELOG.md`).
- Key names are unique per gateway. The journal's caller of a key is its name on its gateway, and
  `PrincipalId` in FOCUS stays `virtual_key:<name>`; two keys of the same name on two gateways
  share it there and are told apart by `agentgateway/gateway`.
- A remote gateway's access log must reach the portal's OTLP port across clusters, a port without
  authentication (ADR-001). That path needs a private network and a NetworkPolicy peer that names
  only the remote cluster's egress addresses.
- The portal's NetworkPolicy must allow egress to each remote API server
  (`networkPolicy.egress.apiServer.cidrs` and its ports).
- A remote cluster that cannot be reached fails the requests for its gateway and logs the errors of
  its cleanup loop; the other gateways and `/readyz` are not affected.
- `focus_v1_5` gains three columns at its end, after `RequesterDetails`: `SubAccountId`,
  `SubAccountName` and `SubAccountType`. A consumer that reads its CSV by column position takes
  the three columns into account or reads by header. `focus_v1_4` stays without sub account
  columns on purpose, although FOCUS 1.4 defines them as well (`SubAccountId` and `SubAccountName`
  as conditional columns since 0.5, `SubAccountType` since 1.2; `columns/subaccountid.md` and its
  siblings at tag v1.4, read): [compatibility.md](../compatibility.md#focus-export) freezes its
  column list within the view version. `SubAccountName` is the gateway's display name from the
  portal's configuration; a query outside the portal sees the gateway's name there unless it sets
  the session setting `agentgateway_portal.gateway_display_names`. The 1.5 export now fills the
  three columns that a FOCUS validator checking `IncludesSubAccounts` asks for.

## Threat model of the cross-cluster credentials

### Assets

| Asset | Where | What matters |
|---|---|---|
| The remote ServiceAccount token | the kubeconfig Secret `<release>/agentgateway-portal-<gateway>` (key `token`) in the portal's cluster, mounted read-only into the portal's pods | Confidentiality: it acts with the rights below in the remote cluster |
| The remote cluster's CA | the same Secret (`kubeconfig`) | Integrity: it decides which API server the portal trusts with the token |
| Keys, revisions, the key policy of a remote gateway | the remote keys namespace | as in ADR-001 |

### What each principal can do with it

| Principal | In the portal's cluster | In each remote cluster |
|---|---|---|
| The portal's process, if compromised | as in ADR-001; in addition it reads every kubeconfig Secret mounted into it | with the token of that cluster: list every Secret and ConfigMap of the keys namespace with its data; create, update and delete key Secrets and revision ConfigMaps there, and only those (the remote ValidatingAdmissionPolicy admits its writes only to `Opaque` Secrets `vk-<name>-<generation>` labelled as the portal's and ConfigMaps `vk-<name>.v<N>`); list AgentgatewayModels and HTTPRoutes and read AgentgatewayPolicies in every namespace. No Lease, no events, no `get` or `watch` on Secrets, nothing in other namespaces. It can issue keys for that gateway and read other Secrets of its keys namespace, as on the portal's own cluster |
| Whoever can read Secrets in the portal's release namespace | reads the tokens of every remote cluster | everything the portal's process can, until the token expires |
| Whoever can write that Secret | points the portal at another API server with another CA | captures the next requests of the portal, keys and their hashes included; the token itself goes only to the server named in the kubeconfig |
| A remote cluster admin | nothing through this path: the portal sends a token of the remote cluster to the remote cluster only, and no credential of the portal's cluster leaves it | everything, as in ADR-001 for the local cluster; can also feed the portal false models or policy status of that gateway |
| Anyone on the network between the portal and a remote API server | nothing | nothing as long as TLS is verified against the CA in the kubeconfig; the portal refuses kubeconfigs that skip that check |
| Anyone who reaches the portal's OTLP port from a remote network | writes journal rows for any caller and any gateway, as in ADR-001; exposing the port across clusters widens who that is | nothing |

### Token, audience and expiry

- `hack/remote-gateway.sh` issues a bound ServiceAccount token with `kubectl create token`, by
  default for 720 hours. Its audience is the remote API server's default; the remote cluster does
  not accept it elsewhere, and no other cluster accepts it unless it trusts the remote cluster's
  ServiceAccount issuer.
- Rotation is running the script again: it issues a new token and replaces the Secret; the kubelet
  updates the mounted file, and client-go reads it again, without a restart. The old token stays
  valid until its expiry; a bound token cannot be revoked alone. To cut access at once, delete the
  remote ServiceAccount or its RoleBinding and ClusterRoleBinding.
- A token that expires before it is rotated makes every request to that gateway fail with 401
  until the next run; nothing else breaks. Schedule the rotation well inside the duration.
- A long-lived token Secret (`kubernetes.io/service-account-token`) would work too and is not
  issued by the script: it never expires.

### Network path

- The portal opens HTTPS connections to each remote API server; its NetworkPolicy must allow them
  by address and port. The remote API server should admit the portal's egress addresses only,
  where the platform can restrict them.
- A remote gateway sends its access log to the portal's OTLP port, which has no authentication.
  Use a private link between the clusters, or an OpenTelemetry collector in the remote cluster that
  forwards over mutual TLS to one in front of the portal, and admit only those senders in
  `networkPolicy.ingress.otlp`.
