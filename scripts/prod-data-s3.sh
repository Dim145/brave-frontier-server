#!/usr/bin/env bash
# Loads the production data (scripts/prod-data.sh) into an S3 bucket, under a prefix:
# where the server reads it with BF_STORAGE=s3 (docs/production-data.md). Docker only:
# rclone/rclone:1.75.2, and bf-tools:phase0 to open and check a zip bundle.
#
#   scripts/prod-data-s3.sh brave-frontier-data-<YYYYMMDD>.zip
#       the bundle: opened in a temporary Docker volume (bf-prod-data-bundle, removed at the
#       end), each file checked against its MANIFEST.tsv (MANIFESTE.tsv in a bundle built
#       before 2026-12-06), then uploaded
#   scripts/prod-data-s3.sh data/prod/<YYYYMMDD>/brave-frontier-data
#       an already opened tree (also checked if MANIFEST.tsv, or MANIFESTE.tsv, is next to it)
#
# Variables, the server's own: a docker/prod .env works as is
#   (set -a; . docker/prod/.env; set +a; scripts/prod-data-s3.sh …):
#   BF_S3_ENDPOINT      http(s)://host[:port], or host[:port] and BF_S3_SECURE    required
#   BF_S3_BUCKET        bucket (created if missing, if the key allows it)        required
#   BF_S3_PREFIX        key prefix: the server's root in the bucket              empty
#   BF_S3_ACCESS_KEY, BF_S3_SECRET_KEY                                          empty: anonymous
#   BF_S3_REGION                                                                us-east-1
#   BF_S3_SECURE        TLS when BF_S3_ENDPOINT has no scheme                    true
#   BF_S3_BUCKET_LOOKUP dns: bucket.host; otherwise host/bucket                  auto
#   BF_S3_NETWORK       Docker network to reach the service from: the one of the  empty: default network
#                       stack (bf-prod_default) for an unpublished S3
#   BF_PROD_OVERLAY     balance/ (the overlay, which the admin modifies):         if-absent
#                       if-absent: uploaded only if the bucket has nothing under balance/ yet
#                       (first install; never overwrites what the admin wrote);
#                       replace: rclone sync, exactly the bundle's overlay; never
#   BF_PROD_S3_SYNC     1: rclone sync for game_content, mst, archive, system,    copy
#                       extras (removes from the bucket what is no longer in the bundle)
# The rest of the bucket is not touched (forge-clears.jsonl, dumps). The server lists the bucket
# at startup: restart it after an upload (the overlay, for its part, is reloaded every 2 s).
set -euo pipefail

RCLONE="rclone/rclone:1.75.2"
TOOLS="bf-tools:phase0"

src="${1:?usage: scripts/prod-data-s3.sh <.zip bundle | brave-frontier-data tree>}"
endpoint="${BF_S3_ENDPOINT:?BF_S3_ENDPOINT missing}"
bucket="${BF_S3_BUCKET:?BF_S3_BUCKET missing}"
prefix="${BF_S3_PREFIX:-}"
prefix="${prefix#/}"
prefix="${prefix%/}"
[ -n "$prefix" ] && prefix="$prefix/"
case "$endpoint" in
    http://* | https://*) ;;
    *) if [ "${BF_S3_SECURE:-true}" = "false" ]; then endpoint="http://$endpoint"; else endpoint="https://$endpoint"; fi ;;
esac
pathstyle=true
[ "${BF_S3_BUCKET_LOOKUP:-auto}" = "dns" ] && pathstyle=false
overlay="${BF_PROD_OVERLAY:-if-absent}"
case "$overlay" in if-absent | replace | never) ;; *) echo "BF_PROD_OVERLAY: if-absent, replace or never" >&2; exit 2 ;; esac
mode=copy
[ "${BF_PROD_S3_SYNC:-}" = "1" ] && mode=sync
net=()
[ -n "${BF_S3_NETWORK:-}" ] && net=(--network "$BF_S3_NETWORK")

# The opened bundle: a volume with a fixed name, removed on exit.
cleanup() { docker volume rm bf-prod-data-bundle >/dev/null 2>&1 || true; }

if [ -f "$src" ]; then
    case "$src" in *.zip) ;; *) echo "$src: a .zip or a directory expected" >&2; exit 2 ;; esac
    zip="$(cd "$(dirname "$src")" && pwd)/$(basename "$src")"
    if docker volume inspect bf-prod-data-bundle >/dev/null 2>&1; then
        echo "volume bf-prod-data-bundle already there (another upload in progress?)" >&2
        exit 2
    fi
    trap cleanup EXIT
    docker volume create bf-prod-data-bundle >/dev/null
    echo "== opening and checking $(basename "$zip")"
    docker run --rm -v "$zip:/bundle.zip:ro" -v bf-prod-data-bundle:/w "$TOOLS" bash -c '
        set -euo pipefail
        cd /w && unzip -q /bundle.zip
        # MANIFEST.tsv; MANIFESTE.tsv in a bundle built before 2026-12-06 (same columns)
        man=MANIFEST.tsv; [ -f "$man" ] || man=MANIFESTE.tsv
        test -f "$man" -a -d brave-frontier-data
        awk -F "\t" "NR > 1 { print \$3 \"  \" \$1 }" "$man" | sha256sum -c --quiet
        listed=$(awk -F "\t" "NR > 1" "$man" | wc -l)
        found=$(find brave-frontier-data -type f | wc -l)
        [ "$listed" = "$found" ] || { echo "files outside the manifest: $found found, $listed listed" >&2; exit 1; }
        echo "$man: $listed files checked"'
    mount=(-v bf-prod-data-bundle:/bundle:ro)
    tree=/bundle/brave-frontier-data
