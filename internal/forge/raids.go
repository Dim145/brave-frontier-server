package forge

// Extension X8 (docs/intended-deviations.md): the original raids, served from
// <balance_root>/server/raids.json. The C++ server does not have this file: without it,
// nothing is read, nothing is logged, and raid battles stay those of the code (a wave of
// a story mission for the route, the design numbers for the bosses, no part loot).
//
//	{"format": 1,
//	 "quests": [
//	   {"mission_id": 7001, "name": "Electric Menace",
//	    "route": [{"name": "groupe", "monsters": [
//	        {"id": 44655, "name": "Ocypete", "unit_id": 40052, "position": "180:302",
//	         "hp": 15100, "atk": 1270, "def": 300, "ai_id": 20, "act_min": 2, "act_max": 2}]}],
//	    "bosses": [{"boss_id": 51800, "parts": [
//	        {"id": 218301, "name": "Tech Armor Beiorg", "element": 4,
//	         "hp": 26000000, "atk": 4500, "def": 3000, "ai_id": 860000001, "act_min": 3, "act_max": 3,
//	         "skills": [{"skill_id": 2000, "show_name": true}],
//	         "ailment_resists": {"poison": 100, "weak": 20, "sick": 100, "injury": 50, "curse": 100, "paralysis": 100}}]}]}],
//	 "drops": [
//	   {"boss_id": 10000, "parts": [
//	       {"monster_id": 210001,
//	        "guaranteed": [{"item_id": 10717, "count": 1}],
//	        "random": [{"item_id": 10600, "rate": 5000, "count": 1}]}]}]}
//
//   - quests: per raid mission, the route enemy groups (a route battle picks one) and
//     the parts of its bosses with their numbers, their AI and their skills;
//   - drops: per boss and per part, the guaranteed loot and the rolled loot (rate out of
//     10,000, independent rolls) of a destroyed part.
//
// The file is read at startup, after the archives (the AIs and units its monsters name must
// exist); a rejected file applies nothing. While the server runs (Go extension X23), it is read
// again when it changes or when the AIs change (CheckRaids): a file taken replaces the raids in
// service, a removed file gives back the server's own raids, a rejected file leaves the raids
// in service as they are. Only the server reads it: no client table depends on it (X21's
// client_raids.json is another file). Strict reading: unknown key
// rejected, 4 MiB at most, each mission, boss, part and item must exist in the live
// tables, and each battle is tried as a dry run before being taken.

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"strconv"
	"sync"

	"bfserver/internal/packets"
	"bfserver/internal/storage"
)

const (
	kMaxRaidsBytes        = 4 << 20
	kMaxRaidQuests        = 64
	kMaxRaidRouteGroups   = 64
	kMaxRaidGroupMonsters = 6 // the client's formations stop at 6
	kMaxRaidBossParts     = 8
	kMaxRaidDropBosses    = 512
	kMaxRaidDropLines     = 16
	kMaxRaidSkills        = 32
	kMaxRaidName          = 64
	kMaxRaidWireInt       = 2147483647 // hp, read as int32 by the client
	// KRaidDropRateBase: a loot rate reads out of 10,000.
	KRaidDropRateBase = 10000
	// KRaidDropMaxCount is the quantity of a loot line (the payDrops cap).
	KRaidDropMaxCount = 99
)

// RaidMonster is a monster from raids.json, a route enemy or a boss part.
type RaidMonster struct {
	ID   uint32
	Name string
	// UnitID is the unit that draws a route enemy; 0 for a boss part, which
	// RaidBossPartsMst draws.
	UnitID uint32
	// Position is "x:y" of a route enemy; empty for a part (the code places it).
	Position string
	// Element is 1 to 6 for a boss part; 0 for a route enemy (the unit's own).
	Element uint32
	Hp      uint32
	Atk     uint32
	Def     uint32
	AiID    uint32
	ActMin  uint32
	ActMax  uint32
	Skills  []packets.MonsterSkill
	Resists *packets.AilmentResists
}

