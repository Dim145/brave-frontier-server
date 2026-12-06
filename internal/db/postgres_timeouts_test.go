package db

// PostgreSQL session timeouts (review 127, 4-04): a lock held by another session no
// longer freezes the only connection. Requires BF_TEST_POSTGRES_URL (see
// postgres_live_test.go).

import (
	"context"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// pgSetting returns the value of a setting of the server's session.
func pgSetting(t *testing.T, d *DB, name string) string {
	t.Helper()
	d.lock <- struct{}{}
	defer d.release()
	res, err := pgConn(d).run("SELECT setting FROM pg_settings WHERE name = '" + name + "'")
	if err != nil || len(res) != 1 || len(res[0].rows) != 1 {
		t.Fatalf("setting %s: %v", name, err)
	}
	return string(res[0].rows[0][0])
}

// An outside session holds an exclusive lock on user_info: the game request fails
// after lock_timeout instead of waiting forever, and the connection serves again
// right away (/healthz, the other players).
func TestPostgresLockTimeout(t *testing.T) {
	d := migratedPgTest(t)
	if lock, stmt := pgSetting(t, d, "lock_timeout"), pgSetting(t, d, "statement_timeout"); lock != "10000" || stmt != "60000" {
		t.Fatalf("lock_timeout %s ms, statement_timeout %s ms; expected 10000 and 60000", lock, stmt)
	}
	ctx := context.Background()
	other, err := pgconn.ConnectConfig(ctx, pgConn(d).cfg.Copy())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close(ctx)
	if err := other.Exec(ctx, "BEGIN; LOCK TABLE user_info IN ACCESS EXCLUSIVE MODE;").Close(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Exec(ctx, "ROLLBACK;").Close() }()

	start := time.Now()
	game := make(chan error, 1)
	go func() {
		_, err := d.Exec(ctx, "SELECT level FROM user_info WHERE id = $1;", "u1")
		game <- err
	}()
	select {
	case err := <-game:
		var e *Error
		if !errors.As(err, &e) || e.SQLState != "55P03" {
			t.Fatalf("game query: %v; expected lock_not_available (55P03)", err)
		}
		if waited := time.Since(start); waited < 9*time.Second {
			t.Errorf("rejected after %v, before lock_timeout", waited)
		}
		t.Logf("game query rejected after %v: %v", time.Since(start).Round(100*time.Millisecond), err)
	case <-time.After(20 * time.Second):
		t.Fatal("game query still blocked after 20 s")
	}
	if _, err := d.Exec(ctx, "SELECT 1;"); err != nil {
		t.Fatalf("the connection no longer works: %v", err)
	}
	// A game transaction that hits the lock is rolled back, and the next one goes through.
	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "UPDATE user_info SET level = 2 WHERE id = $1;", "u1"); err == nil {
		t.Fatal("write under lock accepted")
	}
	if !tx.Done() {
		t.Error("transaction still open after the rejection")
	}
	if _, err := d.Exec(ctx, "SELECT COUNT(*) FROM migration_status;"); err != nil {
		t.Fatalf("after the rolled-back transaction: %v", err)
	}
}

// The URL changes the timeouts, like the other session settings.
func TestPostgresTimeoutsFromURL(t *testing.T) {
	u, err := url.Parse(pgTestSchema(t))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("lock_timeout", "2s")
	q.Set("statement_timeout", "0")
	u.RawQuery = q.Encode()
	d, err := OpenPostgres(u.String(), WithLogger(quietLog))
	if err != nil {
		t.Fatalf("OpenPostgres: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	if lock, stmt := pgSetting(t, d, "lock_timeout"), pgSetting(t, d, "statement_timeout"); lock != "2000" || stmt != "0" {
		t.Fatalf("lock_timeout %s ms, statement_timeout %s ms; expected 2000 and 0", lock, stmt)
	}
}
