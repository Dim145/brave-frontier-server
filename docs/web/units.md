# Player units (batch W5)

Batch W5 completes the "Players" module of the web admin ([players.md](players.md), [../web.md](../web.md)): the Units tab of the player page becomes a filterable grid, and each unit has its own page, where it can be **given**, **edited** and **deleted**. The module stays `internal/webadmin/players` (header `pl-head` and tabs `pl-tabs` kept); the writes are in `internal/admincore/players_units.go`.

As in batch W4, each write:
- runs in a short transaction, after taking the game's write lock;
- writes its audit line in the same transaction;
- on rejection (bound, unknown unit, state), writes nothing to the database and is logged as rejected.

## Pages

| Route | Permission | Role |
|---|---|---|
| `GET /players/{id}/units?element=&rarity=&state=` | view | grid of tiles: thumbnail (the alternate one when the unit shows it), name, element, rarity or Omni+, level, type, marks (locked, leader, friend helper, in a squad, alternate art); filters for element, rarity, state, applied by the server, and at once with the script `sheet.js`; the player's alternate artworks; at the bottom, the give form with all its settings (the everyday gift goes through "Give…", [players.md](players.md)). BB, SBB and the instance are on the unit page |
| `GET /players/{id}/units/{uid}` | view | unit page: level, EXP within the tier, BB and SBB with their maximums, Omni+, equipped spheres, Elgif skill, enhancement SP, stats (base, additions, imps and their cap, overflow, total), uses, the ordinary and the alternate artwork; edit and delete forms |
| `POST /players/{id}/units/give` | `players.write` | give (`players.unit.give`) |
| `POST /players/{id}/units/{uid}/edit` | `players.write` | edit (`players.unit.update`) |
| `POST /players/{id}/units/{uid}/delete` | `players.write` | delete (`players.unit.delete`) |
| `POST /players/{id}/alt-arts/give` | `players.write` | unlock an alternate artwork (`players.altart.give`) |
| `POST /players/{id}/alt-arts/remove` | `players.write` | remove an alternate artwork (`players.altart.remove`) |

Page behaviour:
- A success redirects to the page, with a message.
- A rejection shows the page again with the message next to the form, fields kept.
- A reader sees everything, without forms; their writes are rejected (403).
- On pages that write, a player who is online or in battle triggers the warning from batch W4.

## Game calculations, shared

The fusion calculations are **moved as they are** from `internal/gme/handlers/unit/unit_mix.go` to `internal/gme/unit_calc.go`, without changing UnitMix:

| Function | Role |
|---|---|
| `gme.UnitExpForLevel` | cumulative EXP to reach a level |
| `gme.UnitLevelFromExp` | level reached with a total EXP |
| `gme.UnitStatAtLevel` | linear curve of a base stat |
| `gme.UnitSkillMaxLevel` | last step of a skill in `SkillLevelMst` |
| `gme.IsExtraPassiveSkill` | membership in `ExtraPassiveSkillMst` |

UnitMix calls them by their old names (`unitMixExpForLevel`…), which became simple relays.

The imp caps and the SP limit come from `inventory.OmniImpBonus` and `inventory.OmniSpStep`.

`admincore.UnitRulesFor(unité, omni)` gathers the bounds of a unit:
- maximum level and EXP pattern (`unit_mst`, `unit_exp_pattern_mst`);
- maximums of BB and SBB;
- imp caps (`ParamMax`, plus the bonus of the Omni+ level);
- highest Omni+ level that `unit_evo_omni_mst` knows for the unit's cost;
- cap of the SP limit.

## Give

**Through the Presents box** (the default, Q11):
- one present of type 6 per unit (one unit per present), 10 at most at once;
- the player claims each unit in the game, which creates it like an ordinary present: level 1, random type;
- an Elgif can carry a chosen skill (`unit_extra_skill`);
- a direct gift setting (type, level, BB, SBB, Omni+) filled with another value than the one the game gives is refused: nothing is sent, and the form keeps what was typed.

**Directly**:
- `gme.FromArchivedUnit` (chosen type, or random as the game does), then `gme.AddUserUnit`, which updates:
  - the unit guide;
  - the `unit_sum_cnt` counter;
  - an Elgif's skill;
  - the second sphere slot, hidden.
- Optional settings (level, BB, SBB, Omni+) are applied afterwards, with the edit's bounds, in the same transaction.
- The unit must be in the archive.
- The number of units stays under `Defines.MaxUnitCount` (4,000).
- The player sees the unit on the next return to the home screen (HomeInfo).

## Edit

On the page, only the **changed** fields are sent: a unit that is already outside the rules stays editable otherwise. Each requested group is checked against the game tables:

