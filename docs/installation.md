# Installing a server

This tutorial installs the server in production:
- the published image `ghcr.io/dim145/brave-frontier-server`;
- an **empty PostgreSQL** database at first startup;
- the game files in an **S3 bucket**;
- the Android client patched to point at your address.

It applies to a server on the Internet as well as to a home server.

The repository contains no game data. You fetch it yourself, from the public sources: [public-sources.md](public-sources.md).

## 1. Prerequisites

- **A Linux machine**, amd64 or arm64, with Docker Engine and Docker Compose v2 (`docker compose`). Everything goes through Docker: nothing else to install.
- **Disk space**:
  - about 4 GB for the bucket (3.3 GiB of game files) and a few hundred MB for the database;
  - about 10 GB more while the data is being prepared.
- **This repository**, for the compose file and the scripts:

  ```bash
  git clone https://github.com/Dim145/brave-frontier-server.git
  cd brave-frontier-server
  ```

- **The game data**, prepared as described in [public-sources.md](public-sources.md) § 3. Count a few hours, mostly for the downloads.
- **The Global 2.19.6.0 APK** (`sg.gumi.bravefrontier`, arm64 library), found by yourself (§ 8), and an arm64 Android phone.
- **An address the phones can reach**: domain name or IP. Including the port, it fits in **19 characters at most**, for example `bf.example.org:9960`. This is a limit of the client patch.

## 2. The server image

`ghcr.io/dim145/brave-frontier-server:<version>`, published at each release of the repository (`.github/workflows/release.yml`):
- the release `v1.2.0` gives the tag `1.2.0`, then `latest`;
- a pre-release does not move `latest`.

| | |
|---|---|
| Architectures | `linux/amd64`, `linux/arm64` |
| Contents | the static Go binary `/bfserver`, on a `scratch` image, without any game data |
| User | 65532 (non-root) |
| Port | 8080: the game, its files, the in-game pages, the public site |
| Health | `HEALTHCHECK` through `/bfserver healthcheck` |
| Commands | `serve` (default), `migrate`, `healthcheck`, `admin-reset-password`, `export-content`, `import-content`, `import-sqlite` |

Prefer a precise version to `latest`: an update is a decision (§ 11).

To try the repository's code instead of the published image: add `-f docker/prod/compose.test.yaml` to the commands below, with `up -d --build bfserver`.

## 3. The stack: PostgreSQL, S3, server

`docker/prod/compose.yaml` describes three things:

| Service | Role |
|---|---|
| `postgres` | PostgreSQL 18.6: database `bf`, locale C, volume `pgdata`. Empty at first startup: the server creates its tables |
| `rustfs`, `s3-bucket` | profile `s3-local`: an S3 on the same machine (RustFS, one node, volume `s3data`, never published), and the creation of the bucket |
| `bfserver` | the image of § 2, without any volume. The game is published on `${BF_GAME_BIND}:${BF_GAME_PORT}` (9960). The web admin is published only on `127.0.0.1:${BF_WEB_ADMIN_PORT}` (9091) |

Prepare the values:

```bash
install -m 600 docker/prod/.env.example docker/prod/.env
# then change EVERY "example" value: see § 4
openssl rand -hex 24      # a PostgreSQL password (letters and digits only)
openssl rand -hex 32      # an S3 secret
```

