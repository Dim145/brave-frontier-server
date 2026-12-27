# Web admin: the balance overlay (batch W3)

The **Overlay** section of the admin (`/overlay`) manages the files of `BF_BALANCE_ROOT`: what the server does with them (applied, awaiting restart, rejected), the JSON editor of expert mode, the versions and the return to one of them, import and export, and the controlled restart. The domain editors (missions, gates, events, announcements, gifts: batches W6 to W10) rely on the same service (`internal/overlay`). Core: [docs/web.md](../web.md).

## What is guaranteed

- **Same verdict as the server.** Each file is validated as a dry run by the validator of its loader, without global state: `internal/forge/validate.go` (rules.json, tuning.json, capture.json, starter.json, MST tables, archive envelope), `internal/forge/vortex.go` (vortex.json, extension X6: `ValidateVortex`, the startup reader without recording anything), `internal/forge/frontier_hunter.go` (frontier_hunter.json, extension X7: `ValidateHunterEvent`, likewise), `internal/archive/validate.go` (gacha.json, ai.json, boss_drops.json, handmade battles), `internal/gme/summon/validate.go` (gate rotation), `internal/gme/events/validate.go` (event and Bazaar rotation, validated together; login calendar), `internal/gme/boot/validate.go` (announcements). The pure functions of the loaders are reused; the rest follows their code step by step, without modifying it. One test per file loads the same bytes through the real loader and compares the reports (`forgeStatus.php`): valid, rejected, records discarded.
- **On the complete proposed state.** Validation looks at the changed files, the other files of the overlay as they are, and the image. Dependencies between files read at startup are computed as at the next startup: `gacha.json` against `gacha_mst` and `gacha_effect_mst` (merged), `summon_rotation.json` against `gacha.json` and `gacha_category_mst`, `event_rotation.json` and `event_exchange.json` together ("broken Bazaar" fallback included). Deleting `gacha.json` while the rotation names a gate it adds is therefore blocked, with the reason. The other references (units, items, missions, tokens…) are the ones in service.
- **Nothing written without validation.** A rejected file, or a change that would make another file rejected, or that would prevent startup, is not written. A file already rejected and not touched blocks nothing.
- **Atomic write.** `storage.WriteFileAtomic`: on disk, a hidden temporary file in the same directory (`.<name>.tmp-…`, which the forge, the handmade battles and the announcements ignore), `fsync`, `rename`, `fsync` of the directory; in S3, a synchronous `PutObject` (finished on return), the index updated, a deferred write of the same key forgotten, and a listing of the overlay started before the write that does not make it disappear.
- **Optimistic concurrency.** Each form carries the SHA-256 digest of the file it was prepared on; a file changed in the meantime (another tab, another account, an external tool) is a **conflict**: nothing is written, the page shows the differences with the current content. Only one write at a time.
- **All or nothing.** An import (or any change of several files) writes in dependency order (tables, archives by records, whole files, then files reloaded hot); at the slightest error, the files already written are restored. Versions and audit lines are in a single transaction.
- **ISO.** The admin writes only into the overlay; the server reloads its files itself. Empty overlay: nothing changes (bfdiff 999/999, switches disabled).

## File states

| State | Meaning |
|---|---|
| applied | in effect: reloaded hot, or read at startup and unchanged since |
| partly applied | in effect, records, rules or announcements discarded (list in the file sheet) |
| awaiting restart | read at startup and changed (added, modified, deleted) since: the game still serves the previous version |
| reload imminent | reloaded hot, written less than 2 s ago (rules.json, handmade battles) or not reloaded yet (starter.json: at the next tutorial end) |
| rejected | the server keeps the image, or the last good copy (rules.json, tuning.json, capture.json, announcements) |
| not read by the server | a file that nothing reads (`server/archive/<other>.json`, unknown table, path missing from the registry): rejected at startup in `forgeStatus.php`; never "awaiting" |
| modified outside the admin | written (or deleted) by hand or by a tool: its content becomes an "outside the admin" version as soon as the file list is looked at, and before any write by the admin; the state stays so until the next write by the admin |

