package challenge

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"
	"unsafe"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

var ctx = context.Background()

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func init() { gme.SetLogger(quiet) }

// setCacheField fills an unexported field of a new cache (MST tables written by hand for the
// tests).
func setCacheField(t *testing.T, c *cache.ServerCache, name string, value any) {
	t.Helper()
	f := reflect.ValueOf(c).Elem().FieldByName(name)
	if !f.IsValid() {
		t.Fatalf("cache: no field %s", name)
	}
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(reflect.ValueOf(value))
}

// useCache installs c as theServer()->cache() for the duration of the test.
func useCache(t *testing.T, c *cache.ServerCache) {
	t.Helper()
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
}

// freezeClock freezes gme's system clock (system_clock, time(), GameClock).
func freezeClock(t *testing.T, unix int64) {
	t.Helper()
	prev := gme.SystemClock
	gme.SystemClock = func() time.Time { return time.Unix(unix, 0) }
	t.Cleanup(func() { gme.SystemClock = prev })
}

// newTestDB returns a new SQLite database, migrated as at startup, installed as theDb().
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
		t.Fatal(err)
	}
	prev := gme.TheDb()
	gme.SetDb(d)
	t.Cleanup(func() { gme.SetDb(prev) })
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

func queryInt(t *testing.T, d db.Database, sql string, args ...any) int64 {
	t.Helper()
	res := exec(t, d, sql, args...)
	if res.Empty() {
		t.Fatalf("%s: no row", sql)
	}
	return res.At(0).Field(res.ColumnName(0)).Int64()
}

func queryString(t *testing.T, d db.Database, sql string, args ...any) string {
	t.Helper()
	res := exec(t, d, sql, args...)
	if res.Empty() {
		t.Fatalf("%s: no row", sql)
	}
	return res.At(0).Field(res.ColumnName(0)).String()
}

// insertUser creates a user_info row (and gumi_live_users).
func insertUser(t *testing.T, d db.Database, userID string, level int32) gme.UserIdentity {
	t.Helper()
	exec(t, d, "INSERT INTO gumi_live_users (id) VALUES ($1);", "g-"+userID)
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ($1, $2, '', $3, $4);",
		userID, "g-"+userID, "name-"+userID, level)
	return gme.UserIdentity{GumiUserID: "g-" + userID, UserID: userID}
}

// insertUnit adds a unit to the player and returns its user_unit_id.
func insertUnit(t *testing.T, d db.Database, userID string, unitID, level uint32) uint32 {
	t.Helper()
	res := exec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec,"+
		" bb_id, bb_lvl, sbb_id, sbb_lvl, fe_skill_info) VALUES ($1, $2, 2, $3, 1000, 400, 300, 200, $4, 3, '', 0, '1@2');",
		userID, unitID, level, itoa(unitID))
	return uint32(res.InsertID())
}

// insertDeck places a unit in the quest deck deckNum.
func insertDeck(t *testing.T, d db.Database, userID string, deckNum int32, userUnitID uint32, memberType, dispOrder int32) {
	t.Helper()
	exec(t, d, "INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order)"+
		" VALUES ($1, $2, 1, $3, $4, $5);", userID, userUnitID, deckNum, memberType, dispOrder)
}

// must returns the value of a (value, error) call; an error fails the test (panic: the test
// stops with the stack).
func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// handCache returns a new cache with a few tables written by hand, installed.
func handCache(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	init := c.InitializeResp()
	init.ArenaRanks = []packets.ArenaRankMst{
		{ID: 1, Name: "Rookie", RankPointStart: 0},
		{ID: 2, Name: "Novice", RankPointStart: 500, RewardType: "1", RewardParam: packets.I32ColonList{0, 1}},
		{ID: 3, Name: "Amateur", RankPointStart: 1200, RewardType: "2", RewardParam: packets.I32ColonList{35200, 1}},
		{ID: 4, Name: "Warrior", RankPointStart: 2000, RewardType: "2", RewardParam: packets.I32ColonList{35201, 1}},
	}
	useCache(t, c)
	return c
}

// ---------------------------------------------------------------------------
// Oracle data (tests skipped without data/ or upstream/).

var oracleOnce sync.Once

// useOracle installs the oracle cache and the unit and mission archives like
// GimuServer::initAndStart. Skips the test without data.
func useOracle(t *testing.T) *cache.ServerCache {
	t.Helper()
	l := cachetest.Load(t)
	useCache(t, l.Cache)
	oracleOnce.Do(func() {
		server := l.File.Server()
		opts := archive.Options{BaseDir: l.File.Dir, Log: quiet}
		archive.UnitArchiverInstance().Setup(server, opts)
		archive.UnitArchiverInstance().ApplyBalanceStats(l.Cache.BalanceTunedUnits())
		archive.MissionArchiverInstance().Setup(context.Background(), server, l.Cache, opts)
	})
	return l.Cache
}
