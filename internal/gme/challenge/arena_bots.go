package challenge

// Generated Arena bots (Go extension X27, docs/intended-deviations.md, docs/web/challenges.md):
// with server/arena_bots.json enabled (internal/forge/arena_bots.go), the Arena composes its
// bots as the Colosseum does, instead of drawing one of the two npc_mst bots. A bot is five
// units of the pool (ordinary units of the chosen rarities, with an AI and a BB in the unit
// archive), at a share of the player's level and a share of their stats, under a name of the
// list. Its id carries a seed and an element, so the squad the Matching screen shows is the one
// ArenaBattleStart builds again (unless the settings change in between).

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/archive"
	"bfserver/internal/forge"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// kArenaGenPrefix: a generated bot, "ARENABOTX" + 8 hexadecimal digits of seed + its element
// (0: any). It starts with kArenaBotPrefix: the rest of the Arena treats it as a bot.
const kArenaGenPrefix = kArenaBotPrefix + "X"

// kArenaBotSquad: the units of an Arena squad.
const kArenaBotSquad = 5

// kArenaBotNames: the bots' names when the file gives none.
var kArenaBotNames = [...]string{
	"Akras Recruit", "Wandering Summoner", "Imperial Cadet", "Bariura Mercenary",
	"Lizerial Duelist", "Elgaia Knight", "Ishgria Hunter", "Agni Fencer",
	"Sama Ranger", "Palmyna Guard", "Atharva Scout", "Randall Sentry",
}

// arenaStrongAgainst[e]: the element strong against e (1 fire, 2 water, 3 earth, 4 thunder, 5 light,
// 6 dark).
var arenaStrongAgainst = [7]int32{0, 2, 4, 1, 3, 6, 5}

// IsGeneratedBotID reports a generated bot id.
func (arenaNS) IsGeneratedBotID(userID string) bool {
	return strings.HasPrefix(userID, kArenaGenPrefix)
}

// arenaBotPool returns the units a generated bot may field with these settings, by id; element
// 0: any element.
func arenaBotPool(s forge.ArenaBots, element int32) []*packets.UnitMst {
	var pool []*packets.UnitMst
	units := theCache().UnitMst()
	// Read as is, without Lookup's copy and its error for each unit the archive lacks: the
	// pool is built at each search.
	records := archive.UnitArchiverInstance().Givable()
	for i := range units {
		u := &units[i]
		rarity := int32(u.Rarity)
		if int32(u.Kind) != 0 || rarity < s.RarityMin || rarity > s.RarityMax || int32(u.AiID) <= 0 {
			continue
		}
		if element != 0 && int32(u.Element) != element {
			continue
		}
		if record, ok := records[archive.UnitID(uint32(int32(u.ID)))]; ok && record.BbID != "" {
			pool = append(pool, u)
		}
	}
	slices.SortFunc(pool, func(a, b *packets.UnitMst) int { return cmp.Compare(int32(a.ID), int32(b.ID)) })
	switch s.Style {
	case forge.ArenaBotStyleOffensive, forge.ArenaBotStyleDefensive:
		// The best third (five at least), by ATK or by HP + DEF at max level; ties by id.
		score := func(u *packets.UnitMst) int64 {
			if s.Style == forge.ArenaBotStyleOffensive {
				return int64(u.MaxAtk)
			}
			return int64(u.MaxHp) + int64(u.MaxDef)
		}
		slices.SortStableFunc(pool, func(a, b *packets.UnitMst) int { return cmp.Compare(score(b), score(a)) })
		pool = pool[:min(len(pool), max(kArenaBotSquad, len(pool)/3))]
	}
	return pool
}

