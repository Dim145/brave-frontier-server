package mission

// Intended deviation E55 (docs/intended-deviations.md): a quest of the Vortex day rotation
// starts on its days only. The C++ server never checks the day at MissionStart: a Vortex
// screen left open past midnight could still start yesterday's dungeon. The rotation is the
// one PermitPlace shows (VortexDayPermits: banners, server/vortex.json, the weekend that
// opens every dungeon of the rotation); a Sandbox account has every day.

import (
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/gme"
)

// permitHasMission: the topology permits the quest, outright or behind its prerequisites
// (checked elsewhere).
func permitHasMission(p *cache.TopologyPermits, id int32) bool {
	return p.Missions.Contains(id) || p.GatedMissions.Contains(id)
}

// VortexDayRefusal returns the message for a quest of the Vortex day rotation started on a
// day that does not have it; "" when the quest may start: always open, open today, not a
// quest of the rotation, or a Sandbox account.
func VortexDayRefusal(c *cache.ServerCache, missionID int32, now int64, sandboxed bool) string {
	return vortexDayRefusal(c, missionID, time.Unix(now, 0).In(gme.LocalZone()), sandboxed)
}

func vortexDayRefusal(c *cache.ServerCache, missionID int32, local time.Time, sandboxed bool) string {
	if sandboxed || permitHasMission(c.VortexPermits(), missionID) {
		return ""
	}
	today := (int(local.Weekday()) + 6) % 7 // 0 = Monday, as VortexDayPermits
	if permitHasMission(c.VortexDayPermits(today), missionID) {
		return ""
	}
	for k := 1; k < 7; k++ {
		if !permitHasMission(c.VortexDayPermits((today+k)%7), missionID) {
			continue
		}
		when := "tomorrow"
		if k > 1 {
			when = "on " + local.AddDate(0, 0, k).Weekday().String()
		}
		return "This quest is not open today. It opens again " + when + "."
	}
	return "" // no day has it: not a quest of the rotation
}
