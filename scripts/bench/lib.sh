# shellcheck shell=bash
# Common settings and helpers of the bfdiff regression bench (sourced by the other scripts).
# The scripts live in the repository (scripts/bench/); everything they read or write that is not
# code stays outside git, under data/ of the main checkout (see BENCH_DATA).
#
# Parameters (environment):
#   BENCH_MODE     sqlite (default), pg or s3: storage mode of the Go server under test
#   BENCH_TREE     server tree under test: its docker/, scripts/ and cmd/bfdiff/ are used
#                  (default: the checkout that holds these scripts)
#   BENCH_ROOT     main checkout, the one that holds data/ and the oracle of docker/phase0
#                  (default: the main worktree of the git repository of these scripts, else
#                  their first parent that holds both)
#   BENCH_DATA     folder of the bench data, outside git (default: $BENCH_ROOT/data/diff/bench):
#                  runs/ (outputs, one new folder per run), state/ (accounts of earlier runs),
#                  data/ (prepared inputs, such as data/l5-presents.json)
#   BENCH_PROJECT  compose project of the Go stack (default bf-bench-<mode>)
#   BENCH_TAG      image tag of the Go server, bfserver:<tag> (default: the project name)
#   BENCH_PASS     output folder of a run (a NEW folder: nothing is ever deleted)
#   BENCH_GO_WAIT  seconds the Go server may take to answer after a start or a database load
#                  (default 300; in S3 mode it lists the bucket first: 45 to 55 s on a quiet
#                  machine, over 4 minutes on a loaded one, so the wait goes on, up to 3 times
#                  BENCH_GO_WAIT, while the server logs the progress of its listing)
# The oracle is the C++ server of docker/phase0 in the main checkout (container bf-phase0-oracle-1).
# The scripts never remove a folder on the host: Docker Desktop may serve stale mounts, so every
# file goes to a container by "docker cp" or a tar stream, and every run writes a new folder.

BENCH_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [ -z "${BENCH_ROOT:-}" ]; then
    # Main checkout: the main worktree of the repository (from a linked worktree too, whose own
    # data/ is at best a link to it) ...
    d=""
    if common="$(git -C "$BENCH_DIR" rev-parse --path-format=absolute --git-common-dir 2>/dev/null)"; then
        d="$(dirname "$common")"
    fi
    # ... else (a tree without git) the first parent that holds docker/phase0/compose.yaml and data/.
    if ! { [ -f "$d/docker/phase0/compose.yaml" ] && [ -d "$d/data" ]; }; then
        d="$BENCH_DIR"
        while [ "$d" != "/" ] && ! { [ -f "$d/docker/phase0/compose.yaml" ] && [ -d "$d/data" ]; }; do
            d="$(dirname "$d")"
        done
    fi
    BENCH_ROOT="$d"
fi
[ -f "$BENCH_ROOT/docker/phase0/compose.yaml" ] && [ -d "$BENCH_ROOT/data" ] ||
    { echo "bench: main checkout not found (set BENCH_ROOT)" >&2; exit 2; }
BENCH_TREE="$(cd "${BENCH_TREE:-$BENCH_DIR/../..}" && pwd)"
BENCH_DATA="${BENCH_DATA:-$BENCH_ROOT/data/diff/bench}"
BENCH_MODE="${BENCH_MODE:-sqlite}"
BENCH_PROJECT="${BENCH_PROJECT:-bf-bench-$BENCH_MODE}"
BENCH_TAG="${BENCH_TAG:-$BENCH_PROJECT}"
BENCH_ORACLE=bf-phase0-oracle-1
BENCH_ORACLE_NET=bf-phase0_default
BENCH_NET="${BENCH_PROJECT}_default"
BENCH_VOL="${BENCH_PROJECT}-bfdiff"          # Docker volume for bfdiff inputs and outputs
BENCH_SCRATCH="${TMPDIR:-/tmp}/bench-$BENCH_PROJECT"
SC="$BENCH_TREE/cmd/bfdiff/scenarios"          # scenarios and rules of the tree under test
CORPUS="$BENCH_ROOT/data/diff/corpus.json"
FRAME="$BENCH_ROOT/data/diff/frame-f.json"
STATE="$BENCH_DATA/state"                        # accounts of earlier runs (l6, l7)
PY="$BENCH_DIR/py"
export BENCH_ROOT BENCH_TREE BENCH_DATA BENCH_MODE BENCH_PROJECT BENCH_TAG
mkdir -p "$BENCH_SCRATCH" "$STATE"

case "$BENCH_MODE" in
    sqlite) BENCH_FILES=(-f "$BENCH_TREE/docker/dev/compose.yaml") ;;
    pg) BENCH_FILES=(-f "$BENCH_TREE/docker/dev/compose.yaml" -f "$BENCH_TREE/docker/dev/compose.postgres.yaml") ;;
    s3) BENCH_FILES=(-f "$BENCH_TREE/docker/dev/compose.yaml" -f "$BENCH_TREE/docker/dev/compose.s3.yaml") ;;
    *) echo "bench: unknown mode $BENCH_MODE (sqlite, pg, s3)" >&2; exit 2 ;;
