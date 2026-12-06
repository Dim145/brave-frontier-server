#!/usr/bin/env python3
"""Proof for the original raids: does the start of a raid battle match the capture? (extension X8,
docs/public-sources.md)

  scenario   writes a bfdiff scenario: for each quest of the batch, a quick room, the start, a
             move, a route battle, then a battle against each boss, and the exit; played by an
             already prepared account (identity in clear, taken from the prepared l7-raids scenario);
  compare    reads the responses decrypted by bfdiff (-out) and compares each battle start with the
             original captures themselves (not with the batch files): the route group served is a
             group of the capture, the boss parts are those of the capture.

    python3 -I raids_proof.py scenario --batch <batch> --mst /data/game/mst-json \\
        --template <run>/l7/l7-raids.run.json [--missions 5004,7000,7001] --out scenario.json
    python3 -I raids_proof.py compare --batch <batch> --sources /data/sources --responses <-out directory>

Compared, monster by monster: HP, ATK, DEF, minimum and maximum actions, number of AI lines
and of skills; the unit of a route enemy; the element and the kept HP of a boss part.
"""
import argparse
import collections
import glob
import json
import os
import re
import sys

ELEMENTS = {"fire": 1, "water": 2, "earth": 3, "thunder": 4, "light": 5, "dark": 6}


def table(mst, name):
    d = json.load(open(os.path.join(mst, name), encoding="utf-8"))
    return next(iter(d.values())) if isinstance(d, dict) else d


# The batch's expected/<mission>.json files. A batch written before 2026-12-06 has them in
# attendu/, under French keys: they are read under their English names.
OLD_KEYS = {"nom": "name", "monstres": "monsters", "parties": "parts", "corps": "body", "rang": "rank",
            "pv": "hp", "ia": "ai", "lignes_ia": "ai_lines", "unite": "unit", "competences": "skills"}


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
        out[int(a["mission"])] = a
    return out


def scenario(a):
    template = json.load(open(a.template, encoding="utf-8"))
    ident = {"h7eY3sAK": "{{a_user}}", "iN7buP2h": "{{a_gumi}}", "iN7buP1i": "{{a_token}}", "nrg19RGe": "0",
             "iN7buP0j": "bfdiff_android17", "DFY3k6qp": "2", "j2lk52Be": "2"}
    team = [{"edy7fq3L": "{{a_unit}}", "pn16CNah": "{{a_unit_id}}", "4A6LzBxr": "1", "gr48vsdJ": "0", "XuJL4pc5": "0",
               "e7DK0FQT": "1000", "PWXu25cg": "0", "gU2xtQ0V": "0", "nIGZ1X9C": "0", "98WfKiyA": "0", "nBTx56W9": "1",
               "2pAyFjmZ": "0"}]
    missions = {int(r["j28VNcUW"]): r for r in table(a.mst, "raid_mission_mst.json")}
    points = collections.defaultdict(dict)
    for r in table(a.mst, "raid_point_mst.json"):
        points[r["H9sx5D08"]].setdefault(int(r["PV3gH1Yf"]), r["AZFM14In"] == "1")
    routes = collections.defaultdict(lambda: collections.defaultdict(list))
    for r in table(a.mst, "raid_user_route_mst.json"):
        routes[int(r["j28VNcUW"])][int(r["4vSjr6zw"])].append(int(r["Qf67k1ut"]))
    placements = collections.defaultdict(list)
    for r in table(a.mst, "raid_mission_boss_mst.json"):
        placements[int(r["j28VNcUW"])].append((r["SP29fLtH"], int(r["tA4T0GXB"]), int(r["i5r7Vjkq"])))

    steps = [{"name": "RaidUserInfo", "request": "RaidUserInfo", "body": {"IKqx1Cn9": [ident]}}]
    choice = {int(x) for x in a.missions.split(",") if x.strip()}
    for mission, x in sorted(expected_values(a.batch).items()):
        if choice and mission not in choice:
            continue
        map_ = points[missions[mission]["H9sx5D08"]]
        camp = next((p for p, c in sorted(map_.items()) if c), 1)
        neighbours = [p for p in sorted(routes[mission][camp]) if not map_.get(p, False)]
        m = str(mission)
        steps.append({"name": "RaidQuickStart " + m, "request": "RaidQuickStart",
                      "body": {"IKqx1Cn9": [ident], "8iBuZa3n": [{"j28VNcUW": m}]}})
        steps.append({"name": "RaidMissionStart " + m, "request": "RaidMissionStart",
                      "body": {"IKqx1Cn9": [ident], "wc2DiMY1": team}})

        def battle(name, point, boss):
            key = "serie_" + re.sub(r"\W+", "_", name)
            body = {"IKqx1Cn9": [ident], "2cBk5WH8": [{"qbJcuC60": str(point), "SP29fLtH": boss}]}
            if not boss:
                body["9Q1Lq5FS"] = [{"h7eY3sAK": "{{a_user}}", "j28VNcUW": m}]
            steps.append({"name": "RaidMissionInfo %s to %d" % (m, point), "request": "RaidMissionInfo",
                          "body": {"IKqx1Cn9": [ident], "81B4TvEK": [{"pjX27bKB": str(point)}]}})
            steps.append({"name": "RaidMissionBattleStart " + name, "request": "RaidMissionBattleStart", "body": body,
                          "capture": {key: "yL3Yrf1M[0].1kisc6IF"}})
            steps.append({"name": "RaidMissionBattleEnd " + name, "request": "RaidMissionBattleEnd",
                          "body": {"IKqx1Cn9": [ident], "yL3Yrf1M": [{"1kisc6IF": "{{%s}}" % key}], "wc2DiMY1": team}})

        if x["route"] and neighbours:
            battle("route " + m, neighbours[0], "")
        for b in x["boss"]:
            pl = next((p for p in placements[mission] if p[1] == b["boss"]), None)
            if pl:
                battle("boss %s %d" % (m, b["boss"]), pl[2], pl[0])
        steps.append({"name": "RaidMissionExit " + m, "request": "RaidMissionExit", "body": {"IKqx1Cn9": [ident]}})
    doc = {"name": "raids-origin", "description": "Start of a route battle and of a battle against each boss of the "
           "original raid quests (scripts/raids_proof.py), by a prepared account.",
           "vars": {k: v for k, v in template["vars"].items() if k.startswith("a_")}, "steps": steps}
    with open(a.out, "w", encoding="utf-8") as f:
        json.dump(doc, f, ensure_ascii=False, indent=1)
    print("%d steps, %d battle starts" % (len(steps), sum(1 for s in steps if s["request"] == "RaidMissionBattleStart")))


