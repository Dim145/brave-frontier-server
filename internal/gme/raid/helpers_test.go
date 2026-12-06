package raid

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
	"bfserver/internal/server/account"
)

var ctx = context.Background()

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func init() { gme.SetLogger(quiet) }

// testNow is the frozen time of the tests.
const testNow int64 = 1_800_000_000

func freezeClock(t *testing.T, unix int64) {
	t.Helper()
	prev := gme.SystemClock
	gme.SystemClock = func() time.Time { return time.Unix(unix, 0) }
	t.Cleanup(func() { gme.SystemClock = prev })
}

func setCacheField(t *testing.T, c *cache.ServerCache, name string, value any) {
	t.Helper()
	f := reflect.ValueOf(c).Elem().FieldByName(name)
	if !f.IsValid() {
		t.Fatalf("cache: no field %s", name)
	}
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(reflect.ValueOf(value))
}

// testCache returns a world, two missions (2000 RC 1 with a boss, 2001 RC 2 for class-up),
// map 1 (camp 1, points 2 and 3, routes 1→2→3→1), boss 10 (body 9001, side 9002), two
// items, a medal, the class 2 reward.
func testCache(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	setCacheField(t, c, "raidWorldMst", []packets.RaidWorldMst{{ID: 1, Name: "Moize", IntervalSec: 4}})
	setCacheField(t, c, "raidMissionMst", []packets.RaidMissionMst{
		{ID: 2000, Name: "Fire Eater", RcID: 1, MapID: 1, TimeLimit: 1800, Unk1: 4, EarnZel: 8000, Karma: 2000,
			Unk3: packets.I32ColonList{1, 5}},
		{ID: 2001, Name: "Class up", RcID: 2, MapID: 1, TimeLimit: 1800, Unk1: 2, Unk2: 1, EarnZel: 10, Karma: 20},
	})
	setCacheField(t, c, "raidPointMst", []packets.RaidPointMst{
		{MapID: 1, PointID: 1, PointType: 1},
		{MapID: 1, PointID: 2, PointType: 2},
		{MapID: 1, PointID: 3, PointType: 2},
	})
	setCacheField(t, c, "raidUserRouteMst", []packets.RaidUserRouteMst{
		{ID: 1, MissionID: 2000, Unk1: 1, Unk2: 2},
		{ID: 2, MissionID: 2000, Unk1: 2, Unk2: 3},
		{ID: 3, MissionID: 2000, Unk1: 3, Unk2: 1},
	})
	setCacheField(t, c, "raidMissionBossMst", []packets.RaidMissionBossMst{
		{MissionBossID: 1, MissionID: 2000, BossID: 10, InitPointNum: 3, BossVisibleFlg: 1},
	})
	setCacheField(t, c, "raidBossMst", []packets.RaidBossMst{{ID: 10, Name: "Edelma", BattleMonsterGroupID: 777}})
	setCacheField(t, c, "raidBossPartsMst", []packets.RaidBossPartsMst{
		{BossID: 10, MonsterID: 9002, BodyFlg: 0, ZOrder: 2, ImgA: "a2", AnmCgg: "c2", CgsIdle: "i2"},
		{BossID: 10, MonsterID: 9001, BodyFlg: 1, ZOrder: 1, ImgA: "a1", AnmCgg: "c1", CgsIdle: "i1"},
	})
	setCacheField(t, c, "raidMissionClearCndMst", []packets.RaidMissionClearCndMst{
		{ID: 1, MissionID: 2000, ClearID: packets.StrCommaList{"1:1:0"}},
	})
	setCacheField(t, c, "raidMissionPointMst", []packets.RaidMissionPointMst{
		{ID: 1, MissionID: 2000, PointID: 2, Count: 2, ItemInfo: packets.StrCommaList{"10000:20000:2"}},
	})
	setCacheField(t, c, "raidRcMst", []packets.RaidRcMst{{RcID: 2, RewardInfo: packets.StrCommaList{"4:20001:3:0:0", "bad"}}})
	setCacheField(t, c, "raidPlaystyleMst", []packets.RaidPlaystyleMst{{ID: 1, Name: "Not Specified"}, {ID: 2, Name: "Fast"}})
	setCacheField(t, c, "itemMst", []packets.ItemMst{
		{ID: 20000, Name: "Cure", ItemType: 1, MaxStack: 10, MaxEquipped: 5},
		{ID: 20001, Name: "Ore", ItemType: 2, MaxStack: 99, MaxEquipped: 0},
		{ID: 20002, Name: "Potion", ItemType: 1, MaxStack: 99, MaxEquipped: 10},
	})
	setCacheField(t, c, "medalMst", []packets.MedalMst{{MedalID: 1, Name: "Brave Medal"}})
	init := c.InitializeResp()
	init.Receipe = []packets.ReceipeMst{
		{ID: 500, ItemID: 20002, Materials: "20001:2,20001:1"},
		{ID: 501, ItemID: 20002, Materials: "20001:1", RequiredMaterialAmount: 1},
	}
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	return c
}

// newTestDB returns a new, migrated SQLite database, installed as theDb().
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
	} else {
		cache.New().FillMigrationEnv(env)
	}
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatalf("Migrate: %v", err)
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

func queryText(t *testing.T, d db.Database, sql string, args ...any) string {
	t.Helper()
	res := exec(t, d, sql, args...)
	if res.Empty() {
		t.Fatalf("%s: no row", sql)
	}
	return res.At(0).Field(res.ColumnName(0)).String()
}

// insertPlayer creates a player, with a leader unit in their quest squad 0.
func insertPlayer(t *testing.T, d db.Database, userID string, level int32) gme.UserIdentity {
	t.Helper()
	gumi := "g" + userID
	exec(t, d, "INSERT INTO gumi_live_users (id, token_hash) VALUES ($1, $2);", gumi, account.Sha256Hex("tok-"+userID))
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, tutorial_end_flag)"+
		" VALUES ($1, $2, '', $3, $4, 1);", userID, gumi, "name-"+userID, level)
	res := exec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec,"+
		" bb_id, bb_lvl) VALUES ($1, 10011, 1, 9, 900, 300, 200, 100, '10011', 1);", userID)
	exec(t, d, "INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order)"+
		" VALUES ($1, $2, 1, 0, 0, 0);", userID, res.InsertID())
	return gme.UserIdentity{GumiUserID: gumi, UserID: userID}
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func noErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