esac

# The Go stack, with the settings of a regression against the oracle: switches off, server time
# zone of the C++ server (E44), empty overlay (a new bfbalance volume per project).
compose_go() {
    BF_TAG="$BENCH_TAG" BF_TZ=Etc/GMT+8 BF_ACCOUNT_REMINDER=false BF_WEB_PUBLIC=false BF_WEB_GAME_PAGES=false \
        BF_LOCK_FIXES=false BF_GACHA_PRELOAD=false BF_SCENARIO_REPLAY=false BF_VORTEX_COUNTDOWN=false BF_VORTEX_ORDER=false BF_TILE_PAD=false BF_KEEP_UNIT_CHOICES=false BF_PUSH=false \
        docker compose -p "$BENCH_PROJECT" "${BENCH_FILES[@]}" "$@"
}

wait_go() { # waits until the Go server answers its healthcheck (BENCH_GO_WAIT seconds at most;
            # in S3 mode, up to 3 times as long while it logs the progress of its bucket listing)
    local c="$BENCH_PROJECT-bfserver-1" limit=${BENCH_GO_WAIT:-300} start=$SECONDS
    while :; do
        docker exec "$c" /bfserver healthcheck >/dev/null 2>&1 && return 0
        if [ $((SECONDS - start)) -ge "$limit" ]; then
            # The listing logs a line every 30 s (docs/s3.md "Slow startup listing").
            [ "$BENCH_MODE" = s3 ] && [ $((SECONDS - start)) -lt $((3 * limit)) ] &&
                docker logs --since 45s "$c" 2>&1 | grep -q 'S3 storage: listing the bucket' || break
        fi
        sleep 1
    done
    limit=$((SECONDS - start))
    # The stack is removed at the end of the run: keep what explains the failure in the output.
    local state
    state=$(docker inspect -f '{{.State.Status}}, exit {{.State.ExitCode}}' "$c" 2>/dev/null) || state="no such container"
    echo "bench: Go server $c not ready after ${limit}s (${state//$'\n'/}); last lines of its log:" >&2
    docker logs --tail 30 "$c" 2>&1 | sed 's/^/    /' >&2
    return 1
}

# bfdiff in a container (docker/diff/compose.yaml of the tree), inputs and outputs through a volume.
bench_bfdiff() { "$BENCH_DIR/bfdiff.sh" "$@"; }

# Oracle against oracle (account creation): bench_prep OUTDIR SCENARIO
bench_prep() {
    BFDIFF_NET_B="$BENCH_ORACLE_NET" bench_bfdiff run -q -a http://oracle:9960 -b http://oracle:9960 \
        -out "$1" "$2" >/dev/null 2>&1 || true
    [ -f "$(ls "$1"/001-*.a.json 2>/dev/null | head -1)" ] || { echo "bench: preparation $2 produced nothing in $1" >&2; return 1; }
}

# Oracle against Go: bench_run NAME OUTDIR SCENARIO [bfdiff options…]
bench_run() {
    local name=$1 out=$2 sc=$3
    shift 3
    BFDIFF_NET_B="$BENCH_NET" bench_bfdiff run -q -a http://oracle:9960 -b http://bfserver:8080 "$@" \
        -json "$out/report-$name.json" -out "$out/run-$name" "$sc"
}

# Python in the oracle container, on its database: oracle_py SCRIPT [args…] (script on stdin if -)
oracle_py() {
    local script=$1
    shift
    docker exec -i "$BENCH_ORACLE" python3 - "$@" <"$script"
}

# Consistent copy of the oracle database (sqlite3 backup in its container) to a host file.
oracle_snapshot() { # DEST
    docker exec -i "$BENCH_ORACLE" python3 - <<'PY'
import os, sqlite3
p = '/tmp/bench-copy.sqlite'
if os.path.exists(p):
    os.remove(p)
c = sqlite3.connect('/src/deploy/gme.sqlite', timeout=30)
d = sqlite3.connect(p)
c.backup(d)
d.execute('PRAGMA journal_mode=DELETE')
d.close()
c.close()
PY
    docker cp "$BENCH_ORACLE:/tmp/bench-copy.sqlite" "$1" >/dev/null
    docker exec "$BENCH_ORACLE" rm -f /tmp/bench-copy.sqlite
}

# Oracle database -> Go server (mode-dependent, load-db.sh).
oracle_to_go() {
    local f="$BENCH_SCRATCH/gme-$$.sqlite"
    oracle_snapshot "$f" && "$BENCH_DIR/load-db.sh" "$f"
    local status=$?
    rm -f "$f"
    return $status
}

ident() { python3 "$PY/ident.py" "$@"; } # ident DIR SIDE -> "user gumi token"
fill() { python3 "$PY/fill.py" "$@"; }   # fill SRC DST key=value… (see py/fill.py)
