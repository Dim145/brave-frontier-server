package admincore

// Batch W13: Frontier Hunter. Current event, survey week and rankings (the same as the
// game's), claims, a player's Frontier Hunter.

import (
	"fmt"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/challenge"
	"bfserver/internal/packets"
)

// hunterTables returns two events (97, the last one, is current), its two quests (5001 at
// 2.5 % service, 5002 at the default rate), five Hunter Ranks, four MVP boards (best on
// 5001, sparks, participations, and "helped" that nothing counts), and rank rewards:
// HR +2 and three items for places 1 to 10, the fallback for unranked players.
func hunterTables(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	init := c.InitializeResp()
	init.Challenge = []packets.ChallengeMst{{ID: 96, DungeonID: 900, Description: "Old hunt"}, {ID: 97, DungeonID: 901, Description: "Hunt"}}
	setCacheField(t, c, "activeChallengeID", int32(97))
	init.ChallengeMis = []packets.ChallengeMisMst{
		{ID: 97, MissionID: 5001, ScoreRate: "0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,2.5"},
		{ID: 97, MissionID: 5002, ScoreRate: "0"},
		{ID: 96, MissionID: 4001, ScoreRate: "0"},
	}
	for hr := 1; hr <= 5; hr++ {
		init.ChallengeHr = append(init.ChallengeHr, packets.ChallengeHrMst{ID: packets.I32Str(hr), PresentTyp: 4, TargetID: 21000, TargetCnt: 1})
	}
	init.ChallengeMvp = []packets.ChallengeMvpMst{
		{ID: 97, RankType: 101, MissionID: 5001, Title: "MVP Heaven Sword"},
		{ID: 97, RankType: 201, Title: "MVP Spark Geyser"},
		{ID: 97, RankType: 206, Title: "MVP Challenger"},
		{ID: 97, RankType: 207, Title: "MVP Ally Savior"},
		{ID: 96, RankType: 202, Title: "Old board"},
	}
	init.ChallengeRankReward = []packets.ChallengeRankRewardMst{
		{RewardID: 7001, FronhunID: 97, RankType: 1, RankMin: 1, RankMax: 10, RewardType: 10, TargetCnt: 2, Commentm: "Top"},
		{RewardID: 7002, FronhunID: 97, RankType: 1, RankMin: 1, RankMax: 10, RewardType: 4, TargetID: 21000, TargetCnt: 3, Commentm: "Top"},
		{RewardID: 7003, FronhunID: 97, RankType: 1, RankMin: 0, RankMax: 0, RewardType: 10, Commentm: "Welcome"},
		{RewardID: 6001, FronhunID: 96, RankType: 1, RankMin: 1, RankMax: 5, RewardType: 10, TargetCnt: 9},
	}
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	return c
}

// score adds a user_frohun_scores row, with its reach instants at at.
func hunterScore(t *testing.T, d *db.DB, user string, cycle, mission, best, service, runs, sparks, at int64) {
	t.Helper()
	exec(t, d, "INSERT INTO user_frohun_scores (user_id, cycle, mission_id, event_id, best_score, service, runs, clears, sparks,"+
		" updated_at, best_at, service_at, runs_at, sparks_at) VALUES ($1, $2, $3, 97, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);",
		user, cycle, mission, best, service, runs, runs, sparks, at, at, at, at, at)
}

func boardText(entries []HunterEntry) string {
	out := ""
	for _, e := range entries {
		out += fmt.Sprintf("%d:%s=%d ", e.Order, e.UserID, e.Value)
	}
	return out
}

