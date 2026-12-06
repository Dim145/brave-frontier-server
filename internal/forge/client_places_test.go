package forge

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Extension X20 (batch AT6): server/client_places.json. Reduced place tables, with the
// columns of the real ones (found on the AT6 proof, a working file outside the repository).

func cpDungeon(id, area, land, name string) map[string]string {
	return map[string]string{"MHx05sXt": id, "bWsLFP96": name, "9C64Qwe0": land, "VjCY7rX4": area, "3hPeI1RV": "0", "XuJL4pc5": "1",
		"21VKZo0E": "sp_quest_banner_lithograph.png", "L8iA9M6c": "dungeon_battle_100800.jpg", "M2cv6dum": "", "SnNtTh51": "300",
		"M6C1aXfR": "300", "HSRhkf70": "0", "np4K1xtq": "", "sYsa10a3": "", "N4XVE1uA": "0,0", "0u1nvMeS": "99", "qp37xTDh": name + "."}
}

func cpMission(id, dungeon, area, land, name string) map[string]string {
	return map[string]string{"j28VNcUW": id, "0iAIR2LP": name, "9C64Qwe0": land, "VjCY7rX4": area, "MHx05sXt": dungeon, "XuJL4pc5": "1",
		"24biyLHp": "1", "69vnphig": "3", "A8DEK5ob": "5", "2hcq47Cg": "1.0", "d96tuT2E": "5200", "trA1wi9x": "1.0", "Rs7bCE3t": "0",
		"2s8NnYav": "1.0", "HTVh8a65": "0", "PKa13dH7": "1.0", "EI6HtL9A": "1.0", "32SaXjQx": "1.0", "SiYs27Cj": "", "S2ChOKo6": "",
		"wHN6nfh9": "0,0,0:0,0:0", "jeR2rN3V": "1", "Ke14gCAc": "0", "st0Ep96q": "0", "8f4NYKxb": "1:100800", "HSRhkf70": "0",
		"np4K1xtq": "", "sYsa10a3": "", "N4XVE1uA": "0,0", "L8iA9M6c": "", "3sRN9BPS": "bf015_map_wilds.mp3",
		"nDf28LtU": "bf006_btl_boss.mp3", "HeA4I2dN": "1", "1e6jxQzf": "0", "PYgkvcsy": "", "qp37xTDh": name + "."}
}

func cpArea(id, land, name string) map[string]string {
	return map[string]string{"sHMai2ZG": "0", "VjCY7rX4": id, "V84mzqoX": name, "3v1qg7Uj": "1", "9C64Qwe0": land, "XuJL4pc5": "50000",
		"b5VveUd8": "area_sp.jpg", "H0UB8pqm": "sp_quest_banner_teles_2.png", "HSRhkf70": "0", "np4K1xtq": "", "N4XVE1uA": "0",
		"gq73WFmj": "", "qp37xTDh": "SP Dungeon"}
}

func cpLand(id, name string) map[string]string {
	return map[string]string{"9C64Qwe0": id, "y1pHwW54": name, "7Lx3qcDU": "0", "XuJL4pc5": id, "0Cq2AlXW": "1", "b5VveUd8": "0",
		"SnNtTh51": "1020", "M6C1aXfR": "489", "jfN15EdJ": "3", "HSRhkf70": "0", "N4XVE1uA": "0", "qp37xTDh": name + "."}
}

// cpRecipe returns a recipe_mst row (the ten columns of F_RECIPE_MST, in their order).
func cpRecipe(id, item, mats string) map[string]string {
	return map[string]string{"4HqhTf3a": id, "kixHbe54": item, "wgV86x1q": "1", "HTVh8a65": "10", "75YV2q1i": mats, "7dEB1Kwj": "",
		"H6k1LIxC": "-1", "XuJL4pc5": "20000", "qA7M9EjP": "0000-00-00 00:00:00", "SzV0Nps7": "9999-12-31 23:59:59"}
}

