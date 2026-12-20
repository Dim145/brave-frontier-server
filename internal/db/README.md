# internal/db

SQLite layer of the Go server, ported from `gimuserver/db` (C++). It reproduces the behaviour of drogon 1.9.12's sqlite3 client, so that the C++ SQL is copied **word for word**.

| Go file | C++ origin |
|---|---|
| `sqlite3_connection.go` | drogon `Sqlite3Connection.cc`: preparation, binding, row reading, errors |
| `sql_binder.go` | drogon `SqlBinder`: argument conversion |
| `result.go`, `cconv.go` | drogon `Result`, `Row`, `Field::as<T>()`; `std::stoi`, `std::to_string(double)`… |
| `db.go`, `transaction.go` | `DbClient` on one connection, `TransactionImpl.cc`, settings from `standalone_frontend/main.cpp` |
| `types.go`, `database_interface.go` | `db/Types.h`, `db/DatabaseInterface.cpp` |
| `packet_interface.go`, `packet_interface_schemas.go` | `db/PacketInterface.hpp`, `db/PacketInterfaceSchemas.hpp` |
| `migration_manager.go` | `db/MigrationManager.cpp`: the 124 migrations |
| `migration_extensions.go` | Go extension: the Go-specific migrations, kept apart (see [Extension migrations](#extension-migrations)) |

SQLite is called through its C API, transpiled to Go by `modernc.org/sqlite/lib`: no CGO, the `scratch` image is enough. We do not use `database/sql`, whose driver numbers the `$n`, runs multiple statements and converts some columns differently from drogon.

A second engine, **PostgreSQL** (Go extension, `OpenPostgres`), runs the same SQL translated on the fly: see [PostgreSQL](#postgresql) below and [docs/postgresql.md](../../docs/postgresql.md).

## API

```go
d, err := db.Open("gme.sqlite")        // + PRAGMAs from main.cpp
d, err := db.OpenPostgres("postgres://bf:…@host:5432/bf?sslmode=disable") // same API afterwards
err = d.Migrate(ctx, &db.MigrationEnv{…}) // MigrationManager::RunMigrations

res, err := d.Exec(ctx, sql, args...)  // execSqlCoro / execSqlSync
res.Len(); res.AffectedRows(); res.InsertID(); res.Front(); res.At(i); res.Rows()
row.Int32("col"); row.Int64("col"); row.Uint32("col"); row.Uint64("col")
row.Float64("col"); row.String("col"); row.Bool("col"); row.IsNull("col")
row.Field("col"); row.At(0)           // row["col"], row[0] -> Field (same getters)
db.As[uint32](field)                   // generic field.as<T>()

tx, err := d.Begin(ctx)                // newTransactionCoro (deferred "begin")
tx.Exec(ctx, sql, args...)
tx.Commit()                            // gme::CommitTransaction: returns the commit error
tx.Rollback()                          // rollback()
tx.Release()                           // shared_ptr destruction: commit if still open
db.RunInTx(ctx, d, func(tx *db.Tx) error { … }) // commit, or rollback on error/panic

db.DatabaseInterface.Read(ctx, d, "user_info", db.Data("level"), db.Lookup("id", uid))
db.DatabaseInterface.Update / Insert / Upsert / Remove
db.Front[uint32](result, "level")      // InterfaceResult<Result>::front<T>
db.PacketInterfaceFor[packets.UserUnitInfo]{}.Read(ctx, tx, "user_units", db.Lookup("user_id", uid))
db.RegisterPacketReadHook(func(u *packets.UserUnitInfo) { … }) // PacketReadHook<T>
```

`db.Database` is the interface shared by `*DB` and `*Tx`, like `DbClientPtr`. `Begin` on a transaction returns a joined view: its `Commit` and `Release` do nothing, its `Rollback` cancels everything.

## Porting a C++ query

```cpp
const auto rows = co_await database->execSqlCoro(
    "SELECT level, zel FROM user_info WHERE id = $1 AND gumi_user_id = $2;",
    userId, gumiUserId);
if (rows.empty()) co_return …;
const auto level = rows[0]["level"].as<uint32_t>();
```

```go
rows, err := database.Exec(ctx,
    "SELECT level, zel FROM user_info WHERE id = $1 AND gumi_user_id = $2;",
    userID, gumiUserID)
if err != nil { … }               // catch (const DrogonDbException&)
if rows.Empty() { return … }
level := rows.At(0).Uint32("level")
```

- Copy the SQL string as is, including the final `;` and the spaces.
- Pass the arguments in the C++ order, with **the same type** as the C++ variable (`uint32_t` -> `uint32`, `int64_t` -> `int64`…): it decides the binding.
- `as<T>()` becomes the getter of the same type; `as<int>()` -> `Int32`, `as<size_t>()` -> `Uint64`.
- A transaction where the C++ opens one. `gme::newTransaction` = `Begin` then `tx.Exec(ctx, kTakeWriteLock)`; `CommitTransaction` = `tx.Commit()`. Put `defer tx.Release()` where the C++ relies on the destructor, and `tx.Rollback()` where it calls `rollback()`.

## Pitfalls (drogon behaviour reproduced)

- **The `$n` are bound in the order of their first appearance**, not by their number: `WHERE a = $2 AND b = $1` binds the first argument to `$2`. A repeated `$n` consumes only one argument. An extra argument fails ("column index out of range"), a missing argument is NULL.
- **Binding**: `uint32` is bound as `int32` (4294967295 becomes -1 in the database), `uint64` as `int64`, `bool` as 0/1. A string stops at the first null byte. An empty `[]byte` is NULL.
- **Reading**: drogon keeps every value as text. A REAL becomes `std::to_string(double)` ("1.500000", six decimals, precision lost beyond that); `Int32` on that REAL returns 1; `Bool` is true only for a one-byte text, "1" or "t" (an INTEGER 2 gives false). NULL gives 0, "" or false.
- **Impossible conversions**: like `as<T>()`, which throws `std::invalid_argument` or `std::out_of_range`, the getters **panic** with `*db.ConvError` ("stoi", "stol"…). An unknown column panics with `*db.Error` (RangeError). `defer db.Recover(&err)` turns them into an error.
- **Column names** in lower case; for equal names (two `id` columns), `row.Int64("id")` reads the first one.
- **`AffectedRows()` and `InsertID()`** come from the connection: after a read they are 0, but after a CREATE, an ALTER or an ignored INSERT OR IGNORE, they return the values of the last write.
- **A single statement per call**: `"SELECT 1; SELECT 2;"`, and even `"SELECT 1; -- note"`, is rejected ("Multiple semicolon separated statements are unsupported").
- **Transactions**: a failing query rolls back the transaction at once; the following ones fail ("The transaction has been rolled back"). `begin` is deferred: `gme::newTransaction` takes the write lock with its first query. A transaction holds the **single connection** until `Commit`, `Rollback` or `Release`: a query run on `DB` by the same goroutine during that time waits (deadlock, as in C++), only the ctx frees it.
- **Cell without a value** (`db.Data("col")` in an UPDATE or an INSERT): `ErrValueLessCell`, but the query is still sent with the parameters already bound, like the `SqlBinder` destroyed during the exception.
- **Migrations**: no transaction per migration; the first error stops everything (`Migrate` returns the error, the C++ exits). `MigrationEnv` provides what the C++ reads from `gme` and the MST cache (time, game day offset, `server_state` keys, Elgif skills, `AchievementTradeMst`, `UnitEvoMst`).
- **Packets**: `PacketInterfaceFor[P]` finds the schema by the Go type name (`UserUnitInfo`) and the fields by their `kdl` tag (C++ member name). The fields must be of type `int32`, `uint32`, `int64`, `uint64`, `string` or `bool` (named types accepted).

## Extension migrations

The Go server has its own tables, absent from the C++: those of the player accounts ([docs/accounts.md](../../docs/accounts.md)) and those of the web interface ([docs/web.md](../../docs/web.md)). They come from **extension migrations** (`migration_extensions.go`), distinct from the 124 C++ migrations:

- **Separate tracking**: the `go_migration_status` table (same shape as `migration_status`). `migration_status` stays that of the oracle, row for row (`TestMigrateFresh`, `TestMigrationStatusMatchesOracle`).
- **Order**: `Migrate` runs the C++ migrations, then the missing extensions, each one recorded in `go_migration_status`. Same rules as in C++: no transaction per migration, the first error stops the startup.
- **An extension touches only its own tables**, never a C++ table. The order between the two lists therefore does not matter: a C++ migration added later runs, on an existing database, after extensions already there.
- **Declaration**: every extension table appears in `extensionTables` (`IsExtensionTable`).
  - `TestMigrateSchemaMatchesOracle` compares the rest of the schema with the oracle's, object by object;
  - it also checks that the extension objects (tables and indexes) are exactly the expected ones.
- **Existing database**: a database migrated before the extension (older Go server, oracle database) receives the extensions at the next startup, without losing anything (`TestMigrateExtensionsOnExistingBase`).
- **PostgreSQL**:
  - the reference database of the translation also goes through `Migrate`: the catalog knows the extension tables;
  - `ImportSQLite` accepts a source without extension tables. They stay empty, and the target keeps its own `go_migration_status`. A source that has this tracking must have all the extensions.
- **Writing an extension**: a new `DDMMYYYY_Name` name in `registerExtensionMigrations`, SQLite SQL only, its tables in `extensionTables`, and the expected list of `TestMigrateSchemaMatchesOracle` updated.

| Migration | Tables |
|---|---|
| `08112026_PlayerAccounts` | `player_accounts`, `account_page_tokens` (player accounts) |
| `09112026_AdminWeb` | web interface ([docs/web.md](../../docs/web.md)): `admin_accounts`, `admin_sessions`, `admin_audit_log` (batch W1); `admin_overlay_versions` (W3), `admin_gift_campaigns`, `admin_gift_deliveries` (W10), `web_content` (W9), created in advance |
| `11112026_AdminTotp` | admin two-factor authentication ([docs/web/security.md](../../docs/web/security.md)): column `admin_accounts.totp_last_step`, table `admin_totp_recovery` (recovery codes, digests) |
| `12112026_WebBounties` | bounties of the public site ([docs/web/public-site.md](../../docs/web/public-site.md)): table `web_bounties` (one bounty per row: unique public id, section, state, priority, rank, texts and links in JSON, full list) |
| `14112026_Shop` | shop managed by the admin ([docs/web/shop.md](../../docs/web/shop.md) § 4, batch B1): `shop_categories`, `shop_offers`, `shop_offer_periods`, `shop_player_counts` (purchases per player and per renewal window), `shop_purchases` (purchases, frozen cost and contents, replay token unique per player) |

## Known deviations

- SQLite **3.54.1** (modernc v1.62.0) instead of **3.52.0** (vcpkg; no modernc version embeds 3.52). modernc compiles extra options (math functions, FTS5, STAT4, `LIKE_DOESNT_MATCH_BLOBS`…). The C++ SQL uses none of them: no math function, no LIKE, no trigger, no ANALYZE. The default settings (auto_vacuum, page_size, synchronous, recursive_triggers, foreign_keys…) are SQLite's, as in C++. The row order of a SELECT without ORDER BY could vary if the planner changes.
- After a rejected `COMMIT` (SQLITE_BUSY), drogon leaves the connection in the transaction until restart; here we roll it back.
- `Commit` on an already rolled-back transaction returns an error; in C++, the wait on `CommitTransaction` never resumes.
- **Prepared statements kept, in bounded number** (review 127, 4-01; `lru.go`). Drogon keeps every parameterised statement prepared, indexed by its text, until shutdown (`stmtsMap_`). But the game code writes into the text lists of ids received from the client (UnitSell, UnitMix, UnitEvo…): every forged list left its prepared statement behind, 1.1 MiB for 5,000 ids. Here the cache keeps at most 1,024 statements and 1 MiB of text, and never a text longer than 4 KiB; the least recently served one leaves first (`sqlite3_finalize`), and will be prepared again the next time it comes. The texts of the code all fit within these bounds (803 parameterised texts, the longest about 1 KiB): no result changes.
- Bound `char` (int8/uint8): signed on x86-64, unsigned on arm64 in C++; we keep the value. No query binds one.

## Tests

`scripts/go.sh test ./internal/db/...`: conversions (`stoi`, `to_string`…), order of the `$n`, binding, errors, transactions, `DatabaseInterface` (exact SQL text), `PacketInterfaceFor` round trip (local structures and generated packets of `internal/packets`: the seven schemas are linked to them), and migrations on a new database. The resulting schema (`sqlite_master`), extension tables set aside, is compared with that of the oracle database, recorded in `testdata/oracle_schema.json`; if `upstream/…/deploy/gme.sqlite` is present, the record is also checked, and `BF_UPDATE_GOLDEN=1` regenerates it (`GO_DOCKER_ARGS="-e BF_UPDATE_GOLDEN=1" scripts/go.sh test …`). The extension migrations are checked on a new database and on an existing database.

`TestSQLInventory` records all the SQL of the code (`internal/`, `cmd/`, excluding tests): every string expression that starts with an SQL keyword, constants and concatenations resolved; the computed parts stay marked `⟪…⟫`. `GO_DOCKER_ARGS="-e BF_SQL_INVENTORY_OUT=/src/data/diff/pg/inventaire.txt"` writes it (1,235 strings with the player accounts, on 2026-11-08).

## PostgreSQL

`OpenPostgres(url, opts…)` returns the same `*DB` as `Open`: `Exec`, `Begin`, `Tx`, `Result`/`Row`/`Field`, `Migrate`, `Recover` and `DatabaseInterface` do not change, and **neither does the game code**. It still runs the C++ SQL (SQLite dialect). The PostgreSQL engine translates it at execution time, once per query text (cache). The cache is bounded (review 127, 4-02; `lru.go`): at most 2,048 translations and 2 MiB of text, no text longer than 4 KiB. `BumpArchiveCounters` wrote the player and the amounts into its text (they have been bound as `$n` since), and lists of ids from the client are still written into it: without a bound, every MissionEnd kept a new text until shutdown. A text evicted from the cache is translated again identically.

| File | Role |
|---|---|
| `postgres.go` | `OpenPostgres`, session settings, `bf_*` compatibility functions (SQL and PL/pgSQL) |
| `postgres_conn.go` | the connection (pgx `pgconn`, simple protocol), values in drogon's format, AffectedRows/InsertID, errors |
| `postgres_lexer.go`, `postgres_parser.go`, `postgres_ast.go` | parsing of the SQLite SQL (rules of `tokenize.c` and `parse.y`, subset used by the server) |
| `postgres_analyze.go` | scopes, name resolution, types and affinities |
| `postgres_emit.go` | generation of the PostgreSQL SQL (template: text and parameters) |
| `postgres_order.go` | SQLite's natural order, taken from its plan (`EXPLAIN QUERY PLAN`) |
| `postgres_catalog.go` | in-memory SQLite reference database (catalog, plans) |
| `postgres_translate.go`, `postgres_overrides.go` | translation and cache, rendering of the parameters, overrides |
| `postgres_import.go` | `ImportSQLite` (command `bfserver import-sqlite`) |
| `postgres_testhook.go` | (`-tags bfpgtest`) all the server tests on PostgreSQL |

### Connection and transactions
- **A single connection, serialised by `DB`**, like the SQLite engine. The C++ and its transactions assume this serialisation: a transaction reads then writes without a row lock, and `gme::newTransaction` takes the "write lock" (`UPDATE migration_status … WHERE 0`) only for form. With several connections, two requests of the same player could interleave (double payment, double gift). Hence also: **a single server per database**.
- `begin`, `commit`, `rollback` become `BEGIN`, `COMMIT`, `ROLLBACK`. An error rolls back the transaction, like drogon (and PostgreSQL requires it anyway).
- Lost connection (PostgreSQL restarted, session killed, network cut): reopened at the next query outside a transaction. Inside a transaction, PostgreSQL rolled it back along with the connection: the query that discovers it fails (`BrokenConnection`), nothing else runs in the transaction, its `ROLLBACK` succeeds and its `COMMIT` fails; either one ends it, and the next query reopens the connection. The transaction state follows the one the server announces after each query, and a failing `COMMIT` or `ROLLBACK` always ends it (review 128; before, a cut in the middle of a transaction blocked all queries until restart).
- **Simple protocol**: the arguments are rendered as literals in the text (kept from pgx's simple protocol). An integer stays a number, a string an untyped literal that PostgreSQL converts according to the column (a string "123" compared with an integer column, like SQLite's affinity). Binding identical to drogon: `uint32` reinterpreted as `int32`, string cut at the first null byte, empty `[]byte` = NULL, `$n` numbered by first appearance (a missing argument is NULL, an extra argument fails: "column index out of range").
- Session: `TimeZone=UTC` (SQLite's "now"), `standard_conforming_strings=on`, `extra_float_digits=3`.
- Session timeouts (review 127, 4-04): `lock_timeout=10s` (like SQLite's `busy_timeout`) and `statement_timeout=60s`, which the URL can change. Without them, a query waiting for another session's lock (`ALTER TABLE`, `LOCK`, `VACUUM FULL`, a `psql` console left in a transaction) held the single connection forever, and the whole server with it. The rejection (`55P03`, `57014`) follows the path of an SQL error: the query fails, its transaction is rolled back, the connection stays good.

### Values read
In drogon/SQLite text format: integers in decimal; reals (`double precision`, non-integer `numeric`) as `std::to_string(double)`; booleans 1/0; `bytea` decoded (raw bytes); NULL. A `SUM` of integers (integer `numeric`) stays an integer. Column names are the ones SQLite would give (alias, declared name, otherwise the text of the expression), in lower case. `AffectedRows` and `InsertID` follow `sqlite3_changes()` and `sqlite3_last_insert_rowid()`: read on the connection, 0 after a read, inherited from the last write after a schema query; the `InsertID` of an INSERT comes from a hidden `RETURNING` of the rowid (a row merged by an upsert does not count, as in SQLite).

### Translation rules
| SQLite | PostgreSQL |
|---|---|
| `$n` (distinct names, order of first appearance) | literals rendered at each execution |
| `INSERT OR IGNORE` | `ON CONFLICT DO NOTHING` |
| `INSERT OR REPLACE` | `ON CONFLICT (clé primaire) DO UPDATE` of all columns (missing ones: `DEFAULT`), new rowid |
| upsert `DO UPDATE SET x = x + excluded.x` | columns of the existing row qualified (`t.x`) |
| comparison used as a value, `WHERE 0` | `CAST(… AS INTEGER)`, `WHERE FALSE`, `(x <> 0)` |
| affinity: integer compared with a TEXT column, text compared with an integer column | literal or parameter converted as SQLite does (`'5'`, `5`); a non-numeric text counts more than any number (`'Infinity'`), a TEXT column facing a number goes through `bf_numaff` |
| scalar `MAX(a, b…)`, `MIN(a, b…)` | `bf_max`, `bf_min` (NULL if an argument is NULL; `GREATEST` would ignore it) |
| `IFNULL`, `instr`, `lower`/`upper`, `length`, `group_concat` | `COALESCE`, `strpos`, same in C collation, `length` of the text, `string_agg` |
| `CAST(x AS INTEGER)`, `CAST(x AS TEXT)` | `bf_int` (numeric prefix, truncation, 0 otherwise), `bf_text` (real as `%!.15g`) |
| `date`, `datetime`, `time`, `strftime`, `julianday`, `unixepoch` | `bf_date`… on `bf_timeval` ("now", ISO dates, Julian day, `unixepoch`, `±N unités`, `start of …`, `weekday N`) |
| `random()` | `bf_random()` (64-bit integer) |
| `a / b`, `a % b` | `NULLIF(b, 0)`: division by zero = NULL |
| `\|\|` | operands converted to text (reals as `%!.15g`) |
| `LIMIT -1`, `LIMIT a, b` | no limit, `LIMIT b OFFSET a` |
| scalar subquery | `LIMIT 1` (SQLite reads the first row) |
| `CROSS JOIN … ON` | `JOIN … ON` |
| `ORDER BY x [DESC]` | `NULLS FIRST` in ASC, `NULLS LAST` in DESC (SQLite's order) |
| `SELECT *`, `RETURNING *`, `INSERT` without columns | catalog columns (without the hidden rowid) |
| text, sorting, `LIKE` | `TEXT COLLATE "C"` (byte by byte), `ILIKE … ESCAPE ''` |
| schema `temp.x`, `main.x` | `pg_temp.x`, `x` |

**Row order.** Without ORDER BY (or between ties), SQLite returns its rows in the order of its plan: nested loops, each in the order of its access (rowid for a table scan, index columns then rowid), groups of a GROUP BY in key order, UNION sorted on all its columns, DISTINCT in order of first encounter; its sort is stable. The translation asks SQLite itself for the plan (`EXPLAIN QUERY PLAN` on a **reference database**: in-memory SQLite, migrated by the same migrations; without statistics, the plan depends only on the schema and the query) and adds these keys to the ORDER BY, including in subqueries with LIMIT, scalar subqueries and `INSERT … SELECT` (rowid order). An index scanned backwards for an `ORDER BY … DESC` also breaks ties backwards. A subquery flattened into the FROM stops the keys there (noted in the debug log).

**Rowid.** A table with an `INTEGER PRIMARY KEY` keeps that column as its rowid. The others get a hidden `rowid` column (identity): only its order matters (a new row goes after the others, as in SQLite; `INSERT OR REPLACE` gives it a new rowid). It does not appear in `SELECT *`.

**Ids (INTEGER PRIMARY KEY).** A `BEFORE INSERT` trigger (`bf_rowid`) gives the id exactly as SQLite does: largest + 1; with AUTOINCREMENT, at least `sqlite_sequence` + 1, and `sqlite_sequence` (a real table) follows each proposed rowid, including that of a row ignored or merged by an upsert. It is not a sequence: a rolled-back transaction gives its ids back, as in SQLite (a PostgreSQL identity would have lost them, and the visible ids — `request_id`, `user_unit_id`… — would have diverged). The migrations that write into `sqlite_sequence` (starting points of `user_units`, `user_mission_runs`) therefore pass as they are. The trigger's function (`bf_rowid_<table>`) names the table and the column in its body: `ALTER TABLE … RENAME TO` and the `RENAME COLUMN` of that column write it again under the new names (and rename the table's `sqlite_sequence` row, as SQLite does). Before 20/12/2026 a rename left it reading the former table, and every insert without an id failed; the migration `20122026_RowidTriggers` repairs the databases renamed then (the workshop tables of `06122026_TablesEnglish`).

**Schema.** `INTEGER` → `BIGINT`, `TEXT` → `TEXT COLLATE "C"`, `REAL` → `DOUBLE PRECISION`, `BLOB` → `BYTEA`; `DEFAULT`, `CHECK`, `UNIQUE`, `PRIMARY KEY`, partial indexes translated; foreign keys omitted (SQLite does not enforce them, `foreign_keys` stays at 0). The temporary tables of the migrations are also recreated in the reference database. `migration_status` and the order of the migrations are those of SQLite.

**Overrides** (`postgres_overrides.go`): exact SQLite text → hand-written PostgreSQL SQL, for a query that the generic translation would render badly. None is needed today (the two writes into `sqlite_sequence`, overridden at first, pass since the triggers).

### Limits
- Error messages: PostgreSQL's; the family (`Kind`) is reproduced from the SQLSTATE (`SQLState` keeps the code). They only go to the logs.
- Strict types: a non-numeric text does not go into an INTEGER column; `INSERT OR IGNORE` only ignores uniqueness; `INSERT OR REPLACE` only replaces on a conflict on the primary key (or the first unique index). The server's SQL does not use them otherwise.
- Reals converted to text by PostgreSQL outside `CAST`/`||` (no case in the server: no REAL column).
- `GLOB`, `MATCH`, `REGEXP`, window functions, `NATURAL JOIN`, several `ON CONFLICT` clauses, `UPDATE … LIMIT`, generated columns, `WITHOUT ROWID`, `PRAGMA`: rejected at translation (explicit error), none is used.
- A single connection: the throughput is that of an SQLite database; this is intended (faithful port).

### PostgreSQL tests
- Without PostgreSQL: `TestPg*` (generated text, parameter rendering, values, natural order, `%!.15g`).
- With `BF_TEST_POSTGRES_URL` (see `postgres_live_test.go`): `TestPostgresMigrate`, `TestPostgresSchemaMatchesSQLite`, `TestPostgresInventory` (each query of the static inventory, `sqlinventory_test.go`, and the samples of the queries built at run time, `postgres_samples_test.go`, submitted to `EXPLAIN`), `TestPostgresImportOracle` (oracle database imported, all tables identical), `TestPostgresSameAsSQLite` (queries run on both engines: rows, AffectedRows, InsertID, errors).
- `-tags bfpgtest`: the tests of the whole server on PostgreSQL (docs/postgresql.md).
