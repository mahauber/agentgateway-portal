# Several gateways and clusters

One portal manages the keys of several agentgateway installations and records the calls of all of
them in its one journal ([ADR-003](decisions/ADR-003-one-portal-for-several-gateways-and-clusters.md)).
The gateway of the chart's `gateway` and `keys.namespace` values is the gateway `default`, in the
portal's own cluster. Further gateways go into `gateways`, each in the same cluster or in another
one. The UI shows a gateway switch as soon as there is more than one.

![The key list of the gateway Production with the gateway switch at the top of the sidebar; invented sample data](images/gateway-switch.webp)

## Values

```yaml
gateway:
  displayName: Production
  namespace: ai-gateway
  name: agentgateway
  listener: virtual-keys
gateways:
  - name: staging
    displayName: Staging
    kubeconfigSecret:
      name: agentgateway-portal-staging
    keysNamespace: ai-gateway
    gatewayNamespace: ai-gateway
    gatewayName: agentgateway
    listener: virtual-keys
    baseURL: https://ai.staging.example.org/v1
  - name: lab
    displayName: Lab
    keysNamespace: lab-gateway
    gatewayNamespace: lab-gateway
    gatewayName: agentgateway
```

- `name` identifies the gateway in the API (`?gateway=staging`), the journal, the FOCUS tag
  `agentgateway/gateway` and the FOCUS 1.5 column `SubAccountId`. It is 1 to 32 characters of
  `a-z`, `0-9` and `-`, not `default`. Keep it: the journal's rows keep the name they were recorded
  under. `displayName` fills `SubAccountName` (and the gateway switch); without it the name is
  shown.
- Without `kubeconfigSecret` the gateway is in the portal's cluster. The chart adds a Role and
  RoleBinding for its keys namespace; the cluster-wide reads and the admission policy are those of
  the default gateway.
- With `kubeconfigSecret` the gateway is in another cluster. The Secret, in the release namespace,
  holds the kubeconfig under `key` (default `kubeconfig`) and every file it names relative to
  itself, such as `token`. The chart mounts the whole Secret, so a changed token reaches the
  portal within about two minutes, without a restart.
- `policyName` defaults to `gateway.policyName`; the key selector, the budget units and the limits
  of `keys` apply to every gateway.
- The portal's NetworkPolicy must let it reach each remote API server: add its addresses to
  `networkPolicy.egress.apiServer.cidrs` and its port to `.ports`.

## The remote cluster

`hack/remote-gateway.sh` prepares a remote cluster and writes the kubeconfig Secret. Run it with
cluster-admin rights in the remote cluster and the right to write Secrets in the portal's release
namespace:

```bash
hack/remote-gateway.sh --name staging --keys-namespace ai-gateway \
  --remote-context staging --portal-context production --portal-namespace agentgateway-portal \
  --dry-run
```

Without `--dry-run` it applies the objects below in the remote cluster, issues a token of the
ServiceAccount with `kubectl create token` (`--duration`, default 720 hours), and applies the
Secret `agentgateway-portal-staging` with the keys `kubeconfig` and `token` in the portal's
namespace. `--server` sets the address under which the portal reaches the remote API server, when it
differs from the one in the remote context. The script is safe to run again; each run issues a new
token, so running it is the rotation. The old token stays valid until it expires.

The objects in the remote cluster, for the gateway `staging` and the keys namespace `ai-gateway`:

```yaml
apiVersion: v1
kind: ServiceAccount
metadata:
  name: agentgateway-portal-staging
  namespace: agentgateway-portal
automountServiceAccountToken: false
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: agentgateway-portal-staging
  namespace: ai-gateway
rules:
  - apiGroups: [""]
    resources: [secrets, configmaps]
    verbs: [list, create, update, delete]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: agentgateway-portal-staging
  namespace: ai-gateway
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: agentgateway-portal-staging
subjects:
  - kind: ServiceAccount
    name: agentgateway-portal-staging
    namespace: agentgateway-portal
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: agentgateway-portal-staging
rules:
  - apiGroups: [agentgateway.dev]
    resources: [agentgatewaymodels]
    verbs: [list]
  - apiGroups: [agentgateway.dev]
    resources: [agentgatewaypolicies]
    verbs: [get, list]
  - apiGroups: [gateway.networking.k8s.io]
    resources: [httproutes]
    verbs: [list]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: agentgateway-portal-staging
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: agentgateway-portal-staging
subjects:
  - kind: ServiceAccount
    name: agentgateway-portal-staging
    namespace: agentgateway-portal
```