// cpFixture is the X9 fixture (unit tables), plus the place tables: the server has the
// dungeons 100660 (Vortex, area 100001) and 300 (land 1, area 300), their missions 100660,
// 100661 and 300; the client the same ones (F_MISSION_MST in two parts) and the lands 1 and
// 99. And the recipes 1 and 2 (batch AT4b), on both sides (F_RECIPE_MST in one part).
func newCPFixture(t *testing.T) *cuFixture {
	t.Helper()
	f := newCUFixture(t)
	dungeons := cuRows{cpDungeon("100660", "100001", "99", "Guardians of Lore"), cpDungeon("300", "300", "1", "Lizeria")}
	missions := cuRows{cpMission("100660", "100660", "100001", "99", "Lv. 3"), cpMission("100661", "100660", "100001", "99", "Lv. 5"),
		cpMission("300", "300", "300", "1", "Story")}
	areas := cuRows{cpArea("100001", "99", "Enhancement"), cpArea("300", "1", "St. Lamia")}
	f.write(filepath.Join(f.mst, "dungeon_mst.json"), map[string]cuRows{"01pzrTCm": dungeons})
	f.write(filepath.Join(f.mst, "mission_mst.json"), map[string]cuRows{"oXeC1Ak9": missions})
	f.write(filepath.Join(f.mst, "area_mst.json"), map[string]cuRows{"3SG2wX0R": areas})
	recipes := cuRows{cpRecipe("1", "800015", "800010:1,800011:1"), cpRecipe("2", "20000", "10000:2")}
	f.write(filepath.Join(f.mst, "recipe_mst.json"), map[string]cuRows{"8f0bCciN": recipes})
	client := map[string][]cuRows{
		"F_DUNGEON_MST": {dungeons},
		"F_MISSION_MST": {missions[:1], missions[1:]},
		"F_LAND_MST":    {{cpLand("1", "Grand Gaia"), cpLand("99", "Vortex")}},
		"F_RECIPE_MST":  {recipes},
	}
	b, err := os.ReadFile(filepath.Join(f.mst, "version_info_mst.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vi map[string]cuRows
	if err := json.Unmarshal(b, &vi); err != nil {
		t.Fatal(err)
	}
	for n, spec := range clientPlaceSpecs {
		version, parts := int32(1002+n*100), client[spec.ID]
		total := 0
		for i, part := range parts {
			name := mstPartFileName(version, spec.FileKey, int32(i+1), int32(len(parts)))
			f.write(filepath.Join(f.assets, "mst", name), cuEncryptPart(cuRaw(part), spec.aesKey))
			total += len(part)
		}
		vi["w"] = append(vi["w"], map[string]string{"moWQ30GH": spec.ID, "e3QNsuZ8": "", "d2RFtP8T": itoaTest(int(version)),
			"H6k1LIxC": itoaTest(len(parts)), "5kbnkTp0": itoaTest(total)})
	}
	f.write(filepath.Join(f.mst, "version_info_mst.json"), vi)
	return f
}

// cpOverlays returns the overrides of step 3 of the proof: the dungeon 979980 in the known
// area 100001, the new area 197990 and its dungeon 979970; the missions 979991 (in the known
// dungeon 100660), 979980, 979981 and 979970.
func cpOverlays() map[string]cuRows {
	return map[string]cuRows{
		"dungeon_mst.json": {cpDungeon("979980", "100001", "99", "Atelier Proof Dungeon P2"), cpDungeon("979970", "197990", "99", "Atelier Proof Dungeon P3")},
		"mission_mst.json": {cpMission("979991", "100660", "100001", "99", "Atelier Proof P1"),
			cpMission("979980", "979980", "100001", "99", "Atelier Proof P2 Lv. 1"), cpMission("979981", "979980", "100001", "99", "Atelier Proof P2 Lv. 2"),
			cpMission("979970", "979970", "197990", "99", "Atelier Proof P3 Lv. 1")},
		"area_mst.json": {cpArea("197990", "99", "Atelier Proof Area P3")},
	}
}

func (f *cuFixture) writeOverlays(over map[string]cuRows) {
	for table, rows := range over {
		f.write(filepath.Join(f.balance, "server", "mst", table), map[string]any{"format": 1, "table": table, "rows": rows})
	}
}

func cpValidFile() map[string]any {
	return map[string]any{"format": 1, "dungeons": []string{"979980", "979970"}, "missions": []string{"979991", "979980", "979981", "979970"}}
}

func (f *cuFixture) placesSrc() ClientPlacesSource {
	return ClientPlacesSource{MstRoot: f.mst, AssetRoots: []string{filepath.Join(f.t.TempDir(), "empty"), f.assets}, BalanceRoot: f.balance}
}

// cpRowsOf returns the rows of a published part.
func cpRowsOf(t *testing.T, data []byte, key string) []map[string]string {
	t.Helper()
	raws, err := cuDecryptPart(data, key)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]string
	for _, r := range raws {
		var m map[string]string
		if err := json.Unmarshal(r, &m); err != nil {
			t.Fatalf("row %s: %v", r, err)
		}
		out = append(out, m)
	}
	return out
}

// TestClientPlacesTaken (extension X20) checks the file accepted at startup (on the first load
// of dungeon_mst by the cache): F_DUNGEON_MST and F_MISSION_MST published with the server rows
// (overrides included) at the end of their last part, after the X9 tables; parts served;
// versions drawn from the content, the same as the dry-run verdict's.
func TestClientPlacesTaken(t *testing.T) {
	f := newCPFixture(t)
	resetForge(t, f.balance)
	ResetClientUnitsForTest()
	t.Cleanup(ResetClientUnitsForTest)
	SetClientAssetRoots([]string{f.assets})
	t.Cleanup(func() { SetClientAssetRoots(nil) })
	f.writeOverlays(cpOverlays())
	f.write(filepath.Join(f.balance, "server", "client_units.json"), cuValidFile())
	f.write(filepath.Join(f.balance, filepath.FromSlash(PathClientPlaces)), cpValidFile())

	// Another table does not read the file; dungeon_mst, through the cache hook, reads it.
	h := CacheHooks()
	h.MergedMstText(f.mst, "area_mst.json")
	if GetClientPlacesStatus().Present {
		t.Fatal("read when loading area_mst")
	}
	h.MergedMstText(f.mst, "dungeon_mst.json")
	LoadClientUnitsAtBoot(f.mst) // X9: on the first load of a unit table
	st := GetClientPlacesStatus()
	if !st.Present || !st.Applied || st.Error != "" || st.Sha256 == "" || !slices.Equal(st.Dungeons, []string{"979980", "979970"}) ||
		len(st.Missions) != 4 || len(st.Lands) != 0 || len(st.Tables) != 2 {
		t.Fatalf("status: %+v", st)
	}
	all := ClientUnitTables()
	if len(all) != 12 || all[0].ID != "F_UNIT_MST" || all[10].ID != "F_DUNGEON_MST" || all[11].ID != "F_MISSION_MST" {
		t.Fatalf("published tables (X9 then X20): %+v", all)
	}
	dungeons, missions := all[10], all[11]
	// Batch AT7b: each table says which file publishes it (the log names it).
	if all[0].Source != PathClientUnits || dungeons.Source != PathClientPlaces || missions.Source != PathClientPlaces ||
		ClientPartSource(missions.PartName(2)) != PathClientPlaces || ClientPartSource(all[0].PartName(all[0].FileCount)) != PathClientUnits {
		t.Fatalf("sources: %q %q %q", all[0].Source, dungeons.Source, missions.Source)
	}
	if dungeons.Base != 1002 || dungeons.FileCount != 1 || dungeons.RecordNum != 4 || dungeons.Added != 2 || dungeons.Version < 1000000 ||
		dungeons.FileKey != "B57MJYoF" {
		t.Fatalf("F_DUNGEON_MST: %+v", dungeons)
	}
	if missions.Base != 1102 || missions.FileCount != 2 || missions.RecordNum != 7 || missions.Added != 4 || missions.FileKey != "4gA3WCQX" {
		t.Fatalf("F_MISSION_MST: %+v", missions)
	}
	// The parts: F_DUNGEON_MST in one rebuilt part; F_MISSION_MST, the first one from the dump,
	// the second with the four missions at the end, in the file's order, as the server has
	// them (plain-text name included).
	data, file, ok := ClientUnitPart(dungeons.PartName(1))
	if !ok || file != "" {
		t.Fatalf("part of F_DUNGEON_MST: %v %q", ok, file)
	}
	rows := cpRowsOf(t, data, "w5W8RPSG")
	if len(rows) != 4 || rows[0]["MHx05sXt"] != "100660" || rows[2]["MHx05sXt"] != "979980" || rows[3]["bWsLFP96"] != "Atelier Proof Dungeon P3" ||
		!maps.Equal(rows[3], cpDungeon("979970", "197990", "99", "Atelier Proof Dungeon P3")) {
		t.Fatalf("F_DUNGEON_MST published: %v", rows)
	}
	if _, file, ok = ClientUnitPart(missions.PartName(1)); !ok || file != filepath.Join(f.assets, "mst", "Ver1102_4gA3WCQX_1.dat") {
		t.Fatalf("part 1 of F_MISSION_MST: %v %q", ok, file)
	}
	data, _, ok = ClientUnitPart(missions.PartName(2))
	rows = cpRowsOf(t, data, "y1hZzE74")
	var ids []string
	for _, r := range rows {
		ids = append(ids, r["j28VNcUW"])
	}
	if !ok || !slices.Equal(ids, []string{"100661", "300", "979991", "979980", "979981", "979970"}) || rows[2]["0iAIR2LP"] != "Atelier Proof P1" {
		t.Fatalf("part 2 of F_MISSION_MST: %v", ids)
	}
	if _, _, ok := ClientUnitPart("Ver1102_4gA3WCQX_2.dat"); ok {
		t.Error("the dump version must not answer here")
	}
	// X9 still serves its parts.
	if _, _, ok := ClientUnitPart(all[0].PartName(2)); !ok {
		t.Error("part of F_UNIT_MST")
	}

	// The dry-run verdict says the same as startup; the same rows, the same versions; a row
	// changed on the server side (the name of a mission), another version for F_MISSION_MST
	// alone.
	v := ValidateClientPlaces(cuJSON(t, cpValidFile()), f.placesSrc())
	if v.Error != "" || len(v.Tables) != 2 || v.Tables[0] != dungeons || v.Tables[1] != missions {
		t.Fatalf("dry run: %+v", v)
	}
	over := cpOverlays()
	over["mission_mst.json"][0]["0iAIR2LP"] = "Atelier Proof P1 bis"
	f.writeOverlays(over)
	v = ValidateClientPlaces(cuJSON(t, cpValidFile()), f.placesSrc())
	if v.Error != "" || v.Tables[0].Version != dungeons.Version || v.Tables[1].Version == missions.Version {
		t.Fatalf("name changed: %+v", v)
	}

	// The proposed state (Overlay) wins over the disk: without an override on disk, the dungeon
	// and the missions come from the given bytes.
	for table := range over {
		if err := os.Remove(filepath.Join(f.balance, "server", "mst", table)); err != nil {
			t.Fatal(err)
		}
	}
	src := f.placesSrc()
	if v := ValidateClientPlaces(cuJSON(t, cpValidFile()), src); !strings.Contains(v.Error, "Dungeon 979980 is not in the server's dungeon_mst") {
		t.Fatalf("without override: %+v", v)
	}
	proposed := map[string][]byte{}
	for table, rows := range cpOverlays() {
		proposed[table] = cuJSON(t, map[string]any{"format": 1, "table": table, "rows": rows})
	}
	src.Overlay = func(file string) ([]byte, bool, error) { b, ok := proposed[file]; return b, ok, nil }
	if v := ValidateClientPlaces(cuJSON(t, cpValidFile()), src); v.Error != "" || v.Tables[1] != missions {
		t.Fatalf("proposed state: %+v", v)
	}

	// The ids taken on the client side (the workshop): F_DUNGEON_MST and F_MISSION_MST of the dump.
	keys, err := ClientTableKeys(f.src(), "mission_mst.json")
	if err != nil || len(keys) != 3 || !keys["100661"] || keys["979991"] {
		t.Fatalf("F_MISSION_MST keys: %v %v", keys, err)
	}
	if keys, err = ClientTableKeys(f.src(), "dungeon_mst.json"); err != nil || len(keys) != 2 || !keys["300"] {
		t.Fatalf("F_DUNGEON_MST keys: %v %v", keys, err)
	}
	if _, err := ClientTableKeys(f.src(), "area_mst.json"); err == nil {
		t.Error("area_mst has no published client table")
	}
}

// TestClientPlacesLands (extension X20) checks a new land (a row of F_LAND_MST) and a dungeon
// in an area of that land: F_LAND_MST published in addition.
func TestClientPlacesLands(t *testing.T) {
	f := newCPFixture(t)
	resetForge(t, f.balance)
	ResetClientUnitsForTest()
	t.Cleanup(ResetClientUnitsForTest)
	over := map[string]cuRows{
		"area_mst.json":    {cpArea("97900", "979", "Atelier Area P4")},
		"dungeon_mst.json": {cpDungeon("97900", "97900", "979", "Atelier Dungeon P4")},
		"mission_mst.json": {cpMission("97900", "97900", "97900", "979", "Atelier Proof P4")},
	}
	f.writeOverlays(over)
	file := map[string]any{"format": 1, "dungeons": []string{"97900"}, "missions": []string{"97900"}}
	if v := ValidateClientPlaces(cuJSON(t, file), f.placesSrc()); !strings.Contains(v.Error,
		"Dungeon 97900 is in land 979, which the client does not know (F_LAND_MST) and lands does not publish.") {
		t.Fatalf("without the land: %+v", v)
	}
	file["lands"] = []map[string]string{cpLand("979", "Atelier Land P4")}
	v := ValidateClientPlaces(cuJSON(t, file), f.placesSrc())
	if v.Error != "" || len(v.Tables) != 3 || v.Tables[2].ID != "F_LAND_MST" || v.Tables[2].Added != 1 || v.Tables[2].RecordNum != 3 ||
		!slices.Equal(v.Lands, []string{"979"}) {
		t.Fatalf("with the land: %+v", v)
	}
	SetClientAssetRoots([]string{f.assets})
	t.Cleanup(func() { SetClientAssetRoots(nil) })
	f.write(filepath.Join(f.balance, filepath.FromSlash(PathClientPlaces)), file)
	LoadClientPlacesAtBoot(f.mst)
	tables := ClientUnitTables()
	if len(tables) != 3 || tables[2] != v.Tables[2] {
		t.Fatalf("startup: %+v", tables)
	}
	data, _, ok := ClientUnitPart(tables[2].PartName(1))
	rows := cpRowsOf(t, data, "drCPNM10")
	if !ok || len(rows) != 3 || !maps.Equal(rows[2], cpLand("979", "Atelier Land P4")) {
		t.Fatalf("F_LAND_MST published: %v", rows)
	}
}

// TestClientPlacesAbsent (extension X20) checks that without a root or without a file,
// nothing is read (no log, no table, no part): the previous path.
func TestClientPlacesAbsent(t *testing.T) {
	f := newCPFixture(t)
	f.writeOverlays(cpOverlays())
	SetClientAssetRoots([]string{f.assets})
	t.Cleanup(func() { SetClientAssetRoots(nil) })
	for _, root := range []string{"", f.balance} {
		resetForge(t, root)
		ResetClientUnitsForTest()
		text, ok := CacheHooks().MergedMstText(f.mst, "mission_mst.json")
		if root == "" && (ok || len(text) != 0) {
			t.Fatalf("no root, mission_mst: %v", ok)
		}
		if st := GetClientPlacesStatus(); st.Present || st.Applied || ClientUnitTables() != nil {
			t.Fatalf("root %q: %+v", root, st)
		}
		if _, _, ok := ClientUnitPart("Ver1002_B57MJYoF.dat"); ok {
			t.Fatal("no part must answer")
		}
	}
	ResetClientUnitsForTest()
}

// TestClientPlacesRefused (extension X20) checks each rejection, at startup and as a dry run,
// the same; a rejected file publishes nothing.
func TestClientPlacesRefused(t *testing.T) {
	file := func(edit func(m map[string]any)) func(*cuFixture) []byte {
		return func(f *cuFixture) []byte {
			m := cpValidFile()
			edit(m)
			return cuJSON(f.t, m)
		}
	}
	overlay := func(edit func(over map[string]cuRows)) func(*cuFixture) []byte {
		return func(f *cuFixture) []byte {
			over := cpOverlays()
			edit(over)
			f.writeOverlays(over)
			return cuJSON(f.t, cpValidFile())
		}
	}
	raw := func(text string) func(*cuFixture) []byte { return func(*cuFixture) []byte { return []byte(text) } }
	cases := []struct {
		name  string
		build func(*cuFixture) []byte
		want  string
	}{
		{"not an object", raw(`[1]`), "The file is not a JSON object"},
		{"text after", raw(`{"format": 1, "missions": ["979991"]} {}`), "The file has text after its JSON object."},
		{"format", file(func(m map[string]any) { m["format"] = 2 }), "format must be 1."},
		{"unknown key", file(func(m map[string]any) { m["areas"] = []string{"197990"} }), `Unknown top-level key "areas"`},
		{"empty", raw(`{"format": 1}`), "The file lists no dungeon, no mission, no land and no recipe"},
		{"empty list", file(func(m map[string]any) { m["dungeons"] = []string{} }), "dungeons must be a non-empty list of dungeon ids"},
		{"id", file(func(m map[string]any) { m["missions"] = []string{"0979991"} }), `"0979991" is not a mission id`},
		{"id as a number", raw(`{"format": 1, "missions": [979991]}`), "missions must be a non-empty list of mission ids"},
		{"twice", file(func(m map[string]any) { m["missions"] = []string{"979991", "979991"} }), "Mission 979991 is listed twice."},
		{"dungeon missing from the server", file(func(m map[string]any) { m["dungeons"] = []string{"979980", "979970", "979960"} }),
			"Dungeon 979960 is not in the server's dungeon_mst; server/mst/dungeon_mst.json must add it first."},
		{"known dungeon", file(func(m map[string]any) { m["dungeons"] = []string{"100660"} }),
			"The client already knows dungeon 100660 in the same area and land; listing it publishes nothing."},
		{"mission missing from the server", file(func(m map[string]any) { m["missions"] = []string{"979999"} }),
			"Mission 979999 is not in the server's mission_mst; server/mst/mission_mst.json must add it first."},
		{"known mission", file(func(m map[string]any) { m["missions"] = []string{"100661"} }),
			"The client already knows mission 100661; listing it publishes nothing."},
		{"unknown dungeon of the mission", file(func(m map[string]any) { delete(m, "dungeons") }),
			"Mission 979980 is in dungeon 979980, which the client does not know (F_DUNGEON_MST) and dungeons does not publish."},
		{"missing area", func(f *cuFixture) []byte {
			if err := os.Remove(filepath.Join(f.balance, "server", "mst", "area_mst.json")); err != nil {
				f.t.Fatal(err)
			}
			return cuJSON(f.t, cpValidFile())
		},
			"Dungeon 979970 is in area 197990, which is not in the server's area_mst; server/mst/area_mst.json must add it."},
		{"area of another land", overlay(func(over map[string]cuRows) { over["area_mst.json"][0]["9C64Qwe0"] = "1" }),
			"Dungeon 979970 is in land 99 but its area 197990 is in land 1; a dungeon belongs to the land of its area."},
		{"unknown land", overlay(func(over map[string]cuRows) {
			over["area_mst.json"][0]["9C64Qwe0"] = "979"
			over["dungeon_mst.json"][1]["9C64Qwe0"] = "979"
		}), "Dungeon 979970 is in land 979, which the client does not know (F_LAND_MST) and lands does not publish."},
		{"mission outside the area of its dungeon", overlay(func(over map[string]cuRows) { over["mission_mst.json"][3]["VjCY7rX4"] = "100001" }),
			"Mission 979970 is in area 100001 of land 99, but its dungeon 979970 is in area 197990 of land 99"},
		{"override rejected: the image", overlay(func(over map[string]cuRows) { delete(over["dungeon_mst.json"][0], "M2cv6dum") }),
			"Dungeon 979980 is not in the server's dungeon_mst"},
		{"known land", file(func(m map[string]any) { m["lands"] = []map[string]string{cpLand("99", "Vortex")} }),
			"The client already knows land 99; listing it publishes nothing."},
		{"land without a column", file(func(m map[string]any) {
			l := cpLand("979", "x")
			delete(l, "jfN15EdJ")
			m["lands"] = []map[string]string{l}
		}), "Row #1 of lands does not carry the columns of F_LAND_MST; missing: jfN15EdJ."},
		{"land as numbers", raw(`{"format": 1, "lands": [{"9C64Qwe0": 979}]}`), "Row #1 of lands must be an object of text values"},
		{"land twice", file(func(m map[string]any) { m["lands"] = []map[string]string{cpLand("979", "a"), cpLand("979", "b")} }),
			"Land 979 is listed twice."},
		{"table published by hand", func(f *cuFixture) []byte {
			f.write(filepath.Join(f.balance, "content", "F_MISSION_MST", "manifest.json"), map[string]any{"table": "F_MISSION_MST"})
			return cuJSON(f.t, cpValidFile())
		}, "content/F_MISSION_MST/manifest.json already publishes F_MISSION_MST by hand; client_places.json builds on the game's own tables only."},
		{"client part missing", func(f *cuFixture) []byte {
			if err := os.Remove(filepath.Join(f.assets, "mst", "Ver1102_4gA3WCQX_2.dat")); err != nil {
				f.t.Fatal(err)
			}
			return cuJSON(f.t, cpValidFile())
		}, "The client's F_MISSION_MST part mst/Ver1102_4gA3WCQX_2.dat is not in the game content."},
		{"too big", raw(`{"format": 1, "missions": ["` + strings.Repeat("1", kMaxClientPlacesBytes) + `"]}`), "at most 1 MiB is read"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newCPFixture(t)
			resetForge(t, f.balance)
			ResetClientUnitsForTest()
			t.Cleanup(ResetClientUnitsForTest)
			SetClientAssetRoots([]string{f.assets})
			t.Cleanup(func() { SetClientAssetRoots(nil) })
			f.writeOverlays(cpOverlays())
			b := c.build(f)
			v := ValidateClientPlaces(b, f.placesSrc())
			if !strings.Contains(v.Error, c.want) || v.Tables != nil {
				t.Fatalf("dry run: %+v; want %q", v, c.want)
			}
			f.write(filepath.Join(f.balance, filepath.FromSlash(PathClientPlaces)), b)
			LoadClientPlacesAtBoot(f.mst)
			st := GetClientPlacesStatus()
			if !st.Present || st.Applied || st.Error != v.Error || ClientUnitTables() != nil {
				t.Fatalf("startup: %+v; dry run %q", st, v.Error)
			}
			if _, _, ok := ClientUnitPart("Ver1002_B57MJYoF.dat"); ok {
				t.Fatal("a part answers")
			}
		})
	}
}

