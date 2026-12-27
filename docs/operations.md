# Operations: metrics, monitoring, backups, admin

Phase 4 "production" of the plan (`docs/DESIGN-go-server.md`, § 5 and 6). Three elements, all optional, none of them touches the game port:

| Element | Where | Enabled by |
|---|---|---|
| Prometheus metrics, Grafana dashboard, alert rules | `internal/metrics`, `docker/monitoring/`, `docker/dev/compose.monitoring.yaml` | `BF_ADMIN_LISTEN` |
| Off-machine backups with a weekly restore test (§ 4) | `docker/backup/` (agent), `docker/prod/compose.backup.yaml`, "Backups" page of the web admin ([web/backups.md](web/backups.md)) | the compose overlay, then the admin page |
| Local PostgreSQL dumps, on the same machine (§ 4.3) | `docker/dev/compose.backup.yaml` | the compose overlay file |
| Admin (JSON) | `internal/admin` | `BF_ADMIN_LISTEN` **and** `BF_ADMIN_TOKEN` |
| Web admin (accounts, sessions, audit log) | `internal/webadmin`, [web.md](web.md) | `BF_WEB_ADMIN_LISTEN` (its own listener, neither the game port nor this one) |
| Carry-over of the admin's content, without players (§ 8) | `internal/contentexport`, `cmd/bfserver/content_export.go` | the `export-content` and `import-content` commands |

## 1. The operations listener

`/metrics` and `/admin/` are **never** served on the game port (`BF_LISTEN`, 8080). They have their own listener (`BF_ADMIN_LISTEN`), disabled by default.

| Variable | Role | Default |
|---|---|---|
| `BF_ADMIN_LISTEN` | address of the operations listener, for example `:9090` or `127.0.0.1:9090` | empty: **disabled** |
| `BF_ADMIN_TOKEN` | admin token, at least 32 characters (`openssl rand -hex 32`); a shorter token prevents startup | empty: `/admin/` answers 404 |
| `BF_BACKUP_INTERVAL` | (docker/dev/compose.backup, local dumps) delay between two backups: `30m`, `6h`, `1d`, or seconds | `6h` |
| `BF_BACKUP_KEEP` | (docker/dev/compose.backup, local dumps) number of backups kept | `14` |
| `BF_PROM_RETENTION` | (compose.monitoring) retention period of the metrics | `30d` |
| `BF_PROM_PORT` | (compose.monitoring) Prometheus port on the host's `127.0.0.1` (9091 is the web admin) | `9092` |
| `BF_ADMIN_PORT` | (compose.monitoring) port of the operations listener on the host's `127.0.0.1` | `9090` |
| `GRAFANA_PASSWORD` | (compose.monitoring) password of Grafana's `admin` user | `admin`: **change it** |

| Route | Token | Role |
|---|---|---|
| `GET /metrics` | no (internal network) | metrics in Prometheus text format |
| `GET /healthz` | no | `ok` if the database answers |
| `/admin/…` | `Authorization: Bearer <token>` | JSON admin API (§ 2) |

## 2. Admin

Active only if `BF_ADMIN_TOKEN` is set. Token compared in constant time; responses and errors in JSON (`{"error":"code","message":"…"}`); each write leaves a log line "`admin: write`": address, token fingerprint, optional `X-Admin-Actor` header, action, player, values before and after (JSON). Rejections are logged as "`admin: write rejected`", wrong tokens as "`admin: token rejected`". Since batch W2, each write and each rejection also leave a line in the audit log in the database (`admin_audit_log`, "Audit log" page of the web admin: actor `token`, token fingerprint, `X-Admin-Actor`, address; actions `players.currencies.update`, `players.gift.send`, `players.gift.withdraw`, `joueur.compte.*`), written in the same transaction as the change; the logic is that of `internal/admincore`, shared with the web interface.

The admin adds no table. It reads and writes those of the C++ server, and the player accounts table (`player_accounts`, Go extension: [accounts.md](accounts.md)). The SQL is SQLite's, through `internal/db`: it also works on PostgreSQL (the tests of `internal/admin` pass with `-tags bfpgtest`).

```bash
export ADM=http://127.0.0.1:9090
# Headers read from a file readable by you only (mktemp: 0600), not from the command line:
# a token in curl's arguments is visible to every local account (ps, /proc/<pid>/cmdline)
HDR=$(mktemp)
printf 'Authorization: Bearer %s\nX-Admin-Actor: sam\n' "$BF_ADMIN_TOKEN" > "$HDR"
H=(-H @"$HDR")

# Players: list, search (name or id, case-insensitive), pagination
curl -s "${H[@]}" "$ADM/admin/players?q=alice&limit=20&offset=0"

# One player: level, gems, zel, karma, energy, tokens, number of units, pending gifts
curl -s "${H[@]}" "$ADM/admin/players/<id>"

# Currencies, by delta or by value ("gems", "zel", "karma"; "reason" is logged)
curl -s "${H[@]}" -X POST "$ADM/admin/players/<id>/currency" \
     -d '{"gems":{"delta":50},"zel":{"set":100000},"reason":"compensation panne"}'
```

Bounds, those of `PresentReceipt`: gems 0 to 9,999, zel and karma 0 to 99,999,999. A value out of bounds is rejected (400). An **addition** is capped without ever lowering a balance already above the cap; a **subtraction** stops at 0.

### Gifts

A gift goes into the player's box (`user_presents`, through `gme.AddUserPresent`, like the game's deferred rewards). The player **claims it in game** (`PresentReceipt`): the game logic creates the unit or the item, applies the caps and refreshes its caches. Nothing is paid out until they have claimed it.

```bash
# A unit (archive id), with a text; "count" defaults to 1
curl -s "${H[@]}" -X POST "$ADM/admin/players/<id>/gifts" \
     -d '{"type":"unit","id":"10017","description":"Compensation"}'

# Gems, zel, karma (no "id")
curl -s "${H[@]}" -X POST "$ADM/admin/players/<id>/gifts" -d '{"type":"gems","count":50}'

# Items
curl -s "${H[@]}" -X POST "$ADM/admin/players/<id>/gifts" -d '{"type":"item","id":"20000","count":3}'

# View the box, remove a gift not yet claimed (input error)
curl -s "${H[@]}" "$ADM/admin/players/<id>/gifts?limit=20"
curl -s "${H[@]}" -X DELETE "$ADM/admin/players/<id>/gifts/<present_id>"
```

Types: `zel`, `gems`, `karma`, `item`, `material`, `sphere`, `unit`, `dungeon_key`, `medal`, `summoner_sp`, `summoner_arm`, `summon_ticket`, `summon_ticket_v2`, `guild_tokens`, `event_token`, `selector_ticket` (the `present_type` values that `PresentReceipt` can pay out). The unit and the item are checked on sending when the archive and the tables are loaded; for the other types, an unknown `id` stays **unclaimed** in the box, with a warning in the game log.

### Player accounts

The "username + password" accounts (Go extension, [accounts.md](accounts.md)): the player creates them in the game's Account page; the admin reads and repairs them.