// RaidGroup is a group of route enemies.
type RaidGroup struct {
	Name     string
	Monsters []RaidMonster
}

// RaidDropLine is a guaranteed loot; RaidRandomLine is a rolled loot, Rate out of 10,000.
type RaidDropLine struct {
	ItemID int32
	Count  int32
}

type RaidRandomLine struct {
	ItemID int32
	Rate   uint32
	Count  int32
}

// RaidPartDrops is the loot of a destroyed boss part.
type RaidPartDrops struct {
	Guaranteed []RaidDropLine
	Random     []RaidRandomLine
}

// RaidQuest is a quest from raids.json, for the admin.
type RaidQuest struct {
	MissionID   int32
	Name        string
	RouteGroups int
	Bosses      []int32
}

// Raids is what a raids.json asks for.
type Raids struct {
	// Quests are the quests, in file order.
	Quests []RaidQuest
	// Routes maps raid mission → route enemy groups (never empty for a key).
	Routes map[int32][]RaidGroup
	// Bosses maps boss → part monster → its numbers (all the parts of the boss).
	Bosses map[int32]map[uint32]RaidMonster
	// BossMission maps boss → the quest that describes it.
	BossMission map[int32]int32
	// Drops maps boss → part monster → its loot.
	Drops map[int32]map[uint32]RaidPartDrops
}

// RaidsParse is the verdict on a raids.json; Raids nil: the file is rejected (Error).
type RaidsParse struct {
	Raids *Raids
	Error string
}

// RaidsSource is what the raids.json reader consults. A nil field: that check is not
// done (tests of the reader alone).
type RaidsSource struct {
	// MissionBosses returns the bosses of a raid mission (RaidMissionBossMst); false: the
	// mission is not in RaidMissionMst.
	MissionBosses func(missionID int32) (bosses []int32, ok bool)
	// BossParts returns the parts of a boss (RaidBossPartsMst), monster → body; false: the
	// boss is not in RaidBossMst or has no part.
	BossParts func(bossID int32) (parts map[uint32]bool, ok bool)
	// Item: the item is in item_mst.
	Item func(itemID int32) bool
	// RouteProblem, BossProblem: the dry run of the battle as it would be served (the AIs,
	// units and skills exist); "": it would be served.
	RouteProblem func(missionID int32, group RaidGroup) string
	BossProblem  func(missionID, bossID int32, parts map[uint32]RaidMonster) string
}

// RaidsStatus is what startup (or the last reload, X23) did with raids.json.
type RaidsStatus struct {
	Present bool // the file existed at startup (at the last reload)
	Applied bool
	Sha256  string
	Error   string
	// Kept: rejected by a reload while the server ran (X23): the raids taken before stay in
	// service (Quests… are theirs).
	Kept        bool
	Reloaded    bool // the last read was a reload, not the startup
	Quests      int
	RouteGroups int
	Bosses      int // bosses described (part numbers)
	DropBosses  int // bosses that have loot
}

// raidsCheckMu: one CheckRaids at a time (the 2-s check and a reload asked for).
var raidsCheckMu sync.Mutex

var raidsState struct {
	sync.Mutex
	status  RaidsStatus
	applied *Raids
	// key: identity of the file at the last read (known false: absent); for CheckRaids.
	key   fileKey
	known bool
}

// GetRaidsStatus returns the raids.json status report from the startup or the last reload.
func GetRaidsStatus() RaidsStatus {
	raidsState.Lock()
	defer raidsState.Unlock()
	return raidsState.status
}

// RaidsApplied returns what startup took from raids.json; nil without a file, or with a
// rejected file: the raids stay those of the code.
func RaidsApplied() *Raids {
	raidsState.Lock()
	defer raidsState.Unlock()
	return raidsState.applied
}

