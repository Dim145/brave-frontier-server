package events

import (
	"slices"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

func TestChallengeWindow(t *testing.T) {
	useCppZone(t) // C++ days: 08:00 UTC
	// Monday 2026-11-09 08:00 UTC: the Monday window, until Tuesday 08:00.
	monday := unixAt(2026, time.November, 9, 8, 0, 0)
	w := Challenge.WindowAt(monday)
	if w.EndsAt != monday+86400 || !slices.Equal(w.SubjectIDs, []int32{89008881, 89008882, 89008883, 89008884, 89008885}) {
		t.Fatalf("Monday: %+v", w)
	}
	// Monday 07:59:59: still Sunday, so the weekend window.
	w = Challenge.WindowAt(monday - 1)
	saturday := Challenge.DayAt(monday) - 2
	if w.StartDay != saturday || w.EndsAt != monday || len(w.SubjectIDs) != 10 || w.SubjectIDs[0] != 89008906 {
		t.Fatalf("Sunday: %+v", w)
	}
	if got := Challenge.WindowAt(monday - 86400 - 3600); got.StartDay != saturday {
		t.Fatalf("samedi: %+v", got)
	}
	if Challenge.DayAt(0) != -1 || Challenge.DayAt(8*3600) != 0 || Challenge.WeekdayOf(0) != 3 || Challenge.WeekdayOf(-1) != 2 {
		t.Fatal("jours")
	}
	if !Challenge.IsChallengeID(89008881) || !Challenge.IsChallengeID(89008915) || Challenge.IsChallengeID(89008916) ||
		Challenge.IsChallengeID(89008880) {
		t.Fatal("IsChallengeID")
	}
}

func TestChallengeConditions(t *testing.T) {
	for _, tc := range []struct {
		disp  int32
		param string
		want  ChallengeCondition
	}{
		{8500, "3", ChallengeCondition{Kind: ChallengeQuestClears, Target: 3}},
		{8500, "0,3", ChallengeCondition{Kind: ChallengeQuestClears, Target: 3}},
		{8000, "3,5", ChallengeCondition{Kind: ChallengeArenaElementKills, Element: 3, Target: 5}},
		{6606, "3:30", ChallengeCondition{Kind: ChallengeQuestElementKills, Element: 3, Target: 30}},
		{8000, "7,5", ChallengeCondition{}},
		{8000, "5", ChallengeCondition{}},
		{6201, "100", ChallengeCondition{Kind: ChallengeBestSparks, Target: 100, HighWater: true}},
		{1234, "5", ChallengeCondition{}},
		{8500, "0", ChallengeCondition{}},
		{8500, "", ChallengeCondition{}},
		{8500, "99999999999", ChallengeCondition{Kind: ChallengeQuestClears, Target: 1_000_000_000}},
	} {
		s := packets.AchievementSubjectMst{DispOrder: packets.I32Str(tc.disp), CondParam: tc.param}
		if got := Challenge.ConditionOf(&s); got != tc.want {
			t.Errorf("%d %q: %+v", tc.disp, tc.param, got)
		}
	}

	won := Challenge.ProgressFromMissionEnd(`{"rXvA1E5y":[{"EcDR3f6M":"4","xFH5i4o8":2,"J3EBd90b":"-3",`+
		`"2z8kTtBy":"5","32edsbP0":"1200","U8uZLA34":"40","hoG2ieT5":"7","Fw2dr06x":"3:2,1:1,3:4,9:5,x"}]}`, true)
	if won.QuestClears != 1 || won.Overkills != 4 || won.MultiKills != 2 || won.Ailments != 0 || won.Criticals != 5 ||
		won.StrongerElemDamage != 1200 || won.BestSparks != 40 || won.BestBattleCrystals != 7 || won.QuestEnemies != 12 ||
		won.QuestElementKills[3] != 6 || won.QuestElementKills[1] != 1 {
		t.Fatalf("MissionEnd: %+v", won)
	}
	if lost := Challenge.ProgressFromMissionEnd(`{}`, false); !lost.Empty() {
		t.Fatalf("empty MissionEnd: %+v", lost)
	}

	c := cache.New()
	setCacheField(t, c, "unitMst", []packets.UnitMst{{ID: 10012, Element: 1}, {ID: 30011, Element: 3}})
	useCache(t, c)
	arena := Challenge.ProgressFromArenaEnd(`{"yTEvm85f":{"s92RgSwp":"1","Wnc6A31E":"2","GRCVD1i8":"1","Uy15wSJd":"2",`+
		`"EfwspXXo":"0","sQ2aMk8B":"10012,30011,30011,404,x"}}`, true)
	if arena.ArenaBattles != 1 || arena.ArenaWins != 1 || arena.ArenaFlawless != 1 || arena.ArenaOverkills != 2 ||
		arena.ArenaBbKills != 3 || arena.ArenaElementKills[1] != 1 || arena.ArenaElementKills[3] != 2 {
		t.Fatalf("ArenaBattleEnd: %+v", arena)
	}
	if lost := Challenge.ProgressFromArenaEnd(`{"yTEvm85f":[{"s92RgSwp":"1","XRoD9Hg7":"4"}]}`, false); lost.ArenaFlawless != 0 ||
		lost.ArenaWins != 0 || lost.ArenaBbKills != 4 {
		t.Fatalf("defeat: %+v", lost)
	}

	cond := ChallengeCondition{Kind: ChallengeQuestElementKills, Element: 3, Target: 30}
	if Challenge.AmountFor(cond, &won) != 6 || Challenge.AmountFor(ChallengeCondition{Kind: ChallengeArenaElementKills, Element: 9}, &arena) != 0 {
		t.Fatal("AmountFor")
	}
}

// challengeCache returns the canonical week, every challenge "Clear N Quests" (N = 2),
// except 89008882 "Produce N Sparks" (record) and 89008883 with no countable condition.
func challengeCache(t *testing.T, acceptCap int32) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	var rows []packets.AchievementSubjectMst
	for id := int32(89008881); id <= 89008915; id++ {
		s := packets.AchievementSubjectMst{ID: packets.I32Str(id), Category: 2, DispOrder: 8500, CondParam: "2", Point: 400}
		switch id {
		case 89008882:
			s.DispOrder, s.CondParam = 6201, "50"
		case 89008883:
			s.DispOrder = 1
		}
		rows = append(rows, s)
	}
	setCacheField(t, c, "achievementSubjectMst", rows)
	initResp(c).Defines.MaxAchievementChallengeAcceptCount = packets.I32Str(acceptCap)
	return c
}

