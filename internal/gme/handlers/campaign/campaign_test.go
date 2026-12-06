package campaign

// Tests of the Grand Quest handlers: items, run end and payment, Serial Code screen
// codes. Fresh migrated SQLite database, cases checked by hand against the
// C++ server.

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"reflect"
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
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, tutorial_end_flag, zel, karma, gems)"+
		" VALUES ($1, $2, '', 'Test', 1, 1, 1000, 100, 5);", userID, "g-"+userID)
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

func TestCampaignItemEdit(t *testing.T) {
	newCache(t)
	d := newTestDB(t)
	insertPlayer(t, d, "alice")
	exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('alice', 20000, 3);")
	exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('alice', 10300, 1);")
	num := func(id int) int64 {
		return exec(t, d, "SELECT item_num FROM user_items WHERE user_id = 'alice' AND item_id = $1;", int64(id)).At(0).Int64("item_num")
	}

	// The list takes 2 x 20000 and 2 x 10300; the stock has only one 10300: it is taken,
	// the stack stays at 0, and the reserve keeps only one (intended deviation E2; the
	// C++ server kept two).
	res := call(t, CampaignItemEdit, "{"+login("alice")+
		`,"Ckf3Zx7E":[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"2"},{"kixHbe54":"0","XuJL4pc5":"1","wgV86x1q":"4"}]`+
		`,"5EByfWJ4":[{"kixHbe54":"10300","XuJL4pc5":"0","wgV86x1q":"2"}]}`)
	if res.SuccessJSON != "{}" || num(20000) != 1 || num(10300) != 0 {
		t.Fatalf("taken: %+v, 20000 %d, 10300 %d", res, num(20000), num(10300))
	}
	state := exec(t, d, "SELECT eqp_items, rsv_items FROM user_campaign_state WHERE user_id = 'alice';").At(0)
	if state.String("eqp_items") != `[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"2"}]` ||
		state.String("rsv_items") != `[{"kixHbe54":"10300","XuJL4pc5":"0","wgV86x1q":"1"}]` {
		t.Fatalf("list: %s / %s", state.String("eqp_items"), state.String("rsv_items"))
	}
	// Give back: 20000 x1 only, 10300 given back in full, i.e. the copy taken (the C++
	// server gave back two: one created).
	call(t, CampaignItemEdit, "{"+login("alice")+`,"Ckf3Zx7E":[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"1"}]}`)
	if num(20000) != 2 || num(10300) != 1 {
		t.Fatalf("returned: 20000 %d, 10300 %d", num(20000), num(10300))
	}

	// CampaignStart reloads the list and opens the run.
	res = call(t, CampaignStart, "{"+login("alice")+"}")
	var start packets.CampaignStartResp
	if err := packets.Unmarshal([]byte(res.SuccessJSON), &start); err != nil || len(start.EqpItems) != 1 ||
		start.EqpItems[0].ItemNum != 1 || len(start.MissionDecks) != 10 || len(start.RsvItems) != 0 {
		t.Fatalf("CampaignStart: %s, %v", res.SuccessJSON, err)
	}
	if exec(t, d, "SELECT run_open FROM user_campaign_state WHERE user_id = 'alice';").At(0).Int32("run_open") != 1 {
		t.Fatal("the run is not open")
	}
}