| Field | Rule |
|---|---|
| level, EXP | level from 1 to the unit's maximum; EXP within the tier (0 at the cap, reset to 0 when only the level changes). `total_exp` (the authoritative value) = EXP to reach the level + EXP within the tier |
| base stats | `base_*` = curve at the new level + type growth. The growth is measured as fusion does: base minus the curve at the level given by the old `total_exp`. It is kept, or removed, as chosen |
| type | 1 to 6 (Lord, Anima, Breaker, Guardian, Oracle, Rex); the stats do not change |
| BB, SBB | BB from 1 to its maximum (0 without Brave Burst); SBB from 0 to its maximum, 0 while the BB is not at its maximum (0 without SBB) |
| imps | from 0 to the cap (`ParamMax` + Omni+ bonus). If the Omni+ goes down, imps above the new cap follow it |
| Omni+ | Omni units (rarity 8) only, from 0 to the highest level in the table; the SP do not change |
| second slot | open: `sphere_ext` 1 and frame 0. Closed: frame -1, rejected if a sphere is equipped there (the player removes it in the game) |
| Elgif skill | ordinary unit: 0 or a row of `ExtraPassiveSkillMst`. An Elgif always carries its own (`add_extra_passive_skill_id`) |
| enhancement SP | `fe_sp + fe_used_sp ≤ fe_max_sp`; limit from 0 to 130 + the SP steps of the Omni+ levels reached; `fe_used_sp` cannot be edited (tied to `fe_skill_info`) |
| lock | `favorite_flg` |
| artwork | `unit_img_type`: 0 the ordinary artwork, 2 the alternate one, only if the player has unlocked the species' alternate artwork (`alt_art_locked`); the choice appears only for a species that has one |

**The species cannot be edited**: an evolution goes through the game.

The audit keeps the changed fields, before and after. The summary reads for example "unité 1002 (10011) : niveau 1 → 60, BB 1 → 10".

## Delete

The rejections:

| Case | Code |
|---|---|
| the player's last unit (at least one is needed) | `last_unit` |
| leader of a squad, including the leader of the active squad, which is also the helper unit friends see: the player changes leader in the game | `unit_leader` |
| unit in use (squads, trial and Grand Quest squads, DBB links on both sides: the "free" definition of `unit_evo.go`), without the "remove from squads" box | `unit_in_squad` |
| locked unit without its instance id typed again | `confirm_required` |

Then, in one transaction:
1. The unit's squad rows are removed, which leaves an empty spot, a state the client produces itself.
2. Its DBB links are removed (both columns).
3. Its equipped spheres return to item storage (`gme.ReturnEquippedSpheres`).
4. The unit's row is deleted.
5. Optionally, the game session is ended. This box is checked by default when a session is open.

**Question § 9.2 (squad that points to a deleted unit)**:
- The server never produces this state: it rejects, or removes the squad rows in the same transaction.
- The only remaining risk is the client that keeps its old list and sends it back through DeckEdit, which the server saves without checking. Hence the proposed end of session: the client reloads everything.
- The client's reaction to a squad that points to a missing unit has not been tested on the emulator: the question stays open, with no consequence as long as the admin does not create this state.

## Alternate artworks (batch AA2)

60 species of the game have an alternate artwork: their `unit_mst` row fills the five alternate frames (`ExtHomeImgPos`, `ExtDetailImgPos`, `ExtConfirmImgPos`, `ExtSummonImgPos`, `ExtSkillCutinImgPos`), and the client then shows `unit_ills_full_<id>_2.png`, `unit_ills_battle_<id>_2.png` and `unit_ills_thum_<id>_2.png` in their place. Illustrations only: the battle sprite does not change.

