#!/usr/bin/env bash
# Uploads the game data to the S3 bucket of the Go server (BF_STORAGE=s3, docs/s3.md),
# from an rclone container (nothing is installed on the host):
#   data/game/assets                                 -> <bucket>/<prefix>game_content/
#   data/game/mst-json                               -> mst/
#   data/sources/bf-private-server-data/archive      -> archive/
#   upstream/bf-private-server/server/deploy/system  -> system/
# These are the mounts of docker/dev/compose.yaml, under the server's default prefixes.
#
#   scripts/s3-sync.sh                    everything (rclone copy: deletes nothing in the bucket)
#   scripts/s3-sync.sh mst system         only these parts (game_content, mst, archive, system)
#   S3_SYNC_DELETE=1 scripts/s3-sync.sh   rclone sync: removes from the bucket what is no longer on disk
#   scripts/s3-sync.sh --dry-run          extra rclone options, after the parts
#
# Variables (defaults: the docker/dev/compose.s3.yaml stack):
#   BF_S3_NETWORK     Docker network where the service is reached  bf-dev_default
#                     ("host" for a public S3 service)
#   BF_S3_ENDPOINT    URL of the service                         http://rustfs:9000
#   BF_S3_BUCKET      bucket (created if missing)                bf-jeu
#   BF_S3_PREFIX      key prefix                                 (empty)
#   BF_S3_ACCESS_KEY, BF_S3_SECRET_KEY                           bfdev, bfdev-secret
#   BF_S3_REGION                                                 us-east-1
# The server lists the bucket at startup: restart it after an upload.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
IMAGE="rclone/rclone:1.75.2"

net="${BF_S3_NETWORK:-bf-dev_default}"
endpoint="${BF_S3_ENDPOINT:-http://rustfs:9000}"
bucket="${BF_S3_BUCKET:-bf-jeu}"
prefix="${BF_S3_PREFIX:-}"
prefix="${prefix#/}"
prefix="${prefix%/}"
[ -n "$prefix" ] && prefix="$prefix/"
mode=copy
[ "${S3_SYNC_DELETE:-}" = "1" ] && mode=sync

# Parts: name in the bucket -> repository directory.
declare -a names=(game_content mst archive system)
src() {
    case "$1" in
        game_content) echo "$ROOT/data/game/assets" ;;
        mst) echo "$ROOT/data/game/mst-json" ;;
        archive) echo "$ROOT/data/sources/bf-private-server-data/archive" ;;
        system) echo "$ROOT/upstream/bf-private-server/server/deploy/system" ;;
        *) return 1 ;;
    esac
}

parts=()
extra=()
for a in "$@"; do
    if src "$a" >/dev/null 2>&1; then
        parts+=("$a")
    else
        extra+=("$a")
    fi
done
[ ${#parts[@]} -eq 0 ] && parts=("${names[@]}")

if [ "$net" != "host" ] && ! docker network inspect "$net" >/dev/null 2>&1; then
    echo "s3-sync.sh: Docker network $net missing; start the S3 stack:" >&2
    echo "  docker compose -f docker/dev/compose.yaml -f docker/dev/compose.s3.yaml up -d rustfs s3-bucket" >&2
    echo "  (or choose the network with BF_S3_NETWORK, e.g. BF_S3_NETWORK=bf-s3_default)" >&2
    exit 2
fi

mounts=()
for p in "${parts[@]}"; do
    dir="$(src "$p")"
    if [ ! -d "$dir" ]; then
        echo "s3-sync.sh: $dir missing (game data: scripts/fetch-data.sh)" >&2
        exit 2
    fi
    mounts+=(-v "$dir:/src/$p:ro")
done

# The key and the secret go through the environment: exported here, then "-e NAME" without a value.
# Never in the arguments of docker run, which the host's process list shows.
export RCLONE_CONFIG_S3_ACCESS_KEY_ID="${BF_S3_ACCESS_KEY:-bfdev}"
export RCLONE_CONFIG_S3_SECRET_ACCESS_KEY="${BF_S3_SECRET_KEY:-bfdev-secret}"

rclone() {
    docker run --rm --network "$net" "${mounts[@]}" \
        -e RCLONE_CONFIG=/dev/null \
        -e RCLONE_CONFIG_S3_TYPE=s3 \
        -e RCLONE_CONFIG_S3_PROVIDER=Other \
        -e RCLONE_CONFIG_S3_ENDPOINT="$endpoint" \
        -e RCLONE_CONFIG_S3_REGION="${BF_S3_REGION:-us-east-1}" \
        -e RCLONE_CONFIG_S3_ACCESS_KEY_ID \
        -e RCLONE_CONFIG_S3_SECRET_ACCESS_KEY \
        -e RCLONE_CONFIG_S3_FORCE_PATH_STYLE=true \
        "$IMAGE" "$@"
}

rclone mkdir "s3:$bucket"
for p in "${parts[@]}"; do
    echo "== $p -> s3:$bucket/$prefix$p ($mode)"
    # --checksum: local MD5 against ETag (objects uploaded in one piece); an unchanged file
    # is not re-uploaded. No link or hidden file excluded: the bucket is the directory.
    rclone "$mode" "/src/$p" "s3:$bucket/$prefix$p" --checksum --fast-list \
        --transfers 32 --checkers 32 --stats 30s --stats-one-line --stats-log-level NOTICE ${extra[@]+"${extra[@]}"}
done
echo "s3-sync.sh: done; restart bfserver so that it reloads the bucket."
