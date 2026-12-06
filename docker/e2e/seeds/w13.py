#!/usr/bin/env python3
"""Test data of the flow docker/e2e/w13.py (challenges): four players put in the database
of a stack, server stopped. Called by scripts/web-e2e-all.sh on a copy of the oracle's
database; nothing is written anywhere but in the given file.

    python3 w13.py path/to/gme.sqlite

Four players (T13A to T13D), outside the Sandbox, and something to try on each page:
  - raids: a room in the lobby (T13A master, T13B), an abandoned room (T13C, seen two hours
    ago), a room where a run is open (T13D, started now);
    T13A in class 2 with an orb;
  - Frontier Gate: T13A has two gates (scores, rewards paid) and an open run;
  - Frontier Hunter: T13A, T13B and T13C have service this week on the quests of event 97.
"""
import sqlite3
import sys
import time

path = sys.argv[1]
now = int(time.time())
cycle = (now - 4 * 24 * 3600) // (7 * 24 * 3600)  # challenge.Frohun.CycleAt
c = sqlite3.connect(path, timeout=30, isolation_level=None)
c.execute("BEGIN IMMEDIATE")

players = [("T13A", "W13 Alice"), ("T13B", "W13 Bob"), ("T13C", "W13 Cara"), ("T13D", "W13 Dan")]
for user, name in players:
    for statement in ["DELETE FROM raid_room_member WHERE user_id = ?", "DELETE FROM raid_mission_user WHERE user_id = ?",
                      "DELETE FROM raid_user WHERE user_id = ?", "DELETE FROM raid_clear WHERE user_id = ?",
                      "DELETE FROM user_frontier_gates WHERE user_id = ?", "DELETE FROM user_frontier_gate_run WHERE user_id = ?",
                      "DELETE FROM user_frohun_scores WHERE user_id = ?", "DELETE FROM user_info WHERE id = ?",
                      "DELETE FROM raid_room WHERE master_user_id = ?"]:
        c.execute(statement, (user,))
    c.execute("DELETE FROM gumi_live_users WHERE id = ?", ("G" + user,))
    c.execute("INSERT INTO gumi_live_users (id, last_login_at) VALUES (?, 0)", ("G" + user,))
    c.execute("INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES (?, ?, '', ?, 30)",
              (user, "G" + user, name))


def room(master, status, seen, others=()):
    cur = c.execute("INSERT INTO raid_room (world_id, master_user_id, mission_id, status, created_at, updated_at)"
                    " VALUES ('1', ?, '2000', ?, ?, ?)", (master, status, seen - 600, seen))
    rid = cur.lastrowid
    for user in (master,) + tuple(others):
        c.execute("INSERT INTO raid_room_member (room_id, user_id, ready, joined_at, last_seen) VALUES (?, ?, 1, ?, ?)",
                  (rid, user, seen - 600, seen))
    return rid


def raid_user(user, rc, dawn, dawn_ts, rid):
    c.execute("INSERT INTO raid_user (user_id, rc, agreement, login_world_id, login_room_id, aube, aube_ts)"
              " VALUES (?, ?, 1, '1', ?, ?, ?)", (user, rc, str(rid), dawn, dawn_ts))


# Raids: in the lobby, abandoned, open run.
lobby = room("T13A", 0, now, ("T13B",))
abandoned = room("T13C", 0, now - 7200)
running = room("T13D", 2, now)
cur = c.execute("INSERT INTO raid_room_mission (room_id, mission_id, result, started_at, time_limit) VALUES (?, '2000', 1, ?, 1800)",
                (running, now))
run = cur.lastrowid
c.execute("UPDATE raid_room SET mission_start_flg = 1, current_room_mission_id = ?, mission_started_at = ? WHERE room_id = ?",
          (run, now, running))
c.execute("UPDATE raid_room_member SET mission_status = 1 WHERE room_id = ?", (running,))
c.execute("INSERT INTO raid_mission_user (room_mission_id, user_id, now_point, dst_point) VALUES (?, 'T13D', 1, 1)", (run,))
raid_user("T13A", 2, 1, now - 600, lobby)
raid_user("T13B", 1, 3, 0, lobby)
raid_user("T13C", 1, 3, 0, abandoned)
raid_user("T13D", 3, 2, now - 900, running)
c.execute("INSERT INTO raid_clear (user_id, mission_id, cleared_at) VALUES ('T13A', '2000', ?)", (now - 86400,))

# Frontier Gate: two gates and an open run for T13A.
c.execute("INSERT INTO user_frontier_gates (user_id, frogate_id, state, score, rewards_got) VALUES ('T13A', 1, 1, 123456, '1,2')")
c.execute("INSERT INTO user_frontier_gates (user_id, frogate_id, state, score, rewards_got) VALUES ('T13A', 2, 1, 60000, '1')")
c.execute("INSERT INTO user_frontier_gate_run (user_id, frogate_id, frogate_num, run_score, run_progress, run_rewards)"
          " VALUES ('T13A', 1, 1, 45000, 3, '1')")

# Frontier Hunter: the current week, normal pool.
for user, mission, best, service, runs, sparks in [("T13A", 1009700, 52000, 520, 3, 140), ("T13A", 1009701, 31000, 310, 1, 60),
                                                   ("T13B", 1009700, 64000, 640, 2, 90), ("T13C", 1009702, 20000, 200, 1, 30)]:
    at = now - 3600
    c.execute("INSERT INTO user_frohun_scores (user_id, cycle, mission_id, event_id, best_score, service, runs, clears, sparks,"
              " updated_at, best_at, service_at, runs_at, sparks_at) VALUES (?, ?, ?, 97, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
              (user, cycle, mission, best, service, runs, runs, sparks, at, at, at, at, at))
c.execute("COMMIT")
c.close()
print(f"test players put in place: rooms {lobby} (lobby), {abandoned} (abandoned), {running} (run {run}); week {cycle}")
