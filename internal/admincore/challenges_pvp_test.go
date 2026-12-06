package admincore

// Batch W13: Colosseum, Arena, daily tasks and challenges, read-only. The positions and
// progress are the game's: the tests make the game write, then compare.

import (
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/challenge"
	"bfserver/internal/gme/events"
	"bfserver/internal/packets"
)

// pvpTables returns the Colosseum classes, three arena ranks, six daily tasks, two rewards
// and the challenges of the window open at raidT0.
func pvpTables(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	setCacheField(t, c, "colosseumClassMst", []packets.ColosseumClassMst{{ID: 1, MaxCost: 55}, {ID: 2, MaxCost: 40}})
	init := c.InitializeResp()
	init.ArenaRanks = []packets.ArenaRankMst{{ID: 1, Name: "Newbie", RankPointStart: 0, RankPointEnd: 99},
		{ID: 2, Name: "Fighter", RankPointStart: 100, RankPointEnd: 299}, {ID: 3, Name: "Champion", RankPointStart: 300, RankPointEnd: 999999}}
	for _, code := range events.KDailyTaskCodes {
		init.DailyTasks = append(init.DailyTasks, packets.DailyTaskMst{Key: code, Title: "Task " + code, Desc: "Do " + code, TaskCount: 2, TaskBravePts: 10})
	}
	init.DailyTaskBonuses.BonusBravePoints = 5
	init.DailyTaskPrizes = []packets.DailyTaskPrizeMst{
		{ID: 1, Title: "Potion", PresentType: 4, RewardID: 21000, RewardCount: 1, BravePointsCost: 10, MaxClaimCount: 3},
		{ID: 2, Title: "Gem", PresentType: 8, RewardCount: 1, BravePointsCost: 100, MaxClaimCount: 1, MilestonePrize: true},
	}
	var subjects []packets.AchievementSubjectMst
	for i, id := range events.Challenge.WindowAt(raidT0).SubjectIDs {
		order, param := packets.I32Str(8500), "3" // "Clear 3 Quests."
		if i == 1 {
			order, param = 1, "9" // a condition the server cannot count
		}
		subjects = append(subjects, packets.AchievementSubjectMst{ID: packets.I32Str(id), Name: "Challenge", Description: "Clear 3 Quests.",
			Category: 2, DispOrder: order, CondParam: param})
	}
	setCacheField(t, c, "achievementSubjectMst", subjects)
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	return c
}

func colosseumFight(t *testing.T, d *db.DB, user string, class, points, battles int64) {
	t.Helper()
	exec(t, d, "UPDATE user_colosseum_class SET points = $1, season_battle_cnt = $2, battle_cnt = battle_cnt + $3, win_cnt = win_cnt + 1"+
		" WHERE user_id = $4 AND class_id = $5;", points, battles, battles, user, class)
}

