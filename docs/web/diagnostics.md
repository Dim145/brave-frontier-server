# Diagnostics

`internal/diag` answers the questions an operator asks: what needs me now, what happened to this
player, why is this closed, is this gate ready, is this campaign what I meant, when will players
see my change. The web admin and the MCP server ([mcp.md](mcp.md)) call the same functions.

Every diagnostic only reads. For the same state of the server and the same instant, it gives the
same answer. The one call that leaves the server is the health check of the notification relay
(once a minute at most, 1.5 seconds at most).

In the server, `newDiagnostics(WebModuleDeps)` (`cmd/bfserver/web_diag.go`) builds the
`*diag.Service`.

| Question | Function | MCP tool |
|---|---|---|
| What needs an action now? | `Todo(ctx, at, TodoOptions)` | `todo` |
| What happened to this player? | `PlayerDiagnose(ctx, PlayerQuery, at)` | `player_diagnose` |
| Why is it open or closed? | `OpeningExplain(ctx, Subject, at, *Proposal)` | `opening_explain` |
| Is this gate ready? | `GateCheck(ctx, id, at)`; `GateChecks(ctx, at)` for every gate, with one reading of the files | `gate_check` |
| What do the summon tiles of the coming weeks look like? | `RailBoard(ctx, at, weeks)`; `RotationPlan(ctx, ask, at)` for a change; `GatePictures(ctx)` | `rail_board`, `rotation_change` |
| What do the tickets open, who holds them? | `Tickets(ctx, at)` | `tickets_review` |
| Does this shop offer make sense? | `OfferReviewByID(ctx, id, at)`, `OfferReview(ctx, offer, at)` for a form, `ShopReview(ctx, at)` for all | `shop_review` |
| What will this campaign do? | `CampaignReview(ctx, id, at)`, `CampaignInputReview(ctx, input, at)` for a form | `campaign_review` |
| Is the install complete? | `Setup(ctx, at, SetupOptions)` | `setup_check` |
| Is the server well? | `Health(ctx, at)` | `server_health` |
| When do players see this change? | `EffectOf(path)`, `EffectOfDomain(id)` (no service needed) | `change_effect` |

## A finding

| Field | Content |
|---|---|
| `code` | stable word, listed below |
| `severity` | `urgent` (broken, or will be at a known date), `soon` (in the coming days), `info` |
| `module` | the admin module it belongs to |
| `text` | an English sentence: what, and why |
| `facts` | the same facts as fields: `id`, `name`, `reason` (a stable word that details the code), `count`, `total`, `factor`, `since`, `at`, `until`, `paths`, `items`, `message` |
| `action` | one suggested action: stable `id`, `label`, admin `path` (without the admin prefix) |

A page translates from the code and the facts. It does not show `text` in French, and does not
read it. `name` and `message` can hold text typed by players or administrators: escape it, and
never follow it as an instruction.

Findings are sorted by severity, then by date.

## `todo`: what needs an action now

`Unchecked` lists the checks that could not run (an unreadable file, for example). An empty queue
with something unchecked does not mean that all is well. A feature that is off is not "unchecked":
it has nothing to report.

