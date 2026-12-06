package forge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/cache/cachetest"
)

// cuUnitRow is the server's unit row for 750257, with some columns changed.
func cuUnitRow(changes map[string]string) map[string]string {
	row := cuServerTables()["unit_mst.json"][2]
	for k, v := range changes {
		row[k] = v
	}
	return row
}

// TestClientTableKeys (extension X9, BF_CLIENT_MST_KEYS): the variable is read strictly; a
// replaced key is used to read the client's table and to encrypt the published part; without
// the variable, today's keys.
func TestClientTableKeys(t *testing.T) {
	keys, err := ParseClientTableKeys("")
	if err != nil || len(keys) != 0 {
		t.Fatalf("empty: %v %v", keys, err)
	}
	keys, err = ParseClientTableKeys(" F_UNIT_MST=K3y-Neuve , F_ITEM_MST=abc")
	if err != nil || len(keys) != 2 || keys["F_UNIT_MST"] != "K3y-Neuve" || keys["F_ITEM_MST"] != "abc" {
		t.Fatalf("two keys: %v %v", keys, err)
	}
	for _, c := range []struct{ in, want string }{
		{"F_UNIT_MST", "is not <TABLE>=<key>"},
		{"=abc", "is not <TABLE>=<key>"},
		{"F_GACHA_MST=abc", "table F_GACHA_MST is unknown; allowed tables: F_UNIT_MST,"},
		{"F_UNIT_MST=a,F_UNIT_MST=b", "table F_UNIT_MST named twice"},
		{"F_UNIT_MST=", "1 to 16 characters"},
		{"F_UNIT_MST=" + strings.Repeat("a", 17), "1 to 16 characters"},
		{"F_UNIT_MST=a b", "printable ASCII"},
		{"F_UNIT_MST=a=b", "printable ASCII"},
		{"F_UNIT_MST=clé", "printable ASCII"},
	} {
		if _, err := ParseClientTableKeys(c.in); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.in, err, c.want)
		}
	}

	f := newCUFixture(t)
	t.Cleanup(func() { SetClientTableKeys(nil) })
	// The default: today's key reads the dump's table.
	SetClientTableKeys(nil)
	if v := ValidateClientUnits(cuJSON(t, cuValidFile()), f.src()); v.Error != "" {
		t.Fatalf("today's keys: %+v", v)
	}
	// Another key for F_UNIT_MST, with the client's table encrypted with the old one: rejected.
	SetClientTableKeys(map[string]string{"F_UNIT_MST": "K3y-Neuve"})
	if v := ValidateClientUnits(cuJSON(t, cuValidFile()), f.src()); !strings.Contains(v.Error, "F_UNIT_MST part mst/Ver1000_2r9cNSdt_1.dat could not be decoded") {
		t.Fatalf("wrong key: %+v", v)
	}
	// The client's table encrypted with the new key (partial replacement: the other tables
	// keep theirs): taken, and the published part encrypted with it.
	client := cuServerTables()["unit_mst.json"][:2]
	for i, part := range []cuRows{client[:1], client[1:]} {
		f.write(filepath.Join(f.assets, "mst", mstPartFileName(1000, "2r9cNSdt", int32(i+1), 2)), cuEncryptPart(cuRaw(part), "K3y-Neuve"))
	}
	resetForge(t, f.balance)
	ResetClientUnitsForTest()
	t.Cleanup(ResetClientUnitsForTest)
	SetClientAssetRoots([]string{f.assets})
	f.write(filepath.Join(f.balance, "server", "client_units.json"), cuValidFile())
	LoadClientUnitsAtBoot(f.mst)
	if st := GetClientUnitsStatus(); !st.Applied || st.Error != "" || len(st.Tables) != 10 {
		t.Fatalf("new key: %+v", st)
	}
	unit := ClientUnitTables()[0]
	data, _, ok := ClientUnitPart(unit.PartName(2))
	if rows, err := cuDecryptPart(data, "K3y-Neuve"); !ok || err != nil || len(rows) != 2 || !strings.Contains(string(rows[1]), "750257") {
		t.Fatalf("published part: %v %v %s", ok, err, rows)
	}
	if _, err := cuDecryptPart(data, "7nL1WTUb"); err == nil {
		t.Fatal("the published part must not read with the old key")
	}
}

