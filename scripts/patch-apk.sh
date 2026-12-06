#!/usr/bin/env bash
# Builds the phase 0 test APK, in the tools container:
#   scripts/tools.sh bash scripts/patch-apk.sh <apk_global_2.19.6.0> <host:port> [package] [display name]
# Example:
#   scripts/tools.sh bash scripts/patch-apk.sh "Brave+Frontier_2.19.6.0_APKPure.apk" 192.0.2.23:9960
#
# Nothing is rebuilt (neither classes.dex nor resources): scripts/bfpatch.py only changes
#  - libgame.so: discovery host and https -> http;
#  - the package name, at equal length (default sg.gumi.bravefrontdev), to coexist with
#    the original or another patched client; pass "sg.gumi.bravefrontier" to keep the original package;
#  - the display name (default "BF Dev (local)", 14 characters like "Brave Frontier").
# Then zipalign and signing with a local dev key (data/keys, outside git).
#
# TLS mode (--tls ca): the API stays on HTTPS, the pinned Go Daddy root is replaced by your CA
# (data/keys/tls/ca.crt, created if needed by scripts/tls-gen.sh), the files stay on HTTP.
#   scripts/tools.sh bash scripts/patch-apk.sh --tls ca --files 10.0.2.2:9960 \
#       "Brave+Frontier_2.19.6.0_APKPure.apk" 10.0.2.2:9443
#   <host:port> is then the API (HTTPS); --files gives the files host (HTTP, default: the same host
#   on port 9960); --san NAME (repeatable) lists the names of the server certificate to create if it does
#   not exist (default: the API host). Default package and name: sg.gumi.bravefronttls, "BF TLS (local)".
#
# Player accounts (--accounts, combinable with --tls ca): username and password, "Account" page
# (docs/accounts-client.md). The support button of the title screen opens the transfer input, the
# Google Play button of the menu becomes "Account", the home screen offers "Secure your account?" to a
# player without a username, the WebView accepts HTTP. Same package, name and key
# as without the option: the APK installs over it and keeps the data. Output: bf-accounts-<host>.apk
# (or bf-tls-accounts-<host>.apk).
#   scripts/tools.sh bash scripts/patch-apk.sh --accounts "Brave+Frontier_2.19.6.0_APKPure.apk" 10.0.2.2:9960
# Language (--language, combinable with --accounts and --tls ca): batches B1 and B3 of the multilanguage work
# (docs/accounts-client.md § 8). Without a saved setting, the phone's language (English if the client has no
# text column for it); language button in the options ("Video Recording" block),
# which opens the original language screen; French has its column (seventh value) and follows the
# server; Russian, Italian, German greyed out. libgame.so, plus text_local.csv with seven values and the
# fr_*.png images of the bundle from scripts/language_fr.py (BF_LANGUAGE_FR: its apk/ directory; unset: the
# newest data/game/layers/language-fr-<date>/apk, or data/game/couches/langue-fr-<date>/apk for a bundle built
# before 2026-12-06, that holds text_local.csv). Output: bf-language-<host>.apk,
# bf-accounts-language-<host>.apk with --accounts.
#   scripts/tools.sh bash scripts/patch-apk.sh --accounts --language "Brave+Frontier_2.19.6.0_APKPure.apk" 10.0.2.2:9960
# Shop (--shop, requires --accounts; combinable with --language and --tls ca): batch B5 of the
# shop (docs/web/shop.md § 9, docs/accounts-client.md § 9). The Gems button of the Shop menu
# opens the server's shop page in the WebView, instead of the Google Play gem
# shop. libgame.so only (scripts/shop/patches.json). Output:
# bf-accounts-shop-<host>.apk, bf-accounts-language-shop-<host>.apk with --language.
#   scripts/tools.sh bash scripts/patch-apk.sh --accounts --language --shop "Brave+Frontier_2.19.6.0_APKPure.apk" 10.0.2.2:9960
# Guild raids (--raids, combinable with all the others): batch R2 (docs/guild-raids.md). The
# only change to the Java code: classes.dex is disassembled (baksmali), fixed then reassembled (smali)
# by scripts/raids/dex.py: the Pusher WebSocket goes to the API host, and "_bfrt1" is appended to the
# device name, the signal that makes a server with BF_GUILD_RAID on hand out the Pusher key.
#   scripts/tools.sh bash scripts/patch-apk.sh --accounts --language --raids "Brave+Frontier_2.19.6.0_APKPure.apk" 10.0.2.2:9960
# Without an option, nothing changes: same APK as before, byte for byte.
set -euo pipefail
source /repo/scripts/sources.env

