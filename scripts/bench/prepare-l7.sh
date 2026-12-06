#!/usr/bin/env bash
# Batch L7: four accounts prepared on the oracle, l7-raids.json played on both sides
# (-add l7.rules.json).
# 1. four new accounts with the tutorial finished, created on the oracle (l7-preparation.json,
#    oracle against oracle, twice: A and B, then C and D); their GetUserInfo seeds the raid squads;
# 2. the rooms of earlier runs are closed, so that the searches see only those of this run: the
#    accounts of state/l7-accounts.txt, and any other account that is master or member of an open
#    room or logged into one (the list of the lost bench is gone);
# 3. in the oracle database, on the four accounts only: Sandbox; A receives Cure x10, Teleport x2
#    and 5 gems; A and B are friends (user_relations both ways);
# 4. oracle database copied into the Go server;
# 5. the scenario with the identities in clear (tokens included).
#   prepare-l7.sh [--no-run]
set -euo pipefail
source "$(dirname "$0")/lib.sh"
OUT="${BENCH_PASS:?}/l7"
mkdir -p "$OUT"
for run in prep1 prep2; do
    bench_prep "$OUT/$run" "$SC/l7-preparation.json"
done
read -r A_USER A_GUMI A_TOKEN <<<"$(ident "$OUT/prep1" a)"
read -r B_USER B_GUMI B_TOKEN <<<"$(ident "$OUT/prep1" b)"
read -r C_USER C_GUMI C_TOKEN <<<"$(ident "$OUT/prep2" a)"
read -r D_USER D_GUMI D_TOKEN <<<"$(ident "$OUT/prep2" b)"
echo "accounts: A=$A_USER B=$B_USER C=$C_USER D=$D_USER"
touch "$STATE/l7-accounts.txt"
docker cp "$STATE/l7-accounts.txt" "$BENCH_ORACLE:/tmp/l7-previous.txt"
UNITS=$(docker exec -i "$BENCH_ORACLE" python3 - "$A_USER" "$B_USER" "$C_USER" "$D_USER" <<'PY'
import sqlite3, sys, time
a, b, c_, d = sys.argv[1:5]
now = int(time.time())
c = sqlite3.connect('/src/deploy/gme.sqlite', timeout=30, isolation_level=None)
previous = {l.strip() for l in open('/tmp/l7-previous.txt') if l.strip()}
previous |= {r[0] for r in c.execute('SELECT master_user_id FROM raid_room WHERE status != 3')}
previous |= {r[0] for r in c.execute('SELECT user_id FROM raid_room_member')}
previous |= {r[0] for r in c.execute("SELECT user_id FROM raid_user WHERE login_room_id <> '' OR login_world_id <> ''")}
previous -= {a, b, c_, d}
c.execute('BEGIN IMMEDIATE')
for u in previous:
    c.execute('UPDATE raid_room SET status = 3, mission_start_flg = 0, closed_at = ? WHERE master_user_id = ? AND status != 3',
              (now, u))
    c.execute('DELETE FROM raid_room_member WHERE user_id = ?', (u,))
    c.execute("UPDATE raid_user SET login_world_id = '', login_room_id = '' WHERE user_id = ?", (u,))
    c.execute('DELETE FROM raid_blacklist WHERE user_id = ? OR target_user_id = ?', (u, u))
for u in (a, b, c_, d):
    c.execute('UPDATE user_info SET sandbox_at = ? WHERE id = ?', (now, u))
c.execute('UPDATE user_info SET gems = 5 WHERE id = ?', (a,))
c.execute('INSERT OR REPLACE INTO user_items (user_id, item_id, item_num) VALUES (?, 20000, 10)', (a,))
c.execute('INSERT OR REPLACE INTO user_items (user_id, item_id, item_num) VALUES (?, 70200, 2)', (a,))
c.execute('INSERT OR REPLACE INTO user_relations (user_id, other_id, state, created_at) VALUES (?, ?, 1, ?)', (a, b, now))
c.execute('INSERT OR REPLACE INTO user_relations (user_id, other_id, state, created_at) VALUES (?, ?, 1, ?)', (b, a, now))
c.execute('COMMIT')
units = []
for u in (a, b, c_, d):
    row = c.execute('SELECT d.user_unit_id, u.unit_id FROM user_decks d JOIN user_units u ON u.user_unit_id = d.user_unit_id'
                    ' WHERE d.user_id = ? AND d.deck_type = 1 AND d.member_type = 0'
                    ' AND d.deck_num = (SELECT active_deck FROM user_info WHERE id = ?)', (u, u)).fetchone()
    units += [str(row[0]), str(row[1])]
c.close()
print(len(previous), ' '.join(units))
PY
)
docker exec "$BENCH_ORACLE" rm -f /tmp/l7-previous.txt
read -r CLOSED A_UNIT A_UNIT_ID B_UNIT B_UNIT_ID C_UNIT C_UNIT_ID D_UNIT D_UNIT_ID <<<"$UNITS"
printf '%s\n' "$A_USER" "$B_USER" "$C_USER" "$D_USER" >>"$STATE/l7-accounts.txt"
echo "accounts of earlier runs cleaned: $CLOSED; units: A=$A_UNIT ($A_UNIT_ID) B=$B_UNIT C=$C_UNIT D=$D_UNIT"
oracle_to_go
fill "$SC/l7-raids.json" "$OUT/l7-raids.run.json" \
    "a_user=$A_USER" "a_gumi=$A_GUMI" "a_token=$A_TOKEN" "a_unit=$A_UNIT" "a_unit_id=$A_UNIT_ID" \
    "b_user=$B_USER" "b_gumi=$B_GUMI" "b_token=$B_TOKEN" "b_unit=$B_UNIT" "b_unit_id=$B_UNIT_ID" \
    "c_user=$C_USER" "c_gumi=$C_GUMI" "c_token=$C_TOKEN" "c_unit=$C_UNIT" "c_unit_id=$C_UNIT_ID" \
    "d_user=$D_USER" "d_gumi=$D_GUMI" "d_token=$D_TOKEN" "d_unit=$D_UNIT" "d_unit_id=$D_UNIT_ID"
[ "${1:-}" = "--no-run" ] && exit 0
bench_run l7-raids "$OUT" "$OUT/l7-raids.run.json" -add "$SC/l7.rules.json"
