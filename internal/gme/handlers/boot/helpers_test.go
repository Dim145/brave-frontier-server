package boot

import (
	"context"
	"encoding/json"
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
	ev "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	gmesummon "bfserver/internal/gme/summon"
	"bfserver/internal/server/account"
)

var ctx = context.Background()

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func init() {
	gme.SetLogger(quiet)
	handlers.SetLogger(quiet)
}

// freezeClock freezes the system clock of gme (system_clock, time()), UTC time zone.
func freezeClock(t *testing.T, unix int64) {
	t.Helper()
	prev, prevZone := gme.SystemClock, gme.LocalZone
	gme.SystemClock = func() time.Time { return time.Unix(unix, 0) }
	gme.LocalZone = func() *time.Location { return time.UTC }
	t.Cleanup(func() { gme.SystemClock, gme.LocalZone = prev, prevZone })
}

// useEmptyCache installs a new cache (empty tables, session token not required).
func useEmptyCache(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	return c
}

// newTestDB returns a new migrated SQLite database, installed as theDb() for the test.
func newTestDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	env := &db.MigrationEnv{}
	gme.FillMigrationEnv(env)
	if c := cache.Instance(); c != nil {
		c.FillMigrationEnv(env)
	}
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if err := gme.LoadDayShifts(ctx, d); err != nil {
		t.Fatalf("LoadDayShifts: %v", err)
	}
	prevH, prevG := handlers.TheDb(), gme.TheDb()
	handlers.SetDb(d)
	gme.SetDb(d)
	t.Cleanup(func() { handlers.SetDb(prevH); gme.SetDb(prevG) })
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

func scalar(t *testing.T, d db.Database, sql string, args ...any) int64 {
	t.Helper()
	res := exec(t, d, sql, args...)
	if res.Empty() {
		t.Fatalf("%s: no row", sql)
	}
	return res.At(0).Field(res.ColumnName(0)).Int64()
}

// player is a test player, with its session token.
type player struct {
	userID, gumiID, token string
}

// login returns the IKqx1Cn9 group of its requests.
func (p player) login() string {
	return `"IKqx1Cn9":[{"h7eY3sAK":"` + p.userID + `","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token + `"}]`
}

// insertGumi creates the gumi user (hashed session token), without a player.
func insertGumi(t *testing.T, d db.Database, gumiID string) player {
	t.Helper()
	p := player{gumiID: gumiID, token: "tok-" + gumiID}
	exec(t, d, "INSERT INTO gumi_live_users (id, device_key, token_hash) VALUES ($1, $2, $3);",
		gumiID, "dev-"+gumiID, account.Sha256Hex(p.token))
	return p
}

// insertPlayer creates a player with the tutorial finished.
func insertPlayer(t *testing.T, d db.Database, userID, gumiID string) player {
	t.Helper()
	p := insertGumi(t, d, gumiID)
	p.userID = userID
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, tutorial_end_flag)"+
		" VALUES ($1, $2, '', $3, 10, 1);", userID, gumiID, "name-"+userID)
	return p
}

// call calls a handler like the dispatcher (a panic becomes an error).
func call(t *testing.T, fn handlers.Func, body string) (handlers.HandleResult, error) {
	t.Helper()
	var res handlers.HandleResult
	err := handlers.Catch(func() error {
		var err error
		res, err = fn(ctx, handlers.NewSession("test"), body)
		return err
	})
	return res, err
}

// success calls a handler, requires a success and returns the parsed response.
func success(t *testing.T, fn handlers.Func, body string) map[string]any {
	t.Helper()
	res, err := call(t, fn, body)
	if err != nil || res.IsError() {
		t.Fatalf("failure: %v / %+v", err, res)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(res.SuccessJSON), &out); err != nil {
		t.Fatalf("unreadable response: %v\n%s", err, res.SuccessJSON)
	}
	return out
}

// first returns the first element of a group (array or object) of the response.
func first(t *testing.T, resp map[string]any, key string) map[string]any {
	t.Helper()
	switch v := resp[key].(type) {
	case []any:
		if len(v) > 0 {
			return v[0].(map[string]any)
		}
	case map[string]any:
		return v
	}
	t.Fatalf("group %s missing or empty", key)
	return nil
}

var oracleOnce sync.Once

// useOracle installs the oracle's cache and prepares archives and loaders like
// GimuServer::initAndStart. Skips the test without data.
func useOracle(t *testing.T) *cachetest.Loaded {
	t.Helper()
	l := cachetest.Load(t)
	prev := cache.Instance()
	cache.SetInstance(l.Cache)
	t.Cleanup(func() { cache.SetInstance(prev) })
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
		dir := l.File.Resolve(root)
		gmesummon.LoadDailySpinArchive(dir)
		gmesummon.LoadMysteryChestArchive(dir)
		gmesummon.LoadBraveSlotArchive(dir)
		gme.LoadFriendArchive(dir)
		ev.LoadLoginCampaignArchive(dir)
		gmesummon.LoadSelectorRotation()
		gmesummon.LoadUnitPick(dir)
		gmesummon.LoadSummonRotation(dir)
	})
	return l
}
