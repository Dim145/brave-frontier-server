package challenges

// Colosseum, Arena, daily tasks and challenges: read-only pages, a player's states.

import (
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/gme"
	"bfserver/internal/gme/challenge"
	"bfserver/internal/gme/events"
)

func TestColosseumAndArenaPages(t *testing.T) {
	e := newEnv(t)
	b := e.owner()

	r := b.get("/challenges/colosseum")
	checkPage(t, "empty colosseum", r, 200, "Colosseum", "January 2027", "Hero Class", "squad cost 55 at most", "0 ranked",
		"See the Sandbox pool", "Nobody is ranked")
	checkPage(t, "empty arena", b.get("/challenges/arena"), 200, "Arena", "Nobody is ranked", "Champion", "Newbie")

	// The game creates the rows; Alice and Bob fought in class 1 this month and last month
	// (Bob came back, his December place is archived).
	for _, u := range []string{"P1", "P2", "P3"} {
		if err := challenge.Colosseum.Sync(ctx, e.db, gme.UserIdentity{UserID: u}); err != nil {
			t.Fatal(err)
		}
		if err := challenge.Arena.EnsureStanding(ctx, e.db, u); err != nil {
			t.Fatal(err)
		}
	}
	e.exec("UPDATE user_colosseum_class SET points = 300, season_battle_cnt = 4, battle_cnt = 9, win_cnt = 5 WHERE user_id = 'P1' AND class_id = 1;")
	e.exec("UPDATE user_colosseum_class SET points = 500, season_battle_cnt = 6, battle_cnt = 6, win_cnt = 6 WHERE user_id = 'P2' AND class_id = 1;")
	e.exec("UPDATE user_colosseum_class SET points = 900, season_battle_cnt = 2, season_id = '202612' WHERE user_id = 'P3' AND class_id = 1;")
	e.exec("INSERT INTO user_colosseum_season (user_id, season_id, class_id, points, position, battle_cnt) VALUES ('P2', '202612', 1, 800, 2, 7);")
	e.exec("UPDATE user_colosseum SET cbp = 70, total_cbp = 420 WHERE user_id = 'P1';")
	e.exec("UPDATE user_arena SET points = 300, rank_id = 3, max_rank_id = 3, battle_cnt = 10, win_cnt = 4 WHERE user_id IN ('P1', 'P2');")
	e.exec("UPDATE user_arena SET points = 120, rank_id = 2, battle_cnt = 2, win_cnt = 1 WHERE user_id = 'P3';")

	r = b.get("/challenges/colosseum")
	checkPage(t, "colosseum", r, 200, "2 ranked", "Bob", "Alice", "December 2026", `href="/challenges/players/P2/colosseum"`, "Battles of the season")
	before(t, "class 1", r.body, ">Bob<", ">Alice<")
	absent(t, "colosseum", r, "Cara")
	r = b.get("/challenges/colosseum?season=202612")
	checkPage(t, "past season", r, 200, "December 2026", "over", "Cara", "Bob", "archived place", "not back yet", "Current season", "Closing")
	before(t, "December", r.body, ">Cara<", ">Bob<")
	checkPage(t, "unreadable season", b.get("/challenges/colosseum?season=abc"), 200, "January 2027")
	checkPage(t, "upcoming season", b.get("/challenges/colosseum?season=209901"), 200, "January 2027")
	checkPage(t, "Sandbox pool", b.get("/challenges/colosseum?pool=sandbox"), 200, "Sandbox pool", "0 ranked")

	r = b.get("/challenges/arena")
	checkPage(t, "arena", r, 200, "Alice", "Bob", "Cara", "Champion · 4 win(s)", "Fighter · 1 win(s)", `href="/challenges/players/P3/arena"`, "Rank")
	// Tie on points: the same place.
	if n := strings.Count(r.body, `<td data-label="Place" class="num">1</td>`); n != 2 {
		t.Errorf("tied places: %d row(s) at place 1", n)
	}
	if !strings.Contains(r.body, `<td data-label="Place" class="num">3</td>`) {
		t.Error("the third place is missing")
	}
	checkPage(t, "overview", b.get("/challenges"), 200, `href="/challenges/colosseum"`, "The season of the month ends on", `href="/challenges/arena"`, "Always open. <strong>3 players</strong> are ranked.")

	// A player.
	r = b.get("/challenges/players/P1/colosseum")
	checkPage(t, "Alice's Colosseum", r, 200, "CBP to spend", "420", "Hero Class", "January 2027", "Their classes", `href="/players/P1/currencies"`)
	r = b.get("/challenges/players/P3/colosseum")
	checkPage(t, "Cara's Colosseum", r, 200, "season over: not back yet", "202612")
	r = b.get("/challenges/players/P2/colosseum")
	checkPage(t, "Bob's Colosseum", r, 200, "Past seasons (1)", "December 2026", `href="/challenges/colosseum?season=202612"`)
	r = b.get("/challenges/players/P1/arena")
	checkPage(t, "Alice's Arena", r, 200, "Champion", "40%", "Records", "Win streak in attack", "in the normal pool")
	// The pages wrote nothing: the daily tickets are completed only by the game.
	e.exec("INSERT INTO gumi_live_users (id, last_login_at) VALUES ('G4', 0);")
	e.exec("INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ('P4', 'G4', '', 'Dan', 3);")
	checkPage(t, "new player, Colosseum", b.get("/challenges/players/P4/colosseum"), 200, "never entered the Colosseum")
	checkPage(t, "new player, Arena", b.get("/challenges/players/P4/arena"), 200, "never fought in the Arena")
	if n := e.one("SELECT COUNT(*) AS n FROM user_colosseum WHERE user_id = 'P4';").Int64("n") +
		e.one("SELECT COUNT(*) AS n FROM user_arena WHERE user_id = 'P4';").Int64("n"); n != 0 {
		t.Fatalf("the pages created %d row(s)", n)
	}
	v := e.viewer()
	checkPage(t, "viewer", v.get("/challenges/colosseum"), 200, "Bob")
	checkPage(t, "viewer, arena", v.get("/challenges/arena"), 200, "Bob")

	// Beyond ten rows, the next ones are collapsed; an orphan row of the database (without a
	// player) is counted as the game counts it, without an empty link.
	for i := 5; i <= 13; i++ {
		n := strconv.Itoa(i)
		e.exec("INSERT INTO gumi_live_users (id, last_login_at) VALUES ($1, 0);", "G"+n)
		e.exec("INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ($1, $2, '', $3, 3);", "P"+n, "G"+n, "Extra"+n)
		e.exec("INSERT INTO user_arena (user_id, points, battle_cnt) VALUES ($1, $2, 1);", "P"+n, 50+i)
	}
	e.exec("INSERT INTO user_arena (user_id, points, battle_cnt) VALUES ('', 5000, 1);")
	r = b.get("/challenges/arena")
	checkPage(t, "folded arena", r, 200, "See the next 3 row(s)", "row without a player", "Arena ranking by points, continued",
		"Extra13", "Extra5")
	absent(t, "folded arena", r, `href="/challenges/players//arene"`)
	before(t, "folded arena", r.body, "row without a player", ">Alice<")
	before(t, "folded arena", r.body, "See the next 3 row(s)", ">Extra7<")
}

