# Catalogue, shared services and searches (batch W2)

Batch W2 lays down what the following modules of the web interface ([../web.md](../web.md)) read and call: the game **catalogue** in memory, the **admin operations** shared by the JSON API and the web (`admincore`), player **activity tracking**, the **typed views** of the rotation JSON pages, and the **searches** of the entity pickers. It also fills "This week" on the dashboard and on the public site's home page, and counts the players active over 24 h.

Nothing in this batch changes a game response: the bfdiff regression stays at **999/999** with the switches disabled, and the JSON pages `summonRotation.php`, `summonUnits.php` and `eventRotation.php` are byte-identical (reference tests). These are not numbered extensions.

## Catalogue (`internal/catalog`)

Read model of the game, built from the data loaded at startup:

| Entity | Source | Reading |
|---|---|---|
| units | effective `unit_mst` (balance override), unit archive | `Units()`, `Unit(id)`, `UnitName(id)`; `Unit.Thumb()`, `Illustration()`; `Gates`: the gates that give it; `InArchive`: a gift can give it |
| items | `item_mst` | `Items()`, `Item(id)`, `ItemName(id)`, `Item.Thumb()` |
| areas, dungeons, missions | `area_mst`, `dungeon_mst`, `mission_mst` (name: `name_key`) | `Areas()`, `Dungeons()`, `Missions()`, `Mission(id)` (area and dungeon named, Vortex missions marked) |
| gates | `gacha.json` populated by `gacha_mst` (like GachaList) | `Gates()`, `Gate(id)`: caption title, price, images (`gacha/…`), rail tiles, rotation, **pool and rates** |
| static rail | `gacha_category_mst` | `Tiles()` |
| gate rotation | `summon_rotation.json` (or its override) | `Rotation()` |
| events | `event_rotation.json` (or its override), `event_token_mst` | `Events()`, `EventRotation()`, `TokenName(id)` |

