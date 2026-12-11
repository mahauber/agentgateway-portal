#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0") [<time per target>]

Runs every Fuzz* target of the module, one after the other, each for the given time (go test
-fuzztime, default 1m). A failing input is written to testdata/fuzz/<target>/ of its package.
Runs all targets, then exits non-zero and names the failed ones if any failed.
USAGE
  exit "${1:-2}"
}

main() {
  case "${1:-}" in
    -h | --help) usage 0 ;;
    -*) usage ;;
  esac

  local fuzztime="${1:-1m}" failed="" pkg name
  while read -r pkg; do
    while read -r name; do
      [[ $name == Fuzz* ]] || continue
      echo "--- $name ($pkg)"
      go test -run '^$' -fuzz "^${name}\$" -fuzztime "$fuzztime" "$pkg" || failed+="$name ($pkg)"$'\n'
    done < <(go test -list '^Fuzz' "$pkg")
  done < <(go list ./...)

  if [[ -n $failed ]]; then
    printf 'failed fuzz targets:\n%s' "$failed" >&2
    exit 1
  fi
}

main "$@"