// TestClientUnitsRowFixes (extension X9, 2026-11-13): a unit row fixes the server's row (its
// extra skill), on the server side as in the published table; a row the client already has
// gets its texts replaced, in the part of the dump that carries it (re-encrypted), the rest of
// the table served as is.
func TestClientUnitsRowFixes(t *testing.T) {
	f := newCUFixture(t)
	// 750257 has skill 100 as its UBB, which the client already has; its skill table is in
	// two parts, row 100 in the first one.
	spec, _ := clientTableSpecOf("unit_mst.json")
	units := cuServerTables()["unit_mst.json"]
	units[2]["cb0P4mp1"] = "100"
	f.write(filepath.Join(f.mst, spec.File), map[string]cuRows{spec.Wrapper: units})
	skill, _ := clientTableSpecOf("skill_mst.json")
	for i, part := range []cuRows{cuServerTables()["skill_mst.json"][:1], {}} {
		f.write(filepath.Join(f.assets, "mst", mstPartFileName(1002, skill.FileKey, int32(i+1), 2)), cuEncryptPart(cuRaw(part), skill.aesKey))
	}
	_ = os.Remove(filepath.Join(f.assets, "mst", mstPartFileName(1002, skill.FileKey, 1, 1)))
	var versions map[string]cuRows
	b, _ := os.ReadFile(filepath.Join(f.mst, "version_info_mst.json"))
	if err := json.Unmarshal(b, &versions); err != nil {
		t.Fatal(err)
	}
	for _, r := range versions["w"] {
		if r["moWQ30GH"] == "F_SKILL_MST" {
			r["H6k1LIxC"] = "2"
		}
	}
	f.write(filepath.Join(f.mst, "version_info_mst.json"), versions)

	file := cuValidFile()
	rows := file["rows"].(map[string]cuRows)
	// Since 2026-11-14 (batch 109), the same row also fixes two frames of the artwork.
	rows["unit_mst.json"] = cuRows{cuUnitRow(map[string]string{"cb0P4mp1": "100", "cP83zNsv": "5",
		"6z54rgb3": "-196,-82,1100,1100", "KC3Jk8Br": "40,180,480.5,480.5,0"})}
	rows["skill_mst.json"] = cuRows{{"nj9Lw7mV": "100", "0nxpBDz2": "Blaze", "qp37xTDh": "Powerful Fire attack"}}

	resetForge(t, f.balance)
	ResetClientUnitsForTest()
	t.Cleanup(ResetClientUnitsForTest)
	SetClientAssetRoots([]string{f.assets})
	f.write(filepath.Join(f.balance, "server", "client_units.json"), file)

	// Server side: the fixed unit row, the skill with the redone texts.
	text, ok := clientUnitsMergedText(f.mst, "unit_mst.json", "", false)
	if !ok || !strings.Contains(text, `"cP83zNsv":"5"`) || strings.Count(text, `"pn16CNah"`) != 3 ||
		!strings.Contains(text, `"6z54rgb3":"-196,-82,1100,1100"`) || !strings.Contains(text, `"KC3Jk8Br":"40,180,480.5,480.5,0"`) {
		t.Fatalf("unit_mst merged: %v %s", ok, text)
	}
	if text, ok = clientUnitsMergedText(f.mst, "skill_mst.json", "", false); !ok || !strings.Contains(text, "Blaze") || strings.Contains(text, "Flare") {
		t.Fatalf("skill_mst merged: %v %s", ok, text)
	}
	st := GetClientUnitsStatus()
	if !st.Applied || st.Error != "" || st.Rows != 8 {
		t.Fatalf("status: %+v", st)
	}
	tables := map[string]ClientTableInfo{}
	for _, tb := range st.Tables {
		tables[tb.ID] = tb
	}
	// Client side: the published unit row carries the extra skill.
	unit := tables["F_UNIT_MST"]
	data, _, _ := ClientUnitPart(unit.PartName(2))
	if got, err := cuDecryptPart(data, "7nL1WTUb"); err != nil || len(got) != 2 || !strings.Contains(string(got[1]), `"cP83zNsv":"5"`) ||
		!strings.Contains(string(got[1]), `"6z54rgb3":"-196,-82,1100,1100"`) {
		t.Fatalf("F_UNIT_MST published: %v %s", err, got)
	}
	// The skill table: one row replaced (in the first part, re-encrypted), two added.
	sk := tables["F_SKILL_MST"]
	if sk.Replaced != 1 || sk.Added != 2 || sk.RecordNum != 3 || sk.FileCount != 2 {
		t.Fatalf("F_SKILL_MST: %+v", sk)
	}
	first, path, ok := ClientUnitPart(sk.PartName(1))
	got, err := cuDecryptPart(first, skill.aesKey)
	if !ok || path != "" || err != nil || len(got) != 1 || !strings.Contains(string(got[0]), "Blaze") {
		t.Fatalf("first part rebuilt: %v %q %v %s", ok, path, err, got)
	}
	last, _, _ := ClientUnitPart(sk.PartName(2))
	if got, err = cuDecryptPart(last, skill.aesKey); err != nil || len(got) != 2 || strings.Contains(string(last), "Blaze") {
		t.Fatalf("last part: %v %s", err, got)
	}
	// Another table: its first part stays the dump's, served as is.
	if _, path, ok = ClientUnitPart(unit.PartName(1)); !ok || path == "" {
		t.Fatalf("F_UNIT_MST part 1: %v %q", ok, path)
	}
	// The dry-run verdict matches the startup one, and the version follows the text.
	v := ValidateClientUnits(cuJSON(t, file), f.src())
	if v.Error != "" {
		t.Fatalf("verdict: %+v", v)
	}
	rows["skill_mst.json"][0]["0nxpBDz2"] = "Inferno"
	for _, tb := range ValidateClientUnits(cuJSON(t, file), f.src()).Tables {
		if tb.ID == "F_SKILL_MST" && tb.Version == sk.Version {
			t.Fatal("a changed text must change the table version")
		}
	}
}

