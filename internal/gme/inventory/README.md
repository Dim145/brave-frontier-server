# internal/gme/inventory

Port of the `gme/common` modules of batch L2 (units, items, spheres, town, journal, shop). One Go file per C++ file, same names in CamelCase, SQL copied word for word. The handlers are in `internal/gme/handlers/inventory` (ItemEdit, ItemSphereEqp, ItemFavorite, ItemSell, ItemMix, ShopUse, TownUpdate, TownFacilityUpdate) and `internal/gme/handlers/unit` (DeckEdit, TrialDeckGet/Edit, UnitFavorite, UnitEvo, FeSkillGet, UnitOmniEvo, UnitMix, UnitSell, DbbBond, UnitBondBoost, UserSummonerInfoEdit, SummonerMix, SummonerSkillGet, SummonerJournalInfo/TaskRewards/MilestoneRewards).

| Go file | C++ origin |
|---|---|
| `battle_items.go` | `BattleItems.hpp`: battle item bar and bonus bar (EXP boosters), spending for a battle |
| `dbb.go` | `Dbb.hpp`: Dual Brave Burst (pairs, golems, eligibility, blocks `sxorQ3Mb` / `tR4katob`) |
| `fe_skills.go` | `FeSkills.hpp`: SP enhancements (`fe_skill_info`) |
| `item_mix_orders.go` | `ItemMixOrders.hpp`: list of crafting orders, materials of a recipe |
| `omni_plus.go` | `OmniPlus.hpp/.cpp`: imp caps and SP of an Omni+ level |
| `balance_sync.go` | `BalanceSync.hpp/.cpp`: owned units re-curved onto the effective unit_mst |
| `summoner_journal.go` | `SummonerJournal.hpp/.cpp`: Summoner's Journal (archive, counters, claims, response) |
| `auto_sell.go` | `AutoSell.hpp` (namespace `gme::autosell` -> variable `AutoSell`, constants `AutoSell*`) |
| `summoner_progress.go` | `SummonerProgress.hpp/.cpp`: Avatar gains, credit, Chapter 3 squads |
| `common.go` | cache, log, standard library conversions |

## Startup (`cmd/bfserver`)

- `LoadSummonerJournalArchive(archiveRoot)`: step `gme::loadSummonerJournalArchive` (after `loadBraveSlotArchive`, order of `server.PluginSteps`).
- `SyncUnitStatBasis(ctx, d)`: step `gme::syncUnitStatBasis`, after `gme::loadDayShifts` (`server.BeginningAdviceSteps`). Never throws.

## Entry points for the other batches

- **Missions (L3, `Mission.cpp`)**: `ParseUseItemLog`, `MissionUsesOwnedLoadout`, `ConsumeLoadoutItems`, `LoadEquipBar`, `FindExpBooster`, `SpendExpBooster`, `LoadBonusBar`, `AppendBonusBar`; `AutoSell.IsOn`, `AutoSell.SellDrops`; `Ep3QuestGain`, `RegularQuestGain`, `LifetimePlayerExp`, `IsChapter3Quest`, `CreditSummoner`, `KPlayerExpPerSummonerExp`; `FeSkillSetParse`.
- **Campaigns (L3, `CampaignReceipt.cpp`)**: `AutoSellSerialCode`, `AutoSell.Toggle`.
- **Raids (L7)**: `ParseMixOrders`, `ParseMixMaterials` (`RaidItemMix`, `RaidItems.cpp`).
- **Journal**: `AddJournalProgress` and the `KJournalTask*` keys (Brave Slots, fusion, selling, evolution…), `ClaimJournalTask`, `ClaimJournalMilestones`, `BuildSummonerJournal`.
- **Units**: `DbbIDForPair`, `DbbGolemElement`, `DbbEligible`, `DbbElementOf`, `DbbElementPair`, `KDbbMaxBondLevel`, `FillDbb` (blocks passed by pointer) / `FillDbbOptional` (`std::optional` blocks); `OmniImpBonus`, `OmniSpStep`, `KOmniPlusMaxLevel`; `FeSkillSet` (`Has`, `Size`, `Add`, `Str`), `FeSkillSetSplit`, `FeSkillSetID`; `SummonerLevelFor`, `ElementLevelFor`, `SummonerLevelUpSp`, `SeedSummonerDecks`.

C++ static methods: `FeSkillSet::parse/split/id` -> `FeSkillSetParse`, `FeSkillSetSplit`, `FeSkillSetID`. The iterated `std::map`s become `util.SortedMap`.

## Callers from the other batches

Direct calls, with no intermediate variable (this package imports only the core: no cycle):
- `internal/gme/summon` (batch L4, Brave Slots): `AddJournalProgress`, `KJournalTaskBraveSlots`;
- `internal/gme/handlers/boot` (batch L1, UserInfo): `SeedSummonerDecks`, `LoadEquipBar`, `LoadBonusBar`, `FillDbb`.

`TrialDeckGet` / `TrialDeckEdit` (trial squads) and `SummonerJournal*` are registered by `internal/gme/handlers/unit` (batch L2), not with the missions or the events; do not register them elsewhere.

## Tests

`scripts/go.sh test ./internal/gme/inventory/ ./internal/gme/handlers/inventory/ ./internal/gme/handlers/unit/`: fresh and migrated SQLite databases, hand-written MST tables, cases checked by hand against the C++:
- item use log (errors, C++17 evaluation order), bar spending, boosters, grafting of `nAligJSQ`;
- `FeSkillSet`, crafting orders and materials, Omni+, DBB golems and pairs, `FillDbb`;
- Journal: loading (unknown key rejected), capped counters, derived progress, claims, tiers, response;
- Avatar: Ep3 parameters, regular quests, cumulative thresholds, credit (caps, weapon), Chapter 3 squads; auto-sell;
- `SyncUnitStatBasis`: seeding, re-curve (growth kept, rounding), imp cap, new unit;
- handlers: names (strict UTF-8, invisible formatting), `Ti62XfZK` read as a `glz::generic`, trial squads, fusion checked by hand (EXP, imps, BB, second slot, price, stats table, seeded success roll), crafting (null entries from `operator[]`), item bars, shop, town.

bfdiff against the oracle: `cmd/bfdiff/scenarios/l2-units.json` (60 steps) and `l2-rejections.json` (35 steps), rules `l2.rules.json`, procedure `data/diff/l2/prepare.sh` (two rich accounts prepared on the oracle, database copied into the Go server). Identical to the oracle (two runs for `l2-units`).

## Known deviations

- `TrialDeckReq` and `OmniEvoBody` are hand-written `glz::meta`: read in two passes (`IKqx1Cn9` by `internal/packets`, the rest by the glaze reader of the forge). Same acceptance, only the error message differs.
- Unseeded UnitMix rolls (success, BB, SP, type, growth): by the process engine, in the C++ order; bfdiff ignores the EXP gained and the success type (`l2.rules.json`).
- `SyncUnitStatBasis`: the C++ commit callback becomes the error of `tx.Commit()` (same log).
