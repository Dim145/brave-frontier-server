#!/usr/bin/env python3
"""Original battles -> handmade battles of the overlay (docs/public-sources.md).

Reads original MissionStart responses, as the community published them in a readable form
(2014 dumps of cheahjs/bravefrontier_data, 2015-2016 gists of cheahjs), and writes:

  <out>/server/missions/<id>.json      one MissionRecord per mission (docs/web/missions.md);
  <out>/server/archive/ai.json         the AIs of these battles (archive override, read at startup);
  <out>/batch-1-ai.json                import envelope of the admin: the AIs;
  <out>/batch-2-fights.json            envelope: the battles taken as they are;
  <out>/batch-3-fights-to-check.json   envelope: the battles of which a part is matched;
  <out>/outside-batch/…                conversions that contradict mission_mst (never in a batch);
  <out>/expected/<id>.json             what MissionStart must return (scripts/fights_proof.py);
  <out>/MANIFEST.tsv, REPORT.md.
Layers written before 2026-12-06 carry the old French names of these files (lot-1-ia.json,
lot-2-combats.json, lot-3-combats-a-verifier.json, hors-lot/, attendu/); the readers accept both.

The sources are untrusted data: they are read by json.load, nothing from them is executed.
Nothing is invented: what the capture does not carry is taken from the archive (enemy positions,
wait, visuals of a boss) or left out, and the report says so mission by mission.

    python3 -I fights_origin.py --dumps /data/sources/bravefrontier_data --gists /data/sources/gists \\
        --archive /data/sources/bf-private-server-data/archive --mst /data/game/mst-json \\
        --sources-env /repo/scripts/sources.env --out /data/game/layers/fights-origin-YYYY-MM-DD
"""
import argparse
import collections
import glob
import hashlib
import json
import os
import re
import sys
import urllib.parse

# ---------------------------------------------------------------------------------------------
# The catalogue: one line per mission. The rank number is stable: it is used for the ids
# of new monsters (86RRRRNN). Add at the end, never renumber.
#   (rank, mission, kind, source…)   mission: the id, or the exact name in mission_mst.
CATALOG = [
    (1, 565, "dump", "The Mad God Descends"),
    (2, 666, "dump", "The Open Seal"),
    (3, 776, "dump", "The Corpse Producing Machine"),
    (4, 2000000, "dump", "Trial No. 001"),
    (5, 2000001, "dump", "Trial No. 002"),
    (6, 8320001, "dump", "Unholy Tower Floor 191-200"),
    (7, 100300, "dump", "Ruins of Fire Lv. 3"),
    (8, 100301, "dump", "Ruins of Water Lv. 3"),
    (9, 100302, "dump", "Ruins of Earth Lv. 3"),
    (10, 100303, "dump", "Ruins of Thunder Lv. 3"),
    (11, 100311, "dump", "Ruins of Dark"),
    (12, 2000014, "gist", "28ace363aa7ec8f05432", "虹の女神.json"),
    (13, 2000013, "gist", "935377c50d01222dc67e", "超えるべき壁.json"),
    (14, 2000011, "gist", "f66c55bc67b8b5e860c5", "Trial008.json"),
    (15, 8360041, "gist", "b8c6ebc1dfa6d2b29944", "gistfile1.js"),
    (16, 100660, "gist", "4658cc0b5d36c3ce8da9", "Elgif Lvl 3.json"),
    (17, 100661, "gist", "4658cc0b5d36c3ce8da9", "Elgif Lvl 5.json"),
    (18, 100662, "gist", "4658cc0b5d36c3ce8da9", "Elgif Lvl 7.json"),
    (19, 100665, "gist", "2826cc5c30adcc7e94bf", "超克の石版守Lv.10.json"),
    (20, 150301, "gist", "a2373a3983abb5e13707", "Five Color Light (Level 2).js"),
    (21, 150302, "gist", "a2373a3983abb5e13707", "Outcome of Battle (Level 3).js"),
    (22, 3000180, "gist", "83451794acbd95bbeb9f", "Bound to Fire_2016-03-22-09-32-44.json"),
    (23, 3000181, "gist", "83451794acbd95bbeb9f", "Bound to Fire - End_2016-03-22-09-33-19.json"),
    (24, 3000230, "gist", "d5dee4cfe162e8435364", "Bound to Darkness_2016-03-22-09-33-22.json"),
    (25, 3000231, "gist", "d5dee4cfe162e8435364", "Bound to Darkness - End_2016-03-22-09-33-24.json"),
    (26, "Uncharted Frontier - Terminus 23", "gist", "bf8528c68df1cd54931f", "Uncharted Frontier - Terminus 23.json"),
    (27, "Uncharted Frontier - Terminus 24", "gist", "453445ae00c492179a70",
     "Uncharted Frontier - Terminus 24_1450869462.json"),
    (28, "Uncharted Frontier - Terminus 25", "gist", "4a9d25fb4c4bb0e99b9ededd5b89ef13",
     "Uncharted Frontier - Terminus 25_2016-04-16-18-27-44.json"),
]

