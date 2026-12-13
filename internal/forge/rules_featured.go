package forge

// Extension X35 (docs/intended-deviations.md): the dungeons of the event featured this
// week (internal/gme/events, featured_dungeons.go) ignore the windows and rotations of
// their dungeon and of their area until the end of the week. The windows on a single quest
// still apply.

import (
	"sync/atomic"

	"bfserver/internal/util"
)

var featuredHook atomic.Pointer[func(now int64) ([]int32, int64)]

// SetFeaturedDungeons sets the source of the featured dungeons: the dungeons open at now
// whatever their windows say, and when that week ends, featured or not (nil: none).
func SetFeaturedDungeons(f func(now int64) ([]int32, int64)) {
	if f == nil {
		featuredHook.Store(nil)
		return
	}
	featuredHook.Store(&f)
}

// featuredAt returns the featured dungeons at now and the end of their week.
func featuredAt(now int64) (util.SortedSet[int32], int64) {
	set := util.NewSortedSet[int32]()
	f := featuredHook.Load()
	if f == nil {
		return set, 0
	}
	list, ends := (*f)(now)
	for _, d := range list {
		set.Insert(d)
	}
	return set, ends
}
