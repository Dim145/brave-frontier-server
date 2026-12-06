#!/usr/bin/env python3
"""Proof of the original battles: does MissionStart return the capture? (docs/public-sources.md)

  scenario   writes a bfdiff scenario: one MissionStart step per mission of the batch, played by an
             already created account (identity in clear, like the prepared scenarios of batch L3);
  compare    reads the responses decrypted by bfdiff (-out) and compares them, wave by wave and
             enemy by enemy, with the original captures themselves (not with the batch files).

    python3 -I fights_proof.py scenario --batch <batch> --user U --gumi G --token T --out scenario.json
    python3 -I fights_proof.py compare --batch <batch> --sources /data/sources --responses <-out directory>

What the server recomputes is not compared: the rolled loot (LE6JkUp7), the group numbers.
"""
import argparse
import glob
import json
import os
import re
import sys


# The batch's expected/<id>.json files. A batch written before 2026-12-06 has them in attendu/,
# under French keys and batch names: they are read under their English names.
OLD_KEYS = {"nom": "name", "lot": "batch", "vagues": "waves", "unite": "unit", "pv": "hp", "ia": "ai",
            "competences": "skills"}
OLD_BATCHES = {"lot-2": "batch-2", "lot-3": "batch-3", "hors-lot": "outside_batch"}


def english(v):
    if isinstance(v, dict):
        return {OLD_KEYS.get(k, k): english(x) for k, x in v.items()}
    if isinstance(v, list):
        return [english(x) for x in v]
    return v


def expected_values(batch):
    out = {}
    d = next((os.path.join(batch, n) for n in ("expected", "attendu") if os.path.isdir(os.path.join(batch, n))), "")
    for f in sorted(glob.glob(os.path.join(glob.escape(d), "*.json"))) if d else []:
        a = english(json.load(open(f, encoding="utf-8")))
        a["batch"] = OLD_BATCHES.get(a.get("batch"), a.get("batch"))
        out[int(a["mission"])] = a
    return out


def scenario(a):
    ident = {"h7eY3sAK": "{{a_user}}", "iN7buP2h": "{{a_gumi}}", "iN7buP1i": "{{a_token}}", "nrg19RGe": "0",
             "iN7buP0j": "bfdiff_android17", "DFY3k6qp": "2", "j2lk52Be": "2"}
    steps = [{"kind": "login"}]
    for mission in sorted(expected_values(a.batch)):
        steps.append({"name": "MissionStart %d" % mission, "request": "MissionStart", "body": {
            "IKqx1Cn9": [ident], "6FrKacq7": [{"Kn51uR4Y": "5EdKHavF"}],
            "9Q1Lq5FS": [{"h7eY3sAK": "0", "J3stQ7jd": "0", "j28VNcUW": str(mission), "jkldTrhL": "0",
                          "Z0Y4RoD7": "0", "nA95Bdj6": "0", "5Z1LNoyH": "0", "u1iPEVUq": "-1"}],
            "JzS3uxsZ": [{"0b4efi1W": "1"}]}})
    doc = {"name": "fights-origin", "description": "MissionStart of each converted original battle "
           "(scripts/fights_proof.py), by a prepared account.",
           "vars": {"a_user": a.user, "a_gumi": a.gumi, "a_token": a.token}, "steps": steps}
    with open(a.out, "w", encoding="utf-8") as f:
        json.dump(doc, f, ensure_ascii=False, indent=1)
    print("%d MissionStart steps" % (len(steps) - 1))


