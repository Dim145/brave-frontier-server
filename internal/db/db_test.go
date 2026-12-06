package db

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// quietLog is a silent logger for the tests.
var quietLog = slog.New(slog.NewTextHandler(io.Discard, nil))

// openTest opens a new database in a temporary directory.
func openTest(t *testing.T) *DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "gme.sqlite"), WithLogger(quietLog))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func mustExec(t *testing.T, d Database, sql string, args ...any) Result {
	t.Helper()
	res, err := d.Exec(context.Background(), sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res
}

func TestOpenPragmas(t *testing.T) {
	d := openTest(t)
	cases := map[string]string{
		"PRAGMA busy_timeout;": "10000",
		"PRAGMA journal_mode;": "wal",
		"PRAGMA cache_size;":   "-131072",
		"PRAGMA foreign_keys;": "0",
	}
	for sql, want := range cases {
		if got := mustExec(t, d, sql).Front().At(0).String(); got != want {
			t.Errorf("%s = %q, expected %q", sql, got, want)
		}
	}
}

// The $n are bound in the order of their first appearance, as SQLite
// numbers named parameters: the number written does not count.
func TestPlaceholderOrder(t *testing.T) {
	d := openTest(t)
	row := mustExec(t, d, "SELECT $2 AS x, $1 AS y;", "first", "second").Front()
	if row.String("x") != "first" || row.String("y") != "second" {
		t.Errorf("$2, $1: x=%q y=%q", row.String("x"), row.String("y"))
	}
	row = mustExec(t, d, "SELECT $1 AS a, $1 AS b, $2 AS c;", 1, 2).Front()
	if row.Int32("a") != 1 || row.Int32("b") != 1 || row.Int32("c") != 2 {
		t.Errorf("repeated $1: %d %d %d", row.Int32("a"), row.Int32("b"), row.Int32("c"))
	}
	row = mustExec(t, d, "SELECT $3 AS a, $1 AS b;", "p", "q").Front()
	if row.String("a") != "p" || row.String("b") != "q" {
		t.Errorf("$3, $1: a=%q b=%q", row.String("a"), row.String("b"))
	}
	// Missing argument: NULL. Extra argument: SQLITE_RANGE.
	if row := mustExec(t, d, "SELECT $1 AS a, $2 AS b;", 5).Front(); !row.IsNull("b") {
		t.Errorf("unbound parameter: %q", row.String("b"))
	}
	if _, err := d.Exec(context.Background(), "SELECT $1;", 1, 2); err == nil || err.Error() != "column index out of range" {
		t.Errorf("extra argument: %v", err)
	}
}

func TestBindConversions(t *testing.T) {
	d := openTest(t)
	type UnitID uint32
	cases := []struct {
		arg      any
		typ, val string
	}{
		{uint32(4294967295), "integer", "-1"}, // sqlite3_bind_int(*(int32_t*))
		{uint32(2147483648), "integer", "-2147483648"},
		{UnitID(4294967295), "integer", "-1"}, // named type
		{uint64(18446744073709551615), "integer", "-1"},
		{uint16(65535), "integer", "-1"},
		{int32(-5), "integer", "-5"},
		{int64(1) << 40, "integer", "1099511627776"},
		{5, "integer", "5"},
		{true, "integer", "1"},
		{false, "integer", "0"},
		{1.5, "real", "1.500000"},
		{float32(0.25), "real", "0.250000"},
		{"ab\x00cd", "text", "ab"}, // cut at the first null byte
		{"", "text", ""},
		{[]byte{0, 0xff}, "blob", "\x00\xff"},
		{[]byte{}, "null", ""}, // empty std::vector<char>: NULL
		{nil, "null", ""},
		{(*int32)(nil), "null", ""}, // empty std::optional
		{ptr(int32(7)), "integer", "7"},
	}
	for _, c := range cases {
		row := mustExec(t, d, "SELECT typeof($1) AS t, $1 AS v;", c.arg).Front()
		if row.String("t") != c.typ || row.String("v") != c.val {
			t.Errorf("%T(%v): %s %q, expected %s %q", c.arg, c.arg, row.String("t"), row.String("v"), c.typ, c.val)
		}
	}
	if _, err := d.Exec(context.Background(), "SELECT $1;", struct{}{}); err == nil {
		t.Error("unsupported type accepted")
	}
}

func ptr[T any](v T) *T { return &v }

func TestMultipleStatementsRefused(t *testing.T) {
	d := openTest(t)
	for _, sql := range []string{"SELECT 1; SELECT 2;", "SELECT 1; -- comment", "SELECT 1;\x00SELECT 2;"} {
		_, err := d.Exec(context.Background(), sql)
		if err == nil || err.Error() != "Multiple semicolon separated statements are unsupported" {
			t.Errorf("%q: %v", sql, err)
		}
	}
	mustExec(t, d, "SELECT 1;  \n\t")
	if _, err := d.Exec(context.Background(), "  "); err == nil || err.Error() != "not an error" {
		t.Errorf("empty query: %v", err)
	}
}

func TestAffectedRowsAndInsertID(t *testing.T) {
	d := openTest(t)
	mustExec(t, d, "CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT UNIQUE);")
	res := mustExec(t, d, "INSERT INTO t (v) VALUES ('a');")
	if res.AffectedRows() != 1 || res.InsertID() != 1 {
		t.Errorf("INSERT: %d %d", res.AffectedRows(), res.InsertID())
	}
	mustExec(t, d, "INSERT INTO t (v) VALUES ('b'), ('c');")
	res = mustExec(t, d, "SELECT * FROM t;")
	if res.AffectedRows() != 0 || res.InsertID() != 0 || res.Len() != 3 {
		t.Errorf("SELECT: %d %d %d", res.AffectedRows(), res.InsertID(), res.Len())
	}
	// Identical to the C++: read on the connection after a query that writes.
	res = mustExec(t, d, "UPDATE t SET v = v || 'x';")
	if res.AffectedRows() != 3 || res.InsertID() != 3 {
		t.Errorf("UPDATE: %d %d", res.AffectedRows(), res.InsertID())
	}
	res = mustExec(t, d, "CREATE TABLE u (x INTEGER);")
	if res.AffectedRows() != 3 || res.InsertID() != 3 {
		t.Errorf("CREATE after UPDATE: %d %d", res.AffectedRows(), res.InsertID())
	}
	res = mustExec(t, d, "INSERT OR IGNORE INTO t (v) VALUES ('ax') RETURNING *;")
	if res.Len() != 0 || res.AffectedRows() != 0 || res.InsertID() != 3 {
		t.Errorf("ignored INSERT OR IGNORE: %d %d %d", res.Len(), res.AffectedRows(), res.InsertID())
	}
	res = mustExec(t, d, "INSERT OR IGNORE INTO t (v) VALUES ('d') RETURNING *;")
	if res.Len() != 1 || res.AffectedRows() != 1 || res.InsertID() != 4 || res.Front().Int64("id") != 4 {
		t.Errorf("INSERT … RETURNING: %d %d %d", res.Len(), res.AffectedRows(), res.InsertID())
	}
}

func TestErrors(t *testing.T) {
	d := openTest(t)
	mustExec(t, d, "CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT NOT NULL UNIQUE);")
	mustExec(t, d, "INSERT INTO t (v) VALUES ('a');")
	cases := []struct {
		sql  string
		kind ErrorKind
		msg  string
	}{
		{"INSERT INTO t (v) VALUES ('a');", KindUniqueViolation, "UNIQUE constraint failed: t.v"},
		{"INSERT INTO t (id, v) VALUES (1, 'z');", KindUniqueViolation, "UNIQUE constraint failed: t.id"},
		{"INSERT INTO t (v) VALUES (NULL);", KindNotNullViolation, "NOT NULL constraint failed: t.v"},
		{"SELECT * FROM missing;", KindSqlError, "no such table: missing"},
		{"SELEC 1;", KindSqlError, `near "SELEC": syntax error`},
	}
	for _, c := range cases {
		_, err := d.Exec(context.Background(), c.sql)
		var e *Error
		if !errors.As(err, &e) || e.Kind != c.kind || e.Error() != c.msg || e.SQL != c.sql {
			t.Errorf("%s: %#v", c.sql, err)
		}
	}
}

func TestTransactionAutoRollback(t *testing.T) {
	d := openTest(t)
	ctx := context.Background()
	mustExec(t, d, "CREATE TABLE t (v TEXT UNIQUE);")
	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, tx, "INSERT INTO t VALUES ('a');")
	if _, err := tx.Exec(ctx, "INSERT INTO t VALUES ('a');"); err == nil {
		t.Fatal("duplicate accepted")
	}
	// drogon: the transaction is already rolled back, what follows fails.
	_, err = tx.Exec(ctx, "INSERT INTO t VALUES ('b');")
	var e *Error
	if !errors.As(err, &e) || e.Kind != KindTransactionRollback || e.Error() != "The transaction has been rolled back" {
		t.Errorf("query after error: %v", err)
	}
	if err := tx.Commit(); err == nil {
		t.Error("Commit after cancellation accepted")
	}
	tx.Release()
	if n := mustExec(t, d, "SELECT count(*) AS n FROM t;").Front().Int32("n"); n != 0 {
		t.Errorf("%d rows after rollback", n)
	}
}

