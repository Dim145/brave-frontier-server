package db

// The caches indexed by the text of the queries are bounded (review 127, 4-01 and 4-02):
// lists of ids received from the client, written into the text, no longer make them grow
// without end.

import (
	"encoding/binary"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

// idList: n ids starting from 1 000 000 + base, separated by commas.
func idList(base, n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(1_000_000 + base + i))
	}
	return b.String()
}

// sqliteOnly skips the test on another engine (-tags bfpgtest: Open opens PostgreSQL).
func sqliteOnly(t *testing.T, d *DB) {
	t.Helper()
	if _, ok := d.conn.(*sqlite3Connection); !ok {
		t.Skip("SQLite engine only")
	}
}

// preparedStatements: the live prepared statements of the connection
// (sqlite3_next_stmt), by text.
func preparedStatements(t *testing.T, d *DB) map[string]uintptr {
	t.Helper()
	d.lock <- struct{}{}
	defer d.release()
	c := d.conn.(*sqlite3Connection)
	out := map[string]uintptr{}
	for s := sqlite3.Xsqlite3_next_stmt(c.tls, c.db, 0); s != 0; s = sqlite3.Xsqlite3_next_stmt(c.tls, c.db, s) {
		out[libc.GoString(sqlite3.Xsqlite3_sql(c.tls, s))] = s
	}
	return out
}

// statementMemory: sqlite3_db_status(SQLITE_DBSTATUS_STMT_USED), the memory held
// by the prepared statements of the connection (bytes).
func statementMemory(t *testing.T, d *DB) int64 {
	t.Helper()
	d.lock <- struct{}{}
	defer d.release()
	c := d.conn.(*sqlite3Connection)
	p := c.tls.Alloc(8)
	defer c.tls.Free(8)
	if rc := sqlite3.Xsqlite3_db_status(c.tls, c.db, sqlite3.SQLITE_DBSTATUS_STMT_USED, p, p+4, 0); rc != sqlite3.SQLITE_OK {
		t.Fatalf("sqlite3_db_status: %d", rc)
	}
	return int64(int32(binary.NativeEndian.Uint32(libc.GoBytes(p, 4))))
}

// UnitSell writes the user_unit_id values received into the text of two queries with parameters.
// Each forged list (made-up ids: nothing is sold) left its prepared statement
// until shutdown, 1.1 MiB for 5 000 ids.
func TestStatementCacheBounded(t *testing.T) {
	d := openTest(t)
	sqliteOnly(t, d)
	mustExec(t, d, "CREATE TABLE user_units (user_unit_id INTEGER PRIMARY KEY, user_id TEXT, unit_id INTEGER);")
	mustExec(t, d, "INSERT INTO user_units (user_unit_id, user_id, unit_id) VALUES (1, '1', 10011);")
	const hot = "SELECT unit_id FROM user_units WHERE user_id = $1;"
	mustExec(t, d, hot, "1")
	hotStmt := preparedStatements(t, d)[hot]
	if hotStmt == 0 {
		t.Fatal("a parameterized statement is not kept")
	}
	before, memBefore := len(preparedStatements(t, d)), statementMemory(t, d)

	// 40 forged lists of 5 000 ids (a query of ~120 KiB each), all different.
	for r := 0; r < 40; r++ {
		sell := "SELECT unit_id FROM user_units WHERE user_id=$1 AND user_unit_id IN (" + idList(r*5000, 5000) + ");"
		if res := mustExec(t, d, sell, "1"); res.Len() != 0 {
			t.Fatalf("forged list: %d rows", res.Len())
		}
		mustExec(t, d, hot, "1")
	}
	after, memAfter := len(preparedStatements(t, d)), statementMemory(t, d)
	t.Logf("40 lists of 5,000 ids: %d -> %d prepared statements, %d -> %d bytes (SQLITE_DBSTATUS_STMT_USED)",
		before, after, memBefore, memAfter)
	if after != before || memAfter-memBefore > 1<<20 {
		t.Errorf("forged lists stay prepared: %d -> %d statements, +%d bytes", before, after, memAfter-memBefore)
	}

	// Short lists, each one kept: the bound on the count, and the query served again and
	// again stays prepared only once.
	for r := 0; r < 3*kMaxCachedStatements; r++ {
		sell := "SELECT unit_id FROM user_units WHERE user_id=$1 AND user_unit_id IN (" + idList(r*10, 10) + ");"
		mustExec(t, d, sell, "1")
		mustExec(t, d, hot, "1")
	}
	live := preparedStatements(t, d)
	if len(live) > kMaxCachedStatements {
		t.Errorf("%d prepared statements kept, bound %d", len(live), kMaxCachedStatements)
	}
	if live[hot] != hotStmt {
		t.Errorf("the constantly served statement was evicted from the cache")
	}
	if res := mustExec(t, d, "SELECT unit_id FROM user_units WHERE user_id=$1 AND user_unit_id IN (1, 2);", "1"); res.Len() != 1 ||
		res.At(0).Int64("unit_id") != 10011 {
		t.Errorf("statement after the evictions: %d rows", res.Len())
	}
}

