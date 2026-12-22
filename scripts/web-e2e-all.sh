#!/usr/bin/env bash
# Full suite of browser tests of the web interface (docs/web.md § Tests): each
# flow of docker/e2e/ on the fresh stack it needs.
#
#   scripts/web-e2e-all.sh                 all flows
#   scripts/web-e2e-all.sh w3 w13          only those (names of the first column)
#   scripts/web-e2e-all.sh --list         the known flows
#
# For each flow: a fresh stack (its own compose project, empty database and overlay),
# started with its variables; its test data, put in place with the server stopped; the flow,
# bounded by BF_E2E_TIMEOUT; the stack destroyed (down -v). The server image is built
# once, and removed at the end. At the end: a table (flow, screenshots, failures, duration,
# code), repeated in <out>/suite.txt; the log of each flow is in
# <out>/logs/. Exit code: 0 if all flows pass.
#
# The initial password of the admin account and the one the flow picks at the forced change
# are drawn at random for each stack, held in memory and never written (neither to a file,
# nor to the output).
#
# Variables:
#   BF_E2E_ALL_PROJECT   prefix of the stacks and tag of the image (default bf-e2eall)
#   BF_E2E_ALL_PORT      admin port published on 127.0.0.1 (default 9160)
#   BF_E2E_OUT           screenshots, reports, logs (default data/web/screens, outside git)
#   BF_E2E_TIMEOUT       seconds per pass of a flow (default 900)
#   BF_E2E_ORACLE        container of the oracle whose player database is copied for the
#                        flows that want real players (w4, w5, w13, w14-a11y);
#                        default bf-phase0-oracle-1. The copy is a SQLite backup made
#                        in that container, read-only for it. Empty, or container
#                        stopped: these flows are skipped (w14-a11y passes without players).
#   BF_E2E_KEEP=1        keeps the server image at the end (back-to-back reruns)
set -uo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT" || exit

PREFIX="${BF_E2E_ALL_PROJECT:-bf-e2eall}"
PORT="${BF_E2E_ALL_PORT:-9160}"
OUT="${BF_E2E_OUT:-$ROOT/data/web/screens}"
STEP_TIMEOUT="${BF_E2E_TIMEOUT:-900}"
ORACLE="${BF_E2E_ORACLE-bf-phase0-oracle-1}"
TAG="$PREFIX"
BASE_URL="http://bfserver:8080"
E2E_IMAGE="bf-e2e:1.55.0"

