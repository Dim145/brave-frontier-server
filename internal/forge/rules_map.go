package forge

// Port of forge/RulesMap.hpp and RulesMap.cpp: the map and the units against which the
// rules are checked and expanded (cache data, fixed after startup, overlays applied),
// indexed once on first use (C++ static).

import (
	"strconv"
	"sync"

	"bfserver/internal/util"
)

type missionFacts struct {
	dungeon int32
	area    int32
	name    string
}

type dungeonFacts struct {
	area int32
	typ  int32
}

// mapIndexData is rules_map::MapIndex.
type mapIndexData struct {
	missions       map[int32]missionFacts
	dungeons       map[int32]dungeonFacts
	areas          map[int32]bool
	categoryAreas  map[int32]bool    // the parent sHMai2ZG of another area
	areaParent     map[int32]int32   // area -> its category, for the areas the client sees
	childAreas     map[int32][]int32 // category -> its areas that the client sees
	dungeonsByArea map[int32][]int32
	units          map[int32]UnitFacts
	lineRoot       map[int32]int32 // evolution line, union-find root
}

var mapIndexOnce struct {
	sync.Mutex
	built *mapIndexData
}

// findRoot returns the union-find root, without path compression.
func findRoot(parent map[int32]int32, id int32) int32 {
	if _, ok := parent[id]; !ok {
		parent[id] = id
	}
	for parent[id] != id {
		id = parent[id]
	}
	return id
}

func buildIndex() *mapIndexData {
	out := &mapIndexData{missions: map[int32]missionFacts{}, dungeons: map[int32]dungeonFacts{},
		areas: map[int32]bool{}, categoryAreas: map[int32]bool{}, areaParent: map[int32]int32{},
		childAreas: map[int32][]int32{}, dungeonsByArea: map[int32][]int32{},
		units: map[int32]UnitFacts{}, lineRoot: map[int32]int32{}}
	c := sources.cache()
	// The Vortex areas the cache keeps from the client (empty, duplicates) count as hidden
	// sub-areas: a category left with those alone is empty.
	var serverHidden *util.SortedSet[int32]
	if h, ok := c.(interface {
		VortexHiddenAreas() *util.SortedSet[int32]
	}); ok {
		serverHidden = h.VortexHiddenAreas()
	}
	for _, m := range c.MissionMst() {
		out.missions[int32(m.ID)] = missionFacts{int32(m.DungeonID), int32(m.AreaID), m.NameKey}
	}
	for _, d := range c.DungeonMst() {
		out.dungeons[int32(d.DungeonID)] = dungeonFacts{int32(d.AreaID), int32(d.DungeonType)}
		out.dungeonsByArea[int32(d.AreaID)] = append(out.dungeonsByArea[int32(d.AreaID)], int32(d.DungeonID))
	}
	for _, a := range c.AreaMst() {
		out.areas[int32(a.AreaID)] = true
		if a.ParentAreaID == nil || *a.ParentAreaID == "" {
			continue
		}
		v, n, ec := util.FromCharsInt32(*a.ParentAreaID)
		if ec == util.FromCharsOK && n == len(*a.ParentAreaID) && v != 0 {
			out.categoryAreas[v] = true
			if serverHidden == nil || !serverHidden.Contains(int32(a.AreaID)) {
				out.areaParent[int32(a.AreaID)] = v
				out.childAreas[v] = append(out.childAreas[v], int32(a.AreaID))
			}
		}
	}
	for _, u := range c.UnitMst() {
		out.units[int32(u.ID)] = UnitFacts{Element: int32(u.Element), Cost: int32(u.Cost), Name: u.UnitName,
			Rarity: int32(u.Rarity), MaxHp: int32(u.MaxHp), MaxAtk: int32(u.MaxAtk), MaxDef: int32(u.MaxDef),
			MaxRec: int32(u.MaxRec)}
	}
	parent := map[int32]int32{}
	for _, e := range c.UnitEvoMst() {
		if e.UnitID <= 0 || e.EvoUnitID <= 0 {
			continue
		}
		a := findRoot(parent, int32(e.UnitID))
		b := findRoot(parent, int32(e.EvoUnitID))
		if a != b {
			parent[max(a, b)] = min(a, b)
		}
	}
	for id := range parent {
		out.lineRoot[id] = 0
	}
	for id := range out.lineRoot {
		out.lineRoot[id] = findRoot(parent, id)
	}
	return out
}

