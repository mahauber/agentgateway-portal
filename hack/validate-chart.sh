#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
readonly root
readonly chart="$root/charts/agentgateway-portal"

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0")

Lints charts/agentgateway-portal with helm lint --strict and validates what it renders with each
values file of ci/ and examples/ against the Kubernetes schemas and, for the agentgateway resources,
against schemas built from internal/gateway/testdata/crds, with kubeconform -strict. The
ServiceMonitor and the PrometheusRule are skipped: no CRD for them is in the repository. Checks that the NetworkPolicy of the
minimal values allows no egress to 0.0.0.0/0 and that the schema refuses an empty egress peer list
while the NetworkPolicy is enabled.
USAGE
  exit "${1:-2}"
}

render() {
  helm template agentgateway-portal "$chart" --namespace agentgateway-portal \
    -f "$chart/ci/minimal-values.yaml" "$@"
}

check_egress() {
  if grep -q '0\.0\.0\.0/0' <<<"$(render --show-only templates/networkpolicy.yaml)"; then
    echo "the NetworkPolicy of ci/minimal-values.yaml allows egress to 0.0.0.0/0" >&2
    return 1
  fi

  local peers out
  for peers in apiServer.cidrs postgres.to oidc.to; do
    if out="$(render --set-json "networkPolicy.egress.$peers=[]" 2>&1)"; then
      echo "networkPolicy.egress.$peers empty: rendered, want a schema error" >&2
      return 1
    fi
    if ! grep -q 'minItems' <<<"$out"; then
      echo "networkPolicy.egress.$peers empty: $out" >&2
      return 1
    fi
    render --set networkPolicy.enabled=false --set-json "networkPolicy.egress.$peers=[]" >/dev/null
  done
}

main() {
  case "${1:-}" in
    -h | --help) usage 0 ;;
    "") ;;
    *) usage ;;
  esac

  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT

  bun run "$root/hack/crd-schemas.ts" --crds "$root/internal/gateway/testdata/crds" --output "$tmp/schemas"

  local values
  for values in "$chart"/ci/*-values.yaml "$chart"/examples/*-values.yaml; do
    helm lint --strict --quiet "$chart" -f "$values"
    helm template agentgateway-portal "$chart" --namespace agentgateway-portal -f "$values" |
      kubeconform -strict -summary -skip ServiceMonitor,PrometheusRule \
        -schema-location default \
        -schema-location "$tmp/schemas/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json"
  done

  check_egress
}

main "$@"
