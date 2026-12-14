#!/usr/bin/env bash
set -euo pipefail

readonly image="golang:1.27.5-trixie@sha256:0927a69e8e51ee2a7c8a9eebd81faf0dc9b363f3192a7e84f8c9b41635565f3c"

usage() {
  cat >&2 <<USAGE
usage: $(basename "$0")

Downloads the Go modules and the Linux envtest binaries of the version hack/versions.sh envtest
prints on the host, then runs go test -race ./... in a throwaway container without network
(docker run --network none), with the module cache and the envtest binaries mounted read-only and
the source read-only. A test that reaches the network fails there. Without a default route kube-apiserver finds no address to
advertise, so a wrapper passes --advertise-address=192.0.2.1 (TEST-NET-1, never routed). Needs
Docker.
USAGE
  exit "${1:-2}"
}

main() {
  case "${1:-}" in
    -h | --help) usage 0 ;;
    "") ;;
    *) usage ;;
  esac

  local root modcache arch envtest assets envtest_version
  root="$(git rev-parse --show-toplevel)"
  envtest_version="$("$root/hack/versions.sh" envtest)"
  modcache="$(go env GOMODCACHE)"
  arch="$(go env GOARCH)"
  envtest="${XDG_CACHE_HOME:-$HOME/.cache}/agentgateway-portal/envtest-linux-${arch}"

  (cd "$root" && go mod download)
  mkdir -p "$envtest"
  assets="$(setup-envtest use -p path --os linux --arch "$arch" --bin-dir "$envtest" "$envtest_version")"

  docker run --rm --network none --memory 4g \
    --volume "$root:/src:ro" \
    --volume "$modcache:/gomod:ro" \
    --volume "$envtest:/envtest:ro" \
    --env GOMODCACHE=/gomod \
    --env GOCACHE=/tmp/gocache \
    --env GOFLAGS=-mod=readonly \
    --env GOPROXY=off \
    --env GOTOOLCHAIN=local \
    --env "KUBEBUILDER_ASSETS=/envtest/${assets#"$envtest"/}" \
    --env TEST_ASSET_KUBE_APISERVER=/tmp/kube-apiserver \
    --workdir /src \
    "$image" sh -c '
      printf "#!/bin/sh\nexec \"\$KUBEBUILDER_ASSETS/kube-apiserver\" \"\$@\" --advertise-address=192.0.2.1\n" >/tmp/kube-apiserver
      chmod +x /tmp/kube-apiserver
      exec go test -race ./...'
}

main "$@"
