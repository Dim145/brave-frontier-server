#!/usr/bin/env python3
"""Matches the AIs of the May 2017 table to the monsters of the archive, and writes the batch.

The table (bravefrontier_data/ai.json) is converted to the format of extension X11
(multi-parameter conditions as they are, 72 actions at most). Each monster of the
archive's battles (mission.json, mission_variants.json) looks for its original AI:

  renumbering     the archive's AI is "captured X" (30000000 + 100 × X) and X is in the
                  table: it is the same game AI, at another date. Confidence: sure.
  capture         a 2016 capture gives the monster's id and that of its AI
                  (in the game, MonsterMst carries the AI: a monster has only one); the same
                  monster id is in the archive. Sure if all the captures
                  agree.
  name            the Japanese name of the monster's unit (jp/info.json) contains the name of an AI
                  of the table, and the category matches. Uncertain: never served.

The batch only serves AIs whose id is already cited by the monsters concerned:
the archive's record is replaced by the table's content (merge by
records, no battle rewritten). It keeps the AIs of an existing batch at the top (--with).

  <out>/batch-1-ai.json           the batch (admin import envelope);
  <out>/rollback-batch-1-ai.json  the starting batch (--with), as it is: import it to roll back;
  <out>/AI-MATCHES.tsv            the sure pairs, one line per monster slot;
  <out>/AI-UNCERTAIN.tsv          the pairs by name (never served);
  <out>/MANIFEST.tsv, server/archive/ai.json.
Batches written before 2026-12-06 carry the old French names (lot-1-ia.json, retour-lot-1-ia.json,
IA-RAPPROCHEMENT.tsv, IA-INCERTAINES.tsv); the readers accept both.

    python3 -I ai_matching.py --table /data/sources/bravefrontier_data/ai.json \\
        --archive /data/sources/bf-private-server-data/archive \\
        --jp-info /data/sources/bravefrontier_data/jp/info.json --gists /data/sources/gists \\
        --with /data/game/layers/raids-origin-YYYY-MM-DD/batch-1-ai.json --out <new directory>
"""
import argparse
import collections
import glob
import json
import os
import re
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))  # -I removes the script's directory
from fights_origin import Rejection, convert_ai, write_json, sha256  # noqa: E402

PREFIXES = re.compile(r"^(FH|FG|GQ|EX|試練|RX\d|TX\d|TOG|ＤＵＥ|DUE|レイド|RAID)[_\s]*")


def section(mid, name):
    """Game category from the mission id (archive ranges) and its name."""
    if "Trial No." in name or "Battle No." in name:
        return "trial"
    if mid < 100000:
        return "story"
    if mid < 1000000:
        return "vortex"
    if mid < 2000000:
        return "uncharted frontier"   # 10xxxxx: "Uncharted Frontier", behind the Vortex gate
    if mid < 3000000:
        return "trial"
    if mid < 4000000:
        return "new frontier gate"   # 30xxxxx: "Challengers' Hall", area 3000001
    if 5000000 <= mid < 6000000:
        return "grand quest"
    if 80000000 <= mid < 81000000 or mid >= 99990000:
        return "frontier spire"
    return "vortex"


CONTEXT = {"FH": "uncharted frontier", "FG": "new frontier gate", "GQ": "grand quest", "試練": "trial"}  # assumed


def monsters(rec):
    for s, st in enumerate(rec["stages"]):
        for o, m in enumerate(st["battle_monsters"]):
            yield "wave %d slot %d" % (s + 1, o + 1), m
    for m in rec.get("script_monsters") or []:
        yield "script", m


