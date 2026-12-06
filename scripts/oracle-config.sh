#!/usr/bin/env bash
# Generates the config of the oracle server (joppe2001) for phase 0, in data/oracle/ (outside git).
#   scripts/tools.sh bash scripts/oracle-config.sh <public host:port>
# The public host is the one announced to the client in /dls: the address of the capture proxy,
# so that all traffic goes through it.
set -euo pipefail
PUBLIC_HOST=${1:?usage: oracle-config.sh <host:port>}
SRC=/repo/upstream/bf-private-server/server/deploy/config.docker.json
OUT=/data/oracle/config.phase0.json
mkdir -p "$(dirname "$OUT")"
grep -q '"public_host"' "$SRC" || { echo "public_host missing from $SRC" >&2; exit 1; }
sed -E "s|(\"public_host\"[[:space:]]*:[[:space:]]*)\"[^\"]*\"|\1\"$PUBLIC_HOST\"|" "$SRC" > "$OUT"
grep -n '"public_host"' "$OUT"
