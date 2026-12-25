# Web interface of the Go server: admin, public site, in-game pages

The `bfserver` server itself serves three web spaces, with no CDN or external resource. This document describes the core: shared engine and design system, admin accounts and security, architecture of the three spaces. Each module has its own file in `docs/web/`. **All batches (W0 to W14) are delivered**: [batch status](#batch-status), [known limits](#known-limits), final acceptance test in [web/acceptance.md](web/acceptance.md).

| Space | Listens on | Access | Language | Switch |
|---|---|---|---|---|
| **Admin** | `BF_WEB_ADMIN_LISTEN`, on its own | admin accounts, sessions | English by default, French available | the address (empty: disabled) |
| **Public site** | the game port, at the root | read-only, no account or cookie | English by default, French (`?lang=fr`) | `BF_WEB_PUBLIC` (default `true`) |
| **In-game pages** | the game port, under `/bf/web/…` | those opened by the client's WebView | English | `BF_WEB_GAME_PAGES` (default `true`) |

The token-based JSON API (`/admin/…`, `/metrics`, `/healthz` on `BF_ADMIN_LISTEN`) does not change ([operations.md](operations.md)).

## Starting in development

```bash
# Development stack, admin published on 127.0.0.1:9091 of the host
docker compose -f docker/dev/compose.yaml -f docker/dev/compose.web.yaml up -d --build bfserver
docker compose -f docker/dev/compose.yaml logs bfserver | grep "initial admin account"
```

- **First startup**: the server creates the `admin` account (owner) when the accounts table is empty.
  - With `BF_WEB_ADMIN_PASSWORD` (12 to 128 characters, not a common password): that password.
  - Otherwise: a random password (20 characters), logged **only once** at WARN level: `initial admin account: admin / …; to change at the first sign-in`.
  - In both cases, the **change is forced** at the first login: no page is served before.
  - Afterwards, the variable is ignored (an INFO line says so).
- **Open** `http://127.0.0.1:9091/`, sign in as `admin`, choose the password.
- **Recommended**: create a personal owner account (Admin accounts › New account), then disable `admin`. "To do" on the home page reminds you as long as `admin` stays active.
- **Several stacks** in parallel (`-p bf-<batch>`): a distinct `BF_WEB_ADMIN_PORT` (`9101`, `9102`…).
- The public site and the in-game pages go through the game port: in development, through the capture proxy, `http://localhost:9960/` and `http://<Mac IP>:9960//bf/web/…` (emulator).

## Remote access

The admin rejects HTTP outside the loopback: a password and a session cookie never travel in clear text over a network. In order of preference:

1. **SSH tunnel** (default): the listener stays on the server's `127.0.0.1`.
   ```bash
   ssh -N -L 9091:127.0.0.1:9091 utilisateur@serveur
   # then http://127.0.0.1:9091/ on the operator's machine
   ```
2. **VPN**, same principle.
3. **TLS proxy** (Caddy, modelled on `compose.tls.yaml`) with a public certificate, a **distinct host name** (`admin.example.com`), an allow list of addresses if possible:
   - `BF_WEB_ADMIN_ORIGIN=https://admin.example.com` (origin check, `__Host-` `Secure` cookie, HSTS);
   - `BF_WEB_TRUSTED_PROXIES=<proxy network>`: only then are `X-Forwarded-For` and `X-Forwarded-Proto` read.
   - Without a distinct host name, under a path of the game's domain: [On a single domain, behind a proxy](#on-a-single-domain-behind-a-proxy).
4. Trusted local network: `BF_WEB_ADMIN_ALLOW_HTTP=true` (warning banner on every page).

"Loopback" is judged on the host name requested by the browser (`localhost`, `127.x`, `[::1]`, `*.localhost`): that is what an SSH tunnel sees, even when Docker publishes the port (the peer address is then the Docker network gateway). A page from another site that targets this address (DNS rebinding) carries its own host name: it is rejected.

## On a single domain, behind a proxy

`BF_WEB_ADMIN_PREFIX=/admin` serves the whole admin under `https://bf.example.com/admin/…`, on the public site's domain: pages, forms, resources (`/admin/static/…`, `/admin/content/…`), previews, CSV exports.

- **Value**: empty or `/`, no prefix, and nothing changes (same routes, same HTML, same headers). Otherwise `/admin`, `/bf/admin`…: segments of letters, digits and `. _ ~ -` (neither `.` nor `..`), 64 characters at most, trailing `/` removed. Any other value prevents startup.
- **On the admin listener**: `/admin` redirects (308) to `/admin/`; any path outside the prefix answers 404, resources included.
- **The proxy passes the path as is**, prefix included. The admin serves no path without it: it is simpler, and unambiguous if the prefix looks like a route.
- **Unchanged**: the game port (public site, in-game pages), to the byte; the token API (`BF_ADMIN_LISTEN`: `/admin/…`, `/metrics`, `/healthz`); `BF_WEB_BASE_URL`; the links the admin shows to the public site and the in-game pages.
- **With it**: `BF_WEB_ADMIN_ORIGIN=https://bf.example.com`, an origin, never a path; `BF_WEB_TRUSTED_PROXIES=<proxy network>`.

nginx: `proxy_pass` **without** a path after the address, otherwise nginx replaces the prefix.

```nginx
server {
    listen 443 ssl;
    server_name bf.example.com;
    # ssl_certificate…, ssl_certificate_key…
    absolute_redirect off;                  # relative redirects (different published port)

    location /admin/ {                      # nginx also redirects /admin to /admin/
        proxy_pass http://127.0.0.1:9091;   # not "http://127.0.0.1:9091/": it would strip /admin
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
        client_max_body_size 48m;           # overlay imports (32 MiB), MCP (40 MiB)
    }
    location / {                            # public site: the game port (BF_GAME_PORT)
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

Caddy: `handle`, **not** `handle_path`, which strips the prefix.

```caddy
bf.example.com {
    handle /admin* {
        reverse_proxy 127.0.0.1:9091
    }
    handle {
        reverse_proxy 127.0.0.1:8080
    }
}
```

**The trap**: a proxy that strips the prefix (`proxy_pass http://…:9091/;` with a trailing `/`, `location /admin/ { rewrite … }`, Caddy `handle_path`, Traefik `StripPrefix`) sends `/players` instead of `/admin/players`. The admin then answers 404 to everything, sign-in page included: that is the sign to look for.

**The session cookie** keeps its name and path: `__Host-bfadmin` over HTTPS, `bfadmin` over HTTP, always `Path=/`. The `__Host-` prefix requires `Path=/`, `Secure` and no domain; in exchange, no subdomain (nor `http://` of the same name) can set a cookie of the same name to replace the session. A `Path=/admin` cookie would lose this guarantee. The browser therefore also sends it to the public site, which does not read it (`HttpOnly`, `SameSite=Strict`).

**Warning**: on the same origin as the public site, isolation is weaker. An XSS flaw in the public site would run on the admin's origin: it could read its pages and its CSRF tokens, and write with the session of a signed-in administrator (`SameSite` does not protect against a same-origin request). The public site's strict content policy (no inline script) reduces this risk without removing it. **A subdomain (`admin.example.com`) remains recommended** when the admin is exposed; the prefix is fine behind an address allow list, a VPN, or for a server without a subdomain.

## Recovery

If no owner can sign in any more:

```bash
docker compose -f docker/dev/compose.yaml exec bfserver /bfserver admin-reset-password admin
```

The command draws a temporary password (shown once on standard output), forces its change, lifts the lock, re-enables the account, closes its sessions and **removes its two-factor authentication** (lost device: [web/security.md](web/security.md)). It is recorded in the audit log (`actor_kind=cli`, action `accounts.password.recover`). It **creates no account**: an unknown username is rejected.

## Variables

All configuration goes through the environment; an invalid value prevents startup. The admin shows the variables (System › Configuration, secrets masked) and never changes them.

| Variable | Role | Default |
|---|---|---|
| `BF_WEB_ADMIN_LISTEN` | admin listener (`127.0.0.1:9091`; `:9091` in a container whose port is published on `127.0.0.1`) | empty: disabled |
| `BF_WEB_ADMIN_PASSWORD` | password of the initial `admin` account; ignored as soon as an account exists | empty: random and logged once |
| `BF_WEB_ADMIN_ORIGIN` | public origin of the admin | empty: the requested host |
| `BF_WEB_ADMIN_PREFIX` | path prefix of the admin (`/admin`): the whole admin under it, the rest in 404; the proxy passes the path as is ([On a single domain](#on-a-single-domain-behind-a-proxy)) | empty: none |
| `BF_WEB_ADMIN_ALLOW_HTTP` | HTTP allowed outside the loopback | `false` |
| `BF_WEB_ADMIN_REQUIRE_TOTP` | an admin account without two-factor authentication must enable it before any other page (admin exposed on the Internet) | `false` |
| `BF_WEB_ADMIN_LANG` | language of the admin (`en`, `fr`); each browser can choose its own with the switch of the account bar ([Language of the admin](#language-of-the-admin)) | `en` |
| `BF_WEB_TRUSTED_PROXIES` | CIDR networks of trusted proxies: `X-Forwarded-For` and `X-Forwarded-Proto` read for the admin, the public site and game requests (`action.php`) (address for rate limits, HTTPS) | empty |
| `BF_WEB_GAME_PAGES` | WebView pages; `false`: C++ server responses | `true` |
| `BF_WEB_PUBLIC` | public site; `false`: C++ server responses | `true` |
| `BF_WEB_LANG` | default language of the public site (`en`, `fr`) | `en` |
| `BF_WEB_GAME_FONT` | game font (woff2, woff, ttf, otf; disk or bucket), never embedded | empty: free font |
| `BF_WEB_POWER_FILE` | power rating of units (optional JSON file, supplied by the operator) on a unit's page (disk or bucket; [web/public-site.md](web/public-site.md#power-rating)) | empty: nothing shown |
| `BF_WEB_POWER_SOURCE` | source of the rating, cited under it (80 characters at most) | empty: no source line |
| `BF_WEB_POWER_SOURCE_URL` | link of that source (`http://` or `https://`), only with `BF_WEB_POWER_SOURCE` | empty: no link |
| `BF_WEB_DEV_DIR` | development: repository root, HTML templates and resources reloaded on every request (warning at startup) | empty |
| `BF_WEB_RESTART` | "Restart" in the admin (owner): clean shutdown then exit with code 3, which Docker restarts ([web/overlay.md](web/overlay.md)) | `false` |
| `BF_MCP` | admin MCP server at `/mcp` of this listener (under the prefix), bearer token only; keys in System › MCP keys ([web/mcp.md](web/mcp.md)) | `false`: `/mcp` answers 404 |

Existing variables reused: `BF_TRANSFER_PBKDF2_ITERATIONS` (admin password derivation), `BF_WEB_BASE_URL`, `BF_PUBLIC_HOST`, `BF_BALANCE_ROOT`, `BF_ADMIN_LISTEN`, `BF_ADMIN_TOKEN`, `BF_ACCOUNT_REMINDER`. Not done: `BF_WEB_ADMIN_TLS_CERT` and `BF_WEB_ADMIN_TLS_KEY` (TLS served by the admin itself); remote access goes through an SSH tunnel or a TLS proxy ([Remote access](#remote-access)).

## Architecture

### Packages

| Package | Role |
|---|---|
| `internal/web` | shared engine: embedded `html/template` templates (layouts `admin`, `bare`, `public`, `game`; components `c-…`), module pages (`AddPages`, `_*.html` files shared by a module), embedded resources, headers per space, i18n en and fr, restricted Markdown, formats (dates in server time and local time, numbers), icons, game images (`gameart`) |
| `internal/adminauth` | accounts and roles, passwords (policy, PBKDF2 on a separate queue), sessions, CSRF, attempt limiting, initial account, recovery; TOTP two-factor authentication, recovery codes and two-step login (`totp.go`, batch W14) |
| `internal/audit` | audit log: writing (in the caller's transaction), filtered reading, purge; slog line as well |
| `internal/webadmin` | admin listener: security chain, login, password, re-authentication, dashboard, accounts, sessions, audit log, configuration, gallery, previews, **module registry** |
| `internal/webgame` | WebView pages: announcements, credits, terms, contact, Frontier Hunter, referral, Brave Slots, gate; batch W11, [web/in-game-pages.md](web/in-game-pages.md) |
| `internal/webpublic` | public site: home, week, calendar, gates and rates, units, announcements, status, free pages; render cache, `ETag`, per-address rate limiting; units' battle animation on their page, composed on demand and kept in memory; batch W12, [web/public-site.md](web/public-site.md) |
| `internal/unitanim` | battle animation of a unit: reading of the game files (sprite sheet, CGG, CGS), composition of the frames on a common canvas, APNG encoder, still image; standard library only; [web/public-site.md](web/public-site.md) |
| `internal/catalog` | in-memory game catalogue: units, items, missions, gates and rates, events, the game at a date (`At`); "where to get it" (gates, Bazaar, captures in missions, rewards) and daily tasks for the public site; batch W2, [web/catalog.md](web/catalog.md), [web/public-site.md](web/public-site.md) |
| `internal/admincore` | admin operations shared by the JSON API and the web (players, currencies, gifts, username accounts, activity), audited in the database; batch W2 |
| `internal/webadmin/search` | "Search" module: searches of the entity pickers, reference tables (tokens, tickets, keys, medals, weapons, skills), JSON of the command palette; images of a content directory for the image picker (batch 135, `content.Store.Dir` list built at startup); batches W2, 133 and 135, [web/catalog.md](web/catalog.md) |
| `internal/webadmin/players` | "Players" module: list, tabbed player page, audited changes, `bf-player/1` export, deletion; batch W4, [web/players.md](web/players.md). Players' units (filterable list, gift, change, deletion): batch W5, [web/units.md](web/units.md) |
| `internal/webadmin/news` | "News" module: game announcements (`news/posts.json`) with double preview (in-game page and data: page), page and sheet drawn from the tokens, game links (`url_mst`) and Links (`banner_info_mst`), page texts (`web_content`); batch W9, [web/news.md](web/news.md) |
| `internal/announce` | announcements of the admin and their drafts (table `admin_announcements`): one text for the news and the push notification, published now or planned; [web/news.md](web/news.md) |
| `internal/webadmin/events` | "Events" and "Sign in" modules: rotation of the featured events (pool order, weeks that change, creation of an event), Bazaar, login calendar (days, displayed window, icons), a player's square, their tokens and their purchases; batch W8, [web/events.md](web/events.md) |
| `internal/webadmin/missions` | "Missions and Vortex" module: editor of `server/rules.json` (windows, conditions, squad rules; hot-reloaded), mission tree with the state now or at a date, hand-made battles (`server/missions/<id>.json`, hot; uploaded as JSON or composed by the wave editor, batch AT7a), mission rewards (`mission_mst`, at startup), Vortex matrix and editable days (`server/vortex.json`, extension X6, at startup); batch W6, [web/missions.md](web/missions.md) |
| `internal/webadmin/calendar` | "Calendar" module: unified game calendar and "see the game on …"; batch W6, [web/missions.md](web/missions.md) |
| `internal/webadmin/gifts` | "Gifts and bonuses" module: gift campaigns to everyone or to a selection (bundles of 200 players, resume after a restart, cancellation), campaigns scheduled by the server's scheduler, templates, settings editors (`tuning.json`, `capture.json`, `starter.json`, `boss_drops.json`); batch W10, [web/gifts.md](web/gifts.md) |
| `internal/webadmin/challenges` | "Challenges" and "Operations" modules: raids (open rooms, closing an abandoned room, a player's class and dawn; no raid write during an open run; what is served, original capture or values from the code: `server/raids.json`, extension X8, read again within 2 seconds of a change; its battles and its loot through forms, quest by quest, batch AT8a), Frontier Gate (progress, reset), Frontier Hunter (cycle, rankings, claims, rank rewards and event in service through the overlay: `server/frontier_hunter.json`, extension X7, at startup), Colosseum, Arena, daily tasks and challenges read-only; metrics summary and missing game files; batch W13, [web/challenges.md](web/challenges.md) |
| `internal/webadmin/publicsite` | "Public site" module: status of the site and its caches, cache flush, gathered settings written by the "Page texts" service (`internal/webadmin/news`), including the switches of the bounties page, free pages, preview; [web/public-site.md](web/public-site.md) |
| `internal/bounty` | bounties of the public site: model, validation, `web_bounties` table (writes audited in their transaction), JSON import and export; [web/public-site.md](web/public-site.md) |
| `internal/webadmin/bounties` | "Bounties" module: board, models, creation, change, state, order, deletion, two-step import and export; [web/bounties.md](web/bounties.md) |
| `internal/shop` | shop managed by the admin (extension X15): offer model and validation, availability, purchase in one transaction (costs, delivery through the Presents box, expansions), replay, refund, statistics; `shop_*` tables (`14112026_Shop`). Batch B1: the service alone, which the pages (B2, B3) and the native channel (B4) will call; [web/shop.md](web/shop.md) |
| `internal/webadmin/shop` | "Shop" module (batch B2): offers from a model or a copy (rows of content and price, sanity of the price, phone preview, checked version, sale, pause, archiving, order), sections (categories), statistics per day and per offer, purchase log and CSV export, refund in sensitive mode, prices of native expansions (`define_mst` through the overlay); the service comes from `cmd/bfserver/shop.go` (`shopService`, one per database, shared with the player page of batch B3); [web/shop.md](web/shop.md#11-the-admin) |
| `internal/mcpkeys`, `internal/mcpadmin`, `internal/webadmin/mcpui` | admin MCP server (batch 131, extension X16): keys and scopes (`admin_mcp_keys` table, `16112026_McpKeys` migration), stateless Streamable HTTP server (official Go SDK) and its tools, "MCP keys" page; [web/mcp.md](web/mcp.md) |
| `internal/workshop`, `internal/webadmin/workshop` | content creation workshop (batches AT1 to AT8b): kinds of content (`Kind`: form, template, requested files, contributions to the overlay; delivered: the item, the event token, the summon ticket), drafts and revisions, files uploaded or copied from the game (upload area `<balance_root>/workshop/uploads/`; `atelier/depot/` before 2026-12-06, still read), dry-run validation, all-or-nothing publication (overlay, files published under `<balance_root>/atelier/contenu/`, `server/client_units_atelier.json` of extension X17, `server/client_places.json` of extension X20, `server/client_raids.json` of extension X21 and the entries of its quests in `server/raids.json`); `admin_workshop_*` tables (`16112026_Atelier` migration; `admin_atelier_*` before `06122026_TablesEnglish`); "Workshop" module; [web/workshop.md](web/workshop.md) |
| `internal/push`, `internal/pushevents`, `internal/webadmin/notifications` | push notifications through UnifiedPush and ntfy: module, scheduled announcements, "Notifications" module; [push-notifications.md](push-notifications.md), [web/notifications.md](web/notifications.md) |
| `internal/backup`, `internal/webadmin/backups` | off-machine backups made by the bfbackup agent: `backup_*` tables (`12122026_Backups` migration), settings validation, generated repository password, requests, runs and heartbeat of the agent, monitor behind the `bf_backup_*` metrics and the dashboard warnings; "Backups" module (settings, recovery sheet, requests, history); [web/backups.md](web/backups.md) |
| `internal/imagegen`, `internal/webadmin/imagegen` | AI image generation for the workshop, with `BF_IMAGEGEN=true` (batches IG1, IG2, IG3, IG5, IG6): provider interface and fal.ai, settings with the write-only key, models, background removal model and monthly cap (`imagegen_*` tables, `20122026_ImageGen` migration), jobs and their worker, candidates under `workshop/generated/`, `bf_imagegen_*` metrics; "Image generation" module (state, settings, form, jobs); jobs bound to a workshop draft's artwork or alternate artwork, background removal, "Use as artwork"; local image servers (ComfyUI with stored API-format workflows, the OpenAI-compatible images API such as vLLM-Omni) with write-only tokens, free local models, providers check (`20122026_ImageGenLocal` migration); [web/imagegen.md](web/imagegen.md) |
| `internal/diag` | diagnostics: the "to do" queue, a gate, a player's problem, a content's access; read by the admin and by the MCP server; [web/diagnostics.md](web/diagnostics.md) |
| `internal/themes`, `internal/webadmin/themes` | seasonal themes (extension X19): the service (batch T1: rules, switches, files served at the game's paths, `F_RELOAD_FILE_MST`, `/dls`); "Themes" module (batches T2 to T4): served state, twelve-month timeline with the game (events, windows, gates, announcements), what goes with a theme (links), switch log, manual switch, forced reload, archive themes, files per slot, footer sprite sheet and its frame layout, composed home screen, export and import; [web/themes.md](web/themes.md) |

Changed: `internal/server` (hooking of the pages, below), `internal/content` (`Find`, `Has`: does a file really exist?), `internal/gme/boot` (`NewsBoard`: visible announcements, read-only), `internal/db` (`09112026_AdminWeb` migration), `cmd/bfserver` (variables, `web.go`, `admin-reset-password` command).

### Hooking into the game port

`server.Deps` receives `GamePages` and `PublicSite` (`nil`: disabled). In `ServeHTTP`, after `/healthz` and the exact routes of the C++ server (including the Account page), before everything else:

1. the in-game pages, if `Match` recognises the path;
2. the public site, if `Match` recognises it;
3. otherwise, the C++ server's path (`BfWebController`, files, drogon's 404).

These routes bypass the drogon emulation: no `JSESSIONID` cookie, no `server` header. The in-game pages' paths are **exact**. The public site also claims a page with one trailing slash (301 to the page, query kept) and any other path under its own prefixes (`/units/`, `/gates/`, `/missions/`, `/p/`, `/week/`, `/calendar/`, `/news/`, `/status/`), which gets its 404 page; none of these is a path of the game client ([web/public-site.md](web/public-site.md#pages), `TestMatchLeavesGamePaths`). A path that nobody recognises keeps the C++ server's response.

The player's shop (batch B3, `server.Deps.Shop`, switch `BF_SHOP`) follows the Account page's model instead: exact routes `/bf/web/shop`, `/bf/web/shop/confirm` and `/bf/web/shop/buy` (and their `//` form), with the drogon emulation; its thumbnails `/bf/web/shop/img/{unit,item}/<id>.png` go just before the `BfWebController` routes. It does not depend on `BF_WEB_GAME_PAGES` ([web/shop.md](web/shop.md#6-the-player-page) § 6).

### Routes

**Admin** (English paths since December 2026; the former French ones redirect, see [Former addresses](#former-addresses)):

| Route | Permission | Role |
|---|---|---|
| `GET POST /login`, `POST /logout` | — | sign in, sign out |
| `POST /lang` | — | language of this browser ([Language of the admin](#language-of-the-admin)) |
| `POST /preferences` | session | menu view and folded advice of this browser ([Shell of the admin](#shell-of-the-admin)) |
| `GET POST /password` | session | password change (forced while the password is temporary) |
| `POST /login/code` | none | second step of signing in to an account with two-factor authentication: the code, or a recovery code |
| `GET POST /reauth` | session | re-authentication (sensitive mode for 10 minutes): password, and code for an account with two-factor authentication |
| `GET /two-factor`, `POST /two-factor/{activate,confirm,codes,deactivate}` | session; writes in sensitive mode | two-factor authentication of the signed-in account: activation, recovery codes, removal ([web/security.md](web/security.md)) |
| `POST /accounts/{id}/two-factor/deactivate` | accounts (owner), sensitive mode | remove two-factor authentication from another account |
| `GET /` | view | dashboard |
| `GET /accounts`, `GET POST /accounts/new`, `GET /accounts/{id}`, `POST /accounts/{id}/{role,deactivate,reactivate,reset,unlock,sessions/close}` | accounts (owner); writes in sensitive mode | admin accounts |
| `GET /sessions`, `POST /sessions/{id}/close`, `POST /sessions/close-all` | view | one's own sessions; all of them for an owner |
| `GET /audit-log`, `GET /audit-log/{id}`, `GET /audit-log/export.{csv,json}`, `POST /audit-log/purge` | log; purge: owner, sensitive mode | audit log |
| `GET /system` | configuration | variables, secrets masked |
| `GET /help` | view | help by intent and glossary ([web/help.md](web/help.md)) |
| `GET /styleguide` | view | component gallery |
| `GET /game-pages`, `GET /preview/game/{page}` | view | previews of the eight in-game pages (phone frame, same origin, no script; batch W11, [web/in-game-pages.md](web/in-game-pages.md)) |
| `GET /static/…` | — | assets |
| `GET /content/…` | view | game images |
| `/overlay…`, `/import`, `/export`, `/restart` | view; write, import, restart depending on the role | balance overlay, versions, import and export, controlled restart (batch W3, [web/overlay.md](web/overlay.md)) |
| `GET /search`, `GET /search/{kind}?q=` | view | search; JSON for the entity pickers (`data-picker`, `data-pick`), for the command palette (`/search?format=json`) or a page without script; kinds: units, items, missions, dungeons, zones, gates, players, tokens, tickets, selectors, keys, medals, arms, skills, bb, leaders, raid_quests, raid_bosses, raid_maps (batches W2 and 133, [web/catalog.md](web/catalog.md)); `GET /search/images?folder=`: the images of a content directory, JSON for the image picker (batch 135) |
| `/players…` | view; write, export, deletion depending on the role | players (batch W4, [web/players.md](web/players.md)); units `/players/{id}/units…` (batch W5, [web/units.md](web/units.md)) |
| `/news…`, `/links…`, `/pages…` | view; write depending on the role | announcements, game links and Links, page texts (batch W9, [web/news.md](web/news.md)) |
| `/events…`, `/login-calendar…` | view; write depending on the role | event rotation, Bazaar, a player's purchases; login calendar, window and icons, a player's square (batch W8, [web/events.md](web/events.md)) |
| `/gates…` | view; write depending on the role | gates, pools and rates, rail, rotation, tickets (batch W7, [web/gates.md](web/gates.md)) |
| `/missions…` | view; write depending on the role | mission tree, mission sheet, unlock rules (`rules.json`, hot-reloaded), hand-made battles and their wave editor (`/missions/battles/editor`, batch AT7a), rewards, Vortex and its days (batch W6, [web/missions.md](web/missions.md)) |
| `/calendar` | view | unified calendar; `?at=`: the game at a given date (batch W6, [web/missions.md](web/missions.md)) |
| `/gifts…` | view; write depending on the role | gift campaigns (draft, player preview, sending in batches, scheduling, cancellation), templates, settings `tuning.json`, `capture.json`, `starter.json`, `boss_drops.json` (batch W10, [web/gifts.md](web/gifts.md)) |
| `/shop…` | view; write: `content.write`; CSV export: `players.export`; refund: `players.write` and sensitive mode | shop offers and categories, statistics, purchase log, refund, prices of the native expansions (batch B2, [web/shop.md](web/shop.md#11-the-admin)) |
| `/challenges…` | view; write depending on the role, closing and reset in sensitive mode | raids and their content (`/challenges/raids/content…`: `server/raids.json` through forms, batch AT8a), Frontier Gate, Frontier Hunter, its rank rewards and its running event, Colosseum, Arena, daily tasks; a player's challenges `/challenges/players/{id}/…` (batch W13, [web/challenges.md](web/challenges.md)) |
| `/operations`, `/operations/missing-files[.txt]` | view | summary of the server metrics; game files requested and missing (batch W13, [web/challenges.md](web/challenges.md)) |
| `/public-site`, `/public-site/default`, `/public-site/cache` | view; write: `content.write` | "Public site" page: state of the site, what it shows, its caches and clearing them, settings in one place (name, tagline, links, indexing, bounty switches, home and footer texts), free pages, preview ([web/public-site.md](web/public-site.md)) |
| `/bounties`, `/bounties/new`, `/bounties/{id}`, `/bounties/{id}/state`, `/bounties/{id}/order`, `/bounties/{id}/delete`, `/bounties/export`, `/bounties/import`, `/bounties/import/apply` | view; write: `content.write`; deletion and applying an import: sensitive mode | bounties of the public site: list by section, form and preview, state, order, import (dry-run check, then application) and JSON export ([web/bounties.md](web/bounties.md)) |
| `/workshop`, `/workshop/new`, `/workshop/{id}`, `/workshop/{id}/delete`, `/workshop/{id}/file`, `/workshop/{id}/copy`, `/workshop/{id}/file/{slot}`, `/workshop/publish` | view; drafts, uploads, copies and deletion: `content.write`; publication: `import` and sensitive mode | creation workshop: content by kind and by state, draft validated as a dry run, step-by-step page (steps, batch UN1), files attached to the creation or save form (`multipart`, 40 MiB: upload zone `files` recognised by name, role `role_<n>`, field `file_<slot>`, checkbox `copy_template`; batch UN1; icon of an item or a ticket, batch 135; plate of an area, banner and battle background of a dungeon, batch AT7b; `/workshop/new?kind=donjon&zone=` and `?kind=mission&dungeon=`: a new place inside another), uploaded files (9 MiB per upload) or files copied from the game and their preview, preview then publication in one go, publications ([web/workshop.md](web/workshop.md)) |
| `/themes…` | view; write: `content.write`; manual switch, forced reload and deletion: sensitive mode | seasonal themes: served state, timeline, log, manual switch, archive themes, import and export, files by slot (5 MiB per upload), images of a theme and original images, previews ([web/themes.md](web/themes.md)) |
| `/notifications`, `/notifications/send`, `/notifications/unregister` | view; sending and unsubscribing: `players.write`; unsubscribing: sensitive mode | push notifications: state, counters, subscribers, sending to one player or to all ([web/notifications.md](web/notifications.md)) |
| `/mcp-keys`, `/mcp-keys/new`, `/mcp-keys/{id}`, `/mcp-keys/{id}/revoke` | `mcp.keys` (owner); writes in sensitive mode | keys of the MCP server ([web/mcp.md](web/mcp.md)) |
| `/backups`, `/backups/settings`, `/backups/request` | view: `configuration`; settings and requests: `backups` (owner); settings in sensitive mode | backups by the bfbackup agent: state, agent, last successes, requests, history; settings and the one-time recovery sheet ([web/backups.md](web/backups.md)) |
| `POST /mcp` | bearer token (MCP key), outside sessions and CSRF | admin MCP server, with `BF_MCP=true`; otherwise 404 ([web/mcp.md](web/mcp.md)) |

**Public site**: `/`, `/week`, `/calendar`, `/gates`, `/gates/{id}`, `/units`, `/units/compare`, `/units/{id}`, `/missions/{id}`, `/news`, `/status`, `/p/{page}`, `/robots.txt`, `/img/unit/…` (artworks, their 480 and 720 px copies, battle animations), `/static/…` (batch W12, [web/public-site.md](web/public-site.md)); a page with one trailing slash redirects to the page, and any other path under one of its prefixes gets its 404 page ([Hooking into the game port](#hooking-into-the-game-port)); `/bounty` and `/bounty/lists/{avis}.txt` (bounties) only when the admin enables the page: no environment variable, the switch lives in the database (`bounty.enabled`, like `site.indexing`).

**In-game pages** (`/bf/web/…` and `//bf/web/…`):

| Path | Page | Case |
|---|---|---|
| `terms.htm` | terms of use (text `page.terms`), with the C++ server's AGPL notice; also under `/bf/web_th/`, `web_id`, `web_es`, `web_pt` | case-sensitive, like the C++ server |
| `info/html/credit.html` | credits (text `page.credits`), licences; "Your Friend ID" if `friendId` is given (digits only, escaped text) | case-insensitive |
| `notice/indexCtrl.php` | visible announcements of `news/posts.json` (30 at most, in the game's order); an announcement written by the admin shows its body there (the recognised `<article>` fragment, batch W9) | case-insensitive |
| `contact` | contact (text `page.contact`, Discord button), reminder of the Friend ID, name and device received; target of `contact_url` through an override | case-insensitive |
| `frontier_hunter/html/index.php` | Frontier Hunter: ranking, points and Hunter Rank rewards | case-insensitive |
| `friend.php` | referral: Friend ID and text `page.friend` (browser: without a Close button) | case-insensitive |
| `slots/html/index.php` | Brave Slots help: text `page.slots` and payout table with the odds | case-insensitive |
| `gacha/html/index.php` | units and rates of a gate (`gachaInfo`), to give to `gacha_contents_url` | case-insensitive |

Details of the pages, their parameters and their sources: [web/in-game-pages.md](web/in-game-pages.md) (batch W11). Any other path under `/bf/web/` keeps the C++ server's response.

#### Former addresses

Until December 2026 the routes, path variables, URL parameters and flash codes of the admin were French (`/joueurs/{id}/unites`, `/surcouche/fichier/…`, `?niv_min=`, `?fait=enregistre`). For one release, every former **GET** route answers `301 Moved Permanently` to its English route, so that a bookmark or a link kept by an operator still works:

- the table is `internal/webadmin/legacy_routes.tsv`, embedded in the server and generated by the rename tool; `legacy_routes.go` reads it, and the redirect runs in front of the admin router, after the prefix (`BF_WEB_ADMIN_PREFIX`) is removed, before authentication;
- path variables keep their place (`/joueurs/P1/unites/7` → `/players/P1/units/7`); the former values of a tab, a kind or a view (`unites`, `colisee`, `fenetre`, `serveur`…) become the new ones;
- in the query string, a known former parameter name is renamed, by module where one name had two meanings (`au`: `at` on `/calendar` and `/missions`, `to` on `/audit-log` and `/shop`), and so are its listed former values (`actif=7j` → `active=7d`, `jour=tous` → `day=all`; a value line may hold to one page, as the state filter of the shop, `/boutique?filtre=en-vente` → `/shop?filter=on-sale`, the other `filter` parameters being free text); an unknown parameter or value is kept as is, in its place;
- a former **POST** route is not kept (its form is served by the new page): it answers what an unknown route answers;
- the routes of the public site and of the in-game pages did not change.

The tests are `TestLegacyAdminRoutes` and `TestLegacyAdminQuery` (`cmd/bfserver`): each former route answers 301 to a route that exists, for GET and HEAD, with and without prefix; no redirect leads to another one or hides a current route. The table goes at the next release.

### Admin modules

A module (`webadmin.Module`) declares its menu entry (group, label, icon, path, permission) and mounts its routes with `Mount(m *webadmin.Mux)`: `m.Page` (GET), `m.Action` (POST, origin and CSRF), `m.Sensitive` (POST, plus re-authentication), `m.Upload` (POST whose body exceeds 1 MiB: import, JSON editor; beyond its limit, an "Upload too large" 413 page). It registers itself through a file of its own, `cmd/bfserver/web_<module>.go`:

```go
func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		return players.Module(d.DB, d.Auth, d.Engine)
	})
}
```

Its place in the menu by task comes from `Module.Tasks` (`internal/webadmin/tasks.go`), one `TaskEntry` per line of the menu: `Group` (`TaskHome`, `TaskPlayers`, `TaskSchedule`, `TaskTalk`, `TaskCreate`, `TaskEconomy`, `TaskServer`), `Order`, and, when they differ from the module's, `Label`, `Icon`, `Path`, `Perm`. `Under: "/path"` attaches a page to the entry of that path: it shows below it only while that section is open. `Guide` names the guide of the page when it is not the one of the domain. A module without `Tasks` stays in the advanced view only.

A module registered under the id of a core placeholder page (`players`, `gates`…) replaces it: all modules are shipped. Its HTML templates are embedded in its package and registered by `Engine.AddPages`.

### Dashboard

`GET /`, the home page (template `dashboard.html`), read-only: what waits for an action next to what the players see now, then the tasks one comes to do. Every block holds with nothing in it.

- **First steps** (`internal/webadmin/setup.go`): what a new install still misses, for whoever manages the accounts, folded in one line under the header ([web/help.md](web/help.md)).
- **To do** (`internal/webadmin/todo.go`): the queue of [web/diagnostics.md](web/diagnostics.md), the same as the MCP tool `todo`, through `Config.Todo`.
  - A row says what, why and by when, with one button; the button of the first row is the only filled one of the page. Five rows, or all the urgent ones; the rest is folded.
  - The texts are written from `Finding.Code` and `Finding.Facts`, in the language of the admin. A code `todo.go` does not know shows its English `Text`: add it there, `TestTodoCodes` fails until then. `Facts.Message` (a server error, in English) is not shown: the page of the button has it.
  - A featured gate carries the title of the catalog, as in the rest of the page.
  - Two rows come from the admin itself: an owner without two-factor authentication on an exposed admin, and the settings that weaken the server (`Dashboard.Warnings`).
  - A row keeps its text and loses its button when the account may not open the page. An account without `accounts.manage` reads the queue without the accounts.
  - What could not be checked is said below the list; an empty list says what was checked.
  - The queue is kept 10 s and read again after each write. The home page waits for it 3 s at most, the other pages 250 ms.
- **Now in the game** (`internal/webadmin/home.go`): featured gates with their tiles, Vortex of the day, event, theme served, next switch. A gate without a tile image shows its best available picture (`diag.Service.GatePictures`: banner, default tile, first unit), so that it is recognized, with "tile image missing" under it: the players see a hole.
- **What do you want to do?**: task cards, those the account may use.
- **The four weeks to come**: gates, event, gifts (each date of a repeated campaign), themes, scheduled changes. A hole is flagged only when the queue reports it. **Coming up**, folded below (`internal/webadmin/upcoming.go`): the dates of the next 14 days, ten lines at most (the rest is counted), the ones already the case first. Each module gives its lines through `Module.Upcoming` (one second at most), shown only to an account that may open the module: gifts, login calendar, Frontier Hunter, scheduled changes. What to do with them: the [game master's guide](game-master.md).
- **Resume**: workshop, gift campaign and announcement drafts, the last changed first, six at most.
- **Status line**: uptime, players in the game, database, missing game files, last backup; link to the health page.
- **Server details**, folded:
  - figures: registered players, active over 24 h, game sessions, admin sessions and accounts, uptime, version;
  - this week: daily and weekly switchovers, next week's gates, event, Vortex dungeons open every day, 6★ selector;
  - overlay (`overlay.SummaryList`): each file with its state, linked to its page; rejected files first, then those pending or partly applied. Twelve lines at most, but never at the expense of a rejected or pending file;
  - server: database, storage, token API (active when `BF_ADMIN_LISTEN` and `BF_ADMIN_TOKEN` are set);
  - latest actions: the last eight lines of the log, for whoever may read it.

The figures come from `Config.Dashboard` (`cmd/bfserver/web.go`), the weeks, theme, drafts and backup from `Config.Home` (`cmd/bfserver/web_home.go`), each capped at 3 s.

### Shell of the admin

`internal/web/templates/layouts/admin.html`, filled by `fillShell` (`internal/webadmin/server.go`). Everything works without JavaScript.

- **Menu**: seven task groups (`<details>`; the group of the current page is open), or the former groups under "Advanced". The choice posts to `/preferences`, which keeps it in the cookie `bfadmin-menu`. The password and two-factor pages, which the menu does not list, light "Sessions"; the password asked again lights the page it was asked for (`menuPath`, `internal/webadmin/tasks.go`).
- **Links**: `Ctx.Opens(path)` tells whether the account may open a page; a link that would only answer "forbidden" is not shown.
- **Top bar**: the field "What do you want to do?" opens the command palette (`Ctrl+K`), which answers with tasks before records ([web/help.md](web/help.md)); "Going live" shows only when changes wait for a restart, lists them, and leads to the restart page or, without the `restart` permission, says who can restart; the account menu holds the password, two-factor, language and sign-out actions.
- **Header band**: breadcrumb, the page's only `h1` (`Page.Title`), a one-line `Page.Lead` (by default the sentence of the menu entry, `pageNotes` in `internal/webadmin/journeys.go`; a page without an entry sets its own, `TestAdminShell` checks it as an owner and as a viewer), "Help on this page" (the section of `/help` named by the entry of the page), the scenery and the accent of the menu group, and the guide. `c-plate` at level 1 therefore renders nothing in the admin.
- **Guide**: one line of advice per domain (`internal/webadmin/guides.go`), said by a character of the game. `webadmin.Guide(p, line, mood)` replaces it for a page, `webadmin.NoGuide(p)` removes it; error pages have none. "Keep the advice folded" is kept in the cookie `bfadmin-guide`.
- **Pictures**: scenery and portraits are read from the game content at run time (`internal/web/adminart.go`); without the content, the band is plain and the guide shows an icon.
- **Hooks**: `Config.Pending` gives the files waiting for a restart (kept 10 s, asked again after each write). `Config.Badges` gives the number to show beside a menu entry, by path (`{"/gates": 2}`); by default (nil) it counts the urgent and soon rows of "To do" (`Config.Todo`) under the entry that leads to their page; the merely good to know do not count, the pending restart is counted by its files. A number inside a folded group shows on the group.

### Rendering, assets, offline

- Server-side rendering with `html/template` (contextual escaping), into a buffer: an error gives a 500 page with the request id (header `X-Request-Id`, repeated in the log). Every HTML template is parsed once at startup: an error stops the server. A page is then built on first use and the 64 last used are kept (`pageKept`, `internal/web/web.go`): a page is a template set of its own, with its copy of the layouts, of the components and of its module's fragments, and the 200 pages built together held more than 100 MiB per language. A page that left is built again in a few milliseconds (`TestPagesBuiltOnDemand`, `TestAddPagesChecksEveryTemplate`).
- The pages work **without JavaScript** (forms, POST then redirect). The script (`admin.js`, about 17 KiB compressed; `public.js`, about 3 KiB, whose pieces are listed in [web/public-site.md](web/public-site.md#pages)) adds confirmation through `<dialog>`, sorting and filtering of lists, local time, countdowns, copying, the JSON editor, the entity picker, showing passwords; since batch 133, the pop-up picker for every id field with the entity preview, the mission rewards editor, the command palette (`Ctrl+K`) and filters that follow typing; since batch 135, the same picker for image fields ([web/catalog.md](web/catalog.md)). The in-game pages have none.
- Assets of `internal/web/static/`: stylesheets concatenated per space (`admin`, `public`, `game`), content fingerprint in the name, gzip in memory, `Cache-Control: immutable`, ETag. Each sheet is served without its comments (`stripCSSComments`, `internal/web/assets.go`, embedded and `BF_WEB_DEV_DIR` modes alike): strings and unquoted `url(…)` are left alone, a `/*! … */` comment (a licence) is kept, a comment between two name characters becomes one space, and the lines it leaves blank are dropped; an unterminated comment is an error naming its line, so the bundle fails to build instead of serving a sheet the browser would cut short (`TestStripCSSComments`, `TestCSSBundlesWithoutComments`). Budgets: [below](#performance-budgets).
- No request to the outside; the fonts and icons are in the repository with their licences: Fira Sans, Fira Code, M PLUS 1 (SIL OFL 1.1, `static/fonts/OFL-*.txt`, Latin subsets from fontsource 5.3), Cormorant Garamond 600, 700 and 600 italic, the display face of the public site and, in one weight, of the admin's page titles (SIL OFL 1.1, `static/fonts/OFL-cormorant-garamond.txt`, Latin subset from `@fontsource/cormorant-garamond` 5.3.1, declared in `css/fonts-display.css`, which only the public bundle loads; `css/admin-fonts.css` declares the 600 for the admin), Lucide icons (ISC, `static/icons/LICENSE.txt`). The icons are copied into the page (nothing to load).
- Game images: read from the content (`BF_ASSETS_DIRS`), never embedded. The skin images that are present are announced by classes on `<html>` (`art-<key>`) and served under `/static/art/<key>.<ext>`; without them, the rendering stays entirely CSS. The inventory (`internal/web/gameart.go`): `base2` (background of the admin and in-game pages), `plate` (name frame, 9-slice), `elements` (element marks), and, for the public redesign, `stage` (battle backdrop `dungeon/dungeon_battle_80055.jpg`), `circle` and `circle-n` (summoning circles), `door` and `door-rare` (summon doors), `gem` and `star`. A sheet uses one only behind its class: `html.art-circle .x { background-image: url(/static/art/circle.png); }`; `TestArt` checks that each key of the inventory is used by a sheet. The keys no sheet used any more were removed with the public redesign: `base`, `panel`, `btn-red`, `btn-red-pressed`, `separator` and the three notice captions (`caption-notice`, `caption-credit`, `caption-terms`).

### Language of the admin

The admin is bilingual: **English by default, French kept**.

- **Choosing it**: `BF_WEB_ADMIN_LANG` (`en` by default, or `fr`) for everyone. A browser chooses its own with the language button of the account menu, also on the login page: `POST /lang` (fields `lang` and `next`) sets the cookie `bfadmin-lang` (`__Host-bfadmin-lang` over HTTPS; one year, `HttpOnly`, `SameSite=Strict`, `Secure` over HTTPS, as the session cookie), which wins over the setting, then goes back to the page (a site path only). The origin check applies as to every form, and the session's CSRF token when a session is open.
- **Texts**: English is written in the code and the templates, and is also the key of the catalogs (package `internal/i18n`, gettext style). Each package that owns texts has its own catalog under its own *domain*: it declares `var tr = i18n.Domain("…")` (for a webadmin module, its template namespace, also passed to `AddPages` and set as `Module.Domain`; for any other package, its path in the repository, such as `"internal/shop"` or `"cmd/bfserver"`, which holds a `/` that a namespace never does, so the two never clash; `admin` and `web` for the core), and embeds an `i18n_fr.json` next to its code (`{"English text": "Texte français"}`, sorted by key) that an `init` registers (`i18n.MustRegisterJSON("fr", string(tr), data)`). A lookup tries the package's domain, then the core's shared ones, `admin` (`internal/webadmin/i18n_fr.json`) and `web` (`internal/web/i18n_admin_fr.json`, layouts and components), so two packages never clash and a module can reuse the core's vocabulary. A text without an entry shows in English; `"Open##state"` tells apart two meanings inside one domain, the suffix never shows. `TestI18nCatalogs` (`cmd/bfserver`) checks that every msgid has a French text, that no entry is unused and that both texts have the same `fmt` verbs.
- **Templates**: an admin page is built per language (and per URL prefix), on first use, with text functions bound to that language and to the domain of its namespace; `{{tr "Delete %s?" .Name}}` gives the text in the language of the page (a catalog text as HTML, its arguments escaped as `{{.X}}`; any other string as plain data), `{{trs …}}` the same as a plain string (for `dict`), `{{trn .N "%d file" "%d files" .N}}` a plural, `{{lang}}` the code (`<html lang="{{lang}}">`, `{{num lang .N}}`), `{{range trParts "The file %s is published" .Name}}` cuts a text around its values so that the template formats them, `{{decode .Summary}}` shows a stored text. The public site and the in-game pages keep `{{t .Lang "key"}}` and their keyed catalogs.
- **Go**: `webadmin.Ctx` carries `Lang`, `T(msgid, args…)` (domain of the module that owns the route), `Text(msg)`, `Localize(err)` and `Decode(stored)`; `web.Page.Tr` looks up the core's domains. Packages without HTTP return `i18n.Msg` (`tr.M`, `tr.N`) or `*i18n.Error` (`tr.Errorf`); texts stored in the database go through `i18n.Encode` and `i18n.Decode` (a stored text names its domain: when a domain is renamed, a migration rewrites the admin tables, as `06122026_I18nDomainsEnglish` did for the French ones, and the former name goes into `legacyDomains` in `internal/i18n`, through which the journal, never rewritten, is read for one release); dates inside a sentence use `web.PlainDateTime(lang, t)` and `web.PlainDate(lang, t)`, or, in a package without a request language, the message arguments `i18n.Num`, `i18n.Pct`, `i18n.Date`, `i18n.DateTime`, `i18n.DayMonth`, formatted in the reader's language and kept by `i18n.Encode`. Logs, MCP tools and exports use English.
- **Tests**: the tests of the admin run in English, the default language, and assert the English texts; a test of French-specific behaviour (catalogs, plural forms, dates, the language switch) asks for French itself (`Config.Lang`, or the language cookie of its request). `BF_TEST_ADMIN_LANG=fr` renders the pages of `cmd/bfserver` in French (`lang_test.go` sets `webadmin.DefaultLang`), so that the crawl `TestAdminCrawl` can dump the French pages and compare them with a reference.

### Performance budgets

Enforced by Go tests: exceeding a budget breaks the suite. The budgets come from the plan (§ 2.5); those of the scripts are tighter since batch W14. Measurements of 2026-11-11 unless dated otherwise; the assets were measured again on 2026-12-20, as served (comments stripped, gzip at best compression).

| Embedded asset | Budget | Measurement |
|---|---|---|
| `admin.css` | 40 KiB compressed | 31.3 KiB (190,026 bytes raw; 2026-12-22, the whole redesign; 36.5 KiB before the workshop's rules left it) |
| `workshop.css` | 7 KiB compressed | 4.9 KiB (27,069 bytes raw; 2026-12-22), on top of `admin.css`, on the pages of the workshop only |
| `public.css` | 40 KiB compressed (raised for a while during the public redesign of December 2026; back to 40 once the comments were stripped from the served sheets) | 36.8 KiB (213,135 bytes raw; 2026-12-20: battle hero, week route, versus columns, gate cards, one sheet per page family; 30.3 KiB before the redesign) |
| `game.css` | 40 KiB compressed | 11.2 KiB (60,470 bytes raw; 2026-12-20) |
| `admin.js` | 22 KiB compressed | 16.8 KiB (2026-12-22; 21.7 KiB before the two files below were split from it) |
| `workshop.js`, `json-editor.js` | 7 KiB, 2 KiB compressed | 5.9 KiB, 1.1 KiB; imported by `admin.js` only on a page that has their fields (`<body data-js-…>`) |
| `public.js` | 3 KiB compressed (2 until the public redesign) | 2.9 KiB (2,970 bytes; 7,269 bytes raw; 2026-12-20: what it does is listed in [web/public-site.md](web/public-site.md#pages)) |
| in-game page scripts | none | none |
| fonts (woff2) | 380 KiB (330 until the public redesign, which adds Cormorant Garamond: three faces, 68 KiB) | 359.6 KiB (368,264 bytes; 2026-12-20) |

| Rendered page | Budget | Measurement |
|---|---|---|
| public site, each page | 60 KiB compressed | the heaviest, the gate `/gates/11960`: 16.9 KiB (273 KiB raw), out of 172 pages from the oracle's data (18 gates, 144 unit sheets) |
| public site home, from the cache | 50 ms | 13 µs in-process; 1 ms over HTTP on a Docker stack (19 ms on first render) |
| admin, each page (safeguard: the plan sets none) | 60 KiB compressed, 2 s | `/missions/vortex` 17.4 KiB; `/players` 7.8 KiB with 1,502 players; `/audit-log` 9.2 KiB with 1,200 lines |

On a Docker stack, real data and 2,000 players seeded:

- **Admin** (132 pages): the heaviest is `/gates/new`, 24.2 KiB compressed (296 KiB raw), 20 ms; the slowest, a mission sheet, 48 ms. Mission tree 8.2 KiB in 3.5 ms; player list 8.0 KiB in 5 ms; log 6.1 KiB in 1.4 ms.
- **Public site**: home 5.0 KiB; `/units` 4.7 KiB; `/week` 7.0 KiB; `/gates` 5.4 KiB; a unit sheet with its captures 5.2 KiB at most; `/bounty` with the ten example bounties 8.1 KiB (a hundred well-filled bounties stay within budget: `TestBountyBudget`). These figures predate the public redesign; measured again on 2026-12-20 on the redesign's test stack (oracle data, game art present, `curl -H 'Accept-Encoding: gzip'`), the page alone, without its style sheet, script, fonts or images: home 7.4 KiB (37,049 bytes raw), `/week` 7.1 KiB (41,742), `/gates` 6.4 KiB (61,331), `/units` 7.6 KiB, the unit page of 10017 5.7 KiB, the gate `/gates/11960` 16.9 KiB.
- Nothing exceeds a budget: nothing was fixed.

Tests: `TestAssetsBudgetsAndFingerprints` (`internal/web`); `TestPageBudgets`, `TestOraclePageBudgets`, `TestCachedPagesAreFast` (`internal/webpublic`); `TestPageBudgets` (`internal/webadmin/missions`, oracle data); `TestListBudget` (`internal/webadmin/players`); `TestAuditLogBudget` (`internal/webadmin`).

### Design system

Three looks share the class names: the in-game pages keep "the Summoner's grimoire" (gilded plates, gold rules, light titles with a dark outline); the public site and the admin have night teal and molten gold. The admin's own direction, "the command room" (December 2026), is flat: surfaces told apart by their tone, thin rules, gold for the main action and the selection only.

- **Sheets of the admin**, loaded after the shared ones: `admin-tokens.css` (colors), `admin-fonts.css`, `admin-theme.css` (the shared components restyled), `admin-shell.css` (menu, top bar, header band, sign-in), `admin-ui.css` (components of the admin only). A module whose pages need many rules nobody else uses keeps them in a bundle of its own (`cssBundles` in `internal/web/assets.go`), linked by the template `sheet` that one of its `_*.html` files defines: `workshop.css`. Loaded last, it wins a tie against `admin-theme.css`. `game.css` must not change with them: `TestGameCSSUnchanged` pins its hash.
- **Tokens**: only the files named `*tokens.css` create colors (a test checks it). `tokens.css` holds the grimoire and the common sizes; `admin-tokens.css` and `public-tokens.css` redefine the colors for their bundle. Dark only; `prefers-contrast: more` strengthens borders; `prefers-reduced-motion` turns off animations.
- **Type**: Cormorant Garamond 600 for the page title and nowhere else; Fira Sans 16 px for the rest, 13 px at least.
- **Place**: each task group has an accent (`--place-home`, `--place-players`…) and a scenery, in the header band only.
- **Contrasts**: WCAG, computed by tests (`TestAdminTokenContrast` for the admin: 4.5:1 for every text color on every surface, 3:1 for the borders of the fields).

**Buttons** (admin). One filled button per view: gold, the main action.

| Class | Role | Look |
|---|---|---|
| `btn-gold` | the main action: save, create, publish | filled gold |
| `btn-gold btn-sm` | adds a row or a small thing | tinted; filled when it is the only gold button of the page header and the page has no other |
| `btn-blue` | prepares: check, preview, filter, search | raised, outlined; filled gold when it is the action of the view (`btn-lg`, `btn-block`, sign-in, confirmation dialog, `.form-actions` without a gold button) |
| `btn-red` | deletes, stops | coral outline; filled in a dialog |
| `btn-ghost` | goes elsewhere, cancels | quiet outline |
| `btn-link` | minor action inside a text | link |

**Components of the admin** (`templates/components/base.html`, arguments above each template; Go types in `internal/web/components.go`):

| Template | Call | Use |
|---|---|---|
| `c-art` | `dict "src" "size" "icon" "alt" "tile"` | picture box; keeps its size without a picture |
| `c-entity` | `dict "name" "src" "size" "icon" "tile" "href" "element" "stars" "sub" "id"` | a unit, an item, a gate |
| `c-state` | `"draft"`, `"scheduled"`, `"live"`, `"ending"`, `"ended"`, `"fix"` | the six states, same words everywhere |
| `c-effect`, `c-effect-mini` | `dict "key" "note"`; key `now`, `login`, `launch`, `restart` | when players will see the change |
| `c-savebar` | `dict "effect" "note" "save" "op" "check" "cancel"` | last child of a form |
| `c-wizard` | `[]web.Step` | steps of a long creation |
| `c-checklist` | `[]web.Check` | what a publication still needs, "5 of 6" |
| `c-receipt` | `dict "text" "note" "undo" "csrf" "fields" "label"` | what was done, with Undo |
| `c-guide` | `dict "key" "name" "mood" "text"` | advice inside a page |
| `c-task` | `dict "href" "title" "text" "src" "icon"`, in `ul.tasks` | a thing to do, on the home page |
| `c-todo` | `web.Todo`, in `ul.todos` | what, why, by when, one action |
| `c-timeline` | `web.Timeline` | the weeks to come and their gaps |
| `c-readback` | `dict "title" "text" "lines" "end"` | the whole action in one sentence, or a few (`lines`); `end`: what follows, in small |
| `c-notification` | `dict "title" "text"` | a push notification as a phone shows it |

- **Shared components** (`components.css`, templates `c-…`): buttons, plate, panel, cards (unit by rarity, gate), state, rarity and element badges, messages, banners, notifications, breadcrumb, pagination, empty state, tables (dense, sortable, selection, action bar, cards at narrow width), forms (error under the field, error summary, switch, choice cards, date in server time, time slots, entity picker), ordered list, JSON editor, rate bars (width in SVG: no inline style), diffs, calendar, weekly matrix, tabs, dialog, phone frame, number tiles, countdown.
- **Gallery**: `/styleguide` in the admin shows each component, its variants and its states.
- **Public site**: its own direction since the public redesign of December 2026 (night teal and molten gold, a display serif, a battle on the home page): `public-tokens.css` redefines these tokens for the public bundle only, and leaves the other bundles alone. See [web/public-site.md](web/public-site.md#look-and-style-sheets-redesign-direction-d).

## Admin security

### Accounts and roles

| Action | Reader | Manager | Owner |
|---|---|---|---|
| Dashboard, players, content, configuration (read) | yes | yes | yes |
| Audit log | no | yes | yes |
| Edit players and content, import | no | yes | yes |
| Export a player | no | yes | yes |
| Delete a player, restart, purge the log | no | no | yes |
| Admin accounts, other people's sessions | no | no | yes |
| MCP keys (batch 131, [web/mcp.md](web/mcp.md)) | no | no | yes |
| Backups: settings and requests ([web/backups.md](web/backups.md)) | no | no | yes |

- Username: 3 to 32 characters `[A-Za-z0-9._-]`, unique regardless of case.
- An account is **never deleted**, only disabled (the audit keeps its references). Disabling closes its sessions.
- The **last active owner** can be neither disabled nor demoted; nobody disables their own account.
- **"Only an admin creates an admin"**: no sign-up route; creation only through `/accounts/new` (owner, re-authentication, CSRF, audit); `BF_WEB_ADMIN_PASSWORD` acts only on an empty table; the recovery command creates nothing; the token JSON API does not create accounts.

### Passwords

- PBKDF2-HMAC-SHA256, 16-byte salt, `BF_TRANSFER_PBKDF2_ITERATIONS` iterations (600,000 by default), in the format of the transfer codes.
- **Separate derivation queue**: one computation at a time, four waiting; beyond that, "the server is busy". Players' attempts do not block the admin, and vice versa.
- Policy (NIST 800-63B): 12 to 128 Unicode characters normalized to NFC, different from the username, absent from the embedded lists of common passwords: 10,000 of 12 characters or more, plus SecLists' `10k-most-common.txt` shared with the player accounts (SecLists, MIT license: `internal/adminauth/common-passwords.NOTICE`); no composition rule.
- Temporary password (creation, reset): 20 characters, shown only once, change forced; the same password cannot be reused.
- Changing one's password closes one's other sessions and renews the id of the current session.

### Sessions, CSRF, origin

- Cookie: 32 random bytes (base64url); only its SHA-256 digest is in the database. Over HTTPS `__Host-bfadmin` (`Secure`, `HttpOnly`, `SameSite=Strict`, `Path=/`); over HTTP on the loopback `bfadmin`. Over HTTPS, only the `__Host-` cookie is read (a cookie set over HTTP from the game port cannot replace it).
- **Loopback**: the requested host (`Host`) is `localhost`, `127.x` or `[::1]`, and the request carries no proxy header (`X-Forwarded-For`, `X-Forwarded-Proto`, `Forwarded`). A proxy that rewrites `Host` to the upstream address and serves the public over HTTP is therefore not mistaken for an SSH tunnel: cleartext login is rejected there (review 127). Nor is a proxy that adds no such header (a bare nginx `proxy_pass`): a request whose browser `Origin`, or `Referer` without `Origin`, names a host other than the loopback is not loopback either (ADMAUTH-1).
- Durations: 30 minutes of inactivity, 12 hours at most; `last_seen_at` written at most once per minute; expired sessions purged at each login.
- **Sensitive mode**: the password re-entered less than 10 minutes ago (login opens it). Required for admin accounts, purging the log, deleting or exporting a player, importing a bundle (overlay, gates), reverting to a version, restarting, cancelling a gift campaign and sending it to everyone, two-factor authentication. An account with two-factor authentication also re-enters its code. It renews the session id. A form sent without it is not carried out nor kept: the re-authentication page says so, and its Cancel goes back to the page of the form. Full list: [web/security.md](web/security.md).
- **Two-factor authentication (TOTP)**, optional per account, required of everyone with `BF_WEB_ADMIN_REQUIRE_TOTP=true`: activation by QR code or by typing the key, two-step login (password, then code), ten recovery codes, removal by the holder, by an owner or by the recovery command ([web/security.md](web/security.md)).
- Every write goes through POST: `http.CrossOriginProtection` (`Sec-Fetch-Site`, `Origin`; `BF_WEB_ADMIN_ORIGIN` as trusted origin), then the **session's CSRF token** (field `csrf` or header `X-CSRF-Token`), compared in constant time. A rejection is audited (`auth.csrf.reject`).
- Return addresses (`next`) are always paths of the site.

### Attempt limiting

- **Per address** (in memory, 4,096 addresses at most): 10 failures in 15 minutes block for 15 minutes; response 429 with `Retry-After`. The address is the peer's; in IPv6, it counts for its /64 network. A blocked address that keeps trying writes only one audit line. Behind a proxy, set `BF_WEB_TRUSTED_PROXIES` to read the real one (`X-Forwarded-For`: all its lines count, the rightmost one that is not a trusted proxy wins; for `X-Forwarded-Proto`, the last value). When Docker publishes the port without a proxy, all connections carry the address of the Docker network gateway: failed attempts then block login for everyone for 15 minutes, one more reason to keep listening on the loopback (SSH tunnel).
- **Per account**: increasing delay from the 4th failure (1, 2, 4… s, 30 at most), counted in memory per entered username, whether an account exists or not, and forgotten 15 minutes after the last failure (ADMAUTH-2); 15-minute lock at the 10th failure (in the database); never permanent; an owner lifts a lock. Re-authentication and the two-factor code count toward the same lock.
- **The lock only rejects those who failed** (review 127): the addresses that failed on this account less than 15 minutes ago, and the sessions whose re-authentication failed; after a failure of the two-factor code, all addresses (its failures come from someone who knows the password). A stranger who knows the username (`admin`) therefore no longer locks out the owner, who logs in from their address and lifts the lock by logging in. The lock can therefore be bypassed by someone who changes address: brute force stays bounded by the increasing delay, the derivation queue (about 10 attempts per second), the password policy and two-factor authentication.
- **No existence oracle**: the same message ("Identifiant ou mot de passe incorrect.") and the same duration (dummy derivation, same increasing delay) for an unknown username, a disabled or locked account, a wrong password.

### Audit log

Table `admin_audit_log`, append-only; purging entries older than N days (30 at least) is reserved for owners and is itself audited. Each line: date, actor (`admin`, `token`, `cli`, `system`; username, address), action, target, result (`ok`, `refused`, `error`), summary, before and after values in JSON (64 KiB at most), reason for a rejection. **Never** a password, token or digest: sensitive keys are masked (a test checks it). A login rejection for an unknown username does not write the entered text (a password typed in the wrong field), but `(unknown username xxxxxxxx)`, 8 characters of a salted digest that group the attempts with the same text (salt drawn at startup).

**Action codes** are English and follow one rule: `<module>.<object>.<verb>`, or `<module>.<verb>` when the target is the module's own item (`audit.export`, `players.delete`). The module words: `auth` (sign-in, sessions, two-factor), `accounts` (admin accounts), `audit`, `players`, `shop`, `gifts`, `bounties`, `gates`, `overlay`, `texts`, `themes`, `workshop`, `guild_raids`, `challenges`, `mcp`, `push`, `backups`, `server`, `public_site`, `content`. Examples: `auth.login`, `auth.two_factor.enable`, `accounts.role.update`, `players.gift.send`, `shop.offer.pause`, `gifts.campaign.deliver`, `overlay.rollback`, `mcp.tool.call`, `server.restart`. Target kinds are English nouns (`player`, `account`, `offer`, `campaign`, `file`, `workshop`, `audit_log`…); the server's own actors are `startup`, `server`, `full-import` (system) and `import-content` (command line). The before and after values use English snake_case keys; game data inside them (a workshop draft, the arguments of an MCP call) keeps its own names.

The Audit log page filters by actor, action or domain (`accounts`: `accounts.*`), target, result and period (days in the server's time zone), shows the detail with the differences, and exports to CSV (cells protected against formulas) or JSON; each export is audited (`audit.export`, with the filter in `after`). The export fields, in this order: `id`, `date`, `actor_kind`, `actor_id`, `actor`, `ip`, `action`, `target_kind`, `target_id`, `result`, `summary`, `error`, `before`, `after`.

**Before the English names** (release of 2026-12), the codes, kinds, server actors and JSON keys were French (`connexion`, `joueur.monnaies`, `boutique.offre.suspension`, target `joueur`, actor `démarrage`, `{"raison":…}`). The migration `06122026_AuditLogEnglish` (`internal/db/migration_audit.go`) rewrites the existing rows at the first start: by batches of 500 rows, each batch in one transaction, idempotent and restartable; a code, key or value it does not know stays as it is. For one release, the page and its exports still accept the former filter values (`?action=compte`, `?target_kind=joueur`, a saved link): `internal/audit/legacy_names.go` maps them when the request is read. Remove that table in the release after.

### Headers

| Header | Admin | Public site | In-game pages |
|---|---|---|---|
| `Content-Security-Policy` | `default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; form-action 'self'; frame-src 'self'; frame-ancestors 'none'; base-uri 'none'` | same without `connect-src` or `frame-src` | without script |
| `Cache-Control` | `no-store` | `public, max-age=60` | `no-cache` |
| `Referrer-Policy` | `same-origin` | `strict-origin-when-cross-origin` | `no-referrer` |
| `X-Frame-Options` | `DENY` | `DENY` | `DENY` |
| `Cross-Origin-Opener-Policy`, `-Resource-Policy` | `same-origin` | `same-origin`, `same-site` | — |
| `Strict-Transport-Security` | over HTTPS | over HTTPS | never (the WebView may stay on HTTP) |
| `X-Robots-Tag` | `noindex, nofollow` | `noindex` (by default) | `noindex` |

Plus `X-Content-Type-Options: nosniff` and `Permissions-Policy` everywhere. No inline script or style (a test checks it). The preview of the in-game pages in the admin (`/preview/game/…`) can be framed by the same origin only (`frame-ancestors 'self'`), without script or form.

## Database

Extension migration `09112026_AdminWeb` (tracked in `go_migration_status`, [internal/db/README.md](../internal/db/README.md)): all the tables of the web interface, created at once. Two-factor authentication adds `11112026_AdminTotp`: `admin_accounts.totp_last_step` and the table `admin_totp_recovery`. Bounties add `12112026_WebBounties`: the table `web_bounties`.

| Table | Batch |
|---|---|
| `admin_accounts`, `admin_sessions`, `admin_audit_log` | W1 |
| `admin_overlay_versions` | W3 |
| `web_content` | W9 |
| `admin_gift_campaigns`, `admin_gift_deliveries` | W10 |
| `shop_categories`, `shop_offers`, `shop_offer_periods`, `shop_player_counts`, `shop_purchases` (migration `14112026_Shop`) | B1 ([web/shop.md](web/shop.md#4-the-database)) |
| `admin_workshop_drafts`, `admin_workshop_files`, `admin_workshop_publications` (migration `16112026_Atelier`; named `admin_atelier_*` before `06122026_TablesEnglish`) | AT1, AT2 ([web/workshop.md](web/workshop.md#storage)) |

SQL in the SQLite dialect, fixed strings with `$n` parameters, translated for PostgreSQL ([postgresql.md](postgresql.md)). The C++ server's schema does not change (`TestMigrateSchemaMatchesOracle`).

## Faithful port and regression

- `BF_WEB_GAME_PAGES=false` and `BF_WEB_PUBLIC=false`: the game port answers byte for byte like the C++ server, `terms.htm` included. The admin (separate listener) and its tables touch no game response.
- Extensions of the web interface (details, switches and evidence: [intended-deviations.md](intended-deviations.md#extensions)):

| Extension | Content | Responses changed | Disabled by |
|---|---|---|---|
| X3 | in-game pages | `/bf/web/terms.htm` and its language variants, then, under `/bf/web/` and `//bf/web/`: `info/html/credit.html`, `notice/indexCtrl.php`, `contact`, `frontier_hunter/html/index.php`, `friend.php`, `slots/html/index.php`, `gacha/html/index.php` (drogon 404 before, except `terms.htm`) | `BF_WEB_GAME_PAGES=false` |
| X4 | public site | no existing response: new routes (`/`, `/status`, `/robots.txt`, `/week`…, known `/static/…` resources) | `BF_WEB_PUBLIC=false` |
| X6 | Vortex days, `server/vortex.json` (batch W6) | the Vortex permits, only if the file exists | delete the file, restart |
| X7, X30 | Frontier Hunter event in service, or events in turn each week (X30), `server/frontier_hunter.json` (batch W13) | the open row of `challenge_mst` and what depends on it, only if the file exists | delete the file, restart |
| X8 | original raids, `server/raids.json` (community data) | the route and boss battles of the described quests, and the boss-part loot at `RaidMissionEnd`, only if the file exists | delete the file, restart |
| X9 | units published to the client, `server/client_units.json` (community data) | the server's unit tables (rows of the file), the table versions announced by `Initialize` and the parts served under `/mst/`, only if the file exists | delete the file, restart (after removing the unit from players) |
| X17 | second file of published units and items, `server/client_units_workshop.json` (`server/client_units_atelier.json` before 2026-12-06, still read), validated with `client_units.json` as a single one (content-creation workshop, batches AT1 and AT2); root of the files published by the workshop added last to the content | like X9, only if the file exists; `/content/` also serves the files published by the workshop, only if it has published any | delete the file, restart (after removing this content from players) |
| X20 | dungeons and missions published to the client, `server/client_places.json` (content-creation workshop, batch AT6) | the tables `F_DUNGEON_MST`, `F_MISSION_MST` (and `F_LAND_MST`) announced by `Initialize` and their parts served under `/mst/`, with the server rows of the named places, only if the file exists; the dry-run validation of a hand-made battle against the proposed `mission_mst` (admin only) | delete the file, restart |
| X21 | raid quests, bosses and maps published to the client, `server/client_raids.json` (content-creation workshop, batch AT8b) | the tables `F_RAID_*` (never `F_RAID_BATTLE_GROUP_MST`) announced by `Initialize` and their parts served under `/mst/`, with the server rows of the named quests, bosses and maps, only if the file exists; `raids.json` (X8) validated against the proposed raid tables (admin only) | delete the file, restart |
| X10 | entries added to the unit archive, `archive` field of the same file (community data) | the units the server can give (grant, gift, gate or offer that names them), only if the file carries `archive`; the pools the game builds on its own do not change | remove `archive` or the file, restart (after removing these units from players) |

- Regression against the oracle: `BF_ACCOUNT_REMINDER=false BF_WEB_GAME_PAGES=false BF_WEB_PUBLIC=false`, empty overlay. Acceptance test of 2026-11-11: **999/999** in SQLite, in PostgreSQL and in S3; 998/999 with pages enabled, the only difference being `terms.htm` ([web/acceptance.md](web/acceptance.md)).

## Batch status

All batches are delivered. Final acceptance test of 2026-11-12: [web/acceptance.md](web/acceptance.md).

| Batch | Content | Document |
|---|---|---|
| W0 | study of the pages the client opens | not published |
| W1 | core: engine, design system, accounts, sessions, log | this document |
| W2 | game catalogue, search, operations shared with the token API | [web/catalog.md](web/catalog.md) |
| W3 | balance overlay: versions, import and export, controlled restart | [web/overlay.md](web/overlay.md) |
| W4, W5 | players; players' units | [web/players.md](web/players.md), [web/units.md](web/units.md) |
| W6 | missions, rules, hand-made battles, Vortex (X6), calendar | [web/missions.md](web/missions.md) |
| W7 | gates, pools, rates, rotation | [web/gates.md](web/gates.md) |
| W8 | events, Bazaar, login calendar | [web/events.md](web/events.md) |
| W9 | announcements, game links, page texts | [web/news.md](web/news.md) |
| W10 | gifts and bonuses, campaigns | [web/gifts.md](web/gifts.md) |
| W11 | in-game pages: the eight pages (extension X3, opened in batch W1) | [web/in-game-pages.md](web/in-game-pages.md) |
| W12 | complete public site (extension X4, opened in batch W1), unit battle animation | [web/public-site.md](web/public-site.md) |
| W13 | challenges, Frontier Hunter (X7), operations | [web/challenges.md](web/challenges.md) |
| W14 | hardening: security review and two-factor authentication, accessibility, budgets, complete browser suite, acceptance test | [web/security.md](web/security.md), [web/accessibility.md](web/accessibility.md), [web/acceptance.md](web/acceptance.md) |
| AT1 to AT4 | content-creation workshop: uploaded files, drafts, one-shot publication, X17; tokens and tickets (AT3), items and fix E41 (AT4); upcoming: units (AT5) | [web/workshop.md](web/workshop.md) |
| AT4b | workshop: synthesis recipe of an item (`recipe_mst`, building level through the double key of `town_facility_lv_mst`), MCP tools of the workshop (`workshop.read`, `workshop.write`), publication brought down from 31 s to a few seconds | [web/workshop.md](web/workshop.md), [web/mcp.md](web/mcp.md) |
| 135 | image picker on every image field of the admin; icon of an item or ticket sent with the workshop form | [web/catalog.md](web/catalog.md), [web/workshop.md](web/workshop.md) |
| T2, T3, T4 | seasonal themes: "Themes" module (served state, timeline with the game, links of a theme, "Themes" column of the Calendar, log, manual switch, forced reload) and creation (archive themes, files per slot, footer sprite sheet, composed home screen, export and import); MCP tools (`themes.read`, `themes.write`); service seen on the emulator (T5) | [web/themes.md](web/themes.md), [web/mcp.md](web/mcp.md) |
| N6 | push notifications: "Notifications" module (state, counters, subscribers, sending, unsubscription); MCP tools `push_state`, `player_push`, `push_send` | [web/notifications.md](web/notifications.md), [push-notifications.md](push-notifications.md) |
| B1, B2, B3 | shop managed by the admin: service (B1); "Shop" module and "Shop purchases" tab of a player's record (B2); player page `/bf/web/shop`, opened from the Account page (B3); upcoming: native bundles (B4), `--shop` patch (B5) | [web/shop.md](web/shop.md) |

## Known limits

The limits of each module are in its file; the ones an operator runs into are gathered here.

**Admin**
- The admin does not serve TLS itself: remote access goes through an SSH tunnel, a VPN or a TLS proxy ([Remote access](#remote-access)).
- When Docker publishes the port without a proxy, every connection carries the gateway address: failed attempts block login for everyone for 15 minutes ([Attempt limiting](#attempt-limiting)).
- **Scheduled gift campaigns** and **scheduled overlay changes** (extension X31) only go out if the web admin is enabled (`BF_WEB_ADMIN_LISTEN`): it is the admin that starts their schedulers. A change due while the server was stopped is written at the next start, late ([web/gifts.md](web/gifts.md), [operations.md](operations.md#6-web-admin-what-the-operator-must-know)).
- The metrics and the record of missing files belong to the process: with several instances, each admin only sees its own ([web/challenges.md](web/challenges.md#limits)).
- Challenges: forcing an occupied raid room closed and changing a ranking are not offered; a Frontier Gate reset is not rejected during an open battle (the page warns).
- Two-factor authentication: the login tickets and the key being activated are in memory (a restart between the two steps asks for the password again; with several instances, both steps must reach the same one); the server time must be right to within 30 seconds ([web/security.md](web/security.md#limits)).
- Gifts: finished campaigns are not purged and are not in the overlay export; "registered before or after" relies on the date of the device account, which a transfer changes ([web/gifts.md](web/gifts.md#limits)).
- Overlay: 50 versions kept per file (each file of `server/client_texts/` has its own). Beyond 16 MiB (32 for `server/client_texts.json`), a version keeps its hash without its content: no going back. A prepared import or return to a version stays 30 minutes in memory, and a dry run kept for scheduling two hours: a restart in the meantime means doing it again. A file changed by hand stops a scheduled change of it ([web/overlay.md](web/overlay.md#scheduled-changes-extension-x31)).
- Players: an online player can overwrite a write from the admin (the player page warns). The battle bars, the Grand Quest and the raid are read without being changed. Setting a level does not touch energy ([web/players.md](web/players.md)).
- Units: SP already spent (`fe_used_sp`) cannot be changed ([web/units.md](web/units.md)).
- Events: the rotation closes no dungeon (for that, a window in `rules.json`); during its week, the dungeons of the featured event stay open when a window on them or on their area closes them (extension X35). Changing the pool size shifts the coming weeks. Changing the id of a Bazaar offer resets the players' purchase limits ([web/events.md](web/events.md)).
- Times: the server lives in the time zone of `TZ` (UTC if empty or absent; time zone database embedded). The pages show the server time followed by the time zone abbreviation ("09/11/2026 09:00 CET"), and the browser time next to it; the admin date fields are entered in server time ([web/catalog.md](web/catalog.md)).
- Accessibility: audit done with axe-core, on Chromium only. No real screen reader has been listened to. Targets are 24 px in the dense admin tables (44 px on the in-game pages and on the public site on mobile). Text at 200 % in the WebView is emulated, not seen on the emulator ([web/accessibility.md](web/accessibility.md#what-remains)).

**What the game sees**
- Files read at startup (MST tables, rotations, `server/vortex.json`, `server/frontier_hunter.json`, `server/client_units.json`, game links) only take effect after a restart; `rules.json`, `server/raids.json` and hand-made battles are reloaded live ([web/overlay.md](web/overlay.md), [web/missions.md](web/missions.md#when-the-game-sees-it)).
- A window in `rules.json` rejects the start at once, but the client keeps its tile list until its next `PermitPlace` (login or end of battle): the tile stays listed until then ([web/acceptance.md](web/acceptance.md)).
- The tile of a hand-made battle in an always-open Vortex dungeon only appears after a restart ([web/missions.md](web/missions.md#when-the-game-sees-it)).
- Changing the Frontier Hunter event mid-week mixes the service of both events in the week's total ([web/challenges.md](web/challenges.md#event-in-service-extension-x7)). With events in turn (X30), the switch falls on Monday, but a quest begun before it and finished after it scores nothing.
- The client's Links screen reloads its downloaded table: a change to `banner_info_mst` does not show there ([web/news.md](web/news.md)).
- Gates: a changed name or price shows at the next game launch. A new gate or tile that the client tables would not know about needs a new version of those tables (batch W15, not done) ([web/gates.md](web/gates.md#when-the-game-sees-it)).
- `summonRotation.php` and `summonUnits.php` ignore `rules.json` and the Sandbox mode, like the C++ server.
- The title screen (News, Support) reads its copy of `url_mst` from the previous session: a changed link only shows there at the next game launch.

**In-game pages**
- No button of the Global client opens the contents of a gate or the referral page: these two pages are served, but cannot be seen in the game ([web/in-game-pages.md](web/in-game-pages.md)).
- Title screen: the terms page opened after the News page is shown enlarged and cut off on the right (minor defect from the acceptance test, not fixed).
- A page text saved in the admin appears in the game at most 30 seconds later.

**Public site**
- "Where to get it" does not cover: Frontier Hunter, Frontier Gate, laboratory, Grand Quest, raids, chest Mimics, daily wheel, Brave Slots, mystery chests, Summoner's Journal ([web/public-site.md](web/public-site.md)).
- Battle animation: avatars made of two sprite sheets have none. A fusion of the format (631 pieces) is rendered as a normal fusion. An attack wider than the stage is scaled down. Checked in Chromium, Firefox and WebKit, not on a real phone.

## Tests

- `BF_GO_COPY=1 scripts/go.sh test ./cmd/... ./internal/...`: engine (Markdown against XSS, contrasts, budgets, hashes, headers, rendering with no external resource or inline style, i18n), accounts (policy, lock, delay, per-address limiting, sessions and durations, forced change, re-authentication, roles, last owner, recovery, no secret in the logs, two-factor authentication: RFC 6238 vectors, two-step login, replay, recovery codes, removals), audit (masking, filters, truncation, purge), end-to-end admin over HTTP (forced change, CSRF, origin, roles, accounts, log, exports, sensitive mode, HTTP outside the loopback, HTTPS proxy, module registry), in-game pages, public site, server hook, variables.
- **Home page**: `internal/webadmin/todo_test.go` (every code of the queue in both languages, menu numbers, one filled button, viewer, empty page, holes of the four weeks).
- **Coming up** list of the home page: `TestDashboardUpcoming` (`internal/webadmin`: order, 14-day bound, ten lines and the count of the others, a module's lines hidden from an account that cannot open it, a module not delivered not asked), `TestUpcomingCampaigns` and `TestLoginCalendarDone` (`internal/admincore`), `TestUpcomingCampaigns` (`internal/webadmin/gifts`), `TestUpcomingLogin` (`internal/webadmin/events`: a calendar that starts again leaves the block).
- PostgreSQL ([postgresql.md](postgresql.md) § Tests): SQL inventory (`TestPostgresInventory`) and `-tags bfpgtest` on `internal/adminauth`, `internal/audit`, `internal/webadmin`, `internal/server`…
- Browser: `scripts/web-e2e.sh` (Playwright 1.55 in a container, `docker/e2e/`) on a fresh stack: public site and admin at 375, 768 and 1280 px, in-game pages at 320 × 464, login with the initial account, forced change, second owner, log, mobile menu, sign-out, no horizontal scrolling, axe-core (WCAG 2.2 AA) on the key pages. Screenshots in `data/web/screens/` (outside git).
- **Full suite**: `scripts/web-e2e-all.sh` runs every walkthrough (`docker/e2e/run.py`, `w2.py` to `w13.py`, `w12_admin.py`, `w14_security.py`, `w14_a11y.py`, `bounties.py`, `missions_open.py`, `themes.py`, `guild_raids.py`, `batch135.py` for the image fields, `journeys.py` for the guided journeys: home and menu, command palette and help, rotation, going live, workshop unit, Frontier Hunter), each on its own fresh stack.
  - For each walkthrough: the stack started with its variables (`BF_WEB_RESTART=true` for W3, W7 and W8, `BF_WEB_BASE_URL` for W12), its test data laid down with the server stopped, the walkthrough bounded by `BF_E2E_TIMEOUT` (900 s by default), then `down -v`. W6 runs twice, on either side of a restart.
  - Test data: `docker/e2e/seeds/w10.py` (three players) for W10 and the security walkthrough; for W4, W5, W13 and the accessibility audit, a copy of the oracle's database (SQLite backup made in its container, read-only for it), completed by `docker/e2e/seeds/w13.py` for W13. Without an oracle (`BF_E2E_ORACLE` empty or container stopped), W4, W5 and W13 are skipped.
  - The initial password of each stack is drawn at random, kept in memory and never written.
  - Output: a table (walkthrough, screenshots, failures, duration, code), copied into `data/web/screens/suite.txt`; the log of each walkthrough in `data/web/screens/logs/`. `scripts/web-e2e-all.sh w3 w13` runs only those; `--list` lists them.
  - Run in full on 2026-12-22: 22 walkthroughs, 685 screenshots, 0 failures, 24 minutes; the accessibility audit there covers 306 pages.
- **Accessibility**: `docker/e2e/w14_a11y.py`, method and findings in [web/accessibility.md](web/accessibility.md).
