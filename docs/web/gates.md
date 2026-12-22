# Web admin: the summon gates (batch W7)

The **Gates** section of the admin (`/gates`, `/rotation`) manages summons: the week's rail as the player sees it, each gate (name and price, visuals, texts, weighted pool and rates), creating a gate and its place on the rail, the tiles of the static rail, the weekly rotation, the tickets, and the import and export of a gate. Every write goes through the overlay of batch W3 ([overlay.md](overlay.md)): dry-run validation on the complete proposed state, differences, effects, atomic write with optimistic concurrency, version and audit. Core: [../web.md](../web.md); reads: [catalog.md](catalog.md).

## What is guaranteed

- **Empty overlay = identical to the C++.** The module only reads as long as nobody writes; no game response changes (bfdiff 999/999, switches off).
- **Same verdict as the server.** Each change is validated by the loaders' dry-run validators (`forge.ValidateMstOverlay`, `archive.ValidateGachaRecords`, `summon.ValidateRotationOverlay`), dependencies included (gacha.json against gacha_mst, the rotation against gacha.json and the tiles). In addition, the editor refuses to write a gate whose **record the server would discard** (the file would only be "partly applied"): unit outside the archive, rarity without a summon effect, missing gacha_mst row…
- **What is written is what is taken.** A test loads, through the real startup (cache, archives, rotation, forge reports), an overlay written by the form functions: featured gate renamed, repriced and reweighted, new gate on a new tile, reordered rotation. GachaList (`PopulateAllPackets`, the week's rail), `summonRotation.php` and `summonUnits.php` (price, chances = weight ÷ total) take it into account (`internal/overlay/summon_test.go`).
- **The displayed rates equal the weights**: P(unit) = its weight ÷ the total of positive weights (the uniform pull of `SummonFrom`), per rarity the sum; the same computation as the catalogue (`catalog.PoolRates`), recomputed live by a small script and on each "Validate as a dry run" without a script.
- **Rates text regenerated**: `catalog.RatesText` is `info_text` from `scripts/gate_info.py`, word for word (checked on every gate of the image that carries this text).
- **Merge by key.** A form replaces or adds **its** row (gacha_mst, tile, ticket) or **its** record (gacha.json) in the overlay file; the other rows and records stay as they are. A file the forms cannot read (`groups` or `object` mode, broken JSON) sends you to expert mode.

## Pages

| Route | Permission | Role |
|---|---|---|
| `GET /gates` | view | the rail of this week (in service: fixed tiles, featured slots, windows and conditions of rules.json, tutorial gate) and of the next (files of the overlay); a tile without an image leads to its field. Then the gates as cards, by state: `?tab=` (none: in the shop window), `planned`, `off`, `fix`; each card has its tile, its dates, its price, its featured or rarest units and its checklist. `?view=table`: every gate in a table (price, pool, rates per rarity, place on the rail, state) |
| `POST /gates/{id}/pool` | content | the pool by intentions (below): the steps that write nothing (`find`, `add`, `add-featured`, `feature`, `remove`, `fill`, `draw`), then `check` and `save`. `GET` leads to the gate |
| `GET /gates/{id}`, `POST` | view; content | the pool by intentions, ten simulated summons (`?draw=` sets the seed; `?unit=` finds a unit and ticks it, for the pages that lead here), the checklist, the place on the rail; then the editor: identity (name, price in gems or in honor; gacha_mst), visuals (button, background, door, banner: files of `content/gacha/` only, checked by `content.Has`), "Expert mode: the weights" (units, weights, chances, shares per rarity; adding through the unit picker, removal), texts (caption, rates text and "Regenerate"); place on the rail, featured weeks, windows of rules.json read-only; "Check", "Save the gate", "Revert to the image" |
| `GET /gates/new`, `POST` | content | a new gate, step by step (`create.go`): **start from** a gate (`?q=` to search; `?template=ID` skips the step, `?copy=1` proposes a name for the copy), **name and price**, **units** (the pool by intentions), **when it shows** (end of the rotation, with the day of its first week; its own tile, id outside 21 to 23, 101 to 199, 9101 to 9104, 9111, 9112; a fixed tile; nowhere), **check** (the sentences, the checklist of `gate_check`, the files). Free id, not 20161 to 20213. The steps carry the draft in a hidden field (`carry`): nothing is written before "Create the gate" |
| `GET /gates/{id}/created` | content | the receipt of a creation, "Undo" (which also takes the gate off the rotation and off its tile), and what to do next |
| `GET /gates/{id}/weights`, `POST` | view; content | the weights line by line, by pages: "Expert mode: the weights" of the gate leads there. What is typed on a page is carried to the others until "Save the weights". The largest gate known has 624 units: with this table on the gate's page, the page was over the budget of 60 KiB (`TestPageBudget`) |
| `GET /rotation` | view | the board: the coming weeks (8, or 26 with `?more=1`), their tiles in the order players see them, with the best picture of each gate and what is wrong (unknown gate, no image, empty pool, two weeks in a row): `diag.RailBoard`. `?gate=ID&week=DATE` or `?week=DATE` opens what can be done |
| `GET /rotation/plan`, `POST` | content | a guided change (`change=swap_gates`, `swap_weeks`, `replace`, `image`), read back in sentences with every week it moves (`diag.RotationPlan`), then written. A change prepared on an older version of the file is refused (409) and read back again |
| `POST /rotation/undo` | content | "Undo" of the receipt: single-use token, 30 minutes |
| `GET /rotation/pool`, `POST /rotation` | view; content | the whole list: weeks W−2 to W+10 per slot, weeks that change compared with the written rotation, ordered pool (move up, move down, remove, **add at the end**), image of each featured tile, settings (first Monday, grace period, default image, anchor tile) |
| `GET /gates/tiles`, `POST` | view; content | fixed tiles in their order (image, gates, top band: "frame from row N", "padded when first", [E60](../intended-deviations.md#e60-the-first-summon-tile-keeps-its-top-out-from-under-the-back-bar-2026-12-14)), two buttons per tile to move it, and the rail of the week on a phone; a new tile; removal (except 1 and 3) |
| `POST /gates/images` | content | a new tile image: PNG, 600 pixels wide, 100 to 440 high, 2 MiB at most, under a name no image has (never a replacement). Stored with the files the workshop publishes, served at the next startup |
| `GET /gates/tickets`, `POST` | view; content | tickets (summon_ticket_v2_mst): the gate each one opens, with its picture, how many players hold how many (`diag.Tickets`), and "Give this ticket". A ticket whose gate the game does not have opens nothing: it comes with "Choose its gate", folded when nobody holds one; selectors and the week's 6★ selector read-only. A new or changed icon must exist under `content/summon_ticket_v2/` (served content, or a file published by the workshop, served at the next startup); an unchanged value is still accepted (batch AT3, 2026-11-16). A new icon is uploaded through the workshop ([workshop.md](workshop.md), kind "ticket") |
| `GET /gates/{id}/export` | view | one gate: `bf-web-export` envelope, `portail` domain (row, record, tiles that name it); audited `gates.export` |
| `GET /gates/import`, `POST`, `POST /gates/import/apply` | import; applying in **sensitive mode** (batch W14) | import of a gate: merge by key; what the file changes in words ("1 gate added, 1 changed, none removed", "its price goes from 5 gems to 3 gems"), then all-or-nothing application (single-use token, 30 minutes, tied to the account; at most 8 pending imports per account) |
| `GET /gates/import/done` | import | what was imported, and the version before it of each file |
| `GET /rotation/export` | view | the rotation as it is written (overlay, otherwise image), in the forge format; reimport through Overlay › Import |
| `GET /gates/editor.js`, `/gates/pool.js` | view | the live rates scripts: weights, intentions (same origin) |

The `gate` domain (`portail` in the envelopes exported before 2026-12-06, still accepted) is unknown to Overlay › Import, which would replace the whole files with these partial files: a gate envelope is imported only through `/gates/import`. The export of the whole domain (complete files) remains `/export/download?domain=gates`.

## The pool by intentions

The game only knows weights. The gate's page asks for two simpler things and converts them (`intent.go`):

- a **share per rarity**, in percent with two decimals at most; the shares must make 100%, otherwise nothing is written;
- a **boost** (×2, ×3 or ×5) per featured unit: within its rarity, a ×3 unit comes out three times as often as an ordinary one. The sentence of a featured unit ("1 chance in 33, against 1 in 100 without the boost") compares it with the same pool where only this unit loses its boost.

From intentions to weights: P(unit) = share × boost ÷ sum of the boosts of its rarity. The smallest whole weights that give exactly these chances are written; when they would exceed the bounds of a weight (1 to 1,000,000), the closest ones are: the boosts stay exact and the shares are right to the hundredth of a percent shown. A rarity at 0% leaves the pool, since the server refuses a weight of 0; its row says so before saving.

From weights to intentions, when a gate is opened: the most common weight of each rarity is the ordinary unit, the others take the nearest boost. If the weights do not fit this model, the page says so, with the number of units and the points that saving would change. The weights stay as they are until someone saves this form; a form saved as it was opened keeps the lines of the pool.

Saving uses the write of the weights editor (same dry run, version and audit), and rewrites the rates text unless it was written by hand. Every step works without script; `pool.js` only repeats the server's figures while typing. The simulation pulls from the shares shown, saved or not.

The checklist is the one of the MCP tool `gate_check` ([diagnostics.md](diagnostics.md)), each point linked to where it is settled. A gate is "With a problem" when a point fails, its place on the rail aside.

## The rotation, change by change

The rotation is one list that turns: a change made for a week comes back each time that week does, and the read-back says after how many weeks. **For one week only**, the page writes the replacement at once and plans the return of the former list for the end of that week, as a scheduled change of the overlay ([overlay.md](overlay.md)), with a restart when `BF_WEB_RESTART` allows it; otherwise the page asks to restart by hand that day. If someone changes the rotation in between, the return is refused and shows in the scheduled changes and in `todo`: nothing is overwritten. "Undo" also cancels the planned return.

**Adding or removing a gate** at the end of the list keeps every week already announced: the list is written again from last week on, with its first week moved (`overlay.RotationWith`, `overlay.RotationWithout`). Without that, a list that has already turned once would shift every week, the current one included.

## Without the game data

A page that needs a file the server does not have (`gacha.json`, the tables of the image, `summon_rotation.json`…) says which file is missing and which setting points to it, with a link to where to fix it, and answers 200 (`overlay.ErrNoGameFile`, `webadmin.Ctx.NoGameFile`). A write sent to such a page is refused with the same sentence. Events, the login calendar, missions and the calendar do the same; `TestNoGameData` in each package opens their pages on an empty fixture.

## The best picture of a gate

`diag.GatePictures(ctx)` gives one picture per gate, under `content/`: its tile, else its banner, else the default image of the rotation, else its rarest unit (`kind`: `tile`, `banner`, `default`, `unit`). The list, the board, the tickets and the import use it: a gate without a tile image still shows what it is, beside the warning.

## Effects shown in the preview

Added by `internal/overlay/summon.go` to those of batch W3 (rotation weeks), for each change of the domain, and therefore also in the JSON editor and the overlay import:

- gacha_mst: name and price that change, row added or removed (a gate without a row can no longer be pulled);
- gacha.json: gate added or removed, pool size and shares per rarity before → after, visuals or texts alone;
- once per change: the gates that **leave** or **join** this week's rail (fixed tiles without the pool's gates, plus the featured ones; only what the server can sell).

## When the game sees it

| Change | Effect |
|---|---|
| pool, visuals, texts, priority (gacha.json); tiles; rotation | at the next server **restart** (read at startup): "pending restart" banner, controlled restart of batch W3 (`BF_WEB_RESTART`) or `docker compose restart bfserver` |
| name and price (gacha_mst) | after restart; the client reads them in GachaList and Initialize: visible at the next game launch |
| open or close a gate between two dates, by time slots, under a condition | windows and conditions of `rules.json`, **live** (batch W6; meanwhile, expert mode) |
| a **new** gate or tile displayed by the client | GachaList carries the server's rows and tiles; a client table (`F_GACHA_CATEGORY_MST`…) that would ignore them requires batch W15 |
| a tile's image | the client shows a tile only if its image is in its cache, and downloads a missing image only when leaving the summon screen: a new image appears on the next visit. The rotation's featured tiles are announced one week ahead (intended deviation E43, `BF_GACHA_PRELOAD`, on by default): GachaList also carries the tiles of the following week, closed until Monday, whose image is thus downloaded before their week. A tile whose image is missing on the server (content index, built at startup) is not announced, with a line "E43 : image absente du serveur" in the log: it must be added before Monday, then the server restarted. An image received as a replacement (file missing on the server at that moment) is kept by the client: fixing it requires a new name |

`summonRotation.php` and `summonUnits.php` ignore `rules.json` and Sandbox mode, as before. The public site, however, no longer shows a gate that the game hides, `rules.json` window included ([public-site.md](public-site.md)).

## For the other batches

`internal/overlay/summon.go`: `SummonGates`, `SummonTable` (gacha_mst, gacha_category_mst, summon_ticket_v2_mst as the next startup will read them), `SummonRotation`, `MstChange` (`MstEdit`: `Upsert`, `Remove`, `Revert`), `GachaChange`, `RotationChange`, `RotationWeeks`, `RarityShares`, `DecodeRow`. A domain adds its effects through `domainEffects` (`effects.go`), from its own file.

`internal/catalog/summon_rates.go`: `PoolRates` (chances of a proposed pool), `RatesText`, `IsRatesText`.

## Tests

- `internal/catalog`: `TestOracleRatesText` (rates text and chances of every gate of the image), `TestRatesTextShapes`.
- `internal/overlay`: `TestSummonFormsLikeBoot` (oracle data, real startup), `TestSummonMstChange` (merge, removal, revert to the image, groups mode, records kept).
- `internal/webadmin/summon`: pages (no inline style or script), editor (name and price written alone, conflict, rates = weights, regenerated text, unit added, unit outside the archive, server rejection without writing, missing visual), creation (rejected ids, preview over three files), rotation (move up, write, Monday, duplicate), tiles (reserved, protected, added), tickets (`TestTicketIcon`: missing icon rejected, unchanged accepted), export and import (rejection by Overlay › Import, merge, replayed token, whole domain rejected), read-only viewer.
- `internal/webadmin/summon`, pool by intentions: conversion both ways (`TestIntentRoundTrip`, `TestIntentOfWeights`, `TestIntentRefusals`, `TestBoostSentence`), simulation (`TestDraw`), steps, refusals, a guided save equal to the same weights typed by hand (`TestGuided*`), list and cards (`TestListTabs`), copy of a gate (`TestDuplicate`).
- `internal/webadmin/summon`, `board_test.go`: the board for an owner and a viewer, a change read back, written, refused when stale, undone (`TestPlan`), for one week with its planned return (`TestPlanOnce`), the size of the largest pages (`TestPageBudget`), the journey of a new gate and its undo (`TestJourney`), order of the tiles, upload of an image, ticket without a gate, words of an import. `internal/diag`: `summon_test.go`; `internal/mcpadmin`: `TestDiagSummonTools`.
- Browser: `BF_E2E_SCRIPT=docker/e2e/w7.py scripts/web-e2e.sh bf-w7_default` (new stack, `BF_WEB_RESTART=true`): real test on the week's featured gate (name, price, weight, title, regenerated rates text, dry-run validation, write, controlled restart, then `summonRotation.php` and `summonUnits.php` read again), pages at 375, 768 and 1280 px without horizontal scrolling, axe-core without violations; screenshots `data/web/screens/w7-*`.
- GachaList: scenario `data/diff/w7/essai-gachalist.json` (outside git) played by bfdiff against the stack alone (`-out`) before and after: the gate's GachaInfo row carries the new name, the new price, the caption and the rates text.
- bfdiff, switches off, empty overlay: **999/999** (`data/diff/w7/regression.sh`, outside git).
