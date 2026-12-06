# Faithful port of the C++ server (joppe2001) to Go

**Goal**: a Go server identical to the reference C++ server (`upstream/bf-private-server`, commit `JOPPE_SERVER_COMMIT` of `scripts/sources.env`). For the same request and the same state, it returns the same response. It applies the same business rules and the same database schema.

Size of the C++ server (excluding generated code): 103,000 lines.

| Part | Lines |
|---|---|
| `gme/common` | 31,500 |
| `gme/handlers` (83 files, 222 registered requests) | 24,900 |
| `forge` | 5,300 |
| `archive` | 5,000 |
| `db` | 3,800, including 92 tables |
| `drogon`, `controller`, `utils` | 4,400 |

There is also `packets/all.hpp` (28,000 lines), generated from 35 KDL files.

## Decisions
1. **SQLite instead of PostgreSQL**, with `modernc.org/sqlite`, in pure Go, hence compatible with the `scratch` image.
   - The C++ server runs more than 1,100 SQL queries in the SQLite dialect: `INSERT OR IGNORE`, scalar `MAX`/`MIN`, `strftime`, `RETURNING`…
   - Copying them as they are, with the same schema, is the only safe way to be identical. Translating them for PostgreSQL would multiply the deviations.
   - A migration to PostgreSQL remains possible later, once the faithful port is achieved.
   - Done on 2026-11-08: PostgreSQL as an option (`BF_DB_DRIVER=postgres`).
     - `internal/db` translates this SQL at run time, and reproduces SQLite's natural row order and id numbering.
     - Result: 999/999 against the oracle.
     - See [postgresql.md](postgresql.md).
2. **Packets generated from the KDL files** (`cmd/genpackets`): same JSON keys, same encodings (`i32::str` = integer written as a string, etc.), same field order as glaze.
3. **Structure mirroring the C++**: one Go file per C++ file, with the same function names in CamelCase. This way the origin of each line can be traced.
4. **Oracle**: the C++ server in Docker. `cmd/bfdiff` sends the same requests to both servers, with a fresh account on each side, and compares the decrypted responses.
5. **Phase 1 replaced**: the PostgreSQL database, the JSONB state and the fixture replay are dropped in favour of the port. We keep `crypto`, `protocol` (envelope, keys), `content` (files) and configuration through environment variables.

## C++ → Go conventions (to be followed throughout the port)
- Go module `bfserver`, Go 1.27, always through `scripts/go.sh` (container). Nothing is installed on the host.
- **Go packages**:

| Package | Contents |
|---|---|
| `internal/packets` | generated `*_gen.go` and `runtime.go` |
| `internal/db` | SQLite, migrations, drogon-style API |
| `internal/cache` | `ServerCache`: MST, system tables |
| `internal/archive` | `UnitArchiver`, missions, AI… |
| `internal/forge` | balance settings, starter pack… |
| `internal/gme` | core of `gme/common` (a single package, to avoid cycles) |
| `internal/gme/<domaine>` | modules of `gme/common` specific to a batch: `boot`, `mission`, `inventory`, `summon`, `events`, `challenge`, `social`, `raid` |
| `internal/gme/handlers` | registration table (221 requests, 188 handlers) and dispatch; the handlers in one sub-package per domain |
| `internal/server` | HTTP routes, like the drogon controllers |
- **Names**:
  - Go type = exact KDL name (`UserPresentInfo`);
  - Go field = KDL name in CamelCase (`present_id` → `PresentID`; "id" and "url" become upper case; see `cmd/genpackets`);
  - C++ function `gme::fooBar` → `gme.FooBar`; handler `HANDLEF(PresentList)` → `handlers.PresentList`.
- **Database**:
  - SQL copied **word for word**, with the arguments in the order the `$n` appear, like drogon with SQLite;
  - rows read with `row.Int64("col")`, `row.String("col")`… like `row["col"].as<T>()`;
  - a transaction wherever the C++ server opens one.
- **Coroutines**: ordinary Go calls with a `context.Context` as the first parameter.
- **Randomness**: go through `internal/gme/rand.go`, which centralises the random draws. The random fields are listed in the `bfdiff` normalisation.
- **Comments** in English; the behaviour of the C++ server takes precedence, even if it looks odd. We write `// ISO C++ : …` when we keep an oddity.

