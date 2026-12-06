#!/usr/bin/env bash
# ADB over Wi-Fi from a container (nothing is installed on the host), with Google's official ADB.
# On the phone: Developer options > Wireless debugging > enable.
#   BF_PHONE=<ip:port> scripts/adb.sh install -r data/out/bf-dev-....apk
#   BF_PHONE=<ip:port> scripts/adb.sh logcat -d
# First use: add BF_PAIR="<pairing ip:port> <code>" to pair in the same session.
#   BF_PAIR="192.0.2.104:36609 123456" BF_PHONE=192.0.2.104:39825 scripts/adb.sh devices -l
# BF_PHONE is the address shown at the top of the "Wireless debugging" screen (a different port from pairing).
# The ADB key is kept in data/keys/adb (outside git) so as not to pair again every time.
# "host" network required: from Docker Desktop's bridge network, the phone was not reachable.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
IMAGE="bf-adb:latest"
if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
    docker build --platform linux/amd64 -t "$IMAGE" "$ROOT/docker/adb"
fi
mkdir -p "$ROOT/data/keys/adb"

: "${BF_PHONE:?set BF_PHONE=<ip:port> (Wireless debugging screen)}"
steps="adb start-server >/dev/null 2>&1"
[[ -n "${BF_PAIR:-}" ]] && steps+=" && adb pair $BF_PAIR"
steps+=" && adb connect $BF_PHONE && sleep 1 && adb -s $BF_PHONE $(printf '%q ' "$@")"

exec docker run --rm --platform linux/amd64 --network host ${TTY:+-it} \
    -v "$ROOT:/repo" -v "$ROOT/data:/data" -v "$ROOT/data/keys/adb:/root/.android" \
    -w /repo "$IMAGE" bash -c "$steps"
