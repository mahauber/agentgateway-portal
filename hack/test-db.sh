#!/usr/bin/env bash
set -euo pipefail

readonly image="postgres:19.0-trixie@sha256:4ea94de574c17f0372722806c949757050fbb1cd7648410fe45d6bba275cc00e"
readonly name="agp-db-$$"

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0") <command> [<argument>...]

Starts a throwaway Postgres container agp-db-<pid> with a memory limit on a random port of
127.0.0.1, runs the command with TEST_DATABASE_URL pointing at its database postgres, and
removes the container with its volumes afterwards. Needs Docker.
USAGE
  exit "${1:-2}"
}

main() {
  case "${1:-}" in
    -h | --help) usage 0 ;;
    "" | -*) usage ;;
  esac

  docker run --detach --name "$name" --memory 512m --env POSTGRES_HOST_AUTH_METHOD=trust \
    --publish 127.0.0.1::5432 "$image" >/dev/null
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