// TestClientPlacesKeys (extension X20) checks that BF_CLIENT_MST_KEYS accepts F_DUNGEON_MST,
// F_MISSION_MST and F_LAND_MST; a replaced key for F_MISSION_MST: the table encrypted with
// the old one is rejected, with the new one it is read and its published part reads with the
// new key.
func TestClientPlacesKeys(t *testing.T) {
	keys, err := ParseClientTableKeys("F_DUNGEON_MST=a,F_MISSION_MST=K3y-Neuve,F_LAND_MST=c")
	if err != nil || len(keys) != 3 || keys["F_MISSION_MST"] != "K3y-Neuve" {
		t.Fatalf("%v %v", keys, err)
	}
	f := newCPFixture(t)
	resetForge(t, f.balance)
	f.writeOverlays(cpOverlays())
	t.Cleanup(func() { SetClientTableKeys(nil) })
	SetClientTableKeys(map[string]string{"F_MISSION_MST": "K3y-Neuve"})
	if v := ValidateClientPlaces(cuJSON(t, cpValidFile()), f.placesSrc()); !strings.Contains(v.Error, "could not be decoded") {
		t.Fatalf("old key: %+v", v)
	}
	b, _ := os.ReadFile(filepath.Join(f.assets, "mst", "Ver1102_4gA3WCQX_2.dat"))
	rows, err := cuDecryptPart(b, "y1hZzE74")
	if err != nil {
		t.Fatal(err)
	}
	f.write(filepath.Join(f.assets, "mst", "Ver1102_4gA3WCQX_2.dat"), cuEncryptPart(rows, "K3y-Neuve"))
	b, _ = os.ReadFile(filepath.Join(f.assets, "mst", "Ver1102_4gA3WCQX_1.dat"))
	if rows, err = cuDecryptPart(b, "y1hZzE74"); err != nil {
		t.Fatal(err)
	}
	f.write(filepath.Join(f.assets, "mst", "Ver1102_4gA3WCQX_1.dat"), cuEncryptPart(rows, "K3y-Neuve"))
	ResetClientUnitsForTest()
	t.Cleanup(ResetClientUnitsForTest)
	SetClientAssetRoots([]string{f.assets})
	t.Cleanup(func() { SetClientAssetRoots(nil) })
	f.write(filepath.Join(f.balance, filepath.FromSlash(PathClientPlaces)), cpValidFile())
	LoadClientPlacesAtBoot(f.mst)
	tables := ClientUnitTables()
	if len(tables) != 2 || tables[1].ID != "F_MISSION_MST" {
		t.Fatalf("%+v %+v", tables, GetClientPlacesStatus())
	}
	data, _, _ := ClientUnitPart(tables[1].PartName(2))
	if _, err := cuDecryptPart(data, "y1hZzE74"); err == nil {
		t.Error("the published part reads with the old key")
	}
	if len(cpRowsOf(t, data, "K3y-Neuve")) != 6 {
		t.Error("the published part does not read with the new key")
	}
}

