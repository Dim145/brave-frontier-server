# Web admin: missions, rules, Vortex, calendar (batch W6)

The **Missions and Vortex** (`/missions`) and **Calendar** (`/calendar`) sections of the admin: the editor for `server/rules.json` (windows, conditions, squad rules, hot-reloaded by the game), the mission tree with what the game does with each mission now or at a given date, the hand-made fights (`server/missions/<id>.json`), the mission rewards (`mission_mst`), the Vortex matrix and its editable days (`server/vortex.json`), and the unified calendar with the "view the game on …" tool. Every write goes through the overlay of batch W3 ([overlay.md](overlay.md)): dry-run validation, differences, effects, atomic write with optimistic concurrency, version and audit. Core: [../web.md](../web.md); reads: [catalog.md](catalog.md).

**Delivered**: rules, tree, mission page, calendar (first pass); hand-made fights, mission rewards, editable Vortex days (extension X6, [../intended-deviations.md](../intended-deviations.md)), story prerequisites, collapsible sections and pagination for the phone, link from the gates (second pass). **Wave editor** for hand-made fights, with forms (Workshop batch AT7a, 2026-11-21).

## What is guaranteed

- **Empty overlay = identical to the C++.** The module only reads as long as nobody writes. Removing the last rule deletes `rules.json`; restoring the last reward to the image deletes the `mission_mst` override; removing the last request deletes `vortex.json`. Without `vortex.json`, the Vortex is the C++ server's to the byte (bfdiff 999/999).
- **The verdict is the loader's.** Each proposed file is validated before any write by the server's reader: `forge.ValidateRules` (rules), `archive.ValidateMissionOverlay` (hand-made fights, MissionStart test included), `forge.ValidateMstOverlay` and `forge.RewardListError` (rewards), `forge.ValidateVortex` (Vortex days). A rejected file is not written; **neither is a rule the server would discard**. The server's message is shown as is, in English: `Quest 999999999 is not in the game.`, `energy_cost 4 but mission_mst energy_use is 3`, `the present box cannot pay reward type 99`, `Dungeon 100600 opens with a dungeon key; its days cannot be set.`
- **Nothing is recomputed beside the game.** A window's state comes from `forge.IsOpen` and `forge.NextOpening`; a mission's state from `RulesSnapshot.QuestRefusal`, the fight archive, the `mission_mst` prerequisites and the Vortex permits built at startup. The opening periods (`catalog.WindowIntervals`) only search for bounds, and a test compares them to `forge.IsOpen` instant by instant.
- **Merge by element.** A form replaces or adds **its** rule, **its** `mission_mst` row, **its** `vortex.json` request; the rest of the file is kept. A file the forms cannot read back (broken JSON, unknown key, MST override in groups mode) sends you to expert mode.
- **A rule only restricts**: it does not make a dungeon appear that the game does not offer. `rules.json` applies neither to CampaignStart (Grand Quest), nor to raids, nor to the Arena, nor to the Colosseum.

## Pages

