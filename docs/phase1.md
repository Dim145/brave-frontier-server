# Phase 1: Go server, faithful port of the C++ server

Goal: the phone plays against **our** Go server. This server is a **faithful port** of the reference C++ server (joppe2001), the "oracle" of phase 0: for the same request and the same state, it returns the same response, with the same rules and the same SQLite schema. It runs in a `scratch` image. Plan, decisions and outcome of the port: [faithful-port.md](faithful-port.md). The overall design ([DESIGN-go-server.md](DESIGN-go-server.md)) predates the port. Since then:
- the database is SQLite by default, like the C++ server, or optionally PostgreSQL ([postgresql.md](postgresql.md));
- the game files come from disk or from an S3 bucket ([s3.md](s3.md));
- all configuration goes through environment variables.

## Status (2026-11-08)
| Component | Status |
|---|---|
| Encryption (AES-ECB per request, AES-CBC for `/dls`), envelope, request table | ✅ |
| HTTP routes of the C++ server (drogon): `/dls`, GumiLive guest accounts, transfer, `/content` and `/mst` files, terms of use | ✅ identical to the oracle; intended deviations in [internal/server/README.md](../internal/server/README.md) |
| Game requests: 188 handlers (221 ids) | ✅ all ported, no stubs |
| SQLite database: 124 migrations, the oracle's schema (93 tables, 108 indexes) | ✅ |
| Startup: cache, archives, forge, loaders | ✅ logs identical to the oracle's |
| Regression against the oracle (`bfdiff`, 21 scenarios) | ✅ 999/999 identical steps; all 188 handlers played, each at least once successfully |
| Real client on the Android emulator (new account) | ✅ tutorial, home screen, Presents box, summon, first quest (MissionStart, MissionEnd), restart and daily wheel: 65 game requests, none in error |
| `bfserver:dev` image (`scratch`, non-root, HEALTHCHECK) | ✅ 28.5 MB |
| PostgreSQL as an option (`BF_DB_DRIVER=postgres`), the C++ server's SQL translated at runtime | ✅ 999/999 against the oracle ([postgresql.md](postgresql.md)) |
| Game files on S3 (`BF_STORAGE=s3`); with PostgreSQL, a container with no volume at all | ✅ 999/999 against the oracle ([s3.md](s3.md)) |
| Configuration through environment variables only (no more config.json, `features.json` or `notice_info.json`) | ✅ defaults identical to the C++ server |

## Architecture
The client talks to the `capture` proxy (port 9960), which relays to `bfserver` (port 8080). `internal/server` reproduces the drogon routes. A game request (`action.php`) is decrypted, then dispatched by `internal/gme/handlers` to the handler of its domain. That handler relies on the core (`internal/gme`), on the domain's modules (`internal/gme/<domain>`) and on the database (`internal/db`).

| Package | Role | C++ origin |
|---|---|---|
| `cmd/bfserver` | startup in the C++ server's order, configuration from the environment (`settings.go`) | `standalone_frontend/main.cpp`, `GimuServer.cpp` |
| `internal/server` | HTTP routes, sessions, gzip, `/dls`, accounts, transfer | `controller/`, drogon |
| `internal/crypto`, `internal/protocol`, `internal/content` | encryption, envelope and keys, files | (phase 1, kept) |
| `internal/config` | `ServerConfig`, jsoncpp-style JSON reader, `system/` settings from the environment (`system.go`) | `drogon/ServerConfig.hpp` |
| `internal/packets` | packets generated from the KDL files (`cmd/genpackets`) | `packets/` (glaze) |
| `internal/db` | SQLite (`modernc.org/sqlite`, pure Go) or PostgreSQL (pgx, translated SQLite SQL), migrations, drogon-style API | `db/` |
| `internal/storage` | game files on disk or in S3 (minio-go) | — |
| `internal/cache` | `ServerCache`: MST tables, system files | `drogon/ServerCache*` |
| `internal/archive`, `internal/forge` | archives (units, missions, AI), balance settings | `archive/`, `forge/` |
| `internal/gme` | core of `gme/common` | `gme/common` |
| `internal/gme/<domain>` | modules per domain: `boot`, `mission`, `inventory`, `summon`, `events`, `challenge`, `social`, `raid` | `gme/common` |
| `internal/gme/handlers` and its 10 sub-packages | request table, dispatch, handlers | `gme/handlers` |
| `internal/util` | libstdc++ randomness and sorts, conversions | `utils/` |
| `cmd/bfdiff` | oracle / Go comparison | — |

