package unit

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unsafe"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	ginventory "bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
	"bfserver/internal/server/account"
	"bfserver/internal/util"
)

var ctx = context.Background()

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func init() {
	gme.SetLogger(quiet)
	handlers.SetLogger(quiet)
	slog.SetDefault(quiet)
}

func newCache(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	return c
}

func setCacheField(t *testing.T, c *cache.ServerCache, name string, value any) {
	t.Helper()
	f := reflect.ValueOf(c).Elem().FieldByName(name)
	if !f.IsValid() {
		t.Fatalf("cache: no field %s", name)
	}
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(reflect.ValueOf(value))
}

// newTestDB returns a fresh, migrated database, installed as theDb() for the test.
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
	prevH, prevG := handlers.TheDb(), gme.TheDb()
	handlers.SetDb(d)
	gme.SetDb(d)
	t.Cleanup(func() { handlers.SetDb(prevH); gme.SetDb(prevG) })
	// The helper choice (batch L5): empty lists, without the social package.
	prevHelpers := gme.BuildHelperLists
	gme.BuildHelperLists = func(context.Context, db.Database, gme.UserIdentity) (packets.FriendGetResp, error) {
		return packets.FriendGetResp{}, nil
	}
	t.Cleanup(func() { gme.BuildHelperLists = prevHelpers })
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

// login returns the IKqx1Cn9 group of a player created by insertPlayer.
func login(userID string) string {
	return `"IKqx1Cn9":[{"h7eY3sAK":"` + userID + `","iN7buP2h":"g-` + userID + `","iN7buP1i":"tok-` + userID + `"}]`
}

// insertPlayer creates a player and their session token.
func insertPlayer(t *testing.T, d db.Database, userID string) {
	t.Helper()
	exec(t, d, "INSERT INTO gumi_live_users (id, token_hash) VALUES ($1, $2);", "g-"+userID, account.Sha256Hex("tok-"+userID))
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, tutorial_end_flag, zel)"+
		" VALUES ($1, $2, '', 'Before', 1, 1, 100000);", userID, "g-"+userID)
}

// call calls a handler like the dispatcher.
func call(t *testing.T, fn handlers.Func, body string) handlers.HandleResult {
	t.Helper()
	var res handlers.HandleResult
	if err := handlers.Catch(func() error {
		var err error
		res, err = fn(ctx, handlers.NewSession("test"), body)
		return err
	}); err != nil {
		t.Fatalf("exception: %v", err)
	}
	return res
}

func TestHandleNames(t *testing.T) {
	for name, want := range map[string]bool{
		"Ayaka": true, "Ébène": true, "日本語の名前ok": true, "12345678": true,
		"": false, "123456789": false, "   ": false, "a\u3000b": true, "\u3000": false,
		"<3": false, "a>b": false, "a\x7fb": false, "a\u200bb": false, "a\u202eb": false, "\ufeff": false,
		"\xc3\x28": false, "\xc0\xaf": false, "\xed\xa0\x80": false, "\xf4\x90\x80\x80": false, "\xe6\x97": false,
	} {
		if got := acceptableHandleName(name); got != want {
			t.Errorf("acceptableHandleName(%q) = %v", name, got)
		}
	}

	for body, want := range map[string]string{
		`{"Ti62XfZK":[{"B5JQyV8j":"Ayaka"}]}`:       "Ayaka",
		`{"Ti62XfZK":{"B5JQyV8j":"Obj"}}`:           "Obj",
		`{"Ti62XfZK":[5,{"B5JQyV8j":"Second"}]}`:    "", // only the first element counts
		`{"Ti62XfZK":[]}`:                           "",
		`{"Ti62XfZK":[{"B5JQyV8j":7}]}`:             "",
		`{"Ti62XfZK":"x"}`:                          "",
		`{"other":1}`:                               "",
		`[{"Ti62XfZK":[{"B5JQyV8j":"Ayaka"}]}]`:     "",
		`{"Ti62XfZK":[{"B5JQyV8j":"Ayaka"}]} trail`: "Ayaka",
		`{"Ti62XfZK":[{"B5JQyV8j":"Ayaka"}],}`:      "", // strict JSON: unreadable
	} {
		if got := requestedHandleName(body); got != want {
			t.Errorf("requestedHandleName(%s) = %q", body, got)
		}
	}

	for raw, want := range map[string]int32{"0": 0, "9": 9} {
		r := raw
		if got, ok := parseArenaDeck(&r); !ok || got != want {
			t.Errorf("parseArenaDeck(%q)", raw)
		}
	}
	for _, raw := range []string{"", "10", "-1", "x", " 1", "1 "} {
		r := raw
		if _, ok := parseArenaDeck(&r); ok {
			t.Errorf("parseArenaDeck(%q) should fail", raw)
		}
	}
	if _, ok := parseArenaDeck(nil); ok {
		t.Error("parseArenaDeck(nil)")
	}
}

