package archive

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/cache/cachetest"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// TestFitTreasureWeights (batch AT6) checks that a weight above the cap scales the weights
// of its enemy (the heaviest to 1,000, at least 1, proportions kept); the other enemies do
// not move.
func TestFitTreasureWeights(t *testing.T) {
	drops := func(w ...uint32) []packets.TreasureDrop {
		var out []packets.TreasureDrop
		for _, x := range w {
			out = append(out, packets.TreasureDrop{TargetType: 1, TargetID: "0", Amount: 10, Weight: packets.U32Int(x)})
		}
		return out
	}
	weights := func(d []packets.TreasureDrop) []uint32 {
		var out []uint32
		for _, x := range d {
			out = append(out, uint32(x.Weight))
		}
		return out
	}
	rec := packets.MissionRecord{Stages: []packets.MissionStage{{BattleMonsters: []packets.BattleMonster{
		{ID: 1, TreasureDrops: drops(2500, 500, 1)}, {ID: 2, TreasureDrops: drops(1000, 300)}}}}}
	script := []packets.BattleMonster{{ID: 3, TreasureDrops: drops(4000)}}
	rec.ScriptMonsters = &script
	got := FitTreasureWeights(&rec)
	if len(got) != 2 || got[0].Where.In("en") != "wave 1, enemy 1 (monster 1)" || got[0].Max != 2500 || got[0].Rows != 3 ||
		got[1].Where.In("en") != "script monster 1 (monster 3)" {
		t.Fatalf("changed: %+v", got)
	}
	if w := weights(rec.Stages[0].BattleMonsters[0].TreasureDrops); w[0] != 1000 || w[1] != 200 || w[2] != 1 {
		t.Fatalf("enemy 1: %v", w)
	}
	if w := weights(rec.Stages[0].BattleMonsters[1].TreasureDrops); w[0] != 1000 || w[1] != 300 {
		t.Fatalf("enemy 2 (at the cap, unchanged): %v", w)
	}
	if w := weights((*rec.ScriptMonsters)[0].TreasureDrops); w[0] != 1000 {
		t.Fatalf("script monster: %v", w)
	}
	if !strings.Contains(got[0].Text().In("en"), "the heaviest 2500 → 1000") {
		t.Errorf("text: %s", got[0].Text().In("en"))
	}
	if again := FitTreasureWeights(&rec); len(again) != 0 {
		t.Errorf("a second time: %+v", again)
	}
}

// TestMissionOverlayProposedTable (batch AT6, oracle data) checks the battle of 100660
// copied under an id that the mission_mst in service lacks (979991): rejected against the
// cache in service, accepted against the proposed table that holds the mission with the
// same energy, once its chest weights are scaled down to the cap (the archive serves some
// above it); another energy is rejected. The copy does not touch the archive battle.
func TestMissionOverlayProposedTable(t *testing.T) {
	c := loadArchivers(t)
	l := cachetest.Load(t)
	src, ok := MissionArchiverInstance().ArchivedMission(100660)
	if !ok {
		t.Skip("100660 missing from the archive")
	}
	base := t.TempDir()
	if err := os.Symlink(filepath.Join(l.File.Dir, "archive"), filepath.Join(base, "archive")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "balance", "server", "missions"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var logs cachetest.Logs
	a := &MissionArchiver{}
	a.Setup(ctx, l.File.Server(), c, Options{BaseDir: base, Log: logs.Logger()})
	if !a.MissionInService(100660) || a.MissionInService(979991) {
		t.Fatal("MissionInService")
	}

	rec := util.DeepCopy(src)
	rec.ID, rec.Name, rec.EnergyCost = 979991, "Atelier Proof P1", 5
	raw := packets.Marshal(&rec)
	if why := a.ValidateMissionOverlay("979991.json", raw); why != "the id is not in mission_mst" {
		t.Fatalf("against the cache in service: %q", why)
	}
	proposed := map[uint32]int32{979991: 5}
	why := a.ValidateMissionOverlayWith("979991.json", raw, proposed)
	scaled := FitTreasureWeights(&rec)
	if len(scaled) == 0 {
		// The oracle archive may no longer have weights above the cap: the battle passes.
		if why != "" {
			t.Fatalf("proposed table: %q", why)
		}
	} else if !strings.Contains(why, "treasure weight") || !strings.Contains(why, "(1-1000)") {
		t.Fatalf("archive weights: %q", why)
	}
	raw = packets.Marshal(&rec)
	if why := a.ValidateMissionOverlayWith("979991.json", raw, proposed); why != "" {
		t.Fatalf("weights brought down, proposed table: %q", why)
	}
	if why := a.ValidateMissionOverlayWith("979991.json", raw, map[uint32]int32{979991: 7}); why != "energy_cost 5 but mission_mst energy_use is 7" {
		t.Fatalf("other energy: %q", why)
	}
	// The proposed table replaces the one in service: a mission it lacks is rejected.
	if why := a.ValidateMissionOverlayWith("979991.json", raw, map[uint32]int32{100660: 25}); why != "the id is not in mission_mst" {
		t.Fatalf("missing from the proposed table: %q", why)
	}
	again, _ := MissionArchiverInstance().ArchivedMission(100660)
	if string(packets.Marshal(&again)) != string(packets.Marshal(&src)) {
		t.Fatal("the archive battle changed")
	}
	t.Logf("100660: %d enemy(ies) brought down: %+v", len(scaled), scaled)
}
