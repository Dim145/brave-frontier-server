# Production data: the game files bundle

The production server starts on an **empty PostgreSQL** database and reads the game files from an **S3 bucket**. These files are those of a server already in service: the CDN dump, the content layers, the tables, the archives and the balance overlay ([public-sources.md](public-sources.md)). They are delivered **flat**, as a single tree, in a **private** zip bundle: never in git, never in a Docker image, never published.

No player or user data goes into it: no database, no logs, no `forge-clears.jsonl`, no test account. The whole game is usable from the first startup, without any import.

Parts:

- `scripts/prod-data.sh` (and `scripts/prod_data.py`, run in the tools container): rebuilds the tree and the bundle from the roots of a running server (`BF_PROD_SOURCE`, the container whose configuration it reads; details at the top of the script);
- `scripts/prod-data-s3.sh`: loads the bundle (or the tree) into a bucket, under a prefix;
- `docker/prod/compose.yaml`, `docker/prod/.env.example`: the production example (PostgreSQL, S3, server); `docker/prod/compose.test.yaml`: the same with the server built from the sources.

Installation tutorial: [installation.md](installation.md). Database: [postgresql.md](postgresql.md). Bucket and variables: [s3.md](s3.md).

## 1. Contents of the bundle

`data/prod/<YYYYMMDD>/` (outside git):

| File | Contents |
|---|---|
| `brave-frontier-data/` | the tree, below |
| `MANIFEST.tsv` | one line per file of the tree: path, size, SHA-256 (header `path size sha256`) |
| `BUILD.txt` | sources read, merge, special cases, checks |
| `brave-frontier-data-<YYYYMMDD>.zip` | the tree, `MANIFEST.tsv` and `BUILD.txt` |
| `brave-frontier-data-<YYYYMMDD>.zip.sha256` | the checksum of the zip (`sha256sum -c`) |

A bundle built before 2026-12-06 holds `MANIFESTE.tsv` (header `chemin taille sha256`, same columns) and `CONSTRUCTION.txt` instead: `scripts/prod-data-s3.sh` checks either; nothing is renamed in an existing bundle or directory.

The tree follows the server's paths under `BF_BASE_DIR` (`/data` on disk, the bucket root or `BF_S3_PREFIX` on S3):

| Directory | Source in the running server | Server variable |
|---|---|---|
| `game_content/` (`content/`, `mst/`) | the roots of `BF_ASSETS_DIRS` merged (the first one that has a file wins): the content layers, then the CDN dump | `BF_ASSETS_DIRS` (default on s3: `game_content`) |
| `mst/` | `data/game/mst-json` (decoded MST tables) | `BF_MST_ROOT` (`mst`) |
| `archive/` | `data/sources/bf-private-server-data/archive` | `BF_ARCHIVE_ROOT` (`archive`) |
| `system/` | `upstream/bf-private-server/server/deploy/system` | `BF_SYSTEM_ROOT` (`system`) |
| `balance/` | the overlay volume, copied read-only through a tar stream: units (`client_units.json`), French texts (`client_texts.json`), gates (`mst/gacha*`, `archive/gacha.json`), Bazaar (`archive/event_exchange.json`), raids (`raids.json`), AI (`archive/ai.json`), battles (`missions/`) | `BF_BALANCE_ROOT=./balance` |
| `extras/power.json` | the units' power rating, if the source server has one | `BF_WEB_POWER_FILE=extras/power.json` |

**The overlay stays an overlay**: the admin modifies it, keeps its versions in the database (`admin_overlay_versions`, 50 per file) and reverts to them ([web/overlay.md](web/overlay.md)). On a new database, each file of the bundle becomes its first version ("outside the admin") as soon as the overlay list is opened.

## 2. Load the bucket

```bash
install -m 600 docker/prod/.env.example docker/prod/.env   # readable by you only; then change each example value
docker compose -f docker/prod/compose.yaml up -d postgres rustfs s3-bucket
(set -a; . docker/prod/.env; set +a; scripts/prod-data-s3.sh brave-frontier-data-<YYYYMMDD>.zip)
docker compose -f docker/prod/compose.yaml up -d bfserver
```

`scripts/prod-data-s3.sh` (rclone 1.75.2 in a container):

