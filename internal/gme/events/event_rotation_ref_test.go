package events

// Byte-for-byte reference (batch W2): eventRotation.php as written before the typed
// views, copied word for word. event_views_test.go compares its text with that of
// EventScheduleJSON.

import (
	"strconv"
	"strings"
	"time"

	"bfserver/internal/gme"
)

// refEventScheduleJSON is EventScheduleJSON before batch W2 (word-for-word copy), the
// events of the week for the weekly message of the Discord bot (/bf/gme/eventRotation.php):
//
//	{"week","starts","ends","event":{"name","token","at"},"next_event":{...},
//	 "every_day":[names],"vortex":[[Monday]..[Sunday]],"today","next_day"}
//
// The Vortex day turns at the server's LOCAL midnight (PermitPlace); today is 0 for
// Monday.
func refEventScheduleJSON(now int64) string {
	week := gme.GameWeekAt(now)
	starts := gme.GameWeekStart(week)
	ends := gme.GameWeekStart(week + 1)

	var b strings.Builder
	b.WriteString(`{"week":` + strconv.FormatInt(week, 10))
	b.WriteString(`,"starts":` + strconv.FormatInt(starts, 10))
	b.WriteString(`,"ends":` + strconv.FormatInt(ends, 10))
	scheduleEvent := func(key string, index int) {
		event := &gRotation.pool[index]
		b.WriteString(`,"` + key + `":{"name":` + glazeString(event.name) +
			`,"token":` + itoa(event.token) + `,"at":` + strconv.FormatInt(ends, 10) + `}`)
	}
	if index, ok := featuredIndex(week); ok {
		scheduleEvent("event", index)
	}
	if index, ok := featuredIndex(week + 1); ok {
		scheduleEvent("next_event", index)
	}

	c := theCache()
	names := map[int32]string{}
	for _, dungeon := range c.DungeonMst() {
		if _, seen := names[int32(dungeon.DungeonID)]; !seen {
			names[int32(dungeon.DungeonID)] = dungeon.Name
		}
	}
	named := func(ids []int32) []string {
		list := []string{}
		for _, id := range ids {
			name, ok := names[id]
			if !ok {
				continue
			}
			dup := false
			for _, n := range list {
				if n == name {
					dup = true
					break
				}
			}
			if !dup {
				list = append(list, name)
			}
		}
		return list
	}
	writeList := func(list []string) {
		b.WriteByte('[')
		for i, name := range list {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(glazeString(name))
		}
		b.WriteByte(']')
	}
	b.WriteString(`,"every_day":`)
	writeList(named(c.ServerConfig().VortexAlwaysOpenDungeons.Values()))
	b.WriteString(`,"vortex":[`)
	for day := 0; day < 7; day++ {
		if day > 0 {
			b.WriteByte(',')
		}
		writeList(named(c.VortexDayPermits(day).Dungeons.Values()))
	}
	b.WriteByte(']')

	// The day of the week that PermitPlace serves: the server's local day, Monday
	// first.
	local := time.Unix(now, 0).In(gme.LocalZone())
	today := (int(local.Weekday()) + 6) % 7
	nextDay := now - int64(local.Hour()*3600+local.Minute()*60+local.Second()) + 86400
	b.WriteString(`,"today":` + strconv.Itoa(today))
	b.WriteString(`,"next_day":` + strconv.FormatInt(nextDay, 10) + `}`)
	return b.String()
}
