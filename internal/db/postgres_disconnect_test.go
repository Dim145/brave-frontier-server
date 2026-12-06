package db

// PostgreSQL connection lost during a transaction (session killed, server restarted,
// network down): PostgreSQL rolls back the transaction, the next request reopens the
// connection. Before: pgConnection kept inTx true, and every following request failed
// ("connection lost during a transaction") until the server restarted.
// Requires BF_TEST_POSTGRES_URL (see postgres_live_test.go).

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// killSession kills d's PostgreSQL session (pg_terminate_backend) and waits for it to
// end: d's next exchange finds it lost. Without d's lock: a transaction may be
// holding it.
func killSession(t *testing.T, d *DB) {
	t.Helper()
	pid := strconv.Itoa(int(pgConn(d).conn.PID()))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	admin, err := pgconn.Connect(ctx, pgTestURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	if err := admin.Exec(ctx, "SELECT pg_terminate_backend("+pid+")").Close(); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		res, err := admin.Exec(ctx, "SELECT 1 FROM pg_stat_activity WHERE pid = "+pid).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		if len(res) == 1 && len(res[0].Rows) == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("session still alive")
}

// hashKept reports whether the migration_status row written by the transaction remained.
func hashKept(t *testing.T, d *DB, hash string) bool {
	t.Helper()
	res, err := d.Exec(context.Background(), "SELECT COUNT(*) AS n FROM migration_status WHERE hash = $1;", hash)
	if err != nil {
		t.Fatalf("next query: %v", err)
	}
	return res.At(0).Int64("n") > 0
}

func TestPostgresConnectionLostInTx(t *testing.T) {
	d := migratedPgTest(t)
	ctx := context.Background()
	begin := func(hash string) *Tx {
		t.Helper()
		tx, err := d.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO migration_status (hash) VALUES ($1);", hash); err != nil {
			t.Fatalf("write in the transaction: %v", err)
		}
		return tx
	}
	broken := func(err error) bool {
		var e *Error
		return errors.As(err, &e) && e.Kind == KindBrokenConnection
	}

	// Lost between two requests of the transaction: the next one fails, the Tx rolls back.
	tx := begin("cut-query")
	killSession(t, d)
	if _, err := tx.Exec(ctx, "SELECT COUNT(*) FROM migration_status;"); !broken(err) {
		t.Errorf("query on the killed session: %v", err)
	}
	if !tx.Done() {
		t.Fatal("transaction still open")
	}
	if hashKept(t, d, "cut-query") {
		t.Error("write of a lost transaction kept")
	}

	// Lost before the COMMIT: it fails, the transaction is rolled back.
	tx = begin("cut-commit")
	killSession(t, d)
	if err := tx.Commit(); !broken(err) {
		t.Fatalf("COMMIT on the killed session: %v", err)
	}
	if hashKept(t, d, "cut-commit") {
		t.Error("COMMIT lost, write kept")
	}

	// Lost before the ROLLBACK: it succeeds (the transaction is already rolled back).
	tx = begin("cut-rollback")
	killSession(t, d)
	if err := tx.Rollback(); err != nil {
		t.Fatalf("ROLLBACK on the killed session: %v", err)
	}
	if hashKept(t, d, "cut-rollback") {
		t.Error("ROLLBACK lost, write kept")
	}

	// Lost before Release (the C++ destructor commits): like the COMMIT.
	tx = begin("cut-release")
	killSession(t, d)
	tx.Release()
	if hashKept(t, d, "cut-release") {
		t.Error("Release lost, write kept")
	}

	// Lost outside a transaction, found by the next BEGIN: that transaction fails,
	// the next one goes through.
	killSession(t, d)
	if tx, err := d.Begin(ctx); err == nil {
		if _, err := tx.Exec(ctx, "SELECT 1;"); err == nil {
			t.Error("transaction open on the killed session")
		}
		tx.Release()
	}

	// Afterwards, everything works again: a complete transaction is committed.
	tx = begin("apres")
	if err := tx.Commit(); err != nil {
		t.Fatalf("transaction after the cuts: %v", err)
	}
	if !hashKept(t, d, "apres") {
		t.Error("transaction after the cuts lost")
	}
}