# name | script | stack variables | flow variables | data | passes
# data: - (none), w10 (three players, docker/e2e/seeds/w10.py on the fresh database),
# oracle (copy of the oracle's database), oracle+w13 (that copy, then
# docker/e2e/seeds/w13.py), oracle? (the copy if it exists, otherwise the fresh database).
FLOWS=(
    "core|docker/e2e/run.py||BF_E2E_PREFIX=w1-|-|1"
    "w2|docker/e2e/w2.py||BF_E2E_PREFIX=w2-|-|1"
    "w3|docker/e2e/w3.py|BF_WEB_RESTART=true|BF_E2E_PREFIX=w3-|-|1"
    "w4|docker/e2e/w4.py||BF_E2E_PREFIX=w4-|oracle|1"
    "w5|docker/e2e/w5.py||BF_E2E_PREFIX=w5-|oracle|1"
    "w6|docker/e2e/w6.py||BF_E2E_PREFIX=w6-|-|2"
    "missions-open|docker/e2e/missions_open.py||BF_E2E_PREFIX=missions-open-|-|1"
    "w7|docker/e2e/w7.py|BF_WEB_RESTART=true|BF_E2E_PREFIX=w7-|-|1"
    "w8|docker/e2e/w8.py|BF_WEB_RESTART=true|BF_E2E_PREFIX=w8-|-|1"
    "w9|docker/e2e/w9.py||BF_E2E_PREFIX=w9-|-|1"
    "w10|docker/e2e/w10.py||BF_E2E_PREFIX=w10-|w10|1"
    "w11|docker/e2e/w11.py||BF_E2E_PREFIX=w11-|-|1"
    "w12|docker/e2e/w12.py|BF_WEB_BASE_URL=$BASE_URL|BF_E2E_PREFIX=w12- BF_E2E_BASE_URL=$BASE_URL|-|1"
    "w12-admin|docker/e2e/w12_admin.py|BF_WEB_BASE_URL=$BASE_URL|BF_E2E_PREFIX=w12-admin- BF_E2E_BASE_URL=$BASE_URL|-|1"
    "w13|docker/e2e/w13.py||BF_E2E_PREFIX=w13-|oracle+w13|1"
    "w14-security|docker/e2e/w14_security.py||BF_E2E_PREFIX=w14-|w10|1"
    "w14-a11y|docker/e2e/w14_a11y.py||BF_E2E_PREFIX=w14-a11y-|oracle?|1"
    "bounties|docker/e2e/bounties.py|BF_WEB_BASE_URL=$BASE_URL|BF_E2E_PREFIX=bounties- BF_E2E_BASE_URL=$BASE_URL BF_E2E_FILES=docs/web/examples/bounties.json|-|1"
    "themes|docker/e2e/themes.py||BF_E2E_PREFIX=themes-|-|1"
    "guild-raids|docker/e2e/guild_raids.py||BF_E2E_PREFIX=guild-raids-|-|1"
    "images|docker/e2e/batch135.py||BF_E2E_PREFIX=batch135-|-|1"
    "journeys|docker/e2e/journeys.py||BF_E2E_PREFIX=journeys- BF_E2E_FILES=docker/e2e/w3.py|-|1"
)

if [ "${1:-}" = "--list" ]; then
    for line in "${FLOWS[@]}"; do
        IFS='|' read -r name script stack_env run_env data passes <<<"$line"
        printf '%-14s %-28s data: %-11s %s\n' "$name" "$script" "$data" "$stack_env"
    done
    exit 0
fi

WANTED=("$@")
wanted() {
    [ "${#WANTED[@]}" -eq 0 ] && return 0
    local w
    for w in "${WANTED[@]}"; do [ "$w" = "$1" ] && return 0; done
    return 1
}

mkdir -p "$OUT/logs"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/bf-e2eall.XXXXXX")"
ORACLE_COPY=""
cleanup() {
    rm -rf "$WORK"
    [ "${BF_E2E_KEEP:-}" = 1 ] || docker image rm "bfserver:$TAG" >/dev/null 2>&1 || true
}
trap cleanup EXIT

# compose <project> <stack variables…> -- <docker compose arguments>
compose() {
    local project="$1"
    shift
    local env=()
    while [ "$1" != "--" ]; do env+=("$1"); shift; done
    shift
    env BF_TAG="$TAG" BF_WEB_ADMIN_PORT="$PORT" ${env[@]+"${env[@]}"} \
        docker compose -p "$project" -f docker/dev/compose.yaml -f docker/dev/compose.web.yaml "$@"
}

# The oracle's database, copied once for the whole suite (consistent SQLite backup, made
# in its container; nothing is modified there, the temporary file is removed).
oracle_copy() {
    [ -n "$ORACLE_COPY" ] && return 0
    [ -n "$ORACLE" ] || return 1
    [ "$(docker inspect -f '{{.State.Running}}' "$ORACLE" 2>/dev/null)" = true ] || return 1
    timeout 120 docker exec -i "$ORACLE" python3 - <<'PY' || return 1
import os, sqlite3
tmp = '/tmp/bf-e2eall-copy.sqlite'
if os.path.exists(tmp):
    os.remove(tmp)
src = sqlite3.connect('file:/src/deploy/gme.sqlite?mode=ro', uri=True, timeout=30)
dst = sqlite3.connect(tmp)
src.backup(dst)
dst.close()
src.close()
PY
    timeout 120 docker cp "$ORACLE:/tmp/bf-e2eall-copy.sqlite" "$WORK/oracle.sqlite" >/dev/null || return 1
    docker exec "$ORACLE" rm -f /tmp/bf-e2eall-copy.sqlite >/dev/null 2>&1
    ORACLE_COPY="$WORK/oracle.sqlite"
}

