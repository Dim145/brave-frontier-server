package db

// Tests against a real PostgreSQL: BF_TEST_POSTGRES_URL (skipped otherwise). Each test
// works in a new schema, dropped at the end.
//
//	BF_TAG=pg docker compose -p bf-pg -f docker/dev/compose.yaml -f docker/dev/compose.postgres.yaml up -d postgres
//	GO_DOCKER_ARGS="--network bf-pg_default -e BF_TEST_POSTGRES_URL=postgres://bf:bf@postgres:5432/bf?sslmode=disable" \
//	    scripts/go.sh test ./internal/db -run Postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// pgTestURL returns the URL of the test database, or skips the test.
func pgTestURL(t testing.TB) string {
	t.Helper()
	u := os.Getenv("BF_TEST_POSTGRES_URL")
	if u == "" {
		t.Skip("BF_TEST_POSTGRES_URL unset: no test PostgreSQL")
	}
	return u
}

// pgTestSchema creates a new schema and returns the URL that works in it (search_path).
func pgTestSchema(t testing.TB) string {
	t.Helper()
	base := pgTestURL(t)
	var b [6]byte
	_, _ = rand.Read(b[:])
	schema := "bf_test_" + hex.EncodeToString(b[:])
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgconn.Connect(ctx, base)
	if err != nil {
		t.Fatalf("PostgreSQL: %v", err)
	}
	if err := conn.Exec(ctx, "CREATE SCHEMA "+schema).Close(); err != nil {
		t.Fatalf("CREATE SCHEMA: %v", err)
	}
	conn.Close(ctx)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		conn, err := pgconn.Connect(ctx, base)
		if err != nil {
			return
		}
		defer conn.Close(ctx)
		_ = conn.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE").Close()
	})
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

