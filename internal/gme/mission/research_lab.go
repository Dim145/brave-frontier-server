package mission

// Port of gme/common/ResearchLab.cpp: the Summoners' Research Lab (Trial Zone,
// dungeon_type 2; Strategy Zone, dungeon_type 8). PermitPlace opens it in order;
// MissionEnd pays only once ("Subsequent victories won't award anything").

import (
	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/util"
)

var researchLabMemo cacheMemo[*util.SortedSet[int32]]

// ResearchLabMissions is researchLabMissions(): every mission of the two Lab dungeons
// (F_MISSION_MST), computed once. Do not modify.
func ResearchLabMissions() *util.SortedSet[int32] {
	return researchLabMemo.get(func(c *cache.ServerCache) *util.SortedSet[int32] {
		out := &util.SortedSet[int32]{}
		for _, dungeon := range c.DungeonMst() {
			if dungeon.DungeonType != 2 && dungeon.DungeonType != 8 {
				continue
			}
			if missions, ok := c.MissionsByDungeon().Get(int32(dungeon.DungeonID)); ok {
				for _, id := range missions {
					out.Insert(id)
				}
			}
		}
		return out
	})
}

// IsResearchLabMission is isResearchLabMission(missionId).
func IsResearchLabMission(missionID int32) bool {
	return ResearchLabMissions().Contains(missionID)
}

// ResearchLabUnlocked is researchLabUnlocked(missionId, cleared): ALL prerequisites
// cleared; a prerequisite without an archive record is skipped (it cannot be cleared
// here).
func ResearchLabUnlocked(missionID int32, cleared *util.SortedSet[int32]) bool {
	needs, ok := theCache().MissionNeeds().Get(missionID)
	if !ok {
		return true
	}
	for _, need := range needs {
		if need <= 0 || !archive.MissionArchiverInstance().Archived(uint32(need)) {
			continue
		}
		if !cleared.Contains(need) {
			return false
		}
	}
	return true
}
