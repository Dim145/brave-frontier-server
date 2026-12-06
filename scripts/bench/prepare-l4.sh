#!/usr/bin/env bash
# Batch L4: two accounts prepared on the oracle, l4-summons.json (A) and l4-tutorial.json (B)
# played on both sides.
# 1. two new accounts with the tutorial finished, created on the oracle (l4-preparation.json,
#    oracle against oracle);
# 2. in the oracle database: A receives 120 gems, 600 Honor points, 2 simple tickets, 2 V2
#    tickets of type 8, selector tickets 1 and 17, an entry to the level 999 race and day 7 of the
#    wheel (guaranteed Gem); B is put back into the tutorial, switched to Sandbox, with 20 gems;
#    each has a transfer reservation for the advertising id of the login of its scenario;
# 3. oracle database copied into the Go server;
# 4. the scenarios with user_id replaced: the "vid=…" login links, on each side, a new device to
#    the prepared account.
#   prepare-l4.sh [--no-run]
set -euo pipefail
source "$(dirname "$0")/lib.sh"
OUT="${BENCH_PASS:?}/l4"
mkdir -p "$OUT"
vid() { python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["login"]["vid"])' "$1"; }
VID_A=$(vid "$SC/l4-summons.json")
VID_B=$(vid "$SC/l4-tutorial.json")
bench_prep "$OUT/prep" "$SC/l4-preparation.json"
read -r USER_A GUMI_A _ <<<"$(ident "$OUT/prep" a)"
read -r USER_B GUMI_B _ <<<"$(ident "$OUT/prep" b)"
echo "prepared accounts: A user_id=$USER_A gumi=$GUMI_A ; B user_id=$USER_B gumi=$GUMI_B"

docker exec -i "$BENCH_ORACLE" python3 - "$USER_A" "$GUMI_A" "$VID_A" "$USER_B" "$GUMI_B" "$VID_B" <<'PY'
import hashlib, sqlite3, sys, time
user_a, gumi_a, vid_a, user_b, gumi_b, vid_b = sys.argv[1:7]
now = int(time.time())
c = sqlite3.connect('/src/deploy/gme.sqlite', timeout=30, isolation_level=None)
c.execute('BEGIN IMMEDIATE')
c.execute('UPDATE user_info SET gems = 120, friend_points = 600, summon_tickets = 2 WHERE id = ?', (user_a,))
c.execute('INSERT OR REPLACE INTO user_summon_tickets_v2 (user_id, ticket_id, count) VALUES (?, 8, 2)', (user_a,))
c.execute("INSERT OR REPLACE INTO user_selector_tickets (user_id, ticket_id, count) VALUES (?, '1', 1)", (user_a,))
c.execute("INSERT OR REPLACE INTO user_selector_tickets (user_id, ticket_id, count) VALUES (?, '17', 1)", (user_a,))
c.execute('INSERT OR REPLACE INTO user_race_pick (user_id, place, granted_at) VALUES (?, 1, ?)', (user_a, now))
c.execute('INSERT OR REPLACE INTO user_daily_spin (user_id, spin_day, spins_used, last_spin_utc_day, last_reward_id)'
          ' VALUES (?, 7, 0, 0, 0)', (user_a,))
c.execute('UPDATE user_info SET gems = 20, tutorial_end_flag = 0, sandbox_at = ? WHERE id = ?', (now, user_b))
for vid, gumi in ((vid_a, gumi_a), (vid_b, gumi_b)):
    c.execute('INSERT OR REPLACE INTO transfer_device_claims(vid_hash, to_gumi_user_id, created_at, expires_at)'
              ' VALUES (?,?,?,?)', (hashlib.sha256(('vid:' + vid).encode()).hexdigest(), gumi, now, now + 3600))
c.execute('COMMIT')
c.close()
PY
oracle_to_go
fill "$SC/l4-summons.json" "$OUT/l4-summons.run.json" "user_id=$USER_A"
fill "$SC/l4-tutorial.json" "$OUT/l4-tutorial.run.json" "user_id=$USER_B"
[ "${1:-}" = "--no-run" ] && exit 0
status=0
for sc in l4-summons l4-tutorial; do
    bench_run "$sc" "$OUT" "$OUT/$sc.run.json" || status=$?
done
exit $status
