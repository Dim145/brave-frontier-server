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
| `GET /gates` | view | domain files and their state ("pending restart" banner), the week's rail in service (fixed tiles, featured slots, windows and conditions of rules.json, tutorial gate), gates of the next startup (price, pool, rates per rarity, place on the rail, state) |
| `GET /gates/{id}`, `POST` | view; content | editor: identity (name, price in gems or in honor; gacha_mst), visuals (button, background, door, banner: files of `content/gacha/` only, checked by `content.Has`), pool (units, weights, chances, shares per rarity; adding through the unit picker, removal), texts (caption, rates text and "Regenerate"); place on the rail, featured weeks, windows of rules.json read-only; "Validate as a dry run", "Write", "Revert to the image" |
| `GET /gates/new`, `POST` | content | creation: free id (not 20161 to 20213), template (row columns, pool, visuals, texts), place: none, a fixed tile, a new tile (id outside 21 to 23, 101 to 199, 9101 to 9104, 9111, 9112), or the end of the rotation pool |
| `GET /rotation`, `POST` | view; content | weeks W−2 to W+10 per slot, weeks that change compared with the written rotation, ordered pool (move up, move down, remove, **add at the end**), image of each featured tile, settings (first Monday, grace period, default image, anchor tile) |
| `GET /gates/tiles`, `POST` | view; content | fixed tiles (image, order, gates, top band: "frame from row N", "padded when first", [E60](../intended-deviations.md#e60-the-first-summon-tile-keeps-its-top-out-from-under-the-back-bar-2026-12-14)); a new tile; removal (except 1 and 3) |
| `GET /gates/tickets`, `POST` | view; content | tickets (summon_ticket_v2_mst: gate opened, name, icon); selectors and the week's 6★ selector read-only. A new or changed icon must exist under `content/summon_ticket_v2/` (served content, or a file published by the workshop, served at the next startup); an unchanged value is still accepted (batch AT3, 2026-11-16). A new icon is uploaded through the workshop ([workshop.md](workshop.md), kind "ticket") |
| `GET /gates/{id}/export` | view | one gate: `bf-web-export` envelope, `portail` domain (row, record, tiles that name it); audited `gates.export` |
| `GET /gates/import`, `POST`, `POST /gates/import/apply` | import; applying in **sensitive mode** (batch W14) | import of a gate: merge by key, preview, then all-or-nothing application (single-use token, 30 minutes, tied to the account; at most 8 pending imports per account) |
| `GET /rotation/export` | view | the rotation as it is written (overlay, otherwise image), in the forge format; reimport through Overlay › Import |
| `GET /gates/editor.js` | view | the live rates script (same origin) |

The `gate` domain (`portail` in the envelopes exported before 2026-12-06, still accepted) is unknown to Overlay › Import, which would replace the whole files with these partial files: a gate envelope is imported only through `/gates/import`. The export of the whole domain (complete files) remains `/export/download?domain=gates`.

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
- Browser: `BF_E2E_SCRIPT=docker/e2e/w7.py scripts/web-e2e.sh bf-w7_default` (new stack, `BF_WEB_RESTART=true`): real test on the week's featured gate (name, price, weight, title, regenerated rates text, dry-run validation, write, controlled restart, then `summonRotation.php` and `summonUnits.php` read again), pages at 375, 768 and 1280 px without horizontal scrolling, axe-core without violations; screenshots `data/web/screens/w7-*`.
- GachaList: scenario `data/diff/w7/essai-gachalist.json` (outside git) played by bfdiff against the stack alone (`-out`) before and after: the gate's GachaInfo row carries the new name, the new price, the caption and the rates text.
- bfdiff, switches off, empty overlay: **999/999** (`data/diff/w7/regression.sh`, outside git).
