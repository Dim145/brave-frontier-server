"""Cross-checks the Reddit "raredrops" page (Wayback copy of 2022-05-19, turned into a table by
a working file outside the repository) against the raid drops served (server/raids.json of
the overlay), and writes a batch that adds what is missing.

    docker run --rm -i -v "<repository>/data:/data" bf-tools:phase0 python3 -I - \\
        --tsv /data/sources/reddit-raredrops/2026-11-22/raredrops.tsv \\
        --mst /data/game/mst-json --dumps /data/sources/bravefrontier_data \\
        --raids <copy of the server/raids.json in service> \\
        --commit <commit> --out /data/game/layers/raids-raredrops-YYYY-MM-DD < scripts/raids_raredrops.py

Matching (docs/public-sources.md, "Raids", "The Reddit raredrops page"):
- mission "Name (RCn/i)" or "Name (RCn Xk/i)": same raid class, same world (missions < 80000
  outside X, 80000 + (k-1)·100 to 80000 + k·100 for Xk); the exact name, otherwise the mission that has the most
  bosses of the page (then the closest name, then the rank i);
- boss: its name in raid_boss_mst or the one the client dictionary gives to its main
  part, equal to the page's name or ending with it ("War Demon Shusui" for "Shusui");
- part: "Main Body" is the main part (body_flg 1); the others, by the name the
  dictionary gives to the part, or to an id in the same hundred (parts without a name),
  after the dash ("Claudalus - Wings" for "Wing");
- material: the English name from the client dictionary (item_mst has Japanese names);
  "Orihalcum/Mithril" names two items.

What the batch writes, on the raids.json in service:
- a "✓ - N %" cell with no served drop of this material on this part: a random drop, N × 100
  out of 10,000, quantity 1;
- a "✓" cell without a rate (raids RC6, Dazzle in the Dark, The Coin Toss, He Who Sold the World):
  the rate of the same boss, same part, same material in another mission of the same raid class
  on the page if there is one; otherwise an invented rate, the median of the rates the page publishes for
  the materials it shows in RC5, at their first mission (one cell per part);
  split between the two items of "Orihalcum/Mithril";
- a served rate that differs from the page, or a "×" cell where the server gives the material: nothing
  is changed (the served drops come from the game data, gl_raid_boss.json from 2015; the
  page is a players' page, copied in 2022); the deviation is reported in DEVIATIONS.tsv and REPORT.md.

Outputs: batch-raredrops.json (the import envelope), server/raids.json, DEVIATIONS.tsv (one line per
cell of the page), OFF-PAGE.tsv (served drops of the page's materials in no cell), REPORT.md. Before
2026-12-06: lot-raredrops.json, ECART.tsv, HORS-PAGE.tsv, with French headers and verdicts.
"""
import argparse
import collections
import csv
import difflib
import hashlib
import json
import os
import re
import statistics
import sys

PART_SYNONYMS = {
    "wing": "wings", "upper wing": "upper wings", "lower wing": "lower wings",
    "lower main body": "lower body", "claw": "claws", "branch": "branches", "sword": "blade",
}


def table(mst, name):
    d = json.load(open(os.path.join(mst, name + ".json"), encoding="utf-8"))
    return next(iter(d.values()))


def plat(s):
    return re.sub(r"\s+", " ", s or "").strip().casefold()


def write_json(path, value):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    b = (json.dumps(value, ensure_ascii=False, indent=1) + "\n").encode("utf-8")
    with open(path, "wb") as f:
        f.write(b)
    return b