func TestDeckEditRename(t *testing.T) {
	newCache(t)
	d := newTestDB(t)
	insertPlayer(t, d, "u1")
	res := call(t, DeckEdit, `{`+login("u1")+`,"Ti62XfZK":[{"Z0Y4RoD7":"2","gKNfIZiA":"4","B5JQyV8j":"Ayaka"}],`+
		`"dX7S2Lc1":[{"edy7fq3L":"55","U9ABSYEp":"1","zsiAn9P1":"2","gr48vsdJ":"0","XuJL4pc5":"2"}]}`)
	if res.IsError() || res.SuccessJSON != "{}" {
		t.Fatalf("DeckEdit: %+v", res)
	}
	row := exec(t, d, "SELECT username, active_deck, active_arena_deck FROM user_info WHERE id = 'u1';").At(0)
	if row.String("username") != "Ayaka" || row.Int32("active_deck") != 2 || row.Int32("active_arena_deck") != 4 {
		t.Fatalf("user_info: %s %d %d", row.String("username"), row.Int32("active_deck"), row.Int32("active_arena_deck"))
	}
	call(t, DeckEdit, `{`+login("u1")+`,"Ti62XfZK":[{"Z0Y4RoD7":"1","gKNfIZiA":"x","B5JQyV8j":"<bad>"}]}`)
	row = exec(t, d, "SELECT username, active_deck, active_arena_deck FROM user_info WHERE id = 'u1';").At(0)
	if row.String("username") != "Ayaka" || row.Int32("active_deck") != 1 || row.Int32("active_arena_deck") != 4 {
		t.Fatalf("name rejected: %s %d %d", row.String("username"), row.Int32("active_deck"), row.Int32("active_arena_deck"))
	}
	if res := call(t, DeckEdit, `{"IKqx1Cn9":7}`); res.ErrorMsg != "Deserialization error" {
		t.Fatalf("read: %+v", res)
	}
}

