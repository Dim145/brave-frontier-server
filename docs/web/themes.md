# Web admin: seasonal themes (batches T2, T3 and T4)

The **Themes** module (`/themes`, "Game" group) dresses the game interface for a season: menu background, footer, home screen frame and buttons, title screen background. It shows what the server serves, places the themes over twelve months, keeps the log of switches, and is used to create a theme, choose its files and preview it before serving it.

- The service, already done and tested in batch T1: `internal/themes` (extension X19, [../intended-deviations.md](../intended-deviations.md)). This module only calls it.
- Admin core: [../web.md](../web.md).

**Status**: T2 (management) and T3 (creation) done on 2026-11-21: package `internal/webadmin/themes`, registration `cmd/bfserver/web_themes.go`, Go tests, browser walkthrough `docker/e2e/themes.py`. MCP tools done the same day (§ "MCP tools"). The acceptance test on the emulator (batch T5, study § 8.3) covered the service, not this module.

Completed on 2026-11-21 (§ "The game and what goes with it"): the timeline shows the game over the same period (T2), a theme says what goes with it, and the Calendar module shows the themes (T4).

## What is guaranteed

- **Without a switch, nothing changes.** As long as no theme has ever been served, the server responds like the C++ server: original files, no table announced, the previous `/dls`. The home page says so ("no switch has ever happened").
- **One theme at a time, the same for all players.** The `/content` files are requested without the player's identity.
- **Game files are never overwritten.** An uploaded file goes into a store the game does not serve (`<BF_BALANCE_ROOT>/themes/depot/<sha256>`); the server serves it in place of the game's file, under its name, while the theme is served.
- **Each switch is recorded and audited** (`themes.switch`), with an id that always increases: it is the id of the `F_RELOAD_FILE_MST` row and the version of the table.
- **What affects all players requires a recent password**: the manual switch, "Force a reload", deleting a theme (sensitive mode, 10 minutes).
- **A new theme serves nothing** as long as it has neither a file nor a title screen background. A theme taken from an archive or an import is born **disabled**.

## Pages

### Home (`/themes`)

What the game wears comes first; everything technical is folded under "Expert" (`#expert`).

- **The game wears now** (`#state`): the title screen and the home screen in pictures, the name, why (planned until…, chosen by hand until…, no theme planned), what comes next (`diag.ThemesPlan`).
  - "Dress the game for an occasion" opens the journey below: the only filled button of the page.
  - "Stop it now" on a planned theme is the manual switch "no theme" until the end of its dates; the other themes keep theirs. On a theme chosen by hand, it is "follow the calendar". "Let the calendar decide" undoes a stop.
- **The coming weeks**: five weeks, what the game wears in each, and a second line for what is planned but hidden (lower priority, or a look chosen by hand); then the next theme beyond, if any.
- **Your themes**: a card each, in pictures, with its state (draft, scheduled, live, ending soon, ended, to fix), its dates and what it changes in words.

Under "Expert":

- **"Two launches per switch"**. A client that is not rebuilt (patched or original APK) only sees the theme on the second launch of the game after the switch. On the first, it deletes its files without downloading them again: black background, footer invisible but active. The rebuilt client (module `reload.c`) sees it from the first launch. Make few switches (study § 7). The journey says it in one sentence next to "When players will see it".
- **Service disabled**: if the game's `F_RELOAD_FILE_MST` table is missing, the service's message (`Problem`) is at the top. No theme can then reach the phones.
- **Technical state** (`#technical`):
  - theme served, or "original files";
  - last switch: reason and date;
  - id of the switch, version of `F_RELOAD_FILE_MST` announced;
  - repair rows, if any (extension X25): their number, the images they name, the last one; the table then carries them with the switch's row, and is published even without any switch;
  - slots served, title screen background;
  - theme wanted by the rules, with "not served yet" if it differs: the next re-examination, within 30 seconds at most, records the switch;
  - next planned change, with a countdown: start or end of a window, of a predicted occurrence of an event condition, or end of the manual switch;
  - manual switch in progress (by whom, until when);
  - last re-examination.
