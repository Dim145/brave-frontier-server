package events

import (
	"slices"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// taskCache returns a cache with the six tasks (3 quest clears, 20 BP each), a 15 BP
// bonus, two prizes and a map of five areas.
func taskCache(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	ini := initResp(c)
	for _, code := range KDailyTaskCodes {
		ini.DailyTasks = append(ini.DailyTasks, packets.DailyTaskMst{Key: code, Title: "T" + code,
			Desc: "Complete N Mission in ", TaskCount: 3, TaskBravePts: 20})
	}
	ini.DailyTaskBonuses.BonusBravePoints = 15
	ini.DailyTaskPrizes = []packets.DailyTaskPrizeMst{
		{ID: 21, Title: "High Cure", PresentType: 7, RewardID: 20001, RewardCount: 5, BravePointsCost: 70,
			MaxClaimCount: 1, MilestonePrize: true},
		{ID: 1, Title: "", PresentType: 8000, RewardCount: 1, BravePointsCost: 1500, MaxClaimCount: 4294967295},
	}
	// Missions 1000x -> dungeon x -> area x (areas 1, 2, 3, 5, 8); 9: dungeon without an area.
	var quest util.SortedMap[int32, int32]
	var dungeons []packets.DungeonMst
	var areas []packets.AreaMst
	for _, a := range []int32{1, 2, 3, 5, 8} {
		quest.Set(10000+a, 100+a)
		dungeons = append(dungeons, packets.DungeonMst{DungeonID: packets.I32Str(100 + a), AreaID: packets.I32Str(a)})
		areas = append(areas, packets.AreaMst{AreaID: packets.I32Str(a), Name: "Zone" + itoa(a), LandID: 1})
	}
	areas[2].Name = "" // area 3 without a name: "Area 3"
	areas = append([]packets.AreaMst{{AreaID: 200000, LandID: 1}, {AreaID: 7, LandID: 0}}, areas...)
	setCacheField(t, c, "missionQuestDungeon", quest)
	setCacheField(t, c, "dungeonMst", dungeons)
	setCacheField(t, c, "areaMst", areas)
	return c
}

func TestDailyTaskRotation(t *testing.T) {
	useCache(t, taskCache(t))
	// Values computed separately (64-bit xorshift of DailyTask.cpp, in Python).
	for day, want := range map[int64][]string{
		20399: {"VV", "CM", "UU"},
		20400: {"CM", "UU", "VV"},
		0:     {"QE", "PU", "VV"},
		-1:    {"VV", "UU", "CM"},
	} {
		if got := DailyTaskRotation(day); !slices.Equal(got, want) {
			t.Errorf("day %d: %v, expected %v", day, got, want)
		}
	}

	// Three codes or fewer: the table as is, in code order.
	c := cache.New()
	initResp(c).DailyTasks = []packets.DailyTaskMst{{Key: "PU"}, {Key: "QE"}, {Key: "ZZ"}}
	useCache(t, c)
	if got := DailyTaskRotation(20399); !slices.Equal(got, []string{"QE", "PU"}) {
		t.Errorf("short table: %v", got)
	}
}

func TestDailyTaskQuestAreasAndMissionArea(t *testing.T) {
	useCache(t, taskCache(t))
	d := newTestDB(t)
	id := insertUser(t, d, "u1")

	// Nothing cleared: the first area of the map (land > 0, id < 100000).
	got := noErr(DailyTaskQuestAreas(ctx, d, id, 20399))
	if !slices.Equal(got, []int32{1}) {
		t.Fatalf("without a rollover: %v", got)
	}

	for _, m := range []string{"10001", "10002", "10003", "10005", "10008", "10008", "99", "x"} {
		exec(t, d, "INSERT OR IGNORE INTO user_campaign_missions (user_id, mission_id, state) VALUES ($1, $2, 2);", "u1", m)
	}
	exec(t, d, "INSERT INTO user_campaign_missions (user_id, mission_id, state) VALUES ('u1', '10009', 1);")
	for day, want := range map[int64][]int32{20399: {2, 5}, 20400: {1, 8}} {
		if got := noErr(DailyTaskQuestAreas(ctx, d, id, day)); !slices.Equal(got, want) {
			t.Errorf("day %d: %v, expected %v", day, got, want)
		}
	}
	if MissionAreaID(10005) != 5 || MissionAreaID(424242) != 0 {
		t.Error("MissionAreaID")
	}
}

func TestAdvanceDailyTask(t *testing.T) {
	useCache(t, taskCache(t))
	// 2025-11-07 12:00 UTC: game day 20399 (rotation VV, CM, UU).
	now := unixAt(2025, time.November, 7, 12, 0, 0)
	freezeClock(t, now)
	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	if DailyTaskToday() != 20399 {
		t.Fatalf("DailyTaskToday = %d", DailyTaskToday())
	}
	bp := func() (int64, int64) {
		row := exec(t, d, "SELECT total_brave_points, avail_brave_points FROM user_info WHERE id = 'u1';").At(0)
		return row.Int64("total_brave_points"), row.Int64("avail_brave_points")
	}

	// Not offered today (QE): nothing.
	if err := AdvanceDailyTask(ctx, d, id, "QE", 5, nil); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM user_daily_tasks;"); n != 0 {
		t.Fatalf("QE counted: %d", n)
	}

	// VV: 2 then 1 -> finished, 20 BP only once.
	for _, amount := range []int32{2, 0, 1, 4} {
		if err := AdvanceDailyTask(ctx, d, id, "VV", amount, nil); err != nil {
			t.Fatal(err)
		}
	}
	if total, avail := bp(); total != 20 || avail != 20 {
		t.Fatalf("BP after VV: %d/%d", total, avail)
	}
	progress := noErr(LoadDailyTasks(ctx, d, id, 20399))
	if len(progress) != 3 || progress[0].Key != "VV" || progress[0].TimesCompleted != 7 || !progress[0].Rewarded {
		t.Fatalf("progression: %+v", progress)
	}

	// CM and UU: the last one triggers the bonus of 15.
	_ = AdvanceDailyTask(ctx, d, id, "CM", 3, nil)
	if total, _ := bp(); total != 40 {
		t.Fatalf("BP after CM: %d", total)
	}
	_ = AdvanceDailyTask(ctx, d, id, "UU", 3, nil)
	if total, avail := bp(); total != 75 || avail != 75 {
		t.Fatalf("BP after UU (bonus): %d/%d", total, avail)
	}

	// Next day: the row starts again from zero, rewarded cleared.
	tomorrow := int64(20400) // rotation CM, UU, VV
	_ = AdvanceDailyTask(ctx, d, id, "VV", 1, &tomorrow)
	row := exec(t, d, "SELECT times_completed, utc_day, rewarded FROM user_daily_tasks WHERE task_key = 'VV';").At(0)
	if row.Int32("times_completed") != 1 || row.Int64("utc_day") != 20400 || row.Int32("rewarded") != 0 {
		t.Fatalf("day rollover: %d %d %d", row.Int32("times_completed"), row.Int64("utc_day"), row.Int32("rewarded"))
	}
	// A row is never moved back: an event from yesterday does not touch it.
	yesterday := int64(20399)
	_ = AdvanceDailyTask(ctx, d, id, "VV", 5, &yesterday)
	row = exec(t, d, "SELECT times_completed, utc_day FROM user_daily_tasks WHERE task_key = 'VV';").At(0)
	if row.Int32("times_completed") != 1 || row.Int64("utc_day") != 20400 {
		t.Fatalf("rewound row: %d %d", row.Int32("times_completed"), row.Int64("utc_day"))
	}
	// Reading an earlier day returns zero for a row from another day.
	progress = noErr(LoadDailyTasks(ctx, d, id, 20399))
	if progress[0].TimesCompleted != 0 || progress[0].Rewarded {
		t.Fatalf("stale row: %+v", progress[0])
	}
}

