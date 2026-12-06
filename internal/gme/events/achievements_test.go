package events

import (
	"slices"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/packets"
)

func subject(id int32, category, condType int32, condParam string) packets.AchievementSubjectMst {
	return packets.AchievementSubjectMst{ID: packets.I32Str(id), Category: packets.I32Str(category),
		CondType: packets.I32Str(condType), CondParam: condParam}
}

func TestSplitCsv(t *testing.T) {
	for in, want := range map[string][]string{
		"":          nil,
		"a":         {"a"},
		",a,,b,":    {"a", "b"},
		"1:2,3":     {"1:2", "3"},
		"10,0,3":    {"10", "0", "3"},
		",,":        nil,
		"37600,376": {"37600", "376"},
	} {
		if got := SplitCsv(in, ','); !slices.Equal(got, want) {
			t.Errorf("%q: %q", in, got)
		}
	}
	if got := SplitCsv("38601:5", ':'); !slices.Equal(got, []string{"38601", "5"}) {
		t.Errorf("colon: %q", got)
	}
}

func TestSubjectProgressAndTarget(t *testing.T) {
	counters := newAchievementCounters()
	counters.Archive.LoginCnt = 12
	counters.Archive.QuestClearCnt = 600
	counters.PlayerLevel = 30
	counters.MeritEarned = 5000
	counters.HeldItems[37600] = true
	counters.HeldItems[37610] = true
	counters.BestClearTurns["5000"] = 4
	counters.CraftedItems[38601] = 7
	counters.ClearedMissions["365"] = true
	counters.ClearedMissions["8380000"] = true
	counters.NoContinueMissions["90"] = true
	counters.FacilityLevel[2] = 6
	counters.LocationLevel[3] = 4
	counters.SummonerElementLevel[3] = 5
	counters.BestHeartCrystals = 77
	counters.DeliveredUnits = 2
	counters.ArenaBattles = 9
	counters.DeliverPointsToday[4] = 123

	for _, tc := range []struct {
		s              packets.AchievementSubjectMst
		progress, goal int64
	}{
		{subject(1000, 1, 1, "10"), 12, 10},
		{subject(7500, 1, 2, "600"), 600, 600},
		{subject(3000, 1, 1, "10"), 30, 10},
		{subject(88010005, 1, 1, "5"), 30, 5},
		{subject(7000, 1, 2, "1000"), 5000, 1000},
		{subject(17000, 1, 6, "37600,37610"), 1, 1},
		{subject(17010, 1, 6, "37600,37620"), 0, 1},
		{subject(99900005, 1, 6, "37610"), 1, 1},
		{subject(99900010, 1, 1, "500"), 30, 500},
		{subject(400100, 1, 11, "5000,0,5"), 1, 1},
		{subject(400110, 1, 11, "5000,0,3"), 0, 1},
		{subject(630000, 1, 16, "5000,0"), -1, 1},
		{subject(600700, 1, 16, "5000,x,9"), 1, 1},
		{subject(600200, 1, 16, "50"), 9, 50},
		{subject(403010, 1, 6, "38601:5"), 7, 5},
		{subject(403020, 1, 6, "38602"), 0, 1},
		{subject(35000, 1, 11, "365"), 1, 1},
		{subject(36000, 1, 11, "90"), 0, 1},
		// Faithful to the C++: the target of band 37000 is 1, so it is never reached.
		{subject(37000, 1, 11, "2000000"), 0, 1},
		{subject(401000, 1, 11, "90"), 1, 1},
		{subject(402000, 1, 11, "90,0,3"), -1, 1},
		{subject(8000, 1, 3, "5"), 6, 5},
		{subject(11000, 1, 3, "5"), 4, 5},
		{subject(58010, 1, 15, "5,3"), 5, 5},
		{subject(57010, 1, 15, "5"), -1, 5},
		{subject(620110, 1, 9, "0,50"), 77, 50},
		{subject(620300, 1, 9, "0,50"), -1, 50},
		{subject(41000, 1, 14, "3,100"), 0, 3},
		{subject(9200000, 3, 8, "1"), 2, 1},
		{subject(6000, 1, 1, "1"), -1, 1},
		{subject(63010, 1, 15, "1"), 1, 1},
		{subject(52010, 1, 15, "x"), 1, 0},
	} {
		if p, g := subjectProgress(&tc.s, &counters), subjectTarget(&tc.s); p != tc.progress || g != tc.goal {
			t.Errorf("%d %q: progress %d target %d, expected %d %d", tc.s.ID, tc.s.CondParam, p, g, tc.progress, tc.goal)
		}
	}

	if v, ok := deliverProgressToday(&packets.AchievementSubjectMst{Category: 3, CondType: 4}, &counters); !ok || v != 123 {
		t.Error("deliverProgressToday zel")
	}
	if v, ok := deliverProgressToday(&packets.AchievementSubjectMst{Category: 3, CondType: 5}, &counters); !ok || v != 0 {
		t.Error("deliverProgressToday karma")
	}
	if _, ok := deliverProgressToday(&packets.AchievementSubjectMst{Category: 1, CondType: 4}, &counters); ok {
		t.Error("deliverProgressToday outside Dedicate")
	}
}