// SetRaidsForTest sets (or removes, nil) the taken raids, for the tests of the packages
// that read them; returns a way to restore the previous state.
func SetRaidsForTest(r *Raids) (restore func()) {
	raidsState.Lock()
	before, beforeStatus := raidsState.applied, raidsState.status
	raidsState.applied = r
	raidsState.status = RaidsStatus{Present: r != nil, Applied: r != nil}
	raidsState.Unlock()
	return func() {
		raidsState.Lock()
		raidsState.applied, raidsState.status = before, beforeStatus
		raidsState.Unlock()
	}
}

// raids.json as written. Strict: an unknown key rejects the file; the pointers
// distinguish an absent key.
type rawRaidSkill struct {
	SkillID  *uint32 `json:"skill_id"`
	ShowName *bool   `json:"show_name"`
}

type rawRaidResists struct {
	Poison    *uint32 `json:"poison"`
	Weak      *uint32 `json:"weak"`
	Sick      *uint32 `json:"sick"`
	Injury    *uint32 `json:"injury"`
	Curse     *uint32 `json:"curse"`
	Paralysis *uint32 `json:"paralysis"`
}

type rawRaidMonster struct {
	ID       *uint32         `json:"id"`
	Name     *string         `json:"name"`
	UnitID   *uint32         `json:"unit_id"`
	Position *string         `json:"position"`
	Element  *uint32         `json:"element"`
	Hp       *uint32         `json:"hp"`
	Atk      *uint32         `json:"atk"`
	Def      *uint32         `json:"def"`
	AiID     *uint32         `json:"ai_id"`
	ActMin   *uint32         `json:"act_min"`
	ActMax   *uint32         `json:"act_max"`
	Skills   []rawRaidSkill  `json:"skills"`
	Resists  *rawRaidResists `json:"ailment_resists"`
}

type rawRaidGroup struct {
	Name     *string          `json:"name"`
	Monsters []rawRaidMonster `json:"monsters"`
}

type rawRaidBoss struct {
	BossID *int32           `json:"boss_id"`
	Parts  []rawRaidMonster `json:"parts"`
}

type rawRaidQuest struct {
	MissionID *int32         `json:"mission_id"`
	Name      string         `json:"name"`
	Route     []rawRaidGroup `json:"route"`
	Bosses    []rawRaidBoss  `json:"bosses"`
}

type rawRaidDropLine struct {
	ItemID *int32  `json:"item_id"`
	Rate   *uint32 `json:"rate"`
	Count  *int32  `json:"count"`
}

type rawRaidPartDrops struct {
	MonsterID  *uint32           `json:"monster_id"`
	Guaranteed []rawRaidDropLine `json:"guaranteed"`
	Random     []rawRaidDropLine `json:"random"`
}

type rawRaidBossDrops struct {
	BossID *int32             `json:"boss_id"`
	Parts  []rawRaidPartDrops `json:"parts"`
}

type rawRaids struct {
	Format *json.Number       `json:"format"`
	Quests []rawRaidQuest     `json:"quests"`
	Drops  []rawRaidBossDrops `json:"drops"`
}

// raidPosition: "x:y", the only form of BattleMonsterGroupMst.position.
func raidPosition(position string) bool {
	colon := -1
	for i := 0; i < len(position); i++ {
		switch c := position[i]; {
		case c == ':' && colon < 0 && i > 0:
			colon = i
		case c < '0' || c > '9':
			return false
		}
	}
	return colon > 0 && colon < len(position)-1 && len(position) <= 12
}

