# Search by task, help, first steps, server health

What guides an operator across the whole admin ([../web.md](../web.md)). The same facts come from
the MCP tools `admin_search`, `setup_check` and `server_health` ([mcp.md](mcp.md)).

## Search by task

The box "What do you want to do?" and `GET /search?q=…` answer first with what one can do, then with
the records that carry the name. `/search` works without a script; the box shows the same groups while
typing (`/search?format=json`): Do something, Players, the game content, Pages and settings, Help.

- **Registry** (`internal/webadmin`): `tasks.go` holds the entries of the menu, `journeys.go` the
  guided journeys and, for each page, one line, its synonyms in English and French, the MCP tool that
  does the same and its help section. A new journey is one more entry of `journeys`.
- **Matching** (`finder.go`): case and accents are ignored; both languages are always searched; one
  typing error is accepted from five letters on, two from eight, a swap of two letters at four. Short
  words ("a", "un", "the") do not count. What one does comes before pages, pages before help.
- **Players**: the words no task recognises are searched as a name. "give Alice" leads to her sheet
  and to "Give to Alice".
- **Rights**: an account is offered only what it may open.

The palette is a combobox: the focus stays in the field, arrows move, Enter opens (Ctrl+Enter in a
tab), Escape closes.

## Help and glossary

`GET /help` (`help.go`, `templates/help.html`): "How do I…" by intent, each with a short answer and a
link into the journey; then the words of the admin (the six states, the effect scale, overlay, draft,
dry run, version) and those of the game. Every entry and every word has an anchor (`/help#vortex`) and
is found by the box.

The header of a page links to its section: the anchor is the field `Help` of its entry in
`journeys.go` (`pageNotes`), or `webadmin.HelpAt(p, anchor)` in a handler.

## First steps of a new install

A block on the home page of the accounts that may manage accounts (`setup.go`), from
`diag.Service.Setup`: the first password, a personal owner account, the initial account disabled, a
second step at sign-in, the game tables, the game files (a sample of unit pictures), the backups, the
addresses (`BF_PUBLIC_HOST`, `BF_WEB_BASE_URL`), and the notifications when they are on. Each line says
why it matters and leads to where it is done.

The block is one line under the header ("First steps, 2 of 8 done", a mark per step, "Show"): it opens in
place without a script, and is open by itself only while nothing at all is done. Once all are, "Put this away" hides
it (cookie `bfadmin-setup`); it comes back as soon as one stops being true.

The MCP tool `setup_check` leaves the steps about administrator accounts out, and says so: a key never
reads them.

## Server health

`/operations` (`internal/webadmin/challenges/health.go`, from `diag.Service.Health`): one sentence, the
problems first with what to do, then the figures and what is normal. The tables by handler and by route
are folded below.

| Figure | Normal | Players feel it |
|---|---|---|
| Game requests that fail | up to 1% | above 10% |
| Answer time of the game (95% of the requests) | up to 0.5 s | above 3 s |
| Web requests in 5xx | up to 1% | |
| Round trip to the database | up to 0.1 s | no answer |
| Memory | up to 4 GiB | |
| Tasks in progress (goroutines) | up to 5,000 | |

Shares and times are judged from 50 requests on. The figures count since the start of the process.

## Tests

`internal/webadmin` (`TestSetupTexts`, `TestSetupBlock`), `internal/webadmin/search`,
`internal/webadmin/challenges` (`TestHealthTexts`, `TestOpsPages`), `internal/diag` (`TestSetup`,
`TestHealth`), `internal/mcpadmin` (`TestAdminSearch`, `TestSetupAndHealthTools`), `cmd/bfserver`
(`TestSearchByTask`, `TestHelpLinks`: every link and every anchor exists).
