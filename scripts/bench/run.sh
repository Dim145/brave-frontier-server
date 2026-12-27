#!/usr/bin/env bash
# Full bfdiff regression of a Go server tree against the C++ oracle, in the given modes
# (sqlite pg s3; default: all three). For each mode: a new Go stack (project bf-bench-<mode>,
# image built from BENCH_TREE, switches off, BF_TZ=Etc/GMT+8, empty overlay), regression.sh into a
# new folder data/diff/bench/runs/<mode>-<date>, py/summary.py, then the stack is removed with its
# volumes, its bfdiff volume and its image.
# The oracle lock (data/diff/.verrou-oracle) is held from start to end; the oracle runs with
# TZ=Etc/GMT+8 (oracle-tz.yaml) and is put back as it was found (without TZ; stopped if it was
# stopped), even on failure or interruption.
#   scripts/bench/run.sh [sqlite] [pg] [s3]                  tests the checkout of these scripts
#   BENCH_TREE=/path/to/tree scripts/bench/run.sh sqlite     tests another tree
#   BENCH_SEL="corpus l3" scripts/bench/run.sh sqlite        only these steps of regression.sh
# Data and outputs stay outside git, under data/diff/bench/ of the main checkout (lib.sh,
# BENCH_DATA). Log: data/diff/bench/runs/run-<date>.log (per mode, "TOTAL: …" then "VERDICT: …").
# Verdict (cmd/bfdiff/README.md, "Regression bench"): `bfdiff verdict` checks the reports of each
# mode against cmd/bfdiff/scenarios/bench-expected.json of the tree under test, written to
# <mode folder>/verdict.txt: "VERDICT: 0 unexpected difference", or "VERDICT: FAIL" with the
# unexpected differences. Exit code: 0 when every mode played gives 0 unexpected difference, 1
# otherwise.
# A regression does not start less than BENCH_ROLLOVER_MARGIN seconds (default 420) before 00:00
# or 08:00 UTC, when the C++ server's UTC day or game day rolls over: it waits until a minute past.
set -uo pipefail
BENCH_DIR="$(cd "$(dirname "$0")" && pwd)"
BENCH_MODE=sqlite source "$BENCH_DIR/lib.sh"
# The tree under test must reach the game data its docker/dev/compose.yaml mounts (data/ and
# upstream/ next to it): otherwise Docker mounts empty folders it creates there, and the server
# does not start. A worktree gets them as links to the main checkout.
for need in data/game/mst-json upstream/bf-private-server/server/deploy/system; do
    if [ -z "$(ls -A "$BENCH_TREE/$need" 2>/dev/null)" ]; then
        echo "bench: $BENCH_TREE/$need is missing or empty: the Go server would not start." >&2
        echo "  Link the data of the main checkout into the tree under test, then run again:" >&2
        echo "    ln -s \"$BENCH_ROOT/data\" \"$BENCH_TREE/data\"; ln -s \"$BENCH_ROOT/upstream\" \"$BENCH_TREE/upstream\"" >&2
        exit 2
    fi
