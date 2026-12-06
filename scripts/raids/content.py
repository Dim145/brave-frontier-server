#!/usr/bin/env python3
"""Builds server/guild_raid.json, the guild raid data (docs/guild-raids.md § 6).

    python3 scripts/raids/content.py <wiki_guild.xml> <sortie.json>

Nothing in this file is game data: the figures of the original game are read from the
wiki dump (data/, outside git); the rest is invented here, and marked as such.

- Guild skills (research center): zel and karma costs, guild level and
  effect of each level, read from the wiki's "Guild" page (section "Guild Research
  Center").
- Donations: 15,000 zel or 5,000 karma per donation, 5 donations of each per 4-hour window, 5 guild
  tokens per donation, x2 or x3 bonus, or x15 for a gem (same wiki page).
- Guardians: the ids (groups 80101 to 80603, parts 8910101 to 8960103, skills,
  passives) are those of the game dictionary (sgtext_GUILDTEXT), which the client already has: their
  names and descriptions display without sending anything. The animations guardian_89<e>0101 and the
  thumbnails guild_guardian_ills_thum_80<e>0<v> are in the game files. Stats,
  levels, summon costs and resistances: invented.
"""
import json
import re
import sys
import html

ELEMENTS = [1, 2, 3, 4, 5, 6]  # fire, water, earth, thunder, light, dark (dictionary order)

# Passives of the dictionary (MST_GPS_5001 to 5012): an element bonus and ailments per
# element, sorted according to their description.
PASSIVES = {1: [5001, 5004], 2: [5002, 5005], 3: [5007, 5008], 4: [5009, 5010], 5: [5003, 5006], 6: [5011, 5012]}
# Their effects (invented, from the description) with two passive processes of the game
# (extra_passive_skill_mst): 1, raises the parameters "atk,def,rec,crit,hp" in % (the "element
# bonus": Atk); 20, ailments on attack, "ailment,chance" in pairs, padded to
# eight numbers (1 poison, 2 weak, 3 sick, 4 injury, 5 curse, 6 paralysis).
# The client reads the parameters without a guard: if empty, it crashes (CommonUtils::parseList, strtok).
ALTERATIONS = {5004: (4, 1), 5005: (2, 4), 5006: (3, 5), 5008: (1, 6), 5010: (6, 2), 5012: (3, 5)}


def passive_effect(s, lv):
    if s in ALTERATIONS:
        chance = 5 + lv
        a, b = ALTERATIONS[s]
        return "20", "%d,%d,%d,%d,0,0,0,0" % (a, chance, b, chance)
    return "1", "%d,0,0,0,0" % (10 + 2 * (lv - 1))

# Skills: groups 91 (light, every 3 turns), 92 (medium, 4), 93 (heavy, 5); one
# skill 81/82/83 per group (dictionary names, MST_G_SKILL_*).
POWERS = {"LOW": (9100000, 8100000, 3), "MEDIUM": (9200000, 8200000, 4), "HIGH": (9300000, 8300000, 5)}


def members(wiki_path):
    """The 4 guild skills, 20 levels each, from the wiki."""
    x = open(wiki_path, encoding="utf-8").read()
    page = None
    for p in re.findall(r"<page>(.*?)</page>", x, re.S):
        if re.search(r"<title>Guild</title>", p):
            page = html.unescape(re.search(r"<text[^>]*>(.*?)</text>", p, re.S).group(1))
    if page is None:
        sys.exit("page 'Guild' missing from the wiki dump")
    i = page.find("===Guild Research Center===")
    j = page.find("</tabber>", i)
    names = {"Zel Boost": 1, "Karma Boost": 2, "EXP Boost": 3, "Summoner EXP Boost": 4}
    out = []
    for tab in re.split(r"\n\|-\|\n|<tabber>\n", page[i:j]):
        m = re.match(r"([^=\n]+)=\n", tab)
        if not m or m.group(1) not in names:
            continue
        sid = names[m.group(1)]
        rows = re.findall(r"\|-\n\|(\d+)\n\|([^\n]+)\n\|(\d+)\n\|(\d+)\n\|(\d+)", tab)
        if len(rows) != 20:
            sys.exit("the wiki gives %d levels for %s, 20 expected" % (len(rows), m.group(1)))
        # The row of level L: what level L costs and its effect (the wiki). The state sent
        # to the client carries the level BEING RESEARCHED (acquired + 1): GuildResearchListScene::
        # setupMemberSkillFrame reads the row of that level and describes the acquired one as "level − 1".
        for lv, effect, zel, karma, glv in rows:
            out.append({"id": sid, "level": int(lv), "guild_level": int(glv), "zel": int(zel),
                        "karma": int(karma), "gems": 0, "process_id": sid,
                        "process_param": re.search(r"by (\d+)%", effect).group(1)})
    if len(out) != 80:
        sys.exit("the wiki gives %d guild skill levels, 80 expected" % len(out))
    return out


