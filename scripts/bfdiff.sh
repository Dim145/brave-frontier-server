#!/usr/bin/env bash
# bfdiff in a container attached to the networks of the oracle and of the Go server (docker/diff/compose.yaml).
#   scripts/bfdiff.sh extract -o data/diff/corpus.json data/corpus/session-*.jsonl
#   scripts/bfdiff.sh run -a http://oracle:9960 -b http://bfserver:8080 data/diff/corpus.json
#   BFDIFF_NET_B=bf-phase0_default scripts/bfdiff.sh run -a http://oracle:9960 -b http://oracle:9960 …
# Paths are relative to the repository root (mounted on /src).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
COMPOSE="$ROOT/docker/diff/compose.yaml"

net_a="${BFDIFF_NET_A:-bf-phase0_default}"
net_b="${BFDIFF_NET_B:-bf-dev_default}"
for net in "$net_a" "$net_b"; do
    if ! docker network inspect "$net" >/dev/null 2>&1; then
        echo "bfdiff.sh: Docker network $net missing." >&2
        echo "  Start the matching stack (docker/phase0 or docker/dev), or choose another" >&2
        echo "  network with BFDIFF_NET_A / BFDIFF_NET_B (e.g. BFDIFF_NET_B=bf-phase0_default)." >&2
        exit 2
    fi
done
for vol in bf-gomod bf-gocache; do # Go caches, shared with scripts/go.sh
    docker volume create "$vol" >/dev/null
done

cd "$ROOT"
tty_flag=()
[ -t 0 ] && [ -t 1 ] || tty_flag=(-T) # without a terminal (CI, redirection): no pseudo-TTY
# ${a[@]+…}: an empty array also passes with "set -u" under bash 3.2 (macOS).
exec docker compose -f "$COMPOSE" run --rm ${tty_flag[@]+"${tty_flag[@]}"} bfdiff "$@"
