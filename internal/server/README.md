# internal/server

The HTTP controllers of the C++ server (`gimuserver/controller`), the `GimuServer` plugin (startup) and what drogon 1.9.12 does around them, reread in its sources and compared with the oracle request by request.

| File | C++ origin |
|---|---|
| `server.go`, `drogon.go`, `session_manager.go`, `mime.go` | routing, responses, sessions, gzip, file types of drogon |
| `gme_controller.go` | `GmeController` (action.php; `Handle` is in `internal/gme/handlers`) |
| `account_controller.go` | `AccountController` (GumiLive guest login) |
| `dls_controller.go` | `DlsController`, /dls block of `ServerCache::Setup`, `BfCrypt::BuildSREE` |
| `bf_web_controller.go` | `BfWebController`, `WebTerms.hpp` |
| `offline_mod_controller.go` | `OfflineModController` |
| `gimu_server.go` | `GimuServer::initAndStart` and the startup order of `main.cpp` |
| `account/` | `utils/AccountSecurity.hpp` (leaf package), and the queue of the shared KDF (`OffLoop`) |
| `account_page.go` | Go extension: the Account page of player accounts ([docs/accounts.md](../../docs/accounts.md)) |

## Startup

`cmd/bfserver`: configuration (environment variables, `cmd/bfserver/settings.go`) → `InitAndStart` (`extra_log` dumps, then `PluginSteps`) → `db.Open` (PRAGMA) and `Migrate` → `BeginningAdviceSteps` → listen. Each step has the C++ name (`"gme::loadDailySpinArchive"`…); the batch that ports it adds a line to the table in `cmd/bfserver/main.go`. A missing step is reported at startup ("étapes de démarrage pas encore portées").

## Reproduced from drogon

- Exact case-insensitive routes, trailing `/` significant (`/accounts/game_user/update`: 404), HEAD served like GET without a body; rejected method: 405 (403 for OPTIONS), empty body; drogon 404 page (572 bytes); rejected GME envelope: 400; body over 1 MiB: 413.
- Path decoded by `urlDecode` (`+` becomes a space), without normalisation; parameters as in `parseParameters` (last value wins, body read as a form if the type is empty).
- Session: cookie `JSESSIONID=<uuid>; Path=/; HttpOnly` on every response to a request without this cookie, session forgotten after `session_timeout` (1,200 s).
- gzip if `Accept-Encoding` contains "gzip", body ≥ 1,024 bytes of a text type, except HEAD and files; `Content-Length` always; `server: drogon/1.9.12`; `connection: close` for HTTP/1.0.
- Type of a file from drogon's extension table (`.dat`, `.plist`, `.sam`: `application/octet-stream`; `.csv`: `text/csv; charset=utf-8`).
- `setCloseConnection(true)` of the controllers has no effect (drogon replaces it with the keep-alive state of the request).

## Intended deviations from the oracle

