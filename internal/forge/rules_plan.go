package forge

// The plan of rules.json over a period (batch V5, the admin's "Vortex calendar" page and the
// vortex_calendar MCP tool): when the windows and rotations open each dungeon and summon gate
// they reach. The game decides with the same functions (IsOpen, the levels of HiddenFor and
// of the countdown); the plan only walks from one boundary to the next. Unlock rules (quests
// cleared) depend on the player and are left out; windows on a single quest close the quest,
// not its dungeon, and are left out too.

import "slices"

// Stretch is an open stretch, [From, To) in Unix seconds.
type Stretch struct {
	From, To int64
}

// PlanRow is a dungeon or a gate that rules.json reaches, and when it is open in the period.
type PlanRow struct {
	Gate     bool     // a summon gate; otherwise a Vortex dungeon
	ID       int32    // the dungeon or the gate
	Area     int32    // a dungeon's area (0 for a gate)
	Parent   int32    // the area's parent category (0 at the root or unknown)
	Rules    []string // the windows and rotations that reach it (rotation entries by rotation id)
	Kinds    []string // dates, weekly, daily, monthly, yearly, rotation (sorted)
	Open     []Stretch
	Featured bool // featured during the period (X35): open for its week whatever its windows
}

// RotationPeriod is a period of a rotation and the items of its pool open in it.
type RotationPeriod struct {
	K        int64
	From, To int64
	Items    []int // indices in the pool
}

// planStepCap bounds the boundaries walked for one row (a daily window over a year has
// about 730).
const planStepCap = 20000

// dungeonLevels returns the levels that reach a dungeon: its windows and its area's, then
// their rotation entries.
func (s *RulesSnapshot) dungeonLevels(dungeonID int32) [][]int {
	var levels [][]int
	area := areaOfDungeon(dungeonID)
	for _, level := range []struct {
		index ruleIndex
		id    int32
	}{{s.dungeonSchedules, dungeonID}, {s.areaSchedules, area}, {s.dungeonRotations, dungeonID}, {s.areaRotations, area}} {
		if list, ok := level.index[level.id]; ok && level.id != 0 {
			levels = append(levels, list)
		}
	}
	return levels
}

func (s *RulesSnapshot) gateLevels(gateID int32) [][]int {
	var levels [][]int
	for _, index := range []ruleIndex{s.gateSchedules, s.gateRotations} {
		if list, ok := index[gateID]; ok {
			levels = append(levels, list)
		}
	}
	return levels
}

// DungeonOpenAt reports whether the windows and rotations of rules.json leave a dungeon open
// at t: every level that reaches it (its own, its area's, their rotations) is open, or the
// dungeon is featured that week (X35).
func (s *RulesSnapshot) DungeonOpenAt(dungeonID int32, t int64) bool {
	if s == nil {
		return true
	}
	if featured, _ := featuredAt(t); featured.Contains(dungeonID) {
		return true
	}
	return s.levelsOpen(s.dungeonLevels(dungeonID), t)
}

// GateOpenAt reports whether the windows and rotations of rules.json leave a gate open at t.
func (s *RulesSnapshot) GateOpenAt(gateID int32, t int64) bool {
	if s == nil {
		return true
	}
	return s.levelsOpen(s.gateLevels(gateID), t)
}

// stretches walks [from, to) from boundary to boundary and returns where open holds.
func (s *RulesSnapshot) stretches(levels [][]int, open func(int64) bool, extra []int64, from, to int64) []Stretch {
	var edges []int64
	for _, level := range levels {
		for _, i := range level {
			edges = append(edges, Boundaries(&s.Schedules[i], from, to)...)
		}
	}
	edges = append(edges, extra...)
	slices.Sort(edges)
	edges = slices.Compact(edges)
	if len(edges) > planStepCap {
		edges = edges[:planStepCap]
	}
	var out []Stretch
	start, was := from, open(from)
	for _, t := range edges {
		if t <= from || t >= to {
			continue
		}
		if now := open(t); now != was {
			if was {
				out = append(out, Stretch{start, t})
			}
			start, was = t, now
		}
	}
	if was {
		out = append(out, Stretch{start, to})
	}
	return out
}

