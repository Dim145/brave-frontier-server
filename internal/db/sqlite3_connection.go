package db

// Port of drogon 1.9.12 orm_lib/src/sqlite3_impl/Sqlite3Connection.cc: a
// SQLite connection, the execution of a query (execSqlInQueue) and the reading
// of rows (stmtStep). We call SQLite's C API directly, transpiled to Go by
// modernc.org/sqlite/lib, to keep drogon's behaviour exactly: database/sql
// and the modernc driver number the $n differently, run multiple queries and
// convert some columns.

import (
	"encoding/binary"
	"math/bits"
	"strconv"

	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

func init() {
	// Like modernc.org/sqlite at its initialisation: on linux/arm64, replaces
	// the page size used for the mmap of the WAL's -shm (kernels with 64 KiB
	// pages). No effect on other platforms.
	sqlite3.PatchIssue199()
}

// ptrSize is the size of a C pointer.
const ptrSize = bits.UintSize / 8

// sqlite3Type is the format of a bound parameter (drogon's Sqlite3Type
// enumeration, SqlBinder.h).
type sqlite3Type int

const (
	sqlite3TypeChar sqlite3Type = iota
	sqlite3TypeShort
	sqlite3TypeInt
	sqlite3TypeInt64
	sqlite3TypeDouble
	sqlite3TypeText
	sqlite3TypeBlob
	sqlite3TypeNull
)

// param is a parameter after the conversion of SqlBinder::operator<<.
type param struct {
	format sqlite3Type
	i      int64   // Char, Short, Int, Int64: value already reinterpreted
	f      float64 // Double
	b      string  // Text, Blob
}

// sqlite3Connection is a SQLite connection (drogon's Sqlite3Connection).
// It is not safe for concurrent use: DB protects it with a lock.
type sqlite3Connection struct {
	tls *libc.TLS
	db  uintptr // sqlite3*
	// stmtsMap_: queries with parameters are prepared once then kept, indexed
	// by their text; the others are prepared at each execution. Drogon keeps
	// them all; here the cache is bounded (lru.go).
	stmts *lruCache[uintptr]
}

// Bounds of the prepared-statement cache (review 127, 4-01): the texts of the code all fit
// in it; a query with a list of ids received from the client (UnitSell…) is prepared, run,
// then freed beyond kMaxCachedStatementSQL bytes, and shorter lists only evict the least
// used entries. A freed query is simply prepared again the next time it comes.
const (
	kMaxCachedStatements    = 1024
	kMaxCachedStatementSQL  = 4096    // bytes of text of one kept query
	kMaxCachedStatementText = 1 << 20 // bytes of text of all the kept queries
)

// openSqlite3Connection opens the database like Sqlite3Connection::init:
// sqlite3_open (read-write, create), then extended error codes.
// Drogon sets no PRAGMA: main.cpp does it (see Open).
func openSqlite3Connection(filename string) (*sqlite3Connection, error) {
	tls := libc.NewTLS()
	zName, err := libc.CString(filename)
	if err != nil {
		tls.Close()
		return nil, err
	}
	defer libc.Xfree(tls, zName)

	ppDb := tls.Alloc(ptrSize)
	rc := sqlite3.Xsqlite3_open_v2(tls, zName, ppDb,
		sqlite3.SQLITE_OPEN_READWRITE|sqlite3.SQLITE_OPEN_CREATE, 0)
	db := readPtr(ppDb)
	tls.Free(ptrSize)
	if rc != sqlite3.SQLITE_OK {
		msg := libc.GoString(sqlite3.Xsqlite3_errstr(tls, rc))
		if db != 0 {
			msg = libc.GoString(sqlite3.Xsqlite3_errmsg(tls, db))
			sqlite3.Xsqlite3_close_v2(tls, db)
		}
		tls.Close()
		return nil, &Error{Kind: KindBrokenConnection, Msg: msg, Code: int(rc & 0xff), ExtendedCode: int(rc)}
	}
	sqlite3.Xsqlite3_extended_result_codes(tls, db, 1)
	c := &sqlite3Connection{tls: tls, db: db}
	c.stmts = newLRU(kMaxCachedStatements, kMaxCachedStatementText, func(stmt uintptr) {
		sqlite3.Xsqlite3_finalize(c.tls, stmt)
	})
	return c, nil
}

// close frees the kept statements and closes the database.
func (c *sqlite3Connection) close() error {
	c.stmts.clear()
	rc := sqlite3.Xsqlite3_close_v2(c.tls, c.db)
	var err error
	if rc != sqlite3.SQLITE_OK {
		err = &Error{Kind: KindSqlError, Msg: libc.GoString(sqlite3.Xsqlite3_errstr(c.tls, rc)), Code: int(rc & 0xff), ExtendedCode: int(rc)}
	}
	c.tls.Close()
	c.db = 0
	return err
}

// autocommit is sqlite3_get_autocommit (true outside a transaction).
func (c *sqlite3Connection) autocommit() bool {
	return sqlite3.Xsqlite3_get_autocommit(c.tls, c.db) != 0
}

// execSql is a port of Sqlite3Connection::execSqlInQueue.
func (c *sqlite3Connection) execSql(sql string, params []param) (*resultImpl, error) {
	tls := c.tls
	var stmt uintptr
	newStmt := false
	paraNum := len(params)
	if paraNum > 0 {
		stmt, _ = c.stmts.get(sql)
	}
	if stmt == 0 {
		newStmt = true
		var err error
		if stmt, err = c.prepare(sql); err != nil {
			return nil, err
		}
	}
	// The new statement is freed at the end, unless it joins the cache.
	keep := false
	defer func() {
		if newStmt && !keep {
			sqlite3.Xsqlite3_finalize(tls, stmt)
		}
	}()

	for i, p := range params {
		idx := int32(i + 1)
		var rc int32
		switch p.format {
		case sqlite3TypeChar, sqlite3TypeShort, sqlite3TypeInt:
			rc = sqlite3.Xsqlite3_bind_int(tls, stmt, idx, int32(p.i))
		case sqlite3TypeInt64:
			rc = sqlite3.Xsqlite3_bind_int64(tls, stmt, idx, p.i)
		case sqlite3TypeDouble:
			rc = sqlite3.Xsqlite3_bind_double(tls, stmt, idx, p.f)
		case sqlite3TypeText:
			// As in C++: length -1, the string stops at the first NUL byte.
			rc = c.bindBytes(stmt, idx, p.b, -1, false)
		case sqlite3TypeBlob:
			rc = c.bindBytes(stmt, idx, p.b, int32(len(p.b)), true)
		case sqlite3TypeNull:
			rc = sqlite3.Xsqlite3_bind_null(tls, stmt, idx)
		}
		if rc != sqlite3.SQLITE_OK {
			eret := sqlite3.Xsqlite3_extended_errcode(tls, c.db)
			err := c.onError(sql, eret)
			sqlite3.Xsqlite3_reset(tls, stmt)
			return nil, err
		}
	}

	columnNum := int(sqlite3.Xsqlite3_column_count(tls, stmt))
	res := &resultImpl{columnIndex: make(map[string]int, columnNum)}
	for i := 0; i < columnNum; i++ {
		// Column names in lower case; for equal names, the first one wins
		// (columnNamesMap_.insert does not replace).
		name := asciiLower(libc.GoString(sqlite3.Xsqlite3_column_name(tls, stmt, int32(i))))
		res.columnNames = append(res.columnNames, name)
		if _, ok := res.columnIndex[name]; !ok {
			res.columnIndex[name] = i
		}
	}

	var r, er int32
	if sqlite3.Xsqlite3_stmt_readonly(tls, stmt) != 0 {
		r = c.stmtStep(stmt, res, columnNum)
		if r != sqlite3.SQLITE_DONE {
			er = sqlite3.Xsqlite3_extended_errcode(tls, c.db)
		}
		sqlite3.Xsqlite3_reset(tls, stmt)
	} else {
		r = c.stmtStep(stmt, res, columnNum)
		if r == sqlite3.SQLITE_DONE {
			// As in C++: read on the connection, so inherited from the last
			// write when the query does not write (DDL, ignored INSERT).
			res.affectedRows = int64(sqlite3.Xsqlite3_changes(tls, c.db))
			res.insertID = sqlite3.Xsqlite3_last_insert_rowid(tls, c.db)
		} else {
			er = sqlite3.Xsqlite3_extended_errcode(tls, c.db)
		}
		sqlite3.Xsqlite3_reset(tls, stmt)
	}
	if r != sqlite3.SQLITE_DONE {
		err := c.onError(sql, er)
		sqlite3.Xsqlite3_reset(tls, stmt)
		return nil, err
	}
	if paraNum > 0 && newStmt && len(sql) <= kMaxCachedStatementSQL {
		keep = c.stmts.put(sql, stmt)
	}
	return res, nil
}

// prepare runs sqlite3_prepare_v2 and drogon's check of the end of the query.
func (c *sqlite3Connection) prepare(sql string) (uintptr, error) {
	tls := c.tls
	zSql, err := libc.CString(sql)
	if err != nil {
		return 0, err
	}
	defer libc.Xfree(tls, zSql)

	pp := tls.Alloc(2 * ptrSize) // sqlite3_stmt **ppStmt, const char **pzTail
	ret := sqlite3.Xsqlite3_prepare_v2(tls, c.db, zSql, -1, pp, pp+ptrSize)
	stmt := readPtr(pp)
	tail := readPtr(pp + ptrSize)
	tls.Free(2 * ptrSize)

	if ret != sqlite3.SQLITE_OK || stmt == 0 {
		// Empty query (or made of comments): SQLITE_OK without a statement,
		// error "not an error" in drogon.
		if stmt != 0 {
			sqlite3.Xsqlite3_finalize(tls, stmt)
		}
		return 0, c.onError(sql, sqlite3.Xsqlite3_extended_errcode(tls, c.db))
	}
	// Everything after the first query must be whitespace: a
	// comment or a NUL byte is enough to reject the query.
	if rest := sql[int(tail-zSql):]; !allCSpace(rest) {
		sqlite3.Xsqlite3_finalize(tls, stmt)
		return 0, &Error{Kind: KindSqlError, Msg: "Multiple semicolon separated statements are unsupported", SQL: sql}
	}
	return stmt, nil
}

// bindBytes binds a text or a blob; SQLite keeps a copy of it.
func (c *sqlite3Connection) bindBytes(stmt uintptr, idx int32, b string, n int32, blob bool) int32 {
	tls := c.tls
	if blob && len(b) == 0 {
		// As in C++: an empty std::vector<char> has data() == nullptr, which
		// sqlite3_bind_blob binds as NULL.
		return sqlite3.Xsqlite3_bind_blob(tls, stmt, idx, 0, 0, sqlite3.SQLITE_TRANSIENT)
	}
	z, err := libc.CString(b)
	if err != nil {
		return sqlite3.SQLITE_NOMEM
	}
	defer libc.Xfree(tls, z)
	if blob {
		return sqlite3.Xsqlite3_bind_blob(tls, stmt, idx, z, n, sqlite3.SQLITE_TRANSIENT)
	}
	return sqlite3.Xsqlite3_bind_text(tls, stmt, idx, z, n, sqlite3.SQLITE_TRANSIENT)
}

// stmtStep is a port of Sqlite3Connection::stmtStep. Each value is kept
// as text, as in Sqlite3ResultImpl.
func (c *sqlite3Connection) stmtStep(stmt uintptr, res *resultImpl, columnNum int) int32 {
	tls := c.tls
	var r int32
	for {
		r = sqlite3.Xsqlite3_step(tls, stmt)
		if r != sqlite3.SQLITE_ROW {
			return r
		}
		row := make([]value, columnNum)
		for i := 0; i < columnNum; i++ {
			col := int32(i)
			switch sqlite3.Xsqlite3_column_type(tls, stmt, col) {
			case sqlite3.SQLITE_INTEGER:
				row[i].s = strconv.FormatInt(sqlite3.Xsqlite3_column_int64(tls, stmt, col), 10)
			case sqlite3.SQLITE_FLOAT:
				row[i].s = cToStringDouble(sqlite3.Xsqlite3_column_double(tls, stmt, col))
			case sqlite3.SQLITE_TEXT:
				p := sqlite3.Xsqlite3_column_text(tls, stmt, col)
				n := int(sqlite3.Xsqlite3_column_bytes(tls, stmt, col))
				row[i].s = goString(p, n)
			case sqlite3.SQLITE_BLOB:
				p := sqlite3.Xsqlite3_column_blob(tls, stmt, col)
				n := int(sqlite3.Xsqlite3_column_bytes(tls, stmt, col))
				row[i].s = goString(p, n)
			case sqlite3.SQLITE_NULL:
				row[i].null = true
			}
		}
		res.rows = append(res.rows, row)
	}
}

// onError is a port of Sqlite3Connection::onError, which picks the exception
// from the extended code then the base code.
func (c *sqlite3Connection) onError(sql string, extendedErrcode int32) *Error {
	errcode := extendedErrcode & 0xff
	kind := KindSqlError
	switch extendedErrcode {
	case sqlite3.SQLITE_CONSTRAINT_NOTNULL:
		kind = KindNotNullViolation
	case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
		kind = KindForeignKeyViolation
	case sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY, sqlite3.SQLITE_CONSTRAINT_UNIQUE:
		kind = KindUniqueViolation
	case sqlite3.SQLITE_CONSTRAINT_CHECK:
		kind = KindCheckViolation
	default:
		switch errcode {
		case sqlite3.SQLITE_MISMATCH:
			kind = KindDataException
		case sqlite3.SQLITE_CONSTRAINT:
			kind = KindIntegrityConstraintViolation
		case sqlite3.SQLITE_PERM, sqlite3.SQLITE_AUTH:
			kind = KindInsufficientPrivilege
		case sqlite3.SQLITE_NOMEM:
			kind = KindOutOfMemory
		case sqlite3.SQLITE_FULL:
			kind = KindDiskFull
		}
	}
	return &Error{
		Kind:         kind,
		Msg:          libc.GoString(sqlite3.Xsqlite3_errmsg(c.tls, c.db)),
		SQL:          sql,
		Code:         int(errcode),
		ExtendedCode: int(extendedErrcode),
	}
}

// readPtr reads a C pointer written by SQLite at address p.
func readPtr(p uintptr) uintptr {
	b := libc.GoBytes(p, ptrSize)
	if ptrSize == 8 {
		return uintptr(binary.NativeEndian.Uint64(b))
	}
	return uintptr(binary.NativeEndian.Uint32(b))
}

// goString copies n bytes of C memory (p may be null if n is 0).
func goString(p uintptr, n int) string {
	if p == 0 || n <= 0 {
		return ""
	}
	return string(libc.GoBytes(p, n))
}

// cIsSpace is isspace() of the "C" locale.
func cIsSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r'
}

func allCSpace(s string) bool {
	for i := 0; i < len(s); i++ {
		if !cIsSpace(s[i]) {
			return false
		}
	}
	return true
}

// asciiLower is tolower() byte by byte, like drogon ("C" locale).
func asciiLower(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if b[j] >= 'A' && b[j] <= 'Z' {
					b[j] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}
