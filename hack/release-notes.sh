#!/usr/bin/env bash
set -euo pipefail

readonly id='(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)'
readonly semver="^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-${id}(\.${id})*)?$"

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0") <version> [<changelog>]

Checks that <version> is a semantic version without a leading v and without build metadata
(1.2.3 or 1.2.3-rc.1), then prints the section "## [<version>]" of the changelog (default
CHANGELOG.md) without its heading. Fails when the version is not valid or its section is missing or
empty.
USAGE
  exit "${1:-2}"
}

main() {
  case "${1:-}" in
    -h | --help) usage 0 ;;
    "" | -*) usage ;;
  esac

  local version="$1" changelog="${2:-CHANGELOG.md}" notes
  if [[ ! $version =~ $semver ]]; then
    echo "not a semantic version without v and build metadata: $version" >&2
    exit 1
  fi

  notes="$(awk -v heading="## [${version}]" '
    index($0, heading) == 1 { found = 1; next }
    found && (/^## / || /^\[[^]]+\]: /) { exit }
    found { print }
  ' "$changelog")"

  if [[ -z ${notes//[[:space:]]/} ]]; then
    echo "$changelog has no section \"## [$version]\" with content" >&2
    exit 1
  fi

  printf '%s\n' "$notes" | sed -e '/./,$!d'
}

main "$@"
