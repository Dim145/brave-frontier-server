package challenge

import (
	"testing"
	"time"

	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

func unixAt(y int, m time.Month, d, h, min, s int) int64 {
	return time.Date(y, m, d, h, min, s, 0, time.UTC).Unix()
}

// The season follows the calendar month of the game clock (UTC-8).
func TestColosseumSeason(t *testing.T) {
	useCppZone(t) // C++ days: 08:00 UTC
	freezeClock(t, unixAt(2026, time.November, 1, 7, 59, 59))
	if s := Colosseum.CurrentSeason(); s != "202610" {
		t.Fatalf("season %s", s)
	}
	freezeClock(t, unixAt(2026, time.November, 1, 8, 0, 0))
	if s := Colosseum.CurrentSeason(); s != "202611" {
		t.Fatalf("season %s", s)
	}
	for in, want := range map[string]string{"202610": "October 2026", "2026": "2026", "202613": "202613",
		"2026ab": "2026ab", "202601": "January 2026"} {
		if got := Colosseum.SeasonTitle(in); got != want {
			t.Errorf("SeasonTitle(%q) = %q", in, got)
		}
	}
	if Colosseum.ClassName(2) != "Conqueror Class" || Colosseum.ClassName(5) != "Colosseum" {
		t.Error("ClassName")
	}
	if Colosseum.MaxUnitCost(1) != 999 {
		t.Error("MaxUnitCost without MST")
	}
}

func TestColosseumSyncTicketsAndSeasonClose(t *testing.T) {
	handCache(t)
	d := newTestDB(t)
	now := unixAt(2026, time.November, 10, 12, 0, 0)
	freezeClock(t, now)
	a := insertUser(t, d, "A", 10)
	insertUser(t, d, "B", 10)
	insertUser(t, d, "C", 10)

	// A class left on September (4 battles, 300 CBP) and one without a battle.
	exec(t, d, "INSERT INTO user_colosseum_class (user_id, class_id, season_id, points, season_battle_cnt)"+
		" VALUES ('A', 2, '202609', 300, 4);")
	exec(t, d, "INSERT INTO user_colosseum_class (user_id, class_id, season_id, points, season_battle_cnt)"+
		" VALUES ('A', 3, '202609', 900, 0);")
	// B already closed above, C not yet back above, and a lower C.
	exec(t, d, "INSERT INTO user_colosseum_season (user_id, season_id, class_id, points, position, battle_cnt)"+
		" VALUES ('B', '202609', 2, 500, 1, 3);")
	exec(t, d, "INSERT INTO user_colosseum_class (user_id, class_id, season_id, points, season_battle_cnt)"+
		" VALUES ('C', 2, '202609', 400, 1);")

	if err := Colosseum.Sync(ctx, d, a); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, d, "SELECT colosseum_tickets FROM user_info WHERE id = 'A';"); n != 10 {
		t.Fatalf("tickets %d", n)
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM user_colosseum_class WHERE user_id = 'A' AND season_id = '202611';"); n != 4 {
		t.Fatalf("classes of season %d", n)
	}
	// Final position: 1 + B (archived) + C (pending) = 3, 30 gems.
	if p := queryInt(t, d, "SELECT position FROM user_colosseum_season WHERE user_id = 'A' AND class_id = 2;"); p != 3 {
		t.Fatalf("place %d", p)
	}
	if n := queryInt(t, d, "SELECT COUNT(*) FROM user_colosseum_season WHERE user_id = 'A';"); n != 1 {
		t.Fatalf("archived seasons %d (the class without a battle does not count)", n)
	}
	present := exec(t, d, "SELECT present_type, target_id, target_cnt, description FROM user_presents WHERE user_id = 'A';")
	if present.Len() != 1 || present.At(0).Int32("present_type") != 8 || present.At(0).String("target_id") != "" ||
		present.At(0).Int32("target_cnt") != 30 ||
		present.At(0).String("description") != "Colosseum September 2026 season, Conqueror Class: #3" {
		t.Fatalf("gift %v", present.Rows())
	}
	wantNotice := "The September 2026 Colosseum season has ended.<br>Conqueror Class: #3 (300 CBP), 30 Gems<br>" +
		"Your rewards are in your Gift Box."
	if n := queryString(t, d, "SELECT notice FROM user_colosseum WHERE user_id = 'A';"); n != wantNotice {
		t.Fatalf("summary %q", n)
	}

	// The summary goes out once with the hub, then is cleared.
	info := must(Colosseum.LoadUserInfo(ctx, d, "A", true))
	if info[0].RewardInfo != wantNotice || info[0].DurationID != "202611" || info[0].StageID != "1" || info[0].CategoryID != "1" {
		t.Fatalf("user_info %+v", info[0])
	}
	if info := must(Colosseum.LoadUserInfo(ctx, d, "A", true)); info[0].RewardInfo != "" {
		t.Fatal("summary delivered twice")
	}
	durations := must(Colosseum.LoadDurations(ctx, d, "A"))
	if len(durations) != 2 || durations[0].Title != "November 2026 Season" || durations[1].DurationID != "202609" {
		t.Fatalf("durations %+v", durations)
	}
	past := must(Colosseum.LoadPastRankings(ctx, d, "A"))
	if len(past) != 1 || past[0].Position != 3 || past[0].Cbp != 300 || past[0].ClassID != 2 {
		t.Fatalf("past rankings %+v", past)
	}

	// Same game day: no new tickets; the next day (08:00 UTC): topped up to 10, never
	// beyond what one has.
	exec(t, d, "UPDATE user_info SET colosseum_tickets = 3 WHERE id = 'A';")
	_ = Colosseum.Sync(ctx, d, a)
	if n := queryInt(t, d, "SELECT colosseum_tickets FROM user_info WHERE id = 'A';"); n != 3 {
		t.Fatalf("tickets on the same day %d", n)
	}
	freezeClock(t, unixAt(2026, time.November, 11, 8, 0, 0))
	_ = Colosseum.Sync(ctx, d, a)
	if n := queryInt(t, d, "SELECT colosseum_tickets FROM user_info WHERE id = 'A';"); n != 10 {
		t.Fatalf("tickets on the next day %d", n)
	}
	exec(t, d, "UPDATE user_info SET colosseum_tickets = 15 WHERE id = 'A';")
	freezeClock(t, unixAt(2026, time.November, 12, 8, 0, 0))
	_ = Colosseum.Sync(ctx, d, a)
	if n := queryInt(t, d, "SELECT colosseum_tickets FROM user_info WHERE id = 'A';"); n != 15 {
		t.Fatalf("tickets beyond 10 %d", n)
	}
	if day := queryInt(t, d, "SELECT ticket_day FROM user_colosseum WHERE user_id = 'A';"); day != gme.GameDayAt(gme.UnixNow()) {
		t.Fatalf("ticket_day %d", day)
	}
}