// openPgTest opens a new PostgreSQL database (clean schema), not migrated.
func openPgTest(t testing.TB) *DB {
	t.Helper()
	d, err := OpenPostgres(pgTestSchema(t), WithLogger(quietLog))
	if err != nil {
		t.Fatalf("OpenPostgres: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// migratedPgTest returns a new, migrated PostgreSQL database.
func migratedPgTest(t testing.TB) *DB {
	t.Helper()
	d := openPgTest(t)
	if err := d.Migrate(context.Background(), testEnv()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return d
}

func pgConn(d *DB) *pgConnection { return d.conn.(*pgConnection) }

func TestPostgresMigrate(t *testing.T) {
	d := migratedPgTest(t)
	var all []migrationEntry
	registerMigrations(&all)
	res := mustExec(t, d, "SELECT hash FROM migration_status;")
	if res.Len() != len(all) {
		t.Fatalf("%d migrations recorded, %d expected", res.Len(), len(all))
	}
	for i, row := range res.Rows() {
		if row.String("hash") != all[i].name {
			t.Errorf("migration %d: %q, expected %q", i, row.String("hash"), all[i].name)
		}
	}
	// Go extension: the extension migrations in their own tracking.
	if got := extensionStatus(t, d); !slices.Equal(got, extensionMigrationNames()) {
		t.Errorf("go_migration_status = %v, expected %v", got, extensionMigrationNames())
	}
	// A second pass redoes nothing.
	if err := d.Migrate(context.Background(), testEnv()); err != nil {
		t.Fatalf("Migrate (2nd pass): %v", err)
	}
	if got := extensionStatus(t, d); !slices.Equal(got, extensionMigrationNames()) {
		t.Errorf("go_migration_status after a second pass = %v", got)
	}
}

// Each request of the code (static inventory) translates, and PostgreSQL accepts it on
// the migrated schema (EXPLAIN, parameters set to NULL: full analysis and planning,
// without execution).
func TestPostgresInventory(t *testing.T) {
	d := migratedPgTest(t)
	pc := pgConn(d)
	sites := extractSQL(t)
	// A constant that is only the start of other requests (kCardColumns…) is checked
	// through them.
	prefixOf := func(sql string) bool {
		for _, o := range sites {
			if len(o.SQL) > len(sql) && strings.HasPrefix(o.SQL, sql) {
				return true
			}
		}
		return false
	}
	var checked, skipped int
	for _, s := range sites {
		if !s.Dynamic && prefixOf(s.SQL) && !strings.HasSuffix(strings.TrimSpace(s.SQL), ";") {
			continue
		}
		// Migrations go through Migrate (TestPostgresMigrate; the renaming migrations, whose
		// SQL is built from frozen names and reads the engine's own catalog, through their
		// TestPostgresMigrate… tests); the strings of the translation itself are not game SQL.
		if s.File == "internal/db/migration_manager.go" || s.File == "internal/db/migration_tables.go" ||
			s.File == "internal/db/migration_values.go" || s.File == "internal/db/migration_workshop.go" ||
			s.File == "internal/db/migration_domains.go" || strings.HasPrefix(s.File, "internal/db/postgres") ||
			// PostgreSQL's own catalog, read without translation (TestPostgresRepairRowidTriggers).
			s.File == "internal/db/migration_rowid.go" ||
			strings.HasPrefix(s.File, "internal/db/sqlinventory") || isNotSQL(s.SQL) {
			continue
		}
		sqls := []string{s.SQL}
		if !s.Dynamic && isFragment(s.SQL) {
			s.Dynamic = true
		}
		if s.Dynamic {
			var ok bool
			if sqls, ok = dynamicSamples[s.File+":"+firstLine(s.SQL)]; !ok {
				sqls, ok = dynamicSamplesByPrefix(s.SQL)
			}
			if !ok {
				t.Errorf("%s:%d: template without a sample in dynamicSamples:\n%s", s.File, s.Line, s.SQL)
				continue
			}
		}
		for _, sql := range sqls {
			if skipInventory(sql) {
				skipped++
				continue
			}
			checked++
			if err := pgCheckSQL(pc, sql); err != nil {
				t.Errorf("%s:%d: %v\n  SQLite: %s", s.File, s.Line, err, sql)
			}
		}
	}
	t.Logf("%d queries checked, %d skipped (schema, transactions, PRAGMA)", checked, skipped)
	if os.Getenv("BF_PG_NOTES") != "" {
		for _, s := range sites {
			if tpl, err := pc.tr.translate(s.SQL); err == nil && len(tpl.notes) > 0 {
				t.Logf("natural order incomplete, %s:%d: %v\n  %s", s.File, s.Line, tpl.notes, s.SQL)
			}
		}
	}
}

// statementShapeRe matches what follows the first keyword in a statement that changes rows
// or opens a WITH: the next word of its grammar, or nothing (a piece completed at run time).
var statementShapeRe = regexp.MustCompile(`(?is)^\s*\(?\s*(?:` +
	`DELETE\s+FROM\b|` +
	`INSERT\s+(?:OR\s+\w+\s+)?INTO\b|` +
	`REPLACE\s+INTO\b|` +
	`UPDATE\s+(?:OR\s+\w+\s+)?\S+\s+SET\b|` +
	`UPDATE\s+SET\b|` + // the end of an upsert: ON CONFLICT … DO UPDATE SET
	`WITH\s+(?:RECURSIVE\s+)?\S+\s*(?:\([^)]*\)\s*)?AS\b|` +
	`(?:DELETE|INSERT|REPLACE|UPDATE|WITH)\s*$)`)

// sentenceKeywordRe matches the keywords that English sentences also start with.
var sentenceKeywordRe = regexp.MustCompile(`(?i)^\s*\(?\s*(?:DELETE|INSERT|REPLACE|UPDATE|WITH)\b`)

// isNotSQL reports sentences that start with an SQL keyword (messages, descriptions, page
// texts: "Delete a player", "With these offers…"): after DELETE, INSERT, REPLACE, UPDATE or
// WITH a statement has the next word of its grammar; the other sentences are listed.
func isNotSQL(sql string) bool {
	if sentenceKeywordRe.MatchString(sql) && !statementShapeRe.MatchString(sql) {
		return true
	}
	for _, p := range []string{"Select one event", "commit failed", " with",
		// The prompt skeletons of the image generation (internal/webadmin/imagegen/draft.go).
		"Create a new alternate artwork for ", "Create the full artwork of "} {
		if strings.HasPrefix(sql, p) {
			return true
		}
	}
	return false
}

// isFragment reports a piece of request completed at run time (strings.Builder).
func isFragment(sql string) bool {
	t := strings.TrimRight(sql, " ")
	return strings.HasSuffix(t, "VALUES") || strings.HasSuffix(t, "SET") || strings.HasSuffix(t, ",")
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// skipInventory reports requests that are not checked by EXPLAIN (schema already passed
// through Migrate, transactions, SQLite PRAGMAs, strings that are not SQL).
func skipInventory(sql string) bool {
	up := strings.ToUpper(strings.TrimSpace(sql))
	for _, p := range []string{"CREATE ", "ALTER ", "DROP ", "PRAGMA ", "BEGIN", "COMMIT", "ROLLBACK"} {
		if strings.HasPrefix(up, p) {
			return true
		}
	}
	// Log strings that start with an SQL keyword.
	for _, p := range []string{"WITH THESE", "SELECT A ", "UPDATE: ", "DELETE: "} {
		if strings.HasPrefix(up, p) {
			return true
		}
	}
	return !strings.ContainsAny(sql, " ") || up == "COMMIT FAILED"
}

// pgCheckSQL translates a request and submits it to EXPLAIN (parameters set to NULL).
func pgCheckSQL(pc *pgConnection, sql string) error {
	tpl, err := pc.tr.translate(sql)
	if err != nil {
		return err
	}
	if tpl.override {
		// Override: executed as is in a rolled-back transaction.
		return pgTryInTx(pc, tpl.render(nil))
	}
	if tpl.kind == kTx || tpl.kind == kDDL {
		return nil
	}
	// Parameters set to NULL, then to 0 (a polymorphic function does not type NULL).
	pg := tpl.render(nil)
	_, err = pc.run("EXPLAIN " + pg)
	if err == nil {
		return nil
	}
	zeros := make([]param, tpl.nParams)
	for i := range zeros {
		zeros[i] = param{format: sqlite3TypeInt64}
	}
	if _, err2 := pc.run("EXPLAIN " + tpl.render(zeros)); err2 == nil {
		return nil
	}
	return &Error{Msg: err.Error() + "\n  PostgreSQL: " + pg}
}

func pgTryInTx(pc *pgConnection, pg string) error {
	if _, err := pc.run("BEGIN"); err != nil {
		return err
	}
	defer pc.run("ROLLBACK")
	if _, err := pc.run(pg); err != nil {
		return &Error{Msg: err.Error() + "\n  PostgreSQL: " + pg}
	}
	return nil
}

// The migrated PostgreSQL schema has the tables, columns (order, type, NOT NULL) and
// indexes of the reference SQLite database, plus the hidden rowid column of the tables
// without INTEGER PRIMARY KEY.
func TestPostgresSchemaMatchesSQLite(t *testing.T) {
	d := migratedPgTest(t)
	pc := pgConn(d)
	cat := pc.tr.ref.catalog()
	res, err := pc.run("SELECT table_name, column_name, data_type, is_nullable, is_identity FROM information_schema.columns" +
		" WHERE table_schema = current_schema() ORDER BY table_name, ordinal_position")
	if err != nil {
		t.Fatal(err)
	}
	type pgCol struct{ name, typ, nullable, identity string }
	pgTables := map[string][]pgCol{}
	for _, row := range res[0].rows {
		pgTables[string(row[0])] = append(pgTables[string(row[0])], pgCol{string(row[1]), string(row[2]), string(row[3]), string(row[4])})
	}
	for name, tab := range cat.tables {
		if tab.temp {
			continue
		}
		if name == "sqlite_sequence" {
			// Columns without a type in SQLite; TEXT and BIGINT here.
			delete(pgTables, name)
			continue
		}
		cols, ok := pgTables[name]
		if !ok {
			t.Errorf("table %s missing from PostgreSQL", name)
			continue
		}
		delete(pgTables, name)
		var visible []pgCol
		hasRowid := false
		for _, c := range cols {
			if c.name == pgRowidColumn && tab.ipk == "" {
				hasRowid = true
				if c.identity != "YES" {
					t.Errorf("%s.rowid: not an identity", name)
				}
				continue
			}
			visible = append(visible, c)
		}
		if tab.ipk == "" && !hasRowid {
			t.Errorf("%s: rowid column missing", name)
		}
		if len(visible) != len(tab.cols) {
			t.Errorf("%s: %d columns, %d in SQLite", name, len(visible), len(tab.cols))
			continue
		}
		for i, c := range tab.cols {
			pcol := visible[i]
			if pcol.name != strings.ToLower(c.name) {
				t.Errorf("%s: column %d %s, %s in SQLite", name, i, pcol.name, c.name)
			}
			want := map[affinity]string{affInteger: "bigint", affText: "text", affReal: "double precision"}[c.aff]
			if pcol.typ != want {
				t.Errorf("%s.%s: type %s, expected %s (%s)", name, c.name, pcol.typ, want, c.declType)
			}
			if (pcol.nullable == "NO") != (c.notNull || c.pk > 0) {
				t.Errorf("%s.%s: NOT NULL %s, SQLite notnull=%v pk=%d", name, c.name, pcol.nullable, c.notNull, c.pk)
			}
			if strings.ToLower(c.name) == tab.ipk && pcol.identity == "YES" {
				t.Errorf("%s.%s: INTEGER PRIMARY KEY as identity (bf_rowid trigger expected)", name, c.name)
			}
		}
	}
	for name := range pgTables {
		t.Errorf("extra table %s in PostgreSQL", name)
	}
	// Each INTEGER PRIMARY KEY table has its bf_rowid trigger.
	trg, err := pc.run("SELECT event_object_table FROM information_schema.triggers WHERE trigger_schema = current_schema()" +
		" AND trigger_name = 'bf_rowid'")
	if err != nil {
		t.Fatal(err)
	}
	withTrigger := map[string]bool{}
	for _, row := range trg[0].rows {
		withTrigger[string(row[0])] = true
	}
	for name, tab := range cat.tables {
		if !tab.temp && tab.ipk != "" && !withTrigger[name] {
			t.Errorf("%s: INTEGER PRIMARY KEY without bf_rowid trigger", name)
		}
	}
	// Indexes: each SQLite index (except implicit keys) exists, with the same unique
	// and partial nature.
	idx, err := pc.run("SELECT indexname, indexdef FROM pg_indexes WHERE schemaname = current_schema()")
	if err != nil {
		t.Fatal(err)
	}
	pgIdx := map[string]string{}
	for _, row := range idx[0].rows {
		pgIdx[string(row[0])] = string(row[1])
	}
	for name, ix := range cat.indexes {
		if ix.origin != "c" {
			continue
		}
		tab := cat.table(ix.table)
		if tab != nil && tab.temp {
			continue
		}
		def, ok := pgIdx[name]
		if !ok {
			t.Errorf("index %s missing from PostgreSQL", name)
			continue
		}
		if strings.Contains(def, "UNIQUE") != ix.unique || strings.Contains(def, " WHERE ") != ix.partial {
			t.Errorf("index %s: %s (SQLite unique=%v partial=%v)", name, def, ix.unique, ix.partial)
		}
	}
}

// copyOracleDB copies the oracle database (database and WAL) into a temporary directory
// and returns its path, or "" if it is absent.
func copyOracleDB(t *testing.T) string {
	t.Helper()
	if _, err := os.Stat(oracleDB); err != nil {
		return ""
	}
	dir := t.TempDir()
	for _, suffix := range []string{"", "-wal"} {
		b, err := os.ReadFile(oracleDB + suffix)
		if err != nil {
			continue
		}
		if err := os.WriteFile(dir+"/gme.sqlite"+suffix, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir + "/gme.sqlite"
}

// Importing the oracle database gives, table by table, the same rows in the same
// order (SELECT * without ORDER BY: SQLite's natural order) as the SQLite database.
func TestPostgresImportOracle(t *testing.T) {
	path := copyOracleDB(t)
	if path == "" {
		pgTestURL(t)
		t.Skip("oracle database missing")
	}
	d := openPgTest(t)
	ctx := context.Background()
	rep, err := ImportSQLite(ctx, path, d, ImportOptions{Log: quietLog})
	if err != nil {
		t.Fatalf("ImportSQLite: %v", err)
	}
	t.Logf("%d tables, %d rows imported", rep.Tables, rep.Rows)
	if _, err := ImportSQLite(ctx, path, d, ImportOptions{Log: quietLog}); err == nil {
		t.Error("second import without -replace accepted")
	}
	if _, err := ImportSQLite(ctx, path, d, ImportOptions{Replace: true, Log: quietLog}); err != nil {
		t.Fatalf("import -replace: %v", err)
	}
	src, err := Open(path, WithLogger(quietLog))
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	cat := pgConn(d).tr.ref.catalog()
	for name, tab := range cat.tables {
		if tab.temp {
			continue
		}
		// Go extension: the oracle database does not have the extension tables. They stay
		// empty, and the tracking of extension migrations is the PostgreSQL database's.
		if IsExtensionTable(name) && mustExec(t, src, "SELECT name FROM sqlite_master WHERE type = 'table' AND name = $1;", name).Empty() {
			if name == ExtensionStatusTable {
				if got := extensionStatus(t, d); !slices.Equal(got, extensionMigrationNames()) {
					t.Errorf("%s: %v", name, got)
				}
			} else if n := mustExec(t, d, "SELECT count(*) AS n FROM "+name+";").Front().Int64("n"); n != 0 {
				t.Errorf("%s: %d row(s), table missing from the source", name, n)
			}
			continue
		}
		q := "SELECT * FROM " + name + ";"
		want := mustExec(t, src, q)
		got := mustExec(t, d, q)
		if diff := diffResults(want, got); diff != "" {
			t.Errorf("%s: %s", name, diff)
		}
	}
	// The sequences resume after the oracle's ids.
	maxID := mustExec(t, src, "SELECT seq FROM sqlite_sequence WHERE name = 'user_units';")
	if maxID.Len() == 1 {
		mustExec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_type_id, base_hp, base_atk, base_def, base_rec) VALUES ('x', 1, 1, 1, 1, 1, 1);")
		res := mustExec(t, d, "SELECT max(user_unit_id) AS m FROM user_units;")
		if res.Front().Int64("m") != maxID.Front().Int64("seq")+1 {
			t.Errorf("next user_unit_id %d, sqlite_sequence %d", res.Front().Int64("m"), maxID.Front().Int64("seq"))
		}
	}
}

// diffResults compares two results (columns and rows, as text).
func diffResults(want, got Result) string {
	if want.Len() != got.Len() {
		return "rows: " + itoaInt(got.Len()) + ", expected " + itoaInt(want.Len())
	}
	if want.Len() == 0 {
		return ""
	}
	if len(want.impl.columnNames) != len(got.impl.columnNames) {
		return "columns: " + strings.Join(got.impl.columnNames, ",") + " vs expected " + strings.Join(want.impl.columnNames, ",")
	}
	for i, n := range want.impl.columnNames {
		if got.impl.columnNames[i] != n {
			return "column " + itoaInt(i) + ": " + got.impl.columnNames[i] + ", expected " + n
		}
	}
	for r := range want.impl.rows {
		for c := range want.impl.rows[r] {
			w, g := want.impl.rows[r][c], got.impl.rows[r][c]
			if w != g {
				return "row " + itoaInt(r) + " column " + want.impl.columnNames[c] + ": " + fmtValue(g) + ", expected " + fmtValue(w)
			}
		}
	}
	return ""
}

func fmtValue(v value) string {
	if v.null {
		return "NULL"
	}
	return "\"" + v.s + "\""
}

// The same requests, on SQLite and on PostgreSQL (new migrated databases), return the
// same rows (text, order, column names), AffectedRows, InsertID and errors.
func TestPostgresSameAsSQLite(t *testing.T) {
	pg := migratedPgTest(t)
	lite := migratedTest(t)
	type step struct {
		sql  string
		args []any
	}
	steps := []step{
		// Writes, last_insert_rowid() and changes().
		{"INSERT INTO user_info (id, gumi_user_id, device_id, username, level, zel) VALUES ($1, $2, $3, $4, $5, $6);", []any{"u1", "g1", "d1", "Neo", int32(5), int64(100)}},
		{"INSERT INTO user_info (id, gumi_user_id, device_id, username, level, zel) VALUES ($1, $2, $3, $4, $5, $6);", []any{"u2", "g2", "d2", "Trinity", int32(9), int64(50)}},
		{"INSERT INTO user_info (id, gumi_user_id, device_id) VALUES ('u3', 'g3', 'd3');", nil},
		{"INSERT INTO user_units (user_id, unit_id, unit_type_id, base_hp, base_atk, base_def, base_rec) VALUES ($1, $2, 1, 10, 11, 12, 13);", []any{"u1", int32(10011)}},
		{"INSERT INTO user_units (user_id, unit_id, unit_type_id, base_hp, base_atk, base_def, base_rec) VALUES ($1, $2, 1, 10, 11, 12, 13), ($1, $3, 2, 1, 1, 1, 1);", []any{"u1", int32(10012), int32(20011)}},
		{"INSERT OR IGNORE INTO user_scenarios (user_id, scenario_id) VALUES ($1, $2);", []any{"u1", int32(7)}},
		{"INSERT OR IGNORE INTO user_scenarios (user_id, scenario_id) VALUES ($1, $2);", []any{"u1", int32(7)}},
		{"CREATE INDEX IF NOT EXISTS test_idx ON user_scenarios(viewed_at);", nil},
		{"INSERT INTO user_items (user_id, item_id, item_num) VALUES ($1, $2, $3) ON CONFLICT(user_id, item_id) DO UPDATE SET item_num = item_num + excluded.item_num;", []any{"u1", int32(20), int32(3)}},
		{"INSERT INTO user_items (user_id, item_id, item_num) VALUES ($1, $2, $3) ON CONFLICT(user_id, item_id) DO UPDATE SET item_num = item_num + excluded.item_num;", []any{"u1", int32(20), int32(4)}},
		{"INSERT OR IGNORE INTO user_brave_medals (user_id, medal_id, possession) VALUES ($1, $2, $3) RETURNING *;", []any{"u1", int32(3), int32(1)}},
		{"INSERT OR REPLACE INTO server_state (name, value) VALUES ($1, $2);", []any{"cle", int64(1)}},
		{"INSERT OR REPLACE INTO server_state (name, value) VALUES ($1, $2);", []any{"cle", int64(2)}},
		{"UPDATE user_info SET zel = zel + $1 WHERE id = $2;", []any{int64(5), "u1"}},
		{"UPDATE user_info SET karma = MAX(0, karma - $1) WHERE id = $2;", []any{int64(5), "u2"}},
		{"DELETE FROM user_scenarios WHERE user_id = $1;", []any{"u9"}},
		// Reads: natural order, NULL, booleans, MAX/MIN, CAST, text.
		{"SELECT name, value FROM server_state;", nil},
		{"SELECT id, level, (level > 6) AS high, MAX(level, 7) AS m, MIN(level, NULL) AS n FROM user_info;", nil},
		{"SELECT id, username FROM user_info ORDER BY level DESC;", nil},
		{"SELECT id FROM user_info ORDER BY username;", nil},
		{"SELECT user_unit_id, unit_id FROM user_units WHERE user_id = $1;", []any{"u1"}},
		{"SELECT COUNT(*), SUM(level), MAX(level) FROM user_info;", nil},
		{"SELECT CAST(unit_id AS TEXT) || ':' || unit_type_id AS k FROM user_units ORDER BY user_unit_id;", nil},
		{"SELECT CAST('12abc' AS INTEGER) AS a, CAST('x' AS INTEGER) AS b, CAST(' -7' AS INTEGER) AS c;", nil},
		{"SELECT $1 AS a, $2 AS b, $1 + 1 AS c;", []any{int32(4), "x"}},
		{"SELECT item_num FROM user_items WHERE user_id = $1 AND item_id = $2;", []any{"u1", "20"}},
		{"SELECT item_num FROM user_items WHERE user_id = $1 AND item_id = $2;", []any{"u1", "number"}},
		{"SELECT id FROM user_info WHERE id = $1;", []any{int32(1)}},
		{"SELECT zel / 0 AS d, 7 / 2 AS q, 7 % 0 AS r;", nil},
		{"SELECT unit_id FROM user_units WHERE user_id = $1 AND user_unit_id IN (1000, 1001, 1002) ORDER BY unit_lvl DESC;", []any{"u1"}},
		{"SELECT (SELECT unit_id FROM user_units WHERE user_id = $1) AS u;", []any{"u1"}},
		{"SELECT kind, COUNT(*) FROM (SELECT unit_type_id AS kind FROM user_units) GROUP BY kind;", nil},
		{"SELECT DISTINCT user_id FROM user_units;", nil},
		{"SELECT user_id FROM user_units UNION SELECT id FROM user_info;", nil},
		{"SELECT id FROM user_info LIMIT -1 OFFSET 1;", nil},
		{"SELECT date('2026-11-08', '-7 day') AS d, strftime('%Y-%m-%d %H:%M:%S', '2026-01-02 03:04:05') AS s;", nil},
		{"SELECT strftime('%s', '2026-11-08 12:00:00') AS a, strftime('%j %w %H:%M %d/%m', '2026-11-08 12:34:56') AS b," +
			" julianday('2000-01-01') AS c, datetime(1700000000, 'unixepoch') AS d, date('2026-01-31', '+1 month') AS e," +
			" date('2026-11-08', 'start of month') AS f, time('12:34:56') AS g, date('2024-02-29', '+1 year') AS h," +
			" date('2026-11-08', '-13 months') AS i, date('nonsense') AS j, datetime('2026-11-08T01:02:03', '+90 minutes') AS k;", nil},
		{"SELECT CAST(1.5 AS TEXT) AS a, CAST(2.0 AS TEXT) AS b, 3 || 'x' AS c, 'a' LIKE 'A' AS d, 'a_c' LIKE 'abc' AS e," +
			" CAST(7.9 AS INTEGER) AS f, CAST(-7.9 AS INTEGER) AS g, length(12345) AS h, instr('abcabc', 'ca') AS i;", nil},
		{"SELECT group_concat(id) AS ids FROM (SELECT id FROM user_info ORDER BY id DESC);", nil},
		{"SELECT id, CASE WHEN level > 6 THEN 'haut' ELSE level END AS l FROM user_info ORDER BY id;", nil},
		// Errors: uniqueness constraint, rolled-back transaction.
		{"INSERT INTO user_info (id, gumi_user_id, device_id) VALUES ('u1', 'g', 'd');", nil},
	}
	ctx := context.Background()
	for _, s := range steps {
		want, werr := lite.Exec(ctx, s.sql, s.args...)
		got, gerr := pg.Exec(ctx, s.sql, s.args...)
		if (werr == nil) != (gerr == nil) {
			t.Errorf("%s: SQLite error %v, PostgreSQL %v", s.sql, werr, gerr)
			continue
		}
		if werr != nil {
			var we, ge *Error
			if errors.As(werr, &we) && errors.As(gerr, &ge) && we.Kind != ge.Kind {
				t.Errorf("%s: error %s, expected %s", s.sql, ge.Kind, we.Kind)
			}
			continue
		}
		if diff := diffResults(want, got); diff != "" {
			t.Errorf("%s: %s", s.sql, diff)
		}
		if want.AffectedRows() != got.AffectedRows() || want.InsertID() != got.InsertID() {
			t.Errorf("%s: affected %d insertID %d, expected %d %d", s.sql, got.AffectedRows(), got.InsertID(),
				want.AffectedRows(), want.InsertID())
		}
		if want.Len() > 0 && strings.Join(want.impl.columnNames, ",") != strings.Join(got.impl.columnNames, ",") {
			t.Errorf("%s: columns %v, expected %v", s.sql, got.impl.columnNames, want.impl.columnNames)
		}
	}
	// Transaction: an error rolls it back, the following requests fail.
	for name, d := range map[string]*DB{"sqlite": lite, "postgres": pg} {
		tx, err := d.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO user_info (id, gumi_user_id, device_id) VALUES ('u1', 'g', 'd');"); err == nil {
			t.Errorf("%s: duplicate accepted", name)
		}
		if _, err := tx.Exec(ctx, "SELECT 1;"); err == nil || !strings.Contains(err.Error(), "rolled back") {
			t.Errorf("%s: query after error: %v", name, err)
		}
		tx.Release()
		if _, err := d.Exec(ctx, "SELECT 1;"); err != nil {
			t.Errorf("%s: connection unusable after the rollback: %v", name, err)
		}
	}
}

// PostgreSQL restarted (connection dropped): the current request fails, the next one
// reopens the connection.
func TestPostgresReconnect(t *testing.T) {
	d := migratedPgTest(t)
	ctx := context.Background()
	pid := pgConn(d).conn.PID()
	admin, err := pgconn.Connect(ctx, pgTestURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	if err := admin.Exec(ctx, "SELECT pg_terminate_backend("+itoaInt(int(pid))+")").Close(); err != nil {
		t.Fatal(err)
	}
	var last error
	for i := 0; i < 3; i++ {
		if _, last = d.Exec(ctx, "SELECT COUNT(*) FROM migration_status;"); last == nil {
			break
		}
	}
	if last != nil {
		t.Fatalf("no reconnection: %v", last)
	}
	if pgConn(d).conn.PID() == pid {
		t.Error("same server process after the cut")
	}
}
