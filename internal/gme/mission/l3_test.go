package mission

// Tests of the batch L3 modules (MissionBreak, FrontierGate, Campaign, PermitPlace),
// on a fresh migrated SQLite database, cases checked by hand against the C++.

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// newCache returns an empty cache, installed as theServer()->cache() for the duration of
// the test.
func newCache(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	return c
}

// setCacheField fills an unexported field of the cache (hand-written MST tables).
func setCacheField(t *testing.T, c *cache.ServerCache, name string, value any) {
	t.Helper()
	f := reflect.ValueOf(c).Elem().FieldByName(name)
	if !f.IsValid() {
		t.Fatalf("cache: no field %s", name)
	}
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(reflect.ValueOf(value))
}

func exec(t *testing.T, d db.Database, sql string, args ...any) db.Result {
	t.Helper()
	res, err := d.Exec(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res
}

func insertUser(t *testing.T, d db.Database, id gme.UserIdentity) {
	t.Helper()
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, zel, karma, gems)"+
		" VALUES ($1, $2, '', 'Test', 1, 1000, 500, 10);", id.UserID, id.GumiUserID)
}

func TestMissionBreak(t *testing.T) {
	d := newTestDB(t)
	alice := gme.UserIdentity{GumiUserID: "ga", UserID: "alice"}
	insertUser(t, d, alice)

	// Nothing open: state 0.
	info, err := LoadMissionBreak(ctx, d, alice)
	if err != nil || info != (packets.MissionBreakInfo{}) {
		t.Fatalf("empty: %+v, %v", info, err)
	}
	// An unusable record is rejected (empty number, "0", state 0).
	for _, c := range []struct {
		serial string
		state  int32
	}{{"", 4}, {"0", 4}, {"42", 0}} {
		if err := RecordMissionBreak(ctx, d, alice, c.serial, "blob", c.state); err != nil {
			t.Fatal(err)
		}
		if info, _ := LoadMissionBreak(ctx, d, alice); info.State != 0 {
			t.Fatalf("%+v: saved %+v", c, info)
		}
	}
	if err := RecordMissionBreak(ctx, d, alice, "1000000007", "suspend", 6); err != nil {
		t.Fatal(err)
	}
	info, _ = LoadMissionBreak(ctx, d, alice)
	if info.MissionSerialID != "1000000007" || info.MissionBreakInfo != "suspend" || info.State != 6 {
		t.Fatalf("saved: %+v", info)
	}
	// A number "0" in the database reads as nothing open.
	exec(t, d, "UPDATE user_info SET mission_break_serial = '0' WHERE id = 'alice';")
	if info, _ := LoadMissionBreak(ctx, d, alice); info != (packets.MissionBreakInfo{}) {
		t.Fatalf("number 0: %+v", info)
	}
	exec(t, d, "UPDATE user_info SET mission_break_serial = '9' WHERE id = 'alice';")
	if err := ClearMissionBreak(ctx, d, alice); err != nil {
		t.Fatal(err)
	}
	row := exec(t, d, "SELECT mission_break_serial, mission_break_info, mission_break_state FROM user_info WHERE id = 'alice';").At(0)
	if row.String("mission_break_serial") != "" || row.String("mission_break_info") != "" || row.Int32("mission_break_state") != 0 {
		t.Fatal("ClearMissionBreak did not clear everything")
	}
}

func TestFrontierGrade(t *testing.T) {
	for score, want := range map[int64]string{
		0: "1", 49_999: "1", 50_000: "2", 149_999: "2", 150_000: "3", 250_000: "4",
		400_000: "5", 550_000: "6", 700_000: "7", 99_000_000: "7", -5: "1",
	} {
		if got := FrontierGrade(score); got != want {
			t.Errorf("FrontierGrade(%d) = %s, want %s", score, got, want)
		}
	}
	if got := joinIds([]string{"10", "9", "100", "2"}); got != "2,9,10,100" {
		t.Errorf("joinIds = %s", got)
	}
}

func gateReward(gate, id, condType, condParam, presentType int32, target string, cnt int32, param string) packets.FrontierGateRewardMst {
	return packets.FrontierGateRewardMst{
		FrogateID: packets.I32Str(gate), RewardID: packets.I32Str(id), CondType: packets.I32Str(condType),
		CondParam: packets.I32Str(condParam), PresentType: packets.I32Str(presentType), TargetID: target,
		TargetCnt: packets.I32Str(cnt), TargetParam: param,
	}
}