func TestTrialDeck(t *testing.T) {
	req, err := readTrialDeckReq(`{"IKqx1Cn9":[{"h7eY3sAK":"u1"}],"x":{"y":[1]},"PnjQ49wK":[` +
		`{"zsiAn9P1":"0","edy7fq3L":"5","gr48vsdJ":"0","XuJL4pc5":"1","zz":1}]}`)
	if err != nil || req.loginInfo.UserID != "u1" || len(req.decks) != 1 ||
		req.decks[0] != (trialDeckRow{deckNum: "0", userUnitID: "5", memberType: "0", dispOrder: "1"}) {
		t.Fatalf("read: %+v %v", req, err)
	}
	// The fields are std::string: a number is a glaze error.
	if _, err := readTrialDeckReq(`{"PnjQ49wK":[{"zsiAn9P1":0}]}`); err == nil {
		t.Fatal("number accepted")
	}
	if got := writeTrialDeckResp(nil); got != `{"PnjQ49wK":[]}` {
		t.Fatalf("empty response: %s", got)
	}
	if got := writeTrialDeckResp([]trialDeckRow{{"0", "5", "0", "1"}, {"99", "6", "2", "5"}}); got !=
		`{"PnjQ49wK":[{"zsiAn9P1":"0","edy7fq3L":"5","gr48vsdJ":"0","XuJL4pc5":"1"},{"zsiAn9P1":"99","edy7fq3L":"6","gr48vsdJ":"2","XuJL4pc5":"5"}]}` {
		t.Fatalf("response: %s", got)
	}

	newCache(t)
	d := newTestDB(t)
	insertPlayer(t, d, "u1")
	u := exec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec)"+
		" VALUES ('u1', 10011, 1, 1, 1, 1, 1, 1) RETURNING user_unit_id;").At(0).String("user_unit_id")
	exec(t, d, "INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order) VALUES ('u1', $1, 1, 0, 0, 2);", u)
	exec(t, d, "INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order) VALUES ('u1', 0, 1, 0, 1, 0);")

	res := call(t, TrialDeckGet, `{`+login("u1")+`}`)
	if res.SuccessJSON != `{"PnjQ49wK":[{"zsiAn9P1":"0","edy7fq3L":"`+u+`","gr48vsdJ":"0","XuJL4pc5":"2"}]}` {
		t.Fatalf("seeded squad: %s", res.SuccessJSON)
	}
	res = call(t, TrialDeckEdit, `{`+login("u1")+`,"PnjQ49wK":[`+
		`{"zsiAn9P1":"99","edy7fq3L":"`+u+`","gr48vsdJ":"2","XuJL4pc5":"6"},`+
		`{"zsiAn9P1":"10","edy7fq3L":"`+u+`","gr48vsdJ":"1","XuJL4pc5":"32"},`+
		`{"zsiAn9P1":"3","edy7fq3L":"`+u+`","gr48vsdJ":"1","XuJL4pc5":"0"}]}`)
	if res.SuccessJSON != "{}" {
		t.Fatalf("TrialDeckEdit: %+v", res)
	}
	// Group 99 is replaced; the Trial Zone (no row sent) stays.
	res = call(t, TrialDeckGet, `{`+login("u1")+`}`)
	if res.SuccessJSON != `{"PnjQ49wK":[{"zsiAn9P1":"0","edy7fq3L":"`+u+`","gr48vsdJ":"0","XuJL4pc5":"2"},`+
		`{"zsiAn9P1":"99","edy7fq3L":"`+u+`","gr48vsdJ":"2","XuJL4pc5":"6"}]}` {
		t.Fatalf("reloaded: %s", res.SuccessJSON)
	}
	// A half-read body replaces nothing.
	if res := call(t, TrialDeckEdit, `{`+login("u1")+`,"PnjQ49wK":[{"zsiAn9P1":1}]}`); res.SuccessJSON != "{}" {
		t.Fatalf("read failed: %+v", res)
	}
}

func TestUnitMixHelpers(t *testing.T) {
	base := &packets.UnitMst{MaxLv: 40}
	if unitMixMixGold(40, []int32{1, 1}, base) != 2050 || unitMixMixGold(39, []int32{1, 1, 1, 1}, base) != 16000 ||
		unitMixMixGold(150, []int32{1}, nil) != 15100 || unitMixMixGold(3, nil, base) != 0 {
		t.Fatal("fusion price")
	}
	// lround: 25 * 0.25 = 6.25 -> 6; 5 * 0.25... (base at max level) -> rounded to nearest.
	if unitMixMixGold(1, []int32{0}, &packets.UnitMst{MaxLv: 1}) != 25 {
		t.Fatal("discount: 100 * 0.25")
	}

	c := newCache(t)
	setCacheField(t, c, "skillLevelMst", []packets.SkillLevelMst{
		{SkillID: 10012, LevelInfo: "1:1500:40|2:1500:45|12:1|3:1"},
		{SkillID: 77, LevelInfo: "x|y"},
	})
	for skill, want := range map[string]int32{"10012": 12, "77": 10, "0": 10, "abc": 10, "99": 10, "10012x": 12} {
		if got := unitMixSkillMaxLevel(skill); got != want {
			t.Errorf("unitMixSkillMaxLevel(%q) = %d", skill, got)
		}
	}

	pat := []packets.UnitExpPatternMst{
		{ID: 10, Lv: 1, NeedExp: 0}, {ID: 10, Lv: 2, NeedExp: 1000}, {ID: 10, Lv: 3, NeedExp: 2000},
		{ID: 20, Lv: 2, NeedExp: 5}, {ID: 10, Lv: 4, NeedExp: 3000},
	}
	// Rows of another pattern are skipped; the walk stops at the first level beyond
	// (break).
	if unitMixExpForLevel(pat, 10, 3) != 3000 || unitMixExpForLevel(pat, 10, 40) != 6000 ||
		unitMixLevelFromExp(pat, 10, 40, 2999) != 2 || unitMixLevelFromExp(pat, 10, 40, 3000) != 3 ||
		unitMixLevelFromExp(pat, 10, 2, 5000) != 2 {
		t.Fatalf("EXP curve: %d %d %d", unitMixExpForLevel(pat, 10, 3), unitMixExpForLevel(pat, 10, 40),
			unitMixLevelFromExp(pat, 10, 40, 3000))
	}
	if unitMixStatAtLevel(1000, 1390, 2, 40) != 1010 || unitMixStatAtLevel(1000, 1390, 40, 40) != 1390 {
		t.Fatal("stats curve")
	}

	b := &packets.UnitMst{Category: 10010}
	for _, tc := range []struct {
		mat  packets.UnitMst
		slot bool
		want int32
	}{
		{packets.UnitMst{ID: 10312, BurstLevelBoost: 1, Category: 10310}, false, 1},
		{packets.UnitMst{ID: 10522, BurstLevelBoost: 2, Category: 10520}, false, 2},
		{packets.UnitMst{ID: 10313, BurstLevelBoost: 5, Category: 10310}, false, 5},
		{packets.UnitMst{ID: 750004, BurstLevelBoost: 20, Category: 750000}, false, 20},
		{packets.UnitMst{ID: 1, BurstLevelBoost: 20, Category: 1}, false, 5},
		{packets.UnitMst{ID: 10013, Category: 10010}, false, 5},
		{packets.UnitMst{ID: 750003, Category: 750000}, false, 30},
	} {
		if got := unitMixMaterialSp(b, &tc.mat, tc.slot); got != tc.want {
			t.Errorf("unitMixMaterialSp(%d) = %d", int32(tc.mat.ID), got)
		}
	}

	if mstIDOf("10011_100") != 10011 || mstIDOf("x") != 0 || mstIDOf("") != 0 || mstIDOf("12ab") != 12 {
		t.Fatal("mstIDOf")
	}

	levels := unpackAbilities("1001:3/1002:x/1003/1004:5")
	if packAbilities(levels) != "1001:3/1004:5" {
		t.Fatalf("Parameters: %s", packAbilities(levels))
	}
	levels.Set("1002", 2)
	if packAbilities(levels) != "1001:3/1002:2/1004:5" || packAbilities(unpackAbilities("")) != "" {
		t.Fatal("packAbilities")
	}
}