USAGE='usage: patch-apk.sh [--tls http|ca] [--files host:port] [--san name]... [--accounts] [--language] [--shop] [--raids] <apk> <host:port> [package] [name]'
TLS=http FILES_HOST='' ACCOUNTS='' LANGUAGE='' SHOP='' RAIDS=''
SANS=()
POS=()
while [[ $# -gt 0 ]]; do
    case "$1" in
        --tls)   TLS=${2:?$USAGE}; shift 2 ;;
        --files) FILES_HOST=${2:?$USAGE}; shift 2 ;;
        --san)   SANS+=("${2:?$USAGE}"); shift 2 ;;
        --accounts) ACCOUNTS=1; shift ;;
        --language) LANGUAGE=1; shift ;;
        --shop) SHOP=1; shift ;;
        --raids) RAIDS=1; shift ;;
        *)       POS+=("$1"); shift ;;
    esac
done
[[ "$TLS" == http || "$TLS" == ca ]] || { echo "--tls: http or ca" >&2; exit 2; }
[[ "$TLS" == ca || -z "$FILES_HOST" ]] || { echo "--files only makes sense with --tls ca" >&2; exit 2; }
# --shop relies on the --accounts code and on its page token (docs/web/shop.md § 9)
[[ -z "$SHOP" || -n "$ACCOUNTS" ]] || { echo "--shop requires --accounts" >&2; exit 2; }
set -- "${POS[@]}"

SRC_APK=${1:?$USAGE}
HOST=${2:?$USAGE}
if [[ "$TLS" == ca ]]; then
    PKG=${3:-sg.gumi.bravefronttls}
    LABEL=${4:-BF TLS (local)}
else
    PKG=${3:-sg.gumi.bravefrontdev}
    LABEL=${4:-BF Dev (local)}
fi
KEYS=/data/keys
OUT=/data/out
mkdir -p "$KEYS" "$OUT"

# Only build 2.19.6.0 (known arm64 lib) can be patched
sha=$(unzip -p "$SRC_APK" lib/arm64-v8a/libgame.so | sha256sum | cut -d' ' -f1)
if [[ "$sha" != "$GLOBAL_LIBGAME_SHA256" ]]; then
    echo "unexpected libgame.so ($sha): the original Global 2.19.6.0 APK is required" >&2; exit 1
fi
# Every other entry is copied as is and re-signed with the local key: the source APK must carry
# gumi's original signature, intact (an extra or modified file would break it), and only that one
if ! certs=$(apksigner verify --print-certs "$SRC_APK" 2>&1); then
    echo "source APK: original signature missing or broken, the untouched Global 2.19.6.0 APK is required" >&2
    echo "$certs" | head -5 >&2; exit 1
fi
signers=$(sed -n 's/^Signer #[0-9]* certificate SHA-256 digest: //p' <<<"$certs")
if [[ "$signers" != "$GLOBAL_APK_SIGNER_SHA256" ]]; then
    echo "source APK: unexpected signer ($signers), gumi's original signature is required" >&2; exit 1
fi

# Development signing key, created only once
if [[ ! -f "$KEYS/keystore.properties" ]]; then
    pass=$(head -c 32 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24)
    keytool -genkeypair -keystore "$KEYS/bf-dev.p12" -storetype PKCS12 -alias bfdev \
            -keyalg RSA -keysize 2048 -validity 10000 -storepass "$pass" -keypass "$pass" \
            -dname "CN=BF dev, O=local" >/dev/null 2>&1
    printf 'storeFile=%s\nalias=bfdev\npassword=%s\n' "$KEYS/bf-dev.p12" "$pass" > "$KEYS/keystore.properties"
    chmod 600 "$KEYS/keystore.properties" "$KEYS/bf-dev.p12"
fi

pkg_args=()
[[ "$PKG" != "sg.gumi.bravefrontier" ]] && pkg_args+=(--package "$PKG")

# --accounts: assembled patches (scripts/accounts/assemble.py) and textures, versioned; files of the
# title's transfer screens taken from the server content (BF_CONTENT, default data/game/assets/content)
patch_args=() suffix=
if [[ -n "$ACCOUNTS" ]]; then
    [[ -f /repo/scripts/accounts/patches.json ]] || { echo "scripts/accounts/patches.json missing (see docs/accounts-client.md)" >&2; exit 1; }
    patch_args=(--accounts --content "${BF_CONTENT:-/data/game/assets/content}") suffix=-accounts
