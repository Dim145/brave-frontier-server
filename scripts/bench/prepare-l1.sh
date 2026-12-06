#!/usr/bin/env bash
# Batch L1: replays the aggregators (Initialize, UserInfo…) on two advanced accounts of the
# oracle, on both sides (scenario l1-account, twice).
# 1. two accounts of the oracle database (py/l1_oracle.py, in the oracle container): A, the
#    corpus account (name of the corpus CreateUser) with the most units, never the real account
#    captured in phase 0; B, the account of the batch preparations (name of the CreateUser of
#    l4-preparation.json) with the most units, which also receives a rare state;
#    both get a transfer reservation for the advertising id ("vid") of their copy of the scenario;
# 2. oracle database copied into the Go server;
# 3. two copies of l1-account.json, user_id and login vid replaced: the "vid=…" login links, on
#    each side, a new device to the prepared account.
#   prepare-l1.sh [--no-run]
set -euo pipefail
source "$(dirname "$0")/lib.sh"
OUT="${BENCH_PASS:?}/l1"
mkdir -p "$OUT"
VID_A="l1bfdiff-cafe-0000-0000-000000000001"
VID_B="l1bfdiff-cafe-0000-0000-000000000002"
{ read -r NAME_A; read -r EXCLUDED; } < <(python3 "$PY/account_name.py" "$CORPUS")
{ read -r NAME_B; read -r _; } < <(python3 "$PY/account_name.py" "$SC/l4-preparation.json")
read -r USER_A USER_B < <(oracle_py "$PY/l1_oracle.py" "$VID_A" "$VID_B" "$NAME_A" "$NAME_B" "$EXCLUDED")
echo "prepared accounts: A user_id=$USER_A ; B user_id=$USER_B"
oracle_to_go
fill "$SC/l1-account.json" "$OUT/l1-account-a.run.json" "user_id=$USER_A" "login.vid=$VID_A"
fill "$SC/l1-account.json" "$OUT/l1-account-b.run.json" "user_id=$USER_B" "login.vid=$VID_B"
[ "${1:-}" = "--no-run" ] && exit 0
status=0
for sc in l1-account-a l1-account-b; do
    bench_run "$sc" "$OUT" "$OUT/$sc.run.json" || status=$?
done
exit $status
