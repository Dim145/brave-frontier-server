# internal/gme

Port of `gme/common` (batch G0, the extended core): identity and session, player information, units, items and item storage, rewards, energy, game day/clock/week, town, Sandbox, friends (NPCs and real players), Honor, gifts, helper lends, raid request reader. One Go file per C++ file, same names in CamelCase, SQL copied word for word.

| Go file | C++ origin |
|---|---|
| `common.go` | `Common.hpp` (+ `theDb()`, `theServer()->cache()`, log) |
| `warehouse.go` | `Warehouse.cpp` |
| `transactions.go` | `Transactions.hpp` |
| `game_day.go`, `game_clock.go`, `game_week.go` | `GameDay.hpp/.cpp`, `GameClock.hpp`, `GameWeek.hpp` |
| `energy.go`, `extra_skills.go`, `town.go`, `sandbox.go` | `Energy`, `ExtraSkills` (+ `PacketReadHook<UserUnitInfo>`), `Town`, `Sandbox` |
| `relations.go`, `friends.go`, `friend_points.go`, `helper_lends.go`, `gifts.go` | the `Relations`/`Friends`/`FriendPoints`/`HelperLends`/`Gifts` cycle |
| `raid_request.go` | `RaidRequest.hpp` (`glz::generic` read and rewritten like glaze 6.5.1) |
| `clock.go`, `rand.go` | time and random sources, centralized (replaceable by the tests) |
| `migration_env.go` | what `db.MigrationEnv` reads in gme |
| `handle_name.go` | `acceptableHandleName` from `DeckEdit.cpp`, shared with CreateUser (deviation E11) |
| `activity.go` | Go extension (batch W2): in-memory tracking of player activity, recorded by `GetUserIdentity`; no response changed ([docs/web/catalog.md](../../docs/web/catalog.md)) |

## Startup (server wiring, batch F)

```go
gme.SetDb(d); gme.SetLogger(log)              // theDb(), LOG_*
env := &db.MigrationEnv{}
gme.FillMigrationEnv(env); c.FillMigrationEnv(env)
err := d.Migrate(ctx, env)                    // MigrationManager::RunMigrations
err = gme.LoadDayShifts(ctx, d)               // error: refuse to start
// after archive.UnitArchiverInstance().Setup:
gme.LoadFriendArchive(f.Resolve(archiveRoot)) // resolved path (the C++ server's chdir)
```

## Entry points for the other batches

- Identity: `GetUserIdentity(ctx, db, req.LoginInfo, allowUnspecifiedUser, ignoreClientUserID)` then `.NonEmpty()`; `*SessionError` satisfies `handlers.SessionFailure`.
- Player: `GetLoginInfo`, `OmitClientScenarioMarkers`, `StoreClientScenarioMarkers`, `GetTeamInfo`, `LoadSummonerInfo`, `LoadSummonerArms`, `LoadSelectorTickets`, `LoadTeamArchive`, `GetClearedMissions`, `EvaluateFunctionReleases`, `TouchLoginStreak`, `AccumulateBattleArchive`, `BumpArchiveCounters`.
- Units, items: `AddUserUnit` (`UserUnitInfo` overload), `AddUserUnitMst` (`UnitMst` overload), `ReadUserUnits`, `LoadUnitDictionary`, `RecordUnitDictionary`, `FromArchivedUnit`, `ScaleUnitBaseStats`, `AddUserItem`, `AddUserPresent`, `AddDefaultDecks`, `UpdateDecks`, `ReturnEquippedSpheres`.
- Item storage: `SyncWarehouse`, `LoadWarehouseSnapshot`, `ReleaseWarehouseSphere`, `WarehousePlaceholderItem`, `UnseenWarehouseRows`.
- Rewards: `GrantedRewards` + `EmitGrantedRewards(ctx, db, identity, granted, &resp)` (members found by their KDL name, like the C++ template).
- Transactions: `NewTransaction` (+ `defer tx.Release()`), `CommitTransaction`.
- Time: `UnixNow`, `GameDayAt`, `DayOf`, `CurrentDay`, `DayKey`, `GiftToday`, `GameWeekAt`, `GameWeekOfDate`, `GameClock.NowSeconds()`.
- C++ static methods: `UserEnergy.Derive/Consume/Refresh`, `Town.*`, `Sandbox.*` (namespace `gme::sandbox`).
- Friends: `LoadFriendRoster`, `GetPlayerPeak`, `FriendUnitFor`, `SocialList`, `StrangerSuggestions`, `DevEncounterFor`, `RecruitFriend`, `IsFriend`, `GetHelperLeader`, `LoadPlayerCard`, `SendRequest`, `AcceptRequest`, `BuildSocialList`, `SocialReply`, `HonorForMission`, `CreditHelperLender`, `LoadGiftInbox`, `ParseGiftSends`, `SendGifts`, `ClaimGifts`.

