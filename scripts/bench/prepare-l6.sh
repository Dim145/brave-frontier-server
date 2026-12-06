#!/usr/bin/env bash
# Batch L6: four accounts prepared on the oracle, l6-challenges.json played on both sides.
# 1. four new accounts with the tutorial finished, created on the oracle (l6-preparation.json,
#    oracle against oracle, twice: A and B, then C and D);
# 2. the accounts of earlier runs are neutralised first: their Arena (non-zero points),
#    Colosseum and Frontier Hunter rows, relations and friends are deleted. Otherwise they would
#    fall into the points band of the new ones and the matching (RANDOM()) would no longer be
#    deterministic. Earlier runs: the accounts listed in state/l6-accounts.txt, and every other
#    Sandbox account that still has such rows (the list of the lost bench is incomplete);
# 3. in the oracle database, on the four accounts only: Sandbox (matching and rankings see only
#    them and the Sandbox accounts already there, all at 0 points), Arena (A 1150, B 2100,
#    C 900000 with the offer ARENABOT2, D 5000 with the offer ARENABOT1), D friend of A
#    (user_friends), relation A -> B (Frontier Hunter), Colosseum of A (1000 CBP, class 2 left on
#    202609) and season 202609 archived for D, Frontier Hunter scores (previous and current week)
#    of A and B, a Hunter Orb of A recharging;
# 4. oracle database copied into the Go server;
# 5. the scenario with the identities in clear (tokens included).
#   prepare-l6.sh [--no-run]
set -euo pipefail
source "$(dirname "$0")/lib.sh"
OUT="${BENCH_PASS:?}/l6"
mkdir -p "$OUT"
for run in prep1 prep2; do
    bench_prep "$OUT/$run" "$SC/l6-preparation.json"
