#!/usr/bin/env bash
# Batch L5: six accounts prepared on the oracle, l5-friends, l5-guilds and l5-presents played on
# both sides (-rules l5.rules.json), in this order.
# 1. six new accounts with the tutorial finished, created on the oracle (l5-preparation.json
#    played three times, oracle against oracle: one account on each side);
# 2. in the oracle database: names L5 Alpha, Beta, Gamma, Epsilon, Zeta (Sandbox pool) and Delta
#    (normal pool), zel, Gamma's presents (data/diff/bench/data/l5-presents.json, outside git:
#    one per type, target_param "l5-<n>") and a full friend list for Zeta (ten fake NPC friends,
#    level 1: ten places);
# 3. oracle database copied into the Go server;
# 4. the scenarios with the identities of the prepared accounts.
#   prepare-l5.sh [--no-run]
set -euo pipefail
source "$(dirname "$0")/lib.sh"
OUT="${BENCH_PASS:?}/l5"
mkdir -p "$OUT"
for run in 1 2 3; do
    bench_prep "$OUT/prep$run" "$SC/l5-preparation.json"
done
IDS=""
for run in 1 2 3; do
    for side in a b; do
        read -r u g t <<<"$(ident "$OUT/prep$run" "$side")"
        IDS="$IDS $u:$g:$t"
    done
done
echo "prepared accounts (user:gumi:token):$IDS"
docker cp "$BENCH_DATA/data/l5-presents.json" "$BENCH_ORACLE:/tmp/l5-presents.json"
# shellcheck disable=SC2086
FIDS=$(docker exec -i "$BENCH_ORACLE" python3 - $IDS <<'PY'
import json, sqlite3, sys, time
accounts = [a.split(":") for a in sys.argv[1:7]]
presents = json.load(open('/tmp/l5-presents.json'))
names = ["L5 Alpha", "L5 Beta", "L5 Gamma", "L5 Delta", "L5 Epsilon", "L5 Zeta"]
now = int(time.time())
c = sqlite3.connect('/src/deploy/gme.sqlite', timeout=30, isolation_level=None)
c.execute('BEGIN IMMEDIATE')
for i, (user, gumi, token) in enumerate(accounts):
    sandbox = 0 if i == 3 else now
    zel = 100 if i == 3 else 2000000
    c.execute('UPDATE user_info SET username = ?, sandbox_at = ?, zel = ? WHERE id = ?', (names[i], sandbox, zel, user))
zeta = accounts[5][0]
c.execute('UPDATE user_info SET friends_seeded = 1 WHERE id = ?', (zeta,))
for n in range(10):
    c.execute("INSERT OR IGNORE INTO user_friends (user_id, friend_id, handle_name, base_unit_id, is_dev, favorite,"
              " added_day) VALUES (?, ?, ?, 0, 0, 0, '2026-01-01')", (zeta, 'FILL%05d' % n, 'Filler %d' % n))
gamma = accounts[2][0]
for (ptype, target, cnt, param) in presents:
    c.execute('INSERT INTO user_presents (user_id, present_type, target_id, target_cnt, target_param, receipt_type,'
              ' description, present_date, unit_extra_skill) VALUES (?, ?, ?, ?, ?, 0, ?, ?, 0)',
              (gamma, ptype, target, cnt, param, 'L5 ' + param, now))
c.execute('COMMIT')
fids = [c.execute('SELECT friend_id FROM user_info WHERE id = ?', (a[0],)).fetchone()[0] for a in accounts]
c.close()
print(" ".join(str(f) for f in fids))
PY
)
docker exec "$BENCH_ORACLE" rm -f /tmp/l5-presents.json
echo "public friend ids: $FIDS"
oracle_to_go
args=()
i=0
read -r -a fids <<<"$FIDS"
for who in alpha beta gamma delta epsilon zeta; do
    # shellcheck disable=SC2086
    acc=$(echo $IDS | cut -d' ' -f$((i + 1)))
    IFS=: read -r u g t <<<"$acc"
    args+=("${who}_user=$u" "${who}_gumi=$g" "${who}_token=$t" "${who}_fid=${fids[$i]}")
    i=$((i + 1))
done
for sc in l5-friends l5-guilds l5-presents; do
    fill "$SC/$sc.json" "$OUT/$sc.run.json" --ignore-unknown "${args[@]}"
done
[ "${1:-}" = "--no-run" ] && exit 0
status=0
for sc in l5-friends l5-guilds l5-presents; do
    bench_run "$sc" "$OUT" "$OUT/$sc.run.json" -rules "$SC/l5.rules.json" || status=$?
done
exit $status