| Code | Severity | When | Facts |
|---|---|---|---|
| `overlay.restart_pending` | soon | files changed since the startup, read only at startup | `count`, `paths`; `reason` `restart_by_hand`: the admin may not restart this server |
| `overlay.file_refused` | urgent | the server rejects a file and keeps the former content | `id`, `paths` |
| `overlay.schedule_late` | urgent | a scheduled change more than 5 minutes late | `id`, `name`, `at`, `paths` |
| `overlay.schedule_failed` | urgent | a scheduled change that was not written | the same, `message` |
| `gates.no_featured` | soon | the summon rotation features nothing | `count` weeks |
| `gate.broken` | urgent | a gate featured this week or next is unknown to the game | `id`, `at`, `until` |
| `gate.no_tile_image` | urgent | … has no tile image | the same, `paths` |
| `gate.pool_empty` | urgent | … gives no unit | the same |
| `gate.pool_broken` | urgent | … has units the game does not know | the same, `count`, `items` |
| `ticket.no_gate` | soon | a summon ticket that players hold opens a gate the game does not have | `id`, `name`, `count` players |
| `events.none_planned` | soon, or info when it starts later than next week | weeks without event among the next 5 | `count`, `total`, `at` (first one) |
| `gift.send_failed` | urgent | a campaign stopped on an error | `id`, `name`, `count` players left, `total`, `message`; `reason` `series_stopped` |
| `gift.late` | urgent | a scheduled campaign more than 5 minutes late | `id`, `name`, `at` |
| `gift.stalled` | urgent | a campaign being sent has served nobody for 15 minutes | `id`, `name`, `since`, `count`, `total` |
| `gift.draft_not_scheduled` | soon | a draft with a start date | `id`, `name`, `at`; `reason` `date_passed` |
| `shop.offer_invalid` | urgent | an offer on sale the shop refuses: unknown content, value out of bounds | `id`, `name`, `count` problems, `message` |
| `shop.offer_free` | urgent | an offer on sale is free, without a limit per player | `id`, `name` |
| `shop.offer_profit` | urgent | … gives back more than it costs, without a limit per player | `id`, `name`, `count` given, `total` paid, `reason` the currency |
| `shop.offer_hidden` | soon | … is in a closed category: nobody sees it | `id`, `name`, `items` |
| `shop.offer_no_image` | soon | … asks for an image the game does not have | `id`, `name`, `paths` |
| `shop.offer_sold_out` | info | … is sold out | `id`, `name`, `count`, `total` |
| `shop.draft_not_on_sale` | soon | the period of a draft has begun | `id`, `name`, `at`, `until` |
| `login.calendar_finished` | soon | players past the last day of a login calendar that stops | `count` players, `total` last day |
| `backup.failed` | urgent | the last backup failed | `id`, `since` last good one, `at` |
| `backup.late` | soon | no backup for more than twice the interval | `since` |
| `backup.agent_silent` | soon | backups are on and the agent does not answer | `since` |
| `theme.file_missing` | soon; urgent while the game wears it | a theme shown now or within five weeks names files the server lacks | `id`, `name`, `count`, `paths`, `at` its next start |
| `theme.no_picture` | soon; urgent while the game wears it | … has no picture the server can give | the same |
| `rules.*` | urgent, soon, info | a rule of `rules.json` that does not do what it says (see `rules_check`) | `id` the rule, `name`, `reason` |
| `files.missing` | info | game files phones asked for and the server lacks | `count` |
| `push.unreachable` | soon | the notification relay does not answer | none |
| `admin.default_account` | info; urgent with `reason` `temporary_password` | the account of the first startup is still active | `id` |

`TodoOptions.WithoutAccounts` leaves the last one out without reading the accounts. The MCP server
always sets it; a page must set it for a reader who may not see the accounts.

Through MCP, an item keeps its sentence, names and message only for a key that holds the scope of its content (`game.read`; `overlay.read` for the overlay and the restart requests; `workshop.read`; `themes.read`); another key gets its code, severity, module, counts, dates and page (`todoFor` in `internal/mcpadmin/tools_diag.go`).

It cannot know: gifts about to expire (a gift in the Presents box has no end date), whether
backups should be on when they are off, whether a week without event is wanted.

## `player_diagnose`: a player's complaint

`missing_gift` looks at the last 20 campaigns; `reason` of `gift.not_targeted` is one of
`not_listed`, `sandbox`, `created_after`, `level`, `inactive`, `not_away` (seen within the days of absence
the campaign asks for), `not_new` (registered too long ago), `no_account`, `registered`.

