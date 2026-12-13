# Public site (batch W12)

The public site is served by `internal/webpublic` on the game port, at the root. It is read-only: no account, no cookie, no writes. `BF_WEB_PUBLIC=false` disables it, and the game port then answers like the C++ server.

## Pages

| Path | Content |
|---|---|
| `/` | large hero (name, tagline, editable text and links, server status), the week in summary, "Find a unit" (search towards `/units` and shortcuts with their count: the best tier of the rating file, the units obtainable now, the Omni units in their final form, the comparison; batch 132b), announcements, "how to play" |
| `/week` | featured gates, featured event (missions that pay, Bazaar), Vortex over seven days, daily tasks and their rollover (midnight, server time), server clocks, 6★ selector, next week |
| `/calendar` | four past weeks, the current week, twelve upcoming; Frontier Hunter cycle, Colosseum season, login campaign; `?gate=<id>` highlights the weeks of a rotating gate (a star and an edge line, the number of weeks, the next one), chosen in the page or from the gate's page (batch 132b); a fixed or unknown gate is ignored |
| `/gates` | the gates by state: featured, always open, rotating (return date). Search (`q`: title, name, or a unit of the pool, in English and in the page's language), filters by state (`state`: `featured`, `open`, `rotation`) and by price (`price`: `gems`, `honor`, `ticket`) with their counts, removable active filters (batch 132b). **Hidden in the game, hidden here**: a gate that is neither on the rail nor in rotation (opened only by a ticket or a campaign), that a window of `rules.json` closes, or the tutorial gate (2000: `GachaList` and `UserInfo` remove its tile and its `GachaInfo` row once the tutorial is finished, `HideTutorialGacha`; hidden here since 2026-11-14), is not listed, its page answers 404 and it does not appear in "where to get it" (`catalog.GateState.Visible`). The site's "open" gates are then exactly the tiles the server sends to a player who has finished the tutorial, apart from account-specific tiles (owned selectors, unit choice); a sent gate that the client does not show comes from the client (tile image kept in cache, see [../public-sources.md](../public-sources.md#22-what-the-server-does-when-a-file-is-missing)) |
| `/gates/{id}` | price, state, rates by rarity, each unit and its chance (its weight divided by the pool total); "Filter and sort these units" leads to the list restricted to the pool (`/units?gate=<id>`, batch 132) |
| `/units` | search by name or number (in the page's language and in English), facets with the count of each option, active filters removable one by one, sort in both directions, numbered pages (48 units), card or table view, "Compare" checkboxes: see "Unit list" |
| `/units/compare?id=…` | two to four units side by side: tier and rating, stats (the highest marked with a crown), cost, max level, skills; added by a search, removed by a link (batch 132) |
| `/units/{id}` | artwork and animated battle sprite ("Artwork" and "Battle" views, and "Alternate art" for a unit that has one: see "Alternate artwork"), max stats, skills, evolution line, links "Compare with other units", "Compare its evolutions" (its last four forms), "Same rarity, same element" and "All tier X units" (batch 132), where to get it now: gates, Bazaar (the one of this week's event or of the following ones, and, since 2026-11-13, the permanent Bazaar: "Bazaar: Rift Token · always open"), missions where it can be captured, rewards (a mission leads to its page, batch 132b); the power rating when its file is given (see "Power rating") |
| `/news` | the game's visible announcements, **by month** (batch 132b): the most recent month by default (with the undated announcements), the others by `?month=YYYY-MM`; newer and older month, and the list of months (with their count) below the announcements. A link to an announcement (home page) leads to its month |
| `/missions/{id}` | a mission (batch 132b): area and dungeon, energy, battles, EXP, zel, karma, Vortex day; the units it lets you capture (chance per encounter, best first) and those its first clear gives. The captures and rewards of a unit page lead there. Only a mission that "where to get it" shows has a page: without battles, from the tutorial, or closed by a window of `rules.json`, it answers 404 |
| `/status` | counters (registered, active over 24 h, in game), toggles, version, catalog size |
| `/p/{page}` | free pages: `guide`, `transfer`, `terms`, `credits`, and those created in the admin |
| `/bounty`, `/bounty/lists/{avis}.txt` | bounties: what the server is missing and the community can help find; the full list of a bounty as plain text. **Only if the admin enables the page**: see "Bounties" |
| `/robots.txt` | `Disallow: /` as long as indexing is not allowed |
| `/img/unit/{id}.png`, `/img/unit/{id}-full.png` | thumbnail and artwork of a unit |
| `/img/unit/{id}-alt.png`, `/img/unit/{id}-full-alt.png` | thumbnail and artwork of its alternate artwork (`unit_ills_thum_<id>_2.png`, `unit_ills_full_<id>_2.png`) |
| `/img/unit/{id}-battle.png`, `-battle-atk.png`, `-battle-move.png`, `-battle-still.png` | battle animation composed by the server (idle, attack, movement) and its still image: see "Battle animation" |

Any other path keeps the C++ server's routing. An unknown page under `/gates/`, `/units/` or `/p/` renders the site's 404 page.

Everything reads without JavaScript: the unit list is a GET form, the filters are native checkboxes (the less common ones under a `<details>` "More filters"), the "Compare" checkboxes belong to a second GET form (`form` attribute), and the views of a unit page are chosen by radio buttons that CSS alone reads. The script (`public.js`) adds the visitor's local time next to the server time (unless the offset is the same, `data-offset`), keeps the countdowns up to date and, on a unit page, remembers the chosen view for the tab (`sessionStorage`) and preloads the other sequences once the "Battle" view is chosen. On the unit list, it makes the "Compare" checkboxes follow into the list's links, the filter form and the page address (batch 132b); without it, the "Keep the selection" button does the same through the form.

## Data

- The **in-memory catalog** (`internal/catalog`) provides the gates, the units, the week and the calendar. The batch adds `units_detail.go` (skills, evolution line, description text, gauge scale), `units_sources.go` (gate state, Bazaar offers, where to get a unit) and `units_list.go` (search, filters, sort) to it.
- **No page reads the database.** Three reads are kept for 30 seconds: the status counters (home page and `/status`), the editable texts of `web_content`, read in one block, and the bounties (`web_bounties`), also read in one block and only when their page is enabled.
- The **announcements** come from `news/posts.json`, reloaded hot. An article written in the admin provides its restricted Markdown; for any other announcement, the site takes no HTML, only the text.
- The unit **images** come from the content (`BF_ASSETS_DIRS`, disk or bucket), through `internal/storage`. A page only references an image if the file exists; otherwise it keeps its fallback drawn in CSS. The game's banners are not used.
- The **gauges** of a page are measured against the 99th percentile of each stat among the units, capped at 100%; the legend says so.
- A unit whose name remained a translation key (`MST_UNIT_…_NAME`) is neither listed nor served.

## Unit list (batch 132)

Audit, plan and screenshots: kept out of the repository.

- **All the state is in the address** (GET form and links): a list can be shared, bookmarked and comes back with the "back" button, without script. Parameters, in their canonical form (a wrong, unknown or duplicate value, or one beyond the 32nd value of a parameter, is ignored):

| Parameter | Values |
|---|---|
| `q` | search, 64 characters at most: name (page's language and English) or number |
| `element`, `rarity` | elements; rarities 1 to 8 (8: Omni) |
| `tier`, `pmin`, `pmax` | tiers of the rating file, rating bounds (0 to 100, swapped if needed): **only with a rating file**, ignored otherwise |
| `type` | `battle` (kind 0 of `unit_mst`), `evolution` (2: nymphs, spirits, idols, totems, pots, mecha gods), `fusion` (1: ghosts, metal kings and gods, frogs, crystals, imps), `other` (for sale, golems, mystery frogs) |
| `gender` | `male`, `female`, `other` (`sex` of `unit_mst`; some leader skills depend on it). `tribe` is 0 everywhere: no facet |
| `origin` | `game` (game tables), `community` (`server/client_units.json`, X9); the facet only exists if the overlay publishes units |
| `kit` | `sbb`, `ubb`, `es`: required skills (all of them), named or described as the unit page shows them |
| `final=1` | only the last form of its evolution line (no known evolution) |
| `alt=1` | only the units with an alternate artwork (the five alternate frames of their `unit_mst` row) |
| `gate` | the pool of a gate the site shows; a hidden or unknown gate is ignored |
| `where` | `now` (one way or another), `summon`, `bazaar`, `capture`, `reward` |
| `sort`, `order` | `rarity` (default), `power` (with a file; units without a rating last, in both directions), `name`, `number`, `hp`, `atk`, `def`, `rec`, `total`, `cost`; `asc` or `desc` (empty: the usual direction of the key). With a search, relevance by default, without direction |
| `view=table` | the table instead of the cards |
| `page` | from 2 on |
| `pick` | the units checked for comparison (batch 132b): four at most, in the order they were chosen; a wrong, unknown or duplicate value is ignored |

- **Disjunctive facets**: the count of an option is the number of units you would get by checking it, the other filters kept (checking "Fire" does not reset "Water" to zero). An option at zero stays checkable, dotted. Element, rarity and tier are in view; the rest under "More filters" (`<details>` open by default when one of its filters is active, with their number).
- **Active filters**: one pill per filter above the results, each a link that removes it (page 1); "Clear filters" keeps the sort and the view.
- **Cards**: the tier and the rating (with a file), the value of the current sort ("ATK 2,842"), the number, a "Compare" checkbox. The card footer stays at the bottom from one card to the next; a name without spaces wraps.
- **Table**: one row per unit (rarity, element, tier and rating, HP, ATK, DEF, REC, total, cost, number); each header is a link that sorts on its column, in the other direction if it already sorts (`aria-sort`); the name column stays in view when the table scrolls sideways (`responsive-table` guide).
- **Pages**: the first, the two neighbours on each side, the last; `aria-current` on the current page.
- **Kept selection** (batch 132b): the checked boxes live in the address (`pick`); every link of the list (pages, sort, view, active filters) and the filter form keep them. A unit checked on another page is a hidden field of the comparison form, recalled in the bar (thumbnail, name, link that removes it) with the number of chosen units. Without script, "Keep the selection" returns the same list page with the boxes in the address; with it (`public.js`), every link of the list, the filter form and the page address follow the boxes as they change, and the button disappears. The comparison page reads `pick` like `id`.
- **Compare**: the checkboxes of the cards and of the table belong to the `compare-form` form; with `:has()`, its bar only appears once a box is checked and stays stuck to the bottom of the screen (above the phone's tab bar); without `:has()`, it is below the list. `/units/compare` keeps two to four named units, in the order of the address; `add=<search>` adds the best match through a 303 redirect to the canonical address (always a site path), or renders the page with a notice (nothing matches, comparison full). The crown marks the highest value of a row (rating, stats, total) when the values differ; the gauges are measured against the 99th percentile, as on the unit page.
- **Cost**: one pass over the catalog snapshot per rendered page (facets and counts included: filter bits per unit), then the sort of the retained units; the present skills, the final form and the origin are computed once with the unit page index. Measured on the test stack (2,622 units): 10 to 100 ms for a fresh page, first build of the index included. No read of the database or the disk. Render cache unchanged (60 s, 512 pages, key: the canonical address; a free search or an addition to a comparison is not kept). Per-address limits unchanged.
- **Without JavaScript**, everything works; `public.js` only adds the selection kept as it changes (batch 132b), within its budget (2 KiB compressed). No external resource, CSP unchanged (no inline style or script: the counts and the tiers are text).

## Battle animation

A unit's page shows its battle sprite, animated as in the game: small on the artwork, large in the "Battle" view. The game has no ready-made image of it: `internal/unitanim` composes it on demand from three kinds of content files (`unit/` under `BF_ASSETS_DIRS`, disk or bucket, read through `internal/storage`). The composed image lives only in memory: never written to disk, nor versioned, nor put in a Docker image.

| File | Content |
|---|---|
| `unit/img/unit_anime_<id>.png` | the sheet of pieces (palette PNG most often, sometimes RGBA; 2048 × 2080 at most) |
| `unit/cgg/unit_cgg_<id>.csv` | the composition of each frame |
| `unit/cgs/unit_idle_cgs_<id>.csv`, `unit_atk_cgs_…`, `unit_move_cgs_…` | the sequences: idle, attack, movement |

### File format, checked against the content

Measured over the 2,189 CGG files of the content (62,206 frames, 489,495 pieces) and their sequences, then confirmed on the render.

- **CGG**: one line per frame, comma-separated integers, trailing comma, CRLF line endings. Anchor (always 0), number of pieces, then eleven fields per piece: x, y, flip, blend, opacity, rotation, then x, y, width, height in the sheet, and page.
  - **x, y**: relative to the anchor (y downwards); the anchor is on the ground, below the unit. For 0, ±90, ±180 and ±270 degrees, the top-left corner of the rectangle the piece occupies once flipped and rotated; for any other angle, the centre of the piece (see "Rotation").
  - **Flip**: 0 none (456,002 pieces), 1 horizontal (22,964), 2 vertical (6,910), 3 both (3,619). It applies to the piece in the sheet, **before** the rotation.
  - **Rotation**: in whole degrees, **counter-clockwise**. The content only has quarter turns (±90, ±180, ±270: 10,168 pieces). The client also handles free rotation (30°, 45°, but also 360 or 450): it then places the piece **by its centre**, at (x, y), and rotates it by the exact angle (seen on the emulator). Since batch UN3 (2026-11-28), `unitanim` does the same, to the nearest pixel (the client smooths); before, it rounded the angle to the quarter turn. Nothing changes for the game's units: their 5,876 composable sequences (2,133 units with a sheet), rendered before and after as APNG and as a still image, are byte-identical.
  - **Blend**: 0 normal, 1 additive (104,698 pieces: halos, flames, trails). The value 2 (631 pieces in 62 units: shadows and dark halos) is not identified; it renders like normal.
  - **Opacity**: percent, from 0 to 100.
  - **Page**: 0 for the unit's sheet. The 45 CGG files that reference a page 1 are those of the two-sheet avatars (`unit_anime_<id>_L.png` and `_U.png`), which have no `unit_anime_<id>.png` sheet: they have no animation here. A piece from another page is not drawn.
  - **Order**: the last listed piece is drawn first (at the back), the first on top of everything.
- **CGS**: one line per step: frame number (line of the CGG, from 0), x offset, y offset, duration in sixtieths of a second. No step of the content references a missing frame; a zero-duration step (13 in the content) is skipped. A sequence in which **no** step has a duration is a still image, its first step: this is the walk of 10011 (`12,0,0,0`), the only one in the content, which the game shows. `unitanim` composes it that way since batch UN3 (the workshop preview); the site does not show it as an animation (`Layout.Ticks` zero: page and address without movement, as before).

What settled it, on contact sheets looked at one by one: the direction of rotation (the sword of 850508, frame 16 of the CGG, points upwards; its crystals too), placement by the corner of the rotated rectangle and not by a pivot at the centre (the wings of 850358, frame 7), the flip before the rotation (the two halves of the breath of 740157, frame 32, are mirrors of each other), the order of the pieces (860978: the other way round, the aura covers the body). The poses of 10017 and 860978 match their thumbnails.

### Composition and served image

- **Common frame**: all the images of a sequence share one frame, the union of the rectangles of their parts, offsets included. The sprite does not jump, and an attack keeps the unit in place while its effects spread out.
- **Colours**: composition in premultiplied RGBA at 16 bits per channel; opacity and overlays shift no colour. An additive blend adds the colour to what lies beneath; on a transparent background, the pixel is only as opaque as it is bright (a glow drawn on black stays a glow).
- **APNG**, 8-bit RGBA, looping, served as `image/png`: full colours and transparency, read by Chrome, Firefox and Safari in a plain `<img>` (a reader that ignores it shows the first image). GIF was ruled out: 256 colours, all-or-nothing transparency. The first image covers the frame; the following ones only rewrite the rectangle that changes. Exact durations, in sixtieths of a second. A sequence of a single step (often the movement) is an ordinary PNG.
- **Standard library only** (`image/png` to read the sprite sheet, `compress/zlib`, `hash/crc32`): no module added. The encoder writes the `acTL`, `fcTL` and `fdAT` chunks itself, which `image/png` does not know.
- **Compression**: rows without PNG filter. On sprites (few colours, large flat areas), they compress 25 to 50% better than filtered; zlib level 9 only gains 2 to 7% for 3 to 5 times more time: default level.
- **Still image**: the first step of the idle sequence, on the same frame.
- **Attack**: the game plays it once, the site in a loop; its last step is lengthened by 0.7 s so that it pauses before starting again.
- **Bounds**: frame of 2,048 pixels per side and 2 megapixels at most, sprite sheet of 4,096 per side; the content comes nowhere near (attacks: 1,186 pixels wide, 740 high and 87 steps at most).

### On the unit page

- **"Artwork" view** (default): the animated sprite is placed at the bottom right of the stage, at its real size, without smoothing (`image-rendering: pixelated`). It never takes more than 46% of the stage, so as not to cover the face: a larger sprite (one in six on a 375 px phone) is scaled down, and then smoothed (`mini-soft`).
- **"Battle" view**: the sprite alone on the stage, enlarged at an **integer scale** (1 to 5), the largest that fits. CSS does not know the size of an image and the content policy forbids any inline style: the server therefore computes the scale for eight reference stage widths (`stageTiers`, `internal/webpublic/battle.go`) and sets it as classes (`fit-b2`: scale 2 from the second tier); container queries on the stage apply them through `zoom`. A Go test keeps the tiers of `battle.go` and those of `public.css` equal. Measured: 2 times on a 375 px phone for 10017 and 860978, 3 times at 1280 px, 4 times on a 768 px tablet.
- **Sequences**: in the "Battle" view, a second choice offers idle, attack and movement (those the unit has). Each sequence has its frame, hence its scale; an attack too wide for the stage (more than one in three on a phone) is scaled down and smoothed (`fit-soft`). The images of the other sequences are only requested once chosen (`loading="lazy"`); with JavaScript, they are as soon as the "Battle" view is, unless data saving is requested.
- **Without JavaScript**: the two choices are native radio buttons in `fieldset`s; `:has()` reads their state. With the keyboard: tab, then arrows. 44 px targets. Without `:has()` (browsers from before late 2023), no choice: the sprite stays on the artwork.
- **Reduced motion** (`prefers-reduced-motion`): `<picture>` serves the still image instead of the animation, which is then not downloaded; the sequence choice disappears; the selector's cursor no longer slides.
- **Without artwork**: the sprite fills the stage, without a view choice. **Without animation files** (or unreadable ones): neither sprite nor selector, the previous unit page, to the character.
- **Interface motion**: the golden cursor slides under the choice (200 ms), the sprite arriving on the stage fades in (200 ms); nothing else. The animated sprite is the only loop of the site: it is an image of the game, not an effect.
- French and English; axe-core without violation in each state.

### Cache and load

- **Nothing is composed to render a unit page**: the page only reads the CGG and the CGS (a few tens of KiB) to know the frames, and keeps it ten minutes (4,096 units at most).
- **Composed images kept in memory**, 32 MiB at most, the least recently served leaving first; an image over 4 MiB is served without being kept (the heaviest of the content weighs 2.3 MiB). The still image is composed with the idle sequence. An image is only valid for its files (size, date, bucket ETag): replaced files are picked up at most ten minutes later.
- **Only one composition at a time** (two from four processors up), and only one per image even when requested by several: the site does not take the processor from the game. Beyond 8 s of waiting: 503 and `Retry-After`.
- **A composition budget per address** (batch 128, review 5-02): one new composition per second, burst of 12, per address (`web.RateKey`); an image kept or already being composed does not count. Beyond: 429 and `Retry-After`. Without it, a client browsing more animations than the cache keeps (the real content totals about 387 MiB) caused a composition on each request and held the processor. A unit page in the "Battle" view requests three.
- **HTTP**: `Cache-Control: public, max-age=86400`, strong `ETag` (hash of the image), 304 on `If-None-Match`, `HEAD`; no cookie; same bucket per address as the other images. 404 without body if the unit does not have this animation.

### Measurements

Measured by composing all the sequences of the 2,133 units that have a sprite sheet (no rejection, no error), on one core, in the Go container of the development machine.

| Sequence | Median frame (90th percentile) | Steps, median (max) | Median size, 90th, 99th percentile, max | Composition and encoding, mean (max) |
|---|---|---|---|---|
| idle | 120 × 100 (168 × 138) | 4 (48) | 22 KiB, 60 KiB, 148 KiB, 1.0 MiB | 3 ms (44 ms) |
| attack | 278 × 189 (485 × 320) | 21 (87) | 162 KiB, 524 KiB, 1.2 MiB, 2.3 MiB | 24 ms (311 ms) |
| movement | 120 × 96 (180 × 142) | 1 (20) | 5 KiB, 24 KiB, 93 KiB, 210 KiB | 1 ms (20 ms) |

Add to that the decoding of the sprite sheet, 5 to 15 ms. The whole content is composed in 69 s.

In the test stack, the first request for an image (files read, sprite sheet decoded, image composed) takes 4 to 17 ms for an idle sequence and 15 to 78 ms for an attack: 17 ms and 78 ms for 10017 (22 KiB and 641 KiB), 14 ms and 42 ms for 860978 (34 KiB and 382 KiB). The following requests come out of the cache: 1 to 2 ms, round trip included. During the whole browser test (four units, three screen sizes, two languages, axe-core: hundreds of requests), each sequence was composed only once: eleven compositions.

### Looking at a render

```
BF_UNITANIM_DATA=…/content BF_UNITANIM_OUT=/out BF_UNITANIM_IDS=10017,860978 \
  go test ./internal/unitanim/ -run TestRealSheets -v
```

writes a contact sheet per unit and per sequence (the game thumbnail in the first cell, the anchor marked with a cross), and gives the times and sizes; `-run TestRealAll` runs through the whole content (`BF_UNITANIM_ENCODE=1` to compose). These tests only run if `BF_UNITANIM_DATA` is given. Through `scripts/go.sh`, the variables and the output directory go in `GO_DOCKER_ARGS`. The batch's contact sheets are in `data/web/screens/w12-battle-contact-*.png` (outside git).

## Editable texts

Read from `web_content` (admin, "Page texts"), otherwise their default value:

| Key | Use |
|---|---|
| `site.name` | server name; the "private server" mention goes under the logo |
| `site.tagline` | home page tagline, page description |
| `home.hero` | overline (title) and text of the big visual |
| `home.howto` | "how to play": a numbered list, rendered as steps |
| `site.discord_url` | Discord button and links, shown only if the address is filled in |
| `site.source_url` | "source code" link in the footer |
| `site.indexing` | `true` opens indexing (value of the site's default language) |
| `footer.disclaimer` | footer disclaimer |
| `bounty.enabled` | `true`: the bounties page exists (value of the site's default language; default: `false`) |
| `bounty.auto` | `true`: the page also shows its automatic section (same rule; default: `false`) |
| `bounty.intro` | title and introduction of the bounties page |
| `bounty.howto` | "how to send": whom to write to, which sources are suitable, never send a login id |
| `bounty.have` | "we already have": what there is no point sending; emptied, the section disappears |
| `page.<slug>` | pages of `/p/`; `page.contact`, `page.friend` and `page.slots` stay with the in-game pages |

## Cache and load

- **Render cache** per path, language and parameters: 60 s, 30 s for the home page and the status. An entry is only valid for its generation: a toggle, a reload of the rules or of the announcements, a modified text or a replaced catalogue rebuilds it. 512 pages at most, compressed body only; a free-text search is not kept.
- **HTTP**: `Cache-Control: public, max-age=60`, weak `ETag`, 304 on `If-None-Match`; images are cached for a day.
- **Battle animations**: composed on demand, kept in memory (32 MiB), one composition at a time, a budget of new compositions per address: see "Battle animation".
- **Rate limiting per address**: 10 requests per second, burst of 30, for pages; a larger bucket for images. `BF_WEB_TRUSTED_PROXIES` gives the real address behind a proxy.
- **Indexing** disabled by default: `robots.txt`, `X-Robots-Tag: noindex` and `noindex` tag.

## Languages

English by default (`BF_WEB_LANG`), French through `?lang=fr`, without cookie. Each internal link keeps the language, including those of the editable texts. The variants are announced through `hreflang`, as absolute addresses when `BF_WEB_BASE_URL` is given. Announcements stay in the language they are written in.

### Game data in the chosen language (batch B4)

- **Source**: the French column in use, `server/client_texts.json` of the overlay (extension [X13](../intended-deviations.md#x13-client-texts-per-language-serverclient_textsjson-multilingual-batch-b3-2026-11-13)), taken at startup by the forge and read through `internal/storage` (`forge.ClientTextsFor`). Its texts are stored by key of the client's dictionaries; the catalogue looks up each name at its key (`catalog.Names`, `internal/catalog/texts.go`), **English as fallback key by key**. Without a file taken: everything in English, as before. Nothing to configure.
- **What follows the language**:
  - unit names (`MST_UNIT_<id>_NAME`): list, unit page, breadcrumb, evolution line, gate pools and cards, selector, Bazaar unit offers;
  - skills on the unit page: leader (`MST_LEADERSKILLS_<id>_NAME`, `_DESCRIPTION`), BB, SBB and UBB (`MST_SKILLS_…`), extra skill (`MST_EXTRAPASSIVESKILL_…`), the name and the description each on its own; the description (`MST_UNITCOMMENT_<unité>_DESCRIPTION`);
  - missions, dungeons and areas (`MST_DUNGEONS_MISSION|DUNGEON|AREA_<id>_NAME`): captures and rewards on a unit page, missions that pay out from the event, Vortex of the week and of the home page; the token of the price of a Bazaar offer on the unit page (`EVENT_TOKEN_<id>_NAME`).
- **What stays in English**, and why:
  - everything the column does not have in French: out of 2,252 units, 59 names; a few hundred skills (batch `langue-fr-2026-11-13b`, `RAPPORT.md`); no unit description, almost no mission;
  - the names of the gates and of the events, the labels of the daily tasks: our overlay files, without a client key;
  - the Bazaar offers that do not give a unit: `event_exchange.json` has its own ids ("13-6-730312"), not those of the client's `MST_ET_EXCHANGE_<id>_NAME` keys;
  - the SP enhancements: the unit page does not show them.
- **Search and sort** of the unit list (batch 132): the search covers the name in the page's language and in English (the better of the two matches); sorting by name follows the page's language.
- **Cache**: unchanged; a page is kept per path and per language (the cache key already carries the language). The texts only change at startup.
- Tests: `TestNamesInLanguage` (`internal/catalog`: with and without column, fallback key by key, language without column), `TestGameDataInChosenLanguage` (`internal/webpublic`: unit page in French and in English, unit without French, list, gate).

## Tests

- `internal/webpublic`: recognised paths, headers, languages, cache and 304, counted database reads, rate limiting, images, content of each page; battle animations (`battle_test.go`): images served and kept, 304, replaced or unreadable files, cache bound, single composition under simultaneous requests, 503 when the slots are taken, composition budget per address (`battle_budget_test.go`), unit page with and without sprite, scale classes, tiers equal to those of the stylesheet.
- Unit list and comparison (batch 132):
  - `internal/catalog/units_list_test.go`: each facet (type, gender, origin, skills, final form, gate pool, obtainable now, rank, rating bounds), each sort in both directions (rating: without rating last), disjunctive counts, search and sort by name in the page's language;
  - `internal/webpublic/units_facets_test.go`: parameter parsing (wrong, unknown, repeated, oversized values; canonical form read back identically), counts and active filters rendered, "More filters" panel, sort value on the cards, table and its headers, gate pool, empty page, French; rating: facet, bounds, sort, cards, table, unit page, and without file the `/units` page byte for byte; numbered pages; comparison (duplicates and unknowns dropped, four at most, adding by redirect, notice); **no broken link** (`TestNoBrokenLinks`: each internal link of fifteen pages, and of the pages they cite, answers 200);
  - `internal/webpublic/public_b_test.go` (batch 132b): selection kept from one page to another (checkboxes, hidden fields, reminder, links, "Keep the selection", four at most, dropped values, comparison page); calendar and chosen gate (fixed or unknown gate ignored, link from the unit page); search and shortcuts of the home page, with and without rating; search and filters of the gates (pool unit, unknown values); announcements by month (default month, neighbours, unknown month, link from the home page); mission page (order of captures, reward, Vortex, 404 for a hidden or closed mission, malformed paths, link from the unit page, French); `TestNoBrokenLinks` also goes through these pages;
  - `internal/webpublic/worst_test.go`: worst-case data (long names, unbreakable, one-letter, non-Latin, stats of 9,999,999, three-character ranks, ratings 0 and 100); with `BF_WORST_OUT`, each page is written with its stylesheet to look at it (`break-ui` pass of the batch: no horizontal scroll at 320 and 1,280 px, an unbreakable name overflowed a card: fixed). Batch 132b: selection reminder with long names, gate with an oversized title, fourteen months of announcements with long or unbreakable titles (the month list, which pushed the announcements down on a phone, moves below them); no horizontal scroll.
- Power rating (`internal/webpublic/power_test.go`, on an invented rating):
  - without the variable, or with a missing file: each page byte for byte;
  - with the file: the rating and the rank on the unit page, in English and in French, the source linked; a unit missing from the file and the other pages byte for byte; the file changed after the site is created is not reread;
  - the source: without it, no line; without a link, as text; escaped like any text;
  - twenty-one unreadable or malformed files: unit page unchanged, no panic, a warning in the log;
  - `TestWebSettings` (`cmd/bfserver`): the three variables, the path resolved against `BF_BASE_DIR`, the link rejected if it is not `http(s)://` or if it comes without a source, their lines on the admin's Configuration page.
- `internal/unitanim`: on a fabricated sprite sheet and CSVs, each flip, each rotation, the flip before the rotation, the placement of a rotated part, the free rotation placed by the centre (30°, 45°, −30°, 360°, 450°; batch UN3), the zero-duration sequence as a still image, opacity, additive blending, the order of parts, the common frame and the offsets, the pages and the overflows, the rejections; APNG structure (chunks, sequence numbers, CRC, durations, rewritten rectangle) replayed image by image, still PNG.
- Bounties:
  - `internal/bounty`: formatting and validation, writes and their log, order, conflict, import (plan, merge, replace, all or nothing), export and round trip, section of the full import, the docs' example imported as is;
  - `internal/webpublic` (`bounty_test.go`): page disabled and active, recognised paths, states, anchors, fields, links, lists as text (type, 304, 404), languages and fallback, counted database reads, `Invalidate`, database down, size of a hundred bounties, automatic section and its filter;
  - `internal/webadmin/bounties`: end to end over HTTP: roles, CSRF, rejection next to the field, conflict, state, order, deletion and import in sensitive mode, token of another account, export, log, site served on the next request; `internal/webadmin/publicsite`: the switches;
  - `docker/e2e/bounties.py` (`avis` run of `scripts/web-e2e-all.sh`): new stack, import of the example, switches, public page at 375, 768 and 1280 px in both languages, without JavaScript, automatic section, bounty management, export, axe-core. Passed on 2026-11-12: 34 screenshots (`avis-*`), 0 failures; `/bounty` with the example weighs 8.1 KiB compressed (8,306 bytes; budget: 60 KiB).
  - `docker/e2e/w14_a11y.py` enables the page and imports three bounties before going through the links: the admin space therefore goes before the public site there. Passed on 2026-11-12 (70 pages per space at most, without a player database): 148 pages, 0 failures; `/bounty` in both languages and at 375 px, `/bounties`, `/bounties/new`, `/bounties/{n}`, `/bounties/import`: no axe violation, no structure, keyboard, width (320 px, 200% zoom) or motion error.
- `docker/e2e/w12.py` (through `scripts/web-e2e.sh`): each page at 375, 768 and 1280 px, in English and in French, a run without JavaScript, axe-core; the battle sprite in each of its states (measured integer scale, sequences, keyboard, targets, without JavaScript, reduced motion, unit page without animation), screenshots `w12-battle-*`.
- Passed on 2026-11-11 on a new stack started with `BF_WEB_BASE_URL=http://bfserver:8080`: `docker/e2e/w12_admin.py` (admin page) 17 screenshots, 0 failures; `docker/e2e/w12.py` in full 123 screenshots, 0 failures; the battle sprite under Firefox and WebKit (`BF_E2E_ONLY=battle BF_E2E_BROWSERS=firefox,webkit`) 88 screenshots, 0 failures.
  - Outside Chromium, the "without JavaScript" step disables the site's scripts and not the engine: Playwright never comes back from a measurement in a Firefox page whose JavaScript is disabled.
  - Under WebKit, the test reads the scale through the computed `zoom` (WebKit renders the coordinates of an enlarged element as they were before enlargement) and does not count the stylesheet rejection caused by Playwright's screenshot; before the first screenshot, the console is silent.
  - `BF_E2E_TIMEOUT` (default 1800 s) stops a frozen run.

## Where to get it: captures and rewards

`internal/catalog/units_obtain.go` keeps one index per snapshot, built on the first question and never per page.

- **Captures**: for each mission of the quest map or of the Vortex that has a battle, what `MissionStart` would serve, replayed on a copy with the game's functions (`Lookup`, enemies the slots can draw, capture floor, boss capture, capture rules of the overlay). No pull: the game's randomness is not consumed. The chance shown is that of one encounter, the best among the enemies that give the unit.
- **Rewards**: first clear of a mission (`clear_rewards`), login campaign (`login_campaign.json`), Brave Points bundles (`daily_task_prize_mst`).
- **What the game hides is not there**: mission without a battle, tutorial, mission that a window of `rules.json` closes (seen at the moment of the question). A Vortex dungeon outside its day stays listed, marked closed today.
- **Not covered**: Frontier Hunter, Frontier Gate, laboratory, Grand Quest, raids; chest Mimics; daily wheel, Brave Slots, mystery chests, Summoner's Journal (their tables have no read access).
- **Freshness**: the fingerprint (`tuning.json`, `capture.json`) is reloaded at most every 30 s; with hand-made battles, the index is rebuilt every ten minutes; "Clear the site cache" forgets it.
- **Measured cost** (data of the image, `TestOracleObtainIndex`): 1,452 missions, 10,721 (unit, mission) pairs, 481 capturable units, 99 rewards; built in 52 ms, 195 KiB kept, 28 MiB allocated during the build; `UnitSources`: 4 µs per unit; `Availability`: 0.1 ms. On the quest map, a computation independent of the archive finds the same pairs (6,694), plus the 1,719 boss captures.
- A read accessor was added to the archive: `MissionArchiver.SlotVariants`.

## Alternate artwork

60 units of the game have an alternate artwork (batch AA1): their `unit_mst` row fills the five alternate frames, and the client shows `unit_ills_*_<id>_2.png` in place of the usual illustrations once the player has unlocked it. The battle sprite stays the same.

- **On the unit page**: a third view, "Alternate art", between "Artwork" and "Battle", swaps the artwork on the stage; the sprite stays on it, as in the game. The view needs the ordinary artwork and the alternate one in the content; without the battle sprite, the selector has two choices. Three choices widen the pill (`views-3`). Same rules as the other views: native radio buttons read by `:has()`, nothing without it (the ordinary artwork stays).
- **How to get it**, under "Where to get it": the Merit Shop offers on sale now (`achievement_trade_mst`, reward `15:<id>:…`, with their price in Merit points) and the achievements that pay it (`achievement_subject_mst`, E58). A unit that has one and that nothing sells or pays says so.
- **List**: the "Artwork" facet, "With an alternate artwork" (`alt=1`), under "More filters", with its count.
- The data come from the catalog (`internal/catalog/alt_arts.go`): `Unit.AltArt`, `Snapshot.AltArtOffers`.

## Power rating

An optional feature: the operator can provide a file that gives, for each unit, a power rating out of 100 and a tier (S, A, B…), computed outside the server. The server ships none. When this file is given, a unit's page shows the rating in the facts row, after the cost and the max level; if the configuration names a source, it is cited just below, linked if a link is given:

| Language | Facts row | Source, below the row |
|---|---|---|
| English | Power rating **74** / 100 · tier **A** | Power rating computed by [Exemple](https://cotes.example.org/). |
| French | Cote de puissance **74** / 100 · rang **A** | Cote calculée par [Exemple](https://cotes.example.org/). |

- **Variables**:
  - `BF_WEB_POWER_FILE`: the path of the file. It is read by `internal/storage`, on disk or in the bucket; a relative path starts from `BF_BASE_DIR`. The file never goes into git or into an image;
  - `BF_WEB_POWER_SOURCE`: the name of the source, one line of 80 characters at most. Empty: no source line;
  - `BF_WEB_POWER_SOURCE_URL`: its link, `http://` or `https://`, only with a source. Empty: the source as text. An invalid value prevents startup.
- **Rights**: cite the source of a rating you did not compute yourself, and only reuse what its author allows. Only the rating and the tier are read, never the rest of the file.
- **Reading**: a single one, when the site is created (`internal/webpublic/power.go`). Only the rating and the tier of each unit stay in memory. Nothing is read per request, and neither the render cache nor the limits change. A replaced file is only picked up at restart.
- **Format, read strictly** (JSON):
  - `schema` is 1;
  - `tiers` names the tiers, from best to worst, each in an array whose first field is its name (1 to 3 characters: capitals, `+`, `-`); the following fields (a threshold, for example) are not read;
  - `units`: for each unit (key: its id), an array whose first two fields are the rating (an integer from 0 to 100) and a tier from that list; the rest of the entry is not read;
  - the other keys of the document are not read;
  - a single faulty entry rejects the whole file; above 8 MiB, it is rejected too.
  - Example: `{"schema":1,"tiers":[["S",85],["A",60],["B",0]],"units":{"860217":[71,"A"],"10017":[22,"B"]}}`.
- **Without the variable or without the file**: nothing is shown, and no page changes, to the byte. If the file is missing, the log says so (info level). The unit list then offers no tier, no bounds, no sort by rating, and ignores these parameters (batch 132).
- **In the list** (batch 132): facet of the tiers with their counts, bounds of the rating, sort by rating in both directions, tier and rating on the cards and in the table; on the unit page, "All units of tier X"; in the comparison, tier and rating.
- **Unreadable or malformed file**: nothing is shown, and a warning goes to the log, only once.
- **Unit missing from the file**: nothing on its page.
- Tests: `internal/webpublic/power_test.go` (see "Tests").

## Daily tasks

`internal/catalog/daily_tasks.go`: the day's rotation (`events.DailyTaskRotation`) and the labels of `daily_task_mst`, read into memory. No query per page; the kept page is rebuilt at the midnight rollover (server time). The Quest Explorer task says that its two areas are specific to each player.

## Bounties

A page where the server says what it is missing: original battles, unit files, effects, archives. The site **receives no file**: a bounty says what to look for, and "how to send" says whom to write to. Importable example: [examples/bounties.json](examples/bounties.json), ten bounties on the real gaps of this server.

### The page

- **`/bounty`** ("Bounty hunting", "Avis de recherche"), in the header on large screens and in the footer; the phone tab bar keeps its five entries.
- **Disabled by default.** Disabled, it is not a path of the site: the game port answers as for any unknown path (the C++ server's flow), no link leads to it, the bounties are not read. The switch is the text `bounty.enabled`, set on the "Public site" page of the admin, like indexing.
- **Content**: the introduction; where the search stands (the site's segmented gauge, one part per state: wanted, partly found, found); the bounties by category, with their counter; "how to send" and "we already have"; the automatic section.
- **A bounty**: its id (`COMBAT-1`), which is also its anchor (`/bounty#combat-1`, the targeted card gets a gold frame); its state (a tint, an icon and a word) and its priority; what it is, where it is used, what to look for, what we accept, found so far (restricted Markdown); where it was found (http or https links); the full list.
- **Full list**: as plain text under `/bounty/lists/<anchor>.txt`. Up to twelve lines, the page shows it too; beyond that, it only gives the link and the number of lines.
- **Languages**: a bounty is written in English, in French or in both. An empty language takes the text of the other, marked with its language (`lang`).
- **Categories**: a fixed list (battles, enemy AI, raids, other game modes, units, effects, art and interface, story and scripts, tables and archives, other), each with its icon and its label in both languages.
- **"How to send"**: the text `bounty.howto`. The Discord button is added to it when `site.discord_url` is set.
- Like the rest of the site: no JavaScript, no form, render cache (60 s), `ETag` and 304, rate limiting per address, tokens from `tokens.css` only.

### Automatic section

What the server itself knows about its gaps, with its own switch (`bounty.auto`, disabled by default). Three reports, all in memory: none reads the database or the disk, and they are only rebuilt when the page or a list is rendered (the rest comes from the cache).

| Report | Source | Text list |
|---|---|---|
| files the game requested and the server does not have | `content.Store.Misses`, the report of `/operations/missing-files` | `/bounty/lists/auto-files.txt` |
| missions of the game table without a battle | the catalog and the mission archive (neither archive nor hand-made battle) | `/bounty/lists/auto-missions.txt` |
| named units with a missing image (thumbnail, artwork, battle sprite) | the catalog and the index of the content's file names, built at startup (`content.Store.HasName`) | `/bounty/lists/auto-units.txt` |

- **The first report comes from requests**: anyone can request a path from the game port. The site only publishes what has the shape of a game file (under `/content` or `/mst`, letters, digits, `_`, `-` and `.`, six directories at most, one extension), 2,000 paths at most (the most requested), and only as plain text: never a link, never in the HTML of the page.
- The file name index dates from startup: a file added since is only counted at the next restart.
- Measured on the data of the test stack (2026-11-12): 46 missions without a battle out of 3,432; 490 units with a missing image out of 2,616 (331 without a thumbnail, 332 without artwork, 490 without a battle sprite).

### Where the bounties live

In the database, table `web_bounties` (extension migration `12112026_WebBounties`, SQL in the SQLite dialect): one row per bounty (unique public id, category, state, priority, rank, texts and links in JSON, full list). The package `internal/bounty` holds the model, the validation and the writes.

Why the database and not the overlay:
- a bounty is changed **without a restart**; the site serves it on the next request (`Site.Invalidate()` after each write; otherwise at most 30 s later);
- each write and its **log** line are in the same transaction;
- several instances of a server (PostgreSQL) read the same bounties;
- it is site content, like `web_content`, and not game data: no game response depends on it.

The bounties are also a section (`web_bounties`) of the full import and export of the overlay: a full import creates or replaces those it gives and keeps the others. Like the module's import, it rejects a list that has changed since its preview or that would exceed 500 bounties.

### Admin

`internal/webadmin/bounties`, registered by `cmd/bfserver/web_bounties.go`: "Bounties" entry of the Web menu (`/bounties`). Reading: "view" right; writing: `content.write`, origin and CSRF token, like the "Page texts".

- **List** by category, with the state of the public page and the link to its switches; change of **state** and **order** (one rank at a time, within the category) from the list.
- **Form**: identity, texts in both languages, full list, links. "Preview" renders the texts without writing anything; a rejection is shown next to its field; a stale version of the form is rejected (conflict). The version is the modification date, which advances by at least one second on each write: two writes in the same second do not both go through (review 5-13).
- **Deletion**: sensitive mode, with confirmation. The log keeps the texts of the bounty, not its list (only its number of lines and its fingerprint).
- **Export**: `GET /bounties/export`, the document `{"format": "bf-bounties", "version": 1, "bounties": […]}`, without date or row id: reimported as is, it changes nothing.
- **Import** in two steps: the dry-run check reads the document strictly (no unknown field), validates it and says what each bounty would become (created, replaced, unchanged; deleted or kept for those the document does not mention); the application, in sensitive mode, redoes the computation in a transaction: all or nothing. If the list has changed since the check (a change made in the meantime by another account), nothing is written: check again. An import does not take the list beyond 500 bounties (the creation bound): the check already says so (batch 128, reviews 5-08 and 5-09). The order of the document becomes that of the page. A checked import waits thirty minutes under a single-use token, tied to the account; the import page finds it again after the password is re-entered.
- **Log**: `bounties.create`, `bounties.update`, `bounties.state`, `bounties.order`, `bounties.delete`, `bounties.import` (and one line per bounty created, replaced or deleted), `bounties.export`.
- The three texts of the page are written in the "Page texts"; the bounty list leads there.

## "Public site" page of the admin

`internal/webadmin/publicsite`, registered by `cmd/bfserver/web_publicsite.go` (`/public-site`).

- **State**: switch, language, public address, indexing, bounties page (enabled or disabled, number of bounties per state, automatic section), proxies; visible and hidden gates (with the reason), units, units to capture, announcements, free pages; render cache and battle animations.
- **Clear the site cache** (`POST /public-site/cache`, right `content.write`, action `public_site.cache.clear` in the log).
- **Settings gathered**: ten keys, in English and in French, default value alongside. Three are switches, set in the site's default language only: `site.indexing`, `bounty.enabled` (the bounties page) and `bounty.auto` (its automatic section). Writing through `news.Texts.Set` and `Reset`, validation by `news.CheckText`, audit `texts.update` and `texts.reset`: no SQL in the package. A value equal to the default one leaves the database. A rejection is shown next to the field and nothing is written.
- **Free pages**: the list, the link to their editing and to the public page.
- **Preview**: absolute "Open" links if `BF_WEB_BASE_URL` is given (otherwise paths), and rendering of the texts in the page. Neither a frame nor a change to the content policy.
- The site is read by `webpublic.Current()`; after a write, `Site.Invalidate()`: the change is served on the next request.

## Touch-ups

- **Canonical link**: absolute `<link rel="canonical">`, next to the `hreflang`, only with `BF_WEB_BASE_URL`; never on an error page.
- **Lone card**: in a two-column grid (gates, home tiles, clocks), the last card of an odd number takes its whole row (container queries).
- `scripts/web-e2e.sh` passes on `BF_E2E_UNITS`, `BF_E2E_ONLY`, `BF_E2E_BROWSERS` and `BF_E2E_BASE_URL`.

## Still to do

- Search and browsing (batches 132 and 132b): a search in the announcements (title and text); a list of missions (by area, filterable) that would lead to the mission pages; the calendar of a chosen event (like `?gate=`); "where to get it" for the modes not covered (see above).
- Battle animation: CGG blend 2 remains to be identified (631 pieces, rendered with normal blending); avatars on two sprite sheets (pages `_L` and `_U`) have no animation; an attack wider than the stage is scaled down instead of keeping a whole scale; checked by Playwright in Chromium, Firefox 141 and WebKit 26, not on a real phone.
- Screenshot `w12-admin-reglages-1280.png`: a black rectangle covers part of the "Indexing" card. It is absent from the full-page screenshot and from the screenshots at 768 and 375 px: probable artefact of the headless capture, to be confirmed in a browser.
- "Where to get it": the modes and tables listed as "not covered" above.
- `/items` (plan, Q18).
- Bounties: the categories are a fixed list in the code (no category created in the admin); the unit file index dates from startup; the archive does not tell the server which battles are original (`mission_sources.json` is not loaded): the automatic section does not count them.