```bash
# A player's username, dates, failures, lock (never the password digest)
curl -s "${H[@]}" "$ADM/admin/players/<id>/account"

# The player of a username (case-insensitive)
curl -s "${H[@]}" "$ADM/admin/accounts/Alice"

# New password: given, or generated by the server (returned only once in the response).
# Both lift the lock on attempts.
curl -s "${H[@]}" -X POST "$ADM/admin/players/<id>/account/password" -d '{"password":"N0uveau-mdp","reason":"ticket 42"}'
curl -s "${H[@]}" -X POST "$ADM/admin/players/<id>/account/password" -d '{"generate":true}'

# New username (same rules as the page: 3 to 16 characters [A-Za-z0-9_-], including a letter, unique)
curl -s "${H[@]}" -X POST "$ADM/admin/players/<id>/account/username" -d '{"username":"Alice_2"}'

# Delete the account: the player keeps their save, and can create a new one from the page
curl -s "${H[@]}" -X DELETE "$ADM/admin/players/<id>/account"
```

- Error responses:
  - `404 no_account`: the player has no account;
  - `404 player_not_found`: unknown player;
  - `409 username_taken`: username taken;
  - `400 bad_username` or `bad_password`: input breaks the rules;
  - `503 kdf_busy`: PBKDF2 derivation queue full.
- The given or generated password is never logged. The audit line carries the action (`compte : mot de passe`, `compte : pseudo`, `compte : suppression`), the username, and for a rename the old and the new one.
- A generated password has 12 letters and digits. Pass it to the player through a safe channel; they then change it in the Account page.

### Banners

`GET /admin/banners` lists what is active: the rotation (current and next game week, featured gates, start and end) and the tiles of the static rail with their gates. Read-only.

**Changing** the banners goes through the balance overlay, as files, deliberately not through the API (a wrong calendar shifts all the upcoming weeks):

