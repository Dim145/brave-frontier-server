# Brave Frontier Global: design of the Go server

Target: client **Global 2.19.6.0** (your APK, `libgame.so` arm64 SHA-256 `076c8ed1…`), a **Go** server in a `scratch` Docker image, **PostgreSQL**, a single domain name, S3 as an option.
Status: design only, no code written. Facts verified on 2026-11-04 in your APK and in the existing repositories:
- **C++ servers**: decompfrontier, Seltraeh, joppe2001 and hyrasch/bfanew.
- **Reverse engineering notes**: those of joppe2001 on `libgame.so`.
- **Data**: the cheahjs datamine.

## 0. Decisions, with my counter-proposals

| Topic | Your request | What I recommend | Why |
|---|---|---|---|
| Language | Go | **Yes**, as a **port** of the C++ servers, starting with a minimal loop (~26 requests) | The most complete server (joppe2001) has 188 handlers and ~74,000 lines of C++: porting everything at once would take months. These servers serve as the specification and as the test "oracle". |
| Image | `scratch` | **Yes**: static binary `CGO_ENABLED=0`, ~15 MB | pgx, crypto and S3 exist in pure Go. |
| Database | PostgreSQL | **Yes**: tables for what is large (units, missions, items), JSONB for the rest | joppe2001 has 92 SQLite tables; a mixed model avoids most of them without losing performance. |
| Files through the server | yes if possible | **Yes.** Local volume by default, S3 (Garage/RustFS) as an option behind the same domain | The hosts come from the `/dls` response, so a single domain is enough and the bucket is never exposed. Local is simpler and faster. |
| Original APK | without recompiling | **Impossible**, a minimal binary patch is needed | First call over HTTPS to a hard-coded `gumi.sg` host, with a pinned certificate. |
| Server entry window | wanted | **Feasible, as an optional v2.** In v1, the domain is embedded by the patch tool | It requires rebuilding the APK (apktool), Java and JNI. For a personal server, re-patching takes 10 s. |
| Transport | — | **HTTP by default**; optional HTTPS for the API with your own CA | The client **always** downloads files over plain HTTP (hard-coded), so HTTP must be open anyway. And the protocol's AES encryption uses public keys. |
| License | — | Go server **AGPL-3.0** | It is a derivative work of the ported AGPL code. No constraint for personal use; if other players use your modified server, its code must be available to them. |

**Main contradiction:** if your first goal is to *play again quickly*, joppe2001's C++ server already runs in Docker (on your arm64 Mac too), with an Android patcher compatible with your APK. The Go server is a project of several weeks. I propose using the C++ server right away as the oracle (phase 0), then switching to Go once the minimal loop is ready.

## 1. What the client imposes

### 1.1 Startup (actual sequence)
1. `GET <discovery host>/dls?PARAM=…&TOKEN=…&SECRET=…`, with the header `GCLIENTID: Android_sg.gumi.bravefrontier`. The parameters can be ignored.
   - Response: `{"SREE": base64(AES-128-CBC)}`, key `7410958164354871`, IV `Bfw4encrypedPass`, PKCS#7 padding.
   - The encrypted JSON contains `game`, `gumilive` (ending with `/`), `resource`, `bgimage`, and optionally `force`/`force_msg`.
   - **Constraints**:
     - all values must be JSON strings (a number crashes the client);
     - the JSON is **383 bytes at most**, because a Base64 of more than 512 characters makes the client give up;
     - `force:"1"` blocks the login.
   - On failure, the client stays on the title screen and retries every 30 s.