func TestTransactionCommitRollbackRelease(t *testing.T) {
	d := openTest(t)
	ctx := context.Background()
	mustExec(t, d, "CREATE TABLE t (v INTEGER);")
	count := func() int32 { return mustExec(t, d, "SELECT count(*) AS n FROM t;").Front().Int32("n") }

	tx, _ := d.Begin(ctx)
	mustExec(t, tx, "INSERT INTO t VALUES (1);")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	tx, _ = d.Begin(ctx)
	mustExec(t, tx, "INSERT INTO t VALUES (2);")
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	tx.Release() // no effect after Rollback
	// Release commits an open transaction, like the C++ destructor.
	func() {
		tx, _ := d.Begin(ctx)
		defer tx.Release()
		mustExec(t, tx, "INSERT INTO t VALUES (3);")
	}()
	// Joined view: its Commit does not commit, its Rollback rolls everything back.
	tx, _ = d.Begin(ctx)
	inner, _ := tx.Begin(ctx)
	mustExec(t, inner, "INSERT INTO t VALUES (4);")
	if err := inner.Commit(); err != nil || tx.Done() {
		t.Fatalf("joined Commit: %v, done=%v", err, tx.Done())
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	tx, _ = d.Begin(ctx)
	inner, _ = tx.Begin(ctx)
	mustExec(t, inner, "INSERT INTO t VALUES (5);")
	_ = inner.Rollback()
	if !tx.Done() {
		t.Error("joined Rollback has no effect")
	}
	if n := count(); n != 3 {
		t.Errorf("%d rows, expected 3 (1, 3, 4)", n)
	}
}

func TestRunInTx(t *testing.T) {
	d := openTest(t)
	ctx := context.Background()
	mustExec(t, d, "CREATE TABLE t (v INTEGER);")
	if err := RunInTx(ctx, d, func(tx *Tx) error {
		_, err := tx.Exec(ctx, "INSERT INTO t VALUES (1);")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	if err := RunInTx(ctx, d, func(tx *Tx) error {
		mustExec(t, tx, "INSERT INTO t VALUES (2);")
		return boom
	}); err != boom {
		t.Fatalf("returned error: %v", err)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("panic lost")
			}
		}()
		_ = RunInTx(ctx, d, func(tx *Tx) error {
			mustExec(t, tx, "INSERT INTO t VALUES (3);")
			panic("boom")
		})
	}()
	rows := mustExec(t, d, "SELECT group_concat(v) AS v FROM t;").Front().String("v")
	if rows != "1" {
		t.Errorf("rows: %q, expected \"1\"", rows)
	}
}

// A transaction holds the connection: the other queries wait.
func TestTransactionHoldsConnection(t *testing.T) {
	d := openTest(t)
	ctx := context.Background()
	tx, _ := d.Begin(ctx)
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := d.Exec(short, "SELECT 1;"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("query during the transaction: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := d.Exec(ctx, "SELECT 1;")
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	tx.Release()
	if err := <-done; err != nil {
		t.Errorf("query after the transaction: %v", err)
	}
}

func TestBeginFailureGivesRolledBackTx(t *testing.T) {
	d := openTest(t)
	ctx := context.Background()
	// A transaction opened by hand makes "begin" fail.
	mustExec(t, d, "BEGIN;")
	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "SELECT 1;"); err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Errorf("query on a stillborn transaction: %v", err)
	}
	mustExec(t, d, "ROLLBACK;")
}