func TestHunterEventAndWeek(t *testing.T) {
	hunterTables(t)
	s, d := newService(t)
	clockAt(t, raidT0)

	ev := HunterEventNow()
	if ev.ID != 97 || ev.Description != "Hunt" || ev.DungeonID != 901 || ev.Events != 2 || ev.MaxRank != 5 || len(ev.Quests) != 2 || len(ev.Boards) != 4 {
		t.Fatalf("event: %+v", ev)
	}
	if q := ev.Quests[0]; q.MissionID != 5001 || q.ServicePercent != 2.5 || q.ScoreCap != 9_999_999 {
		t.Fatalf("quest: %+v", q)
	}
	if ev.Quests[1].ServicePercent != 1 || !ev.Boards[0].Counted || ev.Boards[3].Counted || ev.Boards[0].MissionID != "5001" || ev.Boards[1].MissionID != "0" {
		t.Fatalf("quests and boards: %+v %+v", ev.Quests, ev.Boards)
	}
	if rw := HunterRankRewards(); len(rw) != 3 || rw[0].ID != 7001 || rw[0].Type != HunterRewardRank || rw[1].TargetID != 21000 || rw[2].Comment != "Welcome" {
		t.Fatalf("rank rewards: %+v", rw)
	}

	cycle := HunterCycleNow()
	if cycle != challenge.Frohun.CycleAt(raidT0) {
		t.Fatalf("week %d", cycle)
	}
	// P1 and P2 tied on service: P2 reached it first. P3 is in Sandbox. A player without
	// service (GHOST, unknown to user_info) is ranked nowhere.
	exec(t, d, "UPDATE user_info SET sandbox_at = 1 WHERE id = 'P3';")
	hunterScore(t, d, "P1", cycle, 5001, 80000, 300, 2, 40, raidT0-100)
	hunterScore(t, d, "P1", cycle, 5002, 20000, 200, 1, 5, raidT0-90)
	hunterScore(t, d, "P2", cycle, 5001, 90000, 500, 4, 10, raidT0-500)
	hunterScore(t, d, "P3", cycle, 5001, 99000, 900, 9, 99, raidT0-10)
	hunterScore(t, d, "GHOST", cycle, 5001, 70000, 0, 3, 77, raidT0-5)
	hunterScore(t, d, "P1", cycle-1, 5001, 60000, 700, 1, 1, raidT0-700000)

	w, err := s.HunterWeek(ctx, cycle, false)
	if err != nil {
		t.Fatal(err)
	}
	if !w.Current || w.Players != 2 || w.Service != 1000 || w.Runs != 7 || w.Starts != challenge.Frohun.CycleStartsAt(cycle) || w.Ends-w.Starts != 7*86400 {
		t.Fatalf("week: %+v", w)
	}
	if got := boardText(w.Total.Entries); got != "1:P2=500 2:P1=500 " || w.Total.Entries[0].Name != "Bob" || w.Total.Entries[1].Runs != 3 {
		t.Fatalf("total ranking: %s", got)
	}
	if len(w.MVP) != 4 || boardText(w.MVP[0].Entries) != "1:P2=90000 2:P1=80000 " || boardText(w.MVP[1].Entries) != "1:P1=45 2:P2=10 " ||
		boardText(w.MVP[2].Entries) != "1:P2=4 2:P1=3 " || len(w.MVP[3].Entries) != 0 || w.MVP[0].Ranked != 2 {
		t.Fatalf("MVP boards: %+v", w.MVP)
	}
	// The Sandbox pool, separately.
	sb, err := s.HunterWeek(ctx, cycle, true)
	if err != nil || sb.Players != 1 || boardText(sb.Total.Entries) != "1:P3=900 " || !sb.Sandbox {
		t.Fatalf("Sandbox pool: %+v %v", sb, err)
	}
	// The previous week.
	last, err := s.HunterWeek(ctx, cycle-1, false)
	if err != nil || last.Current || last.Players != 1 || boardText(last.Total.Entries) != "1:P1=700 " {
		t.Fatalf("previous week: %+v %v", last, err)
	}

	// The same boards as the game (ChallengeRanking, total and MVP): P2 sees the current
	// week, P3 its Sandbox pool, and P1, whose lobby is waiting for a claim, the previous
	// week.
	for player, mine := range map[string]HunterWeek{"P2": w, "P3": sb, "P1": last} {
		text, err := challenge.Frohun.RankingJSON(ctx, d, player)
		if err != nil {
			t.Fatal(err)
		}
		boards, err := playerHunterBoards(text)
		if err != nil {
			t.Fatal(err)
		}
		want := map[int64]string{HunterRankTotal: boardText(mine.Total.Entries)}
		for _, b := range mine.MVP {
			want[b.RankType] = boardText(b.Entries)
		}
		seen := 0
		for _, b := range boards {
			if b.Kind == 0 {
				continue // the friends board is specific to the player
			}
			key := b.RankType
			if b.Kind == 1 {
				key = HunterRankTotal
			}
			if got := boardText(b.Entries); got != want[key] {
				t.Fatalf("%s, board %d: the game %q, the admin %q", player, key, got, want[key])
			}
			seen++
		}
		if seen != 4 {
			t.Fatalf("%s: %d board(s) compared", player, seen)
		}
	}
}

