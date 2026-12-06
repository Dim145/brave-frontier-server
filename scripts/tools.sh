#!/usr/bin/env bash
# Runs a command in the tools container (nothing installed on the host).
#   scripts/tools.sh bash scripts/fetch-data.sh
#   TTY=1 scripts/tools.sh bash          # interactive shell
#   BF_TOOLS_NAME=<name> scripts/tools.sh <long command>   # detached, named container:
#       follow with `docker logs -f <name>`, stop with `docker stop <name>`
# The repository is mounted on /repo (current directory) and data/ on /data.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
IMAGE="bf-tools:phase0"

if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
    docker build -t "$IMAGE" -f "$ROOT/docker/tools/Dockerfile" "$ROOT/docker/tools"
fi

mkdir -p "$ROOT/data"
exec docker run --rm ${TTY:+-it} ${BF_TOOLS_NAME:+-d --name "$BF_TOOLS_NAME"} \
    -v "$ROOT:/repo" \
    -v "$ROOT/data:/data" \
    -w /repo \
    "$IMAGE" "$@"