done
modes=("$@")
[ ${#modes[@]} -eq 0 ] && modes=(sqlite pg s3)
RUNS="$BENCH_DATA/runs"
mkdir -p "$RUNS"
STAMP=$(date +%Y%m%d-%H%M%S)
LOG="$RUNS/run-$STAMP.log"
: >"$LOG"
say() { echo "$*" | tee -a "$LOG"; }
rel() { if [ "$1" = "$BENCH_ROOT" ]; then echo .; else echo "${1#"$BENCH_ROOT"/}"; fi; } # paths in the log: relative to the checkout
PHASE0=(-f "$BENCH_ROOT/docker/phase0/compose.yaml")
oracle_ready() {
    local _
    for _ in $(seq 1 90); do
        docker run --rm --network "$BENCH_ORACLE_NET" alpine:3.23 wget -qO- -T 5 \
            http://oracle:9960/bf/gme/action/getServerTime.php 2>/dev/null | grep -E '^[0-9]+$' >/dev/null && return 0
        sleep 2
    done
    return 1
}
oracle_up() { # [override file]
    timeout 300 docker compose "${PHASE0[@]}" ${1:+-f "$1"} up -d --no-deps oracle >>"$LOG" 2>&1 && oracle_ready
}
LOCK="$BENCH_ROOT/data/diff/.verrou-oracle"
HELD=0
WAS_RUNNING=0
CURRENT=""
teardown() { # mode: removes the stack, its volumes, the bfdiff volume and the image
    (
        export BENCH_MODE=$1
        unset BENCH_PROJECT BENCH_TAG
        source "$BENCH_DIR/lib.sh"
        compose_go down -v --remove-orphans >>"$LOG" 2>&1
        timeout 60 docker volume rm "$BENCH_VOL" >/dev/null 2>&1
        timeout 60 docker image rm "bfserver:$BENCH_TAG" >/dev/null 2>&1
        echo "stack $BENCH_PROJECT removed (volumes, bfdiff volume, image)"
    ) | tee -a "$LOG"
}
release() {
    [ -n "$CURRENT" ] && teardown "$CURRENT" && CURRENT=""
    if [ "$HELD" = 1 ]; then
        if oracle_up; then
            if [ "$WAS_RUNNING" = 1 ]; then
                say "oracle put back without TZ, running: $(docker exec "$BENCH_ORACLE" sh -c 'echo TZ=$TZ; date +%Z' | tr '\n' ' ')"
            else
                timeout 120 docker compose "${PHASE0[@]}" stop oracle >>"$LOG" 2>&1
                say "oracle put back without TZ and stopped: $(docker inspect "$BENCH_ORACLE" --format '{{.State.Status}} {{range .Config.Env}}{{println .}}{{end}}' | grep -c '^TZ=' | sed 's/^/TZ entries: /')"
            fi
        else
            say "ORACLE NOT BACK: docker compose -f docker/phase0/compose.yaml up -d --no-deps oracle"
        fi
        docker volume rm "$BENCH_VOL" >/dev/null 2>&1
        rmdir "$LOCK" 2>/dev/null
        HELD=0
        say "lock released $(date +%H:%M:%S)"
    fi
}
trap release EXIT
trap 'exit 130' INT TERM

# Waits past 00:00 or 08:00 UTC when it comes in less than BENCH_ROLLOVER_MARGIN seconds: a
# regression (about five minutes) that crosses it would see a day roll over between two steps.
wait_rollover() {
    local margin=${BENCH_ROLLOVER_MARGIN:-420} s left
    s=$(( $(date -u +%s) % 86400 ))
    if [ "$s" -lt 28800 ]; then left=$(( 28800 - s )); else left=$(( 86400 - s )); fi
    if [ "$left" -lt "$margin" ]; then
        say "rollover of the day at $( [ "$s" -lt 28800 ] && echo 08:00 || echo 00:00 ) UTC in $left s: waiting $((left + 60)) s"
        sleep $((left + 60))
    fi
}
FAILED=""

say "== bfdiff bench, TZ=Etc/GMT+8, modes ${modes[*]}, tree $(rel "$BENCH_TREE") ($(git -C "$BENCH_TREE" rev-parse --short HEAD 2>/dev/null)), $(date '+%Y-%m-%d %H:%M:%S')"
used=$(timeout 60 docker run --rm alpine:3.23 df / | awk 'NR==2 {gsub("%","",$5); print $5}')
MAX=${BENCH_DISK_MAX:-90}
say "VM disk: ${used}%"
if [ "${used:-100}" -ge "$MAX" ]; then say "disk above $MAX %: stop"; exit 3; fi
until mkdir "$LOCK" 2>/dev/null; do sleep 15; done
HELD=1
say "lock taken $(date +%H:%M:%S)"
[ "$(docker inspect "$BENCH_ORACLE" --format '{{.State.Running}}' 2>/dev/null)" = true ] && WAS_RUNNING=1
oracle_up "$BENCH_DIR/oracle-tz.yaml" || { say "oracle not ready"; exit 4; }
say "oracle: $(docker exec "$BENCH_ORACLE" sh -c 'echo TZ=$TZ; date' | tr '\n' ' ')"

for mode in "${modes[@]}"; do
    case "$mode" in sqlite | pg | s3) ;; *) say "unknown mode: $mode"; FAILED="$FAILED $mode(unknown)"; continue ;; esac
    used=$(timeout 60 docker run --rm alpine:3.23 df / | awk 'NR==2 {gsub("%","",$5); print $5}')
    if [ "${used:-100}" -ge "$MAX" ]; then say "mode $mode skipped: VM disk at ${used}% (limit $MAX %)"; FAILED="$FAILED $mode(skipped)"; continue; fi
    if [ "$mode" = s3 ]; then
        # The bucket holds a copy of the game data (rustfs volume): it must fit, with 1 GB to spare.
        free_kb=$(timeout 60 docker run --rm alpine:3.23 df -k / | awk 'NR==2 {print $4}')
        need_kb=$(( $(du -sk "$BENCH_ROOT/data/game/assets" "$BENCH_ROOT/data/game/mst-json" \
            "$BENCH_ROOT/data/sources/bf-private-server-data/archive" | awk '{s+=$1} END {print s}') + 1048576 ))
        if [ "${free_kb:-0}" -lt "$need_kb" ]; then
            say "mode s3 skipped: $((free_kb / 1024)) MB free in the VM, the bucket needs $((need_kb / 1024)) MB"
            FAILED="$FAILED s3(skipped)"
            continue
        fi
    fi
    PASS="$RUNS/$mode-$(date +%Y%m%d-%H%M%S)"
    mkdir -p "$PASS"
    CURRENT=$mode
    (
        export BENCH_MODE=$mode BENCH_PASS=$PASS BENCH_LOCK_HELD=1
        unset BENCH_PROJECT BENCH_TAG
        source "$BENCH_DIR/lib.sh"
        BUILD="$PASS/build.log"
        say "== mode $mode ($(date +%H:%M:%S)): $(rel "$PASS"), stack $BENCH_PROJECT"
        if [ "$mode" = s3 ]; then
            compose_go up -d rustfs s3-bucket >>"$BUILD" 2>&1
            say "rustfs and bucket: code $?"
            BF_S3_NETWORK="$BENCH_NET" timeout 1800 "$BENCH_TREE/scripts/s3-sync.sh" >>"$BUILD" 2>&1
            say "s3-sync: code $? ($(date +%H:%M:%S))"
        fi
        compose_go up -d --build bfserver >>"$BUILD" 2>&1
        say "stack: code $?"
        if ! wait_go; then say "server: NOT READY"; exit 1; fi
        say "settings: $(docker inspect "$BENCH_PROJECT-bfserver-1" --format '{{range .Config.Env}}{{println .}}{{end}}' |
            grep -E '^(TZ|BF_(ACCOUNT_REMINDER|WEB_PUBLIC|WEB_GAME_PAGES|LOCK_FIXES|GACHA_PRELOAD|SCENARIO_REPLAY|VORTEX_COUNTDOWN|VORTEX_ORDER|TILE_PAD|KEEP_UNIT_CHOICES|PUSH|DB_DRIVER|STORAGE|BALANCE_ROOT))=' | tr '\n' ' ')"
        wait_rollover
        # shellcheck disable=SC2086
        timeout 7200 "$BENCH_DIR/regression.sh" ${BENCH_SEL:-} >>"$PASS/regression.log" 2>&1
        say "regression: code $? ($(date +%H:%M:%S))"
        python3 "$PY/summary.py" "$PASS" "$SC" >"$PASS/summary.txt" 2>&1
        say "$mode: $(tail -1 "$PASS/summary.txt")"
        # Verdict: a complete run must hold the 21 reports; BENCH_SEL plays only some of them.
        complete=-complete
        [ -n "${BENCH_SEL:-}" ] && complete=""
        reports=()
        while IFS= read -r r; do reports+=("$r"); done < <(find "$PASS" -name 'report-*.json' | sort)
        if [ ${#reports[@]} -eq 0 ]; then
            say "$mode: VERDICT: FAIL, no report"
            exit 1
        fi
        bench_bfdiff verdict -expected "$SC/bench-expected.json" $complete "${reports[@]}" >"$PASS/verdict.txt" 2>&1
        status=$?
        # The VERDICT line (docker compose may add a blank line after it when the code is not 0).
        say "$mode: $(grep '^VERDICT' "$PASS/verdict.txt" | tail -1 || true)"
        [ "$status" -eq 0 ] || say "   details: $(rel "$PASS")/verdict.txt"
        exit "$status"
    )
    [ $? -eq 0 ] || FAILED="$FAILED $mode"
    teardown "$mode"
    CURRENT=""
done
if [ -n "$FAILED" ]; then
    say "== end $(date +%H:%M:%S): FAIL in$FAILED"
    exit 1
fi
say "== end $(date +%H:%M:%S): 0 unexpected difference in ${modes[*]}"
