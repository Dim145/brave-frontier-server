package inventory

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/util"
)

var ctx = context.Background()

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func init() {
	gme.SetLogger(quiet)
	slog.SetDefault(quiet) // the unit archive logs through slog.Default()
}

// captureLogs replaces gme's log for the duration of the test and returns the messages
// received.
func captureLogs(t *testing.T) *cachetest.Logs {
	t.Helper()
	var logs cachetest.Logs
	prev := gme.Logger()
	gme.SetLogger(logs.Logger())
	t.Cleanup(func() { gme.SetLogger(prev) })
	return &logs
}

// hasLog reports whether a logged message contains sub.
func hasLog(logs *cachetest.Logs, sub string) bool {
	return slices.ContainsFunc(logs.Messages(), func(m string) bool { return strings.Contains(m, sub) })
}

// newCache returns an empty cache, installed as theServer()->cache() for the duration of the
// test.
func newCache(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	return c
}

// setCacheField fills an unexported field of the cache (hand-written MST tables).
func setCacheField(t *testing.T, c *cache.ServerCache, name string, value any) {
	t.Helper()
	f := reflect.ValueOf(c).Elem().FieldByName(name)
	if !f.IsValid() {
		t.Fatalf("cache: no field %s", name)
	}
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(reflect.ValueOf(value))
}

// newTestDB returns a fresh SQLite database, migrated as at startup.
func newTestDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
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
		t.Fatalf("LoadDayShifts: %v", err)
	}
	return d
}

// exec runs a setup query and fails the test on error.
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
	gumi := "g-" + userID
	exec(t, d, "INSERT INTO gumi_live_users (id) VALUES ($1);", gumi)
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ($1, $2, '', $3, 1);",
		userID, gumi, "name-"+userID)
	return gme.UserIdentity{GumiUserID: gumi, UserID: userID}
}

// insertUnit creates a unit and returns its user_unit_id; extra ("col=val,…") replaces or
// completes the default columns.
func insertUnit(t *testing.T, d db.Database, userID string, unitID, level int32, extra string) int64 {
	t.Helper()
	keys := []string{"unit_type_id", "base_hp", "base_atk", "base_def", "base_rec"}
	values := map[string]string{"unit_type_id": "1", "base_hp": "100", "base_atk": "50", "base_def": "40", "base_rec": "30"}
	if extra != "" {
		for _, kv := range strings.Split(extra, ",") {
			k, v, _ := strings.Cut(kv, "=")
			if _, ok := values[k]; !ok {
				keys = append(keys, k)
			}
			values[k] = v
		}
	}
	cols, vals := "", ""
	for _, k := range keys {
		cols += ", " + k
		vals += ", " + values[k]
	}
	res := exec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_lvl"+cols+") VALUES ($1, $2, $3"+vals+
		") RETURNING user_unit_id;", userID, unitID, level)
	return res.At(0).Int64("user_unit_id")
}

// scalar returns the first column of the first row of a query, as an integer.
func scalar(t *testing.T, d db.Database, sql string, args ...any) int64 {
	t.Helper()
	res := exec(t, d, sql, args...)
	if res.Empty() {
		t.Fatalf("%s: no row", sql)
	}
	return res.At(0).At(0).Int64()
}

// exceptionWhat returns the what() of a returned exception, "" for any other error.
func exceptionWhat(err error) string {
	var ex *util.Exception
	if errors.As(err, &ex) {
		return ex.What
	}
	return ""
}