// raidMonster: a monster read strictly; part says whether it is a boss part (an
// element, neither unit nor position) or a route enemy (a unit and a position, no
// element).
func raidMonster(raw *rawRaidMonster, part bool) (RaidMonster, string) {
	var m RaidMonster
	if raw.ID == nil || *raw.ID == 0 {
		return m, "a monster needs an id above 0."
	}
	m.ID = *raw.ID
	who := "Monster " + strconv.FormatUint(uint64(m.ID), 10)
	if raw.Name == nil || *raw.Name == "" || len(*raw.Name) > kMaxRaidName {
		return m, who + " needs a name of 1 to " + strconv.Itoa(kMaxRaidName) + " bytes."
	}
	m.Name = *raw.Name
	for _, need := range []struct {
		v    *uint32
		name string
	}{{raw.Hp, "hp"}, {raw.Atk, "atk"}, {raw.Def, "def"}, {raw.AiID, "ai_id"}, {raw.ActMin, "act_min"}, {raw.ActMax, "act_max"}} {
		if need.v == nil {
			return m, who + " has no " + need.name + "."
		}
		if *need.v > kMaxRaidWireInt {
			return m, who + ": " + need.name + " is above " + strconv.Itoa(kMaxRaidWireInt) + "."
		}
	}
	m.Hp, m.Atk, m.Def, m.AiID, m.ActMin, m.ActMax = *raw.Hp, *raw.Atk, *raw.Def, *raw.AiID, *raw.ActMin, *raw.ActMax
	switch {
	case m.Hp < 1:
		return m, who + ": hp must be at least 1."
	case m.AiID == 0:
		return m, who + ": ai_id must be above 0."
	case m.ActMax < 1 || m.ActMin > m.ActMax:
		return m, who + ": act_min " + strconv.FormatUint(uint64(m.ActMin), 10) + " and act_max " +
			strconv.FormatUint(uint64(m.ActMax), 10) + " (act_max at least 1, act_min not above it)."
	}
	if part {
		if raw.UnitID != nil || raw.Position != nil {
			return m, who + " is a boss part: it takes no unit_id and no position (RaidBossPartsMst draws it)."
		}
		if raw.Element == nil || *raw.Element < 1 || *raw.Element > 6 {
			return m, who + " is a boss part: it needs an element from 1 to 6."
		}
		m.Element = *raw.Element
	} else {
		if raw.Element != nil {
			return m, who + " is a route enemy: its element is its unit's, element is not taken."
		}
		if raw.UnitID == nil || *raw.UnitID == 0 {
			return m, who + " is a route enemy: it needs a unit_id."
		}
		if raw.Position == nil || !raidPosition(*raw.Position) {
			return m, who + " is a route enemy: it needs a position \"x:y\"."
		}
		m.UnitID, m.Position = *raw.UnitID, *raw.Position
	}
	if len(raw.Skills) > kMaxRaidSkills {
		return m, who + " has " + strconv.Itoa(len(raw.Skills)) + " skills, at most " + strconv.Itoa(kMaxRaidSkills) + "."
	}
	for _, s := range raw.Skills {
		if s.SkillID == nil || *s.SkillID == 0 || s.ShowName == nil {
			return m, who + ": a skill needs a skill_id above 0 and show_name."
		}
		m.Skills = append(m.Skills, packets.MonsterSkill{SkillID: packets.U32Int(*s.SkillID), ShowName: *s.ShowName})
	}
	if r := raw.Resists; r != nil {
		six := []*uint32{r.Poison, r.Weak, r.Sick, r.Injury, r.Curse, r.Paralysis}
		for _, v := range six {
			if v == nil || *v > 100 {
				return m, who + ": ailment_resists needs poison, weak, sick, injury, curse and paralysis, each from 0 to 100."
			}
		}
		m.Resists = &packets.AilmentResists{Poison: packets.U32Int(*six[0]), Weak: packets.U32Int(*six[1]),
			Sick: packets.U32Int(*six[2]), Injury: packets.U32Int(*six[3]), Curse: packets.U32Int(*six[4]),
			Paralysis: packets.U32Int(*six[5])}
	}
	return m, ""
}