2. Background image: `GET http://<resource>/content<bgimage>`, over HTTP hard-coded on the Java side.
3. `GET <gumilive>accounts/guest/login/?dn&dp&vid&…` → `{"status":"successful","token":…,"game_user_id":…,"status_no":"0"}`.
4. **Initialize** (`MfZyu1q9`) via `POST /bf/gme/action.php`: the response is **~7.6 MB** and `KeC10fuL` lists the versions of the MST tables in it.
5. `GET http://<resource>/mst/Ver<v>_<clé>[_<n>].dat` for each table whose version differs: 147 files on a fresh install.
6. `accounts/game_user/update/` responds `{"status":"successful"}`; `/bf/gme/maintenanceClient.php` responds with an empty body.
7. Arrival at the home screen:
   - UserInfo `cTZ3W2JG`, FriendGet `2o4axPIC`, BadgeInfo `nJ3A7qFp`, ControlCenterEnter `uYF93Mhc`, UpdateInfoLight `ynB7X5P9`;
   - HomeInfo `NiYWKdzs` (called 3 times, `{}` accepted);
   - ChallengeArenaResetInfo `Zw3WIoWu`, whose `daily_cooling_end` must be in the future, otherwise the client resends the request every second.

**A single domain is enough.** Only the discovery host is hard-coded; `/dls` designates the others. The `api-prod-player…` host is not redirected by `/dls`, but it is only called in rare states of the title screen: the patch redirects it too.

### 1.2 Binary constraints (verified in your `libgame.so`)
- **TLS**:
  - OpenSSL 1.1.0c and libcurl 7.52.1, so TLS 1.2 at most;
  - the system store is not used;
  - `BFCertificateProvider` adds **a single** root (Go Daddy Class 2, PEM slot of 1,445 bytes).
- **Discovery host**:
  - `api-sl.bfww.gumi.sg` occupies a 19-character slot, port included;
  - `SERVICE_PHP_URL()` is its only user (`add x1, x1, #0x11f` at `0x1162ebc`);
  - **changing a single instruction** (`#0x11f` → `#0xe6`) makes it point, on the same page, to the 56-character slot of the files fallback host (`bravefrontier-dlc-130.s3-website…`), which must be redirected anyway;
  - result: a domain of 56 characters at most (the existing patcher is limited to 19).
- **The page of these strings contains no code** (`.rodata` starts at `0x230cc60`). It can be rewritten in memory at startup without conflicting with W^X: this is the basis of v2 (§2.3).
- **Missions**: the **MissionStart** response carries the whole battle configuration: wave groups, monsters and stats, AI, battle skills. None of this data is in the client's MSTs (see §4).

## 2. The APK

### 2.1 Without modification: no
The discovery call goes over HTTPS to `api-sl.bfww.gumi.sg`, with a pinned root. A DNS redirection is not enough, because no `*.gumi.sg` certificate signed by Go Daddy can be obtained. The only other way, a rooted phone with LSPosed or Frida, is more complicated than a patched APK.

### 2.2 v1: `bfpatch` tool (one command, re-runnable)
`bfpatch --apk original.apk --host bf.example.org[:port] [--tls http|ca] --out bf.apk`
1. **Verification**: SHA-256 of `libgame.so`, and original bytes of each slot before writing. Nothing is written if there is a difference.
2. **Hosts**: discovery relocated to the 56-character slot (1 instruction and 1 string). `api-prod-player` is also redirected (28 characters at most).
3. **`--tls http`** (default): `https://` becomes `http://` at the 7 known places (shared literal, `GumiLiveManager::init`, `reinitEndPoints`).
4. **`--tls ca`** (option):
   - keeps HTTPS for the API and replaces the Go Daddy root with **your CA** (PEM of 1,445 bytes at most, so a single CA);
   - the tool generates the CA (20 years) and a long-lived certificate for your domain, to install on the reverse proxy;
   - the files stay over HTTP no matter what.
5. **Manifest**: adds `usesCleartextTraffic="true"` to the binary XML (like bfanew), otherwise the game's web pages (announcements, terms) stay black on Android 9+.
6. **Cleanup**: removes `armeabi-v7a`, then `zipalign` and v1/v2 signing (`apksigner`).
7. **Delivery**: Go for the patches, `apksigner` from the Android build-tools; you will have them anyway for the emulator. A small `bfpatch` container so as to install nothing is also possible.

