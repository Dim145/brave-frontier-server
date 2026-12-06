package gme

// Port of gme/common/Transactions.hpp: every transaction of the server starts with an
// empty write that takes SQLite's write lock (BEGIN IMMEDIATE).

import (
	"context"

	"bfserver/internal/db"
)

// KTakeWriteLock is kTakeWriteLock, the first query of every game transaction: an UPDATE
// that touches no row.
const KTakeWriteLock = "UPDATE migration_status SET hash = hash WHERE 0;"

// NewTransaction is gme::newTransaction(database). A transaction passed as database is
// joined (drogon joins it): the lock query then has no effect there.
//
//	tx, err := gme.NewTransaction(ctx, gme.TheDb())
//	if err != nil { return … }
//	defer tx.Release() // destruction of the shared_ptr: commit if still open
//
// Identical to the C++: if the lock query fails, the transaction is already rolled back
// (drogon rolls back on any error) and the exception propagates; here the error is returned.
func NewTransaction(ctx context.Context, database db.Database) (*db.Tx, error) {
	tx, err := database.Begin(ctx)
	if err != nil {
		return nil, err
	}
	// database->type() == ClientType::Sqlite3: always true here.
	if _, err := tx.Exec(ctx, KTakeWriteLock); err != nil {
		return nil, err
	}
	return tx, nil
}

// NewTransactionSync is gme::newTransactionSync, the same thing for blocking code
// (startup, console). The C++ commit callback does not exist here: the caller commits
// with tx.Commit() and reads its error.
func NewTransactionSync(ctx context.Context, database db.Database) (*db.Tx, error) {
	return NewTransaction(ctx, database)
}

// CommitTransaction is co_await gme::CommitTransaction(std::move(transaction)); it commits
// and returns the result of the commit.
//
// Identical to the C++: on a transaction already rolled back, the C++ await never resumes;
// here the result is false.
func CommitTransaction(tx *db.Tx) bool { return tx.Commit() == nil }
