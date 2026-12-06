#!/usr/bin/env python3
"""Test data of the flow docker/e2e/b3.py (shop, player page): a player TB3A (French,
level 30, 500 gems, 100,000 zel, two free Vargas) and a token of the Account page valid for
three hours, put in the fresh database of a stack, server stopped (docs/web/shop.md § 6).
The token is fixed (TOKEN, the same as in b3.py): it is only valid in the throwaway database of
the test stack, never on bf-dev. Run in the Playwright image, never on the host:

    python3 b3.py path/to/gme.sqlite
"""
import hashlib
import sqlite3
import sys
import time

TOKEN = hashlib.sha256(b"bf-b3 e2e page token").hexdigest()
USER, GUMI = "TB3A", "GWB3A"

now = int(time.time())
c = sqlite3.connect(sys.argv[1], timeout=30, isolation_level=None)
c.execute("BEGIN IMMEDIATE")
for sql in ["DELETE FROM user_units WHERE user_id = ?", "DELETE FROM player_languages WHERE user_id = ?",
            "DELETE FROM account_page_tokens WHERE user_id = ?", "DELETE FROM user_info WHERE id = ?"]:
    c.execute(sql, (USER,))
c.execute("DELETE FROM gumi_live_users WHERE id = ?", (GUMI,))
c.execute("INSERT INTO gumi_live_users (id, last_login_at, created_at) VALUES (?, 0, 1700000000)", (GUMI,))
c.execute("INSERT INTO user_info (id, gumi_user_id, device_id, username, level, gems, zel, karma)"
          " VALUES (?, ?, '', 'EssaiB3', 30, 500, 100000, 1000)", (USER, GUMI))
c.execute("INSERT INTO player_languages (user_id, lang, updated_at) VALUES (?, 'fr', ?)", (USER, now))
for _ in range(2):
    c.execute("INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec,"
              " favorite_flg) VALUES (?, 10011, 1, 12, 100, 100, 100, 100, 0)", (USER,))
c.execute("INSERT INTO account_page_tokens (token_hash, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)",
          (hashlib.sha256(("page:" + TOKEN).encode()).hexdigest(), USER, now, now + 3 * 3600))
c.execute("COMMIT")
c.close()
print("test player put in place: TB3A (fr), two Vargas, page token valid for 3 h")