func TestFrontierRunRewards(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "frontierGateMst", []packets.FrontierGateMst{{ID: 7, Name: "Gate seven", DungeonID: 3000007}})
	setCacheField(t, c, "frontierGateRewardMst", []packets.FrontierGateRewardMst{
		gateReward(7, 12, 2, 1000, 11, "0", 300, "0"), // score 1000: karma
		gateReward(7, 3, 1, 5, 3, "0", 2000, "0"),     // floor 5: zel
		gateReward(7, 10, 1, 2, 8, "0", 0, "0"),       // floor 2: gem (cnt 0 -> 1)
		gateReward(7, 4, 1, 5, 4, "20000", 2, "0"),    // floor 5: item (box)
		gateReward(7, 5, 8001, 1, 3, "0", 99, "0"),    // FG+: never
		gateReward(7, 6, 1, 50, 3, "0", 99, "0"),      // not reached
		gateReward(7, 7, 1, 1, 8000, "0", 120, "0"),   // tickets (cap 99)
		gateReward(8, 1, 1, 1, 3, "0", 5, "0"),        // other gate
	})
	d := newTestDB(t)
	alice := gme.UserIdentity{GumiUserID: "ga", UserID: "alice"}
	insertUser(t, d, alice)

	if _, ok, err := LoadFrontierRun(ctx, d, alice); ok || err != nil {
		t.Fatalf("no run expected: %v, %v", ok, err)
	}
	exec(t, d, "INSERT INTO user_frontier_gate_run (user_id, frogate_id, frogate_num, sel_support_id, run_rewards)"+
		" VALUES ('alice', 7, 1, 101, ',4,');")
	run, ok, err := LoadFrontierRun(ctx, d, alice)
	if err != nil || !ok || run.GateID != 7 || run.SupportID != 101 || len(run.Paid) != 1 || run.Paid[0] != "4" {
		t.Fatalf("LoadFrontierRun: %+v, %v, %v", run, ok, err)
	}
	run.Paid = nil
	run.Score, run.Progress, run.Note, run.OdInfo = 1500, 5, "1,2", "od"
	if err := StoreFrontierRun(ctx, d, alice, &run); err != nil {
		t.Fatal(err)
	}

	paid, err := PayFrontierRewards(ctx, d, alice, &run)
	if err != nil || paid != 5 {
		t.Fatalf("PayFrontierRewards = %d, %v; want 5", paid, err)
	}
	// Increasing thresholds (cond_type, cond_param, reward_id): 7, 10, 3, 4, 12.
	if strings.Join(run.Paid, ",") != "7,10,3,4,12" {
		t.Fatalf("paid in order: %v", run.Paid)
	}
	user := exec(t, d, "SELECT zel, karma, gems, summon_tickets FROM user_info WHERE id = 'alice';").At(0)
	if user.Int64("zel") != 3000 || user.Int64("karma") != 800 || user.Int64("gems") != 11 || user.Int32("summon_tickets") != 99 {
		t.Fatalf("balances: zel %d karma %d gems %d tickets %d", user.Int64("zel"), user.Int64("karma"),
			user.Int64("gems"), user.Int32("summon_tickets"))
	}
	if n := exec(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'alice';").At(0).Int32("n"); n != 1 {
		t.Fatalf("gifts: %d", n)
	}
	gate := exec(t, d, "SELECT state, score, rewards_got FROM user_frontier_gates WHERE user_id = 'alice' AND frogate_id = 7;").At(0)
	if gate.Int32("state") != 1 || gate.Int64("score") != 0 || gate.String("rewards_got") != "3,4,7,10,12" {
		t.Fatalf("user_frontier_gates: %d %d %q", gate.Int32("state"), gate.Int64("score"), gate.String("rewards_got"))
	}
	if got := exec(t, d, "SELECT run_rewards FROM user_frontier_gate_run WHERE user_id = 'alice';").At(0).String("run_rewards"); got != "3,4,7,10,12" {
		t.Fatalf("run_rewards: %q", got)
	}
	// A second time: nothing new.
	if paid, err := PayFrontierRewards(ctx, d, alice, &run); err != nil || paid != 0 {
		t.Fatalf("second payment: %d, %v", paid, err)
	}

	best, _ := FrontierBestScore(ctx, d, alice, 7)
	info := FrontierBattleInfoOf(&run, best)
	if info.HighScore != 0 || info.NowScore != 1500 || info.Progress != 5 || info.SupportID == nil || *info.SupportID != "101" {
		t.Fatalf("FrontierBattleInfoOf: %+v", info)
	}

	// End: Merit Points (1 per 100), best score, run closed.
	run.Score = 250_000
	result, err := FinishFrontierRun(ctx, d, alice, run)
	if err != nil {
		t.Fatal(err)
	}
	if result.End.GradeID != "4" || result.End.Zel != 2000 || result.End.Karma != 300 || result.End.Score != 250_000 ||
		result.End.AchievePoint != 1000 || result.End.BonusRate != 1 {
		t.Fatalf("result: %+v", result.End)
	}
	if len(result.Rewards) != 5 || result.Rewards[0].RewardParam != "1" || result.Rewards[0].PresentFlg != 0 ||
		result.Rewards[3].TarID != "20000" || result.Rewards[3].PresentFlg != 1 || result.Rewards[1].TarCnt != 1 {
		t.Fatalf("rewards: %+v", result.Rewards)
	}
	if best, _ := FrontierBestScore(ctx, d, alice, 7); best != 250_000 {
		t.Fatalf("best score: %d", best)
	}
	if _, ok, _ := LoadFrontierRun(ctx, d, alice); ok {
		t.Fatal("the run stays open")
	}
	merit := exec(t, d, "SELECT achieve_point, achieve_point_total FROM user_info WHERE id = 'alice';").At(0)
	if merit.Int64("achieve_point") != 1000 || merit.Int64("achieve_point_total") != 1000 {
		t.Fatalf("Merit Points: %d / %d", merit.Int64("achieve_point"), merit.Int64("achieve_point_total"))
	}
}