func TestDailyPages(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	rotation := events.DailyTaskRotation(events.DailyTaskToday())
	window := events.Challenge.WindowAt(t0)

	r := b.get("/challenges/tasks")
	checkPage(t, "daily tasks", r, 200, "Daily tasks and challenges", "Task "+rotation[0], "Task "+rotation[2], "Do "+rotation[1]+" twice",
		"All finished: 5 more Brave Point(s)", "Out of the rotation today", "Daily challenge", "Clear 3 Quests.", "not offered",
		"Potion prize", "2 × Potion (item 21000)", "tier at 100 BP earned", "1 gems", "data-countdown", "3 at most", "no limit",
		"Summon Tickets", "2 summon ticket")
	absent(t, "daily tasks", r, "&lt;br&gt;", "4294967295", "SUMMON_TICKET")

	alice := gme.UserIdentity{UserID: "P1"}
	if err := events.AdvanceDailyTask(ctx, e.db, alice, rotation[0], 2, nil); err != nil {
		t.Fatal(err)
	}
	if err := events.AdvanceDailyTask(ctx, e.db, alice, rotation[1], 1, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := events.AcceptDailyChallenge(ctx, e.db, alice, window.SubjectIDs[0], 1); err != nil {
		t.Fatal(err)
	}
	if err := events.AdvanceDailyChallenges(ctx, e.db, alice, &events.ChallengeProgress{QuestClears: 2}); err != nil {
		t.Fatal(err)
	}
	e.exec("INSERT INTO user_daily_task_claims (user_id, prize_id, claim_count) VALUES ('P1', 1, 2), ('P1', 3, 7), ('P1', 4, 1);")

	r = b.get("/challenges/players/P1/tasks")
	checkPage(t, "Alice's tasks", r, 200, "Brave Points", "done · 10 BP", "2 / 2", "1 / 2", "0 / 2", "in progress", "2 / 3", "not started", "not offered",
		"Bundles already claimed (3)", "2 time(s) out of 3", "2 × Potion (item 21000)", "7 time(s), no limit", "Summon Tickets", "1 time(s) out of 1")
	absent(t, "Alice's tasks", r, "&lt;br&gt;", "4294967295", "SUMMON_TICKET")
	checkPage(t, "Bob's tasks", b.get("/challenges/players/P2/tasks"), 200, "0 / 2", "not started")
	checkPage(t, "overview", b.get("/challenges"), 200, `href="/challenges/tasks"`, "3 tasks and", "there is nothing to set")
	checkPage(t, "figures of the day", b.get("/challenges/tasks"), 200, "player(s) today")
	// Each tab of the profile responds.
	for _, tabKey := range []string{"raid", "frontier-gate", "frontier-hunter", "colosseum", "arena", "tasks"} {
		checkPage(t, "tab "+tabKey, b.get("/challenges/players/P1/"+tabKey), 200, "Challenges of Alice", `aria-current="page"`)
	}
	// The reading recorded no expired challenge (the game, for its part, records them as it
	// reads them).
	if n := e.one("SELECT COUNT(*) AS n FROM user_daily_challenges WHERE fail_notified = 1;").Int64("n"); n != 0 {
		t.Fatalf("the page wrote to user_daily_challenges (%d)", n)
	}
	checkPage(t, "viewer", e.viewer().get("/challenges/tasks"), 200, "Daily challenge")
}
