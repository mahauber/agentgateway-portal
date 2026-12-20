#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
readonly root
readonly valkey_image="docker.io/valkey/valkey:9.1.5@sha256:92ba8a0e8a8830667bf251bf1784f154bbe9ac3087d80d2c65463ac079f4397e"
readonly ratelimit_image="docker.io/envoyproxy/ratelimit:1a27121a@sha256:2eaa3f1e1d01f22352fc058624a6e98637f708e8bd6d53d6ef74a857afe8d6c2"

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0") [--ci] [<flag of test/scale>...]

Runs the load test of test/scale against a throwaway Postgres container (hack/test-db.sh) with
4 GiB of memory, 4 CPUs and the settings of docs/scale.md, beside Valkey and the rate limit
service of the kind test with the budgets of test/scale, and removes them afterwards. Without
--ci it writes the full size of docs/scale.md (100,000 people, 13 months; about 15 GB of disk
and half an hour); --ci writes a tenth of the people, cost centres and keys and fails when a
query is over the limits of docs/scale.md or the monthly sums differ from the daily sums.
Further flags go to test/scale (go run ./test/scale -h). Needs Docker.
USAGE
  exit "${1:-2}"
}

ratelimit() {
  local bin="$1" net="$2" port health i
  "$bin/scale" -ratelimit-config "$bin/data/ratelimit/config/budgets.yaml"
  docker network create "$net" >/dev/null
  docker run -d --name "$net-valkey" --network "$net" --network-alias valkey --memory 512m "$valkey_image" >/dev/null
  docker create --name "$net-ratelimit" --network "$net" --memory 512m --cpus 2 \
    -p 127.0.0.1::8081 -p 127.0.0.1::8080 \
    -e LOG_LEVEL=warn -e REDIS_SOCKET_TYPE=tcp -e REDIS_URL=valkey:6379 -e RUNTIME_ROOT=/data \
    -e RUNTIME_SUBDIRECTORY=ratelimit -e RUNTIME_WATCH_ROOT=false -e USE_STATSD=false -e DISABLE_STATS=true \
    -e RUNTIME_IGNOREDOTFILES=true -e HEALTHY_WITH_AT_LEAST_ONE_CONFIG_LOADED=true \
    -e USE_CALENDAR_MONTH_RATE_LIMIT=true "$ratelimit_image" /bin/ratelimit >/dev/null
  docker cp "$bin/data/." "$net-ratelimit:/data" >/dev/null
  docker start "$net-ratelimit" >/dev/null
  port="$(docker port "$net-ratelimit" 8081/tcp | head -n 1 | awk -F: '{ print $NF }')"
  health="$(docker port "$net-ratelimit" 8080/tcp | head -n 1 | awk -F: '{ print $NF }')"
  for i in $(seq 1 60); do
    if curl -fsS "http://127.0.0.1:$health/healthcheck" >/dev/null 2>&1; then
      printf '127.0.0.1:%s\n' "$port"
      return
    fi
    sleep 1
  done
  echo "the rate limit service did not turn healthy within $i s" >&2
  docker logs "$net-ratelimit" >&2
  exit 1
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
  net="agp-scale-$$"
  trap 'docker rm -f "$net-ratelimit" "$net-valkey" >/dev/null 2>&1 || true; docker network rm "$net" >/dev/null 2>&1 || true; rm -rf "$bin"' EXIT
  go build -o "$bin/scale" ./test/scale

  local address
  address="$(ratelimit "$bin" "$net")"

  hack/test-db.sh --memory 4g --cpus 4 \
    --setting shared_buffers=1GB --setting effective_cache_size=3GB --setting work_mem=32MB \
    --setting maintenance_work_mem=512MB --setting max_wal_size=4GB --setting random_page_cost=1.1 \
    "$bin/scale" -ratelimit "$address" ${preset[@]+"${preset[@]}"} "$@"
}

main "$@"
