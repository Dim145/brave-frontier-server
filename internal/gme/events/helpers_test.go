package events

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"testing"
	"time"
	"unsafe"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

var ctx = context.Background()

func init() {
	gme.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// setCacheField fills an unexported field of a fresh cache (MST tables written by
// hand for the tests).
func setCacheField(t *testing.T, c *cache.ServerCache, name string, value any) {
	t.Helper()
	f := reflect.ValueOf(c).Elem().FieldByName(name)
	if !f.IsValid() {
		t.Fatalf("cache: no field %s", name)
	}
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(reflect.ValueOf(value))
}

// initResp returns the cache's modifiable InitializeResp.
func initResp(c *cache.ServerCache) *packets.InitializeResp { return c.InitializeResp() }

// useCache installs c as theServer()->cache() for the duration of the test.
func useCache(t *testing.T, c *cache.ServerCache) {
	t.Helper()
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
}

// freezeClock freezes gme's system clock.
func freezeClock(t *testing.T, unix int64) {
	t.Helper()
	prev := gme.SystemClock
	gme.SystemClock = func() time.Time { return time.Unix(unix, 0) }
	t.Cleanup(func() { gme.SystemClock = prev })
}

// newTestDB returns a fresh SQLite database, migrated as at startup, day offsets read.
func newTestDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"),
		db.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	env := &db.MigrationEnv{}
	gme.FillMigrationEnv(env)
	theCache().FillMigrationEnv(env)
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if err := gme.LoadDayShifts(ctx, d); err != nil {
		t.Fatal(err)
	}
	return d
}

func exec(t *testing.T, d db.Database, sql string, args ...any) db.Result {
	t.Helper()
	res, err := d.Exec(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res
}

// insertUser creates a user_info row (and gumi_live_users).
func insertUser(t *testing.T, d db.Database, userID string) gme.UserIdentity {
	t.Helper()
	exec(t, d, "INSERT INTO gumi_live_users (id) VALUES ($1);", "g-"+userID)
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ($1, $2, '', $3, 1);",
		userID, "g-"+userID, "name-"+userID)
	return gme.UserIdentity{GumiUserID: "g-" + userID, UserID: userID}
}

func queryInt(t *testing.T, d db.Database, sql string, args ...any) int64 {
	t.Helper()
	res := exec(t, d, sql, args...)
	if res.Empty() {
		t.Fatalf("%s: no row", sql)
	}
	return res.At(0).Field(res.ColumnName(0)).Int64()
}

// noErr returns the value of a (value, error) call; an error fails the test (panic:
// the test package stops with the stack).
func noErr[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// unixAt returns a UTC instant.
func unixAt(y int, m time.Month, d, h, min, s int) int64 {
	return time.Date(y, m, d, h, min, s, 0, time.UTC).Unix()
}
