#!/usr/bin/env python3
"""Test data of the flow docker/e2e/b2.py (shop, admin): two players (TB2A, TB2B) with
zel, put in the fresh database of a stack, server stopped (docs/web/shop.md § 11). Run in
the Playwright image, never on the host:

    python3 b2.py path/to/gme.sqlite
"""
import sqlite3
import sys

c = sqlite3.connect(sys.argv[1], timeout=30, isolation_level=None)
c.execute("BEGIN IMMEDIATE")
for user, gumi, name, level in [("TB2A", "GWB2A", "EssaiB2A", 30), ("TB2B", "GWB2B", "EssaiB2B", 12)]:
    c.execute("DELETE FROM user_info WHERE id = ?", (user,))
    c.execute("DELETE FROM gumi_live_users WHERE id = ?", (gumi,))
    c.execute("INSERT INTO gumi_live_users (id, last_login_at, created_at) VALUES (?, 0, 1700000000)", (gumi,))
    c.execute("INSERT INTO user_info (id, gumi_user_id, device_id, username, level, zel) VALUES (?, ?, '', ?, ?, 100000)",
              (user, gumi, name, level))
c.execute("COMMIT")
c.close()
print("test players put in place: TB2A, TB2B")
