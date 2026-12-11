#!/usr/bin/env bash
set -euo pipefail

readonly allowed=(Apache-2.0 BSD-2-Clause BSD-3-Clause ISC MIT MPL-2.0 0BSD Unlicense CC0-1.0)
readonly npm_exceptions=("@fontsource-variable/inter@5" "@fontsource-variable/space-grotesk@5")

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0") go|npm

Fails when a dependency of the binary (go, for linux/amd64) or of the frontend (npm, every
package in frontend/node_modules) carries a licence outside the allowlist:
${allowed[*]}
Approved exceptions for npm: ${npm_exceptions[*]}
USAGE
  exit "${1:-2}"
}

join() {
  local IFS="$1"
  shift
  echo "$*"
}

check_go() {
  GOOS=linux GOARCH=amd64 go-licenses check ./... \
    --allowed_licenses="$(join , "${allowed[@]}")" 2> >(grep -v -e 'contains non-Go code' -e '^/' -e 'has empty version' >&2)
}

check_npm() {
  cd frontend
  [ node_modules/.package-lock.json -nt package-lock.json ] || npm ci --no-audit --no-fund
  license-checker-rseidelsohn --summary --excludePrivatePackages \
    --onlyAllow "$(join ';' "${allowed[@]}")" \
    --excludePackages "$(join ';' "${npm_exceptions[@]}")"
}

main() {
  case "${1:-}" in
    -h | --help) usage 0 ;;
    go) check_go ;;
    npm) check_npm ;;
    *) usage ;;
  esac
}

main "$@"
