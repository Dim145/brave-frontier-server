#!/usr/bin/env python3
"""Batch L2: the units, items and settings of the prepared accounts (prepare-l2.sh).

Writes to standard output a JSON {"a": {...}, "b": {...}} (units, items, Journal counters)
computed from the MSTs of data/game/mst-json (BENCH_MST_DIR): base stats on the linear curve of
UnitMst (min at level 1, max at the max level), total EXP of the EXP pattern at the wanted level.
Each unit has a name (u1…, b1…) that the scenarios use ({{u1}}…).
"""
import json
import os
import sys

ROOT = os.environ.get("BENCH_MST_DIR", "data/game/mst-json")


def load(name):
    d = json.load(open(os.path.join(ROOT, name)))
    return d[list(d.keys())[0]] if isinstance(d, dict) else d


UNITS = {r["pn16CNah"]: r for r in load("unit_mst.json")}
PATTERN = load("unit_exp_pattern_mst.json")
ELEMENTS = {1: "fire", 2: "water", 3: "earth", 4: "thunder", 5: "light", 6: "dark"}


def exp_for(pattern, level):
    acc = 0
    for e in PATTERN:
        if int(e["5UvTp7q1"]) != pattern or int(e["D9wXQI2V"]) <= 1:
            continue
        if int(e["D9wXQI2V"]) > level:
            break
        acc += int(e["grKTq15A"])
    return acc


def stat_at(lo, hi, level, max_lv):
    if max_lv <= 1 or level <= 1:
        return lo
    if level >= max_lv:
        return hi
    return lo + int((hi - lo) * (level - 1) / (max_lv - 1))


def unit(name, unit_id, level, total_exp=None, bb_lvl=1, sbb_lvl=0, **extra):
    m = UNITS[str(unit_id)]
    max_lv = int(m["EI1DF8Yt"])
    pattern = int(m["5UvTp7q1"])
    if total_exp is None:
        total_exp = exp_for(pattern, level)
    skill, sbb = int(m["nj9Lw7mV"]), int(m["iEFZ6H19"])
    row = {
        "name": name,
        "unit_id": unit_id,
        "unit_type_id": 1,  # Lord: no type growth (deterministic)
        "unit_lvl": level,
        "base_hp": stat_at(int(m["UZ1Bj7w2"]), int(m["3WMz78t6"]), level, max_lv),
        "base_atk": stat_at(int(m["i9Tn7kYr"]), int(m["omuyP54D"]), level, max_lv),
        "base_def": stat_at(int(m["q78KoWsg"]), int(m["32INDST4"]), level, max_lv),
        "base_rec": stat_at(int(m["92ij6UGB"]), int(m["X9P3AN5d"]), level, max_lv),
        "bb_id": str(skill) if skill else "",
        "bb_lvl": bb_lvl if skill else 0,
        "sbb_id": str(sbb) if sbb else "",
        "sbb_lvl": sbb_lvl if sbb else 0,
        "exp": total_exp - exp_for(pattern, level),
        "total_exp": total_exp,
        "skill_id": skill,
        "extra_skill_id": sbb,
        "leader_skill_id": int(m["oS3kTZ2W"]),
        "element": ELEMENTS.get(int(m["iNy0ZU5M"]), "fire"),
        "eqip_item_frame_id2": -1,
        "fe_sp": 10,
        "fe_max_sp": 100,
    }
    row.update(extra)
    return row


