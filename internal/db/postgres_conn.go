package db

// The PostgreSQL engine behind DB: a pgx connection (pgconn, pure Go), the simple
// protocol, and the translation of the C++ SQL (postgres_translate.go). A single
// connection, serialized by DB like the SQLite one: the C++ and its transactions
// assume this serialization (reads then writes without row locks).
//
// Returned values follow the drogon/SQLite text: integers in decimal, floats
// like std::to_string(double), booleans 1/0, raw BLOB, NULL. AffectedRows and
// InsertID follow sqlite3_changes() and sqlite3_last_insert_rowid(): tracked on the
// connection, inherited from the last write after a schema request.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// OIDs of the PostgreSQL types read.
const (
	oidBool    = 16
	oidBytea   = 17
	oidInt8    = 20
	oidInt2    = 21
	oidInt4    = 23
	oidFloat4  = 700
	oidFloat8  = 701
	oidNumeric = 1700
)

type pgConnection struct {
	cfg  *pgconn.Config
	conn *pgconn.PgConn
	tr   *translator
	log  *slog.Logger
	// sqlite3_changes() and sqlite3_last_insert_rowid() of the connection.
	lastChanges  int64
	lastInsertID int64
	inTx         bool
	// onSQL, if set (tests), sees the PostgreSQL SQL executed.
	onSQL func(sqlite, pg string)
}

// pgResult is the result of a PostgreSQL request.
type pgResult struct {
	fields []pgconn.FieldDescription
	rows   [][][]byte
	tag    pgconn.CommandTag
}

func (c *pgConnection) autocommit() bool {
	if c.conn == nil || c.conn.IsClosed() {
		return true
	}
	return c.conn.TxStatus() == 'I'
}

func (c *pgConnection) close() error {
	var err error
	if c.conn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err = c.conn.Close(ctx)
		c.conn = nil
	}
	if c.tr != nil && c.tr.ref != nil {
		c.tr.ref.close()
	}
	return err
}

// closed reports whether the connection is closed or lost (PostgreSQL restarted,
// session killed, network down), which pgconn knows after a failed read or write.
func (c *pgConnection) closed() bool { return c.conn == nil || c.conn.IsClosed() }

// syncTx tracks the transaction state after a request, successful or not. Open
// connection: the one the server announces (ReadyForQuery), which also follows a
// rejected COMMIT. Lost connection: PostgreSQL rolled back the transaction with it; a
// COMMIT or a ROLLBACK also ends it here, any other request leaves it open until
// the transaction's ROLLBACK (endLostTx).
func (c *pgConnection) syncTx(tpl *pgTemplate) {
	if !c.closed() {
		c.inTx = c.conn.TxStatus() != 'I'
		return
	}
	if tpl.kind == kTx && tpl.txOp != "BEGIN" {
		c.inTx = false
	}
}

// endLostTx handles a request of the transaction whose connection is lost. PostgreSQL
// already rolled it back: its ROLLBACK succeeds, its COMMIT fails, and either one ends
// it; the next request reopens the connection (ensure). Any other request fails
// without running anything: on a new connection, it would run outside the
// transaction. The Tx then rolls back the transaction (ROLLBACK), as after any error.
func (c *pgConnection) endLostTx(tpl *pgTemplate, sql string) (*resultImpl, error) {
	if tpl.kind == kTx {
		switch tpl.txOp {
		case "ROLLBACK":
			c.inTx = false
			return &resultImpl{columnIndex: map[string]int{}}, nil
		case "COMMIT":
			c.inTx = false
			return nil, &Error{Kind: KindBrokenConnection, Msg: "PostgreSQL: connection lost during the transaction, rolled back", SQL: sql}
		}
	}
	return nil, &Error{Kind: KindBrokenConnection, Msg: "PostgreSQL: connection lost during a transaction", SQL: sql}
}

