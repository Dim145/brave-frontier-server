package overlay

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/forge"
	"bfserver/internal/packets"
)

// Extension X11: the AI table of May 2017 and the batch ia-origine-2026-11-13, through real
// startups on the oracle's data. The AI rows MissionStart would send are compared with the
// table itself (bravefrontier_data/ai.json), rebuilt here without the converter: what the
// client received in 2017.

type table2017 map[string]struct {
	Name    string `json:"name"`
	Actions []struct {
		Action struct {
			Parameters string `json:"parameters"`
			Type       string `json:"type"`
		} `json:"action"`
		Self []struct {
			Parameters any    `json:"parameters"`
			Type       string `json:"type"`
		} `json:"conditions/set parameters"`
		Party []struct {
			Parameters  any    `json:"parameters"`
			TargetParam any    `json:"target param"`
			TargetType  any    `json:"target type"`
			Type        string `json:"type"`
		} `json:"party conditions/set parameters"`
		Percent    float64 `json:"percent"`
		Priority   string  `json:"priority"`
		Target     any     `json:"target conditions"`
		TargetType int     `json:"target type"`
	} `json:"actions"`
}

func text(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

// rows2017 returns the AIMst rows of AI id of the table, as the client read them.
func rows2017(t *testing.T, tab table2017, id uint32) []packets.AIMst {
	t.Helper()
	ai, ok := tab[strconv.FormatUint(uint64(id), 10)]
	if !ok {
		t.Fatalf("AI %d missing from the table", id)
	}
	non := func(s string) string {
		if s == "" {
			return "non"
		}
		return s
	}
	var out []packets.AIMst
	for _, a := range ai.Actions {
		var b strings.Builder
		for _, c := range a.Party {
			fmt.Fprintf(&b, "%s:%s:%s:%s@", text(c.TargetType), non(text(c.TargetParam)), non(c.Type), non(text(c.Parameters)))
		}
		for i := len(a.Party); i < 4; i++ {
			b.WriteString("0:non:non:non@")
		}
		b.WriteByte('#')
		for _, c := range a.Self {
			fmt.Fprintf(&b, "%s:%s@", c.Type, text(c.Parameters))
		}
		for i := len(a.Self); i < 5; i++ {
			b.WriteString("non:0@")
		}
		var flags []string
		for _, f := range strings.Split(a.Action.Parameters, ",") {
			if f = strings.TrimSpace(f); f != "" {
				flags = append(flags, f+",")
			}
		}
		for len(flags) < 12 {
			flags = append(flags, "-1,")
		}
		p, _ := strconv.ParseUint(a.Priority, 10, 32)
		out = append(out, packets.AIMst{
			AiID: packets.U32Str(id), Priority: packets.U32Str(p), Conditions: b.String(),
			ActTarget: packets.U32Str(a.TargetType), SearchTerm: text(a.Target),
			Action: a.Action.Type + "@" + strings.Join(flags[:12], "") + "@1@0@0", Percent: packets.F32Str(a.Percent),
		})
	}
	return out
}

// rowsOf returns the AIMst rows of AI id that MissionStart would send for the mission.
func rowsOf(t *testing.T, mission uint32, id uint32) []packets.AIMst {
	t.Helper()
	rec, ok := archive.MissionArchiverInstance().Lookup(archive.MissionID(mission))
	if !ok {
		t.Fatalf("mission %d missing", mission)
	}
	var rows []packets.AIMst
	if !archive.MissionArchiverInstance().PopulatePacketAIMst(&rec, &rows) {
		t.Fatalf("mission %d: AI rows refused", mission)
	}
	var out []packets.AIMst
	for _, r := range rows {
		if uint32(r.AiID) == id {
			r.Name = ""
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		t.Fatalf("mission %d: no row of AI %d", mission, id)
	}
	return out
}

// rowsOfAI returns the AIMst rows of AI id, served to a single monster.
func rowsOfAI(t *testing.T, id uint32) []packets.AIMst {
	t.Helper()
	rec := packets.MissionRecord{ID: 1, Stages: []packets.MissionStage{{BattleMonsters: []packets.BattleMonster{{AiID: packets.U32Int(id)}}}}}
	var rows []packets.AIMst
	if !archive.MissionArchiverInstance().PopulatePacketAIMst(&rec, &rows) {
		t.Fatalf("AI %d: rows refused", id)
	}
	for i := range rows {
		rows[i].Name = ""
	}
	return rows
}

func TestAiOriginLikeBoot(t *testing.T) {
	root := cachetest.Root()
	batchDir := cachetest.Layer("ia-origine-2026-11-13")
	batch, errA := os.ReadFile(filepath.Join(batchDir, "server", "archive", "ai.json"))
	full, errB := os.ReadFile(filepath.Join(batchDir, "table-2017", "server", "archive", "ai.json"))
	rawTable, errC := os.ReadFile(filepath.Join(root, "data", "sources", "bravefrontier_data", "ai.json"))
	before, errD := os.ReadFile(cachetest.Layer("raids-origine-2026-11-12/lot-1-ia.json"))
	if errA != nil || errB != nil || errC != nil || errD != nil {
		t.Skip("batch ia-origine-2026-11-13 or 2017 table missing (scripts/ai_matching.py)")
	}
	var tab table2017
	if err := json.Unmarshal(rawTable, &tab); err != nil {
		t.Fatal(err)
	}
	dir, f := oracleLayout(t, nil)
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.LoadRaidsAtBoot(forge.RaidsSource{})
		cache.SetInstance(prev)
	})

	// Matched monsters (AI-MATCHES.tsv, IA-RAPPROCHEMENT.tsv in this batch): mission, AI of the archive, AI of the table.
	cases := []struct{ mission, ai, origin uint32 }{
		{404, 32001000, 20010},     // Fire God Vargas, story: turn_act:2,4
		{1000063, 31100000, 11000}, // Grahdens, Frontier Hunter: 54 actions, flags
		{5000002, 31064000, 10640}, // Miracle Totem, Grand Quest
		{1000011, 31145000, 11450}, // Cavalryman Sodis, Frontier Hunter: group conditions
	}

	// 1. Without the batch: the archive, as before.
	bootOracle(t, dir, f)
	old := map[uint32][]packets.AIMst{}
	for _, c := range cases {
		old[c.ai] = rowsOf(t, c.mission, c.ai)
		if reflect.DeepEqual(old[c.ai], rows2017(t, tab, c.origin)) {
			t.Fatalf("AI %d: the archive already gives the table, the case proves nothing", c.ai)
		}
	}

	// 2. The batch: 76 AIs kept, 25 records of the archive replaced.
	write(t, filepath.Join(dir, "balance", "server", "archive", "ai.json"), string(batch))
	bootOracle(t, dir, f)
	st, ok := forge.GetArchiveStatus("ai.json")
	if !ok || !st.Applied || st.RecordsReplaced != 25 || st.RecordsAdded != 76 || len(st.Rejected) != 0 {
		t.Fatalf("batch: report %+v", st)
	}
	for _, c := range cases {
		got, want := rowsOf(t, c.mission, c.ai), rows2017(t, tab, c.origin)
		for i := range want {
			want[i].AiID = packets.U32Str(c.ai)
		}
		if !reflect.DeepEqual(got, want) {
			for i := range min(len(got), len(want)) {
				if got[i] != want[i] {
					t.Errorf("mission %d, AI %d, row %d:\n  served %+v\n  table  %+v", c.mission, c.ai, i, got[i], want[i])
					break
				}
			}
			t.Fatalf("mission %d, AI %d: %d rows served, %d in the table", c.mission, c.ai, len(got), len(want))
		}
	}
	// The other AIs of these missions do not move: mission 404 keeps its trash enemies.
	rec, _ := archive.MissionArchiverInstance().Lookup(404)
	var rows []packets.AIMst
	archive.MissionArchiverInstance().PopulatePacketAIMst(&rec, &rows)
	if len(rows) <= len(old[32001000]) {
		t.Fatalf("mission 404: %d rows", len(rows))
	}

	// 3. The 76 AIs of the starting batch, neither lost nor changed.
	var env struct {
		Files map[string]struct {
			Records []json.RawMessage `json:"records"`
		} `json:"files"`
	}
	var mine struct {
		Records []json.RawMessage `json:"records"`
	}
	if err := json.Unmarshal(before, &env); err != nil || json.Unmarshal(batch, &mine) != nil {
		t.Fatal("unreadable batches")
	}
	kept := env.Files["server/archive/ai.json"].Records
	if len(kept) != 76 || len(mine.Records) != 101 {
		t.Fatalf("%d AIs in the starting batch, %d in the batch", len(kept), len(mine.Records))
	}
	for i, r := range kept {
		var a, b any
		_ = json.Unmarshal(r, &a)
		_ = json.Unmarshal(mine.Records[i], &b)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("AI %d of the starting batch changed", i)
		}
	}

	// 4. The whole table: 1,539 AIs added (8 already in the archive, identical), none
	// rejected; the conditions with several parameters and the AIs with 65 and 72 actions go
	// out as the table carries them.
	write(t, filepath.Join(dir, "balance", "server", "archive", "ai.json"), string(full))
	bootOracle(t, dir, f)
	st, ok = forge.GetArchiveStatus("ai.json")
	if !ok || !st.Applied || st.RecordsAdded != 1539 || st.RecordsReplaced != 0 || len(st.Rejected) != 0 {
		t.Fatalf("whole table: report %+v", st)
	}
	for _, id := range []uint32{10651, 10330, 13771, 13830, 13290, 11414, 13970, 14041} {
		got, want := rowsOfAI(t, id), rows2017(t, tab, id)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("AI %d: %d rows served, %d in the table; first served %+v, table %+v",
				id, len(got), len(want), got[0], want[0])
		}
	}
	if n := len(rowsOfAI(t, 13970)); n != 72 {
		t.Fatalf("AI 13970: %d rows", n)
	}
}