fi
# --language: assembled patches (scripts/accounts/assemble.py --source scripts/language/language.s), versioned;
# text_local.csv with seven values and French images of the bundle from scripts/language_fr.py (game data)
if [[ -n "$LANGUAGE" ]]; then
    [[ -f /repo/scripts/language/patches.json ]] || { echo "scripts/language/patches.json missing (see docs/accounts-client.md)" >&2; exit 1; }
    LANGUAGE_FR=${BF_LANGUAGE_FR:-}
    if [[ -z "$LANGUAGE_FR" ]]; then
        # The newest bundle by the date in its name, under either directory (the old one before 2026-12-06).
        LANGUAGE_FR=$(for d in /data/game/layers/language-fr-*/apk /data/game/couches/langue-fr-*/apk; do
                [[ -f "$d/text_local.csv" ]] || continue
                echo "${d%/apk}" | sed 's#.*-fr-##' | tr '\n' ' '; echo "$d"
            done | sort | tail -n 1 | cut -d ' ' -f 2-)
        [[ -n "$LANGUAGE_FR" ]] || { echo "no French bundle with apk/text_local.csv: run scripts/language_fr.py or set BF_LANGUAGE_FR" >&2; exit 1; }
        echo "BF_LANGUAGE_FR unset: $LANGUAGE_FR" >&2
    fi
    [[ -f "$LANGUAGE_FR/text_local.csv" ]] || { echo "$LANGUAGE_FR/text_local.csv missing: run scripts/language_fr.py (see docs/accounts-client.md)" >&2; exit 1; }
    patch_args+=(--language --language-fr "$LANGUAGE_FR") suffix=$suffix-language
fi
# --shop: assembled patches (scripts/accounts/assemble.py --source scripts/shop/shop.s), versioned
if [[ -n "$SHOP" ]]; then
    [[ -f /repo/scripts/shop/patches.json ]] || { echo "scripts/shop/patches.json missing (see docs/accounts-client.md)" >&2; exit 1; }
    patch_args+=(--shop) suffix=$suffix-shop
fi
# --raids: guild raids (docs/guild-raids.md, batch R2): fixed classes.dex (Pusher WebSocket
# to the API host, "_bfrt1" signal in the device name), by scripts/raids/dex.py
if [[ -n "$RAIDS" ]]; then
    patch_args+=(--raids) suffix=$suffix-raids
fi

if [[ "$TLS" == ca ]]; then
    # CA and server certificate: created only once, reused afterwards (renewal: tls-gen.sh --renew)
    if [[ ! -f "$KEYS/tls/ca.crt" || ! -f "$KEYS/tls/server.crt" ]]; then
        [[ ${#SANS[@]} -gt 0 ]] || SANS=("${HOST%:*}")
        san_args=(); for n in "${SANS[@]}"; do san_args+=(--san "$n"); done
        bash /repo/scripts/tls-gen.sh "${san_args[@]}"
    fi
    FILES_HOST=${FILES_HOST:-${HOST%:*}:9960}
    name="bf-tls${suffix}-${HOST//[:.]/-}.apk"
    python3 -I /repo/scripts/bfpatch.py --apk "$SRC_APK" --out "$OUT/$name" --host "$HOST" --res-host "$FILES_HOST" \
            --tls ca --ca-pem "$KEYS/tls/ca.crt" \
            "${pkg_args[@]}" --label "$LABEL" "${patch_args[@]}" --keystore-props "$KEYS/keystore.properties"
    echo "APK ready: data/out/$name (package $PKG, \"$LABEL\", API https://$HOST, files http://$FILES_HOST${ACCOUNTS:+, accounts}${LANGUAGE:+, language}${SHOP:+, shop}${RAIDS:+, raids})"
    echo "The server certificate (data/keys/tls/server.crt) must cover ${HOST%:*} (see docs/tls.md)."
    exit 0
fi

if [[ -n "$suffix" ]]; then name="bf${suffix}-${HOST//[:.]/-}.apk"; else name="bf-dev-${HOST//[:.]/-}.apk"; fi
python3 -I /repo/scripts/bfpatch.py --apk "$SRC_APK" --out "$OUT/$name" --host "$HOST" \
        "${pkg_args[@]}" --label "$LABEL" "${patch_args[@]}" --keystore-props "$KEYS/keystore.properties"
echo "APK ready: data/out/$name (package $PKG, \"$LABEL\", server http://$HOST${ACCOUNTS:+, accounts}${LANGUAGE:+, language}${SHOP:+, shop}${RAIDS:+, raids})"