# Archive layouts by the number of enemies in a wave (the 192 "captured" missions
# of mission.json use no others): the published captures do not carry the positions.
LAYOUTS = {
    1: ["180:302"],
    2: ["180:302", "120:248"],
    3: ["180:302", "120:248", "96:352"],
    4: ["160:240", "215:300", "160:360", "105:300"],
    5: ["160:225", "250:277", "216:361", "104:361", "70:277"],
    6: ["160:222", "245:258", "245:342", "160:378", "75:342", "75:258"],
}
WAIT = 5                  # "wait": 5 on the 4,732 monsters of the archive's captured missions
AI_BASE = 860_000_000        # AI ids of this batch: 86xxxxxxx, free in the archive
MONSTER_BASE = 86_000_000    # ids of new monsters: 86RRRRNN, free in the archive and the client
CAPTURE_TYPES = {"lord": 1, "anima": 2, "breaker": 3, "guardian": 4, "random": 5, "oracle": 6}
ALTERATIONS = [("poison%", "poison"), ("weaken%", "weak"), ("sick%", "sick"),
               ("injury%", "injury"), ("curse%", "curse"), ("paralysis%", "paralysis")]
MAX_WAVES, MAX_ENEMIES, MAX_ACTIONS = 30, 6, 64
MAX_DRAWS, MAX_LOOT = 30, 1_000_000   # kMaxDropCount, kMaxDropSize of internal/archive/mission_overlay.go
INTEGER = re.compile(r"^\d+$")


def sha256(b):
    return hashlib.sha256(b).hexdigest()


def table(mst, name):
    """A decoded MST table: {"<key>": [rows]}."""
    d = json.load(open(os.path.join(mst, name), encoding="utf-8"))
    return next(iter(d.values())) if isinstance(d, dict) else d


class Tables:
    def __init__(self, a):
        self.missions = {int(r["j28VNcUW"]): r for r in table(a.mst, "mission_mst.json") if r["j28VNcUW"].isdigit()}
        self.mission_by_name = collections.defaultdict(list)
        for i, r in self.missions.items():
            self.mission_by_name[r["0iAIR2LP"]].append(i)
        self.comp = {r["nj9Lw7mV"]: r for r in table(a.mst, "skill_mst.json")}
        self.skills_by_name = collections.defaultdict(list)
        for i, r in self.comp.items():
            self.skills_by_name[r["0nxpBDz2"].strip()].append(i)
        self.skill_levels = {r["nj9Lw7mV"]: r["Kn51uR4Y"] for r in table(a.mst, "skill_level_mst.json")}
        self.items = collections.defaultdict(list)
        for r in table(a.mst, "item_mst.json"):
            self.items[r["c7Z6xDB2"]].append(r["kixHbe54"])
        self.units_mst = {int(r["pn16CNah"]): r["utP1c0CD"] for r in table(a.mst, "unit_mst.json")}
        self.unit_by_name = collections.defaultdict(list)
        for i, n in self.units_mst.items():
            self.unit_by_name[n].append(i)
        arch = a.archive
        self.archive = {r["id"]: r for r in json.load(open(os.path.join(arch, "mission.json"), encoding="utf-8"))}
        self.ia_archive = {r["id"]: r for r in json.load(open(os.path.join(arch, "ai.json"), encoding="utf-8"))}
        self.units_archive = {u["id"] for u in json.load(open(os.path.join(arch, "unit.json"), encoding="utf-8"))}
        self.mimic = json.load(open(os.path.join(arch, "mimic.json"), encoding="utf-8"))
        self.sheets = {}
        self.comp_archive = collections.defaultdict(set)   # monster name -> skills the archive gives it
        self.templates = collections.defaultdict(list)       # monster name -> [(mission, archive monster)]
        for r in self.archive.values():
            for m in monsters_of(r):
                name = m["name"].strip().lower()
                self.templates[name].append((r["id"], m))
                for x in m.get("skills") or []:
                    self.comp_archive[name].add(x["skill_id"])
        # The client's dictionary: MST_MONSTERS_<id>_NAME -> English name.
        self.monster_name, self.monsters_by_name = {}, collections.defaultdict(list)
        dictionary = json.load(open(os.path.join(a.dumps, "dictionary.json"), encoding="utf-8"))
        for k, v in dictionary.items():
            m = re.match(r"^MST_MONSTERS_(\d+)_NAME$", k)
            if m:
                en = v.get("en") if isinstance(v, dict) else v
                if isinstance(en, str):
                    self.monster_name[int(m.group(1))] = en
                    self.monsters_by_name[en].append(int(m.group(1)))
        for ids in self.monsters_by_name.values():
            ids.sort()
        # Skills decoded by the repository (same decoder as the captures): to match by their effects.
        self.bbs = {}
        for i in range(10):
            self.bbs.update(json.load(open(os.path.join(a.dumps, "bbs_%d.json" % i), encoding="utf-8")))
        self.bbs_jp = collections.defaultdict(list)
        p = os.path.join(a.dumps, "jp", "bbs.json")
        if os.path.exists(p):
            for i, v in json.load(open(p, encoding="utf-8")).items():
                self.bbs_jp[v.get("name")].append(i)


def monsters_of(rec):
    for s in rec["stages"]:
        yield from s["battle_monsters"]
    yield from rec.get("script_monsters") or []
    for c in rec.get("mimic_chests") or []:
        yield c["monster"]
    yield from (rec.get("random_mimics") or {}).get("monsters") or []


# ---------------------------------------------------------------------------------------------
# Skills

