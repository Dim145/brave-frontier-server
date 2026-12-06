# internal/forge

Port of `gimuserver/forge` (batch FG): the balance overrides that an external tool places under `<balance_root>/server/`, the difficulty log and the `forgeStatus.php` / `forgeClears.php` pages. One Go file per C++ file, same names in CamelCase.

| Go file | C++ origin |
|---|---|
| `mst_overlay.go`, `mst_checks.go` | `MstOverlay`, `MstChecks`: `server/mst/<table>` overrides (rows, groups, object) |
| `archive_overlay.go` | `ArchiveOverlay`: `server/archive/<file>` (by records or whole file) |
| `rules.go`, `rules_load.go`, `rules_map.go` | `Rules`, `RulesLoad`, `RulesMap`: `rules.json` (squads, unlocks, windows) |
| `squad_check.go` | `SquadCheck`: squad rules at MissionStart |
| `starter_pack.go`, `tuning.go`, `capture.go` | `StarterPack`, `Tuning`, `Capture` |
| `repeat_clear.go` | `RepeatClear`: `SiYs27Cj` / `S2ChOKo6` lists |
| `clear_log.go` | `ClearLog` (`forge::clears`, prefix `Clears`): `forge-clears.jsonl` and its aggregates |
| `forge_status.go` | `ForgeStatus`, `BuildInfo`: the report and `forgeStatus.php` |
| `read_error.go`, `json_text.go` | `ReadError.hpp`, `JsonText.hpp` |
| `jsoncpp.go` | jsoncpp 1.9.6 (default reader and `strictMode` with its messages, compact writing, sorted keys) |
| `glaze.go` | glaze reading of the hand-written structures (`RawRules`, `RawStarter`…); `ReadStrict` |
| `hooks.go` | hooks to the cache, the archives and gme |
| `validate.go` | Go extension (web admin, batch W3): "dry run" validators with the same verdict as the loaders, without global state or report ([docs/web/overlay.md](../../docs/web/overlay.md)) |
| `vortex.go` | Go extension X6 (web admin, batch W6): `server/vortex.json`, the days of the Vortex dungeons (`days`, `always_open`, `weekend_opens_all`), read once at startup (`ParseVortex`, `ValidateVortex`, `LoadVortexAtBoot`, report `GetVortexStatus`); file absent = C++ to the byte ([docs/intended-deviations.md](../../docs/intended-deviations.md), [docs/web/missions.md](../../docs/web/missions.md#vortex-days-extension-x6)) |
| `frontier_hunter.go` | Go extension X7 (web admin, batch W13): `server/frontier_hunter.json`, the Frontier Hunter event in service instead of the last row of `challenge_mst` (`{"format": 1, "event": 60}`), read once at startup (`ParseHunterEvent`, `HunterEventRefusal`, `ValidateHunterEvent`, `DungeonMissions`, `MissionArchiveIDs`, `LoadHunterEventAtBoot`, report `GetHunterEventStatus`); file absent = C++ to the byte ([docs/intended-deviations.md](../../docs/intended-deviations.md), [docs/web/challenges.md](../../docs/web/challenges.md#event-in-service-extension-x7)) |
| `raids.go` | Go extension X8 (community data): `server/raids.json`, the original raids: per quest, the route enemy groups and the boss parts; per boss, the drops of the parts (`quests`, `drops`), read once at startup after the archives (`ParseRaids`, `ValidateRaids`, `LoadRaidsAtBoot`, report `GetRaidsStatus`, `RaidsApplied` which `internal/gme/raid` reads); file absent = C++ to the byte ([docs/intended-deviations.md](../../docs/intended-deviations.md), [docs/public-sources.md](../../docs/public-sources.md#3-rebuilding-the-public-data)) |

## Without `balance_root` (and with the oracle's `./balance` absent)

No override: tables, archives and loaders behave as without the forge. `GetStarterPack()` gives 5 gems, 10,000 zel, 0 karma, 3 × item 20000, no unit; `GetTuning()`: fusion SP 20% (+1%/star), evolution by duplicate active (0% zel/karma), capture floor 40, nothing for bosses; `Rules()` is empty; `GetCaptureRules()` empty. `forgeStatus.php` is identical to the byte to the oracle's, timestamps aside (`TestStatusDefaultsLikeOracle`). No `vortex.json` is read or logged: the Vortex permits follow the original path. No `frontier_hunter.json` either: the last row of `challenge_mst` remains the event in service.

## API for the following batches

- **Mission (L3)**: `Rules().QuestRefusal(id, cleared, gme.UnixNow())`, `CheckSquad(ctx, db, Rules(), forge.Identity(identity), id, deck, helper)` (an error = the C++ exception), `TrialDeckRange`, `GetTuning().CaptureFloorPct`, `ApplyCaptureRules(&rec, GetCaptureRules(), capturable, handBuilt)`, `ParseClearRewards`, `GetRepeatRewards(id)` + `KRepeatClearShop`, `ClearsReadStrength` / `ClearsStarted` / `ClearsEnded`.
- **PermitPlace (L3)**: `r := Rules(); if r.HidesTiles() { h := r.HiddenFor(cleared, now); DropHiddenPermitRows(&rows, &h) }`.
- **Gacha, UserInfo**: `HidesGates()`, `GateUnlocks()`, `GateRefusal`, `g := HiddenGates(...)`, `FilterRail(&resp.GachaCategories, &g)`.
- **Tutorial**: `GetStarterPack()`. **UnitEvo, UnitMix**: `GetTuning()`.
- **Rotations, LoginCampaign, Exchange (L4, L8)**: `ReadFileOverlay`, `MissingTopKey`, `PlainReadError`, `RecordFileOverlay`, `ReadStrict` / `ReadStrictSlice` (generated packages) or `ReadStrictFields` + `GlzReader` (hand-written structures), `MergeRecords`, `GetArchiveStatus` / `SetArchiveStatus`.
- Sets: `*util.SortedSet[int32]` (`std::set`); `cleared` nil = empty. Renamings forced by Go (type and function with the same name): `starterPack()` → `GetStarterPack`, `tuning()` → `GetTuning`, `captureRules()` → `GetCaptureRules`, `repeatRewards()` → `GetRepeatRewards`, `unitFacts()` → `GetUnitFacts`.

## Wiring (`cmd/bfserver`)

- `cache.Options{Forge: forge.CacheHooks()}`, `archive.Options{Forge: forge.ArchiveHooks()}`. `CacheHooks` also carries `VortexOverride` (extension X6): the cache reads `server/vortex.json` through this hook when it builds the Vortex permits. And `HunterEvent` (extension X7): through this hook the cache asks for the row of `challenge_mst` to keep open, at the moment it chooses it.
- `forge.SetGme(...)`: `gme::unixNow`, `extraSkillFromParam`, `borrowedHelper`, `isOwnHelperId`, `ownHelperUnitId`, `isFriend`, `helperLeader`, `isRealPlayer`, `loadPlayerCard` (forge does not import `internal/gme`); `forge.SetClearsBaseDir(BF_BASE_DIR)` (the C++ `chdir`).
- Steps of `GimuServer::initAndStart`: `FinishMstLoads`, `ReportUnusedMstOverlays`, `ReportUnusedArchiveOverlays`, `LoadRulesAtBoot`, `LoadStarterAtBoot`, `ClearsLoadAtBoot`, `SetBootInfo`.

## Tests

`scripts/go.sh test ./internal/forge/`: jsoncpp (strict reader messages, numbers, writing), MST and archive overrides on hand-written files, `rules.json` (checks, requests, reloading), `CheckSquad` and `ClearsReadStrength` on a fresh migrated SQLite database, starter/tuning/capture, `S2ChOKo6`, log (rotation, rereading), `vortex.json` (`TestParseVortex`, `TestLoadVortexAtBoot`), `frontier_hunter.json` (`TestParseHunterEvent`, `TestValidateHunterEvent`, `TestMissionArchiveIDs`, `TestLoadHunterEventAtBoot`). With `data/oracle/forge` (capture from the oracle): `forgeClears.php` identical to the byte on its `forge-clears.jsonl`, `forgeStatus.php` identical.

## Storage

The files of `<balance_root>` and `forge-clears.jsonl` go through `internal/storage`: disk, or S3 bucket (`BF_STORAGE=s3`, [docs/s3.md](../../docs/s3.md)). In a bucket, the overlay is listed again every `BF_S3_POLL` (2 s); an object's ETag stands in for the inode (`file_key.go`) and is added to the size and date of `tuning.json`/`capture.json` (a rewrite at equal size is seen). `forge-clears.jsonl` is kept in memory there and sent back whole every `BF_S3_FLUSH` (5 s); rotation is a copy.

## Known deviations

- The jsoncpp reader does not keep comments (`collectComments`): no table of the image has any.
- `missing_key` of `internal/packets` does not carry the member name: `ReadStrict` finds it by reflection (first absent non-pointer field); the strict reads of the archivers (`gacha.json`, `ai.json`) try it on both types.
- Error positions (`near "…"`) follow `internal/packets`, which the glaze vectors do not check; `glz::format_error` (tuning/capture logs) is approximated.
- `std::filesystem::directory_iterator` follows the order of `readdir`: here the names are sorted (only the order of the logs changes).
- `S2ChOKo6` is reread at the first `GetRepeatRewards` (the cache is installed only after `Setup`), same result.
