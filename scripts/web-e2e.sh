#!/usr/bin/env bash
# Browser test of the web interface (docs/web.md): Playwright in a container (pinned
# official image), on the Docker network of a stack, axe-core included.
#
#   scripts/web-e2e.sh [network] [host]          default: bf-dev_default bfserver
#
# The stack must be fresh on the admin side ("admin" account never logged in) and
# started with BF_WEB_ADMIN_LISTEN=:9091 and a known BF_WEB_ADMIN_PASSWORD, for example:
#   BF_TAG=w1 BF_WEB_ADMIN_PASSWORD='…' docker compose -p bf-w1 -f docker/dev/compose.yaml \
#       -f docker/dev/compose.web.yaml up -d --build bfserver
#   BF_E2E_ADMIN_PASSWORD='…' scripts/web-e2e.sh bf-w1_default
#
# Variables: BF_E2E_ADMIN_PASSWORD (required), BF_E2E_NEW_PASSWORD, BF_E2E_PREFIX (w1-),
# BF_E2E_OUT (data/web/screens), BF_E2E_SCRIPT (the flow, repository path; default
# docker/e2e/run.py, the core's; docker/e2e/w2.py for batch W2). Passed through as they
# are to the flows that read them: BF_E2E_UNITS, BF_E2E_ONLY and BF_E2E_BROWSERS
# (docker/e2e/w12.py: the units of the battle sprite, a single part of the flow such as
# "battle", "obtain" or "redesign" (the public redesign: HUD, route, versus columns, and
# the guards of its review fixes), the engines), BF_E2E_BASE_URL (docker/e2e/w12.py and w12_admin.py: the stack's value of BF_WEB_BASE_URL).
# BF_E2E_SENSITIVE_WAIT (docker/e2e/w14_security.py: seconds of waiting before the send to all, 610
# to see the re-authentication of sensitive mode).
# BF_E2E_MAX (docker/e2e/w14_a11y.py: pages audited per space, default 220; BF_E2E_ONLY there
# picks a space: admin, public or jeu).
# BF_E2E_FILES (repository paths, separated by spaces): files sent with the
# flow, which it reads under /e2e/<path> (docker/e2e/bounties.py: the example to import).
# BF_E2E_EXPECT, BF_E2E_AUTO (docker/e2e/bounties.py with BF_E2E_ONLY=public: the document of the
# bounties the stack serves, under /e2e/, and whether its automatic section is on).
# BF_E2E_KEPT_MS (docker/e2e/w12.py: bound in ms on the median serving time of a kept page,
# default 50; to raise against a server in dev mode, which keeps no page).
# BF_E2E_TIMEOUT (seconds, default 1800): a stuck flow is stopped (code 124), its
# screenshots come out anyway.
# Screenshots and report (axe included) in BF_E2E_OUT,
# brought back by a tar stream (Docker Desktop's file sharing can lag behind).
# axe-core is fetched once (npm, Node container) into data/web/vendor/, outside git.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
IMAGE="bf-e2e:1.55.0"   # docker/e2e/Dockerfile (Playwright 1.55.0, pinned official image)
AXE_VERSION="4.10.3"
NET="${1:-bf-dev_default}"
HOST="${2:-bfserver}"
OUT="${BF_E2E_OUT:-$ROOT/data/web/screens}"
VENDOR="$ROOT/data/web/vendor"
SCRIPT="${BF_E2E_SCRIPT:-docker/e2e/run.py}"
: "${BF_E2E_ADMIN_PASSWORD:?BF_E2E_ADMIN_PASSWORD: the initial password of the admin account of the stack}"

mkdir -p "$OUT" "$VENDOR"
if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
    docker build -t "$IMAGE" "$ROOT/docker/e2e" >&2
fi
if [ ! -s "$VENDOR/axe.min.js" ]; then
    docker run --rm node:22-alpine sh -c "cd /tmp && npm pack axe-core@$AXE_VERSION >/dev/null 2>&1 && \
        tar -xzf axe-core-$AXE_VERSION.tgz package/axe.min.js -O" > "$VENDOR/axe.min.js"
fi

# The script and axe-core come in through a tar stream (no mount of the repository); the screenshots
# come out the same way.
set +e
# shellcheck disable=SC2206
EXTRA=(${BF_E2E_FILES:-})
COPYFILE_DISABLE=1 tar --no-xattrs -C "$ROOT" -cf - "$SCRIPT" data/web/vendor/axe.min.js ${EXTRA[@]+"${EXTRA[@]}"} |
    docker run --rm -i --network "$NET" \
        -e BF_E2E_HOST="$HOST" -e BF_E2E_ADMIN_PASSWORD -e BF_E2E_NEW_PASSWORD -e BF_E2E_PREFIX \
        -e BF_E2E_UNITS -e BF_E2E_ONLY -e BF_E2E_BROWSERS -e BF_E2E_BASE_URL -e BF_E2E_SENSITIVE_WAIT -e BF_E2E_MAX -e BF_E2E_EXPECT -e BF_E2E_AUTO -e BF_E2E_KEPT_MS \
        -e BF_E2E_TIMEOUT="${BF_E2E_TIMEOUT:-1800}" \
        -e BF_E2E_OUT=/out -e BF_E2E_RUN="/e2e/$SCRIPT" "$IMAGE" sh -c '
            mkdir -p /e2e /out && tar -xf - -C /e2e && mkdir -p /vendor && cp /e2e/data/web/vendor/axe.min.js /vendor/ &&
            timeout -k 10 "$BF_E2E_TIMEOUT" python3 "$BF_E2E_RUN" >&2; code=$?; tar -C /out -cf - .; exit $code' |
    tar -C "$OUT" -xf -
status=${PIPESTATUS[1]}
set -e
echo "screenshots: $OUT" >&2
exit "$status"