func TestPlayerHunterAndClaims(t *testing.T) {
	hunterTables(t)
	s, d := newService(t)
	clockAt(t, raidT0)
	prev := gme.TheDb()
	gme.SetDb(d)
	t.Cleanup(func() { gme.SetDb(prev) })
	cycle := HunterCycleNow()

	if _, err := s.PlayerHunter(ctx, "nope"); AsError(err) != ErrNoPlayer {
		t.Fatalf("unknown player: %v", err)
	}
	p, err := s.PlayerHunter(ctx, "P2")
	if err != nil || p.Rank != 1 || p.MaxRank != 5 || p.Orbs != 3 || p.RewardsWaiting() || len(p.Week) != 0 || len(p.Claims) != 0 || p.Cycle != cycle {
		t.Fatalf("nothing at all: %+v %v", p, err)
	}

	// P1: a finished week with service (to claim), and the current week.
	hunterScore(t, d, "P1", cycle-1, 5001, 60000, 700, 2, 1, raidT0-700000)
	hunterScore(t, d, "P1", cycle, 5001, 80000, 300, 2, 40, raidT0-100)
	hunterScore(t, d, "P2", cycle, 5001, 90000, 500, 4, 10, raidT0-500)
	exec(t, d, "INSERT INTO user_frohun_rewards (user_id, cycle, reward_id, paid_at) VALUES ('P1', $1, 31, $2);", cycle, raidT0-100)
	exec(t, d, "INSERT INTO user_relations (user_id, other_id, state, created_at) VALUES ('P1', 'P2', 1, 0);")

	p, err = s.PlayerHunter(ctx, "P1")
	if err != nil {
		t.Fatal(err)
	}
	if !p.RewardsWaiting() || p.Lobby.Cycle != cycle-1 || p.Lobby.Search != 700 || p.Lobby.Order != 1 || len(p.Pending) != 1 || p.Pending[0] != cycle-1 {
		t.Fatalf("hall: %+v", p)
	}
	if len(p.Week) != 1 || p.Week[0].Best != 80000 || p.Week[0].Service != 300 || !p.Week[0].Active || len(p.Paid) != 1 || p.Paid[0] != 31 {
		t.Fatalf("week: %+v", p.Week)
	}
	// The lobby shows the finished week: the boards are its own (only P1 has service there),
	// with the friends board.
	kinds := map[int64]int{}
	for _, b := range p.Boards {
		kinds[b.Kind]++
	}
	if kinds[1] != 1 || kinds[0] != 1 || boardText(p.Boards[0].Entries) != "1:P1=700 " {
		t.Fatalf("boards of the player: %+v", p.Boards)
	}
	claims, pending, err := s.HunterClaims(ctx, 20)
	if err != nil || len(claims) != 0 || len(pending) != 1 || pending[0].UserID != "P1" || pending[0].Cycle != cycle-1 {
		t.Fatalf("claims: %+v %+v %v", claims, pending, err)
	}

	// The player claims in the game: HR 1 → 3, three items and the rewards of ranks 2 and 3.
	if _, err := challenge.Frohun.ClaimRankRewards(ctx, gme.UserIdentity{UserID: "P1"}); err != nil {
		t.Fatal(err)
	}
	p, err = s.PlayerHunter(ctx, "P1")
	if err != nil || p.Rank != 3 || p.RewardsWaiting() || len(p.Pending) != 0 || len(p.Claims) != 1 || p.Lobby.Cycle != cycle {
		t.Fatalf("after the claim: %+v %v", p, err)
	}
	if c := p.Claims[0]; c.Cycle != cycle-1 || c.FinalRank != 1 || c.Service != 700 || c.HRBefore != 1 || c.HRAfter != 3 || c.EventID != 97 || c.ClaimedAt != raidT0 {
		t.Fatalf("claim: %+v", c)
	}
	// The current week: P2 ahead of P1 in the total; P2, P1's friend, in their friends board.
	var friends, total string
	for _, b := range p.Boards {
		switch b.Kind {
		case 0:
			friends = boardText(b.Entries)
		case 1:
			total = boardText(b.Entries)
		}
	}
	if total != "1:P2=500 2:P1=300 " || friends != "1:P2=500 2:P1=300 " {
		t.Fatalf("total %q, friends %q", total, friends)
	}
	claims, pending, err = s.HunterClaims(ctx, 20)
	if err != nil || len(claims) != 1 || claims[0].Name != "Alice" || len(pending) != 0 {
		t.Fatalf("claims: %+v %+v %v", claims, pending, err)
	}
}