- **Manual switch** (`#switch`, write):
  - three choices: follow the calendar, serve a theme (among those that have a file, even disabled), no theme;
  - an optional end, in server time; at that date, the calendar takes over again;
  - confirmation in the browser, then sensitive mode.
- **Force a reload** (write): a new switch, same theme. It is the remedy when phones have kept a wrong file (corrected file, proxy that kept the old one). Rejected as long as no switch has happened.
- **Twelve-month timeline** (`#timeline`), from the first day of the current month, server time:
  - a **table**, one row per window of a theme (`Service.Calendar`): theme, start, end (last minute included), number of days, state (in progress, past, upcoming; theme disabled). The predicted occurrences of a "during an event" theme fit on a single row: the current or next one, "predicted (13 times on the timeline)", and all of them in the bar;
  - in the last column, the place in the year: a gold bar for an enabled theme, blue for a disabled theme, a light line for today. This bar is hidden from screen readers: the dates in the table say the same thing;
  - the "manual" themes, and those whose condition is unpredictable, are listed under the table;
  - **the game over the same period** (batch T2): a second table, one row per thing a theme can follow or link (§ "The game and what goes with it"): kind, name (link to its page), current or next occurrence, number of times and of days, themes that follow it ("condition") or link it ("link"), and its place in the year. The bar is gold when a theme is on it. A kind with more than twelve rows (the featured gates) only shows those a theme follows or links; the number of the others is given, with a link to the Calendar.
- **Switch log** (`#audit-log`): the last 20. Id, date, reason, theme ("(deleted)" if it no longer exists), slots served, account ("calendar (service)" for a switch from the re-examination).
- **Start from an archive theme** (write): gumi's four themes (`themes.Presets`: Christmas 2016, Christmas 2015, Halloween 2015, 2nd anniversary 2015). Each has its game files, its title background and its dates for each year. A link leads to the themes already created from it.
- **Import a theme** (write): the zip of an export. Each file is checked before creation: a rejected zip leaves nothing.

### Dress the game for an occasion (`/themes/dress`)

Three steps, then the receipt. The addresses carry the choices, nothing is written before the last button, and every step works without a script.