Compose reads `docker/prod/.env` by itself. This file is ignored by git: keep it out of the public repository, and back it up (§ 10).
- `install -m 600` creates it readable by you only. A `cp` would leave it readable by every account on the machine (umask 022), while it holds the database password, the S3 secret and the admin tokens.
- Docker rotates the logs of each container of the stack: 5 files of 20 MB at most (`logging` section of the compose file). Without this rotation, the log grows without limit, and a full disk stops PostgreSQL. Setting for the whole machine: `"log-driver": "local"` in `/etc/docker/daemon.json`. To keep the logs longer: a collector ([operations.md](operations.md#5-security)).

**An S3 from a provider** (AWS S3, Scaleway, Garage…) instead of RustFS:
- in `.env`: `COMPOSE_PROFILES=` (empty), then the address, the bucket and a key **restricted to this bucket**, with `s3:ListBucket`, `s3:GetObject`, `s3:PutObject` and `s3:DeleteObject`;
- `BF_S3_BUCKET_LOOKUP` depending on the provider (`path` for Garage);
- `BF_S3_NETWORK=` (empty).

Start the database and the S3, without the server:

```bash
docker compose -f docker/prod/compose.yaml up -d postgres rustfs s3-bucket
```

## 4. The variables

All the configuration goes through environment variables: no configuration file. Those of `docker/prod/.env`:

| Variable | Role | To do |
|---|---|---|
| `BF_VERSION` | image tag (§ 2) | the chosen version |
| `BF_PG_PASSWORD` | PostgreSQL password | **to change**; letters and digits only: it goes as is into `DATABASE_URL` |
| `COMPOSE_PROFILES` | `s3-local`: the stack's RustFS; empty: a provider | depending on the S3 |
| `BF_S3_ENDPOINT`, `BF_S3_BUCKET`, `BF_S3_PREFIX` | S3 address, bucket, root of the server in the bucket | depending on the S3 |
| `BF_S3_ACCESS_KEY`, `BF_S3_SECRET_KEY` | bucket key (for RustFS: its admin credentials) | **to change** |
| `BF_S3_REGION`, `BF_S3_BUCKET_LOOKUP` | region; `auto`, `path` or `dns` | depending on the S3 |
| `BF_S3_NETWORK` | Docker network from which `scripts/prod-data-s3.sh` reaches an unpublished S3 | `brave-frontier_default` with RustFS, empty otherwise |
| `BF_GAME_BIND`, `BF_GAME_PORT` | published listener of the game | `0.0.0.0` and `9960`; behind a proxy on the same machine: `127.0.0.1` (§ 9) |
| `BF_WEB_ADMIN_PORT` | port of the admin on the host's `127.0.0.1` | `9091` |
| `BF_PUBLIC_HOST`, `BF_RESOURCE_HOST` | `host[:port]` that `/dls` announces to the client: the API, then the files. Empty: the host each client requests | online: your address, the one in the APK (§ 8) |
| `BF_WEB_BASE_URL` | public address of the web pages ("Account" page of the patched client) | online: `https://bf.example.org` |
| `BF_WEB_LANG` | default language of the public site: `en` or `fr` | your choice |
| `BF_WEB_ADMIN_PASSWORD` | password of the first `admin` account (12 to 128 characters); empty: generated and logged once (§ 6) | your choice |
| `BF_WEB_ADMIN_ORIGIN` | public origin of the admin, if it goes through a proxy | empty with a tunnel |
| `BF_WEB_ADMIN_PREFIX` | path of the admin on the site's domain (`/admin`), behind a proxy that forwards it as is (§ 9) | empty with a tunnel |
| `BF_WEB_ADMIN_REQUIRE_TOTP` | `true`: two-factor authentication required for every account | `true` if the admin is reachable from the Internet |
| `BF_WEB_ADMIN_LANG` | language of the admin: `en` or `fr` (each browser can switch) | `en` |
| `BF_WEB_TRUSTED_PROXIES` | networks (CIDR) of the proxies whose `X-Forwarded-For` and `X-Forwarded-Proto` the server reads | behind a proxy (§ 9) |
| `BF_WEB_RESTART` | "Restart" button of the admin | `true` |
| `BF_MCP` | admin MCP server at `/mcp` of the admin listener; keys in System › MCP keys ([web/mcp.md](web/mcp.md)) | `false`; `true` to plug in an AI |
| `BF_IMAGEGEN` | AI image generation of the workshop: "Image generation" module, its worker and its metrics ([web/imagegen.md](web/imagegen.md)); each job is billed by the provider | `false`; `true` to generate images |
| `BF_IMAGEGEN_FAL_KEY_FILE` | file holding the fal.ai API key (a Docker secret); read at each use, it takes precedence over the key set in the admin | empty: the key set in the admin |
| `BF_ADMIN_LISTEN`, `BF_ADMIN_TOKEN` | operations listener: `/metrics`, `/healthz`, API `/admin/`; token of 32 characters at least | empty: disabled ([operations.md](operations.md)) |
| `BF_HUGE_PAGES` | `true`: the kernel may back the memory of the server with transparent huge pages; `false`: the server does without them, so that the memory it gave back is not gathered again (Linux) | `false` ([operations.md](operations.md#memory-transparent-huge-pages)) |
| `BF_LOG_LEVEL` | `debug`, `info`, `warn`, `error` | `info` |

The compose file sets the rest:
- `BF_DB_DRIVER=postgres` and `DATABASE_URL`;
- `BF_STORAGE=s3`;
- the overlay `BF_BALANCE_ROOT=./balance`;
- `BF_WEB_POWER_FILE=extras/power.json`: an optional file; if absent, nothing is shown.

The other variables keep their defaults, and the complete list is in [s3.md](s3.md#environment-variables). For example:
- `BF_LANGUAGES`: the languages offered by the `--language` client;
- `BF_SHOP`: the shop;
- `BF_LOCK_FIXES`: the corrected game locks.

A malformed value prevents startup, with a message that says why.

## 5. Loading the data

The server reads, under the bucket root (`BF_S3_PREFIX`):

| Directory | Contents | Variable (default with S3) |
|---|---|---|
| `game_content/` | `content/` and `mst/`: the files the client downloads | `BF_ASSETS_DIRS` (`game_content`) |
| `mst/` | the decoded MST tables | `BF_MST_ROOT` (`mst`) |
| `archive/` | missions, AI, units, gates, rotations… | `BF_ARCHIVE_ROOT` (`archive`) |
| `system/` | `features.json`, `notice_info.json`, `brave_slots.json` | `BF_SYSTEM_ROOT` (`system`) |
| `balance/` | the overlay: what the admin changes (gates, Bazaar, battles, published units and texts…) | `BF_BALANCE_ROOT` (`./balance`) |
| `extras/` | optional: `power.json` | `BF_WEB_POWER_FILE` |

`scripts/prod-data-s3.sh` loads the bucket, in an rclone container. It takes either:
- **a zip bundle** made by `scripts/prod-data.sh`: each file is checked against its `MANIFEST.tsv` ([production-data.md](production-data.md));
- **a tree** `brave-frontier-data/` already extracted, also checked if `MANIFEST.tsv` is next to it.

**From the public sources.** Once the data is rebuilt ([public-sources.md](public-sources.md) § 3), assemble the tree. `prod-data-s3.sh` expects the six directories, even empty:

```bash
A=data/arbre/brave-frontier-data
mkdir -p $A/balance $A/extras
cp -R data/game/assets $A/game_content                     # the dump: content/ and mst/
cp -R data/game/layers/bflegacy-YYYY-MM-DD-2/content/. $A/game_content/content/   # the BF-Legacy layer
cp -R data/game/mst-json $A/mst
cp -R data/sources/bf-private-server-data/archive $A/archive
cp -R upstream/bf-private-server/server/deploy/system $A/system
```

Merging the layer into `game_content/` gives the same result as serving it before the dump: it only contains files absent from the dump.

**Upload**, then start the server:

```bash
(set -a; . docker/prod/.env; set +a; scripts/prod-data-s3.sh data/arbre/brave-frontier-data)
# or, with a bundle: scripts/prod-data-s3.sh brave-frontier-data-YYYYMMDD.zip
docker compose -f docker/prod/compose.yaml up -d bfserver
docker compose -f docker/prod/compose.yaml logs -f bfserver    # "S3 storage: bucket listed … objects=…", then "server started"
```

What the loading does:
- a file already present and unchanged is not sent again;
- **the `balance/` overlay is uploaded only if the bucket does not have one yet**: a reload never overwrites what the admin has written (`BF_PROD_OVERLAY=replace` to overwrite it);
- the server lists the bucket at startup: **restart it after each upload**. The overlay, for its part, is reloaded every 2 seconds.

**The overlay batches** produced by the public rebuild (battles, raids, AI, units, gate, Bazaar, French) are then imported in the admin, **Overlay › Import**, in the order of [public-sources.md](public-sources.md) § 3.2. Some require a restart. Never import a batch of units made for files other than yours: a unit published without its files makes the client loop on a download error.

## 6. The first admin account

On an empty database, the server creates the `admin` account (owner) at its first startup. The complete walkthrough, screen by screen, is in [production-data.md](production-data.md#4-the-first-admin-account).

1. **The initial password**: the one in `BF_WEB_ADMIN_PASSWORD`, otherwise a randomly generated password. The server writes it **only once** in its log:

   ```bash
   docker compose -f docker/prod/compose.yaml logs bfserver | grep "initial admin account"
   ```

   A generated password stays readable in the container log, and in any collector, until the first login: sign in right away, or provide `BF_WEB_ADMIN_PASSWORD`.

2. **Reaching the admin.** It listens only on the host's loopback. From your workstation, open an SSH tunnel, then http://127.0.0.1:9091/:

   ```bash
   ssh -L 9091:127.0.0.1:9091 <user>@<server>
   ```

3. **Sign in** with `admin` and this password. The server immediately requires choosing another one: 12 characters at least, not among common passwords.
4. **Then**:
   - enable two-factor authentication;
   - create your own owner account, then a second backup owner, and disable `admin`;
   - the rest of the admin is described in [web.md](web.md).

Password lost, or no owner can sign in any more: the command below gives a temporary password, lifts the lock and removes two-factor authentication.

```bash
docker compose -f docker/prod/compose.yaml exec bfserver /bfserver admin-reset-password <username>
```

## 7. Taking over the contents of another server

What the admin creates lives in two places ([operations.md](operations.md#8-backing-up-and-moving-the-admins-content)):
- **the overlay files** (`balance/`): gates, Bazaar, battles, announcements, login calendar, published units and texts… They travel with the game data: `balance/` directory of the bundle, or **Overlay › Export** then **Import** in the admin;
- **the database**: texts and settings of the public site, bounties, gift campaigns, shop. Two commands take them over, **without players or accounts**:

```bash
# Source server: export, read-only
docker compose -f docker/prod/compose.yaml exec -T bfserver /bfserver export-content - > contenus-admin.json
# Target server: started once on its new database (it runs its migrations), then
docker compose -f docker/prod/compose.yaml exec -T bfserver /bfserver import-content - < contenus-admin.json
docker compose -f docker/prod/compose.yaml restart bfserver
```

- `-T` is essential: without it, `docker compose exec` corrupts the stream.
- The import requires **empty** content tables and runs in a single transaction: a rejection writes nothing.
- The gift campaigns come back as **drafts**, to be reviewed before any sending; the shop sales start again from zero.
- To take over **everything**, players included, restore a database backup instead (§ 10).

## 8. The Android client

The original client talks to gumi's servers, now closed. `scripts/patch-apk.sh` patches it to point at your address, in the tools container. It rebuilds nothing: it modifies `libgame.so`, the package name and the displayed name, then signs the APK with a local key.

```bash
# Put the Global 2.19.6.0 APK at the root of the repository; its arm64 libgame.so is checked by SHA-256
# and its original signature (gumi Asia) by apksigner
scripts/tools.sh bash scripts/patch-apk.sh --accounts --language --shop \
    "Brave+Frontier_2.19.6.0_APKPure.apk" bf.example.org:9960
# output: data/out/bf-accounts-language-shop-<host>.apk
```

**The address.**
- `<host:port>` is the client's discovery host: 19 characters at most. Online, put the same value in `BF_PUBLIC_HOST`.
- The game files always go over **HTTP**: it is hard-coded in the client. The port of the address must therefore stay open.

**The options**, to combine:

| Option | What it adds | What it reads in addition |
|---|---|---|
| `--accounts` | a username and a password to recover one's game on another phone; "Account" page; "Secure your account?" on the home screen ([accounts-client.md](accounts-client.md)) | 13 files of the transfer screens, in the game content (`/data/game/assets/content` in the container; another directory through `BF_CONTENT`) |
| `--language` | the language choice in the options; French, if the server serves its column (`BF_LANGUAGES` with `fr`) | `text_local.csv` with seven values and the French images of `scripts/language_fr.py` (`BF_LANGUAGE_FR`, [public-sources.md](public-sources.md) § 3.2) |
| `--shop` (requires `--accounts`) | the Gems button of the Shop menu opens the server's shop, instead of the Google Play one | nothing |
| `--tls ca` | the API over HTTPS, with your own CA patched into the client ([tls.md](tls.md)); `--files host:port` gives the HTTP host of the files | the CA from `scripts/tls-gen.sh` |

`scripts/tools.sh` does not pass the host's variables to the container. Pass them through `env`, for example:

```bash
scripts/tools.sh env BF_CONTENT=/data/arbre/brave-frontier-data/game_content/content \
    BF_LANGUAGE_FR=/data/game/layers/language-fr-YYYY-MM-DD/apk \
    bash scripts/patch-apk.sh --accounts --language --shop "Brave+Frontier_2.19.6.0_APKPure.apk" bf.example.org:9960
```

**Package and signature.**
- The patched APK takes a different package name from the original (`sg.gumi.bravefrontdev` by default; 3rd argument for another one, of the same length). It therefore installs next to the original game.
- The signing key is created on the first run in `data/keys/`. **Keep it**: Android installs a new version over the old one only if it carries the same signature. Without it, every player will have to uninstall the game.
- A player's game is on the server, tied to their device. Uninstalling the game only erases its downloaded files. With `--accounts`, the player can also recover their game on another phone, with their username and password.

**Warning.** The APK, even patched, and the game data belong to their rights holders: gumi Inc. and Alim Co., Ltd. This project does not distribute them.
- Publish neither the patched APK nor the data: not in a repository, not in an image, not on a public download page, not in an app store.
- Everyone remains responsible for the use they make of it.

## 9. The proxy: game, web, admin

Three listeners, three rules:

| Listener | What it serves | Exposure |
|---|---|---|
| The game (8080 in the container; `BF_GAME_PORT`) | the API (`/dls`, `action.php`…), the files (`/content`, `/mst`), the in-game pages (`/bf/web/…`), the public site (`/`, `/units`, `/status`…) | public |
| The web admin (9091) | the admin | **never public**: `127.0.0.1` of the host and SSH tunnel (§ 6) |
| Operations (`BF_ADMIN_LISTEN`) | `/metrics`, `/healthz`, the JSON API `/admin/` | disabled by default; never behind the game proxy ([operations.md](operations.md)) |

**Without a proxy**: the patched APK talks HTTP to the published port (9960). This is the simplest, for a local network for example.

**With a proxy on the same machine** (Caddy, nginx, Traefik):
- set `BF_GAME_BIND=127.0.0.1` and a local port (`BF_GAME_PORT=8080`): only the proxy reaches the server;
- **public site and in-game pages over HTTPS**, under a public certificate (Let's Encrypt): `BF_WEB_BASE_URL=https://bf.example.org`. The "Account" page opens in the client's WebView, which trusts the system certificates;
- **the API over HTTPS** (`--tls ca`): the certificate of your CA (`scripts/tls-gen.sh`), TLS 1.2 allowed, the `Host` header preserved. The client accepts only this CA;
- **the files over HTTP**, on the host and port of `BF_RESOURCE_HOST` (the APK's `--files`);
- `BF_WEB_TRUSTED_PROXIES`: the network from which the proxy reaches the server. With a proxy on the host and the port published on `127.0.0.1`, this is the gateway of the stack's Docker network (`docker network inspect brave-frontier_default`). Without this setting, the login attempt limiting counts all connections as a single address. The server warns at startup (log and admin dashboard) when this setting is empty while `BF_WEB_BASE_URL` is in `https`, or while the admin has an `https` `BF_WEB_ADMIN_ORIGIN` or a `BF_WEB_ADMIN_PREFIX`: bfserver never terminates TLS itself, so these settings mean a proxy is in front. It only warns; it still starts and counts addresses the same way.

Caddy example for a domain `bf.example.org`. It has not been tested as is: `docker/tls/Caddyfile` is the tested configuration, on the emulator.

```caddyfile
# Public site and in-game pages: automatic public certificate (443)
bf.example.org {
	reverse_proxy 127.0.0.1:8080
}
# Game API (patched APK --tls ca, host bf.example.org:9443): certificate of your CA
bf.example.org:9443 {
	tls /etc/caddy/bf/server.crt /etc/caddy/bf/server.key {
		protocols tls1.2 tls1.3
	}
	reverse_proxy 127.0.0.1:8080 {
		flush_interval -1
	}
}
# Game files: always over HTTP (--files bf.example.org:9960)
http://bf.example.org:9960 {
	reverse_proxy 127.0.0.1:8080
}
```

Matching values: `BF_PUBLIC_HOST=bf.example.org:9443`, `BF_RESOURCE_HOST=bf.example.org:9960`, `BF_WEB_BASE_URL=https://bf.example.org`.

**The admin under `https://bf.example.org/admin/`**, if you publish it anyway: `BF_WEB_ADMIN_PREFIX=/admin`, `BF_WEB_ADMIN_ORIGIN=https://bf.example.org`, and in the site block a `handle /admin* { reverse_proxy 127.0.0.1:9091 }` (not `handle_path`: the path must arrive as is). A subdomain remains safer; the details and the warning are in [web.md](web.md#on-a-single-domain-behind-a-proxy).

The limits of the TLS mode are described in [tls.md](tls.md): a single CA, the terms of use page black under a private CA, etc.

## 10. Backups

| What | Where | How |
|---|---|---|
| **The database**: players, accounts, admin content, overlay versions | volume `pgdata` | the bfbackup agent (below), or `pg_dump` by hand |
| **The overlay**: what the admin wrote | `balance/` of the bucket | the bfbackup agent, or a copy of the bucket (`rclone copy`) |
| **The game files** | the bucket | your bundle or your sources are enough to reload them (§ 5); the agent can back them up too |
| **The secrets**: `docker/prod/.env`, the signing key `data/keys/`, the CA `data/keys/tls/` | the machine where you patch the APK | offline, encrypted |

**Off-machine backups, set in the admin.** The bfbackup agent (overlay `docker/prod/compose.backup.yaml`) backs up the database, the overlay and, if you want, the game files with restic, encrypted, to an S3 bucket elsewhere, a restic REST server or a mounted disk, and tests a restore every week. You choose all of it on the admin's "Backups" page. Deployment, destinations, the recovery sheet and restoring by hand: [operations.md](operations.md#41-off-machine-backups-the-bfbackup-agent).

```bash
docker compose -f docker/prod/compose.yaml -f docker/prod/compose.backup.yaml up -d --build bfbackup
```

**By hand**, for a one-off copy:

```bash
# Database backup (custom format, compressed), readable by you only (umask 077): it holds
# password digests and two-factor secrets
(umask 077; docker compose -f docker/prod/compose.yaml exec -T postgres pg_dump -U bf -d bf -Fc > bf-$(date +%Y%m%d).dump)
# Restore over the game database, server stopped
docker compose -f docker/prod/compose.yaml stop bfserver
docker compose -f docker/prod/compose.yaml exec -T postgres \
    pg_restore -U bf -d bf --clean --if-exists --no-owner --exit-on-error < bf-YYYYMMDD.dump
docker compose -f docker/prod/compose.yaml start bfserver
```

**Local dumps, with rotation, on the same machine**: the `pgbackup` service of `docker/dev/compose.backup.yaml`, stacked on the production file. They allow a quick rollback, not a recovery after losing the machine. It reads `BF_PG_PASSWORD` from `docker/prod/.env`.

```bash
docker compose -f docker/prod/compose.yaml -f docker/dev/compose.backup.yaml up -d
docker compose -f docker/prod/compose.yaml -f docker/dev/compose.backup.yaml logs pgbackup   # "backup done: …"
```

- One `pg_dump` every 6 hours (`BF_BACKUP_INTERVAL`), in the `pgbackups` volume; the 14 most recent are kept (`BF_BACKUP_KEEP`). These two variables are set in `.env`.
- Keep both `-f` for `up` and `down`. Without the second, `down` leaves `pgbackup` running.
- The rest, including the immediate backup, the copy to the host and the restore into an empty database: [operations.md](operations.md#43-local-dumps-pgbackup).
- A backup contains the two-factor authentication secrets of the admin accounts, in clear text: keep it like the database itself.

## 11. Updates

**The server.**
1. Back up the database (§ 10).
2. Change `BF_VERSION` in `.env`.
3. Run:

   ```bash
   docker compose -f docker/prod/compose.yaml pull bfserver
   docker compose -f docker/prod/compose.yaml up -d bfserver
   ```

The server runs its migrations at startup. To roll back: the old version, and the backup from before the update.

**The game data.** Reload the bucket (§ 5), then restart the server.
- Unchanged files are not sent again, and the admin overlay is kept.
- `BF_PROD_S3_SYNC=1` also removes from the bucket what is no longer in the data.

**The client.** Repatch only:
- if the address changes;
- if a new version of `patch-apk.sh` brings an option you want.

Always sign with the same key (§ 8). The client re-downloads on its own the tables that the server publishes again.

## 12. Common failures

| Symptom | Probable cause | Remedy |
|---|---|---|
| `docker compose`: "BF_VERSION is missing" (or another variable) | `docker/prod/.env` missing or incomplete | § 3 |
| The server stops at startup with a message about a variable | malformed value (unknown language, token too short, invalid address…) | fix the variable the message names |
| "S3 storage: bucket listed … objects=0", or 404s everywhere | empty bucket, wrong `BF_S3_PREFIX`, wrong `BF_S3_BUCKET_LOOKUP` (`path` for RustFS and Garage) | check the bucket; reload (§ 5); restart |
| Uploaded files are not served | the server lists the bucket at startup only | restart the server |
| The client does not connect | APK patched for another address; closed port; `BF_PUBLIC_HOST` different from the APK's host (TLS mode) | repatch, or fix the port and `BF_PUBLIC_HOST` |
| "Error occurred during download" in a loop, or full download stuck | a file the client requests is missing: a CSV returns 404 | the server log names the missing files; complete the data; do not publish a unit without its files ([public-sources.md](public-sources.md#22-what-the-server-does-when-a-file-is-missing)) |
| An image stays empty, even after the file is added | the client keeps the placeholder image received when the file was missing | serve the image under a new name, or clear the game data on the device |
| Terms of use page black (TLS mode) | the WebView does not know your private CA | harmless: "I Agree" works ([tls.md](tls.md)) |
| The APK does not install over the old one | different signing key (`data/keys/` lost) or different package name | recover the key; otherwise uninstall (the save stays on the server) |
| Admin login blocked 15 minutes for everyone | too many failures seen from a single address: port published without a tunnel, or proxy without `BF_WEB_TRUSTED_PROXIES` | SSH tunnel (§ 6), or set `BF_WEB_TRUSTED_PROXIES` (§ 9) |
| Two-factor authentication codes rejected | wrong server time | synchronise the time (NTP) |
| Admin password lost | — | `admin-reset-password` (§ 6) |
| No "Restart" button | `BF_WEB_RESTART` is not `true`, or the account is not owner | set the variable; otherwise `docker compose … restart bfserver` |
| Scheduled gift campaigns do not go out | the scheduler lives with the web admin | keep the admin enabled (it is in `docker/prod/compose.yaml`) |
| `import-content` refuses: "base déjà remplie" | the import installs only on empty content tables | import into a new database (§ 7) |