// TestUnitMix checks a fusion verified by hand against UnitMix.cpp (EXP, imps, BB, second
// sphere slot, price, stats table), with only the success being rolled.
func TestUnitMix(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "unitMst", []packets.UnitMst{
		{ID: 10012, Rarity: 3, Cost: 4, Kind: 0, MaxLv: 40, Element: 1, SkillID: 10012, Category: 10010, ExpPatternID: 10,
			MinHp: 1000, MaxHp: 1390, MinAtk: 500, MaxAtk: 539, MinDef: 400, MaxDef: 439, MinRec: 300, MaxRec: 339,
			ParamMax: packets.I32ColonList{500, 200, 120, 120}},
		{ID: 40432, Rarity: 3, Cost: 12, Kind: 1, MaxLv: 1, Element: 4, Category: 40430},
		{ID: 10312, Rarity: 3, Cost: 1, Kind: 1, MaxLv: 1, Element: 1, Category: 10310, BurstLevelBoost: 1},
		{ID: 20302, Rarity: 3, Cost: 1, Kind: 1, MaxLv: 1, Element: 2, Category: 20300},
	})
	setCacheField(t, c, "skillLevelMst", []packets.SkillLevelMst{{SkillID: 10012, LevelInfo: "1:0:0|10:0:0"}})
	setCacheField(t, c, "unitTypeMst", []packets.UnitTypeMst{{UnitTypeID: 1, Unk1: packets.I32CommaList{0, 0},
		Unk2: packets.I32CommaList{0, 0}, Unk3: packets.I32CommaList{0, 0}, Unk4: packets.I32CommaList{0, 0}}})
	ini := c.InitializeResp()
	ini.ExpPattern = []packets.UnitExpPatternMst{
		{ID: 10, Lv: 1, NeedExp: 0}, {ID: 10, Lv: 2, NeedExp: 1000}, {ID: 10, Lv: 3, NeedExp: 2000}, {ID: 10, Lv: 4, NeedExp: 3000},
	}
	ini.Defines.UnitMixGreatExpRate = 1.5
	ini.Defines.UnitMixSuperExpRate = 2

	d := newTestDB(t)
	insertPlayer(t, d, "u1")
	unit := func(unitID int32, cols, vals string) string {
		return exec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec,"+
			" exp, total_exp, eqip_item_frame_id2"+cols+") VALUES ('u1', $1, 1, 1, 1000, 500, 400, 300, 0, 0, -1"+vals+")"+
			" RETURNING user_unit_id;", unitID).At(0).String("user_unit_id")
	}
	base := unit(10012, ", bb_id, bb_lvl", ", '10012', 1")
	imp, frog, sphere := unit(40432, "", ""), unit(10312, "", ""), unit(20302, "", "")

	// A single roll: the success (RandomUInt(1, 100)); no material rolls a BB.
	util.SeedRandomEngine(42)
	roll := util.UniformInt(util.NewMT19937SeedSeq(util.NewSeedSeq(42)), uint32(1), uint32(100))
	res := call(t, UnitMix, `{`+login("u1")+`,"Km35HAXv":[{"edy7fq3L":"`+base+`","mnZ5K4Ii":"1"},`+
		`{"edy7fq3L":"`+imp+`","mnZ5K4Ii":"2"},{"edy7fq3L":"`+frog+`","mnZ5K4Ii":"2"},{"edy7fq3L":"`+sphere+`","mnZ5K4Ii":"2"}],`+
		`"mCE3rUu5":[{"Rs7bCE3t":"1"}]}`)
	if res.IsError() {
		t.Fatalf("UnitMix: %+v", res)
	}
	var resp packets.UnitMixResp
	if err := packets.Unmarshal([]byte(res.SuccessJSON), &resp); err != nil {
		t.Fatal(err)
	}
	r := resp.OpeResult[0]

	// EXP: imp 24 + 500; Burst Frog (2 + 500) * 1.5 = 753 (same element); Sphere Frog 502.
	gained, success, level, exp := int32(1779), int32(0), int32(2), int32(779)
	switch {
	case roll <= 2: // super, x2
		gained, success, level, exp = 3558, 2, 3, 558
	case roll <= 12: // great, x1.5: 2668.5 rounded away from zero
		gained, success, level, exp = 2669, 1, 2, 1669
	}
	if int32(r.Exp) != gained || int32(r.SuccessType) != success || int32(r.AfterLv) != level || int32(r.AfterExp) != exp ||
		int32(r.BeforeLv) != 1 || int32(r.Zel) != 600 || int32(r.BeforeSkillLv) != 1 || int32(r.AfterSkillLv) != 2 ||
		int32(r.BeforeEqpFrameId2) != -1 || int32(r.AfterEqpFrameId2) != 0 || r.UnitID != "10012" || r.UserUnitID != base {
		t.Fatalf("result (roll %d): %+v", roll, r)
	}
	var rows []string
	for lv := int32(1); lv <= level; lv++ {
		rows = append(rows, itoa(lv)+":"+itoa(1000+10*(lv-1))+":"+itoa(500+lv-1)+":"+itoa(400+lv-1)+":"+itoa(300+lv-1))
	}
	if r.LvupStatus != strings.Join(rows, ",") || r.ParamUpState == nil ||
		*r.ParamUpState != itoa(level)+":"+itoa(1050+10*(level-1))+":"+itoa(500+level-1)+":"+itoa(400+level-1)+":"+itoa(300+level-1) {
		t.Fatalf("stats table: %q / %v", r.LvupStatus, *r.ParamUpState)
	}
	row := exec(t, d, "SELECT unit_lvl, exp, total_exp, ext_hp, bb_lvl, sphere_ext, eqip_item_frame_id2, base_hp FROM user_units"+
		" WHERE user_unit_id = $1;", base).At(0)
	if row.Int32("unit_lvl") != level || row.Int32("exp") != exp || row.Int32("total_exp") != gained ||
		row.Int32("ext_hp") != 50 || row.Int32("bb_lvl") != 2 || row.Int32("sphere_ext") != 1 ||
		row.Int32("eqip_item_frame_id2") != 0 || row.Int32("base_hp") != 1000+10*(level-1) {
		t.Fatal("fused unit")
	}
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM user_units WHERE user_id = 'u1';").At(0).Int32("n"); n != 1 {
		t.Fatalf("materials consumed: %d", n)
	}
	if z := exec(t, d, "SELECT zel FROM user_info WHERE id = 'u1';").At(0).Int64("zel"); z != 100000-600 {
		t.Fatalf("zel: %d", z)
	}
	var generic map[string]any
	if err := json.Unmarshal([]byte(res.SuccessJSON), &generic); err != nil || generic["xZH6EIQ7"] == nil {
		t.Fatalf("complete reinforcement lists expected: %v", err)
	}

	// Rejection: base named as a material, foreign material, insufficient Zel.
	if res := call(t, UnitMix, `{`+login("u1")+`,"Km35HAXv":[{"edy7fq3L":"`+base+`","mnZ5K4Ii":"1"},{"edy7fq3L":"`+base+`","mnZ5K4Ii":"2"}]}`); res.ErrorMsg != "Invalid fusion materials" {
		t.Fatalf("base as material: %+v", res)
	}
	if res := call(t, UnitMix, `{`+login("u1")+`,"Km35HAXv":[{"edy7fq3L":"`+base+`","mnZ5K4Ii":"1"},{"edy7fq3L":"999","mnZ5K4Ii":"2"}]}`); res.ErrorMsg != "Fusion material not owned" {
		t.Fatalf("foreign material: %+v", res)
	}
	exec(t, d, "UPDATE user_info SET zel = 10 WHERE id = 'u1';")
	other := unit(40432, "", "")
	if res := call(t, UnitMix, `{`+login("u1")+`,"Km35HAXv":[{"edy7fq3L":"`+base+`","mnZ5K4Ii":"1"},{"edy7fq3L":"`+other+`","mnZ5K4Ii":"2"}]}`); !res.ReturnHome || res.ErrorMsg != "You do not have enough Zel for this fusion." {
		t.Fatalf("Zel insuffisant: %+v", res)
	}
}

