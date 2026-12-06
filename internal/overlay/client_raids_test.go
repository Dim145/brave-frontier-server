package overlay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/forge"
	gmeboot "bfserver/internal/gme/boot"
	gmeraid "bfserver/internal/gme/raid"
)

// TestClientRaidsRegistry (extension X21) checks that the path is known, written by the workshop
// and the import, in the challenges domain, like the raid tables; a lone file is recognised by its
// shape (not raids.json, which has "quests" as a list of objects).
func TestClientRaidsRegistry(t *testing.T) {
	spec, ok := Lookup(PathClientRaids)
	if !ok || spec.Kind.ID != KindClientRaids || spec.Kind.Apply != ApplyBoot || !spec.Writable || spec.Domain != DomainChallens {
		t.Fatalf("%+v", spec)
	}
	if spec, ok := Lookup("server/mst/raid_mission_mst.json"); !ok || spec.Domain != DomainChallens {
		t.Fatalf("raid_mission_mst: %+v", spec)
	}
	for text, want := range map[string]string{
		`{"format": 1, "quests": ["89990"], "bosses": ["899970"], "maps": ["8996"]}`: PathClientRaids,
		`{"format": 1, "maps": ["8996"]}`:                                            PathClientRaids,
		`{"format": 1, "elemental_locks": [{"j28VNcUW": "89990", "c6fVJ9qR": "2"}]}`: PathClientRaids,
		`{"format": 1, "quests": [{"mission_id": 7001, "name": "x", "route": []}]}`:  PathRaids,
		`{"format": 1, "drops": [{"boss_id": 10000, "parts": []}], "quests": []}`:    PathRaids,
		`{"format": 1, "dungeons": ["979980"], "missions": ["979980"]}`:              PathClientPlaces,
	} {
		var v any
		dec := json.NewDecoder(strings.NewReader(text))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil {
			t.Fatal(err)
		}
		if got, _ := deducePath(v); got != want {
			t.Errorf("%s: %q, want %q", text, got, want)
		}
	}
}

// at8bProof returns the files of step 3 of the AT8b proof (server/mst/raid_*.json overrides:
// quests 89990, 89980, 89970, 89960, 89950, bosses 899970 and 899950, map 8996), raids.json (the
// batch of the original raids and the entry of quest 89970 and its boss) and its AIs, plus
// server/client_raids.json which publishes all of it. Skips without the data (data/, outside git).
func at8bProof(t *testing.T) map[string][]byte {
	t.Helper()
	root := cachetest.Root()
	dir := filepath.Join(root, "data/dev/proofs/at8b/preuve/etape3/balance")
	files := map[string][]byte{}
	err := filepath.WalkDir(filepath.Join(dir, "server"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		files[filepath.ToSlash(rel)] = b
		return nil
	})
	if err != nil || len(files) == 0 {
		t.Skip("AT8b proof missing: ", err)
	}
	batch, err := os.ReadFile(cachetest.Layer("raids-origine-2026-11-12/server/raids.json"))
	if err != nil {
		t.Skip(err)
	}
	ais, err := os.ReadFile(cachetest.Layer("raids-origine-2026-11-12/server/archive/ai.json"))
	if err != nil {
		t.Skip(err)
	}
	add, err := os.ReadFile(filepath.Join(root, "data/dev/proofs/at8b/preuve/etape3/raids-ajout.json"))
	if err != nil {
		t.Skip(err)
	}
	var doc struct {
		Format int               `json:"format"`
		Quests []json.RawMessage `json:"quests"`
		Drops  []json.RawMessage `json:"drops"`
	}
	var extra struct{ Quest, Drops json.RawMessage }
	if json.Unmarshal(batch, &doc) != nil || json.Unmarshal(add, &extra) != nil {
		t.Fatal("raids.json or raids-ajout.json unreadable")
	}
	doc.Quests, doc.Drops = append(doc.Quests, extra.Quest), append(doc.Drops, extra.Drops)
	files[PathRaids], _ = json.Marshal(doc)
	files["server/archive/ai.json"] = ais
	// The published ids: those the overrides add (the rows of the proof).
	ids := func(table, col string) []string {
		var doc struct{ Rows []map[string]string }
		if err := json.Unmarshal(files["server/mst/"+table], &doc); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		var out []string
		for _, r := range doc.Rows {
			out = append(out, r[col])
		}
		return out
	}
	files[PathClientRaids], _ = json.Marshal(map[string]any{"format": 1, "quests": ids("raid_mission_mst.json", "j28VNcUW"),
		"bosses": ids("raid_boss_mst.json", "tA4T0GXB"), "maps": ids("raid_map_mst.json", "H9sx5D08")})
	return files
}

