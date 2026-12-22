# Web admin: events and login calendar (batch W8)

Two sections of the admin: **Events** (`/events`: rotation of the featured events, Bazaar, a player's purchases) and **Login** (`/login-calendar`: login calendar, displayed window and icons, a player's cell). The content is written through the overlay of batch W3 ([overlay.md](overlay.md)): dry-run validation on the complete proposed state, differences, effects, atomic write with optimistic concurrency, version and audit. A player's cell is written to the database by `internal/admincore`. Core: [../web.md](../web.md); reads: [catalog.md](catalog.md); model for the rotation editor: [gates.md](gates.md).

## What is guaranteed

- **Empty overlay = identical to the C++.** The modules only read as long as nobody writes; no loader of the game is modified.
- **Same verdict as the server.** Each change is validated by the dry-run validators of the loaders (`events.ValidateEventFiles`, `events.ValidateLoginCampaignOverlay`, `forge.ValidateMstOverlay`).
  - The rotation and the Bazaar are validated **together**, as at startup (`LoadEventRotation` then `LoadExchangeArchive`).
  - The "broken Bazaar" fallback is understood: a rotation one of whose offers breaks the catalogue is set aside, and the image's rotation is served. The dry-run validation says so in the server's words and blocks the write.
  - A Bazaar offer that the server **would set aside** (the file would only be "partly applied") is not written.
- **What is written is what is taken.** A test loads, through the real startup, an overlay written by the form functions (`internal/overlay/events_test.go`, oracle data): `eventRotation.php` follows the written order, the Bazaar catalogue carries the added, replaced and removed offers, the calendar has its extra day.
- **Whole file or merge by key, depending on the file.**

| File | Form | Written by |
|---|---|---|
| `server/archive/event_rotation.json` | whole file | rotation, editor of an event |
| `server/archive/event_exchange.json` | records (`records`) and deletions (`delete`); the other records are kept as they are | Bazaar |
| `server/archive/login_campaign.json` | whole file | calendar |
| `server/mst/login_campaign_mst.json` | mode `object`: only the keys that differ from the image | window and banner |
| `server/mst/login_campaign_reward_mst.json` | mode `rows`, key campaign + day; the other campaigns are kept | icons |

A file the forms cannot read (broken JSON, other mode) sends you to expert mode.

## Pages