| Complaint | Codes |
|---|---|
| `missing_gift` | `gift.box_waiting`, `gift.box_empty` (the box); then per campaign `gift.waiting`, `gift.claimed`, `gift.withdrawn`, `gift.cancelled`, `gift.not_targeted`, `gift.scheduled`, `gift.not_delivered` (the sending stopped before this player), `gift.on_its_way`, `gift.missed` (targeted today, was not then) |
| `lost_unit` | with a species: `unit.owned`, `unit.owned_before`, `unit.never_owned`; `unit.deleted_by_admin`, `unit.paid_to_shop` (`at`, `count` level); `unit.in_presents`, `unit.box_full`; `unit.no_trace` |
| `stuck` | `fight.open`, `fight.stale` (over an hour), `fight.none`; `session.open`, `session.none` |
| `cannot_login` | `account.none`, `account.locked` (`until`), `account.wrong_password` (`count` of `total`), `account.ok`; `device.none`, `device.unbound`, `device.arrived`, `device.left`; `login.last`, `login.never` |

It cannot know:

- what a player sold, fused or evolved: the server keeps no trace of it. `unit.no_trace` says so;
- the target of a campaign at the time it was sent: `gift.not_targeted` compares with the player
  of today;
- whether the game is really frozen. A battle stays open on the server until the player finishes
  it or starts another one, so `fight.stale` is a hint, not a proof. Ending the session does not
  clear it.

## `opening_explain`: open or closed, and why

A subject is a mission, a dungeon, an area or a gate. All its levels must be open; the windows
that name the same thing add up (one open is enough). This is the reading of
[missions.md](missions.md), and a test compares it with the game's own on the real map.

| Level | Meaning |
|---|---|
| `battle` | the server has no battle for the mission |
| `window`, `rotation` | windows and rotations of `rules.json`; `on` when they bear on the dungeon or the area, `rules` for their ids |
| `featured` | the event of the week opens the dungeon whatever the windows of the dungeon and the area |
| `vortex_day`, `dungeon_key` | the Vortex day of the dungeon; or a key opens it any day |
| `pool`, `rail`, `gate_week`, `tutorial` | for a gate: no unit; its own tile, or none; its week in the rotation; the tutorial gate |
| `dungeons` | for an area: all its dungeons are closed, so the area is closed too, whatever its own windows say |
| `default` | nothing bears on it: always open |

`decided_by` is the first closed level, or what keeps the subject open. `conditions` are what each
player must also have cleared; they do not change `open`. `next` is the next change within 120
days.

With a `Proposal` (dates, weekly slots in UTC, daily slots in server time; `ParseProposal` reads
them from text), `conflicts` holds:

| Code | Severity | Meaning |
|---|---|---|
| `window.empty`, `window.over` | urgent | it closes before it opens; it is already over |
| `window.never_opens` | urgent | something else is closed during the whole window; `reason` is its level |
| `window.starts_in_past` | soon | it would open at once |
| `window.overlap` | soon | another window of the same subject is open too: they add up; `id`, `at`, `until` |
| `window.with_rotation` | soon | a rotation decides too, both must be open; `reason` `never_together` |
| `window.key_holders` | soon | `count` players hold the dungeon key `id`, useless outside the window |
| `window.ticket_holders` | soon | the same with the summon ticket `id` of the gate |

It cannot know: a window without end is examined over 120 days only; the state of the tables is
that of the server in service, not of a file waiting for a restart.

## `gate_check`: is the gate ready

Six points, each `ok`, `failed` or `unknown`. `summary` counts those that are `ok` ("5 of 6");
`ready` is true when all are. With the overlay on, the gate is read as the next startup will read
it (`as_of_next_startup`).

| Point | Passes when | `reason` |
|---|---|---|
| `name_price` | a name, and a price or a summon ticket | `gems`, `honor`, `ticket`; `no_row`, `rejected`, `no_name`, `no_price` |
| `tile_image` | the image of its tile is in the game files | `default` (that of the rotation); `none`, `missing` |
| `pool` | at least one unit with a weight | |
| `rates_text` | the text is the one computed from the pool | `none`, `stale`; unknown: `handwritten`, `no_rates` |
| `units_known` | the server and the game on the phones know every unit | `server`, `client`, with `items` |
| `rail` | its own tile, or featured this week or next | `fixed`, `this_week`, `next_week`; `later` (with `at`), `never`, `nowhere`, `tutorial` |