def gaps(a, b):
    """The kinds of differences between two action lists (archive, table)."""
    kinds = []
    if len(a) != len(b):
        kinds.append("action count %d / %d" % (len(a), len(b)))
    for x, y in zip(a, b):
        for k in ("percent", "act_target", "search_term", "self_conditions", "party_conditions"):
            if x[k] != y[k]:
                kinds.append(k)
        if x["action"]["type"] != y["action"]["type"] or x["action"]["flag_changes"] != y["action"]["flag_changes"]:
            kinds.append("command")
        if (x["action"]["unknown_bool"], x["action"]["unknown_int_1"], x["action"]["unknown_int_2"]) != \
                (y["action"]["unknown_bool"], y["action"]["unknown_int_1"], y["action"]["unknown_int_2"]):
            kinds.append("trailing command arguments")
    return sorted(set(s if not s.startswith("action count") else "action count" for s in kinds)), kinds


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    for k in ("--table", "--archive", "--jp-info", "--gists", "--out"):
        ap.add_argument(k, required=True)
    ap.add_argument("--with", dest="with_", required=True)
    a = ap.parse_args()
    if os.path.exists(a.out) and os.listdir(a.out):
        sys.exit("the output directory exists and is not empty: choose a new one")

    source = json.load(open(a.table, encoding="utf-8"))
    table, names = {}, {}
    for key, ia in source.items():
        if not key.isdigit():
            continue
        try:
            table[int(key)], _ = convert_ai(ia, [], [], texts=True, max_actions=72)
            names[int(key)] = str(ia.get("name", ""))
        except (Rejection, KeyError, ValueError, TypeError):
            pass
    archive = {r["id"]: r for r in json.load(open(os.path.join(a.archive, "ai.json"), encoding="utf-8"))}
    missions = json.load(open(os.path.join(a.archive, "mission.json"), encoding="utf-8"))
    variants = json.load(open(os.path.join(a.archive, "mission_variants.json"), encoding="utf-8"))
    sources = json.load(open(os.path.join(a.archive, "mission_sources.json"), encoding="utf-8"))
    jp = json.load(open(a.jp_info, encoding="utf-8"))

    # 2016 captures: monster id -> AI ids.
    by_monster = collections.defaultdict(set)
    for f in sorted(x for x in glob.glob(os.path.join(glob.escape(a.gists), "*", "*")) if os.path.isfile(x)):
        try:
            body = next(iter(json.load(open(f, encoding="utf-8")).values()))
            waves = body.get("battles") or [{"monsters": body.get("monsters") or []}]
        except (ValueError, AttributeError, StopIteration, TypeError):
            continue
        for v in waves:
            for m in (v.get("monsters") or []) + (v.get("unused battle monsters") or []):
                if str(m.get("id", "")).isdigit() and str(m.get("ai id", "")).isdigit():
                    by_monster[int(m["id"])].add(int(m["ai id"]))

    # All the monsters of the archive's battles.
    lines = []  # (mission, name, category, archive method, where, monster, monster name, unit, archive AI)
    for r in missions:
        meth = sources.get(str(r["id"]), {}).get("method", "?")
        for ou, m in monsters(r):
            lines.append((r["id"], r["name"], section(r["id"], r["name"]), meth, ou, m))
        for v in variants.get(str(r["id"]), []):
            lines.append((r["id"], r["name"], section(r["id"], r["name"]), meth,
                           "variant wave %d slot %d" % (v["stage"] + 1, v["slot"] + 1), v["monster"]))

    # AI names of the table, by name core (without category prefix or suffix).
    cores = collections.defaultdict(list)
    for i, n in names.items():
        pre = PREFIXES.match(n)
        c = re.sub(r"[_\s]*[0-9０-９A-Za-zＡ-Ｚ_]*$", "", n[pre.end():] if pre else n)
        if len(c) >= 3:
            cores[c].append((i, CONTEXT.get(pre.group(1)) if pre and pre.group(1) in CONTEXT else None))

    sures, uncertain = [], []
    for mid, m_name, rub, meth, ou, m in lines:
        aid = m["ai_id"]
        x = None
        if 30000000 <= aid < 40000000 and aid % 100 == 0 and (aid - 30000000) // 100 in table:
            x, method = (aid - 30000000) // 100, "renumbering"
        elif m["id"] in by_monster and len(by_monster[m["id"]]) == 1 and next(iter(by_monster[m["id"]])) in table \
                and aid != 30000000 + 100 * next(iter(by_monster[m["id"]])):
            x, method = next(iter(by_monster[m["id"]])), "capture"
        if x is not None:
            sures.append((mid, m_name, rub, meth, ou, m["id"], m["name"], aid, x, method))
            continue
        name_jp = str((jp.get(str(m.get("unit_id", ""))) or {}).get("name", ""))
        if not name_jp or not (aid >= 900000000 or aid < 1000):
            continue
        cands = [(i, ctx) for c, l in cores.items() if c in name_jp for i, ctx in l]
        good_ones = [i for i, ctx in cands if ctx == rub] or [i for i, ctx in cands if ctx is None]
        if cands:
            uncertain.append((mid, m_name, rub, meth, ou, m["id"], m["name"], aid, name_jp,
                                ",".join(str(i) for i in sorted(good_ones or [i for i, _ in cands])[:12]),
                                "name" + (" and category" if any(ctx == rub for _, ctx in cands) else "")))

    # Comparison of the sure pairs, AI by AI.
    pairs = sorted({(s[7], s[8]) for s in sures})
    comparison, examples, to_serve = {}, {}, {}
    for aid, x in pairs:
        kinds, detail = gaps(archive[aid]["actions"], table[x])
        comparison[(aid, x)] = "identical" if not detail else "different: " + ", ".join(kinds)
        for s in kinds:
            examples.setdefault(s, (aid, x))
        if detail:
            to_serve[aid] = x
    # An archive AI is replaced only if all the monsters that cite it have the same original AI.
    cite = collections.defaultdict(set)
    for mid, m_name, rub, meth, ou, m in lines:
        cite[m["ai_id"]].add(m["id"])
    # And only if each monster that cites it has the skills the table names (skill:N,
    # N at most the monster's number of skills).
    skills = collections.defaultdict(list)
    for mid, m_name, rub, meth, ou, m in lines:
        skills[m["ai_id"]].append(len(m.get("skills") or []))
    rejections = {}
    for aid in list(to_serve):
        x = to_serve[aid]
        needed = max([int(c["parameter"]) for act in table[x] for c in act["self_conditions"]
                      if c["type"] == "skill" and str(c["parameter"]).isdigit()] or [0])
        if len({s[8] for s in sures if s[7] == aid}) != 1:
            rejections[aid] = "several original AIs"
        elif needed > min(skills[aid] or [0]):
            rejections[aid] = "the table names skill %d, a monster that cites it has %d" % (needed, min(skills[aid]))
        if aid in rejections:
            del to_serve[aid]
    for aid, why in sorted(rejections.items()):
        print("not served: AI %d (%s): %s" % (aid, archive[aid]["name"], why))

    os.makedirs(a.out)
    with open(os.path.join(a.out, "AI-MATCHES.tsv"), "w", encoding="utf-8") as f:
        f.write("mission\tmission_name\tcategory\tarchive_method\tslot\tmonster\tmonster_name\t"
                "archive_ai\toriginal_ai\toriginal_ai_name\tmethod\tconfidence\tcomparison\tserved\n")
        for mid, m_name, rub, meth, ou, mon, name, aid, x, method in sures:
            f.write("%d\t%s\t%s\t%s\t%s\t%d\t%s\t%d\t%d\t%s\t%s\tsure\t%s\t%s\n" % (
                mid, m_name, rub, meth, ou, mon, name, aid, x, names[x], method, comparison[(aid, x)],
                "yes" if to_serve.get(aid) == x else "no"))
    with open(os.path.join(a.out, "AI-UNCERTAIN.tsv"), "w", encoding="utf-8") as f:
        f.write("mission\tmission_name\tcategory\tarchive_method\tslot\tmonster\tmonster_name\t"
                "archive_ai\tunit_japanese_name\tcandidate_ais\tmethod\n")
        for row in uncertain:
            f.write("\t".join(str(v) for v in row) + "\n")

    # The batch: the AIs of an existing batch at the top, kept as they are, then the replacements.
    env = json.load(open(a.with_, encoding="utf-8"))
    head = env["files"]["server/archive/ai.json"]["records"]
    taken = {r["id"] for r in head}
    replacements = []
    for aid, x in sorted(to_serve.items()):
        if aid in taken:
            continue
        replacements.append({"id": aid, "name": "%s (2017 origin: %d %s)" % (archive[aid]["name"], x, names[x]),
                              "actions": table[x]})
    file = {"format": 1, "file": "ai.json", "records": head + replacements}
    b = write_json(os.path.join(a.out, "server", "archive", "ai.json"), file)
    write_json(os.path.join(a.out, "batch-1-ai.json"), {
        "format": "bf-web-export", "version": 1, "exported_at": "2026-11-13T00:00:00Z", "server_commit": "",
        "domain": "missions", "files": {"server/archive/ai.json": file}, "records": {}})
    # Rollback: the starting batch's file, as it is.
    write_json(os.path.join(a.out, "rollback-batch-1-ai.json"), env)
    with open(os.path.join(a.out, "MANIFEST.tsv"), "w", encoding="utf-8") as f:
        f.write("ai\tname\tkind\toriginal ai (2017 table)\tactions\n")
        for r in head:
            f.write("%d\t%s\tkept_from_starting_batch\t\t%d\n" % (r["id"], r["name"], len(r["actions"])))
        for r in replacements:
            f.write("%d\t%s\treplaces_archive_record\t%d\t%d\n" % (
                r["id"], r["name"], to_serve[r["id"]], len(r["actions"])))

    # Figures.
    print("table: %d loadable AIs out of %d" % (len(table), len(source)))
    print("archive monsters: %d slots (waves, scripts, variants) in %d missions" % (
        len(lines), len({l[0] for l in lines})))
    print("sure: %d slots, %d missions, %d monsters, %d AI pairs" % (
        len(sures), len({s[0] for s in sures}), len({s[5] for s in sures}), len(pairs)))
    print("  by method: %s" % dict(collections.Counter(s[9] for s in sures)))
    print("  by category (slots / missions): %s" % {r: (n, len({s[0] for s in sures if s[2] == r}))
                                                       for r, n in collections.Counter(s[2] for s in sures).items()})
    print("  identical pairs: %d; different: %d" % (
        sum(1 for v in comparison.values() if v == "identical"),
        sum(1 for v in comparison.values() if v != "identical")))
    print("  kinds of differences: %s" % dict(collections.Counter(
        s for v in comparison.values() if v != "identical" for s in v.split(": ", 1)[1].split(", "))))
    for s, (aid, x) in sorted(examples.items()):
        print("    example \"%s\": archive AI %d / table AI %d (%s)" % (s, aid, x, names[x]))
    served = {aid for aid in to_serve if aid not in taken}
    print("served (record replaced): %d AIs; slots concerned %d, missions %d" % (
        len(served), sum(1 for s in sures if s[7] in served), len({s[0] for s in sures if s[7] in served})))
    print("  by category (missions): %s" % dict(collections.Counter(
        r for r, _ in {(s[2], s[0]) for s in sures if s[7] in served})))
    print("uncertain: %d slots, %d missions, %d monsters; by category (missions): %s" % (
        len(uncertain), len({i[0] for i in uncertain}), len({i[5] for i in uncertain}),
        dict(collections.Counter(r for r, _ in {(i[2], i[0]) for i in uncertain}))))
    print("batch: %d AIs (%d kept, %d replacements), %d bytes, sha256 %s" % (
        len(file["records"]), len(head), len(replacements), len(b), sha256(b)))
    boss = {(r["id"], s) for r in missions for s, st in enumerate(r["stages"]) if st.get("is_boss")}
    for r in replacements:
        multi = sorted({"%s:%s" % (c["type"], c["parameter"]) for act in r["actions"] for c in act["self_conditions"]
                        if isinstance(c["parameter"], str)})
        ex = sorted({(s[2], s[0], s[1], s[6]) for s in sures if s[7] == r["id"] and s[4].startswith("wave")
                     and (s[0], int(s[4].split()[1]) - 1) in boss})
        print("  served %d \"%s\": %d actions; several parameters: %s; boss: %s" % (
            r["id"], names[to_serve[r["id"]]], len(r["actions"]), " ".join(multi[:4]) or "none",
            "; ".join("%s %d %s (%s)" % e for e in ex[:6])))


if __name__ == "__main__":
    main()