units = [
    # Omni 810338 (Doombringer Azurai) and its DBB partner 810318 (8-star Korzan), fire, at
    # level 150 with SBB 10: SP enhancements, golems, DBB bonds, Omni+.
    unit("u1", 810338, 150, bb_lvl=10, sbb_lvl=10, fe_sp=50),
    unit("u2", 810318, 150, bb_lvl=10, sbb_lvl=10),
    # Fire golems: one for each DBB slot, two for rank 2 of the bond.
    unit("u3", 87102601, 1, total_exp=0),
    unit("u4", 87102601, 1, total_exp=0),
    unit("u5", 87102601, 1, total_exp=0),
    unit("u6", 87102601, 1, total_exp=0),
    # Evolution 10011 -> 10012 (Fire Nymph 10130, 2,500 zel).
    unit("u7", 10011, 12),
    unit("u8", 10130, 1, total_exp=0),
    # Fusion base at level 39 of 40, 103 EXP from level 40: the fusion caps it.
    unit("u9", 10012, 39, total_exp=97300),
    # Carries a sphere (ItemSphereEqp), then sold with u11.
    unit("u10", 10011, 1, total_exp=0),
    unit("u11", 10130, 1, total_exp=0),
    # SummonerMix: Burst Frog (SP) and Fire Ghost (arts EXP).
    unit("u12", 10312, 1, total_exp=0),
    unit("u13", 10202, 1, total_exp=0),
    # UnitMix A: Omni Frog.
    unit("u14", 750003, 1, total_exp=0),
    # UnitMix C: Vigor Imp, Burst Frog, Sphere Frog, Elgif (skill 1012700).
    unit("u15", 40432, 1, total_exp=0),
    unit("u16", 10312, 1, total_exp=0),
    unit("u17", 20302, 1, total_exp=0),
    unit("u18", 50792, 1, total_exp=0, add_extra_passive_skill_id=1012700),
    # UnitMix D: mystery frog [Anima] on u20 (10011 level 5).
    unit("u19", 730322, 1, total_exp=0),
    unit("u20", 10011, 5),
    # UnitMix E: Void Tablet on u9 (which then carries the Elgif's skill).
    unit("u21", 60812, 1, total_exp=0),
]

items = [
    (10000, 5), (10300, 5),        # recipe 1009 (Cure)
    (20000, 10),                   # Cure: item bar, sale
    (120000, 2),                   # Experience Token: bonus bar
    (800901, 200), (800907, 20),   # elemental Omni+ (cost 54, +1)
    (30000, 1), (30001, 1),        # type 1 spheres
    (31000, 1), (30400, 1),        # Muramasa (type 1), Champion Axe (type 2)
]

# Account B (l2-rejections.json): copies and duplicates, rejections, provisional ids of the storage.
units_b = [
    unit("b1", 810338, 150, bb_lvl=10, sbb_lvl=10, fe_sp=5),          # not enough SP, DBB slot closed
    unit("b2", 810318, 150, bb_lvl=10, sbb_lvl=10, dbb_unlocked=1),   # slot open
    unit("b3", 10011, 12),                                            # evolution by duplicate
    unit("b4", 10011, 1, total_exp=0),                                # the lowest copy: consumed
    unit("b5", 10011, 3),                                             # the copy named by the client
    unit("b6", 810338, 150, bb_lvl=10, sbb_lvl=10),                   # Omni+ by duplicate
    unit("b7", 810338, 1, total_exp=0, bb_lvl=1, sbb_lvl=0),          # the duplicate
    unit("b8", 87102601, 1, total_exp=0),                             # golem
    unit("b9", 10202, 1, total_exp=0, favorite_flg=1),                # favourite: never eaten
    unit("b10", 20011, 1, total_exp=0, dbb_unlocked=1),               # no DBB in common with b2
]
items_b = [(30000, 3), (800908, 5)]
journal_b = [("unit_fusion", 10), ("sell_units", 2000), ("brave_medal_slots", 10), ("evolution", 1),
             ("raid_battle", 5), ("grand_gaia_chronicles", 5)]


def account(units_, items_, journal_=()):
    return {"units": units_, "items": [{"item_id": i, "item_num": n} for i, n in items_],
            "journal": [{"task_key": k, "progress": p} for k, p in journal_]}


json.dump({"a": account(units, items), "b": account(units_b, items_b, journal_b)}, sys.stdout)