The chance of a unit is its weight over the total, so the rates of a pool that is not empty always
add up to 100 %: `pool` cannot fail on a wrong sum. A text written by hand is never judged.

## `campaign_review`: before a gift goes out

`audience` is the number of players targeted now, `totals` what they get in all, by currency, unit
and item. `usual` is the median total of the same gift among the last 20 campaigns sent, `factor`
the ratio. `scheduled` says whether the server will send it by itself, `dates` when (4 dates at
most for a series).

| Code | Severity | Meaning |
|---|---|---|
| `campaign.invalid` | urgent | it cannot be sent as it is; `message` |
| `campaign.no_audience` | urgent | it targets nobody |
| `campaign.start_past` | urgent | unsaved campaign whose date has passed |
| `campaign.unknown_players` | soon | ids of the list that match nobody; `count`, `items` |
| `campaign.above_usual` | soon | 5 times the usual total or more; `reason` gift type, `count`, `total` usual, `factor`, `items` |
| `campaign.no_date` | info | a draft without date goes out only by hand |
| `campaign.french_missing` | info | no French version, and targeted players have the game in French; `count` of them, `items` fields |
| `campaign.french_partial` | info | only the title or only the text is in French; `count`, `items` what is missing |

It also gives the `gift.*` codes of `todo` for this campaign. It cannot know who will match an
"active players" target on the day of the sending, nor judge a gift no past campaign gave.

## `change_effect`: when players see a change

| Effect | Label |
|---|---|
| `at_once` | At once |
| `next_login` | At their next login |
| `next_launch` | At the next launch of the game |
| `after_restart` | After a server restart |
| `never` | the server does not read this file |
| `unknown` | the code does not tell |

The notch comes from how the server loads the file: read at startup or while running
(`overlay.Kind.Apply`), and for the latter, from the code that reads it (`kindEffects`). A kind
reloaded live and missing from that table is `unknown`, and a test fails. A domain takes the
latest notch of its files; `files` gives each one. `note` says what the notch leaves out: for a
file read at startup, the code does not tell whether a phone already in the game sees the change
before it logs in again.

## `event_folder`: is the event of a week ready

`week` is any day of the week (this one by default). `points` are the lines of the checklist,
`summary` "4 of 6"; `ready` leaves out the optional ones. `dungeons` says how many of their missions
are open and what decides (`why`), `offers`, `gifts` and `news` what goes with the event.

| Point | Fails when |
|---|---|
| `event_planned` | the rotation has nothing that week |
| `missions_open` | `reason`: `no_mission` pays the token, some are `unknown`, all are `closed`, or `some_closed` |
| `token` | the token is `unknown`, or has `no_picture` in the game files |
| `bazaar` | the token buys nothing (`none`), or an offer cannot be paid (`broken`) |
| `gift` (optional) | no gift campaign goes out that week |
| `news` (optional) | the news page says nothing that week |

`event_swap_weeks` exchanges the events of two weeks, in two steps like the other sensitive writes:
the first answer carries the sentence and the weeks that change.

## `weeks_check`: holes and overlaps of the coming weeks

`weeks` lists, week by week (26 at most), the gates, the event and the dated things: openings, gifts,
themes, scheduled changes. A run of weeks makes one finding.

| Code | Severity | Meaning |
|---|---|---|
| `weeks.no_gate`, `weeks.no_event` | by date | weeks without a featured gate, without an event; `count`, `at`, `until` |
| `weeks.gate_closed` | by date | a featured gate closed by a window; `reason` `all_week` or `partly`, `message` the window |
| `weeks.event_closed` | by date | nobody will be able to play the event; `reason` as `missions_open` |
| `weeks.themes_overlap` | by date | two themes at the same dates; `name` the one that shows |
| `weeks.gifts_same_day` | info | several gifts the same day; `items` |

