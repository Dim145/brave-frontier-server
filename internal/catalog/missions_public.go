package catalog

// Page of a mission on the public site (batch 132b, docs/web/public-site.md): where it is,
// what it costs, its Vortex day, the units it lets you capture (the chance per encounter)
// and those its first clear gives. Everything comes from the "where to get it" index
// (units_obtain.go), seen at the requested instant: a mission the game hides (no battle,
// tutorial, closed by a rules.json window) has no page.

import (
	"sort"
	"time"
)

// MissionUnit is a unit of a mission: its capture chance per encounter, or the number the
// first clear gives.
type MissionUnit struct {
	Unit    int32
	Percent int32
	First   bool  // captured for certain until the player's first clear
	After   int32 // First: the chance from then on, 0: never again
	Count   int32
}

// MissionInfo is the page of a mission.
type MissionInfo struct {
	Mission Mission
	Place   string // the area and the dungeon
	Vortex  bool
	Keyed   bool // in the Vortex, opened by a key
	OffDay  bool // in the Vortex, not open today
	// Captures: the best chance first; Rewards: the first clear.
	Captures []MissionUnit
	Rewards  []MissionUnit
}

// MissionInfo returns mission id at instant t; false if the site does not show it.
func (s *Snapshot) MissionInfo(id int32, t time.Time) (MissionInfo, bool) {
	e := s.obtainEval(t)
	f, ok := e.shown(id)
	if !ok {
		return MissionInfo{}, false
	}
	m, ok := s.Mission(id)
	if !ok {
		return MissionInfo{}, false
	}
	info := MissionInfo{Mission: m, Place: s.place(m), Vortex: f.vortex, Keyed: f.keyed, OffDay: e.offDay(f)}
	for unit, list := range e.x.captures {
		for _, c := range list {
			if c.mission == id {
				info.Captures = append(info.Captures, MissionUnit{Unit: unit, Percent: c.percent, First: c.first, After: c.after})
				break
			}
		}
	}
	for unit, list := range e.x.rewards {
		for _, r := range list {
			if r.Kind == RewardFirstClear && r.Mission == id {
				info.Rewards = append(info.Rewards, MissionUnit{Unit: unit, Count: max(r.Count, 1)})
				break
			}
		}
	}
	sort.Slice(info.Captures, func(i, j int) bool {
		a, b := info.Captures[i], info.Captures[j]
		if a.Percent != b.Percent {
			return a.Percent > b.Percent
		}
		return a.Unit < b.Unit
	})
	sort.Slice(info.Rewards, func(i, j int) bool { return info.Rewards[i].Unit < info.Rewards[j].Unit })
	return info, true
}