# seed <project> <data>: puts the test data in the stack's database, server stopped.
# The files go through "docker cp" and through standard input, never through a mount of the
# repository (Docker Desktop can serve a stale one).
seed() {
    local project="$1" data="$2" volume="${1}_bfdb" cid status=0
    case "$data" in
    oracle | oracle+w13 | "oracle?")
        if ! oracle_copy; then
            [ "$data" = "oracle?" ] && return 0
            return 3
        fi
        cid=$(docker create -v "$volume:/data/db" alpine:3.23 sh -c \
            'rm -f /data/db/gme.sqlite /data/db/gme.sqlite-wal /data/db/gme.sqlite-shm && mv /data/db/new.sqlite /data/db/gme.sqlite') || return 1
        docker cp "$ORACLE_COPY" "$cid:/data/db/new.sqlite" >/dev/null && timeout 120 docker start -a "$cid" >/dev/null || status=1
        docker rm "$cid" >/dev/null
        [ "$status" -eq 0 ] || return 1
        ;;
    esac
    case "$data" in
    w10 | oracle+w13)
        timeout 120 docker run --rm -i -v "$volume:/data/db" "$E2E_IMAGE" python3 - /data/db/gme.sqlite \
            <"docker/e2e/seeds/${data#oracle+}.py" || return 1
        ;;
    esac
    timeout 60 docker run --rm -v "$volume:/data/db" alpine:3.23 chown -R 65532:65532 /data/db || return 1
}

# One server image for the whole suite, and the Playwright one.
df_use=$(docker run --rm alpine:3.23 df -P / | awk 'NR==2 {gsub("%", "", $5); print $5}')
if [ "${df_use:-0}" -gt 90 ]; then
    echo "Docker disk ${df_use}% full: the suite builds nothing" >&2
    exit 2
fi
if ! timeout 900 env BF_TAG="$TAG" docker compose -p "$PREFIX-build" -f docker/dev/compose.yaml build bfserver >"$OUT/logs/construction.log" 2>&1; then
    echo "building the server image: failed (see $OUT/logs/construction.log)" >&2
    exit 2
fi
docker image inspect "$E2E_IMAGE" >/dev/null 2>&1 || docker build -t "$E2E_IMAGE" docker/e2e >>"$OUT/logs/construction.log" 2>&1

