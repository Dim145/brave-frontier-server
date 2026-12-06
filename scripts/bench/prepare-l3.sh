#!/usr/bin/env bash
# Batch L3: two accounts prepared on the oracle, l3-missions.json played on both sides
# (-add l3.rules.json).
# 1. two new accounts with the tutorial finished, created on the oracle (l6-preparation.json,
#    oracle against oracle); B serves as a real helper;
# 2. in the oracle database, on A only: missions 10, 11, 73 and 81 to 84 cleared, the daily
#    mission 8301422 won today, energy 300, 20 gems, 5 Hunter Orbs, a dungeon key (Jewel x2) as a
#    present;
# 3. oracle database copied into the Go server;
# 4. the scenario with the identities in clear (tokens included: same database on both sides).
#   prepare-l3.sh [--no-run]
set -euo pipefail
source "$(dirname "$0")/lib.sh"
OUT="${BENCH_PASS:?}/l3"
mkdir -p "$OUT"
bench_prep "$OUT/prep" "$SC/l6-preparation.json"
read -r A_USER A_GUMI A_TOKEN <<<"$(ident "$OUT/prep" a)"
read -r B_USER B_GUMI B_TOKEN <<<"$(ident "$OUT/prep" b)"
echo "accounts: A=$A_USER B=$B_USER"

read -r A_UNIT A_UNIT_ID <<<"$(docker exec -i "$BENCH_ORACLE" python3 - "$A_USER" <<'PY'
import sqlite3, sys, time
a = sys.argv[1]
now = int(time.time())
c = sqlite3.connect('/src/deploy/gme.sqlite', timeout=30, isolation_level=None)
c.execute('BEGIN IMMEDIATE')
c.execute('UPDATE user_info SET energy = 300, gems = 20, hunter_orbs = 5 WHERE id = ?', (a,))
for m in ('10', '11', '73', '81', '82', '83', '84'):
    c.execute('INSERT OR REPLACE INTO user_campaign_missions'
              ' (user_id, mission_id, state, attain_percent, clear_count, last_cleared_at)'
              ' VALUES (?, ?, 2, 100, 1, ?)', (a, m, now - 3600))
# A daily mission (dungeon of type 100) already won today.
c.execute('INSERT OR REPLACE INTO user_campaign_missions'
          ' (user_id, mission_id, state, attain_percent, clear_count, last_cleared_at)'
          ' VALUES (?, ?, 2, 100, 1, ?)', (a, '8301422', now - 60))
# A dungeon key (Jewel x2) as a present: PresentReceipt goes through gme.DungeonKeyState.
c.execute('INSERT INTO user_presents (user_id, present_type, target_id, target_cnt, receipt_type, description,'
          ' present_date, unit_extra_skill) VALUES (?, 9, ?, 2, 0, ?, ?, 0)', (a, '2', 'Key gift', now))
c.execute('COMMIT')
row = c.execute('SELECT d.user_unit_id, u.unit_id FROM user_decks d JOIN user_units u ON u.user_unit_id = d.user_unit_id'
                ' WHERE d.user_id = ? AND d.deck_type = 1 AND d.member_type = 0'
                ' AND d.deck_num = (SELECT active_deck FROM user_info WHERE id = ?)', (a, a)).fetchone()
c.close()
print(row[0], row[1])
PY
)"
echo "unit of A: $A_UNIT ($A_UNIT_ID)"
oracle_to_go
fill "$SC/l3-missions.json" "$OUT/l3-missions.run.json" \
    "a_user=$A_USER" "a_gumi=$A_GUMI" "a_token=$A_TOKEN" "a_unit=$A_UNIT" "a_unit_id=$A_UNIT_ID" "b_user=$B_USER"
[ "${1:-}" = "--no-run" ] && exit 0
bench_run l3-missions "$OUT" "$OUT/l3-missions.run.json" -add "$SC/l3.rules.json"