The startup digest of a file read at startup is taken when the admin starts, just after the server; the startup verdict comes from the forge report. The dashboard counts the files awaiting restart and offers the restart.

### Reading the state (batch 129)

The dashboard and the Overlay page go through `List` (`internal/overlay/listcache.go`):

- **A single walk** of the directory (or of the bucket index, without a request) gives the size, the date and the ETag (S3) of each file.
- **Cache**: the digest, the size and the dry-run verdict of a file are kept with its stamp and that of each overlay file its verdict read (missing ones included). They are reused as long as none of these stamps changes. Without a change, a display reads no file.
  - `client_units.json` and `client_texts.json` read the overlay outside the service: their verdict depends on all its files. Taken from their 30 s memory, it is reused only until that memory ends. The files of `server/client_texts/` and `client_texts.json` are validated together, once for the whole list.
  - A file changed outside the service (size, date or ETag), added or deleted is reread at the next walk. A read error is never kept.
  - Each write by the service (save, import, return to a version, deletion) empties the cache.
  - Outside the overlay (tables and archives of the image, client content, startup data), nothing is watched: these do not change in service.
- **At startup**, the cache is filled in the background ("overlay: state prepared" in the log), like the catalogue.
- **Timeout**: the Overlay panel never waits longer than the dashboard timeout (3 s). Past this timeout, it shows "unavailable". The computation under way finishes and fills the cache for the next display. Only one computation runs at a time.
- Measurement on a copy of the `bf-dev` overlay (18 files, 4.1 MB, local disk, machine loaded by the test suite):
  - before, first display 17.9 s, then 0.13 to 0.36 s, then 8.4 s 35 s later (verdicts of `client_units.json` and `client_texts.json` validated again at the end of their memory);
  - after, 3.0 s at most during the startup preparation ("unavailable" panel), then 6 to 20 ms, 35 s later included.

## Files (appendix C of the plan)