ROWS=()
FAILED=0
for line in "${FLOWS[@]}"; do
    IFS='|' read -r name script stack_env run_env data passes <<<"$line"
    wanted "$name" || continue
    project="$PREFIX-$name"
    log="$OUT/logs/$name.log"
    : >"$log"
    start=$(date +%s)
    # shellcheck disable=SC2206
    stack_vars=($stack_env)
    # shellcheck disable=SC2206
    run_vars=($run_env)
    password="$(LC_ALL=C tr -dc 'A-Za-z0-9' </dev/urandom | head -c 28)"
    # The password picked at the forced change: drawn at random too, the same for all the
    # passes of the flow (the second one logs in with it).
    new_password="$(LC_ALL=C tr -dc 'A-Za-z0-9' </dev/urandom | head -c 30)"
    code=0
    state="passed"

    compose "$project" BF_WEB_ADMIN_PASSWORD="$password" ${stack_vars[@]+"${stack_vars[@]}"} -- down -v >/dev/null 2>&1
    if ! timeout 300 env BF_TAG="$TAG" BF_WEB_ADMIN_PORT="$PORT" BF_WEB_ADMIN_PASSWORD="$password" ${stack_vars[@]+"${stack_vars[@]}"} \
        docker compose -p "$project" -f docker/dev/compose.yaml -f docker/dev/compose.web.yaml up -d --wait --wait-timeout 180 bfserver >>"$log" 2>&1; then
        code=2
        state="stack not started"
    fi
    if [ "$code" -eq 0 ] && [ "$data" != "-" ]; then
        compose "$project" BF_WEB_ADMIN_PASSWORD="$password" ${stack_vars[@]+"${stack_vars[@]}"} -- stop bfserver >>"$log" 2>&1
        seed "$project" "$data" >>"$log" 2>&1
        seeded=$?
        if [ "$seeded" -eq 3 ]; then
            code=3
            state="skipped (no player database)"
        elif [ "$seeded" -ne 0 ]; then
            code=2
            state="test data not put in place"
        elif ! timeout 300 env BF_TAG="$TAG" BF_WEB_ADMIN_PORT="$PORT" BF_WEB_ADMIN_PASSWORD="$password" ${stack_vars[@]+"${stack_vars[@]}"} \
            docker compose -p "$project" -f docker/dev/compose.yaml -f docker/dev/compose.web.yaml up -d --wait --wait-timeout 180 bfserver >>"$log" 2>&1; then
            code=2
            state="stack not restarted"
        fi
    fi
    pass=1
    while [ "$code" -eq 0 ] && [ "$pass" -le "$passes" ]; do
        if [ "$pass" -gt 1 ]; then
            # Next pass: after a restart of the server (the flow recognises it).
            compose "$project" BF_WEB_ADMIN_PASSWORD="$password" ${stack_vars[@]+"${stack_vars[@]}"} -- restart bfserver >>"$log" 2>&1
            timeout 300 env BF_TAG="$TAG" BF_WEB_ADMIN_PORT="$PORT" BF_WEB_ADMIN_PASSWORD="$password" ${stack_vars[@]+"${stack_vars[@]}"} \
                docker compose -p "$project" -f docker/dev/compose.yaml -f docker/dev/compose.web.yaml up -d --wait --wait-timeout 180 bfserver >>"$log" 2>&1 || code=2
            echo "--- pass $pass" >>"$log"
        fi
        if [ "$code" -eq 0 ]; then
            env BF_E2E_ADMIN_PASSWORD="$password" BF_E2E_NEW_PASSWORD="$new_password" BF_E2E_SCRIPT="$script" BF_E2E_OUT="$OUT" \
                BF_E2E_TIMEOUT="$STEP_TIMEOUT" \
                ${run_vars[@]+"${run_vars[@]}"} timeout $((STEP_TIMEOUT + 60)) scripts/web-e2e.sh "${project}_default" >>"$log" 2>&1
            code=$?
        fi
        pass=$((pass + 1))
    done
    password=""
    new_password=""
    timeout 180 env BF_TAG="$TAG" BF_WEB_ADMIN_PORT="$PORT" docker compose -p "$project" -f docker/dev/compose.yaml -f docker/dev/compose.web.yaml down -v >>"$log" 2>&1

    captures=$(grep -c '^capture ' "$log")
    failures=$(grep -c '^FAIL' "$log")
    if [ "$code" -eq 124 ] || [ "$code" -eq 137 ]; then
        state="stopped (time limit)"
    elif [ "$code" -ne 0 ] && [ "$state" = "passed" ]; then
        state="failed"
    fi
    [ "$code" -eq 0 ] || [ "$code" -eq 3 ] || FAILED=$((FAILED + 1))
    ROWS+=("$(printf '%-14s %8s %7s %7s s  %4s  %s' "$name" "$captures" "$failures" "$(($(date +%s) - start))" "$code" "$state")")
    echo "${ROWS[${#ROWS[@]}-1]}" >&2
done

{
    printf '%-14s %8s %7s %9s  %4s  %s\n' "flow" "captures" "failures" "duration" "code" "state"
    for row in ${ROWS[@]+"${ROWS[@]}"}; do echo "$row"; done
} | tee "$OUT/suite.txt"
echo "logs: $OUT/logs/; screenshots and reports: $OUT" >&2
[ "$FAILED" -eq 0 ]
