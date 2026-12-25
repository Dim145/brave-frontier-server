# Web admin: news and content (batch W9)

The **News** section of the admin (`/news`, `/links`, `/pages`) manages what the game and the web pages show: the game's news posts (`news/posts.json`), their page and its stylesheet, the game links (`url_mst`) and Links (`banner_info_mst`), the page texts (`web_content`). Core: [docs/web.md](../web.md); files and versions: [overlay.md](overlay.md).

## What the game sees, and when

| Change | File or table | The game sees it |
|---|---|---|
| news post published, edited, withdrawn; page and stylesheet | `news/posts.json` (overlay, reloaded live) | at the next request: News page (title screen, home screen INFO, Menu) and data: page of `NoticeInfo` (raid world) |
| NEW badge | id of `NoticeInfo` in Initialize and UserInfo | at each player's **next login** (UpdateInfo does not carry `NoticeInfo`); it goes up when a post appears (publication or start), not when it is edited |
| game links | `server/mst/url_mst.json` (MST override) | after the **next restart** of the server (Initialize); the title screen (News, Support) reads its local copy of `url_mst`: at the **next launch** of the game |
| Links | `server/mst/banner_info_mst.json` (MST override) | sent in Initialize after a restart, but the Links screen rereads the downloaded table `F_BANNER_INFO_MST` (.dat), which wins: **visible only with a newly published version of this table (batch W15)** |
| page texts | table `web_content` | from the next request, for the pages that read them: in-game pages (batch W11) and public site (batch W12) |

## Pages

| Route | Permission | Role |
|---|---|---|
| `GET /news?show=live\|scheduled\|draft\|ended` | view | every announcement, drafts included, with its state (Draft, Scheduled, Live, Ending soon within 48 h, Ended, To fix), its picture, where it is shown, "Duplicate"; then visible posts (in the game's order, position in the page), scheduled, ended or set aside; NEW badge sent now and its appearance; size of the data: page; preview of what players see; export, import, versions |
| `GET /news/announce`, `POST` | content | "Announce something", see below |
| `/news/announce/{id}/what`, `/where`, `/when`, `/check`, `/done` | content | the steps of a draft; `POST …/publish`, `POST …/delete` |
| `GET /news/new` | content | sent to `/news/announce` with its query; `POST` still publishes in one go |
| `GET /news/{id}`, `POST` | view; content | one post: check, save, republish (turns NEW back on) |
| `POST /news/{id}/remove` | content | ends now (the post stays in the file); confirmation |
| `POST /news/{id}/delete` | content | removed from the file; confirmation |
| `GET /news/page`, `POST` | view; content | page title, "nothing new" text, stylesheet of the data: page ("Design stylesheet", "Fallback stylesheet") |
| `GET /news/export` | view | `posts.json` as is (audited: `overlay.export`) |
| `GET /news/preview/{key}/{game,data}` | view | preview in the phone frame (320 × 464): `actuel`, or the token of a draft |
| `GET /links`, `POST /links/game`, `POST /links/links` | view; content | game links; Links |
| `GET /pages`, `GET /pages/{key}?lang=`, `POST` | view; content | page texts, per language; free page (`/pages/new?slug=`); back to the default text |

Everything works without scripts (forms, POST then redirect); writes require the CSRF token. The module registers through `cmd/bfserver/web_news.go`.

## Announcing something

One journey for the three places: what, where, when, check, "And now?". The draft lives in the table `admin_announcements` (`internal/announce`, migration `22122026_Announcements`): it can be left and taken up again from the list, and nothing is online before "Publish", which writes `news/posts.json` through the overlay like the editor does. The game and the public site read the same file: they are one place. The push notification needs `players.write`; with a future start it is planned, sent at that time by the server (every 30 s, at most 6 hours late), moved when the start of the announcement is edited, cancelled when it is withdrawn or deleted.

The picture only identifies the announcement in the admin: the game's page and the public site show the text.

**Opening it from another page.** Nothing is written on a GET:

```
/news/announce?title=&text=&link=&image=<folder/name.png>&start=2026-12-24T18:00&end=2026-12-27T18:00
              &news=0&push=1&category=event|gift|server|raid|friend
              &model=maintenance|event|gate|gift    a text to start from
              &title_fr=&text_fr=                   the French version, optional
              &copy=<id of a published post>        "Duplicate", French included
```

Dates are in the server's time zone, or in UTC with a trailing `Z`. `link` is http, https or a path; it is added at the end of the text as "Read more". The page of the notifications takes `/notifications?title=&text=&category=&to=all|one&player=`.

The models fill in both versions, English and French, whatever the language of the admin. A title or a text given in the address replaces that of the model, and clears its French when no French comes with it.

"And now?" opens the next journey filled in: a gift with the title as its message, a notification with the same title and text, the calendar.

The checks of the last step are `announcement_review` ([diagnostics.md](diagnostics.md)).

### French version

The title, the text and the two lines of the notification each have an optional French version, folded under "French version (optional)" ("What" for the news, "Where" for the notification). Each player reads the language of their game; English is what everybody else reads, and what everybody reads when there is no French.

| Place | Shows the French when | To whom |
|---|---|---|
| News page of the game | the French title and the French text are written (the title alone, for an announcement without a text) | the player's language kept at their login, found through the Friend ID of the address; without one (title screen), English |
| data: page of `NoticeInfo` (raid world) | same | the language the client announces in `Initialize`, then the player's (extension [X40](../intended-deviations.md#x40-announcements-and-gift-campaigns-in-the-players-language-2026-12-25)) |
| Public site | same | the pages in French (`?lang=fr`, the cookie or the browser) |
| Notification | a French title **and** a French text exist: those of the notification, otherwise the French title and text of the announcement, cut like the English ones | the language kept for each player |

- **Never half of each.** A version that lacks its title or its text is kept in the draft, and nobody sees it: the page, or the notification, stays whole in English. The check says so, as a remark that does not hold the publication back (`announce.french_missing`, `announce.french_partial`), and only when players do play in French.
- The check shows both notifications side by side, and the preview of a post both pages (`?lang=fr`).
- The notification planned for later is written with its two versions when the announcement is published. Editing the post afterwards moves its date, not its words, as before.

## News posts

**Format**: the forge's `news/posts.json`, `page {title, css, empty}` and `posts [{id, title, body, html, start, end, priority, published}]`, with the optional French `title_fr`, `body_fr`, `html_fr`, UTC times `YYYY-MM-DD HH:MM:SS` (the admin enters and shows them in the server's time). The admin rewrites the whole file, atomically, through the overlay (version, audit `overlay.write`, optimistic concurrency: a file changed in the meantime is a conflict). It reads it strictly: an unknown key, a number as text or a second document send to expert mode, so as to lose nothing.

