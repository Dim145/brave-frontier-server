package main

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"bfserver/internal/db"
)

// TestShopService checks one shop service per database, the same for all callers (admin,
// player tab, player page of batch B3, native channel of batch B4).
func TestShopService(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	open := func() *db.DB {
		d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = d.Close() })
		return d
	}
	a, b := open(), open()
	sa := shopService(a, quiet)
	if sa == nil || shopService(a, nil) != sa {
		t.Fatal("two services for the same database")
	}
	if sb := shopService(b, quiet); sb == sa || sb.DB() != b || sa.DB() != a {
		t.Fatal("another database must have its own service, on itself")
	}
}
