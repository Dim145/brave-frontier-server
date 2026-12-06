package summon

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// preloadOn sets the switch on for the test, and back on afterwards (server default).
func preloadOn(t *testing.T) {
	t.Helper()
	SetPreloadTiles(true)
	t.Cleanup(func() { SetPreloadTiles(true) })
}

// Intended deviation (E43): on the oracle data, in the week of the GachaList dump, the three
// featured gates of the next week are announced at the end of the rail, closed until Monday;
// the week's tiles do not change and nothing more opens; switch off: the C++ rail.
func TestAppendPreloadTilesE43(t *testing.T) {
	useOracle(t)
	freezeClock(t, oracleGachaListAt)
	preloadOn(t)

	week := gme.GameWeekAt(oracleGachaListAt)
	next := FeaturedGates(week + 1)
	if want := []uint32{18850, 12810, 15480}; !slices.Equal(next, want) {
		t.Fatalf("FeaturedGates(week + 1) = %v, expected %v", next, want)
	}

	rail := util.DeepCopy(theCache().GachaListRsp().GachaCategories)
	ApplyWeeklyRail(&rail, oracleGachaListAt, false)
	before := util.DeepCopy(rail)
	AppendPreloadTiles(&rail, oracleGachaListAt)

	// The week's tiles, featured ones included, do not change.
	if len(rail) != len(before)+3 || !reflect.DeepEqual(rail[:len(before)], before) {
		t.Fatalf("rail: %d tiles, the first %d changed: %+v", len(rail), len(before), rail)
	}
	start := packets.DatetimeUnix(gme.GameWeekStart(week+1) * 1000)
	end := packets.DatetimeUnix(gme.GameWeekStart(week+2) * 1000)
	for i, tile := range rail[len(before):] {
		want := packets.GachaCategory{
			ID:          packets.I32Str(KFirstPreloadTile + int32(i)),
			Img:         GateArt(next[i]),
			DispOrder:   packets.I32Int(int32(len(before) + 1 + i)),
			GachaIDList: utoa(next[i]),
			StartDate:   start,
			EndDate:     end,
		}
		if tile != want {
			t.Errorf("announced tile %d = %+v, expected %+v", i, tile, want)
		}
	}
	if rail[len(before)].Img != "top_banner_trigun_week1_2020.png" || rail[len(before)+1].Img != "tile_kof_bfr1.png" {
		t.Errorf("images: %q, %q", rail[len(before)].Img, rail[len(before)+1].Img)
	}

	// Only the next week: nothing from the week after.
	for _, gate := range FeaturedGates(week + 2) {
		for _, tile := range rail {
			if tile.GachaIDList == utoa(gate) {
				t.Errorf("gate %d of week + 2 announced", gate)
			}
		}
	}
	// Nothing opens: an announced gate cannot be pulled before its week; those of the
	// current week stay pullable.
	for _, gate := range next {
		if IsOnSummonRail(gate, false) || IsFeaturedNow(gate, oracleGachaListAt) {
			t.Errorf("announced gate %d pullable before its week", gate)
		}
	}
	for _, gate := range FeaturedGates(week) {
		if !IsOnSummonRail(gate, false) {
			t.Errorf("gate %d of the week closed", gate)
		}
	}

	// On Monday, the featured tiles carry the images downloaded in advance.
	monday := gme.GameWeekStart(week + 1)
	railMonday := util.DeepCopy(theCache().GachaListRsp().GachaCategories)
	ApplyWeeklyRail(&railMonday, monday, false)
	for i, gate := range next {
		tile := railMonday[slices.IndexFunc(railMonday, func(c packets.GachaCategory) bool {
			return int32(c.ID) == gRotation.slotTiles[i]
		})]
		if tile.GachaIDList != utoa(gate) || tile.Img != rail[len(before)+i].Img || tile.StartDate != 0 {
			t.Errorf("Monday, tile %d: %+v", int32(tile.ID), tile)
		}
	}

	// Sandbox rail: the same three tiles.
	sandbox := util.DeepCopy(theCache().GachaListRsp().GachaCategories)
	ApplyWeeklyRail(&sandbox, oracleGachaListAt, true)
	n := len(sandbox)
	AppendPreloadTiles(&sandbox, oracleGachaListAt)
	if len(sandbox) != n+3 || sandbox[n].GachaIDList != "18850" {
		t.Errorf("rail Sandbox: %+v", sandbox[n:])
	}

	// Switch off: the C++ rail, byte for byte.
	SetPreloadTiles(false)
	off := util.DeepCopy(before)
	AppendPreloadTiles(&off, oracleGachaListAt)
	if !reflect.DeepEqual(off, before) {
		t.Errorf("BF_GACHA_PRELOAD=false: %+v", off)
	}
}

