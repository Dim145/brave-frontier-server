# Guild raids ("Guild Events")

Go extension (X18, [intended-deviations.md](intended-deviations.md#x18-guild-raids-pusher-compatible-real-time-hub-batch-r0-2026-11-21)).

The original mode (gumi, 2016 to 2021) was never served by the C++ server. The server serves it in batches (R0 to R10, study § 9). This document describes what is done.

## Batch status

| Batch | Content | Status |
|---|---|---|
| R0 | proof: real-time hub, Pusher key, fixed client, minimal `GuildRaidInfo` | done (2026-11-21) |
| R1 | production hub: key kept in the database, per-address limit, metrics, subscription log | done (2026-11-21) |
| R2 | patched APK: `patch-apk.sh --raids` (classes.dex fixed by `scripts/raids/dex.py`) | done (2026-11-21) |
| R3 | guild research center: guild skills (zel and karma donations, 4 h windows, tokens), guild guardians and their tables; data `server/guild_raid.json` (§ 6) | done (2026-11-21); bonus offers and the effect of skills on gains remain |
| R4 | seasons and matches scheduled in the database, phase computed by the server, full `GuildRaidInfo` (clock, seasons, season table, difficulties); provisional settings of batch R0 removed (§ 7) | done (2026-11-21); scheduling goes through the database until batch R10 (admin); map, points and routes in batch R6 |
| R5 | rooms: hall, opening by an officer, entry and exit, kick, boss and outpost guardians, squads (§ 8) | done (2026-11-22); the camp (`GuildCamp`) and entry onto the map in batch R6 |
| R6 | map: entry, camp, departure, march (extension `GuilldBattleMove`), action cost, battle state (outposts, boss), minimal ghost opponent, chat log (extension); map 801 in the data (§ 9) | done (2026-11-22): scrolling, march from the camp to the boss seen on the emulator |
| R7 | map battles: start, progress, end, BCP, ghost enemy boss, its HP and its lives (§ 10) | done (2026-11-22): battle against the boss won on the emulator; `GRGuardianDetail` remains |
| R8 | AP recovery, outposts (monsters, capture, bonus), squad HP, rest and revival, ranking and results, objectives, chests through the Presents box (§ 11) | done (2026-11-23) |
| R9 | opponent: pairing of the guilds of a match, or ghost; boss and outpost defenders of the opposing room, outpost recharge, opposing score and results (§ 12) | done (2026-11-22) |
| R10 | admin: "Guild raids" module (generated seasons, opponent, removal, data reload) and MCP tools (§ 13, [web/guild-raids.md](web/guild-raids.md)) | done (2026-11-22); the browser walkthrough, a test of the MCP tools and the `bfdiff` regression (disk) remain |

## 1. Disabling or enabling

| Variable | Default | Role |
|---|---|---|
| `BF_GUILD_RAID` | `false` | Enables the mode. Disabled: no hub, no Pusher key, `GuildRaidInfo` rejects (E26); the responses are the previous ones, byte for byte. |
| `BF_GUILD_RAID_KEY` | kept in the database | Secret for the channels and signatures (at least 16 characters). Without it, a random key created at first startup and kept in `guild_raid_state` (`hub_key`): channels and signatures survive restarts. Setting it serves several instances, or a fresh database that must keep the same channels. |
| `server/guild_raid.json` (overlay) | absent | The data of the mode (§ 6), read at startup when the mode is enabled. Absent or rejected: the research center stays empty (empty body of the C++ server), with a warning in the log. |

The disabled mode costs nothing: no goroutine, no listener, no table.

## 2. The fixed client

The original client opens its Pusher WebSocket on `wss://ws.pusherapp.com:443`, hard-coded in the Java library; everything else (key, authentication address, channel, event) already comes from our server (study § 4). The fix:

- **WebSocket to the API host**: `BraveFrontierPusher.initialize` takes the host, the port and the scheme (`http` → `ws`, `https` → `wss`) from the authentication address the game builds (`<scheme>://<API host>/bf/pusher/pres-auth.php`);
- **the signal**: `BraveFrontierJNI.getDeviceModel()` appends **`_bfrt1`** to the device name (`iN7buP0j`), sent in the header of every game request.

Why this signal (maintainer decision 7, left to the batch):
- it goes through a Java method that both clients (Gradle and patched APK) can change without native code;
- it travels in **every** request, so in `Initialize`, `UserInfo` and `GuildRaidInfo` themselves: the decision is made request by request, without state;
- the server did not read this field (no side effect);
- `1` is the contract version: a protocol change will take `_bfrt2`.

A client without the suffix never receives the key: it would reach the real Pusher service (forbidden).

Clients:
- **Gradle client** (the client repository): `BraveFrontierPusher.pointToApiHost` and the suffix in `getDeviceModel`. Since 2026-12-06 it uses pusher-java-client 2.4.4 (`setHost`, `setWsPort`, `setWssPort`, `setUseTLS`; 1.6.0 before, with `setEncrypted`), and behind an HTTPS server whose certificate comes from a private authority, the WebSocket and the presence authentication trust the authority the player entered on the server screen (`com.pusher.client.PrivateCaPusher`, `PrivateCaAuthorizer`).
  - **Seen on an emulator on 2026-12-06** (throwaway device and stack): over `ws` and over `wss` through a TLS proxy with a private authority, the link connects, the presence authentication answers 200 and chat messages go both ways; with a certificate that does not name the host, or without the authority entered, the link fails (and so does the game's own connection).
  - A chat message as the game sends it: event `client-guildraid` on the channel `presence-gr-1-<token>`, with `data` as a **JSON string** holding `user_id`, `action_type` (2101 for a chat message) and `action_data` (`message`, `h_id`);
- **patched APK** (`patch-apk.sh --raids`, combinable with all other options): `scripts/raids/dex.py` decompiles `classes.dex` (baksmali 2.5.2 from the tools image), applies three fixes and recompiles it in the original's format 035:
  - `PusherOptions.bfServer(hôte, port, tls)` sets its private fields (ProGuard removed `setHost` and the other settings);
  - `BraveFrontierPusher.initialize` keeps the authentication address and calls, right after `setAuthorizer`, `bfPointToApiHost`, which extracts host, port and scheme from it;
  - `BraveFrontierJNI.getDeviceModel` appends `_bfrt1`.
  Each anchor point is checked: any other `classes.dex` is rejected. Without `--raids`, the APK is the previous one, byte for byte.

## 3. The server

### 3.1 Key and entry into the mode

- `Initialize` and `UserInfo`: the login block carries the application key `bfguildraid1` in `32k0ahkD` (empty in the C++ server) when the mode is enabled and the request carries the signal (`internal/gme/handlers/boot/guild_raid_key.go`).
- `GuildRaidInfo` (`Ie01B83k`, "Guild Events" button): mode disabled or client without signal, the E26 rejection; player without a guild, the same rejection; otherwise the round clock (`Nebq4d8x`), the seasons (`mK6fd7L7`) and the player state (`IG8atK9y`: room, **channel**, **event**). Since batch R4: the current round of a scheduled season (§ 7); outside a season, the same rejection.

### 3.2 The real-time hub (`internal/realtime`)

On the game port, before any other path:
- `GET /app/<key>`: the WebSocket (Pusher protocols 5 and 7);
- `POST /bf/pusher/pres-auth.php`: authentication for a presence channel (form `socket_id`, `channel_name`, `auth_key`, `user_id`, `user_name`).

What it serves: `pusher:connection_established`, signed `pusher:subscribe` (HMAC-SHA256 of "socket:channel:data", as Pusher does), `pusher_internal:subscription_succeeded`, `member_added`, `member_removed`, relaying of `client-…` events to the other members, `pusher:ping`/`pong`, and server events (`Hub.Publish`). The `data` field always goes to the client as a JSON string (pusher-java converts it to `String` without checking); a client event received as an object is turned back into a string, as Pusher does.

Checks:
- channel: `presence-gr-<guild>-<token>`, the token is an HMAC of the guild (`BF_GUILD_RAID_KEY`): only a member who received `GuildRaidInfo` knows it;
- authentication: the socket must be open, the channel authentic, and `user_id` a member of that guild (`user_guild_members`). `user_id` comes from the client: a member can pose as another member of their guild, not as an outsider. The channel token is fixed for a guild (it does not change when a member leaves or is expelled): a former member who kept the channel name can still subscribe by naming a current member (review RT-2, left open);
- signature from another socket: rejected (4009); subscription without a valid signature: rejected;
- limits: 10 KiB per message, 4 channels per connection, 100 members per channel, 2,000 connections, 32 per address (the client's, behind the proxies of `BF_WEB_TRUSTED_PROXIES`; an IPv6 address counts for its /64, `web.RateKey`), 10 client events per second per connection, send queue of 128 messages (client too slow: disconnected, pusher-java reconnects every 5 s);
- a connection silent for more than 240 s (two activity timeouts) is closed;
- log: each subscription (`realtime: abonnement`, channel without its token, player, members) and each rejection; a channel's token is never written.

### 3.3 Operations (batch R1)

- Metrics (`/metrics` of the operations listener, `docs/operations.md`): `bf_guild_raid_connections`, `bf_guild_raid_channels` (gauges), `bf_guild_raid_subscriptions_total`, `bf_guild_raid_refused_total` (rejected connections and subscriptions), `bf_guild_raid_messages_total` (relayed events and server messages), `bf_guild_raid_dropped_events_total` (client events the relay rule of § 3.4 dropped), cumulated since startup. The two hub paths have their own route label; the duration of a `/app/…` request is that of the WebSocket connection.
- Shutdown: the WebSockets are closed (1001, "server shutdown"); pusher-java reconnects by itself on restart and requests its subscriptions again.
- Database: table `guild_raid_state` (extension migration `21112026_GuildRaidState`), classified as "state" (`internal/contentexport`).

Client events can be forged: the server trusts them only for display; the raid state (later batches) comes from the game requests.

### 3.4 Game messages on the channel

A single event (`client-guildraid`), dispatched by `action_type` (study § 4.3): 2101 chat, 2201 movement, 2205 boss damage (sent by the clients), 2301 map announcement, 2401 phase score, 2402 quest announcement (sent by the server, batches R6 to R8).

**What the hub relays** (`internal/gme/guildraid/relay.go`, `AcceptClientEvent`, the hub's `OnClientEvent`). The game reads a relayed event without checking it: a chat message without its `h_id` makes the receiving client crash (`PusherInterface::actionChat`, seen on the emulator on 2026-12-06), and a member could send the others a map announcement or a score. A member's event reaches the other members only if a game client sends it, in the form the handlers read; anything else is dropped without an answer, and the sender stays connected:

| `action_type` | Relayed if |
|---|---|
| 2101 chat | `user_id` is the sender's presence id; `action_data` holds the strings `message` (2,000 bytes at most) and `h_id` (not empty, 64 bytes at most) |
| 2201 movement | `action_data` holds `point_from` and `point_to` |
| 2205 boss damage | `action_data` holds `eventType` and `params` |
| 2301, 2401, 2402 | never: the server sends them (`Hub.Publish`, not subject to this rule) |
| any other | never: the client ignores an `action_type` it does not know |

In every case the event is `client-guildraid` and its `data` a JSON object (sent as an object or as a JSON string) with an integer `action_type` and an object `action_data`. The fields of 2201 and 2205 are checked for presence only: their names come from the client's code, and no event of these two kinds has been read on the wire yet. Test: `TestAcceptClientEvent`. A dropped event is counted (`bf_guild_raid_dropped_events_total`) and logged at debug level (`realtime: client event not relayed`, with its channel, its player and its size, never its content); its sender is told nothing. **Seen on an emulator on 2026-12-06** (throwaway device and stack, a scripted second member of the channel): the phone's chat reaches the other member; a well-formed chat from the other member is shown on the phone; a chat without `h_id` (as a JSON string or as an object), a chat sent in the phone's name and the actions 2301, 2401 and 2402 sent by a member are dropped (the counter goes from 0 to 6, nothing reaches the phone, the game keeps running). Not seen: 2201 and 2205. The client sent neither in that run: a march on the map only called `GuilldBattleMove`, and no boss battle was reachable. Their fields stay as read in the client's code.

## 4. Tests

- Tests: `internal/realtime` (`TestHubPresenceAndClientEvents`, `TestHubRefusals`, `TestHubRelayRule`: real WebSocket against an `httptest.Server`), `internal/gme/guildraid` (signal, channels, response), `internal/gme/handlers/social` (`TestGuildRaidInfoMode`: disabled, client without signal, without guild, served; `TestGuildResearch`: research center disabled, served, donations, limit, level-up, reset, summon, cap; `TestGuildResearchWindow`; `TestGuildRaidContentFile`: the generated file is accepted, wrong files rejected), `internal/gme/guildraid` (`TestSeasonPhases`: the seven phases and the remaining times of a two-match season). On PostgreSQL: SQL inventory (`internal/db -run Postgres`) and `internal/gme/handlers/social`, `internal/gme/guildraid` with `-tags bfpgtest`, green (2026-11-21).
- Emulator: see the report of batch R0 below.
- `bfdiff` regression, disabled mode (C++ switches disabled, empty overlay), stack `bf-gr` (image "HEAD + batch R0"): **998/999** on 2026-11-21, the only difference is `GuildRaidInfo` (E26) in `l5-guilds` (`data/diff/gr/passe-r0-172130`). Batches R3 and R4 (2026-11-21, 22:29 and 23:04): 912/999, **the same differing steps as an image of HEAD alone** run at 22:35 (`passe-head-223551`, `passe-r3-222935`, `passe-r4-230440`): the guild raids add no difference. The 86 more than in batch R0 are due to the time of the run (remaining event times shifted by 8 h, dated texts: the game-day time zone, E44, missing from HEAD). Batch R5 (2026-11-22, 01:47 UTC), usual method (`data/diff/tz/tout.sh sqlite`, oracle and server in `TZ=Etc/GMT+8`, full tree): 963/999 (`data/diff/tz/sqlite/passe-024720`); besides E26, the 35 differences are dates, at a time when the UTC date and the UTC−8 date differ (between 00:00 and 08:00 UTC): guild founding date (`o94cnA8P`: the oracle "2026-11-22", the Go server "2026-11-21") and a flag of the squad summary (`EfinBo65`). None touches the guild raids (disabled mode); the 21:57 UTC run of the full tree gave 998/999.

## 5. Report of batch R0 (2026-11-21)

**The proof holds.** Stack `bf-r0` (image "HEAD + batch R0", copy of the `bf-dev` database, `BF_GUILD_RAID=true`), AVD `bf-raid` (port 5558, separate from the other sessions' emulators), fixed Gradle client (package `sg.gumi.bravefrontgrd`), account "Ada" bound to this phone and put in guild 1 **of the copy**. `bf-dev` was not touched.

| Step | Seen |
|---|---|
| Login | `UserInfo` gives the key; no crash |
| Guild › Guild Events, `PREP` | tutorial `guild_tut_02`, then the raids scene: "Preparation", "Round No. 1-3", "Not in a room"; Raid Map greyed out, Raid Lobby and Rankings active |
| Pusher | `BraveFrontierPusher: Connection state changed from [CONNECTING] to [CONNECTED]`: the WebSocket of the Gradle client (pusher-java-client 1.6.0) is on our side |
| `BATTLE`, room 1 | "Raid Battle", Raid Map active; the remaining time correct (7:59:48) |
| Raid Map | `GuildRaidRoomBattleStart` (empty body), then `POST /bf/pusher/pres-auth.php` 200, signed subscription; the phone sees two members ("pusher userSubscribed" ×2: itself and the bot), the bot sees `member_added` "Ada" |
| Map | `GuildRaidFieldScene::GuildRaidFieldScene(int)+1060`: `CCObject::retain()` on a null pointer (SIGSEGV). Expected: the map tables are not served (batches R4 and R6) |

Second member: a scripted Pusher client (`data/dev/raids-guilde/bot`, outside git) on the stack's network, member of the guild in the copy. The chat only shows on the map and in battle (`GameScene::initSGChatUI`, called by `GuildRaidFieldScene` and `MissionScene`): it will be checked in batch R6.

Learned along the way:
- **`ka8D1i0b` and `d3B6aKl3` are durations**, not times (§ 3.1 and `guildraid.Round`): a Unix time there displayed "Phase Ends In 498736:15:05";
- the subscription rejection (wrong channel, player outside the guild, unknown socket) returns 403; seen with the bot;
- pusher-java-client 1.6.0 connects without any particular origin or protocol setting.

Remaining for R1: hub key kept in the database (without `BF_GUILD_RAID_KEY`, a restart changes the channels), metrics, WebSocket connections outside the request duration measurements, subscription log.

## 6. Research center and guardians (batch R3)

### 6.1 The data: `server/guild_raid.json`

Generated by `scripts/raids/content.py` (Docker: `bf-tools:phase0`) from the wiki dump (`data/dev/raids-guilde/wiki_guild.xml`, outside git), stored in the layer `data/game/couches/raids-guilde-2026-11-21/server/guild_raid.json` and placed in the overlay (`<balance_root>/server/guild_raid.json`). Read once at startup (`guildraid.LoadContent`), strictly (`"format": 1`, unknown key rejected, 4 MiB at most, references checked). No game data is in git: the script reads the wiki in `data/` and writes only invented figures.

| Part | Source |
|---|---|
| Guild skills (Zel, Karma, EXP, Summoner EXP Boost; 20 levels: zel, karma, guild level, effect) | wiki, "Guild" page |
| Donations: 15,000 zel or 5,000 karma per donation, 75,000 zel and 25,000 karma per 4 h window, 5 tokens per donation | wiki |
| Guardian ids (groups 80101 to 80603, parts 8910101 to 8960103), skills (81/82/83…, groups 91/92/93…), passives 5001 to 5012 | game dictionary `sgtext_GUILDTEXT`: the client already has their names and descriptions |
| Thumbnails `unit/img/guild_guardian_ills_thum_80<e>0<v>.png`, animations `unit_sam/guardian_89<e>0101` | game files (already served) |
| Stats, levels, resistances, summon cost, reset (3 gems), bonus chances | invented (marked in the script) |

### 6.2 What the client shows and what the server serves

Mode enabled and data in service, for a guild member (the client does not need the Pusher fix for this screen):

| Request | Response |
|---|---|
| `GuildResearchInfo` (`0Dl4rdsn`, entering the center) | tables (`fDLao3cs` skills, `d3gaby8a` windows, `BgawIieF` rates, ten guardian tables, `5MJd7t6F` animation files), state (`dag38b71` guild skills, `by8ad3ga` player's donations in the window, `m67Di3wq`/`m3hq3kLc` guardians, `FxewAaR2`, `asl26Gjz`), squad summary, members with their contribution points (`9SVsdnwl`) |
| `GuildUpgradeCont` (`38bad198`): a donation of zel (`1ZF3zLrC` = 1) or karma (2) to a skill | the donation is taken, counted in the window, adds its points and its tokens; the skill gains a level when the required zel and karma are both reached (the excess carries over to the next) |
| `GuildGuardianSummonContribute` (`yDDcC0vW`) | the same toward the summon of the next guardian (first missing element); **the 2.19.6 client no longer has a button to get there** (`layout_guild_research_top.csv` places `guardian_research_button`, `GuildResearchTopScene::setLayout` does not create it) |
| `GuildUpgrade` (`a38B82bG`) | reset of the player's donations in the window, in exchange for the window's gems |

What had to be known about the client (found in `libgame.so`, seen on the emulator):
- **the level sent is the one UNDER RESEARCH** (acquired + 1): the list reads the row of that level (its cost) and describes the acquired one as "level − 1" (`GUILD_MEMBER_SKILL_LV_0_DESC` when nothing is acquired);
- **the donation limits are amounts**: the client refuses if donated + donation > limit (`GuildResearchDetailScene::touchBegan`);
- **a guardian is available only if `iXvbWEyO` is 0** (`GuildGuardianGroupInfoList::getAvailableCount`); otherwise the list stays empty;
- skill slots of a part: `1:L,2:M,3:H` (light, medium, heavy).

A guild receives its six guardians (one per element) on its first visit to the center: with no summon button, it is the only way to get any.

### 6.3 Database

Extension migration `21112026_GuildResearch`: `guild_research` (a guild's progress per research), `guild_research_user` (zel and karma given by a player in the current window), `guild_guardians` (a guild's guardians), `guild_member_cp` (a member's contribution points). All four are player data for the export (`internal/contentexport/tables.go`).

### 6.4 Report (2026-11-21)

Stack `bf-r0` (database copy, `BF_GUILD_RAID=true`, data placed in the overlay), AVD `bf-raid`, Gradle client, account "Ada" (guild 1 of the copy):
- Guild › Guild Research Centre: Giselle's tutorial (`guild_tut_01`), then the centre (Guild Skills, Guardians);
- Guardians: the six guardians, game names (Asheater, Snowbinder, Treesong, Galescream, Skytorch, Voidbinder), colour of their element, level, HP, ATK, DEF, REC, LIGHT, MEDIUM, HEAVY slots; "Guardians 6/6";
- Guild Skills: the four skills, "Next Level : Increases Zel Gained by 10%", "Requirements 4500000 Zel / 1500000 Karma";
- Zel Boost › "15000 Zel": 15000 / 4500000, tokens 0 → 5, window 15000/75000, correct timer; bonus buttons "???" (no offer served).

Remaining: the bonus offers (x2, x3, x15 for one gem), the effect of guild skills on quest gains (zel, karma, EXP), the contribution points ranking in the Hall (served only by the centre's responses).

## 7. Seasons and phases (batch R4)

A season (`guild_raid_seasons`: id, map, end of results, end of season) has matches (`guild_raid_rounds`: round, match, five times). The game shows "Round No. <round>-<match>" (`81tacsfJ`, `s385qzx9`), like "Match 1-2" in the original seasons. Scheduled by the admin only (maintainer's decision): until batch R10, through the database (`guildraid.SaveSeason` checks the order and the times).

| Moment | Phase (`djaB081u`) | Time remaining (`ka8D1i0b`) until |
|---|---|---|
| before the first preparation | none: rejection "No events currently being held." (the same as disabled mode) | |
| `prep_start` … `prep_end` | `PREP`: rooms and guardians | `prep_end` |
| … `battle_start` | `PREP_CLOSED` | `battle_start` |
| … `battle_end` | `BATTLE` (outposts relocate every hour from `battle_start`, `d3B6aKl3`) | `battle_end` |
| … `consolidation_end` | `BATTLE_END` | `consolidation_end` |
| … preparation of the next match | `CONSOLIDATION` (rest) | its preparation |
| after the last match … `result_end` | `SEASON_RESULT` | `result_end` |
| … `end_at` | `SEASON_END` | `end_at` |

`GuildRaidInfo` also sends the season table (`D30b6d82`: season, start, number of rounds, map; the client reads the number of rounds and the chest group in the same key `81tacsfJ`) and the difficulties from the data (`o3BeU91Y`: Open, Hard, Extreme from the dictionary; squad cost and multipliers invented).

Seen on the emulator (stack `bf-r0`, one season scheduled in the database copy): without a season, the rejection and the return to the home screen; with a season in preparation, "Preparation", "Phase Ends In 47:58:54", "Round No. 1-1", "Not in a room".

## 8. Rooms and squads (batch R5)

Mode enabled, fixed client, member of a guild, during a season. A room belongs to a match (season, round, match); it only changes during preparation (`PREP`).

| Request | What the server does |
|---|---|
| `GuildRaidRoomList` (`Q8Eib8Xv`) | the guild's rooms for the match (`b9Dq1xzi`), their members (`b839kdi1`: rank, points, AP, active squad, leader), their guardians (`71ocHdQe`, `3quwOva9`), the player's state (`IG8atK9y`, their room), the limits (`gJdju7aE`: 20 players, 3 rooms), the guild's guardians and its squads |
| `GuildRaidRoomCreate` (`U83BiqDw`) | opening by an officer, the vice master or the master (guild rank 3 or better), with a difficulty from the data; two free guardians per room (one boss, one outpost); the player leaves their room and becomes master of the new one |
| `GuildRaidRoomInfo` (`83kBdiqD`) | the same blocks |
| `GuildRaidJoinRoom` (`L3D9eK19`, `lUCysPRp`: `phRQ6Koc` 1 enter, 0 leave) | entering (full room rejected) or leaving; an empty room is closed, a master who leaves hands over; without a block (`GuildRaidRoomUpdated`, same id): the state |
| `GuildRaidRoomMemberKick` (`M2dD4b0A`) | by the room master, or the guild master and vice master |
| `GuildRaidGuardSetup` (`Xdi3ebD9`) | the room master places a guild guardian as `BOSS` or `MINI`; a guardian serves in only one room of the match (it changes place); HP, ATK, DEF and REC multiplied by those of the difficulty |
| `GuildDeckEdit` (`adk28bij`) | the player's three squads (`IxiGlf2f`: squad, unit, rank, order; the client numbers squads from 0), kept from one match to the next; the player's units only, six at most |
| `GuildDeckActivate` (`bk30i39b`) | the active squad in the room |

Rejections shown as is to the player (`RefuseToRetry`). A squad's cost (`M3q9XdiL` of the difficulty) is the cap on its units' cost ("COST 2/70"): 70, 60 and 50 for Open, Hard and Extreme (invented).

Database: migration `22112026_GuildRaidRooms` (`guild_raid_rooms`, `guild_raid_room_members`, `guild_raid_room_guardians`, `guild_raid_squads`).

Seen on the emulator (2026-11-22, stack `bf-r0` on 127.0.0.1:9978): hall "Rooms 0/3"; opening (Open), "Room Created"; room "Guardians 0/2", Asheater chosen as boss and Treesong as outpost ("2/2", HP of the difficulty); members ("Room Master", leader); hall "Occupancy 1/20, Room Master : Vice Guild Master Ada"; squad 1 with the leader, "COST 2/70". "Deploy" leads to entering the map (batch R6). Two crashes found and fixed: the guardian tables are also sent with `GuildRaidInfo` (`GuildRaidRoomScene::refreshGuardianList` read a null `GuildGuardianGroupMst` when the research centre had not been opened since launch).

## 9. The map (batch R6)

| Request | What the server does |
|---|---|
| `GuildRaidRoomBattleStart` (`7di8aie9`, "Deploy", "Raid Map") | the rooms, the tables (guardians, map `z3aid2b7`, points `hei2Bawq`, routes `p76Dci3b`), the map state (`7boad17y`) and the log (`M9ctnu4Q`, empty) |
| `GuildRaidMemberDeploy` (`Z3d9b0ew`, `b839kdi1`: `tpuBKuJ7`) | the starting camp (0: the first camp), then the same response |
| `GuildCamp` (`38b67ie1`, `b86bad8i`: `me7eDiXs`) | the starting camp, a `CAMP` point of the map |
| `GuildRaidBattleOutpostRelocate` (`bka03Bi1`, `yb8a1k6j`: `BOSS` or `OUTPOST`) | the map state and the clock |
| `GuilldBattleMove` (`8b6DKiqz`, client's name, `hei2Bawq`: `me7eDiXs` target point) | missing from the C++ server's table: extension. During battle: a route must start from the player's point (or end there, if it goes both ways); cost of the `MOVE` action of the room's difficulty, `FAST MOVE` on a teleport route; the point changes. Response: the map state and the rooms. The client animates the walk and deducts the AP itself |
| `SGChatLogInfoList` (`jVRl14IS`) | missing from the C++ server's table: extension (`handlers.RegisterExtension`), served when the mode is enabled; empty log (`em4noAR5`) |

- `GuildRaidInfo` also carries, when the mode is enabled and during a season: the match's rooms, the members, the player's squads, their room ("Raid Map" becomes active), the tables and the map state. "Raid Map" builds the map from this `GuildRaidInfo` alone: without the rooms, null pointer (`GuildRaidFieldScene(int)+1060`).
- In battle: five outposts (`OUTPOST`) and the boss (`BOSS`) on ordinary points drawn at random per room and per battle hour (the wiki: relocation every hour). The phantom opponent (`9b7aDa71`, `yDa71iOw`) holds the opposing boss: `GuildRaidFieldScene::countdownBossTime` reads the opposing boss's time and, without it, requests the relocation again every 1.2 s. Its stats are provisional (batch R9).
- Map 801 (data): 19 points (13 places, 3 camps, 3 portals; names from the wiki, positions chosen by eye on the image), 28 routes, 3 jumps between portals. Formats: tiles "name:x:y" in pixels (the client divides them by two), rectangles "x:y" (like `raid_map_mst`), points in pixels.
- **Action costs** (`J3k3Diq0`, `GuildRaidActionMst`, sent with the difficulties): the client looks up an action by its **exact name** and the room's difficulty (`GuildRaidActionMstList::getActionByDifficultyID`): `MOVE`, `FAST MOVE` (teleport), `RECOVER` (rest), `BATTLE`. Without it: "Out of AP (You need 1AP to move)" despite 70/70. Data: walk 1, battle 1, rest 1, teleport 3 (wiki), for each difficulty (`raid.actions`).
- Seen on the emulator (2026-11-22): the map displays and scrolls (drag slowly: `input draganddrop`); "Move 1 AP" on neighbouring points; walk Exclusion Zone → Sand Slope → Oasis Camp → Chronowave Facility → Temporal Dock → Dehn's Wrath (65/70), then Ajara's Eye → Thermal Vent → Hydropower Facility → Hazardous Test Zone (boss); neutral outposts are passed without being taken.
- Test: `TestGuildRaidMap` (allowed walk, without a route, against a one-way route, teleport at 3 AP).

## 10. Map battles (batch R7)

The client builds the battle itself from the guardians in memory (`GuildRaidBattleStartScene::nextScene`): each opposing guardian part becomes a monster "G"+`BoXxssPt`, with its stats (`yDa71iOw`), its skills (`6c3vHQJY`, `zCe38bie`, `zwDqib73`, `88bDa1bw`) and its AI (`bVe381bC`). No battle block of the cooperative raids is read. Analysis: shared notes, `raids-guilde-r7-spec.md`.

| Request | What the server does |
|---|---|
| `GuildRaidMissionBattleStart` (`d735ub8o`, `d8ba61xy`: `SP29fLtH` opposing guardian, `me7eDiXs` point) | during battle only: the cost of the `BATTLE` action (1 AP), the updated state, a battle number (`Kz7qfSs5`) |
| `GuildRaidBattleProgress` (`v87b3Diq`, at the end of each enemy turn) | nothing (`{}`): sending back the boss's HP would raise them again each turn (the client applies `yDa71iOw` immediately), as the server only knows the damage at the end |
| `GuildRaidMissionBattleEnd` (`v83Diq7b`, `i8b6S17j.M4NAYyc6`: 0 defeat) | the battle is recorded (`guild_raid_battle_log`); the score (`g71qWtnQ`, single object: BCP, BOSS or OUTPOST, bonus) and the state of the map and rooms, which the score screen reloads without another request |
| `GuildRaidBattleInfo` (`9b98aKj1`) | never sent by the client (dead code): the empty body |

- **The opposing boss** is the phantom opponent's: the mirror of the room's boss guardian (HP, ATK, DEF, REC of the difficulty), on a separate map row (room `GhostRoomID`, id 100000 + point): the client only looks for a point's guardian in the rows of a room other than its own. Without a boss guardian in the room, no boss (otherwise the client opens a battle without monsters).
- **Its lives** (wiki): it changes place every hour from the start of battle or from its respawn (`udak39bq`: time until relocation); defeated, it stays on its point at 0 HP for 20 minutes (`da8bA15j` of `9b7aDa71`: time until respawn, `GuildRaidBattleGuardian::setBossRespawnRemainigTime`), then comes back elsewhere with full HP (`da8bA15j` of `yDa71iOw`: the number of its life). Without this time, the client requests a relocation again every 1.5 s (`countdownBossTime`). The lives are deduced from the recorded victories (`guildraid.LoadBossLife`); its HP drop by the damage received during its life. The boss avoids the hour's five outposts.
- **Score** (`g71qWtnQ`): the screen shows `TPR79fyI` plus the bonuses it adds up itself (`kyCa5qvm` victory, `i5SNyDli` damage to the boss, `dk19ak67`, `8o3rdQec`, `Dak68ck1`). BCP invented (the wiki has no scale): base 400 against the boss, 100 for an outpost; victory bonus 100; one per 1,000 damage to the boss. Recorded total: 501 for the boss at 1,000 HP, 200 for an outpost.
- **Formats the client reads without guards** (a deviation makes it crash; all checked when the data is read, `guildraid.ParseContent`):
  - passives arranged by (group, level): a part's `passive_skills` names **groups**, looked up at the guardian's level; one row per level; processes and parameters non-empty (split by `strtok`);
  - skills of a room part (`6c3vHQJY`): `slot:power:level:group` separated by commas (with no player choice: the first group of each power, level 1); parameters of a skill group: `skill:displayed name` separated by `@`; skill images and level parameters non-empty;
  - `bad_state_resists` of the part levels: six values `a:b:c:d:e:f`; a part's `position`: `x:y` (`160:300`, like the missions' monster groups);
  - animation: `img_anime`, `img_cgg` and `img_cgs` are `guardian_89<e>0101.sam` (like the raid bosses, `raid_boss_parts_mst`); the battle downloads `monster/img/<img_anime>` (copy of the `.sam` from `unit_sam/`, in the layer `raids-guilde-2026-11-21`) and looks up the animation by the name without extension;
  - the player's units in the squad (`IxiGlf2f`): `98WfKiyA` at `0`, otherwise the client takes them for a friend's and discards them (battle without units, immediate defeat).
- **AP**: 70 at most (wiki); regeneration (one every 7 minutes) in batch R8.
- Database: migration `22112026_GuildRaidBattles` (`guild_raid_battle_log`).
- Seen on the emulator (2026-11-22, stack `bf-r0`, database copy: squad unit boosted, boss HP divided by a thousand in the stack's overlay only): "Battle 1 AP" on the boss's point, file download, battle against "Asheater Guardian Lv.1" (the guardian's animation), victory, "Guild Raid Battle" screen: 602 pt shown before the score fix (501 since), "Boss Damage Bonus 1", "Victory Bonus 100"; header "501 pt"; boss down, then relocation without a loop.
- Tests: `TestGuildRaidMap` (battle: BATTLE cost, progress without HP, score 400 + 100 + 1, boss down 1,200 s, respawn with full HP and life 1), `TestDefaultPartSkills`, `TestGuildRaidContentFile` (rejection of faulty formats).
- **After a Pusher outage**: `GRGuardianDetail` (`5710Dkla`, key `f89a2kd7`, missing from the C++ server's table: extension), body `9b7aDa71`: `8b6adw7h`; the response carries the room's battle guardians and their HP (`9b7aDa71`, `yDa71iOw`), with no cost and no write. Without it, an interrupted boss battle sent the player back to the home screen.
- **Battle backgrounds, effects and music** (points `hei2Bawq`): `yg3aEnv3` = `dungeon_battle_<id>.jpg`, `6Bd1nc83` = effects `layer:group,…` (`battle_effect` field of the data), `P_NORMAL_BATLE_BGM` = music; chosen per region of map 801 among the backgrounds of the game's missions (volcano, desert, ruins, sea temple…), 13 battle points; `MboL127V` (boss music) is never read by the client.
- Remaining: the damage of a battle lost against the boss.

## 11. Action points and outposts (batch R8)

- **AP**: 70 at most, one more every 7 minutes (wiki), counted on each raid request (`guildraid.RegenActionPoints`; column `ap_at`, migration `22112026_GuildRaidActionPoints`). A walk, a battle and a rest cost 1 AP, a teleport 3 (action table, § 9).
- **AP timer**: the members' `Wrefr6yA` carries the seconds before the next AP ("REFILL IN" on the map).
- **Outposts**: five per room and per battle hour, neutral at the start; a victory over a neutral outpost gives it to the room until the next hour's relocation (read from `guild_raid_battle_log`), and earns 200 BCP (invented). Once taken, it serves as a camp ("Enter", blue flag).
- **Monsters of neutral outposts** (wiki: "the monsters encountered"): the client does not look for a guardian on a row of room 0 (`GuildRaidFieldScene::touchPointBtn`) and does not then rebuild the battle tables; it takes those of the response to `GuildRaidMissionBattleStart` (`pj41dy9g`, `75t0sx9z`, `U0v5IeJo`, `8hoyIF9Q`, `8aiBoHg5`, `89ausgc4`; without them, those of the previous battle: random victory or defeat). The server puts in it the tables of a mission from the archive drawn among the 4 of the difficulty (`raid.outpost_missions`, invented; draw per room, battle hour and point, `Content.OutpostMissionFor`; list in § 14), built as for `MissionStart`; their battle groups carry the season number as mission (`MonsterParty::entry` looks them up by `UserState::getLastMissionID`). Seen on the emulator: Traveler Alma, Mifune, Shrine Girl Amul and Stya, victory on turn 4, outpost taken.
- **Squads on the map** (analysis: shared notes, `raids-guilde-camp-spec.md`):
  - the HP of the active squad's units, sent by the client at the end of each turn and at the end of battle (`GuildRaidBattleProgress`, `IxiGlf2f`), are kept for the match's room (`guild_raid_unit_hp`, migration `22112026_GuildRaidSquadHP`) and sent back in `IxiGlf2f`;
  - all at 0, the squad falls: it revives on its own, full HP, after 30 minutes (invented); the members' `jziKq19b` carries the remaining seconds of each squad ("d0,d1,d2", a duration the client counts down; column `revive_at`);
  - `GuildShopUse` (`cXi7b58e`, `32ibWjFG`: `60IsqxDt`, `zsiAn9P1`): **100, rest** (the cost of the `RECOVER` action, 1 AP): +30% of max HP, fallen units revive at 10% (wiki: "a share of the HP", invented figures); **102, instant revive** of a fallen squad: 5 AP, as the client's button says ("Instant Revive 5AP"; maintainer's decision, 2026-11-23), full HP. The client does not check the AP: rejections "Out of AP (You need 1AP to rest)", "Out of AP (You need 5AP to revive)", "This squad is not defeated.". The response carries the members (AP, timers) and the squads.
  - Seen on the emulator (HP set to 250,000/500,000 in the copy): at the camp, "Rest 1 AP" active, then 400,000 and 61 AP. Fallen squad (11-23): "Your active squad is currently still not available…", "This squad revives in 00:12:54", "Instant Revive 5AP" revives the unit (1010/1010).
- **Header score**: the clock (`Nebq4d8x`) carries the room's BCP for the match (`gE2NN2xi`) and the opponent's (`qXCIfZIk`, 0 for the phantom until batch R9).
- **Ranking** (`GuildRanking`, `2b9D01b4`, "Rankings & Results" button): mode enabled, fixed client, during a season, the response no longer carries the C++ server's fake clock (season 1, phase "4"), which overwrote the raids' clock on returning to their scene, and its seasons are those of the schedule (the client requires at least one). Raids tab (`C6W4Vpow` = 2): guilds by BCP of the season ("Brave Conquest Pts"). Analysis: shared notes, `raids-guilde-r8-spec.md`.
- **Results** (drawn from `guild_raid_battle_log` and the rooms):
  - `GuildRaidRankingResult` (`W1Daxfnz`, `YcDPfGlN`: `dk39bDa1` for a past season): one battle per guild room and per match (`YcDPfGlN`: BCP, difficulty, player's participation, phantom opponent "Phantom Guild" at 0 BCP, victory = room ahead), and for each round of these battles its rank among the guilds, its BCP and its state (`mUS1176P`: in progress, counting down, finished; the client reads each round's row without a check);
  - `GuildRaidRoundSummary` (`Xfpo7jE2`) and `GuildRaidBattleSummary` (`aXPZmq9h`): the members of a round or of a room by BCP (name, level, leader) and the number of participants (`1fFtoLva`, out of 20 per room).
  - Seen on the emulator: "Owls 1st, 1101 pt"; "Round 1 In-Progress, Round Ranking 1st, 1101 pt, BATTLE 1-1 Open, Player Joined, Owls 1101 vs Phantom Guild 0"; "Round 1 Players : Ada, Rank 1, 1,101 pt, Members 1/60".
- **Objectives** ("Objective" footer; data `raid.quests`, invented: the wiki does not keep their list):
  - `GuildRaidQuestObjective` (`fd54Sey`): team objectives (`ldHdS87`, counted on the match's room) and player objectives (`Nds65hg`, on the round), measured in the battle log (battles won, outposts taken, bosses defeated, BCP); state 1 in progress, 2 reached, 4 claimed; `M94dsd6H` (player's BCP, badge counters); tables `PjfsG32` and `LH8Hss0`, also sent with `GuildRaidInfo` (the map's banners read the title without a check);
  - `GuildQuestClaim` (`dsRW32K`, `vx432dSQ`: `Kd87d5gW`, `1ZF3zLrC` 1 player, 2 team, 3 all): the claim is recorded (`guild_raid_quest_claims`, migration `22112026_GuildRaidQuests`), the gems given, the BCP counted for the room (`QUEST` row of the log); rejection "There is nothing to claim.";
  - seen on the emulator: Team Quest "Hold the Line [3/10]", "Bring It Down [1/3]", "War Effort [1101/10000]"; Quest (badge 3): three objectives reached, "Claim All" → "Claimed", "Conqueror [1401/2000]".
- Tests: `TestRegenAP`, `TestGuildRaidMap` (taking an outpost, room score, HP kept, fallen squad, rest, instant revive, revive at expiry, results, summaries, raids ranking).
- **Outpost buffs** (`fGhi37w9`, data `raid.outpost_buffs`, 18 buffs 20101 to 20118): one per outpost, A (the smallest point) to E, drawn each battle hour among the 18 (seed from the match and the hour: both rooms see the same ones), in `Jq2sQQJd` of the map rows; the client itself applies pos (outpost held by the room), neg (by the opponent) or default (neutral): PLAYER to the squad in all the raid's battles, GUARDIAN to the passives of the guardian fought; leader skill processes (1: "atk,def,rec,crit,pv" in %, 19, 31, 34, 64, 102, 62; § 14); icons "p1@p2@p3"; texts 20101 to 20118 from the dictionary ("Reduce Rival Boss Guardian Atk by 30%"…). Never sent back with `GuildRaidMissionBattleStart`. Analysis: shared notes, `raids-guilde-r11-spec.md` § A.
- **"Localised"** (`j8iZk1wb`): the list of rooms that see the point (outposts: both rooms; boss: the room). The server sent "1", which only held for room 1.
- **Chests**: the 2.19.6 client never reads its chest tables; the end-of-round reward (data `raid.round_rewards`, by guild rank) arrives in the Presents box (zel, gems, karma) when "Guild Events" is opened after the countdown, once per player and per round (`guild_raid_round_rewards`, migration `23112026_GuildRaidRoundRewards`), with the "!" badge (`3Bzw3aeq`).
- Remaining: the 15-minute recharge is done (§ 12); the "Rewards" button cannot become active in 2.19.6.

## 12. Opponent (batch R9)

The maintainer's decision: other guilds or ghosts, as chosen (`guildraid.FindRival`).

- **Pairing**: during a match, the guilds that have rooms in it pair up two by two by id; their rooms, in opening order. A guild or a room with no counterpart faces the ghost (the reflection of its own guardians, § 10). A `ghost_only` season (column of `guild_raid_seasons`, migration `22112026_GuildRaidGhostOnly`) puts every room against the ghost; the admin will set it (R10).
- **Opposing boss**: the boss guardian of the opposing room, with its stats and at that room's difficulty (map row of the opposing room, battle guardian 1e9 + opposing room). Its lives are counted from the room's victories against it (§ 10). The guardians of the opposing room go out with the rooms (`71ocHdQe`, `3quwOva9`): the client builds their monsters.
- **Outposts**: both rooms see the same five outposts (same seed). An outpost belongs to the room that last took it within the hour; held by the opponent, it is defended by its outpost guardian (failing that its boss: row `9b7aDa71` MINI, battle guardian 1.5e9 + room × 100 + point); the client then goes through the guardian encounter and builds the battle itself. After a capture, 15 minutes of cooldown (`3a8dk19i`, wiki), during which the client refuses the battle.
- **Score and results**: the clock shows the BCP of the opposing room (`qXCIfZIk`); "Results" shows its name, its emblem, its room and its BCP; victory goes to the room in the lead.
- Seen on the emulator (stack `bf-r0`, a guild "Rivals" and its room inserted in SQL in the copy, with one outpost taken): header "1401 pt" against "200 pt", red D flag; battle against "Voidbinder Guardian Lv.1", the opposing outpost guardian; recapture (200 pt), blue flag, "Cooldown Timer 0:14:40", "1601 pt" against "200 pt".
- Test: `TestGuildRaidRival` (opposing boss and guardians, capture by one, defense and cooldown at the other, recapture, results, `ghost_only` season).
- **Real-time announcements** (`guildraid/announce.go`, guild channel, event `client-guildraid`): when an outpost is taken, `2301` "2" (neutral, "Conquered") or "3" (opposing, "Overtaken") `:<guild>:0:<letter>` to both guilds; when the boss is defeated, `2301` "6:<guild>:0" to the winning guild only (at the opponent's, it would remove the icon of its own boss); `2401` (scores of both rooms) when each guild has only one room in the match (the channel is per guild); nothing for the ghost. Analysis: `raids-guilde-r11-spec.md` § C.

## 13. Admin (batch R10)

"Guild raids" module of the web admin and MCP tools: [web/guild-raids.md](web/guild-raids.md). Seasons are scheduled there through a generator (consecutive matches from a date, durations of each phase), their opponent is set there (`ghost_only`), an unplayed season is withdrawn there (sensitive mode; two steps through MCP), and the data (`server/guild_raid.json`, modified by the overlay) is reloaded there without restarting (`guildraid.ReloadContent`).

## 14. Scales to choose

These values are the user's call. **Decisions of 2026-11-23** (their recommendations adopted):
- **BCP**: the values below × the room's difficulty (×1 Open, ×1.5 Hard, ×2 Extreme; `bcp` field of the difficulties, `guildraid.ScoreBattle`).
- **Objectives**: the 7 objectives kept, rewards in gems or in BCP.
- **Outpost missions**: one pull (room, hour, point) among 4 missions of the difficulty: Open "Wrathful Wind" 83016009, "Faith and Fire" 83015912, "Chilling Beauties" 20001300, "Halfway There - Stage 2" 20001005 (72,000 to 100,000 HP); Hard "Heart of Anguish" 23062, "City Sentinel" 20000907, "Shadowy Suspicions" 83016008, "To War! Lv 3" 8304300 (300,000 to 382,000); Extreme "Frontier Spire: Sector 11" 100010011, "Gathering Hope" 5000008, "Rising Dawn" 83015913, "Round No. 002" 600010 (630,000 to 886,000).
- **Outpost bonuses**: one pull per hour among the 18 bonuses of the dictionary (20101 to 20118), the same seed for both rooms of a match. Effects through the game's skill processes (1 parameters, 19 BC and HC drops, 31 sparks, 34 critical damage, 64 BB ATK, 102 element added to attack, 62 damage taken by element); uncertain: the parameter format of 34, and 20118 ("damage dealt +15%" rendered as ATK +15%).
- **Unchanged**: fallen squad, difficulties, season durations, end-of-round rewards (until the items are chosen).

The table keeps track of the options examined. The wiki gives no point scale (BCP) nor the list of objectives; it does give the AP (70, +1 every 7 minutes), the costs of actions, the boss changeover every hour, its respawn at 20 minutes and the 15-minute cooldown of outposts, which are not here.

| Scale | Current value (origin) | Other options | Recommendation |
|---|---|---|---|
| BCP of a battle | Boss defeated: 400 + 100 for victory + 1 per 1,000 damage (501 for a boss with 1,000 HP). Outpost taken: 100 + 100 = 200. Other victory: 100. Defeat: damage only (invented, `guildraid.RecordBattle`) | (a) Everything from damage: 1 BCP per 100 damage to the boss, outpost fixed at 200. (b) A scale that grows with the room's difficulty: ×1, ×1.5, ×2, like the guardians' HP | (b): without it, Hard and Extreme yield as much as Open for more effort. **Decided**: (b) |
| Objectives (`raid.quests`) | 7 objectives: 4 for the player over the round (3 victories → 5 gems; 2 outposts → 300 BCP; 1 boss → 10 gems; 2,000 BCP → 500 BCP) and 3 for the room over the match (10 outposts → 10 gems; 3 bosses → 20 gems; 10,000 BCP → 1,000 BCP) (invented) | (a) The same, without gem rewards: BCP only. (b) Targets proportional to the length of the battle phase (5 h today) | Keep the list; (a) if gems must stay rare on the server. **Decided**: keep, gems included |
| Monsters of neutral outposts (`raid.outpost_missions`) | One mission from the archive per difficulty: "Wrathful Wind" 83016009 (4 monsters, 85,000 HP), "Heart of Anguish" 23062 (360,000), "Frontier Spire: Sector 11" 100010011 (752,000) (chosen by strength) | (a) A pull among several missions per difficulty, for variety. (b) Missions chosen according to the guild's level | (a), with 3 to 5 missions per difficulty, chosen from the archive at the same strength. **Decided**: (a), 4 missions per difficulty |
| Fallen squad, rest, revival | Revived on its own in 30 minutes; rest (1 AP): +30% HP, fallen units revived at 10%; immediate revival: 5 AP (invented; the 5 AP decided on 11-23) | (a) Revived on its own in 20 minutes, like the boss. (b) Rest at +50% | Keep; to revisit after real games |
| Difficulties (`raid.difficulties`) | Open, Hard, Extreme: squad cost 70, 60, 50; guardians' HP, ATK, DEF and REC ×1, ×1.5, ×2 (invented) | (a) Identical squad cost (70) and only the guardians stronger. (b) ×1, ×2, ×3 | Keep |
| End-of-round rewards (`raid.round_rewards`) | 1st guild: 1,000,000 zel, 200,000 karma, 20 gems; 2nd–3rd: 500,000, 100,000, 10; 4th–10th: 200,000, 50,000, 5; beyond (up to 1,000): 100,000 zel, 20,000 karma (invented) | (a) Items (spheres, materials) as well, like the original chests. (b) Gems only for the podium | (a), once the items are chosen; until then, keep |
| Outpost bonuses (`raid.outpost_buffs`) | A: opposing boss ATK −30% (ours) / +20% (the opponent's); B: its DEF −30% / +20%; C: squad ATK +25% / −50%; D: DEF +25% / −50%; E: critical hits +25% / −50% (dictionary texts 20105 to 20108, 20110) | (a) Other dictionary texts (elements 20112 to 20117, sparks 20109). (b) One pull per hour among the 18 | (b) for variety; the figures follow the texts. **Decided**: (b) |
| Default durations of a season (admin) | Preparation 24 h, preparation closed 1 minute, battle 5 h, countdown 1 h, results 48 h (invented, adjustable for each season) | A 3 h battle phase, or several matches per day | Keep: each season sets them |

