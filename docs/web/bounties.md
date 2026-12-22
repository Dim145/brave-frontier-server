# Bounties in the admin

A bounty says what the server is missing, for the community to find. The public page `/bounty` is
described in [public-site.md](public-site.md#bounties); this file describes how it is written.

`internal/webadmin/bounties`, registered by `cmd/bfserver/web_bounties.go`, at `/bounties` ("Communicate"
in the menu by task). Reading: "view" right; writing: `content.write`, origin and CSRF token.

## The board

- The first line says whether visitors can read the board, and leads to the switch of the page.
- The bounties are cards by category, with their state (wanted, partly found, found). The tabs are
  addresses: `?state=wanted`, `partial`, `found`.
- One button changes the state; the receipt can undo it. The arrows move a bounty by one place in its
  category. Both work without script.
- Below: import and export, then, folded, the texts of the page and its settings.

## Writing a bounty

- A new one starts from a model (`/bounties/new?model=` `battle`, `image`, `story` or `event`), from another
  bounty (`?from=<id>`) or from nothing. The models are written in English and in French; the words between
  brackets are to be replaced, and the page says so as long as they are there.
- The identifier is proposed by the server: the prefix the category already uses and the next number. Left
  empty, the server picks it when it writes.
- First what the visitor reads: title, what it is, what to look for, what we accept. The other language is
  folded; empty, it takes the texts of the first. Then category, state and priority. The identifier, the full
  list and the sources are expert settings.
- Beside the form: the bounty read back in one sentence, what it lacks to get answers (these points refuse
  nothing), and its rendering in both languages. "Preview" refreshes them without writing.
- **A bounty holds no reward**: the game and the site promise nothing to those who find. The sentence reads
  back what is wanted and what is accepted. To thank somebody, send a gift from their sheet.
- A rejection is shown next to its field and keeps what was typed. A stale version is rejected (conflict): the
  version is the modification date, which advances by at least one second on each write (review 5-13).
- After a write, the sheet shows the receipt and what to do next: turn the page on, or announce it: `/news/announce` opens with a title ("Wanted: …", "Found: …"), a text and the link to the public page when the site has an address.

## Deletion, import, export, log

- **Deletion**: sensitive mode, with confirmation. The log keeps the texts of the bounty, not its list (only its number of lines and its fingerprint).
- **Export**: `GET /bounties/export`, the document `{"format": "bf-bounties", "version": 1, "bounties": […]}`, without date or row id: reimported as is, it changes nothing.
- **Import** in two steps: the dry-run check reads the document strictly (no unknown field), validates it and says what each bounty would become (created, replaced, unchanged; deleted or kept for those the document does not mention); the application, in sensitive mode, redoes the computation in a transaction: all or nothing. If the list has changed since the check (a change made in the meantime by another account), nothing is written: check again. An import does not take the list beyond 500 bounties (the creation bound): the check already says so (batch 128, reviews 5-08 and 5-09). The order of the document becomes that of the page. A checked import waits thirty minutes under a single-use token, tied to the account; the import page finds it again after the password is re-entered.
- **Log**: `bounties.create`, `bounties.update`, `bounties.state`, `bounties.order`, `bounties.delete`, `bounties.import` (and one line per bounty created, replaced or deleted), `bounties.export`.

## Tests

`BF_GO_COPY=1 scripts/go.sh test ./internal/webadmin/bounties/`: list and tabs, creation, models, copy and
proposed identifier, rejections, conflict, state and its undo, order, deletion, rights, CSRF, import and export,
and the public site after each write. Browser: `docker/e2e/bounties.py`.