elif [ -d "$src" ]; then
    dir="$(cd "$src" && pwd)"
    [ -d "$dir/game_content" ] || { echo "$dir: not a data tree (game_content/ missing)" >&2; exit 2; }
    mount=(-v "$dir:/bundle/brave-frontier-data:ro")
    tree=/bundle/brave-frontier-data
    man=MANIFEST.tsv; [ -f "$dir/../$man" ] || man=MANIFESTE.tsv # the latter: built before 2026-12-06
    if [ -f "$dir/../$man" ]; then
        echo "== checking the tree against $(cd "$dir/.." && pwd)/$man"
        docker run --rm -v "$dir:/w/brave-frontier-data:ro" -v "$dir/../$man:/w/MANIFEST.tsv:ro" "$TOOLS" \
            bash -c 'cd /w && awk -F "\t" "NR > 1 { print \$3 \"  \" \$1 }" MANIFEST.tsv | sha256sum -c --quiet && echo "manifest: checked"'
    fi
else
    echo "$src: not found" >&2
    exit 2
fi

# The key and the secret go through the environment: exported here, then "-e NAME" with no value.
# Never in the arguments of docker run, which the host's process list shows.
export RCLONE_CONFIG_S3_ACCESS_KEY_ID="${BF_S3_ACCESS_KEY:-}"
export RCLONE_CONFIG_S3_SECRET_ACCESS_KEY="${BF_S3_SECRET_KEY:-}"

rclone() {
    docker run --rm ${net[@]+"${net[@]}"} "${mount[@]}" \
        -e RCLONE_CONFIG=/dev/null \
        -e RCLONE_CONFIG_S3_TYPE=s3 \
        -e RCLONE_CONFIG_S3_PROVIDER=Other \
        -e RCLONE_CONFIG_S3_ENDPOINT="$endpoint" \
        -e RCLONE_CONFIG_S3_REGION="${BF_S3_REGION:-us-east-1}" \
        -e RCLONE_CONFIG_S3_ACCESS_KEY_ID \
        -e RCLONE_CONFIG_S3_SECRET_ACCESS_KEY \
        -e RCLONE_CONFIG_S3_ENV_AUTH=false \
        -e RCLONE_CONFIG_S3_FORCE_PATH_STYLE="$pathstyle" \
        "$RCLONE" "$@"
}

echo "== bucket s3:$bucket ($endpoint), prefix \"$prefix\""
if ! rclone lsf --max-depth 1 "s3:$bucket" >/dev/null 2>&1; then
    rclone mkdir "s3:$bucket"
fi

# Finder or Explorer files, which a mere glance at the folder is enough to create: neither uploaded
# nor checked (prod_data.py already keeps them out of the bundle).
junk=(--exclude .DS_Store --exclude Thumbs.db)
opts=(--checksum --fast-list --transfers 32 --checkers 32 --stats 30s --stats-one-line --stats-log-level NOTICE "${junk[@]}")
for p in game_content mst archive system extras; do
    echo "== $p -> s3:$bucket/$prefix$p ($mode)"
    rclone "$mode" "$tree/$p" "s3:$bucket/$prefix$p" "${opts[@]}"
done

present="$(rclone lsf --max-depth 1 "s3:$bucket/${prefix}balance" 2>/dev/null | head -1 || true)"
case "$overlay" in
    never) echo "== balance: not uploaded (BF_PROD_OVERLAY=never)" ;;
    replace) echo "== balance -> s3:$bucket/${prefix}balance (sync: exactly the bundle's overlay)"
               rclone sync "$tree/balance" "s3:$bucket/${prefix}balance" "${opts[@]}" ;;
    if-absent)
        if [ -n "$present" ]; then
            echo "== balance: already in the bucket, kept as is (BF_PROD_OVERLAY=replace to overwrite it)"
        else
            echo "== balance -> s3:$bucket/${prefix}balance (first install)"
            rclone copy "$tree/balance" "s3:$bucket/${prefix}balance" "${opts[@]}"
        fi ;;
esac

echo "== check: every file of the bundle in the bucket, same MD5"
for p in game_content mst archive system extras; do
    rclone check "$tree/$p" "s3:$bucket/$prefix$p" --one-way --checksum --fast-list --checkers 32 "${junk[@]}" 2>&1 |
        grep -E "differences found|matching files|ERROR" | sed "s#^#$p : #"
done

cat <<EOF
== done. Server variables for this bucket (docs/production-data.md):
BF_STORAGE=s3
BF_S3_ENDPOINT=${BF_S3_ENDPOINT}
BF_S3_BUCKET=$bucket
BF_S3_PREFIX=${BF_S3_PREFIX:-}
BF_BALANCE_ROOT=./balance
BF_WEB_POWER_FILE=extras/power.json
(BF_ASSETS_DIRS, BF_MST_ROOT, BF_ARCHIVE_ROOT, BF_SYSTEM_ROOT: their defaults on s3,
 game_content, mst, archive, system.) Restart bfserver so it reloads the bucket.
EOF
