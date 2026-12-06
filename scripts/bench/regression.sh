#!/usr/bin/env bash
# bfdiff regression of the Go server of the bench (BENCH_PROJECT, mode BENCH_MODE) against the
# oracle, one step after the other:
#   1. corpus: the phase 0 capture (data/diff/corpus.json), oracle database copied first (same
#      AUTOINCREMENT sequences, rankings and battle numbers on both sides);
#   2. scenarios without preparation (new accounts): new-account, the frame scenario
#      (data/diff/frame-f.json), l1-home, l1-transfer;
#   3. the batches with their preparation, prepare-<batch>.sh: accounts created on the oracle,
#      state written into its database, database copied into the Go server, copy of the scenario
#      with the real identities, bfdiff with the rules of the batch.
#   BENCH_PASS=data/diff/bench/runs/<new folder> scripts/bench/regression.sh    everything
#   BENCH_PASS=… scripts/bench/regression.sh corpus l3                        only these steps
# Steps: corpus new-account frame l1-home l1-transfer l1 l2 l3 l4 l5 l6 l7 l8 crossings.
# Outputs: $BENCH_PASS/final/output-<step>.txt, reports and bfdiff folders in final/ and
# $BENCH_PASS/<batch>/. Summary: py/summary.py $BENCH_PASS.
# The oracle lock (data/diff/.verrou-oracle) is held for the whole run: run.sh takes it (and sets
# BENCH_LOCK_HELD=1); started alone, this script takes it and releases it at the end.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
: "${BENCH_PASS:?BENCH_PASS: a new folder, for example data/diff/bench/runs/sqlite-\$(date +%H%M%S)}"
case "$BENCH_PASS" in /*) ;; *) BENCH_PASS="$BENCH_ROOT/$BENCH_PASS" ;; esac
export BENCH_PASS
if [ -e "$BENCH_PASS/final" ]; then
    echo "regression.sh: $BENCH_PASS/final already exists; choose a new folder." >&2
    exit 2
fi
OUT="$BENCH_PASS/final"
mkdir -p "$OUT"

LOCK="$BENCH_ROOT/data/diff/.verrou-oracle"
HELD=0
if [ "${BENCH_LOCK_HELD:-0}" != 1 ]; then
    until mkdir "$LOCK" 2>/dev/null; do sleep 15; done
    HELD=1
    trap '[ "$HELD" = 1 ] && rmdir "$LOCK" 2>/dev/null' EXIT INT TERM
fi

step() { # name command…
    local name=$1
    shift
    echo "== $name ($(date +%H:%M:%S))"
    "$@" >"$OUT/output-$name.txt" 2>&1
    echo "   code $? ; $(grep -h '^Summary' "$OUT/output-$name.txt" | tr '\n' ' ')"
}
direct() { bench_run "$1" "$OUT" "$2" "${@:3}"; }

SEL="$*"
want() { [ -z "$SEL" ] || [[ " $SEL " == *" $1 "* ]]; }

corpus() { "$BENCH_DIR/copy-oracle-db.sh" && direct corpus "$CORPUS" -add "$SC/corpus.rules.json"; }
want corpus && step corpus corpus
want new-account && step new-account direct new-account "$SC/new-account.json"
want frame && step frame direct frame "$FRAME"
want l1-home && step l1-home direct l1-home "$SC/l1-home.json"
want l1-transfer && step l1-transfer direct l1-transfer "$SC/l1-transfer.json"
for batch in l1 l2 l3 l4 l5 l6 l7 l8 crossings; do
    want "$batch" && step "prepare-$batch" "$BENCH_DIR/prepare-$batch.sh"
done
exit 0