1. **What**: the themes of the admin, then gumi's archived looks not created yet, each with its title screen and its home screen composed by the server, and the list of what it changes. A theme changes pictures only: the page says that the music stays the game's. A file the server lacks is counted.
2. **When**: "On some days" (two dates in server time, the reader's time beside each, the last minute included; links for Christmas, all December, New Year, Halloween, anniversary, at their next occurrence; "every year, on the same days") or "Now" (until someone stops it, or until a date). The dates of the theme, or the usual occasion of an archived look, are suggested. The sentence and the notes follow what is typed (`dress.js` fetches the same page; "Read it back" does it without a script).
3. **Check**: the sentence to read back, the checklist (`diag.ThemeProposalReview`), what the dates run into and who wins, the two screens. When another theme would hide this one, two links choose: leave it, or show this one instead (its priority becomes the other's plus one). Dates already over, no picture at all or a disabled service leave no button.

The last step on dates posts to `POST /themes/dress`: an archived look is created as by `POST /themes/preset`, then the theme is saved with `Service.Update` (enabled, window or yearly rule, revision required for a theme that exists). "Now" posts to `/themes/switch`, with its password; `from=dress` leads to the receipt and `preset` creates the archived look first.

The receipt undoes it: the previous rule, dates, priority and state go back through `POST /themes/{id}` (a draft for a look just created), the previous manual switch through `/themes/switch`. "Announce it" opens the announcement journey with an English text and the dates filled in.

On the cards, the two screens are drawn at half their size (`?small=1` on the preview and picture routes: a JPEG of about 40 KB made by the server and kept in memory, `small.go`). A screen whose pictures are missing on this server shows the frame of the phone with an icon, and one sentence says so; it is never an empty box.

A viewer reads all of this; the links that lead to a form are not shown.

### A theme (`/themes/{id}`, `/themes/new`)

The page opens on the two screens, the state, the rule in words, "Choose when players see it" and "Show it now" (both lead to the journey), what stands in the way, and the checklist "5 of 6" (`diag.ThemeReview`). Then the files; the settings, the footer sheet, the export and the deletion are folded under "Expert" (`#expert`), open when the form was rejected.

- **Settings**: name (80 characters), priority (-1000 to 1000), description, "Enabled", activation rule, and a hidden revision.
  - A rejection by the service is shown under its field and in the error summary (name, priority, start, end, condition, links).
  - A stale revision (another tab, another account): 409, nothing is written, the page shows the current state.
- **Activation rule**: four choice cards, then the fields of the chosen rule only (CSS `:has()`, no script).

  | Rule | Fields | Format |
  |---|---|---|
  | Date window | start, end (`datetime-local`) | in server time, to the minute; the end is the last minute included |
  | Every year | start, end | `MM-DD HH:MM` ("12-01 00:00"); an end before the start crosses the new year |
  | During an event | condition | one list per registered kind (`themes.ConditionKinds`): event of the week, schedule rule from `rules.json`, featured gate, visible announcement. A kind without a list (`Options` nil) is typed in alongside. A value that is no longer offered stays in the list, marked "(no longer offered)" |
  | Manual | none | active as soon as it is enabled and has a file |

- **What goes with it** (batch T4): in the form, one list per link (8 at most), with the same choices as the conditions; a list on "—" is ignored, and two more empty lists come with each save. Under the form (`#links`), for the rule's condition and each link: kind, name (link to its page), current or next occurrence in the year, and the three following ones. A kind that is unpredictable or unknown to the server is stated.
- **Theme files** (`#slots`): one row per picture, those of the theme first, then "The game keeps its own here". Each row shows:
  - its label, its source and dimensions; a file the server lacks is said in red;
  - side by side, the theme's file and the game's (`/themes/game/file/{slot}`, read by `Find`, never a theme's);
  - for a slot that tolerates other dimensions (the frame), the service's warning as long as the dimensions differ;
  - folded, its help, the expected dimensions, the served path, and three forms (write): **Upload** (multipart, 4 MiB, PNG or JPEG depending on the slot, decoded and measured by `themes.CheckImage`); **Take this game file** (a path under `content/`, image picker of the slot's directory, with a list of the archive themes' files for this slot); **Remove** (the game's file will be served).
- **Footer sprite sheet** (`#footer`):
  - the theme's `footer_btn.png` sheet, otherwise the game's;
  - on top, in SVG, the 26 frames of the game's frame layout (`content/footer/footer_btn.plist`, TexturePacker format 2: a frame rotated a quarter turn occupies its place lying down);
  - a collapsible table: name, place, size, rotated or not, the six home buttons marked. A theme's sheet must keep this layout.
- **Home preview**: an **approximation**, and the page says so; the truth is the emulator.
  - A JPEG image composed server side (`/themes/{id}/preview`) on a 640 × 1136 screen, with the theme's files (the game's when missing).
  - The menu background full screen; the squad frame centred around y = 335; the six footer buttons (Home, Unit, Town, Shop, Summon, Social), cut out of the sheet and set upright, on the last 108 pixels.
  - The header and the footer strip, which the theme does not change, are darkened. The units, banners and texts are missing.
  - The places come from the study's capture `themes-t0-14` (§ 7).
- **Export**: a zip, `theme.json` (name, description, priority, rule, links) and the theme's files (under `files/`). On import, a link of a kind the server does not have is dropped, and stated.
- **Values before 2026-12-06**: the ids of the rules (`manual`, `window`, `yearly`, `event`), slots (`background`, `summoner_background`, `footer`, `squad_frame`, `new_button1`, `new_button2`, `title`), condition kinds, presets (`christmas2016`, `christmas2015`, `anniversary2015`), sources (`upload`, `game`), switch reasons (`calendar`, `manual`, `edit`, `reload`) and the mode `none` were French (`manuel`, `fenetre`, `annuel`, `evenement`; `fond`, `fond_invocateur`, `pied`, `cadre`, `nouveau1`, `nouveau2`, `titre`; `evenement_semaine`, `regle_horaire`, `portail_vedette`, `annonce`; `noel2016`…; `depot`, `jeu`; `calendrier`, `manuel`, `modification`, `rechargement`; `aucun`). The migration `06122026_StoredValuesEnglish` rewrote the stored rows (themes, files, switches with their files JSON, the manual mode), so no new switch happens at the first start. `internal/themes/legacy.go` reads a former value as its English one: in a theme zip exported before (for good: `fichiers/` and `fond`… are read), in a form or an MCP call (one release).
- **Delete** (write, sensitive mode, confirmation): the theme and its settings. The uploaded files stay in the store, because a past switch still names them. If it was served, a switch immediately restores the original files (or the next theme).

## Routes

| Route | Permission | Role |
|---|---|---|
| `GET /themes` | view | home |
| `GET /themes/dress`, `/themes/dress/when`, `/themes/dress/check`, `/themes/dress/done` | `content.write` | the journey (`what`: `theme-<id>` or `archive-<key>`; `when`: `dates` or `now`; `start`, `end`, `yearly`, `until`, `win`) |
| `POST /themes/dress` | `content.write` | gives the theme its dates (same fields, `revision`) |
| `GET /themes/dress/dress.js` | view | script of the "When" step |
| `GET /themes/archive/preview/{key}`, `/themes/archive/title/{key}`, `/themes/game/preview` | view | home and title screens of an archived look; home screen of the game |
| `GET POST /themes/new` | `content.write` | form for a new theme, creation |
| `POST /themes/preset` | `content.write` | theme taken from an archive (`cle`), disabled |
| `POST /themes/import` | `content.write` (upload of 40 MiB at most) | import of an export zip, disabled |
| `POST /themes/switch` | `content.write`, sensitive mode | manual switch (`mode`: `auto`, `theme`, `none`; `theme`; `until`; from the journey, `from=dress` and `preset`) |
| `POST /themes/reload` | `content.write`, sensitive mode | force a reload |
| `GET POST /themes/{id}` | view; save: `content.write` | a theme |
| `POST /themes/{id}/file` | `content.write` (5 MiB) | upload the file of a slot (`emplacement`, `fichier`) |
| `POST /themes/{id}/game` | `content.write` | take a game file (`emplacement`, `chemin`) |
| `POST /themes/{id}/remove` | `content.write` | remove the file of a slot |
| `POST /themes/{id}/delete` | `content.write`, sensitive mode | delete the theme |
| `GET /themes/{id}/export` | view | the theme's zip |
| `GET /themes/{id}/preview` | view | the composed home screen (JPEG) |
| `GET /themes/{id}/file/{slot}` | view | the theme's file |
| `GET /themes/game/file/{slot}` | view | the slot's original file; for `title`, the background from `BF_WALLPAPER` |

Images are requested only by theme and slot, never by a path. They go out as `image/png` or `image/jpeg` according to their first bytes (nothing else: 404), with `X-Content-Type-Options: nosniff`, `Cache-Control: private, no-cache` and an `ETag` (a revalidation responds 304).

Without the themes service (failed startup), each page says "Themes service missing" (200); a write is rejected (503); the images are not found.

## Permissions

| Action | Permission |
|---|---|
| view the home page, a theme, its images, its preview, its export | view |
| create, modify, take from an archive, import, upload, take a game file, remove | `content.write`, the permission for game content (workshop, gates) |
| manual switch, force a reload, delete a theme | `content.write`, sensitive mode |

A reader sees the pages without any write form. The audit is written by the service, on behalf of the signed-in account (`overlay.Actor.AuditEntry`): `themes.create`, `themes.update`, `themes.file.update`, `themes.delete`, `themes.force`, `themes.switch`.

## Slots

| Id | Slot | File served | Expected |
|---|---|---|---|
| `background` | Menu background | `content/common/base.jpg` | JPEG 640 × 1136, exact |
| `summoner_background` | Summoner home background | `content/common/base2.jpg` | JPEG 640 × 1136, exact |
| `footer` | Footer | `content/footer/footer_btn.png` | PNG 512 × 872, exact (the sheet of `footer_btn.plist`) |
| `squad_frame` | Squad frame (home) | `content/home/character_frame.png` | PNG of about 644 × 354; other dimensions are accepted with a warning |
| `new_button1`, `new_button2` | "New" button of the home screen, pressed | `content/home/home_new_btn_box1.png`, `…2.png` | PNG 100 × 80, exact |
| `title` | Title screen background | named by `/dls` (`bgimage`) | uploaded JPEG 640 × 1136, served as `content/wallpaper/theme_<hash>.jpg`; or a game background under `wallpaper/`, as is |

Any file: 4 MiB at most, 2,048 pixels per side at most.

## Switches

| Reason | When |
|---|---|
| calendar | the service's re-examination (every 30 seconds) finds another wanted theme |
| manual switch | "Manual switch" on the home page |
| modification of the served theme | a file of the served theme changes (uploaded, taken from the game, removed) |
| forced reload | "Force a reload" |

When two enabled themes are active together, the one with the highest priority is served, then the one whose window started latest. The manual switch takes precedence over the calendar.

## Repair rows (extension X25)

The same table repairs the replacement images the phones kept. When an image that the server answered with its replacement is found again ([challenges.md](challenges.md#missing-files)), the re-examination that follows the end of the replacement's cache lifetime (5 minutes) writes a row naming the file (900 names per row at most), audited (`files.repair`), with the next id of the switches' sequence. A file that takes the place of a stand-in, script or image, is named the same way (extension X42): a phone that downloaded the stand-in holds it. The published table carries the dump's rows, the last switch's row and every repair row; its version is the largest id. `BF_PLACEHOLDER_REPAIR=false` writes no new row; those written stay published. Table `admin_reload_repairs`; details in [../intended-deviations.md](../intended-deviations.md).

## The game and what goes with it (batches T2 and T4)

The kinds of event conditions (`themes.RegisterCondition`, registered by `cmd/bfserver/themes.go`) serve three purposes: the "during an event" rule, a theme's links, and the game in the timeline. Each kind gives, in addition to what is active now (`Active`), its predicted occurrences (`Timeline`) and the page of what it designates (`Href`):

| Kind | Designates | Predicted occurrences | Page |
|---|---|---|---|
| `week_event` | an event of the rotation (token) | the game weeks when it is featured (`events.FeaturedEventIndex`) | `/events` (the rotation: an event's page is its place in the written rotation, which may differ from the one in service) |
| `rules_window` | a window of `rules.json` | its opening periods (`catalog.WindowIntervals`) | `/missions/rules/window?id=…` |
| `featured_gate` | a gate (offered: those featured during the year) | the weeks when it is featured (gate rotation) | `/gates/{id}` |
| `news_post` (new) | an announcement from `news/posts.json` | its visibility dates (start, end; without an end: until the end of the period) | `/news/{id}` |

- **These are predictions.** The service always follows the event itself (`Active`), re-examined every 30 seconds. A modified rotation or `rules.json` file changes the predictions at the next read.
- **A predicted occurrence counts as a date**: in the timeline ("predicted"), in "next planned change", in `Service.Calendar` (`CalendarEntry.Predicted`). Consecutive weeks are joined (`themes.MergeIntervals`).
- **A link only points** (`themes.Link`: kind and ref, 8 at most, column `links` of `admin_themes`, migration `21112026_ThemeLinks`). It is shown with the theme ("What goes with it") and in the timeline ("The game over the same period"); the Calendar places a theme by its windows, dated or predicted, not by its links. Activating what it designates remains the job of its module (Gates, Events, News, Opening rules). Links are included in the audit (`themes.create`, `themes.update`), the export and the import.
- **The Calendar** (`/calendar`, [missions.md](missions.md)) has a "Themes" column: those with a window, dated or predicted, touching the week, enabled first then by priority, with "(predicted)" and "(disabled)" stated. "View the game on …" shows the theme served now, and those of the rules at the moment viewed.

## MCP tools

`themes_plan` and `theme_review` (`themes.read`) are the plan and the review of these pages ([diagnostics.md](diagnostics.md)).

The admin MCP server ([mcp.md](mcp.md)) calls the same service, with two scopes: `themes.read` (view right) and `themes.write` (`content.write` right). Code: `internal/mcpadmin/tools_themes.go`.

| Tool | Scope | What it does |
|---|---|---|
| `themes_reference` | themes.read | slots (replaced file, type, dimensions), rules and formats, event conditions and their choices (the same for links; `predictable`), archive themes, time zone |
| `themes_state`, `themes_list`, `theme_view` | themes.read | what is served and why; the themes; one theme, its files, its links (name, page) and its occurrences in the year (`scheduled`) |
| `themes_calendar`, `themes_switches` | themes.read | occurrences between two days, dated or predicted (`scheduled`), and the conditional themes, separately; log of switches |
| `theme_save` | themes.write | create (disabled by default) or modify (revision required, absent fields kept); `links` replaces the links, `[]` removes them |
| `theme_preset` | themes.write | a disabled theme taken from a game archive |
| `theme_file` | themes.write | base64 image (2 MiB at most decoded), game file, or removal |
| `themes_force`, `themes_reload`, `theme_delete` | themes.write | manual switch, reload, deletion: in two steps (preview and token), what the page does in sensitive mode |

Creating, modifying and setting a file take one step, as on the page. When the write changes what is served, the switch happens at once and the response returns it (`bascule`): each phone will download the slot files again. The audit is the service's, in the key's name (`mcp:<name>`), plus the `mcp.tool.call` line of each call.

## Limits

- **Two launches per switch** for a client that is not rebuilt (see the home page). The server alone cannot avoid it. Each switch costs 0.5 to 1 MB of download per player.
- The occurrences of an event condition are predicted from the game clocks: a rotation or a modified `rules.json` file changes them. A kind without `Timeline` stays unpredictable (none today).
- A gate outside the rotation (opened by a `rules.json` window) can only be linked through its window: the gate list only offers those featured in the year.
- An event's link leads to the rotation (`/events`), not to its page.
- The home page preview is an approximation (positions measured on a screenshot, header and texts absent). The "New" buttons are not shown: their position on the home page was not measured.
- The image picker only lists the slot's directory (`common`, `footer`, `home`, `wallpaper`). Files of the archive themes (`_Holiday2016/…`) are chosen through the field's list, or typed.
- The module creates no styles: it reuses those of the admin (rate bars for the timeline, Workshop previews for the images and the sprite sheet).
- Through MCP: no zip export or import, no home page preview; an uploaded image is 2 MiB at most (§ "MCP tools").
- Not seen on the emulator with this module (batch T5). Test T0 of the study (§ 7) showed the mechanism without it.

## Tests

- **Go** (`internal/webadmin/themes/themes_test.go`, temporary SQLite database, `themes.New` service mounted on a fake game: the `F_RELOAD_FILE_MST` table of the dump with two rows, the original files and those of Christmas 2016, a sprite sheet frame layout with two buttons, one of them rotated):
  - `TestPagesAndForm`: home page without a theme, new form, three rejections shown under their field, creation, modification, stale revision (409, nothing written), annual rule in the list and the timeline;
  - `TestFiles`: rejected uploads (dimensions, type, nothing) then an accepted one, theme and original images (type, `nosniff`, 304 revalidation), rejected paths, game file with the service's warning, missing file, theme sprite sheet, title background, composed preview (JPEG 640 × 1136), removal;
  - `TestPresetSwitchesExport`: Christmas 2016 taken from the archive (disabled, nothing served), manual switch rejected then done, state and log, activation and return to the calendar without an extra switch, forced reload, export, import rejected then done, deletion of the served theme;
  - `TestRights`: the reader reads everything and writes nothing (403), the manager writes, sensitive mode for the switch, the reload and the deletion;
  - `TestAbsent`, `TestNoGameTable`: service absent, service disabled;
  - `TestPlistAndRotation`, `TestTimeline`: plist frame layout, rotated button set upright again, timeline bounded to twelve months;
  - `TestLinksAndGameTimeline`, `TestTimelinePredicted`, `TestGameTimeline` (`links_test.go`, a test condition kind): list of links, unknown kind rejected under the fieldset, links saved then emptied, "What goes with it" with the occurrences, timeline with the theme's predicted occurrences, the game over the same period, extra rows left out and counted.
  - `TestDressDates`, `TestDressConflict`, `TestDressNow`, `TestThemeReview` (`dress_test.go`): the journey from the archived look to the receipt and its undo, dates refused, nothing written before the last step, the revision, who wins on the same days, "now" and its stop, one filled button per page, a viewer kept out.
- **Diagnostics** (`internal/diag/themes_test.go`, `internal/mcpadmin/tools_diag_themes_test.go`): plan, review, proposal, "To do" rows. `internal/themes/plan_test.go`: at any instant the plan says what the re-examination chooses.
- **Service** (`internal/themes/links_test.go`): `TestPredictedOccurrences` (joined occurrences, "predicted" calendar, next change, service following the condition), `TestLinks` (cleaned links, rejections, replacement, description, export and import, unknown kind on import), `TestMergeIntervals`.
- **Calendar** (`internal/webadmin/calendar`, `TestCalendar`): "Themes" column, theme of the rules now, predicted theme at a viewed date, disabled theme shown as such.
- **MCP** (`TestThemesTools`): links set, kept when `links` is absent, removed by `[]`, unknown kind rejected.
- **Repair rows** (X25): `TestRepairRows`, `TestRepairRowsSplit` (`internal/themes/repairs_test.go`, with the real `content.Store`), `TestRepairRowsShown` (`internal/webadmin/themes`: the home page says which rows the table carries, without a switch).
- The admin crawl (`cmd/bfserver`, `TestAdminCrawl`, `TestAdminPrefixCrawl`, without the themes service) goes through the module's home page, with and without a prefix.
- **Browser**: `docker/e2e/themes.py`, through `scripts/web-e2e.sh` on a fresh stack:

  ```sh
  BF_E2E_SCRIPT=docker/e2e/themes.py BF_E2E_PREFIX=themes- BF_E2E_ADMIN_PASSWORD='…' scripts/web-e2e.sh bf-<batch>_default
  ```

**Verification (2026-11-21)**:
- Go: `BF_GO_COPY=1 scripts/go.sh test ./internal/webadmin/... ./internal/web/... ./internal/themes/ ./cmd/bfserver/` green; `vet`, `gofmt`.
- Browser: separate stack `bf-themes-ui` (image built from the code, fresh database, admin on 127.0.0.1:9971), torn down afterwards with its volumes and its image. `docker/e2e/themes.py`: 0 failures.
  - Christmas 2016 taken from the archive: its five files and its title background found in the content, 14 images loaded on its page, home page preview at 640 × 1136, 26 frames on the sprite sheet; Town and Summon buttons, rotated on the sprite sheet, set upright again.
  - Enabled, then served by the manual switch: state and log; the game port then serves Christmas 2016's `common/base.jpg` and `footer/footer_btn.png` as `no-cache`. "Force a reload" adds a line to the log.
  - axe-core (WCAG 2.2 AA) without violations on the home page (empty and served), the theme page and the new form, at 1280 and 375 px. No horizontal scrolling at 375 px.
  - Defect seen and fixed: at 375 px, file paths overflowed by 53 px; they now wrap.
- Screenshots outside git: `data/web/screens/themes-*.png`.

**Verification of the T2 and T4 additions (2026-11-21)**:
- Go: `BF_GO_COPY=1 scripts/go.sh vet` then `test ./cmd/... ./internal/...` green (working tree, uncommitted work of the other sessions included); `gofmt`. Throwaway PostgreSQL 18.6: `TestPostgresMigrate` (`links` column included) and `TestPostgresInventory` (1,426 queries).
- Separate stack `bf-themes-t4` (image made from the working tree, fresh database and overlay, admin on 127.0.0.1:9987), torn down afterwards with its volumes and its image. In its overlay: two `rules.json` windows and two announcements.
  - The link and condition lists carry the real choices: 4 events of the rotation, 2 windows, 15 gates featured in the year, 2 announcements.
  - Christmas 2016, set to "during House of Valen" with three links (announcement, window, Halloween Summon gate): "What goes with it" gives the right weeks (House of Valen comes back every 4 weeks, 13 times in the year); the timeline puts its occurrences on one row; the game over the same period links House of Valen (condition), the window, the gate and the announcement to the theme, and leaves 15 gates; the Calendar shows "Christmas 2016 (predicted)" in the House of Valen weeks.
  - No horizontal scrolling at 375 px (home page, theme, Calendar); no error in the log.
  - Defect seen and fixed: one timeline row per predicted occurrence (13 rows for one theme); they now fit on one.
- `bfdiff` regression on the image of `af0a1fc` alone (E44 rules, switches off): 998/999 in SQLite, in PostgreSQL and in S3, only E26 ([../intended-deviations.md](../intended-deviations.md), X19).
- Screenshots outside git: `data/web/screens/themes-t4-*.jpg`.

**Browser run and axe-core on the additions (2026-11-22)**:
- `docker/e2e/themes.py` extended:
  - links: the first choice of each offered kind, three at most;
  - "What goes with it": one row per link, and the links read back in the form;
  - "The game over the same period": one row linked to the theme;
  - the Calendar: "Themes" column, served theme, link to its page, at 1280 and 375 px.
- Separate stack `bf-themes-e2e` (image made from `7b13eca` and these three files alone, fresh database and overlay, admin on 127.0.0.1:9976), torn down afterwards with its volumes and its image. Without an overlay, neither a rules.json window nor an announcement is offered. Links tried: Realm of the Gods (event) and Heroes Across Time (gate).
- Result: 0 failures. axe-core (WCAG 2.2 AA) finds no violation on ten pages: the home page (empty and served), the new form, the theme page before and after its links, the Calendar, and at 375 px the home page, the theme, the form and the Calendar. No horizontal scrolling at 375 px.
- Defect seen and fixed: the form help and this document said that a link shows in the Calendar. The Calendar places a theme by its windows, not by its links: the weeks of the two linked things said "none" there. The text now says what the page does.
- Go (same tree): `vet`; `test` of `internal/webadmin/themes`, `internal/webadmin/calendar`, `internal/themes`, `internal/web`; `TestAdminCrawl` and `TestAdminPrefixCrawl`: green.
- Screenshots outside git: `data/web/screens/themes-e2e-2026-11-22b/`.
