package mission

// Intended deviation E54 (docs/intended-deviations.md): the areas inside a Vortex category
// in display order.
//
// The client sorts the root of the Vortex by display_order (XuJL4pc5, largest first), but
// lists the areas of a category in the order of the area table that UserInfo sends
// (emulator, 2026-12-12): by id, then the rows an overlay adds. display_order counted for
// nothing there, and an overlay cannot move a row. So the rows of the Vortex areas that sit
// under a category are put in display order, largest first, then by id, in the places
// those rows held: every other row of the table keeps its place.

import (
	"cmp"
	"slices"

	"bfserver/internal/packets"
)

// vortexLand is the land of the Vortex.
const vortexLand = 99

// SortVortexSubAreas returns the area table with the areas under a Vortex category in
// display order. The table given is never changed: when the order is already right, it is
// returned as is, otherwise a copy.
func SortVortexSubAreas(areas []packets.AreaMst) []packets.AreaMst {
	var places []int
	for i := range areas {
		if int32(areas[i].LandID) == vortexLand && parentOf(&areas[i]) != 0 {
			places = append(places, i)
		}
	}
	byOrder := func(a, b packets.AreaMst) int {
		if c := cmp.Compare(int32(b.DisplayOrder), int32(a.DisplayOrder)); c != 0 {
			return c
		}
		return cmp.Compare(int32(a.AreaID), int32(b.AreaID))
	}
	rows := make([]packets.AreaMst, len(places))
	for k, i := range places {
		rows[k] = areas[i]
	}
	if slices.IsSortedFunc(rows, byOrder) {
		return areas
	}
	slices.SortStableFunc(rows, byOrder)
	out := slices.Clone(areas)
	for k, i := range places {
		out[i] = rows[k]
	}
	return out
}
