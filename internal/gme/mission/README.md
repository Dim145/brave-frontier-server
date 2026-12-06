# internal/gme/mission

`gme/common` modules of batch L3: missions, campaigns (Grand Quest), permits, Frontier Gate, Research Lab. One Go file per C++ file, same names in CamelCase, SQL copied word for word. The handlers are in `internal/gme/handlers/mission` and `internal/gme/handlers/campaign`.

| Go file | C++ origin |
|---|---|
| `mission_runs.go` | `MissionRuns.hpp` (ported early by batch L7): battle numbers |
| `mission_break.go` | `MissionBreak.hpp`: `LoadMissionBreak`, `RecordMissionBreak`, `ClearMissionBreak` (block 5PR2VmH1) |
| `permit_place.go` | `PermitPlace.cpp`: `BuildPermitPlace`, `InjectPermitPlace`, `StoryLandUnlocked`, `StoryMissionUnlocked`, `StoryAreaOpenedBy` |
| `research_lab.go` | `ResearchLab.cpp`: `ResearchLabMissions`, `IsResearchLabMission`, `ResearchLabUnlocked` |
| `frontier_gate.go` | `FrontierGate.hpp`: `FrontierRun`, `LoadFrontierRun`, `StoreFrontierRun`, `FrontierBestScore`, `FrontierBattleInfoOf` (`frontierBattleInfo`, renamed: a packet type has that name), `FrontierGrade`, `PayFrontierRewards`, `FinishFrontierRun` |
| `campaign.go` | `Campaign.hpp`: `IsGrandMission`, `LoadCampaignMissions`, `ParseCampaignItems`, `ToCampaignItems`, `EnsureCampaignState`, `OpenCampaignRun`, `CampaignRoutes`, `LoadCampaignMst` (`fillCampaignMst`: the ten tables, copied by the caller), `StoreCampaignDeckPos`, `LoadCampaignDeckPos`; `CampaignItemsJSON` = `glz::write_json(items)` |
| `common.go` | package helpers (cache, log, `tryDb`, `getlineSplit`) |

`gme::dungeonKeyState` is defined in `handlers/DungeonKey.cpp`: its port is `DungeonKeyState` in `internal/gme/handlers/mission/dungeon_key.go`.

## Callers

The aggregators of batch L1 (`internal/gme/handlers/boot`: `UserInfo`, `BadgeInfo`) call `LoadMissionBreak`, `BuildPermitPlace` and `InjectPermitPlace` of this package directly, and `DungeonKeyState` of `internal/gme/handlers/mission`, like `PresentReceipt` (`internal/gme/handlers/social`). No more variables or provisional ports.

`GimuServer.cpp` has no loader for these modules: nothing to add to `cmd/bfserver/main.go` (the mission archive is already loaded by batch C).

## Conventions

As in `internal/gme`: a C++ exception becomes a returned error (`*util.Exception` for `std::runtime_error`), the getters of `internal/db` panic like `as<T>()`, a returned `std::optional<T>` becomes `(T, bool)` or a pointer. The local `catch (const drogon::orm::DrogonDbException&)` go through `tryDb`. The `std::sort` calls go through `util.Sort` (the libstdc++ sort).

## Tests

`scripts/go.sh test ./internal/gme/mission/ ./internal/gme/handlers/mission/ ./internal/gme/handlers/campaign/`: resuming a battle, payment and end of a Frontier Gate run (order of thresholds, caps, Merit Points), Grand Quest helpers, story rules, MissionEnd loot and turns, level-up, MissionContinue (accepted, repeated, stale, without gems), dungeon keys (receipt, tier, expired window), end of a Grand Quest run, codes of the Serial Code screen.

bfdiff against the oracle (oracle database copied: `data/diff/l3/copy-oracle-db.sh`): the full corpus of phase 0, and `cmd/bfdiff/scenarios/l3-missions.json` (accounts prepared by `data/diff/l3/prepare.sh`, rules `l3.rules.json`).