// Intended deviation (E13): a Void Tablet with nothing to take returns without giving
// anything (no EXP, no price); only the one that takes the base's Elgif skill counts. The
// C++ also counted the returned tablet: endless EXP and SP with a single tablet.
func TestUnitMixVoidTablet(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "unitMst", []packets.UnitMst{
		{ID: 10012, Rarity: 3, Cost: 4, Kind: 0, MaxLv: 40, Element: 1, SkillID: 10012, Category: 10010, ExpPatternID: 10,
			MinHp: 1000, MaxHp: 1390, MinAtk: 500, MaxAtk: 539, MinDef: 400, MaxDef: 439, MinRec: 300, MaxRec: 339,
			ParamMax: packets.I32ColonList{500, 200, 120, 120}},
		{ID: packets.I32Str(gme.KVoidTabletUnitID), Rarity: 3, Cost: 5, Kind: 1, MaxLv: 1, Element: 2, Category: 60810},
	})
	setCacheField(t, c, "skillLevelMst", []packets.SkillLevelMst{{SkillID: 10012, LevelInfo: "1:0:0|10:0:0"}})
	setCacheField(t, c, "unitTypeMst", []packets.UnitTypeMst{{UnitTypeID: 1, Unk1: packets.I32CommaList{0, 0},
		Unk2: packets.I32CommaList{0, 0}, Unk3: packets.I32CommaList{0, 0}, Unk4: packets.I32CommaList{0, 0}}})
	ini := c.InitializeResp()
	ini.ExpPattern = []packets.UnitExpPatternMst{{ID: 10, Lv: 1, NeedExp: 0}, {ID: 10, Lv: 2, NeedExp: 100000}}
	ini.Defines.UnitMixGreatExpRate = 1.5
	ini.Defines.UnitMixSuperExpRate = 2

	d := newTestDB(t)
	insertPlayer(t, d, "u1")
	unit := func(unitID int32) string {
		return exec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec,"+
			" exp, total_exp, eqip_item_frame_id2, bb_id, bb_lvl) VALUES ('u1', $1, 1, 1, 1000, 500, 400, 300, 0, 0, -1, '10012', 1)"+
			" RETURNING user_unit_id;", unitID).At(0).String("user_unit_id")
	}
	mix := func(base string, mats ...string) packets.UnitOpeResult {
		t.Helper()
		body := `{` + login("u1") + `,"Km35HAXv":[{"edy7fq3L":"` + base + `","mnZ5K4Ii":"1"}`
		for _, m := range mats {
			body += `,{"edy7fq3L":"` + m + `","mnZ5K4Ii":"2"}`
		}
		res := call(t, UnitMix, body+`],"mCE3rUu5":[{"Rs7bCE3t":"1"}]}`)
		var resp packets.UnitMixResp
		if res.IsError() || packets.Unmarshal([]byte(res.SuccessJSON), &resp) != nil || len(resp.OpeResult) != 1 {
			t.Fatalf("UnitMix: %+v", res)
		}
		return resp.OpeResult[0]
	}
	zel := func() int64 { return exec(t, d, "SELECT zel FROM user_info WHERE id = 'u1';").At(0).Int64("zel") }
	presents := func(target int32) int64 {
		return exec(t, d, "SELECT COALESCE(SUM(target_cnt), 0) AS n FROM user_presents WHERE user_id = 'u1'"+
			" AND present_type = 6 AND target_id = $1;", itoa(target)).At(0).Int64("n")
	}

	// 1. Base without an Elgif skill: the tablet returns, with no EXP or price.
	base := unit(10012)
	before := zel()
	if r := mix(base, unit(gme.KVoidTabletUnitID)); int32(r.Exp) != 0 || int32(r.Zel) != 0 {
		t.Fatalf("returned tablet: EXP %d, price %d (expected 0 and 0)", int32(r.Exp), int32(r.Zel))
	}
	if zel() != before || presents(gme.KVoidTabletUnitID) != 1 {
		t.Fatalf("zel %d (before %d), returned tablets %d", zel(), before, presents(gme.KVoidTabletUnitID))
	}
	if total := exec(t, d, "SELECT total_exp FROM user_units WHERE user_unit_id = $1;", base).At(0).Int32("total_exp"); total != 0 {
		t.Fatalf("EXP of the base: %d", total)
	}

	// 2. Base with an Elgif skill and two tablets: the first takes it and counts
	//    (5 x 2 + 500 = 510 EXP, up to the success multiplier), the second returns.
	exec(t, d, "UPDATE user_units SET extra_passive_skill_id2 = 7 WHERE user_unit_id = $1;", base)
	util.SeedRandomEngine(42)
	roll := util.UniformInt(util.NewMT19937SeedSeq(util.NewSeedSeq(42)), uint32(1), uint32(100))
	want := int32(510)
	switch {
	case roll <= 2:
		want = 1020
	case roll <= 12:
		want = 765
	}
	r := mix(base, unit(gme.KVoidTabletUnitID), unit(gme.KVoidTabletUnitID))
	if int32(r.Exp) != want {
		t.Fatalf("one tablet taken, one returned: EXP %d, expected %d (roll %d)", int32(r.Exp), want, roll)
	}
	if presents(gme.KVoidTabletUnitID) != 2 || presents(gme.KElgifUnitID) != 1 {
		t.Fatalf("gifts: %d tablets, %d Elgif", presents(gme.KVoidTabletUnitID), presents(gme.KElgifUnitID))
	}
}