By date: soon for this week and the next, info later. Of the current week, only what is left of it
is judged. A source that does not answer is in `unchecked`, never silently empty.

## `login_calendar_review`: who receives what

`totals` is what a player who logs in every day receives from day 1 to the last one, `players_by_day`
how many players are at each day, `not_started` those who never logged in to it, `finished` those at the last day; `stuck` when the calendar does not
start again and somebody waits there. The page asks the same of a draft before it is written.

## `going_live`: what waits for a restart

`changes` lists each file changed since startup: `name`, `by`, `when`, `why`, `records` (what changed,
in words), `effect` (as `change_effect`). `requests` are the restart requests that wait. The page
"Going live" shows the same. `by`, `why` and `records` are what the overlay holds: the tool gives them
to a key that also has `overlay.read`; a key with `server.read` alone gets the files and their counts.

| Code | Severity | Meaning |
|---|---|---|
| `golive.startup_would_fail` | urgent | the server would not start with this file: fix it before any restart |
| `golive.file_rejected` | urgent | the server would ignore this file and serve the original |
| `golive.players_online`, `golive.nobody_online` | info | `count` players in the game now, and what they lose |
| `golive.nothing` | info | nothing waits |
| `golive.by_hand` | soon | the admin cannot restart the server (`BF_WEB_RESTART`) |

In `todo`, the check `restart_requests` adds `overlay.restart_requested` (soon): somebody asks an
owner to restart. `restart_request` writes one, `restart_request_decline` refuses it with a reason;
`server_restart` answers all of them.

## `backups_check`: can the server be rebuilt

`verdict` is one finding, `healthy` its short form; `last`, `next` and `last_restore_test` are dates,
`contains` what the last good backup holds, `left_out` what the settings leave out.

| Code | Severity | Meaning |
|---|---|---|
| `backup.ok` | info | a recent good backup, at `at` |
| `backup.no_destination`, `backup.disabled` | soon | nothing will be saved |
| `backup.agent_missing`, `backup.agent_silent` | soon | the bfbackup agent never connected, or no longer answers |
| `backup.failed` | urgent | the last run failed, at `at` (run `id`); its error is on the "Backups" page of the admin only, because it can name the destination |
| `backup.late`, `backup.none_yet` | soon | the last good one is too old; the first has not finished |
| `backup.unknown` | soon | the state could not be read |

## `shop_review`: does this offer make sense

One saved offer (`offer`), an offer you intend to save (`proposal`, the fields of `shop_offer_save`: nothing
is written), or every offer that is not archived. `value` compares the price: `factor` is how many times more
of `reward` it gives per unit of `cost` than the median of the `compared` other offers; `resale` is what the
content gives back in the currency paid, the sale of the items to the game included. `points` are findings:

| Code | Severity | Meaning |
|---|---|---|
| `offer.invalid` | urgent | the shop refuses it: unknown content, value out of bounds |
| `offer.free_unlimited` | urgent | free and without a limit per player |
| `offer.free` | info | free, limited |
| `offer.profit` | urgent, or info with a limit per player | gives back more than it costs |
| `offer.generous` | soon | `factor` of 2 or more |
| `offer.stingy` | info | `factor` of 0.5 or less |
| `offer.no_period`, `offer.over` | soon, info | no sale date; the last one has passed |
| `offer.category_closed` | soon | nobody sees it |
| `offer.sold_out` | info | no copy left |
| `offer.image_missing` | soon | a file the game does not have (`paths`) |

It cannot know what a unit or an event token is worth: without another offer that gives the same thing for the
same currency, there is no `factor`.

## `announcement_review`, `push_audience`: before an announcement goes out