NON_VALUES = {"proc id", "unknown proc id", "passive id", "effect delay time(ms)/frame", "target area",
                "target type"}


def numbers(text):
    out = []
    for x in re.split(r"[,@]", text):
        try:
            out.append(round(float(x), 3))
        except ValueError:
            pass
    return out


def effect_numbers(effects):
    """The numeric values of a capture's effects (decoded or raw)."""
    out = []
    for e in effects:
        for k, v in e.items():
            if k in NON_VALUES or isinstance(v, bool):
                continue
            if isinstance(v, (int, float)):
                out.append(round(float(v), 3))
            elif isinstance(v, str):
                out += numbers(v)
    return collections.Counter(out)


def included_effects(capture, effects_table):
    """Each effect of the capture is found, key by key, in the table's effect of the same rank."""
    if len(capture) != len(effects_table):
        return False
    for c, t in zip(capture, effects_table):
        for k, v in c.items():
            if k.startswith("unknown") or k == "effect delay time(ms)/frame":
                continue
            if t.get(k) != v:
                return False
    return True


def resolve_skill(T, s, monster, notes):
    """The skill_mst id of a skill from the capture. (id, path) or (None, reason).

    The capture gives the name, the decoded (or raw) effects and the hits, never the id.
    Several rows of skill_mst often carry the same name: they are told apart by the number
    of effects, the hits, then the effect values found in the raw parameters of level 1.
    """
    name = (s.get("name") or "").strip()
    effects = (s.get("levels") or {}).get("effects") or []
    hits, dist = s.get("hits"), s.get("hit dmg% distribution")
    procs = [e.get("proc id") or e.get("unknown proc id") for e in effects]
    needed = effect_numbers(effects)

    def sheet(i):
        if i not in T.sheets:
            r = T.comp[i]
            level = T.skill_levels.get(i, "").split("|")[0]
            by = level.split(":", 2)[2] if level.count(":") >= 2 else ""
            f = [x for x in r.get("6Aou5M9r", "").split("@")[0].split(",") if x]
            try:
                d = [int(x.split(":")[1]) for x in f]
            except (IndexError, ValueError):
                d = None
            T.sheets[i] = (r.get("hjAy9St3", "").split("@"), len(f), d, collections.Counter(numbers(by)),
                           (r["0nxpBDz2"], r.get("6Aou5M9r", ""), by, r.get("hjAy9St3", "")))
        return T.sheets[i]

    def by_procs(i):
        p = sheet(i)[0]
        return p == procs if all(procs) and procs else len(p) == max(1, len(effects))

    def by_hits(i):
        _, n, d, _, _ = sheet(i)
        return hits is None or (n == hits and (dist is None or d is None or d == dist))

    def by_values(i):
        return not (needed - sheet(i)[3])

    def by_effects(i):
        b = T.bbs.get(i)
        return bool(b) and any(included_effects(effects, lv.get("effects") or []) for lv in b.get("levels") or [])

    def by_archive(i):
        return int(i) in T.comp_archive.get(monster.strip().lower(), ())

    route = "name"
    cands = list(T.skills_by_name.get(name, []))
    if not cands:
        cands = [i for i in T.bbs_jp.get(name, []) if i in T.comp]
        route = "Japanese name"
    if cands:
        for filter_ in (by_procs, by_hits, by_values, by_effects, by_archive):
            kept = [i for i in cands if filter_(i)]
            if kept:
                cands = kept
    else:
        # No name in common (capture from the Japanese server): only the effects, the hits and the values.
        if not effects or not needed:
            return None, "no name in common with skill_mst and no numeric effect to recognise it"
        cands = [i for i in T.comp if by_procs(i) and by_hits(i) and by_values(i)]
        kept = [i for i in cands if by_effects(i)]
        cands = kept or cands
        route = "effects"
        if not cands:
            return None, "no name in common with skill_mst, and no row has these effects"
    cands.sort(key=int)
    classes = {sheet(i)[4] for i in cands}
    if len(classes) > 1:
        names = sorted({T.comp[i]["0nxpBDz2"] for i in cands})
        if route == "effects" and len(names) > 1:
            # Skills with different names have these effects: nothing says which one it is.
            return None, "no name in common with skill_mst, and %d rows with different names have these effects (%s…)" % (
                len(cands), ", ".join(names[:3]))
        notes.append("skill \"%s\" of \"%s\": %d rows of skill_mst remain possible (%s), the first one is "
                     "taken" % (name, monster, len(cands), ", ".join(cands[:4])))
        route += ", ambiguous"
    return int(cands[0]), route


# ---------------------------------------------------------------------------------------------
# AI

