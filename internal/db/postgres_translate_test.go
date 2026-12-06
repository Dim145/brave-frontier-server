package db

// Tests of the SQLite → PostgreSQL translation without PostgreSQL: generated text, rendering
// of parameters, conversion of read values, natural order.

import (
	"math"
	"strings"
	"sync"
	"testing"
)

var (
	testRefOnce sync.Once
	testRef     *refDB
	testRefErr  error
)

// testTranslator returns a translator on the reference database (shared between tests).
func testTranslator(t *testing.T) *translator {
	t.Helper()
	testRefOnce.Do(func() { testRef, testRefErr = newRefDB() })
	if testRefErr != nil {
		t.Fatalf("reference database: %v", testRefErr)
	}
	return newTranslator(testRef)
}

func translateText(t *testing.T, sql string) string {
	t.Helper()
	tpl, err := testTranslator(t).translate(sql)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return tpl.text()
}

func TestPgTranslate(t *testing.T) {
	cases := []struct{ sqlite, pg string }{
		// Booleans: integer condition, comparison rendered as a value.
		{"UPDATE migration_status SET hash = hash WHERE 0;", "UPDATE migration_status SET hash = hash WHERE FALSE"},
		{"SELECT (level > 3) AS x FROM user_info WHERE id = $1;",
			"SELECT CAST((level > 3) AS INTEGER) AS x FROM user_info WHERE (id = $1) ORDER BY user_info.id NULLS FIRST, user_info.rowid NULLS FIRST"},
		// INSERT OR IGNORE, hidden rowid for last_insert_rowid().
		{"INSERT OR IGNORE INTO user_scenarios (user_id, scenario_id) VALUES ($1, $2);",
			"INSERT INTO user_scenarios (user_id, scenario_id) VALUES ($1, $2) ON CONFLICT DO NOTHING RETURNING rowid"},
		// Upsert: columns of the existing row qualified, row inserted or updated.
		{"INSERT INTO user_items (user_id, item_id, item_num) VALUES ($1, $2, $3) ON CONFLICT(user_id, item_id) DO UPDATE SET item_num = item_num + excluded.item_num;",
			"INSERT INTO user_items (user_id, item_id, item_num) VALUES ($1, $2, $3) ON CONFLICT (user_id, item_id) DO UPDATE SET" +
				" item_num = (user_items.item_num + excluded.item_num) RETURNING instance_id, CAST((xmax = 0) AS INTEGER)"},
		// Scalar MAX/MIN.
		{"UPDATE user_info SET karma = MAX(0, karma - $1) WHERE id = $2;",
			"UPDATE user_info SET karma = bf_max(0, (karma - $1)) WHERE (id = $2)"},
		// Comparison of a parameter with a TEXT column: TEXT affinity.
		{"SELECT COUNT(*) AS n FROM user_campaign_missions WHERE user_id = $1 AND mission_id IN (1001, 1002);",
			"SELECT count(*) AS n FROM user_campaign_missions WHERE ((user_id = $1) AND (mission_id IN ('1001', '1002')))"},
		// Date functions and CAST.
		{"SELECT CAST(strftime('%s', 'now') AS INTEGER) AS t;", "SELECT bf_int(bf_strftime('%s', 'now')) AS t"},
		{"DELETE FROM user_helper_lends WHERE user_id = $1 AND day < date($2, $3);",
			"DELETE FROM user_helper_lends WHERE ((user_id = $1) AND (day < bf_date(CAST($2 AS TEXT), CAST($3 AS TEXT))))"},
		// instr, lower.
		{"SELECT g.guild_id FROM user_guilds g WHERE instr(lower(g.name), lower($1)) > 0 ORDER BY g.guild_id DESC;",
			"SELECT g.guild_id FROM user_guilds AS g WHERE (strpos(lower(g.name COLLATE \"C\"), lower(CAST($1 AS TEXT) COLLATE \"C\")) > 0)" +
				" ORDER BY g.guild_id DESC NULLS LAST"},
		// CROSS JOIN … ON: inner join.
		{"SELECT i.id FROM gumi_live_users g CROSS JOIN user_info i ON i.gumi_user_id = g.id ORDER BY g.last_login_at DESC LIMIT $1;",
			"SELECT i.id FROM gumi_live_users AS g JOIN user_info AS i ON (i.gumi_user_id = g.id) ORDER BY g.last_login_at DESC NULLS LAST," +
				" g.rowid DESC NULLS LAST, i.gumi_user_id NULLS FIRST, i.rowid NULLS FIRST" +
				" LIMIT CAST(CASE WHEN $1 < 0 THEN NULL ELSE $1 END AS BIGINT)"},
		// UNION: sorted on all the columns, like SQLite.
		{"SELECT target_user_id AS other FROM raid_blacklist WHERE user_id = $1 UNION SELECT user_id AS other FROM raid_blacklist WHERE target_user_id = $2;",
			"SELECT target_user_id AS other FROM raid_blacklist WHERE (user_id = $1) UNION SELECT user_id AS other FROM raid_blacklist" +
				" WHERE (target_user_id = $2) ORDER BY 1 NULLS FIRST"},
		// GROUP BY: groups in the order of their key.
		{"SELECT kind, SUM(amount) AS total FROM user_achievement_deliver WHERE user_id = $1 GROUP BY kind;",
			"SELECT kind, sum(amount) AS total FROM user_achievement_deliver WHERE (user_id = $1) GROUP BY kind ORDER BY kind NULLS FIRST"},
		// Scalar subquery: first row only.
		{"SELECT (SELECT unit_id FROM user_units WHERE user_id = $1) AS u;",
			"SELECT (SELECT unit_id FROM user_units WHERE (user_id = $1) ORDER BY user_units.user_id NULLS FIRST, user_units.user_unit_id NULLS FIRST LIMIT 1) AS u"},
		// Division by zero: NULL.
		{"SELECT zel / gems AS r FROM user_info WHERE id = $1;",
			"SELECT (zel / NULLIF(gems, 0)) AS r FROM user_info WHERE (id = $1) ORDER BY user_info.id NULLS FIRST, user_info.rowid NULLS FIRST"},
		// SELECT *: columns of the catalog (without the hidden rowid).
		{"SELECT * FROM server_state WHERE name = $1;",
			"SELECT server_state.name, server_state.value FROM server_state WHERE (name = $1) ORDER BY server_state.name NULLS FIRST, server_state.rowid NULLS FIRST"},
		// Transactions.
		{"begin", "BEGIN"}, {"commit", "COMMIT"}, {"rollback", "ROLLBACK"},
	}
	for _, c := range cases {
		if got := translateText(t, c.sqlite); got != c.pg {
			t.Errorf("%s\n  got      %s\n  expected %s", c.sqlite, got, c.pg)
		}
	}
}