def buff(bid, kind, pos_proc, pos, neg_proc, neg, icon):
    return {"id": bid, "kind": kind, "pos_process": pos_proc, "pos_param": pos, "neg_process": neg_proc, "neg_param": neg,
            "default_process": "1", "default_param": "0,0,0,0,0", "icons": "%d@%d@%d" % (icon, icon, icon)}


def quest(qid, team, measure, target, title, description, reward_type, quantity):
    return {"id": qid, "team": team, "metric": measure, "target": target, "title": title,
            "description": description, "rewards": [{"type": reward_type, "amount": quantity}]}


DECORS_801 = [
    (("Ajara's Eye", "Thermal Vent", "Dehn's Wrath"), "dungeon_battle_80050.jpg", "3:84100,1:84102,0:84101", "bf055_map_rybahn.mp3"),
    (("Chronowave Facility",), "dungeon_battle_8310060.jpg", "1:8000131", "bf023_map_ruins.mp3"),
    (("Sand Slope", "Colony Wreckage", "Dehn's Forge"), "dungeon_battle_80071.jpg", "2:85600,1:85601,0:85602", "bf018_map_sand.mp3"),
    (("Jeuvrr's Shrine", "Hazardous Test Zone"), "dungeon_battle_80122.jpg", "3:90000,0:90001", "bf035_map_romaus.mp3"),
    (("Hydropower Facility", "Aquatraining Zone"), "dungeon_battle_102600.jpg", "3:102600,0:102601", "bf014_map_swamp.mp3"),
    (("Endostorage Facility", "Organoculture Farm"), "dungeon_battle_81045.jpg", "2:93800,1:114100,0:114101", "bf031_map_summons.mp3"),
]


