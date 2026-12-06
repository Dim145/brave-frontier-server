package cache

// Extension X7 (docs/intended-deviations.md): the Frontier Hunter event in service requested by
// <balance_root>/server/frontier_hunter.json, which the forge reads at startup. Without a file
// (or without a forge), nothing changes: loadInitialize keeps the last row of challenge_mst open,
// like the C++ server.

import (
	"bfserver/internal/config"
	"bfserver/internal/packets"
)

// HunterEventTables is what the cache shows to the reader of server/frontier_hunter.json, at
// the moment the row kept open is chosen.
type HunterEventTables struct {
	// Events is challenge_mst after merging, in its order.
	Events []packets.ChallengeMst
	// Quests is chlng_mission_mst after merging. The table is only loaded later: it is read
	// here a first time, on demand (so never without a file).
	Quests func() ([]packets.ChallengeMisMst, error)
	// Missions is mission_mst after merging, from which the reader takes the missions of the
	// event's dungeon (the Frontier Hunter permits, indexMissions). Like Quests: the table is
	// only indexed later, it is read here a first time, on demand (so never without a file).
	Missions func() ([]packets.MissionMst, error)
	// ArchiveDir is the resolved archive_root, "" if it is not configured. The mission archive
	// is only loaded after the cache.
	ArchiveDir string
}

// hunterEventOverride returns the row of rows that server/frontier_hunter.json puts in service;
// nil without a hook, without a file, or for a rejected file.
func (s *setup) hunterEventOverride(rows []packets.ChallengeMst) *packets.ChallengeMst {
	if s.forge.HunterEvent == nil {
		return nil
	}
	archiveRoot, _ := config.GetString(s.serverObj, "archive_root", "")
	id, ok := s.forge.HunterEvent(HunterEventTables{
		Events: rows,
		Quests: func() ([]packets.ChallengeMisMst, error) {
			return loadMstCache[packets.ChallengeMisMst](s, "chlng_mission_mst.json", keyChallengeMisMst)
		},
		Missions: func() ([]packets.MissionMst, error) {
			return loadMstCache[packets.MissionMst](s, "mission_mst.json", keyMissionMst)
		},
		ArchiveDir: s.resolve(archiveRoot),
	})
	if !ok {
		return nil
	}
	// The last row that carries this id, the one the reader validated.
	for i := len(rows) - 1; i >= 0; i-- {
		if int32(rows[i].ID) == id {
			return &rows[i]
		}
	}
	return nil
}
