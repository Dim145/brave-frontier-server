package archive

// The dry-run validation of hand-made fights (ValidateMissionOverlay) and the real
// pass of the watcher (acceptFile) agree, on the oracle's data.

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

func TestValidateMissionOverlayLikeScan(t *testing.T) {
	c := loadArchivers(t)
	l := cachetest.Load(t)
	energy := map[uint32]int32{}
	for _, m := range c.MissionMst() {
		if _, ok := energy[uint32(int32(m.ID))]; !ok {
			energy[uint32(int32(m.ID))] = int32(m.EnergyUse)
		}
	}
	var picks []packets.MissionRecord
	for _, id := range slices.Sorted(maps.Keys(MissionArchiverInstance().missionCache)) {
		rec := MissionArchiverInstance().missionCache[id]
		e, ok := energy[id]
		if !ok || int64(e) != int64(rec.EnergyCost) || rec.ScriptMonsters != nil || slices.Contains(kReservedIDs, id) {
			continue
		}
		picks = append(picks, util.DeepCopy(rec))
		if len(picks) == 4 {
			break
		}
	}
	if len(picks) < 4 {
		t.Skip("not enough replaceable missions")
	}
	base := t.TempDir()
	if err := os.Symlink(filepath.Join(l.File.Dir, "archive"), filepath.Join(base, "archive")); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "balance", "server", "missions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := func(id packets.U32Int) string { return strconv.FormatUint(uint64(id), 10) + ".json" }
	files := map[string][]byte{}
	ok := picks[0]
	ok.Name = "Hand-built"
	files[name(ok.ID)] = packets.Marshal(&ok)
	files[name(picks[1].ID)] = packets.Marshal(&ok) // content id different from the name
	bad := picks[2]
	bad.EnergyCost++
	files[name(bad.ID)] = packets.Marshal(&bad)
	files[name(picks[3].ID)] = []byte(`{"id": ` + strconv.Itoa(int(picks[3].ID)) + `}`)
	reserved := picks[0]
	reserved.ID = 10
	files["10.json"] = packets.Marshal(&reserved)
	for n, data := range files {
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var logs cachetest.Logs
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &MissionArchiver{}
	a.Setup(ctx, l.File.Server(), c, Options{BaseDir: base, Log: logs.Logger()})
	msgs := strings.Join(logs.Messages(), "\n")
	for n, data := range files {
		id, _ := MissionOverlayID(n)
		why := a.ValidateMissionOverlay(n, data)
		if served := a.OverlayServes(id); served != (why == "") {
			t.Errorf("%s: served %v, dry run %q", n, served, why)
			continue
		}
		if why != "" && !strings.Contains(msgs, "balance: mission "+strconv.Itoa(int(id))+" rejected ("+why+")") {
			t.Errorf("%s: dry-run reason %q missing from the log:\n%s", n, why, msgs)
		}
	}
	if why := a.ValidateMissionOverlay("x.txt", nil); why == "" {
		t.Error("ignored name accepted")
	}
	if rec, found := a.ArchivedMission(uint32(ok.ID)); !found || rec.Name == "Hand-built" {
		t.Error("ArchivedMission must return the image")
	}
}
