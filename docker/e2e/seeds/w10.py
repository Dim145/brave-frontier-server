#!/usr/bin/env python3
"""Test data of the flow docker/e2e/w10.py (gifts): three players (T10A, T10B, T10C) put in
the fresh database of a stack, server stopped (docs/web/gifts.md). Called by
scripts/web-e2e-all.sh.

    python3 w10.py path/to/gme.sqlite
"""
import sqlite3
import sys

c = sqlite3.connect(sys.argv[1], timeout=30, isolation_level=None)
c.execute("BEGIN IMMEDIATE")
for user, gumi, name, level in [("T10A", "GW10A", "EssaiA", 12), ("T10B", "GW10B", "EssaiB", 40), ("T10C", "GW10C", "EssaiC", 5)]:
    c.execute("DELETE FROM user_info WHERE id = ?", (user,))
    c.execute("DELETE FROM gumi_live_users WHERE id = ?", (gumi,))
    c.execute("INSERT INTO gumi_live_users (id, last_login_at, created_at) VALUES (?, 0, 1700000000)", (gumi,))
    c.execute("INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES (?, ?, '', ?, ?)", (user, gumi, name, level))
c.execute("COMMIT")
c.close()
print("test players put in place: T10A, T10B, T10C")