def convert_ai(ia, skills, notes, texts=False, max_actions=None):
    """The actions of a captured AI -> actions of an AiRecord. (actions, number of rewritten conditions)

    texts: format of extension X11 (docs/intended-deviations.md): a condition with several
    parameters ("1,2") stays a self condition, with its parameter written as text. Without it
    (batches already delivered), it is rewritten as a party condition targeting the monster itself.
    """
    actions, rewritten = [], 0
    for rank, a in enumerate(ia.get("actions") or [], 1):
        own, group = [], []
        for c in a.get("party conditions/set parameters") or []:
            group.append({"target_id": int(c.get("target type") or 0),
                           "target_parameter": str(c.get("target param", "")),
                           "type": str(c.get("type", "")), "parameters": str(c.get("parameters", ""))})
        for c in a.get("conditions/set parameters") or []:
            typ, by = c.get("type"), c.get("parameters")
            if typ == "set skill" or (typ == "skill" and not INTEGER.match(str(by))):
                # 2014: the skill name; 2015: {"id": rank starting at 0, "name"}.
                if isinstance(by, dict):
                    by = int(by["id"]) + 1 if str(by.get("id", "")).isdigit() else by.get("name")
                if not isinstance(by, int):
                    if by not in skills:
                        raise Rejection("the AI names the skill \"%s\", missing from the monster's skills" % by)
                    by = skills.index(by) + 1
                own.append({"type": "skill", "parameter": by})
            elif INTEGER.match(str(by)):
                own.append({"type": str(typ), "parameter": int(by)})
            elif texts and re.match(r"^\d+(,\d+)+$", str(by)):
                own.append({"type": str(typ), "parameter": str(by)})
            else:
                # SelfCondition.parameter is an integer: a condition with several parameters
                # ("1,2") cannot be written there. It is carried as a party condition targeting the
                # monster itself (target_id 1), whose parameter is a text.
                group.append({"target_id": 1, "target_parameter": "non", "type": str(typ), "parameters": str(by)})
                rewritten += 1
        if len(own) > 5 or len(group) > 4:
            raise Rejection("AI action %d: %d self conditions and %d party conditions (5 and 4 at most)"
                        % (rank, len(own), len(group)))
        flags = [int(x) for x in str(a["action"].get("parameters", "")).split(",") if x.strip() not in ("",)]
        while flags and flags[-1] == -1:
            flags.pop()
        if len(flags) > 12:
            raise Rejection("AI action %d: %d flag changes" % (rank, len(flags)))
        actions.append({
            "priority": int(a["priority"]) if str(a.get("priority", "")).isdigit() else rank,
            "percent": float(a["percent"]),
            "act_target": int(a["target type"]),
            "search_term": str(a["target conditions"]),
            "self_conditions": own,
            "party_conditions": group,
            # The last three arguments of the command (counts as an action, waits) are not
            # in the published extractions: values of the "captured" AIs of the archive.
            "action": {"type": str(a["action"]["type"]), "flag_changes": flags,
                       "unknown_bool": True, "unknown_int_1": 0, "unknown_int_2": 0},
        })
    ceiling = max_actions or MAX_ACTIONS
    if not actions or len(actions) > ceiling:
        raise Rejection("AI with %d actions (1 to %d)" % (len(actions), ceiling))
    if len({x["priority"] for x in actions}) != len(actions):
        for rank, x in enumerate(actions, 1):
            x["priority"] = rank
    for x in actions:
        texts = [x["search_term"], x["action"]["type"]] + [c["type"] for c in x["self_conditions"]]
        for c in x["party_conditions"]:
            texts += [c["target_parameter"], c["type"], c["parameters"]]
        if any(ch in t for t in texts for ch in ":@#") or not 1 <= x["act_target"] <= 4 \
                or not 0.0 <= x["percent"] <= 100.0:
            raise Rejection("AI action %d: a form the archive rejects" % x["priority"])
    return actions, rewritten


class Rejection(Exception):
    """The mission cannot be converted without inventing: the reason goes to the report."""


class AIRegistry:
    def __init__(self):
        self.by_key, self.by_id = {}, {}

    def identifier(self, origin, name, actions):
        key = json.dumps([origin, actions], sort_keys=True, ensure_ascii=False)
        if key in self.by_key:
            return self.by_key[key]
        i = AI_BASE + int(sha256(key.encode("utf-8"))[:12], 16) % 9_000_000
        while i in self.by_id:
            i += 1
        self.by_key[key] = i
        self.by_id[i] = {"id": i, "name": ("origine %s %s" % (origin, name)).strip(), "actions": actions}
        return i


# ---------------------------------------------------------------------------------------------
# Monsters

