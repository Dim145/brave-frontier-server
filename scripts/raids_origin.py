#!/usr/bin/env python3
"""Original raids -> server/raids.json of the overlay (extension X8, docs/intended-deviations.md).

Reads the six raid quests and the raid boss drops published by the community (gists by
cheahjs, 2015-2016; docs/public-sources.md) and writes:

  <out>/server/raids.json             the quests (route enemy groups, boss parts) and the
                                      boss drops, in the format internal/forge/raids.go reads;
  <out>/server/archive/ai.json        the AIs of these battles (archive override, read at startup),
                                      preceded by those of --with (an already imported battle batch);
  <out>/batch-1-ai.json               import envelope of the admin: the AIs;
  <out>/batch-2-raids.json            envelope: server/raids.json;
  <out>/expected/<mission>.json       what starting a raid battle must return
                                      (scripts/raids_proof.py);
  <out>/MANIFEST.tsv, DROPS.tsv, REPORT.md.
Layers written before 2026-12-06 carry the old French names (lot-1-ia.json, lot-2-raids.json,
attendu/, BUTINS.tsv); the readers accept both.

The sources are untrusted data: they are read by json.load, nothing from them is executed.
Nothing is invented: what the capture does not carry is stated in the report, and a boss with a
part that does not convert is not written (the server then keeps its own numbers for it).

    python3 -I raids_origin.py --dumps /data/sources/bravefrontier_data --gists /data/sources/gists \\
        --archive /data/sources/bf-private-server-data/archive --mst /data/game/mst-json \\
        --sources-env /opt/sources.env --with <battle batch>/server/archive/ai.json \\
        --out /data/game/layers/raids-origin-YYYY-MM-DD
"""
import argparse
import collections
import json
import os
import sys
import urllib.parse

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))  # -I removes the script's directory
import fights_origin as C  # noqa: E402

# One line per quest. The rank continues that of fights_origin.CATALOG (1 to 28): it is used for
# the ids of new monsters (86RRRRNN). Add at the end, never renumber.
# The raid mission is found by the title of the capture in raid_mission_mst.
CATALOG = [
    (29, "5c8cca77636910b6e3b1", "gistfile1.js"),            # Dark Wings, Dark Work
    (30, "95827ec63a3f427f4c21", "gistfile1.js"),            # Draegar the Demi-God
    (31, "c1473de177174a6937b1", "gistfile1.js"),            # Echoing Howl
    (32, "7d37262828318ee69e50", "Electric Menace.json"),
    (33, "d505b04efef026a9906f", "War Demon's Trial.json"),
    (34, "d8683e73087e687f80c3", "Exodus.json"),
]
LOOT = ("183e07bf78b341def37e", "gl_raid_boss.json")
ELEMENTS = {"fire": 1, "water": 2, "earth": 3, "thunder": 4, "light": 5, "dark": 6}
BASE_RATE = 10000


def integer(v):
    return int(v) if str(v).isdigit() else 0


class Quest:
    """A raid quest: its bosses and their parts in the client's tables."""

    def __init__(self, R, line):
        self.id = int(line["j28VNcUW"])
        self.name = line["0iAIR2LP"].strip()
        self.boss = []          # [(boss, name, {part monster: body})], in table order
        for b in R["mission_boss"]:
            if b["j28VNcUW"] == line["j28VNcUW"]:
                bid = int(b["tA4T0GXB"])
                parts = {int(p["o49dYfpH"]): p["7Hf3DnVj"] == "1" for p in R["parts"] if p["tA4T0GXB"] == b["tA4T0GXB"]}
                name = next((x["K1sM9FtZ"] for x in R["boss"] if x["tA4T0GXB"] == b["tA4T0GXB"]), "?")
                self.boss.append((bid, name, parts))