func TestCampaignHelpers(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "grandMissionMst", []packets.GrandMissionMst{{MissionID: 5000002}, {MissionID: 5000010}, {MissionID: 5000001}})
	setCacheField(t, c, "grandMissionSpotMst", []packets.GrandMissionSpotMst{
		{MissionID: 5000002, PointNum: 20}, {MissionID: 5000002, PointNum: 21},
	})
	setCacheField(t, c, "grandMissionRouteMst", []packets.GrandMissionRouteMst{
		{ID: 322, MissionID: 5000002, PointNumStart: 20, PointNumEnd: 24},
		{ID: 323, MissionID: 5000002, PointNumStart: 20, PointNumEnd: 21},
		{ID: 9, MissionID: 5000099, PointNumStart: 1, PointNumEnd: 2}, // map without points: kept
	})

	if !IsGrandMission("5000002") || !IsGrandMission(" 5000002x") || IsGrandMission("12") || IsGrandMission("") {
		t.Fatal("IsGrandMission")
	}
	routes := CampaignRoutes()
	if len(routes) != 2 || routes[0].ID != 323 || routes[1].ID != 9 {
		t.Fatalf("CampaignRoutes: %+v", routes)
	}

	items := ToCampaignItems([]packets.CampaignItemReqEntry{
		{ItemID: "20000", DispOrder: 0, ItemNum: 2}, {ItemID: "0", ItemNum: 3}, {ItemID: "", ItemNum: 1},
		{ItemID: "10300", DispOrder: 2, ItemNum: 0}, {ItemID: "10301", DispOrder: 3, ItemNum: 1},
	})
	text := CampaignItemsJSON(items)
	if text != `[{"kixHbe54":"20000","XuJL4pc5":"0","wgV86x1q":"2"},{"kixHbe54":"10301","XuJL4pc5":"3","wgV86x1q":"1"}]` {
		t.Fatalf("CampaignItemsJSON: %s", text)
	}
	if back := ParseCampaignItems(text); !reflect.DeepEqual(back, items) {
		t.Fatalf("ParseCampaignItems: %+v", back)
	}
	if CampaignItemsJSON(nil) != "[]" || ParseCampaignItems("") != nil || ParseCampaignItems("{oops") != nil {
		t.Fatal("lists empty or unreadable")
	}

	d := newTestDB(t)
	alice := gme.UserIdentity{GumiUserID: "ga", UserID: "alice"}
	insertUser(t, d, alice)
	exec(t, d, "INSERT INTO user_campaign_missions (user_id, mission_id, state, attain_percent, rewards_got)"+
		" VALUES ('alice', '5000010', 2, 40, '200,201');")
	exec(t, d, "INSERT INTO user_campaign_missions (user_id, mission_id, state) VALUES ('alice', '12', 2);")
	missions, err := LoadCampaignMissions(ctx, d, alice)
	if err != nil || len(missions) != 3 {
		t.Fatalf("LoadCampaignMissions: %+v, %v", missions, err)
	}
	// Text order: 5000001, 5000002, 5000010; quest 12 is not a Grand Mission.
	if missions[0].MissionID != "5000001" || missions[2].MissionID != "5000010" || missions[2].State != 2 ||
		missions[2].AttainPercent != 40 || missions[2].GetReward != "200,201" || missions[0].State != 0 {
		t.Fatalf("missions: %+v", missions)
	}

	if err := OpenCampaignRun(ctx, d, alice, "12"); err != nil {
		t.Fatal(err)
	}
	state := exec(t, d, "SELECT active_mission_id, run_open FROM user_campaign_state WHERE user_id = 'alice';").At(0)
	if state.String("active_mission_id") != "" || state.Int32("run_open") != 0 {
		t.Fatal("an ordinary quest does not open a run")
	}
	if err := OpenCampaignRun(ctx, d, alice, "5000002"); err != nil {
		t.Fatal(err)
	}
	state = exec(t, d, "SELECT active_mission_id, run_open FROM user_campaign_state WHERE user_id = 'alice';").At(0)
	if state.String("active_mission_id") != "5000002" || state.Int32("run_open") != 1 {
		t.Fatal("OpenCampaignRun")
	}

	if err := StoreCampaignDeckPos(ctx, d, alice, []packets.CampaignDeckPosEntry{
		{DeckNum: 2, NowPointNum: 7, ArrivalOrder: 1}, {DeckNum: 2, NowPointNum: 9, ArrivalOrder: 3},
	}); err != nil {
		t.Fatal(err)
	}
	decks, err := LoadCampaignDeckPos(ctx, d, alice)
	if err != nil || len(decks) != 10 || decks[2].NowPointNum != 9 || decks[2].ArrivalOrder != 3 ||
		decks[0] != (packets.CampaignStartMissionDeckEntry{}) || decks[9].DeckNum != 9 {
		t.Fatalf("LoadCampaignDeckPos: %+v, %v", decks, err)
	}
}