// TestClientRaidsLikeBoot (extension X21, batch AT8b): on the oracle's data, the AT8b proof
// proposed in a single write: nothing blocks; raids.json is validated against the quests and the
// boss that the same write adds (X8 on the proposed state); alone, it is rejected. Then a real
// startup: X21 taken (nine raid tables; neither F_RAID_BATTLE_GROUP_MST nor, without a boss
// route, F_RAID_BOSS_ROUTE_MST), announced by MstVersions, parts served and decrypted; X8 taken
// with the new quest; the quests permitted, their original route battle; the export carries the
// file and is reimported.
func TestClientRaidsLikeBoot(t *testing.T) {
	files := at8bProof(t)
	var list struct{ Quests, Bosses, Maps []string }
	if err := json.Unmarshal(files[PathClientRaids], &list); err != nil {
		t.Fatal(err)
	}
	nq, nb := len(list.Quests), len(list.Bosses) // 5 and 2 (with P2b), or 4 and 1
	dir, f := oracleLayout(t, map[string]string{"server/archive/ai.json": string(files["server/archive/ai.json"])})
	balance := filepath.Join(dir, "balance")
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.ResetClientUnitsForTest()
		forge.SetClientAssetRoots(nil)
		forge.SetRaidsForTest(nil)
		cache.SetInstance(prev)
		ResetClientRaidsMemoForTest()
		gmeboot.SetDirs("", "")
	})
	delete(files, "server/archive/ai.json") // taken at the first startup: X8 validates against the AIs in service
	forge.ResetClientUnitsForTest()
	forge.SetClientAssetRoots([]string{filepath.Join(dir, "game_content")})
	bootOracle(t, dir, f)
	cfg := Config{Root: balance, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"), DB: testDB(t), Log: quiet}
	s := New(cfg)

	var changes []Change
	for _, p := range slices.Sorted(func(yield func(string) bool) {
		for p := range files {
			if !yield(p) {
				return
			}
		}
	}) {
		changes = append(changes, Change{Path: p, Content: files[p]})
	}
	rep, err := s.Validate(ctx, slices.Clone(changes))
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, fr := range rep.Files {
		if fr.Blocking || fr.After.Refused() {
			t.Errorf("%s: %+v", fr.Spec.Path, fr.After)
		}
		switch fr.Spec.Path {
		case PathClientRaids:
			seen++
			bosses := "bosses"
			if nb == 1 {
				bosses = "boss"
			}
			if !strings.HasPrefix(inEN(fr.After.Summary), fmt.Sprintf("%d raid quests published, %d %s published", nq, nb, bosses)) || !strings.Contains(inEN(fr.After.Summary), "1 map published to the client: F_RAID_MAP_MST") {
				t.Errorf("client_raids.json: %+v", fr.After)
			}
		case PathRaids:
			seen++
			if !strings.HasPrefix(inEN(fr.After.Summary), "7 raid quests") {
				t.Errorf("raids.json: %+v", fr.After)
			}
		}
	}
	if rep.Blocked || seen != 2 {
		t.Fatalf("preview: blocked %v, %d files seen", rep.Blocked, seen)
	}
	// X8 alone, without the quests it describes: rejected (the tables in service); X21 alone too.
	rep, err = s.Validate(ctx, []Change{{Path: PathRaids, Content: files[PathRaids]}, {Path: PathClientRaids, Content: files[PathClientRaids]}})
	if err != nil {
		t.Fatal(err)
	}
	var blocked []string
	for _, fr := range rep.Files {
		if fr.Blocking {
			blocked = append(blocked, fr.Spec.Path+" : "+fr.After.Error)
		}
	}
	if text := strings.Join(blocked, "\n"); len(blocked) != 2 || !strings.Contains(text, "Quest 89970 is not a raid mission") ||
		!strings.Contains(text, "Raid map 8996 is not in the server's raid_map_mst") {
		t.Fatalf("alone: %q", blocked)
	}
	before, after, afterErr := s.ClientRaidsTables(changes)
	if before != nil || afterErr != "" || len(after) != 9 { // no boss route in the proof: F_RAID_BOSS_ROUTE_MST does not change
		t.Fatalf("ClientRaidsTables: %+v %+v %q", before, after, afterErr)
	}

	// Written as by the page, then the real startup.
	for p, b := range files {
		write(t, filepath.Join(balance, filepath.FromSlash(p)), string(b))
	}
	forge.ResetClientUnitsForTest()
	bootOracle(t, dir, f)
	s = New(cfg)
	st := forge.GetClientRaidsStatus()
	if !st.Applied || st.Error != "" || len(st.Tables) != 9 || len(st.Quests) != nq {
		t.Fatalf("report: %+v", st)
	}
	for i, tb := range st.Tables {
		if tb != after[i] || tb.ID == "F_RAID_BATTLE_GROUP_MST" {
			t.Fatalf("table %d: %+v; dry run %+v", i, tb, after[i])
		}
	}
	if fs, err := s.State(ctx, PathClientRaids); err != nil || fs.State != StateApplied || !strings.Contains(inEN(fs.Detail), fmt.Sprintf("%d raid quest(s), %d bosses and 1 raid map(s)", nq, nb)) {
		t.Fatalf("state: %+v %v", fs, err)
	}
	if rs := forge.GetRaidsStatus(); !rs.Applied || rs.Quests != 7 {
		t.Fatalf("X8: %+v", rs)
	}
	// The parts: quest 89990 at the end of F_RAID_MISSION_MST, its name in plain text.
	for _, tb := range st.Tables {
		if tb.ID != "F_RAID_MISSION_MST" {
			continue
		}
		data, file, ok := forge.ClientUnitPart(tb.PartName(1))
		if !ok || file != "" {
			t.Fatalf("part: %v %q", ok, file)
		}
		raws, err := forge.DecodeClientPart(data, "4WbIjfB3")
		if err != nil || len(raws) != int(tb.RecordNum) || !bytes.Contains(raws[len(raws)-nq], []byte(`"Atelier Raid P1"`)) {
			t.Fatalf("F_RAID_MISSION_MST: %d rows %v", len(raws), err)
		}
	}
	gmeboot.SetDirs(filepath.Join(dir, "game_content"), dir)
	found := 0
	for _, r := range gmeboot.MstVersions() {
		for _, tb := range st.Tables {
			if r.ID == tb.ID && int32(r.Version) == tb.Version {
				found++
			}
		}
	}
	if found != 9 {
		t.Fatalf("MstVersions: %d", found)
	}
	permitted := map[string]bool{}
	for _, p := range gmeraid.PermittedMissions(2) {
		permitted[p.MissionID] = true
	}
	for _, q := range st.Quests {
		if !permitted[q] {
			t.Errorf("quest %s not permitted", q)
		}
	}
	if b := gmeraid.RouteBattle(89970, 1, 3, 1, 1); b == nil || len(b.Monsters) == 0 || !strings.HasPrefix(b.Monsters[0].BaseName, "Atelier ") {
		t.Fatalf("original route battle of 89970: %+v", b)
	}

	// The export carries the file (everything, and the challenges domain); it is reimported.
	for _, sel := range []Selection{{All: true}, {Domain: DomainChallens}} {
		out, _, err := s.Export(ctx, Actor{Login: "test"}, sel)
		if err != nil {
			t.Fatal(err)
		}
		var env Envelope
		if err := json.Unmarshal(out, &env); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{PathClientRaids, PathRaids, "server/mst/raid_mission_mst.json"} {
			if _, ok := env.Files[p]; !ok {
				t.Fatalf("export %+v without %s", sel, p)
			}
		}
		imp, err := s.ParseImport(out, "")
		if err != nil || !slices.ContainsFunc(imp.Files, func(f ImportFile) bool { return f.Path == PathClientRaids }) {
			t.Fatalf("import: %+v %v", imp, err)
		}
	}
	imp, err := s.ParseImport(files[PathClientRaids], "")
	if err != nil || len(imp.Files) != 1 || imp.Files[0].Path != PathClientRaids || !imp.Files[0].Deduced {
		t.Fatalf("single file: %+v %v", imp, err)
	}
}
