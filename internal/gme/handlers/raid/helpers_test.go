package raid

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/config"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/server/account"
)

var ctx = context.Background()

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func init() {
	gme.SetLogger(quiet)
	handlers.SetLogger(quiet)
}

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

// testCache is the same data set as the tests of internal/gme/raid (world 1, missions 2000 and
// 2001, map 1 with camp 1, boss 10), installed with an empty mission archive.
func testCache(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	setCacheField(t, c, "raidWorldMst", []packets.RaidWorldMst{{ID: 1, Name: "Moize", IntervalSec: 4}})
	setCacheField(t, c, "raidMissionMst", []packets.RaidMissionMst{
		{ID: 2000, Name: "Fire Eater", RcID: 1, MapID: 1, TimeLimit: 1800, Unk1: 4, EarnZel: 8000, Karma: 2000,
			Unk3: packets.I32ColonList{1, 5}},
		{ID: 2001, Name: "Class up", RcID: 2, MapID: 1, TimeLimit: 1800, Unk1: 2, Unk2: 1},
	})
	setCacheField(t, c, "raidPointMst", []packets.RaidPointMst{
		{MapID: 1, PointID: 1, PointType: 1}, {MapID: 1, PointID: 2, PointType: 2}, {MapID: 1, PointID: 3, PointType: 2},
	})
	setCacheField(t, c, "raidUserRouteMst", []packets.RaidUserRouteMst{
		{ID: 1, MissionID: 2000, Unk1: 1, Unk2: 2}, {ID: 2, MissionID: 2000, Unk1: 2, Unk2: 3},
		{ID: 3, MissionID: 2000, Unk1: 3, Unk2: 1},
	})
	setCacheField(t, c, "raidMissionBossMst", []packets.RaidMissionBossMst{
		{MissionBossID: 1, MissionID: 2000, BossID: 10, InitPointNum: 3, BossVisibleFlg: 1},
	})
	setCacheField(t, c, "raidBossMst", []packets.RaidBossMst{{ID: 10, Name: "Edelma", BattleMonsterGroupID: 777}})
	setCacheField(t, c, "raidBossPartsMst", []packets.RaidBossPartsMst{
		{BossID: 10, MonsterID: 9001, BodyFlg: 1, ZOrder: 1, ImgA: "a1", AnmCgg: "c1", CgsIdle: "i1"},
	})
	setCacheField(t, c, "raidMissionClearCndMst", []packets.RaidMissionClearCndMst{
		{ID: 1, MissionID: 2000, ClearID: packets.StrCommaList{"1:1:0"}},
	})
	setCacheField(t, c, "raidMissionPointMst", []packets.RaidMissionPointMst{
		{ID: 1, MissionID: 2000, PointID: 2, Count: 2, ItemInfo: packets.StrCommaList{"10000:20000:2"}},
	})
	setCacheField(t, c, "raidPlaystyleMst", []packets.RaidPlaystyleMst{{ID: 1}, {ID: 2}})
	setCacheField(t, c, "itemMst", []packets.ItemMst{
		{ID: 20000, Name: "Cure", ItemType: 1, MaxStack: 10, MaxEquipped: 5},
		{ID: 70200, Name: "Teleport", ItemType: 1, MaxStack: 10, MaxEquipped: 5, SkillType: "905"},
	})
	setCacheField(t, c, "medalMst", []packets.MedalMst{{MedalID: 1}})
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	empty, err := config.Parse([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	archive.MissionArchiverInstance().Setup(ctx, empty, c, archive.Options{Log: quiet})
	return c
}

// newTestDB returns a fresh, migrated SQLite database, installed as theDb().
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

func queryInt(t *testing.T, d db.Database, sql string, args ...any) int64 {
	t.Helper()
	res := exec(t, d, sql, args...)
	if res.Empty() {
		t.Fatalf("%s: no row", sql)
	}
	return res.At(0).Field(res.ColumnName(0)).Int64()
}

// player is a test player, with its session token.
type player struct{ userID, gumiID, token string }

func (p player) body(groups string) string {
	login := `"IKqx1Cn9":[{"h7eY3sAK":"` + p.userID + `","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token + `"}]`
	if groups == "" {
		return "{" + login + "}"
	}
	return "{" + login + "," + groups + "}"
}

// insertPlayer creates a player who finished the tutorial, with one unit in its quest and raid
// squads 0; it also returns its user_unit_id.
func insertPlayer(t *testing.T, d db.Database, userID string, level int32) (player, int64) {
	t.Helper()
	p := player{userID: userID, gumiID: "g" + userID, token: "tok-" + userID}
	exec(t, d, "INSERT INTO gumi_live_users (id, token_hash) VALUES ($1, $2);", p.gumiID, account.Sha256Hex(p.token))
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, tutorial_end_flag, gems)"+
		" VALUES ($1, $2, '', $3, $4, 1, 5);", userID, p.gumiID, "name-"+userID, level)
	res := exec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec,"+
		" bb_id, bb_lvl) VALUES ($1, 10011, 1, 9, 900, 300, 200, 100, '10011', 1);", userID)
	unit := res.InsertID()
	for _, deck := range []int32{1, 3} {
		exec(t, d, "INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order)"+
			" VALUES ($1, $2, $3, 0, 0, 0);", userID, unit, deck)
	}
	return p, unit
}

// call calls a handler as the dispatcher does (a panic becomes an error).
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

// success calls a handler, requires a success and returns the raw and parsed JSON.
func success(t *testing.T, fn handlers.Func, body string) (string, map[string]any) {
	t.Helper()
	res, err := call(t, fn, body)
	if err != nil || res.IsError() {
		t.Fatalf("failure: %v / %+v", err, res)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(res.SuccessJSON), &out); err != nil {
		t.Fatalf("unreadable response: %v\n%s", err, res.SuccessJSON)
	}
	return res.SuccessJSON, out
}

// retry calls a handler and requires a Retry rejection with this message.
func retry(t *testing.T, fn handlers.Func, body, msg string) {
	t.Helper()
	res, err := call(t, fn, body)
	if err != nil {
		t.Fatalf("exception instead of rejection %q: %v", msg, err)
	}
	if res.ErrorMsg != msg || !res.Retry {
		t.Fatalf("rejection %+v, expected %q", res, msg)
	}
}

// path reads a field of a response: "key.0.key".
func path(t *testing.T, v any, p string) any {
	t.Helper()
	for _, step := range strings.Split(p, ".") {
		switch node := v.(type) {
		case map[string]any:
			v = node[step]
		case []any:
			i, numeric := 0, step != ""
			for _, c := range step {
				numeric = numeric && c >= '0' && c <= '9'
				i = i*10 + int(c-'0')
			}
			if !numeric {
				// A key applied to an array ([T]::size(1)) means [0], as in bfdiff.
				if len(node) == 0 {
					t.Fatalf("%s: empty array at %q", p, step)
				}
				v = node[0].(map[string]any)[step]
				continue
			}
			if i >= len(node) {
				t.Fatalf("%s: index %d out of %d", p, i, len(node))
			}
			v = node[i]
		default:
			t.Fatalf("%s: %T at %q", p, v, step)
		}
	}
	return v
}