class Mission:
    def __init__(self, T, rank, mid, source, registry):
        self.T, self.rank, self.id, self.source, self.registry = T, rank, mid, source, registry
        self.notes, self.count = [], collections.Counter()
        self.ids = {}            # signature -> monster id
        # Script monsters keep the archive's id: no wave monster takes it.
        self.taken = {x["id"] for x in (T.archive.get(mid) or {}).get("script_monsters") or []}
        self.new_ones = 0
        self.rewritten_ais = 0
        self.verify = []       # reasons to put the mission in the "to check" batch

    def note(self, text):
        if text not in self.notes:
            self.notes.append(text)

    def identifier(self, m, body):
        sig = json.dumps(body, sort_keys=True, ensure_ascii=False)
        if sig in self.ids:
            return self.ids[sig]
        if str(m.get("monster id", "")).isdigit() and int(m["monster id"]) > 0 and int(m["monster id"]) not in self.taken:
            i = int(m["monster id"])
            self.count["monster ids from the capture"] += 1
        else:
            # A mission with script monsters: the client's script also names its wave monsters by
            # id (Trial No. 001: the death of "Brave Knight Karl" 22651 brings in 22701; with
            # 22650, first in the dictionary, the battle stops there: seen on the emulator on 2026-11-12).
            # The id the archive gives in this mission to the monster with the same name therefore comes before
            # the dictionary. The other missions keep the dictionary: their battles are checked that way.
            base = self.T.archive.get(self.id) or {}
            de_l_archive = []
            if base.get("script_monsters"):
                name = m["_name"].strip().lower()
                de_l_archive = [x["id"] for x in monsters_of(base)
                                if x["name"].strip().lower() == name and x["id"] not in self.taken]
            free = [x for x in self.T.monsters_by_name.get(m["_name"], []) if x not in self.taken]
            if de_l_archive:
                i = de_l_archive[0]
                self.count["monster ids from the archive (scripted mission), by name"] += 1
            elif free:
                i = free[0]
                self.count["monster ids taken from the client dictionary, by name"] += 1
            else:
                self.new_ones += 1
                i = MONSTER_BASE + self.rank * 100 + self.new_ones
                self.count["new monster ids (86xxxxxx)"] += 1
        self.taken.add(i)
        self.ids[sig] = i
        return i

    def monster(self, m, position, mimic=False, keep_id=None):
        T = self.T
        name = m["_name"]
        body = {"name": name}
        unit = int(m.get("unit id") or 0)
        if unit in T.units_archive:
            body["unit_id"] = unit
        else:
            # A boss with its own sprite: the capture does not say which files draw it. The sprite
            # (borrowed unit or visuals) is the one the archive gives to the monster with the same id
            # or the same name, in this mission first.
            mid_capture = int(m["monster id"]) if str(m.get("monster id", "")).isdigit() else 0
            names = {name.strip().lower(), T.monster_name.get(mid_capture, name).strip().lower()}
            here = [x for x in monsters_of(T.archive.get(self.id) or {"stages": []})
                   if (mid_capture and x["id"] == mid_capture) or x["name"].strip().lower() in names]
            elsewhere = [x for n in names for _, x in T.templates.get(n, [])]
            template = next((x for x in here + elsewhere if x.get("visuals") or x["unit_id"] in T.units_archive), None)
            if template is None:
                raise Rejection("\"%s\" (unit %d) is not in unit.json and the archive has no sprite for it"
                            % (name, unit))
            body["unit_id"] = template["unit_id"]
            if template.get("visuals"):
                body["visuals"] = template["visuals"]
            self.note("sprite of \"%s\" taken from the archive (the capture does not carry it)" % name)
        st = m["stats"]
        body.update(hp=int(st["hp"]), atk=int(st["atk"]), **{"def": int(st["def"])})
        # Skills, in the capture's order (the AI refers to them by rank).
        names, comps = [], []
        for s in m.get("skills") or []:
            i, route = resolve_skill(T, s, name, self.notes)
            if i is None:
                raise Rejection("skill \"%s\" of \"%s\": %s" % (s.get("name"), name, route))
            self.count["skills matched by: " + route] += 1
            if route != "name":
                self.verify.append("skills matched by " + route)
            names.append(s.get("name"))
            comps.append({"skill_id": i, "show_name": True})
        if comps:
            body["skills"] = comps
        # AI from the capture.
        ia = m.get("ai") or {}
        if not ia.get("actions"):
            raise Rejection("\"%s\" has no AI in the capture" % name)
        actions, rewritten = convert_ai(ia, names, self.notes)
        self.rewritten_ais += rewritten
        body["ai_id"] = self.registry.identifier(str(m.get("ai id", "")), str(ia.get("name", "")), actions)
        lo, _, hi = str(m.get("act counts", "1~1")).partition("~")
        body["act_min"], body["act_max"] = int(lo), int(hi or lo)
        body["wait"] = WAIT
        # Unit capture.
        body.update(unit_drop_id=0, unit_drop_level=0, unit_drop_type=0, unit_drop_chance=0, authored_capture=True)
        ud = m.get("unit drop") or {}
        if ud:
            target = None
            if unit and T.units_mst.get(unit) == ud.get("_name"):
                target = unit
            elif len(T.unit_by_name.get(ud.get("_name"), [])) == 1:
                target = T.unit_by_name[ud["_name"]][0]
            if mimic and target != body["unit_id"]:
                target = None
            if target is None or target not in T.units_archive or int(ud.get("level") or 0) < 1:
                self.count["unit captures not taken over (unit not found by its name)"] += 1
            else:
                body.update(unit_drop_id=target, unit_drop_level=int(ud["level"]),
                             unit_drop_type=CAPTURE_TYPES.get(ud.get("type"), 0),
                             unit_drop_chance=min(100, int(round(float(ud.get("percent") or 0)))))
            if "bonus" in ud:
                self.count["\"bonus\" captures not taken over (the format has none)"] += 1
        body.update(zel_max_drop=int(m.get("zel max drop") or 0), zel_drop_count=int(m.get("zel drop count") or 0),
                     karma_max_drop=int(m.get("karma max drop") or 0),
                     karma_drop_count=int(m.get("karma drop count") or 0),
                     treasure_chest_chance=0, treasure_drops=[])
        # The loader's caps (kMaxDropCount, kMaxDropSize): above them, the file is rejected.
        for k, ceiling in (("zel_drop_count", MAX_DRAWS), ("karma_drop_count", MAX_DRAWS),
                           ("zel_max_drop", MAX_LOOT), ("karma_max_drop", MAX_LOOT)):
            if body[k] > ceiling:
                self.note("%s of \"%s\": %d in the capture, brought down to %d (loader cap)"
                          % (k, name, body[k], ceiling))
                body[k] = ceiling
        # Chest.
        td = m.get("treasure drop") or {}
        if td and not mimic and float(td.get("chest drop chance%") or 0) > 0:
            lines = []
            parts = [(4, "item chance%", None), (1, "zel chance%", "zel amount"),
                     (2, "karma chance%", "karma amount"), (3, "bc/hc chance%", "bc/hc amount")]
            chances = [float(td.get(c) or 0) for _, c, _ in parts]
            scale = 1 if all(x == int(x) for x in chances) else 10
            for (typ, c, q), chance in zip(parts, chances):
                if chance <= 0:
                    continue
                weight = int(round(chance * scale))
                if typ == 4:
                    ids = T.items.get(td.get("item name"), [])
                    if len(ids) != 1:
                        self.count["chest rows not taken over (item not found by its name)"] += 1
                        continue
                    lines.append({"target_type": 4, "weight": weight, "amount": 1, "target_id": ids[0]})
                else:
                    quantity = int(td.get(q) or 0)
                    if quantity < 1:
                        continue
                    lines.append({"target_type": typ, "weight": weight, "amount": quantity, "target_id": ""})
            if lines and all(1 <= x["weight"] <= 1000 for x in lines):
                body["treasure_chest_chance"] = min(100, int(round(float(td["chest drop chance%"]))))
                body["treasure_drops"] = lines
                self.count["chests taken over"] += 1
        if m.get("item drop"):
            self.count["item drops in battle not taken over (the format has none)"] += len(m["item drop"])
        if m.get("passive"):
            self.count["enemy passives not taken over (raw parameters missing from the capture)"] += len(m["passive"])
        res = m.get("condition resists") or {}
        if any(int(res.get(k) or 0) for k, _ in ALTERATIONS):
            body["ailment_resists"] = {dst: int(res.get(src) or 0) for src, dst in ALTERATIONS}
        ident = keep_id if keep_id is not None else self.identifier(m, body)
        # The name shown is the client's when it knows the id; otherwise the capture's.
        if T.monster_name.get(ident):
            body["name"] = T.monster_name[ident]
        order = ["id", "name", "unit_id", "visuals", "skills", "ailment_resists", "position", "hp", "atk", "def",
                 "ai_id", "act_min", "act_max", "wait", "unit_drop_id", "unit_drop_level", "unit_drop_type",
                 "unit_drop_chance", "authored_capture", "zel_max_drop", "zel_drop_count", "karma_max_drop",
                 "karma_drop_count", "treasure_chest_chance", "treasure_drops"]
        body.update(id=ident, position=position)
        return {k: body[k] for k in order if k in body}