func TestColosseumSeason(t *testing.T) {
	useCppZone(t) // C++ days: 08:00 UTC
	pvpTables(t)
	s, d := newService(t)
	// The December 2026 season: Alice 300 CBP, Bob 500, Alicia (Sandbox) 900.
	clockAt(t, raidT0-20*86400)
	if ColosseumSeasonNow() != "202612" {
		t.Fatalf("season %s", ColosseumSeasonNow())
	}
	exec(t, d, "UPDATE user_info SET sandbox_at = 1 WHERE id = 'P3';")
	for _, u := range []string{"P1", "P2", "P3"} {
		if err := challenge.Colosseum.Sync(ctx, d, gme.UserIdentity{UserID: u}); err != nil {
			t.Fatal(err)
		}
	}
	colosseumFight(t, d, "P1", 1, 300, 4)
	colosseumFight(t, d, "P2", 1, 500, 6)
	colosseumFight(t, d, "P3", 1, 900, 9)
	colosseumFight(t, d, "P1", 2, 50, 1)

	season, err := s.ColosseumSeason(ctx, "202612", false)
	if err != nil || !season.Current || season.Title != "December 2026" || season.Players != 2 || len(season.Boards) != int(challenge.ColosseumClassCount) {
		t.Fatalf("current season: %+v %v", season, err)
	}
	if b := season.Boards[0]; b.Class.Name.In("en") != "Hero Class" || b.Class.MaxCost != 55 || b.Ranked != 2 || len(b.Entries) != 2 ||
		b.Entries[0].UserID != "P2" || b.Entries[0].Order != 1 || b.Entries[0].Name != "Bob" || b.Entries[1].Order != 2 || b.Entries[1].Battles != 4 {
		t.Fatalf("class 1: %+v", b)
	}
	if season.Ends-season.Starts != 31*86400 || season.Starts%86400 != 8*3600 {
		t.Fatalf("bounds: %d to %d", season.Starts, season.Ends)
	}
	// The live positions are the game's.
	for _, e := range season.Boards[0].Entries {
		pos, err := challenge.Colosseum.LivePosition(ctx, d, e.UserID, 1, int32(e.Points), int32(e.Battles))
		if err != nil || int64(pos) != e.Order {
			t.Fatalf("%s: place %d, the game %d (%v)", e.UserID, e.Order, pos, err)
		}
	}
	if sb, _ := s.ColosseumSeason(ctx, "202612", true); sb.Players != 1 || sb.Boards[0].Entries[0].UserID != "P3" || !sb.Sandbox {
		t.Fatalf("Sandbox pool: %+v", sb)
	}
	if _, err := s.ColosseumSeason(ctx, "2026-12", false); AsError(err) == nil {
		t.Fatalf("unreadable season: %v", err)
	}

	// January 2027: the season is over. Bob comes back (the game archives his position and pays
	// him), Alice not yet: the December ranking keeps both, at the game's positions.
	clockAt(t, raidT0)
	if ColosseumSeasonNow() != "202701" {
		t.Fatalf("season %s", ColosseumSeasonNow())
	}
	if err := challenge.Colosseum.Sync(ctx, d, gme.UserIdentity{UserID: "P2"}); err != nil {
		t.Fatal(err)
	}
	past, err := s.ColosseumSeason(ctx, "202612", false)
	if err != nil || past.Current || past.Players != 2 || len(past.Past) != 1 || past.Past[0] != "202612" {
		t.Fatalf("past season: %+v %v", past, err)
	}
	if e := past.Boards[0].Entries; len(e) != 2 || e[0].UserID != "P2" || !e[0].Closed || e[0].Order != 1 || e[1].UserID != "P1" || e[1].Closed || e[1].Order != 2 {
		t.Fatalf("December, class 1: %+v", e)
	}
	if err := challenge.Colosseum.Sync(ctx, d, gme.UserIdentity{UserID: "P1"}); err != nil {
		t.Fatal(err)
	}
	past, _ = s.ColosseumSeason(ctx, "202612", false)
	for _, e := range past.Boards[0].Entries {
		got := one(t, d, "SELECT position FROM user_colosseum_season WHERE user_id = $1 AND season_id = '202612' AND class_id = 1;", e.UserID).Int64("position")
		if got != e.Order || !e.Closed {
			t.Fatalf("%s: place %d, archived by the game %d", e.UserID, e.Order, got)
		}
	}
	// The current season starts from zero: nobody is ranked in it before fighting.
	now, _ := s.ColosseumSeason(ctx, "202701", false)
	if !now.Current || now.Players != 0 || len(now.Boards[0].Entries) != 0 {
		t.Fatalf("January: %+v", now)
	}

	// A player's Colosseum.
	colosseumFight(t, d, "P1", 1, 120, 2)
	exec(t, d, "UPDATE user_colosseum SET cbp = 70, total_cbp = 420 WHERE user_id = 'P1';")
	colo, _, err := s.PlayerPvp(ctx, "P1")
	if err != nil || !colo.Known || colo.CBP != 70 || colo.TotalCBP != 420 || colo.Tickets != int64(challenge.ColosseumDailyTickets) ||
		colo.Stage != 1 || colo.Season != "202701" || len(colo.Classes) != int(challenge.ColosseumClassCount) || len(colo.Past) != 2 {
		t.Fatalf("Colosseum of P1: %+v %v", colo, err)
	}
	if c := colo.Classes[0]; c.Position != 1 || c.Points != 120 || c.Stale || c.Class.Name.In("en") != "Hero Class" || c.Battles != 6 {
		t.Fatalf("class 1 of P1: %+v", c)
	}
	if p := colo.Past[0]; p.SeasonID != "202612" || p.Title != "December 2026" || p.Position != 2 || p.Points != 300 || p.Class != "Hero Class" {
		t.Fatalf("past season of P1: %+v", p)
	}
	// Alicia has not come back: her classes stayed on December.
	colo, _, _ = s.PlayerPvp(ctx, "P3")
	if !colo.Classes[0].Stale || colo.Classes[0].SeasonID != "202612" || colo.Classes[0].Position != 0 || colo.Classes[0].Points != 900 {
		t.Fatalf("class left on a finished season: %+v", colo.Classes[0])
	}
	if _, _, err := s.PlayerPvp(ctx, "nope"); AsError(err) != ErrNoPlayer {
		t.Fatalf("unknown player: %v", err)
	}
	st, err := s.ColosseumStats(ctx)
	if err != nil || st.Players != 3 || st.OpenBattles != 0 {
		t.Fatalf("figures: %+v %v", st, err)
	}
}