// Intended deviation (E2): the Grand Quest item lists no longer create items. The
// C++ server stored the client's list (CampaignItemEdit without stock, CampaignSave,
// CampaignEnd) then returned the difference to item storage: two requests were enough
// to get any item in any quantity.
func TestCampaignItemsNoDuplication(t *testing.T) {
	newCache(t)
	d := newTestDB(t)
	insertPlayer(t, d, "alice")
	exec(t, d, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('alice', 20000, 3);")
	num := func(id int) int64 {
		rows := exec(t, d, "SELECT item_num FROM user_items WHERE user_id = 'alice' AND item_id = $1;", int64(id))
		if rows.Empty() {
			return 0
		}
		return rows.At(0).Int64("item_num")
	}
	stored := func() string {
		return exec(t, d, "SELECT eqp_items FROM user_campaign_state WHERE user_id = 'alice';").At(0).String("eqp_items")
	}
	empty := "{" + login("alice") + "}"

	// 1. ItemEdit: an item never owned, in a huge quantity; then the list emptied.
	call(t, CampaignItemEdit, "{"+login("alice")+`,"Ckf3Zx7E":[{"kixHbe54":"60001","XuJL4pc5":"0","wgV86x1q":"2000000000"}]}`)
	if stored() != "[]" {
		t.Fatalf("stored list: %s", stored())
	}
	call(t, CampaignItemEdit, empty)
	if num(60001) != 0 {
		t.Fatalf("ItemEdit: %d items 60001 created", num(60001))
	}

	// 2. CampaignSave inflates the equipped list; the emptied list only returns what was
	// taken.
	call(t, CampaignItemEdit, "{"+login("alice")+`,"Ckf3Zx7E":[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"2"}]}`)
	if num(20000) != 1 {
		t.Fatalf("taken: %d", num(20000))
	}
	res := call(t, CampaignSave, "{"+login("alice")+
		`,"NjZ6ds1S":[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"2000000000"},{"kixHbe54":"60001","XuJL4pc5":"1","wgV86x1q":"99"}]}`)
	if res.SuccessJSON != "{}" || stored() != `[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"2"}]` {
		t.Fatalf("CampaignSave: %+v, %s", res, stored())
	}
	// A run consumes: the list goes down, as in C++.
	call(t, CampaignSave, "{"+login("alice")+`,"NjZ6ds1S":[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"1"}]}`)
	if stored() != `[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"1"}]` {
		t.Fatalf("consommation: %s", stored())
	}

	// 3. CampaignEnd, same thing.
	res = call(t, CampaignEnd, "{"+login("alice")+`,"CHd0w9WU":[{"C03bapzk":"1","j3g5P4cq":"3"}],`+
		`"NjZ6ds1S":[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"500"}]}`)
	if res.IsError() || stored() != `[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"1"}]` {
		t.Fatalf("CampaignEnd: %+v, %s", res, stored())
	}

	call(t, CampaignItemEdit, empty)
	if num(20000) != 2 || num(60001) != 0 {
		t.Fatalf("returned: 20000 %d (expected 2: 3 minus the one consumed), 60001 %d", num(20000), num(60001))
	}
}

func TestCampaignEnd(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "grandMissionMst", []packets.GrandMissionMst{{MissionID: 5000001}})
	setCacheField(t, c, "grandMissionFlgMst", []packets.GrandMissionFlgMst{
		{MissionID: 5000001, ID: 200, Percents: 20}, {MissionID: 5000001, ID: 201, Percents: 10},
		{MissionID: 5000002, ID: 205, Percents: 90},
	})
	setCacheField(t, c, "grandMissionRewardMst", []packets.GrandMissionRewardMst{
		{ID: 200, MissionID: 5000001, InitFlag: 1, RewardType: 4, PresentType: 8, TargetCnt: 2}, // first clear
		{ID: 201, MissionID: 5000001, InitFlag: 1, RewardType: 1, Conditions: "30", PresentType: 6, TargetID: 10312, TargetCnt: 1},
		{ID: 202, MissionID: 5000001, InitFlag: 1, RewardType: 1, Conditions: "60", PresentType: 3, TargetCnt: 500}, // not reached
		{ID: 203, MissionID: 5000001, InitFlag: 0, RewardType: 2, Conditions: "201", PresentType: 3, TargetCnt: 100},
		{ID: 204, MissionID: 5000001, InitFlag: 1, RewardType: 2, Conditions: "", PresentType: 11, TargetCnt: 7},
		{ID: 205, MissionID: 5000001, InitFlag: 1, RewardType: 9, PresentType: 3, TargetCnt: 1},
	})
	d := newTestDB(t)
	insertPlayer(t, d, "alice")

	call(t, CampaignBattleEnd, "{"+login("alice")+`,"j28VNcUW":"5000001","wVTBA6b5":[{"Najhr8m6":"300","HTVh8a65":"-5"}]}`)
	end := "{" + login("alice") + `,"CHd0w9WU":[{"C03bapzk":"1","j3g5P4cq":"2"}],` +
		`"RseDpY04":[{"JcKMjH64":"200,201,,999","8n7oG4fS":"0","W1EkCyc3":"0"}],` +
		`"NjZ6ds1S":[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"1"}]}`
	res := call(t, CampaignEnd, end)
	var resp packets.CampaignEndResp
	if err := packets.Unmarshal([]byte(res.SuccessJSON), &resp); err != nil {
		t.Fatalf("%s: %v", res.SuccessJSON, err)
	}
	// 30%: first clear (2 gems), 30% threshold (unit as a gift), flag 201
	// (100 zel); the mission comes from the run (BattleEnd).
	if resp.Reward.Zel != 300 || resp.Reward.Karma != 0 || resp.Bonuses == nil || len(*resp.Bonuses) != 3 {
		t.Fatalf("CampaignEnd: %s", res.SuccessJSON)
	}
	if (*resp.Bonuses)[1].TargetID != "10312" || (*resp.Bonuses)[2].RewardID != "203" {
		t.Fatalf("bonus: %+v", *resp.Bonuses)
	}
	user := exec(t, d, "SELECT zel, karma, gems FROM user_info WHERE id = 'alice';").At(0)
	if user.Int64("zel") != 1400 || user.Int64("karma") != 100 || user.Int64("gems") != 7 {
		t.Fatalf("balances: %d %d %d", user.Int64("zel"), user.Int64("karma"), user.Int64("gems"))
	}
	row := exec(t, d, "SELECT state, clear_count, attain_percent, rewards_got FROM user_campaign_missions"+
		" WHERE user_id = 'alice' AND mission_id = '5000001';").At(0)
	if row.Int32("state") != 2 || row.Int32("clear_count") != 1 || row.Int32("attain_percent") != 30 ||
		row.String("rewards_got") != "200,201" {
		t.Fatalf("mission: %d %d %d %q", row.Int32("state"), row.Int32("clear_count"), row.Int32("attain_percent"), row.String("rewards_got"))
	}
	if len(resp.Missions) != 1 || resp.Missions[0].GetReward != "200,201" {
		t.Fatalf("missions: %+v", resp.Missions)
	}

	// The run is closed: a second CampaignEnd pays nothing.
	res = call(t, CampaignEnd, strings.Replace(end, `"CHd0w9WU"`, `"2I9V0o6J":[{"j28VNcUW":"5000001"}],"CHd0w9WU"`, 1))
	resp = packets.CampaignEndResp{}
	_ = packets.Unmarshal([]byte(res.SuccessJSON), &resp)
	if resp.Bonuses != nil || resp.Reward.Zel != 0 {
		t.Fatalf("closed run: %s", res.SuccessJSON)
	}
	// Reopened: only the repeatable reward (init_flag 0) comes back.
	call(t, CampaignStart, "{"+login("alice")+"}")
	res = call(t, CampaignEnd, strings.Replace(end, `"CHd0w9WU"`, `"2I9V0o6J":[{"j28VNcUW":"5000001"}],"CHd0w9WU"`, 1))
	resp = packets.CampaignEndResp{}
	_ = packets.Unmarshal([]byte(res.SuccessJSON), &resp)
	if resp.Bonuses == nil || len(*resp.Bonuses) != 1 || (*resp.Bonuses)[0].RewardID != "203" {
		t.Fatalf("second run: %s", res.SuccessJSON)
	}
	if exec(t, d, "SELECT clear_count FROM user_campaign_missions WHERE user_id = 'alice' AND mission_id = '5000001';").At(0).Int32("clear_count") != 2 {
		t.Fatal("clear_count")
	}
}

