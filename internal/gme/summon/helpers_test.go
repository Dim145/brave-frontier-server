package summon

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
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

// useCache installs c as theServer()->cache() for the duration of the test.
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

// insertUser creates a user_info row (and gumi_live_users).
func insertUser(t *testing.T, d db.Database, userID, gumiID string, level int32) gme.UserIdentity {
	t.Helper()
	exec(t, d, "INSERT INTO gumi_live_users (id) VALUES ($1);", gumiID)
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ($1, $2, '', $3, $4);",
		userID, gumiID, "name-"+userID, level)
	return gme.UserIdentity{GumiUserID: gumiID, UserID: userID}
}

// ---------------------------------------------------------------------------
// Oracle data (tests skipped without data/ and upstream/).

var (
	oracleOnce sync.Once
	bootLogs   []string
	archiveDir string
)

// useOracle installs the oracle cache and prepares the archives and loaders of the batch like
// GimuServer::initAndStart (once per process). Skips the test without data.
func useOracle(t *testing.T) *cachetest.Loaded {
	t.Helper()
	l := cachetest.Load(t)
	useCache(t, l.Cache)
	oracleOnce.Do(func() {
		server := l.File.Server()
		opts := archive.Options{BaseDir: l.File.Dir, Log: quiet}
		archive.UnitArchiverInstance().Setup(server, opts)
		archive.UnitArchiverInstance().ApplyBalanceStats(l.Cache.BalanceTunedUnits())
		archive.MissionArchiverInstance().Setup(context.Background(), server, l.Cache, opts)
		archive.GachaArchiverInstance().Setup(server, l.Cache, opts)
		root, err := config.IndexString(server, "archive_root")
		if err != nil {
			t.Fatal(err)
		}
		archiveDir = l.File.Resolve(root)
		var logs cachetest.Logs
		prev := gme.Logger()
		gme.SetLogger(logs.Logger())
		LoadDailySpinArchive(archiveDir)
		LoadMysteryChestArchive(archiveDir)
		LoadBraveSlotArchive(archiveDir)
		LoadSelectorRotation()
		LoadUnitPick(archiveDir)
		LoadSummonRotation(archiveDir)
		gme.SetLogger(prev)
		// The paths as the oracle writes them (relative archive_root, ./archive).
		for _, m := range logs.Messages() {
			bootLogs = append(bootLogs, strings.ReplaceAll(m, archiveDir, root))
		}
	})
	return l
}
