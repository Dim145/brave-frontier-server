# In-game pages (batch W11)

The pages the client opens in its WebView (or, for referrals, in the browser), served by `bfserver` on the game port. Core: [docs/web.md](../web.md); texts and links: [news.md](news.md).

## Pages

Each path exists under `/bf/web/…` and under `//bf/web/…` (the client prefixes relative paths with an address that ends in "/"). Exact routes, `GET` and `HEAD` only, case-insensitive except `terms.htm`.

| Path under `/bf/web/` | Page | Opened by | Parameters read | Editable text |
|---|---|---|---|---|
| `notice/indexCtrl.php` | visible announcements from `news/posts.json`, in French for a player whose game is in French when they have a [French version](news.md#french-version) | News on the title screen, INFO on the home screen, Menu | `friendId` (language only) | title and "nothing new" text of `posts.json` |
| `info/html/credit.html` | credits, licences, "Your Friend ID" | Menu › Credits | `friendId` | `page.credits` |
| `terms.htm` | server rules, then the AGPL notice of the C++ server | Terms on the title screen; acceptance box of the first launch | none | `page.terms` |
| `contact` | contact methods, Discord button, reminder of what the client sent | Help › Contact Us and Support on the title screen, **after overriding `contact_url`** | `friendId` or `player_id`, `handle_name`, `model` | `page.contact`, `site.discord_url` |
| `frontier_hunter/html/index.php` | list of Frontier Hunter rewards | Frontier Hunter hall, Reward List | `frohunId`, `frohunInfo`, `friendId` | — |
| `friend.php` | the player's Friend ID, how to add a friend | external browser (no button in the Global client) | `friend_id` or `friendId` | `page.friend` |
| `slots/html/index.php` | Brave Slots rules and prize table | slot machine, help | `friendId` | `page.slots` |
| `gacha/html/index.php` | units and rates of a gate | gate details, **if `gacha_contents_url` is filled in** | `gachaInfo` or `gate`, `friendId` | — |

- `terms.htm` also answers under `/bf/web_th/`, `/bf/web_id/`, `/bf/web_es/` and `/bf/web_pt/`: the client picks this directory according to the game language; the page is the same, in the directory's language when the pages have it (none today: English).
- **Language** (batch B4 of multilingual support, [X14](../intended-deviations.md#x14-player-language-in-game-pages-in-their-language-multilingual-batch-b4-2026-11-13)): the page follows the player's language that the server kept at their `Initialize`, found through the Friend ID in the address (`friendId`, `friend_id` or `player_id`); otherwise English. The pages have English and French: i18n catalogue (titles, "Close"), editable texts in the language (otherwise their English version). The title and the empty text of `posts.json` apply in English only.
- **Since batch 104 (2026-11-14)**: the texts that used to be hard-coded are in the catalogue, in English and French. This covers Frontier Hunter, Brave Slots, the contents of a gate, Contact, Friend, `terms.htm` and the shared footer; the "Account" page too.
  - The French comes from `textes_serveur_fr.tsv` (batch 102; `server_texts_fr.tsv` in the bundles built since 2026-12-06).
  - `web.Parts` splits a catalogue text around its `%s`: the template puts its values there in bold or as a link.
  - In French, numbers and dates follow the language ("1 000 000 Zel", "30 nov.").
  - In English, every page is byte-for-byte identical: 164 renderings compared before and after.
  - Two texts stay in English, for lack of a line in the file: `game.hunter.tabs` and `game.hunter.places.below`. Two names stay hard-coded: "Brave Frontier Offline Mod" and "MVP".
  - The Account page follows the kept language of the player of its token (`gme.PlayerLanguage`).
- Any other path under `/bf/web/` keeps the C++ server's response (content file, or drogon's 404). The Account page (`/bf/web/account`) is not affected.
- All pages use the `game` layout: title plate, content, **Close** button (`bfcall://closewebview`), footer (server name `site.name`, disclaimer `footer.disclaimer`, link `site.source_url` if it is filled in).
- Two pages have no Close button:
  - `terms.htm` always opens in the client's "Terms and Conditions" window, which has its own buttons (Close, or the checkbox and acceptance buttons of the first launch): a second Close in the page duplicated it there (seen on the emulator, screenshot `web-02-titre-terms-avant.png`);
  - `friend.php` opens in the browser, where the `bfcall://` bridge does not exist.
- No script, no cookie, no form. Headers of the "game" space ([web.md](../web.md) § Headers).

### Parameters

No parameter is trusted: they only serve for display, as escaped text.

- `friendId`, `player_id`, `friend_id`: digits only, 20 at most; otherwise ignored.
- `handle_name`, `model`: control characters removed, 40 and 60 characters at most.
- `frohunId`: the event; unknown or missing, the current event.
- `frohunInfo`: `1` the ranking, `2` the points, `3` the Hunter Rank ladder; any other value, the ranking.
- The Friend ID received is shown on the credits, contact and referral pages, and repeated in the footer on Frontier Hunter, Brave Slots and the gate page.
- The announcements page shows no parameter: its preview in the admin stays equal to the served page (`TestNewsPreviewLikeServed`).

## Content

### Frontier Hunter

Data: the `challenge_*` tables that Initialize sends, for the requested event. Three tabs, as links (no script).

- **Ranking** (`frohunInfo=1`):
  - the current investigation week (from Monday 00:00 UTC to the following Monday) and the day it can be claimed;
  - the overall ranking by range of places: every row that contains the place is paid, the gains add up, as when claiming (`ClaimRankRewards`);
  - the "lucky" places (111, 222…), grouped when they share the same reward;
  - the MVP awards: one per quest (best battle) and the week's totals.
- **Points** (`frohunInfo=2`): per quest, the points rewards in score order.
- **Hunter Rank** (`frohunInfo=3`, our tab): the reward of each Hunter Rank (239 rows).

A duplicate row in the table (events 48, 83, 91) is shown only once. The names come from the catalogue.

### Brave Slots

The `page.slots` text, the cost of a pull and the medals given (server constants), then the prize table from the `brave_slots.json` archive by tier (Jackpot, Super rare, Rare, Common), with the chance of each prize for one pull: its weight over the total. Only the prizes the server draws are listed (same filter as `LoadBraveSlotArchive`).

### Contents of a gate

The client opens `phpUrl + url_mst.gacha_contents_url` with `gachaInfo`. The page is therefore only reached if this link is **`/bf/web/gacha/html/index.php`** ("News" › Game links, then restart). Empty, as in our data, the client opens the server root: home of the public site, or 404 of the C++ server.

- `gachaInfo` = base64 of the AES-128-ECB of `<gate id>@<detail id>@<Unix time>`, key `Zy3MDURw` (a client constant: it proves nothing, it picks the gate shown). The "+" of the base64, which the client does not encode, is restored.
- Recognised gate: shares by rarity (gauges), then the units of each rarity and their chance, collapsible. These are the catalogue rates ([catalog.md](catalog.md)), those of `summonUnits.php`.
- Unknown gate, unreadable or missing `gachaInfo`: the list of gates that have a pool, as `?gate=<id>` links. A gate the game hides (neither on the rail nor in rotation, or closed by a window of `rules.json`: `catalog.GateState.Visible`) is not listed. Off the rail and the rotation (a ticket gate), its page is still served to whoever names it (`GateRef.Hidden`); closed by a window of `rules.json` (a scheduled release), it is treated as unknown, as the public site hides it (batch 128, review 5-05).

### Contact Us on the client

`contact_url` is an absolute address, sent in Initialize:

1. start with `BF_WEB_BASE_URL` (for example `http://10.0.2.2:9960` for the emulator);
2. "News" › Game links: "Suggest our addresses", or write `<address>/bf/web/contact`;
3. restart the server; the title screen (Support) only sees it at the next launch of the game.

## Switch and ISO

- `BF_WEB_GAME_PAGES=false`: none of these routes exists; the game port answers like the C++ server, byte for byte (drogon's 404 of 572 bytes; `terms.htm`: the 322 bytes of the AGPL notice).
- Enabled, the changed responses are those of extension X3: these paths, 404 before except `terms.htm`.
- The pages only read data already loaded (Initialize tables, catalogue, archive), `web_content` and, since batch B4, the player's kept language (`player_languages`, written by `Initialize`, X14): no write, no game response changed. The language of a Friend ID is kept 30 seconds, like the texts. The table keeps 4,096 of them; when full, it first drops its expired entries, then everything if it is still full: made-up Friend IDs no longer freeze it, which made every page reload the database (batch 128, review 5-07).
- The `web_content` texts are kept 30 seconds by the served page (`cachedTexts`, batch W14: an anonymous loop on a page does not make one SQL query per text): a text saved in the admin appears in the game at most 30 seconds later. The admin preview always reloads the database.

## Code

| File | Role |
|---|---|
| `internal/webgame/webgame.go` | routes, shared rendering, admin previews (the eight pages) |
| `internal/webgame/texts.go` | editable and fallback texts, parameter cleaning, contact |
| `internal/webgame/hunter.go`, `slots.go`, `gate.go` | display models; decoding of `gachaInfo` |
| `internal/webgame/templates/` | one page per file; `_parts.html`: Close, footer, Friend ID, rewards |
| `internal/web/templates/layouts/game.html`, `static/css/game.css` | `game` layout: overridable `game-close` and `game-foot` blocks, page styles |
| `cmd/bfserver/web_game.go` | sources: `web_content`, Frontier Hunter tables, Brave Slots archive, catalogue |

`webgame.Config` receives its sources as functions (`Texts`, `Hunter`, `Slots`, `Gate`, `GateList`): a missing source gives a page that says so, never an error.

## Checks

- Go tests: `internal/webgame` (routes and `//` forms, each page with and without parameters, escaping, headers, methods, fallback texts, missing sources, `gachaInfo`) and, through the server, the C++ server's responses with the switch off (`server_test.go`).
- Browser: `BF_E2E_SCRIPT=docker/e2e/w11.py BF_E2E_ADMIN_PASSWORD=x scripts/web-e2e.sh bf-w11_default`: each page at 320 × 464, tabs and list followed by clicking, no horizontal scroll at 320 or 300 px, 44 px targets, axe-core, terms in the 320 × 280 box. Screenshots `data/web/screens/w11-*`.
- bfdiff: test bench `data/diff/w11/` (outside git, copy of `data/diff/fb/`), stack `bf-w11` on SQLite, admin disabled:
  - switches off (`BF_ACCOUNT_REMINDER=false BF_WEB_PUBLIC=false BF_WEB_GAME_PAGES=false`): **999/999**, 0 differences, 0 errors;
  - pages enabled (`BF_WEB_GAME_PAGES` by default, the other two off): 998/999; the only difference is step #016 `/bf/web/terms.htm` of the frame.
- Emulator (APK `--accounts`, Ada account, bf-dev stack), screenshots `data/emu/screens/web-*.png` and logcat lines `BFWebView: Showing webview`:

| Screen | Address opened | Screenshot |
|---|---|---|
| title, News | `//bf/web/notice/indexCtrl.php?os=2` | `web-01-titre-news.png` |
| title, Terms & Conditions | `/bf/web/terms.htm` | `web-02-titre-terms.png` |
| home, INFO | `//bf/web/notice/indexCtrl.php?friendId=271828182&os=2` | `web-06-accueil-info.png` |
| Menu › Credits | `//bf/web/info/html/credit.html?friendId=271828182&os=2` | `web-09-menu-credits.png` |
| Help › Contact Us (`contact_url` overridden) | `/bf/web/contact?contact_id=&model=sdk_gphone64_arm64_android16&handle_name=Ada&player_id=271828182&friendId=271828182&os=2` | `web-11-aide-contact.png` |

  - the page's Close button closes the WebView (`web-12-apres-close.png`: back to the Help screen);
  - a published announcement lights **NEW** on INFO at the next login (`web-05-accueil.png`), and opening it turns it off (`web-07-accueil-apres-info.png`);
  - the WebView takes about ten seconds to paint its first page on the emulator: a screenshot taken too early is black;
  - not reached that day: Frontier Hunter hall and Brave Slots, gate details, acceptance box of the first launch (same page and same window as Terms on the title screen).

- Acceptance test of 2026-11-12 (acceptance test stack, [acceptance.md](acceptance.md), screenshots `data/web/screens/recette-06-*`):
  - Frontier Hunter hall, Reward List: `//bf/web/frontier_hunter/html/index.php?friendId=…&os=2&frohunId=97&frohunInfo=1`, then `frohunInfo=2`; with extension X7, `frohunId=60`;
  - Brave Slots (home › Rewards › Slots, "View Prizes"): `//bf/web/slots/html/index.php?friendId=…&os=2`;
  - the Ada account reaches these screens at level 8, after the introduction dialogues of Randall and the Survey Office;
  - gate details: still no button in the client, even with `gacha_contents_url` filled in; the page is checked outside the client;
  - minor defect: the terms page opened after the News page, in the same title-screen session, is shown enlarged and cut off on the right.