func TestDeliverPoints(t *testing.T) {
	c := cache.New()
	setCacheField(t, c, "achievementDeliverRateMst", []packets.AchievementDeliverRateMst{
		{Rarity: 3, GettingType: 1, Multiplier: "0.10", Base: "10"},
		{Rarity: 0, GettingType: 0, Multiplier: "2.00", Base: "1:1:100:20:0"},
		{Rarity: 2, GettingType: 5, Multiplier: "1.00", Base: "9"},
		{Rarity: 4, GettingType: 5, Multiplier: "x", Base: "-5"},
		{Rarity: 5, GettingType: 5, Multiplier: "0.7", Base: "--3"},
	})
	useCache(t, c)
	for _, tc := range []struct {
		unit  packets.UnitMst
		level int32
		want  int32
	}{
		{packets.UnitMst{Rarity: 3, GettingType: 1}, 1, 10},
		{packets.UnitMst{Rarity: 3, GettingType: 1}, 15, 11},
		{packets.UnitMst{Rarity: 0, GettingType: 0}, 7, 15},
		{packets.UnitMst{Rarity: 3, GettingType: 3}, 50, 0},
	} {
		if got := UnitDeliverPoints(&tc.unit, tc.level); got != tc.want {
			t.Errorf("unit %+v level %d: %d", tc.unit, tc.level, got)
		}
	}
	for rarity, want := range map[int32]int32{2: 10, 4: 0, 5: 0, 1: 0} {
		if got := ItemDeliverPoints(&packets.ItemMst{Rarity: packets.I32Str(rarity)}); got != want {
			t.Errorf("item rarity %d: %d", rarity, got)
		}
	}
	// "Merit Points x N" event (GeneralEventMst type 19).
	c.UserInfoResp().GeneralEvent = []packets.GeneralEventMst{{EventType: 3, Params: "9"}, {EventType: 19, Params: "3,1"}}
	if got := ItemDeliverPoints(&packets.ItemMst{Rarity: 2}); got != 30 {
		t.Errorf("rate x3: %d", got)
	}
	c.UserInfoResp().GeneralEvent = []packets.GeneralEventMst{{EventType: 19, Params: "x"}}
	if SellAchievePointRate() != 1 {
		t.Error("unreadable parameter")
	}

	for in, want := range map[string]int32{"-5abc": -5, "--5": 0, "": 0, "12:3": 12, "-": 0, "7": 7} {
		if got := deliverBase(&packets.AchievementDeliverRateMst{Base: in}); got != want {
			t.Errorf("base %q: %d", in, got)
		}
	}
	for in, want := range map[string]float32{"2.00": 2, " 0.5x": 0.5, "1e3": 1000, "1e": 1, "-.25": -0.25, ".": 0, "abc": 0, "1e99": 0} {
		if got := deliverMultiplier(&packets.AchievementDeliverRateMst{Multiplier: in}); got != want {
			t.Errorf("multiplier %q: %v", in, got)
		}
	}
}

