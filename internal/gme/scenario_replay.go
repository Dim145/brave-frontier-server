package gme

// Intended deviation E47 (docs/intended-deviations.md): the Gate of memories of Randall's
// library only lists the scenarios that GetScenarioPlayingInfo declares seen
// (RandallLibraryScriptListManager::loadHierarchy @0x1A165C4 walks ReplayScenarioInfo,
// then ScenarioMstList::find). The C++ only declares user_scenarios, which only
// RaidUpScenarioInfo fills: the gate stayed empty for every player. Added here are the
// scenarios of won missions and of their dungeons: the scripts (.txt files) of
// N4XVE1uA in mission_mst and dungeon_mst, matched to scenario_mst by file name.
// The handler sends them all in a single row: the client keeps only the last row
// (internal/gme/handlers/boot/scenario.go). BF_SCENARIO_REPLAY=false: the C++ response
// (bfdiff against the oracle).

import (
	"strings"
	"sync/atomic"

	"bfserver/internal/cache"
	"bfserver/internal/util"
)

// scenarioReplayOff: the deviation is on by default (BF_SCENARIO_REPLAY unset).
var scenarioReplayOff atomic.Bool

// SetScenarioReplay sets BF_SCENARIO_REPLAY.
func SetScenarioReplay(on bool) { scenarioReplayOff.Store(!on) }

// ScenarioReplay reports whether deviation E47 is on.
func ScenarioReplay() bool { return !scenarioReplayOff.Load() }

var scenariosByMissionMemo cacheMemo[map[int32][]uint32]

// scenarioFiles returns the scenario_mst ids played by a list of scripts ("0" and the
// values that are not .txt files are skipped).
func scenarioFiles(byFile map[string][]uint32, files []string) []uint32 {
	var out []uint32
	for _, f := range files {
		f = strings.TrimSpace(f)
		if strings.HasSuffix(f, ".txt") {
			out = append(out, byFile[f]...)
		}
	}
	return out
}

// scenariosByMission returns, for each mission, the scenarios it plays (its own and
// those of its dungeon). Built once per installed cache.
func scenariosByMission() map[int32][]uint32 {
	return scenariosByMissionMemo.get(func(c *cache.ServerCache) map[int32][]uint32 {
		out := map[int32][]uint32{}
		byFile := map[string][]uint32{}
		for _, s := range c.ScenarioMst() {
			if f := strings.TrimSpace(s.ScriptFile); f != "" {
				byFile[f] = append(byFile[f], uint32(s.ID))
			}
		}
		if len(byFile) == 0 {
			return out
		}
		byDungeon := map[int32][]uint32{}
		for _, d := range c.DungeonMst() {
			if ids := scenarioFiles(byFile, d.ScenarioInfo); len(ids) > 0 {
				byDungeon[int32(d.DungeonID)] = append(byDungeon[int32(d.DungeonID)], ids...)
			}
		}
		for _, m := range c.MissionMst() {
			var ids []uint32
			if m.ScenarioInfo != nil {
				ids = scenarioFiles(byFile, strings.Split(*m.ScenarioInfo, ","))
			}
			ids = append(ids, byDungeon[int32(m.DungeonID)]...)
			if len(ids) > 0 {
				out[int32(m.ID)] = ids
			}
		}
		return out
	})
}

// ReplayableScenarios returns the scenarios of won missions, without duplicates, sorted;
// nothing when deviation E47 is disabled.
func ReplayableScenarios(cleared []int32) []uint32 {
	if !ScenarioReplay() {
		return nil
	}
	byMission := scenariosByMission()
	var set util.SortedSet[uint32]
	for _, id := range cleared {
		for _, s := range byMission[id] {
			set.Insert(s)
		}
	}
	return set.Values()
}