- A player unlocks the artwork of **one species** (one evolution form): a row of `user_unit_alt_art`, written by the Merit Shop, by an achievement (E58) or by the admin. Each of their units of that species can then show it (`unit_img_type` 2, chosen in the game or on the unit's page). An evolution into a form whose artwork is not unlocked brings the unit back to the ordinary one.
- **Units tab**, panel "Alternate artworks": the artworks unlocked, with how many units of the species the player has and how many show it; a "Remove" button per row (with a confirmation); a form to unlock one, among the species that have one and that the player has not.
- **Unlock** (`GiveAltArt`): rejected for a species without the alternate frames (`no_alt_art`) or already unlocked (`alt_art_owned`). No Merit points are spent.
- **Remove** (`RemoveAltArt`): the unlock row goes, and the units of that species go back to the ordinary artwork in the same transaction (`units_reset` in the audit). Rejected when the player does not have it (`alt_art_missing`). No refund: this is a correction, not the workshop's "delete a published artwork" (study § 6).
- The client reads the unlocks from the unit dictionary, which it receives at login, at the end of a mission and after a summon: a change shows at the next of these.
- The search of the admin tags these species "alternate art".
- **Merit Shop**: the original shop sells 25 of these artworks. The overlay file `server/mst/achievement_trade_mst.json` built by `scripts/merit_alt_arts.py` adds the other 34 (E58, batch AA3); the game shows them because the server publishes its Merit Shop table to the client with the offers it lacks (X37). The file's page then says "Applied at startup. Merit Shop published to the client: 34 offer(s) its table lacked (F_ACHIEVEMENT_TRADE_MST v…).", and its import preview counts them. Each new version of that table weighs about 11.5 MB on every phone: change the file rarely.

## Units published to the client (extension X9)

Giving a unit assumes the client knows it. The server tables carry 331 units that the client tables do not have; only one is in the archive, hence givable: 750257 "Trinity Goddess Htilit". As long as its batch is not imported, **giving it crashes the player's client** when the unit list opens.

- The overlay file `server/client_units.json` names the units to make known to the client and carries the rows they lack (SP enhancements, skill texts). The server publishes eleven unit tables to the client, including, since 2026-11-13, the unit texts (without them, fusion crashes the client) and their evolutions. Format, validation and effects: [../intended-deviations.md](../intended-deviations.md) (X9).
- It is imported through **Overlay › Import** (a single file, recognized by its shape), and read at startup: one import, one restart. With the 750257 batch, its page says "Appliqué au démarrage : 1 unité(s) publiée(s) au client, 26 ligne(s) dans les tables du serveur, 9 table(s) du client" (8 before 2026-11-13: its text row is added without changing the file).
- The preview also says how many evolutions are left out ("34 évolutions laissées (une unité ou un objet qu'elles nomment est inconnu du client)"); the startup log names them.
- The 750257 batch, its proof and the steps to import it: [../public-sources.md](../public-sources.md#3-rebuilding-the-public-data).
- No page of its own: the file's page, its versions, the dry run, the import and the export are those of the overlay.

## Units added to the archive (extension X10)

The server only gives a unit that has its entry in the unit archive (2,260 entries in the image). The same file `server/client_units.json` can carry `archive`, entries written like those of `unit.json`: after a restart, these units are given like the others (direct give, present, bulk send), and the catalogue says they are givable.

- An entry is only taken if the client knows the unit (its table, or `units` of the same file) and if it agrees with `unit_mst`: giving an added unit cannot crash the client. Validation, rejections, effects: [../intended-deviations.md](../intended-deviations.md) (X10).
- The import preview of the batch in use today (`unites-2026-11-13b/lot-2b-unites.json`) says "valide : 286 unités publiées au client, 906 lignes dans les tables du serveur, 11 tables du client (1907 ligne(s) en plus), 285 fiches ajoutées à l'archive des unités, 34 évolutions laissées".
- These units do not enter the gates, the weekly selector or the unit choices by themselves: a gate or a Bazaar offer must name them.
- The batch of the layers' units, its proof and the steps to import it: [../public-sources.md](../public-sources.md#3-rebuilding-the-public-data).

## Checks

- `BF_GO_COPY=1 scripts/go.sh test ./cmd/... ./internal/...`, `vet`, `gofmt`.
  - `internal/admincore/players_units_test.go`, on the oracle's tables and archive:
    - give through presents and directly (guide, `unit_sum_cnt`, hidden second frame);
    - level and `total_exp`, stats and type growth;
    - bounds of EXP, BB and SBB, imps, Omni+ and its caps, the second slot, the Elgif, SP;
    - rejections without effect and audited;
    - deletion: last unit, leader, squad, lock, sphere returned, DBB links cleaned, session ended, other players untouched.
  - `internal/webadmin/players/units_test.go`: pages, filters, edit, rejections, deletion, give, reader permissions.
  - Alternate artworks (batch AA2): `internal/admincore/players_altart_test.go` (`TestAltArts`: unlock, rejections, the artwork shown, the list, removal resetting the units, audit) and `internal/webadmin/players/altart_test.go` (`TestAltArtsTabAndPage`: panel, choice on the unit page, removal, reader permissions).
- PostgreSQL: `TestPostgresInventory` (1,174 queries checked) and `-tags bfpgtest` on `admincore`, `webadmin/players` and `gme/handlers/unit`.
- bfdiff with switches off: **999/999**, including `l2-units` 60/60 (calculations moved without change). Scripts `data/diff/w5/` (those of batch W4, stack `bf-w5`).
  - On the first run, `l3-missions` gave 93/99. The six differences were all on a single date (`a3vSYuq2.UT1SVg59[*].JATWnN57`), shifted by one second between the oracle and Go during the preparation: a clock race, unrelated to the batch.
  - Run again alone, in a new directory: 99/99.
- Browser: `BF_E2E_SCRIPT=docker/e2e/w5.py scripts/web-e2e.sh bf-w5_default`.
  - 12 screenshots `data/web/screens/w5-*` (tab, direct give, edit, rejection, filter, deletion, leader; 768 and 375 px).
  - 0 failures, axe-core without serious violations, no horizontal scrolling.
  - The script logs in again with the new password if the stack has already been used.