| Path | Read | Export domain |
|---|---|---|
| `server/rules.json` | hot, every 2 s | rules |
| `server/tuning.json`, `server/capture.json`, `server/starter.json` | hot | bonus |
| `server/vortex.json` | at startup (Vortex days, extension X6: [missions.md](missions.md#vortex-days-extension-x6), [../intended-deviations.md](../intended-deviations.md)) | missions |
| `server/frontier_hunter.json` | at startup (Frontier Hunter event in service, extension X7, or events in turn each week, extension X30: [challenges.md](challenges.md#event-in-service-extension-x7), [../intended-deviations.md](../intended-deviations.md)) | challenges |
| `server/raids.json` | at startup, after the archives, then within 2 s of a change and whenever the AIs change (extension X23); original raids, extension X8: [challenges.md](challenges.md#original-raids-extension-x8), [../intended-deviations.md](../intended-deviations.md); validated against the AIs in service: import `server/archive/ai.json` first. A rejected file keeps the raids taken before | challenges |
| `server/client_units.json` | at startup, on the first load of a table (units published to the client, extension X9, and sheets added to the unit archive, extension X10: [units.md](units.md#units-published-to-the-client-extension-x9), [../intended-deviations.md](../intended-deviations.md)); validated against the tables of the image and the tables of the client, not against what is in service: a single import, a single restart | balance |
| `server/client_texts.json` | at startup, after the tables (client texts per language, extension X13: the French column of the client dictionaries, [../intended-deviations.md](../intended-deviations.md#x13-client-texts-per-language-serverclient_textsjson-multilingual-batch-b3-2026-11-13)); validated against `F_RESOURCE_MST` and the content dictionaries, and against `BF_LANGUAGES` (`fr` listed): a single import, a single restart | balance |
| `server/client_texts/sgtext_<name>.json`, `server/client_texts/server.json` | at startup: the same texts, one file per dictionary (extension X13, since 2026-12-24); a dictionary's file replaces what `server/client_texts.json` says about it; each file has its verdict, its history and its way back; one refused alone counts as absent | balance |
| `server/client_units_workshop.json` (`server/client_units_atelier.json` in an overlay written before 2026-12-06) | at startup, **with** `server/client_units.json`, as a single file (extension X17: [../intended-deviations.md](../intended-deviations.md#x17-two-published-unit-files-serverclient_units_workshopjson-content-creation-workshop-batches-at1-and-at2-2026-11-16)): same shape, `units` may be missing there along with `items`; an id in both makes the whole set rejected. The verdict of each of the two is that of the whole set, the other read in the proposed state (dependent on each other). Written by the creation workshop, which regenerates it entirely at each publication ([workshop.md](workshop.md)): a manual change is lost at the next publication. Missing from the fixed paths | balance |
| `server/client_places.json` | at startup (extension X20: [../intended-deviations.md](../intended-deviations.md)): `format`, `dungeons` and `missions` (ids of the server tables), `lands` (rows of `F_LAND_MST`); the server rows of these places published in `F_DUNGEON_MST` and `F_MISSION_MST` of the client. Verdict against the `dungeon_mst`, `mission_mst` and `area_mst` overrides of the proposed state (dependent on them). Written by the creation workshop, which regenerates it at each publication ([workshop.md](workshop.md) § "AT6"); importable. Missing from the fixed paths | missions |
| `server/client_raids.json` | at startup (extension X21: [../intended-deviations.md](../intended-deviations.md)): `format`, `quests`, `bosses` and `maps` (ids of the server raid tables), `elemental_locks` (rows of `F_RAID_ELEMENTAL_LOCK_MST`); the server rows of these quests (and of their placements, conditions, harvest points, routes), bosses (and parts) and maps (and points) published in the `F_RAID_*` tables of the client, never `F_RAID_BATTLE_GROUP_MST`. Verdict against the `raid_*` overrides of the proposed state (dependent on them). Written by the creation workshop, which regenerates it at each publication ([workshop.md](workshop.md) § "AT8b"); importable. Missing from the fixed paths | défis |
| `server/guild_raid.json` | at startup if `BF_GUILD_RAID=true`, or "Reload" in Guild raids (extension X18: [../guild-raids.md](../guild-raids.md)); verdict of its reader (`guildraid.ParseContent`). Its state compares the file with the data **in service**, not with the startup digest, since "Reload" changes them without a restart: applied if they are equal, awaiting otherwise, not read when the mode is disabled. Before 2026-11-23 it was not in the registry and stayed "awaiting" despite the restarts | challenges |
| `server/arena_bots.json` | hot, at the next Arena search after a change (generated Arena bots, extension X27: [challenges.md](challenges.md#arena-bots-extension-x27), [../intended-deviations.md](../intended-deviations.md#x27-varied-arena-bots-set-by-the-admin-improvements-study-2026-12-12)); verdict of its reader (`forge.ParseArenaBots`) | challenges |
| `server/comeback_gift.json` | hot, at the next login after a change (comeback gift, extension X29: [gifts.md](gifts.md#comeback-gift-extension-x29), [../intended-deviations.md](../intended-deviations.md#x29-comeback-gift-after-an-absence-improvements-study-2026-12-12)); verdict of its reader (`forge.ParseComebackGift`) | bonus |
| `server/client_scripts/<language>/<group>.json` | hot, within 2 s of a change (quest dialogues by language, extension X41: [../intended-deviations.md](../intended-deviations.md#x41-quest-dialogues-by-language-serverclient_scripts-2026-12-26)): the texts of the event scripts, one file per map, quest or event. The files are validated together: a script that two files of a language hold comes from the first in the order of their names. A rejected file leaves its scripts in English | balance |
| `server/unit_mst.json` | at startup | balance |
| `server/mst/<table>.json` | at startup (126 tables, list checked against `internal/cache`) | depending on the table: gates, missions, login, news, events, challenges, otherwise balance |
| `server/archive/gacha.json`, `summon_rotation.json` | at startup | gates |
| `server/archive/event_rotation.json`, `event_exchange.json` | at startup | events |
| `server/archive/login_campaign.json` | at startup | login |
| `server/archive/ai.json` | at startup, then within 2 s of a change (extension X23): merged again over the game's AIs, the hand-made battles checked again (one waiting for a new AI is served, one that loses its AI leaves the overlay); a rejected file keeps the AIs in service. Since extension X11, an own condition may carry a text parameter (`"2,4"`) and an AI 72 actions ([../intended-deviations.md](../intended-deviations.md)) | missions |
| `server/archive/boss_drops.json` | at startup | bonus |
| `server/missions/<id>.json` | hot, every 2 s | missions |
| `news/posts.json` | hot | news |
| `content/<TABLE>/…` | read-only (batch W15) | — |

The domain ids were French before 2026-12-06 (`regles`, `portails`, `evenements`, `connexion`, `annonces`, `defis`, `equilibrage`; `tout` for a complete export): an envelope written then still imports, for good, and a former id in `?domain=` still selects its domain.

**The `workshop/` directory of the root** (pending files `workshop/uploads/<sha256>`, published files `workshop/content/content/…`: [workshop.md](workshop.md)) is not the overlay: the walk skips it (`listcache.go`, `WorkshopDir`), it appears neither in the Overlay page, nor in its verdicts, nor in the export; a path under `workshop/` is rejected by `Write` (unknown to the registry). A `workshop` directory lower down (`server/archive/workshop/`) stays listed. The same holds for the `atelier/` directory that the code before 2026-12-06 created (`atelier/depot/`, `atelier/contenu/`; `WorkshopDirLegacy`): it is never moved, and the workshop still reads it.

## Pages

| Route | Right | Role |
|---|---|---|
| `GET /overlay` | view | files, state, figures, files awaiting restart, kinds of files; filter by domain |
| `GET /overlay/file/{path}` | view | state, server verdict (discarded elements), sheet, content, differences with the image (whole file of `server/archive`), versions; deletion |
| `GET /overlay/edit[/{chemin}]`, `POST /overlay/edit` | content | JSON editor (expert mode): "Check" (verdict before and after, differences, effects) or "Save"; 16 MiB, 32 for `server/client_texts.json` (form in `multipart/form-data`: the text goes as is, without the inflation of URL encoding that rejected from about 10.7 MiB, review 5-11) |
| `POST /overlay/delete` | content | deletion (confirmation); the last version stays |
| `GET /overlay/versions[/{id}]` | view | versions, one version and the preview of the return |
| `POST /overlay/versions/{id}/restore` | import, **sensitive mode** | return to a version, single-use token |
| `GET /import`, `POST /import` | import | upload of an envelope or a single file (16 MiB; 32 with `server/client_texts.json`), then preview |
| `GET /import/{token}`, `POST /import/{token}/apply` | import, **sensitive mode** | file-by-file preview; all-or-nothing application, single-use token |
| `GET /export`, `GET /export/download?all=1 \| domain= \| path=` | view | full export, by domain, by file (audited) |
| `GET /restart`, `POST /restart` | view; owner, **sensitive mode** | "Going live": the changes that wait, in words, what a restart does, controlled restart |
| `POST /restart/request`, `POST /restart/requests/{id}/withdraw` | content (own request) | asks an owner to restart, with an optional note; takes the request back |
| `POST /restart/requests/{id}/decline` | owner | answers no, with an optional reason |
| `GET /overlay/schedule/{token}`, `POST /overlay/schedule/{token}` | content; the restart: owner, **sensitive mode** | give a date (and a return date) to a change checked as a dry run (extension X31) |
| `GET /overlay/scheduled`, `POST /overlay/scheduled/{id}/cancel` | view; content | the changes waiting, the last ones written, failed or cancelled; cancel one |

Two-step operations (import, return to a version) carry a **single-use token**: the prepared operation is kept in memory for 30 minutes, tied to the account, and consumed at application (a double submission replays nothing). Eight tokens at most per account and per kind: returns prepared while browsing versions do not evict a checked import (review 5-12). Sensitive mode (`Mux.Sensitive`) asks for the password again after 10 minutes; one then comes back to the preview. A form larger than its limit (1 MiB, 17 MiB for the editor and the import: `Mux.Upload`) gets an "Upload too large" page (413).

**The files of `server/client_texts/`** (a hundred) are folded under one line, with the number that wait or are refused, on the pages Overlay, Export, "Going live" and in the preview of an import, as soon as there are more than three; a file that would be refused stays in full in the preview. No file of the folder gives the number of `F_RESOURCE_MST` in its own state: the Overlay page says once, above that line, what the startup published with all the files of client texts together ("Client texts in service since the startup: 115655 "fr" texts in 103 dictionaries; 103 dictionaries published with this column, F_RESOURCE_MST v7449230."), whenever it lists a file of the folder, and `overlay_list` gives the same sentence in `client_texts` (since 2026-12-26; before, with one file per dictionary, this number was in the startup log only). The import of the whole folder (about 11 MiB) is over the 8 MiB that a scheduled change keeps (X31): it is applied at once.

**The files of `server/client_scripts/`** (quest dialogues, extension X41, a few hundred at term) fold the same way, in their own block, on the pages Overlay and Export and in the preview of an import. They are read live: they never wait for a restart, so "Going live" does not list them. Above their line, the Overlay page says once what the server serves of them ("Quest dialogues in service: 40 "fr" scripts, 40 lines in 40 files."), whenever it lists a file of the folder; `overlay_list` gives the same sentence in `client_scripts`.

Next to them the server keeps `server/.client_texts_versions.json`, its record of the numbers the client's dictionaries were published under ([X13](../intended-deviations.md#x13-client-texts-per-language-serverclient_textsjson-multilingual-batch-b3-2026-11-13)). It is a hidden file, like the temporary files of a write: these pages do not list it, an export does not carry it and nothing here writes it. Leave it where it is: it is what keeps a changed dictionary from taking a number the players already hold.

## Versions and audit

- Table `admin_overlay_versions` (migration `09112026_AdminWeb`): path, digest, size, content, origin (`admin`, `import`, `rollback`, `external`), audit line, date, account. A deletion is a version with an empty digest. **50 versions per path**; beyond 16 MiB, 32 for `server/client_texts.json` (or a content that is not UTF-8 without a null byte), the digest and the size are kept without the content (no return possible).
- Audit: `overlay.write`, `overlay.delete`, `overlay.import`, `overlay.rollback`, `overlay.reject` (validation), `overlay.export`, `server.restart`. Target `file` and the path; before and after: digests, size, verdict; **never the content**.
- The overlay is not in `pg_dump`: back up the volume (`bfbalance`) or replicate the bucket; the versions in the database cover most of it. The full export is a backup that can be reimported as is.

### A version in words

`overlay.Readable` turns the difference between two contents into records and fields: the record by its name, the field by a word (`price` is "Price"), the value before and after, a date as a date. The pages of a file, of the versions and of "Going live" show it; the raw difference stays folded under "Technical details". "Go back to this version" reads back what the file becomes and when players see it; today's content stays in the versions. What it cannot name keeps the field's name in the file; a content that was not kept is said so.

## Import and export

Envelope (plan § 4.13):

```json
{"format": "bf-web-export", "version": 1, "exported_at": "2026-11-09T12:00:00Z",
 "server_commit": "a1b2c3d", "domain": "gates",
 "files": {"server/archive/gacha.json": {"format": 1, "file": "gacha.json", "records": []}},
 "records": {}}
```

- Each file is in the forge format, as is (a file that is not JSON goes as text). A single file, without an envelope, is accepted: its path is deduced from its content (`format`, `language` and `dictionary` of a file of `server/client_texts/`, or `format`, `language` and `server` alone of its `server.json`, `table` of an MST override, `file` of an archive, `page`/`posts`, `first_week`/`slot_tiles`, `days`/`always_open`/`weekend_opens_all` of `vortex.json`, `format` and `event` alone, or `format`, `rotation`, `first_week` and `weeks` alone, of `frontier_hunter.json`, `format` and `enabled` with the fields of the Arena bots alone of `arena_bots.json`, `format`, `enabled` and `gifts` with `absent_days` and `text` alone of `comeback_gift.json`, `format` with `quests` or `drops` of `raids.json`, `format` with `units` as a list of `client_units.json`, `format`, `language` and `texts` alone of `client_texts.json`…), or is chosen. `{"format": 1}` alone does not tell its file: the path is chosen.
- Strict reading: a single JSON, UTF-8, 16 MiB at most (32 with `server/client_texts.json`, whose size does not count in the 16), unknown envelope keys rejected, only overlay paths that the admin writes.
- The whole `server/client_texts/` folder goes in one envelope (`overlay-import.json`, written by `scripts/content_fr.py build`).
- An imported file identical to the current one (same JSON, formatting aside) is not rewritten: a file read at startup does not go "awaiting" for nothing.
- The `records` sections (page texts, gift campaigns) are declared by the batches in charge of them (`Service.RegisterRecords`); an unknown section is rejected.
- A section may give the digest of what it would rewrite (`RecordSection.State`; the bounties do so): taken at preview (`CheckRecords`), compared before the write and in the application transaction. Changed in the meantime (another account modified a bounty), the import is rejected and must be sent again (batch 128, review 5-09).
- All or nothing: if a section fails after the files are written, each file is restored to its previous version, and a file that the import created is deleted (review 5-10).

## Controlled restart

`BF_WEB_RESTART=true` (default `false`) shows "Restart" to an owner. The server stops as on `SIGTERM` (listeners closed cleanly, S3 writes sent, database closed), then exits with **code 3**, which Docker's `unless-stopped`, `always` and `on-failure` policies all restart. Without the variable: `docker compose restart bfserver`.

### "Going live" (`/restart`)

- **The changes that wait** (`Service.PendingChanges`): one entry per file changed since startup, with its name, who wrote it, when, the audit note, and what differs from what the server read at startup, in words. Each says when players get it and leads to the version to go back to.
- **What a restart does**: how many players are in the game now, and what they lose (a network error for a few seconds, a battle in progress that may not count; nothing saved is lost).
- A file that would stop the server from starting takes the first place, with "Fix the file"; the restart is then folded under "Restart all the same".
- **Requests**: an account that writes content but cannot restart (editor) asks an owner. Table `admin_restart_requests` (author, note of 300 characters at most, date, state `pending`, `done`, `declined`, `withdrawn`, who answered and why); one pending request per account. Owners see it on this page and in the home page's queue. A restart from the admin closes every pending request as done; a refusal gives its reason. The author reads the answer here for seven days. The permission matrix is unchanged.
- Audit: `server.restart.request`, `server.restart.decline`, `server.restart.withdraw`. MCP tools: `going_live`, `restart_request`, `restart_request_decline` ([diagnostics.md](diagnostics.md)).

## Scheduled changes (extension X31)

A change the server would accept can be written later, by itself (`internal/overlay/schedule.go`, docs/intended-deviations.md X31):

- `Service.Validate` keeps every dry run it would accept for two hours in memory (32 at most, 32 MiB in all, 8 MiB per change) and gives its token in `Report.Token`. The preview of each form shows the shared component `c-schedule` (`{{template "c-schedule" .Token}}`, in the "ok" branch), a link to `/overlay/schedule/{token}`. The workshop and the import do not show it.
- The page gives the date of the write, in server time (one minute to 400 days ahead), an optional date of return to today's content, a label, and for a file read at startup a controlled restart just after (owner, `BF_WEB_RESTART=true`). The change is checked again when it is scheduled.
- Table `admin_overlay_schedule` (migration `13122026_OverlaySchedule`): date, label, paths, files (content, hash prepared on, hash after), restart, state (`pending`, `running`, `done`, `failed`, `cancelled`), reason of a failure, author, `undo_of` for a return.
- The scheduler (`RunScheduler`, started with the overlay, every 30 seconds) writes each change whose date has come through `Service.Write`, origin `schedule`, on behalf of its author: version, audit line, verdict. A file changed meanwhile or a change now rejected fails with its reason; a return runs only if its change was written. Several scheduled changes of one file chain (a change prepared on today's file is accepted on what an earlier scheduled change left).
- Each change is taken (`running`) by one scheduler before it is written, so several instances on one database write it once. A change still `running` ten minutes later was cut by a stop and fails with that reason.
- Audit: `overlay.schedule`, `overlay.schedule.cancel`, `overlay.schedule.fail`; the writes themselves are `overlay.write` lines.
- The home page's "Coming up" list shows the changes of the next 14 days and the failures of the last 14 days.

## For the domain batches (W6 to W10)

`internal/overlay`:

- `overlay.New(Config)` is built by `cmd/bfserver/web_overlay.go`; a domain module receives it through its factory (to be wired in its `web_<module>.go`, for example by reading `overlayService.Load()`).
- `Service.ReadFile(path)`: the current content. `overlay.SHA(b)`: the fingerprint to carry in forms (`Change.BaseSHA`).
- `Service.Validate(ctx, []Change)`: the preview (`Report`: per file `Before`/`After` (`Verdict`: status, server reason, discarded elements, `BootError`), `Diff`, `Effects`, `Blocking`, `Conflict`). To be shown with the module's template pieces (`ov-report`, `ov-diff`, `ov-verdict`) or its own.
- `Service.Write(ctx, Actor, origin, summary, []Change)`: all-or-nothing write, versions, audit; errors `*ConflictError`, `*RefusedError` (with the report).
- `Service.State(ctx, path)`, `List`, `Summary`: the state; `Versions`, `Version`, `Rollback`; `Export`, `ParseImport`, `Changes`, `ApplyImport`, `RegisterRecords`.
- `Lookup(path)`, `Domains()`, `Kinds()`, `MstTableNames()`, `FixedPaths()`: the registry.
- `KeyedTable(table, key)`, `KeyedChange(table, key, MstEdit, baseSHA)` (creation workshop): a table the server reads, in the state of the next startup, and the key-based merge of an override in rows mode, for any table; a new file names its key (`"key": [key]`), since the forge does not know the key of every table. `SummonTable` and `MstChange` (gates) are cases of it, written as before. `OriginAtelier`: the origin of the versions written by a Workshop publication.
- Effects: the rotation weeks (gates and events, 8 weeks) are computed here (`summon.OverlayRotationSchedule`, `events.OverlayEventSchedule`); a domain adds its own (missions that close, gates that leave the rail…) in `internal/overlay/<domain>.go`.

## Tests

- `internal/storage`: `WriteFileAtomic` on disk (directories created, replacement by rename, no temporary file left behind, failure without damage) and in the fake S3 (object present on return, index, reload without a request, forgotten deferred write, stale list).
- Same verdict as the loader: `internal/forge` (rules, settings, captures, starter pack, MST tables, envelopes, Vortex days), `internal/archive` (handmade battles), `internal/gme/summon` (rotation, oracle data), `internal/gme/events` (rotation and Bazaar together, calendar), `internal/gme/boot` (announcements), and end to end `internal/overlay` (`TestVerdictLikeBoot`: real startup of the cache, the archivers and the rotation on the oracle data, typed reading of the tables included, `server/unit_mst.json`, dependency of a gate added by two files).
- `internal/overlay`: scheduled changes (`TestScheduledChanges`, `TestScheduledRestart`); write, versions, retention, conflict, rejection without a write, external version, rollback, deletion, import and export (re-imported envelope, partial rejection without a write, inferred paths), `records` sections, differences (Myers), list of tables against the cache code.
- `List` cache (`listcache_test.go`): same list as a full read, no read on the second call, file changed outside the service (size, date only, dependency of a verdict, addition, deletion), cache cleared by a write, end of the 30 s memory. `cmd/bfserver` (`web_dashboard_test.go`): "unavailable" box at the 3 s timeout on slow storage, cache filled for the next display; catalog built in the background.
- `internal/webadmin/overlayui`: pages (no inline style or script), editor (check, rejection, save as LF, conflict, new file, deletion), rollback (single-use token, sensitive mode), import (preview, application, replayed token, rejection, pasted text, too large), export, roles (reader, manager, owner), dashboard, restart.
- Workshop (batches AT1 and AT2): `TestWorkshopDirIgnored` (`workshop/` and `atelier/` directories neither listed nor written, kind X17 of the registry, dependents), `TestKeyedChange`, `TestClientUnitsWorkshopLikeBoot` (the two unit files validated together, like the startup).
- PostgreSQL: `TestPostgresInventory` and `-tags bfpgtest` (`internal/overlay`, `internal/webadmin/overlayui`).
