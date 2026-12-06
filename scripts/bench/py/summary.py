#!/usr/bin/env python3
"""Summary of a bench run: identical/total per scenario, from the bfdiff reports of the run.

    summary.py PASS [SCENARIO_DIR]

Lists every report-*.json of PASS (one per scenario played against the Go server), in the order
of regression.sh, the steps that are not identical with their differing fields (A and B examples
from the report), and checks that no request still carried a placeholder of the repository's
scenarios ("<…>" values of their vars and login) or an unresolved {{variable}}.
Last line: "TOTAL: <scenarios> scenarios, <steps> steps, <ok> identical, <diff> different, <err> in error".
"""
import glob
import json
import os
import re
import sys

PASS = sys.argv[1]
SCDIR = sys.argv[2] if len(sys.argv) > 2 else None
ORDER = ["corpus", "new-account", "frame", "l1-home", "l1-transfer", "l1-account-a", "l1-account-b",
         "l2-units", "l2-rejections", "l3-missions", "l4-summons", "l4-tutorial", "l5-friends", "l5-guilds",
         "l5-presents", "l6-challenges", "l7-raids", "l8-reads", "l8-events", "l8-corpus", "crossings"]

placeholders = set()
if SCDIR:
    for f in glob.glob(os.path.join(SCDIR, "*.json")):
        s = json.load(open(f))
        if not isinstance(s, dict) or "steps" not in s:
            continue
        for v in list((s.get("vars") or {}).values()) + list((s.get("login") or {}).values()):
            if isinstance(v, str) and re.match(r"^<[^<>]+>$", v):
                placeholders.add(v)

reports = {}
for p in glob.glob(os.path.join(PASS, "**", "report-*.json"), recursive=True):
    name = os.path.basename(p)[len("report-"):-len(".json")]
    reports[name] = p
names = [n for n in ORDER if n in reports] + sorted(n for n in reports if n not in ORDER)
missing = [n for n in ORDER if n not in reports]

tot = {"steps": 0, "ok": 0, "diff": 0, "error": 0}
details = []
for n in names:
    p = reports[n]
    try:
        r = json.load(open(p))
    except Exception as e:  # empty report: bfdiff failed before writing it
        print("%-16s report unreadable (%s)" % (n, e))
        continue
    s = r["summary"]
    for k in tot:
        tot[k] += s[k]
    bad = [st for st in r["steps"] if st.get("status") != "ok"]
    flag = ""
    if bad:
        flag = "  <- " + ", ".join("#%03d %s (%s)" % (st.get("index", 0), st.get("name", ""), st.get("status")) for st in bad)
    print("%-16s %4d/%-4d diff %d err %d%s" % (n, s["ok"], s["steps"], s["diff"], s["error"], flag))
    for st in bad:
        details.append((n, st))
    # Placeholders or unresolved templates sent in requests.
    run = os.path.join(os.path.dirname(p), "run-" + n)
    sent = []
    for f in sorted(glob.glob(os.path.join(run, "*.json"))):
        try:
            req = json.dumps(json.load(open(f)).get("request"), ensure_ascii=False)
        except Exception:
            continue
        hits = [ph for ph in placeholders if ph in req] + re.findall(r"\{\{[^}]+\}\}", req)
        if hits:
            sent.append("%s: %s" % (os.path.basename(f), ", ".join(sorted(set(hits)))[:120]))
    for x in sent[:5]:
        print("    PLACEHOLDER SENT %s" % x)
    if len(sent) > 5:
        print("    … %d more files with placeholders" % (len(sent) - 5))
if missing:
    print("reports missing: " + " ".join(missing))
print()
for n, st in details:
    print("%s #%03d %s: %s" % (n, st.get("index", 0), st.get("name", ""), st.get("status")))
    for e in (st.get("errors") or [])[:3]:
        print("    ! " + str(e)[:200])
    if st.get("game_error_a") or st.get("game_error_b"):
        print("    A: %s | B: %s" % (str(st.get("game_error_a"))[:120], str(st.get("game_error_b"))[:120]))
    for d in (st.get("differences") or [])[:8]:
        print("    %s %s  A=%s  B=%s" % (d.get("kind"), d.get("path"), str(d.get("a"))[:80], str(d.get("b"))[:80]))
print("TOTAL: %d scenarios, %d steps, %d identical, %d different, %d in error"
      % (len(names), tot["steps"], tot["ok"], tot["diff"], tot["error"]))