// achievementCache returns a few achievements and Merit shop offers.
func achievementCache(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	setCacheField(t, c, "achievementSubjectMst", []packets.AchievementSubjectMst{
		{ID: 1000, Category: 1, CondType: 1, CondParam: "1", Point: 100},
		{ID: 3000, Category: 1, CondType: 1, CondParam: "10", Point: 100},
		{ID: 88010001, Category: 1, CondType: 1, CondParam: "1", RewardInfo: "3:0:50000:0:0"},
		{ID: 9000000, Category: 3, CondType: 4, CondParam: "10000", Point: 50},
		{ID: 63010, Category: 1, CondType: 15, CondParam: "1", Point: 1000, RewardInfo: "6:50792:1:1:0:1013400"},
		{ID: 89008881, Category: 2, CondType: 0, DispOrder: 8500, CondParam: "3", Point: 400},
	})
	setCacheField(t, c, "achievementTradeMst", []packets.AchievementTradeMst{
		{ID: 819, Price: 50, RewardInfo: "6:18830:1:1:0", LimitCount: 1},
		{ID: 91000059, Price: 50, RewardInfo: "4:800901:1:0", LimitCount: 400},
		{ID: 57140, Price: 1000, RewardInfo: "7:35200:1:0:0", LimitCount: 2},
	})
	setCacheField(t, c, "itemMst", []packets.ItemMst{{ID: 800901, ItemType: 4}, {ID: 35200, ItemType: 3}})
	setCacheField(t, c, "unitMst", []packets.UnitMst{{ID: 18830, Kind: 0}, {ID: 750006, Kind: 1}})
	initResp(c).ExtraPassiveSkills = []packets.ExtraPassiveSkillMst{{ID: 1013400}}
	return c
}

