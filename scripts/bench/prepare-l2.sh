#!/usr/bin/env bash
# Batch L2: two rich accounts prepared on the oracle, l2-units.json (account A) and
# l2-rejections.json (account B) played on both sides with -rules l2.rules.json.
# 1. two new accounts with the tutorial finished, created on the oracle (l6-preparation.json,
#    oracle against oracle);
# 2. in the oracle database, on these two accounts only (units and items: py/l2_units.py):
#    A: 50 M zel, 20 M karma, 50 gems, energy partly spent, a Hunter Orb recharging, 21 units
#       (omnis at level 150 and their DBB partner, golems, evolution materials, frogs, imps,
#       Elgif, Void Tablet, mystery frog), items (recipe 1009, item bar, Omni+, spheres),
#       100 Summoner SP, alternative artwork of 810338;
#    B: 3 M zel, 600 k karma, 5 gems, 10 units (duplicates for evolution and Omni+, DBB and
#       enhancement rejections), Journal counters (tiers);
# 3. oracle database copied into the Go server;
# 4. the scenarios with the identities and user_unit_ids in clear (same database on both sides).
#   prepare-l2.sh [--no-run]
set -euo pipefail
source "$(dirname "$0")/lib.sh"
OUT="${BENCH_PASS:?}/l2"
mkdir -p "$OUT"
bench_prep "$OUT/prep" "$SC/l6-preparation.json"
read -r A_USER A_GUMI A_TOKEN <<<"$(ident "$OUT/prep" a)"
read -r B_USER B_GUMI B_TOKEN <<<"$(ident "$OUT/prep" b)"
echo "accounts: A=$A_USER B=$B_USER"

(cd "$BENCH_ROOT" && python3 "$PY/l2_units.py") >"$OUT/units.json"
docker cp "$OUT/units.json" "$BENCH_ORACLE:/tmp/l2-units.json"
UNITS=$(docker exec -i "$BENCH_ORACLE" python3 - "$A_USER" "$B_USER" <<'PY'
import json, sqlite3, sys, time
a, b = sys.argv[1:3]
spec = json.load(open('/tmp/l2-units.json'))
now = int(time.time())
c = sqlite3.connect('/src/deploy/gme.sqlite', timeout=30, isolation_level=None)
c.execute('BEGIN IMMEDIATE')
c.execute('UPDATE user_info SET zel = 50000000, karma = 20000000, gems = 50, energy = 2, energy_full_ts = ?,'
          ' hunter_orbs = 1, hunter_orb_rest_ts = ? WHERE id = ?', (now + 5000, now + 9000, a))
c.execute('UPDATE user_info SET zel = 3000000, karma = 600000, gems = 5 WHERE id = ?', (b,))
names = []
for user, acc in ((a, spec['a']), (b, spec['b'])):
    for u in acc['units']:
        cols = {k: v for k, v in u.items() if k != 'name'}
        cols['user_id'] = user
        cur = c.execute('INSERT INTO user_units (' + ', '.join(cols) + ') VALUES (' +
                        ', '.join('?' for _ in cols) + ')', list(cols.values()))
        names.append(u['name'] + '=' + str(cur.lastrowid))
        c.execute('INSERT OR IGNORE INTO user_unit_dictionary (user_id, unit_id) VALUES (?, ?)', (user, u['unit_id']))
    for it in acc['items']:
        c.execute('INSERT INTO user_items (user_id, item_id, item_num) VALUES (?, ?, ?)'
                  ' ON CONFLICT(user_id, item_id) DO UPDATE SET item_num = excluded.item_num',
                  (user, it['item_id'], it['item_num']))
    for j in acc['journal']:
        c.execute('INSERT OR REPLACE INTO user_journal_tasks (user_id, task_key, progress) VALUES (?, ?, ?)',
                  (user, j['task_key'], j['progress']))
c.execute('INSERT INTO user_summoner (user_id, sp) VALUES (?, 100) ON CONFLICT(user_id) DO UPDATE SET sp = 100', (a,))
c.execute('INSERT INTO user_unit_alt_art (user_id, unit_id) VALUES (?, 810338)', (a,))
c.execute('COMMIT')
c.close()
print(' '.join(names))
PY
)
docker exec "$BENCH_ORACLE" rm -f /tmp/l2-units.json
echo "units: $UNITS"
oracle_to_go
ids=("a_user=$A_USER" "a_gumi=$A_GUMI" "a_token=$A_TOKEN" "b_user=$B_USER" "b_gumi=$B_GUMI" "b_token=$B_TOKEN")
for sc in l2-units l2-rejections; do
    # shellcheck disable=SC2086
    fill "$SC/$sc.json" "$OUT/$sc.run.json" --ignore-unknown "${ids[@]}" $UNITS
done
[ "${1:-}" = "--no-run" ] && exit 0
status=0
for sc in l2-units l2-rejections; do
    bench_run "$sc" "$OUT" "$OUT/$sc.run.json" -rules "$SC/l2.rules.json" || status=$?
done
exit $status
