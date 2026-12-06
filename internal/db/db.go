package db

// The client: drogon::orm::DbClient on SQLite, with a single connection
// (config.json: "connection_numbr" is misspelled, so drogon keeps
// its default value, 1), and the settings of standalone_frontend/main.cpp.

import (
	"context"
	"log/slog"
)

// Database is a client or a transaction, like drogon::orm::DbClientPtr
// (db::Database in Types.h), which the C++ passes interchangeably.
type Database interface {
	// Exec executes a query: execSqlCoro / execSqlSync. The arguments are
	// bound in the order of appearance of the distinct $n of the query.
	Exec(ctx context.Context, query string, args ...any) (Result, error)
	// Begin opens a transaction: newTransactionCoro. On a transaction, it
	// returns the same transaction (drogon joins it).
	Begin(ctx context.Context) (*Tx, error)
}

// DB is the SQLite client (Open), or PostgreSQL (OpenPostgres, same SQL translated). A
// single connection, shared and serialized: a query waits for the end of the
// previous one, and an open transaction holds the connection until Commit,
// Rollback or Release.
//
// Identical to the C++: a query sent on DB (and not on the transaction) while
// the same goroutine holds a transaction waits forever, like the
// C++ coroutine whose query stays queued. The ctx bounds the wait.
type DB struct {
	conn connection
	lock chan struct{} // token of the connection
	log  *slog.Logger
	// onExec, if set (tests), sees each executed query.
	onExec func(query string)
	// onClose, if set (tests on PostgreSQL), follows the close.
	onClose func()
}

// connection is the engine behind DB, a single connection that is not concurrency-safe
// (DB protects it). sqlite3Connection is the C++ engine; pgConnection
// (postgres_conn.go) translates the same SQL for PostgreSQL.
type connection interface {
	// execSql executes a query and returns its rows as text, like drogon.
	execSql(sql string, params []param) (*resultImpl, error)
	// autocommit: true outside a transaction.
	autocommit() bool
	close() error
}

// Option is a setting of Open and OpenPostgres.
type Option func(*DB)

// WithLogger chooses the logger (slog.Default() otherwise).
func WithLogger(l *slog.Logger) Option {
	return func(d *DB) { d.log = l }
}

// Open opens (or creates) the database like the C++ server at startup: drogon
// opens it with sqlite3_open, without PRAGMA, then main.cpp
// (registerBeginningAdvice) sets busy_timeout, journal_mode and cache_size.
// Foreign keys stay disabled (SQLite default).
// Call Migrate afterwards.
func Open(path string, opts ...Option) (*DB, error) {
	if openHook != nil {
		if d, ok, err := openHook(path, opts); ok {
			return d, err
		}
	}
	conn, err := openSqlite3Connection(path)
	if err != nil {
		return nil, err
	}
	d := &DB{conn: conn, lock: make(chan struct{}, 1), log: slog.Default()}
	for _, o := range opts {
		o(d)
	}
	ctx := context.Background()

	// Wait for the locks of other processes rather than failing at once.
	busy, err := d.Exec(ctx, "PRAGMA busy_timeout = 10000;")
	if err != nil {
		d.Close()
		return nil, err
	}
	shown := "?"
	if !busy.Empty() {
		shown = busy.At(0).At(0).String()
	}
	d.log.Info("SQLite busy_timeout: " + shown + " ms")

	// WAL: external readers no longer block writes. The mode is
	// kept in the file; if it does not take, the next startup tries again.
	wal, err := d.Exec(ctx, "PRAGMA journal_mode = WAL;")
	if err != nil {
		d.Close()
		return nil, err
	}
	mode := "?"
	if !wal.Empty() {
		mode = wal.At(0).At(0).String()
	}
	if mode == "wal" {
		d.log.Info("SQLite journal_mode: wal")
	} else {
		d.log.Warn("SQLite journal_mode is still " + mode + "; WAL is retried at the next start")
	}

	// Page cache of 128 MiB for the single connection.
	if _, err := d.Exec(ctx, "PRAGMA cache_size = -131072;"); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// openHook, set only by the tests built with -tags bfpgtest
// (postgres_testhook.go), sends Open to PostgreSQL.
var openHook func(path string, opts []Option) (*DB, bool, error)

// Close closes the database, after the current query or transaction.
func (d *DB) Close() error {
	d.lock <- struct{}{}
	defer d.release()
	if d.conn == nil {
		return nil
	}
	err := d.conn.close()
	d.conn = nil
	if d.onClose != nil {
		d.onClose()
	}
	return err
}

// Exec executes a query outside a transaction (execSqlCoro, execSqlSync).
func (d *DB) Exec(ctx context.Context, query string, args ...any) (Result, error) {
	params, err := bindValues(args)
	if err != nil {
		return Result{}, err
	}
	if err := d.acquire(ctx); err != nil {
		return Result{}, err
	}
	defer d.release()
	return d.execLocked(query, params)
}

// Begin opens a transaction (newTransactionCoro): it takes the
// connection, executes "begin" (deferred, like drogon) and holds it until
// Commit, Rollback or Release.
//
// Identical to the C++: if "begin" fails, drogon still returns the transaction, already
// rolled back: each of its queries then fails (TransactionRollback).
func (d *DB) Begin(ctx context.Context) (*Tx, error) {
	if err := d.acquire(ctx); err != nil {
		return nil, err
	}
	tx := &Tx{st: &txState{db: d}}
	if _, err := d.execLocked("begin", nil); err != nil {
		d.log.Error("Error occurred in transaction begin")
		tx.st.state = txRolledBack
		d.release()
	}
	return tx, nil
}

// execLocked executes a query, the connection being already taken.
func (d *DB) execLocked(query string, params []param) (Result, error) {
	if d.onExec != nil {
		d.onExec(query)
	}
	if d.conn == nil {
		return Result{}, &Error{Kind: KindBrokenConnection, Msg: ErrClosed.Error(), SQL: query}
	}
	res, err := d.conn.execSql(query, params)
	if err != nil {
		return Result{}, err
	}
	return Result{impl: res}, nil
}

// acquire takes the connection, waiting at most until the end of the ctx.
func (d *DB) acquire(ctx context.Context) error {
	select {
	case d.lock <- struct{}{}:
		return nil
	default:
	}
	select {
	case d.lock <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *DB) release() { <-d.lock }

// logger returns the logger of a database or of a transaction.
func logger(d Database) *slog.Logger {
	switch x := d.(type) {
	case *DB:
		if x != nil {
			return x.log
		}
	case *Tx:
		if x != nil {
			return x.st.db.log
		}
	}
	return slog.Default()
}
