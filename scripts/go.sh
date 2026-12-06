#!/usr/bin/env bash
# Go toolchain in a container (nothing is installed on the host).
#   scripts/go.sh test ./...
#   scripts/go.sh build ./...
#   scripts/go.sh generate ./...
# Module and build caches kept in Docker volumes (bf-gomod, bf-gocache).
#
# BF_GO_COPY=1 scripts/go.sh test ./cmd/... ./internal/...   (build, vet, test: nothing that writes
# into the repository; not "./...", which would also walk data/, mounted as is)
#   Works on a fresh copy of the code, sent by a tar stream into a throwaway volume,
#   instead of the repository mount. Docker Desktop can serve a stale mount: new files
#   missing, old content of a modified file. data/ and upstream/ (data that does not change
#   during a test) stay mounted read-only.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
IMAGE="golang:1.27.4-alpine"

# GO_DOCKER_ARGS holds several docker options: split on purpose.
# shellcheck disable=SC2086
if [ "${BF_GO_COPY:-}" != 1 ]; then
    exec docker run --rm ${TTY:+-it} \
        -v "$ROOT:/src" -w /src \
        -v bf-gomod:/go/pkg/mod -v bf-gocache:/root/.cache/go-build \
        -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false \
        ${GO_DOCKER_ARGS:-} "$IMAGE" go "$@"
fi

vol="bf-gosrc-$$-$RANDOM"
docker volume create "$vol" >/dev/null
trap 'docker volume rm -f "$vol" >/dev/null 2>&1 || true' EXIT
copy=(go.mod go.sum cmd internal)
[ -d "$ROOT/analysis" ] && copy+=(analysis)
# The importable examples of the docs, which tests reload (internal/bounty).
[ -d "$ROOT/docs/web/examples" ] && copy+=(docs/web/examples)
COPYFILE_DISABLE=1 tar -C "$ROOT" -cf - "${copy[@]}" |
    docker run --rm -i -v "$vol:/src" alpine:3.23 tar -xf - -C /src
mounts=()
[ -d "$ROOT/data" ] && mounts+=(-v "$ROOT/data:/src/data:ro")
[ -d "$ROOT/upstream" ] && mounts+=(-v "$ROOT/upstream:/src/upstream:ro")
# shellcheck disable=SC2086
docker run --rm ${TTY:+-it} \
    -v "$vol:/src" ${mounts[@]+"${mounts[@]}"} -w /src \
    -v bf-gomod:/go/pkg/mod -v bf-gocache:/root/.cache/go-build \
    -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false \
    ${GO_DOCKER_ARGS:-} "$IMAGE" go "$@"
