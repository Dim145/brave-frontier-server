# Gifts and campaigns (batch W10)

The "Gifts and campaigns" module of the web admin ([../web.md](../web.md)): gift campaigns to all players or to a selection, right away or at a given time, their templates, and the server settings (`tuning.json`, `capture.json`, `starter.json`, `boss_drops.json`). A gift to a single player stays on that player's page ([players.md](players.md)).

- **Campaigns**: `internal/admincore` (`campaigns.go`, `scheduler.go`), in the database. Each write is a short transaction that takes the game's write lock and writes its audit line.
- **Settings**: `internal/overlay/tuning.go`, through the overlay ([overlay.md](overlay.md)): dry-run validation by the server's readers, differences, atomic write, version, audit.
- **Pages**: `internal/webadmin/gifts`, registered by `cmd/bfserver/web_gifts.go`.

**Empty overlay = identical to the C++.** With no campaign and no settings file, the game responds as before: the module writes only to its two tables and to the overlay.

## Pages

| Route | Permission | Role |
|---|---|---|
| `GET /gifts` | view | campaigns (state chip, gifts, audience, players served, date; a draft has its "Resume" button), models |
| `GET /gifts/new[?template=<model or campaign id>]`, `POST` | `content.write` | journey, step 1 "What": gifts, message, name. "Continue" creates the draft |
| `GET /gifts/campaigns/{id}/edit`, `POST` | `content.write` | step 1 of an existing draft |
| `GET /gifts/campaigns/{id}/who`, `POST` | `content.write` | step 2 "Who" |
| `GET /gifts/campaigns/{id}/when`, `POST` | `content.write` | step 3 "When" |
| `GET /gifts/campaigns/{id}/check` | `content.write` | step 4 "Check": the sentence, the totals, the findings, the test |
| `POST /gifts/campaigns/{id}/test` | `content.write` | puts the gifts in the box of one player, marked as a test in the log |
| `POST /gifts/campaigns/{id}/keep` | `content.write` | keeps a copy as a model |
| `GET /gifts/campaigns/{id}/next` | view | "And now?": announcement text, notification, calendar, the same again |
| `GET /gifts/campaigns/{id}/resume` | `content.write` | sends to the first step still to fill in |
| `GET /gifts/campaigns/{id}` | view | page: a verdict in one line, what became of the gifts, gifts, target, dates, players it would reach |
| `POST /gifts/campaigns/{id}/{launch,schedule,draft,resume}` | `content.write`; **sensitive mode** for a start (`launch`, `schedule`, `resume`) to all players or to filters | actions |
| `POST /gifts/campaigns/{id}/cancel` | `content.write`, **sensitive mode** | cancellation, confirmed by a dialog |
| `GET /gifts/settings`, `/gifts/capture`, `/gifts/starter`, `/gifts/comeback`, `/gifts/boss`, `POST` | view; `content.write` | settings editors: "Check without saving", "Save", "Back to the server's values", and the undo of the last write from the receipt; `/gifts/comeback`: the comeback gift (extension X29) |

The pages work without scripts. During a send or a withdrawal, the page reloads every 3 seconds (`Refresh` header).

## Giving a gift: the journey

Four steps, each a real page with its own form (`journey.go`, `words.go`). The state between them is the draft in the database, so a journey left halfway is resumed later, on another device or by another admin. **Nothing goes out before the button of the last step.**

- **What**: a model, or gifts added one by one, each with its picture and its total for the audience.
- **Who**: everyone, active this week, new, away for 30 days, one player, a list, or criteria. Each ready-made choice shows its number of players now. A player in Sandbox mode is refused unless the box is ticked.
- **When**: right away, once, or a series (every day, week or month, with or without a number of sendings). Hours are those of the server; `journey.js` adds the hour of the browser. The next dates are listed.
- **Check**: the sentence to read back, the totals, the moment the players see it, and the findings of the review shared with the MCP server ([diagnostics.md](diagnostics.md)): nobody targeted, date passed, unknown ids, an amount far above the usual one. An urgent finding removes the button; the others can be marked "It is intended".

