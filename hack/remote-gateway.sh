#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0") --name <gateway> --keys-namespace <namespace> --portal-namespace <namespace>
       [--remote-kubeconfig <file>] [--remote-context <context>] [--remote-namespace <namespace>]
       [--portal-kubeconfig <file>] [--portal-context <context>] [--server <url>]
       [--duration <duration>] [--secret <name>] [--token-review] [--dry-run]

Prepares a cluster with an agentgateway for a portal that runs in another cluster
(docs/remote-gateways.md), and writes the kubeconfig the portal reaches it with. Safe to run
again; a run issues a new token, which is also how the token is rotated.

In the remote cluster (--remote-kubeconfig, --remote-context; default kubectl's current one) it
applies the ServiceAccount agentgateway-portal-<gateway> in --remote-namespace (default
agentgateway-portal), a Role and RoleBinding in the keys namespace (Secrets and ConfigMaps: list,
create, update, delete), a ClusterRole and ClusterRoleBinding that read what the gateway check
needs (AgentgatewayModels, AgentgatewayPolicies, HTTPRoutes), and a ValidatingAdmissionPolicy
with its binding that admits the ServiceAccount's writes only to key Secrets and revision
ConfigMaps. With --token-review the ClusterRole also allows creating TokenReviews, which the portal
needs for a collector in that cluster (journal.intake.auth.collectors with this gateway as cluster).
Then it issues a token of the ServiceAccount for --duration (default 720h) with kubectl create
token.

In the portal's cluster (--portal-kubeconfig, --portal-context) it applies the Secret --secret
(default agentgateway-portal-<gateway>) in --portal-namespace with the keys kubeconfig and
token: the kubeconfig names --server (default the remote context's server) and its CA, and
reads the token from the file token beside it. Name that Secret in gateways[].kubeconfigSecret
of the chart.

--dry-run prints the manifest of the remote cluster and the kubeconfig without a token, and
changes nothing.
USAGE
  exit "${1:-2}"
}

token_review_rule() {
  cat <<RULE
  - apiGroups: [authentication.k8s.io]
    resources: [tokenreviews]
    verbs: [create]
RULE
}

remote_manifest() {
  local name="$1" ns="$2" keys="$3" token_review="$4"
  local extra=""
  if [[ "$token_review" == true ]]; then
    extra="$(token_review_rule)"
  fi
  cat <<MANIFEST
apiVersion: v1
kind: Namespace
metadata:
  name: ${ns}
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: ${name}
  namespace: ${ns}
automountServiceAccountToken: false
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: ${name}
  namespace: ${keys}
rules:
  - apiGroups: [""]
    resources: [secrets, configmaps]
    verbs: [list, create, update, delete]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: ${name}
  namespace: ${keys}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: ${name}
subjects:
  - kind: ServiceAccount
    name: ${name}
    namespace: ${ns}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: ${name}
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
${extra}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: ${name}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: ${name}
subjects:
  - kind: ServiceAccount
    name: ${name}
    namespace: ${ns}
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicy
metadata:
  name: ${name}
spec:
  failurePolicy: Fail
  matchConstraints:
    resourceRules:
      - apiGroups: [""]
        apiVersions: [v1]
        operations: [CREATE, UPDATE, DELETE]
        resources: [secrets, configmaps]
  matchConditions:
    - name: portal-service-account
      expression: "request.userInfo.username == 'system:serviceaccount:${ns}:${name}'"
  variables:
    - name: objects
      expression: "request.operation == 'DELETE' ? [oldObject] : request.operation == 'UPDATE' ? [object, oldObject] : [object]"
  validations:
    - expression: >-
        request.resource.resource != 'secrets' ||
        variables.objects.all(o,
        o.metadata.name.matches('^vk-[a-z0-9-]+-[0-9]+\$') &&
        o.type == 'Opaque' &&
        o.metadata.?labels['app.kubernetes.io/managed-by'].orValue('') == 'agentgateway-portal')
      message: the portal may write only Opaque Secrets named vk-<name>-<generation> with the label app.kubernetes.io/managed-by=agentgateway-portal
      reason: Forbidden
    - expression: >-
        request.resource.resource != 'configmaps' ||
        variables.objects.all(o, o.metadata.name.matches('^vk-[a-z0-9-]+[.]v[0-9]+\$'))
      message: the portal may write only ConfigMaps named vk-<name>.v<revision>
      reason: Forbidden
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicyBinding
metadata:
  name: ${name}
spec:
  policyName: ${name}
  validationActions: [Deny]
MANIFEST
}

kubeconfig() {
  local server="$1" ca="$2" gateway="$3"
  cat <<KUBECONFIG
apiVersion: v1
kind: Config
current-context: ${gateway}
contexts:
  - name: ${gateway}
    context:
      cluster: ${gateway}
      user: agentgateway-portal
clusters:
  - name: ${gateway}
    cluster:
      server: ${server}
      certificate-authority-data: ${ca}
users:
  - name: agentgateway-portal
    user:
      tokenFile: token
KUBECONFIG
}

tmp=""

main() {
  local gateway="" keys="" portal_ns="" remote_ns="agentgateway-portal" server="" duration="720h" secret=""
  local dry_run=false
  local token_review=false
  local remote=(kubectl)
  local portal=(kubectl)

  while [[ $# -gt 0 ]]; do
    case "$1" in
      --name | --keys-namespace | --portal-namespace | --remote-namespace | --server | --duration | --secret | \
        --remote-kubeconfig | --remote-context | --portal-kubeconfig | --portal-context)
        [[ $# -ge 2 ]] || usage
        case "$1" in
          --name) gateway="$2" ;;
          --keys-namespace) keys="$2" ;;
          --portal-namespace) portal_ns="$2" ;;
          --remote-namespace) remote_ns="$2" ;;
          --server) server="$2" ;;
          --duration) duration="$2" ;;
          --secret) secret="$2" ;;
          --remote-kubeconfig) remote+=(--kubeconfig "$2") ;;
          --remote-context) remote+=(--context "$2") ;;
          --portal-kubeconfig) portal+=(--kubeconfig "$2") ;;
          --portal-context) portal+=(--context "$2") ;;
        esac
        shift 2
        ;;
      --dry-run)
        dry_run=true
        shift
        ;;
      --token-review)
        token_review=true
        shift
        ;;
      -h | --help) usage 0 ;;
      *) usage ;;
    esac
  done

  if [[ -z "$gateway" || -z "$keys" || -z "$portal_ns" ]]; then
    usage
  fi

  if [[ ! "$gateway" =~ ^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$ || "$gateway" == default ]]; then
    echo "--name must be 1 to 32 characters of a-z, 0-9 and -, and not default" >&2
    exit 2
  fi

  local name="agentgateway-portal-${gateway}"
  secret="${secret:-$name}"

  if [[ -z "$server" ]]; then
    server="$("${remote[@]}" config view --minify --output 'jsonpath={.clusters[0].cluster.server}')"
  fi

  local ca
  ca="$("${remote[@]}" config view --raw --minify --flatten --output 'jsonpath={.clusters[0].cluster.certificate-authority-data}')"
  if [[ -z "$ca" ]]; then
    echo "the remote kubeconfig has no certificate-authority-data for its current context" >&2
    exit 1
  fi

  if [[ "$dry_run" == true ]]; then
    echo "would apply in the remote cluster:" >&2
    remote_manifest "$name" "$remote_ns" "$keys" "$token_review"
    echo "would issue a token of ${remote_ns}/${name} for ${duration} and apply the Secret ${portal_ns}/${secret} with this kubeconfig and the token:" >&2
    kubeconfig "$server" "$ca" "$gateway"
    return
  fi

  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT

  remote_manifest "$name" "$remote_ns" "$keys" "$token_review" >"$tmp/remote.yaml"
  "${remote[@]}" apply --server-side --force-conflicts --filename "$tmp/remote.yaml" >&2

  "${remote[@]}" create token "$name" --namespace "$remote_ns" --duration "$duration" >"$tmp/token"
  kubeconfig "$server" "$ca" "$gateway" >"$tmp/kubeconfig"

  "${portal[@]}" create secret generic "$secret" --namespace "$portal_ns" \
    --from-file=kubeconfig="$tmp/kubeconfig" --from-file=token="$tmp/token" \
    --dry-run=client --output yaml >"$tmp/secret.yaml"
  "${portal[@]}" apply --server-side --force-conflicts --filename "$tmp/secret.yaml" >&2
  echo "${portal_ns}/${secret}"
}

main "$@"