// TestClientPlacesRecipes (extension X20, batch AT4b) checks a recipe added by
// server/mst/recipe_mst.json and named in recipes: F_RECIPE_MST published, the server row at
// the end of the single part, version drawn from the content, the same at startup and as a
// dry run (proposed state included); a recipe absent from the server or already known to the
// client gets the file rejected; BF_CLIENT_MST_KEYS accepts F_RECIPE_MST; ClientTableKeys
// reads F_RECIPE_MST.
func TestClientPlacesRecipes(t *testing.T) {
	f := newCPFixture(t)
	resetForge(t, f.balance)
	ResetClientUnitsForTest()
	t.Cleanup(ResetClientUnitsForTest)
	SetClientAssetRoots([]string{f.assets})
	t.Cleanup(func() { SetClientAssetRoots(nil) })
	// recipe_mst has no key known to the forge: the override states it (like the workshop).
	recipeOverlay := func(rows ...map[string]string) map[string]any {
		return map[string]any{"format": 1, "table": "recipe_mst.json", "key": []string{"4HqhTf3a"}, "rows": rows}
	}
	writeRecipes := func(rows ...map[string]string) {
		f.write(filepath.Join(f.balance, "server", "mst", "recipe_mst.json"), recipeOverlay(rows...))
	}
	row := cpRecipe("900001", "900001", "10000:2,10600:1")
	writeRecipes(row)
	file := map[string]any{"format": 1, "recipes": []string{"900001"}}
	v := ValidateClientPlaces(cuJSON(t, file), f.placesSrc())
	if v.Error != "" || !slices.Equal(v.Recipes, []string{"900001"}) || len(v.Tables) != 1 {
		t.Fatalf("dry run: %+v", v)
	}
	recipes := v.Tables[0]
	if recipes.ID != "F_RECIPE_MST" || recipes.Base != 1302 || recipes.FileCount != 1 || recipes.RecordNum != 3 || recipes.Added != 1 ||
		recipes.FileKey != "3TM68IaF" || recipes.Version < 1000000 || recipes.Version == 1302 {
		t.Fatalf("F_RECIPE_MST: %+v", recipes)
	}

	// Startup: on the first load of recipe_mst by the cache.
	f.write(filepath.Join(f.balance, filepath.FromSlash(PathClientPlaces)), file)
	CacheHooks().MergedMstText(f.mst, "recipe_mst.json")
	st := GetClientPlacesStatus()
	if !st.Applied || !slices.Equal(st.Recipes, []string{"900001"}) || len(st.Tables) != 1 || st.Tables[0].Version != recipes.Version {
		t.Fatalf("status: %+v", st)
	}
	tables := ClientUnitTables()
	if len(tables) != 1 || tables[0].ID != "F_RECIPE_MST" || tables[0].Source != PathClientPlaces {
		t.Fatalf("published tables: %+v", tables)
	}
	data, file2, ok := ClientUnitPart(tables[0].PartName(1))
	if !ok || file2 != "" {
		t.Fatalf("part of F_RECIPE_MST: %v %q", ok, file2)
	}
	rows := cpRowsOf(t, data, "na7Wb8u1")
	if len(rows) != 3 || rows[0]["4HqhTf3a"] != "1" || !maps.Equal(rows[2], row) {
		t.Fatalf("F_RECIPE_MST published: %v", rows)
	}

	// The row changed on the server side: another version. The proposed state wins over the disk.
	writeRecipes(cpRecipe("900001", "900001", "10000:3"))
	if v2 := ValidateClientPlaces(cuJSON(t, file), f.placesSrc()); v2.Error != "" || v2.Tables[0].Version == recipes.Version {
		t.Fatalf("changed row: %+v", v2)
	}
	src := f.placesSrc()
	proposed := cuJSON(t, recipeOverlay(row))
	src.Overlay = func(name string) ([]byte, bool, error) {
		if name == "recipe_mst.json" {
			return proposed, true, nil
		}
		return nil, false, nil
	}
	if v2 := ValidateClientPlaces(cuJSON(t, file), src); v2.Error != "" || v2.Tables[0] != recipes {
		t.Fatalf("proposed state: %+v", v2)
	}

	// The rejections.
	for _, c := range []struct {
		recipes []string
		want    string
	}{
		{[]string{"900002"}, "Recipe 900002 is not in the server's recipe_mst; server/mst/recipe_mst.json must add it first."},
		{[]string{"2"}, "The client already knows recipe 2; listing it publishes nothing."},
		{[]string{"900001", "900001"}, "Recipe 900001 is listed twice."},
		{[]string{}, "recipes must be a non-empty list of recipe ids"},
	} {
		if v := ValidateClientPlaces(cuJSON(t, map[string]any{"format": 1, "recipes": c.recipes}), f.placesSrc()); !strings.Contains(v.Error, c.want) || v.Tables != nil {
			t.Errorf("%v: %+v; want %q", c.recipes, v, c.want)
		}
	}

	// The ids taken on the client side (the workshop), the configurable key.
	keys, err := ClientTableKeys(f.src(), "recipe_mst.json")
	if err != nil || len(keys) != 2 || !keys["2"] || keys["900001"] {
		t.Fatalf("F_RECIPE_MST keys: %v %v", keys, err)
	}
	if k, err := ParseClientTableKeys("F_RECIPE_MST=K3y"); err != nil || k["F_RECIPE_MST"] != "K3y" {
		t.Fatalf("BF_CLIENT_MST_KEYS: %v %v", k, err)
	}
}