def content(v):
    """The block of the response that carries the monsters of the battle (U0v5IeJo)."""
    if isinstance(v, dict):
        if "U0v5IeJo" in v:
            return v
        for x in v.values():
            c = content(x)
            if c is not None:
                return c
    elif isinstance(v, list):
        for x in v:
            c = content(x)
            if c is not None:
                return c
    return None


def monster_gaps(served, c, ia, element=None):
    lo, _, hi = str(c.get("act counts", "1~1")).partition("~")
    pairs = [("HP", served["e7DK0FQT"], c["stats"]["hp"]), ("ATK", served["67CApcti"], c["stats"]["atk"]),
              ("DEF", served["q08xLEsy"], c["stats"]["def"]), ("actions min", served["m4EK7Gt6"], lo),
              ("actions max", served["oMGC3hW0"], hi or lo),
              ("AI lines", ia.get(served["i74vGUFa"], 0), len((c.get("ai") or {}).get("actions") or [])),
              ("skills", len([t for t in served.get("F4bQ7r8C", "").split("@") if t]), len(c.get("skills") or []))]
    if element is None:
        pairs.append(("unit", served["pn16CNah"], c.get("unit id") or 0))
    else:
        pairs.append(("element", served["iNy0ZU5M"], element))
    return ["%s %s served, %s in the capture" % (name, s, v) for name, s, v in pairs if int(float(s)) != int(float(v))]