def guardians():
    g = {"groups": [], "group_levels": [], "parts": [], "part_levels": [], "stats": [],
         "passives": [], "skill_groups": [], "skill_group_levels": [], "skills": [],
         "skill_levels": [], "skill_ai": []}
    # Invented: three ranks per element (01, 02, 03), increasingly strong; level 10 at most.
    base = {1: (1000000, 5000, 2500, 2000), 2: (1500000, 6500, 3200, 2500), 3: (2000000, 8000, 4000, 3000)}
    for e in ELEMENTS:
        for v in (1, 2, 3):
            gid = 80000 + e * 100 + v
            pid = 8900000 + e * 10000 + 100 + v
            # fusion_type 0: an ordinary guardian (the client only counts as available
            # the guardians of type 0, GuildGuardianGroupInfoList::getAvailableCount).
            g["groups"].append({"id": gid, "fusion_type": 0, "max_level": 10})
            for lv in range(1, 11):
                g["group_levels"].append({"group": gid, "level": lv, "exp": 0 if lv == 1 else 100 * lv * lv,
                                          "guild_level": 1 if lv <= 2 else 5 * (lv - 2)})
                hp, atk, df, rec = base[v]
                k = 1 + 0.1 * (lv - 1)
                g["stats"].append({"group": gid, "level": lv, "hp": int(hp * k), "atk": int(atk * k),
                                   "def": int(df * k), "rec": int(rec * k)})
            g["parts"].append({
                "id": pid, "group": gid, "main": True, "rare": 7, "sex": 0, "series": 0, "tribe": 0,
                "kind": 0, "element": e,
                # SAM animation of the game (one per element), named like those of the raid bosses
                # (raid_boss_parts_mst: monster_anime_raid802_body.sam in all three fields):
                # the battle downloads monster/img/<img_anime> (file of the raids-guilde
                # layer, copy of unit_sam/<nom>/<nom>.sam) and looks up the animation by the
                # name without extension.
                "img_anime": "guardian_%d.sam" % (8900000 + e * 10000 + 101),
                "img_cgg": "guardian_%d.sam" % (8900000 + e * 10000 + 101),
                "img_cgs": "guardian_%d.sam" % (8900000 + e * 10000 + 101),
                "img_cgs_atk": "", "img_scale": "1",
                "effect_frame": "", "damage_frame": "", "move_speed": 0, "attack_move_type": 0,
                "back_move_type": 0, "skill_move_type": 0, "move_offset": "0,0", "ai_id": "0",
                # position: "x:y" like the monster groups of missions ("160:240"); the
                # client splits it at ":" and reads two values without a guard (MonsterParty::
                # entryMonsters). hp_disp_pos empty, cursor_disp_pos "0,0": like the missions.
                "disp_order": 1, "detail_img_pos": "0,0", "hp_disp_pos": "", "cursor_disp_pos": "0,0",
                "position": "160:300", "adjust_exp": 0,
                "passive_skills": ",".join(str(s) for s in PASSIVES[e]),
                "target_area": "0,0,256,256", "z_order": 1, "max_act_count": 1, "min_act_count": 1,
                "act_rate": "1", "resist_group": e, "drop_check_count": 0,
                "skill_slots": "1:L,2:M,3:H"})
        for lv in range(1, 11):
            # bad_state_resists: six values "poison:weak:sick:injury:curse:
            # paralysis" (%), which the client reads by index without a guard (BattleUnit::
            # judgeBadCondition); debuff_resist and damage_resist: comma lists, read with a guard.
            g["part_levels"].append({"id": e * 100 + lv, "resist_group": e, "level": lv,
                                     "bad_state_resists": "0:0:0:0:0:0", "debuff_resist": "0", "damage_resist": "0"})
        # The client sorts the passives by (group, level) (GuildGuardianPassiveSkillMstList::
        # getKey); passive_skills of a part names GROUPS, looked up at the guardian's level
        # (GuildUtils::createMonsterMstForBattleGuardian, 0x1eca3f0; without a row: crash). One
        # group per passive (its id, MST_GPS_<id>), one row per guardian level.
        for s in PASSIVES[e]:
            for lv in range(1, 11):
                pid, param = passive_effect(s, lv)
                g["passives"].append({"id": s, "group": s, "level": lv, "process_id": pid, "process_param": param})
    for power, (grp, sk, tours) in POWERS.items():
        for n in (1, 2, 3):
            # params: the skills of the group, "skill:displayed name" separated by "@"
            # (BattleUnit::setGuildGuardianUnitSkill, 0x112116c). The number of turns between two
            # casts (wiki) has no known field yet.
            g["skill_groups"].append({"id": grp + n, "power": power, "params": "%d:1" % (sk + n), "ai_group": 0})
            # An attack (process 1) in the format of a game skill (skill_mst, BB 1000:
            # effect_frame "2:1:1,4:1:1", damage_frame "14:40:3:1,47:60:2:1", wait 5):
            # one hit; light ones target one unit (area 1), the others all (area 2). The
            # client reads these fields without a guard: if empty, the battle crashes.
            g["skills"].append({"id": sk + n, "group": grp + n, "process_type": 1, "target_type": 2,
                                "target_area": "1" if power == "LOW" else "2", "move_motion": 0,
                                "atk_motion": 0, "name_disp_frame": 0, "effect_frame": "2:1:1",
                                "damage_frame": "14:100:3:1", "start_frame": 0, "wait": 5, "element": 0})
            for lv in range(1, 6):
                g["skill_group_levels"].append({"id": (grp + n) * 10 + lv, "group": grp + n, "level": lv,
                                                "zel": 500000 * lv, "karma": 150000 * lv, "guild_level": 5 * lv})
                # Parameters of the attack (process 1: % of Atk, then five bonuses at 0), stronger
                # with the power and the level.
                atk = {"LOW": 120, "MEDIUM": 200, "HIGH": 300}[power] + 20 * (lv - 1)
                g["skill_levels"].append({"id": (sk + n) * 10 + lv, "skill": sk + n, "level": lv,
                                          "params": "%d,0,0,0,0,0" % atk})
    return g


