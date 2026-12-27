# Challenges and operations (batch W13)

The "Challenges" and "Operations" modules of the web admin ([../web.md](../web.md)): raids, the Frontier Gate, the Frontier Hunter, the Colosseum, the Arena, daily tasks and daily challenges, then the server metrics and the game files that were requested but are missing.

- **Reads and corrections**: `internal/admincore` (`challenges*.go`), in the database. Each write is a short transaction that takes the game's write lock and writes its audit line; a rejection writes nothing and is recorded in the log (`refused`).
- **Frontier Hunter rank rewards**: `internal/overlay/challenges.go`, through the overlay ([overlay.md](overlay.md)): dry-run validation by the forge, differences, atomic write, version, audit.
- **Frontier Hunter event in service**: `internal/overlay/hunter_event.go`, also through the overlay; the file `server/frontier_hunter.json` is read at startup by the game (extension X7, [../intended-deviations.md](../intended-deviations.md)).
- **Original raids through forms** (batch AT8a): `internal/overlay/raids_edit.go`, through the overlay; `server/raids.json` is read at startup, then again within 2 seconds of a change (extensions X8 and X23, see [below](#original-raid-forms-batch-at8a)).
- **Pages**: `internal/webadmin/challenges`, registered by `cmd/bfserver/web_challenges.go` (two menu entries: "Challenges" under "Game", "Operations" under "System").

**No table is added, and the game code is changed only by two file-based extensions**: the choice of the `challenge_mst` row kept open, by extension X7 (five lines of `internal/cache/setup.go`, see [below](#event-in-service-extension-x7)), and the original raids, by extension X8 (`internal/gme/raid/raid_origin.go`, see [below](#original-raids-extension-x8)). The batch reads the game through its own functions (`internal/gme/raid`, `mission`, `challenge`, `events`) when they only read, and corrects existing rows. Without a correction and without a file in the overlay, the game responds as before.

## Pages

| Route | Permission | Role |
|---|---|---|
| `GET /challenges` | view | where each mode stands: its state in words, what comes next, one action, its problems ([diagnostics.md](diagnostics.md)); player search |
| `GET /challenges/frontier-hunter/plan[?event=&q=&page=]`, `/plan/when`, `/plan/check`, `/plan/done` | `content.write` | the next Frontier Hunter event, step by step (see [below](#choosing-the-next-event-step-by-step)) |
| `POST /challenges/frontier-hunter/plan` | `content.write`; **sensitive mode** when it plans a restart | writes the event, or schedules it |
| `GET /challenges/raids[?state=]` | view | open rooms (15 per page, filter by state), worlds, missions permitted per class |
| `GET /challenges/raids/rooms/{id}` | view | one room: host, members, mission, run and remaining time, state and its reason |
| `POST /challenges/raids/rooms/{id}/close` | `players.write`, **sensitive mode** | close an abandoned room |
| `GET /challenges/raids/content` | view | the raid quests: route, bosses and drops, in the file and served (batch AT8a) |
| `GET /challenges/raids/content/{mission}`, `POST` | view; `content.write` | one quest: its route, its bosses, their drops; the whole route written from the code's values or from another quest, returned to the code; the quest removed from the file |
| `GET /challenges/raids/content/{mission}/route/{n\|nouveau}[?template=]`, `POST` | view; `content.write` | one group of route enemies: write, remove |
| `GET /challenges/raids/content/{mission}/boss/{boss}`, `POST` | view; `content.write` | the figures of a boss's parts: write, return to the code |
| `GET /challenges/raids/content/{mission}/drops/{boss}`, `POST` | view; `content.write` | the drops of a boss's parts: write, remove |
| `GET /challenges/player?q=` | view | search for a player (id, Friend ID, username, gumi id; `data-picker` selector with the script) |
| `GET /challenges/players/{id}[/{onglet}]` | view | their challenges, by tab: `raid`, `frontier-gate`, `frontier-hunter`, `colisee`, `arene`, `taches` |
| `POST /challenges/players/{id}/raid` | `players.write` | correct the raid class or the orbs (aube) |
| `POST /challenges/players/{id}/frontier-gate` | `players.write`, **sensitive mode** | reset the run, one gate, or everything |
| `GET /challenges/frontier-gate[?filter=&gate=]` | view | gates and rewards (20 gates per page), read-only |
| `GET /challenges/frontier-hunter[?week=&pool=sandbox]` | view | current event, cycle, rankings (total, MVP), claims |
| `GET /challenges/frontier-hunter/rewards[?line=&page=&place=]`, `POST` | view; `content.write` | rank rewards of the current event, by place then row by row, through the overlay (12 rows per page) |
| `GET /challenges/frontier-hunter/event[?event=&page=]`, `POST` | view; `content.write` | event in service: the list of events (10 per page), the choice through `server/frontier_hunter.json`, the return to the original event |
| `GET /challenges/colosseum[?season=YYYYMM&pool=sandbox]` | view | current or past season, ranking per class |
| `GET /challenges/arena[?pool=sandbox]`, `POST` | view; `content.write` | Arena ranking, ranks; the generated bots through `server/arena_bots.json` (extension X27) |
| `GET /challenges/tasks` | view | daily tasks (rotation), Brave Points bundles, daily challenges |
| `GET /operations` | view | server health: a verdict, the problems, the figures ([help.md](help.md)) |
| `GET /operations/missing-files[?filter=&state=]`, `GET /operations/missing-files.txt` | view | game files requested and missing, those a stand-in serves (X42) and those found again (record X24); the files still wanted as text |
| `POST /operations/missing-files/reload` | content.write | reload of the game files (extension X23) |

The pages work without script. Destructive actions (closing a room, resetting) go through `Mux.Sensitive`: re-authentication less than 10 minutes old, like deleting a player ([players.md](players.md)).

On a phone, tables stack (`table-stack`) and nothing is oversized: a ranking shows its first ten rows and folds the rest (`<details>`), the MVP tables, the Colosseum classes, the missions per class and the old claims are folded, the rooms, the gates, the rank rewards, the Frontier Hunter events and the missing files are paginated. With the test data, the tallest page is 5,600 px at 375 px wide.

## Reading without writing

Several of the game's reads write along the way: they are not used for a display.

| Game function | What it writes | What the admin does instead |
|---|---|---|
| `raid.LoadRaidUser` | creates the `raid_user` row, records the orb refill | direct read; the refill is derived as the game does (one orb per hour since `aube_ts`), equality checked by a test |
| `raid.RoomRun`, `raid.RoomResp` | record an elapsed time, close the run | direct read of the rows; the page judges the state without writing it |
| `events.LoadDailyChallengeRows` | marks expired challenges (`fail_notified`) | direct `SELECT` on `user_daily_challenges` |
| `challenge.Colosseum.Sync`, `challenge.Arena.SyncOrbs` | create the rows, archive the past season, refill the orbs | direct read; places are recomputed as the game does, equality checked by tests |

The game functions that only read are reused as they are: `raid.PermittedMissions`, `raid.FindMission`, `raid.RoomCapacity`, `mission.LoadFrontierRun`, `mission.FrontierGrade`, `challenge.LoadHunterOrbRefresh`, `challenge.Frohun.RankingJSON`, `LoadLobbyState`, `LoadHunterRank`, `challenge.Colosseum.LivePosition`, `LoadPastRankings`, `challenge.Arena.LoadStanding`, `LoadArenaInfo`, `events.FillDailyTaskTables`, `events.Challenge.WindowAt`.

## Raids

### Rooms

A room's state is read from `raid_room`, `raid_room_member` and `raid_room_mission`, with the game's thresholds (`raid.KRoomIdleSec` 600 s, `raid.KUncollectedHoldSec` 1,800 s):

| State | Rule |
|---|---|
| in a run (`run`) | a run is open: it has `result = 1` and its time is still running (`now < started_at + time_limit`) |
| result to collect (`result`) | no open run; a non-excluded member holds a result (`mission_status != 0`) and was seen within 30 minutes: the game keeps their place |
| in the lobby (`lobby`) | no open run; a member was seen within 10 minutes |
| **abandoned** (`abandoned`) | none of the above: nobody shows any sign of life any more |
| closed (`closed`) | `raid_room.status = 3` |

The list shows the 1,000 most recent open rooms (a notice says so beyond that). These state ids, and the scopes of a Frontier Gate reset (`run`, `gate`, `all`), were French before 2026-12-06 (`course`, `salon`, `resultat`, `abandonnee`, `fermee`; `course`, `porte`, `tout`): a former `?state=` value of the list redirects for one release, and journal rows written before keep the former scope.

### Closing an abandoned room

`admincore.CloseRaidRoom`: inside the transaction, the state is judged again, then the game does the work (`raid.RoomRun` records an elapsed time, `raid.CloseRoom` closes the room, removes the members, clears their connection ids, deletes the lobby). Audit `challenges.raid_room.close` (target `salle_raid`), with the previous state, the number of members removed and the reason entered.

Rejections, writing nothing: `run_open` (a run is open), `room_in_use` (in the lobby or result to collect), `room_closed`, `room_not_found`. Forced closing of an occupied room is not offered.

### Correcting a player's class or aube

`admincore.SetPlayerRaid`: the raid class (1 to 7) and the raid orbs, the "aube" (0 to `raid.KAubeMax`, 3). The `raid_user` row is created as the game creates it on first contact; below the cap, the refill restarts from now, at the cap the clock is reset to 0 (like a new row). Audit `players.raid.update`, before and after.

Rejections: `run_open` when the player is engaged in an open run (non-excluded member of a room whose run is running), `out_of_bounds`, `empty`. A value identical to the current one writes nothing to the raid tables; the audit line says so.

### Guard: no write during an open run

The batch's criterion. Both writes decide **inside the transaction, under the game's write lock, before any write**; a rejection exits through an error, the transaction is rolled back. `TestNoRaidWriteDuringOpenRun` (admincore) and `TestRaidPages`, `TestPlayerRaidTab` (web) compare the entire content of the 15 raid tables before and after each attempt: identical, and each rejection has its `refused` line in the log. Once the run's time has elapsed, the same actions go through.

### Original raids (extension X8)

The server's raid battles are written by its code: a wave of a story mission for the route, design numbers for the bosses, no part drops. The optional overlay file `server/raids.json` serves in their place the battles and drops recovered from original captures ([../public-sources.md](../public-sources.md#3-rebuilding-the-public-data), [../intended-deviations.md](../intended-deviations.md#x8-original-raids-serverraidsjson-community-data-2026-11-12)). It is built by `scripts/raids_origin.py` and imported, or edited quest by quest through the "Raids: content" forms (batch AT8a, [below](#original-raid-forms-batch-at8a)).

**The `/challenges/raids` page says what is served**, from the report of the last reading (`forge.GetRaidsStatus`, `forge.RaidsApplied`), not from the file on disk:

- above the classes, a banner:
  - file taken: "Original raids served", with the number of quests, of route enemy groups, of bosses with the capture's figures and of bosses that have original drops, and a link to the file;
  - file rejected at its last reading: the reader's reason, in English, and what stays in service: the raids taken before, or the battles of the code;
  - no file: all battles are those of the code, no boss part pays a drop, and a link to the import;
- in each class, the **"Battles served"** column of each mission:
  - "route: original capture (n groups)" or "route: code values";
  - "boss: original capture (names)" for its bosses described by the file, "boss: code values (names)" for the others;
  - "original drops (names)" for its bosses whose destroyed parts pay out.

A mission can mix both: War Demon's Trial has its original route and its boss at the code's values (the capture does not carry the AI of two of its parts).

**The file in the overlay** (`internal/overlay/raids.go`, kind `raids` of the registry, domain "Challenges"):

- read at startup, then **live**, within 2 seconds of a change and whenever the AIs change (extension X23): it is never "pending restart";
- **dry-run validation** by the server's reader (`forge.ValidateRaids`), on the raid tables, `item_mst` and the archives **in service**. The AIs named by its monsters must therefore already be in service: before that, the import preview rejects it ("would not start: dry run: ais") and does not offer to apply;
- versions, return to a version, deletion, domain export and import by its shape (a JSON that carries `format` and `quests` or `drops`) like any overlay file ([overlay.md](overlay.md));
- after startup, its record says "Applied at startup: 6 raid quest(s) (129 route group(s), 7 bosses), drops of 98 bosses.", or "Rejected at startup: … The raids are those of the server code.".

Importing the bundle, removing it: [../public-sources.md](../public-sources.md#3-rebuilding-the-public-data). No table is added and no SQL query is new.

### Original raid forms (batch AT8a)

`/challenges/raids/content`, sister page of "Raids" (link below the class table and in the "Battles served" column of each mission), edits `server/raids.json` quest by quest: `internal/webadmin/challenges/raids_content.go`, templates `raids-*.html` and `_raids.html`. The quests already exist in the client's tables: none is created here (`F_RAID_*` tables: batch AT8b).

**The pages**

The list says in words what the file changes for each quest ("the enemies on the way: 2 group(s)", "the boss", "the drops of 1 boss(es) out of 1"), or that the quest runs with the battles of the server; the quest page opens on its map.

- **List**: each raid quest and its class; its route, its bosses and their drops, "file" (what the overlay holds) and "served" (what the server took at its last reading); the bosses with drops that no quest names (expert mode).
- **Quest**: the route (the file's groups, or the code's waves, folded), each boss (its parts: element, HP, ATK, DEF, AI, from the file or from the code; its drop rows), and what has been served since the last reading.
  - "Write the whole route at once": from the code's values, or by copying the groups of another quest in the file ("Start from"); replaces the current groups;
  - "Go back to the code's waves" (the route leaves the file), "Remove the quest from the file" (route and bosses; the drops stay);
  - a group is copied ("Copy") or starts from a code wave ("Start from this group"): `/route/new?template=file:<mission>:<n>` or `?template=code:<n>`.
- **Route group** (`/route/{n}`, `/route/new`): its name (64 bytes), six enemy slots (an empty slot is ignored, the free ones are folded): monster id (distinct within the group), name, unit (selector `data-pick="units"`), position "x:y", HP, ATK, DEF, AI, actions per turn (minimum, maximum), skills, six status ailment resistances; "Remove the group" (the following ones take a number one lower).
- **Boss** (`/boss/{boss}`): each part of `RaidBossPartsMst`, all required: name, element (1 to 6), HP, ATK, DEF, AI, actions, skills, resistances. A boss that the file does not describe starts from the **code's values** at the quest's class; "Return the boss to the code's values".
- **Drops** (`/drops/{boss}`): for each part, guaranteed rows (item, selector `data-pick="items"`; quantity 1 to 99) and random rows (item, quantity, rate out of 10,000); two extra empty rows, "More rows" adds some (16 at most per kind); a part without rows pays nothing; "Remove all drops". The drops belong to a boss: they apply to all its quests.
- **Workshop quest** (batch AT8b): a quest owned by the content workshop (kind `raid_quest`, [workshop.md](workshop.md) § "AT8b") is not written here: its page, its groups, its bosses and its drops respond "Workshop quest" (409) with the link to its content. The workshop rewrites its entry in `server/raids.json` (its route groups, the figures of the workshop bosses it places) and the drops of its bosses at each publication; the other entries of the file remain those of these forms.

**The fields**

- **AI**: a numeric field with the list of AIs in service (`<datalist>`, `archive.MissionArchiver.AiNames`); below the field, the name of the AI entered, or "This AI is not in service".
- **Skills**: `skill_mst` ids separated by commas; `:1` after an id makes its name display in battle (`2000:1, 6690`), like the client's `monster_skill_id`. 32 at most.
- **Resistances**: all empty (none), or all six from 0 to 100.
- The reader's checks are restated in the admin's language, next to each field: integers, HP from 1 to 2,147,483,647, AI of 1 or more, at least one action and the minimum below the maximum, name of 1 to 64 bytes, position, element.
- **E24**: an enemy unit that the client does not know is rejected (`forge.ClientLacksUnit`). **E41**: a drop item that the client does not know is rejected (`admincore.CheckItemKnownToClient`). These two checks belong to the forms; the server's reader does not make them (an imported bundle is not validated against them).

**The code's values** (`internal/gme/raid/raid_origin_edit.go`, read-only, never called by the game):

- bosses (`CodeBossParts`): the boss's name, the HP of `InitialBossParts` (the whole body, a side part one third), the ATK, the DEF, AI 1 and the one or two actions of `partMonster`, element 1 from its images. Written as they are, they serve the same numbers; only the action rate changes (the capture's, 100, instead of 50);
- route (`CodeRouteGroups`): for each point of the map, all the ordinary waves of the archive mission that `RouteBattle` would take there, HP scaled to the class, one wave per group. The enemies are held to the reader's rules (6 at most, distinct ids, 64-byte name, resistances at most 100); a wave that would not start (dry-run test) is left out. The code draws one wave per point; `raids.json` draws among all its groups, with the same draw at each point.

**A save**

1. The current file is reloaded entry by entry (`overlay.Service.Raids`); only the quest's entry, or the boss's drops, is replaced; the others are copied as they are (same keys, same order, same numbers, formatting of the converted bundle: reloaded then rewritten, it gives the same 188,018 bytes). A quest with no group and no boss leaves the file; a file that no longer describes anything is deleted (the reader would reject it).
2. The field checks; an error writes nothing and shows next to the field, with the summary at the top.
3. The dry-run validation of the **whole file** by the server's reader (`forge.ValidateRaids` on `gmeraid.OriginSource`: raid tables, `item_mst`, dry-run test of each battle on the archives in service). A rejection shows in English, tied to the field it targets when it names a monster, an item or the dry-run test of the AIs, units or skills; nothing is written. A rejection caused by another quest in the file also blocks: it must be fixed first.
4. "Validate as a dry run": the preview (verdicts, differences). "Write": `overlay.Service.Write`, prepared on the file's fingerprint when the page was opened (conflict: 409, nothing is written), version, audit `overlay.write` (or `overlay.delete`). The server reads the file again within 2 seconds.

A file that the forms cannot read (broken JSON, unknown key, `format` other than 1, quest or drops written twice): the list says so, the other pages refer to expert mode, nothing is rewritten. Permissions: view to read, `content.write` to write; with the overlay disabled, the pages are read-only and a write is rejected (409).

## Frontier Gate

- **Gates and rewards** (`/challenges/frontier-gate`): `frontier_gate_mst` and `frontier_gate_reward_mst`, read-only. A gate whose dungeon has no mission is not offered by the server; a floor or score reward is paid once per player, a reward for another condition (FG+, 8001) is not paid by the server. The client also keeps these tables in its own: changing them here would not change what it shows.
- **Player**: their gates (`user_frontier_gates`: state, best score, rewards paid), their open run (`user_frontier_gate_run`: gate, floors, score, rewards already paid in the run), their hunter orbs.
- **Reset** (`admincore.ResetFrontierGate`, sensitive mode), three scopes:

| Scope | Effect |
|---|---|
| `course` | closes the open run without paying anything more |
| `porte` | deletes the gate's row (best score, rewards paid), and the run if it is on this gate |
| `tout` | deletes all of the player's gates and their run |

After a reset, the gate's rewards are paid again (checked with `mission.PayFrontierRewards`). Audit `players.frontier_gate.reset`: scope, gates reset, run closed, reason; the before state keeps the scores, the rewards and, if there is one, the open battle. Rejections: `no_run`, `nothing_to_reset`, `bad_scope`. The page warns when the player is online or has an open battle: the game reloads the progress the next time the Frontier Gate is opened.

## Frontier Hunter

- **Current event**: the last row of `challenge_mst`, or the one that `server/frontier_hunter.json` names ([below](#event-in-service-extension-x7)); its quests (`chlng_mission_mst`), its MVP boards, the Hunter Rank ladder.
- **Cycle**: the week, from Monday at midnight, server time (`TZ`), to the next Monday (`challenge.Frohun.CycleNow`). `?week=` goes back to past weeks.
- **Rankings**: the total (Frontier Service of the week) and each MVP board, top 30 rows, per pool (normal, Sandbox). The rules are the game's: only players who have Frontier Service in the week are ranked; on a tie, first come, then the id. The boards recomputed here are equal to `Frohun.RankingJSON` (test).
- **MVP board names**: in the image, `challenge_mvp_mst` only carries an image name (`challeng_rank_spark_mvp.png`) and a Japanese name. The board is then named after what it ranks: the quest (mission name), sparks, overkills, multi-kills, enemies finished with a BB, one-turn wins, participations; the assists board (207) has no counter on the server side.
- **Claims**: the last 20 (`user_frohun_claims`), and the players who have a finished week to claim.
- **Player**: Hunter Rank (`user_info.hunter_rank`), service and place for the week, best scores per quest, rankings as seen by them (friends, total, MVP), claims, pending rewards.

### Rank rewards

`/challenges/frontier-hunter/rewards` writes `server/mst/challenge_rank_reward_mst.json`, a **row** override whose key is declared in the file (`"key": ["N1b6SUW4"]`, the reward id: it is unique in the image, 3,707 rows for 97 events). The forge reads it **at startup**: the table goes out in `Initialize` and the end-of-week claim reads it.

- Only the rows of the current event can be changed: ranking (total or one MVP board of the event), places (from, to; 0 and 0: the line for the unranked), type, target, quantity, parameter, line. The list is in pages of 12 rows (event 97 of the image has 46); an opened row brings up its page.
- Types: Hunter Rank (10: "HR + N"), or a gift that the Presents box pays, validated by the forge (`forge.RewardListError`).
- A row reset to the image values leaves the override; an empty override deletes the file. "Remove" deletes a row of the image (`delete`), "Restore" brings it back.
- Each write: dry-run validation, differences, version kept, audit (`overlay.write`, `overlay.delete` when the override becomes empty), "pending restart" banner. Overlay disabled (`BF_BALANCE_ROOT` empty): the page is read-only.
- `TestRankRewardLikeBoot` starts a cache on the oracle's data: the changed row is the one the game loads.

The page opens on what a player lives: each range of places with every row that holds it added up (`diag.HunterRewards`), with the picture and the quantity of each lot, the lone "lucky" places apart, and what a given place receives (`?place=`). A reward the game tables do not know and a hole between the places are said there, and in the `todo` queue. The rows and their form come after.

The form of a row chooses what a place wins like the gift pages: the kind of reward first (the usual ones; the other kinds behind "More kinds"), then its picker with pictures and its quantity. Each kind is a button of the form (`op=kind:N`), which writes nothing: it works without a script and keeps what was typed. The field names are those of before (`type`, `target_id`, `quantity`).

When the table itself is missing from the game data, the page answers "A table of the game is missing" (409) with the link to the missing files, like every page of this module.

### Choosing the next event, step by step

`/challenges/frontier-hunter/plan` (`hunter_plan.go`) is the guided way to the file of the next section, in three steps that carry their state in the address and work without script:

1. **Which event**: those the server would serve, twelve per page, by the picture and the name of their boss. An event the server would refuse is not listed.
2. **When**: one of the next four Mondays at midnight, server time, or the next restart; until another choice, or for 1, 2 or 4 weeks (the present event then comes back).
3. **Check**: the sentence read back, what each place wins, what `diag.HunterReview` noticed.

The write is the one of the detailed page: `HunterEventChange`, dry run, then `overlay.Write` at the next restart, or `overlay.Schedule` at a date, with its return. The server reads the file when it starts: with `BF_WEB_RESTART` and the restart permission, the scheduled change restarts it (the password is asked again); otherwise the page says that somebody has to. `/plan/done` answers only when the change exists.

`/plan/done` ends on "And now?": the announcement and the notification open with their title, text and end date filled in.

Several events in turn stay on the detailed page, which names each event, shows its boss and what runs this week, and links back to the guided way. Two events often share a boss: the picture alone does not tell them apart, the name does.

### Event in service (extension X7)

`/challenges/frontier-hunter/event` chooses the event the server keeps open. Without a file, it is the last row of `challenge_mst`, like the C++ server. `server/frontier_hunter.json` names another one (intended deviation X7, [../intended-deviations.md](../intended-deviations.md)):

```json
{ "format": 1, "event": 60 }
```

**At startup**

- `internal/cache/setup.go` loads `challenge_mst` (merged with its override), then asks a hook (`cache.ForgeHooks.HunterEvent`) for the row to keep open. The reader is `internal/forge/frontier_hunter.go`.
- The chosen row has its six dates forced from 2015 to 2038, and its id becomes `activeChallengeID`. Everything else derives from this id, read once: the dungeon's permits, the quests, the grades, the point and rank rewards, the MVP boards, the id announced by `ChallengeBase` (`frohun_id`), the in-game page (batch W11) and the pages of this batch.
- The client receives the whole table, in its order; the other rows, the last one included, keep their dates.
- **Rejection**: the file applies nothing, the last row stays in service.
  - file that does not read strictly: unknown field or field given twice, `format` other than 1, `event` missing or not a positive integer id, more than 4 KiB;
  - id missing from the merged table;
  - event without a dungeon, or without a quest in `chlng_mission_mst`;
  - dungeon without a mission in `mission_mst` (after merging), or quest that is not a mission of this dungeon: the Frontier Hunter permits are the missions of the event's dungeon (`cache.indexMissions`), the hall would open without any quest being playable;
  - quest without a battle in `mission.json`. A hand-made battle does not count: it is reloaded live.
- An override of `challenge_mst`, `chlng_mission_mst` or `mission_mst` that would make the file in place rejected is blocked at write time (overlay dependency).
- A rejection that quotes a read error ends with its period: the log and the status page follow it with another sentence.
- **Outcome**: the log (`forge: frontier_hunter.json taken: …` or `REJECTED: …`) and `forge.GetHunterEventStatus`, which the page and the overlay show: "applied", or "rejected" with its reason.

**The page**

- **In service**: the event the game serves ("original event" or "chosen by the file"), the original event, and the one of the next startup.
  - Its row, its quests and its dungeon come from the tables **loaded at startup** (`overlay.HunterEventServed`, on `cache.Instance()`), not from those of the next startup: a pending override of `challenge_mst` or `chlng_mission_mst` does not change this panel.
  - If the next startup's table no longer has this event, it is still shown, with the note "removed at next startup".
- **List**: the events as the next startup will read them, 10 per page (97 in the image): description, dungeon, quests (mission name and id), rank reward rows, MVP boards. An event the reader would reject is marked "cannot be chosen", with the reason. The opened page is the one of the next startup's event.
- **Choose**: the id, or a row's "Choose" link; "Validate as a dry run" (preview: verdict, effect, differences); "Write" (version kept, audit `overlay.write`, "pending restart" banner). A rejection by the reader is shown next to the field, and nothing is written.
- **Back to the original event**: the file is deleted (version kept, audit `overlay.delete`).
- **Unreadable file** (permissions removed, a directory in its place): the page opens anyway. The problem is stated next to the file, a write is rejected with its explanation (409), and "Back to the original event" deletes it through `overlay.RemoveUnreadable`: no version of the content is possible, the deletion has its version and its audit line, which keeps the read error.
- Overlay disabled, the list's rejections are not computed (`mission.json` is not read); a successful save redirects without building the list.
- **Permissions**: view to read, `content.write` to write. Overlay disabled (`BF_BALANCE_ROOT` empty): the page is read-only.
- **Warning shown**:
  - the change only takes effect **at restart**;
  - do it **on a Monday just after midnight, server time**, at the start of a survey week: mid-week, the total ranking would mix the service earned in both events (scores are per week and per quest, the ranking per week, all quests together);
  - a week already played and not yet claimed is settled with the rank rewards of the event in service at the time of the claim.

**Dry-run verdict** (`internal/overlay/hunter_event.go`)

- It is the startup reader (`forge.ValidateHunterEvent`), on the next startup's tables: the image's `challenge_mst` and `chlng_mission_mst` merged with their overrides from the proposed state, and the ids of `mission.json`, collected as at startup and reread when the file changes.
- An override of `challenge_mst` or `chlng_mission_mst` that would make the file rejected is blocked.
- A single imported file, made of `format` and `event`, is classified by its shape.

**Why not the `challenge_mst` override** (question from the plan § 9.2). The row override cannot reorder: a replaced row keeps its place, an added row goes at the end. Three tests, each one actually started (`TestActiveHunterEventByOverlay`):

| Test | Result |
|---|---|
| replace the row of the wanted event | nothing changes: it stays in its place, the last one stays active |
| remove the rows that follow it (`"delete": [...]`) | it becomes the last one, so active, with its quests. But the file lists 37 ids to serve event 60, an image that gains a row changes the active event without anyone asking for it, and the client receives a shortened table |
| add at the end a copy under a new id | the copy becomes active, but no quest carries its id: the hall is empty |

Removal remains possible through expert mode. The extension says what it wants, withstands an image change and leaves the whole table to the client.

### Events in turn (extension X30)

The same file can name a list of events that take turns each week (format 2, intended deviation X30, [../intended-deviations.md](../intended-deviations.md)):

```json
{"format": 2, "rotation": [60, 61, 62], "weeks": 1, "first_week": 2919}
```

- Game week `first_week` runs the first event, and each period of `weeks` weeks (1 to 4) the next one. After the last event, the list starts again. The list holds 2 to 52 events, each checked as a single event is, each id once.
- The server switches on Monday at midnight (server time) **without a restart**. Only taking the file in, or changing it, needs a restart.
- The **Events in turn** form of the page takes the ids separated by commas and the weeks per event. It writes the current game week as `first_week`, so the first event of the list runs from the next restart. "Validate as a dry run" shows the verdict and the effect; the rejection of an event is shown next to the field.
- When a rotation is in service, the page says which event runs this week and which one runs from next Monday. The dashboard's **Coming up** block shows the next switch.
- Each finished week is settled with the rank rewards of the event that ran it. A quest begun before the switch and finished after it scores nothing.
- A single imported file made of `format`, `rotation`, `first_week` and, optionally, `weeks` is classified by its shape.

## Colosseum and Arena

Read-only, apart from the Arena bots.

- **Colosseum**: the season is the month of the game day (it switches on the 1st at midnight, server time). Per class (4 classes, squad cost), the top 30; the place is 1 plus the number of players in the pool who have strictly more points, like `Colosseum.LivePosition`. A past season (`?season=YYYYMM`) shows the archived places (`user_colosseum_season`) and the players who have not come back yet, whose season row is not closed yet.
- The Colosseum page opens on the season in one sentence and on what each place wins (`diag.ColosseumPrizes`, also in `challenges_check` as `prizes`). The server pays by itself: there is nothing to prepare, only a gift or an announcement to add, offered to the accounts that may.
- **Arena**: no season; points, rank (`arena_rank_mst`), place (tie: the same place), battles and wins. An orphan row of the database (without a player) is counted as the game counts it and shown without a link.
- **Player**: per Colosseum class their points, their place, their battles, an open battle, their past seasons, their CBP; in the Arena their points, their rank, their streaks, their orbs.

### Arena bots (extension X27)

When no player is in the points bracket, the Arena offers a bot: one of the two npc_mst bots (Seria and Kevin), like the C++ server. The "Bots" panel of the Arena page writes `server/arena_bots.json`, which replaces them with squads composed from the units of the game ([../intended-deviations.md](../intended-deviations.md#x27-varied-arena-bots-set-by-the-admin-improvements-study-2026-12-12)):

- **Generated bots**: on or off. Off (or without the file), the npc_mst bots stay.
- **Share of bots**: the chance, at each search, to meet a bot even when a player fits (0: a bot only when nobody fits).
- **Level** and **Stats**: the power. The level of the bot's units is a share of the player's level (capped at 100), then of each unit's max level; the stats are a share of the units' stats at that level.
- **Lowest** and **highest rarity**: the pool, ordinary units of these rarities (8: Omni) with an AI and a Brave Burst.
- **Style**: balanced (any unit), offensive (the best third by ATK), defensive (the best third by HP + DEF).
- **Elements**: mixed, one element per squad, or the element strong against the player's leader.
- **Names**: one per line, 32 at most; empty, the server's names.
- **Models**: "Gentle", "At their level" and "Demanding" fill the form (`?bots=soft`, `even`, `hard`); nothing is written before "Write". The names are kept.

The panel validates as a dry run (the server's reader, the effect in words) and writes through the overlay: version, audit line. The server reads the file again at the next Arena search, without a restart; a battle already started keeps its opponent. "Back to the npc_mst bots" deletes the file. Without an overlay (`BF_BALANCE_ROOT` empty), the panel says so and offers no form; a reader (`view`) sees the panel without the form.

## Daily tasks and challenges

Read-only.

- **Daily tasks**: the three tasks drawn for the game day (`events.DailyTaskRotation`, switch at midnight, server time), the other tasks of the table, the Brave Points bundles (purchases and tiers), the bonus when everything is done, the number of players who counted a task today. A bundle titled with a key of the client's built-in texts (`SUMMON_TICKET_SINGULAR`, `SUMMON_TICKET_PLURAL`: 10 rows of plain summon tickets) shows the words the client shows ("Summon Ticket", "Summon Tickets"), not the key.
- The page opens on the day in one sentence. Without the tables of the game, it says "No task today" and leads to the missing files.
- **Daily challenges**: the open window (one day, two for the weekend) and its challenges (`achievement_subject_mst`, category 2); a challenge whose condition the server cannot count is not offered.
  - The server's table has no category 2 row: its rows ended in 2021 and were left out. The "Challenges" tab of the game stays empty until the canonical week is imported: `scripts/tools.sh python3 -I scripts/expired_rows_layer.py daily-challenges --out <dir>/achievement_subject_mst.json` takes the 35 rows (89008881 to 89008915) from the client's own table and pushes their end to 2037; import the file in **Overlay › Import** ([overlay.md](overlay.md)), then restart.
  - `scripts/expired_rows_layer.py merit-keys` builds the same way the three dungeon key offers of the Merit Shop (deviation E51, [../intended-deviations.md](../intended-deviations.md#e51-the-merit-shop-sells-dungeon-keys-improvements-study-2026-12-12)).
- **Player**: their tasks as the game serves them, their Brave Points, the bundles already claimed, their challenges (not started, in progress, done, reward taken) and the finished challenges of a past window whose reward is waiting.

## Operations

Everything lives in memory since the process started: both pages start from zero at each restart.

### Metrics

`/operations` says whether the server is well ([help.md](help.md)), then summarises the `/metrics` series ([../operations.md](../operations.md)) in a folded section. The page reads the text the registry writes (`metrics.Default.Write`), without going through the operations listener: it works even when `BF_ADMIN_LISTEN` is empty.

- **Figures**: sessions, requests, share of errors, answer time, web requests, memory, tasks in progress, database, each with what is normal.
- **Per handler**: requests, errors, error share, average duration, 95th percentile. The percentile is the bound of the histogram bucket that holds 95% of the requests: an overestimate.
- **Per route** of the game port: requests, 4xx and 5xx, codes, durations.
- The first six rows of each table are shown, the following ones collapsed. The curves stay in Grafana.

### Missing files

`/operations/missing-files` shows the record of `internal/content`: each path requested by a client and not found, with its number of requests. It is the equivalent of `dlc_404.log`, without `BF_EXTRA_LOG_DIR` and with the replaced images in addition.

- **Kept in the database** (extension X24, table `content_misses`): a request only counts in memory; every 30 seconds one transaction writes the counts (first and last request, number), and once more at shutdown. A restart loses nothing. 20,000 paths at most. Without a database given to the store, the page shows the memory only, as before.
- **What the client received**: a replacement image for `.png`, `.jpg` and `.jpeg` (response 200), an empty response for `.DS_Store` and `Thumbs.db`, a 404 for the rest.
- The files still missing first, by number of requests, then those found again, the latest first; filter by path, 30 rows per page; the files still missing as text (`demandes<TAB>chemin`, by path). "State" column: missing, or found again (date), and for an image whether the phones were told: the `F_RELOAD_FILE_MST` row that names it (extension X25, [themes.md](themes.md#repair-rows-extension-x25)), "within 5 minutes", or "not told" with `BF_PLACEHOLDER_REPAIR=false`. A path requested missing after its return is missing again.
- **Reload of the game files** (extension X23): every `BF_FILES_RELOAD` (10 minutes by default; `0`: by hand only) and with the button "Reload the game files now" (`content.write`, audited): in an S3 bucket, the whole bucket listed again; the names under `content/` indexed again; the missing files found again marked; `server/archive/ai.json` and `server/raids.json` checked (they are also checked every 2 seconds). The section shows the last report (by whom, bucket, names, files found again, errors) and the next automatic reload. MCP tool: `server_reload_files` ([mcp.md](mcp.md)).
- **Stand-ins** (extension X42, [../intended-deviations.md](../intended-deviations.md)): a file put under a missing name so that the game goes on (an empty scene, an empty image, a copy of another file) is served, but its original is still wanted. The server tells them by itself at startup and at each reload: the known fillers by their content, the others by `stand-ins.json`, a file at the top of a root of the game files (`{"files": [{"path": "content/event/name.txt", "sha256": "…", "kind": "copy", "note": "…"}]}`; kinds `copy`, `assembled`, `empty-scene`, `filler-image`, `other`). The admin shows this file and does not write it.
  - A stand-in is listed even when no player asked for its file ("never while it was missing"), between the missing files and those found again: "original wanted", its kind, since when, "declared in stand-ins.json" and the note of the declaration. For an image, the phones are told as for a file found again (X25).
  - Tiles: "Files" counts what is still wanted (missing or served by a stand-in), "Stand-ins" those served. `?state=missing`, `stand-in` or `found` filters the list. The text list holds the files still wanted; a stand-in has a third field, `stand-in:<kind>`.
  - The section "Stand-ins" explains them and lists the declarations no longer used (the original took the place, or the file left: the entry can go) and those the server refused. The report of a reload counts the stand-ins served and the new ones.
  - The original put at the same path makes the row "found again" at the next reload ("in place of a stand-in"). When nobody had asked for the file while it was missing, "The client received" names the stand-in it replaced, not a 404: the phones only ever got that stand-in. A stand-in removed with nothing in its place is missing again.
  - A phone keeps a stand-in it downloaded, script or image. When the original, or another stand-in, takes its place, a repair row of `F_RELOAD_FILE_MST` names the file 5 minutes later, as for a replacement image (X25): the row says "phones told", with the id of the repair row. The phone deletes its copy at its next login and downloads the file again from the launch after that one; with the stock client, a scene that needs the script does not open in between, and a quest whose start scene the account has not played yet can crash the game once ([intended-deviations.md](../intended-deviations.md), X42, limits).
  - Health report: `files.stand_ins`; metric `bf_content_stand_in_files`. The files still missing (`bf_content_missing_paths`, the home page, the to-do list) do not count the stand-ins: something is served.
- **Watched by Prometheus**: `bf_content_missing_paths` (the files still missing, those of this page) and `bf_content_missing_requests_total` (requests for a missing file since startup); the rule `BFMissingFilesRising` fires when 10 more paths are missing than an hour before ([../operations.md](../operations.md), § 3 "Alert rules").
- **Filling a gap**: upload the file at this exact path in the game directory; on a disk (volume) it is served from the next request, in an S3 bucket after the next reload. Stored elsewhere under `content/`, it is found by its name after the next reload. A phone keeps the replacement image it received: once the image is found again, a repair row tells it to delete it (X25); it downloads the real one at its next launch (two launches without the rebuilt client).

## Audit log

| Action | Target | When |
|---|---|---|
| `challenges.raid_room.close` | `raid_room` | closing an abandoned room, or its rejection |
| `players.raid.update` | `player` | correction of the class or of the dawn, or its rejection |
| `players.frontier_gate.reset` | `player` | Frontier Gate reset, or its rejection |
| `overlay.write`, `overlay.delete`, `overlay.reject` | file | rank rewards, event in service, original raids ([overlay.md](overlay.md)) |

## Tests

- `BF_GO_COPY=1 scripts/go.sh test ./internal/admincore/ ./internal/overlay/ ./internal/webadmin/challenges/ ./internal/forge/ ./internal/cache/ ./cmd/bfserver/`: 39 tests of the batch.
  - `internal/admincore` (12): room states, closing and rejection, result kept, derived raid state equal to `raid.LoadRaidUser`, **no raid write during an open run**, classes and worlds; gates, progress and reset (rewards payable again); Frontier Hunter week equal to `RankingJSON`, player and claims; Colosseum season equal to `LivePosition` and to the places archived by `Sync`, Arena and ties, daily tasks and challenges.
  - `internal/overlay` (6): writing rank rewards, real startup on the oracle's data, active event by override (the study); event-in-service file (dry-run verdict, effect, dependency, import by its shape, deletion; unplayable hall rejected in the list, in the dry run and at write time; unreadable file reported then deleted, with version and audit); order of the extension kinds (X6 then X7); **real startups on the oracle's data** (`TestHunterEventLikeBoot`): without a file the last row, with the file the chosen event (quests, grades and point rewards, permits, id announced by `ChallengeBase`, claim paid with its rank rewards), file rejected or deleted the last row, and the dry-run verdict equal to the startup one.
  - `internal/webadmin/challenges` (19): HTTP pages per role, CSRF, sensitive mode, rejections shown next to the field and database unchanged, rank reward editor with and without overlay and its pages, ranking collapsed beyond ten rows, row without a player, metrics summary read from the text of the real registry, missing files (sort, filter, pages, text, escaping); event in service: list, dry-run validation, each rejection next to the field, write, version and audit, conflict, roles, CSRF token missing or wrong, back to the original event, page after a restart (file taken, file rejected), overlay disabled, list pages, "In service" panel read from the loaded tables when those of the next startup differ, unreadable file (page opened, write rejected, deletion through the back-to-original).
  - `internal/forge` (4): strict read of `frontier_hunter.json` (each shape rejection), rejections that depend on the tables (dungeon without a mission and quest outside the dungeon included), ids of `mission.json`, read at startup (nothing without a file: no quests, no `mission_mst`, no archive; outcome and log of a rejection and of a take).
  - `internal/cache` (1): the hook on the oracle's data: the chosen row is open, the others are those of the table, the permits are those of its dungeon, and the missions shown to the hook are those the cache draws these permits from; a missing id leaves the startup identical.
- Original raids (extension X8, 2026-11-12): `TestParseRaids`, `TestLoadRaidsAtBoot` (`internal/forge`); `TestOriginBattles`, `TestRollPartDrops`, `TestPayOriginDrops` (`internal/gme/raid`); `TestRaidsKind`, `TestRaidsLikeBoot` (`internal/overlay`: registry, dry-run verdict, real startups on the oracle's data with the converted bundle); `TestRaidPageOrigin` (`internal/webadmin/challenges`). Browser: `BF_E2E_SCRIPT=docker/e2e/batch_raids.py scripts/web-e2e.sh bf-raids_default`, on a fresh stack with an empty overlay started with `BF_WEB_RESTART=true` (command at the top of the file): import of the bundle in two steps, two controlled restarts, the file's page and the "Raids" page before and after; screenshots `data/web/screens/raids-*.png`.
- Original raid forms (batch AT8a, 2026-11-21):
  - `TestRaidsFileEdit`, `TestRaidsFileBatchBytes` (`internal/overlay`): entry-by-entry read, merge of a quest and of a boss's drops (the other entries keep their bytes), quest or drops emptied that leave the file, emptied file deleted, conflict, ten files the forms do not read; the converted bundle reread and rewritten byte for byte;
  - `TestOriginEditInfo` (`internal/gme/raid`): bosses of a mission and parts by `z_order`, code values equal to what the code serves;
  - `TestRaidContentPages`, `TestRaidGroupForm`, `TestRaidBossForm`, `TestRaidDropsForm`, `TestRaidFormMerge`, `TestRaidFormsOverlayOff` (`internal/webadmin/challenges`): each field rejected next to it without a write, duplicate ids, E24, E41, reader rejection in English on its field (dry-run test replaced: `overlay.SetRaidsSourceForTest`), dry-run validation, write (version, audit, pending), reread, identical content, copy of a group, conflict, removals up to the file's deletion, boss with the code values then given back to the code, drops (more rows, emptied rows), merge that keeps the other quests and the other bosses' drops byte for byte, unreadable file, reader, overlay disabled;
  - `TestRaidFormLikeBoot` (`internal/webadmin/challenges`, oracle data): a quest's route written from the code values then a modified group, a boss (ATK changed) and a drop written by the forms and validated by the real reader (a missing AI rejected by the dry-run test); at the next startup, `RouteBattle` serves the modified group, `BossBattle` the written ATK, and the run pays the written drop.
- PostgreSQL: `-tags bfpgtest` on the three packages, and `TestPostgresInventory` of `internal/db` for the batch's SQL ([../postgresql.md](../postgresql.md)).
- Browser: `BF_E2E_SCRIPT=docker/e2e/w13.py scripts/web-e2e.sh bf-w13_default`, on a stack whose database is a copy of the oracle's where four test players are placed (one room in the lobby, one abandoned, one in a run; a Frontier Gate played; service this week). The walkthrough closes the abandoned room, corrects a player, resets their Frontier Gate, writes a rank reward, chooses a Frontier Hunter event (rejection next to the field, dry-run validation, write, back to the original event), and checks that the server refuses (409) to close the room in a run and to correct the engaged player, even through a forged submission. Pages at 375, 768 and 1,280 px, without horizontal scrolling, height recorded at 375 px, axe-core without a serious violation. Screenshots in `data/web/screens/w13-*` (outside git). `BF_E2E_ONLY=event` plays only the login and the event in service, on a fresh stack without the test players (screenshots `w13-fh-*`).
- Arena bots (extension X27, 2026-12-12): `TestParseArenaBots`, `TestArenaBotsReload` (`internal/forge`); `TestArenaGeneratedBotOracle` (`internal/gme/challenge`, oracle data); `TestArenaGeneratedBotsFallBack` (`internal/gme/handlers/challenge`); `TestArenaBotsChange` (`internal/overlay`: registry, dry run, effects, write, state, import by shape); `TestArenaBotsPanel`, `TestArenaBotsPanelWithoutOverlay` (`internal/webadmin/challenges`: panel, dry run, rejections next to their field, write, audit, conflict, reader, back to the npc_mst bots, overlay disabled).

- Without any table of the game: `TestNoGameData` (every page, owner and viewer, with and without the overlay).
- Guided pages (December 2026): `TestRankLot` (the kinds of reward), `TestHunterPlan`, `TestHunterPlanRestart` (scheduled with the automatic restart), `TestHunterPlanNow`, `TestHunterPlanWithoutOverlay`, `TestReadableRewards`, `TestArenaBotModels` (`internal/webadmin/challenges`); `internal/diag/challenges_test.go`; `tools_diag_challenges_test.go` (`internal/mcpadmin`).

## Limits

- What no page can change, and says so: the floors and rewards of the Frontier Gate (also written in the client), the monthly season and the gems of the Colosseum, the daily tasks (drawn from the date), a calendar for the raids and a season for the Arena (the game has none).
- The battles of the Frontier Hunter events 75 to 97 are rebuilt ones that share the same enemies: their pictures are the same.

- A Frontier Gate reset is not rejected during an open battle: the page warns, and the audit line records the battle. The game copes with it: with no run, `MissionEnd` records and pays nothing for the Frontier Gate, and `FrontierGateEnd` returns an empty summary. What that battle would have brought to the run is lost for the player.
- Forcing an occupied raid room closed and changing a ranking are not offered.
- The metrics belong to the process: with several instances, each admin sees only its own. The record of the missing files is shared through the database since X24, but each instance only finds again the files its own storage serves.
- Event in service: played on the emulator on 2026-11-12 with event 60 ([acceptance.md](acceptance.md)). The hall opens, the rewards page receives `frohunId=60`, a quest plays through to the score: the client does not require the open event to be the last row. Switching events mid-week does mix the service of both events into the week's total (seen when going back to event 97).
- The dry-run verdict of the event in service reads `mission.json` (57 MiB) on its first request, then keeps it as long as the file does not change.
