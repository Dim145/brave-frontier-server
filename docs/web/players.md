# Players (batch W4)

The "Players" module of the web admin ([../web.md](../web.md)): list and search, tabbed player page, audited changes, `bf-player/1` export and deletion. All writes go through `internal/admincore`: a short transaction, the game's write lock taken first (`gme.KTakeWriteLock`), the audit row written in the same transaction. A rejection (bound, unknown player, state) writes nothing and is recorded in the log (`refused`).

## Pages

| Route | Permission | Role |
|---|---|---|
| `GET /players` | view | list: search by name, id, Friend ID (spaces allowed), username, gumi id; filters level, active since (24 h, 7 d, 30 d), with username, Sandbox; without a search, the most recently active first; 50 per page; number of players online |
| `GET /players/{id}[/{onglet}]` | view (log: `journal`) | player page: Summary, Currencies and counters, Units (batch W5, [units.md](units.md)), Items and inventories, Gifts, Progress, Account, Shop purchases (batch B2, [shop.md](shop.md#11-the-admin): the last 100 purchases, their cost, their contents, the state of their gifts), Log; one address per tab |
| `POST /players/{id}/{monnaies,compteurs,niveau,exp,energie,nom,objets,inventaire,cadeaux,cadeaux/{pid}/remove,compte/mot-de-passe,compte/pseudo,compte/supprimer,session}` | `players.write` | writes; success: redirect and message; rejection: the player page with the message, fields kept |
| `POST /players/{id}/export` | `players.export`, re-authentication | file `bf-player-<id>-<YYYYMMDD-hhmmss>.json` |
| `GET POST /players/{id}/delete` | `players.delete` (owner), re-authentication for the POST | deletion page, then deletion |

The search (`/search`) now leads to the page of each player found.

**Player page header**: name, online (a game request less than 5 minutes ago, `admincore.PlayerActivity`) or last activity, open battle (`open_mission_id`), Sandbox, tutorial; id, Friend ID, gumi account, username; level, EXP of the tier, energy derived as the game does, game session. On the tabs that write, a player online or in battle triggers a warning: their own writes (squads, items, locks) can overwrite the admin's, what is not in the squad header only reaches them at the next launch, and ending the session is offered (it loses an open battle).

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
- PostgreSQL: `TestPostgresInventory` and `-tags bfpgtest` on `admincore`, `webadmin/players`.
- bfdiff with switches disabled: 999/999 (`levelUp` moved without change).
- Browser: `BF_E2E_SCRIPT=docker/e2e/w4.py scripts/web-e2e.sh bf-w4_default`, screenshots `data/web/screens/w4-*`.