func TestCampaignReceiptCodes(t *testing.T) {
	newCache(t)
	d := newTestDB(t)
	insertPlayer(t, d, "alice")
	code := func(text string) handlers.HandleResult {
		return call(t, CampaignReceipt, "{"+login("alice")+`,"4MCxgS5p":[{"pCIRMw04":"`+text+`"}]}`)
	}
	if res := code(" auto sell\\t"); res.ErrorMsg != kAutoSellOn || !res.Retry {
		t.Fatalf("AUTOSELL: %+v", res)
	}
	if res := code("autosell"); res.ErrorMsg != kAutoSellOff {
		t.Fatalf("AUTOSELL again: %+v", res)
	}
	if res := code("nope"); res.ErrorMsg != kCodeInvalid {
		t.Fatalf("wrong code: %+v", res)
	}
	if res := code("sandbox"); res.ErrorMsg != kSandboxExplained {
		t.Fatalf("SANDBOX: %+v", res)
	}
	if res := code("SANDBOX"); res.ErrorMsg != kSandboxOn {
		t.Fatalf("SANDBOX confirmed: %+v", res)
	}
	if res := code("SANDBOX"); res.ErrorMsg != kSandboxAlreadyOn {
		t.Fatalf("SANDBOX already: %+v", res)
	}
	if res := call(t, CampaignReceipt, "{"+login("alice")+`,"j28VNcUW":"5000001"}`); res.IsError() ||
		!strings.Contains(res.SuccessJSON, `"fEi17cnx"`) {
		t.Fatalf("without a code: %+v", res)
	}
}
