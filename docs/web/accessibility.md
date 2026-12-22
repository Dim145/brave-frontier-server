# Web interface accessibility (batch W14)

Audit of the three areas of the web interface ([../web.md](../web.md)): the admin, the public site and the in-game pages (WebView of 320 × 464).

- **Target**: WCAG 2.2, level AA.
- **Date**: 2026-11-11.
- **Result**: 205 pages audited, no axe-core violation and no error after fixes; 14 interactions out of 14 checked.
- **Redesigned admin** (2026-12-22, admin, public site and in-game pages on a copy of a player database): 306 pages audited, no axe-core violation and no error. Fixed on the way: tabs of the announcements wider than the page at 320 px, figures of a player card at 320 px, phone preview of the summon tiles not reachable by keyboard, heading levels of the mission window rule and of the Frontier Hunter event, field written twice in the bounty form.
- **Not done**: no pass with a real screen reader. See [What remains](#what-remains).

## Method

The audit is a Playwright run, `docker/e2e/w14_a11y.py`, that can be replayed:

```bash
scripts/web-e2e-all.sh w14-a11y          # fresh stack, the oracle's player database, report
```

It also runs through `scripts/web-e2e.sh` on a stack that is already up (`BF_E2E_SCRIPT=docker/e2e/w14_a11y.py`, `BF_E2E_ONLY=admin`, `public` or `game` for a single area). The full report, page by page, is `data/web/screens/w14-a11y-report.json` (outside git). Since the bounties, the admin area runs first: it enables the `/bounty` page (disabled on a fresh stack) and imports three bounties, which the public site audit then finds through its links; with `BF_E2E_ONLY=public`, `/bounty` is therefore not audited.

**Which pages.** The audit follows the links of each area and keeps one example per address shape (`/players/{id}`, `/gates/{n}`, a tab…), three at most per path. So each admin module is covered by its real pages, with no list to keep up to date. The in-game pages start from the ten addresses the client opens, then from their links (tabs, detail of a gate). The public site is followed in English and in French; its not-found pages (a malformed path under one of its prefixes, such as `/units/…`, `/gates/…`, `/p/…`) are audited too. A path outside the site's prefixes keeps the response of the origin server and is not audited ([public-site.md](public-site.md#pages), "Routing on the game port").

**What is checked on each page.**

| Check | How | Criteria |
|---|---|---|
| Automatic rules | axe-core 4.10.3, rules `wcag2a`, `wcag2aa`, `wcag21a`, `wcag21aa`, `wcag22aa`; the "best practices" are recorded separately. A target named too small (2.5.8) is measured again at the middle of the window: a sticky save bar can cut it at the position where the page happens to be | contrast 1.4.3, names and roles 4.1.2, targets 2.5.8… |
| Structure | language, page title, a single `h1`, heading levels without a skip, a single `<main>`, skip link, images without `alt`, fields without a name, field in error without a linked message, tables without headers, scrolling regions without keyboard access or without a name, duplicate `id`, ARIA references to a missing `id` | 1.1.1, 1.3.1, 2.4.1, 2.4.2, 3.1.1, 3.3.1, 3.3.2, 4.1.2 |
| Keyboard | the Tab key followed to the end: skip link first, focus indicator (on the element, on its card, or inside the frame of a preview), focus entirely hidden by a sticky bar, trap | 2.1.1, 2.1.2, 2.4.3, 2.4.7, 2.4.11 |
| Reduced width | 320 px, then 640 px (a 200% zoom on 1280 px): no horizontal scrolling, no content cut off outside a scrolling region | 1.4.4, 1.4.10 |
| Reduced motion | `prefers-reduced-motion: reduce`: no animation or transition longer than 50 ms | 2.3.3 |

**In addition.**

- In-game pages: at 320 × 464 and at 300 px wide, then with text enlarged to 200% (base size doubled, width kept: Android's text size setting in a WebView).
- Admin at 375 px: axe and structure on one page per section, open menu included.
- Interactions: mobile menu and confirmation dialog (opening with the keyboard, focus inside, Tab staying inside, Escape, focus returned to the button); rejected login, rejected password, rejected module form (message in an alert region, field marked `aria-invalid`, message linked by `aria-describedby`, focus on the faulty field).

**Levels.** An axe violation, of any impact, or an "error" finding makes the run fail. A "notice" asks for a look, without making it fail.

**Limits of the tool.**

- A single engine, Chromium.
- It reads what the browser exposes to screen readers (names, roles, headings, regions), not what a screen reader says about it.
- It does not submit every form in error: three are.
- The contrast of non-text elements (field borders, focus ring) is not measured in the page. It depends on the colour tokens, computed by a Go test (`internal/web`).

## Summary

| Area | Pages audited | On the first pass | After fixes |
|---|---|---|---|
| In-game pages | 12 | 1 error (text at 200%) | no axe violation, no error |
| Public site | 42 | 11 errors on 9 pages | no axe violation, no error |
| Admin | 151 | 7 axe violations on 4 pages; overflows at 320 px on 16 pages; focus hidden 34 times; 12 other errors (JSON editors, scrolling blocks, headings, ARIA reference) | no axe violation, no error |

Interactions: 14 out of 14 passed (mobile menu, confirmation dialog, rejected login, rejected password, rejected module form).

The first pass of the admin was done with no players in the database (132 pages); the last one, on the oracle's player database. The figures of the first pass are given once the tool's false positives, fixed since, are removed: a date field taken for a keyboard trap (Tab moves from one segment to the next), a preview frame judged to have no focus indicator (the indicator is inside the frame), the focus placed on opening by a field, a `hidden` field judged to have no name.

## Findings and fixes

Severity: **blocking** (a function is out of reach), **major** (an AA criterion is not met), **minor** (inconvenience, or internal page).

### Perceivable

| # | Finding | Criterion | Severity | Fix |
|---|---|---|---|---|
| 1 | Public site, `/`, `/week` and `/gates` at 320 px: the percentage of a gate's rates is cut off at the edge of the card | 1.4.10 | major | the gauge gives way to the text (`.rate-bar`, minimum width of 1 rem instead of 80 px) |
| 2 | In-game pages, detail of a gate, text at 200%: horizontal scrolling of 57 px (row of rates, header of a group of units) | 1.4.4 | major | the row of rates wraps, the percentage moves below; the width reserved for the label is capped at 40%; the header of a group wraps (`game.css`) |
| 3 | Public site, `/units` in French at 320 px: horizontal scrolling of 31 px, the footer of the filters (sort, "Apply", "Reset") does not fit | 1.4.10 | major | the form column follows its width (`minmax(0, 1fr)`), the footer wraps |
| 4 | Admin at 320 px, 9 pages: date field and its "UTC" suffix wider than the page, by 3 to 40 px (calendar, Vortex, window of a rule, login campaign, announcement, gift) | 1.4.10 | major | `min-width: 0` on `.field`, `.input-group` and `fieldset`: the field shrinks instead of pushing the page |
| 5 | Admin at 320 px, 5 pages: path of an overlay file as a link, unbreakable, 2 to 20 px too wide (gates, rotation, tiles, tickets) | 1.4.10 | major | `overflow-wrap: anywhere` on monospace links and on `code` |
| 6 | Forced password change at 320 px: the card overflows by 11 px | 1.4.10 | major | the column of the bare page follows the window (`.bare-main`) |
| 7 | `h3` heading right after the `h1`: empty state of `/news` (public site), of `/overlay/versions` and of a player's log | 1.3.1 | minor | the heading of an empty state becomes a paragraph (`c-empty`, `.empty-title`): it no longer creates a level in the page outline, for the 66 uses of the component in the three areas |
| 8 | Entity picker: the muted text of the selected option is at 4.41:1 | 1.4.3 | major | muted text, lighter, on the background of the selected or hovered option |
| 9 | Confirmation dialog: an empty text field without a name appears in every dialog, whereas it only serves confirmations that must be typed back. The `hidden` attribute was undone by the `display` of the `.field` component | 1.3.1, 4.1.2 | major | `[hidden] { display: none !important; }` in the base stylesheet. Also fixes the "Read the JSON" button, visible without JavaScript although it does nothing there |

### Operable

| # | Finding | Criterion | Severity | Fix |
|---|---|---|---|---|
| 10 | Admin: the focus brought on screen by Tab ends up entirely under the top bar (table sort buttons, 18 cases) or under the sticky action bar of a long form (16 cases) | 2.4.11 | major | `scroll-padding` on the page: 4.5 rem at the top, 6.5 rem at the bottom |
| 11 | JSON editors: Tab inserts two spaces, and the keyboard exit (Escape) was only stated on the overlay editor, not on the hand-made battles, the overlay import or the gates import | 2.1.2 | major | the script places the help next to each editor and links it by `aria-describedby` |
| 12 | Calendar: stacked gate links 17 px high | 2.5.8 | major | 24 px (`.link-lines`) |
| 13 | Site texts (`/pages/<key>`): the original text scrolls sideways in a block the keyboard does not reach | 2.1.1 | major | the block wraps (`.pre-wrap`); the JSON blocks of a log entry become named regions, reachable by keyboard |

### Understandable

No finding. Checked: language of each page, page titles, named fields, errors described in text and linked to their field, error summary at the top of the form with links to the fields, focus returned to the first faulty field.

### Robust

| # | Finding | Criterion | Severity | Fix |
|---|---|---|---|---|
| 14 | `/overlay/versions` with no version: the section refers to a missing `id` | 4.1.2 | minor | direct name when the list is empty |
| 15 | Component gallery: sample tabs in `role="tablist"` malformed, second `h1` in the heading sample | 1.3.1, 4.1.2 | minor (internal page) | the real markup of the tabs (`nav` and list); the sample becomes a paragraph |
| 16 | Two navigation landmarks named "Sections" on pages with tabs (sidebar and module tabs) | best practice | minor | the sidebar is called "Main menu" |

### Contrast

Computed on the background of the surfaces (`--bf-navy-800`, `#0d1330`) by a Go test, and measured in the pages by axe.

| Element | Colour | Ratio | Required | Met |
|---|---|---|---|---|
| Text | `#fbf6e8` | 16.9:1 | 4.5:1 | yes |
| Secondary text | `#d9d0b8` | 11.9:1 | 4.5:1 | yes |
| Help text | `#a9a089` | 7.0:1 | 4.5:1 | yes |
| Headings and focus ring | `#f7d27a` | 12.5:1 | 4.5:1 and 3:1 | yes |
| Links | `#9cc0ff` | 9.9:1 | 4.5:1 | yes |
| Field border | `#59618a` | 3.0:1 | 3:1 | yes, with no margin |
| Help text on the selected option of a picker | `#a9a089` on `#383848` | 4.41:1 | 4.5:1 | no, fixed (finding 8) |

### Keyboard

| Element | Tab | Enter, Space | Escape |
|---|---|---|---|
| Skip link | first stop on each page of the admin and of the public site | goes to the content | |
| Mobile menu | the button announces its state | opens, focus in the menu | closes, focus returned to the button |
| Confirmation dialog | stays in the dialog (modal, the rest is inert) | "Cancel" has the focus on opening | closes without acting, focus returned to the button |
| Wide tables | the scrolling region is a stop, named | | |
| JSON editor | inserts two spaces | | returns the focus to the page (stated next to the field) |
| Preview of an in-game page | the focus enters the frame, the ring is on its links | | |
| Date field | moves from one segment to the next, then leaves | | |

### Screen readers

What the pages expose, checked by the run: one `main`, one `h1`, headings without a skip; navigation, breadcrumb and pagination as named landmarks; tables with column and row headers; status badges in text, not only in colour; decorative icons hidden; messages in `role="status"` or `role="alert"`; countdowns without an announcement every second.

What a screen reader says about them has not been listened to.

## Public site redesign (December 2026)

The public site was redrawn in December 2026 ([public-site.md](public-site.md#look-and-style-sheets-redesign-direction-d)), then reviewed and fixed. Its final pass replayed the public part of this audit (`BF_E2E_ONLY=public`) and the browser flow `docker/e2e/w12.py` with its item 11 (the new pieces). The results of that run are given under [Summary of the redesign run](#summary-of-the-redesign-run).

**What the new pieces expose.**

- **HUD plates** (home page): one native radio button per unit of the party, in one group (`role="radiogroup"`, named "Launch a Brave Burst"). Each plate is the radio's label; its accessible name says the unit and its Brave Burst ("<unit>, launch <Brave Burst>"). Tab reaches the group once, the arrows move the choice, and the caption under the HUD (`aria-live="polite"`) names the chosen burst, describes it and links to the unit page. Without `:has()`, every caption stays visible; with reduced motion, nothing moves and the caption still changes.
- **Route of the week**: an ordered list named after the week; today's stop carries `aria-current="date"`; each stop is a link, 24 px high at least on a phone.
- **Versus columns**: the whole column is a link through its title (`.vs-link`); its focus ring is an outline round the title, offset, plus the column's sides in the focus colour. The pool's thumbnails are decorative.
- **Sealed doors** (next week's gates, error page): drawn, `aria-hidden`; the text says what is behind.
- **Unit view pills**: native radio buttons in a `fieldset`, 44 px high.
- **Home page party for a screen reader**: the party in the scene is `aria-hidden` (its sprites have `alt=""`), so it is not announced twice; each plate's radio is named "<full unit name>, launch <Brave Burst>", then the plate reads its HP and "BB ready"; the short name and the gauges are hidden. The hero's status link is named "… — Server status" (hidden text, `TestHomeStatusLinkName`).
- **Language of parts** (3.1.2): in a French page, a game text that exists only in English (a skill or Brave Burst description, a unit's lore, a compare cell, the Brave Burst caption of the home page) carries `lang="en"`. The catalogue says which texts fell back to English; the site never guesses.
- **`aria-current`**: `page` on the navigation link of the page itself, `true` on the section's link from one of its child pages (a unit page or the comparison under "Units", a gate page under "Gates"), `date` on today's stop of the route, `page` on the current page number of a list, `true` on the current language (`TestNavCurrent`).
- **Outcome of a search in the title** (4.1.3, 2.4.2): on `/units`, `/gates` and the comparison's notice, the outcome leads the page `<title>` ("No unit matches · Units · …", "523 units found · Units · …", in each language), and the result line is a `role="status"` region (`TestOutcomeTitles`).
- **Focus rings**: the current navigation pill, gold on gold before, has a focus ring offset outside it with a dark gap (2.4.7); a versus column's title ring sits on a dark halo, so that it holds on bright artwork, and the column's sides are drawn in the focus colour; keyboard focus does not widen the column. A note of the home page's week section (event, Vortex, daily tasks) outlines its whole card when its link has the focus (`:focus-within`). On a gate page at 859 px and below, a dark scrim sits behind the hero's text, so that the gold eyebrow no longer falls under 4.5:1 over the artwork. The "Pause animations" control has its own ring.
- **Rarity filter chips** on `/units`: the star glyph is hidden from screen readers, which hear "7 stars" ("7 étoiles"), not "7 black star".
- **"Pause animations"** (2.2.2): a native checkbox in the header on the pages with a looping battle sprite; see [public-site.md](public-site.md#look-and-style-sheets-redesign-direction-d), "Motion".
- **Forced colours** (Windows high contrast): buttons keep a border, the current navigation link and the current unit view link (`.view-links a[aria-current]`) are outlined, the checked unit view is filled with `Highlight`, the checked sequence and a checked filter chip are edged with it, the checked pause control is outlined; the versus columns lose their slant and their overlap and get a plain border.
- **Text at 200 %**: the header's breakpoints are in `em` (56.25em, 71.25em, 32.5em, 22.49em), so a larger default text size brings the phone layout in sooner and the header never overflows (1.4.4). The hero title shrinks for a long word of the server name; at 150 to 200 % on a 320 to 375 px phone a very long word may still break, by design (its size floor is in `rem`).
- **Short viewports** (a phone held sideways, 400 % zoom, 1.4.10): below 30em of height the tab bar is compact (44 px); below 18.75em it is no longer fixed and becomes a row under the header that scrolls away, so it never takes most of the screen.
- **Comparison table**: each column head holds only the unit's link; tier, rarity, element, number and "Remove" are in a first body row (`tr.compare-meta`), so a cell's header is the unit's name alone.

### Summary of the redesign run

Run of 2026-12-20 on a test stack of the redesign (oracle data, game art present):

- `docker/e2e/w14_a11y.py`, `BF_E2E_ONLY=public`: 53 pages (the site's two not-found shapes and the bounties page, switched on with two bounties, included), no axe violation, no error. Best practice only: `landmark-unique` on `/calendar` (three variants), the weeks section and its scrolling region share a name, as before the redesign.
- `docker/e2e/w12.py` in full, on a server rebuilt from the final code: 132 screenshots, no failure, its guards included (pause control, endless animations, long server name, text at 200 %, forced colours, routing, markup, phone layout, artwork copies at 1x and 2x, the bounties page and the header on one row from 900 to 1400 px). The stack runs in dev mode (`BF_WEB_DEV_DIR`), which keeps no rendered page: the run sets `BF_E2E_KEPT_MS=80`, the pages taking 46 to 53 ms there against the 50 ms bound of a kept page.

**Changes to the audit itself.**

- The reflow check (no content cut off at 320 px) skips an element inside a visually hidden ancestor (`clip-path: inset(50%)`, 1 px wide): the calendar's table head, kept for screen readers when the table turns into blocks on a phone, was reported as cut off.
- Axe runs once the page's entrance animations have ended (3 s at most; the endless ones are left running), in this audit and in `docker/e2e/w12.py`: measured during the home page's fade-in, the hero's text was reported at 1.4:1, or the "See the week" button at 3.2:1, about one run in six.
- The focus check counts only an `outline` as a visible ring; the home page's search field, which only had a shadow, now has an outline.

**Fixed during the final pass.** The versus links had their focus outline removed (2.4.7): restored. Targets under 24 px (2.5.8) on a phone: the week route's day links, the calendar's stacked gate links and the Vortex notes: 24 px. The unit view and sequence pills had fallen to 40 px, and, on a touch screen, the "Reset" link of the filters and the home page's status link to 24 and 36 px: 44 px again, as on the rest of the public site. At 768 px, the lone last card of a two-column gate list (next week's gates) no longer filled its row: restored with a container query. At 320 px, the compare checkbox of a unit card overflowed by 2 px: the card's foot wraps.

## What remains

- **Real screen reader**: VoiceOver, NVDA, and TalkBack in the game's WebView. This is the main gap of this audit.
- **axe best practice, not fixed**: `landmark-unique` on 39 pages. The scrolling region of a table carries the name of its section, hence two landmarks with the same name. It is not a WCAG criterion; fixing it needs a name of its own for each table.
- **Text at 200% in the WebView**: emulated by doubling the base size. To be confirmed on the emulator with Android's font size setting.
- **Targets**: 24 px everywhere (2.5.8, AA). 44 px on the in-game pages and on the public site on mobile (runs W11 and W12), not in the dense tables of the admin.
- **Field border**: 3.0:1, the exact limit of 1.4.11.
- **Forms in error**: three are submitted by the run; the others use the same components (`c-field-error`, error summary) and are covered by the Go tests of each module, not by this audit.
- **Pages that need a state**: an open raid room, a campaign being sent, a file rejected at startup do not exist on the audit's stack.