func TestPgTranslateDDL(t *testing.T) {
	cases := []struct{ sqlite, pg string }{
		{"CREATE TABLE IF NOT EXISTS t1 (id INTEGER PRIMARY KEY AUTOINCREMENT CHECK(id BETWEEN 1 AND 9), name TEXT NOT NULL DEFAULT '', n INTEGER(10) NOT NULL DEFAULT 0);",
			"CREATE TABLE IF NOT EXISTS t1 (id BIGINT PRIMARY KEY CHECK ((id BETWEEN 1 AND 9))," +
				` name TEXT COLLATE "C" NOT NULL DEFAULT '', n BIGINT NOT NULL DEFAULT 0)` +
				`; CREATE TABLE IF NOT EXISTS sqlite_sequence (name TEXT COLLATE "C", seq BIGINT, rowid BIGINT GENERATED BY DEFAULT AS IDENTITY)` +
				"; CREATE OR REPLACE FUNCTION bf_rowid_t1() RETURNS trigger LANGUAGE plpgsql AS $bf$ BEGIN IF NEW.id IS NULL THEN" +
				" NEW.id := GREATEST(COALESCE((SELECT max(seq) FROM sqlite_sequence WHERE name = 't1'), 0)," +
				" COALESCE((SELECT max(id) FROM t1), 0)) + 1; END IF; UPDATE sqlite_sequence SET seq = NEW.id WHERE name = 't1'" +
				" AND seq < NEW.id; IF NOT FOUND AND NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 't1') THEN" +
				" INSERT INTO sqlite_sequence (name, seq) VALUES ('t1', NEW.id); END IF; RETURN NEW; END $bf$;" +
				" CREATE OR REPLACE TRIGGER bf_rowid BEFORE INSERT ON t1 FOR EACH ROW EXECUTE FUNCTION bf_rowid_t1()"},
		{"CREATE TABLE t3 (unit_id INTEGER PRIMARY KEY, v INTEGER);",
			"CREATE TABLE t3 (unit_id BIGINT PRIMARY KEY, v BIGINT); CREATE OR REPLACE FUNCTION bf_rowid_t3() RETURNS trigger" +
				" LANGUAGE plpgsql AS $bf$ BEGIN IF NEW.unit_id IS NULL THEN NEW.unit_id := COALESCE((SELECT max(unit_id) FROM t3), 0) + 1;" +
				" END IF; RETURN NEW; END $bf$; CREATE OR REPLACE TRIGGER bf_rowid BEFORE INSERT ON t3 FOR EACH ROW EXECUTE FUNCTION bf_rowid_t3()"},
		{"CREATE TABLE t2 (a TEXT NOT NULL, b INTEGER NOT NULL, PRIMARY KEY (a, b));",
			`CREATE TABLE t2 (a TEXT COLLATE "C" NOT NULL, b BIGINT NOT NULL, rowid BIGINT GENERATED BY DEFAULT AS IDENTITY, PRIMARY KEY (a, b))`},
		{"CREATE TEMP TABLE evo_lower (lower_id INTEGER NOT NULL, evo_id INTEGER NOT NULL);",
			"CREATE TEMPORARY TABLE evo_lower (lower_id BIGINT NOT NULL, evo_id BIGINT NOT NULL, rowid BIGINT GENERATED BY DEFAULT AS IDENTITY)"},
		{"CREATE INDEX temp.evo_lower_evo ON evo_lower (evo_id);", "CREATE INDEX evo_lower_evo ON evo_lower (evo_id)"},
		{"CREATE UNIQUE INDEX IF NOT EXISTS gumi_live_users_device_key ON gumi_live_users(device_key) WHERE device_key IS NOT NULL;",
			"CREATE UNIQUE INDEX IF NOT EXISTS gumi_live_users_device_key ON gumi_live_users (device_key) WHERE (device_key IS NOT NULL)"},
		{"ALTER TABLE user_units ADD COLUMN fe_skill_info TEXT NOT NULL DEFAULT '';",
			`ALTER TABLE user_units ADD COLUMN fe_skill_info TEXT COLLATE "C" NOT NULL DEFAULT ''`},
		{"ALTER TABLE user_units RENAME COLUMN add_heal TO add_rec;", "ALTER TABLE user_units RENAME COLUMN add_heal TO add_rec"},
		{"DROP TABLE temp.evo_lower;", "DROP TABLE pg_temp.evo_lower"},
	}
	for _, c := range cases {
		if got := translateText(t, c.sqlite); got != c.pg {
			t.Errorf("%s\n  got      %s\n  expected %s", c.sqlite, got, c.pg)
		}
	}
}

