#!/usr/bin/env bash
# Production data (docs/production-data.md): the game files of bf-dev as a single
# flat tree, and its zip bundle, rebuilt from the current sources. Docker only.
#
#   scripts/prod-data.sh             data/prod/<YYYYMMDD>/: tree, manifest, report, zip
#   scripts/prod-data.sh --analyze   the merge checks only; nothing is written
#
# Sources, read from the configuration of bf-dev (docker inspect of the running container; otherwise
# docker compose config of docker/dev/compose.yaml, and of compose.layers.yaml if it exists):
#   BF_ASSETS_DIRS (the layers then the dump)  -> brave-frontier-data/game_content/  (merge)
#   BF_MST_ROOT, BF_ARCHIVE_ROOT, BF_SYSTEM_ROOT -> mst/, archive/, system/
#   BF_BALANCE_ROOT (volume bf-dev_bfbalance)  -> balance/   (tar stream, read-only)
#   BF_WEB_POWER_FILE                          -> extras/power.json
# Never the database (/data/db), nor logs, nor forge-clears.jsonl.
#
# Variables:
#   BF_PROD_SOURCE  container whose configuration is read     bf-dev-bfserver-1
#   BF_PROD_DATE    name of the output directory              today's date (YYYYMMDD)
#
# Output, a new directory (never rewritten; a second run the same day: BF_PROD_DATE=YYYYMMDD-2):
#   data/prod/<YYYYMMDD>/brave-frontier-data/          the tree
#   data/prod/<YYYYMMDD>/MANIFEST.tsv                  path, size, sha256 of each file
#   data/prod/<YYYYMMDD>/BUILD.txt                     sources, merge, special cases, checks
#   data/prod/<YYYYMMDD>/brave-frontier-data-<YYYYMMDD>.zip (+ .sha256)   the tree, the manifest and the report
# (Bundles built before 2026-12-06 hold MANIFESTE.tsv and CONSTRUCTION.txt instead, with the
# header "chemin taille sha256": scripts/prod-data-s3.sh reads both.)
# The zip is built in the tools container, checked there (unzip -t, then every entry against the
# manifest) and only then copied to the output, where the copy is read back.
# Space needed on the host: about twice the data (3.3 GiB of tree, 2.9 GiB of zip); in Docker's
# virtual machine: the size of the zip, for the time of the build.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
IMAGE="bf-tools:phase0"
SRC="${BF_PROD_SOURCE:-bf-dev-bfserver-1}"
DATE="${BF_PROD_DATE:-$(date +%Y%m%d)}"
OUT="$ROOT/data/prod/$DATE"

case "$DATE" in
    *[!A-Za-z0-9_-]* | "") echo "prod-data.sh: invalid BF_PROD_DATE: $DATE" >&2; exit 2 ;;
esac

if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
    docker build -t "$IMAGE" -f "$ROOT/docker/tools/Dockerfile" "$ROOT/docker/tools"
fi

# The configuration of bf-dev, as JSON on the output (never written to disk: it carries
# the server's environment).
config() {
    if docker container inspect "$SRC" >/dev/null 2>&1; then
        docker container inspect "$SRC"
    else
        # compose.layers.yaml (the content layers of this server) is optional.
        local files=(-f docker/dev/compose.yaml)
        [ -f "$ROOT/docker/dev/compose.layers.yaml" ] && files+=(-f docker/dev/compose.layers.yaml)
        echo "prod-data.sh: container $SRC missing, configuration from docker compose ${files[*]}" >&2
        (cd "$ROOT" && docker compose -p bf-dev "${files[@]}" config --format json)
    fi
}

tool() { # tool <mounts…> -- <command…>: in the tools container, repository read-only
    local mounts=()
    while [ "$1" != "--" ]; do mounts+=("$1"); shift; done
    shift
    docker run --rm -i -v "$ROOT:/repo:ro" ${mounts[@]+"${mounts[@]}"} "$IMAGE" "$@"
}

# The Python code is passed as an argument, read here on the host: under load, Docker Desktop can serve
# through the mount a stale (even truncated) version of a file that just changed.
PY="$(cat "$ROOT/scripts/prod_data.py")"

case "${1:-}" in
    --analyze) [ $# -eq 1 ] || { echo "usage: scripts/prod-data.sh [--analyze]" >&2; exit 2; } ;;
    "") ;;
    *) echo "usage: scripts/prod-data.sh [--analyze]" >&2; exit 2 ;;
esac
if [ -z "${1:-}" ] && [ -e "$OUT" ]; then
    echo "prod-data.sh: $OUT already exists; choose another name (BF_PROD_DATE=$DATE-2)" >&2
    exit 2
fi

