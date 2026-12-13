# Gifts and bonuses (batch W10)

The "Gifts and bonuses" module of the web admin ([../web.md](../web.md)): gift campaigns to all players or to a selection, right away or at a given time, their templates, and the server settings (`tuning.json`, `capture.json`, `starter.json`, `boss_drops.json`). A gift to a single player stays on that player's page ([players.md](players.md)).

- **Campaigns**: `internal/admincore` (`campaigns.go`, `scheduler.go`), in the database. Each write is a short transaction that takes the game's write lock and writes its audit line.
- **Settings**: `internal/overlay/tuning.go`, through the overlay ([overlay.md](overlay.md)): dry-run validation by the server's readers, differences, atomic write, version, audit.
- **Pages**: `internal/webadmin/gifts`, registered by `cmd/bfserver/web_gifts.go`.

**Empty overlay = identical to the C++.** With no campaign and no settings file, the game responds as before: the module writes only to its two tables and to the overlay.

## Pages

| Route | Permission | Role |
|---|---|---|
| `GET /gifts` | view | campaigns (state, gifts, target, players served), templates |
| `GET /gifts/new[?template=outage\|event]`, `POST` | `content.write` | draft: title, gift text, gifts, target, start time, repetition (extension X28); "Count the players" shows the preview without writing anything |
| `GET /gifts/campaigns/{id}` | view | page: gifts, target, dates, preview of the targeted players (draft, scheduled), progress and summary (launched) |
| `GET /gifts/campaigns/{id}/edit`, `POST` | `content.write` | edit a draft |
| `POST /gifts/campaigns/{id}/{launch,schedule,draft,resume}` | `content.write`; **sensitive mode** for a start (`lancer`, `programmer`, `reprendre`) to all players or to filters | actions; sending confirmed by a dialog |
| `POST /gifts/campaigns/{id}/cancel` | `content.write`, **sensitive mode** | cancellation, confirmed by a dialog |
| `GET /gifts/settings`, `/gifts/capture`, `/gifts/starter`, `/gifts/comeback`, `/gifts/boss`, `POST` | view; `content.write` | settings editors: "Validate as a dry run", "Write", "Reset to defaults"; `/gifts/comeback`: the comeback gift (extension X29) |

The pages work without scripts. During a send or a withdrawal, the page reloads every 3 seconds (`Refresh` header). On a phone, the optional parts of the form are collapsed (`<details>`): units, items, other gifts, filters, player list, empty settings rows.

## Campaigns

### Gifts and target

- **Gifts**: at most 12 per player, validated like the gift to one player (`checkGift`: type known to `PresentReceipt`, bounds per type, unit from the archive, item from `item_mst`). The form offers the six currencies and counters, two units and two items (`data-picker` selectors; the item, material or sphere type follows `item_type`), and two other gifts with an id (key, medal, v2 ticket, token, selector ticket, weapon).
- **Text**: the line shown in the Presents box (200 characters; empty: "Gift from the server administrator").
- **Target** (`target_json`): "all", or a selection whose filters combine:

| Filter | Meaning |
|---|---|
| list | player ids or Friend IDs (spaces allowed), at most 5,000; the preview flags those that match nobody |
| minimum, maximum level | bounds inclusive |
| active in the last N days | a recorded login or a game request seen within the N days **before the start** |
| registered after, before | creation of the device account (`gumi_live_users.created_at`); an account older than this column (date 0) counts as "registered before" |
| with username | the player has a username account |
| Sandbox mode | **excluded by default**, for "all" as for a selection; a checkbox brings it back |

- **Preview**: the number of players targeted now, the first ten, the unknown ids. A campaign that targets nobody cannot be launched by hand.

### States

| State | Meaning | Possible next steps |
|---|---|---|
| draft (`draft`) | editable, nothing has gone out | send, schedule (future time), cancel |
| scheduled (`scheduled`) | the scheduler launches it at `scheduled_at` | send now, back to draft, cancel |
| running (`running`) | batches are going out | cancel |
| done (`done`) | all targeted players are served | cancel (withdrawal of unclaimed gifts) |
| failed (`failed`) | an error stopped the sending; what went out stays | resume, cancel |
| cancelled (`cancelled`) | stopped; unclaimed gifts withdrawn | — |

### Sensitive mode

Batch W14 ([security.md](security.md)). The password (and the code, for a two-factor authentication account) is asked again if it has not been entered in the last 10 minutes:
- to **cancel** a campaign, always: cancellation withdraws gifts already distributed;
- to **start** (send, schedule, resume) a campaign that targets all players or filters (level, activity, registration…): it is a mass send.

A campaign limited to named players (list of ids or Friend IDs) starts without re-entry, like the gift made from a player's page. After the re-entry, you return to the campaign page: the action is replayed with one click. The module asks for it through `Mux.Sensitive` (cancellation) and through `Mux.Reauth` (start, depending on the target). The target is judged by the service (`LaunchCampaign`, `ScheduleCampaign`, `RetryCampaign`: `ErrNeedsReauth`), on the campaign reloaded within the start transaction: a draft switched to "all" between the display and the start does not go out without re-entry, and a target changed since the player count in the log is a conflict (batch 128, review 5-03).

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

