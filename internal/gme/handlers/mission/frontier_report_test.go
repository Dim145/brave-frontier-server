package mission

// Review 127, finding 3-1: the eIQ79KO2 block of a Frontier Gate MissionEnd (floors and
// score announced by the client) advances the run only for a battle of the gate, and
// by its waves at most. Tests ported from the review (l127_b_frontier_test.go). The review's
// rule ("one floor per victory") rejected a legitimate run: the client counts one
// floor per WAVE (FrontierBattleInfo, net/frontier_gate.kdl), and the first mission of
// gate 1 has 5 (bfdiff step "MissionEnd Frontier Gate won").

import (
	"os"
	"path/filepath"
	"testing"

	"bfserver/internal/archive"
	"bfserver/internal/config"
	"bfserver/internal/db"
	"bfserver/internal/packets"
)

// frontierArchive is the mission archive reduced to the template (mission 10), which
// MissionEnd borrows for a mission missing from the archive.
func frontierArchive(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	mission := `[{"id":10,"name":"Template","zel":0,"karma":0,"exp":0,"energy_cost":0,"stages":[]}]`
	if err := os.WriteFile(filepath.Join(dir, "mission.json"), []byte(mission), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ai.json"), []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	obj, err := config.Parse([]byte(`{"archive_root":"` + dir + `"}`))
	if err != nil {
		t.Fatal(err)
	}
	archive.MissionArchiverInstance().Setup(ctx, obj, theCache(), archive.Options{Log: quiet})
	if _, ok := archive.MissionArchiverInstance().Lookup(10); !ok {
		t.Fatal("test archive: mission 10 missing")
	}
	// Give the empty archive back to the package's following tests (TestMissionEndUnknownBattle
	// expects "Archive error").
	t.Cleanup(func() {
		empty := t.TempDir()
		_ = os.WriteFile(filepath.Join(empty, "mission.json"), []byte("[]"), 0o644)
		_ = os.WriteFile(filepath.Join(empty, "ai.json"), []byte("[]"), 0o644)
		if cfg, err := config.Parse([]byte(`{"archive_root":"` + empty + `"}`)); err == nil {
			archive.MissionArchiverInstance().Setup(ctx, cfg, theCache(), archive.Options{Log: quiet})
		}
	})
}

// frontierGate sets up gate 1 on dungeon 900 (missions 9001 to 9005, 5 waves each,
// like the game's gate 1), its floor rewards 1, 5 and 10, and mission 1 outside the
// gate. Returns a fresh database where alice has a run open on the gate, at floor 0.
func frontierGate(t *testing.T) *db.DB {
	t.Helper()
	c := newCache(t)
	setCacheField(t, c, "frontierGateMst", []packets.FrontierGateMst{{ID: 1, Name: "Gate", DungeonID: 900}})
	c.MissionsByDungeon().Set(900, []int32{9001, 9002, 9003, 9004, 9005})
	c.MissionsByDungeon().Set(1, []int32{1})
	missions := []packets.MissionMst{{ID: 1, DungeonID: 1, BattleCount: 3}}
	for id := 9001; id <= 9005; id++ {
		missions = append(missions, packets.MissionMst{ID: packets.I32Str(id), DungeonID: 900, BattleCount: 5})
	}
	setCacheField(t, c, "missionMst", missions)
	setCacheField(t, c, "frontierGateRewardMst", []packets.FrontierGateRewardMst{
		{FrogateID: 1, RewardID: 1, CondType: 1, CondParam: 1, PresentType: 3, TargetCnt: 100}, // floor 1: 100 zel
		{FrogateID: 1, RewardID: 2, CondType: 1, CondParam: 5, PresentType: 8, TargetCnt: 5},   // floor 5: 5 gems
		{FrogateID: 1, RewardID: 3, CondType: 1, CondParam: 10, PresentType: 8, TargetCnt: 50}, // floor 10: 50 gems
	})
	frontierArchive(t)
	d := newTestDB(t)
	insertPlayer(t, d, "alice") // 2 gems, 100,000 zel
	// FrontierGateStart opened a new run on gate 1 (one Hunter Orb paid).
	exec(t, d, "INSERT INTO user_frontier_gate_run (user_id, frogate_id, frogate_num) VALUES ('alice', 1, 1);")
	return d
}

// frontierBattle: MissionStart opened a battle of the mission; MissionEnd settles it with
// the status (2: won, 3: lost) and the announced floors and score.
func frontierBattle(t *testing.T, d *db.DB, missionID int, status, progress, score string) {
	t.Helper()
	exec(t, d, "INSERT INTO user_mission_runs (user_id, mission_id, started_at) VALUES ('alice', $1, 0);", missionID)
	serial := exec(t, d, "SELECT MAX(serial) AS serial FROM user_mission_runs WHERE user_id = 'alice';").At(0).Int64("serial")
	exec(t, d, "UPDATE user_info SET open_mission_id = $1, open_mission_serial = $2 WHERE id = 'alice';", missionID, serial)
	body := "{" + login("alice") + `,"Kz7qfSs5":[{"k9cxD7Ba":"` + itoa(serial) + `","j3g5P4cq":"` + status + `"}],` +
		`"eIQ79KO2":[{"PYbfxpTp":"` + score + `","pG2n1A28":"` + progress + `"}]}`
	if res := call(t, MissionEnd, body); res.IsError() {
		t.Fatalf("MissionEnd %d: %+v", missionID, res)
	}
}

// frontierState returns the floors and score of the open run (-1 with no run), the
// rewards paid by the gate and alice's gems.
func frontierState(t *testing.T, d *db.DB) (progress, score int64, paid string, gems int64) {
	t.Helper()
	progress, score = -1, -1
	if run := exec(t, d, "SELECT run_score, run_progress FROM user_frontier_gate_run WHERE user_id = 'alice';"); !run.Empty() {
		progress, score = run.At(0).Int64("run_progress"), run.At(0).Int64("run_score")
	}
	if got := exec(t, d, "SELECT rewards_got FROM user_frontier_gates WHERE user_id = 'alice' AND frogate_id = 1;"); !got.Empty() {
		paid = got.At(0).String("rewards_got")
	}
	gems = exec(t, d, "SELECT gems FROM user_info WHERE id = 'alice';").At(0).Int64("gems")
	return progress, score, paid, gems
}

// A single forged MissionEnd (999 floors) no longer pays the whole gate: a battle of 5
// waves advances the run by 5 floors at most (rewards of floors 1 and 5).
// Before the fix: 999 floors, rewards "1,2,3", 57 gems.
func TestFrontierReportBoundedByWaves(t *testing.T) {
	d := frontierGate(t)
	frontierBattle(t, d, 9001, "2", "999", "2000000000")
	progress, _, paid, gems := frontierState(t, d)
	if progress != 5 || paid != "1,2" || gems != 2+5 {
		t.Fatalf("after ONE battle of 5 waves: floors %d, rewards %q, gems %d; want 5, \"1,2\", 7",
			progress, paid, gems)
	}
}

// The settled battle must be a mission of the gate: a MissionEnd of mission 1 (outside
// dungeon 900) with an eIQ79KO2 block does not touch the run. Before: reward "1".
func TestFrontierReportFromForeignMission(t *testing.T) {
	d := frontierGate(t)
	frontierBattle(t, d, 1, "2", "1", "0")
	progress, score, paid, _ := frontierState(t, d)
	if progress != 0 || score != 0 || paid != "" {
		t.Fatalf("mission 1, outside the gate, advanced the run: floors %d, score %d, rewards %q",
			progress, score, paid)
	}
}

// A legitimate run passes as is: 5 floors per victory (5 waves), then a
// defeat at the 3rd wave (10 + 3 - 1 = 12), which ends the run and pays it. The floors and
// the score never go down (a lower report keeps the run).
func TestFrontierReportLegitimateRun(t *testing.T) {
	d := frontierGate(t)
	steps := []struct {
		mission          int
		status, progress string
		score            string
		wantProgress     int64
		wantScore        int64
	}{
		{9001, "2", "5", "60000", 5, 60000},
		{9002, "2", "10", "125000", 10, 125000},
		{9003, "2", "9", "120000", 10, 125000}, // lower: the run keeps 10 and 125,000
	}
	for _, s := range steps {
		frontierBattle(t, d, s.mission, s.status, s.progress, s.score)
		progress, score, _, _ := frontierState(t, d)
		if progress != s.wantProgress || score != s.wantScore {
			t.Fatalf("mission %d (announced %s floors, %s points): %d floors, %d points; want %d and %d",
				s.mission, s.progress, s.score, progress, score, s.wantProgress, s.wantScore)
		}
	}
	// The defeat ends the run (no row left) and pays floor 10 and what precedes it.
	frontierBattle(t, d, 9003, "3", "12", "180000")
	progress, _, paid, gems := frontierState(t, d)
	best := exec(t, d, "SELECT score FROM user_frontier_gates WHERE user_id = 'alice' AND frogate_id = 1;").At(0).Int64("score")
	if progress != -1 || paid != "1,2,3" || gems != 2+5+50 || best != 180000 {
		t.Fatalf("after the defeat: run %d, rewards %q, gems %d, best score %d; want closed, \"1,2,3\", 57, 180000",
			progress, paid, gems, best)
	}
}

// The Frontier Gate MissionEnd requests of the bfdiff scenarios (l3-missions.json), on a
// 5-wave mission and a new run: "won" (5 floors, 60,000 points) passes
// as is; "lost" (10 floors announced after a defeat) is capped at 5, which
// the client cannot exceed (intended deviation E34, docs/intended-deviations.md).
func TestFrontierReportBfdiffScenario(t *testing.T) {
	d := frontierGate(t)
	frontierBattle(t, d, 9001, "2", "5", "60000")
	if progress, score, paid, _ := frontierState(t, d); progress != 5 || score != 60000 || paid != "1,2" {
		t.Fatalf("\"won\": %d floors, %d points, rewards %q; want 5, 60000, \"1,2\"", progress, score, paid)
	}

	exec(t, d, "DELETE FROM user_frontier_gate_run WHERE user_id = 'alice';")
	exec(t, d, "INSERT INTO user_frontier_gate_run (user_id, frogate_id, frogate_num) VALUES ('alice', 1, 2);")
	frontierBattle(t, d, 9001, "3", "10", "123456")
	best := exec(t, d, "SELECT score FROM user_frontier_gates WHERE user_id = 'alice' AND frogate_id = 1;").At(0).Int64("score")
	if _, _, paid, _ := frontierState(t, d); paid != "1,2" || best != 123456 {
		t.Fatalf("\"lost\": rewards %q, best score %d; want \"1,2\" (floor 10 not reached), 123456", paid, best)
	}
}

// Review 127, finding 3-7: the gems of a gate reward are capped at
// 9,999 like the other gains (E14), and a balance already above does not go down. Before:
// gems = gems + n.
func TestFrontierRewardGemsCap(t *testing.T) {
	d := frontierGate(t)
	exec(t, d, "UPDATE user_info SET gems = 9998 WHERE id = 'alice';")
	frontierBattle(t, d, 9001, "2", "5", "0") // floor 5: 5 gems
	if _, _, _, gems := frontierState(t, d); gems != 9999 {
		t.Fatalf("gems %d; want the cap 9,999", gems)
	}
	exec(t, d, "UPDATE user_info SET gems = 12000 WHERE id = 'alice';")
	frontierBattle(t, d, 9002, "2", "10", "0") // floor 10: 50 gems
	if _, _, _, gems := frontierState(t, d); gems != 12000 {
		t.Fatalf("gems %d; want 12,000 (above the cap, does not drop)", gems)
	}
}