func TestAchievementsWithDB(t *testing.T) {
	c := achievementCache(t)
	useCache(t, c)
	now := unixAt(2026, time.November, 7, 12, 0, 0) // Saturday
	freezeClock(t, now)
	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	exec(t, d, "INSERT INTO user_team_archive (user_id, login_cnt) VALUES ('u1', 1);")
	exec(t, d, "UPDATE user_info SET achieve_point = 7 WHERE id = 'u1';")

	if info := noErr(LoadAchievementInfo(ctx, d, id)); info.ID != 7 {
		t.Fatalf("balance: %+v", info)
	}

	rows := noErr(LoadAchievementSubjects(ctx, d, id, 1, -1))
	got := map[string]packets.UserAchievementSubjectInfo{}
	for _, r := range rows {
		got[r.SubjectID] = r
	}
	if len(rows) != 4 || got["1000"].State != 2 || got["1000"].RewardReceived != 1 || got["3000"].State != 1 ||
		got["3000"].Progress != 1 || got["3000"].NeedCount != 10 || got["63010"].RewardReceived != 1 || got["1000"].TimeLeft != -1 {
		t.Fatalf("achievements: %+v", rows)
	}
	// Badges: 1000, 88010001 and 63010 in (1,1)/(1,15).
	if b := noErr(AchievementBadgeData(ctx, d, id)); b != "1:1:2,1:15:1" {
		t.Fatalf("badges: %q", b)
	}

	// Claimed: 2, no longer counted in the badge.
	exec(t, d, "INSERT INTO user_achievement_subjects (user_id, subject_id, reward_received) VALUES ('u1', '1000', 1);")
	rows = noErr(LoadAchievementSubjects(ctx, d, id, 0, 0))
	if rows[0].SubjectID != "1000" || rows[0].RewardReceived != 2 || len(rows) != 5 {
		t.Fatalf("after claim: %+v", rows)
	}
	if b := noErr(AchievementBadgeData(ctx, d, id)); b != "1:1:1,1:15:1" {
		t.Fatalf("badges after claim: %q", b)
	}
	if ok := noErr(AchievementComplete(ctx, d, id, &achievementSubjectsOf(c)[1])); ok {
		t.Fatal("3000 finished")
	}

	// The packed reward: into the Presents box.
	for _, tc := range []struct {
		packed string
		ok     bool
	}{{"", false}, {"99:1:1", false}, {"3:0:50000:0:0", true}, {"6:50792:1:1:0:1013400", true}, {"x:5", false}, {"4:20000:0", true}} {
		if got := noErr(GrantAchievementReward(ctx, d, id, tc.packed)); got != tc.ok {
			t.Errorf("%q: %v", tc.packed, got)
		}
	}
	presents := exec(t, d, "SELECT present_type, target_id, target_cnt, unit_extra_skill FROM user_presents ORDER BY present_id;")
	var list []string
	for _, r := range presents.Rows() {
		list = append(list, itoa(r.Int32("present_type"))+"/"+r.String("target_id")+"/"+itoa(r.Int32("target_cnt"))+"/"+itoa(r.Int32("unit_extra_skill")))
	}
	if !slices.Equal(list, []string{"3//50000/0", "6/50792/1/1013400", "4/20000/1/0"}) {
		t.Fatalf("gifts: %v", list)
	}

	// Merit shop: the weekly offer counts down, the count from another week reads 0, a sold-out
	// one-time offer is 0, otherwise -1.
	week := MeritShop.WeekAt(now)
	exec(t, d, "INSERT INTO user_achievement_trades (user_id, trade_id, count, period) VALUES ('u1', '819', 1, 0), ('u1', '91000059', 9, $1), ('u1', '57140', 1, 0);", week-1)
	trades := noErr(LoadAchievementTrades(ctx, d, id))
	if len(trades) != 3 || trades[0].Count != 1 || trades[0].State != 0 || trades[1].Count != 0 ||
		int64(trades[1].State) != MeritShop.SecondsToNextWeek(now) || trades[2].Count != 1 || trades[2].State != -1 {
		t.Fatalf("boutique: %+v", trades)
	}
}

func achievementSubjectsOf(c *cache.ServerCache) []packets.AchievementSubjectMst {
	return c.AchievementSubjectMst()
}