// Intended deviation (E43), limits: a gate featured this week is not announced a second
// time, nor is an image already carried by a tile, nor an image missing on the server (one
// line in the log); a taken id is skipped, the order follows the last tile; without a
// rotation, nothing.
func TestAppendPreloadTilesLimitsE43(t *testing.T) {
	useOracle(t)
	preloadOn(t)
	savedRotation, savedFirst, savedPool := gRotation, gFirstWeek, gPoolGates
	t.Cleanup(func() { gRotation, gFirstWeek, gPoolGates = savedRotation, savedFirst, savedPool })

	now := oracleGachaListAt
	week := gme.GameWeekAt(now)
	// Four gates over three slots: the next week takes back two gates of this one (week:
	// 8020, 18530, 8560; next: 16920, 8020, 18530).
	gRotation = rotationFile{firstWeek: "x", graceSeconds: 900, defaultArt: "def.png", afterTile: 3,
		slotTiles: []int32{21, 22, 23},
		pool:      []rotationGate{{8020, "a.png"}, {18530, "b.png"}, {8560, "c.png"}, {16920, "d.png"}}}
	gFirstWeek = week
	gPoolGates = map[uint32]bool{8020: true, 18530: true, 8560: true, 16920: true}
	if got := FeaturedGates(week + 1); !slices.Equal(got, []uint32{16920, 8020, 18530}) {
		t.Fatalf("next week %v", got)
	}

	rail := []packets.GachaCategory{
		{ID: 1, Img: "top.png", DispOrder: 1, GachaIDList: "11960"},
		{ID: 21, Img: "a.png", DispOrder: 4, GachaIDList: "8020"},
		{ID: 22, Img: "b.png", DispOrder: 5, GachaIDList: "18530"},
		{ID: 23, Img: "c.png", DispOrder: 6, GachaIDList: "8560"},
		{ID: packets.I32Str(KFirstPreloadTile), Img: "sel.png", DispOrder: 43, GachaIDList: "20187"},
	}
	before := util.DeepCopy(rail)
	AppendPreloadTiles(&rail, now)
	want := append(util.DeepCopy(before), packets.GachaCategory{
		ID: packets.I32Str(KFirstPreloadTile + 1), Img: "d.png", DispOrder: 44, GachaIDList: "16920",
		StartDate: packets.DatetimeUnix(gme.GameWeekStart(week+1) * 1000),
		EndDate:   packets.DatetimeUnix(gme.GameWeekStart(week+2) * 1000),
	})
	if !reflect.DeepEqual(rail, want) {
		t.Errorf("a single announced tile, id 9202, order 44:\n%+v\nexpected\n%+v", rail, want)
	}

	// Image missing on the server (existence check set by cmd/bfserver): nothing, and a single
	// log line for this image, even at every GachaList. Present: the tile comes back.
	logs := captureLogs(t)
	preloadMissing.Clear()
	t.Cleanup(func() {
		SetPreloadImageCheck(nil)
		preloadMissing.Clear()
	})
	SetPreloadImageCheck(func(name string) bool { return name != "d.png" })
	for range 2 {
		rail = util.DeepCopy(before)
		AppendPreloadTiles(&rail, now)
		if !reflect.DeepEqual(rail, before) {
			t.Errorf("image missing: %+v", rail[len(before):])
		}
	}
	warned := 0
	for _, m := range logs.Messages() {
		if strings.Contains(m, "E43: image missing") {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("image missing: %d lines in the log, expected 1", warned)
	}
	SetPreloadImageCheck(func(string) bool { return true })
	rail = util.DeepCopy(before)
	AppendPreloadTiles(&rail, now)
	if !reflect.DeepEqual(rail, want) {
		t.Errorf("image present: %+v", rail[len(before):])
	}
	SetPreloadImageCheck(nil)

	// The image of 16920 is already on the rail (default image, like featured 8560): nothing.
	gRotation.pool[2].art, gRotation.pool[3].art = "", ""
	rail = util.DeepCopy(before)
	rail[3].Img = "def.png"
	same := util.DeepCopy(rail)
	AppendPreloadTiles(&rail, now)
	if !reflect.DeepEqual(rail, same) {
		t.Errorf("image already carried: %+v", rail[len(same):])
	}

	// Without a rotation: nothing.
	gRotation, gPoolGates = rotationFile{}, map[uint32]bool{}
	rail = util.DeepCopy(before)
	AppendPreloadTiles(&rail, now)
	if !reflect.DeepEqual(rail, before) {
		t.Errorf("without rotation: %+v", rail[len(before):])
	}
}
