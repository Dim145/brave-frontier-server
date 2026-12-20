package summon

// Intended deviation (E60, docs/intended-deviations.md): the first tile of the rail keeps its
// top under the Back bar.
//
// The client draws the top 84 rows (of a 600-pixel-wide tile) of the first tile of the summon
// list under the Back bar. The official large banners leave those rows transparent; every other
// tile starts its frame at row 0 and loses them (internal/tileband). GachaList therefore sends,
// for the first tile the client shows, the name of a padded variant that the content store
// generates (the same image with the missing transparent rows on top). Only that tile: in the
// middle of the list, tiles are stacked by their height, and a padded one would leave a gap.
//
// BF_TILE_PAD (cmd/bfserver/settings.go) disables it: GachaList becomes the C++ one again.

import (
	"cmp"
	"slices"
	"sync/atomic"

	"bfserver/internal/packets"
)

// firstTile: the image name to send for the first tile (tileband.Padder.FirstTile); nil: off.
var firstTile atomic.Pointer[func(img string) string]

// SetFirstTilePadder sets the padder of the first tile (BF_TILE_PAD); nil: off.
func SetFirstTilePadder(f func(img string) string) {
	if f == nil {
		firstTile.Store(nil)
		return
	}
	firstTile.Store(&f)
}

// FirstTileIndex returns the index of the tile the client shows first: among the tiles open
// at now (the client shows a tile from its start date, qA7M9EjP, until its end date,
// SzV0Nps7), the one with the lowest display order, the first one in the list for a tie; -1
// if none. The client also hides a tile whose image is not yet in its cache: the server cannot
// know it, and that only lasts one visit (E43).
func FirstTileIndex(categories []packets.GachaCategory, now int64) int {
	first := -1
	nowMs := now * 1000
	for i, tile := range categories {
		if int64(tile.StartDate) > nowMs || int64(tile.EndDate) <= nowMs {
			continue
		}
		if first < 0 || int32(tile.DispOrder) < int32(categories[first].DispOrder) {
			first = i
		}
	}
	return first
}

// KFirstPaddedTile is the first id of the tiles that announce padded variants: never open,
// they only make the client download the variants in advance. An id taken by a rail tile is
// skipped.
const KFirstPaddedTile int32 = 9301

// kPaddedLookahead: the open tiles, after the first one, whose padded variant is announced
// (the tiles that become first when the first one leaves: end of a rules.json window).
const kPaddedLookahead = 3

// kNeverOpen: the start date of the announcing tiles, one second before the end of time: the
// client never shows them (it shows a tile from its start date), but downloads their image when
// leaving the summon screen, as for the tiles of next week (E43).
const kNeverOpen = kUnixEndOfTime - 1000

// PadFirstTile gives the first tile the client shows (FirstTileIndex) the image name the padder
// returns for it: its padded variant when the image lacks the transparent band the client
// draws under the Back bar, its own name otherwise. Called by GachaList once the rail is final,
// outside the tutorial (the tutorial touches a tile at a fixed place of the screen: its list
// stays as it was). Without a padder (BF_TILE_PAD=false): nothing.
//
// The client shows a tile only once its image is in its cache: a variant it does not have yet
// would hide the first tile for one visit, and show the second one clipped. So the variants of
// the tiles that can become first are announced in advance, at the end of the rail, by tiles
// that never open (ids from KFirstPaddedTile): those of the kPaddedLookahead open tiles after
// the first one, and those of the tiles not open yet (next week's featured tiles, E43).
func PadFirstTile(categories *[]packets.GachaCategory, now int64) {
	pad := firstTile.Load()
	if pad == nil {
		return
	}
	cats := *categories
	first := FirstTileIndex(cats, now)
	if first < 0 {
		return
	}
	cats[first].Img = (*pad)(cats[first].Img)

	ids := map[int32]bool{}
	images := map[string]bool{}
	order := int32(0)
	var open, later []int
	nowMs := now * 1000
	for i, tile := range cats {
		ids[int32(tile.ID)] = true
		images[tile.Img] = true
		order = max(order, int32(tile.DispOrder))
		switch {
		case i == first || int64(tile.EndDate) <= nowMs:
		case int64(tile.StartDate) > nowMs:
			later = append(later, i)
		default:
			open = append(open, i)
		}
	}
	// The open tiles in the order the client shows them.
	slices.SortStableFunc(open, func(a, b int) int {
		return cmp.Compare(int32(cats[a].DispOrder), int32(cats[b].DispOrder))
	})
	candidates := slices.Concat(open[:min(len(open), kPaddedLookahead)], later)
	id := KFirstPaddedTile
	for _, i := range candidates {
		tile := cats[i]
		variant := (*pad)(tile.Img)
		if variant == tile.Img || images[variant] {
			continue
		}
		for ids[id] {
			id++
		}
		ids[id], images[variant] = true, true
		order++
		cats = append(cats, packets.GachaCategory{
			ID:          packets.I32Str(id),
			Img:         variant,
			DispOrder:   packets.I32Int(order),
			GachaIDList: tile.GachaIDList,
			StartDate:   kNeverOpen,
			EndDate:     kUnixEndOfTime,
		})
	}
	*categories = cats
}