func TestWithCurrentBadge(t *testing.T) {
	useCache(t, achievementCache(t))
	freezeClock(t, unixAt(2026, time.November, 7, 12, 0, 0))
	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	for in, want := range map[string]string{
		"{}":              `{"h23iRjGN":{"dUujjBBK":"1:1:1,1:15:1"}}`,
		`{"a":1}`:         `{"a":1,"h23iRjGN":{"dUujjBBK":"1:1:1,1:15:1"}}`,
		`{"h23iRjGN":{}}`: `{"h23iRjGN":{}}`,
		"x":               "x",
		`[1]`:             `[1]`,
	} {
		if got := noErr(WithCurrentBadge(ctx, d, id, in)); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	// Without user_team_archive: login_cnt 0, achievement 1000 is not finished.
	if b := noErr(AchievementBadge(ctx, d, id)); b == nil || b.BadgeData != "1:1:1,1:15:1" {
		t.Fatalf("AchievementBadge: %+v", b)
	}
}

func TestMeritShop(t *testing.T) {
	useCppZone(t) // C++ days: 08:00 UTC
	monday := unixAt(2026, time.November, 9, 8, 0, 0)
	if MeritShop.SecondsToNextWeek(monday) != 604800 || MeritShop.SecondsToNextWeek(monday-1) != 1 ||
		MeritShop.WeekAt(monday) != MeritShop.WeekAt(monday-1)+1 {
		t.Fatal("week of the shop")
	}
	for in, want := range map[string][3]int32{
		"6:18830:1:1:0": {6, 18830, 1}, "4:800901:1:0": {4, 800901, 1}, " 6: 7": {6, 7, 1},
		"x": {0, 0, 0}, "6:": {0, 0, 0}, "6": {0, 0, 0}, "-4:-2": {-4, -2, 1},
	} {
		a, b, ok := scanTypeTarget(in)
		if a != want[0] || b != want[1] || ok != (want[2] == 1) {
			t.Errorf("%q: %d %d %v", in, a, b, ok)
		}
	}
	c := achievementCache(t)
	setCacheField(t, c, "achievementTradeMst", []packets.AchievementTradeMst{
		{ID: 1, RewardInfo: "6:750006:1"}, {ID: 2, RewardInfo: "6:18830:1"}, {ID: 3, RewardInfo: "4:800901:1"},
		{ID: 4, RewardInfo: "7:35200:1"}, {ID: 5, RewardInfo: "5:800901"}, {ID: 6, RewardInfo: "x"},
	})
	useCache(t, c)
	if got := MeritShop.WeeklyOfferIDs().Values(); !slices.Equal(got, []int32{1, 3, 5}) {
		t.Fatalf("offres hebdomadaires: %v", got)
	}
	if MeritShop.PeriodOf(&packets.AchievementTradeMst{ID: 2}, monday) != 0 ||
		MeritShop.PeriodOf(&packets.AchievementTradeMst{ID: 3}, monday) != MeritShop.WeekAt(monday) {
		t.Fatal("PeriodOf")
	}
}

func TestSoundRoom(t *testing.T) {
	c := cache.New()
	initResp(c).Sound = []packets.SoundMst{{ID: 1, Amount: 100}, {ID: 2, Amount: 50}, {ID: 3, Amount: 300}, {ID: 4, Amount: -1}}
	useCache(t, c)
	freezeClock(t, unixAt(2026, time.November, 7, 12, 0, 0))
	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	exec(t, d, "UPDATE user_info SET zel = 400 WHERE id = 'u1';")
	exec(t, d, "INSERT INTO user_sounds (user_id, sound_id) VALUES ('u1', 1);")

	if n := noErr(RecordBoughtSounds(ctx, d, id, nil)); n != 0 {
		t.Fatal("empty list")
	}
	// Owned (1), unknown (4, 9) rejected, duplicate (2) bought once, from cheapest to most
	// expensive.
	if n := noErr(RecordBoughtSounds(ctx, d, id, []int32{1, 3, 4, 9, 2, 2})); n != 2 {
		t.Fatalf("granted: %d", n)
	}
	if zel := queryInt(t, d, "SELECT zel FROM user_info WHERE id = 'u1';"); zel != 50 {
		t.Fatalf("zel: %d", zel)
	}
	owned := noErr(LoadOwnedSounds(ctx, d, id))
	var ids []int32
	for _, s := range owned {
		ids = append(ids, int32(s.SoundID))
		if s.UserID == nil || *s.UserID != "u1" {
			t.Fatal("user_id")
		}
	}
	if !slices.Equal(ids, []int32{1, 2, 3}) {
		t.Fatalf("tracks: %v", ids)
	}
	// Not enough Zel: only the affordable prefix.
	exec(t, d, "DELETE FROM user_sounds WHERE sound_id <> 1;")
	exec(t, d, "UPDATE user_info SET zel = 100 WHERE id = 'u1';")
	if n := noErr(RecordBoughtSounds(ctx, d, id, []int32{3, 2})); n != 1 {
		t.Fatalf("prefix: %d", n)
	}
	if zel := queryInt(t, d, "SELECT zel FROM user_info WHERE id = 'u1';"); zel != 50 {
		t.Fatalf("zel after prefix: %d", zel)
	}
}
