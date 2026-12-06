package inventory

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"bfserver/internal/cache"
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

func login(userID string) string {
	return `"IKqx1Cn9":[{"h7eY3sAK":"` + userID + `","iN7buP2h":"g-` + userID + `","iN7buP1i":"tok-` + userID + `"}]`
}

func insertPlayer(t *testing.T, d db.Database, userID string) {
	t.Helper()
	exec(t, d, "INSERT INTO gumi_live_users (id, token_hash) VALUES ($1, $2);", "g-"+userID, account.Sha256Hex("tok-"+userID))
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, tutorial_end_flag, karma, gems)"+
		" VALUES ($1, $2, '', 'x', 1, 1, 100, 10);", userID, "g-"+userID)
}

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

// stock returns the quantity of an item, -1 without a row.
func stock(t *testing.T, d db.Database, itemID int32) int64 {
	t.Helper()
	rows := exec(t, d, "SELECT item_num FROM user_items WHERE user_id = 'u1' AND item_id = $1;", itemID)
	if rows.Empty() {
		return -1
	}
	return rows.At(0).Int64("item_num")
}

// TestItemMix checks ItemMix.cpp by hand, including the null entries that
// std::map::operator[] creates (recipe capped at 0 crafts).
func TestItemMix(t *testing.T) {
	c := newCache(t)
	ini := c.InitializeResp()
	ini.TownFacility = []packets.TownFacilityMst{{ID: 2, NeedMissionID: 0}, {ID: 1, NeedMissionID: 21}}
	ini.TownFacilityLv = []packets.TownFacilityLvMst{
		{ID: 2, Lv: 1, ReleaseReceipe: packets.I32CommaList{1009, 8229}},
		{ID: 1, Lv: 1, ReleaseReceipe: packets.I32CommaList{9000}},
	}
	ini.Receipe = []packets.ReceipeMst{
		{ID: 1009, ItemID: 20000, ItemCount: 1, Karma: 0, Materials: "10000:1,10300:1", RequiredMaterialAmount: -1},
		{ID: 8229, ItemID: 30500, ItemCount: 1, Karma: 10, Materials: "10400:1", RequiredMaterialAmount: 1},
		{ID: 9000, ItemID: 30600, ItemCount: 1, Materials: "10400:1", RequiredMaterialAmount: -1},
	}
	setCacheField(t, c, "itemMst", []packets.ItemMst{{ID: 20000}, {ID: 30500, SphereType: 2}})

	d := newTestDB(t)
	insertPlayer(t, d, "u1")
	exec(t, d, "INSERT INTO user_town_facilities (user_id, facility_id, lv) VALUES ('u1', 2, 1), ('u1', 1, 1);")
	for _, it := range [][2]int32{{10000, 3}, {10300, 1}, {10400, 5}, {30500, 1}, {77777, 0}} {
		exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('u1', $1, $2);", it[0], it[1])
	}

	res := call(t, ItemMix, `{`+login("u1")+`,"JTf2jY5o":[{"4HqhTf3a":"1009:2,8229:1,9000:1,4242:1"}]}`)
	if res.IsError() || res.SuccessJSON != "{}" {
		t.Fatalf("ItemMix: %+v", res)
	}
	// 1009: a single craft (a single Green Drop). 8229: capped (the copy is held), 0 crafts,
	// but its null entries still write. 9000: locked facility (mission 21). 4242: unknown.
	for item, want := range map[int32]int64{10000: 2, 10300: -1, 77777: -1, 10400: 5, 20000: 1, 30500: 1} {
		if got := stock(t, d, item); got != want {
			t.Errorf("item %d: %d, expected %d", item, got, want)
		}
	}
	crafts := exec(t, d, "SELECT recipe_id, craft_count FROM user_recipe_crafts WHERE user_id = 'u1' ORDER BY recipe_id;")
	if crafts.Len() != 2 || crafts.At(0).Int32("craft_count") != 1 || crafts.At(1).Int32("recipe_id") != 8229 ||
		crafts.At(1).Int32("craft_count") != 0 {
		t.Fatalf("user_recipe_crafts: %d rows", crafts.Len())
	}
	if k := exec(t, d, "SELECT karma FROM user_info WHERE id = 'u1';").At(0).Int64("karma"); k != 100 {
		t.Fatalf("karma: %d", k)
	}
	arch := exec(t, d, "SELECT item_mix_cnt, item_mix_elem_cnt, sphere_mix_cnt FROM user_team_archive WHERE user_id = 'u1';").At(0)
	if arch.Int32("item_mix_cnt") != 1 || arch.Int32("item_mix_elem_cnt") != 2 || arch.Int32("sphere_mix_cnt") != 0 {
		t.Fatal("trophies")
	}

	// Nothing craftable: {} and nothing written.
	if res := call(t, ItemMix, `{`+login("u1")+`,"JTf2jY5o":[{"4HqhTf3a":"4242:1"}]}`); res.SuccessJSON != "{}" {
		t.Fatalf("no crafting: %+v", res)
	}
	for body, want := range map[string]string{
		`{` + login("u1") + `,"JTf2jY5o":[{"4HqhTf3a":"1009:0"}]}`: "Invalid synthesis recipe/count list",
		`{` + login("u1") + `,"JTf2jY5o":7}`:                       "Invalid synthesis request",
	} {
		if res := call(t, ItemMix, body); res.ErrorMsg != want || res.ReturnHome {
			t.Errorf("%s: %+v", body, res)
		}
	}
}