With `--token-review` the ClusterRole also allows `create` on `tokenreviews`
(`authentication.k8s.io`), for a Collector in that cluster that relays the access log
([A Collector's token](gateway.md#a-collectors-token)).

There is also a ValidatingAdmissionPolicy `agentgateway-portal-staging` with its binding, the same rules as
the chart's [admission policy](../charts/agentgateway-portal/README.md#admission-policy-admissionpolicyenabled)
for the user `system:serviceaccount:agentgateway-portal:agentgateway-portal-staging`. The remote
side has no Lease and no events: leader election runs in the portal's own cluster.

The kubeconfig in the Secret:

```yaml
apiVersion: v1
kind: Config
current-context: staging
contexts:
  - name: staging
    context: {cluster: staging, user: agentgateway-portal}
clusters:
  - name: staging
    cluster:
      server: https://staging-api.example.org:6443
      certificate-authority-data: <base64 CA of the remote API server>
users:
  - name: agentgateway-portal
    user:
      tokenFile: token
```

The portal accepts a kubeconfig with a `token` or `tokenFile` against an `https` server whose
certificate it checks against the CA, and refuses one with `exec` or `auth-provider` plugins,
client certificates, a user name and password, impersonation, a `proxy-url` or
`insecure-skip-tls-verify`.

## The remote gateway's policies

The chart renders the AgentgatewayPolicies for the default gateway only. In a remote cluster, and
for a further gateway in the portal's own cluster, add the key policy and the access log policy of
[Gateway policies](../charts/agentgateway-portal/README.md#gateway-policies-gatewaypolicyenabled)
there, with the [attribute `portal.gateway`](gateway.md#gateway-attribute) set to the gateway's
name besides the others of [docs/gateway.md](gateway.md):

```yaml
      attributes:
        add:
          - name: portal.gateway
            expression: '"staging"'
```

With `keys.metadataNames` set, add the [key metadata attributes](gateway.md#key-metadata-attributes)
`portal.tags.<name>` there as well; without them the calls of that gateway reach the journal and
FOCUS without the keys' metadata. Add the [caller name attribute](gateway.md#caller-name-attribute)
`portal.caller_name` with the claim of `gatewayPolicy.accessLog.callerNameClaim` too; without it the
page Usage shows the people of that gateway by subject. With `people.idClaim` other than `sub`, add
the [person attribute](gateway.md#person-attribute) `portal.person` with that claim, such as
`jwt["oid"]`; without it that gateway's calls of people stay under `jwt.sub`, and My usage does
not find them. With `journal.intake.auth`, add the
AgentgatewayBackend and the token policy of [A gateway's token](gateway.md#a-gateways-token) in
that gateway's namespace, send the access log to the backend, and issue the gateway's token with
`hack/otlp-token.ts issue --gateway staging` against both clusters. Set
`AGW_BACKEND_REF_GRANT_MODE=route-and-policy` on that cluster's agentgateway controller before
enforcing ([A gateway's token](gateway.md#a-gateways-token)).

The access log goes to the portal's OTLP port. Give every gateway a token of its own, or let an
OpenTelemetry Collector in its cluster relay the log with its ServiceAccount token, and turn on
`journal.intake.auth`, so that a gateway can write only its own calls
([Sender credentials](gateway.md#sender-credentials)); the portal warns in the gateway check while
more than one gateway is configured and the check is off. From another cluster, reach the OTLP
port through an ingress that terminates TLS, and admit only it in `networkPolicy.ingress.otlp`. A
record without `portal.gateway` is counted under `default`, which only the default gateway's
credential may write.

## Checks

`mise run test:kind` runs a second gateway `remote` in the namespace `ai-gateway-2` of the same
kind cluster, reached through a kubeconfig Secret that `hack/remote-gateway.sh` writes, as a stand-in
for another cluster; `mise run test:kind -- --second-cluster` runs it in a second kind cluster.