1. **Files**: `internal/content` (validated on a real phone) is kept. In front of it, `BfWebController` does what the C++ server does (terms page, path outside `document_root`: empty 404, MST parts from `balance_root` then from their table's directory, lookup by name for `/bf/web/` and `/mst/`, drogon 404 page, `dlc_404.log`). Remaining:
   - several roots (`BF_ASSETS_DIRS`), the first one wins;
   - the name index is built at startup, case-insensitive on the name; the C++ server compares the exact name and rebuilds its index on a miss (at most every 10 s);
   - a missing `.png`/`.jpg` image gets a generated image (200) instead of a 404, and `.DS_Store`/`Thumbs.db` an empty 200;
   - extra headers: `Cache-Control: public, max-age=86400, no-transform`, `Last-Modified`, `Accept-Ranges` (Range and If-Modified-Since are removed from the request: always 200 and the whole file, like drogon);
   - drogon also compresses a text file under 200 KiB when the client asks for it; the game's downloader never asks for it.
2. **/dls**: without `BF_PUBLIC_HOST`, the host requested by each client (phone, emulator); the C++ server would announce the listen address. With `BF_PUBLIC_HOST`, fixed body from the cache, like the C++ server.
3. **gzip**: same decompressed bytes, not the same compressed bytes (compress/gzip versus zlib).
4. **Headers**: case and order of `net/http` (drogon writes the names in lower case).
5. **Extra routes**: `/healthz` (Docker HEALTHCHECK). `OPTIONS *` is handled by `net/http`.
   - `GET` and `POST /bf/web/account`: the Account page of player accounts (Go extension, [docs/accounts.md](../../docs/accounts.md)). Exact route, served before the C++ `/bf/web/` routes; no dump; `Deps.AccountIterations` gives the PBKDF2 iterations.
   - `action.php` passes the `Host` header to the handlers (`handlers.WithRequestHost`): the page address needs it when neither `BF_WEB_BASE_URL` nor `BF_PUBLIC_HOST` is given.
   - Web interface (extensions X3 and X4, [docs/web.md](../../docs/web.md)): `Deps.GamePages` (WebView pages, `BF_WEB_GAME_PAGES`) then `Deps.PublicSite` (public site, `BF_WEB_PUBLIC`) recognise exact paths, after the exact routes and before the rest of the C++ route walk, without the drogon emulation (no `JSESSIONID`, no `server`). `nil`: disabled, C++ responses to the byte. The `/static/` resources are logged at debug level.
6. **Pages outside the client** (`summonRotation.php`, `summonUnits.php`, `eventRotation.php`): 404 as long as their batch has not provided their function (`Deps`). `forgeStatus.php` and `forgeClears.php` are served by `internal/forge` (`cmd/bfserver` fills `Deps.ForgeStatusJSON` and `Deps.ForgeClearsJSON`).
7. **Static file router** (paths outside the routes, rarely seen): reduced to 403 / 405 / 404 / file served by `http.ServeContent`, without drogon's `expires` and `accept-range` headers. A single `Range` is served; for several, the whole file, like drogon.
8. **Guest login**: `identifiers` read by `encoding/json`; jsoncpp also accepts comments and BOM.
9. **Dumps** (`BF_EXTRA_LOG_DIR`): same files and lines; sorted tables, parameters read by `net/http`.
10. **S3 bucket** (`BF_STORAGE=s3`, [docs/s3.md](../../docs/s3.md)): files go through `internal/storage` and are relayed by streaming from the bucket, with the same rules, statuses, types, headers and bytes as locally (`TestFilesFromS3LikeLocal`); only `Last-Modified` differs (upload date of the object). Existence checks (`existsInRoots`, MST parts, `weaklyCanonical`) are read from the bucket index, without a network call. A dump under `/data` becomes an object in the bucket.
11. **Review (batch R)**, details in [docs/intended-deviations.md](../../docs/intended-deviations.md):
    - E12: the session table is bounded to 100,000 entries, and a JSESSIONID over 64 characters counts as no cookie;
    - O1: guest login reads two rows of `gumi_live_users` instead of the whole table, with no visible effect;
    - P2 (`cmd/bfserver/idle_timeout.go`): drogon idle timeouts (60 s) on read and write, the write per 64 KiB chunk;
    - E1: the game handlers mask the session token in their logs;
    - E21: with `BF_EXTRA_LOG_DIR`, the guestLogin dump masks `identifiers`, `device_id`, `vid` and `altvid`, and an unknown request goes into the `unsupported` dump.
12. **Review 127 (batch 128 A)**: what an anonymous request costs is bounded (`bornes_test.go`).
    - Headers of 64 KiB at most (`cmd/bfserver/idle_timeout.go`), beyond that 431; a logged path is cut at 256 bytes, with the removed length (`shownPath`).
    - `weaklyCanonical` looks for the existing part from the root (linear cost, same results: `TestWeaklyCanonicalLikeBefore`); under `/bf/web/`, `/content/` and `/mst/`, a path over 4,096 bytes gets the rejection of a path outside `document_root`.
    - Static router: several ranges (`Range`) give the whole file, like drogon; a single one is still served.
    - Full session table: one sweep per second at most.
    - `summonUnits.php` is cached for one minute, and recomputed when the game week rolls over.
    - The request tag goes through the context (`handlers.WithRequestTag`), no longer through the session.
13. **Final zero byte** (E61): every 200 answer of `action.php` ends with a zero byte after its JSON, because the client reads it with `strlen`; details in [docs/intended-deviations.md](../../docs/intended-deviations.md#e61-every-game-answer-ends-with-a-zero-byte-2026-12-25).

## Tests

`scripts/go.sh test ./internal/server/...`: routes, methods, 404, cookie, gzip, GME envelopes, /dls, files, guest login on a migrated database (adoption of an old row, device hint, transfer reservation), Account page (`account_page_test.go`). Comparison with the oracle: `data/diff/frame-f.json` with `scripts/bfdiff.sh` (31 identical steps as of 2026-11-07).