def compare(a):
    att = expected_values(a.batch)
    good_ones, bad, seen = 0, 0, collections.Counter()
    for f in sorted(glob.glob(os.path.join(glob.escape(a.responses), "*-RaidMissionBattleStart_*.%s.json" % a.side))):
        m = re.search(r"-RaidMissionBattleStart_(route|boss)_(\d+)(?:_(\d+))?\.", os.path.basename(f))
        if not m or int(m.group(2)) not in att:
            continue
        kind, mission = m.group(1), int(m.group(2))
        x = att[mission]
        label = "%-6d %s%s" % (mission, kind, " " + m.group(3) if m.group(3) else "")
        g = content(json.load(open(f, encoding="utf-8")).get("response"))
        if g is None:
            rep = json.dumps(json.load(open(f, encoding="utf-8")).get("response"), ensure_ascii=False)
            print("%s  DEVIATION  no battle in the response: %s" % (label, rep[:220]))
            bad += 1
            continue
        capture = next(iter(json.load(open(os.path.join(a.sources, x["capture"]), encoding="utf-8")).values()))["monsters"]
        served_rows = {int(r["o49dYfpH"]): r for r in g["U0v5IeJo"]}
        ia = collections.Counter(r["4eEVw5hL"] for r in g.get("89ausgc4") or [])
        problems = []
        if kind == "route":
            group = next((gr for gr in x["route"] if {e["id"] for e in gr["monsters"]} == set(served_rows)), None)
            if group is None:
                problems.append("the served monsters %s are not any group of the capture" % sorted(served_rows))
            else:
                # The monsters of the group in the capture: those at the rank noted at conversion, which
                # must follow each other and carry the same group name (a group is a run).
                ranks = sorted(e["rank"] for e in group["monsters"])
                names = {str(capture[r].get("group name", "")) for r in ranks}
                if ranks != list(range(ranks[0], ranks[0] + len(ranks))) or len(names) != 1:
                    problems.append("group \"%s\" is not a run of the capture (ranks %s)" % (group["name"], ranks))
                for side in (ranks[0] - 1, ranks[-1] + 1):
                    if 0 <= side < len(capture) and int(capture[side].get("unit id") or 0) and \
                            str(capture[side].get("group name", "")) in names:
                        problems.append("group \"%s\" of the capture has other enemies than those served" % group["name"])
                for e in group["monsters"]:
                    c = capture[e["rank"]]
                    if c["_name"] != e["capture"]:
                        problems.append("rank %d of the capture: \"%s\", expected \"%s\"" % (e["rank"], c["_name"], e["capture"]))
                        continue
                    problems += ["%s: %s" % (e["capture"], p) for p in monster_gaps(served_rows[e["id"]], c, ia)]
                if "Fx60pCaU" in g:
                    problems.append("a route battle carries boss part HP")
                detail = "group \"%s\", %d enemy(ies)" % (group["name"], len(served_rows)) if group else ""
        else:
            boss = next((b for b in x["boss"] if str(b["boss"]) == m.group(3)), None)
            if boss is None:
                problems.append("boss %s missing from the batch" % m.group(3))
            else:
                if {p["id"] for p in boss["parts"]} != set(served_rows):
                    problems.append("parts served %s, parts of the batch %s" % (sorted(served_rows), sorted(p["id"] for p in boss["parts"])))
                kept_rows = {int(r["o49dYfpH"]): r for r in g.get("Fx60pCaU") or []}
                for p in boss["parts"]:
                    c = capture[p["rank"]]
                    if c["_name"] != p["capture"] or int(c.get("unit id") or 0) or p["id"] not in served_rows:
                        problems.append("part %d \"%s\": rank %d of the capture \"%s\", or part not served" % (
                            p["id"], p["capture"], p["rank"], c["_name"]))
                        continue
                    problems += ["%s: %s" % (p["capture"], e) for e in monster_gaps(
                        served_rows[p["id"]], c, ia, ELEMENTS.get(c.get("element"), 0))]
                    kept_row = kept_rows.get(p["id"])
                    if kept_row is None or int(kept_row["e7DK0FQT"]) != int(c["stats"]["hp"]):
                        problems.append("%s: kept HP %s, %s in the capture" % (
                            p["capture"], kept_row and kept_row["e7DK0FQT"], c["stats"]["hp"]))
                    if (kept_row or {}).get("7Hf3DnVj") != ("1" if p["body"] else "0"):
                        problems.append("%s: body mark %s" % (p["capture"], (kept_row or {}).get("7Hf3DnVj")))
                detail = "%s, %d part(s)" % (boss["name"], len(served_rows)) if boss else ""
        seen[(kind, mission)] += 1
        if problems:
            bad += 1
            print("%s  DEVIATION  %s" % (label, " ; ".join(problems[:6])))
        else:
            good_ones += 1
            print("%s  identical to the capture: %s (HP, ATK, DEF, actions, AI lines, skills%s)" % (
                label, detail, ", unit" if kind == "route" else ", element, kept HP"))
    for mission, x in sorted(att.items()):
        if x["route"] and not seen[("route", mission)]:
            print("%-6d route  DEVIATION  no route battle start in the directory" % mission)
            bad += 1
        if x["boss"] and seen[("boss", mission)] != len(x["boss"]):
            print("%-6d boss   DEVIATION  %d boss battle start(s) in the directory, %d boss(es) in the batch" % (
                mission, seen[("boss", mission)], len(x["boss"])))
            bad += 1
    print("summary: %d battle start(s) identical to their capture, %d deviation(s)" % (good_ones, bad))
    return 1 if bad else 0


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    sub = ap.add_subparsers(dest="command", required=True)
    s = sub.add_parser("scenario")
    s.add_argument("--batch", required=True)
    s.add_argument("--mst", required=True, help="decoded MST tables (maps, routes, bosses)")
    s.add_argument("--template", required=True, help="a prepared l7-raids scenario: its a_* variables (identity, unit)")
    s.add_argument("--missions", default="", help="only these missions, comma-separated (an account "
                   "has only three raid orbs: three quests per pass)")
    s.add_argument("--out", required=True)
    c = sub.add_parser("compare")
    c.add_argument("--batch", required=True)
    c.add_argument("--sources", required=True, help="sources directory (gists)")
    c.add_argument("--responses", required=True, help="bfdiff -out directory")
    c.add_argument("--side", default="b", choices=["a", "b"])
    a = ap.parse_args()
    sys.exit(scenario(a) if a.command == "scenario" else compare(a))


if __name__ == "__main__":
    main()