func TestInjectPermitPlace(t *testing.T) {
	body := `{"a":1,"yXNM8kL3":[],"Y73tHKS8":[],"Y73mHKS8":[],"z":2}`
	permit := `"yXNM8kL3":[{"9C64Qwe0":"1"}],"Y73tHKS8":[],"Y73mHKS8":[{"VjCY7rX4":"3"}]`
	if err := InjectPermitPlace(&body, permit); err != nil {
		t.Fatal(err)
	}
	if body != `{"a":1,`+permit+`,"z":2}` {
		t.Fatalf("body: %s", body)
	}
	var e *util.Exception
	bad := `{"yXNM8kL3":[]}`
	if err := InjectPermitPlace(&bad, `"x":[]`); err == nil || !asException(err, &e) || e.What != "Invalid PermitPlace snapshot" {
		t.Fatalf("invalid snapshot: %v", err)
	}
	twice := `{"yXNM8kL3":[],"yXNM8kL3":[]}`
	if err := InjectPermitPlace(&twice, `"yXNM8kL3":[]`); err == nil || !asException(err, &e) ||
		e.What != "Invalid PermitPlace response placeholder" {
		t.Fatalf("two slots: %v", err)
	}
}

// TestBuildPermitPlaceEmptyCache checks that, without MST tables, the snapshot holds only
// the 100 gates of the normal channel (taken from the test of the provisional port of
// batch L1).
func TestBuildPermitPlaceEmptyCache(t *testing.T) {
	newCache(t)
	d := newTestDB(t)
	alice := gme.UserIdentity{GumiUserID: "ga", UserID: "alice"}
	insertUser(t, d, alice)
	prev := gme.SystemClock
	gme.SystemClock = func() time.Time { return time.Unix(1_800_000_000, 0) }
	t.Cleanup(func() { gme.SystemClock = prev })

	permit, err := BuildPermitPlace(ctx, d, alice)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(permit, `"yXNM8kL3":[{"0Cq2AlXW":"1"},{"0Cq2AlXW":"2"},`) ||
		!strings.HasSuffix(permit, `{"0Cq2AlXW":"100"}],"Y73tHKS8":[],"Y73mHKS8":[]`) {
		t.Fatalf("snapshot: %s", permit)
	}
}

