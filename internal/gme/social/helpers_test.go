package social

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/config"
	"bfserver/internal/db"
	"bfserver/internal/gme"
)

var ctx = context.Background()

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func init() {
	// Test logs: silent unless requested.
	gme.SetLogger(quiet)
}

// captureLogs replaces the gme log for the duration of the test and returns the messages
// received.
func captureLogs(t *testing.T) *cachetest.Logs {
	t.Helper()
	var logs cachetest.Logs
	prev := gme.Logger()
	gme.SetLogger(logs.Logger())
	t.Cleanup(func() { gme.SetLogger(prev) })
	return &logs
}

// useCache installs c as theServer()->cache() for the duration of the test (nil: no
// cache).
func useCache(t *testing.T, c *cache.ServerCache) {
	t.Helper()
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
}

// freezeClock freezes the gme system clock (system_clock, time()).
func freezeClock(t *testing.T, unix int64) {
	t.Helper()
	prev := gme.SystemClock
	gme.SystemClock = func() time.Time { return time.Unix(unix, 0) }
	t.Cleanup(func() { gme.SystemClock = prev })
}

// freezeGameClock freezes GameClock::nowSeconds (the C++ debug console).
func freezeGameClock(t *testing.T, unix int64) {
	t.Helper()
	prev := gme.GameClock.FrozenValue()
	gme.GameClock.Freeze(unix)
	t.Cleanup(func() { gme.GameClock.Freeze(prev) })
}

// newTestDB returns a fresh SQLite database, migrated as at server startup.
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

// insertUser creates a real player (gumi_live_users, user_info) whose NPC friend list is
// already "seeded" (empty), with a leader unit (player card).
func insertUser(t *testing.T, d db.Database, userID, gumiID string, level int32) gme.UserIdentity {
	t.Helper()
	exec(t, d, "INSERT INTO gumi_live_users (id, last_login_at) VALUES ($1, 1000);", gumiID)
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, friends_seeded, friend_id)"+
		" VALUES ($1, $2, '', $3, $4, 1, $5);", userID, gumiID, "name-"+userID, level, "1000"+userID)
	exec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec,"+
		" element, bb_id, bb_lvl, sbb_id, eqip_item_id) VALUES ($1, 10011, 1, $2, 11, 12, 13, 14, 'fire', '1011', 3, '', 0);",
		userID, level)
	return gme.UserIdentity{GumiUserID: gumiID, UserID: userID}
}

// count runs a setup COUNT(*).
func count(t *testing.T, d db.Database, sql string, args ...any) int32 {
	t.Helper()
	return exec(t, d, sql, args...).At(0).Int32("n")
}

// ---------------------------------------------------------------------------
// Oracle data (tests skipped without data/ or upstream/).

var oracleOnce sync.Once

// useOracle installs the oracle cache and loads the unit archive and the developer list
// like GimuServer::initAndStart. Skips the test without data.
func useOracle(t *testing.T) *cachetest.Loaded {
	t.Helper()
	l := cachetest.Load(t)
	useCache(t, l.Cache)
	oracleOnce.Do(func() {
		server := l.File.Server()
		opts := archive.Options{BaseDir: l.File.Dir, Log: quiet}
		archive.UnitArchiverInstance().Setup(server, opts)
		archive.UnitArchiverInstance().ApplyBalanceStats(l.Cache.BalanceTunedUnits())
		root, err := config.IndexString(server, "archive_root")
		if err != nil {
			t.Fatal(err)
		}
		gme.LoadFriendArchive(l.File.Resolve(root))
	})
	return l
}