func TestItemEdit(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "itemMst", []packets.ItemMst{
		{ID: 20000, MaxEquipped: 10}, {ID: 120000, MaxEquipped: 1}, {ID: 10000, MaxEquipped: 0},
	})
	d := newTestDB(t)
	insertPlayer(t, d, "u1")
	exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('u1', 20000, 10), ('u1', 120000, 2);")

	edit := func(bar, bonus string) {
		t.Helper()
		if res := call(t, ItemEdit, `{`+login("u1")+`,"71U5wzhI":`+bar+`,"nAligJSQ":`+bonus+`}`); res.SuccessJSON != "{}" {
			t.Fatalf("ItemEdit: %+v", res)
		}
	}
	slots := func(table string) [][3]int32 {
		var out [][3]int32
		for _, r := range exec(t, d, "SELECT disp_order, item_id, item_num FROM "+table+" WHERE user_id = 'u1' ORDER BY disp_order;").Rows() {
			out = append(out, [3]int32{r.Int32("disp_order"), r.Int32("item_id"), r.Int32("item_num")})
		}
		return out
	}

	// What the bars gain leaves the item storage.
	edit(`[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"5"},{"kixHbe54":"0","XuJL4pc5":"1","wgV86x1q":"0"}]`,
		`[{"kixHbe54":"120000","XuJL4pc5":"0","wgV86x1q":"1"}]`)
	if stock(t, d, 20000) != 5 || stock(t, d, 120000) != 1 ||
		!slices.Equal(slots("user_equip_items"), [][3]int32{{0, 20000, 5}}) ||
		!slices.Equal(slots("user_equip_bonus_items"), [][3]int32{{0, 120000, 1}}) {
		t.Fatalf("first bar: %d %d %v", stock(t, d, 20000), stock(t, d, 120000), slots("user_equip_items"))
	}

	// What they lose returns there (addUserItem).
	edit(`[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"2"},{"kixHbe54":"20000","XuJL4pc5":"1","wgV86x1q":"1"}]`, `[]`)
	if stock(t, d, 20000) != 7 || stock(t, d, 120000) != 2 || len(slots("user_equip_bonus_items")) != 0 ||
		!slices.Equal(slots("user_equip_items"), [][3]int32{{0, 20000, 2}, {1, 20000, 1}}) {
		t.Fatalf("second bar: %d %d %v", stock(t, d, 20000), stock(t, d, 120000), slots("user_equip_items"))
	}

	// Rejection, nothing changes: item not carriable, repeated slot, beyond the cap, more
	// than the item storage.
	for _, bar := range []string{
		`[{"kixHbe54":"10000","XuJL4pc5":"0","wgV86x1q":"1"}]`,
		`[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"1"},{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"1"}]`,
		`[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"11"}]`,
		`[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"10"},{"kixHbe54":"20000","XuJL4pc5":"1","wgV86x1q":"10"}]`,
		`[{"kixHbe54":"55555","XuJL4pc5":"0","wgV86x1q":"1"}]`,
	} {
		edit(bar, `[]`)
		if stock(t, d, 20000) != 7 || !slices.Equal(slots("user_equip_items"), [][3]int32{{0, 20000, 2}, {1, 20000, 1}}) {
			t.Fatalf("rejected %s: %d %v", bar, stock(t, d, 20000), slots("user_equip_items"))
		}
	}
	// A failed read does not empty the bar.
	if res := call(t, ItemEdit, `{`+login("u1")+`,"71U5wzhI":{}}`); res.SuccessJSON != "{}" || len(slots("user_equip_items")) != 2 {
		t.Fatalf("read failed: %+v", res)
	}
}