// TestClientUnitsAddsUnit (extension X9, 2026-11-14): a unit row adds a unit that the server's
// unit_mst does not have (a community creation), if the file names it in units; it goes into
// the server's table, into the published part, and its archive record (X10) is validated
// against it. It is validated as complete like the others.
func TestClientUnitsAddsUnit(t *testing.T) {
	added := func() map[string]any {
		file := cuValidFile()
		file["units"] = []string{"750257", "770001"}
		rows := file["rows"].(map[string]cuRows)
		rows["unit_mst.json"] = cuRows{cuUnitRow(map[string]string{"pn16CNah": "770001", "utP1c0CD": "Forge",
			"7ofj5xa1": "5", "nj9Lw7mV": "100", "iEFZ6H19": "0", "oS3kTZ2W": "10"})}
		rows["unit_cgs_mst.json"] = cuRows{{"pn16CNah": "770001", "Kn51uR4Y": "f"}}
		rows["unit_comment_mst.json"] = cuRows{{"pn16CNah": "770001", "qp37xTDh": ""}}
		return file
	}
	f := newCUFixture(t)
	resetForge(t, f.balance)
	ResetClientUnitsForTest()
	t.Cleanup(ResetClientUnitsForTest)
	SetClientAssetRoots([]string{f.assets})
	f.write(filepath.Join(f.balance, "server", "client_units.json"), added())

	// Server side: the row added to unit_mst, the others kept.
	text, ok := clientUnitsMergedText(f.mst, "unit_mst.json", "", false)
	if !ok || !strings.Contains(text, `"pn16CNah":"770001"`) || strings.Count(text, `"pn16CNah"`) != 4 {
		t.Fatalf("unit_mst merged: %v %s", ok, text)
	}
	st := GetClientUnitsStatus()
	if !st.Applied || st.Error != "" || st.Added != 1 || len(st.Units) != 2 {
		t.Fatalf("status: %+v", st)
	}
	// Client side: the published part carries both units; skill 100 and leader skill 10,
	// which the client already has, are not republished.
	tables := map[string]ClientTableInfo{}
	for _, tb := range st.Tables {
		tables[tb.ID] = tb
	}
	unit := tables["F_UNIT_MST"]
	data, _, _ := ClientUnitPart(unit.PartName(2))
	if got, err := cuDecryptPart(data, "7nL1WTUb"); err != nil || len(got) != 3 || !strings.Contains(string(got[2]), `"770001"`) {
		t.Fatalf("F_UNIT_MST published: %v %s", err, got)
	}
	if unit.Added != 2 || tables["F_UNIT_CGS_MST"].Added != 2 || tables["F_UNIT_COMMENT_MST"].Added != 2 {
		t.Fatalf("tables: %+v", st.Tables)
	}
	// The dry-run verdict matches the startup one; the archive record of the added unit is
	// validated against its row.
	file := added()
	file["archive"] = []map[string]any{cuRecord(770001, 5, 6, "100", "")}
	if v := ValidateClientUnits(cuJSON(t, file), f.src()); v.Error != "" || v.Added != 1 || v.Archive != 1 {
		t.Fatalf("verdict: %+v", v)
	}
	// Validated as complete: without animations, without texts, or Omni without SP enhancements,
	// rejected.
	for _, c := range []struct {
		name string
		edit func(rows map[string]cuRows)
		want string
	}{
		{"no animations", func(r map[string]cuRows) { delete(r, "unit_cgs_mst.json") }, "Unit 770001 has no unit_cgs_mst row"},
		{"without texts", func(r map[string]cuRows) { delete(r, "unit_comment_mst.json") }, "Unit 770001 has no unit_comment_mst row"},
		{"Omni without SP", func(r map[string]cuRows) { r["unit_mst.json"][0]["7ofj5xa1"] = "8" }, "Unit 770001 is an Omni unit (rarity 8) with no SP enhancement"},
		{"BB missing", func(r map[string]cuRows) { r["unit_mst.json"][0]["nj9Lw7mV"] = "4242" }, "Unit 770001: its Brave Burst 4242 is not in skill_mst.json"},
		{"missing columns", func(r map[string]cuRows) { delete(r["unit_mst.json"][0], "utP1c0CD") }, "does not carry the columns of unit_mst.json; missing: utP1c0CD"},
	} {
		file := added()
		c.edit(file["rows"].(map[string]cuRows))
		if v := ValidateClientUnits(cuJSON(t, file), f.src()); !strings.Contains(v.Error, c.want) {
			t.Errorf("%s: %q, want %q", c.name, v.Error, c.want)
		}
	}
}

// ---- items the client does not know (items, 2026-11-14, batch 106) ----

// cuItemRow is an item_mst row with its 27 columns (the game's), a sphere by default, with
// some columns changed.
func cuItemRow(id string, changes map[string]string) map[string]string {
	row := map[string]string{"kixHbe54": id, "c7Z6xDB2": "Jack's Soul", "kP3zJ9Ra": "Jack's Soul", "h0K7wjeH": "3", "LH7JB1xI": "0",
		"Mt3Y0bo5": "sphere_thum_70_1.png", "92udyUrJ": "2", "97yTNbfr": "1", "7ofj5xa1": "3", "XuJL4pc5": "1", "EIN6D3xJ": "0",
		"eKtE6k0n": "10000", "y4jAZ9nI": "0", "0UwMg18F": "0", "moWQ30GH": "0", "6E2fGPWT": "0", "hjAy9St3": "1@31@34",
		"2Smu5Mtq": "15,15,15,0,15@50,0,0,0,0,0@0.5", "m9gd5h1u": "1", "t1i2vIbT": "1", "S4ezp6uK": "1", "qp37xTDh": "Boost",
		"ZC0msu2L": "Boost to all parameters", "ZKQ1X69a": "0", "PEhNd0B4": "0", "jkldTrhL": "0", "rNmJkH6K": "0"}
	for k, v := range changes {
		row[k] = v
	}
	return row
}