The packages from before the port (`internal/game`, `internal/store`, `internal/gumilive`: PostgreSQL, JSONB state, replay of captured responses) were removed on 2026-11-08, along with the `pgx` dependency. They remain in the git history, up to commit `23dd378`.

## Running
```bash
docker compose -f docker/phase0/compose.yaml stop capture apk   # frees 9960 and 8099 (the oracle can keep running)
docker compose -f docker/dev/compose.yaml up -d --build
docker compose -f docker/dev/compose.yaml logs -f bfserver
```
- `bf-dev` stack: `bfserver` (image `bfserver:dev`) and `capture` (mitmproxy on port 9960, decrypted exchanges in `data/corpus-go/`).
- Game data mounted read-only, as for the oracle: `data/game/assets` (document root), `data/game/mst-json`, the archive of `data/sources/bf-private-server-data` and `upstream/…/deploy/system`.
- Database: SQLite in the `bf-dev_bfdb` volume (`/data/db/gme.sqlite`). `docker compose -f docker/dev/compose.yaml down -v` erases it, accounts included.
- The phone keeps the same APK: the proxy on port 9960 relays to `bfserver` instead of the oracle. To go back to the oracle, reverse the first two commands.
- **Variants**, through compose overlay files:
  - PostgreSQL: `-f docker/dev/compose.postgres.yaml`, see [postgresql.md](postgresql.md);
  - S3 (RustFS): `-f docker/dev/compose.s3.yaml`, then `scripts/s3-sync.sh` to upload the data, see [s3.md](s3.md);
  - both, with no volume at all on `bfserver`: `-f docker/dev/compose.yaml -f docker/dev/compose.postgres.yaml -f docker/dev/compose.s3.yaml -f docker/dev/compose.s3-postgres.yaml` (the latter last);
  - monitoring (Prometheus, Grafana) and `pg_dump` backups: `compose.monitoring.yaml` and `compose.backup.yaml`, see [operations.md](operations.md);
  - API over HTTPS with its own CA (APK patched with `--tls ca`, Caddy proxy): `compose.tls.yaml`, see [tls.md](tls.md).

The phone's APK contains the Mac's IP. If it changes (DHCP lease), there are two solutions:
- reserve the Mac's IP in the router (recommended);
- re-patch the APK to the new IP with `scripts/patch-apk.sh` and reinstall it.

**Editing a save** (gems, energy… to go faster): with the server stopped, `sqlite3` in a container, then give the directory back to the image's user.
```bash
docker compose -f docker/dev/compose.yaml stop bfserver
docker run --rm -v bf-dev_bfdb:/data/db alpine:3.23 sh -c "apk add -q sqlite && \
  sqlite3 /data/db/gme.sqlite \"UPDATE user_info SET gems = 50 WHERE username = 'Ada';\" && chown -R 65532:65532 /data/db"
docker compose -f docker/dev/compose.yaml start bfserver
```
The client reads the new value at its next login. With PostgreSQL, the same query goes through `psql` in the `postgres` container (see [postgresql.md](postgresql.md)).

**Replaying the tutorial**: it takes a new account. The account is tied to the device id (`android_id` first): erasing the game data (`scripts/emu.sh reset`) is not enough. `docker compose -f docker/dev/compose.yaml down -v` resets the whole database, and the device receives a new account at its next login.