- takes the **zip** (opened in a temporary Docker volume, `bf-prod-data-bundle`, removed at the end; each file checked against `MANIFEST.tsv`, or `MANIFESTE.tsv` in a bundle built before 2026-12-06, and no extra file) or an already opened **tree**;
- reads the server variables: `BF_S3_ENDPOINT`, `BF_S3_BUCKET`, `BF_S3_PREFIX`, `BF_S3_ACCESS_KEY`, `BF_S3_SECRET_KEY`, `BF_S3_REGION`, `BF_S3_SECURE`, `BF_S3_BUCKET_LOOKUP`; `BF_S3_NETWORK`: the Docker network from which to reach an unpublished S3 (the stack's, `<project>_default`);
- creates the bucket if it is missing (if the key allows it), then uploads `game_content`, `mst`, `archive`, `system`, `extras` under `<BF_S3_PREFIX>/` (`rclone copy --checksum`: an unchanged file is not sent again; `BF_PROD_S3_SYNC=1`: `rclone sync`, which also removes what is no longer in the bundle);
- **the overlay** (`balance/`): uploaded only if the bucket has nothing under it yet (`BF_PROD_OVERLAY=if-absent`, default): a data update never overwrites what the admin wrote there. `replace`: the bundle's overlay, exactly (`rclone sync`); `never`;
- then checks each file in the bucket (MD5 against ETag) and reminds the server variables.

The rest of the bucket is not touched (`forge-clears.jsonl`, dumps). The server lists the bucket at startup: restart it after an upload (the overlay, for its part, is reloaded every 2 s).

Server variables for this bucket:

| Variable | Value |
|---|---|
| `BF_STORAGE` | `s3` |
| `BF_S3_ENDPOINT`, `BF_S3_BUCKET`, `BF_S3_PREFIX`, `BF_S3_ACCESS_KEY`, `BF_S3_SECRET_KEY`, `BF_S3_REGION`, `BF_S3_BUCKET_LOOKUP` | those of the bucket |
| `BF_BALANCE_ROOT` | `./balance` |
| `BF_WEB_POWER_FILE` | `extras/power.json` |
| `BF_ASSETS_DIRS`, `BF_MST_ROOT`, `BF_ARCHIVE_ROOT`, `BF_SYSTEM_ROOT` | their defaults on s3: `game_content`, `mst`, `archive`, `system` |

## 3. The production example

`docker/prod/compose.yaml`, values in `docker/prod/.env` (copy of `.env.example`, ignored by git):

| Service | Role |
|---|---|
| `postgres` | `postgres:18.6-alpine`, `bf` database in the C locale, `pgdata` volume; empty at first startup, the server creates its tables |
| `rustfs`, `s3-bucket` | `s3-local` profile: the example's S3 (RustFS 1.0.4, one node, `s3data` volume, never published) and the creation of the bucket. For a provider: `COMPOSE_PROFILES=` empty and its `BF_S3_*` variables |
| `bfserver` | `ghcr.io/dim145/brave-frontier-server:${BF_VERSION}`, without any volume: PostgreSQL, S3, overlay `./balance`, `power.json`; the game on `${BF_GAME_BIND}:${BF_GAME_PORT}` (9960), the admin on `127.0.0.1:${BF_WEB_ADMIN_PORT}` (9091) only; the admin's "Restart" allowed |

The rest keeps the server defaults: "Secure your account?" reminder, fixed locks, languages `es,pt,th,id,vi,fr`, shop, in-game pages, public site.

Test with the server built from the sources: `-f docker/prod/compose.test.yaml` in addition (image `bfserver:${BF_TAG:-prod-test}`, `up -d --build`).

## 4. The first admin account

On an empty database, the server creates the `admin` account (owner) at its first startup. Screen by screen:

1. **The initial password.**
   - With `BF_WEB_ADMIN_PASSWORD` (12 to 128 characters, not among the common passwords): it is that one. The variable is ignored as soon as an account exists.
   - Otherwise, the server draws one (20 characters) and writes it **only once** in its log, at WARN level:

     ```bash
     docker compose -f docker/prod/compose.yaml logs bfserver | grep "initial admin account"
     # level=WARN msg="initial admin account: admin / <password>; to change at the first sign-in (BF_WEB_ADMIN_PASSWORD to choose it)"
     ```

     The audit log keeps a trace of it, without the password: `initial admin account created (owner, forced password change)`.
2. **Reach the admin.** It listens only on the host's loopback (`127.0.0.1:${BF_WEB_ADMIN_PORT}`, 9091). From another machine, through a tunnel: `ssh -L 9091:127.0.0.1:9091 <server>`, then `http://127.0.0.1:9091/` in the browser. `/` redirects to `/login`.
3. **Sign in** ("Sign in" page): id `admin`, the password from step 1, "Sign in".
4. **Forced change** ("Choose your password" page, `/password`): no page is served before. New password (at least 12 characters, no composition rule, different from the id, not among the common passwords), twice, then "Save password". The dashboard opens (`/?ok=password`, "Password changed").
5. **Then**: the account's two-factor authentication (strongly advised, required of everyone with `BF_WEB_ADMIN_REQUIRE_TOTP=true` as soon as the admin is reachable from the Internet), then the other accounts ([web.md](web.md)). Lost password: `docker compose -f docker/prod/compose.yaml exec bfserver /bfserver admin-reset-password admin` ([operations.md](operations.md)).

The overlay appears in the **Overlay** section: 18 files present, 0 pending, 0 rejected, 18 "outside the admin": these are the files of the bundle, which the new database does not know yet. Each one becomes its first version as soon as the list is opened; the following changes stack on it.