// cuMaterial holds the columns of a material (neither a sphere nor a skill).
var cuMaterial = map[string]string{"h0K7wjeH": "2", "92udyUrJ": "0", "hjAy9St3": "0", "2Smu5Mtq": "", "Mt3Y0bo5": "item_thum_1.png",
	"m9gd5h1u": "999", "c7Z6xDB2": "Gem", "kP3zJ9Ra": "Gem"}

// cuItemFixture is the X9 fixture, plus the server's item_mst (800, a material; 30000, a
// sphere; 700042, a material the client does not have, like the game's four) and the client's
// item table (800 and 30000, one part, version 2000). withClient false:
// version_info_mst.json has no F_ITEM_MST.
func cuItemFixture(t *testing.T, withClient bool) *cuFixture {
	t.Helper()
	f := newCUFixture(t)
	server := cuRows{cuItemRow("800", cuMaterial), cuItemRow("30000", nil), cuItemRow("700042", cuMaterial)}
	f.write(filepath.Join(f.mst, "item_mst.json"), map[string]cuRows{clientItemSpec.Wrapper: server})
	if !withClient {
		return f
	}
	f.write(filepath.Join(f.assets, "mst", mstPartFileName(2000, clientItemSpec.FileKey, 1, 1)),
		cuEncryptPart(cuRaw(server[:2]), clientItemSpec.aesKey))
	b, err := os.ReadFile(filepath.Join(f.mst, "version_info_mst.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vi map[string]cuRows
	if err := json.Unmarshal(b, &vi); err != nil {
		t.Fatal(err)
	}
	vi["w"] = append(vi["w"], map[string]string{"moWQ30GH": "F_ITEM_MST", "e3QNsuZ8": "", "d2RFtP8T": "2000", "H6k1LIxC": "1", "5kbnkTp0": "2"})
	f.write(filepath.Join(f.mst, "version_info_mst.json"), vi)
	return f
}

// cuItemsFile is the valid X9 file, plus two items: 700003, a sphere the file adds to the
// server's item_mst, and 700042, already in the server's item_mst.
func cuItemsFile() map[string]any {
	m := cuValidFile()
	m["items"] = []string{"700003", "700042"}
	m["rows"].(map[string]cuRows)["item_mst.json"] = cuRows{cuItemRow("700003", nil)}
	return m
}

// cuTableByID returns the published tables, by id.
func cuTableByID(tables []ClientTableInfo) map[string]ClientTableInfo {
	out := map[string]ClientTableInfo{}
	for _, tb := range tables {
		out[tb.ID] = tb
	}
	return out
}

// TestClientUnitsItems (extension X9, 2026-11-14, batch 106): items the client does not know.
// A row of rows.item_mst.json adds the item to the server's item_mst (after its override
// server/mst/item_mst.json); F_ITEM_MST is published with the rows of the items in items, its
// version derived from the content; the unit tables keep their version. Without items,
// F_ITEM_MST is not published and item_mst does not change.
func TestClientUnitsItems(t *testing.T) {
	f := cuItemFixture(t, true)
	boot := func(file map[string]any) ClientUnitsStatus {
		t.Helper()
		resetForge(t, f.balance)
		ResetClientUnitsForTest()
		t.Cleanup(ResetClientUnitsForTest)
		SetClientAssetRoots([]string{f.assets})
		f.write(filepath.Join(f.balance, "server", "client_units.json"), file)
		LoadClientUnitsAtBoot(f.mst)
		return GetClientUnitsStatus()
	}

	// Without items: the previous path (ten tables, no item row, item_mst unchanged).
	st := boot(cuValidFile())
	if text, ok := clientUnitsMergedText(f.mst, "item_mst.json", "", false); ok || text != "" {
		t.Fatalf("no items, item_mst should not have moved: %v %q", ok, text)
	}
	if !st.Applied || len(st.Items) != 0 || st.ItemsAdded != 0 || len(st.Tables) != 10 || st.Rows != 6 {
		t.Fatalf("no items: %+v", st)
	}
	before := cuTableByID(st.Tables)
	if _, ok := before["F_ITEM_MST"]; ok {
		t.Fatal("without items, F_ITEM_MST must not be published")
	}

	// With items: 700003 added to the server's item_mst, both items published.
	st = boot(cuItemsFile())
	if !st.Applied || st.Error != "" || len(st.Items) != 2 || st.ItemsAdded != 1 || st.Rows != 7 || len(st.Tables) != 11 {
		t.Fatalf("with items: %+v", st)
	}
	text, ok := clientUnitsMergedText(f.mst, "item_mst.json", "", false)
	if !ok || strings.Count(text, `"kixHbe54"`) != 4 || !strings.Contains(text, `"kixHbe54":"700003"`) {
		t.Fatalf("item_mst merged: %v %s", ok, text)
	}
	tables := cuTableByID(st.Tables)
	for id, tb := range before {
		if tables[id].Version != tb.Version {
			t.Errorf("%s: version %d, %d without items", id, tables[id].Version, tb.Version)
		}
	}
	items := tables["F_ITEM_MST"]
	if items.Added != 2 || items.Base != 2000 || items.FileCount != 1 || items.RecordNum != 4 || items.Version < 1000000 ||
		items.FileKey != "83JWTCGy" || st.Tables[len(st.Tables)-1].ID != "F_ITEM_MST" {
		t.Fatalf("F_ITEM_MST: %+v", items)
	}
	// The published part: the client's two items, then 700042 (the server's row) and 700003
	// (the file's), readable with the table's key, with the columns of the client's table.
	data, path, ok := ClientUnitPart(items.PartName(1))
	got, err := cuDecryptPart(data, "houmK14R")
	if !ok || path != "" || err != nil || len(got) != 4 || !strings.Contains(string(got[2]), `"kixHbe54":"700042"`) ||
		!strings.Contains(string(got[2]), `"c7Z6xDB2":"Gem"`) || !strings.Contains(string(got[3]), `"kixHbe54":"700003"`) {
		t.Fatalf("published part: %v %q %v %s", ok, path, err, got)
	}
	var row map[string]string
	if err := json.Unmarshal(got[3], &row); err != nil || len(row) != 27 || row["hjAy9St3"] != "1@31@34" {
		t.Fatalf("published row of 700003: %v %v", err, row)
	}
	if _, _, ok := ClientUnitPart("Ver2000_83JWTCGy.dat"); ok {
		t.Error("the dump version must not answer here")
	}

	// The dry-run verdict matches the startup one; the version comes from the content: the
	// same on a second validation, another one if an item row changes (unit tables keep theirs).
	v := ValidateClientUnits(cuJSON(t, cuItemsFile()), f.src())
	if v.Error != "" || len(v.Items) != 2 || v.ItemsAdded != 1 || v.Rows != 7 || cuTableByID(v.Tables)["F_ITEM_MST"].Version != items.Version {
		t.Fatalf("verdict: %+v", v)
	}
	changed := cuItemsFile()
	changed["rows"].(map[string]cuRows)["item_mst.json"][0]["c7Z6xDB2"] = "Jack's Heart"
	other := cuTableByID(ValidateClientUnits(cuJSON(t, changed), f.src()).Tables)
	if other["F_ITEM_MST"].Version == items.Version || other["F_UNIT_MST"].Version != tables["F_UNIT_MST"].Version {
		t.Fatalf("changed item row: %+v", other)
	}

	// The override server/mst/item_mst.json comes first: the published row of 700042 is the one
	// it gives, and the cache hook returns the override plus the file's row.
	f.write(filepath.Join(f.balance, "server", "mst", "item_mst.json"), map[string]any{"format": 1, "table": "item_mst.json",
		"rows": cuRows{cuItemRow("700042", map[string]string{"h0K7wjeH": "2", "92udyUrJ": "0", "hjAy9St3": "0", "2Smu5Mtq": "",
			"Mt3Y0bo5": "item_thum_1.png", "m9gd5h1u": "999", "c7Z6xDB2": "Love Crystal", "kP3zJ9Ra": "Love Crystal"})}})
	st = boot(cuItemsFile())
	items = cuTableByID(st.Tables)["F_ITEM_MST"]
	data, _, _ = ClientUnitPart(items.PartName(1))
	if got, err = cuDecryptPart(data, "houmK14R"); err != nil || len(got) != 4 || !strings.Contains(string(got[2]), "Love Crystal") {
		t.Fatalf("published part with the override: %v %s", err, got)
	}
	merged, ok := CacheHooks().MergedMstText(f.mst, "item_mst.json")
	if !ok || !strings.Contains(string(merged), "Love Crystal") || !strings.Contains(string(merged), `"kixHbe54":"700003"`) ||
		strings.Count(string(merged), `"kixHbe54"`) != 4 {
		t.Fatalf("cache hook: %v %s", ok, merged)
	}
	if v := ValidateClientUnits(cuJSON(t, cuItemsFile()), f.src()); v.Error != "" || cuTableByID(v.Tables)["F_ITEM_MST"].Version != items.Version {
		t.Fatalf("verdict with the override: %+v", v)
	}
	// An override the cache does not read: it loads the image's table; with no item row in
	// the file, the published item is therefore the image's.
	f.write(filepath.Join(f.balance, "server", "mst", "item_mst.json"), map[string]any{"format": 1, "table": "item_mst.json",
		"rows": cuRows{cuItemRow("30000", map[string]string{"92udyUrJ": "x"})}})
	only := cuValidFile()
	only["items"] = []string{"700042"}
	st = boot(only)
	items = cuTableByID(st.Tables)["F_ITEM_MST"]
	data, _, _ = ClientUnitPart(items.PartName(1))
	if got, err = cuDecryptPart(data, "houmK14R"); !st.Applied || err != nil || len(got) != 3 || !strings.Contains(string(got[2]), `"c7Z6xDB2":"Gem"`) {
		t.Fatalf("unreadable override, item from the image: %+v %v %s", st, err, got)
	}
}

// TestClientUnitsItemsEvolutions (extension X9, 2026-11-14): a material item in items counts as
// known to the client; the evolution that names it becomes publishable.
func TestClientUnitsItemsEvolutions(t *testing.T) {
	f := cuItemFixture(t, true)
	// The server has the evolution 750257 -> 20011 with material 700042 (which the client lacks).
	spec, _ := clientTableSpecOf("unit_evo_mst.json")
	f.write(filepath.Join(f.mst, spec.File), map[string]cuRows{spec.Wrapper: append(cuServerTables()[spec.File], cuEvo("750257", "20011", "2", "700042"))})

	// Without items: left out (two evolutions left out by the fixture, plus this one).
	v := ValidateClientUnits(cuJSON(t, cuValidFile()), f.src())
	if v.Error != "" || v.EvoLeft != 3 || cuTableByID(v.Tables)["F_UNIT_EVO_MST"].Added != 1 {
		t.Fatalf("no items: %+v", v)
	}
	// 700042 in items: published.
	m := cuItemsFile()
	v = ValidateClientUnits(cuJSON(t, m), f.src())
	if v.Error != "" || v.EvoLeft != 2 || cuTableByID(v.Tables)["F_UNIT_EVO_MST"].Added != 2 {
		t.Fatalf("with items: %+v", v)
	}
	// An evolution of the file that names 700003, added by the same file: published; without
	// 700003 in items (nor its row), rejected as before.
	m["rows"].(map[string]cuRows)["unit_evo_mst.json"] = cuRows{cuEvo("750257", "10011", "2", "700003")}
	v = ValidateClientUnits(cuJSON(t, m), f.src())
	if v.Error != "" || cuTableByID(v.Tables)["F_UNIT_EVO_MST"].Added != 3 {
		t.Fatalf("evolution from the file: %+v", v)
	}
	resetForge(t, f.balance)
	ResetClientUnitsForTest()
	t.Cleanup(ResetClientUnitsForTest)
	SetClientAssetRoots([]string{f.assets})
	f.write(filepath.Join(f.balance, "server", "client_units.json"), m)
	LoadClientUnitsAtBoot(f.mst)
	evo := cuTableByID(ClientUnitTables())["F_UNIT_EVO_MST"]
	data, _, ok := ClientUnitPart(evo.PartName(evo.FileCount))
	got, err := cuDecryptPart(data, "R9IryC5v")
	joined := ""
	for _, r := range got {
		joined += string(r)
	}
	if !ok || err != nil || !strings.Contains(joined, `"85X6JHQA":"700003"`) || !strings.Contains(joined, `"85X6JHQA":"700042"`) {
		t.Fatalf("published evolutions: %v %v %s", ok, err, joined)
	}
	m = cuValidFile()
	m["rows"].(map[string]cuRows)["unit_evo_mst.json"] = cuRows{cuEvo("750257", "10011", "2", "700003")}
	if v := ValidateClientUnits(cuJSON(t, m), f.src()); !strings.Contains(v.Error, "names material item 700003") {
		t.Fatalf("no items: %+v", v)
	}
}

// TestClientUnitsItemsRefused (extension X9, 2026-11-14): each item rejection, validated as a
// dry run then at startup (nothing published, item_mst does not change).
func TestClientUnitsItemsRefused(t *testing.T) {
	type rowsT = map[string]cuRows
	file := func(edit func(m map[string]any, rows rowsT)) func(*cuFixture) []byte {
		return func(f *cuFixture) []byte {
			m := cuItemsFile()
			edit(m, m["rows"].(rowsT))
			return cuJSON(f.t, m)
		}
	}
	sphere := func(changes map[string]string) func(*cuFixture) []byte {
		return file(func(_ map[string]any, r rowsT) { r["item_mst.json"] = cuRows{cuItemRow("700003", changes)} })
	}
	cases := []struct {
		name       string
		withClient bool
		make       func(*cuFixture) []byte
		want       string
	}{
		{"empty items", true, file(func(m map[string]any, _ rowsT) { m["items"] = []string{} }), "items must be a non-empty list of item ids"},
		{"items as numbers", true, file(func(m map[string]any, _ rowsT) { m["items"] = []int{700003} }), "items must be a non-empty list of item ids"},
		{"id", true, file(func(m map[string]any, _ rowsT) { m["items"] = []string{"0700003"} }), `"0700003" is not an item id`},
		{"duplicate item", true, file(func(m map[string]any, _ rowsT) { m["items"] = []string{"700003", "700003"} }), "Item 700003 is listed twice"},
		{"too many items", true, file(func(m map[string]any, _ rowsT) {
			var ids []string
			for i := 1; i <= 257; i++ {
				ids = append(ids, itoaTest(i))
			}
			m["items"] = ids
		}), "items lists 257 items; at most 256 are taken"},
		{"item already known to the client", true, file(func(m map[string]any, _ rowsT) { m["items"] = []string{"700003", "800"} }),
			"The client already knows item 800; listing it publishes nothing"},
		{"item missing from the server, without a row", true, file(func(m map[string]any, _ rowsT) { m["items"] = []string{"700003", "700099"} }),
			"Item 700099 is not in the server's item_mst and no row of rows.item_mst.json adds it"},
		{"row of an item outside items", true, file(func(_ map[string]any, r rowsT) {
			r["item_mst.json"] = append(r["item_mst.json"], cuItemRow("700004", nil))
		}), "Row #2 of rows.item_mst.json: item 700004 is not in items; a row may add only an item this file lists"},
		{"row without items", true, file(func(m map[string]any, _ rowsT) { delete(m, "items") }),
			"item 700003 is not in items"},
		{"row of an item already in the server", true, file(func(_ map[string]any, r rowsT) {
			r["item_mst.json"] = append(r["item_mst.json"], cuItemRow("700042", cuMaterial))
		}), "Row #2 of rows.item_mst.json: item 700042 is already in the server's item_mst; a row may add only an item the server does not have"},
		{"duplicate row", true, file(func(_ map[string]any, r rowsT) {
			r["item_mst.json"] = append(r["item_mst.json"], cuItemRow("700003", nil))
		}), "Row 700003 of rows.item_mst.json is listed twice"},
		{"missing columns", true, file(func(_ map[string]any, r rowsT) { delete(r["item_mst.json"][0], "rNmJkH6K") }),
			"Row #1 of rows.item_mst.json does not carry the columns of item_mst.json; missing: rNmJkH6K"},
		{"extra columns", true, file(func(_ map[string]any, r rowsT) { r["item_mst.json"][0]["zz"] = "1" }), "unknown: zz"},
		{"empty key", true, file(func(_ map[string]any, r rowsT) { r["item_mst.json"][0]["kixHbe54"] = "" }), "has an empty kixHbe54"},
		{"non-text value", true, func(f *cuFixture) []byte {
			var doc map[string]any
			_ = json.Unmarshal(cuJSON(f.t, cuItemsFile()), &doc)
			doc["rows"].(map[string]any)["item_mst.json"].([]any)[0].(map[string]any)["eKtE6k0n"] = 10000
			return cuJSON(f.t, doc)
		}, "Row #1 of rows.item_mst.json must be an object of text values"},
		{"value unreadable by the server", true, sphere(map[string]string{"92udyUrJ": "two"}),
			"Row #1 of rows.item_mst.json (item 700003) does not read as a row of item_mst"},
		// Spheres: the shape of the game's ones.
		{"sphere: groups", true, sphere(map[string]string{"hjAy9St3": "1@31", "2Smu5Mtq": "15,15,15,0,15"}),
			"Item 700003 is a sphere whose hjAy9St3 (its skill types) has 2 group(s) separated by @ and 2Smu5Mtq (their parameters) 1"},
		{"sphere: skill type", true, sphere(map[string]string{"hjAy9St3": "1@0@34"}),
			`Item 700003 is a sphere whose skill type "0" in hjAy9St3 is not a positive whole number`},
		{"sphere: parameters", true, sphere(map[string]string{"2Smu5Mtq": "15,,15,0,15@50,0,0,0,0,0@0.5"}),
			`Item 700003 is a sphere whose parameters "15,,15,0,15" in 2Smu5Mtq are not numbers separated by commas`},
		{"sphere: parameter as text", true, sphere(map[string]string{"2Smu5Mtq": "15,15,15,0,15@x@0.5"}),
			`whose parameters "x" in 2Smu5Mtq are not numbers`},
		{"sphere without a thumbnail", true, sphere(map[string]string{"Mt3Y0bo5": ""}), "Item 700003 is a sphere whose thumbnail (Mt3Y0bo5) is empty"},
		{"client item table missing", false, func(f *cuFixture) []byte { return cuJSON(f.t, cuItemsFile()) },
			"version_info_mst.json has no F_ITEM_MST row"},
		{"server item_mst missing", true, func(f *cuFixture) []byte {
			_ = os.Remove(filepath.Join(f.mst, "item_mst.json"))
			return cuJSON(f.t, cuItemsFile())
		}, "The game's own item_mst.json could not be read"},
		{"table published by hand", true, func(f *cuFixture) []byte {
			f.write(filepath.Join(f.balance, "content", "F_ITEM_MST", "manifest.json"), []byte(`{}`))
			return cuJSON(f.t, cuItemsFile())
		}, "content/F_ITEM_MST/manifest.json already publishes F_ITEM_MST by hand"},
		// An item_mst override that merges but that the cache does not read: it would load the
		// image's table, without the file's rows.
		{"unreadable item_mst override", true, func(f *cuFixture) []byte {
			f.write(filepath.Join(f.balance, "server", "mst", "item_mst.json"), map[string]any{"format": 1, "table": "item_mst.json",
				"rows": cuRows{cuItemRow("30000", map[string]string{"92udyUrJ": "x"})}})
			return cuJSON(f.t, cuItemsFile())
		}, "server/mst/item_mst.json merges, but the merged table does not read"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := cuItemFixture(t, c.withClient)
			data := c.make(f)
			got := ValidateClientUnits(data, f.src())
			if !strings.Contains(got.Error, c.want) || got.Tables != nil || got.Items != nil {
				t.Fatalf("verdict: %q, want %q", got.Error, c.want)
			}
			t.Logf("rejection: %s", got.Error)
			resetForge(t, f.balance)
			ResetClientUnitsForTest()
			t.Cleanup(ResetClientUnitsForTest)
			SetClientAssetRoots([]string{f.assets})
			f.write(filepath.Join(f.balance, "server", "client_units.json"), data)
			if text, ok := clientUnitsMergedText(f.mst, "item_mst.json", "", false); ok || text != "" {
				t.Fatalf("item_mst moved: %v", ok)
			}
			if st := GetClientUnitsStatus(); !st.Present || st.Applied || !strings.Contains(st.Error, c.want) || ClientUnitTables() != nil ||
				st.Items != nil {
				t.Fatalf("status: %+v", st)
			}
		})
	}
}

// TestSphereShapeGameRows (2026-11-14): the sphere shape check accepts all spheres of the game's
// tables, the server's (data/game/mst-json/item_mst.json) and the client's (F_ITEM_MST from
// the dump). Skipped without the data (data/, outside git).
func TestSphereShapeGameRows(t *testing.T) {
	root := cachetest.Root()
	b, err := os.ReadFile(filepath.Join(root, "data/game/mst-json/item_mst.json"))
	if err != nil {
		t.Skip(err)
	}
	var doc map[string][]json.RawMessage
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	tables := map[string][]json.RawMessage{"server": doc[clientItemSpec.Wrapper]}
	if blob, err := os.ReadFile(filepath.Join(root, "data/game/assets/mst/Ver1027_83JWTCGy.dat")); err == nil {
		rows, err := cuDecryptPart(blob, clientItemSpec.aesKey)
		if err != nil {
			t.Fatal(err)
		}
		tables["client"] = rows
	}
	for name, rows := range tables {
		spheres := 0
		for _, raw := range rows {
			var r map[string]string
			if err := json.Unmarshal(raw, &r); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if r["h0K7wjeH"] == "3" || r["h0K7wjeH"] == "6" {
				spheres++
			}
			if why := sphereShapeProblem(raw); why != "" {
				t.Errorf("%s: item %s would be rejected: %s", name, r["kixHbe54"], why)
			}
		}
		t.Logf("%s: %d item(s), %d sphere(s), all accepted", name, len(rows), spheres)
		if spheres < 1000 {
			t.Errorf("%s: only %d sphere(s)", name, spheres)
		}
	}
}

// TestClientLacksItem (fix E41): 700042 is in the server's item_mst but not in the client's
// item table: unknown; 800 and 30000 known. The file that publishes it (items) makes it
// known. Without mst_root or with an unreadable client table: nothing is rejected.
// ClientItemIDs reads the table as the game ships it.
func TestClientLacksItem(t *testing.T) {
	f := cuItemFixture(t, true)
	resetForge(t, f.balance)
	ResetClientUnitsForTest()
	t.Cleanup(func() {
		ResetClientUnitsForTest()
		SetClientAssetRoots(nil)
		noteClientMstRoot("")
	})
	noteClientMstRoot("")
	SetClientAssetRoots([]string{f.assets})
	if ClientLacksItem(700042) {
		t.Fatal("without mst_root, nothing must be rejected")
	}
	ids, err := ClientItemIDs(ClientUnitsSource{MstRoot: f.mst, AssetRoots: []string{f.assets}})
	if err != nil || len(ids) != 2 || !ids["800"] || !ids["30000"] {
		t.Fatalf("ClientItemIDs: %v %v", ids, err)
	}
	clientUnitsMergedText(f.mst, "gacha_mst.json", "", false)
	if !ClientLacksItem(700042) || ClientLacksItem(800) || ClientLacksItem(30000) {
		t.Fatal("without a file: 700042 unknown to the client, 800 and 30000 known")
	}
	// The file that publishes 700042 (and adds 700003): known.
	ResetClientUnitsForTest()
	f.write(filepath.Join(f.balance, "server", "client_units.json"), cuItemsFile())
	clientUnitsMergedText(f.mst, "fe_skill_mst.json", "", false)
	if st := GetClientUnitsStatus(); !st.Applied {
		t.Fatalf("file rejected: %+v", st)
	}
	if ClientLacksItem(700042) || ClientLacksItem(700003) || !ClientItemPublished("700003") {
		t.Fatal("with the file: 700042 and 700003 are published to the client")
	}
	// Unreadable client table: nothing is rejected.
	ResetClientUnitsForTest()
	_ = os.Remove(filepath.Join(f.balance, "server", "client_units.json"))
	_ = os.Remove(filepath.Join(f.assets, "mst", mstPartFileName(2000, clientItemSpec.FileKey, 1, 1)))
	noteClientMstRoot("")
	noteClientMstRoot(f.mst)
	if ClientLacksItem(700042) {
		t.Fatal("unreadable client table: nothing must be rejected")
	}
	if _, err := ClientItemIDs(ClientUnitsSource{MstRoot: f.mst, AssetRoots: []string{f.assets}}); err == nil {
		t.Fatal("ClientItemIDs without the part: an error is expected")
	}
	// The test helper for other packages.
	restore := SetClientItemsForTest("800")
	if !ClientLacksItem(30000) || ClientLacksItem(800) {
		t.Fatal("SetClientItemsForTest: only 800 known")
	}
	restore()
	if ClientLacksItem(30000) {
		t.Fatal("SetClientItemsForTest: previous state not restored")
	}
}
