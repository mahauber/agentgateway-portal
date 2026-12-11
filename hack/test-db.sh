#!/usr/bin/env bash
set -euo pipefail

readonly name="agp-db-$$"

readonly image_18="postgres:18.7-trixie@sha256:64c8b0d31e4ab6ea665e8426ea406a94bf52de3c05b3a4a8bf713704eefa9328"
readonly image_19="postgres:19.0-trixie@sha256:4ea94de574c17f0372722806c949757050fbb1cd7648410fe45d6bba275cc00e"

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0") [--postgres <major>] <command> [<argument>...]

Starts a throwaway Postgres container agp-db-<pid> with a memory limit on a random port of
127.0.0.1, runs the command with TEST_DATABASE_URL pointing at its database postgres, and
removes the container with its volumes afterwards. Needs Docker.

  --postgres <major>  PostgreSQL major, 18 (${image_18%%@*}) or 19 (${image_19%%@*});
                      default 19
USAGE
  exit "${1:-2}"
}

main() {
  local major=19
  case "${1:-}" in
    -h | --help) usage 0 ;;
    --postgres)
      major="${2:-}"
      shift 2 || usage
      ;;
  esac
  case "${1:-}" in
    "" | -*) usage ;;
  esac
  local image
  case "$major" in
    18) image="$image_18" ;;
    19) image="$image_19" ;;
    *)
      echo "unknown PostgreSQL major: $major (want 18 or 19)" >&2
      exit 2
      ;;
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