// ParseRaids reads a raids.json strictly, validated against src.
func ParseRaids(text []byte, src RaidsSource) RaidsParse {
	fail := func(msg string) RaidsParse { return RaidsParse{Error: msg} }
	var raw rawRaids
	dec := json.NewDecoder(bytes.NewReader(text))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return fail("raids.json does not read: " + err.Error() + ".")
	}
	if _, err := dec.Token(); err != io.EOF {
		return fail("raids.json must be a single JSON object.")
	}
	if raw.Format == nil || raw.Format.String() != "1" {
		return fail("format must be 1.")
	}
	if len(raw.Quests) == 0 && len(raw.Drops) == 0 {
		return fail("raids.json names no quest and no drop: remove the file instead.")
	}
	if len(raw.Quests) > kMaxRaidQuests {
		return fail(strconv.Itoa(len(raw.Quests)) + " quests, at most " + strconv.Itoa(kMaxRaidQuests) + ".")
	}
	if len(raw.Drops) > kMaxRaidDropBosses {
		return fail("drops for " + strconv.Itoa(len(raw.Drops)) + " bosses, at most " + strconv.Itoa(kMaxRaidDropBosses) + ".")
	}
	out := &Raids{Routes: map[int32][]RaidGroup{}, Bosses: map[int32]map[uint32]RaidMonster{},
		BossMission: map[int32]int32{}, Drops: map[int32]map[uint32]RaidPartDrops{}}
	seenQuest := map[int32]bool{}
	for qi := range raw.Quests {
		q := &raw.Quests[qi]
		if q.MissionID == nil || *q.MissionID <= 0 {
			return fail("quests: a quest needs a mission_id above 0.")
		}
		mission := *q.MissionID
		who := "Quest " + strconv.Itoa(int(mission))
		if seenQuest[mission] {
			return fail(who + " is listed twice.")
		}
		seenQuest[mission] = true
		if len(q.Name) > kMaxRaidName {
			return fail(who + ": name is longer than " + strconv.Itoa(kMaxRaidName) + " bytes.")
		}
		var missionBosses []int32
		if src.MissionBosses != nil {
			bosses, ok := src.MissionBosses(mission)
			if !ok {
				return fail(who + " is not a raid mission (RaidMissionMst).")
			}
			missionBosses = bosses
		}
		if len(q.Route) == 0 && len(q.Bosses) == 0 {
			return fail(who + " has no route group and no boss.")
		}
		if len(q.Route) > kMaxRaidRouteGroups {
			return fail(who + " has " + strconv.Itoa(len(q.Route)) + " route groups, at most " + strconv.Itoa(kMaxRaidRouteGroups) + ".")
		}
		info := RaidQuest{MissionID: mission, Name: q.Name, RouteGroups: len(q.Route)}
		for gi := range q.Route {
			g := &q.Route[gi]
			label := who + ", route group " + strconv.Itoa(gi+1)
			if g.Name == nil || len(*g.Name) > kMaxRaidName {
				return fail(label + " needs a name of at most " + strconv.Itoa(kMaxRaidName) + " bytes.")
			}
			if len(g.Monsters) < 1 || len(g.Monsters) > kMaxRaidGroupMonsters {
				return fail(label + " has " + strconv.Itoa(len(g.Monsters)) + " monsters (1 to " + strconv.Itoa(kMaxRaidGroupMonsters) + ").")
			}
			group := RaidGroup{Name: *g.Name}
			seen := map[uint32]bool{}
			for mi := range g.Monsters {
				m, why := raidMonster(&g.Monsters[mi], false)
				if why != "" {
					return fail(label + ": " + why)
				}
				// Two enemies of a group share their monster row: the same id twice would
				// write two MonsterMst rows with the same key.
				if seen[m.ID] {
					return fail(label + " lists monster " + strconv.FormatUint(uint64(m.ID), 10) + " twice.")
				}
				seen[m.ID] = true
				group.Monsters = append(group.Monsters, m)
			}
			if src.RouteProblem != nil {
				if why := src.RouteProblem(mission, group); why != "" {
					return fail(label + " would not start: " + why)
				}
			}
			out.Routes[mission] = append(out.Routes[mission], group)
		}
		for bi := range q.Bosses {
			b := &q.Bosses[bi]
			if b.BossID == nil || *b.BossID <= 0 {
				return fail(who + ": a boss needs a boss_id above 0.")
			}
			boss := *b.BossID
			label := who + ", boss " + strconv.Itoa(int(boss))
			if _, dup := out.Bosses[boss]; dup {
				return fail("Boss " + strconv.Itoa(int(boss)) + " is described twice.")
			}
			if src.MissionBosses != nil {
				found := false
				for _, id := range missionBosses {
					found = found || id == boss
				}
				if !found {
					return fail(label + " is not a boss of this mission (RaidMissionBossMst).")
				}
			}
			if len(b.Parts) < 1 || len(b.Parts) > kMaxRaidBossParts {
				return fail(label + " has " + strconv.Itoa(len(b.Parts)) + " parts (1 to " + strconv.Itoa(kMaxRaidBossParts) + ").")
			}
			parts := map[uint32]RaidMonster{}
			for pi := range b.Parts {
				m, why := raidMonster(&b.Parts[pi], true)
				if why != "" {
					return fail(label + ": " + why)
				}
				if _, dup := parts[m.ID]; dup {
					return fail(label + " lists part " + strconv.FormatUint(uint64(m.ID), 10) + " twice.")
				}
				parts[m.ID] = m
			}
			if src.BossParts != nil {
				known, ok := src.BossParts(boss)
				if !ok {
					return fail(label + " has no parts in RaidBossPartsMst.")
				}
				for id := range parts {
					if _, isPart := known[id]; !isPart {
						return fail(label + ": monster " + strconv.FormatUint(uint64(id), 10) + " is not one of its parts (RaidBossPartsMst).")
					}
				}
				// A half-described boss would mix the capture and the code's numbers.
				if len(parts) != len(known) {
					return fail(label + " names " + strconv.Itoa(len(parts)) + " of its " + strconv.Itoa(len(known)) + " parts: every part is needed.")
				}
			}
			if src.BossProblem != nil {
				if why := src.BossProblem(mission, boss, parts); why != "" {
					return fail(label + " would not start: " + why)
				}
			}
			out.Bosses[boss] = parts
			out.BossMission[boss] = mission
			info.Bosses = append(info.Bosses, boss)
		}
		out.Quests = append(out.Quests, info)
	}
	for di := range raw.Drops {
		d := &raw.Drops[di]
		if d.BossID == nil || *d.BossID <= 0 {
			return fail("drops: an entry needs a boss_id above 0.")
		}
		boss := *d.BossID
		label := "Drops of boss " + strconv.Itoa(int(boss))
		if _, dup := out.Drops[boss]; dup {
			return fail(label + " are listed twice.")
		}
		var known map[uint32]bool
		if src.BossParts != nil {
			parts, ok := src.BossParts(boss)
			if !ok {
				return fail(label + ": the boss has no parts in RaidBossPartsMst.")
			}
			known = parts
		}
		if len(d.Parts) < 1 || len(d.Parts) > kMaxRaidBossParts {
			return fail(label + " name " + strconv.Itoa(len(d.Parts)) + " parts (1 to " + strconv.Itoa(kMaxRaidBossParts) + ").")
		}
		byPart := map[uint32]RaidPartDrops{}
		for pi := range d.Parts {
			p := &d.Parts[pi]
			if p.MonsterID == nil || *p.MonsterID == 0 {
				return fail(label + ": a part needs a monster_id above 0.")
			}
			part := *p.MonsterID
			partLabel := label + ", part " + strconv.FormatUint(uint64(part), 10)
			if _, dup := byPart[part]; dup {
				return fail(partLabel + " is listed twice.")
			}
			if known != nil {
				if _, isPart := known[part]; !isPart {
					return fail(partLabel + " is not one of the boss's parts (RaidBossPartsMst).")
				}
			}
			if len(p.Guaranteed)+len(p.Random) == 0 {
				return fail(partLabel + " names no drop.")
			}
			if len(p.Guaranteed) > kMaxRaidDropLines || len(p.Random) > kMaxRaidDropLines {
				return fail(partLabel + " has more than " + strconv.Itoa(kMaxRaidDropLines) + " guaranteed or random drops.")
			}
			var drops RaidPartDrops
			line := func(l *rawRaidDropLine, random bool) string {
				if l.ItemID == nil || *l.ItemID <= 0 || l.Count == nil {
					return partLabel + ": a drop needs an item_id above 0 and a count."
				}
				if *l.Count < 1 || *l.Count > KRaidDropMaxCount {
					return partLabel + ": count " + strconv.Itoa(int(*l.Count)) + " of item " + strconv.Itoa(int(*l.ItemID)) +
						" (1 to " + strconv.Itoa(KRaidDropMaxCount) + ")."
				}
				if src.Item != nil && !src.Item(*l.ItemID) {
					return partLabel + ": item " + strconv.Itoa(int(*l.ItemID)) + " is not in item_mst."
				}
				if !random {
					if l.Rate != nil {
						return partLabel + ": a guaranteed drop takes no rate."
					}
					drops.Guaranteed = append(drops.Guaranteed, RaidDropLine{ItemID: *l.ItemID, Count: *l.Count})
					return ""
				}
				if l.Rate == nil || *l.Rate < 1 || *l.Rate > KRaidDropRateBase {
					return partLabel + ": a random drop needs a rate from 1 to " + strconv.Itoa(KRaidDropRateBase) + "."
				}
				drops.Random = append(drops.Random, RaidRandomLine{ItemID: *l.ItemID, Rate: *l.Rate, Count: *l.Count})
				return ""
			}
			for li := range p.Guaranteed {
				if why := line(&p.Guaranteed[li], false); why != "" {
					return fail(why)
				}
			}
			for li := range p.Random {
				if why := line(&p.Random[li], true); why != "" {
					return fail(why)
				}
			}
			byPart[part] = drops
		}
		out.Drops[boss] = byPart
	}
	return RaidsParse{Raids: out}
}