# The plan: the sources to list on the host, the overlay (a Docker volume, or a directory of the repository).
plan="$(config | tool -- python3 -I -c "$PY" plan --config - --host "$ROOT")"

# The host's view (size, date, path of each source file), compared in the container
# with that of the mounts: a stale view from Docker Desktop stops the build.
if stat -c %s / >/dev/null 2>&1; then STAT=(stat -c '%s %Y %n'); else STAT=(stat -f '%z %m %N'); fi
host_view() {
    printf '\n%s\n' "-----HOST-LIST-----"
    printf '%s\n' "$plan" | sed -n 's/^LIST=//p' | while IFS= read -r rel; do
        [ -e "$ROOT/$rel" ] || continue
        (cd "$ROOT" && find "$rel" -type f -exec "${STAT[@]}" {} +)
    done
}
feed() { config; host_view; }

if [ "${1:-}" = "--analyze" ]; then
    feed | tool -- python3 -I -c "$PY" analyze --config - --host "$ROOT"
    exit $?
fi

vol="$(printf '%s\n' "$plan" | sed -n 's/^OVERLAY_VOLUME=//p')"
dir="$(printf '%s\n' "$plan" | sed -n 's/^OVERLAY_DIR=//p')"
balance=()
if [ -n "$vol" ]; then
    case "$vol" in *[!A-Za-z0-9_.-]*) echo "prod-data.sh: unexpected volume: $vol" >&2; exit 2 ;; esac
    docker volume inspect "$vol" >/dev/null
    balance=(-v "$vol:/src/balance-volume:ro")
    srcbal="/src/balance-volume/$dir"
elif [ -n "$dir" ]; then
    balance=(-v "$ROOT/$dir:/src/balance-dir:ro")
    srcbal="/src/balance-dir"
else
    srcbal=""
fi

echo "== free space: host, then Docker's virtual machine"
df -h "$ROOT/data" | tail -1
docker run --rm alpine:3.23 df -h / | tail -1

mkdir -p "$OUT"
echo "== building in $OUT"
feed | tool -v "$OUT:/out" ${balance[@]+"${balance[@]}"} -- bash -c '
    set -euo pipefail
    hote="$1"; date="$2"; srcbal="$3"; py="$4"
    mkdir /out/brave-frontier-data
    if [ -n "$srcbal" ]; then
        mkdir /out/brave-frontier-data/balance
        # Tar stream, the source read-only.
        tar -C "$srcbal" -cf - . | tar -C /out/brave-frontier-data/balance --no-same-owner -xf -
    fi
    python3 -I -c "$py" merge --config - --host "$hote" --repo /repo \
        --out /out/brave-frontier-data --report /out/BUILD.txt --manifest /out/MANIFEST.tsv
    cd /out
    zip="brave-frontier-data-$date.zip"
    echo "== bundle $zip"
    # The zip is built and checked in the container, then copied to the output: under load, a large
    # file written through the mount can come out with blocks of zeros, and a checksum taken after
    # the write only describes the damaged file.
    work="$(mktemp -d)"
    # Sorted list: the same tree gives the same zip. Images, sounds and zips stored as they are.
    { printf "%s\n" MANIFEST.tsv BUILD.txt; find brave-frontier-data -type f | LC_ALL=C sort; } |
        zip -q -X -D -n .png:.jpg:.jpeg:.gif:.mp3:.mp4:.ogg:.zip -@ "$work/$zip"
    echo "== checking the zip (unzip -t, then every entry against the manifest)"
    unzip -tq "$work/$zip" >/dev/null
    python3 -I -c "$py" checkzip --zip "$work/$zip" --manifest /out/MANIFEST.tsv --report /out/BUILD.txt
    sum="$(sha256sum "$work/$zip" | cut -d" " -f1)"
    # The copy is read back: it is kept only when it has the checksum of the checked zip.
    copied=""
    for try in 1 2 3; do
        cp "$work/$zip" "$zip.part"
        if [ "$(sha256sum "$zip.part" | cut -d" " -f1)" = "$sum" ]; then copied=yes; break; fi
        echo "prod-data.sh: copy $try of the zip to the output differs from the checked zip" >&2
        rm -f "$zip.part"
    done
    [ -n "$copied" ] || { echo "prod-data.sh: the zip could not be copied to the output undamaged" >&2; exit 1; }
    mv "$zip.part" "$zip"
    rm -rf "$work"
    printf "%s  %s\n" "$sum" "$zip" > "$zip.sha256"
    cat "$zip.sha256"
' _ "$ROOT" "$DATE" "$srcbal" "$PY"

echo "== done: $OUT"
ls -la "$OUT"
du -sh "$OUT/brave-frontier-data"