def convert(T, rank, mid, source, body, registry):
    """(MissionRecord, Mission) or raises Rejection."""
    M = Mission(T, rank, mid, source, registry)
    line = T.missions[mid]
    base = T.archive.get(mid)
    waves = body.get("battles") or []
    if not waves:
        raise Rejection("the source has no list of battles (raid quest: see the report)")
    if len(waves) > MAX_WAVES:
        raise Rejection("%d waves (30 at most)" % len(waves))
    rec = {"id": mid, "name": (base or {}).get("name") or line["0iAIR2LP"],
           "zel": int((base or {}).get("zel", line.get("Rs7bCE3t") or 0)),
           "karma": int((base or {}).get("karma", line.get("HTVh8a65") or 0)),
           "exp": int((base or {}).get("exp", line.get("d96tuT2E") or 0)),
           "energy_cost": int(line["A8DEK5ob"])}
    if base and int(base["energy_cost"]) != rec["energy_cost"]:
        M.note("energy: %d in mission_mst (taken), %d in the archive" % (rec["energy_cost"], base["energy_cost"]))
    # Mimics: those of the capture, at the chance of the server's policy; none: policy disabled.
    mimics = [x for g in (body.get("mimics") or {}).values() for x in g]
    if mimics:
        rec["random_mimics"] = {"chance": int(T.mimic.get("chance", 10)),
                                "monsters": [M.monster(x, LAYOUTS[4][0], mimic=True) for x in mimics]}
        M.note("mimics: the %d of the capture; their chance (%d %% of a chest obtained) is the server's policy, "
               "the capture does not give it" % (len(mimics), rec["random_mimics"]["chance"]))
    else:
        rec["random_mimics"] = {"chance": 0, "monsters": []}
    rec["stages"] = []
    for n, v in enumerate(waves, 1):
        ms = v.get("monsters") or []
        if not 1 <= len(ms) <= MAX_ENEMIES:
            raise Rejection("wave %d: %d enemies (1 to 6)" % (n, len(ms)))
        pos = LAYOUTS[len(ms)]
        rec["stages"].append({"is_boss": n == len(waves), "first_attack_rate": 0,
                              "battle_monsters": [M.monster(m, pos[i]) for i, m in enumerate(ms)]})
    # Script monsters: the client's script names them by id; those of the archive are
    # kept, with the capture's figures when it carries a monster of that name outside the waves.
    if base and base.get("script_monsters"):
        outside = [u for v in waves for u in (v.get("unused battle monsters") or [])]
        rec["script_monsters"] = []
        for sm in base["script_monsters"]:
            same_ones = [u for u in outside if u.get("_name") == sm["name"]]
            if len(same_ones) == 1 and same_ones[0].get("ai") and "skills" in same_ones[0]:
                rec["script_monsters"].append(M.monster(same_ones[0], sm["position"], keep_id=sm["id"]))
                M.note("script monster %d \"%s\": figures from the capture" % (sm["id"], sm["name"]))
            else:
                rec["script_monsters"].append(sm)
                M.verify.append("script monster rebuilt")
                M.note("script monster %d \"%s\": kept from the archive (rebuilt), the capture does not describe it "
                       "in full" % (sm["id"], sm["name"]))
    expected = int(line["69vnphig"])
    M.wave_gap = None if expected == len(waves) else (len(waves), expected)
    if M.rewritten_ais:
        M.verify.append("%d AI condition(s) with several parameters" % M.rewritten_ais)
    return rec, M


