# Push notifications (UnifiedPush, self-hosted ntfy)

The server can send notifications to players' phones: guild raids, new week, gifts, friends, server announcements. It goes through **UnifiedPush**, with a **ntfy** server of your own as distributor: neither Google nor Firebase.

- The patched client registers by itself when a UnifiedPush distributor app is installed on the phone (ntfy, from F-Droid).
- The server keeps one push endpoint per player and encrypts each message for the phone (RFC 8291): ntfy only sees bytes.
- Without `BF_PUSH`, nothing changes: no route, no write (the tables exist, empty), no outgoing request.

## 1. Full chain

```
game server ──encrypted POST──▶ ntfy ──permanent connection──▶ ntfy app ──▶ game client
   (http://ntfy, stack network)        (HTTPS reverse proxy)        (distributor)       (notification)
```

1. At launch, the client requests `GET /bf/push/config` (VAPID public key), then registers with the distributor.
2. The distributor returns a push endpoint (`https://<ntfy>/up…?up=1`) and its encryption keys.
3. On the next `Initialize` request, the client sends this registration to the game server, under the player's session.
4. The server sends its notifications to ntfy through ntfy's **internal** address: the host given by the client is never contacted.

## 2. ntfy

### 2.1 Test stack

```bash
export BF_NTFY_AUTH_USERS='telephone:<bcrypt hash>:user'
docker compose -p bf-push -f docker/dev/compose.yaml -f docker/dev/compose.push.yaml up -d --build
```

- ntfy is published on port 9965 of the host; the emulator reaches it at `http://10.0.2.2:9965`.
- Hashing a password: `printf 'mdp\nmdp\n' | docker run --rm -i --entrypoint ntfy binwiederhier/ntfy:v2.38.3 user hash`.

### 2.2 Production

The overlay file `docker/prod/compose.push.yaml` adds ntfy to `docker/prod/compose.yaml` and enables the server module:

```bash
docker compose -f docker/prod/compose.yaml -f docker/prod/compose.push.yaml up -d ntfy bfserver
```

Variables, in `docker/prod/.env` ("Push notifications" block of `.env.example`):

| Variable | Role |
|---|---|
| `BF_PUSH_NTFY_URL` | Public address of ntfy, served by the HTTPS reverse proxy (`https://ntfy.example.org`). |
| `BF_PUSH_VAPID_PUBLIC_KEY`, `BF_PUSH_VAPID_PRIVATE_KEY` | Keys generated once by `bfserver push-keys`. The private key is a secret, to back up with `.env`. |
| `BF_PUSH_VAPID_SUBJECT` | `mailto:` or `https:`; empty: `BF_WEB_BASE_URL` if it is `https:`. |
| `BF_NTFY_AUTH_USERS` | The phones' read account, `<name>:<bcrypt hash>:user`, in single quotes. |
| `BF_NTFY_BIND`, `BF_NTFY_PORT` | ntfy's listen address on the host, for the reverse proxy (default `127.0.0.1:9965`). |

Chosen ntfy settings:

- `auth-default-access: deny-all`; anonymous write to `up*` topics only; read by the phones' account.
- Online sign-up and accounts disabled (`enable-signup: false`).
- Pending messages kept in `cache.db` (12 h); accounts in `user.db`. Nothing to restore: topics are created by subscriptions.
- The game server, on Docker's private networks (IPv4 **and** IPv6: `172.16.0.0/12,fc00::/7`), is not rate-limited. Phones, seen through `X-Forwarded-For`, keep the default limit.
- `upstream-base-url` stays empty: nothing goes out to ntfy.sh (it is only used for iOS).

### 2.3 HTTPS reverse proxy

- A hostname for ntfy (for example `ntfy.example.org`) pointing to `127.0.0.1:9965`.
- ntfy keeps long-lived connections: **long read timeout** (one hour) and **no buffering** of responses.
- Forward `X-Forwarded-For` (otherwise all phones share a single limit… or are all exempted, if they come through the Docker gateway).
- Do not keep the path in the access log: the `up…` topic grants the right to write to the phone.