func asException(err error, out **util.Exception) bool {
	e, ok := err.(*util.Exception)
	if ok {
		*out = e
	}
	return ok
}

func TestStoryRules(t *testing.T) {
	c := newCache(t)
	setCacheField(t, c, "dungeonMst", []packets.DungeonMst{
		{DungeonID: 10, AreaID: 100, LandID: 1},
		{DungeonID: 20, AreaID: 100, LandID: 1, NeedMissionID: packets.I32CommaList{12}},
		{DungeonID: 700, AreaID: 700, LandID: 4},
	})
	setCacheField(t, c, "areaMst", []packets.AreaMst{
		{AreaID: 100, LandID: 1},
		{AreaID: 200, LandID: 1, NeedMissionID: packets.I32CommaList{85}},
		{AreaID: 700, LandID: 4, NeedMissionID: packets.I32CommaList{666, 20067}},
	})
	var byDungeon util.SortedMap[int32, []int32]
	byDungeon.Set(10, []int32{10, 11, 12})
	byDungeon.Set(20, []int32{20, 21})
	byDungeon.Set(700, []int32{700})
	setCacheField(t, c, "missionsByDungeon", byDungeon)
	var needs util.SortedMap[int32, []int32]
	needs.Set(10, []int32{2})
	needs.Set(11, []int32{10})
	needs.Set(21, []int32{20})
	setCacheField(t, c, "missionNeeds", needs)

	cleared := &util.SortedSet[int32]{}
	// The first mission of a dungeon ignores its own prerequisites.
	if !StoryMissionUnlocked(10, cleared) || StoryMissionUnlocked(11, cleared) || StoryMissionUnlocked(20, cleared) {
		t.Fatal("starting prerequisites")
	}
	cleared.Insert(10)
	cleared.Insert(12)
	if !StoryMissionUnlocked(11, cleared) || !StoryMissionUnlocked(20, cleared) || StoryMissionUnlocked(21, cleared) {
		t.Fatal("prerequisites after 10 and 12")
	}
	// Special modes and unknown missions: always.
	if !StoryMissionUnlocked(150000, cleared) || !StoryMissionUnlocked(99, cleared) || !StoryMissionUnlocked(0, cleared) {
		t.Fatal("special modes")
	}
	// Lizeria: land 4, 666 AND 20067.
	cleared.Insert(666)
	if StoryMissionUnlocked(700, cleared) || StoryLandUnlocked(4, cleared) {
		t.Fatal("Lizeria with only 666")
	}
	cleared.Insert(20067)
	if !StoryMissionUnlocked(700, cleared) {
		t.Fatal("Lizeria")
	}
	// An area opens on its last requirement.
	if StoryAreaOpenedBy(85, cleared) {
		t.Fatal("85 not yet cleared")
	}
	cleared.Insert(85)
	if !StoryAreaOpenedBy(85, cleared) || StoryAreaOpenedBy(12, cleared) || !StoryAreaOpenedBy(666, cleared) {
		t.Fatal("StoryAreaOpenedBy")
	}
}

func TestDayClockSanity(t *testing.T) {
	// The modules read the time through gme.UnixNow: the test clock is replaceable.
	prev := gme.SystemClock
	gme.SystemClock = func() time.Time { return time.Unix(1_800_000_000, 0) }
	t.Cleanup(func() { gme.SystemClock = prev })
	if gme.UnixNow() != 1_800_000_000 {
		t.Fatal("clock")
	}
}
