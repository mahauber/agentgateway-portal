#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
readonly root
readonly newest="$root/test/versions/Dockerfile"
readonly older="$root/test/versions/older.txt"

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0") refs <stage>
       $(basename "$0") tags <stage>
       $(basename "$0") envtest

Reads the supported versions of the systems the tests run against. test/versions/Dockerfile holds
the newest supported version of each, one line FROM <image>:<tag>@sha256:<digest> AS <stage>, and
is the file Dependabot updates; test/versions/older.txt holds the older supported versions in the
same form and is not read by Dependabot.

  refs <stage>  every supported image reference of the stage, the newest first
  tags <stage>  the tags of those references, the newest first
  envtest       the envtest version for the Kubernetes minor of the newest kind node, as
                <major>.<minor>.x
USAGE
  exit "${1:-2}"
}

refs() {
  local stage="$1" found
  found="$(awk -v stage="$stage" '$1 == "FROM" && $3 == "AS" && $4 == stage { print $2 }' "$newest" "$older")"
  if [[ -z $found ]]; then
    echo "no stage $stage in $newest or $older" >&2
    exit 1
  fi
  printf '%s\n' "$found"
}

tags() {
  local list ref
  list="$(refs "$1")"
  while IFS= read -r ref; do
    ref="${ref%@*}"
    printf '%s\n' "${ref##*:}"
  done <<<"$list"
}

envtest() {
  local tag minor
  tag="$(tags kind-node | sed -n 1p)"
  if [[ ! $tag =~ ^v([0-9]+\.[0-9]+)\.[0-9]+$ ]]; then
    echo "kind node tag $tag is not v<major>.<minor>.<patch>" >&2
    exit 1
  fi
  minor="${BASH_REMATCH[1]}"
  printf '%s.x\n' "$minor"
}

main() {
  case "${1:-}" in
    -h | --help) usage 0 ;;
    refs | tags)
      [[ $# -eq 2 ]] || usage
      "$1" "$2"
      ;;
    envtest)
      [[ $# -eq 1 ]] || usage
      envtest
      ;;
    *) usage ;;
  esac
}

main "$@"
