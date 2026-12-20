package summon

import (
	"reflect"
	"slices"
	"testing"

	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// padAll pads every image for the test, and switches the padder off afterwards.
func padAll(t *testing.T) {
	t.Helper()
	SetFirstTilePadder(func(img string) string { return "bftop84_" + img })
	t.Cleanup(func() { SetFirstTilePadder(nil) })
}

// Intended deviation (E60): the first tile the client shows is the open tile with the lowest
// display order; only its image changes.
func TestPadFirstTileE60(t *testing.T) {
	const now = 1_800_000_000
	ms := func(s int64) packets.DatetimeUnix { return packets.DatetimeUnix(s * 1000) }
	tile := func(id int32, img string, order int32, start, end int64) packets.GachaCategory {
		return packets.GachaCategory{ID: packets.I32Str(id), Img: img, DispOrder: packets.I32Int(order), StartDate: ms(start), EndDate: ms(end)}
	}
	rail := []packets.GachaCategory{
		tile(9201, "next.png", 1, now+3600, now+7*86400), // announced (E43): not open yet
		tile(5, "closed.png", 1, 0, now),                 // closed at now
		tile(2, "honor.png", 3, 0, 2147483647),
		tile(21, "featured.png", 2, 0, 2147483647),
		tile(22, "featured2.png", 2, 0, 2147483647), // same order: the first in the list wins
	}
	if i := FirstTileIndex(rail, now); i != 3 {
		t.Fatalf("FirstTileIndex = %d, expected 3", i)
	}
	if i := FirstTileIndex(rail[:2], now); i != -1 {
		t.Fatalf("FirstTileIndex without an open tile = %d", i)
	}
	if i := FirstTileIndex(nil, now); i != -1 {
		t.Fatalf("FirstTileIndex(nil) = %d", i)
	}

	// No padder (BF_TILE_PAD=false): nothing changes.
	before := util.DeepCopy(rail)
	PadFirstTile(&rail, now)
	if !reflect.DeepEqual(rail, before) {
		t.Fatalf("without a padder: %+v", rail)
	}

	padAll(t)
	rail = append(rail, tile(9301, "other.png", 9, 0, 2147483647)) // 9301 taken: 9302 and up
	before = util.DeepCopy(rail)
	PadFirstTile(&rail, now)
	if len(rail) != len(before)+4 {
		t.Fatalf("%d tiles, expected %d: %+v", len(rail), len(before)+4, rail)
	}
	for i := range before {
		want := before[i]
		if i == 3 {
			want.Img = "bftop84_featured.png"
		}
		if rail[i] != want {
			t.Errorf("tile %d: %+v, expected %+v", i, rail[i], want)
		}
	}
	// Announced, never open: the next open tiles in display order (featured2, honor, other),
	// then the tile not open yet (next); not the closed one.
	for i, img := range []string{"featured2.png", "honor.png", "other.png", "next.png"} {
		got := rail[len(before)+i]
		src := before[slices.IndexFunc(before, func(c packets.GachaCategory) bool { return c.Img == img })]
		want := packets.GachaCategory{ID: packets.I32Str(9302 + int32(i)), Img: "bftop84_" + img, DispOrder: packets.I32Int(10 + int32(i)),
			GachaIDList: src.GachaIDList, StartDate: kNeverOpen, EndDate: kUnixEndOfTime}
		if got != want {
			t.Errorf("announced tile %d: %+v, expected %+v", i, got, want)
		}
	}
	if FirstTileIndex(rail, now) != 3 {
		t.Error("an announced tile is open")
	}

	// An image the padder keeps (large banner) is not announced; nor twice the same variant.
	SetFirstTilePadder(func(img string) string {
		if img == "honor.png" {
			return "bftop84_honor.png"
		}
		return img
	})
	rail = []packets.GachaCategory{tile(1, "large.png", 1, 0, 2147483647), tile(2, "honor.png", 2, 0, 2147483647),
		tile(3, "honor.png", 3, 0, 2147483647), tile(4, "large2.png", 4, 0, 2147483647)}
	PadFirstTile(&rail, now)
	if len(rail) != 5 || rail[0].Img != "large.png" || rail[4].Img != "bftop84_honor.png" || rail[4].ID != 9301 {
		t.Errorf("large banner first: %+v", rail)
	}
	var empty []packets.GachaCategory
	PadFirstTile(&empty, now) // no tile: nothing to do
	if len(empty) != 0 {
		t.Error("tiles added to an empty rail")
	}
}

// On the oracle rail of the GachaList dump, announced tiles included: the first tile is the
// first of the week's rail.
func TestPadFirstTileOracleE60(t *testing.T) {
	useOracle(t)
	freezeClock(t, oracleGachaListAt)
	preloadOn(t)
	rail := util.DeepCopy(theCache().GachaListRsp().GachaCategories)
	ApplyWeeklyRail(&rail, oracleGachaListAt, false)
	first := rail[0]
	AppendPreloadTiles(&rail, oracleGachaListAt)
	if i := FirstTileIndex(rail, oracleGachaListAt); i != 0 || rail[i].ID != first.ID {
		t.Fatalf("first tile: index %d, tile %v; expected tile %v", i, rail[max(i, 0)].ID, first.ID)
	}
}
