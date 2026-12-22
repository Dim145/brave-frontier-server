# "Backups" module

Page `/backups` of the web admin (group System): the off-machine backups of the game database and of the overlay. Code: `internal/backup` (tables, validation, monitor and metrics) and `internal/webadmin/backups` (the pages); registered by `cmd/bfserver/web_backups.go`.

The game server does not back anything up itself: it is the control plane. The **bfbackup agent**, a separate container (pg_dump, restic, rclone), does the work; deploying it is described in [../operations.md](../operations.md). The server and the agent talk only through four tables of the game database (below): the admin writes the settings and the requests, the agent writes its runs and its heartbeat, and the server reads them back for the page, the dashboard and `/metrics`.

The agent supports **PostgreSQL only** for now: with `BF_DB_DRIVER=sqlite` the page says so in an info banner (the settings can still be saved).

## What the page shows

- **The verdict**, first, in one sentence (`diag.BackupStateOf`, the same as the MCP tool `backups_check`): all is well, with the date and the content of the last backup, or what is wrong (no destination, switched off, agent never seen or silent, last run failed with its error folded, late). Then the next run, the buttons, and the requests that wait.
- **Restoring, step by step**: the recovery sheet, the server stopped, the copy brought back, the start. By hand only (docs/operations.md § 4.1).
- **Destination** (this panel and the agent's are folded once a destination is set): kind, address, bucket, path, region, bucket lookup, user (access key ID) and the restic repository they make (`s3:https://host/bucket/path`, `rest:https://host/path`, `/backup/<path>`); never the secret key nor the repository password. Then the items backed up, the schedule and the retention, and when the settings were last saved.
- **Agent**: last heartbeat (a warning pill after 10 minutes without one), version, tools, sources, whether it applied the current settings (revision), and the state of the repository (`unknown`, `ok`, `error` with its message). Without any heartbeat: "No agent connected: deploy the bfbackup service (docs/operations.md)".
- **Last successes**: the latest successful backup (date, duration, cause; database size, tables and players; overlay files; repository snapshots and size) and the latest successful restore test (tables and players found against those expected, overlay files, share of the repository read back by `restic check` and its result).
- **Requests**: the three buttons (owner only, below) and the requests still waiting for the agent, under the verdict.
- **History**: the runs of the agent, newest first, 20 per page: kind, cause (scheduled or manual), start, duration, status, the agent's one-line summary, the key numbers ("Details") and the error text ("Error"), folded.
- The warnings of the dashboard (below) also show at the top of the page.

## Requests (owner)

| Button | Request kind | Offered when |
|---|---|---|
| Back up now | `backup` | backups enabled and a destination set |
| Test restore now | `restore_test` | backups enabled and a destination set |
| Check destination | `repo_check` | a destination set (also while backups are disabled: to test a destination before enabling them) |

A request is a row of `backup_requests`; the agent takes it at its next check (every few seconds). A second request of a kind while one of that kind is still waiting is refused ("A request of this kind is already waiting for the agent."). A restore test restores the latest snapshots into a scratch database and folder of the agent, compares them with what the backup recorded, and reads back `check_percent` % of the repository.

## Settings (`/backups/settings`, owner, sensitive mode)

The form opens and saves only in sensitive mode (password entered in the last 10 minutes). It carries the revision it was built from: a save over a newer revision (another session saved meanwhile) is refused with 409, and the form shows the stored values again.

| Field | Column | What it does |
|---|---|---|
| Back up automatically | `enabled` | Scheduled backups and restore tests on or off. Needs a complete destination and at least one item. Off: no scheduled run, "Back up now" and "Test restore now" refused; "Check destination" still works. |
| Kind | `dest_kind` | `s3` (AWS or compatible bucket), `rest` (restic REST server), `local` (a folder mounted into the agent at `/backup`), or none. Changing the kind clears the stored secret. |
| Address | `dest_url` | S3: endpoint `https://host[:port]`, no path. REST: `https://host[:port][/path]`. http or https, a host, no user name or password, no query or fragment. Unused for a folder. |
| Bucket | `dest_bucket` | S3 only: `[a-z0-9.-]{3,63}`. |
| Path | `dest_path` | S3: folder inside the bucket (optional). Folder: sub-folder of `/backup` (required). Segments of letters, digits, `.`, `-`, `_`, no `..`; leading and trailing `/` removed. |
| Region | `dest_region` | S3 only (default `us-east-1`). |
| Bucket lookup | `dest_bucket_lookup` | S3 only: `auto`, `path` (MinIO and most self-hosted servers) or `dns`. |
| User | `dest_user` | S3: access key ID (required to enable). REST: user name (optional). |
| Secret | `dest_secret` | S3: secret access key (required to enable). REST: password. **Write-only**: shown as "Set" or "Not set", an empty field keeps the stored value, "Remove the stored secret" clears it. |
| Password of an existing repository | `repo_password` | **Write-only.** Leave empty: the server generates one (24 random bytes, base64url) the first time a destination is chosen, and keeps it afterwards. Type one (16 to 256 printable characters, no space) only to point the agent at a repository that already exists; it does not change the password of a repository. "Generate a new password" (only for a new, empty repository) replaces the stored one. |
| Items | `item_database`, `item_overlay`, `item_files` | The game database (pg_dump), the balance overlay (`BF_BALANCE_ROOT`), all other game files (content, MST, archive, layers: can be several GB). |
| Backups | `interval_s` | Every 1, 3, 6 (default), 12 or 24 hours. |
| Restore test every (days) | `restore_interval_s` | 1 to 30 days (default 7). |
| Data read back at each restore test (%) | `check_percent` | `restic check --read-data-subset`: 0 to 100 (default 5); 0 checks the structure only. |
| Last snapshots | `keep_last` | `restic forget --keep-last`: 0 to 100 (default 8). **0 keeps everything**: the agent never deletes a snapshot, for an append-only destination (`rest-server --append-only` refuses deletions; old snapshots are then pruned on the destination's side); the three values below are then ignored. |
| Daily, Weekly, Monthly | `keep_daily`, `keep_weekly`, `keep_monthly` | `--keep-daily` 0 to 365 (14), `--keep-weekly` 0 to 520 (8), `--keep-monthly` 0 to 240 (12). |

Every text field is printable ASCII without control characters; user, secret and password have no spaces either. A rejected save answers 422 with the message under each field and an error summary that links to them; what was typed in a secret field is not shown back.

## Recovery sheet

The repository password is stored only in the database it backs up: if that database is lost, the backups cannot be read without it. So the save that **generates or replaces the repository password, or changes the destination** (kind, address, bucket or path) answers with the **recovery sheet**, once, in the response itself (never in a URL or a cookie; the admin's pages are `no-store`):

- the destination (kind, address, bucket, path, region, bucket lookup, access key ID or user, repository);
- the repository password;
- the commands to read the backups with restic alone, on any machine:

  ```sh
  export RESTIC_PASSWORD='…'
  export AWS_ACCESS_KEY_ID='…'                          # S3
  export AWS_SECRET_ACCESS_KEY='<your secret access key>' # S3
  export AWS_DEFAULT_REGION='…'                         # S3
  restic -r '<repository>' snapshots
  restic -r '<repository>' dump --tag database latest /bf.dump > bf.dump
  restic -r '<repository>' restore latest:/stage/overlay --tag overlay --target balance
  restic -r '<repository>' restore latest:/stage/files --tag files --target game-files   # when "other game files" is on
  ```

  (`-o s3.bucket-lookup=path|dns` when the lookup is not `auto`; `RESTIC_REST_USERNAME` and `RESTIC_REST_PASSWORD` for a REST server with a user.)
- the warning to print it or store it in a password manager now.

The secret key or password of the destination is **not** on the sheet: the owner has it from the provider. The sheet is never shown again; a later save that changes neither the password nor the destination redirects to the page ("Settings saved."). `bf.dump` is a `pg_dump` archive of the game database: loading it is described in [../operations.md](../operations.md).

## Permissions

| Action | Reader | Manager | Owner |
|---|---|---|---|
| See the page (`configuration`) | yes | yes | yes |
| Settings, requests (`backups`) | no | no | yes |

Non-owners see the state and the history, without the settings link and the buttons; the settings form and every POST answer 403.

## Audit

| Code | Target | Content |
|---|---|---|
| `backups.settings.update` | `backup_settings` 1 | the columns that changed (`changed`); before and after values of the others; a secret only by name (`dest_secret`, `repo_password` in `changed`, `"generated": true` when the server generated the password), never its value |
| `backups.request.create` | `backup_request` id | the kind |

## Dashboard warnings

When backups are enabled, "To do" on the home page and the Backups page warn when:

- no agent has ever connected, or the agent has not been seen for 10 minutes;
- the latest successful backup is older than twice the interval, or there is none yet twice the interval after the settings were saved.

The server reads the tables every 30 s in the background (and at once after a save or a request), never inside a page or a scrape.

## Metrics

Exported on `/metrics` whenever the server has its database, with or without the web admin; 0 when there is no value.

| Metric | Value |
|---|---|
| `bf_backup_enabled` | 1 if backups are enabled |
| `bf_backup_interval_seconds` | `interval_s` |
| `bf_backup_restore_test_interval_seconds` | `restore_interval_s` |
| `bf_backup_agent_last_seen_timestamp_seconds` | last heartbeat of the agent |
| `bf_backup_last_success_timestamp_seconds` | end of the latest successful backup |
| `bf_backup_last_failure_timestamp_seconds` | end of the latest failed backup |
| `bf_backup_last_database_bytes` | database size in the latest successful backup |
| `bf_backup_restore_test_last_success_timestamp_seconds` | end of the latest successful restore test |
| `bf_backup_restore_test_last_failure_timestamp_seconds` | end of the latest failed restore test |
| `bf_backup_restore_test_last_users` | players found by the latest successful restore test |

## Tables (contract with the agent)

Migration `12122026_Backups` (`internal/db/migration_backups.go`). Times are unix seconds, booleans 0 or 1, text never NULL. Every statement of the agent is plain SQL valid on PostgreSQL and SQLite (`internal/db/migration_backups_test.go` runs them on both).

- **`backup_settings`**: one row, `id` 1, created by the migration with backups disabled; the columns of the form above, plus `revision` (+1 on every save: the agent re-checks the repository when it changes), `updated_at`, `updated_by`. Written by the admin only.
- **`backup_requests`** (`id`, `kind`, `requested_at`, `requested_by`, `taken_at`, `run_id`): the admin inserts; the agent takes them with `UPDATE backup_requests SET taken_at = <now> WHERE taken_at = 0 RETURNING id, kind;` and writes the `run_id` it created (0 if none).
- **`backup_runs`** (`id`, `kind`, `cause` `schedule`/`manual`, `started_at`, `finished_at` 0 while running, `status` `running`/`ok`/`error`, `summary`, `details`, `error`): written by the agent, which keeps the 1000 latest rows and marks its own `running` rows `error` at startup.
- **`backup_agent`**: one row, `id` 1, upserted by the agent every ~30 s (`INSERT … ON CONFLICT (id) DO UPDATE SET …`): `last_seen`, `version`, `tools`, `sources`, `settings_revision`, `repo_status` (`unknown` by default, `ok`, `error`), `repo_error`, `repo_checked_at`.

On PostgreSQL the ids of the AUTOINCREMENT tables come from a trigger of the translator (`bf_rowid_<table>`, counter in `sqlite_sequence`): insert without an `id` and read it with `RETURNING id`.

`details` is a JSON object, read leniently (unknown keys ignored, a wrong type reads as 0, text that is not an object shows no details):

- backup: `{"items": {"database": {"snapshot", "bytes", "tables", "users", "seconds"}, "overlay": {"snapshot", "files", "bytes", "seconds"}, "files": {…}}, "repo": {"snapshots", "bytes"}}` (an absent item was not selected; `repo.bytes` may be absent);
- restore test: `{"database": {"snapshot", "snapshot_time", "tables", "users", "expected_tables", "expected_users"}, "overlay": {"snapshot", "files", "expected_files"}, "check": {"percent", "ok"}}`;
- destination check: `{"repo": {"snapshots", "initialized"}}` (`initialized` true when this run created the repository).

The content export (`internal/contentexport`) carries none of these tables: `backup_settings` holds secrets and is classified with the admin accounts (`user`), `backup_requests` and `backup_runs` are logs (`journal`), `backup_agent` is state (`state`).