func TestFillDailyTaskTablesAndClaim(t *testing.T) {
	c := taskCache(t)
	// QE in the rotation: day 0 (QE, PU, VV) on 1970-01-01 12:00.
	useCache(t, c)
	freezeClock(t, 12*3600)
	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	exec(t, d, "UPDATE user_info SET total_brave_points = 100, avail_brave_points = 1600 WHERE id = 'u1';")
	for _, m := range []string{"10003", "10005"} {
		exec(t, d, "INSERT INTO user_campaign_missions (user_id, mission_id, state) VALUES ('u1', $1, 2);", m)
	}

	var tasks []packets.DailyTaskMst
	var prizes []packets.DailyTaskPrizeMst
	if err := FillDailyTaskTables(ctx, d, id, &tasks, &prizes); err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 3 || tasks[0].Key != "QE" || tasks[0].AreaID != "3,5" ||
		tasks[0].Desc != "Complete 3 Missions in Area 3 & Zone5" {
		t.Fatalf("QE: %+v", tasks[0])
	}
	if tasks[1].Desc != "Complete N Mission in " || tasks[2].BravePoints != 1600 || tasks[2].BravePointsTotal != 100 {
		t.Fatalf("rows: %+v", tasks[1:])
	}
	if initResp(c).DailyTasks[1].BravePoints != 0 {
		t.Fatal("the cache was modified")
	}

	// Tier: on the total (100 >= 70), without spending, once.
	if r := noErr(ClaimDailyTaskPrize(ctx, d, id, 21)); r != DailyTaskClaimOk {
		t.Fatalf("tier: %v", r)
	}
	if r := noErr(ClaimDailyTaskPrize(ctx, d, id, 21)); r != DailyTaskClaimAlreadyClaimed {
		t.Fatalf("tier twice: %v", r)
	}
	// Ordinary prize: 1500 spent out of 1600, then not enough.
	if r := noErr(ClaimDailyTaskPrize(ctx, d, id, 1)); r != DailyTaskClaimOk {
		t.Fatalf("reward: %v", r)
	}
	if r := noErr(ClaimDailyTaskPrize(ctx, d, id, 1)); r != DailyTaskClaimNotEnoughPoints {
		t.Fatalf("reward without BP: %v", r)
	}
	if r := noErr(ClaimDailyTaskPrize(ctx, d, id, 99)); r != DailyTaskClaimUnknownPrize {
		t.Fatalf("unknown reward: %v", r)
	}
	if avail := queryInt(t, d, "SELECT avail_brave_points FROM user_info WHERE id = 'u1';"); avail != 100 {
		t.Fatalf("avail = %d", avail)
	}
	presents := exec(t, d, "SELECT present_type, target_id, target_cnt, description FROM user_presents ORDER BY present_id;")
	if presents.Len() != 2 {
		t.Fatalf("%d gifts", presents.Len())
	}
	p0, p1 := presents.At(0), presents.At(1)
	if p0.Int32("present_type") != 7 || p0.String("target_id") != "20001" || p0.Int32("target_cnt") != 5 ||
		p0.String("description") != "High Cure" {
		t.Errorf("tier gift: %d %q %d %q", p0.Int32("present_type"), p0.String("target_id"),
			p0.Int32("target_cnt"), p0.String("description"))
	}
	if p1.Int32("present_type") != 8000 || p1.String("target_id") != "" || p1.String("description") != "Brave Points reward" {
		t.Errorf("gift of the reward: %d %q %q", p1.Int32("present_type"), p1.String("target_id"), p1.String("description"))
	}

	if err := FillDailyTaskTables(ctx, d, id, &tasks, &prizes); err != nil {
		t.Fatal(err)
	}
	if prizes[0].CurrentClaimCount != 1 || prizes[1].CurrentClaimCount != 1 {
		t.Fatalf("claims: %d %d", prizes[0].CurrentClaimCount, prizes[1].CurrentClaimCount)
	}
}
