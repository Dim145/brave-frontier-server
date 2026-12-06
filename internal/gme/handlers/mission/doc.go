// Package mission ports the game handlers of the "quests, battles, dungeons, dungeon keys,
// Frontier Gate" domain (gme/handlers of the C++), batch L3.
//
// Each handler registers itself from init() and so replaces its stub (see
// internal/gme/handlers/README.md). One Go file per C++ file:
//   - Mission.cpp (mission.go): MissionEnd, MissionStart
//   - MissionBreak.cpp (mission_break.go): MissionContinue, MissionRestart
//   - DungeonEventUpdate.cpp (dungeon_event_update.go): DungeonEventUpdate, UpdatePermitPlaceInfo,
//     UpdateEventInfo, Chronology
//   - DungeonKey.cpp (dungeon_key.go): GetDistributeDungeonKeyInfo, DungeonKeyReceipt,
//     DungeonKeyUse, and gme::dungeonKeyState (DungeonKeyState)
//   - FrontierGateInfo.cpp, FrontierGateStart.cpp, FrontierGateRun.cpp (frontier_gate_*.go):
//     FrontierGateInfo, FrontierGateStart, FrontierGateContinue, FrontierGateSave, FrontierGateEnd,
//     FrontierGateRetry, FrontierGateRestart, registered here with the rest of batch L3
//     (gme/common/FrontierGate.hpp is in internal/gme/mission).
//
// Registered elsewhere, not to be registered here: AreaInfo, GetScenarioPlayingInfo and
// RaidUpScenarioInfo (boot, batch L1), TrialDeckGet and TrialDeckEdit (unit, batch L2).
//
// The modules (MissionBreak, PermitPlace, FrontierGate, Campaign, ResearchLab,
// MissionRuns) are in internal/gme/mission. DungeonKeyState (gme::dungeonKeyState)
// is called directly by handlers/boot (UserInfo, BadgeInfo) and handlers/social
// (PresentReceipt): this package must therefore import no other handlers package.
package mission