**French fields.** `title_fr`, `body_fr` and `html_fr` are left out of the file when they are empty: a file without French is written and read as before, byte for byte. The French is shown only when it covers everything the English has (`gmeboot.NewsPost.French`: title; body if there is a body; html if there is an html). `html_fr` passes the same checks as `html`. A server older than 2026-12-25 does not know these keys: it shows the English in the game, and its admin, which reads the file strictly, sends it to expert mode. Before going back to such a version, remove the French from the posts.

**Rendering (Q17)**: the body is in restricted Markdown (`internal/web`). The `html` field receives the fragment `<article><h2>titre</h2><p class="date">jour</p>corps rendu</article>` (`news.ArticleHTML`):
- the data: page of `NoticeInfo` shows it as is (the forge's behaviour, unchanged);
- the in-game page (`notice/indexCtrl.php`) recognises this exact fragment and shows only its rendered body, since its template already displays title and date (`gamePosts`, `cmd/bfserver/web.go`);
- hand-written HTML (expert mode, Q17) is still shown as is; the editor warns that saving replaces it.
- the validation of `news/posts.json` (`gmeboot.ValidateNewsPosts`, by the expert editor, the import and `contenus`) rejects what the module never produces, because the data: page has no CSP (batch 128, review 5-01): "</style" in the stylesheet; in a post's html, the elements `script`, `meta`, `base`, `iframe`, `frame`, `frameset`, `object`, `embed`, `applet`, `form`, `link`, `svg`, `math` and `plaintext`, the `on…` attributes, an attribute value in `javascript:` or `vbscript:` (entities decoded), and a fragment that does not end outside any tag, any comment and any stylesheet (the page concatenates the posts: the next one would close it). The whole file is rejected, with the reason. Links, images, styles and comments remain allowed; no post in service carried any of these patterns (production bundle of 14 November, overlay of `bf-dev`, examples in the docs: no post).

**Publication and badge.** A new post gets `published` = now; a future start schedules it. The NEW badge (id = 10000 + minutes since 2026-01-01 of the most recent appearance among the first 30 visible) goes up at `max(début, publication)`. Editing does not move it; "Republish" sets `published` back to now. Calculations in `internal/overlay/news.go`, compared with `internal/gme/boot` by the tests (`TestNewsLikeBoot`).

**Double preview.** "Check" keeps the proposed file in memory (30 minutes, tied to the account, read-use token) and shows, at the post's start if it is scheduled:
- the in-game page, rendered by the same code as the served page (`webgame.Pages.RenderNews` and `gamePosts`): `TestNewsPreviewLikeServed` checks byte-for-byte equality;
- the data: page, decoded from the URL that `NoticeInfo` would carry, served with its inline stylesheet under a separate CSP (`style-src 'unsafe-inline'`, no script, `sandbox`, `frame-ancestors 'self'`).

**Design stylesheet.** "Take the colours of this server's pages" (folded, expert) writes into `page.css` a stylesheet derived from `tokens.css` (read in the engine's `game.css` stylesheet: no colour originates in the module): night background, navy articles with gold borders, gold titles, blue links. Empty: the server's fallback stylesheet.

**Limits.** At most 30 visible posts (warning beyond); data: page of 2 MiB at most (the WebView refuses beyond: alert); badge at the next login only.

## Game links (`url_mst`, Q14)

| Field | Column | Kind | Opened by | Proposed |
|---|---|---|---|---|
| News `notice_url` | `cH0Kdchp` | relative path, required | WebView: title News, INFO, Menu | (served: `/bf/web/notice/indexCtrl.php`) |
| Credits `credit_url` | `iVgm9n6v` | relative path, required | WebView: Menu › Credits | (served) |
| Contact `contact_url` | `UMRh8tS2` | absolute address | WebView: Help › Contact Us; title Support | `<BF_WEB_BASE_URL>/bf/web/contact` (page of batch W11) |
| Transfer `transfer_site_url` | `Rf63vLu7` | absolute address | browser: transfer "Details" | `<BF_WEB_BASE_URL>/p/transfer` (batch W12) |
| Official site `official_site` | `ME4h3vDn` | absolute address | browser | `<BF_WEB_BASE_URL>/` |
| Referral `friend_refeer_url` | `R4Dk2FYs` | relative path | browser (no button in Global) | — |
| Gate contents `gacha_contents_url` | `qlO1kVZZ` | relative path | WebView of a gate's details | `/bf/web/gacha/html/index.php` (page of batch W11, [in-game-pages.md](in-game-pages.md)); empty, the WebView opens on the server root |

- Relative path: starts with "/" (the client prefixes it with its server's address, hence the `//`). Absolute address: `http(s)://hôte…`, 512 characters at most. The other columns of the row do not change.
- "Propose our addresses" fills the absolute addresses from `BF_WEB_BASE_URL` (disabled if it is empty: an absolute address cannot follow each client's host).
- File written: `{"format": 1, "table": "url_mst.json", "key": ["ut3nd0yV"], "rows": [whole row]}` (the key is not known to the forge: it is named). "Restore to the image" deletes the override.
- Out of reach (strings hard-coded in the client): the title screen's wiki, the fallback support, `terms.htm` (text `TERMS_AND_CONDITIONS_URL`).

## Links (`banner_info_mst`)

Name, address (external browser), image (a file the client already has), order, systems; adding a link (template row: the first of the table), removal. File: rows that differ from the image or are added to it (`rows`, key `oL71Fz3a` named), image rows removed (`delete`); nothing different: override deleted.

**Accepted and documented limit**: `BannerInfoMstResponse::readParam` empties the list then fills it; the `.dat` `F_BANNER_INFO_MST` (version 87), loaded at login after Initialize, wins. The override only shows on the Links screen with a newly published version of this table (batch W15, `.dat` encoder). The page says so at the top, and the overlay preview repeats it in the effects.

## Page texts (`web_content`)

| Group | Keys | Kind |
|---|---|---|
| Site | `site.name`, `site.tagline` (line); `site.discord_url`, `site.source_url` (address or empty); `site.indexing` (`true`, `false`) | simple value |
| Home | `home.hero`, `home.howto` | title and restricted Markdown |
| Pages | `page.terms` (the C++ server's AGPL notice stays displayed under the text), `page.credits`, `page.contact`, `page.friend`, `page.guide` (installation guide of the public site, batch W12), `page.transfer`, `page.slots`; free pages `page.<slug>` (`/p/<slug>`, 1 to 40 characters `a-z0-9-`) | title and restricted Markdown |
| Footer | `footer.disclaimer` | line |

- Default texts embedded in English and in French (`texts.go`); with no row in the database, the page takes the default text (English if the language has none); a free page has no default.
- Reading for batches W11 and W12: `news.NewTexts(db, nil).Get(ctx, clé, langue)` returns the text in service (`Stored`: written in the database).
- Writing and reset to default audited in the same transaction: `texts.update`, `texts.reset` (before and after in JSON).
- Full import and export: section `records.web_content` of the envelope (`overlay.Service.RegisterRecords`, when the module is mounted): `[{key, lang, title, body, updated_at}]`, texts in the database only; an import writes or replaces those it gives and keeps the others; key, language and value checked as in the form.

## Code

| File | Role |
|---|---|
| `internal/overlay/news.go` | `posts.json` (strict reading, writing), visible posts, state, badge, in-game page at a given instant (rules of `gme/boot`); link tables as the next startup will read them and the override that makes them the intended table (`LinksTable`, `LinksChange`, `LinksImageRows`); effects shown by `Validate` |
| `internal/webadmin/news/` | the module: `news.go` (routes, shared pages), `posts.go` (posts, page, export, previews), `article.go` (rendering, design stylesheet, drafts), `links.go`, `texts.go`, templates |
| `cmd/bfserver/web_news.go` | registration; overlay of the "Overlay" module read when mounting; preview of the in-game page; bodies of the posts written by the admin for the served page |
| small touch-ups | `internal/webgame/webgame.go` (`RenderNews`), `cmd/bfserver/web.go` (`gamePosts`, in-game pages passed to the modules: `WebModuleDeps.Game`) |

## ISO and regression

The admin only writes to the overlay and to `web_content`; the server itself reloads `posts.json`. Empty overlay: nothing changes. A post written by the admin changes the `notice/indexCtrl.php` page (extension X3, in-game pages) and `NoticeInfo` as a hand-written `posts.json` would.

Regression of the batch (stack `bf-w9` on SQLite, `BF_ACCOUNT_REMINDER=false BF_WEB_GAME_PAGES=false BF_WEB_PUBLIC=false`, admin disabled, empty overlay, test bench `data/diff/w9/` outside git): **bfdiff 999/999**, 0 differences, 0 errors (phase 0 corpus, new account, frame, batches L1 to L8, cross-checks).

## Tests

- `internal/overlay`: `TestNewsLikeBoot` (identical re-reading, same verdict as the server, same posts, order, badge and data: page as `gme/boot` at six instants, strict reading), `TestNewsEffects`, `TestLinksTables` (overrides accepted by the forge, back to the image, `groups` mode rejected by the forms).
- `internal/webadmin/news`: lifecycle of a post (check, double preview, another account's draft rejected, publish, edit, republish, conflict, field errors, schedule, withdraw, delete, audited export), design stylesheet, links and Links (errors, proposed addresses, back to the image), texts (defaults, writing, preview, free page, back to default, audit, `web_content` section), roles, fragment rendering.
- `cmd/bfserver`: `TestNewsPreviewLikeServed`, preview and served page equal byte for byte.
- French version: `internal/announce` (`TestFrenchNotification`, `TestFrenchMissing`, `TestFrenchPublished`), `internal/gme/boot` (`TestNewsInThePlayersLanguage`), `internal/gme/handlers/boot` (`TestNoticeInThePlayersLanguage`), `cmd/bfserver` (`TestGameNewsInFrench`), `internal/webpublic` (`TestNewsInFrench`), `internal/webadmin/news` (`TestAnnounceInFrench`, `TestFrenchChecks`, `TestPostWithoutFrench`), `internal/diag` (`TestFrenchReview`), `internal/mcpadmin` (`TestFrenchTools`), `internal/db` (`TestMigrateFrenchTexts`, `TestPostgresMigrateFrenchTexts`).
- PostgreSQL: `TestPostgresInventory` (`web_content` queries included) and `-tags bfpgtest` on `internal/webadmin/news` and `internal/overlay`.
- Browser: `docker/e2e/w9.py` (`BF_E2E_SCRIPT=docker/e2e/w9.py scripts/web-e2e.sh bf-w9_default`): post created, checked (double preview), published, then read in the News page served by the game port at 320 × 464 (title once, Markdown rendered, no scrolling at 320 or 300 px); design stylesheet; links written (pending restart); texts; 768 and 375 px; axe-core. Screenshots `data/web/screens/w9-*`.