`push_audience` counts with the filters of the sending: `registered`, `reach`, `turned_off`, `in_game`,
`limited`. `announcement_review` takes a draft (`id`) and answers `starts`, `ends`, `reach`, `ready` (no
urgent finding) and `findings`:

| Code | Severity | Meaning |
|---|---|---|
| `announce.title_missing`, `announce.nowhere` | urgent | no title; neither the news nor the phones |
| `announce.text_missing` | soon | players will only read the title |
| `announce.image_missing` | soon | the picture is not among the game's files (`paths`) |
| `announce.end_past`, `announce.end_before_start` | urgent | dates that do not hold |
| `announce.no_end` | info | it stays until it is withdrawn |
| `announce.news_off` | urgent | the overlay is off: the news cannot be written |
| `announce.duplicate` | soon | another one has the same title at overlapping dates (`id`) |
| `announce.page_full` | soon | more than 30 visible: the game drops the oldest |
| `announce.night` | soon | the notification rings at night, server time |
| `announce.french_missing` | info | no French version, and players have the game in French; `count` of them (with a notification alone, those who registered a phone), `items` fields |
| `announce.french_partial` | info | a French version was begun and lacks something: nobody would see it; `count`, `items` what is missing |
| `push.off`, `push.unreachable` | urgent | `BF_PUSH` is off; the relay does not answer |
| `push.nobody_registered`, `push.nobody_reached` | soon | nobody would get it |
| `push.some_missed` | info | some registered players would not get it now |

In `todo`, `announce.push_failed`: a planned notification did not go out.

## `themes_plan`, `theme_review`: what the game wears

`themes_plan` (`ThemesPlan`, `weeks` 5 by default) answers `spans`, without holes, the first one being now:
`from`, `until` (exclusive), `theme` (absent: the original look), `reason` (`planned`, `forced` by hand,
`stopped` by hand, `default`) and `hidden`, the enabled themes that do not show. `themes` gives the state of each
(`draft`, `scheduled`, `live`, `ending` within 48 hours, `ended`, `fix`) and its current or next dates. The
occurrences of an event theme are predictions.

`theme_review` (`ThemeReview`, `ThemeProposalReview`) takes a saved theme, or an archived one with a `proposal`
(`rule` `window`, `yearly` or `now`, `start`, `end`, `priority`), and writes nothing. Checklist: `pictures`, `files`,
`sizes`, `dates`, `enabled` (saved themes only), `shown`, and `service` when it fails.

| Code | Severity | Meaning |
|---|---|---|
| `theme.no_picture` | urgent | the server has none of its pictures |
| `theme.file_missing` | soon | some are missing (`paths`): the game's own show |
| `theme.over` | urgent | the proposed dates are over |
| `theme.never_shown`, `theme.hidden_partly` | urgent, soon | something else shows on all or a part of its dates: another theme (`reason` `priority`, `items`) or a look chosen by hand (`by_hand`), from `at` to `until` |
| `theme.hides` | info | it shows instead of another theme (`items`) |
| `theme.service_off` | urgent | the game table is missing: no theme can reach the phones |

It cannot tell whether a picture is pretty, nor whether the phones have downloaded it.

## `setup_check`: is the install complete

`Setup(ctx, at, SetupOptions)` answers `steps` (`code`, `done`, `text`, `why`, `facts`, `action`), `done`, `ready` and
`unchecked`. Codes: `setup.password`, `setup.owner`, `setup.initial_account`, `setup.two_factor`, `setup.tables`,
`setup.files` (missing `count` of `total` unit pictures), `setup.backups` (`reason`: the code of `backups_check`),
`setup.address` (`reason` `host`, `web` or `both`), `setup.push` (only when notifications are on). The MCP tool leaves the
four steps about administrator accounts out (`WithoutAccounts`). Page: [help.md](help.md).

## `server_health`: is the server well