| Route | Permission | Role |
|---|---|---|
| `GET /events[?week=YYYY-MM-DD]`, `POST` | view; content | the **event of a week** as one folder (this week by default, the others in the strip above): its dungeons and whether they are open and why, what its token buys, the gifts and announcements of that week, a checklist, "Swap two weeks". Below, folded (`?rotation=1` opens it; a draft too): the whole rotation, with the event in service, weeks W−2 to W+10, **weeks that change**, ordered pool (move up, move down, remove), settings (first Monday, grace period), "Keep this week", dry run, "Write", "Revert to the image" |
| `GET /events/swap?a=&b=`, `POST` | content | the exchange of two weeks: a sentence to read back, the weeks that change, then the write; the receipt offers to undo it (the same exchange again). Opened without its two weeks, it asks for them |
| `GET /events/event/{n}`, `POST` | view; content | an event of the pool (`n`: its place in the written rotation, or `nouveau`): name, token, missions that pay (amount, and how often: "On every run", "Once a day", "Once in the week", written `run`, `daily`, `each`), offers of its Bazaar; a new event goes at the end of the pool; the two tables (beyond 8 rows) and the two add forms are in collapsible sections; opened on a file changed in the meantime, the editor says so (409) and shows the current content of the place, or the rotation if the place no longer exists or for a new event |
| `GET /events/bazaar[?offer=id]`, `POST` | view; content | permanent Bazaar of the next startup, by token (image, replaced, added, removed; the server's reason for a record set aside); form for an offer; remove, revert to the image; beyond 8 offers, those of a token are in a collapsible section (`?token=` opens its own, `?expand=1` all of them; the one of the open offer or of the one just written stays open) |
| `GET /events/player?q=`, `GET /events/players/{id}` | view | a player's tokens and the record of their purchases, read-only |
| `GET /login-calendar`, `POST` | view; content | days and rewards of the calendar as a grid with the picture of each gift and the players at each day; the open day (`?day=`, or the first one to fix) in a composer (add a gift by kind, quantity, remove); add a day or a week like the last one, remove the last day; what a player who logs in every day receives in total; the cycle (X26); files folded. `?expand=1`, or "Every day in a list" which keeps the draft: every day with all its fields |
| `GET /login-calendar/campaign`, `POST` | view; content | object of `login_campaign_mst` (start in server time, duration, banner) and icon of each day |
| `GET /login-calendar/player?q=`, `GET /login-calendar/players/{id}`, `POST` | view; `players.write` | a player's cell |

The pages work without script (POST then redirect). With the script, the entity pickers search missions, units, items and players (`/search/…`).

A viewer opens every page of the two sections with its fields locked; only the exchange of two weeks needs the right to write. Without the event files, each page says which one is missing ([gates.md](gates.md#without-the-game-data)).

## The event of a week

`diag.EventFolder` answers the checklist, for the page and for the MCP tool `event_folder` ([diagnostics.md](diagnostics.md)). Four points make the event ready: it is planned, its missions can be played that week, its token has a picture, the token buys something. Two are optional: a gift and an announcement that week. A missing point links to the page that fixes it, only for who may write.

**Swap two weeks** exchanges two events in the pool (`diag.EventSwap`), so they also trade places in the following rounds; the page says so, and warns when this week's event changes. Two weeks to come (or this one) with different events are needed. The rotation written in the meantime refuses the write (409) with the sentence brought up to date.

## Event rotation

- **The order of the pool is the calendar**: game week `s` (Monday at midnight, server time) features `bassin[(s − première semaine) mod n]`. Only the event of the week pays its token and opens its Bazaar; the event of the past week keeps the grace period.
- **Changing the size of the pool shifts the coming weeks** (the modulo changes). The table of weeks shows it before writing, and the validation preview lists the weeks that change over 8 weeks.
- **"Keep this week"** realigns the first week so that the event that the written rotation features this week stays there. The "Keep this week's event" box is checked by default when an event is created.
- The rotation draft carries only the order and the settings. A file changed in the meantime discards the draft (409, the page shows the current content).
- **Dungeons**: during its week, the featured event's dungeons ignore the windows and rotations of `rules.json` set on them or on their area; a window on one of its quests still applies (extension X35, [../intended-deviations.md](../intended-deviations.md)). Otherwise the rotation neither opens nor closes any dungeon: use a window in `rules.json` (batch W6).

### Checks on an event

Stated in plain language under the field, before the dry-run validation, which remains the judge:

| Rule | Loader |
|---|---|
| token from `event_token_mst`, held by a single event | `is not in event_token_mst`, `belongs to two events` |
| mission from `mission_mst`, amount of at least 1, mode `each`, `daily` or `run` | `needs a positive amount and mode…`, `is not in mission_mst` |
| **a mission pays only once** in the whole pool | `pays twice` |
| offer: id of 1 to 64 characters, free in the pool and in the permanent Bazaar | `Invalid event exchange offer`, "broken Bazaar" fallback |
| offer: price, limit and quantity of at least 1; reward type 4, 5, 6 or 7; target in the unit archive (6) or in `item_mst` (4, 5, 7) | `validReward` |
| Elgif (`extra_skill`) only on a unit, and known to `extra_passive_skill_mst` | checked by the loader for the permanent Bazaar only; the editor requires it everywhere |

An offer id left empty takes the image's form: `<jeton>-<type>-<cible>[-<compétence>]`.

## Bazaar

- An offer whose id exists replaces it; a new id adds it at the end.
- Removing an offer of the image records it in `delete`; removing an added offer takes it out of the file. "Revert to the image" takes out the record and the removal. An emptied file is deleted.
- With the token of a featured event, the offer is sold only during its week, and its limit restarts at each pass (record `event@<semaine>`).
- An offer's id is the key of the purchase record: changing it resets the players' limits to zero.

## Login calendar

- **Days**: continuous from 1 to n by construction (added at the end, the last one removed). Kinds: `gem`, `zel`, `karma`, `honor`, `unit`, `item`, `ticket`, `selector`, `token`. Quantity of at least 1; unit from `unit_mst`, item from `item_mst`, token from `event_token_mst`; the selector is validated by the server at validation. An empty name takes the target's name.
- **Cycle** (extension X26, [../intended-deviations.md](../intended-deviations.md#x26-login-calendar-that-starts-again-improvements-study-2026-12-12)): what follows the last day, chosen on the same page. "Stops at the last day" (the image's behaviour, written as an array of days), "Starts again after the last day" (`loop`), "Starts again every Monday" (`weekly`: a new game week pays day 1 again wherever the player stands; days beyond the 7th are never reached), "Starts again every month" (`monthly`: the same on the 1st; days beyond the 28th only in longer months). Any other cycle is written as `{"format": 1, "repeat": "<cycle>", "days": [...]}`. The preview names a change of cycle; "In service" shows the cycle served.
- **Window** (`login_campaign_mst`): `start_date` (entered in server time), `total_days` (the duration of the displayed window, not the number of cells), banner. At startup, the server moves the start forward by whole periods so that "CAMPAIGN ENDS IN" ends in the future. The window opens and closes nothing.
- **Icons** (`login_campaign_reward_mst`): one per day of the written calendar; an icon beyond the last day leaves the table. Banner and icons are content files (`content.Has`).
- These two tables go out in `Initialize`: the client sees them at its next launch, after the server restart.
- Shortening the calendar: a player whose cell is beyond the last day stays there, and nothing more is paid to them (the preview says so).

### A player's cell

`admincore.SetLoginCell` (file `internal/admincore/login_campaign.go`), audit action `players.login_calendar.update`:

- the cell goes from 0 to the number of days **in service**; out of bounds or unknown player: rejection, logged, nothing written;
- "paid at their next login" empties `last_day`; "from the next game day" sets it to today's game day (`gme.GiftToday`, rolls over at midnight, server time);
- **placing the cell pays nothing**: the game pays the next cell when the player logs in (`AdvanceLoginCampaign`). A skipped cell is made up for with a gift, in the player's record;
- one short transaction, the game's write lock taken first, audit row in the same transaction (before, after, reason).

The client reads its cell in `UserInfo` and at the 12-hour check: it sees it at its next launch.

### A player's purchases

`admincore.PlayerEvents`, read-only: the balances of `user_event_tokens` and the record `user_exchange_purchases`, spelled out.

| `shop` | Meaning |
|---|---|
| `event` | permanent Bazaar |
| `event@<semaine>` | Bazaar of a featured event, per pass |
| `event-claim` | `daily` (`<mission>@d<jour>`) or `run` (`<mission>@w<semaine>`) payout already taken |
| `guild` | guild exchange |

Tokens are changed in the player's record (batch W4, Items and inventories).

## Effects shown in the preview

Added by `internal/overlay/events.go` to those of batch W3 (rotation weeks), so also in the JSON editor and the overlay import:

- `event_rotation.json`: events added or removed, name, missions that pay and offers before → after;
- `event_exchange.json`: number of offers of the permanent Bazaar before → after;
- `login_campaign.json`: number of days before → after, and the warning for a shortened calendar.

## When the game sees it

| Change | Effect |
|---|---|
| rotation, Bazaar, calendar days | at the next server **restart**: "pending restart" banner, controlled restart of batch W3 or `docker compose restart bfserver`; no client table is involved |
| window, banner, icons | after restart, at the next launch of the game (`Initialize`) |
| a player's cell | immediately in the database; the client reads it at its next launch |

## Proposal: override of `daily_login.json` (plan § 9.2)

Today, `summon.LoadDailySpinArchive` reads `archive_root/daily_login.json` at startup, with no override. It warns in the log (rates that do not add up to 100%, non-continuous days) and never rejects.

**What the file carries** (image): 28,492 bytes, **32 groups of 6 cells**, i.e. 192 cells (95 units, 52 items, 37 Gems, 6 Karma, 2 tickets).
- Groups 1 to 29: the days of the wheel; 29 is terminal and repeats. Groups 30 and 31 are identical to 29.
- Group 32: the all-Gem wheel, spun on guaranteed-Gem days (7, 14, 21, 28).
- Each group adds up to 10,000 hundredths of a percent; the pull is weighted by `rate_x100`.
- **The client draws the wheel from its own table.** The server sends it only the id of the winning reward: `(groupe − 1) × 6 + case + 1`.

**Proposed form: whole file**, `server/archive/daily_login.json`, in the image's format, read by `forge.ReadFileOverlay` like `login_campaign.json`. A rejection keeps the image's wheel and is recorded in `forgeStatus.php`.
- The groups are positional (the reward id comes from the place): an override by records would allow gaps.
- The file is small, and can be reread in full in a diff.

**Loader checks** (each one rejects the whole file):

| # | Check | Reason |
|---|---|---|
| 1 | strict read: unknown key, missing key | a typo does not become a 0 |
| 2 | 32 groups, numbered 1 to 32 in order | the reward ids and the terminal day depend on it |
| 3 | 6 cells per group | `KDailySpinSpaces`, fixed by the client's image |
| 4 | each rate from 0 to 10,000, sum of 10,000 per group | otherwise the pull is skewed |
| 5 | kind `gem`, `karma`, `zel`, `ticket`, `item` or `unit`; quantity of at least 1 and under the display bound (Gems 9,999, Zel and Karma 99,999,999, tickets 99); item from `item_mst`, unit from `unit_mst` | what `AwardDailySpin` can pay |
| 6 | group 32: six `gem` cells; `guaranteed_gem_on_first_spin` only on groups 1 to 29 | the wheel shown on those days is the Gem one |

**Admin check, in addition** (blocking at the dry-run validation, not in the loader): only `rate_x100`, `available` and `guaranteed_gem_on_first_spin` may differ from the image. Changing the kind, the target or the quantity of a cell would pay something other than what the wheel shows; this lock is lifted when the client's table is republished (batch W15).

**Estimate.**

| Part | Size | Remark |
|---|---|---|
| loader and dry-run validator (`internal/gme/summon`) | about 100 lines | modifies a game package: numbered extension in `intended-deviations.md` |
| overlay registry and verdict (`internal/overlay`) | about 10 lines | one `archiveFiles` line, one `wholeVerdict` case |
| "same verdict as the loader" test | about 80 lines | on the image and six rejected files |
| "Daily wheel" page in the Login section | about 250 lines of Go, 120 of template, 150 of tests | table of 32 × 6 rates, sum per group alongside |
| checks | bfdiff 999/999 empty overlay, one Playwright scenario | the wheel has a random pull: no additional bfdiff scenario |

That is a short batch (half a day of work), low risk: without a file, the loader follows the same path as today.

## For the other batches

`internal/overlay/events.go`:
- `EventRotation`, `EventRotationChange`, `EventWeeks`; types `EventRotationFile`, `RotationEvent`, `EventPayout`, `EventOffer` (quantity 1 by default, as in the game);
- `Bazaar` (offers of the next startup and their state), `BazaarChange` (`BazaarEdit`: `Upsert`, `Remove`, `Revert`);
- `LoginCalendar`, `LoginCalendarChange`; `LoginWindow`, `LoginWindowChange`; `LoginIcons`, `LoginIconsChange`;
- `EventPaths`, `LoginPaths`.

`internal/catalog/events_names.go`: `Tokens`, `KnownToken`, `RewardTypes`, `OfferTarget` (target of an offer, payable or not), `LoginKinds`, `LoginPrizeTarget`.

`internal/admincore/login_campaign.go`: `PlayerLoginCell`, `SetLoginCell`, `PlayerEvents`.

## On a phone

At 375 px, the Bazaar is 2,734 px (16,400 before), the login calendar 1,807 px (20,900 before), the event editor 2,272 px (8,600 before):
- the Bazaar offers are in one collapsible section per token, the calendar is a grid with one day open (one section per week in the list), the editor's two tables and its two add forms in one each;
- these are `<details>`: they open without script, and their fields are sent with the form even when closed;
- the server itself opens the section of an error, of the open offer, of the day or row just touched; a short list (8 rows, one week) stays open;
- fully expanded, the pages get back their former length (16,512, 21,017 and 8,600 px), without horizontal scrolling.

At 768 and 1280 px, the same pages get shorter too: Bazaar 2,202 and 1,865 px, calendar 1,327 and 1,307 px, editor 1,558 and 1,458 px. axe-core with no violation, 375 px included.

## Tests

- `internal/overlay`: `TestEventFormsLikeBoot` (oracle data, real startup: forms taken as they are, conflict, **broken Bazaar** blocked in the dry run then dropped at startup in the same words, duplicate offer dropped on its own, calendar one day longer, calendar with a gap blocked); `TestEventChanges` (Bazaar merge, campaign item, icons).
- `internal/gme/events` (batch W3, unchanged): `TestValidateEventFilesLikeBoot`, `TestValidateLoginCampaignLikeBoot`.
- `internal/admincore`: `TestSetLoginCell` (bounds, rejection without writing, cell held or paid by `AdvanceLoginCampaign`, log, tokens and purchases).
- `internal/webadmin/events`: pages (no inline style or script), rotation (draft, weeks that change, writing, realignment, conflict, back to the image), event (creation, form rejection, edit, editor opened on a changed file: conflict reported, nothing written), Bazaar (offer, removal, revert, rejection), calendar (grid, composer, day to fix opened, week added, list without losing the draft, add form in error), window and icons, a player's cell, read-only reader.
- Browser: `BF_E2E_SCRIPT=docker/e2e/w8.py scripts/web-e2e.sh bf-w8_default` (fresh stack, `BF_WEB_RESTART=true`): real test on the rotation (one event removed, the week's one kept, controlled restart, `eventRotation.php` reloaded), Bazaar (a token's collapsible section opened with one click), calendar (added day opened in the composer); pages at 375, 768 and 1280 px without horizontal scrolling, open collapsible sections included, heights recorded in the report (Bazaar, calendar and editor under 4,000 px at 375 px); axe-core, also at 375 px on these three pages; screenshots and report `data/web/screens/w8-*`.
