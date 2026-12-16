#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0") <stage>

Replaces the folder <stage> with the documentation tree of the site: symbolic links to the
Markdown and images of the repository, in the layout they have there (README.md as overview.md),
the landing page and assets of website/, the portal's icon frontend/public/icon.svg as
assets/icon.svg, and a generated index of docs/decisions/.
USAGE
  exit "${1:-2}"
}

link() {
  local stage="$1" from="$2" to="$3"
  mkdir -p "$(dirname "${stage}/${to}")"
  ln -s "${root}/${from}" "${stage}/${to}"
}

main() {
  case "${1:-}" in
    -h | --help) usage 0 ;;
    "" | -*) usage ;;
  esac
  [[ $# -eq 1 ]] || usage

  root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
  local stage="$1" file title
  rm -rf "$stage"
  mkdir -p "$stage"

  link "$stage" README.md overview.md
  link "$stage" CHANGELOG.md CHANGELOG.md
  link "$stage" SECURITY.md SECURITY.md
  link "$stage" charts/agentgateway-portal/README.md charts/agentgateway-portal/README.md
  link "$stage" website/index.md index.md
  link "$stage" frontend/public/icon.svg assets/icon.svg
  while IFS= read -r file; do
    link "$stage" "$file" "$file"
  done < <(cd "$root" && find docs -type f \( -name '*.md' -o -name '*.webp' -o -name '*.jpg' -o -name '*.png' \) | sort)
  while IFS= read -r file; do
    link "$stage" "$file" "${file#website/}"
  done < <(cd "$root" && find website/assets -type f | sort)

  {
    printf '# Decisions\n\nThe architecture decision records of Portal for agentgateway.\n\n'
    for file in "$root"/docs/decisions/ADR-*.md; do
      title="$(head -n 1 "$file")"
      printf -- '- [%s](%s)\n' "${title#\# }" "$(basename "$file")"
    done
  } >"${stage}/docs/decisions/index.md"
}

main "$@"
