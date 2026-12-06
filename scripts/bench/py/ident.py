#!/usr/bin/env python3
"""Identity of the account created on one side of a bfdiff run (-out folder).

    ident.py DIR SIDE   ->  "user_id gumi_user_id token"

gumi_user_id and token come from the last login of that side; user_id from the first game
response (or request) that carries IKqx1Cn9[0].h7eY3sAK.
"""
import glob
import json
import os
import sys

d, side = sys.argv[1], sys.argv[2]
files = sorted(glob.glob(os.path.join(d, "*.%s.json" % side)))
gumi = token = user = None
for f in files:
    doc = json.load(open(f))
    resp = doc.get("response") or {}
    if f.split("/")[-1][4:].startswith("login.") and isinstance(resp, dict) and resp.get("game_user_id"):
        gumi, token = resp["game_user_id"], resp["token"]
for f in [f for f in files if "GetUserInfo" in f] + files:
    doc = json.load(open(f))
    for part in ((doc.get("response") or {}).get("a3vSYuq2"), doc.get("request")):
        try:
            u = part["IKqx1Cn9"][0]["h7eY3sAK"]
        except (KeyError, IndexError, TypeError):
            continue
        if u:
            user = u
            break
    if user:
        break
if not (gumi and token and user):
    sys.exit("ident.py: no account found in %s (side %s)" % (d, side))
print(user, gumi, token)
