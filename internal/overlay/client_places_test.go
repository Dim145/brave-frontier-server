package overlay

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/mission"
)

// TestClientPlacesRegistry (extension X20) checks that the path is known, written by the
// workshop and the import, in the missions domain; a lone file is recognised by its shape (not
// capture.json, which also has "missions", as an object); re-validated when recipe_mst changes.
func TestClientPlacesRegistry(t *testing.T) {
	spec, ok := Lookup(PathClientPlaces)
	if !ok || spec.Kind.ID != KindClientPlaces || spec.Kind.Apply != ApplyBoot || !spec.Writable || spec.Domain != DomainMissions {
		t.Fatalf("%+v", spec)
	}
	for text, want := range map[string]string{
		`{"format": 1, "dungeons": ["979980"], "missions": ["979980"]}`: PathClientPlaces,
		`{"format": 1, "missions": ["979991"]}`:                         PathClientPlaces,
		`{"format": 1, "lands": [{"9C64Qwe0": "979"}]}`:                 PathClientPlaces,
		`{"format": 1, "recipes": ["900001"]}`:                          PathClientPlaces,
		`{"format": 1, "missions": {"100660": {"enabled": true}}}`:      "server/capture.json",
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
	// Batch AT4b: re-validated when recipe_mst changes (the recipes it publishes).
	if got := dependents("server/mst/recipe_mst.json"); !slices.Contains(got, PathClientPlaces) {
		t.Errorf("dependents of recipe_mst: %v", got)
	}
}

// at6Proof returns the files of step 3 of the AT6 proof (rows of dungeon_mst, mission_mst,
// area_mst and the hand-made battles), plus server/client_places.json which publishes its two
// dungeons and its five new missions. Skips without the data (data/, outside git).
func at6Proof(t *testing.T) map[string][]byte {
	t.Helper()
	dir := filepath.Join(cachetest.Root(), "data/dev/proofs/at6/preuve/etape3/balance")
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
		t.Skip("AT6 proof missing: ", err)
	}
	files[PathClientPlaces] = []byte(`{"format": 1, "dungeons": ["979980", "979970"], "missions": ["979991", "979980", "979981", "979970", "979971"]}` + "\n")
	return files
}

