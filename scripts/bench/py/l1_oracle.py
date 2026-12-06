# Batch L1, run in the oracle container (python3 - VID_A VID_B NAME_A NAME_B EXCLUDED < l1_oracle.py):
# picks the two accounts, enriches account B, writes the transfer reservations. Prints "user_a user_b".
#   A: the account named NAME_A (the corpus account: battles, summons, presents, friends) with the
#      most units, never EXCLUDED (the real account captured in phase 0);
#   B: the account named NAME_B (the accounts of the batch preparations: tickets, selectors) with
#      the most units; it also receives a state that the L1 aggregators rarely read on a new
#      account (missions cleared, Dual Brave Burst, parade running, interrupted battle, Orbs
#      recharging, archive counters…);
#   both: a transfer reservation (transfer_device_claims) for the advertising id of their copy
#      of the scenario.
import hashlib
import sqlite3
import sys
import time

vid_a, vid_b, name_a, name_b, excluded = sys.argv[1:6]
now = int(time.time())
c = sqlite3.connect('/src/deploy/gme.sqlite', timeout=30, isolation_level=None)


def richest(name):
    row = c.execute("SELECT id, gumi_user_id FROM user_info WHERE username = ? AND id <> ?"
                    " ORDER BY (SELECT COUNT(*) FROM user_units x WHERE x.user_id = user_info.id) DESC, rowid DESC"
                    " LIMIT 1", (name, excluded)).fetchone()
    if row is None:
        sys.exit("no account named %r in the oracle database" % name)
    return row


user_a, gumi_a = richest(name_a)
user_b, gumi_b = richest(name_b)
c.execute('BEGIN IMMEDIATE')
for m in ('1', '2', '10', '11', '12', '20', '21'):
    c.execute('INSERT OR REPLACE INTO user_campaign_missions(user_id, mission_id, state, attain_percent, clear_count,'
              ' last_cleared_at) VALUES (?, ?, 2, 100, 1, ?)', (user_b, m, now - 3600))
units = [r[0] for r in c.execute('SELECT user_unit_id FROM user_units WHERE user_id = ? ORDER BY user_unit_id LIMIT 3',
                                 (user_b,))]
if len(units) == 3:
    c.execute("INSERT OR REPLACE INTO user_unit_dbb(user_id, user_unit_id, bonded_user_unit_id, dbb_id, bond_level)"
              " VALUES (?, ?, ?, '190501', 2)", (user_b, units[0], units[1]))
    c.execute('UPDATE user_units SET dbb_unlocked = 1 WHERE user_id = ? AND user_unit_id IN (?, ?, ?)', (user_b, *units))
c.execute('INSERT OR REPLACE INTO user_dungeon_keys(user_id, dungeon_key_id, possession, last_receipt_day, active_type,'
          ' active_until, active_tier) VALUES (?, 1, 2, 0, 1, ?, 1), (?, 2, 1, 0, 1, ?, 1)',
          (user_b, now + 3600, user_b, now - 60))
c.execute("UPDATE user_info SET mission_break_serial = '1000000123', mission_break_info = 'blob',"
          " mission_break_state = 4, hunter_orbs = 1, hunter_orb_rest_ts = ?, fight_point = max_fight_point - 2,"
          " achieve_point = 77 WHERE id = ?", (now + 500, user_b))
c.execute('INSERT OR REPLACE INTO user_arena(user_id, points, battle_cnt, win_cnt, orb_ts, updated_at)'
          ' VALUES (?, 250, 5, 3, ?, ?)', (user_b, now - 4000, now))
c.execute('INSERT INTO user_team_archive(user_id, zel_get, karma_get, quest_mimic_cnt, b_crystal, quest_clear_cnt)'
          ' VALUES (?, 600000, 50000, 3, 400, 7) ON CONFLICT(user_id) DO UPDATE SET zel_get = 600000,'
          ' karma_get = 50000, quest_mimic_cnt = 3, b_crystal = 400, quest_clear_cnt = 7', (user_b,))
c.execute('INSERT OR REPLACE INTO user_equip_bonus_items(user_id, disp_order, item_id, item_num) VALUES (?, 100, 50, 2)',
          (user_b,))
c.execute('INSERT OR IGNORE INTO user_entered_features(user_id, feature_id, dungeon_id) VALUES (?, 3, 0), (?, 0, 100)',
          (user_b, user_b))
c.execute('INSERT OR IGNORE INTO user_scenarios(user_id, scenario_id, viewed_at) VALUES (?, 5, ?), (?, 6, ?)',
          (user_b, now, user_b, now))
# Intended deviation E44: the daily Brave Slots medals come once per UTC day in the C++ server and
# once per game day in the Go server (from 08:00 UTC with TZ=Etc/GMT+8). These accounts are reused
# from run to run: with a last gift on the other side of one of the two rollovers, one server
# alone would give a new one at Initialize (present_count one apart on six steps). Their latest
# gift is dated now: neither server gives one during the run.
for user in (user_a, user_b):
    c.execute("UPDATE user_presents SET present_date = ? WHERE rowid = (SELECT rowid FROM user_presents"
              " WHERE user_id = ? AND receipt_type = 2 AND description = 'Daily Raid Medals'"
              " ORDER BY present_date DESC, rowid DESC LIMIT 1)", (now, user))
for vid, gumi in ((vid_a, gumi_a), (vid_b, gumi_b)):
    c.execute('INSERT OR REPLACE INTO transfer_device_claims(vid_hash, to_gumi_user_id, created_at, expires_at)'
              ' VALUES (?,?,?,?)', (hashlib.sha256(('vid:' + vid).encode()).hexdigest(), gumi, now, now + 3600))
c.execute('COMMIT')
c.close()
print(user_a, user_b)
