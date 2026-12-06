# internal/gme/raid

Port of the `gme/common` modules of batch L7: the classic Raids (namespace `gme::raid`). One Go file per C++ file, same names in CamelCase, SQL copied word for word. The 41 handlers are in `internal/gme/handlers/raid`; the battle serials (`MissionRuns.hpp`) are in `internal/gme/mission` (ported there for batch L3).

| Go file | C++ origin |
|---|---|
| `raids.go` | `Raids.hpp/.cpp`: raid player, orbs (dawn) recomputed on read, permits, worlds, solo room |
| `raid_rooms.go` | `RaidRooms.hpp/.cpp`: rooms, lazy pruning (absent members, host, return to the lobby), ROOM response, `9PS8BLiC` |
| `raid_room_search.go` | `RaidRoomSearch.*`: RaidRoomList (search, friends, auto, guild) and its dummy rows |
| `raid_field.go` | `RaidField.hpp/.cpp`: runs, movement (routes, teleport), client events, victory, field state |
| `raid_battles.go` | `RaidBattles.hpp/.cpp`: scaled archive waves, boss parts, `8aiBoHg5` rows |
| `raid_camp.go` | `RaidCamp.hpp/.cpp`: rest at the camp (healing by ticks, `GetCampHeal` = `campHeal`) |
| `raid_items.go`, `raid_items_store.go` | `RaidItems.*`, `RaidItemsStore.cpp`: set, reserve, bag, synthesis at the camp |
| `raid_rewards.go` | `RaidRewards.*`: MissionEnd payout, medals, loot, class-up |
| `raid_origin.go` | **not in the C++ server**: Go extension X8, the original raids from `server/raids.json` (route groups, boss part figures, loot of destroyed parts); without the file, nothing changes ([docs/intended-deviations.md](../../../docs/intended-deviations.md)) |
| `raid_chat.go`, `raid_black_list.go`, `raid_stats.go` | lobby chat with stamps, blacklist, `6nqGvdY1` archives |
| `common.go` | cache, log, clock, C conversions (`strtoll`, `atoi`, `from_chars`, `getline`) |

Conventions: a returned `std::optional` becomes a pointer (nil = empty), a `std::variant<valeur, raison>` becomes `(valeur, raison, ok)`, a `stat::` namespace becomes `Stat*` constants. Time comes from `gme.SystemClock`; ItemMixOrders comes from batch L2 (`inventory.ParseMixOrders`, `inventory.ParseMixMaterials`).

## Entry points

- **UserInfo (L1)**: `SeedRaidDecks`, called directly by `internal/gme/handlers/boot`.
- **Missions (L3)**: `mission.IssueMissionSerial`, `mission.MissionForSerial`, `mission.KMissionRunSerialFloor`.
- No startup loader: `GimuServer::initAndStart` calls nothing from these files.

## Random rolls

Harvesting (`rollHarvest`, `std::mt19937` seeded once by `std::random_device`) goes through `handlers/raid.HarvestRoll`, which tests can replace; it is not reproducible in C++ either. The wave chosen for a route battle is `serial % waves` (battle serial, AUTOINCREMENT): deterministic for an identical database.

## Tests

`scripts/go.sh test ./internal/gme/raid/ ./internal/gme/handlers/raid/ ./internal/gme/mission/`: fresh and migrated SQLite databases, frozen clock, hand-written MST tables. Orbs (recharge, saved clock), solo room and lazy closing, pruning and host handover, run (multi-step movement, teleport, damage at most once, victory, time out, "*" countdown), camp, bag and set (stacks, caps, swap, synthesis), RoonItemEdit item storage, lobby (stamp forms, resend, rate), blacklist, archives, payout (capped zel/karma, medals, bag, loot, class-up), search (password, friends, blacklist); the 41 registered handlers, and complete runs (solo, camp and shop, victory and idempotent MissionEnd, shared room).

bfdiff (`cmd/bfdiff/scenarios/l7-raids.json`, 116 steps, all 41 requests; procedure `data/diff/l7/prepare.sh`, outside git): four accounts prepared on the oracle (`l7-preparation.json`, twice), switched to Sandbox, database copied into the Go server. 116/116 identical to the oracle in parallel and offset by 1.1 s, with `-add cmd/bfdiff/scenarios/l7.rules.json` (timers and durations, AUTOINCREMENT ids, item drawn by harvesting, HH:MM time of the lobby).

## Known deviations

- `applyHelper` rereads the saved helper with the core's `glz::generic` reader, wrapped in two objects: a helper nested 255 levels deep, read by the C++ server, would be rejected here.
- `RaidHelperPeek` (`glz::raw_json`) is reread by a small hand-written reader (`handlers/raid/common.go`): keys compared byte by byte, without glaze's key hashing; same raw text for a valid body.
- The C++ "Serialization error" branches do not exist: `packets.Marshal` cannot fail on these packets. The logged read error messages differ from `glz::format_error`.
