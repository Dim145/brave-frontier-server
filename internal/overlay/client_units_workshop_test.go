package overlay

import (
	"encoding/json"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/forge"
)

// TestWorkshopDirIgnored (batches AT1 and AT2) checks that the overlay's workshop/ directory, and
// atelier/ of the code before 2026-12-06,
// (pending files, published files) is neither listed, nor validated, nor exported; a file with
// this name elsewhere is. The workshop file (extension X17) is of kind X17, read at startup,
// writable, outside the fixed paths.
func TestWorkshopDirIgnored(t *testing.T) {
	f := newFixture(t, map[string]string{
		"server/tuning.json":                   `{"fusion_sp_chance_pct": 30}`,
		"atelier/depot/0123abcd":               "PNG",
		"atelier/contenu/content/a/b.png":      "PNG",
		"workshop/uploads/4567cdef":            "PNG",
		"workshop/content/content/a/c.png":     "PNG",
		"server/archive/workshop/y.json":       "{}",
		"server/archive/atelier/x.json":        "{}",
		"atelier.json":                         "{}",
		"server/client_units_atelier.json.bak": "{}",
	})
	paths, err := f.s.files()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if IsWorkshopPath(p) {
			t.Errorf("%s listed", p)
		}
	}
	for _, want := range []string{"server/tuning.json", "server/archive/atelier/x.json", "server/archive/workshop/y.json", "atelier.json"} {
		if !slices.Contains(paths, want) {
			t.Errorf("%s missing from the list %v", want, paths)
		}
	}
	states, err := f.s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range states {
		if IsWorkshopPath(st.Spec.Path) {
			t.Errorf("%s in the Overlay page", st.Spec.Path)
		}
	}
	// A write under atelier/ through the overlay is rejected (a path the registry ignores).
	if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "test", []Change{{Path: "atelier/depot/x", Content: []byte("x")}}); err == nil {
		t.Fatal("write under atelier/ accepted")
	}

	spec, ok := Lookup(PathClientUnitsWorkshop)
	if !ok || spec.Kind.ID != KindClientUnitsWorkshop || spec.Kind.Apply != ApplyBoot || !spec.Writable || spec.Domain != DomainBalance {
		t.Fatalf("registry: %+v", spec)
	}
	if slices.Contains(FixedPaths(), PathClientUnitsWorkshop) {
		t.Fatal("the workshop file is not offered as a fixed path")
	}
	if got := dependents(PathClientUnits); !slices.Equal(got, []string{PathClientUnitsWorkshop}) {
		t.Fatalf("dependents of client_units.json: %v", got)
	}
	if got := dependents(PathClientUnitsWorkshop); !slices.Equal(got, []string{PathClientUnits}) {
		t.Fatalf("dependents of client_units_atelier.json: %v", got)
	}
}

// TestKeyedChange (batch AT2) checks that the keyed merge of a table the forge does not know
// names its key; MstChange (gates) writes as before.
func TestKeyedChange(t *testing.T) {
	f := newFixture(t, nil)
	write(t, filepath.Join(filepath.Dir(f.root), "mst", "event_token_mst.json"),
		`{"l234vdKs":[{"Slkc395l":"1","s35idar9":"ET 0001"},{"Slkc395l":"8112","s35idar9":"Rift Memorial"}]}`)
	tbl, err := f.s.KeyedTable("event_token_mst.json", "Slkc395l")
	if err != nil || len(tbl.Rows) != 2 || tbl.SHA != "" {
		t.Fatalf("table: %+v %v", tbl, err)
	}
	row := tbl.Rows[1].Clone()
	_ = row.Set("Slkc395l", "9000")
	_ = row.Set("s35idar9", "Atelier")
	ch, err := f.s.KeyedChange("event_token_mst.json", "Slkc395l", MstEdit{Upsert: []Row{row}}, "")
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]any
	if err := json.Unmarshal(ch.Content, &file); err != nil || !strings.Contains(string(ch.Content), `"key": [`) ||
		!strings.Contains(string(ch.Content), `"Slkc395l": "9000"`) && !strings.Contains(string(ch.Content), `"Slkc395l":"9000"`) {
		t.Fatalf("change: %v %s", err, ch.Content)
	}
	rep, err := f.s.Validate(ctx, []Change{ch})
	if err != nil || rep.Blocked {
		t.Fatalf("validation: %+v %v", rep, err)
	}
	if _, err := f.s.KeyedTable("pas_une_table.json", "x"); err == nil {
		t.Fatal("unknown table accepted")
	}
}

// TestClientUnitsWorkshopLikeBoot (extension X17) runs a real startup on the oracle's data with
// the batch of 750257 in client_units.json and an item that neither the server nor the client
// has in client_units_workshop.json: both are taken together, and the dry-run verdict of each
// agrees with the startup. The same item in both files: the write is blocked,
// client_units.json becoming rejected. Skips without the data (data/, outside git). The same
// with the workshop file under its name before 2026-12-06 (client_units_atelier.json): read the
// same way, listed under the new name.
func TestClientUnitsWorkshopLikeBoot(t *testing.T) {
	for _, name := range []string{PathClientUnitsWorkshop, PathClientUnitsWorkshopLegacy} {
		t.Run(path.Base(name), func(t *testing.T) { checkClientUnitsWorkshopLikeBoot(t, name) })
	}
}