The sentence is written by the server, in the language of the admin, from what is stored. The button of the last step sends a fingerprint of the draft (`seen`): if the draft changed since the page was shown, nothing goes out, the answer is a 409 with the new sentence. A caller without `seen` is served as before. A start that sends no fingerprint is answered the same way: the page read again, nothing sent.

`journey.js` (its own route, loaded by these pages only) adds the quantity buttons, the refresh of the sentence while typing (`op=read`, which writes nothing) and the browser's hour. A rejected input stays in the form with its reason.

**Test**: `SendCampaignTest` puts the gifts of a draft or a scheduled campaign in the box of one player, at once. The campaign does not change: no delivery row, and that player still gets the real gift.

**Models**: the five built-in ones (below), and the campaigns kept with "Keep as a model": a draft with the `model` mark in its target. A model cannot be launched or scheduled (`ErrCampaignModel`); a gift started from it is a copy. Removing a model cancels its draft.

### Opening the journey filled in

Another page opens the first step with the gift already in it. Nothing is written on a GET, and what is typed badly is left out:

```
/gifts/new?kind=<type>&id=<id>&count=<n>      one gift; count: 1 by default
          &title=&message=                    title of the campaign, text in the Presents box
          &title_fr=&message_fr=              the same in French, optional
          &player=<player id>                 the audience of the next step: this player
          &model=<model>                      a built-in model, or the number of a kept one
```

`kind` takes the type names of `admincore.GiftKinds` (`gems`, `zel`, `item`, `unit`, `summon_ticket_v2`…) and the short names `ticket`, `selector`, `token`, `key`, `weapon`. `ticket=<id>` is the same as `id=<id>`, `text` as `message`, `text_fr` as `message_fr`, `template` as `model`. A title or a message given without its French clears that of the model.

"And now?" hands over in the same way: to `/news/announce` with a title, a text naming the gifts, the date of the sending and the gift category, and to `/notifications` with the same words (to the one player when there is only one).

## Campaigns

### Gifts and target