func TestColosseumClassesAndStages(t *testing.T) {
	handCache(t)
	d := newTestDB(t)
	freezeClock(t, unixAt(2026, time.November, 10, 12, 0, 0))
	a := insertUser(t, d, "A", 10)
	b := insertUser(t, d, "B", 10)
	_ = Colosseum.Sync(ctx, d, a)
	_ = Colosseum.Sync(ctx, d, b)
	exec(t, d, "UPDATE user_colosseum_class SET points = 120, season_battle_cnt = 2, battle_cnt = 5, all_series_win = 2"+
		" WHERE user_id = 'A' AND class_id = 1;")
	exec(t, d, "UPDATE user_colosseum_class SET points = 300, season_battle_cnt = 1 WHERE user_id = 'B' AND class_id = 1;")
	exec(t, d, "INSERT INTO colosseum_battle (attacker_id, defender_id, class_id) VALUES ('A', 'B', 3);")

	classes := must(Colosseum.LoadClasses(ctx, d, "A"))
	if len(classes) != 4 || classes[0].Position != 2 || classes[0].TotalCbp != 120 || classes[0].BattleCnt != 5 ||
		classes[0].AllSeriesWinCnt != 2 || classes[1].Position != 0 || classes[2].BattleNum != "1" ||
		classes[0].AtkParty != "[]" || classes[0].Units != "[]" || classes[3].DefSupportID != 400 {
		t.Fatalf("classes %+v", classes)
	}

	if s := must(Colosseum.CurrentStage(ctx, d, "A")); s != 1 {
		t.Fatalf("stage %d", s)
	}
	// The six rewards of chest 1 taken: chest 2 opens by itself.
	for _, id := range []int{101, 102, 103, 104, 105, 106} {
		exec(t, d, "INSERT INTO user_colosseum_reward (user_id, reward_id) VALUES ('A', $1);", id)
	}
	if s := must(Colosseum.CurrentStage(ctx, d, "A")); s != 2 {
		t.Fatalf("stage after chest 1 %d", s)
	}
	if err := Colosseum.MoveToStage(ctx, d, "A", 4); err != nil {
		t.Fatal(err)
	}
	_ = Colosseum.MoveToStage(ctx, d, "A", 3) // never backwards
	if s := must(Colosseum.CurrentStage(ctx, d, "A")); s != 4 {
		t.Fatalf("moved stage %d", s)
	}
	if Colosseum.NextStage(1) != 2 || Colosseum.NextStage(4) != 0 || Colosseum.NextStage(9) != 0 {
		t.Error("NextStage")
	}
	if rows := Colosseum.StageRows(3); len(rows) != 2 || rows[0].StageID != 3 || rows[1].StageName != "Champion's Market" {
		t.Fatalf("StageRows %+v", rows)
	}
	rewards := must(Colosseum.RewardRows(ctx, d, "A", 1))
	if len(rewards) != 6 || rewards[0].ReceiveStatus != 2 || rewards[0].TargetID != "0" || rewards[2].TargetID != "60133" {
		t.Fatalf("rewards %+v", rewards)
	}
	if r := Colosseum.FindReward(405); r == nil || !r.Repeatable || Colosseum.FindReward(999) != nil {
		t.Fatal("FindReward")
	}
}

// The hub: Colosseum groups, arena position and HUD with the day's tickets.
func TestColosseumHubBody(t *testing.T) {
	handCache(t)
	d := newTestDB(t)
	freezeClock(t, unixAt(2026, time.November, 10, 12, 0, 0))
	a := insertUser(t, d, "A", 10)
	body := must(Colosseum.HubBody(ctx, d, a))
	var resp packets.ColosseumHubResp
	if err := packets.UnmarshalStrict([]byte(body), &resp); err != nil {
		t.Fatalf("%v\n%s", err, body)
	}
	if len(resp.Classes) != 4 || len(resp.UserInfo) != 1 || len(resp.Durations) != 1 || len(resp.PastRankings) != 0 ||
		len(resp.ArenaInfo) != 1 || resp.TeamInfo.ColosseumTicket != 10 || resp.TeamInfo.FightRestTimer != 0 {
		t.Fatalf("hub %s", body)
	}
	if string(packets.Marshal(&resp)) != body {
		t.Fatal("round trip")
	}
}