# Map 801: four tiles (raid/raid_map/guildraidmap_801_1..4.jpg, 1280×1920 and 1280×960 px
# at 2×), in two rows [1 3 / 2 4]: 1280×1440 in map units. Names of the places, camps
# and gates: the wiki's "Guild Raid/Guide" page (places per quarter of the map), read from the dump;
# their position on the image: chosen by eye (invented).
POINTS_801 = [  # (id, name, type, x, y)
    (1, "Exclusion Zone", "CAMP", 420, 1220), (2, "Oasis Camp", "CAMP", 120, 840),
    (3, "Worldspike Gate", "CAMP", 980, 1220),
    (4, "Temporal Dock", "TELEPORT", 120, 340), (5, "Chthonochronal Gate", "TELEPORT", 680, 1100),
    (6, "Cyanochronal Gate", "TELEPORT", 1200, 500),
    (7, "Ajara's Eye", "NORMAL", 330, 470), (8, "Thermal Vent", "NORMAL", 560, 380),
    (9, "Chronowave Facility", "NORMAL", 200, 500), (10, "Dehn's Wrath", "NORMAL", 180, 150),
    (11, "Endostorage Facility", "NORMAL", 690, 340), (12, "Aquatraining Zone", "NORMAL", 1120, 280),
    (13, "Hydropower Facility", "NORMAL", 740, 600), (14, "Organoculture Farm", "NORMAL", 990, 460),
    (15, "Colony Wreckage", "NORMAL", 550, 810), (16, "Sand Slope", "NORMAL", 280, 920),
    (17, "Dehn's Forge", "NORMAL", 80, 1030), (18, "Jeuvrr's Shrine", "NORMAL", 1180, 1080),
    (19, "Hazardous Test Zone", "NORMAL", 900, 720),
]
ROUTES_801 = [(2, 17), (2, 16), (2, 9), (9, 4), (9, 7), (4, 10), (10, 7), (7, 8), (8, 11), (11, 13), (11, 12),
              (12, 6), (12, 14), (14, 6), (13, 14), (13, 19), (19, 15), (15, 16), (15, 1), (16, 1), (17, 1),
              (1, 5), (5, 3), (3, 18), (18, 19), (19, 14), (8, 13), (3, 19)]
TELEPORTS_801 = [(4, 5), (5, 6), (4, 6)]


def wiki_places(wiki_path):
    """The place names of the map, as the wiki gives them (check of the dump)."""
    x = open(wiki_path, encoding="utf-8").read()
    for p in re.findall(r"<page>(.*?)</page>", x, re.S):
        if re.search(r"<title>Guild Raid/Guide</title>", p):
            t = html.unescape(re.search(r"<text[^>]*>(.*?)</text>", p, re.S).group(1))
            return t
    return ""


def map_801(wiki_path):
    text = wiki_places(wiki_path)
    for _, name, _, _, _ in POINTS_801:
        if name not in text:
            sys.exit("place missing from the wiki: " + name)
    # The client halves the positions (GuildRaidFieldScene::fleldMapSet): they are in
    # pixels of the tiles (2×), double the map units above.
    # Background, effects and music of a point's battles (chosen per region of the map among the
    # backgrounds of the game's missions, with their effects and their music; specification r11 § E); the
    # camps and the gates have none (no battle).
    def decor(name):
        for names, img, eff, bgm in DECORS_801:
            if name in names:
                return img, eff, bgm
        return "", "", ""
    points = [{"id": i, "name": n, "type": t, "x": 2 * x, "y": 2 * y, "battle_img": decor(n)[0], "battle_effect": decor(n)[1],
               "battle_bgm": decor(n)[2], "boss_bgm": "bf030_btl_evboss.mp3" if decor(n)[0] else ""}
              for i, n, t, x, y in POINTS_801]
    routes = [{"id": k + 1, "from": a, "to": b, "two_way": True, "teleport": False} for k, (a, b) in enumerate(ROUTES_801)]
    routes += [{"id": 100 + k, "from": a, "to": b, "two_way": True, "teleport": True} for k, (a, b) in enumerate(TELEPORTS_801)]
    return {"id": 801, "name": "Guild Raid Map",
            "images": "guildraidmap_801_1.jpg:0:0,guildraidmap_801_3.jpg:1280:0,guildraidmap_801_2.jpg:0:1920,guildraidmap_801_4.jpg:1280:1920",
            # Rectangles "x:y" (colon, like raid_map_mst) in PIXELS of the assembled tiles (the client halves them):
            # the whole, then the area where the view can go (15 of the 44 raid maps: the whole map).
            "whole_start": "0:0", "whole_end": "2560:2880", "display_start": "0:0", "display_end": "2560:2880",
            "points": points, "routes": routes}