func checkClientUnitsWorkshopLikeBoot(t *testing.T, name string) {
	root := cachetest.Root()
	batch, err := os.ReadFile(cachetest.Layer("unites-2026-11-12/lot-1-unite-750257.json"))
	if err != nil {
		t.Skip(err)
	}
	b, err := os.ReadFile(filepath.Join(root, "data/game/mst-json/item_mst.json"))
	if err != nil {
		t.Skip(err)
	}
	var table map[string][]map[string]string
	if err := json.Unmarshal(b, &table); err != nil {
		t.Fatal(err)
	}
	var sphere map[string]string
	for _, r := range table["2C7LDzYk"] {
		if r["h0K7wjeH"] == "3" && r["92udyUrJ"] != "0" && strings.Contains(r["hjAy9St3"], "@") {
			sphere = maps.Clone(r)
			break
		}
	}
	if sphere == nil {
		t.Skip("no sphere in item_mst")
	}
	sphere["kixHbe54"], sphere["c7Z6xDB2"], sphere["kP3zJ9Ra"] = "700003", "Jack's Soul", "Jack's Soul"
	workshop, _ := json.Marshal(map[string]any{"format": 1, "items": []string{"700003"},
		"rows": map[string]any{"item_mst.json": []map[string]string{sphere}}})

	dir, f := oracleLayout(t, map[string]string{PathClientUnits: string(batch), name: string(workshop)})
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.ResetClientUnitsForTest()
		forge.SetClientAssetRoots(nil)
		cache.SetInstance(prev)
	})
	forge.ResetClientUnitsForTest()
	forge.SetClientAssetRoots([]string{filepath.Join(dir, "game_content")})
	c := bootOracle(t, dir, f)

	st := forge.GetClientUnitsStatus()
	if !st.Applied || !st.Workshop || len(st.Units) != 1 || len(st.Items) != 1 || st.ItemsAdded != 1 {
		t.Fatalf("report: %+v", st)
	}
	found := false
	for _, it := range c.ItemMst() {
		found = found || int32(it.ID) == 700003
	}
	if !found || !forge.ClientUnitPublished("750257") {
		t.Fatal("700003 missing from the server's item_mst, or 750257 no longer published")
	}
	s := New(Config{Root: filepath.Join(dir, "balance"), MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: testDB(t), Log: quiet})
	for _, p := range []string{PathClientUnits, PathClientUnitsWorkshop} {
		if v := s.VerdictNow(p); v.Status != VerdictOK || !strings.Contains(inEN(v.Summary), "1 unit published") ||
			!strings.Contains(inEN(v.Summary), "1 item published") {
			t.Fatalf("%s: %+v", p, v)
		}
	}
	states, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	listed := false
	for _, fs := range states {
		if fs.Spec.Path == PathClientUnitsWorkshop && fs.State != StateApplied {
			t.Fatalf("state of %s: %+v", fs.Spec.Path, fs)
		}
		listed = listed || fs.Spec.Path == PathClientUnitsWorkshop
		if fs.Spec.Path == PathClientUnitsWorkshopLegacy {
			t.Fatalf("listed under its old name: %+v", fs)
		}
	}
	if !listed {
		t.Fatal("workshop file not listed")
	}

	// The same item in both files: joint rejection, the write is blocked.
	var doc map[string]any
	if err := json.Unmarshal(batch, &doc); err != nil {
		t.Fatal(err)
	}
	doc["items"] = []string{"700003"}
	doc["rows"].(map[string]any)["item_mst.json"] = []map[string]string{sphere}
	both, _ := json.Marshal(doc)
	rep, err := s.Validate(ctx, []Change{{Path: PathClientUnits, Content: both, AnyBase: true}})
	if err != nil || !rep.Blocked || len(rep.Files) != 2 {
		t.Fatalf("duplicate: %+v %v", rep, err)
	}
	for _, fr := range rep.Files {
		if !fr.After.Refused() || !strings.Contains(fr.After.Error, "Item 700003 is in both files") {
			t.Fatalf("%s: %+v", fr.Spec.Path, fr.After)
		}
	}
	// The workshop file removed: client_units.json alone, as before.
	rep, err = s.Validate(ctx, []Change{{Path: PathClientUnitsWorkshop, Delete: true, AnyBase: true}})
	if err != nil || rep.Blocked {
		t.Fatalf("removal: %+v %v", rep, err)
	}
	for _, fr := range rep.Files {
		if fr.Spec.Path == PathClientUnits && (fr.After.Status != VerdictOK || strings.Contains(inEN(fr.After.Summary), "item")) {
			t.Fatalf("client_units.json alone: %+v", fr.After)
		}
	}
}