# ---------------------------------------------------------------------------------------------
# Inputs and outputs

def read_env(path):
    env = {}
    for m in re.finditer(r'^([A-Z0-9_]+)="([^"]*)"', open(path, encoding="utf-8").read(), re.M | re.S):
        env[m.group(1)] = m.group(2)
    return env


def write_json(path, value):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    b = (json.dumps(value, ensure_ascii=False, indent=1) + "\n").encode("utf-8")
    with open(path, "wb") as f:
        f.write(b)
    return b


def main():
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--dumps", required=True, help="clone of cheahjs/bravefrontier_data")
    ap.add_argument("--gists", required=True, help="directory of the cloned gists (one subdirectory per gist)")
    ap.add_argument("--archive", required=True, help="server archive (mission.json, ai.json, unit.json)")
    ap.add_argument("--mst", required=True, help="decoded MST tables")
    ap.add_argument("--sources-env", required=True, help="scripts/sources.env (pinned commits)")
    ap.add_argument("--out", required=True, help="new directory for the batch")
    ap.add_argument("--commit", default="", help="server commit, for the envelope")
    a = ap.parse_args()
    if os.path.exists(a.out) and os.listdir(a.out):
        sys.exit("the output directory exists and is not empty: choose a new one")
    env = read_env(a.sources_env)
    gists = dict(l.split(":") for l in env["GISTS_CHEAHJS"].split())
    T = Tables(a)
    registry = AIRegistry()
    lines, facts, expected_values = [], {}, {}
    for entry in CATALOG:
        rank, mission, kind = entry[:3]
        if kind == "dump":
            files = sorted(glob.glob(os.path.join(glob.escape(a.dumps), "missions_parsed",
                                                     glob.escape(entry[3]) + "_*.json")))
            path, others = files[0], len(files) - 1
            rel = "missions_parsed/" + os.path.basename(path)
            address = "https://raw.githubusercontent.com/cheahjs/bravefrontier_data/%s/%s" % (
                env["BRAVEFRONTIER_DATA_COMMIT"], urllib.parse.quote(rel))
        else:
            path, others = os.path.join(a.gists, entry[3], entry[4]), 0
            address = "https://gist.githubusercontent.com/cheahjs/%s/raw/%s/%s" % (
                entry[3], gists[entry[3]], urllib.parse.quote(entry[4]))
        raw = open(path, "rb").read()
        sheet = {"rank": rank, "source": os.path.relpath(path, os.path.dirname(a.dumps.rstrip("/"))),
                 "address": address, "sha_source": sha256(raw), "others": others}
        if isinstance(mission, str):
            ids = T.mission_by_name.get(mission, [])
            if len(ids) != 1:
                sheet.update(mission=mission, state="not_converted",
                             reason="%d missions with this name in mission_mst" % len(ids))
                lines.append(sheet)
                continue
            mission = ids[0]
        sheet["mission"] = mission
        sheet["name"] = T.missions[mission]["0iAIR2LP"] if mission in T.missions else "?"
        try:
            if mission not in T.missions:
                raise Rejection("the mission is not in mission_mst")
            doc = json.loads(raw.decode("utf-8"))
            title, body = next(iter(doc.items()))
            rec, M = convert(T, rank, mission, path, body, registry)
        except Rejection as e:
            sheet.update(state="not_converted", reason=str(e))
            lines.append(sheet)
            continue
        except (ValueError, KeyError, StopIteration, TypeError) as e:
            sheet.update(state="not_converted", reason="unreadable source: %s %s" % (type(e).__name__, e))
            lines.append(sheet)
            continue
        if M.wave_gap:
            batch = "outside_batch"
        elif M.verify:
            batch = "batch-3"
        else:
            batch = "batch-2"
        sheet.update(state="converted", batch=batch, title=title, M=M, rec=rec)
        facts[mission] = sheet
        lines.append(sheet)

    # Writing: battles, AI (only those cited by the written battles), envelopes.
    cited_ais = set()
    envelopes = {"batch-2": {}, "batch-3": {}}
    for mission, sheet in sorted(facts.items()):
        rec, batch = sheet["rec"], sheet["batch"]
        root = os.path.join(a.out, "outside-batch") if batch == "outside_batch" else a.out
        b = write_json(os.path.join(root, "server", "missions", "%d.json" % mission), rec)
        sheet["sha"] = sha256(b)
        sheet["path"] = ("outside-batch/" if batch == "outside_batch" else "") + "server/missions/%d.json" % mission
        if batch != "outside_batch":
            envelopes[batch]["server/missions/%d.json" % mission] = rec
        cited_ais.update(m["ai_id"] for m in monsters_of(rec))
        expected_values[mission] = {
            "mission": mission, "name": rec["name"], "source": sheet["address"], "capture": sheet["source"],
            "batch": batch,
            "waves": [[{"id": m["id"], "name": m["name"], "unit": m["unit_id"], "hp": m["hp"], "atk": m["atk"],
                        "def": m["def"], "ai": m["ai_id"], "actions": [m["act_min"], m["act_max"]],
                        "skills": [s["skill_id"] for s in m.get("skills") or []]}
                        for m in s["battle_monsters"]] for s in rec["stages"]]}
        write_json(os.path.join(a.out, "expected", "%d.json" % mission), expected_values[mission])
    ia = [registry.by_id[i] for i in sorted(cited_ais) if i in registry.by_id]
    ai_file = {"format": 1, "file": "ai.json", "records": ia}
    b_ia = write_json(os.path.join(a.out, "server", "archive", "ai.json"), ai_file)

    def envelope(name, domain, files):
        write_json(os.path.join(a.out, name), {
            "format": "bf-web-export", "version": 1, "exported_at": "2026-11-12T00:00:00Z",
            "server_commit": a.commit, "domain": domain, "files": files, "records": {}})
    envelope("batch-1-ai.json", "missions", {"server/archive/ai.json": ai_file})
    envelope("batch-2-fights.json", "missions", envelopes["batch-2"])
    envelope("batch-3-fights-to-check.json", "missions", envelopes["batch-3"])

    # Manifest and report.
    with open(os.path.join(a.out, "MANIFEST.tsv"), "w", encoding="utf-8") as f:
        f.write("mission\tname\tstate\tbatch\tfile\tsha256\tsource\tsource_address\tsource_sha256\t"
                "waves\tenemies\trewritten_ais\tnotes\n")
        for x in lines:
            if x["state"] == "converted":
                rec, M = x["rec"], x["M"]
                rem = []
                if M.wave_gap:
                    rem.append("%d waves in the capture, %d in mission_mst" % M.wave_gap)
                rem += sorted(set(M.verify))
                if x["others"]:
                    rem.append("%d other capture(s) of the same mission, not taken" % x["others"])
                f.write("\t".join(str(v) for v in (
                    x["mission"], x["name"], x["state"], x["batch"], x["path"], x["sha"], x["source"], x["address"],
                    x["sha_source"], len(rec["stages"]), sum(len(s["battle_monsters"]) for s in rec["stages"]),
                    M.rewritten_ais, "; ".join(rem))) + "\n")
            else:
                f.write("\t".join(str(v) for v in (
                    x["mission"], x.get("name", ""), x["state"], "", "", "", x["source"], x["address"], x["sha_source"],
                    "", "", "", x["reason"])) + "\n")
        f.write("\t".join(["ai.json", "battle AIs", "converted", "batch-1", "server/archive/ai.json", sha256(b_ia),
                           "", "", "", "", "", "", "%d AI" % len(ia)]) + "\n")
    with open(os.path.join(a.out, "REPORT.md"), "w", encoding="utf-8") as f:
        f.write("# Original battles converted (scripts/fights_origin.py)\n\n")
        f.write("%d missions converted, %d not converted, %d AI written.\n\n" % (
            len(facts), len(lines) - len(facts), len(ia)))
        for x in lines:
            f.write("## %s %s\n\n" % (x["mission"], x.get("name", "")))
            f.write("- source: `%s` (%s)\n" % (x["source"], x["address"]))
            if x["state"] != "converted":
                f.write("- **not converted**: %s\n\n" % x["reason"])
                continue
            rec, M = x["rec"], x["M"]
            f.write("- batch: %s; %d waves, %d enemies; file `%s`\n" % (
                x["batch"], len(rec["stages"]), sum(len(s["battle_monsters"]) for s in rec["stages"]), x["path"]))
            if M.wave_gap:
                f.write("- **%d waves in the capture, %d in mission_mst**: outside the batches\n" % M.wave_gap)
            if x["others"]:
                f.write("- %d other capture(s) of the same mission exist; a capture is a random draw, "
                        "the hand-made battle always gives this one\n" % x["others"])
            for k, v in sorted(M.count.items()):
                f.write("- %s: %d\n" % (k, v))
            if M.rewritten_ais:
                f.write("- AI conditions with several parameters, carried as a group condition on the monster "
                        "itself: %d\n" % M.rewritten_ais)
            for n in M.notes:
                f.write("- %s\n" % n)
            f.write("\n")
    print("converted: %d (batch-2: %d, batch-3: %d, outside the batches: %d); not converted: %d; AI: %d" % (
        len(facts), len(envelopes["batch-2"]), len(envelopes["batch-3"]),
        sum(1 for x in facts.values() if x["batch"] == "outside_batch"), len(lines) - len(facts), len(ia)))
    for x in lines:
        if x["state"] != "converted":
            print("  not converted: %s: %s" % (x["mission"], x["reason"]))


if __name__ == "__main__":
    main()