## Developing (Go in a container)
- `scripts/go.sh build ./...`, `scripts/go.sh vet ./...`, `scripts/go.sh test ./...`. Tests that need `data/` or `upstream/` (corpus, the oracle's database and config) are skipped without them.
- gofmt: `docker run --rm -v "$PWD:/src" -w /src golang:1.27.5-alpine gofmt -l cmd internal`.
- Generated code: `scripts/go.sh generate ./internal/protocol` (key table), `scripts/go.sh run ./cmd/genpackets` (packets, see [internal/packets/README.md](../internal/packets/README.md)).
- Redeploying: `docker compose -f docker/dev/compose.yaml up -d --build bfserver`.

**Comparing with the oracle** ([cmd/bfdiff/README.md](../cmd/bfdiff/README.md)): bfdiff plays a scenario against the oracle (`docker/phase0`, `http://oracle:9960`) and against a Go server, then compares the decrypted and normalised responses.
```bash
BF_TAG=integ docker compose -p bf-integ -f docker/dev/compose.yaml up -d --build bfserver
BFDIFF_NET_B=bf-integ_default scripts/bfdiff.sh run -a http://oracle:9960 -b http://bfserver:8080 \
    cmd/bfdiff/scenarios/new-account.json
data/diff/integ/regression.sh      # full regression, scenario by scenario (outside git)
python3 data/diff/integ/bilan.py   # identical / total per scenario
docker compose -p bf-integ -f docker/dev/compose.yaml down -v
```
The batches' scenarios are played with their rules (`cmd/bfdiff/scenarios/*.rules.json`) and their preparation: accounts created on the oracle, the oracle's database copied into the Go server's volume (`data/diff/<batch>/prepare.sh`, `bf-integ` copies in `data/diff/integ/`).

## Testing on the Android emulator
The test runs without the phone: one installs the APK, launches the game, reads the screen, taps it and reads the logs.

The screen is read as text rather than as pictures:
- **OCR**: the game draws everything in OpenGL (cocos2d-x), so Android's view tree (uiautomator) holds a single SurfaceView and no text. `scripts/emu.sh read` takes a screenshot and reads its texts with macOS's Vision framework (`scripts/emu/ocr.swift`, built on first use into `data/emu/bin/`): one `X,Y  text` line per text, X,Y being its centre in screen pixels. `tap-text` and `wait-text` navigate by text on top of it.
- **Server log**: `scripts/emu.sh requests` lists the game requests the server answered (the `timing:` line of each), with its warnings and errors.
- **Pictures** only to judge a rendering: `shot` reduces the screenshot to a third (~400 tokens), `zoom` cuts out one region at full resolution.

- **The emulator runs on the host**, the only exception to the "everything in Docker" rule: Docker Desktop has neither KVM nor binder, so Android does not boot there. It reuses the Android SDK already present (`~/Library/Android/sdk`, or `ANDROID_HOME`).
- **AVD `bf-test`**:
  - Android 16 (API 36), Google APIs **arm64** image, like the game's libraries (no ARM translation);
  - 4 GB of RAM, 8 GB of storage;
  - SwiftShader software rendering, 1080x2400 screen.
- **APK specific to the emulator**, patched to `10.0.2.2:9960`: that is the Mac as seen from the emulator, an address that does not change when the Mac's IP changes.
  - The server announces in `/dls` the address each client used (`BF_PUBLIC_HOST` empty): the phone and the emulator share the same server.
  - Build: `scripts/tools.sh bash scripts/patch-apk.sh "Brave+Frontier_2.19.6.0_APKPure.apk" 10.0.2.2:9960`. `scripts/emu.sh install` picks it by default.
  - With player accounts ("Account" button in the menu, login by username from the title screen's support button, web pages over HTTP): option `--accounts`, then `scripts/emu.sh install data/out/bf-accounts-10-0-2-2-9960.apk`. See [accounts-client.md](accounts-client.md).

```bash
scripts/emu.sh create            # once only: creates the AVD
scripts/emu.sh start             # cold boot (~20 s, ~45 s the 1st time), without a window; --window to see it
scripts/emu.sh install           # most recent APK from data/out, permissions granted up front
scripts/emu.sh launch
scripts/emu.sh read              # texts on screen with their centres: "540,1704  QUEST"
scripts/emu.sh tap-text QUEST    # taps the centre of the text read
scripts/emu.sh wait-text "Select a Quest" 90   # waits until the text shows (--gone: until it disappears)
scripts/emu.sh requests 5m       # game requests answered by the server (BF_STACK=bf-<lot>, default bf-dev)
scripts/emu.sh state             # game running? window in focus (ANR, system dialog)
scripts/emu.sh logs              # log of the game process since the previous call; crashes if it stopped
scripts/emu.sh shot home         # screenshot reduced to 1/3 in data/emu/screens/home.png
scripts/emu.sh zoom 0 690 1080 780 header   # one region at full resolution
scripts/emu.sh tap 540 1800      # screen coordinates in pixels (1080x2400)
scripts/emu.sh stop
```

Several sessions test at the same time, each on its own AVD, serial and stack: `BF_EMU_AVD=bf-<lot> BF_EMU_SERIAL=emulator-55NN BF_STACK=bf-<lot> scripts/emu.sh …`. Temporary files go to `data/emu/tmp/<serial>/`.

**First launch** (new account), with the tap coordinates:
1. Fresh install only:
   - terms of use: tick the box (154, 1638), then "I Agree" (540, 1890);
   - data download: 1,606 files, then the "Background DLC" question ("No": 749, 1538), then 589 files.
2. Title screen: tap the screen (540, 1200). Then come the guest login and `Initialize`, at chapter 0. A device unknown to the database receives a new account, even if the title screen still shows the ID from an old server.
3. Tutorial:
   - Lucius's dialogue: tap the screen (540, 1200);
   - name: field (540, 1536), `scripts/emu.sh text "Nom"`, `scripts/emu.sh key ENTER`, then "OK" (766, 1782);
   - element: arrows (970, 1270), then "OK" (540, 1606), then "Begin" (540, 1806);
   - `CreateUser`, `GetUserInfo`, `UpdateInfoLight`, `DeckEdit` and `MissionStart` (mission 1) follow;
   - "Skip" (160, 2170), then "Yes" (326, 1332);
   - Karl's dialogue: tap the text (540, 1300), not "»";
   - `TutorialUpdate` (chapter 12, finished), then "Tutorial Complete": "OK" (540, 1414);
   - "Facebook Connect": "Cancel" (540, 1640).
4. Home screen: daily tasks ("Close": 337, 1662). The daily wheel shows at the next login: "Daily Free Spin" (540, 1672).
5. Presents box: book icon at the right of the row (982, 1236), then "Present Box" (196, 1290), then "Receive All" (888, 734). A new account finds 5 presents there: Cure x3, 10,000 zel and 5 gems (end of the tutorial), 200 event tokens and 1 gem (login, day 1).
6. Summon: "Summon" tab (806, 2150), "Shiny Summon" banner (540, 1104), "Summon" (540, 1452), confirm (540, 1676), then tap the gate (540, 1260).
7. First quest: swipe the home screen carousel (`scripts/emu.sh swipe 900 1740 250 1740 400`), "QUEST" (540, 1704), "Grand Gaia" (540, 846), "Adventurer's Prairie" (852, 1898), "Start of Adventure" (540, 930), "Yes" without a helper (326, 1360), "Begin Quest" (540, 1928), then "AUTO" (856, 1132). The first battle first downloads 1,764 files; `MissionEnd` arrives about 3 minutes later.

On later launches, the title screen shows the account ID: one tap is enough, and the game goes straight to the home screen.

`scripts/emu.sh reset` erases the game data on the emulator: it downloads its files again at the next launch, and finds the same account again (tied to the device).

To delete the AVD: `~/Library/Android/sdk/cmdline-tools/latest/bin/avdmanager delete avd -n bf-test`.

## Configuration (environment variables)
The server reads no configuration file: everything goes through environment variables. `cmd/bfserver/settings.go` builds from them the `server` section of the C++ server's config.json. The `system/` settings (`features.json`, `notice_info.json`) became `BF_FEATURES`, `BF_NOTICE_ID` and `BF_NOTICE_URL`, with the values of those files as defaults. `brave_slots.json` remains game data.

**Full list**, with the defaults: [s3.md, section "Environment variables"](s3.md#environment-variables), and the header of `cmd/bfserver/settings.go`. The main ones:

| Variable | Role | Default |
|---|---|---|
| `BF_LISTEN` | listen address | `:8080` |
| `BF_DB_DRIVER`, `BF_DB_PATH`, `DATABASE_URL` | `sqlite` database (file) or `postgres` (connection URL) | `sqlite`, `/data/db/gme.sqlite` |
| `BF_STORAGE`, `BF_S3_*` | game files on disk (`local`) or in a bucket (`s3`) | `local` |
| `BF_ASSETS_DIRS`, `BF_MST_ROOT`, `BF_SYSTEM_ROOT`, `BF_ARCHIVE_ROOT`, `BF_BALANCE_ROOT` | data roots (with s3: bucket prefixes) | `/data/game_content`, `/data/mst`, `/data/system`, `/data/archive`, empty |
| `BF_CLIENT_MST_KEYS` | AES keys of the client tables read by `server/client_units.json` (X9), `F_UNIT_MST=<key>,…` ([s3.md](s3.md)) | empty: those of client 2.19.6.0 |
| `BF_PUBLIC_HOST`, `BF_RESOURCE_HOST` | host announced by `/dls`; empty: the host requested by each client | empty |
| `BF_FEATURES`, `BF_NOTICE_ID`, `BF_NOTICE_URL` | `featureCheck.php` flags, `Initialize` announcement | values of the C++ server |
| `BF_SESSION_TIMEOUT`, `BF_LOG_LEVEL`, `BF_LOG_FORMAT` | sessions, logs | `1200`, `info`, `text` |

Migrations always run at startup; `bfserver migrate` runs them alone. Removed: `BF_CONFIG` (drogon-style config.json), and the variables of the old phase 1 (`BF_DATA_DIR`, `BF_AUTO_MIGRATE`, `BF_DEBUG_PAYLOAD`).
