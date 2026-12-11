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
ServiceMonitor is skipped: no CRD for it is in the repository.
USAGE
  exit "${1:-2}"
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
      kubeconform -strict -summary -skip ServiceMonitor \
        -schema-location default \
        -schema-location "$tmp/schemas/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json"
  done
}

main "$@"