// GeneratedBotID draws a generated bot for a player whose leader is the unit leaderUnitID ("":
// none): a random seed, and the element the settings ask for. "": the pool has fewer than five
// units, the caller keeps the npc_mst bots.
func (arenaNS) GeneratedBotID(s forge.ArenaBots, leaderUnitID string) string {
	element := int32(0)
	switch s.Elements {
	case forge.ArenaBotElementsMono:
		var fits []int32
		for e := int32(1); e <= 6; e++ {
			if len(arenaBotPool(s, e)) >= kArenaBotSquad {
				fits = append(fits, e)
			}
		}
		if len(fits) > 0 {
			element = fits[util.RandomUInt(0, uint32(len(fits)-1))]
		}
	case forge.ArenaBotElementsCounter:
		if leader := findUnitMst(Atoi(leaderUnitID)); leader != nil {
			if e := int32(leader.Element); e >= 1 && e <= 6 && len(arenaBotPool(s, arenaStrongAgainst[e])) >= kArenaBotSquad {
				element = arenaStrongAgainst[e]
			}
		}
	}
	if element == 0 && len(arenaBotPool(s, 0)) < kArenaBotSquad {
		return ""
	}
	seed := util.RandomUInt(0, ^uint32(0))
	return fmt.Sprintf("%s%08x%d", kArenaGenPrefix, seed, element)
}

// generatedBotSnapshot builds the generated bot userID against an attacker of this level and
// these points; nil: not a generated id, or the pool no longer has five units.
func generatedBotSnapshot(userID string, attackerLevel, attackerPoints int32) *ArenaSnapshot {
	rest := strings.TrimPrefix(userID, kArenaGenPrefix)
	if len(rest) != 9 {
		return nil
	}
	seed, err := strconv.ParseUint(rest[:8], 16, 32)
	element := int32(rest[8] - '0')
	if err != nil || element < 0 || element > 6 {
		return nil
	}
	s, _ := forge.GetArenaBots()
	pool := arenaBotPool(s, element)
	if len(pool) < kArenaBotSquad {
		return nil
	}
	// Seeded by the id (the C++ standard engine, internal/util): the same id, the same squad.
	g := util.NewMT19937(uint32(seed))
	intn := func(n int) int { return int(g.Uint32() % uint32(n)) }
	for i := 0; i < kArenaBotSquad; i++ {
		j := i + intn(len(pool)-i)
		pool[i], pool[j] = pool[j], pool[i]
	}

	teamLevel := min(max(attackerLevel, 1), 100)
	unitLevel := max(teamLevel*s.LevelPct/100, 1)
	scale := func(unit ArenaJsonObject, key string) {
		unit[key] = itoa(int32(int64(Atoi(unit[key])) * int64(s.StatsPct) / 100))
	}
	var units, party []ArenaJsonObject
	snap := newArenaSnapshot()
	for i, mst := range pool[:kArenaBotSquad] {
		userUnitID := itoa(int32(900001 + i))
		unit := Arena.MstUnitRow(int32(mst.ID), unitLevel, userUnitID)
		if unit == nil {
			return nil
		}
		unit["P_UNIT_TYPE_ID"] = itoa(int32(1 + intn(5)))
		for _, key := range []string{"P_HP", "P_ATK", "P_DEF", "P_HEL"} {
			scale(unit, key)
		}
		units = append(units, unit)
		memberType := "1"
		if i == 0 {
			memberType = "0"
			snap.LeaderUnitID = itoa(int32(mst.ID))
			snap.LeaderLv = Atoi(unit["P_LV"])
		}
		party = append(party, ArenaJsonObject{
			"P_USER_UNIT_ID": userUnitID,
			"P_MEMBER_TYPE":  memberType,
			"P_DISPORDER":    itoa(int32(i)),
		})
	}

	names := s.Names
	if len(names) == 0 {
		names = kArenaBotNames[:]
	}
	snap.UserID = userID
	snap.Name = names[intn(len(names))]
	snap.Level = teamLevel
	snap.Points = max(0, attackerPoints+int32(intn(201))-100)
	snap.RankID = Arena.RankForPoints(snap.Points)
	snap.IsBot = true
	snap.Team = WriteJSONObject(ArenaJsonObject{
		"P_USER_ID":        userID,
		"P_FRIEND_MESSAGE": "",
		"P_LV":             itoa(teamLevel),
		"P_GUILD_ID":       "",
	})
	snap.Party = WriteJSONObjects(party)
	snap.Units = WriteJSONObjects(units)
	return &snap
}