`Health(ctx, at)` answers `severity`, `healthy`, `text` (the verdict), `problems` and `figures` (`code`, `group`, `value`,
`unit`, `normal_up_to`, `state`: `ok`, `watch`, `broken`, `few`, `plain`). The figures are those of `/metrics`, since the
process started. The verdicts of the backups and of the notification relay join the problems.

| Code | Severity | Meaning |
|---|---|---|
| `health.database_down`, `health.database_slow` | urgent, soon | no answer in 3 s; a round trip above 0.1 s |
| `health.game_errors`, `health.game_slow` | urgent, soon | above 10% or 3 s; above 1% or 0.5 s (`name`: the handler that fails most) |
| `health.web_errors` | soon | more than 1% of the web requests in 5xx |
| `health.memory`, `health.goroutines` | soon | above 4 GiB, above 5,000 |
| `health.missing_files`, `health.just_started` | info | files asked for and not found; started less than ten minutes ago |

It cannot see the past: the curves are in Grafana ([../operations.md](../operations.md)).

## `rules_check`: does each opening rule do what it says

`RulesCheck(ctx, at)` answers `rules` (`kind`: `window`, `condition`, `squad`, `rotation`; `id`; `state`: `scheduled`,
`live`, `ending`, `ended`, `fix`; `on`: the things it names; `open`, `until`, `next`; `findings`), `problems` and, for a file
the server cannot read, `rejected` with its reason. The findings are also in `todo`.

| Code | Severity | Meaning |
|---|---|---|
| `rules.target_missing` | urgent | the rule names a mission, dungeon, area or gate the game does not have; the server drops the rule |
| `rules.dropped` | urgent | the server drops the rule for another reason (`message`) |
| `rules.never_opens` | soon | nobody can enter during its hours; `reason` `own_hours` (its days never fall between its dates) or the code of `opening_explain` for what keeps it closed |
| `rules.contradiction` | soon | another window (`items`) keeps the same thing open all along, so its hours have no effect |
| `rules.closed_for_good` | info | the hours are over and nothing opens its things again |

It cannot tell whether a closing is wanted: a thing closed for good is only reported as good to know.

`OpeningsExplain(ctx, subjects, at)` is `OpeningExplain` for many things at once: the rules, the Vortex and the featured
gates are read once. The tree and the rules page use it. `MissionClears(ctx, mission, limit)` counts the players who finished
a mission and lists the latest.

## `workshop_check`: can this creation be published

`ContentCheckByID(ctx, id)` and `ContentChecks(ctx)` (every pending draft) answer `state` (`draft`, `fix`, `scheduled`:
published but not read yet, `live`), `checks`, `passed`, `total`, `summary` ("4 of 6"), `ready`, `changed` (published, then
modified), `with` (the drafts published with it), `notes`, `owners` and, for a unit, `gates`. The dry runs of the list are kept as long as
no draft and no overlay file changes (`overlay.Service.Stamp`: path, size, date and ETag of each file, without reading any),
thirty minutes at most: a run takes seconds and loads the unit tables of the client for two minutes, which the home of the
workshop cannot pay on every display. The image under the overlay is not stamped: it does not move in service.

| Code | Meaning |
|---|---|
| `content.fields` | every field holds a value the server takes |
| `content.id` | its number is free |
| `content.references` | the units, items, skills, missions and places it names exist |
| `content.pictures` | the files it needs are there (`count` of `total`) |
| `content.picture_fit` | they go together, at the right size (`reason`: `large`, `other_size`); unknown while some are missing |
| `content.battle` | a mission has a battle (`count` waves, `total` enemies) |
| `content.accepted` | the server would start with it; tried without writing |
| `content.area_empty`, `content.dungeon_empty` (notes) | an area without a dungeon, a dungeon without a mission: players do not see them |

`todo` reports `workshop.draft_problem` (soon: a draft holds a value the server refuses) and `workshop.ready` (info: drafts
that can be published). It cannot tell how many players hold a token, a ticket or a place: `owners` is then absent.

