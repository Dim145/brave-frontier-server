package challenge

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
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

// testCache returns arena ranks, one NPC, two MST units and Frontier Hunter event 97,
// written by hand, installed as theServer()->cache().
func testCache(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	init := c.InitializeResp()
	init.ArenaRanks = []packets.ArenaRankMst{
		{ID: 1, Name: "Rookie", RankPointStart: 0},
		{ID: 2, Name: "Novice", RankPointStart: 500, RewardType: "1", RewardParam: packets.I32ColonList{0, 1}},
		{ID: 3, Name: "Amateur", RankPointStart: 1200, RewardType: "2", RewardParam: packets.I32ColonList{35200, 1}},
	}
	init.Npcs = []packets.NpcMst{{ID: 2, HandleName: "Kevin",
		Parties: `[{"P_USER_UNIT_ID":"7","P_MEMBER_TYPE":"0","P_DISPORDER":"0"}]`,
		Units:   `[{"P_USER_UNIT_ID":"7","P_UNIT_ID":"50083","P_LV":"12","P_SKILL_ID":""}]`}}
	setCacheField(t, c, "unitMst", []packets.UnitMst{
		{ID: 50083, MaxLv: 60, MinHp: 2025, MaxHp: 3245, MinAtk: 808, MaxAtk: 1202, MinDef: 832, MaxDef: 1215, MinRec: 405, MaxRec: 750},
	})
	setCacheField(t, c, "activeChallengeID", int32(97))
	init.Challenge = []packets.ChallengeMst{{ID: 97, Comment3: "End comment"}}
	init.ChallengeHr = []packets.ChallengeHrMst{{ID: 1}, {ID: 2, PresentTyp: 8, TargetCnt: 5}}
	init.ChallengeMis = []packets.ChallengeMisMst{{ID: 97, MissionID: 1009700, ScoreRate: "1"}}
	init.ChallengeRankReward = []packets.ChallengeRankRewardMst{
		{FronhunID: 97, RankType: 1, RankMin: 1, RankMax: 1, RewardType: 10, TargetCnt: 1, Commentm: "First!"},
		{FronhunID: 97, RankType: 1, RankMin: 0, RankMax: 0, RewardType: 10, Commentm: "Not ranked"},
	}
	setCacheField(t, c, "colosseumFormationMst", []packets.ColosseumFormationMst{{ID: 101}, {ID: 102}, {ID: 201}})
	setCacheField(t, c, "colosseumSupportMst", []packets.ColosseumSupportMst{{ID: 400}, {ID: 600}, {ID: 700}})
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	// The mission archive without archive_root: only its cache is set (unit AI rows
	// empty).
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

// player is a test player, with their session token.
type player struct {
	userID, gumiID, token string
}

// login returns the IKqx1Cn9 group of their requests.
func (p player) login() string {
	return `"IKqx1Cn9":[{"h7eY3sAK":"` + p.userID + `","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token + `"}]`
}

// body returns a request body with their identity and these groups.
func (p player) body(groups string) string {
	if groups == "" {
		return "{" + p.login() + "}"
	}
	return "{" + p.login() + "," + groups + "}"
}

// insertPlayer creates a player with the tutorial finished, with one unit in their active deck.
func insertPlayer(t *testing.T, d db.Database, userID string, level int32) (player, uint32) {
	t.Helper()
	p := player{userID: userID, gumiID: "g" + userID, token: "tok-" + userID}
	exec(t, d, "INSERT INTO gumi_live_users (id, token_hash) VALUES ($1, $2);", p.gumiID, account.Sha256Hex(p.token))
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, tutorial_end_flag)"+
		" VALUES ($1, $2, '', $3, $4, 1);", userID, p.gumiID, "name-"+userID, level)
	res := exec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec,"+
		" bb_id, bb_lvl) VALUES ($1, 10011, 1, 9, 900, 300, 200, 100, '10011', 1);", userID)
	unit := uint32(res.InsertID())
	exec(t, d, "INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order)"+
		" VALUES ($1, $2, 1, 0, 0, 0);", userID, unit)
	return p, unit
}

// call calls a handler like the dispatcher does (a panic becomes an error).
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

// success calls a handler, requires a success and returns the raw and the parsed JSON.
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

// refused calls a handler and requires a rejection with this message (back to home).
func refused(t *testing.T, fn handlers.Func, body, msg string) {
	t.Helper()
	res, err := call(t, fn, body)
	if err != nil {
		t.Fatalf("exception instead of rejection %q: %v", msg, err)
	}
	if res.ErrorMsg != msg || !res.ReturnHome {
		t.Fatalf("rejection %+v, expected %q", res, msg)
	}
}

// first returns the first element of an array group of the response.
func first(t *testing.T, resp map[string]any, key string) map[string]any {
	t.Helper()
	list, ok := resp[key].([]any)
	if !ok || len(list) == 0 {
		t.Fatalf("group %s missing or empty", key)
	}
	return list[0].(map[string]any)
}
