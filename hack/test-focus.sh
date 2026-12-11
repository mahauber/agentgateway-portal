#!/usr/bin/env bash
set -euo pipefail

tmp=""

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0")

Writes a sample FOCUS export as CSV and Parquet from the fixture rows of internal/focus through a
throwaway Postgres (hack/test-db.sh) and validates both with hack/focus-validate.ts. Needs Docker,
uvx and network access.
USAGE
  exit "${1:-2}"
}

main() {
  case "${1:-}" in
    -h | --help) usage 0 ;;
    "") ;;
    *) usage ;;
  esac

  local root
  root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT

  (cd "$root" && FOCUS_SAMPLE_DIR="$tmp" hack/test-db.sh \
    go test -tags integration -count=1 -run '^TestExport_sample$' ./internal/focus/)

  for format in csv parquet; do
    if [[ ! -s "$tmp/focus.$format" ]]; then
      echo "the sample export focus.$format was not written" >&2
      exit 1
    fi
  done

  bun run "$root/hack/focus-validate.ts" "$tmp/focus.csv" "$tmp/focus.parquet"
}

main "$@"