### 2.4 Verified behaviours (ntfy 2.38.3, 2026-11-28)

| Send | Response |
|---|---|
| Encrypted binary body **with** `?up=1` | 200; the message is delivered in base64 (`"encoding":"base64"`). |
| Binary body **without** `?up=1` | 400, code 40014 ("attachments not allowed"): the server always adds `up=1`. |
| `up…` topic without subscriber | 200: the message waits in the cache. ntfy responds 410 (code 41002) after 4 days without subscriber. |
| Topic outside `up*`, or anonymous read | 403. |
| With `visitor-subscriber-rate-limiting` | 507 (code 50701) for every send, even with a subscriber connected through an account: the option is **not** used. |
| Burst of 80 sends from the stack | 80 accepted (exemption); without exemption, 60 then 429. |

## 3. Game server (`internal/push`)

### 3.1 Settings

| Variable | Role | Default |
|---|---|---|
| `BF_PUSH` | Enables the module. | `false` |
| `BF_PUSH_NTFY_URL` | Public origin of ntfy. A push endpoint must have its scheme, host and port. | required |
| `BF_PUSH_NTFY_INTERNAL_URL` | Origin used for sending (`http://ntfy`). | `BF_PUSH_NTFY_URL` |
| `BF_PUSH_VAPID_PUBLIC_KEY`, `BF_PUSH_VAPID_PRIVATE_KEY` | P-256 keys in base64url: `bfserver push-keys` (or `docker run --rm <image> push-keys`). | required |
| `BF_PUSH_VAPID_SUBJECT` | `mailto:` or `https:`. | `BF_WEB_BASE_URL` if it is `https:` |
| `BF_PUSH_PLAYER_HOURLY` | Notifications per player per hour, excluding the server category. | `6` |

### 3.2 Contract with the patched client

- `GET /bf/push/config` returns `{"vapid":"<public key>","version":1,"contract":2}`: `contract` is the newest contract the server speaks (absent on a server older than 2026-12-06, which speaks contract 1 only). Without `BF_PUSH`, the route responds 404 like the C++ server: the client registers nothing.
- In `Initialize`, the login block (`IKqx1Cn9`) carries one more key, `dzhBs92A` (the push token of the original protocol). Its prefix names the contract the client speaks:
  - `up2|<endpoint>|<p256dh>|<auth>|<mask>`: registration, contract 2. Keys in base64url; mask of the allowed categories (raid 1, event 2, gift 4, friend 8, server 16);
  - `up2|-`: unregistration (no distributor any more, or notifications disabled);
  - `up1|…` and `up1|-`: the same for contract 1, the clients built before 2026-12-06. Contract 1 is kept for good (no end date): an old patched client keeps working.
- The endpoint row remembers its contract (`push_endpoints.contract`, added by the migration `06122026_PushContract`; 1 for the rows written before). A client that switches from `up1` to `up2` (or back) rewrites its row with the new contract at its next `Initialize`.
- The server reads it only after the session token check, and only for an existing player. It writes only if the string has changed. A rejected registration is logged and never makes `Initialize` fail. The response does not change.
- A successful `Transfer` deletes the account's registration: the new device registers at its `Initialize`.

### 3.3 Push endpoints (the endpoint comes from the client: it is treated as hostile)

- 1000 bytes at most; same scheme, host and port as `BF_PUSH_NTFY_URL`; no user and no fragment; path `/up` followed by 8 to 64 `[A-Za-z0-9_-]` characters; empty query or `up=1`.
- `p256dh` must be a P-256 point; `auth`, 16 bytes.
- Only the path and the query are kept: sending recombines them onto `BF_PUSH_NTFY_INTERNAL_URL`. The HTTP client only dials this host, without proxy or redirect, with a 10 s timeout.
- The logs never write the endpoint, only a short fingerprint.

### 3.4 Sending

