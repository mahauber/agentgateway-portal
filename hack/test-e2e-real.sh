#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
readonly root

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0")

Runs the Playwright tests of frontend/e2e-real against bin/agentgateway-portal: an API server from
envtest with the agentgateway CRDs, a throwaway Postgres container (hack/test-db.sh) and a test
OpenID provider, all on 127.0.0.1, started and stopped by test/e2e-real. Build the binary first
(mise run build). Needs Docker and Playwright's Chromium.
USAGE
  exit "${1:-2}"
}

main() {
  case "${1:-}" in
    -h | --help) usage 0 ;;
    "") ;;
    *) usage ;;
  esac

  cd "$root"

  local assets
  assets="$(setup-envtest use -p path "$(hack/versions.sh envtest)")"

  KUBEBUILDER_ASSETS="$assets" hack/test-db.sh go run ./test/e2e-real \
    -binary bin/agentgateway-portal -crds internal/gateway/testdata/crds -frontend frontend
}

main "$@"
