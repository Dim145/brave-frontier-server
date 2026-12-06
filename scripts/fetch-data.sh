#!/usr/bin/env bash
# Downloads the phase 0 data into data/ (outside git). Idempotent: safe to run again.
# To run in the tools container:  scripts/tools.sh bash scripts/fetch-data.sh [download|extract|clone|gists|bflegacy|wiki|mstjson|recovered|all]
set -euo pipefail
source /repo/scripts/sources.env

D=/data
STEP="${1:-all}"

# Shallow clone of a repository at a given commit (GitHub accepts fetching by SHA).
clone_at() {  # clone_at <url> <commit> <dossier> [sparse paths...]
    local url=$1 commit=$2 dir=$3; shift 3
    if [[ -d "$dir/.git" && "$(git -C "$dir" rev-parse HEAD 2>/dev/null)" == "$commit" ]]; then
        echo "ok   $dir @ ${commit:0:10}"; return
    fi
    rm -rf "$dir"; mkdir -p "$dir"
    git -C "$dir" init -q
    git -C "$dir" remote add origin "$url"
    if (($#)); then
        git -C "$dir" config core.sparseCheckout true
        git -C "$dir" sparse-checkout set --no-cone "$@"
    fi
    git -C "$dir" fetch -q --depth 1 --filter=blob:none origin "$commit"
    git -C "$dir" checkout -q FETCH_HEAD
    echo "new  $dir @ ${commit:0:10}"
}

download() {
    mkdir -p "$D/archives"
    local f="$D/archives/$CDN_DUMP_FILE"
    if [[ -f "$f.ok" ]]; then echo "ok   $f"; return; fi
    aria2c --continue=true --max-connection-per-server=4 --split=4 --min-split-size=64M \
           --file-allocation=none --summary-interval=60 --console-log-level=warn \
           --dir "$D/archives" --out "$CDN_DUMP_FILE" "$CDN_DUMP_URL"
    echo "$CDN_DUMP_MD5  $f" | md5sum -c -
    touch "$f.ok"
}

extract() {
    # The zip holds the CDN tree: we bring it down to assets/{content,mst},
    # the format the servers expect (and our future Go server too).
    local f="$D/archives/$CDN_DUMP_FILE" out="$D/game/assets"
    [[ -f "$f.ok" ]] || { echo "dump missing or not verified: run 'download' first" >&2; exit 1; }
    if [[ -f "$out/.ok" ]]; then echo "ok   $out"; return; fi
    local tmp="$D/game/.extract"
    rm -rf "$tmp" && mkdir -p "$tmp"
    unzip -q "$f" -d "$tmp"
    local content mst
    content=$(find "$tmp" -type d -name content -path '*21900*' | head -1)
    mst=$(find "$tmp" -type d -name mst | head -1)
    [[ -n "$content" && -n "$mst" ]] || { echo "unexpected tree in $f" >&2; find "$tmp" -maxdepth 4 -type d | head -30; exit 1; }
    rm -rf "$out" && mkdir -p "$out"
    mv "$content" "$out/content"
    mv "$mst" "$out/mst"
    rm -rf "$tmp"
    echo "content: $(find "$out/content" -type f | wc -l) files, mst: $(ls "$out/mst" | wc -l) files"
    touch "$out/.ok"
}

clone() {
    clone_at "$JOPPE_SERVER_REPO" "$JOPPE_SERVER_COMMIT" /repo/upstream/bf-private-server
    clone_at "$JOPPE_DATA_REPO"   "$JOPPE_DATA_COMMIT"   "$D/sources/bf-private-server-data"
    clone_at "$SELTRAEH_REPO"     "$SELTRAEH_COMMIT"     "$D/sources/seltraeh-server" "/deploy/mst/"
    # Public community repositories (docs/public-sources.md): read as data, never executed.
    clone_at "$BFDB_REPO"               "$BFDB_COMMIT"               "$D/sources/bfdb"
    clone_at "$BFMT_DATA_REPO"          "$BFMT_DATA_COMMIT"          "$D/sources/bfmt-data"
    clone_at "$BRAVEFRONTIER_DATA_REPO" "$BRAVEFRONTIER_DATA_COMMIT" "$D/sources/bravefrontier_data"
    gists
    bflegacy
}

gists() {
    # cheahjs's gists: a small git repository each, pinned to its head commit.
    local line
    for line in $GISTS_CHEAHJS; do
        clone_at "https://gist.github.com/${line%%:*}.git" "${line##*:}" "$D/sources/gists/${line%%:*}"
    done
}

bflegacy() {
    # Partial clone: the unit files only. The PNGs there are Git LFS pointers (130 bytes);
    # scripts/lfs_fetch.py fetches the ones it is given, into a separate directory.
    clone_at "$BF_LEGACY_REPO" "$BF_LEGACY_COMMIT" "$D/sources/BF-Legacy" \
        "/Assets/BF_Assets/content/unit/" "/README.md" "/LICENSE*" "/.gitattributes"
}

wiki() {
    # The two official exports of the wiki (docs/public-sources.md). One connection, resumable.
    local out="$D/sources/wiki" f sha
    mkdir -p "$out"
    for f in "$WIKI_DUMP_CURRENT:$WIKI_DUMP_CURRENT_SHA256" "$WIKI_DUMP_FULL:$WIKI_DUMP_FULL_SHA256"; do
        sha=${f##*:}; f=${f%%:*}
        if [[ ! -f "$out/$f.ok" ]]; then
            aria2c --continue=true --max-connection-per-server=1 --file-allocation=none \
                   --summary-interval=60 --console-log-level=warn --dir "$out" --out "$f" "$WIKI_DUMP_BASE/$f"
            if [[ -n "$sha" ]]; then echo "$sha  $out/$f" | sha256sum -c -; fi
            touch "$out/$f.ok"
        fi
        echo "ok   $out/$f"
    done
    ( cd "$out" && sha256sum -- *.7z > SHA256SUMS )
}

mstjson() {
    # Decoded MST tables read by the oracle server: Seltraeh set + missing tables
    # decrypted from our dump. Merged directory, mounted read-only.
    local out="$D/game/mst-json"
    rm -rf "$out" && mkdir -p "$out"
    cp "$D/sources/seltraeh-server/deploy/mst/"*.json "$out/"
    read -r name wrap dat key rows <<<"$MST_EXTRA_RAID_BOSS_PARTS"
    python3 -I /repo/scripts/mst_decode.py --key "$key" --wrap "$wrap" --rows "$rows" \
            --out "$out/$name" "$D/game/assets/mst/$dat"
    echo "mst-json: $(ls "$out" | wc -l) tables"
}

recovered() {
    # Files missing from the archives, recovered separately (one subdirectory per source under
    # data/game/recovered/<source>/content/...): copied over the dump served to the servers.
    # The list stays traceable in data/game/recovered/<source>/MANIFEST.sha256.
    local src n=0
    for src in "$D"/game/recovered/*/; do
        [[ -d "$src/content" ]] || continue
        ( cd "$src" && find content -type f ! -name '.*' -print0 | sort -z | xargs -0 sha256sum > MANIFEST.sha256 )
        cp -R "$src/content/." "$D/game/assets/content/"
        n=$((n + $(wc -l < "$src/MANIFEST.sha256")))
        echo "recovered: $(basename "$src") ($(wc -l < "$src/MANIFEST.sha256") files)"
    done
    echo "recovered: $n file(s) merged into assets/content"
}

case "$STEP" in
    download)  download ;;
    extract)   extract ;;
    clone)     clone ;;
    gists)     gists ;;
    bflegacy)  bflegacy ;;
    wiki)      wiki ;;
    mstjson)   mstjson ;;
    recovered) recovered ;;
    all)       clone; download; extract; mstjson; recovered ;;
    *) echo "unknown step: $STEP" >&2; exit 2 ;;
esac
