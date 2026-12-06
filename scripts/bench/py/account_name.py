#!/usr/bin/env python3
"""Name given to the account by the CreateUser step of a scenario (field B5JQyV8j), and the
captured account id of a corpus scenario (its default "user_id", empty otherwise).

    account_name.py SCENARIO  ->  two lines: the name, then the user_id (or "-")
"""
import json
import sys

s = json.load(open(sys.argv[1]))
name = None


def find(o):
    if isinstance(o, dict):
        if isinstance(o.get("B5JQyV8j"), str):
            return o["B5JQyV8j"]
        for v in o.values():
            r = find(v)
            if r:
                return r
    elif isinstance(o, list):
        for v in o:
            r = find(v)
            if r:
                return r
    return None


for st in s["steps"]:
    if st.get("name") == "CreateUser" or st.get("request") == "CreateUser":
        name = find(st.get("body"))
        if name:
            break
if not name:
    sys.exit("account_name.py: no CreateUser name in " + sys.argv[1])
print(name)
print((s.get("vars") or {}).get("user_id") or "-")
