//go:build bfpgtest

package db

// PostgreSQL test campaign: built with -tags bfpgtest and BF_TEST_POSTGRES_URL,
// the tests of the whole server (which open their database with Open) run on PostgreSQL.
// Each Open takes a new schema, dropped on close; an existing SQLite database
// (a copy of the oracle's) is imported into it.
//
//	GO_DOCKER_ARGS="--network bf-pg_default -e BF_TEST_POSTGRES_URL=postgres://bf:bf@postgres:5432/bf_test?sslmode=disable" \
//	    scripts/go.sh test -tags bfpgtest ./internal/gme/... ./internal/server/... ./internal/forge/...
//
// This file never goes into the server.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func init() {
	openHook = openPostgresForTest
}

func openPostgresForTest(path string, opts []Option) (*DB, bool, error) {
	base := os.Getenv("BF_TEST_POSTGRES_URL")
	if base == "" {
		return nil, false, nil
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	schema := "bf_t_" + hex.EncodeToString(b[:])
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgconn.Connect(ctx, base)
	if err != nil {
		return nil, true, err
	}
	err = conn.Exec(ctx, "CREATE SCHEMA "+schema).Close()
	conn.Close(ctx)
	if err != nil {
		return nil, true, err
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, true, err
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	d, err := OpenPostgres(u.String(), opts...)
	if err != nil {
		return nil, true, err
	}
	d.onClose = func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if conn, err := pgconn.Connect(ctx, base); err == nil {
			_ = conn.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE").Close()
			conn.Close(ctx)
		}
	}
	if st, err := os.Stat(path); err == nil && st.Size() > 0 {
		if _, err := ImportSQLite(context.Background(), path, d, ImportOptions{Log: d.log}); err != nil {
			d.Close()
			return nil, true, err
		}
	}
	return d, true, nil
}