| Route | Permission | Role |
|---|---|---|
| `GET /missions` | view | lands as cards, figures folded; `?land=`: areas as cards with the game's banner, 30 per page (`?page=`); `?zone=`: dungeons with their missions, folded beyond 3 dungeons (`?dungeon=` unfolds one, `?expand=1` all); `?q=`: dungeons, areas and missions by name or id; `?filter=` (name or id) and `?state=open` or `closed` in a land, an area or a search; each thing says whether it is open and why (`diag.OpeningsExplain`, one call per page); `?at=`: another date |
| `GET /missions/{id}` | view | one mission: picture, open or closed and why, what the player reads, story prerequisites, what it gives, whom players fight wave by wave, the rules that touch it as sentences, who finished it (`diag.MissionClears`) and links that give its reward to a player (`?player=` finds one), hand-made fight. Folded: ids, state of the tree, statistics of `forgeClears.php`, enemies in figures, rules by hand, another date |
| `GET /missions/rules` | view | the rules as sentences (see below); `?tab=live`, `coming`, `ended` or `problem`; `?at=` |
| `GET /missions/rules/{window,condition,squad}`, `POST` | view; contents | one rule: `?id=` to edit, otherwise a new one (targets suggested by `?mission=`, `?dungeon=`, `?zone=`, `?gate=`; `?copy=<id>` starts from another rule, without its targets); "Validate as a dry run"; "Write" |
| | | A viewer reads the rule, reward, Vortex-day and wave forms with their fields locked. Without the mission tables, the pages say what is missing ([gates.md](gates.md#without-the-game-data)) |
| `GET /missions/open`, `/open/when`, `/open/after`, `/open/check`, `/open/done`, `POST /missions/open` | contents | "Open or close something", the guided way to write a window (see below) |
| `GET /missions/rules/remove?kind=&id=`, `POST` | contents | what the rule does, what opens or closes at once without it, then the removal |
| `POST /missions/rules/undo` | contents | puts the rules back as they were before one's own last write (see "Undo") |
| `GET /missions/battles` | view | hand-made fights in place (mission, shape, state) and misnamed files the server ignores; upload form (`?mission=`: the targeted mission, its fight in place) |
| `POST /missions/battles` | contents | upload a fight (file or pasted JSON, 4 MiB): "Validate as a dry run", "Write"; rejected (409) for a Workshop mission (batch AT7b) |
| `GET /missions/battles/editor` | view | wave editor (batch AT7a): without `?mission=`, the choice of mission and starting point; `?mission=`: the mission's fight as forms; `&start=`: `place` (hand-made fight in place), `archive` (template), `mission` with `&from=<id>` (another mission's fight), `vide`; by default the fight in place, otherwise the archive's. Read-only for a reader |
| `POST /missions/battles/editor` | contents | actions on the waves (nothing written), "Validate as a dry run", "Write" (8 MiB); for a Workshop mission (batch AT7b), "Save to the draft" instead of "Write" ([workshop.md](workshop.md) § "AT7b") |
| `GET /missions/battles/export?mission=` | view | the hand-made file; `&source=archive`: the archive's fight in the same format, as a template (audited export) |
| `POST /missions/battles/remove` | contents | remove a hand-made fight (confirmation); rejected (409) for a Workshop mission (batch AT7b) |
| `GET /missions/rewards/{id}`, `POST` | view; contents | a mission's rewards: served, at next startup, from the image; "Validate as a dry run", "Write", "Restore the image's rewards" |
| `GET /missions/vortex` | view | state of `server/vortex.json` (written, taken at startup), weekend effect, matrix of day-bound dungeons (`?day=0…6` or `tous`; by default the displayed day), dungeons open every day and key dungeons (collapsed beyond 8), number of fights per dungeon; `?at=`: the displayed day |
| `GET /missions/vortex/edit`, `POST` | view; contents | the days of a dungeon (`?dungeon=`) or the weekend effect: "Validate as a dry run", "Write" |
| `GET /missions/vortex/calendar` | view | the Vortex calendar (lot V5): 53 weeks of `rules.json` for each Vortex dungeon and gate it reaches, and the next periods of each rotation; `?from=YYYY-MM-DD` (the grid starts on that week's Monday), `?at=` |
| `GET /missions/search/{dungeons,zones}?q=` | view | JSON for the entity pickers (`data-picker`); missions, gates and units: `/search/…` from batch W2 |
| `GET /calendar[?at=YYYY-MM-DD]` | view | the **weeks to come**: six weeks side by side from this one (or the one picked), with the gates, the event, the openings, the gifts, the theme and the scheduled changes, each with its picture and state; above, what to fix in them, each with the page that fixes it ([diagnostics.md](diagnostics.md), `weeks_check`). Folded below (`?details=1` opens it): "view the game on …" (`?at=` with an hour) and 13 game weeks (W−2 to W+10); with the themes service, a "Themes" column and the theme served or planned ([themes.md](themes.md), batch T4) |

**From the gates (batch W7)**: a gate's page links to `/missions/rules/window?gate=<id>` and to `/missions/rules/condition?gate=<id>`.

## The rules page

Each rule is a sentence ("*Metal Parade!* is open every Friday, Saturday and Sunday, from 18:00 to
22:00, between Fri 25 Dec and Sun 27 Dec"), with the picture of its first thing, a state (Scheduled,
Live, Ending soon, Ended, To fix), when it opens next, and how its things would open without it. The
rule as written is folded. States and problems come from `diag.RulesCheck`
([diagnostics.md](diagnostics.md), `rules_check`); the problems are also in the "To do" list.

- **Edit** goes back to the wizard with the hours filled in when the wizard can write the same rule
  again (`stateOf` compares the two), otherwise to the form. The rule is replaced, together with the
  one that opened its target again at the end.
- **Same hours for another** enters the wizard without the "what"; for a rule the wizard cannot
  write, and for a condition or a squad rule, the form with `?copy=`.
- **Rotations** are only shown; they are written in expert mode.

**Undo.** After a write, the receipt offers to put the rules back as they were. It only takes back
the **latest** version of `rules.json`, written from the admin by the **same account**; anything
else answers 409 and changes nothing. The previous content goes through the same check, version and
audit entry as any write (permission "contents"). Restoring an older version, or somebody else's,
stays in the history of the file, which asks for the import permission and the password
([overlay.md](overlay.md)).

## The rules editor

- **Targets**: missions, dungeons, areas, gates (no gate for a squad rule). A dungeon covers its missions, an area its dungeons. Lists of ids; the "Add by name" field (entity picker) adds the chosen entity at the next check. Without scripts, type the id.
- **Window**: opening and closing in UTC (the opening is included, the closing excluded), weekly slots (start and end day and hour; a slot can wrap past Sunday), a calendar in the server's time zone (extension X33: hours of every day, days of the month or the nth weekday of the month, dates of every year; the kinds combine, the ranges of one kind add up), message of at most 300 characters. The seconds of an existing date are kept; to enter some, use expert mode.
- **Condition**: 1 to 20 missions to clear, all of them or a single one.
- **Rotations** (extension X34; where the calendar or a mission names an item, `<rotation>#<rank>`, its link leads to this list): listed after the squad rules, with their period, their pool in order and the items open now (or at the simulated date); they are written in expert mode, and the Vortex calendar page shows them period by period. A form save keeps them.
- **Areas named here keep their tile** (extension E59): a Vortex area that a window or a rotation item names is not hidden at startup as a duplicate of another area with the same banners (the "Paradise of the day" series); an area named for the first time needs a restart to get its tile.
- **Squad rule**: allowed elements, single element, cost, number of units, banned or required units (at most 5, the whole evolution line counts), helper and its elements.
- **Window preview**: "open, closes on …", "closed, next opening on …" or "ended", now or at the simulated date, and the next opening periods.
- **Effects** in the preview (`internal/overlay/rules.go`, so also in the JSON editor and the overlay import): rules added, modified, removed; for each affected window, its state now; number of rules the server would discard.

## Open or close something

`/missions/open` writes a window in four steps, for someone who does not know `rules.json`. The home
page, the task menu, the rules page and the page of a mission link to it (the last one with the
mission already chosen, `/missions/open/when?what=mission-<id>`).

1. **What**: a mission, a dungeon, an area or a summon gate, by name and picture (search, windows
   scheduled last, Vortex dungeons open today). Each card says whether it is open now and why
   (`internal/diag`, `OpeningExplain`).
2. **When**: six models (days of the next seven, every evening, days of the week, season every year,
   always open, closed), at the server's time. The sentence read back, the notes (hours it already
   has, a key holder left outside, days of the Vortex, rotation, clock change) and the figure of the
   real openings come from the server; `open.js` fetches them again after each change and adds the
   local time. Without script, "Read it back" does the same.
3. **And after?**: back to today's hours, or closed until opened again.
4. **Check**: before and after in words, what will happen and when, the checks, the dry run.

The state is in the address (steps 1 to 3 are `GET` forms): nothing is written before `POST
/missions/open`, which goes through the same check, base, version and audit entry as the rule form
(`checkRules`). `/open/done` gives the version, the undo and the next steps. `edit=<rule id>` in the
address makes the wizard replace that rule; on a target that already has hours, step 2 offers to
replace them, to keep both, or only to remove them (`/open/check?what=…&model=always`).

What it writes:

- a window named after its target (`dungeon-100600`; `-2` and so on when the name is taken);
- windows of one target add up, so "Replace them" takes the target out of the others. With "Back to
  today's hours", copies of those come back at the end (`open` = the end); a target without a window
  gets `dungeon-100600-after`, open from the end. A finished window stays listed, without effect:
  nothing removes a rule by itself;
- "Always open" only takes the target out of its windows;
- weekly hours are UTC in `rules.json`: the wizard converts them, and warns when the server's zone
  changes its clocks.

The last page links to the announcement journey (`/news/announce`, [news.md](news.md)) with the
sentence and the end date filled in, as news or as a notification.

## Hand-made fights

`server/missions/<id>.json`: a `MissionRecord` that replaces the archive's fight for a game mission, or gives one to a mission that has none. The game reloads the directory at most every 2 seconds.

- **Upload**: a file or pasted JSON (4 MiB, the loader's limit). The mission is the one in the field, otherwise the `id` written in the fight; the file is always named `<id>.json`.
- **Dry-run validation**: `archive.ValidateMissionOverlay`, the code of `acceptFile` without I/O: strict reading (unknown or missing key rejected), identity (content `id` equal to the file name; missions 1, 2, 10 and 6000000 never replaceable; mission in `mission_mst`; `energy_cost` equal to `energy_use`; the archive's `script_monsters` kept), structure (30 waves, 6 enemies per wave, HP, chests, bounded rewards), captures after the `tuning.json` floor, then **the MissionStart test** on the fight as it would be served.
- **Write** only writes if the form has already been checked for this mission: it then carries the fingerprint of the file in place. A fight in place is never replaced blindly, and a file changed in the meantime is a conflict.
- **Export**: the hand-made file as is, or the archive's fight in the same format ("Template"), to start from it. An archive fight does not always pass the loader as is (energy different from `mission_mst`, reserved mission): the validation says why.
- **Remove**: the file is deleted (its last version stays in the overlay); the game serves the archive's fight again, or none at all.
- **State**: in the list and on the mission page, the file state ("applied: served at MissionStart", "reload imminent", "rejected" with the reason); in the tree, the "hand-made fight" badge and the count per dungeon, area and land come from the archive in service (`OverlayServes`).
- **Effects** in the preview (`internal/overlay/missions.go`): the fight replaces the archive's, or gives one to a mission that has none; on removal, the archive is served again or the tile leaves the game.
- **Workshop missions** (batch AT7b, [workshop.md](workshop.md) § "AT7b"): a mission owned by the Workshop (a content of kind "mission", published or in draft) has its fight in its draft; "Publish" rewrites `server/missions/<id>.json`. This page no longer **uploads** it nor **removes** it (rejection, code 409, with the link to the Workshop content); in the list, the row has neither "Replace" nor "Remove", only "Workshop" and "Export"; `?mission=<id>` shows the same message instead of the filled form. The wave editor opens on it only in Workshop mode. Writes through the overlay (expert mode, import, MCP tool `overlay_write`) remain allowed, but **will be replaced at the mission's next publication**.

## Wave editor (batch AT7a)

`/missions/battles/editor` builds a hand-made fight with forms, without any JSON to write (`internal/webadmin/missions/fight_editor.go`, template `battle-editor.html`). Links: "Wave editor" button on the Hand-made fights page, "Waves" on each fight in place, "Edit with forms" next to the upload, "Wave editor" on a mission's page. The upload and the JSON export remain.

- **Starting point**: the hand-made fight in place, the archive's fight (the "template"), another mission's fight (picker `data-pick="missions"`; its hand-made fight, otherwise the archive's), or an empty fight. The fight taken is fitted to the targeted mission: its id, the energy from `mission_mst` (the difference is stated), and for another mission the targeted mission's name and the script monsters of its own archive fight (the loader requires their ids). An impossible starting point (no fight in place, mission without a fight) falls back to the default and says so next to the field. Missions absent from `mission_mst` and missions 1, 2, 10 and 6000000 are rejected on opening.
- **Fight**: name, zel, karma and EXP for the run (at most 100,000,000), energy (checked: the one from `mission_mst`). Script monsters, fixed Mimic chests and the fight's own drawn Mimics are kept as is (hidden field) and summarised; a fixed Mimic chest follows its wave when it moves (it always targets the same enemy rank of the wave), and goes with it if it is removed.
- **Waves** (at most 30): boss wave, first-attack rate (0 to 100); "Add a wave", and on each wave "Move up", "Move down", "Duplicate", "Remove". Each action returns the page without writing anything (without scripts: one form submission), with a message. Waves are collapsible sections, open when the fight has at most 3, when a wave has just moved or carries an error.
- **Enemies** (6 per wave; one free slot collapsed per wave, ignored if it stays empty; after a submission the filled enemies come first): monster id, name (64 bytes), archive unit (`data-pick="units"`, its name under the field) or, for an enemy that carries them, its **special visuals** (kept as is, hidden field; "Appearance" restores it to a unit), position "x:y", HP, ATK, DEF, AI (list of AIs in service from `ai.json`, `<datalist>`; its name under the field, or "not in service"), minimum and maximum actions per turn, action rate (empty: 100), wait, skills (`2000:1, 6690` like the raid forms), six resistances (all empty: none; the archive sometimes writes 1000), passives (`passive_procs` and `passive_params`).
- **Loot**: captured unit (`data-pick="units"`), its level and its rate, "intended rate" (`authored_capture`); under the capture, **the one MissionStart will serve after the `tuning.json` floor** (`ApplyCaptureFloor`: a lower rate is raised, and the enemy's unit becomes capturable). Zel and karma dropped (maximum, pulls), chest chance, chest rows (zel, karma, crystals or item with `data-pick-from` on the type; quantity `1` or range `1-3`; weight), one extra empty row, at most 64. The capture's unit type (`unit_drop_type`, which the server no longer reads: it draws the type) is kept as is.
- **Write**: the fields are checked (rejection in French next to the field: loader numbers and bounds, unit and AI in service, resistances all or none, quantity, weight…), then the fight is validated by `archive.ValidateMissionOverlay` (through `overlay.Service.Validate`); a loader rejection is shown **in English next to the field it targets** (the enemy and field named by "wave N enemy M", the chest row of the rejected item; for the MissionStart test, the first enemy whose AI, unit or a skill is missing). Nothing is written. "Validate as a dry run" shows the preview: verdicts, effects, differences with the file in place. "Write" goes through `overlay.Service.Write` on the fingerprint taken when the editor was opened (conflict: 409, nothing written), version and audit; the game reloads the file within 2 seconds. The file is the formatted `MissionRecord` (two-space indentation, like the export). An archive fight opened then written without changes is written identically; a fight in place sent back as is gives "Nothing to write".
- **Fixes E24 and E41** ([../intended-deviations.md](../intended-deviations.md)): an enemy unit or a captured unit the client does not know (`forge.ClientLacksUnit`), a loot item the client does not know (`admincore.CheckItemKnownToClient`) are rejected next to the field. These are form checks; the loader does not make them.
- **Size**: `net/url` rejects a submission of more than 10,000 fields (the CSRF token would no longer be read). The editor counts the fields: beyond 9,000, it sends you to the JSON upload, and an action that would exceed that count is not performed. The largest archive fight (mission 1000000, 30 waves) needs 7,263.
- **Permissions**: view to open the editor (read-only, without buttons); `content.write` for the actions and the write. Overlay disabled: message, like the other pages.

## Mission rewards

`mission_mst` carries the rewards paid into the Presents box: `SiYs27Cj` on the first clear, `S2ChOKo6` on repeated clears (empty list in the image). They are written as an MST override in rows mode, `server/mst/mission_mst.json`, **read at startup**.

- **Shape**: `type:id:quantité:0:0`, comma-separated; a unit (type 6) can carry a sixth field, its Elgif skill; `daily:N` at the head of the repeated list (1 to 100) caps the paid clears per game day. Types: those the Presents box pays (3 zel, 4 item, 5 material, 6 unit, 7 sphere, 8 gems, 9 dungeon key, 11 karma, 12 medal, 17 Summoner SP, 18 Summoner weapon, 8000 and 8001 tickets, 8002 guild tokens, 8004 event token, 8005 selector ticket).
- **Checks**: `forge.RewardListError` list by list (the faulty field is named), then the verdict on the whole file (`forge.ValidateMstOverlay`, typed read of the cache included).
- **Writing**: the mission's whole row (the image's row, with the two columns changed); a row that is back to the image's leaves the override, an empty override is deleted. The file's other rows, written elsewhere, are kept.
- **Pending restart**: the page and the detail view show what the game pays now (the cache), what it will pay at the next startup, and the image; the banner stays as long as the digest at startup differs.

## Vortex calendar (lot V5)

`/missions/vortex/calendar` (tab "Vortex calendar") shows a year of `rules.json` at a glance, read only; windows and rotations are written on the Rules tab.

- **Grid**: one row per Vortex dungeon and per summon gate that a window or a rotation reaches (a dungeon also through its area), grouped by area under its category, one column per week from the Monday of the displayed week (53 weeks; "13 weeks earlier / later"). A cell is filled when the row is open the whole week, half-filled when it is open part of it (the hours on hover), empty when it is closed. Under the name: the kinds of windows (dates, days of the week, hours of the day, days of the month, season, rotation), "featured" when its event is featured during the period (X35), and the state at the displayed instant with the next change.
- **Same verdict as the game**: `forge.RulesSnapshot.Plan` walks from one boundary of the windows to the next (`forge.Boundaries`, rotation periods, ends of featured weeks) and asks at each one the same levels the game asks (`DungeonOpenAt`: the windows of the dungeon and of its area, their rotations, the featured week; `GateOpenAt`); a test compares the plan with `HiddenFor` every six hours over six weeks.
- **Left out**: the conditions on cleared quests (they depend on the player), the windows on a single quest (they close the quest, not the tile), and the dungeons' days of the week (the Vortex tab).
- **Rotations**: for each rotation, its period, how many items are open at a time, and its next 8 periods with the items open in each; the current period is highlighted.
- **MCP**: `vortex_calendar` returns the same plan as JSON ([mcp.md](mcp.md)).

## Vortex days (extension X6)

`server/vortex.json`, read once at startup, when the cache builds the Vortex permits:

```json
{"format": 1,
 "weekend_opens_all": true,
 "days": {"100200": ["tue", "thu"]},
 "always_open": [100300]}
```

- `days`: a dungeon's days (`mon` … `sun`), instead of its banner's; a dungeon named here is no longer "always open", even if `BF_VORTEX_ALWAYS_OPEN_DUNGEONS` names it;
- `always_open`: dungeons open every day, on top of those in the configuration;
- `weekend_opens_all`: the weekend effect, instead of `BF_VORTEX_WEEKEND_OPENS_ALL`; absent: the configuration decides.

Strict reading: unknown key rejected, 64 KiB at most, known days without duplicates, a dungeon in a single list. Each dungeon must be a Vortex dungeon the server offers (land 99, a Vortex area that has a tile) and that no dungeon key opens. **A rejected file applies nothing**: the Vortex keeps its original days, the reason is in the log (`forge: vortex.json REJECTED: …`) and on the page. Without a file, nothing is read or logged.

From the matrix: "Edit" on a dungeon (its original days, the checked days, every day) or on the weekend effect. The matrix shows the permits in service; a request written and not yet applied appears as a "requested: Tue. Thu." pill, and the file is "pending restart". After the restart: "Taken at startup: applied", the rows carry "days from vortex.json".

To close a dungeon between two dates or at certain hours, without a restart: a `rules.json` window on that dungeon. The Vortex day switches at midnight in the server's time zone (`TZ`, UTC by default), like the game day. A quest of the day rotation started off its day (a screen left open past midnight) is refused with "This quest is not open today. It opens again on Monday." ([intended deviation E55](../intended-deviations.md#e55-a-quest-of-the-vortex-day-rotation-starts-on-its-days-only-vortex-study-2026-12-13)).

A Vortex dungeon that will close shows the time left on its banner ("Remaining: 5hr"), as in the original game: until midnight for a dungeon of the day rotation whose next day does not have it, until the end of the window for a `rules.json` window on the dungeon or on its area; the earlier of the two ([intended deviation E52](../intended-deviations.md#e52-the-vortex-banners-show-the-time-left-before-closing-vortex-study-2026-12-12), switch `BF_VORTEX_COUNTDOWN`). At zero, the client hides the dungeon by itself. The time shows on the dungeon banners, and on the tile of an area with a single dungeon at the root of the Vortex only: under a category, such an area opens straight on its quests. So, while it is open, an area under a category whose every open dungeon will close moves to the top of the root of the Vortex (the area table of `UserInfo`, at each login), with its time on its tile; it goes back to its category once closed, and a category left empty leaves the list. Inside a category, the areas come in display order, largest first, as at the root ([E54](../intended-deviations.md#e54-the-areas-inside-a-vortex-category-in-display-order-vortex-study-2026-12-13), switch `BF_VORTEX_ORDER`): for the events, from the newest to the oldest. A closed area leaves the area table of `UserInfo` as well as PermitPlace (below the root the client draws every area of that table), at the next login; a category whose every area a window closes leaves the Vortex with them.

## State of a mission

From most blocking to least blocking: **without a fight** (neither archived nor handmade: no tile), **closed** (a `rules.json` window), **off its day** (Vortex), **keyed**, **under condition** (a `rules.json` condition, for a player who has finished nothing), **under prerequisite** (`need_mission_id` of `mission_mst`: the game offers the mission only to a player who has finished the named missions; the detail view lists them), **open** (to any player). The figures of the lands, areas and dungeons count each state separately.

## When the game sees it

| Change | Effect |
|---|---|
| `rules.json` written | the game reloads the file at most every 2 seconds, at the first request that consults the rules (PermitPlace, MissionStart, GachaList, pull) |
| window closed or condition not met | the tile leaves the map (PermitPlace, and the area table of `UserInfo` for an area), and the category of a Vortex area when all of its areas leave; the start is rejected with the message; a gate leaves the rail |
| window that will close (Vortex area under a category) | the area moves to the top of the root of the Vortex while it is open, with its countdown, at the next login (`BF_VORTEX_COUNTDOWN`) |
| squad rule | checked at MissionStart |
| handmade fight written or removed | served at MissionStart within 2 seconds |
| rewards, Vortex days | at the next server startup |

**Tests on the stack** (`bfserver:w6`, 2026-11-11):

- window written from the admin: reloaded by the game in 1.26 s (`forgeStatus.php`), mission read as closed 1.45 s after the click; reopened: 1.35 s and 1.59 s;
- **the rejection in a real game response**: a finished window on mission 12, the `l3-missions` scenario replayed against the oracle (`data/diff/w6/essai-fenetre-020710`). `UpdatePermitPlaceInfo`: 444 mission tiles instead of 445, the only missing one is 12. `MissionStart 12`: the oracle returns the fight, the Go server returns the game's error block with the rule's message (`b5PH6mZa`: `iPD12YCr` 6, `ZC0msu2L` "Closed by the W6 real test.");
- handmade fight uploaded from the admin (mission 11; missions 1, 2 and 10, reserved, are rejected by the loader): served 0.77 s after the click (mission detail view), 1.57 s on the previous run;
- **handmade fight in a real response**: a fight placed live for Vortex mission 104000, which the archive does not have (`data/diff/w6/essai-combat-020854`). The game's log says `balance: mission 104000 from server/missions/104000.json (new mission)`; `MissionStart 104000` returns the handmade fight (16,034 bytes; Redcap, Thief Leon, Skeleton King…) where the oracle returns the fallback template (9,847 bytes; Burny, Squirty…). The 31 preceding steps are identical;
- rewards and Vortex days written from the admin, then restart: `forge: mst mission_mst.json applied: 1 replaced`, `forge: vortex.json taken: 1 dungeon(s) with their own days, 0 always open, weekend_opens_all true`; dungeon 100200 moves from Wednesday to Tuesday and Thursday, Saturday and Sunday open the three dungeons of the rotation.

**Handmade fight and Vortex tile (plan § 9.2).** A fight added live is served at MissionStart without a restart (test above). For the tile, `BuildPermitPlace` decides **on each request** the day's dungeons and the missions with prerequisites (it calls `Archived`, which sees the handmade fights): their tile appears without a restart. The **always open and without prerequisite** part is in the permit base, built once at the first PermitPlace request: its tile appears only after a restart (or if no PermitPlace has been served yet). The test could not show a tile appearing: in this data, the only Vortex missions without a fight whose dungeon exists (104000, 104100, 104200, 104300, 104400) are in dungeons that neither the oracle nor the Go server offers to the scenario's player, with or without a fight.

## On a phone

At 375 px, land 99 is 6,088 px, an area 2,955 px, the Vortex 2,357 px (up to 61,000 px before): the areas of a land are paginated by 30, the missions of an area are in one collapsible per dungeon beyond 3 dungeons, the Vortex matrix shows the displayed day (the 163 permanent dungeons are in a collapsible). No horizontal scrolling, axe-core without serious violations.

## For the other batches

- `internal/overlay/rules.go`: `PathRules`, `RulesFile` (`ScheduleRule`, `UnlockRule`, `SquadRule`, `RuleWeekly`, `RuleMonthly`, `RuleRotation`), `ParseRulesFile`, `Service.Rules`, `Service.RulesChange`, `RuleLabel`.
- `internal/overlay/missions.go`: `MissionPath`, `Service.MissionFiles`, `ParseFight` (`FightShape`), `Service.MissionExport`; `PathMissionMst`, `Service.MissionRewards`, `Service.MissionRewardsChange`.
- `internal/overlay/vortex.go`: `PathVortex`, `KindVortex`, `VortexFile` (`SetDays`, `SetAlways`, `Clear`), `ParseVortexFile`, `Service.Vortex`, `Service.VortexChange`, `VortexDungeonKind`.
- `internal/forge/vortex.go`: `ParseVortex`, `ValidateVortex`, `LoadVortexAtBoot`, `GetVortexStatus`, `VortexApplied`, `VortexDayTokens`.
- `internal/catalog/missions_schedule.go`: `WindowIntervals`, `WindowAt` (`Interval`, `WindowState`).
- `internal/catalog/missions_tree.go`: `MissionLive` and `ServerMissionLive`, `Snapshot.Lands`, `DungeonsOf`, `MissionEval` (`State`, `Count`, `Vortex`), `VortexTable`, `ServerVortexSources`.
- `internal/catalog/missions_search.go`: `SearchDungeons`, `SearchAreas`.

## Tests

- `internal/forge`: `TestParseVortex` (file taken, empty file, 21 rejections with their message, 64 KiB), `TestLoadVortexAtBoot` (without a root and without a file: neither report nor override; rejected file; taken file passed to the cache; removed file).
- `internal/catalog`: `TestWindowIntervals`, `TestVortexTable`.
- `internal/overlay`: `TestRulesFile`.
- `internal/webadmin/missions`, on the oracle's data:
  - `TestRulesEditor`, `TestTreeAndVortex` (lands paginated and filtered, an area's collapsibles, search, detail view, window closed then simulated date, matrix);
  - `TestHandmadeFights`, on a real startup of the cache and the archives: export of the archive's fight, six rejections without writing with the loader's message, dry-run validation, "Write" without preparation, read-only reader, writing, fight served by the archive in service, list, detail view and tree, export, prefilled form, conflict, replacement, removal, 3 versions;
  - wave editor (batch AT7a), on a real startup: `TestFightEditorRoundTrip` (410 archive fights taken by the loader, including 35 enemies with special visuals, 154 with empty skills, 4 with action rates and 4 fights with script monsters, reread by the form and rewritten identically; the largest fits under 9,000 fields), `TestFightEditorMimicFollowsWave` (without data: a Mimic chest follows its wave, leaves with it), `TestFightEditor` (start page, unknown and reserved missions, impossible start, empty fight, template written identically, each field group changed then written, differences, 2 versions, **live reload then MissionStart blocks**: monster row with the form's HP, ATK, DEF and AI, AI described, one wave per group; reopening on the fight in place, "identical", start from another mission), `TestFightEditorWaves` (move up, move down, duplicate, remove, add without writing, empty wave rejected next to it, written order, 30 waves at most), `TestFightEditorRefusals` (eleven field rejections and three from the loader, in English, next to their field, without writing; E24 on the captured unit and on the enemy's unit; E41; conflict; fight too large sent back to the JSON; reader), `TestFightEditorSpecialVisuals` (visuals kept from one submission to the next, unit requested when they are left);
  - `TestMissionRewards`: five forge rejections without writing, dry-run validation and effects, writing reread by the forge, "pending restart", conflict, second mission in the same file, back to the image until the file is deleted, form types against the forge's;
  - `TestVortexDays`: rejection without writing (no day, keyed dungeon), dry-run validation, four requests written, permits unchanged before the restart, **restart** (the permits follow: chosen days, weekend effect, permanent dungeon), requests removed until the file is deleted, **without a file the permits are the original ones, identical**, file rejected at startup with the reason from the dry-run verdict.
  - "Open or close something" (`open_test.go`): `TestOpenReadback` (the sentence of each model, in English and French, and the window written), `TestOpenInputErrors`, `TestOpenWizard` (state carried, input errors with what was typed, nothing written before the last step, **same file as the rule form**, permission), `TestOpenOtherWindows` (hours already there replaced, back at the end, kept; stale page refused), `TestOpenKeyHolders`, `TestOpenPlanBack`.
- `internal/webadmin/calendar`: `TestCalendar`.
- Browser: `BF_E2E_SCRIPT=docker/e2e/w6.py scripts/web-e2e.sh bf-w6_default`, two runs. The first, on a fresh stack: window that closes then reopens a mission, forge rejection, handmade fight (archive template, rejection, writing, live reload, export, removal), rewards and Vortex days written ("pending restart"), link from a gate, pages at 375, 768 and 1280 px without horizontal scrolling, axe-core without serious violations. The second, after a server restart: rewards and Vortex days applied, then removed. Screenshots `data/web/screens/w6-*`.
- bfdiff: `data/diff/w6/regression.sh`, switches off, empty overlay: 999/999.
