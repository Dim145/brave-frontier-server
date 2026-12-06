#!/usr/bin/env python3
"""Proof of the ai-origin batch: does MissionStart serve the AI of the May 2017 table? (docs/public-sources.md)

  scenario   writes a bfdiff scenario: one MissionStart step per mission, played by an already
             created account (identity in clear text);
  compare    reads the responses decrypted by bfdiff (-out) and compares, line by line, the AI
             lines (AIMst, 89ausgc4) of each matched AI with the 2017 table itself,
             rebuilt here without the converter.

    python3 -I ai_proof.py scenario --missions 404,1000063 --user U --gumi G --token T --out s.json
    python3 -I ai_proof.py compare --matching <batch>/AI-MATCHES.tsv \\
        --table /data/sources/bravefrontier_data/ai.json --responses <-out directory> [--side a]
"""
import argparse
import csv
import glob
import json
import os
import re


def scenario(a):
    ident = {"h7eY3sAK": "{{a_user}}", "iN7buP2h": "{{a_gumi}}", "iN7buP1i": "{{a_token}}", "nrg19RGe": "0",
             "iN7buP0j": "bfdiff_android17", "DFY3k6qp": "2", "j2lk52Be": "2"}
    steps = [{"kind": "login"}]
    for mission in [int(x) for x in a.missions.split(",")]:
        steps.append({"name": "MissionStart %d" % mission, "request": "MissionStart", "body": {
            "IKqx1Cn9": [ident], "6FrKacq7": [{"Kn51uR4Y": "5EdKHavF"}],
            "9Q1Lq5FS": [{"h7eY3sAK": "0", "J3stQ7jd": "0", "j28VNcUW": str(mission), "jkldTrhL": "0",
                          "Z0Y4RoD7": "0", "nA95Bdj6": "0", "5Z1LNoyH": "0", "u1iPEVUq": "-1"}],
            "JzS3uxsZ": [{"0b4efi1W": "1"}]}})
    doc = {"name": "ai-origin", "description": "MissionStart of battles with matched AIs (scripts/ai_proof.py)",
           "vars": {"a_user": a.user, "a_gumi": a.gumi, "a_token": a.token}, "steps": steps}
    with open(a.out, "w", encoding="utf-8") as f:
        json.dump(doc, f, ensure_ascii=False, indent=1)
    print("%d MissionStart steps" % (len(steps) - 1))


def lines_2017(ia):
    """The lines (priority, conditions, target, search, command, chance) of the table, as the client read them."""
    out = []
    for x in ia["actions"]:
        party = "".join("%s:%s:%s:%s@" % (c.get("target type"), c.get("target param") or "non", c.get("type") or "non",
                                          c.get("parameters") or "non") for c in x.get("party conditions/set parameters") or [])
        party += "0:non:non:non@" * (4 - len(x.get("party conditions/set parameters") or []))
        own = "".join("%s:%s@" % (c["type"], c["parameters"]) for c in x.get("conditions/set parameters") or [])
        own += "non:0@" * (5 - len(x.get("conditions/set parameters") or []))
        flags = [d.strip() for d in x["action"]["parameters"].split(",") if d.strip()]
        flags += ["-1"] * (12 - len(flags))
        out.append((str(x["priority"]), party + "#" + own, str(x["target type"]), str(x["target conditions"]),
                    "%s@%s@1@0@0" % (x["action"]["type"], "".join(d + "," for d in flags)), float(x["percent"])))
    return out


def compare(a):
    table = json.load(open(a.table, encoding="utf-8"))
    served_map = {}
    with open(a.matching, encoding="utf-8") as f:
        for r in csv.DictReader(f, delimiter="\t"):
            # AI-MATCHES.tsv, or IA-RAPPROCHEMENT.tsv and its French columns (batches before 2026-12-06).
            if r.get("served", r.get("servie")) in ("yes", "oui"):
                served_map[int(r.get("archive_ai", r.get("IA de l'archive")))] = int(r.get("original_ai", r.get("IA d'origine")))
    good_ones = gaps = 0
    for f in sorted(glob.glob(os.path.join(glob.escape(a.responses), "*-MissionStart_*.%s.json" % a.side))):
        mission = int(re.search(r"-MissionStart_(\d+)\.", os.path.basename(f)).group(1))
        g = json.load(open(f, encoding="utf-8"))["response"].get("a3vSYuq2") or {}
        ranks = g.get("89ausgc4") or []
        if not ranks:
            print("%-8d MISMATCH  no AI lines in the response" % mission)
            gaps += 1
            continue
        by_ai = {}
        for r in ranks:
            by_ai.setdefault(int(r["4eEVw5hL"]), []).append(
                (r["yu18xScw"], r["q7Nit8JW"], r["4xctV8gF"], r["VBj9u0ot"], r["Hhgi79M1"], float(r["ug9xV4Fz"])))
        views = [i for i in sorted(by_ai) if i in served_map]
        if not views:
            print("%-8d MISMATCH  no matched AI in the response (%s)" % (mission, sorted(by_ai)))
            gaps += 1
            continue
        for i in views:
            expected, served = lines_2017(table[str(served_map[i])]), by_ai[i]
            multi = sorted({m for l in expected for m in re.findall(r"#.*", l[1]) for m in re.findall(r"(\w+:\d+(?:,\d+)+)@", m)})
            if served == expected:
                good_ones += 1
                print("%-8d AI %d = 2017 table %d \"%s\": %d identical lines%s" % (
                    mission, i, served_map[i], table[str(served_map[i])]["name"], len(served),
                    "; several parameters: " + " ".join(multi) if multi else ""))
            else:
                gaps += 1
                k = next((n for n, (x, y) in enumerate(zip(served, expected)) if x != y), min(len(served), len(expected)))
                print("%-8d MISMATCH  AI %d: %d lines served, %d in the table; line %d: %s / %s" % (
                    mission, i, len(served), len(expected), k + 1, served[k] if k < len(served) else "-",
                    expected[k] if k < len(expected) else "-"))
    print("summary: %d AIs identical to the 2017 table, %d mismatch(es)" % (good_ones, gaps))


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    sub = ap.add_subparsers(dest="cmd", required=True)
    s = sub.add_parser("scenario")
    for k in ("--missions", "--user", "--gumi", "--token", "--out"):
        s.add_argument(k, required=True)
    c = sub.add_parser("compare")
    for k in ("--matching", "--table", "--responses"):
        c.add_argument(k, required=True)
    c.add_argument("--side", default="a")
    a = ap.parse_args()
    scenario(a) if a.cmd == "scenario" else compare(a)


if __name__ == "__main__":
    main()