joppe2001's ~40 comfort patches (stretched screens, fusion on 10 slots, "Reset Account", custom helpers…) are to be taken over one by one later, because they assume a precise behaviour of their server.

### 2.3 v2 (optional): "server address" window
- **Principle**:
  - apktool decodes the APK;
  - a Java activity becomes the launcher: it asks for `host[:port]`, saves it, loads `libgame.so`;
  - a small JNI lib then rewrites in memory the 56-character slot, as well as the global `std::string` that a static constructor copied from it at load time;
  - the activity finally launches the game, and the APK is rebuilt and signed.
- **Advantage**: a single APK for any server.
- **Constraints**:
  - HTTP mode only, or a pinned public root (Let's Encrypt), since there is only one possible root for all servers;
  - rebuilding of the resources to be validated;
  - Java and NDK to maintain.
- **My opinion**: only if you want to distribute the APK to others.

## 3. The Go server

### 3.1 Routes (a single domain)
| Method and path | Role |
|---|---|
| `GET /dls` | discovery (AES-CBC): announces your domain for `game`, `gumilive` and `resource` |
| `GET /accounts/guest/login/`, `/accounts/guest/get/`, `/accounts/game_user/update/` | GumiLive guest accounts |
| `POST /bf/gme/action.php` | **all** game requests, routed by the header ID (`Hhgi79M1`). `/actionSymbol/*.php` is also registered to be safe. |
| `GET /bf/gme/featureCheck.php`, `/bf/gme/action/getServerTime.php`, `/bf/gme/maintenanceClient.php`; `POST /bf/gme/action/Daily_login.php` | ancillary |
| `GET /content/*`, `/mst/*` (and `//content/*`, `//mst/*`) | game files and MST tables |
| `GET /bf/web/*` | web pages (announcements, terms) |
| `GET /healthz`, `/metrics`; `/admin/*` (token) | operations |

Go pitfall: `http.ServeMux` responds `301` on `//content/…`. A root handler that cleans the path without redirecting is needed.

### 3.2 Breakdown
| Package | Role |
|---|---|
| `cmd/bfserver` | subcommands `serve`, `migrate`, `healthcheck` (for Docker), `import-content`, `admin` |
| `internal/crypto` | AES-ECB/PKCS7 with Base64 (game and MST); AES-CBC (`/dls`) |
| `internal/protocol` | envelope and ID → AES key table **generated** from `analysis/global_requests.tsv` (285 entries, cross-checked with joppe2001) |
| `internal/packets` | Go structs with the obfuscated field names as JSON tags (`json:",string"` covers numbers sent as strings). **Generated** from the KDL schemas: 669 definitions in the joppe2001 fork, MPL-2.0. The official generator can only produce C++; a small KDL reader in Go is enough. |
| `internal/gumilive` | `/dls` and guest accounts (device key and token stored hashed) |
| `internal/game/...` | one package per domain: `boot`, `user`, `mission`, `unit`, `item`, `gacha`, `friend`, `present`… |
| `internal/masterdata` | loads at startup the server tables (`system/*.json`, 51 files, ~10 MB, already in client format) and the 147 MST tables |
| `internal/content` | `Store` interface: `local` (`http.ServeContent`, sendfile) or `s3` (streaming) |
| `internal/store` | pgx v5, queries written by hand or via sqlc, embedded SQL migrations (goose with `embed.FS`) |

Dependencies:
- stdlib (`net/http`, `log/slog`, `crypto/aes`);
- `pgx/v5` and `goose`;
- `minio-go` (only if S3);
- `prometheus/client_golang` (optional).

No framework.

### 3.3 Useful optimisations (the rest is superfluous at this scale)
- **Initialize response (~7.6 MB)**: it depends mostly on the master data. It is precomputed once at startup, the player part being merged on the fly, and kept in memory.
- **MST files**: encrypted once and served from memory or disk. **Never reuse a version number**: the client re-downloads as soon as the version *differs*.
- **Game files**:
  - **Index by name** at startup (~76,000 files). The client asks for example for `/content/_dlcbundle/MapVillage/x.png` while the archive stores it under `content/sam/…`; joppe2001 resolves these cases by the file name.
  - **Missing file**: a generated placeholder image, because a 404 can crash a scene. `.DS_Store` and `Thumbs.db` get an empty 200, otherwise the "Full Download" gets stuck at 10 %.
  - **Headers**: long `Cache-Control` and `no-transform` (avoids recompression by carriers over HTTP). No need for Range: the client does not send any.
- **Volume**: ~2,000 files for the tutorial. A full download is ~3 GB and 76,000 files, in 20 to 40 min: that is the client's pace (~1 file/s), not the server's.
- **S3**: the server relays in streaming, lists the bucket at startup for the index and can keep a small disk cache if Garage adds too much latency per file.

### 3.4 PostgreSQL
| Table | Content |
|---|---|
| `accounts` | id, `gumi_user_id`, hashes of the device key and of the token, dates |
| `players` | user_id, account_id, name, rank/exp, gems, zel, karma, energy and refill timestamp, orbs, `state` JSONB (tutorial, daily login, counters, achievements…), `version`, dates |
| `player_units` | id of the owned unit, user_id, unit_id, level, exp, favourite, `data` JSONB (spheres, skills, Elgifs…: ~60 fields on the game side) |
| `player_items` | (user_id, item_id) → quantity, with a type (consumable, material, sphere) |
| `player_missions` | (user_id, mission_id) → state, number of wins, first-clear rewards; up to 3,433 rows per player |
| `player_decks` | squads (`data` JSONB) |
| `friends`, `presents`, `transfer_codes`, `admin_audit` | social, Presents box, account transfer, traceability |

- **One game request = one transaction**: `SELECT … FOR UPDATE` on `players`, then writing only the rows touched. For example, a fusion modifies 1 unit and deletes 5; it does not rewrite the whole inventory.
- **Volume**: a few tens of kB for a new account, a few MB at most at end game.

## 4. Mission data: the real limiting factor
The MissionStart response must provide waves, monsters, stats, AI and skills. What exists:

| Source | Missions | Quality |
|---|---|---|
| cheahjs captures (`missions_parsed`, 2014) | 607 files, 199 distinct missions | faithful, but old |
| **joppe2001 data repository** (`archive/mission.json`) | **3,386 of 3,433** | ~**192 faithful** (captures). The rest is reconstructed: wiki for the bosses, stats extrapolated from the energy cost. ~700 still contain enemies with generic stats. |
| bfanew | 729 | 204 captures, the rest synthesised |
| Seltraeh | 1,379 | mostly generic stats |

- **Strategy**:
  1. Reuse the joppe2001 dataset (the most complete), with its `ai.json` (470 AIs) and its variants.
  2. Load it as is in client format.
  3. Add an "unknown mission" mode, which serves a generic battle consistent with the level of the area.
- **Realistic expectation**: story and content playable, but many battles will not be those of the time. This is true for all existing servers, whatever the language.
- **License**: this repository has no license and contains data from gumi and from the wiki (CC BY-SA). Personal use only; it is not redistributed.

## 5. Docker and deployment
- **Build**:
  - stage 1, current stable `golang` image: `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w"`;
  - stage 2 `FROM scratch`: binary, `ca-certificates.crt` (for S3 over TLS), minimal `/etc/passwd`, `USER 65532`.
- **Execution**:
  - `HEALTHCHECK ["/bfserver","healthcheck"]`, since there is no shell; without an argument, it queries `/healthz` on the `BF_LISTEN` listener (empty host, `0.0.0.0` or `::`: `127.0.0.1`);
  - migrations at startup and clean shutdown on SIGTERM;
  - image of ~15 MB.
- **Configuration** through environment variables:
  - `BF_PUBLIC_HOST` (announced in `/dls`), `BF_LISTEN`;
  - `DATABASE_URL`;
  - `BF_CONTENT_BACKEND=local|s3`, `BF_CONTENT_DIR`, `BF_DATA_DIR` (server tables and missions);
  - `S3_ENDPOINT`, `S3_BUCKET`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`;
  - `BF_ADMIN_TOKEN`.
- **No game data in the image**: volumes `/data/content` (~3.2 GB) and `/data/game` (tables and missions), or S3 bucket.
- **Example**: `compose.yaml` with `bfserver` and `postgres:18` (plus `garage` as an option).
- **Reverse proxy**, points to set for this domain:
  - **no** forced HTTP → HTTPS redirection (the files are over HTTP);
  - response bodies up to ~25 MB (Initialize, large MST tables) and generous timeouts;
  - WAF rules to relax if they block Base64 JSON bodies;
  - TLS 1.2 allowed in `ca` mode.

## 6. Implementation plan

### Phase 0: oracle and data (1 to 2 evenings)
1. Download the archive.org dump (2.85 GB) and `21900.zip` (decoded MSTs).
2. Clone joppe2001's data repository.
3. Run joppe2001's C++ server in Docker on your Mac, patch the APK with their script (http mode), and play in the Android Studio emulator (arm64) behind a proxy that records the traffic.
4. Decrypt that traffic: this gives a **request/response corpus**, which serves as the specification and as non-regression tests for the port.

### Phase 1: up to the home screen (1 to 2 weeks of evenings)
- `crypto`, envelope, key table, decrypted log in debug mode.
- `/dls`, GumiLive, Initialize (server tables and MST versions), serving of MSTs and files (index, replacement images).
- Home screen requests (§1.1, step 7), PostgreSQL and migrations, `scratch` image, `compose.yaml`.
- `bfpatch` v1.
- **Success criterion**: tutorial finished and home screen shown on a real phone.

### Phase 2: minimal loop (2 to 4 weeks)
18 more requests, i.e. ~26 with the home screen ones:
- **Tutorial**: CreateUser `uV6yH5MX`, NgwordCheck `TA4MnZX8`, TutorialUpdate `T1nCVvx4`, TutorialSkip `d36DaiJl`, PresentList `nhjvB52R`, PresentReceipt `bV5xa0ZW`.
- **Quests**: DeckEdit `m2Ve9PkJ`, MissionStart `jE6Sp0q4`, MissionEnd `9TvyNR5H`, MissionContinue `p8B2i9rJ`, UpdatePermitPlaceInfo `1MJT6L3W`, DungeonEventUpdate `BjAt1D6b`, ShopUse `xe8tiSf4`.
- **Summon**: GachaAction `F7JvPk5H`.
- **Units**: UnitMix `Mw08CIg2`, UnitEvo `0gUSE84e`, UnitSell `Ri3uTq9b`.
- **Events**: UpdateEventInfo `rCB7ZI8x`.

Differential tests against the oracle validate each request.

### Phase 3: extend (ongoing)
Port gradually from joppe2001 (188 handlers in all): Arena and Colosseum, Frontier Gate/Hunter, Vortex and Trials, Grand Quests, achievements, friends and helpers, spheres and crafting. Guilds and raids (92 handlers at joppe2001) come last.

### Phase 4: production
- `--tls ca` mode and certificate for your proxy.
- S3 if you want it.
- Metrics and Grafana dashboard.
- Scheduled `pg_dump`.
- Admin endpoints: gems, units, banners.

### Phase 5: optional
- Server entry window (§2.3).
- Client comfort patches.

## 7. What I advise against
- **Rewriting the whole server before playing.** Aim for the minimal loop, then iterate.
- **Redirecting downloads to S3** (302). You lose the single domain for no gain at your scale.
- **Putting the game data in the image or in a public repository**: gumi copyright, and data repositories without a license.
- **Seeking full battle fidelity**: it only exists for ~200 missions now.