- **Gifts**: at most 12 per player, validated like the gift to one player (`checkGift`: type known to `PresentReceipt`, bounds per type, unit from the archive, item from `item_mst`). Units, items and players have a picker (`data-pick`); the item, material or sphere type follows `item_type`.
- **Text**: the line shown in the Presents box (200 characters; empty: "Gift from the server administrator").
- **French version**, optional: see [below](#french-version).
- **Target** (`target_json`): "all", or a selection whose filters combine:

| Filter | Meaning |
|---|---|
| list | player ids or Friend IDs (spaces allowed), at most 5,000; the preview flags those that match nobody |
| minimum, maximum level | bounds inclusive |
| active in the last N days | a recorded login or a game request seen within the N days **before the start** |
| away for N days (`inactive_days`) | no login and no game request seen within the N days before the start |
| new for N days (`new_days`) | device account created within the N days before the start |
| registered after, before | creation of the device account (`gumi_live_users.created_at`); an account older than this column (date 0) counts as "registered before" |
| with username | the player has a username account |
| Sandbox mode | **excluded by default**, for "all" as for a selection; a checkbox brings it back |

- **Marks** in `target_json`, which are not filters: `undecided` (the audience has not been chosen yet: such a draft cannot go out) and `model`.
- **Preview**: the number of players targeted now, the first ten, the unknown ids. A campaign that targets nobody cannot be launched by hand.

### States

| State | Meaning | Possible next steps |
|---|---|---|
| draft (`draft`) | editable in the journey, nothing has gone out | send, schedule (future time), cancel |
| scheduled (`scheduled`) | the scheduler launches it at `scheduled_at` | send now, back to draft, cancel |
| running (`running`) | batches are going out | cancel |
| done (`done`) | all targeted players are served | cancel (withdrawal of unclaimed gifts) |
| failed (`failed`) | an error stopped the sending; what went out stays | resume, cancel |
| cancelled (`cancelled`) | stopped; unclaimed gifts withdrawn | — |

### Sensitive mode

Batch W14 ([security.md](security.md)). The password (and the code, for a two-factor authentication account) is asked again if it has not been entered in the last 10 minutes:
- to **cancel** a campaign, always: cancellation withdraws gifts already distributed;
- to **start** (send, schedule, resume) a campaign that targets all players or filters (level, activity, registration…): it is a mass send.

A campaign limited to named players (list of ids or Friend IDs) starts without re-entry, like the gift made from a player's page. After the re-entry, you return to the last step (or to the campaign page): the action is replayed with one click. The module asks for it through `Mux.Sensitive` (cancellation) and through `Mux.Reauth` (start, depending on the target). The target is judged by the service (`LaunchCampaign`, `ScheduleCampaign`, `RetryCampaign`: `ErrNeedsReauth`), on the campaign reloaded within the start transaction: a draft switched to "all" between the display and the start does not go out without re-entry, and a target changed since the player count in the log is a conflict (batch 128, review 5-03).

### Sending in batches, resume, cancellation

- **Batches of 200 players** (`CampaignBatch`), one batch per transaction: game write lock, gifts through `gme.AddUserPresent`, one `admin_gift_deliveries` row per player (its gift ids, in order), `delivered` counter, audit line. The targets are read outside the transaction; between two batches, the connection is released and the sending waits 10 ms: a game request never waits more than one batch. The remaining players are read once per pass of the sending, then served batch after batch; they are read again when the queue is empty (to confirm the end) or when a batch served nobody. Reading all players and all deliveries again before each batch cost P/200 reads of P rows (review 4-05).
- **No duplicates**: a player is served only if they have no delivery row, a check repeated under the lock; the primary key `(campaign_id, user_id)` guarantees it as a last resort.
- **Resume**: a shutdown in the middle of a batch rolls back that whole batch; the campaign stays "running" and the scheduler resumes it at startup (`gifts.campaign.resume`). An error moves the campaign to "failed", with a message without technical detail; "Resume sending" continues.
- **Targets frozen at the start**: they are recomputed at each batch, relative to the start time; a player created after the start is not served (that is the role of the starter pack).
- **Cancellation**: the sending stops at the next batch, then the gifts **still unclaimed** are withdrawn, 200 deliveries per transaction (`DELETE … AND is_receipt = 0` on the kept ids). A claimed gift is paid out: it stays. The delivery rows are kept. An interrupted withdrawal resumes at startup; withdrawing twice withdraws nothing more.
- **Summary** on the page: players served, gifts created, claimed, still in the boxes, withdrawn.

### Scheduler

`admincore.Scheduler` runs in the game server process, started with the web admin (`BF_WEB_ADMIN_LISTEN`), stopped with the server. At its startup, then every 30 seconds or as soon as an admin action wakes it up, it reads the campaigns waiting for it:

- scheduled ones whose time has come: launched on behalf of the server (actor `system`); a gift that has become invalid moves the campaign to "failed", with the reason;
- running ones: served to the end;
- cancelled ones whose withdrawal is not finished.

With no campaign in one of these states, a pass is a read that returns nothing: nothing is written. With the web admin disabled, it does not run: a scheduled campaign waits for the next startup with the admin.

### Recurring campaigns (extension X28)

The step "When", choice "As a series": every day, every week or every month ([../intended-deviations.md](../intended-deviations.md#x28-recurring-gift-campaigns-improvements-study-2026-12-12-daily-end-of-a-series-filters-and-test-2026-12-22)). A recurring campaign needs a start time; a monthly one starts on day 1 to 28, a day every month has.

- **End of a series**: a number of sendings, stored as the last day in the repetition (`weekly until 2027-01-12`, that day included, in the time zone of the server). The last occurrence schedules nothing.
- When an occurrence is done, the same transaction writes the next one: a new campaign, a copy (title, text, their French, gifts, target, repetition, author) in the "scheduled" state, at the same time a day, 7 days or a month later. Each occurrence has its own deliveries: a player is served once per occurrence. The audit line `gifts.campaign.finish` names it (`next`, `next_at`).
- A server stopped past one or more dates: the occurrence due goes out at the startup, once, and the next one is the first date to come; the dates missed are not caught up.
- The series stops with its scheduled occurrence: "Back to draft" or cancellation. An occurrence that fails stops it too until it is resumed; once served, it schedules the next one.
- The start of a series to all players or to filters asks for the password once, at the first scheduling (sensitive mode); the next occurrences are started by the server, as a scheduled campaign.
- The list and the page of a campaign show the repetition ("every week"). A content export carries a draft or a scheduled occurrence with its repetition; it leaves out the past occurrences of a series (its next occurrence is carried).
- MCP: `campaign_save` takes `repeat` (`daily`, `weekly`, `monthly`, each with an optional ` until YYYY-MM-DD`), and the targets `inactive_days` and `new_days`.

### French version

The title (80 characters) and the text (200) each have an optional French version (`title_fr`, `description_fr`, migration `25122026_FrenchTexts`). The language is chosen player by player, when the gift is delivered: the one the server keeps for them ([X14](../intended-deviations.md#x14-player-language-in-game-pages-in-their-language-multilingual-batch-b4-2026-11-13)). English is for everyone else, and for a campaign without French.

- **Text**: the French text goes to the Presents box of a player whose game is in French. The words stay as they were delivered: a player who changes the language of the game later keeps the line already in the box.
- **Title**: players see it only in the push notification, whose other words ("You have received a gift…") exist in both languages. The two are therefore independent: a French text without a French title gives a French box and a notification that keeps the English title.
- The occurrences of a series, a campaign started again from another ("The same again"), a kept model and a content export carry the French. The five built-in models have both versions.
- The check says when targeted players play in French and what they would read in English (`campaign.french_missing`, `campaign.french_partial`): a remark, which never holds the sending back.
- MCP: `campaign_save` takes `title_fr` and `description_fr`. On an existing draft, a field left out keeps its French, an empty text removes it.

### Audit

Target `campaign` and its id. By the account: `gifts.campaign.create`, `.update`, `.schedule`, `.unschedule` (back to draft), `.start`, `.resume`, `.cancel`, `.test` (the player and the gifts of a test). By the server (`system`): `.start` (scheduled campaign), `.deliver` (one per transaction: players, gifts, remaining), `.finish`, `.fail`, `.resume` (after a restart), `.withdraw`. A rejection (validation, state, no player) is recorded with `refused`.

### Templates

Five templates ("models" on the pages) pre-fill the journey; nothing goes out without its last step. Their ids also serve `campaign_from_template` (MCP).

| Template | Gifts | Text (English; the French is written too) | Target |
|---|---|---|---|
| `christmas` | 5 gems, 2 summon tickets, 100,000 zel | "Merry Christmas to all summoners!" | all |
| `outage` | 3 gems, 50,000 zel, 10,000 karma | "Sorry for the downtime! Thank you for your patience." | active in the last 30 days |
| `welcome` | 5 gems, 1 summon ticket, 50,000 zel | "Welcome, Summoner! A little something to get you started." | registered in the last 7 days |
| `weekend` | 1 gem, 50,000 zel, 50,000 karma | "Have a great weekend, Summoners!" | active in the last 7 days |
| `event` | 1 gem, 1 summon ticket, 100,000 zel | "Happy event! A gift from the team, enjoy." | all |

## Settings

Each form bounds its input and explains it; the verdict is the server's (`forge.ValidateTuning`, `ValidateCapture`, `ValidateStarter`, `archive.ValidateBossDropsOverlay`). A file that the form cannot read points to the overlay's expert mode. "Back to the server's values" deletes the file (a version is kept).

After a write the page shows a receipt with **Undo** (`op=undo`, `base`: the version shown): `overlay.Service.UndoChange` writes the previous version of the file back, or deletes it when the write was the first one. It needs the right to write the setting, nothing more; if somebody wrote the file since, it is refused as a conflict. An undo is an ordinary write: a version and an audit line. Each page names what it changes in words and says when players see it (the effect scale); files, keys and "hot-reloaded" or "read at startup" are folded under "Technical details". A viewer sees the same fields, read-only.

| Page | File | Applied | Content and bounds |
|---|---|---|---|
| Settings | `server/tuning.json` | live | SP chance on fusion and bonus per star (0 to 100), evolution by duplicate (allowed or not, zel and karma as % of the recipe), capture floor (integer from 0 to 100), boss captures by evolution line rarity 1 to 8 and value of a copy (integers from 0 to 100; empty: `boss_drops.json`). An empty field keeps the server default; an unknown key in the file is kept; with no value at all, the file is deleted |
| Capture | `server/capture.json` | live | rules per unit, or per unit in a mission: capture allowed or forbidden, integer rate from 0 to 100, and, with a mission, "Guaranteed until the first clear" (`first_clear`, extension [X39](../intended-deviations.md#x39-a-capture-guaranteed-until-the-first-clear-first_clear-in-servercapturejson-2026-12-25)): certain as long as the player has not won the mission, then the rest of the rule (rate 0: captured only once); one rule per pair; with no rule, the file is deleted |
| Starter pack | `server/starter.json` | live (at the next tutorial end) | gems (9,999), zel and karma (99,999,999), **at most 10 item rows** (1 to 999, each item only once), **at most 10 units**; a pack that gives nothing is rejected |
| Comeback gift | `server/comeback_gift.json` (extension X29) | live (at the next login) | on or off, absence from 2 to 365 days (14 by default), gift text (200 characters), **1 to 12 gifts** checked as a gift to a player (type, id the game knows, count within the type's bounds). See below |
| Boss | `server/archive/boss_drops.json` | at startup | chance by evolution line rarity 1 to 8 and value of a copy (integers from 0 to 100), note; the file replaces the one in the image; "pending restart" until the server has restarted |

### Comeback gift (extension X29)

A player who logs in again after an absence finds the gifts of `server/comeback_gift.json` in their Presents box ([../intended-deviations.md](../intended-deviations.md#x29-comeback-gift-after-an-absence-improvements-study-2026-12-12)). The server gives them at the first login of a day (the login that counts the day for the login trophies) whose day comes at least "Absence" days after the player's last login day: with 7, a player of Monday who comes back the next Monday. Once per return: the next logins of that day give nothing, and two logins at the same moment give the gift once. A new player, whose first login has never been counted, gets nothing: that is the role of the starter pack.

The file is read again when it changes, at the next login, without a restart. "Off" keeps the file and gives nothing; "Back to the server's values" deletes it.

## `general_event_mst`: actual effect

Study by reading the server code only (plan § 9.2), without a test on the emulator. The table (6 rows in the image: types 3, 10, 15, 3000, 3001, 4000) is loaded at startup (`internal/cache/setup.go`) and sent as is to the client in `UserInfo`; it has no date and is overridden by `server/mst/general_event_mst.json`. The server reads it in only one place: `events.SellAchievePointRate` (`internal/gme/events/achievements.go`), where a row of **type 19** multiplies the merit points of a sale; the image has none, the factor is 1. Type 3 ("Great Success Rate Up!, Super Success Rate Up!") is only a text for the client: fusion draws its great and super success chances from hard-coded values (10 % and 2 %, doubled when all materials have the base's element, `unit_mix.go`) and its multipliers from `DefineMst`, without reading the table. Types 10 and 15 (Arena and Colosseum campaigns) come from the client with its squad (`bonus_type`, `bonus_param`), are kept with the battle and sent back in the result, without entering any gain. Types 3000 and 3001 (Rift and Spire banners) and 4000 (music) are read by no server code. **There is no global EXP or loot multiplier**: the EXP of `MissionEnd` is the mission's, increased only by the player's bonuses (leader and helper skills, SP, Elgif, booster item of the bonus bar); the loot comes from the archive, then from the capture floor and rules. An "EXP ×2 weekend" would be an extension (a `tuning.json` key read by `MissionEnd`), to be recorded in the intended deviations.

## Limits

- No column says that a withdrawal is in progress: the `withdrawing` mark is carried by the `error` column of a cancelled campaign, and cleared at the end of the withdrawal.
- "Registered before or after" relies on the date of the device account: a transferred player carries the date of their new device.
- The targets are filtered in Go, like the player list: one read of all players per batch.
- Finished campaigns are not purged (the plan provides for one year); campaigns are not in the overlay export. `bfserver export-content` carries them over to another database, as drafts and without a player list ([../operations.md](../operations.md) § 8).
- The effect of the `general_event_mst` types on the client side (banners, texts) remains to be checked on the emulator.

## Checks

- `BF_GO_COPY=1 scripts/go.sh test ./cmd/... ./internal/...`, `vet`, `gofmt`.
  - `internal/admincore/campaigns_test.go`: input and bounds, targets (each filter, Sandbox, unknown ones), lifecycle and audit, **1,000 players** (five batches of 200 while a "game" writes continuously), **restart in the middle of a batch** (whole batch rolled back, resumed by a new scheduler, each player served once, player created after the start not served), error in the middle of a batch and resume, **cancellation** (450 players, 203 claimed gifts kept, 697 withdrawn, gift from another origin untouched, cancellation during sending), scheduler (nothing without a campaign, on-time start on behalf of the server, wake-up, invalid scheduled campaign).
  - `internal/webadmin/gifts`: `journey_test.go` (each step, nothing sent before the last one, input kept on a rejection, permission, sentences in both languages, findings, test, model, resume, draft changed since it was read), cancellation, scheduling, roles, reload; the four editors (bounds, write read back by the server loader, identical, unknown key kept, conflict, defaults, expert mode, overlay disabled).
  - `internal/overlay/tuning_test.go`: the four written files are read by the server loaders.
  - Recurring campaigns (X28): `TestNextOccurrence`, `TestCheckCampaignRepeat`, `TestCampaignRepeatSeries` (`internal/admincore`: next date, server off for weeks, checks, a weekly series served one occurrence after another, stopped by "Back to draft"); `TestCampaignRepeatEnd` (the last day of a series); `TestCampaignSeries` (`internal/webadmin/gifts`).
  - Comeback gift (X29): `TestParseComebackGift`, `TestComebackGiftReload` (`internal/forge`); `TestComebackGiftAtLogin` (`internal/gme`: no file, absence too short, the gift, the same day again, two logins at once, disabled; login streak unchanged); `TestComebackGiftKinds` (`internal/admincore`: the gift types of the reader are those of the admin); `TestComebackGiftChange` (`internal/overlay`); `TestComebackEditor` (`internal/webadmin/gifts`).
- Measurement (one run, SQLite): 1,000 players and 2,000 gifts in 5 batches, 97 ms in total; longest batch 6 ms; 39 game requests served during the sending, longest wait 6 ms. PostgreSQL: 757 ms, longest batch 107 ms, longest wait 139 ms.
- PostgreSQL: `-tags bfpgtest` on `internal/admincore`, `internal/webadmin/gifts`, `internal/overlay`; `TestPostgresInventory` (1,201 queries).
- Browser: fresh stack, three test players in the database, then `docker/e2e/w10.py`:
  ```bash
  BF_TAG=w10 BF_WEB_ADMIN_PORT=9110 BF_WEB_ADMIN_PASSWORD='…' docker compose -p bf-w10 \
      -f docker/dev/compose.yaml -f docker/dev/compose.web.yaml up -d --build bfserver
  docker run --rm -i -v bf-w10_bfdb:/db alpine:3.23 sh -c 'apk add --no-cache sqlite >/dev/null && sqlite3 /db/gme.sqlite' <<'SQL'
  INSERT INTO gumi_live_users (id, last_login_at, created_at) VALUES ('GW10A', 0, 1700000000), ('GW10B', 0, 1700000000), ('GW10C', 0, 1700000000);
  INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ('T10A', 'GW10A', '', 'EssaiA', 12), ('T10B', 'GW10B', '', 'EssaiB', 40), ('T10C', 'GW10C', '', 'EssaiC', 5);
  SQL
  BF_E2E_ADMIN_PASSWORD='…' BF_E2E_PREFIX=w10- BF_E2E_SCRIPT=docker/e2e/w10.py scripts/web-e2e.sh bf-w10_default
  ```
  Real test: the four steps from a model, sending to two listed players, gift seen in a player's box, cancellation (unclaimed gifts withdrawn), scheduled campaign launched by the server at its time, settings written; screenshots `data/web/screens/w10-*` at 375, 768 and 1280 px; axe-core with no violation.
- bfdiff with switches off: no game packet is changed by this batch.
