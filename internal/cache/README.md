# internal/cache

Port of `drogon/ServerCache.cpp`, `ServerCache.hpp` and `ServerCacheMst.hpp`: the MST tables, the system files and the derived indexes, loaded once at startup.

| Go file | Origin |
|---|---|
| `server_cache.go` | `ServerCache.hpp`: the type, `TopologyPermits`, one accessor per table or index (same names) |
| `setup.go`, `setup_tables.go` | `ServerCache::Setup`: same loading order, same indexes, same logs |
| `server_cache_mst.go` | `ServerCacheMst.hpp`: the keys of the `auto_cache` envelopes |
| `forge.go` | hooks to forge (batch G): `forge::LoadMst`, `setBalanceRoot`, `noteRepeatRewards` |
| `migration_env.go` | what `db.MigrationEnv` reads from the cache |
| `instance.go` | `theServer()->cache()`: `Instance`, `SetInstance` |
| `cachetest/` | for the tests: the cache loaded on the oracle's data |

## Usage

```go
c := cache.New()
err := c.Setup(f.Server(), cache.Options{BaseDir: f.Dir, BindHostname: f.BindHostname(), Log: log})
cache.SetInstance(c)                         // GimuServer (batch F)
c.FillMigrationEnv(&env)                     // AchievementTradeMst, UnitEvoMst
units := c.UnitMst()                         // []packets.UnitMst
ids, ok := c.MissionsByDungeon().Get(9000002) // std::map: sorted iteration through All()
c.VortexDayPermits(2).Dungeons.Values()      // std::set: sorted slice
```

- The accessors return the cache's data (the C++ `const auto&`): do not modify them. A handler that alters a response (`InitializeResp resp = cache.initializeResp()`) first makes a deep copy of it (`util.DeepCopy`).
- `std::set` and `std::map` become `util.SortedSet` and `util.SortedMap`: PermitPlace iterates over these permits in id order.
- The tables are read like `glz::read_file_json`: an unknown key is an error, and a missing or unreadable table makes `Setup` fail (the C++ server throws and does not start).
- The overrides from `<balance_root>/server/mst` go through `Options.Forge`; without a hook, `LoadMst` is exactly `LoadJson`, which is what the oracle does (its `./balance` does not exist). `unit_mst_homebrew.json` and `<balance_root>/server/unit_mst.json` are ported here.
- `Options.Now` replaces `system_clock::now()` (window of the login campaign). `Options.BaseDir` replaces the C++ `chdir` (including for the `./game_content/content/dungeon/*_EN.png` banners).
- `features.json` and `notice_info.json` from `system_root` are settings: they come from `Options.Features` and `Options.NoticeInfo` (`BF_FEATURES`, `BF_NOTICE_ID`, `BF_NOTICE_URL`); when nil, the C++ defaults (`config.Features("")`, `config.DefaultNoticeInfo()`, same bytes as the files). `brave_slots.json` is still read from `system_root`.
- The files are read through `internal/storage` (disk, or S3 bucket with `BF_STORAGE=s3`): tables through `util.LoadJSON*`, existence checks (`_EN` banners, overrides) through `storage.Stat`, on the bucket index.
- `Dls()` returns the /dls response already encrypted (SREE), like `m_dls`.
- `BalanceTunedUnits()` returns the vector that GimuServer passes to `UnitArchiver::applyBalanceStats`.

## Tests

`scripts/go.sh test ./internal/cache/...` (skipped without `data/` and `upstream/`):

- `TestOracleBootLogs`: the 20 lines the oracle logs while loading the cache (indexed missions, dungeon gems, permits of the trials, of Frontier Hunter, of Grand Quest, of the Frontier Gate, Vortex tiles and rotation) are identical.
- `TestInitializeAgainstOracle`, `TestUserInfoAgainstOracle`: the tables the handlers copy from the cache are those of the captured responses (`data/corpus`), including the client's area table (`3SG2wX0R`) and the campaign window.
- `TestDls`: decrypted /dls equal to the corpus one.
- `TestUnitOverlays`: homebrew units and balance overrides, absent from the oracle's data.

## Hooks left to the other batches

- forge (G): `ForgeHooks` (merging of the MSTs, `noteRepeatRewards`).
- G0: the shared clock if it becomes configurable (`Options.Now`); the other fields of `db.MigrationEnv` (`UnixNow`, `GameDayShiftAt`, `DayClockKeys`, `RandomElgifSkillSQL`, `ElgifUnitID`).
