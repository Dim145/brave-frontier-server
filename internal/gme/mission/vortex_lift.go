package mission

// Intended deviation E52, continued: the time-limited Vortex areas come up to the root.
//
// Below the root of the Vortex the client shows no countdown on an area's tile, and an area
// with a single dungeon opens straight on its quests (emulator, 2026-12-12): an event filed
// in a category never showed the time it had left. The original game put its time-limited
// events at the root. So, in the area table that UserInfo sends, an area under a category
// whose every dungeon open now will close (vortexCloses: day rotation, rules.json windows)
// moves to the root while it is open, at the top of the list; it goes back to its
// category when it closes and opens again (the table is sent at each login). A category
// that this leaves without areas leaves the table too.

import (
	"slices"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// liftedOrderTop is the display order of the first lifted area: above the other root tiles
// (the root is sorted largest first) and below Parade Garden's 99999 (internal/cache), which
// the client draws last anyway (emulator, 2026-12-12).
const liftedOrderTop = 90000

func parentOf(area *packets.AreaMst) int32 {
	if area.ParentAreaID == nil {
		return 0
	}
	id, n, ec := util.FromCharsInt32(*area.ParentAreaID)
	if ec != util.FromCharsOK || n != len(*area.ParentAreaID) {
		return 0
	}
	return id
}

// LiftClosingVortexAreas returns the area table with the Vortex areas that will close moved
// to the root (see above), and how many moved. areas is not changed. hiddenDungeons, which
// may be nil, are the dungeons that rules.json hides now: they do not count as open.
func LiftClosingVortexAreas(c *cache.ServerCache, areas []packets.AreaMst, rules *forge.RulesSnapshot,
	hiddenDungeons *util.SortedSet[int32], now int64, sandboxed bool) ([]packets.AreaMst, int) {
	return liftClosingAreas(c, areas, rules, hiddenDungeons, now, time.Unix(now, 0).In(gme.LocalZone()), sandboxed)
}

func liftClosingAreas(c *cache.ServerCache, areas []packets.AreaMst, rules *forge.RulesSnapshot,
	hiddenDungeons *util.SortedSet[int32], now int64, local time.Time, sandboxed bool) ([]packets.AreaMst, int) {
	weekdayIndex := (int(local.Weekday()) + 6) % 7
	closes := vortexCloses(c, rules, now, local, weekdayIndex, sandboxed)
	if len(closes) == 0 {
		return areas, 0
	}

	// The Vortex dungeons open now, by area.
	always := c.VortexPermits()
	openNow := func(id int32) bool {
		if hiddenDungeons != nil && hiddenDungeons.Contains(id) {
			return false
		}
		if permitHasDungeon(always, id) {
			return true
		}
		if !sandboxed {
			return permitHasDungeon(c.VortexDayPermits(weekdayIndex), id)
		}
		for day := 0; day < 7; day++ {
			if permitHasDungeon(c.VortexDayPermits(day), id) {
				return true
			}
		}
		return false
	}
	open := map[int32][]int32{} // area -> its dungeons open now
	for _, d := range c.DungeonMst() {
		id, area := int32(d.DungeonID), int32(d.AreaID)
		if always.Areas.Contains(area) && openNow(id) {
			open[area] = append(open[area], id)
		}
	}

	inTable := map[int32]*packets.AreaMst{}
	for i := range areas {
		inTable[int32(areas[i].AreaID)] = &areas[i]
	}
	var lift []int32
	for i := range areas {
		area := &areas[i]
		id, parent := int32(area.AreaID), parentOf(area)
		if parent == 0 || !always.Areas.Contains(id) || inTable[parent] == nil || len(open[id]) == 0 {
			continue
		}
		closing := true
		for _, d := range open[id] {
			// An area that a rotation of rules.json reaches stays in its category (X34): the
			// Travellers series and the collaborations change every period, they are not events.
			if _, ok := closes[d]; !ok || (rules != nil && rules.InRotation(d)) {
				closing = false
				break
			}
		}
		if closing {
			lift = append(lift, id)
		}
	}
	if len(lift) == 0 {
		return areas, 0
	}
	// Among themselves, the lifted areas keep the order of their display_order (largest
	// first, the newest event for the dated ones), then of their id.
	slices.SortFunc(lift, func(a, b int32) int {
		if oa, ob := inTable[a].DisplayOrder, inTable[b].DisplayOrder; oa != ob {
			return int(ob) - int(oa)
		}
		return int(a) - int(b)
	})
	order := map[int32]int32{}
	for rank, id := range lift {
		order[id] = int32(liftedOrderTop - rank)
	}

	root := "0"
	categories := map[int32]bool{}
	out := slices.Clone(areas)
	for i := range out {
		if p := parentOf(&out[i]); p != 0 {
			categories[p] = true
		}
		if o, ok := order[int32(out[i].AreaID)]; ok {
			out[i].ParentAreaID = &root
			out[i].DisplayOrder = packets.I32Str(o)
		}
	}
	// A Vortex category left with no area goes, then its own category if that empties it in
	// turn. Its own dungeons do not keep it: the client lists the areas of a category or its
	// dungeons, never both, so they were never shown while it had areas (forge.HiddenFor).
	for {
		children := map[int32]int{}
		for i := range out {
			if p := parentOf(&out[i]); p != 0 {
				children[p]++
			}
		}
		emptied := false
		out = slices.DeleteFunc(out, func(a packets.AreaMst) bool {
			id := int32(a.AreaID)
			drop := categories[id] && always.Areas.Contains(id) && children[id] == 0
			emptied = emptied || drop
			return drop
		})
		if !emptied {
			break
		}
	}
	return out, len(lift)
}