1. write `<BF_BALANCE_ROOT>/server/archive/summon_rotation.json`: same format as `data/sources/bf-private-server-data/archive/summon_rotation.json`, whose file it replaces entirely. **The order of the `pool` is the calendar**: add the new gates at the end;
2. restart `bfserver`: the rotation loads at startup;
3. check: `GET /admin/banners`, and `GET /bf/gme/forgeStatus.php` (verdict of the overlay: applied, or the reason for the rejection; a rejected file leaves the image's rotation).

On S3, the file is uploaded to the bucket under the same path (see `docs/s3.md`); the restart is still needed.

## 3. Metrics and monitoring

`GET /metrics` (text format 0.0.4), concurrency-safe, with no allocation per request:

| Series | Labels | Content |
|---|---|---|
| `bf_game_requests_total` | `handler`, `result` (`ok`, `error`) | game requests |
| `bf_game_request_duration_seconds` (histogram) | `handler` | duration of each game request, from 1 ms to 30 s |
| `bf_http_requests_total` | `route`, `code` | HTTP requests (game port) |
| `bf_http_request_duration_seconds` (histogram) | `route` | HTTP duration |
| `bf_http_requests_in_flight` | | requests in progress |
| `bf_sessions_active` | | unexpired game sessions |
| `bf_content_missing_paths` | | game files requested and not found, still missing: the admin's list (Operations › Missing files, record X24) |
| `bf_content_missing_requests_total` | | requests for a missing game file since startup |
| `bf_content_stand_in_files` | | game files served by a stand-in, the original still wanted (extension X42); not counted in `bf_content_missing_paths` |
| `bf_push_registered`, `bf_push_queued` | | push notifications (`BF_PUSH`): registered players, queued messages |
| `bf_push_sent_total`, `bf_push_failed_total`, `bf_push_filtered_total`, `bf_push_dropped_total` | | push notifications since startup: accepted by ntfy, failed, held back (category disabled, player in game, hourly limit), dropped (queue full) ([push-notifications.md](push-notifications.md)) |
| `bf_backup_enabled`, `bf_backup_interval_seconds`, `bf_backup_restore_test_interval_seconds` | | backup settings of the admin (§ 4) |
| `bf_backup_last_success_timestamp_seconds`, `bf_backup_last_failure_timestamp_seconds`, `bf_backup_last_database_bytes` | | latest backup runs of the bfbackup agent (0: none yet) |
| `bf_backup_restore_test_last_success_timestamp_seconds`, `bf_backup_restore_test_last_failure_timestamp_seconds`, `bf_backup_restore_test_last_users` | | latest restore tests; players found in the restored database |
| `bf_backup_agent_last_seen_timestamp_seconds` | | heartbeat of the bfbackup agent |
| `bf_imagegen_enabled`, `bf_imagegen_monthly_cap_usd` | | image generation (`BF_IMAGEGEN=true` only, absent otherwise): 1; the monthly cap of the admin ([web/imagegen.md](web/imagegen.md)) |
| `bf_imagegen_jobs` | `model`, `state` | image generation jobs |
| `bf_imagegen_estimated_cost_usd`, `bf_imagegen_month_estimated_cost_usd` | | estimated cost of the counted jobs: all, this month (server time zone) |
| `go_goroutines`, `go_gomaxprocs`, `go_memory_heap_objects_bytes`, `go_memory_total_bytes`, `go_gc_cycles_total`, `go_heap_allocated_bytes_total`, `process_start_time_seconds` | | Go runtime |

The `bf_backup_*` series are read from the database every 30 seconds (tables of the bfbackup agent, § 4), whether backups are configured or not: on a server without the agent they stay at 0.

A client that makes up paths or requests does not make Prometheus grow and does not make `/metrics` unreadable:
- routes are reduced to a form without ids (`/x/123` becomes `/x/{id}`). They are capped at 64 values, and beyond that one reads `other`. The server's exact routes and `/healthz` always keep their label, outside this cap (`metrics.ReserveRoutes`);
- a label taken from the client is valid UTF-8, cut at 80 bytes (64 for `handler`);
- a game request missing from the table counts under `handler="unknown"`.

### Starting the monitoring

```bash
# with PostgreSQL, for example (without it: remove compose.postgres.yaml)
export BF_ADMIN_TOKEN=$(openssl rand -hex 32)
docker compose -f docker/dev/compose.yaml -f docker/dev/compose.postgres.yaml \
               -f docker/dev/compose.monitoring.yaml up -d --build
```

- Prometheus: <http://127.0.0.1:9092> (`BF_PROM_PORT`; 9091 stays with the web admin of `compose.web.yaml`, stackable with this file). Target `bfserver:9090`, config in `docker/monitoring/prometheus/prometheus.yml`;
- Grafana: <http://127.0.0.1:3000>, user `admin`, password `GRAFANA_PASSWORD`. The data source and the "Brave Frontier: Go server" dashboard are provisioned (`docker/monitoring/grafana/`), folder "Brave Frontier".

Pinned images: `prom/prometheus:v3.16.0`, `grafana/grafana:13.3.0`.

The dashboard shows: game requests per second, error rate, p95 and p99 latencies, sessions; requests and errors per handler; overall and per-handler latencies; a table of the handlers (calls, errors, p95, average); HTTP by route and by code; the Go runtime. The "Handler" variable filters the panels by handler.

### Memory: `GOMEMLIMIT`

The Go runtime lets the process grow to about twice its live heap before collecting. Measured on 2026-11-17 (a few players): live heap about 220 MB, about 490 MB resident without a limit, about 370 MB with `GOMEMLIMIT=350MiB`. The production example sets it (`BF_GOMEMLIMIT`, default `350MiB`). It is a soft limit: above it the collector works harder (at most half of the CPU), it never refuses memory. Raise it when the live heap of the dashboard (`go_memory_heap_objects_bytes`) gets close to it; `off` removes it.

### Memory: what holds it

Measured on 2026-12-23 with a profiled build (trial data on SQLite, no player, admin in French; live heap):

- **About 125 MiB at rest**: the game tables (about 90 MiB) and the rest of the server.
- **Pages** (admin, public site, in-game): about 0.5 MiB for each page built, the 64 last used at most (`pageKept`, `internal/web/web.go`). Release 1.4.0 built its 200 pages at startup, and all of them again for a second language or under the admin prefix, about 110 MiB each time: 235 MiB at rest, 346 MiB after the first page in French.
- **Unit tables of the client**: about 200 MiB while a validation reads them, released two minutes after their last use (`forge.cuMemo`). That is at startup (`overlay.Warm`), and when the dry runs of the workshop are run again: a draft or an overlay file changed, or thirty minutes passed ([web/diagnostics.md](web/diagnostics.md)).
- **Tables of the image under the overlay**: about 45 MiB, released thirty minutes after their last use (`overlay.baseCache`): a validation, a diff, the "To do" list of the admin.
- **Listing of an S3 bucket** (startup, then every `BF_FILES_RELOAD`): about 4 KiB of decoded answer per key, 290 MiB for the files of the game, collected every 10,000 keys so that no more than about 40 MiB wait at a time, and given back to the system when a relisting ends ([s3.md](s3.md#memory-of-a-listing)). Up to release 1.4.0 they piled up: 200 to 300 MiB more for three minutes, every ten minutes.

### Memory: transparent huge pages

On a host that has transparent huge pages on `always` (`/sys/kernel/mm/transparent_hugepage/enabled`) with the kernel's default `khugepaged/max_ptes_none` (511), the kernel gathers into huge pages again the memory the Go runtime gave back after a burst, and the process holds memory that nothing uses ([Go memory guide](https://go.dev/doc/gc-guide#Linux_transparent_huge_pages)). Measured on such a host on 2026-12-23, for the same live heap: 446 MiB resident with huge pages against 325 MiB without, three minutes after a validation (205 MiB live); 494 MiB against 257 MiB eight minutes later (159 MiB live).

The server therefore turns them off for its own process at startup (`prctl(PR_SET_THP_DISABLE)`, `cmd/bfserver/thp_linux.go`): `/proc/<pid>/status` then says `THP_enabled: 0`. `BF_HUGE_PAGES=true` leaves the kernel's setting, for a host tuned as the guide asks. On a release up to 1.4.0, `GODEBUG=disablethp=1` does the same for the heap; it is a switch of the Go runtime, which its documentation says will be removed.

### Importing the dashboard into an existing Grafana

1. Grafana, *Dashboards*, *New*, *Import*, load `docker/monitoring/grafana/dashboards/bfserver.json`;
2. choose the Prometheus source (the dashboard has a `datasource` variable: no editing of the JSON);
3. in the Prometheus of that Grafana, add the target:

```yaml
scrape_configs:
  - job_name: bfserver
    static_configs:
      - targets: ["<bfserver host>:9090"]
```

### Alert rules

`docker/monitoring/prometheus/alerts.yml`, loaded by the Prometheus of `compose.monitoring.yaml` (`rule_files` in `prometheus.yml`). Without an Alertmanager the alerts are listed at <http://127.0.0.1:9092/alerts>. To be notified: add an Alertmanager (`alerting:` section of `prometheus.yml`, then e-mail, ntfy…), or import the file into Grafana as Grafana-managed rules sent to a contact point. In another Prometheus: copy the file next to its configuration, add it to `rule_files`, and change `job="bfserver"` if the scrape job has another name. Checked by promtool, with unit tests (`alerts.test.yml`):

```bash
docker run --rm -v "$PWD/docker/monitoring/prometheus:/p:ro" --entrypoint promtool \
    prom/prometheus:v3.16.0 test rules /p/alerts.test.yml
```

The rate rules ignore 10-minute windows with fewer than 20 requests (a small server at night).

| Alert | Fires when | First thing to do |
|---|---|---|
| `BFServerDown` (critical) | `/metrics` unreachable for 2 minutes | `docker compose ps` and `logs bfserver`; is the database up (`/healthz`)? |
| `BFServerAbsent` (critical) | no `up{job="bfserver"}` series for 10 minutes | the scrape job is missing or renamed: `prometheus.yml`, or `job=` in the rules |
| `BFServerRestarting` (warning) | more than 2 restarts in 30 minutes | `docker compose logs --since 30m bfserver`; killed for memory (`docker inspect` → `OOMKilled`, `GOMEMLIMIT` above) |
| `BFGameErrorRate` (warning) | more than 5 % of game requests in error for 10 minutes | per-handler table of the dashboard, then the `error` lines of the log for that handler |
| `BFHTTPServerErrors` (warning) | more than 5 % of 5xx answers for 10 minutes | the log; database (`/healthz`) and bucket reachable? |
| `BFGameLatencyHigh` (warning) | game p95 above 1 s for 15 minutes | CPU and disk of the host; slow queries (`pg_stat_activity`); a large admin import in progress |
| `BFBackupsDisabled` (info) | backups off for a day | turn them on (§ 4), or silence the alert if another tool backs up |
| `BFBackupTooOld` (critical) | no successful backup for two intervals plus an hour (or never) | "Backups" page: agent connected? destination error? error of the latest run |
| `BFBackupFailing` (warning) | the latest backup failed and none succeeded since, for 30 minutes | error of the run on the page; "Check destination" |
| `BFBackupAgentMissing` (critical) | backups on, no heartbeat of the agent for 5 minutes | `docker compose ... ps bfbackup` and `logs bfbackup` (stopped, image missing, database unreachable) |
| `BFRestoreTestFailing` (critical) | the latest restore test failed | its error on the page: damage found by `restic check` → "Back up now", then check the destination; counts that differ → compare with the backup run |
| `BFRestoreTestTooOld` (warning) | no successful restore test for its interval plus two days | is the agent running? "Test restore now" |
| `BFMissingFilesRising` (warning) | 10 missing game files more than an hour before, for 5 minutes | Operations › Missing files in the admin: which paths, since when; add the files (§ 2, `docs/s3.md`), then "Reload the game files now" |

`BFMissingFilesRising` compares `bf_content_missing_paths` with its value an hour before: a phone that opens a new area can ask for a few missing files, a slow rise does not fire, and a restart does not reset the figure (the record X24 brings the paths still missing back into memory).

## 4. Backups

| What | Irreplaceable? | Backed up by |
|---|---|---|
| The database: players, accounts, admin content, overlay versions | **yes** | the bfbackup agent (§ 4.1); local dumps (§ 4.3) |
| The overlay (`BF_BALANCE_ROOT`, `balance/` of the bucket): what the admin wrote | yes, mostly (the versions in the database cover part of it) | the agent, item "overlay" |
| The other game files (bucket or volumes) | no if your data bundle and layers are kept elsewhere | the agent, item "game files" (several GB) |
| The secrets (`docker/prod/.env`, signing key, TLS CA) and the recovery sheet of the backups | yes | by you, offline and encrypted |

### 4.1 Off-machine backups: the bfbackup agent

Backups are set in the web admin, page "Backups" (owners; [web/backups.md](web/backups.md)): on or off, destination, items, schedule, retention, restore tests. They are made by **bfbackup** (`docker/backup/`), a container next to the game server: the server's image (scratch) has no `pg_dump`. The two share nothing but the game database.

- The admin writes the settings into the database (`backup_settings`). The agent reads them every 30 seconds and takes the page's requests ("Back up now", "Test restore now", "Check destination").
- **Backup**, every 1 to 24 hours: `pg_dump` (custom format, uncompressed: restic deduplicates then compresses) streamed into restic, without a copy on disk; the overlay and, if chosen, the other game files, copied from the bucket by rclone into the `bfbackup-stage` volume, then backed up. One restic snapshot per item, tags `database` (with `tables=` and `users=`, counted at backup time), `overlay`, `files`. Then the retention policy (`restic forget`; `prune`, which frees the space, once a day).
- **Encryption** on the agent's side (restic: AES-256 and the repository password): the destination only holds encrypted data.
- **Restore test**, weekly by default, and right after the first backup to a new destination: the latest database snapshot restored into a **throwaway PostgreSQL started inside the agent** (never the game database), its tables and players counted against the snapshot's tags; the latest overlay restored, its files counted; `restic check` reads back a share of the data (5 % by default). The other game files are not restored (size): the check covers them.
- Each run goes into `backup_runs` (the page's history), the heartbeat into `backup_agent`; the server exports them (§ 3), the alert rules watch them. A failed scheduled backup is retried after 15 minutes.

**Destinations.** Never a bucket on the same machine or the same disk as the database: it would die with it.

| Kind | For | Note |
|---|---|---|
| S3 | a bucket at a provider (Backblaze B2, Scaleway, Wasabi, AWS…) or on another machine | off-site: survives fire, theft and the local network. Key with read, write and delete on the bucket |
| restic REST server | `rest-server` on a NAS or another machine | with `--append-only`, the agent cannot delete anything: a compromised game host cannot wipe the backups. Set "Keep last" to 0 and prune on the NAS side |
| Folder | a disk or share mounted at `/backup` of the agent (`docker/prod/compose.backup.yaml`), writable by uid 70 | off-machine only if it is a network share or a disk taken away |

**Deploying it.**

1. A server version with the "Backups" page: it creates the tables at startup.
2. The agent's image: built on the host (`docker compose -f docker/prod/compose.yaml -f docker/prod/compose.backup.yaml build bfbackup`), or elsewhere and pushed to your registry (`docker buildx build --platform linux/amd64 -t <registry>/bfbackup:1 --push docker/backup`, then `BF_BACKUP_IMAGE=<registry>/bfbackup:1` in `.env`).
3. `docker compose -f docker/prod/compose.yaml -f docker/prod/compose.backup.yaml up -d bfbackup`; its log: `bfbackup 1 (restic …); database: postgres; overlay: …`.
4. Web admin, "Backups": the agent shows as connected. Choose the destination, the items and the schedule, save (password asked again), **keep the recovery sheet** shown once, turn backups on. Within a minute the history shows "destination ready, repository created", a first backup and a first restore test.
5. Prometheus: scrape the operations listener (§ 3) and load the alert rules.

A database outside this stack (another compose project, a shared PostgreSQL): `BF_BACKUP_DATABASE_URL` in `.env`, and the agent on that database's Docker network, in an override file next to the others:

```yaml
services:
  bfbackup:
    networks: [default, db]
    depends_on: !reset {}   # Compose 2.24 or later
networks:
  db:
    external: true
    name: <Docker network of the database>
```

**Secrets.** The destination's keys and the repository password are stored in the game database (`backup_settings`), like the two-factor secrets: whoever reads the database or a dump can read the backups, and delete them (except on an append-only REST server). The page never shows them again. The agent hands them to restic through its environment and a 0600 file, never on a command line; the database password goes through a pgpass file.

**The recovery sheet.** Without the repository password the backups cannot be read. The page shows it once, after the first configuration and after each change of destination: keep it off the machine (password manager, paper). Lost while the database still lives: `SELECT repo_password FROM backup_settings;`.

**Restoring by hand, the game host lost.** On any machine with Docker, with the recovery sheet:

```bash
# S3 destination; REST: RESTIC_REPOSITORY=rest:https://host:8000/path, RESTIC_REST_USERNAME,
# RESTIC_REST_PASSWORD; folder: -v /mnt/disk/repo:/repo and RESTIC_REPOSITORY=/repo
export RESTIC_REPOSITORY='s3:https://s3.example.org/<bucket>/<path>' AWS_ACCESS_KEY_ID=<key>
read -rs AWS_SECRET_ACCESS_KEY && export AWS_SECRET_ACCESS_KEY   # typed, not in the history
read -rs RESTIC_PASSWORD && export RESTIC_PASSWORD               # the sheet's password
restic() { docker run --rm -i -e RESTIC_REPOSITORY -e RESTIC_PASSWORD -e AWS_ACCESS_KEY_ID \
    -e AWS_SECRET_ACCESS_KEY -v "$PWD:/out" restic/restic:0.20.0 "$@"; }
restic snapshots                                       # tags database, overlay, files
(umask 077; restic dump latest --tag database /bf.dump > bf.dump)   # the database
restic restore latest:/stage/overlay --tag overlay --target /out/balance   # the overlay, in ./balance
```

Then: a new stack ([installation.md](installation.md)), `bf.dump` restored into its empty database, server stopped (§ 4.4), the overlay copied back under `balance/` of the bucket (`rclone copy balance <remote>:<bucket>/<prefix>/balance`), the server started.

**What it does not do.** No restore from the page: a restore replaces every player's state, it is done by hand, server stopped (§ 4.4). PostgreSQL only: with SQLite, copy the `bfdb` volume, server stopped. One destination at a time. The agent's own volumes (restic cache, staging) can be lost without harm.

**Tested** on 2026-12-12 on a throwaway stack (PostgreSQL 18.6, RustFS, `rest-server` 0.15.0): S3, REST (append-only, with and without retention) and folder destinations; repository created on first use; manual and scheduled backups and restore tests; wrong password; destination stopped during a backup (restic waits, then succeeds when it returns); unreachable destination; retention and prune. Then end to end, on a stack made of `compose.yaml`, `compose.test.yaml`, `compose.backup.yaml` and `compose.monitoring.yaml`: destination set on the "Backups" page, repository created, first backup (database, overlay, 152 game files) followed by its restore test (140 of 140 tables, 3 of 3 players), "Back up now" and "Test restore now", the `bf_backup_*` series in Prometheus, the sheet's commands run by hand, and `BFServerDown` firing 2 minutes after `bfserver` was stopped.

### 4.2 The tables shared with the agent

`backup_settings` (one row: the page's settings and the secrets), `backup_requests` (the page's buttons), `backup_runs` (history: kind, cause, times, status, summary, JSON details, error), `backup_agent` (heartbeat, tools, sources, state of the destination). The agent writes them with plain SQL through `psql`; their columns are a contract between the two: [web/backups.md](web/backups.md).

### 4.3 Local dumps (pgbackup)

`docker/dev/compose.backup.yaml`, to stack on `compose.postgres.yaml` in development, or on the production example ([installation.md](installation.md#10-backups)):

```bash
docker compose -f docker/dev/compose.yaml -f docker/dev/compose.postgres.yaml \
               -f docker/dev/compose.backup.yaml up -d
docker compose -f docker/prod/compose.yaml -f docker/dev/compose.backup.yaml up -d   # production
```

In the commands below, `docker compose ...` carries the same `-f`. The service reads the database password from `BF_PG_PASSWORD` (`docker/prod/.env` in production; `bf` by default in development) and keeps it in its `POSTGRES_PASSWORD` variable: the commands reuse it, without copying the password.

The `pgbackup` service (image `postgres:18.6-alpine`, the database's) runs `pg_dump` in custom format (`-Fc`, compressed) every `BF_BACKUP_INTERVAL`, to `/backups/bf-YYYYMMDDTHHMMSSZ.dump` (UTC time) in the `pgbackups` volume, and keeps the `BF_BACKUP_KEEP` most recent. Each backup is written under a `.tmp` name then renamed: a shutdown midway does not leave a truncated `.dump`. `pg_dump` does not block the game.

```bash
docker compose ... logs pgbackup                       # "backup done: …"
docker compose ... exec pgbackup ls -lh /backups       # the list
# immediate backup, outside the schedule
docker compose ... exec pgbackup sh -c \
    'PGPASSWORD="$POSTGRES_PASSWORD" pg_dump -h postgres -U bf -d bf -Fc -f /backups/bf-manuelle.dump'
# copy a backup to the host, into a directory readable by you only (the dump holds password
# digests and two-factor secrets; docker cp keeps the file's mode, 0644)
install -d -m 700 backups
docker compose ... cp pgbackup:/backups/bf-<date>.dump backups/
```

The volume is on the same machine as the database: these dumps are for going back quickly, not a backup against losing the machine (§ 4.1 for that). On S3 (`docs/s3.md`), only the database is backed up this way.

The web interface ([web.md](web.md)) keeps its accounts, sessions and audit log in database tables: `pg_dump` takes them along. **The balance overlay is not in it** (`BF_BALANCE_ROOT`: `bfbalance` volume in development, bucket folder on S3): the agent backs it up (item "overlay"); without it, copy the volume or the bucket folder; the versions the admin writes of it (`admin_overlay_versions`) cover most of it.

**Two-factor authentication and backups.** A backup contains, for each admin account, the digest of its password, the **two-factor secret in clear** (`admin_accounts.totp_secret`) and the digests of its recovery codes. Keep it like the database itself: restricted access, encrypted copy off the machine. Restoring a backup brings back two-factor authentication as it was at that time: an account that enabled it since will have to do it again, an account that removed it gets it back (remove it again, or go through recovery).

### 4.4 Restore

Consistent with `docs/postgresql.md`: database `bf`, user `bf`, locale C, encoding UTF8. Stop `bfserver` first (a single instance per database, and a restore under its feet would corrupt it).

**Into an empty database** (to check a backup, or to start from scratch):

```bash
docker compose ... stop bfserver
docker compose ... exec postgres createdb -U bf --locale=C --encoding=UTF8 -T template0 bf_restore
docker compose ... exec pgbackup sh -c \
    'PGPASSWORD="$POSTGRES_PASSWORD" pg_restore -h postgres -U bf -d bf_restore --no-owner --exit-on-error /backups/bf-<date>.dump'
docker compose ... exec postgres psql -U bf -d bf_restore -c 'SELECT count(*) FROM user_info;'
```

**Over the game database** (rollback): `--clean --if-exists` drops then recreates each object.

```bash
docker compose ... exec pgbackup sh -c \
    'PGPASSWORD="$POSTGRES_PASSWORD" pg_restore -h postgres -U bf -d bf --clean --if-exists --no-owner --exit-on-error /backups/bf-<date>.dump'
docker compose ... start bfserver
```

To replace the `bf` database entirely: `dropdb`, then `createdb` with the same options as above, then `pg_restore -d bf` without `--clean`. The server recreates nothing by hand: at startup it checks the migrations of the restored database.

## 5. Security

- **Do not expose the operations listener.** `/metrics` has no token: it is meant for the internal network. The compose file publishes it only on the host's `127.0.0.1`; for remote access, go through an SSH tunnel or a VPN, never through a `0.0.0.0` or through the game's reverse proxy. No rule of the game's proxy may route `/admin/` or `/metrics`.
- **Long, secret token**: `openssl rand -hex 32`, never in git or in an image (environment variable, or environment file outside the repository). It grants full access to accounts: changing the token means restarting `bfserver`. A token shorter than 32 characters prevents startup.
- The API is plain HTTP: on anything other than `127.0.0.1` or a private network, put it behind an encrypted tunnel. No rate limiting: the long token is the defence against repeated attempts, and failed attempts are logged.
- Writes are recorded twice: the audit log in the database (`admin_audit_log`, carried by `pg_dump`) and the `admin: write` line of the server log, to keep (`docker compose logs bfserver`) or to send to a log collector (`BF_LOG_FORMAT=json`). The compose files rotate each container's log (5 files of 20 MB, `logging` section): without a collector, a line stays only as long as it fits in these 100 MB. Without rotation, the log would end up filling the disk, database included; setting for the whole machine: `"log-driver": "local"` in `/etc/docker/daemon.json`.
- Change the Grafana password (`GRAFANA_PASSWORD`) before any access other than local.
- **Web admin**: same rule, its listener (`BF_WEB_ADMIN_LISTEN`) stays on the loopback; remote access through an SSH tunnel, or HTTPS behind a proxy with a separate host name. Accounts, roles, sessions, attempt limiting, audit log, initial account and recovery (`bfserver admin-reset-password`): [web.md](web.md).
- **Admin two-factor authentication** ([web/security.md](web/security.md)): optional per account, required of everyone with `BF_WEB_ADMIN_REQUIRE_TOTP=true` (to set as soon as the admin is reachable from the Internet). Recovery, from simplest to strongest: one of the holder's recovery codes; an owner removes two-factor authentication on the account's page; failing that, `docker compose exec bfserver /bfserver admin-reset-password <username>`, which gives a temporary password **and removes two-factor authentication**. The server's clock must be right (NTP): a code is valid for 30 seconds, with one step of tolerance on each side.

## 6. Web admin: what the operator must know

The details are in [web.md](web.md) and in `docs/web/`. What matters for running the server:

**Accounts and recovery**
- The web admin exists only if `BF_WEB_ADMIN_LISTEN` is set. On first startup, the `admin` account is created. Its password is that of `BF_WEB_ADMIN_PASSWORD`, otherwise it is generated and logged once only. It is changed at the first login.
- Create a personal owner account, then disable `admin`. Keep two owners: the last active owner can be neither disabled nor demoted.
- No owner can log in any more: `docker compose exec bfserver /bfserver admin-reset-password <username>`. The command gives a temporary password, lifts the lock, re-enables the account, closes its sessions and removes its two-factor authentication. It creates no account. Verified at the acceptance test of 2026-11-12.

**Two-factor authentication**
- Optional per account; `BF_WEB_ADMIN_REQUIRE_TOTP=true` requires it of everyone. To set as soon as the admin is reachable from the Internet.
- The server's clock must be right (NTP). Each holder keeps their ten recovery codes off the machine.

**Backups**
- The interface's tables are in the game database: `admin_accounts`, `admin_sessions`, `admin_audit_log`, `admin_totp_recovery`, `admin_overlay_versions`, `web_content`, `web_bounties`, `admin_gift_campaigns`, `admin_gift_deliveries`, and those of the shop (`shop_*`). A database backup carries them (`pg_dump`, or the SQLite file of the `bfdb` volume, copied with the server stopped).
- Move the admin's content to another database, without players or accounts: `bfserver export-content` and `import-content` (§ 8).
- A backup contains the two-factor secrets in clear: keep it like the database (§ 4).
- The overlay (`BF_BALANCE_ROOT`) is not in the database: back it up separately. The versions kept by the admin (`admin_overlay_versions`, 50 per file) make it possible to go back to a previous state of a file.

**Overlay and controlled restart**
- Two kinds of files: those the game reloads live (`server/rules.json`, hand-made battles: 2 seconds) and those it reads at startup (MST tables, rotations, `server/vortex.json`, `server/frontier_hunter.json`, game links). The admin marks the latter "awaiting restart", on each page and on the dashboard.
- `BF_WEB_RESTART=true` adds "Restart" for an owner: password asked again, line in the log, clean shutdown, exit with code 3. A Docker `restart` policy is needed (`unless-stopped` in `docker/dev/compose.yaml`): it is what relaunches the server, in 3 seconds at the acceptance test. Without this variable: `docker compose restart bfserver`.
- `BF_MCP=true` opens the admin MCP server at `/mcp` of the admin listener: an AI (Claude Code) connects to it with a key created in System › MCP keys (owner). Each call is in the log (`mcp.tool.call`, actor `mcp:<name>`); a key expires (30 days by default), can be revoked, and is switched off with its creator. See [web/mcp.md](web/mcp.md).
- `BF_IMAGEGEN=true` adds the "Image generation" module (System): images drawn by fal.ai for the workshop, billed per image; the key is set by an owner in the admin or given as a Docker secret (`BF_IMAGEGEN_FAL_KEY_FILE`), and a monthly cap (20 USD by default) refuses the jobs that would exceed it. See [web/imagegen.md](web/imagegen.md).
- During the restart, connected players see a network error for a few seconds; a battle started before the shutdown may not be counted. The restart page shows the number of open sessions.
- Changing the Frontier Hunter event: on a Monday just after midnight, server time zone ([web/challenges.md](web/challenges.md#event-in-service-extension-x7)).

**Server time zone (`TZ`, intended deviation E44)**
- `TZ` (in the compose files: `BF_TZ`) is a name from the IANA database, embedded in the image: `Europe/Paris`, `America/New_York`, `UTC`. Empty or absent: UTC. An unknown name, a POSIX rule (`CET-1CEST,…`) or a path prevents startup. The startup log states the chosen time zone (`fuseau du serveur TZ=Europe/Paris abréviation=CET décalage_s=3600`).
- The game day starts at midnight in this time zone, daylight saving time included: daily tasks, login and calendar, wheel, daily challenges, Colosseum (tickets, season on the 1st of the month), Frontier Gate, Merit shop and rotations (Monday at midnight), per-day limits of the shop. The C++ server counted its days at 08:00 UTC (midnight at UTC−8).
- The up-to-date client (module `heure`) reads `GET /bf/gme/action/getServerTimeZone.php` at launch (`3600 CET`): the server time of the Important News and the countdown of the daily tasks follow this time zone. An old client keeps its "PST" clock (UTC−8): its countdowns (tasks, bundles) are shifted when `TZ` is not `Etc/GMT+8`.
- Changing `TZ` on a running server shifts the game day once: depending on the time of the change, a new day may start earlier (daily rewards one more time) or start again. Preferably do it when both time zones are on the same day.
- The pages and the admin show times in this time zone, with its abbreviation.

**Scheduled gift campaigns**
- The campaign scheduler lives with the web admin. **Without `BF_WEB_ADMIN_LISTEN`, no scheduled campaign goes out**: a server restarted without the admin leaves its campaigns pending.
- A campaign in progress resumes at the next startup, in batches of 200 players, if the admin is active ([web/gifts.md](web/gifts.md)).

**Regression against the oracle**
- Always with `BF_ACCOUNT_REMINDER=false BF_WEB_PUBLIC=false BF_WEB_GAME_PAGES=false BF_LOCK_FIXES=false BF_GACHA_PRELOAD=false BF_SCENARIO_REPLAY=false BF_VORTEX_COUNTDOWN=false BF_VORTEX_ORDER=false BF_TILE_PAD=false BF_KEEP_UNIT_CHOICES=false BF_TZ=Etc/GMT+8` (`BF_LOCK_FIXES` since batch 112, [intended-deviations.md](intended-deviations.md) E27 and E28; `BF_GACHA_PRELOAD` since batch 134b, E43; `BF_SCENARIO_REPLAY` since 2026-11-27, E47; `BF_VORTEX_COUNTDOWN` since 2026-12-12, E52; `BF_TILE_PAD` since 2026-12-14, E60; `BF_KEEP_UNIT_CHOICES` since 2026-12-27, E62; `TZ=Etc/GMT+8` since 2026-11-21, E44, with the oracle launched in the same time zone) and an empty overlay. Last result: 999/999 on SQLite, PostgreSQL and S3 ([web/acceptance.md](web/acceptance.md)).

## 7. Tests

`scripts/go.sh test ./internal/metrics/ ./internal/admin/`: series and histograms, label escaping, bounded route, concurrency; authentication (wrong, missing, too short tokens), currencies (delta, value, caps, rejections with no effect on the database), gifts (`user_presents` rows, removal, rejection), search, banners, player accounts (read, reset given or generated, rename, deletion, rejection), audit log. On PostgreSQL: `GO_DOCKER_ARGS="--network bf-pg_default -e BF_TEST_POSTGRES_URL=postgres://bf:bf@postgres:5432/bf_test?sslmode=disable" scripts/go.sh test -tags bfpgtest ./internal/admin/`.

Admin content (§ 8): `scripts/go.sh test ./internal/contentexport/`, and `-tags bfpgtest` on PostgreSQL.

## 8. Backing up and moving the admin's content

What the admin creates lives in two places.

| Where | What | How to move it |
|---|---|---|
| **Overlay files** (`BF_BALANCE_ROOT`: `bfbalance` volume, or bucket folder) | announcements (`news/posts.json`), login calendar (`server/archive/login_campaign.json`), gates and rotations, Bazaar, mission rules, hand-made battles, gift settings, starter pack, units and texts published to the client… | with the game data (`balance/` folder of the production bundle: [production-data.md](production-data.md)), or through the admin's overlay export (`/export`, [web/overlay.md](web/overlay.md)) |
| **Database** | page texts and public site settings (`web_content`), bounties (`web_bounties`), gift campaigns (`admin_gift_campaigns`), shop (`shop_categories`, `shop_offers`, `shop_offer_periods`) | `bfserver export-content`, then `bfserver import-content` on the new database (below) |
| Server code | campaign templates ("Outage compensation", "Event gift"), default page texts | nothing to do: they come with the server |

The "Calendar" module only reads the game: it has nothing to move. A full backup (`pg_dump`, § 4) carries everything, **players and accounts included**; the two commands take only the content.

### 8.1 The commands

```bash
# Source server: export (read-only; "-": standard output)
docker compose exec -T bfserver /bfserver export-content - > contenus-admin.json

# Target server: started ONCE on its new database (it runs the migrations), then
docker compose exec -T bfserver /bfserver import-content - < contenus-admin.json
docker compose restart bfserver
```

- The database is the one from the server's variables (`BF_DB_DRIVER`, `BF_DB_PATH`, `DATABASE_URL`): SQLite or PostgreSQL, in both directions.
- `-T`: without a terminal, otherwise `docker compose exec` corrupts the stream. A path in place of `-` reads or writes a file in the container (`/tmp` in the image); the export refuses to overwrite an existing file.
- **Export**: read-only (a test checks it). It applies the rules of § 8.3 and states on standard error what it took, what it left and why. A content item that the import would reject stops it, with its reason: fix it in the source admin.
- **Import**: a migrated database whose content tables are **empty**; the file read strictly; each content item validated as the admin would validate it; then **a single transaction**, with one line in the audit log (`content.import`, actor `cli`, name `import-contenus`). Bounties also have their `bounties.create` lines (actor `system`, "full import"). A rejection writes nothing (and leaves no line in the log). The restart empties the caches of the public site and of the in-game pages (texts kept 30 seconds, rendered pages); the shop and the admin read the database on each request.
- The units and items referenced (gifts, offer contents and costs) are validated against the archive and `item_mst` only if these tables are loaded: the command does not load them. The server validates them again when a campaign starts and on each purchase. With the game data of the source server (the production bundle), nothing changes.

### 8.2 The format

A JSON document, `{"format": "bf-content-admin", "version": 1, …}`, indented, stable: the same database exported twice gives the same bytes, apart from `exported_at`.

| Key | Content |
|---|---|
| `format`, `version` | `bf-content-admin` (`bf-contenus-admin` before 2026-12-06, still read), `1` |
| `exported_at`, `server_commit` | date of the export (UTC), commit of the server that made it; for information |
| `web_content` | `{key, lang, title, body, updated_at}`: the saved texts (the default texts are not there) |
| `web_bounties` | the bounties, in the bounty import format (`code`, `category`, `state`, `priority`, `en`, `fr`, `list`, `links`: [web/public-site.md](web/public-site.md)), in page order |
| `gift_campaigns` | `{title, description, title_fr, description_fr, rewards, target, scheduled_at, created_at}`; all start again as drafts. `title_fr` and `description_fr` are written only when there is a French text; a server older than 2026-12-25 refuses a file that has them |
| `shop_categories` | `{ref, title_en, title_fr, image, sort_order, state, created_at, updated_at}`; `ref`: its number in the file |
| `shop_offers` | `{category (ref, 0: none), state, channels, title_en, title_fr, text_en, text_fr, image, icon, rewards, cost, player_limit, limit_reset, max_per_purchase, global_stock, min_level, sandbox, always_open, sort_order, periods, created_at, updated_at}`; `player_limit` and `global_stock` at 0: no limit, no stock |

Strict reading: UTF-8, 16 MiB at most, a single JSON object (nothing after it), all sections present (`[]` if empty), no unknown field, at every level. The format and the version are read first: a file of another version is rejected as such, before its fields.

### 8.3 The move rules

| Content | Rule | Why |
|---|---|---|
| everything | no players, no username accounts, no admin accounts, no sessions, no logs, no deliveries, no purchases; the "created by" and "modified by" columns (an admin account) are not exported | the requirement: no player or user data. Imported content carries author 0, or `import-contenus` for an offer (its page shows "created by import-contenus") |
| campaign targeting a list of players | the list is removed, the other filters stay; if the list was the whole target, the campaign is not moved. A file in which a target names a player is rejected | the ids and Friend IDs are those of players of the other database. An emptied target would target **all** players (a target without a filter filters nothing): so it is never written |
| campaign already sent (in progress, finished, failed) | moved as a **draft**, without start time, players served at 0: a template to review | its sending belongs to the other server; its content (title, text, gifts, filters) can be reused. Nothing goes out without going through the draft, its preview and the sensitive mode |
| scheduled campaign | moved as a draft, with its time | the new server's scheduler must not send anything on its own: it is rescheduled after being reviewed |
| cancelled campaign | not moved | the administrator had abandoned it |
| shop offers | sales at 0 (the stock becomes full again), version at 1; state, price, limits, stock, periods and texts kept | the sales count purchases by players of another database; the version only serves to reject a purchase prepared on an offer modified since |
| purchases, per-player purchase counters | not exported | they name players |
| ids | renumbered: the file carries none; a category has a `ref` in it that its offers reference, the target database gives new ids (on PostgreSQL, those of its sequences) | copied ids would clash with PostgreSQL's sequences; and nothing else references them: purchases are not moved |
| creation and modification dates | kept | they say nothing about a player; an offer's page stays correct |
| target database | migrated, content tables empty (`web_content`, `web_bounties`, `admin_gift_campaigns`, `admin_gift_deliveries`, `shop_categories`, `shop_offers`, `shop_offer_periods`, `shop_player_counts`, `shop_purchases`); otherwise rejection, nothing written | the import does not merge: it installs a new database. Deliveries or purchases left without their campaign or their offer would attach to the new ids |

### 8.4 Rejections

Each one states its reason, and nothing is written: not JSON or not UTF-8; more than 16 MiB; another format; another version; an unknown field; text after the object; a missing or null section; a text with an unknown key, a language other than `en` or `fr`, given twice, outside its kind (title of a setting, `true`/`false`, address, empty free page…); a bounty that the bounty import would reject; a campaign whose target names a player, without a target, or with an invalid gift; a category without `ref` or with a `ref` already taken, with an unknown state; an offer of a category absent from the file, with an unknown state, invalid for the admin (content, costs, bounds, periods), active with neither a period nor "always", native without a category; a non-migrated database; an already populated database.

### 8.5 The tables, classified

The 111 tables of a migrated database on 2026-11-15 (124 migrations from the C++ server, 6 for extensions). The same list is in `internal/contentexport/tables.go`; a test compares it with a migrated database: a new table must be classified there. That file is the reference: the tables added since are classified there and not in the table below (for example the backup tables of § 4.2: `backup_settings` user, `backup_requests` and `backup_runs` log, `backup_agent` runtime state).

| Class | Tables | Carried over |
|---|---|---|
| **Admin content** (6) | `web_content`, `web_bounties`, `admin_gift_campaigns`, `shop_categories`, `shop_offers`, `shop_offer_periods` | exported, as in § 8.3 |
| **User**: admin accounts (3) | `admin_accounts`, `admin_sessions`, `admin_totp_recovery` | never: the new database creates its `admin` account |
| **Log** (2) | `admin_audit_log`; `admin_overlay_versions` (versions of the overlay files) | never. The files themselves travel with the data; on the new database, their history starts with an "outside the admin" version |
| **Runtime state** (5) | `migration_status`, `go_migration_status`, `server_state` (day offsets, start of the level race), `unit_stat_basis` (derived from `unit_mst` at each startup), `sqlite_sequence` | never: the server rebuilds them |
| **Player** (95) | extensions: `player_accounts`, `account_page_tokens`, `player_languages`, `admin_gift_deliveries`, `shop_player_counts`, `shop_purchases`; devices and transfers: `gumi_live_users`, `transfer_device_claims`, `account_transfer_codes`, `account_transfer_attempts`, `account_transfers`, `account_reset_queue`; battles and rankings: `arena_battle`, `colosseum_battle`, `level_race`; raids: `raid_blacklist`, `raid_chat`, `raid_clear`, `raid_equip_items`, `raid_mission_bag`, `raid_mission_boss`, `raid_mission_event`, `raid_mission_kill`, `raid_mission_party`, `raid_mission_user`, `raid_room`, `raid_room_member`, `raid_room_mission`, `raid_user`, `raid_user_stat`; the player: `user_info` and the 64 `user_*` tables (`user_achievement_deliver`, `user_achievement_subjects`, `user_achievement_trades`, `user_arena`, `user_brave_medals`, `user_campaign_deck_pos`, `user_campaign_decks`, `user_campaign_missions`, `user_campaign_state`, `user_colosseum`, `user_colosseum_class`, `user_colosseum_reward`, `user_colosseum_season`, `user_daily_challenges`, `user_daily_spin`, `user_daily_task_claims`, `user_daily_tasks`, `user_decks`, `user_dungeon_keys`, `user_entered_features`, `user_equip_bonus_items`, `user_equip_items`, `user_event_tokens`, `user_exchange_purchases`, `user_friends`, `user_frohun_claims`, `user_frohun_rewards`, `user_frohun_scores`, `user_frontier_gate_run`, `user_frontier_gates`, `user_gifts`, `user_guild_board`, `user_guild_members`, `user_guild_requests`, `user_guilds`, `user_helper_lends`, `user_items`, `user_journal_tasks`, `user_login_campaign`, `user_mission_continue_receipts`, `user_mission_continues`, `user_mission_runs`, `user_mystery_boxes`, `user_presents`, `user_race_pick`, `user_recipe_crafts`, `user_relations`, `user_scenarios`, `user_selector_tickets`, `user_sounds`, `user_summon_tickets_v2`, `user_summoner`, `user_summoner_arm_levels`, `user_summoner_arms`, `user_team_archive`, `user_town_facilities`, `user_town_locations`, `user_trial_decks`, `user_unit_alt_art`, `user_unit_dbb`, `user_unit_dictionary`, `user_unit_pick`, `user_units`, `user_warehouse_rows`) | never |

### 8.6 The export of `bf-dev` (2026-11-15)

Database surveyed on a copy of the `bf-dev_bfdb` volume (tar stream, opened with `immutable=1`, digest identical to the original before and after):

- **content in the database: none.** `web_content`, `web_bounties`, `admin_gift_campaigns`, `shop_categories`, `shop_offers`, `shop_offer_periods`: 0 rows. The log confirms it: no `texts.*`, `bounties.create`, `gifts.campaign.*` or `shop.*` action; its 139 rows: 43 logins, 39 overlay imports, 51 gifts and changes made to a player, 5 account creations and password changes, one bounty export (empty);
- what the admin of `bf-dev` created is **in the overlay**: 18 files (`server/client_units.json`, `server/client_texts.json`, `server/archive/{ai,gacha,event_exchange}.json`, `server/mst/{gacha_mst,gacha_category_mst}.json`, `server/raids.json`, 10 hand-made battles), which the production bundle carries over (`balance/` directory). It wrote neither announcements (`news/posts.json`) nor a login calendar (`server/archive/login_campaign.json`);
- the rest: 4 players (`user_info`) and their data, 9 device accounts, 4 username accounts, 2 admin accounts and 1 session, 139 log rows, 39 overlay versions, the runtime state.

`data/prod/contenus-admin-20261115.json` (245 bytes, SHA-256 `d22cebe1caea565a084df4f180d840480dc139548b04766724a52f9c183cc03c`): a valid document with five empty sections; it imports (0 content, one log row). It will be enough to redo the export (§ 8.1) once `bf-dev` has content in its database.

### 8.7 Tests

- **Go** (`internal/contentexport`, SQLite, and `-tags bfpgtest` on PostgreSQL 18.6): each kind of content created by the admin services; round trip exported, imported, re-exported **byte-for-byte identical**; no player or account id in the file; sales, versions, authors and deliveries reset to zero; ids renumbered (a category sorted before an older one takes id 1); campaign rules (draft, scheduled, finished, failed, in progress, cancelled, named target alone or with filters); the export only reads (a database that rejects every write); 29 file rejections, and the database stays empty; populated database (texts, purchases, deliveries); non-migrated database; an error in the middle of the write rolls everything back; database without content; every table classified. SQL inventory: `TestPostgresInventory` (1,359 queries checked by `EXPLAIN`, including those of the import).
- **Real round trip** (2026-11-15, image of this batch's code): a copy of `bf-dev` on a separate SQLite stack (`bf-c121s`, the copy's admin accounts removed), content created **in its admin** (two categories, two offers of which one active, three campaigns of which one sent to four players, two texts, the ten bounties of the example, the bounty page opened), two simulated purchases in the database; export (3 texts, 10 bounties, 2 campaigns, 2 categories, 2 offers; the campaign that targeted only two players left out, the list of four players removed from the other, 3 sales reset to zero; no player id in the file); import into a new PostgreSQL database started by the server (`bf-c121`): the empty export of `bf-dev` then this one go through, the second import is rejected ("base déjà remplie"), a version 2 file too; after a restart, the Shop, offer ("created by import-contenus", sold: 0, stock 50), Categories, Gifts (two drafts), Texts, Bounties, Public site and Audit log pages show them, `/bounty` serves the ten bounties and the home page the imported name; the re-export from PostgreSQL is identical to the imported file, apart from `exported_at`. Screenshots: `data/web/screens/c121-source-*.png` and `c121-cible-*.png`; working scripts outside the repository.
