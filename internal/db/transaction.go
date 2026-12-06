package db

// Transactions: port of drogon 1.9.12 orm_lib/src/TransactionImpl.cc.
//
//   - Begin runs "begin" (deferred transaction). gme::newTransaction
//     (Transactions.hpp) adds its kTakeWriteLock query: that is up to the
//     port of gme, as in C++.
//   - A query that fails rolls back the transaction at once ("rollback"),
//     then the error is returned; any later query fails with
//     TransactionRollback "The transaction has been rolled back".
//   - Rollback runs "rollback". Commit runs "commit" and returns its
//     error (gme::CommitTransaction).
//   - Release reproduces the destruction of the shared_ptr: "commit" if the
//     transaction is still open, nothing otherwise. As in C++: drogon also
//     commits a transaction that an exception goes through without rollback().
//   - Begin on a transaction returns a joined view: its Commit and Release
//     do nothing (the original caller commits), its Rollback rolls back everything.

import (
	"context"
	"sync"
)

type txStatus int

const (
	txActive txStatus = iota
	txCommitted
	txRolledBack
)

// txState is the shared state of a transaction and of its joined views.
type txState struct {
	mu    sync.Mutex
	db    *DB
	state txStatus
}

// Tx is a transaction (drogon::orm::Transaction). It holds the single
// connection of DB until Commit, Rollback or Release: it must always be
// ended, for example with "defer tx.Release()" like the C++ destructor.
type Tx struct {
	st     *txState
	joined bool
}

// Exec runs a query in the transaction. On error, the transaction is
// rolled back before the error is returned.
func (t *Tx) Exec(ctx context.Context, query string, args ...any) (Result, error) {
	params, err := bindValues(args)
	if err != nil {
		return Result{}, err
	}
	st := t.st
	st.mu.Lock()
	defer st.mu.Unlock()
	switch st.state {
	case txRolledBack:
		return Result{}, errTransactionRolledBack()
	case txCommitted:
		return Result{}, ErrTxDone
	}
	res, err := st.db.execLocked(query, params)
	if err != nil {
		st.rollbackLocked()
		return Result{}, err
	}
	return res, nil
}

// Begin joins the transaction: TransactionImpl::newTransaction returns
// shared_from_this().
func (t *Tx) Begin(context.Context) (*Tx, error) {
	return &Tx{st: t.st, joined: true}, nil
}

// Rollback rolls back the transaction (rollback()). No effect if it is
// already ended. An error of the "rollback" is logged and returned; the
// transaction is ended in all cases.
func (t *Tx) Rollback() error {
	st := t.st
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.state != txActive {
		return nil
	}
	return st.rollbackLocked()
}

// Commit commits the transaction and returns the error of the "commit", as
// gme::CommitTransaction returns its boolean. On a transaction already rolled
// back, returns TransactionRollback (in C++, the wait never resumes).
// On a joined view, does nothing: the original caller will commit.
func (t *Tx) Commit() error {
	st := t.st
	st.mu.Lock()
	defer st.mu.Unlock()
	switch st.state {
	case txRolledBack:
		return errTransactionRolledBack()
	case txCommitted:
		return ErrTxDone
	}
	if t.joined {
		return nil
	}
	return st.commitLocked()
}

// Release is the destruction of the last reference in C++. Commits the
// transaction if it is still open (the failure is logged, like
// "Transaction submission failed:"), does nothing otherwise nor on a joined
// view.
func (t *Tx) Release() {
	if t.joined {
		return
	}
	st := t.st
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.state == txActive {
		_ = st.commitLocked()
	}
}

// Done reports whether the transaction is ended (committed or rolled back).
func (t *Tx) Done() bool {
	t.st.mu.Lock()
	defer t.st.mu.Unlock()
	return t.st.state != txActive
}

// rollbackLocked runs "rollback" and returns the connection.
func (st *txState) rollbackLocked() error {
	_, err := st.db.execLocked("rollback", nil)
	if err != nil {
		st.db.log.Error("Transaction roll back error")
	}
	st.state = txRolledBack
	st.db.release()
	return err
}

// commitLocked runs "commit" and returns the connection.
func (st *txState) commitLocked() error {
	_, err := st.db.execLocked("commit", nil)
	st.state = txCommitted
	if err != nil {
		st.db.log.Error("Transaction submission failed:" + err.Error())
		// Intended deviation: after a rejected COMMIT (SQLITE_BUSY), SQLite keeps the
		// transaction open and drogon leaves the connection that way until the
		// restart. We roll it back to return a usable connection.
		if st.db.conn != nil && !st.db.conn.autocommit() {
			_, _ = st.db.execLocked("rollback", nil)
		}
	}
	st.db.release()
	return err
}

// RunInTx runs fn in a transaction: committed if fn succeeds, rolled back
// if fn returns an error or panics (the panic then continues). On an
// existing transaction, fn runs in the joined transaction and an error
// rolls back the whole transaction (SQLite has no nested transaction
// here).
//
// For a faithful port of a handler, rather follow the C++: Begin, Rollback
// where it calls rollback(), Commit or Release elsewhere.
func RunInTx(ctx context.Context, d Database, fn func(tx *Tx) error) (err error) {
	tx, err := d.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
	}()
	if err = fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
