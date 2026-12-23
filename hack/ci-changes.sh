#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0") <base> [<head>]

Prints go, frontend, chart, superset and docs (true|false) and hooks (all|changed) for the files
changed between the merge base of <base> and <head> (default HEAD), in the format of
\$GITHUB_OUTPUT.

- *.md (also under charts/), docs/, website/, hack/docs-stage.sh and
  .github/workflows/pages.yml set docs.
- LICENSE and issue templates set nothing.
- frontend/ sets frontend; frontend/public/icon.svg, the site's logo and favicon, sets docs too.
- charts/ (README.md.gotmpl too, unlike the README.md that helm-docs generates from it),
  hack/validate-chart.sh, hack/crd-schemas.ts, hack/test-kind.ts, hack/kind.ts, focus-export/,
  hack/focus-export-kind.ts and test/kind/focus-export/ set chart, which runs the kind test.
- superset/, hack/superset-*.ts and test/kind/superset*.yaml set superset.
- internal/focus/, the FOCUS views and their migrations, sets go and superset.
- test/versions/ sets go, chart and superset: it holds the images and the envtest minor every Go,
  Postgres and kind test uses, Superset's and Bun's for the Superset test included.
- mise.toml, mise.lock, .github/workflows/ci.yml, .github/actions/, hack/versions.sh and this
  script set go, frontend, chart, superset and docs, and hooks=all.
- .pre-commit-config.yaml, .codespellrc, .markdownlint-cli2.yaml, .github/actionlint.yaml and
  .github/zizmor.yml set hooks=all.
- Any other file sets go.
- A deleted file other than *.md, docs/, LICENSE and issue templates sets hooks=all, since the hooks see only files that
  exist.

hooks=changed means the hooks can run on the changed files alone. A base that is empty, all zeros
or not in the clone counts as everything changed.
USAGE
  exit "${1:-2}"
}

main() {
  case "${1:-}" in
    -h | --help) usage 0 ;;
    -*) usage ;;
  esac

  local base="${1:-}" head="${2:-HEAD}" go=false frontend=false chart=false superset=false docs=false hooks=changed
  local changes status file
  if [[ -z $base || $base =~ ^0+$ ]] || ! git rev-parse --quiet --verify "$base^{commit}" >/dev/null; then
    printf 'go=true\nfrontend=true\nchart=true\nsuperset=true\ndocs=true\nhooks=all\n'
    return
  fi

  changes="$(git diff --name-status --no-renames "$base...$head")"
  while IFS=$'\t' read -r status file; do
    case "$file" in
      "" | LICENSE | .github/ISSUE_TEMPLATE/*) continue ;;
      *.md | docs/*)
        docs=true
        continue
        ;;
      website/* | hack/docs-stage.sh | .github/workflows/pages.yml) docs=true ;;
      frontend/public/icon.svg)
        frontend=true
        docs=true
        ;;
      frontend/*) frontend=true ;;
      charts/* | hack/validate-chart.sh | hack/crd-schemas.ts | hack/test-kind.ts | hack/kind.ts) chart=true ;;
      focus-export/* | hack/focus-export-kind.ts | test/kind/focus-export/*) chart=true ;;
      superset/* | hack/superset-*.ts | test/kind/superset*.yaml) superset=true ;;
      internal/focus/*)
        go=true
        superset=true
        ;;
      test/versions/*)
        go=true
        chart=true
        superset=true
        ;;
      mise.toml | mise.lock | .github/workflows/ci.yml | .github/actions/* | hack/versions.sh | hack/ci-changes.sh)
        go=true
        frontend=true
        chart=true
        superset=true
        docs=true
        hooks=all
        ;;
      .pre-commit-config.yaml | .codespellrc | .markdownlint-cli2.yaml | .github/actionlint.yaml | .github/zizmor.yml) hooks=all ;;
      *) go=true ;;
    esac
    if [[ $status == D ]]; then
      hooks=all
    fi
  done <<<"$changes"

  printf 'go=%s\nfrontend=%s\nchart=%s\nsuperset=%s\ndocs=%s\nhooks=%s\n' "$go" "$frontend" "$chart" "$superset" "$docs" "$hooks"
}

main "$@"