func TestDailyChallenges(t *testing.T) {
	useCppZone(t) // C++ days: 08:00 UTC
	useCache(t, challengeCache(t, 3))
	monday := unixAt(2026, time.November, 9, 9, 0, 0)
	freezeClock(t, monday)
	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	accept := func(subject, flag int32) ChallengeAcceptResult {
		return noErr(AcceptDailyChallenge(ctx, d, id, subject, flag))
	}
	rowsOf := func() []string {
		var out []string
		for _, r := range noErr(LoadDailyChallengeRows(ctx, d, id)) {
			out = append(out, r.SubjectID+":"+itoa(int64(r.Progress))+"/"+itoa(int32(r.NeedCount))+":"+
				itoa(int32(r.State))+":"+itoa(int32(r.RewardReceived))+":"+itoa(int32(r.TimeLeft)))
		}
		return out
	}

	left := itoa(int32(unixAt(2026, time.November, 10, 8, 0, 0) - monday))
	// 89008883 (unknown condition) is not offered.
	want := []string{"89008881:0/2:0:0:" + left, "89008882:0/50:0:0:" + left, "89008884:0/2:0:0:" + left, "89008885:0/2:0:0:" + left}
	if got := rowsOf(); !slices.Equal(got, want) {
		t.Fatalf("new window:\n%v\n%v", got, want)
	}

	if accept(89008906, 1) != ChallengeNotOffered || accept(89008881, 1) != ChallengeStarted ||
		accept(89008881, 1) != ChallengeAlreadyHeld || accept(89008882, 1) != ChallengeStarted ||
		accept(89008884, 2) != ChallengeNotGivenUp || accept(89008884, 1) != ChallengeStarted ||
		accept(89008885, 1) != ChallengeCapReached || accept(89008884, 2) != ChallengeGaveUp ||
		accept(89008885, 1) != ChallengeStarted {
		t.Fatal("Start / Give Up")
	}

	// One battle: 1 quest (89008881: 1/2) and 30 sparks (89008882, record).
	gme.GameClock.Freeze(monday + 60)
	t.Cleanup(func() { gme.GameClock.Freeze(0) })
	p := ChallengeProgress{QuestClears: 1, BestSparks: 30}
	if err := AdvanceDailyChallenges(ctx, d, id, &p); err != nil {
		t.Fatal(err)
	}
	p = ChallengeProgress{BestSparks: 20}
	_ = AdvanceDailyChallenges(ctx, d, id, &p)
	p = ChallengeProgress{QuestClears: 5, BestSparks: 60}
	_ = AdvanceDailyChallenges(ctx, d, id, &p)
	_ = AdvanceDailyChallenges(ctx, d, id, &ChallengeProgress{})
	left = itoa(int32(unixAt(2026, time.November, 10, 8, 0, 0) - monday - 60))
	want = []string{"89008881:2/2:2:1:-1", "89008882:50/50:2:1:-1", "89008884:0/2:0:0:" + left, "89008885:2/2:2:1:-1"}
	if got := rowsOf(); !slices.Equal(got, want) {
		t.Fatalf("after the battles:\n%v\n%v", got, want)
	}
	if n := noErr(DailyChallengesClaimable(ctx, d, id)); n != 3 {
		t.Fatalf("claimable: %d", n)
	}
	if !noErr(ClaimDailyChallenge(ctx, d, id, 89008881)) || noErr(ClaimDailyChallenge(ctx, d, id, 89008881)) ||
		noErr(ClaimDailyChallenge(ctx, d, id, 89008884)) {
		t.Fatal("ClaimDailyChallenge")
	}

	// Tuesday: challenge 89008882, finished and unclaimed, stays on top; 89008885 too; a
	// challenge started and expired gives a notice (state 3) only once.
	exec(t, d, "UPDATE user_daily_challenges SET state = 1, progress = 1, reward_received = 0 WHERE subject_id = 89008881;")
	tuesday := monday + 86400
	gme.GameClock.Freeze(tuesday)
	got := rowsOf()
	if len(got) != 8 || got[0] != "89008882:50/50:2:1:-1" || got[1] != "89008885:2/2:2:1:-1" ||
		got[2] != "89008886:0/2:0:0:"+itoa(int32(82800)) || got[7] != "89008881:1/2:3:0:0" {
		t.Fatalf("Tuesday: %v", got)
	}
	if got := rowsOf(); len(got) != 7 {
		t.Fatalf("repeated notice: %v", got)
	}
	// The limit counts the leftovers; an id kept on top has no Start.
	if accept(89008886, 1) != ChallengeStarted || accept(89008887, 1) != ChallengeCapReached {
		t.Fatal("limit with the leftovers")
	}
	if !noErr(ClaimDailyChallenge(ctx, d, id, 89008882)) {
		t.Fatal("claim of a leftover")
	}
	if accept(89008887, 1) != ChallengeStarted {
		t.Fatal("after claim")
	}
	// The settled attempts of past windows were purged at Start.
	if n := queryInt(t, d, "SELECT COUNT(*) FROM user_daily_challenges WHERE window_day < $1;", Challenge.DayAt(tuesday)); n != 1 {
		t.Fatalf("purge: %d past rows", n)
	}

	// Category 2 achievements go through this table in the list.
	rows := noErr(LoadAchievementSubjects(ctx, d, id, 2, 0))
	if len(rows) != 6 || rows[0].SubjectID != "89008885" {
		t.Fatalf("achievement list (2, 0): %+v", rows)
	}
	if rows := noErr(LoadAchievementSubjects(ctx, d, id, 2, 1)); len(rows) != 0 {
		t.Fatalf("subcategory 1: %+v", rows)
	}
	if b := noErr(AchievementBadgeData(ctx, d, id)); b != "2:0:1" {
		t.Fatalf("badge: %q", b)
	}
}
