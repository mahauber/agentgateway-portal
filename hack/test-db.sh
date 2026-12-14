#!/usr/bin/env bash
set -euo pipefail

readonly name="agp-db-$$"
versions="$(dirname "${BASH_SOURCE[0]}")/versions.sh"
readonly versions

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0") [--postgres <major>] [--memory <size>] [--cpus <n>] [--setting <name>=<value>]...
       <command> [<argument>...]

Starts a throwaway Postgres container agp-db-<pid> with a memory limit on a random port of
127.0.0.1, runs the command with TEST_DATABASE_URL pointing at its database postgres, and
removes the container with its volumes afterwards. Needs Docker.

  --postgres <major>        PostgreSQL major, one of the images of postgres in test/versions
                            (hack/versions.sh refs postgres); default the newest
  --memory <size>           memory limit of the container, also its /dev/shm; default 512m
  --cpus <n>                CPUs the container may use; default no limit
  --setting <name>=<value>  a server setting, passed as -c <name>=<value>; repeatable
USAGE
  exit "${1:-2}"
}

main() {
  local major="" memory=512m cpus="" settings=()
  while [[ $# -gt 0 ]]; do
    case "$1" in
      -h | --help) usage 0 ;;
      --postgres | --memory | --cpus | --setting)
        [[ $# -ge 2 ]] || usage
        case "$1" in
          --postgres) major="$2" ;;
          --memory) memory="$2" ;;
          --cpus) cpus="$2" ;;
          --setting) settings+=(-c "$2") ;;
        esac
        shift 2
        ;;
      -*) usage ;;
      *) break ;;
    esac
  done
  [[ $# -gt 0 ]] || usage
  local refs ref image=""
  refs="$("$versions" refs postgres)"
  while IFS= read -r ref; do
    if [[ -z $major ]] || [[ ${ref#*:} == "$major".* ]]; then
      image="$ref"
      break
    fi
  done <<<"$refs"
  if [[ -z $image ]]; then
    echo "no image of PostgreSQL $major in test/versions; supported:" >&2
    printf '%s\n' "$refs" >&2
    exit 2
  fi

  local limits=(--memory "$memory" --shm-size "$memory")
  if [[ -n $cpus ]]; then
    limits+=(--cpus "$cpus")
  fi
  docker run --detach --name "$name" "${limits[@]}" --env POSTGRES_HOST_AUTH_METHOD=trust \
    --publish 127.0.0.1::5432 "$image" postgres ${settings[@]+"${settings[@]}"} >/dev/null
  trap 'docker rm --force --volumes "$name" >/dev/null' EXIT

  local ready=false
  for _ in $(seq 60); do
    if docker exec "$name" pg_isready --host 127.0.0.1 --username postgres --quiet; then
      ready=true
      break
    fi
    sleep 1
  done

  if [[ "$ready" != true ]]; then
    echo "postgres in $name did not get ready within 60 seconds" >&2
    exit 1
  fi

  local port
  port="$(docker port "$name" 5432/tcp | sed -n 1p)"

  TEST_DATABASE_URL="postgres://postgres@127.0.0.1:${port##*:}/postgres?sslmode=disable" "$@"
}

main "$@"
