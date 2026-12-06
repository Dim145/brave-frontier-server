# Web interface acceptance test (batch W14)

Final acceptance test of batches W0 to W14, done from the evening of 2026-11-11 to 2026-11-12 (Paris time). Code checked: `main` at `eda31aa`, plus the uncommitted batches (extension X7, security, quality). Overview: [../web.md](../web.md); deviations from the C++ server: [../intended-deviations.md](../intended-deviations.md).

- The `data/diff/…` directories and the `data/web/screens/recette-*` screenshots are outside git.
- No blocking defect. One minor display defect, three findings and what was not seen are listed [below](#defects-found).

## 1. Regression against the oracle

21 scenarios, 999 steps, server started with `BF_ACCOUNT_REMINDER=false BF_WEB_PUBLIC=false BF_WEB_GAME_PAGES=false`, empty overlay (new volume). Each run writes into a new directory and holds the oracle lock at each step.

| Mode | Result | Evidence |
|---|---|---|
| SQLite | **999/999** | `data/diff/w11/final-w14b2-230559` (stack `bf-w11`) |
| PostgreSQL (`BF_DB_DRIVER=postgres`, PostgreSQL 18.6) | **999/999** | `data/diff/w14/pg/recette-231738` (stack `bf-w14pg`) |
| S3 (`BF_STORAGE=s3`, RustFS 1.0.4, SQLite database) | **999/999** | `data/diff/w14/s3/recette-232104` (stack `bf-w14s3`) |
| Control: in-game pages and public site enabled (SQLite) | 998/999 | `data/diff/w11/actif-w14b2-230852`: only step #016 `/bf/web/terms.htm` of the `frame` scenario differs (our page, extension X3) |

- PostgreSQL and S3 scripts: `data/diff/w14/` (outside git), generated from `data/diff/w11/` by `data/diff/w14/generer.sh`. `data/diff/w14/lancer.sh pg` (or `s3`) brings up the stack, plays the regression and writes the summary; `data/diff/w14/demonter.sh` removes the stacks.
- The old scripts `data/diff/pg/` and `data/diff/s3/` have neither the switches nor the new-directory rule: do not use them any more.
- The ordering difference in `l7-raids` (two members of a room who entered in the same second, seen once in X7) did not come back: `l7-raids` 116/116 in all three modes.

## 2. Test suites

| Check | Result |
|---|---|
| `BF_GO_COPY=1 scripts/go.sh test ./cmd/... ./internal/...` | 61 packages green, 3 without tests; `go vet` without remarks; `gofmt` clean |
| SQL inventory on PostgreSQL (`TestPostgresInventory`) | 1,263 queries checked by `EXPLAIN`, 40 skipped (schema, transactions, PRAGMA) |
| Server tests on PostgreSQL (`-tags bfpgtest`) | 25 packages green on a PostgreSQL started with `max_locks_per_transaction=256` |
| The same, PostgreSQL with its default settings | 20 green, 4 failing: `out of shared memory` during a migration. A limit of the test bench, not of the server ([../postgresql.md](../postgresql.md#tests)) |
| Browser: `scripts/web-e2e-all.sh` | 16 journeys, 514 screenshots, 0 failures (`data/web/screens/suite.txt`) |

## 3. The real game on the emulator

Patched Android client 2.19.6.0 (`patch-apk.sh --accounts`, to `10.0.2.2:9970`), AVD `bf-test`, against an acceptance-test stack (`bf-recette`, image of the final code). Its database is a copy of the `bf-dev` one (`PRAGMA integrity_check`: `ok`); account "Ada". `bf-dev` was not touched. Screenshots: `data/web/screens/recette-<step>-….png`.

| # | Check | Result | Evidence |
|---|---|---|---|
| 1 | Startup, title, login, home | passed: daily wheel, daily tasks, login calendar (day 4 given), home | `recette-01-*` |
| 2 | A quest mission, from start to rewards | passed: "Monsters of the Prairie" (mission 11), `MissionEnd`, loot, captured unit, level up | `recette-02-quete-*` |
| 2 | A Vortex mission | passed: "Garden of Imps" (mission 102911); the daily task "Vortex Venturer" gets ticked | `recette-02-vortex-*`, `recette-02-taches-du-jour-apres.png` |
| 3 | A summon at a gate | passed: Rare Summon, 3 gems taken (56 → 53), unit "Kaiser Glowy" (`GachaAction`) | `recette-03-*` |
| 4 | A gift sent from the admin, claimed in game | passed: campaign with one selection (5 gems, 10,000 zel, 2 tickets), "Receive All" in the game; the admin shows 3 gifts claimed, campaign finished | `recette-04-*` |
| 5 | A window of `server/rules.json` written from the admin closes a mission | passed, without a server restart: starting mission 12 is rejected at once with the rule's message; the tile leaves the list at the next `PermitPlace`; rule removed, the tile comes back | `recette-05-*` |
| 6 | In-game pages: announcements (title and home), terms, credits, contact, Account | passed; the page's Close button closes the WebView; contact after overriding `contact_url` and a restart | `recette-06-page-*` |
| 6 | Frontier Hunter hall (never seen before) | passed: the hall opens, Reward List opens our page with `frohunId=97` and `frohunInfo=1` then `2` | `recette-06-fh-hall-evenement-97.png`, `recette-06-page-frontier-hunter-97*.png` |
| 6 | Brave Slots (never seen before) | passed: the machine opens (home › Rewards › Slots), "View Prizes" opens our page, a pull is played (`SlotAction`) | `recette-06-brave-slots-*`, `recette-06-page-brave-slots.png` |
| 6 | Contents of a gate | **not seen in the game**: `gacha_contents_url` filled in and picked up at restart, but a gate's screen has no button to this page. Page checked outside the client, at the WebView's size: 18 gates listed, "Honor Summon" in 4 rarities and 33 units, without horizontal scrolling | `recette-06-page-portail*.png` |
| 6 | Referral | **not seen in the game**: no button of the Global client opens it (known). Page checked outside the client | `recette-06-page-parrainage.png` |
| 6 | Level set by the admin | passed: level 30 written on the player's record, read in the game at the next login | `recette-05-regle-retiree-tuile-revenue.png` |
| 7 | Extension X7: a Frontier Hunter event that is not the latest | passed: event 60 chosen by the page, controlled restart from the admin, the hall opens on it (quests "… 60", page with `frohunId=60`), the quest "Entrance 60" (mission 1006000) is played through to the score (SSS) | `recette-07-*` |
| 7 | Back to the original event | passed: file deleted by the page, restart, the hall goes back to event 97 (quests "… 96") | `recette-07-fh-hall-retour-97.png`, `recette-07-fh-quetes-retour-97.png` |
| 8 | Public site: home, `/week`, a unit page and its animation | passed: `/units/10017`, artwork and animated battle sprite (APNG, 4 idle frames, 25 attacking), "Battle" view | `recette-08-*` |

Seen along the way:

- **Recovery**: `bfserver admin-reset-password admin` on the acceptance-test stack gives a temporary password; the change is forced at the first sign-in.
- **Controlled restart** (`BF_WEB_RESTART=true`): the password is asked again, the action is in the log (`server.restart`), Docker restarts the server in 3 seconds. Log: `forge: frontier_hunter.json taken: Frontier Hunter event 60 is the running event`.
- **Warning of the X7 page, verified**: after going back to event 97, the hall shows the service earned in event 60 (`ChallengeBase: event 97 … 7725 service`). Changing event in the middle of the week does mix the two.
- **Account level**: Randall and the Survey Office open at level 8, after their introduction dialogues. The account did not need to be levelled up to reach the hall or Brave Slots.
- Audit log of the acceptance-test stack: `data/web/screens/recette-journal-audit.txt`.

## Defects found

| Defect | Severity | Outcome |
|---|---|---|
| Title screen: the terms page opened **after** the News page, in the same session, is displayed enlarged and cut off on the right (`recette-06-page-conditions-apres-news.png`). Opened first, it is correct (`recette-06-page-conditions.png`) | minor, display | not fixed: to reproduce and study (the client's "Terms and Conditions" window seems to keep the scale of the previous page) |
| A window written while a player has the mission list open: the tile stays listed until the next `PermitPlace` (login or end of battle). The start is rejected with the message | client limit | noted in the limits ([../web.md](../web.md#known-limits)) |
| Rare Summon gate: the confirmation window announces "Summon once for 1 Brave Summon Ticket", and the summon takes 3 gems; the 2 tickets remain (`recette-03-invocation-taux.png`, `recette-03-invocation-fiche.png`) | finding, outside batch W14 | not studied: to compare with the oracle (text and deduction come from the ported game, not from the web interface) |
| `-tags bfpgtest` bench: `out of shared memory` with a PostgreSQL at its default settings when all packages run together | test bench | documented: `max_locks_per_transaction=256` ([../postgresql.md](../postgresql.md#tests)) |

## Not seen

- The contents of a gate and the referral **in the client** (no button): pages checked outside the client only.
- The terms acceptance box of the first launch (same page and same window as the title's Terms).
- The Frontier Hunter end-of-week claim after an event change (it only opens on Monday).
- The game against `bf-dev` after its APK was put back: not run, so as not to write anything into its database.
- The real phone: the acceptance test was done on the emulator.

## State left

- Emulator: `data/out/bf-accounts-10-0-2-2-9960.apk` reinstalled (same SHA-256 fingerprint as before the acceptance test), then shut down.
- Stacks `bf-recette`, `bf-w14pg` and `bf-w14s3` destroyed with their volumes and images; acceptance-test APK deleted; oracle lock free.