// Intended deviation (E22): a bar with positions outside 0..199, or with more than 20
// occupied positions, is rejected entirely (nothing changes). The C++ accepted 300 slots.
func TestItemEditBarBounds(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "itemMst", []packets.ItemMst{{ID: 20000, MaxEquipped: 10}})
	d := newTestDB(t)
	insertPlayer(t, d, "u1")
	exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('u1', 20000, 1000);")
	edit := func(bar string) int64 {
		t.Helper()
		if res := call(t, ItemEdit, `{`+login("u1")+`,"71U5wzhI":`+bar+`,"nAligJSQ":[]}`); res.SuccessJSON != "{}" {
			t.Fatalf("ItemEdit: %+v", res)
		}
		return exec(t, d, "SELECT COUNT(*) AS n FROM user_equip_items WHERE user_id = 'u1';").At(0).Int64("n")
	}
	slot := func(place int) string {
		return `{"kixHbe54":"20000","XuJL4pc5":"` + strconv.Itoa(place) + `","wgV86x1q":"1"}`
	}
	bar := func(places ...int) string {
		var parts []string
		for _, p := range places {
			parts = append(parts, slot(p))
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	many := func(n int) string {
		places := make([]int, n)
		for i := range places {
			places[i] = i
		}
		return bar(places...)
	}

	if n := edit(bar(0, 1, 100, 199)); n != 4 {
		t.Fatalf("two series: %d slots", n)
	}
	for _, refused := range []string{bar(-1), bar(200), bar(0, 5000), many(21), many(300)} {
		if n := edit(refused); n != 4 {
			t.Fatalf("bar %.60s… accepted: %d slots", refused, n)
		}
	}
	if n := edit(many(20)); n != 20 {
		t.Fatalf("20 places: %d", n)
	}
}

func TestSphereFields(t *testing.T) {
	if got := sphereSplitKeepEmpty("0:0:1000::", ':'); !slices.Equal(got, []string{"0", "0", "1000", "", ""}) {
		t.Fatalf("split: %q", got)
	}
	for token, want := range map[string]int64{"": 0, "-1": -1, "42": 42} {
		if v, ok := sphereParseField(token); !ok || v != want {
			t.Errorf("parseField(%q)", token)
		}
	}
	for _, token := range []string{"x", "1x", "+1", " 1"} {
		if _, ok := sphereParseField(token); ok {
			t.Errorf("parseField(%q) should fail", token)
		}
	}

	c := newCache(t)
	c.InitializeResp().ExtraPassiveSkills = []packets.ExtraPassiveSkillMst{
		{ID: 1, ProcessID: "5,1@99,2"}, {ID: 2, ProcessID: "98@x"}, {ID: 3, ProcessID: "99"},
	}
	for skill, want := range map[int64]bool{1: true, 2: false, 3: true, 0: false, 4: false} {
		if liftsSphereTypeRule(skill) != want {
			t.Errorf("liftsSphereTypeRule(%d)", skill)
		}
	}

	// Bundles rejected before any database read (not even the identity).
	for _, packed := range []string{"1:2:3", "a:0:5:0:0", "0:0:0:1:2", "0:0:5:0:0,0:0:5:0:0", "0:0:5:-3:0", "0:0:4294967296:0:0"} {
		if res := call(t, ItemSphereEqp, `{"wx1ZLFj9":[{"a2utCvs8":"`+packed+`"}]}`); res.SuccessJSON != "{}" {
			t.Errorf("%s: %+v", packed, res)
		}
	}
}

func TestShopUseAndTown(t *testing.T) {
	c := newCache(t)
	ini := c.InitializeResp()
	ini.Defines.UnitBoxExtCount = 1
	ini.Defines.MaxUnitCount = 4000
	ini.Defines.ItemBoxExtCount = 1
	ini.Defines.MaxWarehouseCount = 3200
	ini.Progression = []packets.UserLevelMst{{Level: 1, Energy: 15, FriendCount: 10, AddFriendCount: 5}}
	ini.Defines.FriendExtCount = 1
	d := newTestDB(t)
	insertPlayer(t, d, "u1")

	shop := func(node string) handlers.HandleResult {
		t.Helper()
		return call(t, ShopUse, `{`+login("u1")+`,"32ibWjFG":[`+node+`]}`)
	}
	if res := shop(`{"60IsqxDt":"6","03UGMHxF":"1"}`); res.SuccessJSON != "{}" {
		t.Fatalf("unknown type: %+v", res)
	}
	res := shop(`{"60IsqxDt":"2","03UGMHxF":"9","5gXxT7LZ":"10"}`)
	var resp packets.ShopUseResp
	if err := packets.Unmarshal([]byte(res.SuccessJSON), &resp); err != nil {
		t.Fatal(err)
	}
	row := exec(t, d, "SELECT gems, max_unit_count, max_friend_count FROM user_info WHERE id = 'u1';").At(0)
	// Two steps of 5 places, 20 granted each, at the server's price (2), not the client's.
	if row.Int32("gems") != 8 || row.Int32("max_unit_count") != 40 || int32(resp.TeamInfo.MaxUnitCount) != 40 {
		t.Fatalf("unit box: %d %d", row.Int32("gems"), row.Int32("max_unit_count"))
	}
	shop(`{"60IsqxDt":"2","03UGMHxF":"1","5gXxT7LZ":"7"}`) // not a multiple of 5: rejected
	shop(`{"60IsqxDt":"7","03UGMHxF":"1","5gXxT7LZ":"5"}`) // 5 friend places (add_friend_count 5)
	shop(`{"60IsqxDt":"7","03UGMHxF":"1","5gXxT7LZ":"5"}`) // beyond: rejected
	row = exec(t, d, "SELECT gems, max_unit_count, max_friend_count FROM user_info WHERE id = 'u1';").At(0)
	if row.Int32("gems") != 7 || row.Int32("max_unit_count") != 40 || row.Int32("max_friend_count") != 5 {
		t.Fatalf("friends: %d %d %d", row.Int32("gems"), row.Int32("max_unit_count"), row.Int32("max_friend_count"))
	}
	if res := shop(`{"60IsqxDt":"12","03UGMHxF":"1","9i2xhMaJ":"3"}`); res.ErrorMsg != "Invalid gender" {
		t.Fatalf("invalid gender: %+v", res)
	}

	// TownFacilityUpdate: karma paid within the balance (100), levels and accumulated karma
	// saved.
	res = call(t, TownFacilityUpdate, `{`+login("u1")+`,"EuY6L7AX":[{"HTVh8a65":"150"}],`+
		`"YRgx49WG":[{"y9ET7Aub":"2","D9wXQI2V":"3","HTVh8a65":"-5"}],"yj46Q2xw":[{"un80kW9Y":"1","D9wXQI2V":"2","HTVh8a65":"7"}]}`)
	if res.IsError() {
		t.Fatalf("TownFacilityUpdate: %+v", res)
	}
	if k := exec(t, d, "SELECT karma FROM user_info WHERE id = 'u1';").At(0).Int64("karma"); k != 0 {
		t.Fatalf("karma: %d", k)
	}
	if f := exec(t, d, "SELECT lv, karma FROM user_town_facilities WHERE user_id = 'u1' AND facility_id = 2;").At(0); f.Int32("lv") != 3 || f.Int32("karma") != 0 {
		t.Fatal("installation")
	}
	if l := exec(t, d, "SELECT lv, karma FROM user_town_locations WHERE user_id = 'u1' AND location_id = 1;").At(0); l.Int32("lv") != 2 || l.Int32("karma") != 7 {
		t.Fatal("tile")
	}
	if u := exec(t, d, "SELECT karma_use FROM user_team_archive WHERE user_id = 'u1';").At(0).Int64("karma_use"); u != 100 {
		t.Fatalf("karma_use: %d", u)
	}
	if res := call(t, TownUpdate, `{`+login("u1")+`,"EuY6L7AX":[{"0mRaAo39":"","LzKDI2i7":""}]}`); res.SuccessJSON != "{}" {
		t.Fatalf("TownUpdate: %+v", res)
	}
}
