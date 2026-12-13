package mission

// Intended deviation E52 (docs/intended-deviations.md): the Vortex countdown. A dungeon
// row of PermitPlace may carry qY49LBjw, the seconds left before it closes, counted from
// the response (the phone's clock plays no part). The client draws it as "Remaining: 3d",
// "5hr" or "12min" on the dungeon's banner (DungeonSPSelectScene2::setDungeonList), and on
// the area's tile when the area lists a single dungeon (AreaSPSelectScene::setDetailList);
// at zero it hides the dungeon, and an area left without dungeons, by itself. The C++
// never sends it for the Vortex: every banner kept an empty plate.
//
// A dungeon closes:
//   - at the local midnight (gme.LocalZone) before the first following day whose rotation
//     does not have it (VortexDayPermits); never when every day has it, nor for a Sandbox
//     account, which has every day;
//   - when the rules.json windows of the dungeon or of its area close
//     (forge.RulesSnapshot.DungeonClosesAt);
//   - at the earlier of the two.
// Always-open dungeons (VortexPermits) only close by rules.json. Key dungeons (parades)
// and the challenge dungeon keep their own countdown, built with C1vG0iKh: only a row
// that holds nothing but its dungeon id is rewritten.

import (
	"strings"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/util"
)

// permitHasDungeon: the topology permits the dungeon, outright or behind the
// prerequisites of its quests.
func permitHasDungeon(p *cache.TopologyPermits, id int32) bool {
	return p.Dungeons.Contains(id) || p.GatedDungeons.Contains(id)
}

// dayCloseAt is when the day rotation closes a dungeon permitted today: the local midnight
// that starts the first following day without it. False when every day has it.
func dayCloseAt(c *cache.ServerCache, id int32, local time.Time, weekdayIndex int) (int64, bool) {
	for k := 1; k < 7; k++ {
		if !permitHasDungeon(c.VortexDayPermits((weekdayIndex+k)%7), id) {
			return time.Date(local.Year(), local.Month(), local.Day()+k, 0, 0, 0, 0, local.Location()).Unix(), true
		}
	}
	return 0, false
}

// vortexCloses returns when each Vortex dungeon that will close does (Unix seconds),
// keyed by dungeon. rules may be nil.
func vortexCloses(c *cache.ServerCache, rules *forge.RulesSnapshot, now int64, local time.Time,
	weekdayIndex int, sandboxed bool) map[int32]int64 {
	always := c.VortexPermits()
	today := c.VortexDayPermits(weekdayIndex)
	own := util.NewSortedSet[int32]() // dungeons with a countdown of their own
	for _, key := range c.DungeonKeyMst() {
		own.Insert(int32(key.DungeonID))
	}
	for _, id := range c.ChallengePermitsFor(c.ChallengeForWeek(gme.GameWeekAt(now))).Dungeons.Values() { // X30
		own.Insert(id)
	}

	vortex := util.NewSortedSet[int32]()
	collect := func(p *cache.TopologyPermits) {
		for _, id := range p.Dungeons.Values() {
			vortex.Insert(id)
		}
		for _, id := range p.GatedDungeons.Keys() {
			vortex.Insert(id)
		}
	}
	collect(always)
	for day := 0; day < 7; day++ {
		collect(c.VortexDayPermits(day))
	}

	closes := map[int32]int64{}
	for id := range vortex.All() {
		if own.Contains(id) {
			continue
		}
		end := forge.KNever
		if !sandboxed && !permitHasDungeon(always, id) && permitHasDungeon(today, id) {
			if at, ok := dayCloseAt(c, id, local, weekdayIndex); ok {
				end = at
			}
		}
		if rules != nil {
			if at, ok := rules.DungeonClosesAt(id, now); ok {
				end = min(end, at)
			}
		}
		if end != forge.KNever && end > now {
			closes[id] = end
		}
	}
	return closes
}

// addCountdowns rewrites, in a comma-separated list of PermitPlace rows, each row
// {"MHx05sXt":"<id>"} of a dungeon in closes with its time left. It returns how many rows
// it rewrote.
func addCountdowns(rows *string, closes map[int32]int64, now int64) int {
	const prefix = `{"MHx05sXt":"`
	if len(closes) == 0 || !strings.Contains(*rows, prefix) {
		return 0
	}
	text := *rows
	var out strings.Builder
	out.Grow(len(text) + 32*len(closes))
	rewritten := 0
	pos := 0
	for pos < len(text) {
		split := strings.Index(text[pos:], "},{")
		end := len(text)
		if split >= 0 {
			split += pos
			end = split + 1
		}
		row := text[pos:end]
		if strings.HasPrefix(row, prefix) && strings.HasSuffix(row, `"}`) && len(row) > len(prefix)+2 {
			idText := row[len(prefix) : len(row)-2]
			id, n, ec := util.FromCharsInt32(idText)
			if at, ok := closes[id]; ok && ec == util.FromCharsOK && n == len(idText) && at > now {
				row = prefix + idText + `","qY49LBjw":"` + itoa(at-now) + `"}`
				rewritten++
			}
		}
		if out.Len() > 0 {
			out.WriteByte(',')
		}
		out.WriteString(row)
		if split < 0 {
			pos = len(text)
		} else {
			pos = split + 2
		}
	}
	*rows = out.String()
	return rewritten
}
