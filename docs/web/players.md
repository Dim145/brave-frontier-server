# Players (batch W4)

The "Players" module of the web admin ([../web.md](../web.md)): list and search, tabbed player page, audited changes, `bf-player/1` export and deletion. All writes go through `internal/admincore`: a short transaction, the game's write lock taken first (`gme.KTakeWriteLock`), the audit row written in the same transaction. A rejection (bound, unknown player, state) writes nothing and is recorded in the log (`refused`).

## Pages

| Route | Permission | Role |
|---|---|---|
| `GET /players` | view | list: search by name, id, Friend ID (spaces allowed), username, gumi id; filters level, active since (24 h, 7 d, 30 d), with username, Sandbox; without a search, the most recently active first; 50 per page; number of players online |
| `GET /players/{id}[/{onglet}]` | view (log: `journal`) | player page: summary, currencies and counters, units (batch W5, [units.md](units.md)), items and inventories, gifts, adventure, account, Shop purchases (batch B2, [shop.md](shop.md#11-the-admin): the last 100 purchases, their cost, their contents, the state of their gifts), Log; one address per tab |
| `POST /players/{id}/{monnaies,compteurs,niveau,exp,energie,nom,objets,inventaire,cadeaux,cadeaux/{pid}/remove,compte/mot-de-passe,compte/pseudo,compte/supprimer,session}` | `players.write` | writes; success: redirect and message; rejection: the player page with the message, fields kept |
| `GET POST /players/{id}/give` | `players.write` | the composer "Give…": filled in by the query (`kind=gems\|zel\|karma\|unit\|item`, `count`, `unit_id`, `item_id`, `text`); `op=check` reads back, `op=send` sends |
| `POST /players/{id}/undo` | `players.write` | undo of a write (`entry`), see below |
| `POST /players/{id}/export` | `players.export`, re-authentication | file `bf-player-<id>-<YYYYMMDD-hhmmss>.json` |
| `GET POST /players/{id}/delete` | `players.delete` (owner), re-authentication for the POST | deletion page, then deletion |

The search (`/search`) now leads to the page of each player found.

## From the complaint to the repair

The sheet follows the operator's path: who the player is, what they complain about, what the server knows of it, the repair, and what it changed.

**Identity card** (`identity.go`, every page; short outside the Summary): picture of the leader of the active squad, level with the EXP of the tier, energy, balances with the game's icons, ids to copy, username, registration, last login and streak (`admincore.PlayerLogins`; a streak not continued yesterday or today is not shown). The band says **what the player is doing, in words**: "Online, in a fight: *mission*, for 4 min", "Last seen 3 days ago", "Never seen on this server". Online: a game request less than 5 minutes ago (`admincore.PlayerActivity`).

**Tabs**: Summary (overview, currencies and counters, log), Units, Bag, Gifts and login (gifts, account and device, shop purchases), Adventure. The addresses of the former tabs are unchanged; a group with several pages shows them on a second row.

**"What is happening?"** (`diagnosis.go`): `GET /players/{id}?complaint=missing_gift|lost_unit|stuck|cannot_login`, plain links. The page runs `diag.PlayerDiagnose`, the function of the MCP tool `player_diagnose`, and words each finding from its `Code` and `Facts`; the English `Text` of a finding is never shown. A code added to `internal/diag` needs its sentence in `module.finding` (until then the page shows the code). A lost unit can be named (`unit_id`, or `unit_id_q`: id or exact name). Each finding carries its repair: a link, the composer filled in (one button per reward of a missed campaign), or "End the session". The repairs that write are only shown to `players.write`. Units sold, fused or evolved leave no trace in the database: the page says so.

**"Give…"** (`give.go`): gems, zel, karma, a unit (10 at most) or an item, always through the Presents box, with a word for the player. On the card the script `sheet.js` writes the sentence live and sends at once; without script the button leads to `/players/{id}/give`, which reads the sentence back before sending. What was changed after the sentence was read is read again, not sent. An input error keeps what was typed. The detailed forms (direct gifts, keys, medals, unit settings, balances) stay on their pages, linked from the composer.

**Receipt and undo** (`receipt.go`): a write redirects with `?ok=<code>&entry=<audit id>`. The page reads that entry, only for the account that wrote it, and shows what changed (before and after), by whom, when, why.

| Write | Undo (`POST /players/{id}/undo`, `entry`) |
|---|---|
| currencies | the inverse amounts, through `ChangeCurrency`, with the reason "undo of log entry N"; refused when already undone, or when the balance no longer allows it in full (part of it was spent) |
| gifts and units sent to the Presents box | the presents are taken back (`DeleteGift`) while none is claimed |
| everything else | none: the receipt says why |

Gifts are named as the game does, with their picture: tickets, selectors, arms, keys and medals too (`admincore.GiftName`). The Log says first what happened; the code of the action comes under it.

An undo is an ordinary audited change; it cannot itself be undone from its receipt. Only the player's 100 latest entries can be undone.

**"When will they see it?"**: the effect scale, from what the player is doing now (not in the game or in a fight: at their next login). When ending the session makes it sooner, the button is there with its cost ("Their fight in progress will be lost").

On the pages that write directly, a player online or in battle still triggers a warning: their own writes (squads, items, locks) can overwrite the admin's.

## Writes and bounds

| Action (`audit`) | Function | Bounds and rules |
|---|---|---|
| currencies (`players.currencies.update`) | `ChangeCurrency` (batch W2) | gems 9,999, zel and karma 99,999,999; an addition never lowers a balance already above |
| counters (`players.counters.update`) | `ChangeCounters` | honor 999,999; summon tickets 99; Colosseum tickets `max_colosseum_ticket`; purchased unit slots `max_unit_count − 400` and never below the units owned; item storage slots `max_warehouse_count` and never below the occupied stacks |
| level (`players.level.update`) | `SetLevel` | 1 to `min(max_team_lv, lignes de la table des niveaux)`; EXP in `[0, EXP of the next tier[`, 0 at the cap; energy is not touched |
| EXP (`players.level.update`) | `AddExp` | through `gme.LevelUp` (the MissionEnd loop, moved to `internal/gme/player_level.go`); a level-up refills energy (beyond the maximum) and the arena orbs, as after a battle; the level 999 race does not count a level-up from the admin |
| energy (`players.energy.refill`) | `RefillEnergy` | the full amount for the level, timer cleared (`gme.UserEnergy.Refresh`) |
| name (`players.name.update`) | `RenamePlayer` | rule of `AcceptableHandleName` (1 to 8 visible characters); a name that `SanitizeHandleName` would modify is rejected |
| items (`players.items.update`) | `ChangeItem` | item present in `item_mst`; 9,999 per item; addition through `gme.AddUserItem`, removal through an update (stack removed at 0), then `gme.SyncWarehouse` in the same transaction; equipped spheres excluded |
| inventories (`players.inventory.update`) | `ChangeHolding` | key ≤ its `possession_limit`, medals 9,999, tokens 999,999 (known to `event_token_mst`), V2 tickets and selectors 99 (known to the tables), Summoner SP 99,999; the row is set to the value, never deleted (a V2 ticket at 0 keeps its row) |
| gifts (`players.gift.send`, `.retrait`) | `SendGift`, `DeleteGift` (batch W2) | the Presents box, claimed in game |
| username account (`players.account.*`) | `SetAccountPassword`, `RenameAccount`, `DeleteAccount` (batch W2) | password given or generated (shown once, never logged) |
| end of session (`players.session.end`) | `EndSession` | `gumi_live_users.token_hash` set to NULL (the precedent of `transfer.go`) |

**Items (Q11).** The form first offers the Presents box (addition only; type 4, 5 or 7 depending on `item_type`), then the direct change. Battle items, the Grand Quest and the raid are shown separately and never modified.

**Units.** Filterable list, gift (Presents box or direct), change and deletion: batch W5, [units.md](units.md).

## Export `bf-player/1`

Manager or owner, password re-entered less than 10 minutes ago. One transaction (game lock taken: a consistent snapshot) reads all the player's rows and writes the audit row `players.export`; without it, nothing comes out.

```json
{"format": "bf-player/1", "exported_at": "2026-11-09T12:00:00Z", "server_commit": "a1b2c3d",
 "schema": {"migrations": 124, "extensions": 9},
 "player": {"id": "u5Tq8Lm2", "username": "Alice", "friend_id": "271828182", "level": "87", "gumi_user_id": "…"},
 "values": "texte, tel que la base le rend ; null pour NULL ; *** : secret masqué",
 "masked": ["claim_vid_hash", "code_hash", "device_hint_key", "device_key", "from_token_hash", "password", "password_hash", "token_hash", "vid_hash"],
 "tables": {"user_info": [{"id": "u5Tq8Lm2", "gems": "9120", "…": "…"}], "user_units": [], "…": []}}
```

The tables (`playerTables` in `internal/admincore/players_export.go`): `user_info`, the device, the username account and its tokens, all the `user_*` tables, the player's `raid_*` tables, the two-sided tables (friends, gifts, help loans, guild requests, raid blocks: the rows where they appear on one side or the other), the Arena and Colosseum battles, the level 999 race, the transfers and the campaign deliveries, the push registration, the guild and guild raid tables (the player's rows, and those of the guild and rooms they lead). Every table classified as player data in `internal/contentexport/tables.go` must be there, deleted or kept with a reason (`TestEveryPlayerTableHandled`). Import (restore) does not exist: it will come later, upon decision.

## Deletion (Q12)

Owner only, password re-entered, player id typed to confirm, **a successful export less than an hour old** (audit log), otherwise rejection (`export_required`). The page shows the rows table by table and what happens to them.

1. The guild is left through the game (`social.LeaveGuild`, its transaction: a Guild Master hands over to the highest rank, then the longest standing member, or dissolves the guild when no other player is in it).
2. One transaction: open raid rooms left (`raid.LeaveRoom`: the room passes to another member or closes), guild raid rooms left (`guildraid.RemovePlayer`: same rule, but an empty room with recorded battles stays, its score counts for the other guilds), the research, guardians and contributions of a guild the departure dissolved deleted, mission help chosen by others reset (`reinforce_user_id`), rows deleted table by table, device session closed and its row kept (the device creates a new player at the next launch) or deleted, as chosen, `user_info` last, audit row `players.delete` (rows per table, guild, rooms, device, reason).

Remaining: the transfer traces (`account_transfers`, `transfer_device_claims`), the place in the level 999 race (the others' places do not move), the Arena and Colosseum battles where they defended (others' history), the closed raid rooms they were the master of (with their missions, bosses and kill counts), the guild raid battle log (match scores), the gift campaign deliveries, the audit log.

## Checks

- `BF_GO_COPY=1 scripts/go.sh test ./cmd/... ./internal/...`, `vet`, `gofmt`: `internal/admincore/players_w4_test.go` (bounds and rejections without effect, audit, level loop, energy, items and item storage, inventories, filters, export without secrets, deletion: no row of the player outside traces, other players intact); `internal/webadmin/players` (pages, writes, rejections, permissions per role, export, deletion); `internal/gme` (`TestLevelUp`, moved).
- From the complaint to the repair: `internal/webadmin/players/guide_test.go` (four complaints with and without findings, composer, receipt, undo and its refusals, online player, tabs).
- PostgreSQL: `TestPostgresInventory` and `-tags bfpgtest` on `admincore`, `webadmin/players`.
- bfdiff with switches disabled: 999/999 (`levelUp` moved without change).
- Browser: `BF_E2E_SCRIPT=docker/e2e/w4.py scripts/web-e2e.sh bf-w4_default`, screenshots `data/web/screens/w4-*`.
