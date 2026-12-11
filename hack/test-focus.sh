#!/usr/bin/env bash
set -euo pipefail

tmp=""

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0")

Writes sample FOCUS exports of versions 1.4 and 1.5 as CSV and Parquet from the fixture rows of
internal/focus through a throwaway Postgres (hack/test-db.sh) and validates each with
hack/focus-validate.ts. Needs Docker, uvx and network access.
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

  local version format status=0
  for version in 1.4 1.5; do
    for format in csv parquet; do
      if [[ ! -s "$tmp/focus-$version.$format" ]]; then
        echo "the sample export focus-$version.$format was not written" >&2
        exit 1
      fi
    done

    bun run "$root/hack/focus-validate.ts" --version "$version" \
      "$tmp/focus-$version.csv" "$tmp/focus-$version.parquet" || status=1
  done

  exit "$status"
}

main "$@"
