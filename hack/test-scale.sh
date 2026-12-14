#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
readonly root

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0") [--ci] [<flag of test/scale>...]

Runs the load test of test/scale against a throwaway Postgres container (hack/test-db.sh) with
4 GiB of memory, 4 CPUs and the settings of docs/scale.md, and removes it afterwards. Without
--ci it writes the full size of docs/scale.md (100,000 people, 13 months; about 15 GB of disk
and half an hour); --ci writes a tenth of the people, cost centres and keys and fails when a
query is over the limits of docs/scale.md or the monthly sums differ from the daily sums.
Further flags go to test/scale (go run ./test/scale -h). Needs Docker.
USAGE
  exit "${1:-2}"
}

main() {
  local preset=()
  case "${1:-}" in
    -h | --help) usage 0 ;;
    --ci)
      preset=(-people 10000 -active 3000 -cost-centres 1000 -keys 200 -machines 50 -agents 10
        -runs 5 -chart-runs 5 -export-runs 1 -write-for 10s
        -max-page 10s -max-chart 2s -max-export 60s -max-batch 5s)
      shift
      ;;
  esac

  cd "$root"

  bin="$(mktemp -d)"
  trap 'rm -rf "$bin"' EXIT
  go build -o "$bin/scale" ./test/scale

  hack/test-db.sh --memory 4g --cpus 4 \
    --setting shared_buffers=1GB --setting effective_cache_size=3GB --setting work_mem=32MB \
    --setting maintenance_work_mem=512MB --setting max_wal_size=4GB --setting random_page_cost=1.1 \
    "$bin/scale" ${preset[@]+"${preset[@]}"} "$@"
}

main "$@"
