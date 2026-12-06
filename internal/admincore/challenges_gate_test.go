package admincore

// Batch W13: Frontier Gate. Gates and rewards, a player's progress, audited reset (the
// run, one gate, everything).

import (
	"strings"
	"testing"

	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/mission"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// gateTables returns three gates (the third without a dungeon: the server does not offer
// it); gate 1 pays 1 000 zel at floor 5 and two items at 100 000 points, plus an FG+ row
// the server never pays; gate 2 pays one gem at floor 5.
func gateTables(t *testing.T) *cache.ServerCache {
	t.Helper()
	c := cache.New()
	setCacheField(t, c, "frontierGateMst", []packets.FrontierGateMst{
		{ID: 1, Name: "Hall of Challengers", DungeonID: 3000001},
		{ID: 2, Name: "Hall of Heroes", DungeonID: 3000002},
		{ID: 3, Name: "Sealed Hall"},
	})
	setCacheField(t, c, "frontierGateRewardMst", []packets.FrontierGateRewardMst{
		{FrogateID: 1, RewardID: 2, CondType: 2, CondParam: 100000, PresentType: 4, TargetID: "21000", TargetCnt: 2, TargetParam: "0"},
		{FrogateID: 1, RewardID: 1, CondType: 1, CondParam: 5, PresentType: 3, TargetID: "0", TargetCnt: 1000, TargetParam: "0"},
		{FrogateID: 1, RewardID: 3, CondType: 8001, CondParam: 1, PresentType: 8, TargetID: "0", TargetCnt: 5, TargetParam: "0"},
		{FrogateID: 2, RewardID: 10, CondType: 1, CondParam: 5, PresentType: 8, TargetID: "0", TargetCnt: 1, TargetParam: "0"},
	})
	var byDungeon util.SortedMap[int32, []int32]
	byDungeon.Set(3000001, []int32{80000001, 80000002})
	byDungeon.Set(3000002, []int32{80000011})
	setCacheField(t, c, "missionsByDungeon", byDungeon)
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	return c
}

// gateRun adds an open run, which the game pays for what it has reached.
func gateRun(t *testing.T, d *db.DB, user string, gate, num, progress int64, score int64) {
	t.Helper()
	exec(t, d, "DELETE FROM user_frontier_gate_run WHERE user_id = $1;", user)
	exec(t, d, "INSERT INTO user_frontier_gate_run (user_id, frogate_id, frogate_num, run_score, run_progress) VALUES ($1, $2, $3, $4, $5);",
		user, gate, num, score, progress)
	identity := gme.UserIdentity{UserID: user}
	run, ok, err := mission.LoadFrontierRun(ctx, d, identity)
	if err != nil || !ok {
		t.Fatalf("run of %s: %v %v", user, ok, err)
	}
	if _, err := mission.PayFrontierRewards(ctx, d, identity, &run); err != nil {
		t.Fatal(err)
	}
}

func gateDump(t *testing.T, d *db.DB) string {
	t.Helper()
	var lines []string
	for _, table := range []string{"user_frontier_gates", "user_frontier_gate_run"} {
		res := exec(t, d, "SELECT * FROM "+table+" ORDER BY user_id;")
		for _, row := range res.Rows() {
			cells := make([]string, 0, res.Columns())
			for i := 0; i < res.Columns(); i++ {
				cells = append(cells, res.ColumnName(i)+"="+row.At(i).String())
			}
			lines = append(lines, table+" "+strings.Join(cells, " "))
		}
	}
	return strings.Join(lines, "\n")
}

func TestFrontierGates(t *testing.T) {
	gateTables(t)
	gates := FrontierGates()
	if len(gates) != 3 {
		t.Fatalf("%d gates", len(gates))
	}
	g := gates[0]
	if g.Name != "Hall of Challengers" || !g.Offered || g.Missions != 2 || len(g.Rewards) != 3 || g.PaidRewards() != 2 {
		t.Fatalf("gate 1: %+v", g)
	}
	// By condition, then by threshold: the floor, the score, FG+.
	if g.Rewards[0].ID != 1 || g.Rewards[0].CondLabel().In("en") != "floor 5" || g.Rewards[1].CondLabel().In("en") != "score 100000" ||
		g.Rewards[2].Paid() || g.Rewards[2].CondLabel().In("en") != "FG+ 1" || g.Rewards[1].Count != 2 {
		t.Fatalf("rewards of gate 1: %+v", g.Rewards)
	}
	if gates[2].Offered || gates[2].Missions != 0 {
		t.Fatalf("gate without a dungeon: %+v", gates[2])
	}
}

func TestPlayerFrontierGateAndReset(t *testing.T) {
	gateTables(t)
	s, d := newService(t)
	clockAt(t, raidT0)

	if _, err := s.PlayerFrontierGate(ctx, "nope"); AsError(err) != ErrNoPlayer {
		t.Fatalf("unknown player: %v", err)
	}
	p, err := s.PlayerFrontierGate(ctx, "P3")
	if err != nil || len(p.Gates) != 0 || p.Run != nil || !p.OrbsKnown || p.Orbs != 3 || p.OrbMax != 3 {
		t.Fatalf("no progress: %+v %v", p, err)
	}

	// P1: an open run on gate 1 (6 floors, 120 000 points) that paid its two rewards, and a
	// finished run on gate 2. P2: a finished run on gate 1.
	gateRun(t, d, "P1", 2, 1, 5, 40000)
	if _, err := mission.FinishFrontierRun(ctx, d, gme.UserIdentity{UserID: "P1"}, mustRun(t, d, "P1")); err != nil {
		t.Fatal(err)
	}
	gateRun(t, d, "P1", 1, 4, 6, 120000)
	gateRun(t, d, "P2", 1, 1, 5, 30000)
	if _, err := mission.FinishFrontierRun(ctx, d, gme.UserIdentity{UserID: "P2"}, mustRun(t, d, "P2")); err != nil {
		t.Fatal(err)
	}
	exec(t, d, "UPDATE user_info SET open_mission_id = 80000001 WHERE id = 'P1';")

	p, err = s.PlayerFrontierGate(ctx, "P1")
	if err != nil || len(p.Gates) != 2 || p.Run == nil || p.OpenMission != 80000001 {
		t.Fatalf("P1: %+v %v", p, err)
	}
	if g := p.Gates[0]; g.GateID != 1 || g.Name != "Hall of Challengers" || g.Score != 0 || strings.Join(g.RewardsGot, ",") != "1,2" || g.RewardsTotal != 2 {
		t.Fatalf("gate 1: %+v", g)
	}
	if g := p.Gates[1]; g.GateID != 2 || g.Score != 40000 || g.Grade != "1" || g.GradeLetter() != "D" || len(g.RewardsGot) != 1 {
		t.Fatalf("gate 2: %+v", g)
	}
	if r := p.Run; r.GateID != 1 || r.Num != 4 || r.Progress != 6 || r.Score != 120000 || strings.Join(r.Paid, ",") != "1,2" {
		t.Fatalf("run: %+v", r)
	}

	// Rejections: unknown scope, unknown player, nothing to reset; audited, nothing written.
	before := gateDump(t, d)
	for label, c := range map[string]struct {
		id   string
		req  FrontierReset
		code string
	}{
		"unknown scope":      {"P1", FrontierReset{Scope: "nimporte"}, "bad_scope"},
		"gate without an id": {"P1", FrontierReset{Scope: FrontierResetGate}, "bad_scope"},
		"unknown player":     {"nope", FrontierReset{Scope: FrontierResetAll}, "player_not_found"},
		"gate without a row": {"P1", FrontierReset{Scope: FrontierResetGate, Gate: 3}, "nothing_to_reset"},
		"no run":             {"P2", FrontierReset{Scope: FrontierResetRun}, "no_run"},
		"nothing at all":     {"P3", FrontierReset{Scope: FrontierResetAll}, "nothing_to_reset"},
	} {
		_, err := s.ResetFrontierGate(ctx, admin, c.id, c.req)
		wantRefusal(t, label, err, c.code)
		if r := lastAudit(t, d, "players.frontier_gate.reset"); r.Result != audit.ResultRefused || r.TargetID != c.id {
			t.Fatalf("%s: audit %+v", label, r)
		}
	}
	if got := gateDump(t, d); got != before {
		t.Fatal("a refusal wrote")
	}

	// Closing the run: the gate's row stays, with what was paid.
	rep, err := s.ResetFrontierGate(ctx, admin, "P1", FrontierReset{Scope: FrontierResetRun, Reason: "stuck run"})
	if err != nil || !rep.RunClosed || rep.RunGate != 1 || len(rep.Gates) != 0 {
		t.Fatalf("closing the run: %+v %v", rep, err)
	}
	if p, _ = s.PlayerFrontierGate(ctx, "P1"); p.Run != nil || len(p.Gates) != 2 {
		t.Fatalf("after the closing: %+v", p)
	}
	r := lastAudit(t, d, "players.frontier_gate.reset")
	if r.Result != audit.ResultOK || r.TargetID != "P1" || !strings.Contains(i18n.Decode("en", r.Summary), "run of gate 1 closed") ||
		!strings.Contains(r.BeforeJSON, `"floors":6`) || !strings.Contains(r.BeforeJSON, `"open_battle":80000001`) ||
		!strings.Contains(r.AfterJSON, "stuck run") {
		t.Fatalf("audit: %+v", r)
	}

	// Resetting gate 1: its row goes, and its run with it; gate 2 and the other players
	// stay. The game pays the gate's rewards again.
	gateRun(t, d, "P1", 1, 5, 2, 500) // a new run on gate 1, which reaches nothing
	rep, err = s.ResetFrontierGate(ctx, admin, "P1", FrontierReset{Scope: FrontierResetGate, Gate: 1, Reason: "test run"})
	if err != nil || !rep.RunClosed || len(rep.Gates) != 1 || rep.Gates[0] != 1 {
		t.Fatalf("gate reset: %+v %v", rep, err)
	}
	p, _ = s.PlayerFrontierGate(ctx, "P1")
	if len(p.Gates) != 1 || p.Gates[0].GateID != 2 || p.Run != nil {
		t.Fatalf("after the reset: %+v", p)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM user_frontier_gates WHERE user_id = 'P2';").Int64("n"); n != 1 {
		t.Fatalf("the row of P2 moved (%d)", n)
	}
	r = lastAudit(t, d, "players.frontier_gate.reset")
	if r.Result != audit.ResultOK || !strings.Contains(i18n.Decode("en", r.Summary), "gate 1 reset; run of gate 1 closed") ||
		!strings.Contains(r.BeforeJSON, `"rewards":["1","2"]`) {
		t.Fatalf("audit: %+v", r)
	}
	presents := one(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'P1';").Int64("n")
	gateRun(t, d, "P1", 1, 1, 6, 120000)
	if got := one(t, d, "SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'P1';").Int64("n"); got != presents+1 {
		t.Fatalf("the reset gate does not pay again: %d more gift(s)", got-presents)
	}
	// A run on another gate is not closed by resetting one gate.
	rep, err = s.ResetFrontierGate(ctx, admin, "P1", FrontierReset{Scope: FrontierResetGate, Gate: 2})
	if err != nil || rep.RunClosed || len(rep.Gates) != 1 {
		t.Fatalf("gate 2: %+v %v", rep, err)
	}
	if p, _ = s.PlayerFrontierGate(ctx, "P1"); p.Run == nil || p.Run.GateID != 1 || len(p.Gates) != 1 {
		t.Fatalf("the run of gate 1 should have stayed: %+v", p)
	}

	// Reset everything.
	rep, err = s.ResetFrontierGate(ctx, admin, "P1", FrontierReset{Scope: FrontierResetAll})
	if err != nil || !rep.RunClosed || len(rep.Gates) != 1 {
		t.Fatalf("all: %+v %v", rep, err)
	}
	if n := one(t, d, "SELECT COUNT(*) AS n FROM user_frontier_gates WHERE user_id = 'P1';").Int64("n") +
		one(t, d, "SELECT COUNT(*) AS n FROM user_frontier_gate_run WHERE user_id = 'P1';").Int64("n"); n != 0 {
		t.Fatalf("%d row(s) remain", n)
	}
	st, err := s.FrontierGateStats(ctx)
	if err != nil || st.Players != 1 || st.Runs != 0 {
		t.Fatalf("figures: %+v %v", st, err)
	}
}

func mustRun(t *testing.T, d *db.DB, user string) mission.FrontierRun {
	t.Helper()
	run, ok, err := mission.LoadFrontierRun(ctx, d, gme.UserIdentity{UserID: user})
	if err != nil || !ok {
		t.Fatalf("run of %s: %v %v", user, ok, err)
	}
	return run
}
