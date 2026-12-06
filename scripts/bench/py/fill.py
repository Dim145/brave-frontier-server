#!/usr/bin/env python3
"""Writes a copy of a scenario with the real identities of the prepared accounts.

    fill.py SRC DST [key=value…] [login.key=value…] [--ignore-unknown]

key=value sets vars[key] (a key absent from the scenario's vars is an error, unless
--ignore-unknown); login.key=value sets login[key]. The placeholders are not hard-coded: after the
replacements, any value of vars or login still written "<…>" (as the scenarios of the repository
mark what the bench must provide) is an error, and so is any {{name}} of the steps that is
neither a variable of the scenario, nor a variable provided by bfdiff, nor captured by a step.
"""
import json
import re
import sys

src, dst = sys.argv[1], sys.argv[2]
ignore = "--ignore-unknown" in sys.argv
pairs = [a for a in sys.argv[3:] if a != "--ignore-unknown"]
s = json.load(open(src))
s.setdefault("vars", {})
unknown = []
for kv in pairs:
    k, v = kv.split("=", 1)
    if k.startswith("login."):
        s.setdefault("login", {})[k[6:]] = v
    elif k in s["vars"]:
        s["vars"][k] = v
    elif not ignore:
        unknown.append(k)
if unknown:
    sys.exit("fill.py: %s: variables not in the scenario: %s" % (src, " ".join(unknown)))
placeholder = re.compile(r"^<[^<>]+>$")
left = ["vars." + k for k, v in s["vars"].items() if isinstance(v, str) and placeholder.match(v)]
left += ["login." + k for k, v in (s.get("login") or {}).items() if isinstance(v, str) and placeholder.match(v)]
if left:
    sys.exit("fill.py: %s: placeholders left: %s" % (src, " ".join(left)))
known = set(s["vars"]) | {"gumi_user_id", "token", "altvid", "android_id"}
for st in s.get("steps", []):
    known |= set((st.get("capture") or {}).keys())
used = set(re.findall(r"\{\{(?:json:)?([A-Za-z0-9_]+)\}\}", json.dumps(s.get("steps", []))))
missing = sorted(used - known)
if missing:
    sys.exit("fill.py: %s: variables neither set nor captured: %s" % (src, " ".join(missing)))
json.dump(s, open(dst, "w"), ensure_ascii=False, indent=1)