// ValidateRaids returns the verdict raids.json would get at startup on these bytes
// (LoadRaidsAtBoot), without reading anything but src or recording anything.
func ValidateRaids(b []byte, src RaidsSource) RaidsParse {
	if len(b) > kMaxRaidsBytes {
		return RaidsParse{Error: "raids.json is " + strconv.Itoa(len(b)) + " bytes; at most 4 MiB is read."}
	}
	return ParseRaids(b, src)
}

// routeGroups returns the number of route groups of a taken raids.json.
func (r *Raids) routeGroups() int {
	n := 0
	for _, groups := range r.Routes {
		n += len(groups)
	}
	return n
}

// LoadRaidsAtBoot reads <balance_root>/server/raids.json at startup, and records
// the status report. nil without a root, without a file, or for a rejected file: the
// raids then stay those of the code. Without a file, nothing is logged.
func LoadRaidsAtBoot(src RaidsSource) *Raids {
	var status RaidsStatus
	var applied *Raids
	defer func() {
		raidsState.Lock()
		raidsState.status, raidsState.applied = status, applied
		raidsState.Unlock()
	}()
	root := BalanceRoot()
	if root == "" {
		return nil
	}
	path := filepath.Join(root, "server", "raids.json")
	key, known := statKey(path)
	raidsState.Lock()
	raidsState.key, raidsState.known = key, known
	raidsState.Unlock()
	if !isRegularFile(path) {
		return nil
	}
	status.Present = true
	const kept = " Raids keep the server's own battles and drops"
	b, err := storage.ReadFile(path)
	if err != nil {
		status.Error = "The file could not be read: " + err.Error()
		logger().Warn("forge: raids.json REJECTED: " + status.Error + ";" + kept)
		return nil
	}
	status.Sha256 = Sha256Hex(b)
	p := ValidateRaids(b, src)
	if p.Raids == nil {
		status.Error = p.Error
		logger().Warn("forge: raids.json REJECTED: " + p.Error + kept)
		return nil
	}
	applied = p.Raids
	status.Applied = true
	status.Quests, status.RouteGroups = len(applied.Quests), applied.routeGroups()
	status.Bosses, status.DropBosses = len(applied.Bosses), len(applied.Drops)
	logger().Info("forge: raids.json taken: " + strconv.Itoa(status.Quests) + " quest(s) with " +
		strconv.Itoa(status.RouteGroups) + " route group(s) and " + strconv.Itoa(status.Bosses) +
		" boss(es), drops for " + strconv.Itoa(status.DropBosses) + " boss(es)")
	return applied
}