class Game:
    """The raid tables, the English names from the client dictionary."""

    def __init__(self, mst, dumps):
        self.missions = {int(r["j28VNcUW"]): r for r in table(mst, "raid_mission_mst")}
        self.boss_name = {int(r["tA4T0GXB"]): r["K1sM9FtZ"].strip() for r in table(mst, "raid_boss_mst")}
        self.mission_boss = collections.defaultdict(list)   # mission -> [boss], table order
        self.boss_missions = collections.defaultdict(list)  # boss -> [mission]
        for r in table(mst, "raid_mission_boss_mst"):
            m, b = int(r["j28VNcUW"]), int(r["tA4T0GXB"])
            if b not in self.mission_boss[m]:
                self.mission_boss[m].append(b)
            if m not in self.boss_missions[b]:
                self.boss_missions[b].append(m)
        self.parts = collections.defaultdict(list)        # boss -> [(monster, main)]
        self.image = {}                                      # part monster -> image (img_a)
        for r in table(mst, "raid_boss_parts_mst"):
            self.parts[int(r["tA4T0GXB"])].append((int(r["o49dYfpH"]), r["7Hf3DnVj"] == "1"))
            self.image[int(r["o49dYfpH"])] = r["2EF0d6ue"].strip()
        self.items = {int(r["kixHbe54"]) for r in table(mst, "item_mst")}
        dictionary = json.load(open(os.path.join(dumps, "dictionary.json"), encoding="utf-8"))
        self.monster_name, self.item_name = {}, {}
        items_by_name = collections.defaultdict(set)
        for k, v in dictionary.items():
            en = v.get("en") if isinstance(v, dict) else v
            if not isinstance(en, str):
                continue
            m = re.match(r"^MST_MONSTERS_(\d+)_NAME$", k)
            if m:
                self.monster_name[int(m.group(1))] = en.strip()
            m = re.match(r"^MST_ITEMS_[A-Z]+_(\d+)_NAME$", k)
            if m and int(m.group(1)) in self.items:
                self.item_name[int(m.group(1))] = en.strip()
                items_by_name[plat(en)].add(int(m.group(1)))
        self.items_by_name = items_by_name

    def part_name(self, monster):
        """(name, route) of a part: the one the dictionary gives to the first part (smallest
        id) that has the same image; otherwise its own; otherwise that of an id in the same
        hundred. The image first: the dictionary swaps "Tail" and "Mane" of the Balmedia of the
        X raids (8214003 has the mane image, 8214103 the tail one), and the served drops,
        like the page, follow the image."""
        img = self.image.get(monster)
        if img:
            same_ones = sorted(p for p, i in self.image.items() if i == img and p in self.monster_name)
            if same_ones:
                route = "dictionary" if same_ones[0] == monster else "image of %d" % same_ones[0]
                if monster in self.monster_name and self.monster_name[monster] != self.monster_name[same_ones[0]]:
                    route += " (the dictionary names it \"%s\")" % self.monster_name[monster]
                return self.monster_name[same_ones[0]], route
        if monster in self.monster_name:
            return self.monster_name[monster], "dictionary"
        base = monster // 100 * 100
        neighbours = sorted({self.monster_name[v] for v in range(base, base + 100) if v in self.monster_name})
        if len(neighbours) == 1:
            return neighbours[0], "neighbouring id"
        return None, "no name"

    def mission_name(self, m):
        return self.missions[m]["0iAIR2LP"].strip()


MISSION = re.compile(r"^(.*?) \(RC(\d+)(?: X(\d+))?/(\d+)\)$")


def match_mission(J, page, boss_page):
    """(mission, route) or (None, reason)."""
    g = MISSION.match(page)
    if not g:
        return None, "unreadable mission title"
    name, rc, x, rank = g.group(1), int(g.group(2)), g.group(3), int(g.group(4))
    if x is None:
        lo, hi = 0, 80000
    else:
        lo, hi = 80000 + (int(x) - 1) * 100, 80000 + int(x) * 100
    cands = sorted(m for m, r in J.missions.items() if lo <= m < hi and int(r["7x3pPB2C"]) == rc)
    exact = [m for m in cands if plat(J.mission_name(m)) == plat(name)]
    if len(exact) == 1:
        return exact[0], "name"
    def score(m):
        n = sum(1 for b in boss_page if match_bosses(J, m, b)[0] is not None)
        ratio = difflib.SequenceMatcher(None, plat(name), plat(J.mission_name(m))).ratio()
        return (n, ratio, -abs(cands.index(m) + 1 - rank))
    if not cands:
        return None, "no RC%d%s mission" % (rc, " X" + x if x else "")
    best = max(cands, key=score)
    if score(best)[0] == 0:
        return None, "no RC%d%s mission has these bosses" % (rc, " X" + x if x else "")
    return best, "bosses of the mission (game name: \"%s\")" % J.mission_name(best)