// Intended deviation E48: a dungeon known to the client that the server places in another
// area (Winter Paradise, 80013400) is published in place of its row, in its part, without an
// extra row.
func TestClientPlacesDungeonPlacementE48(t *testing.T) {
	f := newCPFixture(t)
	resetForge(t, f.balance)
	ResetClientUnitsForTest()
	t.Cleanup(ResetClientUnitsForTest)
	SetClientAssetRoots([]string{f.assets})
	t.Cleanup(func() { SetClientAssetRoots(nil) })
	f.writeOverlays(map[string]cuRows{
		"dungeon_mst.json": {cpDungeon("100660", "197990", "99", "Guardians of Lore")},
		"area_mst.json":    {cpArea("197990", "99", "Own Area")},
	})
	f.write(filepath.Join(f.balance, filepath.FromSlash(PathClientPlaces)), map[string]any{"format": 1, "dungeons": []string{"100660"}})

	CacheHooks().MergedMstText(f.mst, "dungeon_mst.json")
	LoadClientUnitsAtBoot(f.mst)
	st := GetClientPlacesStatus()
	if !st.Present || !st.Applied || st.Error != "" || !slices.Equal(st.Dungeons, []string{"100660"}) || len(st.Tables) != 1 {
		t.Fatalf("status: %+v", st)
	}
	d := st.Tables[0]
	if d.ID != "F_DUNGEON_MST" || d.RecordNum != 2 || d.Added != 0 || d.FileCount != 1 || d.Version < 1000000 {
		t.Fatalf("F_DUNGEON_MST: %+v", d)
	}
	data, file, ok := ClientUnitPart(d.PartName(1))
	if !ok || file != "" {
		t.Fatalf("part: %v %q", ok, file)
	}
	rows := cpRowsOf(t, data, "w5W8RPSG")
	if len(rows) != 2 || !maps.Equal(rows[0], cpDungeon("100660", "197990", "99", "Guardians of Lore")) || rows[1]["MHx05sXt"] != "300" {
		t.Fatalf("F_DUNGEON_MST published: %v", rows)
	}
}