// CheckRaids reads server/raids.json again (Go extension X23) if it changed since the last read
// (identity: inode, size, dates; on S3 the ETag), or if force (the AIs changed: the battles are
// checked against them). A file taken replaces the raids in service; a removed file gives back
// the server's own raids, as at a restart; a rejected file leaves the raids in service as they
// are (status Kept, the error logged). Returns whether the raids in service changed. Without
// balance_root: nothing.
func CheckRaids(src RaidsSource, force bool) bool {
	raidsCheckMu.Lock()
	defer raidsCheckMu.Unlock()
	root := BalanceRoot()
	if root == "" {
		return false
	}
	path := filepath.Join(root, "server", "raids.json")
	key, known := statKey(path)
	raidsState.Lock()
	same := known == raidsState.known && key == raidsState.key
	before, prev := raidsState.applied, raidsState.status
	raidsState.key, raidsState.known = key, known
	raidsState.Unlock()
	if same && (!force || !known) {
		return false
	}
	set := func(status RaidsStatus, applied *Raids) {
		status.Reloaded = true
		raidsState.Lock()
		raidsState.status, raidsState.applied = status, applied
		raidsState.Unlock()
	}
	if !known {
		set(RaidsStatus{}, nil)
		if prev.Present {
			logger().Info("forge: raids.json removed: raids keep the server's own battles and drops")
		}
		return before != nil
	}
	status := RaidsStatus{Present: true}
	keep := func(why string) bool {
		status.Error = why
		if before != nil {
			status.Kept = true
			status.Quests, status.RouteGroups = prev.Quests, prev.RouteGroups
			status.Bosses, status.DropBosses = prev.Bosses, prev.DropBosses
			logger().Warn("forge: raids.json REJECTED: " + why + " The raids taken before stay in service.")
		} else {
			logger().Warn("forge: raids.json REJECTED: " + why + " Raids keep the server's own battles and drops")
		}
		set(status, before)
		return false
	}
	b, err := storage.ReadFile(path)
	if err != nil {
		return keep("The file could not be read: " + err.Error() + ";")
	}
	status.Sha256 = Sha256Hex(b)
	if status.Sha256 == prev.Sha256 && prev.Applied && !force {
		set(prev, before) // same bytes (rewritten as is): nothing changes
		return false
	}
	p := ValidateRaids(b, src)
	if p.Raids == nil {
		return keep(p.Error)
	}
	status.Applied = true
	status.Quests, status.RouteGroups = len(p.Raids.Quests), p.Raids.routeGroups()
	status.Bosses, status.DropBosses = len(p.Raids.Bosses), len(p.Raids.Drops)
	set(status, p.Raids)
	logger().Info("forge: raids.json reloaded: " + strconv.Itoa(status.Quests) + " quest(s) with " +
		strconv.Itoa(status.RouteGroups) + " route group(s) and " + strconv.Itoa(status.Bosses) +
		" boss(es), drops for " + strconv.Itoa(status.DropBosses) + " boss(es)")
	return true
}