def common(T, M, m, name):
    """What a capture monster carries, part or route enemy: numbers, skills, AI,
    resistances. Raises C.Rejection when a skill or the AI does not convert."""
    st = m["stats"]
    body = {"hp": int(st["hp"]), "atk": int(st["atk"]), "def": int(st["def"])}
    names, comps = [], []
    for s in m.get("skills") or []:
        i, route_ = C.resolve_skill(T, s, name, M.notes)
        if i is None:
            raise C.Rejection("skill \"%s\" of \"%s\": %s" % (s.get("name"), name, route_))
        M.count["skills matched by: " + route_] += 1
        if route_ != "name":
            M.verify.append("skills matched by " + route_)
        names.append(s.get("name"))
        comps.append({"skill_id": i, "show_name": True})
    ia = m.get("ai") or {}
    if not ia.get("actions"):
        raise C.Rejection("\"%s\" (AI %s) has no AI actions in the capture" % (name, m.get("ai id")))
    actions, rewritten = C.convert_ai(ia, names, M.notes)
    M.rewritten_ais += rewritten
    body["ai_id"] = M.registry.identifier(str(m.get("ai id", "")), str(ia.get("name", "")), actions)
    lo, _, hi = str(m.get("act counts", "1~1")).partition("~")
    body["act_min"], body["act_max"] = int(lo), int(hi or lo)
    if comps:
        body["skills"] = comps
    res = m.get("condition resists") or {}
    if any(int(res.get(k) or 0) for k, _ in C.ALTERATIONS):
        body["ailment_resists"] = {dst: min(100, int(res.get(src) or 0)) for src, dst in C.ALTERATIONS}
    for key, text in (("passive", "enemy passives not taken over (raw parameters missing from the capture)"),
                       ("item drop", "in-battle item drops not taken over (the server pays a raid only at MissionEnd)")):
        if m.get(key):
            M.count[text] += len(m[key])
    if integer(m.get("zel max drop")) or integer(m.get("karma max drop")):
        M.count["zel and karma dropped in battle not taken over (the server pays a raid only at MissionEnd)"] += 1
    return body