// Intended deviation (E40): only an Elgif passes its skill on through fusion. A unit written
// before the fix with a test skill (Marksman Lario from the Level Up Campaign, 2) does not
// pass it on to the base; the Elgif does.
func TestUnitMixCarriedSkillElgifOnly(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "unitMst", []packets.UnitMst{
		{ID: 10012, Rarity: 3, Cost: 4, Kind: 0, MaxLv: 40, Element: 1, SkillID: 10012, Category: 10010, ExpPatternID: 10,
			MinHp: 1000, MaxHp: 1390, MinAtk: 500, MaxAtk: 539, MinDef: 400, MaxDef: 439, MinRec: 300, MaxRec: 339,
			ParamMax: packets.I32ColonList{500, 200, 120, 120}},
		{ID: 30022, Rarity: 3, Cost: 5, Kind: 0, MaxLv: 40, Element: 3, Category: 30020},
		{ID: packets.I32Str(gme.KElgifUnitID), Rarity: 3, Cost: 5, Kind: 1, MaxLv: 1, Element: 5, Category: 50790},
	})
	setCacheField(t, c, "skillLevelMst", []packets.SkillLevelMst{{SkillID: 10012, LevelInfo: "1:0:0|10:0:0"}})
	setCacheField(t, c, "unitTypeMst", []packets.UnitTypeMst{{UnitTypeID: 1, Unk1: packets.I32CommaList{0, 0},
		Unk2: packets.I32CommaList{0, 0}, Unk3: packets.I32CommaList{0, 0}, Unk4: packets.I32CommaList{0, 0}}})
	ini := c.InitializeResp()
	ini.ExpPattern = []packets.UnitExpPatternMst{{ID: 10, Lv: 1, NeedExp: 0}, {ID: 10, Lv: 2, NeedExp: 100000}}
	ini.Defines.UnitMixGreatExpRate = 1.5
	ini.Defines.UnitMixSuperExpRate = 2

	d := newTestDB(t)
	insertPlayer(t, d, "u1")
	unit := func(unitID int32, carried int32) string {
		return exec(t, d, "INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec,"+
			" exp, total_exp, eqip_item_frame_id2, bb_id, bb_lvl, add_extra_passive_skill_id) VALUES ('u1', $1, 1, 1, 1000, 500, 400, 300, 0, 0, -1, '10012', 1, $2)"+
			" RETURNING user_unit_id;", unitID, carried).At(0).String("user_unit_id")
	}
	mix := func(base string, mats ...string) {
		t.Helper()
		body := `{` + login("u1") + `,"Km35HAXv":[{"edy7fq3L":"` + base + `","mnZ5K4Ii":"1"}`
		for _, m := range mats {
			body += `,{"edy7fq3L":"` + m + `","mnZ5K4Ii":"2"}`
		}
		if res := call(t, UnitMix, body+`],"mCE3rUu5":[{"Rs7bCE3t":"1"}]}`); res.IsError() {
			t.Fatalf("UnitMix: %+v", res)
		}
	}
	received := func(base string) int32 {
		return exec(t, d, "SELECT extra_passive_skill_id2 FROM user_units WHERE user_unit_id = $1;", base).At(0).Int32("extra_passive_skill_id2")
	}

	base := unit(10012, 0)
	mix(base, unit(30022, 2))
	if got := received(base); got != 0 {
		t.Fatalf("Lario before the fix: the base received skill %d", got)
	}
	mix(base, unit(gme.KElgifUnitID, 1013400))
	if got := received(base); got != 1013400 {
		t.Fatalf("Elgif: the base received %d, expected 1013400", got)
	}
}

