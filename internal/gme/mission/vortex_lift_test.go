package mission

// Intended deviation E52: the Vortex areas that will close come up to the root (vortex_lift.go).

import (
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// liftCache: categories 100 (areas 110, 120, 130) and 200 (area 210) at the root. 110 holds
// 100200 and 210 holds 100210, both open on Wednesdays only; 120 holds 100000, always open;
// 130 holds 100220 (Wednesdays) and 100230 (always open). Category 200 also holds 100240,
// always open, directly: the client never lists it while 200 has areas.
func liftCache(t *testing.T) (*cache.ServerCache, []packets.AreaMst) {
	t.Helper()
	c := newCache(t)
	always := permitsOf(100000, 100230, 100240)
	for _, area := range []int32{100, 110, 120, 130, 200, 210} {
		always.Areas.Insert(area)
	}
	setCacheField(t, c, "vortexPermits", always)
	var days [7]cache.TopologyPermits
	days[2] = permitsOf(100200, 100210, 100220)
	setCacheField(t, c, "vortexDayPermits", days)
	setCacheField(t, c, "dungeonMst", []packets.DungeonMst{
		{DungeonID: 100000, AreaID: 120}, {DungeonID: 100200, AreaID: 110}, {DungeonID: 100210, AreaID: 210},
		{DungeonID: 100220, AreaID: 130}, {DungeonID: 100230, AreaID: 130},
		{DungeonID: 100240, AreaID: 200},
	})
	under := func(p string) *string { return &p }
	areas := []packets.AreaMst{
		{AreaID: 100, DisplayOrder: 60},
		{AreaID: 110, ParentAreaID: under("100"), DisplayOrder: 20171221},
		{AreaID: 120, ParentAreaID: under("100"), DisplayOrder: 20150402},
		{AreaID: 130, ParentAreaID: under("100"), DisplayOrder: 20170101},
		{AreaID: 200, ParentAreaID: under("0"), DisplayOrder: 50},
		{AreaID: 210, ParentAreaID: under("200"), DisplayOrder: 20180215},
	}
	return c, areas
}

func TestLiftClosingAreas(t *testing.T) {
	c, areas := liftCache(t)
	zone := time.FixedZone("UTC-8", -8*3600)
	wednesday := time.Date(2026, 12, 9, 15, 0, 0, 0, zone)

	type tile struct {
		id, parent int32
		order      int32
	}
	tiles := func(table []packets.AreaMst) []tile {
		var out []tile
		for i := range table {
			out = append(out, tile{int32(table[i].AreaID), parentOf(&table[i]), int32(table[i].DisplayOrder)})
		}
		return out
	}
	check := func(name string, got []packets.AreaMst, n, wantN int, want []tile) {
		t.Helper()
		if g := tiles(got); n != wantN || len(g) != len(want) {
			t.Errorf("%s: %d lifted, %v; want %d, %v", name, n, g, wantN, want)
		} else {
			for i := range want {
				if g[i] != want[i] {
					t.Errorf("%s: %v; want %v", name, g, want)
					break
				}
			}
		}
	}

	// Wednesday: 110 and 210 close at midnight and come up to the root, the newer event
	// first; 200 is left without areas and goes, its own open dungeon notwithstanding; 130
	// keeps a dungeon that does not close; 100 keeps 120 and 130.
	got, n := liftClosingAreas(c, areas, nil, nil, wednesday.Unix(), wednesday, false)
	check("wednesday", got, n, 2, []tile{
		{100, 0, 60}, {110, 0, 89999}, {120, 100, 20150402}, {130, 100, 20170101}, {210, 0, 90000},
	})
	if tiles(areas)[1] != (tile{110, 100, 20171221}) || len(areas) != 6 {
		t.Errorf("source table changed: %v", tiles(areas))
	}

	// The dungeon that does not close hidden by rules.json: 130 comes up too.
	hidden := util.NewSortedSet[int32]()
	hidden.Insert(100230)
	got, n = liftClosingAreas(c, areas, nil, &hidden, wednesday.Unix(), wednesday, false)
	check("hidden", got, n, 3, []tile{
		{100, 0, 60}, {110, 0, 89999}, {120, 100, 20150402}, {130, 0, 89998}, {210, 0, 90000},
	})

	// Thursday: nothing of the rotation is open; a Sandbox account has every day, so nothing
	// closes. The table comes back as it is.
	thursday := wednesday.AddDate(0, 0, 1)
	for name, sandboxed := range map[string]bool{"thursday": false, "sandbox": true} {
		at := thursday
		if sandboxed {
			at = wednesday
		}
		got, n = liftClosingAreas(c, areas, nil, nil, at.Unix(), at, sandboxed)
		if n != 0 || len(got) != len(areas) || &got[0] != &areas[0] {
			t.Errorf("%s: %d lifted, %v", name, n, tiles(got))
		}
	}
}
