package events

// Extension X35 (docs/intended-deviations.md): the dungeons of the event featured this
// game week open through the rules.json windows and rotations of their dungeon and area,
// so that an event featured out of its season can be played during its week.

import (
	"strconv"
	"strings"

	"bfserver/internal/forge"
	"bfserver/internal/gme"
)

func init() { forge.SetFeaturedDungeons(FeaturedDungeons) }

// FeaturedDungeons returns the dungeons that pay the token of the event featured at now
// (nil outside the pool), and when the game week ends: the Vortex calendar (forge Plan)
// walks the weeks with it.
func FeaturedDungeons(now int64) ([]int32, int64) {
	week := gme.GameWeekAt(now)
	ends := gme.GameWeekStart(week + 1)
	index, ok := featuredIndex(week)
	if !ok || index >= len(gRotation.pool) {
		return nil, ends
	}
	var out []int32
	for _, id := range strings.Split(gTokenDungeon[gRotation.pool[index].token], ",") {
		if n, err := strconv.ParseInt(id, 10, 32); err == nil {
			out = append(out, int32(n))
		}
	}
	return out, ends
}