// ensure reopens the lost connection (PostgreSQL restart), outside a transaction.
func (c *pgConnection) ensure() error {
	if c.conn != nil && !c.conn.IsClosed() {
		return nil
	}
	if c.inTx {
		return &Error{Kind: KindBrokenConnection, Msg: "PostgreSQL: connection lost during a transaction"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgconn.ConnectConfig(ctx, c.cfg)
	if err != nil {
		return &Error{Kind: KindBrokenConnection, Msg: "PostgreSQL: " + err.Error()}
	}
	if c.log != nil {
		c.log.Warn("PostgreSQL: connection restored")
	}
	c.conn = conn
	return nil
}

// run executes PostgreSQL SQL (simple protocol) and reads all its results.
func (c *pgConnection) run(sql string) ([]pgResult, error) {
	mrr := c.conn.Exec(context.Background(), sql)
	var out []pgResult
	for mrr.NextResult() {
		rr := mrr.ResultReader()
		res := pgResult{fields: append([]pgconn.FieldDescription(nil), rr.FieldDescriptions()...)}
		for rr.NextRow() {
			vals := rr.Values()
			row := make([][]byte, len(vals))
			for i, v := range vals {
				if v != nil {
					row[i] = append(make([]byte, 0, len(v)), v...)
				}
			}
			res.rows = append(res.rows, row)
		}
		tag, err := rr.Close()
		if err != nil {
			_ = mrr.Close()
			return nil, err
		}
		res.tag = tag
		out = append(out, res)
	}
	if err := mrr.Close(); err != nil {
		return nil, err
	}
	return out, nil
}

// execSql executes a C++ request (SQLite text) on PostgreSQL.
func (c *pgConnection) execSql(sql string, params []param) (*resultImpl, error) {
	tpl, err := c.tr.translate(sql)
	if err != nil {
		return nil, &Error{Kind: KindSqlError, Msg: "PostgreSQL: cannot translate: " + err.Error(), SQL: sql}
	}
	if len(params) > tpl.nParams {
		// Identical to SQLite: one argument too many, SQLITE_RANGE at binding.
		return nil, &Error{Kind: KindSqlError, Msg: "column index out of range", SQL: sql, Code: 25, ExtendedCode: 25}
	}
	if c.inTx && c.closed() {
		return c.endLostTx(tpl, sql)
	}
	if err := c.ensure(); err != nil {
		e := err.(*Error)
		e.SQL = sql
		return nil, e
	}
	pg := tpl.render(params)
	if c.onSQL != nil {
		c.onSQL(sql, pg)
	}
	results, err := c.run(pg)
	c.syncTx(tpl)
	if err != nil {
		if tpl.kind == kTx && tpl.txOp == "ROLLBACK" && c.closed() {
			// Connection dropped during the ROLLBACK: the transaction is rolled back with it.
			return &resultImpl{columnIndex: map[string]int{}}, nil
		}
		return nil, c.mapError(sql, pg, err)
	}
	if len(results) == 0 {
		return nil, &Error{Kind: KindSqlError, Msg: "PostgreSQL: no result", SQL: sql}
	}
	r := results[len(results)-1]
	res, err := c.convert(tpl, r)
	if err != nil {
		return nil, &Error{Kind: KindDataException, Msg: err.Error(), SQL: sql}
	}
	switch tpl.kind {
	case kTx:
		switch tpl.txOp {
		case "BEGIN":
			c.inTx = true
		default:
			c.inTx = false
			if tpl.txOp == "COMMIT" && r.tag.String() == "ROLLBACK" {
				return nil, &Error{Kind: KindTransactionRollback, Msg: "PostgreSQL: transaction rolled back at commit", SQL: sql}
			}
		}
	case kDDL:
		if tpl.replay && c.tr.ref != nil {
			c.tr.ref.replay(sql)
		}
		c.tr.reset()
	}
	return res, nil
}

// convert turns the PostgreSQL result into the drogon/SQLite format.
func (c *pgConnection) convert(tpl *pgTemplate, r pgResult) (*resultImpl, error) {
	res := &resultImpl{columnIndex: map[string]int{}}
	if tpl.rows {
		ncol := len(r.fields) - tpl.hidden
		if ncol < 0 {
			ncol = 0
		}
		for i := 0; i < ncol; i++ {
			name := string(r.fields[i].Name)
			if len(tpl.names) == ncol {
				name = tpl.names[i]
			}
			name = asciiLower(name)
			res.columnNames = append(res.columnNames, name)
			if _, ok := res.columnIndex[name]; !ok {
				res.columnIndex[name] = i
			}
		}
		for _, raw := range r.rows {
			row := make([]value, ncol)
			for i := 0; i < ncol; i++ {
				v, err := pgValue(raw[i], r.fields[i].DataTypeOID)
				if err != nil {
					return nil, err
				}
				row[i] = v
			}
			res.rows = append(res.rows, row)
		}
	}
	switch tpl.kind {
	case kSelect, kTx:
		// sqlite3_stmt_readonly: drogon tracks nothing.
	case kInsert:
		if tpl.rowidHidden && len(r.fields) >= tpl.hidden {
			base := len(r.fields) - tpl.hidden
			for _, raw := range r.rows {
				if tpl.xmaxHidden && string(raw[base+1]) != "1" {
					continue // upsert: row updated, not inserted
				}
				if raw[base] != nil {
					if id, err := strconv.ParseInt(string(raw[base]), 10, 64); err == nil {
						c.lastInsertID = id
					}
				}
			}
		}
		c.lastChanges = r.tag.RowsAffected()
		res.affectedRows, res.insertID = c.lastChanges, c.lastInsertID
	case kUpdate, kDelete:
		c.lastChanges = r.tag.RowsAffected()
		res.affectedRows, res.insertID = c.lastChanges, c.lastInsertID
	default:
		// Schema: the values of the last write, like sqlite3_changes().
		res.affectedRows, res.insertID = c.lastChanges, c.lastInsertID
	}
	return res, nil
}

// pgValue turns a PostgreSQL value (text format) into the form drogon keeps a SQLite value in.
func pgValue(raw []byte, oid uint32) (value, error) {
	if raw == nil {
		return value{null: true}, nil
	}
	s := string(raw)
	switch oid {
	case oidBool:
		if s == "t" {
			return value{s: "1"}, nil
		}
		return value{s: "0"}, nil
	case oidFloat4, oidFloat8:
		f, err := parsePgFloat(s)
		if err != nil {
			return value{}, err
		}
		return value{s: cToStringDouble(f)}, nil
	case oidNumeric:
		if strings.ContainsAny(s, ".eEN") {
			f, err := parsePgFloat(s)
			if err != nil {
				return value{}, err
			}
			return value{s: cToStringDouble(f)}, nil
		}
		return value{s: s}, nil
	case oidBytea:
		if strings.HasPrefix(s, `\x`) {
			b, err := hex.DecodeString(s[2:])
			if err != nil {
				return value{}, fmt.Errorf("PostgreSQL: unreadable bytea: %w", err)
			}
			return value{s: string(b)}, nil
		}
		return value{s: s}, nil
	}
	return value{s: s}, nil
}

func parsePgFloat(s string) (float64, error) {
	switch s {
	case "Infinity":
		s = "+Inf"
	case "-Infinity":
		s = "-Inf"
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("PostgreSQL: unreadable real %q", s)
	}
	return f, nil
}

// mapError turns a PostgreSQL error into the drogon exception of the same family.
func (c *pgConnection) mapError(sql, pg string, err error) *Error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		kind := KindSqlError
		switch {
		case pe.Code == "23505":
			kind = KindUniqueViolation
		case pe.Code == "23502":
			kind = KindNotNullViolation
		case pe.Code == "23503":
			kind = KindForeignKeyViolation
		case pe.Code == "23514":
			kind = KindCheckViolation
		case strings.HasPrefix(pe.Code, "23"):
			kind = KindIntegrityConstraintViolation
		case strings.HasPrefix(pe.Code, "22"):
			kind = KindDataException
		case pe.Code == "42501":
			kind = KindInsufficientPrivilege
		case pe.Code == "53200":
			kind = KindOutOfMemory
		case pe.Code == "53100":
			kind = KindDiskFull
		case strings.HasPrefix(pe.Code, "08"):
			kind = KindBrokenConnection
		}
		if c.closed() {
			// Fatal error that closes the session: 57P01 (pg_terminate_backend), server
			// shutdown…
			kind = KindBrokenConnection
		}
		if c.log != nil {
			c.log.Debug("PostgreSQL: query rejected", "sqlite", sql, "postgres", pg, "error", pe.Message)
		}
		return &Error{Kind: kind, Msg: pe.Message, SQL: sql, SQLState: pe.Code}
	}
	if c.conn == nil || c.conn.IsClosed() {
		return &Error{Kind: KindBrokenConnection, Msg: "PostgreSQL: " + err.Error(), SQL: sql}
	}
	return &Error{Kind: KindSqlError, Msg: "PostgreSQL: " + err.Error(), SQL: sql}
}