// TestClientPlacesLikeBoot (extension X20, batch AT6): on the oracle's data, the rows, the
// battles and server/client_places.json of step 3 of the proof, proposed in a single write:
// nothing blocks, the battles of the new missions are validated with the proposed
// mission_mst. Then a real startup: F_DUNGEON_MST and F_MISSION_MST published (versions of the
// dry-run verdict, parts served and decrypted), announced by MstVersions; the new Vortex tile
// and its dungeons in ServerCache; the dungeon, the area and the missions in PermitPlace; the
// battles served; the overlay export carries the file and is reimported.
func TestClientPlacesLikeBoot(t *testing.T) {
	files := at6Proof(t)
	dir, f := oracleLayout(t, nil)
	balance := filepath.Join(dir, "balance")
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.ResetClientUnitsForTest()
		forge.SetClientAssetRoots(nil)
		cache.SetInstance(prev)
		ResetClientPlacesMemoForTest()
	})
	forge.ResetClientUnitsForTest()
	forge.SetClientAssetRoots([]string{filepath.Join(dir, "game_content")})
	c := bootOracle(t, dir, f)
	if c.VortexPermits().Areas.Contains(197990) || c.VortexPermits().Dungeons.Contains(979970) {
		t.Fatal("197990 already in the Vortex")
	}
	cfg := Config{Root: balance, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"), DB: testDB(t), Log: quiet}
	s := New(cfg)

	// A single write.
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
		switch {
		case fr.Spec.Path == PathClientPlaces:
			seen++
			if inEN(fr.After.Summary) != "2 dungeons published, 5 missions published to the client: F_DUNGEON_MST, F_MISSION_MST (7 more row(s))" {
				t.Errorf("client_places.json: %+v", fr.After)
			}
		case strings.HasPrefix(fr.Spec.Path, "server/missions/97999") || strings.HasPrefix(fr.Spec.Path, "server/missions/97998") ||
			strings.HasPrefix(fr.Spec.Path, "server/missions/97997"):
			// A new mission: validated with the proposed mission_mst; rejected against the one in
			// service.
			seen++
			if !strings.Contains(inEN(fr.After.Summary), "after the restart") || !fr.Before.Refused() && fr.Before.Status != VerdictAbsent {
				t.Errorf("%s: %+v", fr.Spec.Path, fr.After)
			}
			if why := archive.MissionArchiverInstance().ValidateMissionOverlay(filepath.Base(fr.Spec.Path), files[fr.Spec.Path]); why != "the id is not in mission_mst" {
				t.Errorf("%s against the cache in service: %q", fr.Spec.Path, why)
			}
		case strings.HasPrefix(fr.Spec.Path, "server/missions/830"):
			// 800140: missions known to the server in service: served right away.
			if inEN(fr.After.Summary) != "battle served" {
				t.Errorf("%s: %+v", fr.Spec.Path, fr.After)
			}
		}
	}
	if rep.Blocked || seen != 6 {
		t.Fatalf("preview: blocked %v, %d files seen", rep.Blocked, seen)
	}
	// The weight: the two tables, after; none before.
	before, after, afterErr := s.ClientPlacesTables(changes)
	if before != nil || afterErr != "" || len(after) != 2 || after[0].ID != "F_DUNGEON_MST" || after[1].Added != 5 {
		t.Fatalf("ClientPlacesTables: %+v %+v %q", before, after, afterErr)
	}
	// A mission removed from the proposal: its battle blocks, client_places.json too.
	var less []Change
	for _, ch := range changes {
		if ch.Path == PathMissionMst {
			var doc map[string]any
			if err := json.Unmarshal(ch.Content, &doc); err != nil {
				t.Fatal(err)
			}
			rows := doc["rows"].([]any)
			doc["rows"] = slices.DeleteFunc(rows, func(r any) bool { return r.(map[string]any)["j28VNcUW"] == "979971" })
			ch.Content, _ = json.Marshal(doc)
		}
		less = append(less, ch)
	}
	rep, err = s.Validate(ctx, less)
	if err != nil {
		t.Fatal(err)
	}
	var blocked []string
	for _, fr := range rep.Files {
		if fr.Blocking {
			blocked = append(blocked, fr.Spec.Path+" : "+fr.After.Error)
		}
	}
	if len(blocked) != 2 || !strings.Contains(strings.Join(blocked, "\n"), "server/missions/979971.json : the id is not in mission_mst") ||
		!strings.Contains(strings.Join(blocked, "\n"), "Mission 979971 is not in the server's mission_mst") {
		t.Fatalf("mission removed: %q", blocked)
	}

	// Written as by the page, then the state before the restart.
	for p, b := range files {
		write(t, filepath.Join(balance, filepath.FromSlash(p)), string(b))
	}
	if st, err := s.State(ctx, "server/missions/979991.json"); err != nil || st.State != StatePending || !strings.Contains(inEN(st.Detail), "after the next restart") {
		t.Fatalf("battle before the restart: %+v %v", st, err)
	}
	dry := forge.ValidateClientPlaces(files[PathClientPlaces], forge.ClientPlacesSource{MstRoot: filepath.Join(dir, "mst"),
		AssetRoots: forge.ClientAssetRoots(), BalanceRoot: balance})
	if dry.Error != "" || len(dry.Tables) != 2 {
		t.Fatalf("dry run: %+v", dry)
	}

	// The real startup. The watcher of the first startup (every 2 s) reads and rejects the
	// battles of the new missions; the second Setup of the MissionArchiver rereads them, like a
	// fresh process.
	time.Sleep(2500 * time.Millisecond)
	forge.ResetClientUnitsForTest()
	c = bootOracle(t, dir, f)
	s = New(cfg) // the startup's fingerprints
	st := forge.GetClientPlacesStatus()
	if !st.Applied || st.Error != "" || len(st.Tables) != 2 || st.Tables[0] != dry.Tables[0] || st.Tables[1] != dry.Tables[1] {
		t.Fatalf("report: %+v; dry run %+v", st, dry.Tables)
	}
	dungeons, missions := st.Tables[0], st.Tables[1]
	if dungeons.Base != 1002 || dungeons.RecordNum != 1534 || dungeons.FileCount != 1 || missions.Base != 1118 || missions.RecordNum != 3438 ||
		missions.FileCount != 2 {
		t.Fatalf("tables: %+v", st.Tables)
	}
	if fs, err := s.State(ctx, PathClientPlaces); err != nil || fs.State != StateApplied || !strings.Contains(inEN(fs.Detail), "2 dungeon(s), 5 mission(s)") {
		t.Fatalf("state: %+v %v", fs, err)
	}
	// The parts.
	for _, tb := range st.Tables {
		key, col, want := "w5W8RPSG", "MHx05sXt", []string{"979980", "979970"}
		if tb.ID == "F_MISSION_MST" {
			key, col, want = "y1hZzE74", "j28VNcUW", []string{"979991", "979980", "979981", "979970", "979971"}
		}
		total := 0
		var last []map[string]string
		for i := int32(1); i <= tb.FileCount; i++ {
			data, file, ok := forge.ClientUnitPart(tb.PartName(i))
			if !ok {
				t.Fatalf("%s part %d not served", tb.ID, i)
			}
			if file != "" {
				if data, err = os.ReadFile(file); err != nil {
					t.Fatal(err)
				}
			}
			raws, err := forge.DecodeClientPart(data, key)
			if err != nil {
				t.Fatalf("%s part %d: %v", tb.ID, i, err)
			}
			total += len(raws)
			last = nil
			for _, r := range raws {
				var m map[string]string
				if err := json.Unmarshal(r, &m); err != nil {
					t.Fatalf("%s: %s", tb.ID, r)
				}
				last = append(last, m)
			}
		}
		var ids []string
		for _, m := range last[len(last)-len(want):] {
			ids = append(ids, m[col])
		}
		if total != int(tb.RecordNum) || !slices.Equal(ids, want) {
			t.Fatalf("%s: %d rows, end %v", tb.ID, total, ids)
		}
		if tb.ID == "F_MISSION_MST" && last[len(last)-5]["0iAIR2LP"] != "Atelier Proof P1" {
			t.Errorf("plain name of 979991: %v", last[len(last)-5])
		}
	}
	// Initialize announces them.
	gmeboot.SetDirs(filepath.Join(dir, "game_content"), dir)
	t.Cleanup(func() { gmeboot.SetDirs("", "") })
	found := 0
	for _, r := range gmeboot.MstVersions() {
		for _, tb := range st.Tables {
			if r.ID == tb.ID && int32(r.Version) == tb.Version && int32(r.FileCount) == tb.FileCount && int32(r.RecordNum) == tb.RecordNum {
				found++
			}
		}
	}
	if found != 2 {
		t.Fatalf("MstVersions: %d X20 table(s) announced", found)
	}
	// The cache's Vortex: the new area is a tile, its dungeons and missions permitted.
	vp := c.VortexPermits()
	if c.VortexHiddenAreas().Contains(197990) || !vp.Areas.Contains(197990) || !vp.Dungeons.Contains(979970) || !vp.Dungeons.Contains(979980) {
		t.Fatalf("Vortex: hidden %v, areas %v", c.VortexHiddenAreas().Contains(197990), vp.Areas.Contains(197990))
	}
	// The battles are served.
	for _, id := range []uint32{979991, 979980, 979981, 979970, 979971, 8301402} {
		if !archive.MissionArchiverInstance().OverlayServes(id) {
			t.Errorf("battle of %d not served", id)
		}
	}
	// PermitPlace of a player.
	d := testDB(t)
	who := gme.UserIdentity{GumiUserID: "g-at6", UserID: "u-at6"}
	if _, err := d.Exec(ctx, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, zel, karma, gems) VALUES ($1, $2, '', 'Test', 1, 0, 0, 0);",
		who.UserID, who.GumiUserID); err != nil {
		t.Fatal(err)
	}
	permit, err := mission.BuildPermitPlace(ctx, d, who)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`{"VjCY7rX4":"197990"}`, `{"MHx05sXt":"979980"}`, `{"MHx05sXt":"979970"}`, `{"j28VNcUW":"979991"}`,
		`{"j28VNcUW":"979971"}`} {
		if !strings.Contains(permit, want) {
			t.Errorf("PermitPlace without %s", want)
		}
	}

	// The export carries the file (everything, and the missions domain); it is reimported.
	for _, sel := range []Selection{{All: true}, {Domain: DomainMissions}} {
		out, _, err := s.Export(ctx, Actor{Login: "test"}, sel)
		if err != nil {
			t.Fatal(err)
		}
		var env Envelope
		if err := json.Unmarshal(out, &env); err != nil {
			t.Fatal(err)
		}
		got, ok := env.Files[PathClientPlaces]
		var a, b bytes.Buffer
		_ = json.Compact(&a, got)
		_ = json.Compact(&b, files[PathClientPlaces])
		if !ok || a.String() != b.String() {
			t.Fatalf("export %+v: %s", sel, got)
		}
		imp, err := s.ParseImport(out, "")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(imp.Files, func(f ImportFile) bool { return f.Path == PathClientPlaces }) {
			t.Fatalf("import: %+v", imp.Files)
		}
	}
	imp, err := s.ParseImport(files[PathClientPlaces], "")
	if err != nil || len(imp.Files) != 1 || imp.Files[0].Path != PathClientPlaces || !imp.Files[0].Deduced {
		t.Fatalf("single file: %+v %v", imp, err)
	}
	t.Logf("F_DUNGEON_MST v%d, F_MISSION_MST v%d (proof: v6891609, v1292971)", dungeons.Version, missions.Version)
}