- A message: a short JSON `{"v":<contract>,"c":"<category>","t":"<title>","b":"<text>","g":"<tag>"}` (the JSON keys come sorted: `b`, `c`, `g`, `t`, `v`), encrypted (RFC 8291, aes128gcm, one 4096-byte record), 12 h ES256 VAPID token. `v`, `c` and `g` follow the contract of the endpoint:

  | | contract 2 (`up2`) | contract 1 (`up1`, unchanged since 2026-11-28) |
  |---|---|---|
  | `v` | `2` | `1` |
  | `c` | `raid`, `event`, `gift`, `friend`, `server` | `raid`, `evenement`, `cadeau`, `ami`, `serveur` |
  | `g`: gift | `gift` | `cadeau` |
  | `g`: campaign | `campaign-<id>` | `campagne-<id>` |
  | `g`: friend request, accepted | `friend-request`, `friend-accepted` | `ami-demande`, `ami-accepte` |
  | `g`: raid | `raid-<room>`, `raid-round`, `raid-rewards` | `raid-<room>`, `raid-manche`, `raid-recompenses` |
  | `g`: weekly reminder | `week-<n>` | `semaine-<n>` |
  | `g`: server, admin | `server`, `admin` | `serveur`, `admin` |

  The contract 1 payloads are kept byte for byte (golden test `internal/push/testdata/payload-v1.golden`, generated from the server before contract 2). The admin and MCP inputs accept the category by its English name or by its contract 1 word.
- Before the queue, three filters: the category disabled by the player (mask), the player **in game** (a request served less than 2 minutes ago; except the server category), the hourly limit (except the server category).
- Text in the player's game language (`player_languages`), otherwise in English.
- `TTL` per category: raid 15 min, event 6 h, server 1 h, gift and friend 24 h. `Urgency: high` for a raid battle.
- In-memory queue of 1000 messages (when full, it drops the oldest), two workers.
- ntfy responses: 2xx, success; **404 or 410, registration deleted**; 429, pause (`Retry-After`) and a retry; 5xx or network, a retry after 30 s; beyond 20 consecutive failures, registration deleted.
- Metrics: `bf_push_registered`, `bf_push_queued`, `bf_push_dropped_total`, `bf_push_sent_total`, `bf_push_failed_total`, `bf_push_filtered_total`.

### 3.5 Table

`push_endpoints` (one row per player; a device that changes account moves its row) and `push_milestones` (scheduled announcements already made: `week:<n>`, `battle:<season>:<round>:<match>`, `rewards:<season>:<round>`), created by the extension migration `28112026_Push` (named `push_jalons(cle, fait_le)` with French keys until `06122026_TablesEnglish` renamed the table, its columns and the recorded keys). They are in the game database, hence in its backups.

## 4. Phone

1. Install **ntfy** (F-Droid, `io.heckel.ntfy`, without Firebase).
2. Settings › Default server: the address of `BF_PUSH_NTFY_URL`. Settings › Users: the read account, for this server.
3. **Exempt ntfy from battery optimisation** (the app's "Fix now" banner, or the app's Android settings). This is essential: without exemption, Android 14 and later refuse to let ntfy start its foreground service from the background, ntfy keeps no connection and nothing arrives (seen on the Android 16 emulator). On Samsung, additionally: Device care › Battery › Background usage limits › Never sleeping apps.
4. Launch the game: it registers by itself. Each notification category has its own Android channel, which the player disables in the game app's settings.
5. The **Notifications** shortcut (long press on the game icon) shows the status, lets you choose the distributor, opens the categories and offers ntfy on F-Droid.

## 5. Unregistration

- A player who uninstalls ntfy, or disables push in the "Notifications" screen, is unregistered at the next game launch: the client sends `up2|-` (`up1|-` for an older client), the server deletes the row.
- ntfy responds 200 to an unknown topic and only returns 410 after 4 days without subscriber: the server then deletes the registration at the next send. In the meantime, messages wait in ntfy's cache (12 h) and are lost.
- The admin can also unregister a player ("Notifications" page).