def part_of(T, Q, m):
    """The boss part that a capture monster is: (boss, monster, path) or None.
    1. the monster id of the capture; 2. the name the client's dictionary gives to
    the part; 3. the name it gives to an id next to the part (same hundred)."""
    all_ = {pid: bid for bid, _, parts in Q.boss for pid in parts}
    mid = integer(m.get("monster id"))
    if mid in all_:
        return all_[mid], mid, "id of the capture"
    name = m["_name"]
    same = [pid for pid in all_ if T.monster_name.get(pid) == name]
    if len(same) == 1:
        return all_[same[0]], same[0], "name in the client dictionary"
    if not same:
        neighbours = [pid for pid in all_ if T.monster_name.get(pid) is None and any(
            T.monster_name.get(v) == name for v in range(pid // 100 * 100, pid // 100 * 100 + 100))]
        if len(neighbours) == 1:
            return all_[neighbours[0]], neighbours[0], "name of a neighbouring id in the client dictionary"
    return None


def convert_quest(T, R, rank, path, body, title, registry):
    """(raids.json quest, expected, report Mission); raises C.Rejection if nothing is usable."""
    lines = [r for r in R["missions"] if r["0iAIR2LP"].strip() == title]
    if len(lines) != 1:
        raise C.Rejection("%d raid missions named \"%s\" in raid_mission_mst" % (len(lines), title))
    Q = Quest(R, lines[0])
    M = C.Mission(T, rank, Q.id, path, registry)
    M.quest = Q
    monsters = body.get("monsters") or []
    if not monsters:
        raise C.Rejection("the capture has no monster list")
    capture_rank = {id(m): i for i, m in enumerate(monsters)}   # the rank of each monster in the capture

    # Boss parts, and route groups. A group is a run of adjacent monsters with the same group
    # name: two captures (Dark Wings, Dark Work; Exodus) lost their Japanese characters
    # ("?????????1"), and two different groups carry the same name there. A name that comes back later
    # therefore opens another group, numbered ("… #2").
    by_boss = collections.defaultdict(dict)     # boss -> {part monster: (capture monster, path)}
    route = []                                   # [(group name, [capture monsters])]
    seen_names, last = collections.Counter(), None
    for m in monsters:
        p = part_of(T, Q, m)
        if p is not None:
            bid, pid, route_ = p
            if pid in by_boss[bid]:
                raise C.Rejection("two capture monsters match part %d" % pid)
            by_boss[bid][pid] = (m, route_)
            last = None
        elif integer(m.get("unit id")) == 0:
            M.note("\"%s\" (no unit, group \"%s\") matches no boss part of the mission: "
                   "not taken over" % (m["_name"], m.get("group name")))
            last = None
        else:
            g_name = str(m.get("group name", ""))
            if g_name != last:
                seen_names[g_name] += 1
                if seen_names[g_name] > 1:
                    M.count["route groups with the same name in the capture, split (\"… #2\")"] += 1
                route.append((g_name[:58] + (" #%d" % seen_names[g_name] if seen_names[g_name] > 1 else ""), []))
                last = g_name
            route[-1][1].append(m)

    out_path = {"mission_id": Q.id, "name": Q.name}
    expected = {"mission": Q.id, "name": Q.name, "route": [], "boss": []}
    M.written_bosses, M.rejected_bosses = [], []
    bosses = []
    for bid, b_name, parts in Q.boss:
        try:
            seen = by_boss.get(bid, {})
            if set(seen) != set(parts):
                raise C.Rejection("the capture describes %d of its %d parts" % (len(seen), len(parts)))
            written_list, att = [], []
            for pid in sorted(parts):
                m, route_ = seen[pid]
                name = T.monster_name.get(pid) or m["_name"]
                if m.get("element") not in ELEMENTS:
                    raise C.Rejection("unknown element \"%s\" for part %d" % (m.get("element"), pid))
                c = common(T, M, m, name)
                p = {"id": pid, "name": name, "element": ELEMENTS[m["element"]]}
                p.update(c)
                written_list.append(p)
                M.count["boss parts matched by: " + route_] += 1
                if route_.startswith("name of a neighbouring id"):
                    M.verify.append("parts matched by the name of a neighbouring id")
                att.append({"id": pid, "name": name, "body": parts[pid], "capture": m["_name"],
                            "rank": capture_rank[id(m)], "hp": c["hp"],
                            "atk": c["atk"], "def": c["def"], "element": p["element"], "ai": c["ai_id"],
                            "ai_lines": len(m["ai"]["actions"]), "actions": [c["act_min"], c["act_max"]],
                            "skills": [s["skill_id"] for s in c.get("skills") or []],
                            "resistances": c.get("ailment_resists")})
        except C.Rejection as e:
            M.rejected_bosses.append((bid, b_name, str(e)))
            continue
        bosses.append({"boss_id": bid, "parts": written_list})
        expected["boss"].append({"boss": bid, "name": b_name, "parts": att})
        M.written_bosses.append((bid, b_name, len(written_list)))

    # Route enemies, group by group. The capture carries neither the position of the enemies nor the
    # point of the map where each group is met.
    groups = []
    M.rejected_groups = []
    for g_name, ms in route:
        try:
            if not 1 <= len(ms) <= C.MAX_ENEMIES:
                raise C.Rejection("%d enemies (1 to %d)" % (len(ms), C.MAX_ENEMIES))
            pos = C.LAYOUTS[len(ms)]
            written_items, att, seen = [], [], set()
            for i, m in enumerate(ms):
                unit = integer(m.get("unit id"))
                if unit not in T.units_archive:
                    raise C.Rejection("\"%s\": unit %d is not in unit.json" % (m["_name"], unit))
                c = common(T, M, m, m["_name"])
                ident = M.identifier(m, dict(c, name=m["_name"], unit_id=unit))
                if ident in seen:
                    raise C.Rejection("two enemies of the group get id %d" % ident)
                seen.add(ident)
                name = T.monster_name.get(ident) or m["_name"]
                e = {"id": ident, "name": name, "unit_id": unit, "position": pos[i]}
                e.update(c)
                written_items.append(e)
                att.append({"id": ident, "name": name, "capture": m["_name"], "rank": capture_rank[id(m)],
                            "unit": unit, "hp": c["hp"], "atk": c["atk"],
                            "def": c["def"], "ai": c["ai_id"], "ai_lines": len(m["ai"]["actions"]),
                            "actions": [c["act_min"], c["act_max"]],
                            "skills": [s["skill_id"] for s in c.get("skills") or []]})
        except C.Rejection as e:
            M.rejected_groups.append((g_name, str(e)))
            continue
        groups.append({"name": g_name[:64], "monsters": written_items})
        expected["route"].append({"name": g_name[:64], "monsters": att})
    if groups:
        out_path["route"] = groups
    if bosses:
        out_path["bosses"] = bosses
    if not groups and not bosses:
        raise C.Rejection("neither a route group nor a boss converts: " + "; ".join(
            [r for _, _, r in M.rejected_bosses] + [r for _, r in M.rejected_groups])[:400])
    M.groups = len(groups)
    return out_path, expected, M


def convert_loot(R, doc, T):
    """The boss drops: ("drops" list of raids.json, DROPS.tsv lines, notes)."""
    known_bosses = {int(x["tA4T0GXB"]): x["K1sM9FtZ"] for x in R["boss"]}
    parts = collections.defaultdict(set)
    for p in R["parts"]:
        parts[int(p["tA4T0GXB"])].add(int(p["o49dYfpH"]))
    items = {int(i) for ids in T.items.values() for i in ids if str(i).isdigit()}
    drops, tsv, notes = [], [], collections.Counter()
    for key in sorted(doc, key=lambda k: int(k) if k.isdigit() else 0):
        v = doc[key]
        if not key.isdigit() or int(key) not in known_bosses:
            notes["bosses missing from raid_boss_mst, not taken over"] += 1
            continue
        bid = int(key)
        written_list = []
        for p in v.get("parts") or []:
            pid = integer(p.get("part id"))
            if pid not in parts[bid]:
                notes["parts missing from raid_boss_parts_mst, not taken over"] += 1
                continue
            guaranteed, drawn = [], []
            for r in p.get("guaranteed reward") or []:
                oid, n = integer(r.get("id")), int(r.get("count") or 0)
                good = oid in items and 1 <= n <= 99
                tsv.append((bid, v.get("name"), pid, "guaranteed", oid, r.get("name"), "", n, "", "taken" if good else "not_taken"))
                if good:
                    guaranteed.append({"item_id": oid, "count": n})
                else:
                    notes["guaranteed drops not taken over (item missing from item_mst or quantity outside 1 to 99)"] += 1
            for r in p.get("random reward") or []:
                f = str(r.get("params", "")).split(":")
                oid = integer(r.get("id"))
                # "rate:4:item:0:0:N": the rate is read out of 10,000, 4 is the "item" type; the
                # last field (1, or 16 to 35) is not understood: it is not taken as a quantity.
                good = (len(f) == 6 and all(x.isdigit() for x in f) and f[1] == "4" and int(f[2]) == oid
                       and f[3] == "0" and f[4] == "0" and 1 <= int(f[0]) <= BASE_RATE and oid in items)
                tsv.append((bid, v.get("name"), pid, "random", oid, r.get("name"), f[0] if f else "", 1,
                            r.get("params"), "taken" if good else "not_taken"))
                if good:
                    drawn.append({"item_id": oid, "rate": int(f[0]), "count": 1})
                    if f[5] != "1":
                        notes["random drops whose last field is not 1 (not understood, quantity 1 served)"] += 1
                else:
                    notes["random drops not taken over (unexpected form, rate outside 1 to 10,000 or item missing from item_mst)"] += 1
            if guaranteed or drawn:
                e = {"monster_id": pid}
                if guaranteed:
                    e["guaranteed"] = guaranteed
                if drawn:
                    e["random"] = drawn
                written_list.append(e)
            else:
                notes["parts with no drop taken over"] += 1
        if written_list:
            drops.append({"boss_id": bid, "parts": written_list})
        else:
            notes["bosses with no drop taken over"] += 1
    return drops, tsv, notes


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--dumps", required=True, help="clone of cheahjs/bravefrontier_data (dictionary, skills)")
    ap.add_argument("--gists", required=True, help="directory of the cloned gists (one subdirectory per gist)")
    ap.add_argument("--archive", required=True, help="server archive (mission.json, ai.json, unit.json)")
    ap.add_argument("--mst", required=True, help="decoded MST tables")
    ap.add_argument("--sources-env", required=True, help="scripts/sources.env (pinned commits)")
    ap.add_argument("--with", dest="with_", default="", help="ai.json override already imported (battles batch), kept first")
    ap.add_argument("--out", required=True, help="new directory of the batch")
    ap.add_argument("--commit", default="", help="server commit, for the envelope")
    ap.add_argument("--replace", action="store_true", help="rewrite a batch already written by this script (same "
                    "files); without it, the output directory must be new")
    a = ap.parse_args()
    if os.path.exists(a.out) and os.listdir(a.out) and not a.replace:
        sys.exit("the output directory exists and is not empty: choose a new one (or --replace)")
    env = C.read_env(a.sources_env)
    gists = dict(l.split(":") for l in env["GISTS_CHEAHJS"].split())
    T = C.Tables(a)
    R = {"missions": C.table(a.mst, "raid_mission_mst.json"), "mission_boss": C.table(a.mst, "raid_mission_boss_mst.json"),
         "boss": C.table(a.mst, "raid_boss_mst.json"), "parts": C.table(a.mst, "raid_boss_parts_mst.json")}
    registry = C.AIRegistry()

    def source(gist, file):
        path = os.path.join(a.gists, gist, file)
        raw = open(path, "rb").read()
        address = "https://gist.githubusercontent.com/cheahjs/%s/raw/%s/%s" % (gist, gists[gist], urllib.parse.quote(file))
        return path, raw, address, os.path.relpath(path, os.path.dirname(a.gists.rstrip("/")))

    sheets, quests = [], []
    for rank, gist, file in CATALOG:
        path, raw, address, rel = source(gist, file)
        sheet = {"rank": rank, "source": rel, "address": address, "sha_source": C.sha256(raw)}
        try:
            doc = json.loads(raw.decode("utf-8"))
            title, body = next(iter(doc.items()))
            sheet["title"] = title
            q, expected, M = convert_quest(T, R, rank, path, body, title, registry)
        except C.Rejection as e:
            sheet.update(state="not_converted", reason=str(e))
            sheets.append(sheet)
            continue
        except (ValueError, KeyError, StopIteration, TypeError, AttributeError) as e:
            sheet.update(state="not_converted", reason="unreadable source: %s %s" % (type(e).__name__, e))
            sheets.append(sheet)
            continue
        expected.update(source=address, capture=rel)
        sheet.update(state="converted", q=q, M=M, expected=expected)
        sheets.append(sheet)
        quests.append(q)
        C.write_json(os.path.join(a.out, "expected", "%d.json" % q["mission_id"]), expected)

    # Drops.
    path, raw, address_b, rel_b = source(*LOOT)
    drops, tsv, loot_notes = convert_loot(R, json.loads(raw.decode("utf-8")), T)
    loot_sha = C.sha256(raw)

    raids = {"format": 1}
    if quests:
        raids["quests"] = quests
    if drops:
        raids["drops"] = drops
    b_raids = C.write_json(os.path.join(a.out, "server", "raids.json"), raids)

    # AIs: those cited by the written monsters, after those of --with (same overlay file).
    cited = set()
    for q in quests:
        for g in q.get("route") or []:
            cited.update(m["ai_id"] for m in g["monsters"])
        for b in q.get("bosses") or []:
            cited.update(m["ai_id"] for m in b["parts"])
    ia = []
    if a.with_:
        ia = list(json.load(open(a.with_, encoding="utf-8")).get("records") or [])
    already = {r["id"] for r in ia}
    new = [registry.by_id[i] for i in sorted(cited) if i in registry.by_id and i not in already]
    ai_file = {"format": 1, "file": "ai.json", "records": ia + new}
    b_ia = C.write_json(os.path.join(a.out, "server", "archive", "ai.json"), ai_file)

    def envelope(name, domain, files):
        C.write_json(os.path.join(a.out, name), {
            "format": "bf-web-export", "version": 1, "exported_at": "2026-11-12T00:00:00Z",
            "server_commit": a.commit, "domain": domain, "files": files, "records": {}})
    envelope("batch-1-ai.json", "missions", {"server/archive/ai.json": ai_file})
    envelope("batch-2-raids.json", "challenges", {"server/raids.json": raids})

    with open(os.path.join(a.out, "DROPS.tsv"), "w", encoding="utf-8") as f:
        f.write("boss\tname\tpart\tkind\titem\titem_name_source\trate_per_10000\tquantity_served\t"
                "source_params\toutcome\n")
        for l in tsv:
            f.write("\t".join("" if x is None else str(x) for x in l) + "\n")

    with open(os.path.join(a.out, "MANIFEST.tsv"), "w", encoding="utf-8") as f:
        f.write("quest_or_boss\tname\tstate\tfile\tsha256\tsource\tsource_address\tsource_sha256\t"
                "route_groups\tbosses_written\trewritten_ais\tnotes\n")
        for x in sheets:
            if x["state"] != "converted":
                f.write("\t".join(str(v) for v in ("?", x.get("title", ""), x["state"], "", "", x["source"], x["address"],
                                                    x["sha_source"], "", "", "", x["reason"])) + "\n")
                continue
            M, q = x["M"], x["q"]
            rem = sorted(set(M.verify))
            rem += ["boss %d %s not written: %s" % b for b in M.rejected_bosses]
            rem += ["group '%s' not written: %s" % g for g in M.rejected_groups]
            f.write("\t".join(str(v) for v in (
                "quest %d" % q["mission_id"], q["name"], x["state"], "server/raids.json", C.sha256(b_raids), x["source"],
                x["address"], x["sha_source"], M.groups, " ".join(str(b[0]) for b in M.written_bosses) or "-",
                M.rewritten_ais, "; ".join(rem))) + "\n")
        for d in drops:
            name = next((x["K1sM9FtZ"] for x in R["boss"] if int(x["tA4T0GXB"]) == d["boss_id"]), "")
            f.write("\t".join(str(v) for v in (
                "boss %d" % d["boss_id"], name, "drops_converted", "server/raids.json", C.sha256(b_raids), rel_b, address_b,
                loot_sha, "", "", "", "%d part(s), %d guaranteed, %d random" % (
                    len(d["parts"]), sum(len(p.get("guaranteed") or []) for p in d["parts"]),
                    sum(len(p.get("random") or []) for p in d["parts"])))) + "\n")
        f.write("\t".join(["ai.json", "raid AIs", "converted", "server/archive/ai.json", C.sha256(b_ia), "", "", "",
                           "", "", "", "%d raid AIs, after %d AIs from --with" % (len(new), len(ia))]) + "\n")

    with open(os.path.join(a.out, "REPORT.md"), "w", encoding="utf-8") as f:
        f.write("# Original raids converted (scripts/raids_origin.py)\n\n")
        facts = [x for x in sheets if x["state"] == "converted"]
        f.write("%d quests converted out of %d; %d bosses written, %d route groups; drops of %d bosses; %d AIs written "
                "(after %d AIs from --with).\n\n" % (
                    len(facts), len(sheets), sum(len(x["M"].written_bosses) for x in facts),
                    sum(x["M"].groups for x in facts), len(drops), len(new), len(ia)))
        f.write("What the captures do not carry, for all quests:\n\n"
                "- **the map point of each route group**: the capture names the groups, "
                "`raid_battle_group_mst` numbers them, nothing links the two. A route battle draws one of the groups "
                "of the quest, whatever the point;\n"
                "- **the position of route enemies**: the archive's layouts by number of enemies "
                "(those of `fights_origin.py`); boss parts are placed by the server;\n"
                "- **the wait, the action rate**: 5 and 100, the values of the archive's captured monsters;\n"
                "- **enemy passives** (decoded form only), **items, zel and karma dropped in "
                "battle**: not taken over;\n"
                "- **the last three arguments of an AI command**: values of the archive's 'captured' AIs.\n\n")
        for x in sheets:
            if x["state"] != "converted":
                f.write("## %s\n\n- source: `%s` (%s)\n- **not converted**: %s\n\n" % (
                    x.get("title", x["source"]), x["source"], x["address"], x["reason"]))
                continue
            M, q = x["M"], x["q"]
            f.write("## %d %s\n\n- source: `%s` (%s)\n" % (q["mission_id"], q["name"], x["source"], x["address"]))
            f.write("- route groups written: %d; bosses written: %s\n" % (
                M.groups, ", ".join("%d %s (%d parts)" % b for b in M.written_bosses) or "none"))
            for b in M.rejected_bosses:
                f.write("- **boss %d %s not written** (the server keeps its numbers): %s\n" % b)
            for g in M.rejected_groups:
                f.write("- **route group '%s' not written**: %s\n" % g)
            for k, v in sorted(M.count.items()):
                f.write("- %s: %d\n" % (k, v))
            if M.rewritten_ais:
                f.write("- AI conditions with several parameters, carried as a group condition on the monster "
                        "itself: %d (to check in game, like batch 3 of the battles)\n" % M.rewritten_ais)
            for n in M.notes:
                f.write("- %s\n" % n)
            f.write("\n")
        f.write("## Boss drops\n\n- source: `%s` (%s)\n- bosses written: %d; parts: %d; guaranteed drops: %d; "
                "random drops: %d\n" % (rel_b, address_b, len(drops), sum(len(d["parts"]) for d in drops),
                                          sum(len(p.get("guaranteed") or []) for d in drops for p in d["parts"]),
                                          sum(len(p.get("random") or []) for d in drops for p in d["parts"])))
        f.write("- a random drop is written `rate:4:item:0:0:N`: the rate reads out of 10,000 (the sum of a part "
                "often exceeds 10,000: these are independent draws, not a weighted draw); **the last field "
                "N (1, or 16 to 35) is not understood** and is not taken as a quantity: each random drop gives 1 "
                "item. The detail is in `DROPS.tsv`.\n"
                "- the source says neither when nor to whom the drop was given: the server pays it to each member who "
                "cashes in a won run, for each destroyed part.\n")
        for k, v in sorted(loot_notes.items()):
            f.write("- %s: %d\n" % (k, v))

    facts = [x for x in sheets if x["state"] == "converted"]
    print("quests converted: %d out of %d; bosses written: %d; route groups: %d; drops: %d bosses; AIs: %d (+%d from --with)" % (
        len(facts), len(sheets), sum(len(x["M"].written_bosses) for x in facts), sum(x["M"].groups for x in facts),
        len(drops), len(new), len(ia)))
    for x in sheets:
        if x["state"] != "converted":
            print("  not converted: %s: %s" % (x.get("title", x["source"]), x["reason"]))
            continue
        for b in x["M"].rejected_bosses:
            print("  %s: boss %d %s not written: %s" % ((x["q"]["name"],) + b))
        for g in x["M"].rejected_groups:
            print("  %s: group '%s' not written: %s" % ((x["q"]["name"],) + g))
    for k, v in sorted(loot_notes.items()):
        print("  drops: %s: %d" % (k, v))


if __name__ == "__main__":
    main()
