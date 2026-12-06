package summon

// Intended deviation (E43, docs/intended-deviations.md): the featured tiles of the next week,
// announced by GachaList with their opening date.
//
// The client only shows a rail tile if its image is already in its cache, and only downloads a
// missing image when leaving the summon screen: a featured tile whose image is new is therefore
// missing on the first visit of its week (batch 134, seen on the emulator). A tile whose start
// date (qA7M9EjP) is in the future is not shown, but its image is downloaded the same way.
// GachaList therefore adds, at the end of the rail, one tile per featured gate of the next
// week, open from the next Monday 08:00 UTC to the Monday after: on Monday, the image is
// already there and the new featured gate appears from the first visit. The server opens
// nothing more: a pool gate can only be pulled during its weeks (IsOnSummonRail,
// IsFeaturedNow).
//
// A tile whose image is missing on the server is not announced (SetPreloadImageCheck): the
// client would receive the placeholder image of content.Store, keep it under that name, and
// the featured gate would stay invisible on that device, even once the real image is added.
//
// BF_GACHA_PRELOAD (cmd/bfserver/settings.go) disables them: GachaList becomes the C++ one
// again, byte for byte, which a bfdiff comparison against the oracle requires.

import (
	"slices"
	"sync"
	"sync/atomic"

	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// KFirstPreloadTile is the first id of the announced tiles (9201, 9202…), far from the static
// rail tiles, the featured slots (21 to 23), the held selectors (100 + ticket), the unit pick
// (9101 to 9104) and the level 999 race (9111, 9112). An id already taken by a rail tile is
// skipped.
const KFirstPreloadTile int32 = 9201

// preloadOff: the announcement is enabled by default (BF_GACHA_PRELOAD unset).
var preloadOff atomic.Bool

// SetPreloadTiles sets BF_GACHA_PRELOAD.
func SetPreloadTiles(on bool) { preloadOff.Store(!on) }

// PreloadTiles reports whether the announcement of next week's tiles (E43) is enabled.
func PreloadTiles() bool { return !preloadOff.Load() }

// preloadImage: does the server have a tile's image? nil: all are considered present
// (tests, server without content).
var preloadImage atomic.Pointer[func(name string) bool]

// preloadMissing: the missing images already logged (one line per image).
var preloadMissing sync.Map

// SetPreloadImageCheck sets the existence check for announced images. cmd/bfserver sets it to
// content.Store.HasName: the name index built at startup, without reading the storage (an
// image added since is only there after a restart; until then, its tile is not announced, as
// with the C++ server). nil: no check.
func SetPreloadImageCheck(known func(name string) bool) {
	if known == nil {
		preloadImage.Store(nil)
		return
	}
	preloadImage.Store(&known)
}

// preloadImageKnown reports whether the image can be announced. A missing image is logged
// once: the operator has until Monday to add it.
func preloadImageKnown(art string, gate uint32) bool {
	known := preloadImage.Load()
	if known == nil || (*known)(art) {
		return true
	}
	if _, seen := preloadMissing.LoadOrStore(art, true); !seen {
		logger().Warn("E43: image missing from the server, next week's featured tile is not announced",
			"image", art, "gate", gate)
	}
	return false
}

// AppendPreloadTiles adds to the rail, in place, one tile per featured gate of the next week,
// in slot order: the image of the featured tile (art, otherwise default_art), that gate alone,
// open from GameWeekStart(week + 1) to GameWeekStart(week + 2), placed after all the others.
// Nothing for a gate featured this week, nor for an image a rail tile already carries: the
// client has it, or already downloads it; nothing either for an image the server does not
// have (SetPreloadImageCheck). The tiles already there do not change. Without a rotation, or
// with BF_GACHA_PRELOAD=false: nothing.
func AppendPreloadTiles(categories *[]packets.GachaCategory, now int64) {
	if !PreloadTiles() || !SummonRotationActive() {
		return
	}
	cats := *categories
	ids := map[int32]bool{}
	images := map[string]bool{}
	order := int32(0)
	for _, tile := range cats {
		ids[int32(tile.ID)] = true
		images[tile.Img] = true
		order = max(order, int32(tile.DispOrder))
	}

	week := gme.GameWeekAt(now)
	thisWeek := FeaturedGates(week)
	start := packets.DatetimeUnix(gme.GameWeekStart(week+1) * 1000)
	end := packets.DatetimeUnix(gme.GameWeekStart(week+2) * 1000)
	id := KFirstPreloadTile
	for _, gate := range FeaturedGates(week + 1) {
		art := artFor(gate)
		if slices.Contains(thisWeek, gate) || images[art] || !preloadImageKnown(art, gate) {
			continue
		}
		for ids[id] {
			id++
		}
		ids[id], images[art] = true, true
		order++
		cats = append(cats, packets.GachaCategory{
			ID:          packets.I32Str(id),
			Img:         art,
			DispOrder:   packets.I32Int(order),
			GachaIDList: utoa(gate),
			StartDate:   start,
			EndDate:     end,
		})
	}
	*categories = cats
}
