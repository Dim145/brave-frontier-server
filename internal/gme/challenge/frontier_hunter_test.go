package challenge

import (
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// frohunCache returns event 97 written by hand (scale, quests, grades, point, rank and MVP
// rewards).
func frohunCache(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := handCache(t)
	setCacheField(t, c, "activeChallengeID", int32(97))
	init := c.InitializeResp()
	init.Challenge = []packets.ChallengeMst{{ID: 96, Comment3: "old"}, {ID: 97, Comment3: "End comment"}}
	init.ChallengeHr = []packets.ChallengeHrMst{
		{ID: 1}, {ID: 2, PresentTyp: 8, TargetCnt: 5}, {ID: 3, PresentTyp: 10, TargetCnt: 1},
		{ID: 4, PresentTyp: 4, TargetID: 20000, TargetCnt: 0},
	}
	rate := "0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0.5"
	init.ChallengeMis = []packets.ChallengeMisMst{
		{ID: 97, MissionID: 1009701, ScoreRate: "1,2"},
		{ID: 97, MissionID: 1009700, ScoreRate: rate},
		{ID: 96, MissionID: 1009600, ScoreRate: rate},
	}
	init.ChallengeGrade = []packets.ChallengeGradeMst{
		{MissionID: 1009700, GradeID: 2, Scope: 1000}, {MissionID: 1009700, GradeID: 1, Scope: 0},
		{MissionID: 1009700, GradeID: 3, Scope: 5000}, {MissionID: 1009600, GradeID: 7, Scope: 1},
	}
	init.ChallengeReward = []packets.ChallengeRewardMst{
		{RewardID: 11, MissionID: 1009700, PointStart: 1000, RewardType: 8, TargetCnt: 3, RewardParam: "p"},
		{RewardID: 12, MissionID: 1009700, PointStart: 2000, RewardType: 10, TargetCnt: 2},
		{RewardID: 13, MissionID: 1009700, PointStart: 4500000, RewardType: 8, TargetCnt: 1},
	}
	first := packets.ChallengeRankRewardMst{FronhunID: 97, RankType: 1, RankMin: 1, RankMax: 1, RewardType: 10, TargetCnt: 1, Commentm: "First!"}
	init.ChallengeRankReward = []packets.ChallengeRankRewardMst{
		first, first, // the duplicates of some events
		{FronhunID: 97, RankType: 1, RankMin: 1, RankMax: 10, RewardType: 4, TargetID: 20001, TargetCnt: 2},
		{FronhunID: 97, RankType: 1, RankMin: 0, RankMax: 0, RewardType: 10, Commentm: "Not ranked"},
		{FronhunID: 97, RankType: 201, RankMin: 1, RankMax: 3, RewardType: 4, TargetID: 20002, TargetCnt: 1},
		{FronhunID: 96, RankType: 1, RankMin: 1, RankMax: 1, RewardType: 4, TargetID: 1, TargetCnt: 1},
	}
	init.ChallengeMvp = []packets.ChallengeMvpMst{
		{ID: 97, RankType: 201, MissionID: 0}, {ID: 97, RankType: 101, MissionID: 1009700},
		{ID: 97, RankType: 207, MissionID: 0}, {ID: 96, RankType: 202},
	}
	return c
}

func TestFrohunCycles(t *testing.T) {
	// UTC time zone: the C++ weeks (Monday 1970-01-05 00:00 UTC, steps of seven days).
	prevZone := gme.LocalZone
	gme.LocalZone = func() *time.Location { return time.UTC }
	t.Cleanup(func() { gme.LocalZone = prevZone })
	const FrohunCycleEpoch, FrohunCycleSeconds = int64(4 * 86400), int64(7 * 86400)
	for _, c := range []struct{ at, want int64 }{
		{FrohunCycleEpoch, 0}, {FrohunCycleEpoch - 1, -1}, {FrohunCycleEpoch + FrohunCycleSeconds - 1, 0},
		{FrohunCycleEpoch + FrohunCycleSeconds, 1}, {0, -1}, {FrohunCycleEpoch - FrohunCycleSeconds, -1},
		{FrohunCycleEpoch - FrohunCycleSeconds - 1, -2},
	} {
		if got := Frohun.CycleAt(c.at); got != c.want {
			t.Errorf("CycleAt(%d) = %d, want %d", c.at, got, c.want)
		}
	}
	monday := unixAt(2026, time.November, 2, 0, 0, 0)
	cycle := Frohun.CycleAt(monday)
	if Frohun.CycleStartsAt(cycle) != monday || Frohun.CycleAt(monday-1) != cycle-1 {
		t.Fatal("weeks start on Monday 00:00 UTC")
	}
	if term := weekTerm(cycle); term != "Nov 02 - Nov 08 (UTC)" {
		t.Fatalf("term %q", term)
	}
	for in, want := range map[string][]string{"": nil, "a,b,": {"a", "b"}, "a,,b": {"a", "", "b"}, ",": {""}, "a": {"a"}} {
		if got := split(in, ','); strings.Join(got, "|") != strings.Join(want, "|") || len(got) != len(want) {
			t.Errorf("split(%q) = %q", in, got)
		}
	}
	if parseInt(" 12x", 0) != 12 || parseInt("x", 7) != 7 || parseInt("", 3) != 3 || parseInt("-5", 0) != -5 {
		t.Error("parseInt")
	}
	if !safeID("Ab9") || safeID("a'b") || safeID("") || safeID(strings.Repeat("a", 33)) {
		t.Error("safeId")
	}
}

func TestFrohunEventData(t *testing.T) {
	frohunCache(t)
	data := eventData()
	if data.eventID != 97 || data.endComment != "End comment" || data.maxHr != 4 || Frohun.MaxHunterRank() != 4 {
		t.Fatalf("event %+v", data)
	}
	if q := Frohun.ActiveQuests(); len(q) != 2 || q[0] != 1009700 || q[1] != 1009701 {
		t.Fatalf("quests %v", q)
	}
	r := Frohun.QuestRules(1009700)
	if r == nil || r.ServicePercent != 0.5 || r.ScoreCap != 13_500_000 || r.EventID != 97 {
		t.Fatalf("rules %+v", r)
	}
	if r := Frohun.QuestRules(1009701); r.ServicePercent != 1.0 || r.ScoreCap != 9_999_999 {
		t.Fatalf("default rules %+v", r)
	}
	if Frohun.QuestRules(1009600) != nil {
		t.Fatal("quest of another event")
	}
	if g := data.grades.At(1009700); len(g) != 3 || g[0].score != 0 || g[2].grade != 3 {
		t.Fatalf("sorted grades %+v", g)
	}
	if len(data.rankRows) != 4 || len(data.mvpBoards) != 3 || data.mvpBoards[1].missionID != "1009700" {
		t.Fatalf("ranks %+v mvp %+v", data.rankRows, data.mvpBoards)
	}
}

// A won run then a lost one, checked by hand against FrontierHunter.cpp:
// service = llround(2500 × 0.5 / 100) = 13 (half up), rewards 11 and 12 paid once, HR 1 -> 3
// (HR 2 pays 5 gems), grade 2.
func TestFrohunSettleRun(t *testing.T) {
	frohunCache(t)
	d := newTestDB(t)
	now := unixAt(2026, time.November, 4, 10, 0, 0)
	freezeClock(t, now)
	a := insertUser(t, d, "A", 10)
	cycle := Frohun.CycleNow()

	if m, _ := Frohun.SettleRun(ctx, d, a, "{}", 1009600, true, 0, 0); m != "" {
		t.Fatal("quest of another event: nothing")
	}
	request := `{"ZYSWU9V1":[{"TPR79fyI":"2500","7cev0fzQ":"spark:3,overkill:2,junk,bbkill:x","pG2n1A28":"4"}]}`
	members := must(Frohun.SettleRun(ctx, d, a, request, 1009700, true, 100, 50))
	want := `"ZYSWU9V1":{"TPR79fyI":"2500","7cev0fzQ":"spark:3,overkill:2,junk,bbkill:x","pG2n1A28":"4"}` +
		`,"21BqKn8b":{"Cdv07KEU":"2","Najhr8m6":"100","HTVh8a65":"50","BSY9X6Mo":"0","vV4P53m7":"1","TPR79fyI":"13","5Z1LNoyH":"1.0"}` +
		`,"ZSC3t4Fv":[{"IkmC8gG2":"1","empaR60j":"1000","30Kw4WBa":"8","TdDHf59J":"0","wJsB35iH":"3","37moriMq":"p"},` +
		`{"IkmC8gG2":"1","empaR60j":"2000","30Kw4WBa":"10","TdDHf59J":"0","wJsB35iH":"2","37moriMq":""}]` +
		`,"cv9rC2KN":[{"j28VNcUW":"1009700","TPR79fyI":"2500","QG5kcBz6":"1"},{"j28VNcUW":"1009701","TPR79fyI":"0","QG5kcBz6":"1"}]` +
		`,"s7A3bGLe":{"TPR79fyI":"13","QG5kcBz6":"0","c5yZnpB4":"97","j0Uszek2":"1","s2gM3deu":"Nov 02 - Nov 08 (UTC)","2Cn0bWt9":"0","vV4P53m7":"1","WDUyI85C":"First!"}` +
		`,"kN2i7qds":{"Sv80kL5r":"3","38sHatGk":"3","6mh0jiKJ":"0","RHKA30s5":"0"}`
	if members != want {
		t.Fatalf("members\n%s\nwant\n%s", members, want)
	}
	row := exec(t, d, "SELECT * FROM user_frohun_scores WHERE user_id = 'A';").At(0)
	if row.Int64("cycle") != cycle || row.Int64("best_score") != 2500 || row.Int64("service") != 13 || row.Int64("runs") != 1 ||
		row.Int64("clears") != 1 || row.Int64("sparks") != 3 || row.Int64("overkills") != 2 || row.Int64("bbkills") != 0 ||
		row.Int64("sparks_at") != now || row.Int64("multikills_at") != 0 || row.Int64("updated_at") != now {
		t.Fatalf("score row")
	}
	if n := queryInt(t, d, "SELECT hunter_rank FROM user_info WHERE id = 'A';"); n != 3 {
		t.Fatalf("RC %d", n)
	}
	presents := exec(t, d, "SELECT present_type, target_id, target_cnt, description FROM user_presents ORDER BY present_id;")
	if presents.Len() != 2 || presents.At(0).Int32("target_cnt") != 3 || presents.At(1).Int32("target_cnt") != 5 ||
		presents.At(1).String("description") != "Frontier Hunter: Hunter Rank 2 reward" {
		t.Fatalf("gifts %v", presents.Rows())
	}

	// A defeat at the announced score: nothing recorded, row 0 empties the lists.
	freezeClock(t, now+60)
	members = must(Frohun.SettleRun(ctx, d, a,
		`{"ZYSWU9V1":{"TPR79fyI":9000,"7cev0fzQ":"spark:9"}}`, 1009700, false, 0, 0))
	if !strings.HasPrefix(members, `"ZYSWU9V1":{"TPR79fyI":"0","7cev0fzQ":"spark:9","pG2n1A28":"0"},"21BqKn8b":{"Cdv07KEU":"","Najhr8m6":"0","HTVh8a65":"0","BSY9X6Mo":"1","vV4P53m7":"1","TPR79fyI":"0"`) ||
		!strings.Contains(members, `"ZSC3t4Fv":[`+kNoRewardRow+`]`) {
		t.Fatalf("defeat %s", members)
	}
	row = exec(t, d, "SELECT * FROM user_frohun_scores WHERE user_id = 'A';").At(0)
	if row.Int64("best_score") != 2500 || row.Int64("runs") != 2 || row.Int64("clears") != 1 || row.Int64("sparks") != 3 ||
		row.Int64("runs_at") != now+60 || row.Int64("updated_at") != now || row.Int64("best_at") != now {
		t.Fatal("row after the defeat")
	}

	replay := must(Frohun.ReplayRun(ctx, d, a, 1009700))
	if !strings.HasPrefix(replay, `"21BqKn8b":{"Cdv07KEU":"","Najhr8m6":"0","HTVh8a65":"0","BSY9X6Mo":"1","vV4P53m7":"1","TPR79fyI":"0","5Z1LNoyH":"1.0"},"ZSC3t4Fv":[`) {
		t.Fatalf("replay %s", replay)
	}

	// MissionStart: the best before the run and the bests per quest.
	buffer := `{"x":1}`
	Frohun.AppendMissionStart(ctx, d, "A", 1009700, &buffer)
	if buffer != `{"x":1,"7B5Ue9kH":{"TPR79fyI":"2500"},"cv9rC2KN":[{"j28VNcUW":"1009700","TPR79fyI":"2500","QG5kcBz6":"1"},{"j28VNcUW":"1009701","TPR79fyI":"0","QG5kcBz6":"1"}]}` {
		t.Fatalf("MissionStart %s", buffer)
	}
	other := `{}`
	Frohun.AppendMissionStart(ctx, d, "A", 1009600, &other)
	if other != `{}` {
		t.Fatal("quest outside the event")
	}
}

// The finished week waits for its claim; the claim pays the rank (HR +1), the total ranking
// (item) and the sparks MVP, only once.
func TestFrohunLobbyAndClaim(t *testing.T) {
	frohunCache(t)
	d := newTestDB(t)
	now := unixAt(2026, time.November, 4, 10, 0, 0)
	freezeClock(t, now)
	a := insertUser(t, d, "A", 10)
	cycle := Frohun.CycleNow()
	exec(t, d, "INSERT INTO user_frohun_scores (user_id, cycle, mission_id, event_id, best_score, service, runs, sparks, sparks_at, service_at)"+
		" VALUES ('A', $1, 1009700, 97, 300, 50, 2, 4, 10, 10);", cycle-1)

	lobby := must(Frohun.LoadLobbyState(ctx, d, "A"))
	if lobby.Stat != FrohunStatRewards || lobby.Cycle != cycle-1 || lobby.Comment != "End comment" || lobby.Search != 50 ||
		lobby.Order != 1 || lobby.Term != "Oct 26 - Nov 01 (UTC)" {
		t.Fatalf("hall %+v", lobby)
	}

	reply := must(Frohun.ClaimRankRewards(ctx, a))
	want := `{"p73SJiWv":[` +
		`{"c5yZnpB4":"97","NH65Wj0f":"1","9w5e3ZJB":"0","j28VNcUW":"0","Sv80kL5r":"2","30Kw4WBa":"8","TdDHf59J":"0","wJsB35iH":"5","37moriMq":"0"},` +
		`{"c5yZnpB4":"97","NH65Wj0f":"1","9w5e3ZJB":"0","j28VNcUW":"0","Sv80kL5r":"1","30Kw4WBa":"4","TdDHf59J":"20001","wJsB35iH":"2","37moriMq":"0"},` +
		`{"c5yZnpB4":"97","NH65Wj0f":"2","9w5e3ZJB":"201","j28VNcUW":"0","Sv80kL5r":"1","30Kw4WBa":"4","TdDHf59J":"20002","wJsB35iH":"1","37moriMq":"0"}],` +
		`"s7A3bGLe":{"TPR79fyI":"0","QG5kcBz6":"0","c5yZnpB4":"97","j0Uszek2":"1","s2gM3deu":"Nov 02 - Nov 08 (UTC)","2Cn0bWt9":"0","vV4P53m7":"0","WDUyI85C":"Not ranked"},` +
		`"cv9rC2KN":[{"j28VNcUW":"1009700","TPR79fyI":"0","QG5kcBz6":"1"},{"j28VNcUW":"1009701","TPR79fyI":"0","QG5kcBz6":"1"}],` +
		`"kN2i7qds":{"Sv80kL5r":"2","38sHatGk":"3","6mh0jiKJ":"0","RHKA30s5":"0"}}`
	if reply != want {
		t.Fatalf("claim\n%s\nwant\n%s", reply, want)
	}
	claim := exec(t, d, "SELECT * FROM user_frohun_claims WHERE user_id = 'A';").At(0)
	if claim.Int64("cycle") != cycle-1 || claim.Int64("final_rank") != 1 || claim.Int64("service") != 50 ||
		claim.Int64("hr_before") != 1 || claim.Int64("hr_after") != 2 || claim.Int64("claimed_at") != now {
		t.Fatal("claim row")
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM user_presents WHERE user_id = 'A';"); n != 3 {
		t.Fatalf("gifts %d", n)
	}
	// Nothing to claim: no cards at all.
	if again := must(Frohun.ClaimRankRewards(ctx, a)); strings.Contains(again, "p73SJiWv") || !strings.HasPrefix(again, `{"s7A3bGLe":`) {
		t.Fatalf("second claim %s", again)
	}
}

// The boards: total, friends (relations in state 1), MVP; a Sandbox account does not appear
// in the normal pool.
func TestFrohunRanking(t *testing.T) {
	frohunCache(t)
	d := newTestDB(t)
	freezeClock(t, unixAt(2026, time.November, 4, 10, 0, 0))
	insertUser(t, d, "A", 10)
	insertUser(t, d, "B", 20)
	insertUser(t, d, "C", 30)
	exec(t, d, "UPDATE user_info SET sandbox_at = 1 WHERE id = 'C';")
	cycle := Frohun.CycleNow()
	for _, r := range []struct {
		user                   string
		service, sparks, runs  int64
		serviceAt, sparksAt, b int64
	}{{"A", 13, 3, 2, 50, 50, 2500}, {"B", 40, 0, 1, 60, 0, 900}, {"C", 100, 7, 1, 1, 1, 9000}} {
		exec(t, d, "INSERT INTO user_frohun_scores (user_id, cycle, mission_id, event_id, best_score, service, runs, sparks,"+
			" service_at, sparks_at, best_at) VALUES ($1, $2, 1009700, 97, $3, $4, $5, $6, $7, $8, 5);",
			r.user, cycle, r.b, r.service, r.runs, r.sparks, r.serviceAt, r.sparksAt)
	}
	exec(t, d, "INSERT INTO user_relations (user_id, other_id, state, created_at) VALUES ('A', 'B', 1, 0);")
	u := insertUnit(t, d, "B", 10011, 33)
	insertDeck(t, d, "B", 0, u, 0, 0)

	boards := must(Frohun.RankingJSON(ctx, d, "A"))
	rows := strings.Split(strings.Trim(boards, "[]"), "},{")
	if len(rows) != 7 {
		t.Fatalf("%d rows: %s", len(rows), boards)
	}
	wantB := `"h7eY3sAK":"B","B5JQyV8j":"name-B","2Fh3J7ng":"20","pn16CNah":"10011","4A6LzBxr":"33","U4pMNjy0":"40",` +
		`"pG2n1A28":"0","2Cn0bWt9":"1","vV4P53m7":"1","NH65Wj0f":"1","9w5e3ZJB":"0","j28VNcUW":"0","2pAyFjmZ":"1",` +
		`"jkldTrhL":"0","9i2xhMaJ":"1","iNy0ZU5M":"1","btZizNep":"1","RVVgyuor":"1"`
	if strings.TrimPrefix(rows[0], "{") != wantB {
		t.Fatalf("total, row 1\n%s\nwant\n%s", rows[0], wantB)
	}
	checks := []struct {
		i                                           int
		user, value, order, info, rankType, mission string
	}{
		{1, "A", "13", "2", "1", "0", "0"},           // total
		{2, "B", "40", "1", "0", "0", "0"},           // friends
		{3, "A", "13", "2", "0", "0", "0"},           // friends
		{4, "A", "3", "1", "2", "201", "0"},          // sparks MVP
		{5, "A", "2500", "1", "2", "101", "1009700"}, // best score MVP
		{6, "B", "900", "2", "2", "101", "1009700"},
	}
	for _, c := range checks {
		r := rows[c.i]
		for _, part := range []string{`"h7eY3sAK":"` + c.user + `"`, `"U4pMNjy0":"` + c.value + `"`, `"vV4P53m7":"` + c.order + `"`,
			`"NH65Wj0f":"` + c.info + `"`, `"9w5e3ZJB":"` + c.rankType + `"`, `"j28VNcUW":"` + c.mission + `"`} {
			if !strings.Contains(r, part) {
				t.Errorf("row %d without %s: %s", c.i, part, r)
			}
		}
	}
	if !strings.Contains(rows[1], `"pn16CNah":"10017","4A6LzBxr":"1"`) {
		t.Errorf("default leader: %s", rows[1])
	}
}

func TestHunterOrbs(t *testing.T) {
	handCache(t)
	const now = 1_800_000_000
	freezeClock(t, now)
	if HunterOrbCap() != 3 || HunterOrbRegenSeconds() != 10800 {
		t.Fatal("default values")
	}
	for _, c := range []struct {
		orbs, wantOrbs int32
		rest, wantRest int64
		wantTimer      int32
	}{
		{5, 3, 0, 0, 0},
		{1, 1, now + 100, now + 100, 100},
		{0, 1, now - 10, now - 10 + 10800, 10790},
		{0, 3, now - 2*10800 - 5, 0, 0},
		{1, 3, now - 10800 - 1, 0, 0},
		{2, 2, 0, 0, 0},
	} {
		orbs, rest := c.orbs, c.rest
		timer := DeriveHunterOrbs(&orbs, &rest)
		if orbs != c.wantOrbs || rest != c.wantRest || timer != c.wantTimer {
			t.Errorf("DeriveHunterOrbs(%d, %d) = %d, %d, %d", c.orbs, c.rest, orbs, rest, timer)
		}
	}

	d := newTestDB(t)
	a := insertUser(t, d, "A", 10)
	exec(t, d, "UPDATE user_info SET hunter_orbs = 0, hunter_orb_rest_ts = $1 WHERE id = 'A';", int64(now-10))
	team := must(LoadChallengeHeader(ctx, d, a, 7, 9))
	if string(packets.Marshal(&team)) != `{"Sv80kL5r":"7","38sHatGk":"1","6mh0jiKJ":"0","RHKA30s5":"10790","vvXp7Uek":"9"}` {
		t.Fatalf("header %s", packets.Marshal(&team))
	}
	if n := queryInt(t, d, "SELECT hunter_orb_rest_ts FROM user_info WHERE id = 'A';"); n != now-10+10800 {
		t.Fatalf("deadline rewritten %d", n)
	}
	missing := must(LoadChallengeHeader(ctx, d, gme.UserIdentity{UserID: "nobody"}, 1, 0))
	if missing.Aube != 3 || missing.AubeRestTimer != 0 {
		t.Fatalf("account absent %+v", missing)
	}
	if _, err := LoadHunterOrbRefresh(ctx, d, gme.UserIdentity{UserID: "nobody"}); err == nil ||
		err.Error() != "std::runtime_error: Missing Hunter Orb account" {
		t.Fatalf("LoadHunterOrbRefresh: %v", err)
	}

	// Spend: at the cap, the clock starts; while recharging, it does not move.
	exec(t, d, "UPDATE user_info SET hunter_orbs = 3, hunter_orb_rest_ts = 0 WHERE id = 'A';")
	if !must(SpendHunterOrb(ctx, d, a)) {
		t.Fatal("spending rejected")
	}
	_ = must(SpendHunterOrb(ctx, d, a))
	r := exec(t, d, "SELECT hunter_orbs, hunter_orb_rest_ts FROM user_info WHERE id = 'A';").At(0)
	if r.Int32("hunter_orbs") != 1 || r.Int64("hunter_orb_rest_ts") != now+10800 {
		t.Fatalf("after two spendings: %d %d", r.Int32("hunter_orbs"), r.Int64("hunter_orb_rest_ts"))
	}

	// Frontier Hunter start paid, then resent: a single orb.
	run1 := exec(t, d, "INSERT INTO user_mission_runs (user_id, mission_id) VALUES ('A', 1009700);").InsertID()
	state := must(ChargeHunterOrbForStart(ctx, a, 1009700, uint32(run1), "tag1"))
	if state == nil || state.Aube != 0 || state.AubeRestTimer != 10800 {
		t.Fatalf("paid start %+v", state)
	}
	freezeClock(t, now+5)
	run2 := exec(t, d, "INSERT INTO user_mission_runs (user_id, mission_id) VALUES ('A', 1009700);").InsertID()
	if !must(IsHunterOrbResend(ctx, d, a, 1009700, "tag1")) || must(IsHunterOrbResend(ctx, d, a, 1009700, "")) {
		t.Fatal("resend not recognised")
	}
	state = must(ChargeHunterOrbForStart(ctx, a, 1009700, uint32(run2), "tag1"))
	if state == nil || state.Aube != 0 || state.AubeRestTimer != 10795 {
		t.Fatalf("resend %+v", state)
	}
	if tag := queryString(t, d, "SELECT hunter_orb_tag FROM user_mission_runs WHERE serial = $1;", run1); tag != "" {
		t.Fatalf("old tag %q", tag)
	}
	if paid := queryInt(t, d, "SELECT hunter_orb_paid_at FROM user_mission_runs WHERE serial = $1;", run2); paid != now {
		t.Fatalf("time of payment %d", paid)
	}
	if open := queryInt(t, d, "SELECT open_mission_serial FROM user_info WHERE id = 'A';"); open != run2 {
		t.Fatalf("open battle %d", open)
	}
	// No orb left and not a resend: rejection.
	if state := must(ChargeHunterOrbForStart(ctx, a, 1009700, uint32(run2+1), "tag2")); state != nil {
		t.Fatalf("without orb %+v", state)
	}

	body := "{}"
	AppendHunterOrbs(&body, packets.HunterOrbRefresh{Aube: 2, AubeRestTimer: 10800})
	if body != `{"kN2i7qds":{"38sHatGk":"2","RHKA30s5":"10800"}}` {
		t.Fatalf("block %s", body)
	}
	body = `{"a":1}`
	AppendHunterOrbs(&body, packets.HunterOrbRefresh{})
	if body != `{"a":1,"kN2i7qds":{"38sHatGk":"0","RHKA30s5":"0"}}` {
		t.Fatalf("block %s", body)
	}
	if err := RestoreHunterOrbsToCap(ctx, d, a); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, d, "SELECT hunter_orbs FROM user_info WHERE id = 'A';"); n != 3 {
		t.Fatalf("cap %d", n)
	}
}

func TestIsFrontierHunterMission(t *testing.T) {
	c := handCache(t)
	var byDungeon = c.MissionsByDungeon()
	byDungeon.Set(10, []int32{1009700, 1009701})
	byDungeon.Set(20, []int32{3000001})
	byDungeon.Set(30, []int32{555})
	setCacheField(t, c, "dungeonMst", []packets.DungeonMst{{DungeonID: 10, DungeonType: 1}, {DungeonID: 20, DungeonType: 5}})
	if !IsFrontierHunterMission(1009701) || IsFrontierHunterMission(3000001) || IsFrontierHunterMission(555) ||
		IsFrontierHunterMission(42) {
		t.Fatal("IsFrontierHunterMission")
	}
}