## Tests
- `scripts/go.sh test ./...`: unit tests, including the packet round trip on the real corpus.
- `bfdiff`: scenarios (sequences of requests) played on the oracle and on Go, compared field by field, with the volatile fields normalised (dates, random ids, draws).
- Full regression, scenario by scenario, against a single Go image: `data/diff/integ/regression.sh` then `python3 data/diff/integ/bilan.py` (outside git; procedure in [phase1.md](phase1.md#developing-go-in-a-container)).
- The emulator: `scripts/emu.sh`, saves modified in the database to go fast ([phase1.md](phase1.md#testing-on-the-android-emulator)).

## Progress
| Batch | Contents | Status |
|---|---|---|
| A | `cmd/genpackets` and `internal/packets` (KDL → Go), round trip on the corpus | ✅ 668 structures and 8 enums; JSON byte-identical on the 115 captured responses; 1,054 identical cases against a C++ glaze bench. To write, go through `packets.Marshal` (`encoding/json` escapes `<>&`). `PermitPlace*` are stubs: graft the JSON like `injectPermitPlace`. |
| B | `internal/db`: SQLite, migrations copied from `MigrationManager.cpp`, drogon-style API, `PacketInterface` | ✅ 124 migrations; schema identical to the oracle's (93 tables, 108 indexes). The getters panic like the C++ exceptions: recover with `db.Recover` (F). |
| D | `cmd/bfdiff` and oracle + Go Docker stack, scenarios taken from the corpus | ✅ oracle against oracle: 0 differences with the rules (`cmd/bfdiff/scenarios/corpus.rules.json`). The draws seeded by `std::hash(user_id)` require unit tests. |
| C | `internal/cache` (`drogon/ServerCache*`, `ServerConfig`), `internal/archive`, `utils/` (≈ 8,000 lines) | ✅ startup logs identical to the oracle; randomness and hashing identical to libstdc++ (169 vectors). Empty forge hooks: behaviour of the oracle, without a `./balance` directory. |
| F | framework: HTTP controllers (`controller/`), `GimuServer`, handler table, `HandleResult`, errors | ✅ bfdiff: 31/31 framework steps identical (logins, `/dls`, HTTP errors, rejected envelopes). 221 registrations (188 handlers), identical keys. PostgreSQL removed from the dev stack, SQLite in the `bfdb` volume. |
| G0 | extended core, in `internal/gme` (≈ 7,500 lines): `Common`(+`Warehouse.cpp`), `Transactions`, `GameDay`, `GameClock`, `GameWeek`, `Relations`, `Sandbox`, `Energy`, `ExtraSkills`, `Town`, `RaidRequest`, and the `Friends`/`FriendPoints`/`HelperLends`/`Gifts` cycle | ✅ 6,800 lines of Go, SQL checked word for word (0 deviations). Byte-identical to the oracle's database: squad, units, item storage, town, seeded friend lists, gifts. Startup wired by the forge in `main.go`. |
| FG | `internal/forge` (28 files): `Rules`, `Tuning`, `ClearLog`, `RepeatClear`, `SquadCheck`, `StarterPack`, `Capture`, `ArchiveOverlay`, `MstOverlay`… | ✅ `forgeStatus.php` and `forgeClears.php` byte-identical. Full startup in `main.go` (forge, G0, archivers, then the batch loaders). |
| H | batches by domain: `common` modules in `internal/gme/<domaine>`, handlers in `internal/gme/handlers/<domaine>`, registered by `init()` | ✅ see below |

**Porting a handler** (README of `internal/gme/handlers`): in `internal/gme/handlers/<domaine>/`, write
`func init() { handlers.Register("PresentList", PresentList) }` and
`func PresentList(ctx context.Context, s *handlers.Session, json string) (handlers.HandleResult, error)`.
A returned error or a panic counts as a C++ exception. Add the startup step, if any, in `cmd/bfserver/main.go`.

**Batches by domain and order** (dependency map of 11-07):

| Batch | Domain | Size | Depends on |
|---|---|---|---|
| L4 | summons, selectors, wheel, slots, mystery chest | ≈ 5,000 | core |
| L8 | events, tokens, exchange, login campaign, achievements, daily challenges and tasks | ≈ 6,000 | core, forge |
| L6 | Arena, Colosseum, Frontier Hunter, orbs | ≈ 6,900 | L8 |
| L2 | units, items, spheres, town, journal, shop | ≈ 8,700 | L8 (`DailyTask`), L6 (`HunterOrbs`) |
| L5 | friends, gifts (`Present`), guilds, reset | ≈ 7,700 | L4, L8 |
| L7 | raids | ≈ 9,600 | L2, L5, L8, `MissionRuns` (L3) |
| L3 | missions (`Mission.cpp`, 2,100 lines, aggregator), campaigns, permits, Frontier Gate, keys | ≈ 7,000 | almost all batches |
| L1 | `Initialize`, `UserInfo`, home, tutorial, transfer, announcements (aggregators) | ≈ 3,600 | all batches |

Order: L4 and L8, then L6, L2 and L5, then L7 and L3, then L1. A batch that needs a module not yet ported stubs it in its own package, without touching the others'.

**Mapping to the handler sub-packages** created by F: L4 → `summon`, L8 → `events`, L6 → `challenge`, L2 → `inventory` and `unit`, L5 → `social`, L7 → `raid`, L3 → `mission` and `campaign`, L1 → `boot`. The `common` modules go into `internal/gme/<domaine>`. `SoundRoom` moves from L2 to L8, because `Achievements` depends on it. The sub-package that actually registers each handler is in `handlers/stubs.go` (`Domain`, checked by `TestHandlerDomainsMatchRegister`).

**Parallel tests**: each batch starts its own Go server, with `BF_TAG=<lot> docker compose -p bf-<lot> -f docker/dev/compose.yaml up -d --build bfserver`, then `BFDIFF_NET_B=bf-<lot>_default scripts/bfdiff.sh run -a http://oracle:9960 -b http://bfserver:8080 …`.

**Testing tip (L4)**: prepare accounts on the oracle, then copy its SQLite database (backup made in its container) into the Go server's volume. Both servers start from the same state. See `data/diff/l4/prepare.sh` and `cmd/bfdiff/scenarios/l4-preparation.json`.

| Batch | Status |
|---|---|
| L4 | ✅ 7 requests, 52/52 bfdiff steps identical to the oracle (3 runs); `RewardsMenu` is registered here, not in `events`. |
| L8 | ✅ 125/125 bfdiff steps identical to the oracle. Also ported `VideoAdSlotsClaimBonus` and `ControlCenterEnter`. Pitfall: pass `ErrorOnUnknownKeys: true` where the C++ server reads a file with the default glaze options. |
| L6 | ✅ 20 requests; 65/65 identical steps. Entry points for L3: `SpendHunterOrb`, `ChargeHunterOrbForStart`, `Frohun.*`… (README). |
| L2 | ✅ All the unit, item, town, shop and journal requests. Corpus without the missions: 120/120 (database copied from the oracle); `l2-units` 60/60, `l2-rejections` 35/35. `TrialDeckGet/Edit` and `SummonerJournal*` are registered in `unit`. Startup: `loadSummonerJournalArchive`, `syncUnitStatBasis`. |
| L5 | ✅ 29 requests; 165/165 identical steps (friends 45, guilds 98, gifts 22). `Present` (PresentList/Receipt) is registered in `social`. bfdiff rules: `cmd/bfdiff/scenarios/l5.rules.json`. |
| L7 | ✅ 41 raid requests; 116/116 identical steps. `MissionRuns` is ported in `internal/gme/mission/mission_runs.go` for L3. bfdiff rules: `l7.rules.json`. |
| L3 | ✅ 29 handlers: missions (`MissionStart`, `MissionEnd`, `MissionContinue`, `MissionRestart`), dungeon and permit events, dungeon keys, Frontier Gate (7), Grand Quest (`campaign`, 11). Modules in `internal/gme/mission` (`MissionBreak`, `PermitPlace`, `ResearchLab`, `FrontierGate`, `Campaign`). bfdiff: `l3-missions` 99/99; full phase 0 corpus 128/128, oracle database copied (`data/diff/l3/copy-oracle-db.sh`). Rules: `l3.rules.json`. |
| L1 | ✅ 24 requests. Corpus: 115/115 identical without the 8 state requests of L2/L3; `l1-home` 47/47, `l1-transfer` 31/31, `l1-account` 12/12. `AreaInfo`, `GetScenarioPlayingInfo` and `RaidUpScenarioInfo` are in `boot`. Its provisional ports of the L2, L3, L6 and L7 functions were removed at integration. |
| I (part 1) | ✅ Provisional L2/L6/L7 ports removed: they were identical to the real ones. Direct calls between batches, stubs removed except those of L3. 188/188 handlers registered. Combined run, all identical: L1 12+12, 47, 31; new account 12; framework 31; corpus without L3 120/120; L2 60, 35; L4 46, 6; L5 45, 98, 22; L6 65; L7 116; L8 32, 60, 33; cross-batch 9/9. Scripts: `data/diff/integ/`. |
| I (part 2) | ✅ Provisional ports `internal/gme/boot/l3_*.go` removed: identical to the real code down to the comments (the real one also has `RecordMissionBreak` and `ClearMissionBreak`). Direct calls: `handlers/boot` → `internal/gme/mission` (MissionBreak, PermitPlace) and `handlers/mission` (`DungeonKeyState`, defined in DungeonKey.cpp), like `handlers/social`. Waiting variables and `NotPortedError` removed; only `gme.BuildHelperLists` remains a variable (the core cannot import `handlers/social`). Zero stubs (`TestNoStubs`). Combined regression: 999/999 identical steps (summary below). Emulator: full run without errors. Docs: phase1, README. |

## Summary
Port completed on 2026-11-08: about 90,000 lines of Go written by hand (plus 65,000 generated, 24,000 of tests), for the 103,000 lines of the C++ server.

**Verified identical against the oracle**
- The 188 handlers (221 ids) are registered, without stubs. The regression plays them all, each at least once successfully on both sides (931 game steps).
- Combined regression of 11-08: image `bfserver:integ`, 21 scenarios played one after the other, each with its rules and its preparation. Result: 999/999 identical steps.

| Scenario | Identical |
|---|---|
| phase 0 corpus, oracle database copied | 128/128 |
| `new-account`, framework (batch F) | 12/12, 31/31 |
| `l1-home`, `l1-transfer`, `l1-account` (A, B) | 47/47, 31/31, 12/12, 12/12 |
| `l2-units`, `l2-rejections` | 60/60, 35/35 |
| `l3-missions` | 99/99 |
| `l4-summons`, `l4-tutorial` | 46/46, 6/6 |
| `l5-friends`, `l5-guilds`, `l5-presents` | 45/45, 98/98, 22/22 |
| `l6-challenges` | 65/65 |
| `l7-raids` | 116/116 |
| `l8-reads`, `l8-events`, `l8-corpus` | 32/32, 60/60, 33/33 |
| cross-batch (`GuildTrade` → guilds, `SlotAction` → journal) | 9/9 |

- Other evidence: startup (identical logs), SQLite schema (93 tables, 108 indexes), packet JSON (byte-identical on the corpus), libstdc++ randomness and hashing (169 vectors).
- Real client on the emulator, fresh account: tutorial, home, Presents box, summon, first quest (`MissionStart`, `MissionEnd`), retry, daily wheel. Summary: 65 game requests and 2,570 files, no errors.

**What bfdiff does not compare** (unit tests, cases checked by hand against the C++ server)
- The draws of the process engine: summon, fusion, wheel, loot, unit type, town harvests. The rules ignore their values, but keep the types, keys and lengths.
- The lists seeded by `std::hash(user_id)` (NPC friends, wished gifts): they can only be compared with identical accounts, hence with the oracle database copied.
- Dates and countdowns, compared within 300 s.
- What no scenario plays:
  - simultaneous requests and SQLite conflicts (`SQLITE_BUSY`);
  - day, week and season rollovers (frozen-clock tests only);
  - raids with several real clients.
- The internal branches that no scenario reaches, noted by the batches. Unless stated otherwise, unit tests check them against the C++ server:
  - missions: EXP bonus (leader skill 97, booster), first-clear Zel and Karma (no low mission gives any), run at level 999;
  - raids: a `MissionEnd` that cashes in an older run of the room (neither unit test nor bfdiff);
  - category 2 daily challenges: the data contains none;
  - Trials of the Gods achievements (band 37000): never reached, in C++ as in Go (oddity kept);
  - `UnitMix` draws (SP, Omni Emperor);
  - forge overrides (`rules.json`, `summon_rotation.json`, capture rules): the oracle has no `./balance` directory, they are compared against nothing;
  - gate 8560 and unit 60595: their path depends on the week, a run plays only one of them (the same on both sides).

**Intended or known deviations** (details in the package READMEs)
- Files, `/dls`, gzip, HTTP headers, `/healthz`: see [internal/server/README.md](../internal/server/README.md#intended-deviations-from-the-oracle).
- JSON read errors: glaze's position and text are approximated, not reproduced. A few hand-written structures are read in two passes, with the same acceptance.
- Some handlers mask the tokens in their logs, others log the whole request, token included (`ItemEdit`, `FriendGet`), like the C++ server.
- SQLite 3.54.1 (modernc) instead of 3.52.0; the order of `std::unordered_map` is not reproduced (the C++ callers sort).

**Still to do**
- Replay the run on the real phone (Fold 5).

Done on 2026-11-08, after the port:
- PostgreSQL as a choice ([postgresql.md](postgresql.md));
- game files on S3 ([s3.md](s3.md));
- configuration through environment variables only: `config.Load` and `BF_CONFIG` removed, `features.json` and `notice_info.json` replaced by `BF_FEATURES` and `BF_NOTICE_*`.
Each mode verified at 999/999 against the oracle.

Done on 2026-11-08, at the maintainer's request: removal of the old phase 1. Gone are `internal/game`, `internal/store`, `internal/gumilive` and the `pgx` dependency, as well as the PostgreSQL container `bf-dev-db-1`, its volume `bf-dev_pgdata` and the batches' Docker images.