**Rates of a gate**: P(unit) = sum of its weights ÷ total of the positive weights (the uniform pull of `SummonFrom`); per rarity, the sum of the P. These are the odds of `summonUnits.php` (a test checks it on the oracle's data). `Pool` is sorted by rarity, then weight, then id; `ByRarity` by descending rarity.

**Snapshot.** `catalog.Current()` returns the snapshot in service, built on the first read; the web interface builds it at startup (`catalog units=… items=… duration=…` in the log, a few milliseconds). `Refresh` rebuilds it and puts it in service in one go; a reader keeps its own. An overlay file read at startup only enters it after a restart, as in the game. `Build(Sources)` builds a snapshot from hand-written data (tests).

**Languages (batch B4 of the multilingual work).** The catalogue keeps the English of the tables. `snap.In(lang)` returns the names in a language (`catalog.Names`, `internal/catalog/texts.go`): `UnitName`, `Unit`, `Skill`, `Detail` (skills and presentation of a unit page), `Mission`, `Dungeon`, `Area`, `Place`, `Offer` (an offer that gives a unit), `Token`. Each name is looked up at its key in the client's dictionaries (`MST_UNIT_<id>_NAME`…) in the column in service (`server/client_texts.json`, X13: `forge.ClientTextsFor`), with English as the fallback key by key; with no file taken, or in English, everything stays in English. Search and sorting stay on English. The public site uses it ([public-site.md](public-site.md#game-data-in-the-chosen-language-batch-b4)).

**Images.** Always relative to `content/` (`unit/img/unit_ills_thum_<id>.png`, `item/<thumbnail>`, `gacha/<image>`). The caller only shows them if `content.Store.Has` finds them: otherwise `internal/content` would return a generated image.

**Search.** `ParseQuery(q)` then `SearchUnits`, `SearchItems`, `SearchMissions` (name, then dungeon or area), `SearchGates` (title, then name): by id (exact, then prefix) and by name, each word of the query, ignoring case and accents (`Fold`). Ranks: exact id, exact name, name prefix, id prefix, words at the start of words, words anywhere; on a tie, the smallest id (an evolution line stays grouped). 64 bytes at most.

### The game at a date: `Week(t)`, `At(t)`, `Weeks(a, b)`

| Clock | Switchover | Computation |
|---|---|---|
| game week: featured gates, featured event | Monday at midnight, server time zone | `summon.FeaturedGates`, `events.FeaturedEventIndex` |
| game day | midnight, server time zone | `gme.GameDayAt` |
| Vortex day | midnight, server time zone | `cache.VortexDayPermits`, `gme.LocalZone` |
| 6★ selector | Friday at midnight, server time zone | `summon.SelectorWeekIndex`, `WeeklySelectorPool` |
| Frontier Hunter cycle | the game week: Monday at midnight, server time zone (Monday 00:00 UTC in the C++ server, intended deviation E44) | `challenge.Frohun.CycleAt` |
| Colosseum season | the 1st of the month at midnight, server time zone | `challenge` clock |
| login campaign | periods of `total_days` from `start_date` | `login_campaign_mst` |
| visible announcements, `rules.json` windows | reloaded live | `gmeboot.NewsBoard`, `forge.Rules`, `forge.IsOpen`, `forge.NextOpening` |

- `Week(t)` ("This week"): week, switchovers, featured gates of the week and of the next one (title, price, pool size, rates per rarity, image and fallback images), featured and next event (token, missions that pay it, Bazaar offers), Vortex of the day and dungeons open every day, 6★ selector.
- `At(t)`: `Week(t)` plus the FH cycle, the Colosseum season, the login campaign window, the visible announcements and the state of each `rules.json` window (open, next opening).
- `Weeks(a, b)`: game weeks `a` to `b`, for a calendar (W6, W12).

### Time zone: decision (plan § 4.0.5)

Decision revised on 2026-11-21 (intended deviation E44): `time/tzdata` is embedded and the server reads `TZ` (UTC if empty or absent). The game day and week, the Vortex day and the login streaks switch over at midnight in that time zone. The admin and the site show the server time followed by the time zone abbreviation (`web.DateTime`, `web.ZoneText`), and the browser time next to it (`data-local` script, with `data-offset` when the time zone is not UTC); the `datetime` attributes, the exports and the logs stay in UTC.

## Admin operations (`internal/admincore`)

Shared by the token-based JSON API (`internal/admin`, routes and responses unchanged: `api_test.go` passes without modification) and by the web modules.

```go
core := admincore.New(admincore.Options{DB: d, Log: log})  // Now, PasswordIterations optional
actor := admincore.AdminActor(c.Account.ID, c.Account.Login, c.IP) // web; TokenActor for the API, SystemActor
```

| Operation | Role | Audit |
|---|---|---|
| `ListPlayers(ctx, q, limit, offset)` | list by name or id (the API's one) | — |
| `SearchPlayers(ctx, q, limit)`, `FindPlayer(ctx, ref)` | search by id, name, **Friend ID** (spaces allowed), **username**, **gumi id**; `FindPlayer`: exact and unique designation (not the name) | — |
| `GetPlayer(ctx, id)`, `PlayerName(ctx, id)` | player record (`user_info`, energy derived as the game does, units, unclaimed gifts) | — |
| `ChangeCurrency(ctx, actor, id, CurrencyChange)` | gems, zel, karma, by delta or value (bounds of `PresentReceipt`) | `players.currencies.update` |
| `SendGift`, `ListGifts`, `DeleteGift`; `GiftKinds`, `CheckGiftTarget` | Presents box (`gme.AddUserPresent`); removal of an unclaimed gift | `players.gift.send`, `players.gift.withdraw` |
| `PlayerAccount`, `FindAccount`, `SetAccountPassword`, `RenameAccount`, `DeleteAccount` | username accounts; generated password returned once, never logged | `players.account.password.reset`, `.pseudo`, `.suppression` |
| `PlayerActivity(ctx, id)`, `ActivePlayers(ctx, since)`, `OnlinePlayers(limit)` | last request seen, last login, open battle, active since a date | — |

**Writes.** A short transaction (`db.RunInTx`) that first takes the game's write lock (`gme.KTakeWriteLock`) and writes the audit row (`admin_audit_log`) **in the same transaction**: without its row, the change does not happen (test). A rejection (validation, unknown player, state) is audited too, outside the transaction (`refused`), a database error as `error` without technical detail. Before and after in JSON (currencies, gift, username), reason included; never a password or a token (test). Slow computations (PBKDF2) are done before the transaction.

**Rejections.** `*admincore.Error`: `Status` (invalid, not found, conflict, unavailable), stable `Code` (the API's codes: `player_not_found`, `out_of_bounds`…), `Msg` in French. `AsError(err)` retrieves it; the API returns it as HTTP 400, 404, 409 or 503.

**JSON API.** Its writes are audited in the database with the `token` actor: token fingerprint (8 hexadecimal characters), `X-Admin-Actor` header, address. The slog line `admin: write` stays; it is now also written for a validation rejection.

The following batches add their files (`players_*.go` in W4, `units.go` in W5, `campaigns.go` and `scheduler.go` in W10) without modifying these.

## Player activity (`internal/gme/activity.go`)

`GetUserIdentity` records each request whose identity is verified (one call, after the verification): first and last request, request count, device. In memory only (65,536 players at most, the oldest goes), nothing is written, the game never reads it: no response changes (test and bfdiff). Tracking starts empty at each startup (`ActivityTrackedSince`); "active over 24 h" therefore combines these requests and the recorded guest logins (`gumi_live_users.last_login_at`). Reading: `gme.LastActivity`, `gme.RecentActivity`, or `admincore.PlayerActivity` (online: a request less than 5 minutes ago).

The request name is not recorded: `GetUserIdentity` does not know it, and recording it would require a line in the dispatcher (`handlers.Handle`), outside the scope of this batch.

## Typed views of the JSON pages

| Page | View | Other readings |
|---|---|---|
| `summonRotation.php` | `summon.SummonRotationAt(now)` → `RotationWeek` (`JSON()`) | `summon.SummonRotation()` (pool, slots, grace), `GateArt`, `CaptionTitle` |
| `summonUnits.php` | `summon.SummonUnitsAt(now)` → `SummonUnits` (`JSON()`) | — |
| `eventRotation.php` | `events.EventScheduleAt(now)` → `EventSchedule` (`JSON()`) | `events.EventRotation()` (pool, earnings, offers), `FeaturedEventIndex(week)` |

The text of the pages is drawn from the views, word for word. `summon_rotation_ref_test.go` and `event_rotation_ref_test.go` keep the functions from before the batch, copied: the tests compare the two texts byte for byte, over 61 weeks around the oracle's dump (switchovers and grace period included) and, for events, in three time zones. `forgeStatus.php` and `forgeClears.php` are not touched.

## Search (`recherche` module)

| Route | Right | Role |
|---|---|---|
| `GET /search?q=&in=` | view | search page: everything (8 per kind) or one kind; without a query, the catalogue and the reference tables in figures. With `format=json`: the grouped JSON of the command palette, `[{"key","label","icon","items","more"}]`, 5 results per kind (batch 133) |
| `GET /search/{kind}?q=` | view | `Accept: application/json` (or `format=json`): `[{"id","label","sub","thumb","href"}]` for the picker scripts; `X-Plus: 1` header when a next page exists; otherwise the search page of that kind (50 at most), usable without a script |

Kinds: `units`, `items`, `missions`, `gates`, `players`, and since batch 133 the reference tables that a gift or an inventory designates by their id: `tokens` (event_token_mst), `tickets` (V2 summon tickets), `selectors` (selector tickets), `keys` (dungeon keys), `medals`, `arms` (Summoner weapons), `skills` (extra skills an Elgif carries; a name still left as a dictionary key `MST_…` is not shown).

JSON parameters (batch 133):

| Parameter | Effect |
|---|---|
| `q` | the search (exact id or prefix, then name word by word, ignoring case and accents); **empty: the table in its order** (browsing) |
| `id` | the entity with this exact id, or nothing: the preview of an already filled field (a player also by Friend ID) |
| `page`, `limite` | pagination of browsing and search; 20 by default, 60 at most |
| `element`, `rarete` | units: element (`fire`…`dark`) and rarity (1 to 7, 8 Omni) |
| `type` | items: `item_type` of item_mst (1 item, 2 material, 3 sphere…); areas and dungeons: the land (`:99`, the Vortex) |
| `workshop`, `published` | in a workshop form: its contents not yet in service as well (`workshop=<id of the open content, 0 for a new one>`, the open content excluded; `published=1`: the published ones only, the template field), marked by `"atelier"` (their state) and `href` (their page); kinds `zones`, `dungeons`, `missions`, `units`, `items`, `tokens`, `tickets`, `raid_quests`, `raid_bosses`, `raid_maps`; ignored by the palette, the search page and the other kinds ([workshop.md](workshop.md) § "Workshop pickers") |

`href` leads to the entity's page in the admin when it exists (player, mission, gate). Thumbnails are given only if the file exists. `event_token_mst` has no image column: like the client, a token's icon is derived from its id on four digits, `mytown_top/event_token_<id>_item_icon.png` (`catalog.TokenThumb`); the "Rift Memorial" ones (8054 and following) have none in the content. A token's detail names the rotation event that pays it. A player's record also shows the icon of their tokens, keys and medals, and the name of their medals (`admincore.Medal`). The reference tables come from the server cache (`cmd/bfserver/web_search.go`, `searchRefs`), read once: they only change on restart. Tokens come from the catalogue. Registration: `cmd/bfserver/web_search.go`. `WebModuleDeps.Content` gives the modules the game content (`Content.Has` before showing an image).

## Id pickers, palette, live filters (batch 133)

Everything stays usable without a script: the field keeps its free input and the server its validation. The script (`internal/web/static/js/admin.js`) adds:

- **The dialog picker.** A button to the right of the field opens a window (modal `<dialog>`): search as you type, browsing the whole table without typing anything, infinite scrolling, filters (element and rarity of units, type of items), thumbnails, keyboard (arrows, Enter, Esc; Alt+Down arrow from the field). The chosen entry fills the field.
- **The preview.** Under the field, the thumbnail and name of the designated entity, or a warning when the id designates nothing in the game data (`?id=`). An "open" link leads to its page when it exists. In a workshop form (`data-pick-workshop`), a workshop content not yet in service is shown with the "Workshop: <state>" badge instead of the warning ([workshop.md](workshop.md) § "Workshop pickers").
- **The type that chooses the table.** `data-pick-from="<id of the select>"`: the kind follows the value of the neighbouring type selector (gift types, inventories, login calendar kinds, `present_type` codes, Bazaar lot types). For a type without an id (zel, gems…), the button disappears.
- **The type-ahead pickers of batch W2** (`data-picker`) gain the same button and the same preview. Fix: retyping the text after a choice clears the hidden id (the server was reading the old one).
- **The rewards editor** (`data-rewards`, rewards of a mission): the `type:id:quantité:0:0` lists as rows (type, id with picker, quantity, Elgif skill for a unit), the `daily:N` cap on repeated runs; the text stays visible and synchronised, and a form the editor does not recognise stays editable by hand.
- **The command palette**: `Ctrl+K` (`⌘K`), `/` outside a field, or the "Search…" button of the top bar. It shows the groups of `/search?format=json`: tasks, players, game content, pages and settings, help ([help.md](help.md)); Enter opens the chosen entry (Ctrl+Enter: in a tab).
- **Filters that follow typing** (`data-live-search="<zone>"` on a GET form): the page is requested again and its results zone replaced, the address kept up to date. Pages: search, players, audit log.

Marking a field:

```html
<!-- A fixed kind -->
<input class="input mono" id="mission" name="mission" data-pick="missions">
<!-- The kind follows the type selector (values: names from admincore.GiftKinds, present_type codes…) -->
<select class="select" id="type" name="type">…</select>
<input class="input mono" id="target_id" name="target_id" data-pick-from="type">
<!-- Type-ahead picker (batch W2): button and preview added automatically -->
<div class="field picker" data-picker="/search/units">
  <label for="u">Unité</label>
  <input class="input" id="u" role="combobox" aria-expanded="false" aria-controls="u-list" aria-autocomplete="list">
  <input type="hidden" name="unit_id">
  <ul class="picker-results" id="u-list" role="listbox" aria-label="Unités" hidden></ul>
</div>
```

Fields wired in batch 133: a player's gift and inventories, Elgif skill (unit gift and unit page), "other gifts" of a campaign, other contents, skill and requested tokens of a shop offer, player of the purchases, login calendar ids, targets of an event's offers, mission of a hand-made battle, target of a Frontier Hunter rank reward, rewards of a mission (editor). The script's addresses follow the admin prefix (`data-base` of the `<body>`, `BF_WEB_ADMIN_PREFIX`): so do the type-ahead picker's thumbnails, which ignored it.

Tests: `internal/webadmin/search/search_test.go` (`TestSearchRefsBrowseAndFilters`); in a browser, a Playwright scenario on a separate stack whose database is a copy (picker, preview, palette, live filters, rewards editor, phone width), and axe-core with no WCAG 2.2 AA violation on the picker window, the palette, the editor and the search page.

## Image picker (batch 135)

The picker of batch 133, for the fields that name a game image: same window (search as you type, browsing without typing anything, infinite scroll, thumbnails, keyboard), same preview under the field (the image and its name, or a warning when the file does not exist). No second picker: one more kind, `images`, narrowed by a directory of `content/`. Without script, the field stays free input (with its `<datalist>` lists when it had them) and the server keeps its validation.

```html
<!-- The file name (gates, tickets, links, icon of an offer) -->
<input class="input mono" id="bouton" name="bouton" data-pick="images:gacha">
<!-- A path: "bundleshop/x.png" (data-pick-path="folder"), "/logincampaign/x.png" ("root") -->
<input class="input mono" id="image" name="image" data-pick="images:bundleshop" data-pick-path="folder">
<!-- In the workshop: its files as well (0 for new content, otherwise the id of the open content) -->
<input class="input mono" id="f-icone" name="icone" data-pick="images:item" data-pick-workshop="12">
```

- **The files offered**: `GET /search/images?folder=<directory>` (JSON only, "view" permission; `q`, `page`, `limit` as for the other kinds; `id`: the exact name, for the preview, case-insensitive as a fallback; invalid directory: 400). The images (`.png`, `.jpg`, `.jpeg`, `.gif`, `.webp`) of the directory as the game serves them: `content.Store.Dir`, one list per directory built at startup with the name index (all the content roots, each path once, the first root wins for the served file, the root published by the workshop included when it existed at startup). No read of the disk or of the S3 bucket per request; a file added since then only enters it at restart. Subdirectories are not listed (a field expects a name).
- **The thumbnail** goes through the admin's game image route (`/content/…`, "view" permission).
- **In the workshop** (`workshop=<id>`): in addition, the files the workshop has published (read from the database, even those published since startup) and those pending for the open content, with their note ("published by the workshop", "uploaded, waiting for "Publish""); their thumbnail goes through `/workshop/{id}/file/{slot}`. Files pending for another content are not offered.
- **The inserted value** is the one the field expects (checked field by field): the name alone, or the path (`data-pick-path`). The preview of a path looks for the name in the path's directory.
- **A read-only field** keeps its preview, without a button (applies to all kinds). The button's accessible name states the field ("Choose an image from the list: Button").
- **Uploading a file only exists in the workshop** ([workshop.md](workshop.md) § "Icon uploaded with the form").

| Page | Fields | Directory | Value |
|---|---|---|---|
| Gates › gate (record, new) | button, background, door, banner; image of the new tile (`nouvelle_tuile_image`), of the featured tile (`rotation_image`) | `gacha` | name |
| Gates › Tiles | `tuile_image`, `nouvelle_image` | `gacha` | name |
| Gates › Rotation | `art`, `ajout_image`, `default_art` | `gacha` | name |
| Gates › Tickets | `image` | `summon_ticket_v2` | name |
| Shop › category | `image` | `bundleshop` | `bundleshop/<name>` |
| Shop › offer | `image` | `bundle` | `bundle/<name>` |
| Shop › offer | `icon` | `bundle` | name |
| News › Links | `lien_image`, `nouveau_image` | `banner` | name |
| Login › Campaign | `image`, day icons (`icon`) | `logincampaign` | `/logincampaign/<name>` |
| Workshop › item, ticket | `icone` | `item`, `summon_ticket_v2` | name (and the upload) |

**Fixed along the way** (defects of batch 133 found by the `w14_a11y.py` audit, and seen in the picker window): the palette button (`.palette-btn`) kept its text in `display: none` below 760 px, hence without an accessible name: the text is now hidden visually only; the `span.kbd-hint` hint never wrapped and overflowed by 5 px at 320 px: only its keys stay non-breaking; in the picker window, a kind without filter (missions, gates, reference tables, images) left the list in a row at its own height, without scrolling, and the footer outside the window: the list and the footer now keep their row. Seen by the tests of this batch at 320 px: a line of the rotation pool (picker field and three buttons) no longer wrapped (46 px too wide): the lines of an ordered list wrap; on the page of a workshop draft, a file path (title of an overlay report, template path in "Files") overflowed by 45 px: it now breaks.

Tests: `internal/content/dir_test.go` (several roots, the first wins, unknown or invalid directory, copy, nothing reread after startup; the same list from an S3 bucket, without a request to the bucket), `internal/webadmin/search/images_test.go` (browsing, search, pages, exact name, rejected directories, workshop files, nothing in the palette or the search page), `cmd/bfserver/web_images_test.go` (each listed field carries the picker in its template; every field with an image list too), the pages rendered in the module tests (summon, news, events, shop, atelier). Browser: `docker/e2e/batch135.py` ([workshop.md](workshop.md) § "Icon uploaded with the form").

## "This week" and active in the last 24 h

- **Dashboard**: "Active in the last 24 h" tile; "This week" panel: toggles, featured gates as tiles (image of the featured tile, otherwise of the gate's banner, background or button, the first present in the content), next week, event, Vortex of the day (and its time zone), 6★ selector.
- **Public site**: home, "This week" (featured gates and their rates per rarity as gauges, next week, event, Vortex of the day, toggles), "active in the last 24 h"; Status page: active in the last 24 h (cached 30 s, like the other figures). Without images: those of the content go over the game port through `/content/`, whose response sets drogon's session cookie and would count a session; a cookie-free image route is left to batch W12.

## Checks

- `BF_GO_COPY=1 scripts/go.sh test ./cmd/... ./internal/...`, `vet`, `gofmt`: catalog (hand-written data and oracle data), searches, `At` and its clocks, admincore (player search, activity, audit inside the transaction, audited rejections), API (`api_test.go` unchanged, plus `audit_test.go`), search module (JSON, pages, escaping, session), dashboard and home page.
- PostgreSQL: `TestPostgresInventory` (923 queries) and `-tags bfpgtest` on `admincore`, `admin`, `webadmin`, `webadmin/search`, `catalog`, `gme`, `gme/summon`, `gme/events`, `webpublic`.
- bfdiff with switches off (`BF_WEB_PUBLIC=false BF_WEB_GAME_PAGES=false BF_ACCOUNT_REMINDER=false`, admin disabled): **999/999** (`data/diff/w2/regression.sh`, outside git: new output directory per run, no deletion, oracle lock per step).
- Browser: `BF_E2E_SCRIPT=docker/e2e/w2.py scripts/web-e2e.sh bf-w2_default`: dashboard, searches, gallery picker, public home page in two languages, at 375, 768 and 1280 px; axe-core with no serious violation; screenshots `data/web/screens/w2-*`.