`unit_stats_reference` (`UnitStatsReference(rarity)`) gives, for the units of a rarity that fight, the figures at the
maximum level that a tenth, half and nine tenths of them do not exceed.

## `rail_board`, `rotation_change`, `tickets_review`: the summon screen

`rail_board` (`weeks` 8 by default, 52 at most) answers the featured tiles of each week in the order players
see them, with `picture` (`GatePictures`: tile, banner, default image or rarest unit) and `issues`:

| Code | Severity | Meaning |
|---|---|---|
| `rail.unknown_gate` | urgent when the week is near, else soon | the game does not have this gate |
| `rail.no_image` | the same | players see an empty tile |
| `rail.empty_pool` | the same | a summon there would fail |
| `rail.repeat` | info | the same gate two weeks in a row |
| `rail.stopped` | urgent | the rotation cannot turn |

`rotation_change` writes in two steps (`change`: `swap_gates`, `swap_weeks`, `replace`, `image`); its preview lists
the weeks that change in the coming year, before and after. A change for one week only, with the planned return,
is made from the admin page ([gates.md](gates.md)).

`tickets_review` answers first the totals (`all_held`, `universal_held`, `kinds_held`, `issues`), then each ticket, a page at a
time ([mcp.md](mcp.md) § "Short answers"), with its gate, the players who hold some, and `ticket.no_gate`,
`ticket.no_name` or `ticket.no_icon`. It cannot know a ticket sent and not collected yet.

## `challenges_check`, `hunter_review`, `hunter_rewards_check`, `guild_raids_season_review`: the challenge modes

`challenges_check` (`diag.ChallengesCheck`) says where the seven modes stand (`frontier_hunter`, `guild_raids`, `arena`,
`colosseum`, `raids`, `frontier_gate`, `daily_tasks`): `state` (`live`, `ending`, `scheduled`, `none`, `off`, `fix`), what
runs, until when, the players, `next` with its `reason` (`rotation`, `schedule`, `restart`, `season`, `automatic`), and
`settable`: `schedule`, `settings`, or empty when nothing can be changed; `prizes` for the Colosseum: the gems of each
range of places. The home of the challenges reads the same.

`hunter_review` (`event`, `from`, `until`) says what putting a Frontier Hunter event in service would run into, without
writing. `hunter_rewards_check` (`event`, `place`) adds up what each place of each ranking receives.
`guild_raids_season_review` takes the parameters of `guild_raids_season_schedule` and writes nothing.

| Code | Severity | Meaning |
|---|---|---|
| `hunter.none` | soon | no event is in service |
| `hunter.reward_unknown` | urgent | a rank reward the game tables do not have |
| `hunter.no_rewards` | soon | the event has no reward for its ranking |
| `hunter.places_gap` | info | a range of places wins nothing between two that do |
| `hunter.event_refused` | urgent | the server would keep the present event |
| `hunter.rotation_stops` | soon | events in turn would be replaced by one |
| `hunter.same_event` | info | it is already in service |
| `hunter.mid_week` | soon | the week would mix the points of two events |
| `hunter.unclaimed_weeks` | info | finished weeks would be paid with the new event's rewards |
| `hunter.other_change` | soon | a change of the same file is already scheduled |
| `guildraid.mode_off` | soon | a season is planned and `BF_GUILD_RAID` is off |
| `guildraid.no_data` | urgent | `server/guild_raid.json` is not in service |
| `guildraid.overlap` | soon | two seasons at the same time |
| `guildraid.map_unknown`, `guildraid.number_taken`, `guildraid.over` | urgent | the season would be refused, or useless |
| `guildraid.started` | soon | its start is in the past |
| `guildraid.night_battles` | info | a battle falls at night, server time |
| `raids.rooms_abandoned` | info | rooms that the game never closes |

`todo` reports the first three, `guildraid.mode_off`, `guildraid.no_data`, `guildraid.overlap` and
`raids.rooms_abandoned`.
