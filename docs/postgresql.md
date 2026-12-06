# PostgreSQL: the Go server on PostgreSQL instead of SQLite

By default, the Go server keeps the C++ server's database: an SQLite file. It can also run on **PostgreSQL** (`BF_DB_DRIVER=postgres`) without any change to the game: the game code still runs the C++ server's SQL (SQLite dialect), and `internal/db` translates it for PostgreSQL at run time. Architecture, translation rules and limits: [internal/db/README.md](../internal/db/README.md#postgresql).

## Running
Overlay `docker/dev/compose.postgres.yaml` of the development stack:

```bash
docker compose -f docker/dev/compose.yaml -f docker/dev/compose.postgres.yaml up -d --build
docker compose -f docker/dev/compose.yaml -f docker/dev/compose.postgres.yaml logs -f bfserver
```

- `postgres` service: image `postgres:18.6-alpine`, database `bf` created with the C locale (`--locale=C --encoding=UTF8`), data in the `pgdata` volume, `pg_isready` health check.
- `bfserver` waits until PostgreSQL is ready (`depends_on: service_healthy`), creates the schema on first startup (the 124 migrations, translated), then serves as with SQLite.
- `… down -v` erases the database, accounts included (the SQLite `bfdb` volume stays mounted but is no longer used).
- To go back to SQLite: restart without the overlay (`docker compose -f docker/dev/compose.yaml up -d bfserver`). The two databases are independent.

**In production**, the database starts empty: the server creates its schema and the `admin` account in it; no player data is imported, and the whole game comes from the files (S3 bucket). Example `docker/prod/compose.yaml` (PostgreSQL, S3, server), data and first admin account: [production-data.md](production-data.md).

## Variables
| Variable | Role | Default |
|---|---|---|
| `BF_DB_DRIVER` | `sqlite` (C++ server's database) or `postgres` | `sqlite` |
| `DATABASE_URL` | PostgreSQL connection, required with `postgres`: `postgres://user:password@host:5432/database?sslmode=disable` | — |
| `BF_PG_PASSWORD` | (compose overlay) password of the `bf` user | `bf` |
| `TZ` | server time zone, IANA database name (`Europe/Paris`, `Etc/GMT+8`): game day at midnight in this time zone, times of the game and of the pages ([operations.md](operations.md#6-web-admin-what-the-operator-must-know), intended deviation E44). In the compose files: `BF_TZ`. Unknown: the server refuses to start | UTC |
| `BF_HTTP_IDLE_TIMEOUT` | wait for the next request on a kept-alive connection (intended deviation E45; drogon: 60 s), announced to the up-to-date client, which keeps its connections until this delay minus 10 s; Go duration or seconds, from 1 s to 1 h ([tls.md](tls.md#production-caddy-nginx-traefik) for the proxy) | `300s` |

`DATABASE_URL` accepts libpq parameters: `sslmode`, `search_path` (working schema), `application_name`… The server itself sets `TimeZone=UTC` (the database stores Unix seconds: `TZ` does not affect it), `DateStyle`, `standard_conforming_strings=on` and `extra_float_digits=3` for its session.

**Timeouts.** The server also sets two session timeouts, which `DATABASE_URL` can change like the other settings (`…?sslmode=disable&lock_timeout=5s&statement_timeout=2min`, `0` for none):

| Setting | Default | Role |
|---|---|---|
| `lock_timeout` | `10s` | wait for a lock held by another session, like `busy_timeout` in SQLite |
| `statement_timeout` | `60s` | duration of a query |

Without them, a query waiting for another session's lock (`ALTER TABLE`, `LOCK`, `VACUUM FULL`, a `psql` console left in a transaction, a migration run alongside) held the only connection forever: the whole server waited, `/healthz` included. A query rejected by a timeout fails like any database error: its transaction is rolled back, the player gets an error, the connection stays good and the server carries on. A very long migration on a large database may need `statement_timeout=0` for the duration of the update.

**Database requirements**
- **One server per database**, as with the SQLite file: the server opens a single connection and assumes nobody else writes (the C++ server's ids and transactions depend on it).
- Permission to create tables and functions in the current schema (the database owner has it): the server creates the game schema and the `bf_*` compatibility functions there.
- **C locale recommended** (`CREATE DATABASE … LOCALE 'C'`, or `--locale=C` at initialisation): TEXT columns compare with the "C" collation in any case, but `lower()` and computed texts follow the database locale. The server warns at startup if the database is not in C.

## Importing an SQLite database
`bfserver import-sqlite` copies an SQLite database (the C++ oracle's or a Go server's) into the `DATABASE_URL` database:

```bash
# Server stopped (it must not write during the import).
docker compose -f docker/dev/compose.yaml -f docker/dev/compose.postgres.yaml stop bfserver
# The SQLite file of the bfdb volume, copied into the stack's PostgreSQL database.
docker run --rm --network bf-dev_default -v bf-dev_bfdb:/in:ro --tmpfs /tmp:rw,mode=1777 \
    -e DATABASE_URL="postgres://bf:bf@postgres:5432/bf?sslmode=disable" \
    bfserver:dev import-sqlite /in/gme.sqlite
docker compose -f docker/dev/compose.yaml -f docker/dev/compose.postgres.yaml start bfserver
```

- The PostgreSQL schema is migrated first, then **all tables** are copied in one transaction (nothing is imported on error), rowid included: the natural row order stays SQLite's.
- The **AUTOINCREMENT counters** (`sqlite_sequence`) are copied: the next ids (`user_unit_id`, `present_id`, battle numbers…) resume exactly where SQLite left off.
- The SQLite database must have all the server's migrations (otherwise: start it once with the server in SQLite mode). It is never modified: the import works on a copy in `TMPDIR` (in the `scratch` image, `/tmp` is not writable by the server user: hence the `--tmpfs`).
- An already initialised PostgreSQL database is rejected, except with `-replace`: its data is then replaced (schema kept).
- A value that PostgreSQL cannot type (non-numeric text in an INTEGER column, non-integer real in an INTEGER column) stops the import, naming the table and column at fault.

## Backing up and restoring
With the PostgreSQL tools, in the `postgres` container:

```bash
# Backup (custom format, compressed)
docker compose -f docker/dev/compose.yaml -f docker/dev/compose.postgres.yaml exec -T postgres \
    pg_dump -U bf -d bf -Fc > data/sauvegardes/bf-$(date +%Y%m%d-%H%M).dump
# Restore into an empty database (server stopped)
docker compose -f docker/dev/compose.yaml -f docker/dev/compose.postgres.yaml exec -T postgres \
    pg_restore -U bf -d bf --clean --if-exists < data/sauvegardes/bf-20261108-1200.dump
```

The backup holds the whole state: game tables, `migration_status`, `sqlite_sequence`, `bf_*` functions and `bf_rowid` triggers. A hot backup is consistent (pg_dump reads a snapshot); restoring is done with the server stopped.

## Verification (2026-11-08)
| Check | Result |
|---|---|
| bfdiff regression against the oracle, server on PostgreSQL (21 scenarios, fresh stack, oracle database imported at each preparation) | **999/999** identical steps |
| The same image in SQLite mode | 999/999 |
| Server tests on PostgreSQL (`-tags bfpgtest`: `internal/gme/...`, `server`, `forge`, `cache`) | 25 packages green |
| Code queries translated and accepted by PostgreSQL (`EXPLAIN`) | 836, plus the migrations |
| Import of the oracle database | 93 tables, all identical row for row |

Acceptance test of batch W14 (2026-11-11, web interface included, switches off, empty overlay, [web/acceptance.md](web/acceptance.md)):

| Check | Result |
|---|---|
| bfdiff regression against the oracle, server on PostgreSQL 18.6 (21 scenarios, `data/diff/w14/pg/recette-231738`) | **999/999** identical steps |
| The same code on SQLite and on S3 | 999/999 and 999/999 |
| Server tests on PostgreSQL (`-tags bfpgtest`, PostgreSQL started with `max_locks_per_transaction=256`) | 25 packages green |
| Code queries translated and accepted by PostgreSQL (`EXPLAIN`) | 1,263, plus the migrations |

## Limits
The visible behaviour of the game is that of the SQLite mode (regression above). The remaining differences are internal or do not occur with the server's SQL:
- **Database error messages**: PostgreSQL's ("duplicate key value…") instead of SQLite's; only the error family (uniqueness, NOT NULL…) is reproduced. They only go to the log, never to the client.
- **Strict types**: an INTEGER column cannot receive non-numeric text (SQLite keeps it as is); `INSERT OR IGNORE` only ignores uniqueness conflicts (SQLite also ignores NOT NULL and CHECK). The server code does neither.
- **Hidden rowid** of tables without an INTEGER PRIMARY KEY: a `rowid` column (identity) visible in `psql`, absent from `SELECT *`. Its order follows SQLite; its values may have gaps (no effect: the server never reads its value).
- **Performance**: each query is translated once (cache by text, bounded to 2,048 texts), then sent with its values as literals (simple protocol). Largely enough for a private server; a single connection, like SQLite.
- **Date functions** (`date`, `strftime`, `julianday`…): reimplemented (`bf_timeval`) for the common formats and modifiers; an unknown modifier returns NULL, like SQLite.

## Tests
- `scripts/go.sh test ./internal/db/...`: translation (generated text, parameters, values, natural order) without PostgreSQL.
- Against a real PostgreSQL (`bf-pg` stack running):
  ```bash
  GO_DOCKER_ARGS="--network bf-pg_default -e BF_TEST_POSTGRES_URL=postgres://bf:bf@postgres:5432/bf?sslmode=disable" \
      scripts/go.sh test ./internal/db -run Postgres
  ```
  migrations and schema (compared to SQLite), **every query of the code** translated and submitted to `EXPLAIN` (static inventory, examples of the queries built at run time), import of the oracle database (table by table, identical rows and order), and a suite of queries played on SQLite and on PostgreSQL (same rows, AffectedRows, InsertID, errors).
- All server tests on PostgreSQL: `-tags bfpgtest` sends each `db.Open` of the tests to a fresh PostgreSQL schema, dropped on close (an existing SQLite database, such as the copy of the oracle's, is imported into it); see `internal/db/postgres_testhook.go`. Dedicated database, to create once:
  ```bash
  docker exec bf-pg-postgres-1 psql -U bf -d bf -c 'CREATE DATABASE bf_test'
  GO_DOCKER_ARGS="--network bf-pg_default -e BF_TEST_POSTGRES_URL=postgres://bf:bf@postgres:5432/bf_test?sslmode=disable" \
      scripts/go.sh test -tags bfpgtest ./internal/gme/... ./internal/server/... ./internal/forge/... ./internal/cache/...
  ```
- **Many packages at once**: each test creates its schema, and PostgreSQL runs out of locks with its default settings. On 2026-11-11, the whole suite run together gave `out of shared memory` during a migration (4 packages failing).
  - Start the test bench's PostgreSQL with `-c max_locks_per_transaction=256` (image argument: `docker run … postgres:18.6-alpine -c max_locks_per_transaction=256`): the 25 packages pass.
  - This is a limit of the test bench, not of the server: in service, there is only one database, one schema and one connection.
  - The `postgres` service of `docker/dev/compose.postgres.yaml` therefore keeps the default settings. It only needs this setting if it serves as the bench for the whole suite.
- Regression against the oracle (outside git): `data/diff/pg/regression.sh` then `python3 data/diff/pg/bilan.py`: the 21 scenarios of `data/diff/integ/` against the `bf-pg` stack, each preparation importing the oracle database into PostgreSQL (`data/diff/pg/load-db.sh`, `import-sqlite -replace`). Each step holds the oracle lock. `data/diff/pg/sqlite/` replays the same scenarios on the same image in SQLite mode. Since the web interface, these scripts are outdated (no switches, no fresh directory on each run): use `data/diff/w14/lancer.sh pg`, which brings up the `bf-w14pg` stack, plays the regression and writes the summary.
- Docker Desktop copies files between the host and its virtual machine with a delay, sometimes of several minutes under load: a container may read a stale version of a file just modified, and an `rm -rf` done on the host may later erase what a container has just written. The scripts of `data/diff/pg/` therefore pass files through tar streams or `docker cp` (`go.sh`, `bfdiff.sh`, `load-db.sh`) rather than through the share.
