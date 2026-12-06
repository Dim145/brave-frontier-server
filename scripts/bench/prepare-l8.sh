#!/usr/bin/env bash
# Batch L8: the reads, events and achievements of batch L8 on an existing account of the oracle,
# on both sides (three scenarios: l8-reads, l8-events, l8-corpus).
# 1. a new account on the oracle (new-account.json, oracle against oracle, side A);
# 2. in the oracle database: 2 M zel, 1 M karma, 200 total and 2000 available Brave Points,
#    3000 tokens of event 50, and two deliverable units (10012, and 10013 of source "drop") copied
#    from the account's first unit;
# 3. oracle database copied into the Go server;
# 4. the "existing account" variants of the scenarios (py/l8_variant.py): creation steps removed,
#    identity in clear, u_value and u_drop = the two units.
#   prepare-l8.sh [--no-run]
set -euo pipefail
source "$(dirname "$0")/lib.sh"
OUT="${BENCH_PASS:?}/l8"
mkdir -p "$OUT"
EVENTS="$BENCH_ROOT/data/diff/l8-events.json"
bench_prep "$OUT/setup" "$SC/new-account.json"
read -r USER GUMI TOKEN <<<"$(ident "$OUT/setup" a)"
echo "account: $USER"
read -r U_VALUE U_DROP <<<"$(docker exec -i "$BENCH_ORACLE" python3 - "$USER" <<'PY'
import sqlite3, sys
u = sys.argv[1]
c = sqlite3.connect('/src/deploy/gme.sqlite', timeout=30)
c.execute("UPDATE user_info SET zel = 2000000, karma = 1000000, total_brave_points = 200, avail_brave_points = 2000 WHERE id = ?", (u,))
c.execute("INSERT INTO user_event_tokens (user_id, token_id, count) VALUES (?, '50', 3000)", (u,))
cols = [r[1] for r in c.execute('pragma table_info(user_units)') if r[1] != 'user_unit_id']
src = ",".join("'10012'" if x == 'unit_id' else x for x in cols)
c.execute("INSERT INTO user_units (" + ",".join(cols) + ") SELECT " + src + " FROM user_units WHERE user_id = ? ORDER BY user_unit_id LIMIT 1", (u,))
v = c.execute("SELECT last_insert_rowid()").fetchone()[0]
src = ",".join("'10013'" if x == 'unit_id' else ("'drop'" if x == 'source' else x) for x in cols)
c.execute("INSERT INTO user_units (" + ",".join(cols) + ") SELECT " + src + " FROM user_units WHERE user_id = ? ORDER BY user_unit_id LIMIT 1", (u,))
d = c.execute("SELECT last_insert_rowid()").fetchone()[0]
c.commit()
c.close()
print(v, d)
PY
)"
echo "units: $U_VALUE $U_DROP"
oracle_to_go
python3 "$PY/l8_variant.py" "$OUT" "$SC/l8-reads.json" "$EVENTS" "$CORPUS" "$GUMI" "$TOKEN" "$USER" \
    "u_value=$U_VALUE" "u_drop=$U_DROP"
for sc in l8-reads l8-events l8-corpus; do
    fill "$OUT/$sc.run.json" "$OUT/$sc.run.json"
done
[ "${1:-}" = "--no-run" ] && exit 0
status=0
for sc in l8-reads l8-events l8-corpus; do
    bench_run "$sc" "$OUT" "$OUT/$sc.run.json" || status=$?
done
exit $status