Conventions:
- **C++ default parameters**: passed explicitly;
- **errors**: an exception becomes a returned error (`*util.Exception`, `*SessionError`, `*db.Error`); the getters of `internal/db` panic like `as<T>()`;
- **renames forced by Go** (a type and a function with the same name): `playerPeak` → `GetPlayerPeak`, `helperLeader` → `GetHelperLeader`;
- **default values of C++ structures**: `NewPlayerPeak()` and `NewPlayerCard()` (members set to 1).

## Functions declared here, defined in handlers

Two functions are declared by a header of the core but defined in a handlers file:
- `gme::buildHelperLists` (`Relations.hpp`, defined in `handlers/FriendGet.cpp`): the `BuildHelperLists` variable of `relations.go`, assigned from the `init()` of `internal/gme/handlers/social`. The core cannot import that package; `cmd/bfserver` always links it (`internal/gme/handlers/all`).
- `gme::dungeonKeyState` (`Common.hpp`, defined in `handlers/DungeonKey.cpp`): the core does not call it. `DungeonKeyState` is in `internal/gme/handlers/mission`, which `handlers/boot` and `handlers/social` import directly.

## Time and randomness

- `SystemClock` (system_clock, `time()`) and `LocalZone` (TZ of `localtime`/`mktime`) are replaceable. The C++ server counts in UTC everywhere, except `touchLoginStreak` (local midnight) and the date of `getClearedMissions` (local time).
- Random draws: `rand.go`. The process engine goes through `internal/util` (`util.SeedRandomEngine` in the tests); `RandomDevice` replaces `std::random_device`; the seeded draws (`std::hash` → `seed_seq` → `mt19937`) give the exact numbers of libstdc++.

## Tests

`scripts/go.sh test ./internal/gme/`: one test per module, cases checked by hand, fresh and migrated SQLite databases. With `data/` and `upstream/`, byte-for-byte comparison with the oracle (its database copied, its responses logged in `deploy/log`, phase 0 account `W6SF7qad`):
- `team_info` (19:49:51), `login_info`, unit dictionary, item storage, favorites, item dictionary, cleared missions, recipes, detail of the town tiles (MissionEnd, 19:49:33);
- the whole FriendApply response (`socialReply`, 19:49:49);
- the 40 seeded NPC lists, the 205 sphere kits and the 50 daily gifts of the database;
- the startup logs of `Friends.cpp` (949 evolution lines, 1005 spheres).

## Known deviations

The intended deviations from the C++ server (E1 to E23), which fix a defect, and the fixed porting bugs (P1: `Generic` keys sorted in O(n log n)) are in [docs/intended-deviations.md](../../docs/intended-deviations.md). The core carries five of them:
- E5: `ClaimGifts` only claims pending gifts;
- E6: `PadWantGift` stops at the first three valid wishes, with identical output;
- E11: `AcceptableHandleName` and `SanitizeHandleName`, in `handle_name.go`;
- E17: `UserEnergy.Consume` reads and spends in a transaction;
- E19: `SendRequest`, `AcceptRequest` and `RecruitFriend` count the slots and write in a transaction.

Other known deviations:

- `DayKey`: beyond ±2^31 days, libstdc++ (32-bit computation) and Go diverge.
- `RaidRequest`: on invalid JSON, the root is reset to null as in C++; glaze's error codes are not reproduced.
- `NewTransactionSync` has no commit callback: the caller reads the error of `tx.Commit()`. `CommitTransaction` returns false on an already rolled-back transaction (the C++ server never resumes).