def match_bosses(J, mission, boss_page):
    alts = [plat(a) for a in boss_page.split("/")]
    found = []
    for b in J.mission_boss.get(mission, []):
        names = {plat(J.boss_name.get(b, ""))}
        for p, main_one in J.parts[b]:
            if main_one:
                n, _ = J.part_name(p)
                if n:
                    names.add(plat(n))
        if any(n == a or n.endswith(" " + a) for n in names for a in alts):
            found.append(b)
    if len(found) == 1:
        return found[0], ""
    return None, "no boss of this name in the mission" if not found else "several bosses of this name"


def match_part(J, boss, part_page):
    target = plat(part_page)
    target = PART_SYNONYMS.get(target, target)
    found = []
    for p, main_one in J.parts[boss]:
        name, route = J.part_name(p)
        if target == "main body":
            if main_one:
                found.append((p, name or "", "main part"))
            continue
        if main_one or not name or " - " not in name:
            continue
        suffix = plat(name.split(" - ", 1)[1])
        if suffix == target:
            found.append((p, name, route))
    if len(found) == 1:
        return found[0]
    return None, "", "no part of this name" if not found else "several parts of this name"


def served_by(drops, boss, part, item):
    """(guaranteed, random rate) served for this item on this part; None when absent."""
    p = drops.get(boss, {}).get(part)
    if not p:
        return None, None
    g = sum(l["count"] for l in p.get("guaranteed", []) if l["item_id"] == item) or None
    t = [l["rate"] for l in p.get("random", []) if l["item_id"] == item]
    return g, (t[0] if t else None)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--tsv", required=True)
    ap.add_argument("--mst", required=True)
    ap.add_argument("--dumps", required=True)
    ap.add_argument("--raids", required=True, help="server/raids.json in service (copy)")
    ap.add_argument("--commit", default="")
    ap.add_argument("--out", required=True)
    a = ap.parse_args()
    if os.path.exists(os.path.join(a.out, "server")):
        sys.exit("the output directory already holds a batch: use a new one")

    J = Game(a.mst, a.dumps)
    raids_bytes = open(a.raids, "rb").read()
    raids = json.loads(raids_bytes)
    drops = {d["boss_id"]: {p["monster_id"]: p for p in d["parts"]} for d in raids.get("drops", [])}
    lines = list(csv.DictReader(open(a.tsv, encoding="utf-8"), delimiter="\t"))
    tsv_bytes = open(a.tsv, "rb").read()

    # 1. Missions, bosses, parts, items.
    bosses_by_mission = collections.OrderedDict()
    for l in lines:
        bosses_by_mission.setdefault(l["mission"], set()).add(l["boss"])
    missions = {}
    for page, bs in bosses_by_mission.items():
        missions[page] = match_mission(J, page, sorted(bs))
    cases = []
    for l in lines:
        c = dict(l)
        c["taux"] = l["taux"]
        m, route_m = missions[l["mission"]]
        c["mission_id"], c["voie_mission"] = m, route_m
        c["boss_id"] = c["partie_id"] = None
        c["objets"] = []
        c["raison"] = ""
        if m is None:
            c["raison"] = "mission not matched: " + route_m
        else:
            b, why = match_bosses(J, m, l["boss"])
            if b is None:
                c["raison"] = "boss not matched: " + why
            else:
                c["boss_id"] = b
                p, name_p, route_p = match_part(J, b, l["partie"])
                if p is None:
                    c["raison"] = "part not matched: " + route_p
                else:
                    c["partie_id"], c["partie_jeu"], c["voie_partie"] = p, name_p, route_p
        for n in l["materiau"].split("/"):
            ids = sorted(J.items_by_name.get(plat(n), ()))
            if len(ids) == 1:
                c["objets"].append(ids[0])
            elif not c["raison"]:
                c["raison"] = "material \"%s\": %d items of this name" % (n, len(ids))
        cases.append(c)

    # 2. Invented rate for the "✓" cells with no other rate of the same boss: the median of the rates
    #    the page publishes for the materials it shows in RC5 (no rate in RC1 to RC4),
    #    at their first mission (the smallest, outside X), one cell per part.
    def rc_de(page):
        g = MISSION.match(page)
        return int(g.group(2)) if g else None
    rate_by_material = collections.defaultdict(list)   # material -> [(rc, X?, rank, mission, part, rate)]
    for l in lines:
        g = MISSION.match(l["mission"])
        if g and l["taux"] and l["taux"] != "0":
            rate_by_material[l["materiau"]].append(
                (int(g.group(2)), bool(g.group(3)), int(g.group(4)), l["mission"], l["partie"], float(l["taux"])))
    first_ones = {}
    for mat, cs in rate_by_material.items():
        if min(c[0] for c in cs) != 5:
            continue
        premiere = min((c[1], c[2]) for c in cs if c[0] == 5)
        for c in cs:
            if c[0] == 5 and (c[1], c[2]) == premiere:
                first_ones[(mat, c[4])] = (c[2], c[5], c[3])
    invented_base = statistics.median(v[1] for v in first_ones.values())

    # Rates published elsewhere for the same cell: (page boss, part, material, rc) -> [(rate, rank, mission, game boss name)]
    published = collections.defaultdict(list)
    for c in cases:
        if c["taux"] and c["taux"] != "0" and c["boss_id"]:
            published[(c["boss"], c["partie"], c["materiau"], rc_de(c["mission"]))].append(
                (float(c["taux"]), int(MISSION.match(c["mission"]).group(4)), c["mission"], J.boss_name.get(c["boss_id"])))

    # 3. Verdicts and additions.
    additions = collections.defaultdict(lambda: collections.defaultdict(list))   # boss -> part -> [line]
    already = {}
    for c in cases:
        c["servi"], c["verdict"], c["lot"] = "", "", ""
        if c["raison"]:
            if c["taux"] == "0" and c["boss_id"]:
                c["verdict"] = "x_on_unknown_part"
                continue
            c["verdict"] = "not_matched"
            if c["boss_id"] is None and c["mission_id"]:
                # Does the same boss in another mission of the same class and the same world serve these rates?
                g = MISSION.match(c["mission"])
                for m in sorted(J.missions):
                    if m == c["mission_id"] or int(J.missions[m]["7x3pPB2C"]) != int(g.group(2)) or (m >= 80000) != bool(g.group(3)):
                        continue
                    b, _ = match_bosses(J, m, c["boss"])
                    if b is None:
                        continue
                    p, _, _ = match_part(J, b, c["partie"])
                    if p is None:
                        continue
                    served = [served_by(drops, b, p, o) for o in c["objets"]]
                    wanted = round(float(c["taux"] or 0) * 100)
                    if c["taux"] and all(t == wanted for _, t in served):
                        c["raison"] += "; this rate is served by boss %d (mission %d %s), part %d" % (b, m, J.mission_name(m), p)
            continue
        served = [served_by(drops, c["boss_id"], c["partie_id"], o) for o in c["objets"]]
        c["servi"] = " ; ".join(
            "%s%s" % ("guaranteed %d" % g if g else "", (" + " if g and t else "") + ("random %d" % t if t else ""))
            if (g or t) else "—" for g, t in served)
        present = any(g or t for g, t in served)
        if c["taux"] == "0":
            c["verdict"] = "x_and_served" if present else "x_and_nothing_served"
            continue
        if c["taux"]:
            wanted = round(float(c["taux"]) * 100)
            if not present:
                c["verdict"] = "missing_from_server"
                item_rates, rule = [wanted] * len(c["objets"]), "page rate"
            elif all(t == wanted for g, t in served):
                c["verdict"] = "matches"
                continue
            else:
                c["verdict"] = "different_rate"
                continue
        else:
            if present:
                c["verdict"] = "tick_without_rate_served"
                continue
            c["verdict"] = "tick_without_rate_missing"
            others = published.get((c["boss"], c["partie"], c["materiau"], rc_de(c["mission"])), [])
            same_ones = [x for x in others if x[3] == J.boss_name.get(c["boss_id"])] or others
            if same_ones:
                # the same game boss first (Real Yugreia, not Yugreia), then the highest-ranked mission
                t, _, d_ou, _ = max(same_ones, key=lambda x: x[1])
                total = round(t * 100)
                rule = "invented: rate of \"%s\", same boss, part and raid class" % d_ou
            else:
                total = round(invented_base * 100)
                rule = "invented: median of the rates the page publishes for the materials it shows in RC5, at their first mission (%g %%)" % invented_base
            item_rates = [max(1, total // len(c["objets"]))] * len(c["objets"])
            if len(c["objets"]) > 1:
                rule += ", split between the %d items" % len(c["objets"])
        key = (c["boss_id"], c["partie_id"])
        for o, t in zip(c["objets"], item_rates):
            if (key, o) in already:
                if already[(key, o)] != t:
                    c["lot"] = "conflict: the page gives two rates (%d and %d)" % (already[(key, o)], t)
                continue
            already[(key, o)] = t
            additions[c["boss_id"]][c["partie_id"]].append({"item_id": o, "rate": t, "count": 1})
        c["lot"] = "added: " + ", ".join("%d out of 10,000" % t for t in item_rates) + " (" + rule + ")"
        c["invented"] = rule.startswith("invented")

    # 4. The batch's raids.json: the one in service, plus the additions.
    new = json.loads(raids_bytes)
    by_boss = {d["boss_id"]: d for d in new["drops"]}
    new_bosses = []
    for b in sorted(additions):
        d = by_boss.get(b)
        if d is None:
            d = {"boss_id": b, "parts": []}
            new_bosses.append(d)
        by_part = {p["monster_id"]: p for p in d["parts"]}
        for p in sorted(additions[b]):
            q = by_part.get(p)
            if q is None:
                q = {"monster_id": p, "guaranteed": [], "random": []}
                d["parts"].append(q)
            q.setdefault("random", []).extend(additions[b][p])
            if len(q["random"]) > 16:
                sys.exit("boss %d part %d: more than 16 random drops" % (b, p))
            if not q.get("guaranteed"):
                q.pop("guaranteed", None)
    new["drops"].extend(new_bosses)
    os.makedirs(a.out, exist_ok=True)
    b_raids = write_json(os.path.join(a.out, "server", "raids.json"), new)
    write_json(os.path.join(a.out, "batch-raredrops.json"), {
        "format": "bf-web-export", "version": 1, "exported_at": "2026-11-22T00:00:00Z",
        "server_commit": a.commit, "domain": "challenges", "files": {"server/raids.json": new}, "records": {}})

    # 5. DEVIATIONS.tsv, OFF-PAGE.tsv, REPORT.md.
    cols = ["page_mission", "mission", "matching", "page_boss", "boss", "game_boss", "page_part",
            "part", "game_part", "material", "item", "page_rate_pct", "served", "verdict", "batch",
            "boss_also_in"]
    with open(os.path.join(a.out, "DEVIATIONS.tsv"), "w", encoding="utf-8") as f:
        f.write("\t".join(cols) + "\n")
        for c in cases:
            others = [m for m in J.boss_missions.get(c["boss_id"], []) if m != c["mission_id"]] if c["boss_id"] else []
            f.write("\t".join(str(x) for x in (
                c["mission"], c["mission_id"] or "", c["voie_mission"] if c["mission_id"] else c["raison"],
                c["boss"], c["boss_id"] or "", J.boss_name.get(c["boss_id"], "") if c["boss_id"] else "",
                c["partie"], c["partie_id"] or "", c.get("partie_jeu", ""),
                c["materiau"], "/".join(str(o) for o in c["objets"]),
                "✓" if c["taux"] == "" else c["taux"], c["servi"], c["verdict"] + (": " + c["raison"] if c["raison"] and c["mission_id"] else ""),
                c["lot"], ", ".join("%d %s" % (m, J.mission_name(m)) for m in others))) + "\n")

    # What the server gives of the page's materials outside the page's cells.
    page_items = sorted({o for c in cases for o in c["objets"]})
    seen = {(c["boss_id"], c["partie_id"], o) for c in cases if c["partie_id"] for o in c["objets"]}
    outside = []
    for b, parts in sorted(drops.items()):
        for p, q in parts.items():
            for kind in ("guaranteed", "random"):
                for l in q.get(kind, []):
                    if l["item_id"] in page_items and (b, p, l["item_id"]) not in seen:
                        outside.append((b, J.boss_name.get(b, "?"), ", ".join("%d %s" % (m, J.mission_name(m)) for m in J.boss_missions.get(b, [])),
                                     p, J.part_name(p)[0] or "", l["item_id"], J.item_name.get(l["item_id"], "?"),
                                     "guaranteed %d" % l["count"] if kind == "guaranteed" else "random %d" % l["rate"]))
    with open(os.path.join(a.out, "OFF-PAGE.tsv"), "w", encoding="utf-8") as f:
        f.write("boss\tname\tmissions\tpart\tgame_part\titem\titem_name\tserved\n")
        for h in outside:
            f.write("\t".join(str(x) for x in h) + "\n")

    verdicts = collections.Counter(c["verdict"] for c in cases)
    n_additions = sum(len(v) for b in additions.values() for v in b.values())
    invented = [c for c in cases if c.get("invented")]
    r = []
    r.append("# Reddit \"raredrops\" page against the served raid drops (scripts/raids_raredrops.py)\n")
    r.append("- page: `%s`, SHA-256 `%s`, %d cells" % (os.path.basename(a.tsv), hashlib.sha256(tsv_bytes).hexdigest(), len(cases)))
    r.append("- drops in service: `%s`, SHA-256 `%s`, %d bosses" % (a.raids, hashlib.sha256(raids_bytes).hexdigest(), len(drops)))
    r.append("- batch: `server/raids.json`, SHA-256 `%s`; %d random drops added, %d bosses with no drop until now" %
             (hashlib.sha256(b_raids).hexdigest(), n_additions, len(new_bosses)))
    r.append("- base invented rate: %g %% (median of %d cells: %s)\n" % (invented_base, len(first_ones), "; ".join(
        "%s %s %g %%" % (k[0], k[1], v[1]) for k, v in sorted(first_ones.items()))))
    r.append("## Missions\n")
    r.append("| Page mission | Game mission | Matching |\n|---|---|---|")
    for page, (m, route) in missions.items():
        r.append("| %s | %s | %s |" % (page, "%d %s" % (m, J.mission_name(m)) if m else "—", route))
    r.append("\n## Verdicts\n")
    for k, v in verdicts.most_common():
        r.append("- %s: %d" % (k, v))
    r.append("\n## Not matched\n")
    for c in cases:
        if c["verdict"] == "not_matched":
            r.append("- %s, %s, %s, %s (%s): %s" % (c["mission"], c["boss"], c["partie"], c["materiau"], c["taux"] or "✓", c["raison"]))
    r.append("\n## \"×\" on a part the boss does not have, or without a name\n")
    seen_x = collections.OrderedDict()
    for c in cases:
        if c["verdict"] == "x_on_unknown_part":
            seen_x.setdefault((c["mission"], c["boss"], c["partie"]), []).append(c["materiau"])
    for (m, b, p), mats in seen_x.items():
        r.append("- %s, %s, %s (%s)" % (m, b, p, ", ".join(mats)))
    r.append("\n## Different rates\n")
    for c in cases:
        if c["verdict"] == "different_rate":
            r.append("- %s, %s %s (%s), %s: page %s %%, served %s" % (c["mission"], c["boss"], c["partie"], c["partie_id"], c["materiau"], c["taux"], c["servi"]))
    r.append("\n## \"×\" and served\n")
    for c in cases:
        if c["verdict"] == "x_and_served":
            r.append("- %s, %s %s (%s), %s: served %s" % (c["mission"], c["boss"], c["partie"], c["partie_id"], c["materiau"], c["servi"]))
    r.append("\n## Additions\n")
    for c in cases:
        if c["lot"].startswith("added") or c["lot"].startswith("conflict"):
            r.append("- %s, %s %s (boss %d, part %d), %s: %s" % (c["mission"], c["boss"], c["partie"], c["boss_id"], c["partie_id"], c["materiau"], c["lot"]))
    r.append("\n## Invented rates (%d cells)\n" % len(invented))
    for c in invented:
        r.append("- %s, %s %s, %s: %s" % (c["mission"], c["boss"], c["partie"], c["materiau"], c["lot"]))
    r.append("\n## Outside the page\n")
    r.append("%d served drops of the page's materials are in no cell of the page (OFF-PAGE.tsv)." % len(outside))
    with open(os.path.join(a.out, "REPORT.md"), "w", encoding="utf-8") as f:
        f.write("\n".join(r) + "\n")
    print("%d cells; %s; %d additions; invented base %g %%" % (len(cases), dict(verdicts), n_additions, invented_base))


if __name__ == "__main__":
    main()