The "Repeat" field of the draft: once (the default), every week or every month ([../intended-deviations.md](../intended-deviations.md#x28-recurring-gift-campaigns-improvements-study-2026-12-12)). A recurring campaign needs a start time; a monthly one starts on day 1 to 28, a day every month has.

- When an occurrence is done, the same transaction writes the next one: a new campaign, a copy (title, text, gifts, target, repetition, author) in the "scheduled" state, at the same time 7 days or a month later. Each occurrence has its own deliveries: a player is served once per occurrence. The audit line `gifts.campaign.finish` names it (`next`, `next_at`).
- A server stopped past one or more dates: the occurrence due goes out at the startup, once, and the next one is the first date to come; the dates missed are not caught up.
- The series stops with its scheduled occurrence: "Back to draft" or cancellation. An occurrence that fails stops it too until it is resumed; once served, it schedules the next one.
- The start of a series to all players or to filters asks for the password once, at the first scheduling (sensitive mode); the next occurrences are started by the server, as a scheduled campaign.
- The list and the page of a campaign show the repetition ("every week"). A content export carries a draft or a scheduled occurrence with its repetition; it leaves out the past occurrences of a series (its next occurrence is carried).
- MCP: `campaign_save` takes `repeat` (`weekly`, `monthly`).

### Audit

Target `campaign` and its id. By the account: `gifts.campaign.create`, `.update`, `.schedule`, `.unschedule` (back to draft), `.start`, `.resume`, `.cancel`. By the server (`system`): `.start` (scheduled campaign), `.deliver` (one per transaction: players, gifts, remaining), `.finish`, `.fail`, `.resume` (after a restart), `.withdraw`. A rejection (validation, state, no player) is recorded with `refused`.

### Templates

Two templates pre-fill the form; nothing goes out without going through the draft and its preview.

| Template | Gifts | Text | Target |
|---|---|---|---|
| Downtime compensation | 3 gems, 50,000 zel, 10,000 karma | "Sorry for the downtime! Thank you for your patience." | active in the last 30 days |
| Event gift | 1 gem, 1 summon ticket, 100,000 zel | "Happy event! A gift from the team, enjoy." | all |

## Settings

Each form bounds its input and explains it; the verdict is the server's (`forge.ValidateTuning`, `ValidateCapture`, `ValidateStarter`, `archive.ValidateBossDropsOverlay`). A file that the form cannot read points to the overlay's expert mode. "Reset to defaults" deletes the file (a version is kept).

| Page | File | Applied | Content and bounds |
|---|---|---|---|
| Settings | `server/tuning.json` | live | SP chance on fusion and bonus per star (0 to 100), evolution by duplicate (allowed or not, zel and karma as % of the recipe), capture floor (integer from 0 to 100), boss captures by evolution line rarity 1 to 8 and value of a copy (integers from 0 to 100; empty: `boss_drops.json`). An empty field keeps the server default; an unknown key in the file is kept; with no value at all, the file is deleted |
| Capture | `server/capture.json` | live | rules per unit, or per unit in a mission: capture allowed or forbidden, integer rate from 0 to 100; one rule per pair; with no rule, the file is deleted |
| Starter pack | `server/starter.json` | live (at the next tutorial end) | gems (9,999), zel and karma (99,999,999), **at most 10 item rows** (1 to 999, each item only once), **at most 10 units**; a pack that gives nothing is rejected |
| Comeback gift | `server/comeback_gift.json` (extension X29) | live (at the next login) | on or off, absence from 2 to 365 days (14 by default), gift text (200 characters), **1 to 12 gifts** checked as a gift to a player (type, id the game knows, count within the type's bounds). See below |
| Boss | `server/archive/boss_drops.json` | at startup | chance by evolution line rarity 1 to 8 and value of a copy (integers from 0 to 100), note; the file replaces the one in the image; "pending restart" until the server has restarted |

### Comeback gift (extension X29)

A player who logs in again after an absence finds the gifts of `server/comeback_gift.json` in their Presents box ([../intended-deviations.md](../intended-deviations.md#x29-comeback-gift-after-an-absence-improvements-study-2026-12-12)). The server gives them at the first login of a day (the login that counts the day for the login trophies) whose day comes at least "Absence" days after the player's last login day: with 7, a player of Monday who comes back the next Monday. Once per return: the next logins of that day give nothing, and two logins at the same moment give the gift once. A new player, whose first login has never been counted, gets nothing: that is the role of the starter pack.

The file is read again when it changes, at the next login, without a restart. "Off" keeps the file and gives nothing; "Reset to defaults" deletes it.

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
  - `internal/webadmin/gifts`: pages, templates, preview, field-related rejections, draft, sending, cancellation, scheduling, roles, reload; the four editors (bounds, write read back by the server loader, identical, unknown key kept, conflict, defaults, expert mode, overlay disabled).
  - `internal/overlay/tuning_test.go`: the four written files are read by the server loaders.
  - Recurring campaigns (X28): `TestNextOccurrence`, `TestCheckCampaignRepeat`, `TestCampaignRepeatSeries` (`internal/admincore`: next date, server off for weeks, checks, a weekly series served one occurrence after another, stopped by "Back to draft"); `TestCampaignRepeatForm` (`internal/webadmin/gifts`).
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
  Real test: template, preview, sending to two listed players, gift seen in a player's box, cancellation (unclaimed gifts withdrawn), scheduled campaign launched by the server at its time, settings written; screenshots `data/web/screens/w10-*` at 375, 768 and 1280 px; axe-core with no violation.
- bfdiff with switches off: no game packet is changed by this batch.