// loadJournal installs a one-mission Journal (squad_up: a squad of 5) for the duration of
// the test, then an empty Journal.
func loadJournal(t *testing.T) {
	t.Helper()
	write := func(tasks string) string {
		dir := t.TempDir()
		body := `{"tasks":[` + tasks + `],"milestones":[]}`
		if err := os.WriteFile(filepath.Join(dir, "summoner_journal.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	ginventory.LoadSummonerJournalArchive(write(`{"task_id":"1","key":"squad_up","name":"Squad Up",` +
		`"instructions":"x","points":5,"target":5,"target_screen":1,"tracked":true,"present_type":3,` +
		`"target_id":0,"target_cnt":1000,"reward_note":"1000x Zel","substituted":false}`))
	empty := write("")
	t.Cleanup(func() { ginventory.LoadSummonerJournalArchive(empty) })
}

// Intended deviation (E10): each Journal mission is validated only once per request. The
// C++ validated every piece of "1,1,1,…" (about thirty queries each).
func TestJournalTaskRewardsJudgedOnce(t *testing.T) {
	newCache(t)
	d := newTestDB(t)
	insertPlayer(t, d, "u1")
	loadJournal(t)
	var logs cachetest.Logs
	gme.SetLogger(logs.Logger())
	t.Cleanup(func() { gme.SetLogger(quiet) })

	ids := strings.Repeat("1,", 20000) + strings.Repeat("x,", 1000) + "1"
	res := call(t, SummonerJournalTaskRewards, `{`+login("u1")+`,"da38tRai":[{"23DaiBpe":"`+ids+`"}]}`)
	if res.IsError() {
		t.Fatalf("claim: %+v", res)
	}
	judged, unknown := 0, 0
	for _, m := range logs.Messages() {
		if strings.Contains(m, "refusing claim of 'squad_up'") {
			judged++
		}
		if strings.Contains(m, "unknown task_id") {
			unknown++
		}
	}
	// A single incomplete squad: rejected once; unknown "x", once.
	if judged != 1 || unknown != 1 {
		t.Fatalf("%d validations of squad_up, %d unknown ids logged (1 and 1 expected)", judged, unknown)
	}
}
