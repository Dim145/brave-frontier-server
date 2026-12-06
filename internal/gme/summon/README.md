# internal/gme/summon

Port of the `gme/common` modules of batch L4 (summons and lotteries). One Go file per C++ file, same names in CamelCase, SQL copied word for word. The handlers are in `internal/gme/handlers/summon` (Gacha, UnitSelectorGachaTicket, RewardsMenu).

| Go file | C++ origin |
|---|---|
| `summon_gates.go` | `SummonGates.hpp`: rail, tutorial gate, payment methods |
| `summon_rotation.go` | `SummonRotation.hpp/.cpp`: featured banners of the week, `summonRotation.php`, `summonUnits.php`; typed views (batch W2): `SummonRotationAt`, `SummonUnitsAt`, `SummonRotation`, from which the text of the pages is derived byte for byte (`summon_rotation_ref_test.go`) |
| `summon_tickets.go` | `SummonTickets.hpp`: V2 tickets by type |
| `selector_banners.go` | `SelectorBanners.hpp`: tiles of the owned selectors |
| `selector_rotation.go` | `SelectorRotation.hpp/.cpp`: 6★ selector of the week, first selector at level 50 |
| `unit_pick.go` | `UnitPick.hpp/.cpp`: unit pick at 50 gems, race to level 999 |
| `brave_slots.go` | `BraveSlots.hpp/.cpp`: Brave Slots, medals, daily gift |
| `daily_spin.go` | `DailySpin.hpp/.cpp`: daily wheel |
| `mystery_chest.go` | `MysteryChest.hpp/.cpp`: mystery chests |
| `common.go` | cache, log, glaze reading of the hand-written structures (`LoadJson`) |

## Startup (`cmd/bfserver`, order of `server.PluginSteps`)

`LoadDailySpinArchive`, `LoadMysteryChestArchive`, `LoadBraveSlotArchive` after `GachaArchiver::setup`; `LoadSelectorRotation`, `LoadUnitPick`, `LoadSummonRotation` after the login campaign. Discord bot pages: `server.Deps{SummonRotationJSON: summon.SummonRotationJSON, SummonUnitsJSON: summon.SummonUnitsJSON}`.

## For the other batches

- UserInfo, Initialize, UpdateInfo (L1): `TutorialInProgress`, `HideTutorialGacha`, `ApplyWeeklyRail`, `ApplyFeaturedNotes`, `ApplyWeeklySelector`, `SelectorGachaCategories`, `AddUnitPick`, `AddUnitPickTickets` (any response that sends `gme.LoadSelectorTickets`), `LoadSummonTicketsV2`, `GrantStarterSelectorIfDue`, `LoadBraveMedals`, `GrantDailyBraveMedals`, `LoadDailySpin`, `GetDailySpinWheel`, `GetDailySpinGemLabel`.
- Present (L5), FrontierGate (L3): `GrantSummonTicketV2`, `LoadSummonTicketsV2`. Mission (L3): `LoadSummonTicketsV2`.
- Renames forced by Go (type and function with the same name): `unitPickOffer` → `GetUnitPickOffer`, `dailySpinWheel` → `GetDailySpinWheel`, `dailySpinGemLabel` → `GetDailySpinGemLabel`. Overload without argument: `weeklySelectorPool()` → `WeeklySelectorPoolNow`.

## Dependencies on other batches

Summoner's Journal (`gme::addJournalProgress`, SummonerJournal.cpp): `inventory.AddJournalProgress` and `inventory.KJournalTaskBraveSlots` (batch L2, `internal/gme/inventory`), called directly by `PlayBraveSlot`. No stub.

## Tests

`scripts/go.sh test ./internal/gme/summon/ ./internal/gme/handlers/summon/` (oracle cases skipped without `data/` or `upstream/`):
- startup logs identical to the oracle's; featured gates and selector of the week from the oracle's dump (exact `mt19937(0x6BF5EC7)` shuffle);
- GachaList response identical byte for byte to the oracle's (`http_log_Uo86DcRh_20261107_175543.log`);
- V2 tickets, unit pick tiles and tickets, wheel (guaranteed Gem, reset), Slots, chests, first selector; each handler (rejections included).

bfdiff (`cmd/bfdiff/scenarios/l4-*.json`, procedure in their description): 52 steps identical to the oracle, including `summonRotation.php` and `summonUnits.php` down to the text.

## Known deviations

- Logs: archive paths resolved (absolute); read error of a hand-written structure brought closer to `glz::format_error`; the requests that RewardsMenu logs have their tokens masked.
- `SelectorReq` (UnitSelectorGachaTicket) is read in two passes (`IKqx1Cn9` by `internal/packets`, `CGHaOZda` by the forge's glaze reader): same acceptance, only the error message differs.
