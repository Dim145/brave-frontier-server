#!/usr/bin/env bash
# Rebuilds data/diff/corpus.json, the corpus scenario, from the phase 0 capture
# (data/corpus/session-*.jsonl) with "bfdiff extract" and its default options, as
# cmd/bfdiff/README.md describes. The capture goes to the container by a tar stream.
#   make-corpus.sh
set -euo pipefail
source "$(dirname "$0")/lib.sh"
caps=("$BENCH_ROOT"/data/corpus/session-*.jsonl)
[ -f "${caps[0]}" ] || { echo "make-corpus.sh: no capture in data/corpus" >&2; exit 2; }
tmp="$BENCH_SCRATCH/corpus-$$.json"
BFDIFF_NET_B="$BENCH_ORACLE_NET" "$BENCH_DIR/bfdiff.sh" extract -o "$tmp" "${caps[@]}"
python3 -c 'import json,sys; s=json.load(open(sys.argv[1])); print("corpus:", len(s["steps"]), "steps")' "$tmp"
mv "$tmp" "$CORPUS"
