#!/usr/bin/env python3
"""Batch L8: the "existing account" variants of the L8 scenarios (prepare-l8.sh).

    l8_variant.py OUTDIR READS EVENTS CORPUS GUMI TOKEN USER [key=value…]

READS: cmd/bfdiff/scenarios/l8-reads.json of the tree; EVENTS: data/diff/l8-events.json
(made by the batch generator, data/diff/bench/recovered/l8-gen.py, outside git); CORPUS:
data/diff/corpus.json, whose L8 requests (GetAchievementInfo, EventTokenInfo,
EventTokenExchangeInfo, VideoAdSlotsClaimBonus, ControlCenterEnter) make a third scenario,
bodies as they are.
Each variant drops the account creation steps (note starting with the marker of l8-reads,
"[account]"), starts with a throwaway login and carries the identity of the prepared account in
clear ({{gumi_user_id}}, {{token}}, {{user_id}} and the key=value variables replaced).
Writes OUTDIR/l8-reads.run.json, l8-events.run.json and l8-corpus.run.json.
"""
import copy
import json
import os
import re
import sys

out, reads_p, events_p, corpus_p, gumi, token, user = sys.argv[1:8]
extra = dict(a.split("=", 1) for a in sys.argv[8:])
reads = json.load(open(reads_p))
events = json.load(open(events_p))

# The marker of the creation steps, read from the scenario of the repository: the common prefix
# "[…]" of the notes of its first steps (those copied from new-account.json).
m = re.match(r"^\[[^\]]+\]", reads["steps"][1].get("note", ""))
if not m:
    sys.exit("l8_variant.py: no creation marker in " + reads_p)
MARK = m.group(0)

L8 = {"GetAchievementInfo", "EventTokenInfo", "EventTokenExchangeInfo", "VideoAdSlotsClaimBonus", "ControlCenterEnter"}
src = json.load(open(corpus_p))
corpus = {"name": "L8: requests of the phase 0 corpus",
          "description": "The requests GetAchievementInfo, EventTokenInfo, EventTokenExchangeInfo, "
                         "VideoAdSlotsClaimBonus and ControlCenterEnter of the corpus, bodies as they are.",
          "normalize": reads.get("normalize", []),
          "steps": [st for st in src["steps"] if st.get("name") in L8]}


def existing(sc):
    sc = copy.deepcopy(sc)
    sc["name"] += " (existing account)"
    sc["description"] = ("Generated variant: existing account " + user + ", creation steps removed. "
                         + sc.get("description", ""))
    steps = [st for st in sc["steps"] if not st.get("note", "").startswith(MARK)]
    txt = json.dumps(steps)
    txt = txt.replace("{{gumi_user_id}}", gumi).replace("{{token}}", token).replace("{{user_id}}", user)
    for k, v in extra.items():
        txt = txt.replace("{{" + k + "}}", v)
    sc["steps"] = [{"kind": "login", "note": "throwaway account: the identity of the requests is the existing account's"}] \
        + json.loads(txt)
    for k in extra:
        if k in sc.get("vars", {}):
            sc["vars"][k] = extra[k]
    return sc


for name, sc in (("l8-reads", reads), ("l8-events", events), ("l8-corpus", corpus)):
    v = existing(sc)
    json.dump(v, open(os.path.join(out, name + ".run.json"), "w"), ensure_ascii=False, indent=1)
    print("written %s: %d steps" % (name, len(v["steps"])))