// mapIndex is rules_map::mapIndex().
func mapIndex() *mapIndexData {
	mapIndexOnce.Lock()
	defer mapIndexOnce.Unlock()
	if mapIndexOnce.built == nil {
		mapIndexOnce.built = buildIndex()
	}
	return mapIndexOnce.built
}

// missionsOf is rules_map::missionsOf: the mission_mst quests of a dungeon
// (missionsByDungeon), or false.
func missionsOf(dungeonID int32) ([]int32, bool) {
	return sources.cache().MissionsByDungeon().Get(dungeonID)
}

// areaOfDungeon is rules_map::areaOfDungeon: the area of a dungeon, or 0.
func areaOfDungeon(dungeonID int32) int32 {
	if d, ok := mapIndex().dungeons[dungeonID]; ok {
		return d.area
	}
	return 0
}

// expand is rules_map::expand: the quests and dungeons that a rule's targets cover,
// named ones and everything they contain.
func expand(t Targets, missions, dungeons *util.SortedSet[int32]) {
	idx := mapIndex()
	for _, m := range t.Missions {
		missions.Insert(m)
	}
	named := append([]int32(nil), t.Dungeons...)
	for _, area := range t.Areas {
		if list, ok := idx.dungeonsByArea[area]; ok {
			named = append(named, list...)
		}
	}
	for _, dungeon := range named {
		dungeons.Insert(dungeon)
		if list, ok := missionsOf(dungeon); ok {
			for _, m := range list {
				missions.Insert(m)
			}
		}
	}
}

// lineOf is rules_map::lineOf: the whole evolution line of the unit (unit_evo_mst, both
// ways), or the unit alone.
func lineOf(unitID int32) util.SortedSet[int32] {
	roots := mapIndex().lineRoot
	root, ok := roots[unitID]
	if !ok {
		return util.NewSortedSet(unitID)
	}
	out := util.NewSortedSet[int32]()
	for id, r := range roots {
		if r == root {
			out.Insert(id)
		}
	}
	return out
}

// MissionName is forge::missionName: the name of the mission in the server's
// mission_mst, or "quest <id>".
func MissionName(missionID int32) string {
	m, ok := mapIndex().missions[missionID]
	if !ok || m.name == "" {
		return "quest " + strconv.Itoa(int(missionID))
	}
	return m.name
}

// MissionDungeonType is forge::missionDungeonType: the dungeon_type of the mission's
// dungeon (2 Trial Zone, 8 Strategy Zone, 9 Battle Hall), or 0.
func MissionDungeonType(missionID int32) int32 {
	idx := mapIndex()
	m, ok := idx.missions[missionID]
	if !ok {
		return 0
	}
	if d, ok := idx.dungeons[m.dungeon]; ok {
		return d.typ
	}
	return 0
}

// TrialDeckRange is forge::trialDeckRange: the trial squads (user_trial_decks, numbers
// inclusive) that fight a trial mission, or false for a quest played with a normal
// squad. The client names its normal squad in Z0Y4RoD7 even for a trial: the trial is
// recognised by its dungeon_type.
func TrialDeckRange(missionID int32) (first, last int32, ok bool) {
	switch MissionDungeonType(missionID) {
	case 2: // Trial Zone: the three trial squads
		return 0, 2, true
	case 8: // Strategy Zone
		return 99, 99, true
	case 9: // Battle Hall (Ep3)
		return 10, 10, true
	}
	return 0, 0, false
}

// GetUnitFacts is forge::unitFacts: the unit_mst data of a unit, or false for a unit
// the game does not have.
func GetUnitFacts(unitID int32) (UnitFacts, bool) {
	u, ok := mapIndex().units[unitID]
	return u, ok
}

// ElementName is forge::elementName: element 1..6 as the game names it.
func ElementName(element int32) string {
	names := [...]string{"Fire", "Water", "Earth", "Thunder", "Light", "Dark"}
	if element >= 1 && element <= 6 {
		return names[element-1]
	}
	return "unknown"
}