func TestPgTranslateErrors(t *testing.T) {
	tr := testTranslator(t)
	cases := map[string]string{
		"SELECT 1; SELECT 2;":   "Multiple semicolon separated statements are unsupported",
		"SELECT 1; -- note":     "Multiple semicolon separated statements are unsupported",
		"PRAGMA journal_mode;":  "PRAGMA",
		"SELECT * FROM t WHERE": "syntax error",
	}
	for sql, want := range cases {
		if _, err := tr.translate(sql); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, expected %q", sql, err, want)
		}
	}
	// A final ";" followed by whitespace is accepted.
	if _, err := tr.translate("SELECT 1;  \n"); err != nil {
		t.Errorf("SELECT 1; + blanks: %v", err)
	}
}

// The $n are numbered by first appearance, like drogon/SQLite.
func TestPgPlaceholderOrder(t *testing.T) {
	tr := testTranslator(t)
	tpl, err := tr.translate("SELECT $2 AS x, $1 AS y, $2 AS z;")
	if err != nil {
		t.Fatal(err)
	}
	if tpl.nParams != 2 {
		t.Errorf("%d parameters, expected 2", tpl.nParams)
	}
	params, _ := bindValues([]any{"first", "second"})
	if got := tpl.render(params); got != "SELECT 'first' AS x, 'second' AS y, 'first' AS z" {
		t.Errorf("rendered: %s", got)
	}
	// Missing argument: NULL.
	params, _ = bindValues([]any{"p"})
	if got := tpl.render(params); got != "SELECT 'p' AS x, NULL AS y, 'p' AS z" {
		t.Errorf("rendered: %s", got)
	}
}

