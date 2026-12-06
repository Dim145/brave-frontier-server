# internal/gme/challenge

Port of the `gme/common` modules of batch L6: the classic Arena, the Colosseum, Frontier Hunter ("Challenge" for the client) and the hunter orbs. One Go file per C++ file, same names in CamelCase, SQL copied word for word. The handlers are in `internal/gme/handlers/challenge` (Arena*, Colosseum*, Challenge*).

| Go file | C++ origin |
|---|---|
| `arena.go` | `Arena.hpp/.cpp` (namespace `gme::arena`): rank, arena orbs, snapshots of the sides (players and npc_mst bots) |
| `colosseum.go` | `Colosseum.hpp/.cpp` (`gme::colosseum`): seasons, daily tickets, classes, hub, CBP exchange |
| `frontier_hunter.go` | `FrontierHunter.hpp/.cpp` (`gme::frohun`): investigation weeks, hall, runs (MissionStart / MissionEnd) |
| `frontier_hunter_detail.go` | `FrontierHunterDetail.hpp` (`gme::frohun::detail`) |
| `frontier_hunter_data.go` | `FrontierHunterData.cpp`: the current event, indexed once |
| `frontier_hunter_boards.go` | `FrontierHunterBoards.cpp`: ranking boards (ChallengeRanking) |
| `frontier_hunter_claim.go` | `FrontierHunterClaim.cpp`: Hunter Rank, claim (ChallengeRankReward) |
| `hunter_orbs.go` | `HunterOrbs.hpp` (namespace `gme`): hunter orbs (Frontier Gate and Frontier Hunter) |
| `common.go` | cache, log, C library conversions, hand-written P_* JSON (glaze's `std::map<std::string, std::string>`) |

The namespaces become variables with methods (`Arena`, `Colosseum`, `Frohun`), their types and constants take the namespace prefix (`ArenaStanding`, `ColosseumClassCount`, `FrohunLobbyState`…). Returned `std::optional` values become pointers (nil = empty). No loader at startup: `GimuServer.cpp` starts none for these modules (the local statics `eventData()` and `botPool()` are built on the first call).

## Entry points for the other batches

- **UserInfo (L1)**: `Arena.SyncOrbs(ctx, db, userID)`, then `team.FightRestTimer` = `Arena.OrbRestSeconds(ctx, db, userID)`; `Arena.LoadArenaArchive(ctx, db, identity)` (PQ56vbkI), `Arena.LoadArenaInfo(ctx, db, identity)` (8jBJ7uKR).
- **GetPlayerInfo (L1)**: `Arena.LoadArenaArchive`, `Arena.LoadArenaInfo`.
- **UpdateInfoLight (L1)**: `LoadHunterOrbRefresh(ctx, db, identity)`.
- **ShopUse (L2)**, type 5: `LoadHunterOrbRefresh`, `HunterOrbCap()` (the C++ server does the refill itself in ShopUse.cpp); `RestoreHunterOrbsToCap` also exists.
- **FrontierGateStart, FrontierGateRun (L3)**: `SpendHunterOrb(ctx, db, identity)` (false without an orb; a database failure is logged and counts as false).
- **MissionStart (L3)**: `IsFrontierHunterMission(missionID)`, `LoadHunterOrbRefresh`, `IsHunterOrbResend(ctx, db, identity, missionID, requestTag)`, `ChargeHunterOrbForStart(ctx, identity, missionID, runSerial, requestTag)` (nil without an orb), `AppendHunterOrbs(&buffer, orbs)`, `Frohun.AppendMissionStart(ctx, db, userID, missionID, &buffer)`.
- **MissionEnd (L3)**: `Frohun.SettleRun(ctx, tx, identity, requestJSON, missionID, won, zelGained, karmaGained)` and `Frohun.ReplayRun(ctx, tx, identity, missionID)`, grafted by `Frohun.AppendMembers(&buffer, members)`.
- Also exported: `Frohun.CycleNow/CycleAt/CycleStartsAt`, `Frohun.QuestRules`, `Frohun.ActiveQuests`, `Frohun.ActiveEventID`, `Frohun.LoadHunterRank`, `Frohun.LoadLobbyState`, `Frohun.UserInfoJSON`, `Frohun.MissionBestJSON`, `Frohun.RankingJSON`, `Frohun.ClaimRankRewards`, `LoadChallengeHeader`, `DeriveHunterOrbs`, `FindHunterOrbResend`, `Colosseum.*` (hub, seasons, exchange), `Arena.*` (snapshots, bots).
- Helpers shared with the handlers: `ReadJSONObjects`, `WriteJSONObject(s)` (JSON of the `std::map<std::string, std::string>`: sorted keys, glaze strings), `MapAt` (`map::at`, throws `std::out_of_range`), `Atoi`, `Strtoul32`.

## Dependencies

All ported: core (G0: identity, HUD, units, gifts, Sandbox, clocks, `RaidRequest`), archives (batch C: `UnitArchiver.Lookup`, `MissionArchiver.UnitAiRows`), batch L8 (`events.AdvanceDailyTask`, `events.AdvanceDailyChallenges`, `events.Challenge.ProgressFromArenaEnd`, `events.AchievementBadge`, `events.WithCurrentBadge`). No stubs.

## Random draws

Nothing is seeded by the user; everything goes through the process engine (`util.RandomUInt`) or SQLite's `RANDOM()`, not reproducible in the C++ server either:
- `Arena.RandomBotID` (bot offered when nobody is in the points bracket);
- `Arena.MstUnitRow` (unit type of the generated squads) and the Colosseum's `botSide` (shuffled pool, id, name, CBP, formations, supports);
- the order of the matching candidates of the Arena and the Colosseum (`ORDER BY …, RANDOM()`): deterministic with a single candidate.

## Tests

`scripts/go.sh test ./internal/gme/challenge/ ./internal/gme/handlers/challenge/`: fresh and migrated SQLite databases, frozen clock (`gme.SystemClock`), hand-written MST tables; cases checked by hand against the C++ server (victory points and truncated division, ranks crossed and rewards, arena orbs regained, rank in the Sandbox pool, snapshot of a deck, bot Kevin brought back to level on the oracle's data, Colosseum seasons and tickets, season close and final rank, exchange floors, investigation weeks, service rounded by `llround`, points rewards, Hunter Rank, boards, claim, hunter orbs and MissionStart resends); every handler, rejections included.

bfdiff (`cmd/bfdiff/scenarios/l6-challenges.json`, procedure in its description and `data/diff/l6/prepare.sh`): 65 steps identical to the oracle, the 20 requests, on four accounts prepared on the oracle and moved to Sandbox.

## Known deviations

- `strtod` (service rate of `score_rate`): an overflow gives 0 (then 1%) instead of ±HUGE_VAL; no table has one.
- Logs: the requests that ChallengeBase, ChallengeUserInfo, ChallengeRanking and ChallengeRankReward log have their tokens masked.
- ChallengeRanking keeps its boards (review 127, 4-03; `Frohun.KeptRankingJSON`, `frontier_hunter_boards.go`): the top of each board (total and MVP) and the player's rank on each MVP board, per database, week, pool and board, taken from the same queries as the C++ server. They are served as long as no run has been settled (`SettleRun` calls `Frohun.BoardsChanged`), 30 s at most: a write to `user_frohun_scores` by another path (admin, deletion of a player) or a move to Sandbox shows at the latest 30 s later. The C++ server recomputed everything on each request, about twenty aggregates of the week under the single connection. The hall (`LoadLobbyState`) and the friends board are still computed on each request; the admin (`Frohun.RankingJSON`) always recomputes everything.