func TestArenaBoard(t *testing.T) {
	pvpTables(t)
	s, d := newService(t)
	clockAt(t, raidT0)
	for _, u := range []struct {
		id     string
		points int64
		rank   int64
	}{{"P1", 300, 3}, {"P2", 300, 3}, {"P3", 120, 2}} {
		if err := challenge.Arena.EnsureStanding(ctx, d, u.id); err != nil {
			t.Fatal(err)
		}
		exec(t, d, "UPDATE user_arena SET points = $1, rank_id = $2, max_rank_id = $3, battle_cnt = 10, win_cnt = 4 WHERE user_id = $4;",
			u.points, u.rank, u.rank, u.id)
	}
	exec(t, d, "INSERT INTO arena_battle (attacker_id, defender_id, enemy_team, enemy_party, enemy_units, status) VALUES ('P1', 'P2', '', '', '', 0);")

	b, err := s.ArenaBoard(ctx, false)
	if err != nil || b.Ranked != 3 || b.OpenBattles != 1 || b.Battles != 30 || len(b.Entries) != 3 {
		t.Fatalf("ranking: %+v %v", b, err)
	}
	// Tie: the same position, like the game (1 + those who have more points).
	if b.Entries[0].Order != 1 || b.Entries[1].Order != 1 || b.Entries[2].Order != 3 || b.Entries[2].UserID != "P3" || b.Entries[2].Rank != 2 {
		t.Fatalf("places: %+v", b.Entries)
	}
	for _, e := range b.Entries {
		info, err := challenge.Arena.LoadArenaInfo(ctx, d, gme.UserIdentity{UserID: e.UserID})
		if err != nil || int64(info[0].CurrentPosition) != e.Order {
			t.Fatalf("%s: place %d, the game %d (%v)", e.UserID, e.Order, info[0].CurrentPosition, err)
		}
	}
	exec(t, d, "UPDATE user_info SET sandbox_at = 1 WHERE id = 'P3';")
	if b, _ = s.ArenaBoard(ctx, false); b.Ranked != 2 {
		t.Fatalf("normal pool: %+v", b)
	}
	if b, _ = s.ArenaBoard(ctx, true); b.Ranked != 1 || b.Entries[0].UserID != "P3" || b.Entries[0].Order != 1 {
		t.Fatalf("Sandbox pool: %+v", b)
	}
	if ranks := ArenaRanks(); len(ranks) != 3 || ranks[1].Name != "Fighter" || ranks[1].Starts != 100 {
		t.Fatalf("ranks: %+v", ranks)
	}

	_, arena, err := s.PlayerPvp(ctx, "P1")
	if err != nil || !arena.Known || arena.Standing.Points != 300 || arena.RankName != "Champion" || arena.Position != 1 ||
		arena.OpenBattles != 1 || arena.WinRate().In("en") != "40%" || arena.WinRate().In("fr") != "40 %" || arena.Orbs != 3 || arena.OrbMax != 3 {
		t.Fatalf("Arena of P1: %+v %v", arena, err)
	}
	// A player who never fought: the default values, no row created.
	exec(t, d, "INSERT INTO gumi_live_users (id, last_login_at) VALUES ('GUMI-D4', 0);")
	exec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ('P4', 'GUMI-D4', '', 'Dan', 3);")
	colo, arena, err := s.PlayerPvp(ctx, "P4")
	if err != nil || arena.Known || arena.Standing.RankID != 1 || arena.WinRate().In("en") != "—" || colo.Known || len(colo.Classes) != 0 {
		t.Fatalf("new player: %+v %+v %v", colo, arena, err)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM user_arena WHERE user_id = 'P4';").Int64("n") +
		one(t, d, "SELECT COUNT(*) AS n FROM user_colosseum WHERE user_id = 'P4';").Int64("n"); n != 0 {
		t.Fatalf("the read created %d row(s)", n)
	}
}

func TestDailyOverviewAndPlayer(t *testing.T) {
	useCppZone(t) // C++ days: 08:00 UTC
	pvpTables(t)
	s, d := newService(t)
	clockAt(t, raidT0)
	alice := gme.UserIdentity{UserID: "P1"}

	o, err := s.DailyOverview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if o.Day != events.DailyTaskToday() || len(o.Tasks) != events.KDailyTasksPerDay || len(o.Others) != 3 || len(o.Prizes) != 2 || o.Bonus != 5 ||
		o.NextReset <= raidT0 || o.NextReset-raidT0 > 86400 || o.NextReset%86400 != 8*3600 {
		t.Fatalf("view of the day: %+v", o)
	}
	rotation := events.DailyTaskRotation(o.Day)
	for i, task := range o.Tasks {
		if task.Key != rotation[i] || task.Needed != 2 || task.Points != 10 || task.Done != 0 {
			t.Fatalf("task %d: %+v, rotation %v", i, task, rotation)
		}
	}
	window := events.Challenge.WindowAt(raidT0)
	if o.WindowEnds != window.EndsAt || len(o.Challenges) != len(window.SubjectIDs) || o.Challenges[0].Target != 3 || o.Challenges[1].Target != 0 ||
		o.Challenges[1].StateLabel().In("en") != "not offered" || !o.Prizes[1].Milestone || o.TaskPlayers != 0 {
		t.Fatalf("challenges and prizes: %+v", o)
	}

	// The game advances Alice: one task finished (10 BP), one started; one challenge begun.
	if err := events.AdvanceDailyTask(ctx, d, alice, rotation[0], 2, nil); err != nil {
		t.Fatal(err)
	}
	if err := events.AdvanceDailyTask(ctx, d, alice, rotation[1], 1, nil); err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO user_daily_task_claims (user_id, prize_id, claim_count) VALUES ('P1', 1, 2);")
	first, third := window.SubjectIDs[0], window.SubjectIDs[2]
	if res, err := events.AcceptDailyChallenge(ctx, d, alice, first, 1); err != nil || res != events.ChallengeStarted {
		t.Fatalf("challenge started: %v %v", res, err)
	}
	if err := events.AdvanceDailyChallenges(ctx, d, alice, &events.ChallengeProgress{QuestClears: 2}); err != nil {
		t.Fatal(err)
	}
	// A challenge finished the day before, reward not claimed.
	exec(t, d, "INSERT INTO user_daily_challenges (user_id, window_day, subject_id, state, progress, reward_received) VALUES ('P1', $1, $2, 2, 3, 0);",
		window.StartDay-1, third)
	before := one(t, d, "SELECT COUNT(*) AS n FROM user_daily_challenges WHERE fail_notified = 1;").Int64("n")

	p, err := s.PlayerDaily(ctx, "P1")
	if err != nil {
		t.Fatal(err)
	}
	if p.Points != 10 || p.PointsTotal != 10 || len(p.Tasks) != 3 || !p.Tasks[0].Finished() || p.Tasks[1].Done != 1 || p.Tasks[1].Finished() ||
		p.Tasks[2].Done != 0 || len(p.Prizes) != 1 || p.Prizes[0].Claimed != 2 {
		t.Fatalf("tasks of Alice: %+v", p)
	}
	if len(p.Challenges) != len(window.SubjectIDs) || !p.Challenges[0].Leftover || p.Challenges[0].ID != int64(third) ||
		p.Challenges[0].StateLabel().In("en") != "completed, reward to claim" {
		t.Fatalf("challenges of Alice: %+v", p.Challenges)
	}
	var started *DailyChallenge
	for i := range p.Challenges {
		if p.Challenges[i].ID == int64(first) {
			started = &p.Challenges[i]
		}
	}
	if started == nil || started.State != 1 || started.Progress != 2 || started.StateLabel().In("en") != "in progress" {
		t.Fatalf("challenge in progress: %+v", started)
	}
	// The read noted nothing (the game, on the other hand, marks expired challenges when reading
	// them).
	if after := one(t, d, "SELECT COUNT(*) AS n FROM user_daily_challenges WHERE fail_notified = 1;").Int64("n"); after != before {
		t.Fatal("the read wrote to user_daily_challenges")
	}
	if o, _ = s.DailyOverview(ctx); o.TaskPlayers != 1 || o.ChallengePlayers != 1 {
		t.Fatalf("figures of the day: %+v", o)
	}
	if _, err := s.PlayerDaily(ctx, "nope"); AsError(err) != ErrNoPlayer {
		t.Fatalf("unknown player: %v", err)
	}
}