func TestPgRenderParam(t *testing.T) {
	cases := []struct {
		v    any
		hint paramHint
		want string
	}{
		{int32(5), hintNone, "5"},
		{int32(-5), hintNone, "(-5)"},
		{uint32(4294967295), hintNone, "(-1)"}, // bound as int32, like drogon
		{true, hintNone, "1"},
		{int64(42), hintText, "'42'"},
		{"it's", hintNone, "'it''s'"},
		{"a\x00b", hintNone, "'a'"}, // cut at the first NUL byte
		{"12", hintNumeric, "12"},
		{" -3 ", hintNumeric, "(-3)"},
		{"abc", hintNumeric, "'Infinity'::double precision"},
		{1.5, hintNone, "CAST(1.5 AS DOUBLE PRECISION)"},
		{math.NaN(), hintNone, "NULL"},
		{2.0, hintText, "'2.0'"},
		{[]byte{0xde, 0xad}, hintNone, `'\xdead'::bytea`},
		{[]byte{}, hintNone, "NULL"},
		{nil, hintNone, "NULL"},
	}
	for _, c := range cases {
		p, err := bindValue(c.v)
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		renderParam(&b, p, c.hint)
		if b.String() != c.want {
			t.Errorf("%#v (hint %d): %s, expected %s", c.v, c.hint, b.String(), c.want)
		}
	}
}

func TestPgValue(t *testing.T) {
	cases := []struct {
		raw  string
		oid  uint32
		want string
	}{
		{"t", oidBool, "1"}, {"f", oidBool, "0"},
		{"42", oidInt8, "42"},
		{"1.5", oidFloat8, "1.500000"}, {"0.1", oidFloat8, "0.100000"},
		{"Infinity", oidFloat8, "inf"},
		{"123", oidNumeric, "123"}, {"2.5000", oidNumeric, "2.500000"},
		{`\x41420043`, oidBytea, "AB\x00C"},
		{"texte", 25, "texte"},
	}
	for _, c := range cases {
		v, err := pgValue([]byte(c.raw), c.oid)
		if err != nil || v.s != c.want || v.null {
			t.Errorf("%s (%d): %q %v, expected %q", c.raw, c.oid, v.s, err, c.want)
		}
	}
	if v, _ := pgValue(nil, oidInt8); !v.null {
		t.Error("NULL not recognized")
	}
}

// SQLite's printf("%!.15g") (CAST of a real to text).
func TestSqliteRealText(t *testing.T) {
	cases := map[float64]string{
		1: "1.0", 1.5: "1.5", 0.1: "0.1", 100: "100.0", 1e20: "1.0e+20", 1.25e-7: "1.25e-07",
		123456789012345678: "1.23456789012346e+17", -2.5: "-2.5", math.Inf(1): "Inf",
	}
	for f, want := range cases {
		if got := sqliteRealText(f); got != want {
			t.Errorf("%v: %s, expected %s", f, got, want)
		}
	}
}

// The natural order follows SQLite's plan: index, rowid, backward scan.
func TestPgNaturalOrder(t *testing.T) {
	cases := []struct{ sqlite, order string }{
		// Table scan: rowid.
		{"SELECT name, value FROM server_state;", "ORDER BY server_state.rowid NULLS FIRST"},
		// Index (user_id) then rowid (INTEGER PRIMARY KEY).
		{"SELECT user_unit_id FROM user_units WHERE user_id = $1;", "ORDER BY user_units.user_id NULLS FIRST, user_units.user_unit_id NULLS FIRST"},
		// ORDER BY … DESC satisfied by the index backward: backward tie-break.
		{"SELECT battle_id FROM arena_battle WHERE attacker_id = $1 AND status = 0 ORDER BY battle_id DESC LIMIT 1;",
			"ORDER BY battle_id DESC NULLS LAST, arena_battle.attacker_id DESC NULLS LAST, arena_battle.status DESC NULLS LAST LIMIT 1"},
	}
	for _, c := range cases {
		if got := translateText(t, c.sqlite); !strings.HasSuffix(got, c.order) {
			t.Errorf("%s\n  got      %s\n  expected …%s", c.sqlite, got, c.order)
		}
	}
}

// Review DB-2: the URL may change the session settings, except standard_conforming_strings,
// on which the quoting of rendered literals (pgQuote) depends.
func TestPgSessionParamsForceStandardStrings(t *testing.T) {
	params := map[string]string{"standard_conforming_strings": "off", "lock_timeout": "2s"}
	pgSessionParams(params)
	if params["standard_conforming_strings"] != "on" {
		t.Errorf("standard_conforming_strings = %q, want on", params["standard_conforming_strings"])
	}
	if params["lock_timeout"] != "2s" || params["TimeZone"] != "UTC" {
		t.Errorf("other settings: %v", params)
	}
}
