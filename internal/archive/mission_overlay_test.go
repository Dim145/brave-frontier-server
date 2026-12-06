package archive

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/cache/cachetest"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// TestMissionOverlay checks that a hand-built battle is served instead of the archive, a
// misnamed file is reported, a bad file rejected, and a removed file gives back the archive
// (MissionOverlay.cpp).
func TestMissionOverlay(t *testing.T) {
	c := loadArchivers(t)
	l := cachetest.Load(t)

	// A mission of the archive that can be replaced.
	energy := map[uint32]int32{}
	for _, m := range c.MissionMst() {
		if _, ok := energy[uint32(int32(m.ID))]; !ok {
			energy[uint32(int32(m.ID))] = int32(m.EnergyUse)
		}
	}
	var pick, other packets.MissionRecord
	for _, id := range slices.Sorted(maps.Keys(MissionArchiverInstance().missionCache)) {
		rec := MissionArchiverInstance().missionCache[id]
		e, ok := energy[id]
		if !ok || int64(e) != int64(rec.EnergyCost) || rec.ScriptMonsters != nil || slices.Contains(kReservedIDs, id) {
			continue
		}
		if pick.ID == 0 {
			pick = util.DeepCopy(rec)
		} else if other.ID == 0 {
			other = util.DeepCopy(rec)
			break
		}
	}
	if pick.ID == 0 || other.ID == 0 {
		t.Skip("no replaceable mission")
	}
	pick.Name = "Hand-built"

	base := t.TempDir()
	if err := os.Symlink(filepath.Join(l.File.Dir, "archive"), filepath.Join(base, "archive")); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "balance", "server", "missions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pickName := strconv.FormatUint(uint64(pick.ID), 10) + ".json"
	otherName := strconv.FormatUint(uint64(other.ID), 10) + ".json"
	write(pickName, packets.Marshal(&pick))
	write(otherName, packets.Marshal(&pick)) // file id different from the content's
	write("notes.txt", []byte("x"))
	write(".tmp.123", []byte("{"))

	var logs cachetest.Logs
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &MissionArchiver{}
	a.Setup(ctx, l.File.Server(), c, Options{BaseDir: base, Log: logs.Logger()})

	msgs := logs.Messages()
	want := []string{
		"balance: ignoring server/missions/notes.txt (only files named <mission id>.json are read)",
		"balance: mission " + strconv.Itoa(int(pick.ID)) + " from server/missions/" + pickName + " (replaces the archive record)",
		"balance: mission " + strconv.Itoa(int(other.ID)) + " rejected (its id is " + strconv.Itoa(int(pick.ID)) +
			" but the file is named " + otherName + "); serving the archive record",
		"balance: 1 mission record(s) from ./balance/server/missions (1 replace archive records, 0 new), 1 rejected",
	}
	for _, w := range want {
		if !slices.Contains(msgs, w) {
			t.Errorf("expected log missing: %q\n logs: %q", w, msgs)
		}
	}
	if !a.HandBuilt(MissionID(pick.ID)) || a.HandBuilt(MissionID(other.ID)) || !a.Archived(MissionID(pick.ID)) {
		t.Fatal("HandBuilt / Archived")
	}
	got, ok := a.Lookup(MissionID(pick.ID))
	if !ok || got.Name != "Hand-built" {
		t.Fatalf("Lookup serves %q", got.Name)
	}
	// Hand-built battles roll neither variants nor boss captures.
	if a.RollVariants(&got) != 0 || a.ApplyBossDrops(&got) != 0 {
		t.Error("a hand-made battle is served as is")
	}

	// Removed: the archive comes back on the next pass.
	if err := os.Remove(filepath.Join(dir, pickName)); err != nil {
		t.Fatal(err)
	}
	res := a.refreshOverlay()
	if res.removed != 1 || a.HandBuilt(MissionID(pick.ID)) {
		t.Fatalf("removal: %+v", res)
	}
	if again, _ := a.Lookup(MissionID(pick.ID)); again.Name == "Hand-built" {
		t.Error("the archive must be served again")
	}
	last := logs.Messages()
	if !strings.Contains(strings.Join(last, "\n"), "balance: mission "+strconv.Itoa(int(pick.ID))+" file removed; serving the archive record") {
		t.Errorf("removal log missing: %q", last)
	}
	// Nothing changed: the next pass rereads nothing.
	if res := a.refreshOverlay(); res != (scanResult{}) {
		t.Errorf("no-op pass: %+v", res)
	}
}

// TestOverlayChecks checks a few rejections of the static checks.
func TestOverlayChecks(t *testing.T) {
	refs := &overlayRefs{itemIDs: map[uint32]bool{800011: true}, unitMaxLv: map[uint32]int32{}}
	m := packets.BattleMonster{ID: 1, Position: "1:2", Hp: 10, ActMin: 1, ActMax: 1}
	if p := monsterProblem(&m, refs); p != nil {
		t.Fatalf("valid monster rejected: %s", *p)
	}
	cases := map[string]func(*packets.BattleMonster){
		"position \"x\" is not x:y":    func(m *packets.BattleMonster) { m.Position = "x" },
		"hp 0 (1-2147483647)":          func(m *packets.BattleMonster) { m.Hp = 0 },
		"act_min 2 is above act_max 1": func(m *packets.BattleMonster) { m.ActMin = 2 },
		"unit_drop_type 7 (0-6)":       func(m *packets.BattleMonster) { m.UnitDropType = 7 },
		"treasure target_type 5 (1-4)": func(m *packets.BattleMonster) { m.TreasureDrops = []packets.TreasureDrop{{TargetType: 5}} },
		"treasure item \"08\" is not in item_mst": func(m *packets.BattleMonster) {
			m.TreasureDrops = []packets.TreasureDrop{{TargetType: 4, Weight: 1, Amount: 1, TargetID: "08"}}
		},
		"2 passive ids but 1 param groups": func(m *packets.BattleMonster) {
			m.PassiveProcs = packets.Ptr("1@2")
			m.PassiveParams = packets.Ptr("3")
		},
		"passive_procs \"1,2\" is not ids joined by @": func(m *packets.BattleMonster) { m.PassiveProcs = packets.Ptr("1,2") },
	}
	for want, mutate := range cases {
		bad := m
		mutate(&bad)
		if p := monsterProblem(&bad, refs); p == nil || *p != want {
			got := "<nil>"
			if p != nil {
				got = *p
			}
			t.Errorf("want %q, got %q", want, got)
		}
	}
	ok := m
	ok.TreasureDrops = []packets.TreasureDrop{{TargetType: 4, Weight: 1, Amount: 1, TargetID: "800011"}}
	if p := monsterProblem(&ok, refs); p != nil {
		t.Errorf("known item rejected: %s", *p)
	}
	rec := packets.MissionRecord{Stages: []packets.MissionStage{{BattleMonsters: []packets.BattleMonster{m, m, m, m, m, m, m}}}}
	if p := structureProblem(&rec, refs); p == nil || *p != "wave 1 has 7 enemies (1-6)" {
		t.Errorf("wave too full: %v", p)
	}
}
