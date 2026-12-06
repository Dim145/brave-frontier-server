#!/usr/bin/env bash
# Consistent copy of the oracle database (sqlite3 backup in its container) into the Go server of
# the bench (load-db.sh, server stopped meanwhile): both servers then start from the same global
# state (rankings, AUTOINCREMENT sequences, battle numbers, existing players).
set -euo pipefail
source "$(dirname "$0")/lib.sh"
oracle_to_go
echo "oracle database copied into $BENCH_PROJECT ($BENCH_MODE)"