def main():
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    content = {
        "format": 1,
        "research": {
            # Wiki: 15,000 zel / 5,000 karma per donation, 75,000 zel and 25,000 karma per window of
            # 4 h (00:00, 04:00…), i.e. 5 donations of each, 5 tokens per donation. The limits are
            # amounts (the client refuses if donated + donation > limit). Reset: invented.
            "windows": [{"kind": k, "start_hour": 0, "hours": 4, "zel_limit": 75000, "karma_limit": 25000,
                         "gem_cost": 3, "zel_per_cont": 15000, "karma_per_cont": 5000, "gem_per_cont": 1}
                        for k in ("GUILD_SKILL", "ACTIVE_SKILL", "GUARDIAN_SUMMON")],
            # 15,000 zel = 5 contribution points = 5 tokens; a gem is worth 75 points (wiki:
            # the x15 bonus of a gem yields 75 tokens). Summon and cap: invented.
            "rates": {"zel_per_cp": 3000, "karma_per_cp": 1000, "cp_per_token": 1, "gem_per_cp": 75,
                      "guardian_summon_zel": 600000, "guardian_summon_karma": 200000,
                      "base_guardian_limit": 6},
            # Wiki: a golden button x2 or x3 "sometimes", x15 for a gem "from time to time"
            # (outside the limit). The chances are invented.
            "bonus": {"chance_percent": 20, "multipliers": [2, 3], "gem_chance_percent": 5,
                      "gem_multiplier": 15},
            "member_skills": members(sys.argv[1]),
            # The six guardians (one per element) given on the first visit: the 2.19.6 client
            # no longer has a summon button (layout_guild_research_top.csv places
            # guardian_research_button, but GuildResearchTopScene::setLayout does not create it).
            "starting_guardians": [80000 + e * 100 + 1 for e in ELEMENTS],
        },
        "guardians": guardians(),
        "raid": {
            # Wiki (seasons 1 to 22): three rooms of at most twenty players per guild.
            "max_players_in_room": 20, "max_rooms_in_match": 3,
            "maps": [map_801(sys.argv[1])],
            # Invented: the three difficulties of the dictionary (Open, Hard, Extreme). squad_cost is
            # the cap on a squad's cost (like the cost of a team, "COST x/y" on
            # the squads screen): tighter as the difficulty rises; the multipliers
            # of the guardians grow.
            "difficulties": [
                {"id": i + 1, "squad_cost": cost, "outpost_hp": m, "outpost_atk": m, "outpost_def": m,
                 "outpost_rec": m, "boss_hp": m, "boss_atk": m, "boss_def": m, "boss_rec": m, "bcp": m}
                for i, (cost, m) in enumerate([(70, "1"), (60, "1.5"), (50, "2")])],
            # Wiki: walk 1 AP, battle 1 AP, rest 1 AP, teleport 3 AP. The client looks up an
            # action by its exact name (GuildRaidActionMstList::getActionByDifficultyID, 0x1d02274:
            # MOVE, FAST MOVE, RECOVER, BATTLE) and by the room's difficulty.
            "actions": [
                {"id": d * 10 + i + 1, "difficulty": d, "name": name, "cost": unit_cost}
                for d in (1, 2, 3)
                for i, (name, unit_cost) in enumerate([("MOVE", 1), ("FAST MOVE", 3), ("RECOVER", 1), ("BATTLE", 1)])],
            # Invented: the monsters of the neutral outposts (the wiki: "the monsters encountered")
            # are those of a one-wave mission from the archive, stronger with the difficulty:
            # Wrathful Wind (4 monsters, 85,000 HP), Heart of Anguish (360,000), Frontier Spire:
            # Sector 11 (752,000).
            # Maintainer's decision (11-23): a pull among 4 one-wave missions per difficulty,
            # of similar strength: Open 72,000 to 100,000 HP, Hard 300,000 to 382,000, Extreme 630,000 to 886,000.
            "outpost_missions": [{"difficulty": d, "mission": m} for d, ms in (
                (1, (83016009, 83015912, 20001300, 20001005)),   # Wrathful Wind, Faith and Fire, Chilling Beauties, Halfway There - Stage 2
                (2, (23062, 20000907, 83016008, 8304300)),       # Heart of Anguish, City Sentinel, Shadowy Suspicions, To War! Lv 3
                (3, (100010011, 5000008, 83015913, 600010)),     # Frontier Spire: Sector 11, Gathering Hope, Rising Dawn, Round No. 002
            ) for m in ms],
            # Invented: the objectives (the wiki does not keep their list); the player's ones count
            # over the round, the team's ones over the match room. Rewards: gems (8) or
            # BCP (8003), counted for the room.
            # Bonuses of outposts A to E (fGhi37w9): texts 20105 to 20108 and 20110 of the dictionary,
            # effects set to match these texts (process 1 of leader skills: "atk,def,rec,crit,hp"
            # in %); neutral: no effect. Icons: ATK (0) and DEF (2) cells of battle_buff_icon.png.
            # Maintainer's decision (11-23): one pull per hour among the 18 bonuses of the dictionary.
            # Processes of the game's skills: 1 parameters in %, 19 BC and HC drop, 31 sparks,
            # 34 critical damage (parameter format uncertain), 64 BB ATK, 102 element added to
            # the attack, 62 damage taken by element ("elements…,%", negative: more damage).
            "outpost_buffs": [
                buff(20101, "PLAYER", "19", "20,0,0,0,0", "19", "-75,0,0,0,0", 0),
                buff(20102, "PLAYER", "19", "0,20,0,0,0", "19", "0,-75,0,0,0", 0),
                buff(20103, "PLAYER", "31", "10,0,0,0,0,0", "31", "-50,0,0,0,0,0", 0),
                buff(20104, "PLAYER", "34", "0.1", "34", "-0.5", 0),
                buff(20105, "GUARDIAN", "1", "-30,0,0,0,0", "1", "20,0,0,0,0", 0),
                buff(20106, "GUARDIAN", "1", "0,-30,0,0,0", "1", "0,20,0,0,0", 2),
                buff(20107, "PLAYER", "1", "25,0,0,0,0", "1", "-50,0,0,0,0", 0),
                buff(20108, "PLAYER", "1", "0,25,0,0,0", "1", "0,-50,0,0,0", 2),
                buff(20109, "PLAYER", "31", "25,0,0,0,0,0", "31", "-50,0,0,0,0,0", 0),
                buff(20110, "PLAYER", "1", "0,0,0,25,0", "1", "0,0,0,-50,0", 0),
                buff(20111, "PLAYER", "64", "10,10,10", "64", "-10,-10,-10", 0),
            ] + [buff(20112 + i, "PLAYER", "102", "%d,0,0,0,0,0" % e, "62", "%d,0,0,0,0,0,-20" % weak, 0)
                 # fire, water, earth, thunder, light, dark; the malus: the element that beats the bonus's one
                 for i, (e, weak) in enumerate([(1, 3), (2, 1), (3, 4), (4, 2), (5, 6), (6, 5)])] + [
                buff(20118, "PLAYER", "1", "15,0,0,0,0", "62", "1,2,3,4,5,6,-25", 0),
            ],
            # Invented: end-of-round rewards (the "chests"; the client does not read its chest
            # tables: delivered through the Presents box), by the guild's rank in the round.
            "round_rewards": [
                {"max_rank": 1, "zel": 1000000, "karma": 200000, "gems": 20},
                {"max_rank": 3, "zel": 500000, "karma": 100000, "gems": 10},
                {"max_rank": 10, "zel": 200000, "karma": 50000, "gems": 5},
                {"max_rank": 1000, "zel": 100000, "karma": 20000, "gems": 0},
            ],
            "quests": [
                quest(1001, False, "victories", 3, "Skirmisher", "Win 3 battles on the Raid Map.", 8, 5),
                quest(1002, False, "outposts", 2, "Outpost Raider", "Capture 2 Outposts.", 8003, 300),
                quest(1003, False, "boss", 1, "Guardian Slayer", "Defeat the rival Boss Guardian.", 8, 10),
                quest(1004, False, "bcp", 2000, "Conqueror", "Earn 2000 BCP.", 8003, 500),
                quest(2001, True, "outposts", 10, "Hold the Line", "Your room captures 10 Outposts.", 8, 10),
                quest(2002, True, "boss", 3, "Bring It Down", "Your room defeats the rival Boss Guardian 3 times.", 8, 20),
                quest(2003, True, "bcp", 10000, "War Effort", "Your room earns 10000 BCP.", 8003, 1000),
            ],
        },
    }
    with open(sys.argv[2], "w", encoding="utf-8") as f:
        json.dump(content, f, ensure_ascii=False, indent=1)
        f.write("\n")


if __name__ == "__main__":
    main()