// featuredEdges returns the ends of the featured weeks (X35) in (from, to), and whether the
// dungeon is featured at some point of the period.
func featuredEdges(dungeonID int32, from, to int64) ([]int64, bool) {
	var edges []int64
	featured := false
	for t, step := from, 0; t < to && step < 600; step++ {
		set, ends := featuredAt(t)
		featured = featured || set.Contains(dungeonID)
		if ends <= t {
			break
		}
		if ends < to {
			edges = append(edges, ends)
		}
		t = ends
	}
	return edges, featured
}

// ruleKinds returns the kinds of the windows of the levels, and their ids (a rotation
// entry under its rotation's id).
func (s *RulesSnapshot) ruleKinds(levels [][]int) ([]string, []string) {
	kinds, ids := map[string]bool{}, map[string]bool{}
	for _, level := range levels {
		for _, i := range level {
			rule := &s.Schedules[i]
			if r := rule.Rotation; r != nil {
				kinds["rotation"] = true
				ids[r.Rotation] = true
				continue
			}
			ids[rule.ID] = true
			if rule.Open != nil || rule.Close != nil {
				kinds["dates"] = true
			}
			for kind, has := range map[string]bool{"weekly": len(rule.Weekly) > 0, "daily": len(rule.Daily) > 0,
				"monthly": len(rule.Monthly) > 0, "yearly": len(rule.Yearly) > 0} {
				if has {
					kinds[kind] = true
				}
			}
		}
	}
	keys := func(m map[string]bool) []string {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	return keys(kinds), keys(ids)
}

// Plan returns, for [from, to), every Vortex dungeon and every summon gate that the windows
// and rotations of rules.json reach (a dungeon also through its area), with its open
// stretches: dungeons by area then id, then gates by id.
func (s *RulesSnapshot) Plan(from, to int64) []PlanRow {
	if s == nil || to <= from {
		return nil
	}
	idx := mapIndex()
	dungeons := map[int32]bool{}
	for _, index := range []ruleIndex{s.dungeonSchedules, s.dungeonRotations} {
		for d := range index {
			dungeons[d] = true
		}
	}
	for _, index := range []ruleIndex{s.areaSchedules, s.areaRotations} {
		for area := range index {
			for _, d := range idx.dungeonsByArea[area] {
				dungeons[d] = true
			}
		}
	}
	var out []PlanRow
	for d := range dungeons {
		levels := s.dungeonLevels(d)
		if len(levels) == 0 {
			continue
		}
		edges, featured := featuredEdges(d, from, to)
		row := PlanRow{ID: d, Area: areaOfDungeon(d), Featured: featured,
			Open: s.stretches(levels, func(t int64) bool { return s.DungeonOpenAt(d, t) }, edges, from, to)}
		row.Parent = idx.areaParent[row.Area]
		row.Kinds, row.Rules = s.ruleKinds(levels)
		out = append(out, row)
	}
	gates := map[int32]bool{}
	for _, index := range []ruleIndex{s.gateSchedules, s.gateRotations} {
		for g := range index {
			gates[g] = true
		}
	}
	for g := range gates {
		levels := s.gateLevels(g)
		row := PlanRow{Gate: true, ID: g, Open: s.stretches(levels, func(t int64) bool { return s.GateOpenAt(g, t) }, nil, from, to)}
		row.Kinds, row.Rules = s.ruleKinds(levels)
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b PlanRow) int {
		switch {
		case a.Gate != b.Gate:
			if a.Gate {
				return 1
			}
			return -1
		case a.Area != b.Area:
			return int(a.Area) - int(b.Area)
		}
		return int(a.ID) - int(b.ID)
	})
	return out
}

// RotationPeriods returns n periods of a rotation from the one that holds now, with the
// items of the pool open in each; nil when the rotation is unknown.
func (s *RulesSnapshot) RotationPeriods(id string, now int64, n int) []RotationPeriod {
	r := s.RotationOf(id)
	if r == nil || len(r.Pool) == 0 || n <= 0 {
		return nil
	}
	entries := r.entries()
	slot := entries[0].Rotation
	first := slot.Period(now)
	out := make([]RotationPeriod, 0, n)
	for k := first; k < first+int64(n); k++ {
		p := RotationPeriod{K: k, From: slot.Start(k), To: slot.Start(k + 1)}
		for i := range entries {
			if entries[i].Rotation.OpenIn(k) {
				p.Items = append(p.Items, i)
			}
		}
		out = append(out, p)
	}
	return out
}