def compare(a):
    att = expected_values(a.batch)
    seen, good_ones, gaps = set(), 0, 0
    for f in sorted(glob.glob(os.path.join(glob.escape(a.responses), "*-MissionStart_*.%s.json" % a.side))):
        m = re.search(r"-MissionStart_(\d+)\.", os.path.basename(f))
        if not m or int(m.group(1)) not in att:
            continue
        mission = int(m.group(1))
        seen.add(mission)
        x = att[mission]
        rep = json.load(open(f, encoding="utf-8"))["response"]
        g = rep.get("a3vSYuq2") or {}
        if "pj41dy9g" not in g:
            err = (rep.get("b5PH6mZa") or g.get("b5PH6mZa") or [{}])
            print("%-8d DIFF   no battle in the response: %s" % (mission, json.dumps(err, ensure_ascii=False)[:200]))
            gaps += 1
            continue
        capture = next(iter(json.load(open(os.path.join(a.sources, x["capture"]), encoding="utf-8")).values()))
        monsters = {r["o49dYfpH"]: r for r in g["U0v5IeJo"]}
        ia = {}
        for r in g.get("89ausgc4") or []:
            ia[r["4eEVw5hL"]] = ia.get(r["4eEVw5hL"], 0) + 1
        problems, enemies = [], 0
        groups = sorted(g["pj41dy9g"], key=lambda r: int(r["VETu07N6"]))
        if len(groups) != len(capture["battles"]):
            problems.append("%d waves served, %d in the capture" % (len(groups), len(capture["battles"])))
        for n, (gr, vague) in enumerate(zip(groups, capture["battles"]), 1):
            ranks = sorted((r for r in g["75t0sx9z"] if r["Qzhp8B40"] == gr["Qzhp8B40"]), key=lambda r: int(r["hZtF1s8B"]))
            if len(ranks) != len(vague["monsters"]):
                problems.append("wave %d: %d enemies served, %d in the capture" % (n, len(ranks), len(vague["monsters"])))
                continue
            for k, (rg, c) in enumerate(zip(ranks, vague["monsters"]), 1):
                s = monsters.get(rg["o49dYfpH"])
                enemies += 1
                if s is None:
                    problems.append("wave %d enemy %d: monster %s without a row" % (n, k, rg["o49dYfpH"]))
                    continue
                lo, _, hi = str(c.get("act counts", "1~1")).partition("~")
                pairs = [("HP", s["e7DK0FQT"], c["stats"]["hp"]), ("ATK", s["67CApcti"], c["stats"]["atk"]),
                          ("DEF", s["q08xLEsy"], c["stats"]["def"]), ("min actions", s["m4EK7Gt6"], lo),
                          ("max actions", s["oMGC3hW0"], hi or lo),
                          ("AI rows", ia.get(s["i74vGUFa"], 0), len((c.get("ai") or {}).get("actions") or [])),
                          ("skills", len([t for t in s.get("F4bQ7r8C", "").split("@") if t]), len(c.get("skills") or []))]
                if int(c.get("unit id") or 0) and int(s["pn16CNah"]):
                    pairs.append(("unit", s["pn16CNah"], c["unit id"]))
                for name, served, wanted in pairs:
                    if int(float(served)) != int(float(wanted)):
                        problems.append("wave %d enemy %d (%s): %s %s served, %s in the capture"
                                         % (n, k, c.get("_name"), name, served, wanted))
        if groups and groups[-1].get("etM5TCb9") != "1":
            problems.append("the last wave is not marked as boss")
        loot_item = (g.get("Kz7qfSs5") or [{}])[0].get("LE6JkUp7", "")
        if problems:
            gaps += 1
            print("%-8d DIFF   %s" % (mission, "; ".join(problems[:6])))
        else:
            good_ones += 1
            print("%-8d identical to the capture: %d waves, %d enemies (HP, ATK, DEF, actions, AI rows, "
                  "skills); loot rolled by the server: %d characters  [%s]"
                  % (mission, len(groups), enemies, len(loot_item), x["batch"]))
    for mission in sorted(set(att) - seen):
        print("%-8d DIFF   no MissionStart response in the directory" % mission)
        gaps += 1
    print("summary: %d missions identical to their capture, %d difference(s)" % (good_ones, gaps))
    return 1 if gaps else 0


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    sub = ap.add_subparsers(dest="command", required=True)
    s = sub.add_parser("scenario")
    s.add_argument("--batch", required=True)
    s.add_argument("--user", required=True)
    s.add_argument("--gumi", required=True)
    s.add_argument("--token", required=True)
    s.add_argument("--out", required=True)
    c = sub.add_parser("compare")
    c.add_argument("--batch", required=True)
    c.add_argument("--sources", required=True, help="sources directory (bravefrontier_data, gists)")
    c.add_argument("--responses", required=True, help="bfdiff -out directory")
    c.add_argument("--side", default="a", choices=["a", "b"])
    a = ap.parse_args()
    sys.exit(scenario(a) if a.command == "scenario" else compare(a))


if __name__ == "__main__":
    main()
