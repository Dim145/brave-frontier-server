package archive

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache/cachetest"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// TestCheckAIs checks the reload of server/archive/ai.json (extension X23): a hand-built
// battle rejected for a missing AI is served once the AI is uploaded, without a restart; an
// unchanged file reads nothing; a rejected envelope leaves the AIs in service; a removed file
// gives back the archive's AIs, and the battle that needed the new AI leaves the overlay, as at
// a restart.
func TestCheckAIs(t *testing.T) {
	c := loadArchivers(t)
	l := cachetest.Load(t)
	if c.ServerConfig().BalanceRoot == "" {
		t.Skip("no balance_root in the test configuration")
	}
	archived := MissionArchiverInstance()
	var pick packets.MissionRecord
	for _, id := range slices.Sorted(maps.Keys(archived.missionCache)) {
		rec := archived.missionCache[id]
		if rec.ScriptMonsters != nil || slices.Contains(kReservedIDs, id) || len(missionMonsterGroups(&rec)) == 0 {
			continue
		}
		pick = util.DeepCopy(rec)
		break
	}
	if pick.ID == 0 {
		t.Skip("no replaceable mission")
	}
	// Its monsters use a new AI, a copy of the first monster's.
	const newAI = 987654
	groups := missionMonsterGroups(&pick)
	baseAI, ok := archived.aiMap()[uint32(groups[0][0].AiID)]
	if !ok {
		t.Fatal("no AI for the first monster")
	}
	for _, g := range groups {
		for i := range g {
			g[i].AiID = newAI
		}
	}
	if missionMonsterGroups(&pick)[0][0].AiID != newAI {
		t.Fatal("the monster groups are copies: the test cannot change them")
	}
	pick.Name = "Hand-built"
	ai := util.DeepCopy(baseAI)
	ai.ID = newAI

	base := t.TempDir()
	if err := os.Symlink(filepath.Join(l.File.Dir, "archive"), filepath.Join(base, "archive")); err != nil {
		t.Fatal(err)
	}
	balance := filepath.Join(base, strings.TrimPrefix(c.ServerConfig().BalanceRoot, "./"))
	missions := filepath.Join(balance, "server", "missions")
	aiPath := filepath.Join(balance, "server", "archive", "ai.json")
	for _, d := range []string{missions, filepath.Dir(aiPath)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tick := time.Now()
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		tick = tick.Add(time.Second) // two writes in one clock tick still differ
		if err := os.Chtimes(path, tick, tick); err != nil {
			t.Fatal(err)
		}
	}
	name := strconv.FormatUint(uint64(pick.ID), 10) + ".json"
	write(filepath.Join(missions, name), packets.Marshal(&pick))

	// The forge's reading of the overlay: a JSON array of records; "BAD" is a rejected envelope.
	cleared := 0
	hooks := ForgeHooks{
		ReadRecordsOverlay: func(file string, allowDelete bool) (RecordsFile, bool) {
			b, err := os.ReadFile(aiPath)
			if err != nil || strings.HasPrefix(string(b), "BAD") {
				return RecordsFile{}, false
			}
			var raw []json.RawMessage
			if err := json.Unmarshal(b, &raw); err != nil {
				t.Fatal(err)
			}
			rf := RecordsFile{Sha256: "x"}
			for _, r := range raw {
				var head struct{ ID uint32 }
				_ = json.Unmarshal(r, &head)
				rf.Records = append(rf.Records, string(r))
				rf.RecordIDs = append(rf.RecordIDs, strconv.FormatUint(uint64(head.ID), 10))
			}
			return rf, true
		},
		SetArchiveStatus:   func(string, ArchiveStatus) {},
		ClearArchiveStatus: func(string) { cleared++ },
	}

	var logs cachetest.Logs
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &MissionArchiver{}
	a.Setup(ctx, l.File.Server(), c, Options{BaseDir: base, Log: logs.Logger(), Forge: hooks})
	id := MissionID(pick.ID)
	if a.HandBuilt(id) {
		t.Fatal("a battle with an unknown AI was taken")
	}
	if r := a.CheckAIs(); r.Changed || r.Present {
		t.Fatalf("no file: %+v", r)
	}

	write(aiPath, []byte("["+string(packets.Marshal(&ai))+"]"))
	r := a.CheckAIs()
	if !r.Changed || !r.Present || r.Accepted < 1 || r.AIs != len(archived.aiMap())+1 {
		t.Fatalf("new AI: %+v\n logs: %q", r, logs.Messages())
	}
	if _, ok := a.aiMap()[newAI]; !ok {
		t.Fatal("the new AI is not in service")
	}
	if got, _ := a.Lookup(id); !a.HandBuilt(id) || got.Name != "Hand-built" {
		t.Fatalf("the battle is not served after the new AI\n logs: %q", logs.Messages())
	}
	if r := a.CheckAIs(); r.Changed {
		t.Fatalf("unchanged file merged again: %+v", r)
	}

	write(aiPath, []byte("BAD"))
	if r := a.CheckAIs(); r.Changed || !r.Rejected {
		t.Fatalf("rejected envelope: %+v", r)
	}
	if _, ok := a.aiMap()[newAI]; !ok || !a.HandBuilt(id) {
		t.Fatal("a rejected file took the AIs out of service")
	}

	if err := os.Remove(aiPath); err != nil {
		t.Fatal(err)
	}
	r = a.CheckAIs()
	if !r.Changed || r.Present || r.Refused < 1 || cleared != 1 {
		t.Fatalf("removed file: %+v cleared %d", r, cleared)
	}
	if _, ok := a.aiMap()[newAI]; ok || a.HandBuilt(id) {
		t.Fatal("the removed AI or its battle stayed in service")
	}
	if !strings.Contains(strings.Join(logs.Messages(), "\n"), "AIs changed; serving the archive record") {
		t.Errorf("fallback log missing: %q", logs.Messages())
	}
}
