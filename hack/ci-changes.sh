#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0") <base> [<head>]

Prints go=true|false and frontend=true|false for the files changed between the merge base of
<base> and <head> (default HEAD), in the format of \$GITHUB_OUTPUT. Documentation alone (*.md,
docs/, LICENSE, issue templates, spelling and markdown configs) sets neither. A base that is
empty, all zeros or not in the clone counts as everything changed.
USAGE
  exit "${1:-2}"
}

main() {
  case "${1:-}" in
    -h | --help) usage 0 ;;
    -*) usage ;;
  esac

  local base="${1:-}" head="${2:-HEAD}" go=false frontend=false files file
  if [[ -z $base || $base =~ ^0+$ ]] || ! git rev-parse --quiet --verify "$base^{commit}" >/dev/null; then
    printf 'go=true\nfrontend=true\n'
    return
  fi

  files="$(git diff --name-only "$base...$head")"
  while IFS= read -r file; do
    case "$file" in
      "") ;;
      *.md | docs/* | LICENSE | .github/ISSUE_TEMPLATE/* | .codespellrc | .markdownlint-cli2.yaml) ;;
      frontend/*) frontend=true ;;
      mise.toml | mise.lock | .github/workflows/ci.yml | hack/ci-changes.sh)
        go=true
        frontend=true
        ;;
      *) go=true ;;
    esac
  done <<<"$files"

  printf 'go=%s\nfrontend=%s\n' "$go" "$frontend"
}

main "$@"