// A statement freed when leaving the cache is prepared again, with the same result;
// closing the database frees everything.
func TestStatementCacheEviction(t *testing.T) {
	d := openTest(t)
	sqliteOnly(t, d)
	mustExec(t, d, "CREATE TABLE t (k INTEGER PRIMARY KEY, v TEXT);")
	mustExec(t, d, "INSERT INTO t (k, v) VALUES (1, 'one'), (2, 'two');")
	first := "SELECT v FROM t WHERE k = $1 AND 0 = 0;"
	if v := mustExec(t, d, first, 1).At(0).String("v"); v != "one" {
		t.Fatalf("first read: %q", v)
	}
	for i := 1; i <= kMaxCachedStatements; i++ {
		mustExec(t, d, "SELECT v FROM t WHERE k = $1 AND "+strconv.Itoa(i)+" = "+strconv.Itoa(i)+";", 2)
	}
	if _, kept := preparedStatements(t, d)[first]; kept {
		t.Fatal("the least served statement is still prepared")
	}
	if v := mustExec(t, d, first, 2).At(0).String("v"); v != "two" {
		t.Fatalf("read after eviction: %q", v)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// bumpText: a new text on each call, the one gme.BumpArchiveCounters wrote
// before binding the player and the amounts ($n).
func bumpText(user string, zel, karma int64) string {
	return "INSERT INTO user_team_archive (user_id, zel_mission, karma_mission) VALUES ('" + user + "', " +
		strconv.FormatInt(zel, 10) + ", " + strconv.FormatInt(karma, 10) +
		") ON CONFLICT(user_id) DO UPDATE SET zel_mission = zel_mission + excluded.zel_mission, karma_mission = karma_mission + excluded.karma_mission;"
}

// On PostgreSQL, each new text was translated then kept until shutdown: one per
// MissionEnd (BumpArchiveCounters, before its $n), one per forged list.
func TestTranslationCacheBounded(t *testing.T) {
	tr := testTranslator(t)
	if _, err := tr.translate(bumpText("100", 1, 1)); err != nil {
		t.Fatalf("translation: %v", err)
	}
	const n = 3 * kMaxTranslations
	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	for i := 0; i < n; i++ {
		if _, err := tr.translate(bumpText(strconv.Itoa(100+i%50), int64(1000+i), int64(i%97))); err != nil {
			t.Fatalf("translation %d: %v", i, err)
		}
	}
	// A list received from the client (UnitSell, 5 000 ids): translated, not kept.
	sell := "SELECT unit_id FROM user_units WHERE user_id=$1 AND user_unit_id IN (" + idList(0, 5000) + ");"
	tpl, err := tr.translate(sell)
	if err != nil || tpl.nParams != 1 {
		t.Fatalf("IN list: %v", err)
	}
	runtime.GC()
	runtime.ReadMemStats(&m1)
	tr.mu.Lock()
	kept, bytes := tr.cache.len(), tr.cache.bytes
	_, sellKept := tr.cache.items[sell]
	tr.mu.Unlock()
	t.Logf("%d distinct texts: %d translations kept (%d bytes of text); live heap %+d KiB",
		n+1, kept, bytes, (int64(m1.HeapAlloc)-int64(m0.HeapAlloc))/1024)
	if kept > kMaxTranslations || bytes > kMaxTranslationText || sellKept {
		t.Errorf("translation cache not bounded: %d entries, %d bytes, list kept: %v", kept, bytes, sellKept)
	}
	// An evicted text is translated again identically.
	again, err := tr.translate(bumpText("100", 1, 1))
	if err != nil || again.text() == "" {
		t.Fatalf("retranslation: %v", err)
	}
	if fresh, _ := (&translator{ref: tr.ref, cache: newLRU[translation](1, 1, nil)}).build(bumpText("100", 1, 1)); fresh.text() != again.text() {
		t.Errorf("different retranslation:\n%s\n%s", again.text(), fresh.text())
	}
}

// Translation rejections are kept too, under the same bounds.
func TestTranslationErrorsCached(t *testing.T) {
	tr := testTranslator(t)
	const bad = "SELEC nothing;"
	if _, err := tr.translate(bad); err == nil {
		t.Fatal("invalid text translated")
	}
	tr.mu.Lock()
	cached, ok := tr.cache.items[bad]
	tr.mu.Unlock()
	if !ok || cached.Value.(*lruEntry[translation]).val.err == nil {
		t.Fatal("rejection not kept")
	}
	if _, err := tr.translate(bad); err == nil {
		t.Fatal("rejection kept, then translated")
	}
}