done
read -r A_USER A_GUMI A_TOKEN <<<"$(ident "$OUT/prep1" a)"
read -r B_USER B_GUMI B_TOKEN <<<"$(ident "$OUT/prep1" b)"
read -r C_USER C_GUMI C_TOKEN <<<"$(ident "$OUT/prep2" a)"
read -r D_USER D_GUMI D_TOKEN <<<"$(ident "$OUT/prep2" b)"
echo "accounts: A=$A_USER B=$B_USER C=$C_USER D=$D_USER"
touch "$STATE/l6-accounts.txt"
docker cp "$STATE/l6-accounts.txt" "$BENCH_ORACLE:/tmp/l6-previous.txt"
UNITS=$(docker exec -i "$BENCH_ORACLE" python3 - "$A_USER" "$B_USER" "$C_USER" "$D_USER" <<'PY'
import sqlite3, sys, time
a, b, c_, d = sys.argv[1:5]
new = {a, b, c_, d}
now = int(time.time())
cycle = (now - 4 * 86400) // (7 * 86400)
c = sqlite3.connect('/src/deploy/gme.sqlite', timeout=30, isolation_level=None)
previous = {l.strip() for l in open('/tmp/l6-previous.txt') if l.strip()}
previous |= {r[0] for r in c.execute(
    'SELECT id FROM user_info WHERE sandbox_at <> 0 AND ('
    ' id IN (SELECT user_id FROM user_arena WHERE points <> 0)'
    ' OR id IN (SELECT user_id FROM user_colosseum) OR id IN (SELECT user_id FROM user_colosseum_class)'
    ' OR id IN (SELECT user_id FROM user_colosseum_season) OR id IN (SELECT user_id FROM user_frohun_scores))')}
previous -= new
c.execute('BEGIN IMMEDIATE')
for u in previous:
    for sql in ('DELETE FROM user_arena WHERE user_id = ?', 'DELETE FROM user_colosseum WHERE user_id = ?',
                'DELETE FROM user_colosseum_class WHERE user_id = ?', 'DELETE FROM user_colosseum_season WHERE user_id = ?',
                'DELETE FROM user_frohun_scores WHERE user_id = ?', 'DELETE FROM user_relations WHERE user_id = ?',
                'DELETE FROM user_friends WHERE user_id = ?'):
        c.execute(sql, (u,))
for u in (a, b, c_, d):
    c.execute('UPDATE user_info SET sandbox_at = ? WHERE id = ?', (now, u))
def arena(u, points, offer=''):
    c.execute('INSERT OR REPLACE INTO user_arena (user_id, points, rank_id, max_rank_id, offer_user_id, updated_at)'
              ' VALUES (?, ?, 1, 1, ?, ?)', (u, points, offer, now))
arena(a, 1150); arena(b, 2100); arena(c_, 900000, 'ARENABOT2'); arena(d, 5000, 'ARENABOT1')
c.execute("INSERT OR REPLACE INTO user_friends (user_id, friend_id, handle_name, base_unit_id) VALUES (?, ?, 'D', 10011)", (a, d))
c.execute('INSERT OR REPLACE INTO user_relations (user_id, other_id, state, created_at) VALUES (?, ?, 1, ?)', (a, b, now))
c.execute('INSERT OR REPLACE INTO user_colosseum (user_id, cbp, total_cbp) VALUES (?, 1000, 1000)', (a,))
c.execute("INSERT OR REPLACE INTO user_colosseum_class (user_id, class_id, season_id, points, season_battle_cnt, battle_cnt)"
          " VALUES (?, 2, '202609', 300, 4, 4)", (a,))
c.execute("INSERT OR REPLACE INTO user_colosseum_season (user_id, season_id, class_id, points, position, battle_cnt)"
          " VALUES (?, '202609', 2, 500, 1, 3)", (d,))
def score(u, cyc, mission, best, service, runs, sparks, at):
    c.execute('INSERT OR REPLACE INTO user_frohun_scores (user_id, cycle, mission_id, event_id, best_score, service, runs,'
              ' clears, sparks, updated_at, best_at, service_at, runs_at, sparks_at)'
              ' VALUES (?, ?, ?, 97, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)',
              (u, cyc, mission, best, service, runs, runs, sparks, at, at, at, at, at if sparks else 0))
score(a, cycle - 1, 1009700, 60000, 60, 3, 5, now - 8 * 86400)
score(a, cycle - 1, 1009701, 1000, 2, 1, 0, now - 8 * 86400 + 60)
score(b, cycle - 1, 1009700, 20000, 20, 1, 9, now - 8 * 86400 + 120)
score(a, cycle, 1009702, 7000, 70, 1, 0, now - 600)
score(b, cycle, 1009700, 100, 1, 1, 0, now - 300)
c.execute('UPDATE user_info SET hunter_orbs = 1, hunter_orb_rest_ts = ? WHERE id = ?', (now - 100, a))
c.execute('COMMIT')
units = [str(c.execute('SELECT user_unit_id FROM user_units WHERE user_id = ? ORDER BY user_unit_id LIMIT 1', (u,)).fetchone()[0])
         for u in (a, b, c_)]
c.close()
print(len(previous), ' '.join(units))
PY
)
docker exec "$BENCH_ORACLE" rm -f /tmp/l6-previous.txt
read -r NEUTRALISED A_UNIT B_UNIT C_UNIT <<<"$UNITS"
printf '%s\n' "$A_USER" "$B_USER" "$C_USER" "$D_USER" >>"$STATE/l6-accounts.txt"
echo "accounts of earlier runs neutralised: $NEUTRALISED; units: A=$A_UNIT B=$B_UNIT C=$C_UNIT"
oracle_to_go
fill "$SC/l6-challenges.json" "$OUT/l6-challenges.run.json" \
    "a_user=$A_USER" "a_gumi=$A_GUMI" "a_token=$A_TOKEN" "a_unit=$A_UNIT" \
    "b_user=$B_USER" "b_gumi=$B_GUMI" "b_token=$B_TOKEN" "b_unit=$B_UNIT" \
    "c_user=$C_USER" "c_gumi=$C_GUMI" "c_token=$C_TOKEN" "c_unit=$C_UNIT" \
    "d_user=$D_USER" "d_gumi=$D_GUMI" "d_token=$D_TOKEN"
[ "${1:-}" = "--no-run" ] && exit 0
bench_run l6-challenges "$OUT" "$OUT/l6-challenges.run.json"
