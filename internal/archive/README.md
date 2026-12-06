# internal/archive

Port of `gimuserver/archive`: the server's archives (`archive_root`, joppe2001's data repository) and what the handlers draw from them. The archive types (`archive.hpp`) are generated in `internal/packets`.

| Go file | Origin |
|---|---|
| `unit_archiver.go` | `UnitArchiver` (unit.json); `FromArchivedUnit` (`gme::fromArchivedUnit`) |
| `mission_archiver.go` | `MissionArchiver`: mission.json, ai.json, mimic.json, mission_variants.json, boss_drops.json, the seven blocks of MissionStart |
| `mission_overlay.go` (+ `_linux`, `_other`) | `MissionOverlay.cpp`: hand-made battles from `<balance_root>/server/missions`, reloaded every 2 s (disk or S3 bucket through `internal/storage`; in a bucket, the ETag stands in for the inode) |
| `gacha_archiver.go` | `GachaArchiver` (gacha.json) |
| `forge.go` | hooks into forge (batch G) and `MergeRecords` (`forge::mergeRecords`) |

## Usage (order of GimuServer::initAndStart)

```go
opts := archive.Options{BaseDir: f.Dir, Log: log}
archive.UnitArchiverInstance().Setup(server, opts)
archive.UnitArchiverInstance().ApplyBalanceStats(c.BalanceTunedUnits())
archive.MissionArchiverInstance().Setup(ctx, server, c, opts) // ctx stops the reloading; a second Setup stops it and waits for it first
archive.GachaArchiverInstance().Setup(server, c, opts)

rec, ok := archive.MissionArchiverInstance().Lookup(id) // deep copy, overlay first
ma.RollVariants(&rec); ma.ApplyCaptureFloor(&rec, 40); ma.ApplyBossDrops(&rec)
ma.PopulatePacketMissionNumInfo(&rec, &resp.MissionNum) // … PopulatePacketAIMst, MonsterMst…
```

- The C++ overloads of `populatePacket` become `PopulatePacket<Type>`; a `std::optional<std::vector<T>>` becomes `**[]T` (nil: block absent).
- As in C++, loading errors are logged and leave the archiver empty; `Lookup` logs a missing id.
- `Lookup` returns a deep copy: MissionStart can modify it without touching the archive.
- Random pulls go through `util.RandomUInt` (unseeded, like the C++ server); `SummonFrom` sorts with `util.Sort` (libstdc++'s non-stable `std::sort`).
- Without `Options.Forge`, there is no archive override (`ai.json`, `gacha.json`, `boss_drops.json`) and `tuning()` takes its defaults (capture floor 40).

## Tests

`scripts/go.sh test ./internal/archive/...` (skipped without `data/` and `upstream/`):

- `TestArchiversAgainstOracleLogs`: same counts as the oracle (2,260 units, 3,386 missions, 470 AIs, 21,012 variants in 320 missions, 2,120 boss lines and 4,741 slots, 44 gates).
- `TestMissionStartAgainstOracle`: the three MissionStart requests of the corpus replayed (with the variants drawn by the oracle): groups, monsters, AI, skills identical; `drop_info` of the same shape (unseeded draw).
- `TestMissionOverlay`: one hand-made battle accepted, one rejected, one badly named file, one removal.
- Encoders (AI, skills, resistances, `lowerTrimmed`), `MergeRecords`, draw of the unit types.

## Known deviations

- `std::unordered_map` (`All()`): iteration order not reproduced; the C++ callers sort.
- Read errors of an override file: the text follows `glz::format_error` without matching it.
