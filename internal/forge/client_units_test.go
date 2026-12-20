package forge

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cuFixture holds small server tables (mst), the client tables (assets/mst, encrypted like
// the dump) without unit 750257, and an overlay (balance).
type cuFixture struct {
	t                    *testing.T
	mst, assets, balance string
	archive              string // the image's archive: unit.json, with only unit 10011
}

// cuStats returns the unit_mst columns that an archive record copies (extension X10).
func cuStats(row map[string]string, element string) map[string]string {
	row["iNy0ZU5M"], row["UZ1Bj7w2"], row["i9Tn7kYr"], row["q78KoWsg"], row["92ij6UGB"] = element, "5000", "2000", "1800", "1700"
	return row
}

// cuRecord returns an archive record, like those of unit.json.
func cuRecord(id, rarity, element int, bb, sbb string) map[string]any {
	return map[string]any{"id": id, "name": "x", "rarity": rarity, "element": element, "bb_id": bb, "sbb_id": sbb,
		"effect_frame": "1:1:1", "damage_frame": "1:100:2:2", "drop_check_count": 1, "move_speed": 3, "attack_move_type": 1,
		"back_move_type": 1, "after_image": 1, "skill_move_type": 1, "cursor_disp_pos": "0,0",
		"stats": []map[string]int{{"hp": 5000, "atk": 2000, "def": 1800, "rec": 1700}}}
}

// cuArchiveFile returns the valid file with two records: 750257, which the file publishes,
// and 20011, which the client already knows.
func cuArchiveFile() map[string]any {
	m := cuValidFile()
	m["archive"] = []map[string]any{cuRecord(750257, 8, 6, "750257", "1750257"), cuRecord(20011, 5, 2, "100", "")}
	return m
}

type cuRows = []map[string]string

// cuFrames returns two frames of the artwork, like those of an EU unit (batch 109).
func cuFrames(row map[string]string) map[string]string {
	row["6z54rgb3"], row["KC3Jk8Br"] = "-5,-165,1377,1377", "-145,90,657.5,525,0"
	return row
}

func cuServerTables() map[string]cuRows {
	return map[string]cuRows{
		"unit_mst.json": {
			cuFrames(cuStats(map[string]string{"pn16CNah": "10011", "utP1c0CD": "Vargas", "7ofj5xa1": "5", "nj9Lw7mV": "100", "iEFZ6H19": "0", "cb0P4mp1": "0", "oS3kTZ2W": "10", "cP83zNsv": "0"}, "1")),
			cuFrames(cuStats(map[string]string{"pn16CNah": "20011", "utP1c0CD": "Selena", "7ofj5xa1": "5", "nj9Lw7mV": "100", "iEFZ6H19": "0", "cb0P4mp1": "0", "oS3kTZ2W": "10", "cP83zNsv": "5"}, "2")),
			cuFrames(cuStats(map[string]string{"pn16CNah": "750257", "utP1c0CD": "Htilit", "7ofj5xa1": "8", "nj9Lw7mV": "750257", "iEFZ6H19": "1750257", "cb0P4mp1": "0", "oS3kTZ2W": "750257", "cP83zNsv": "0"}, "6")),
		},
		"unit_cgs_mst.json": {{"pn16CNah": "10011", "Kn51uR4Y": "a"}, {"pn16CNah": "20011", "Kn51uR4Y": "b"}, {"pn16CNah": "750257", "Kn51uR4Y": "c"}},
		"skill_mst.json": {{"nj9Lw7mV": "100", "0nxpBDz2": "Flare", "qp37xTDh": "x"},
			{"nj9Lw7mV": "750257", "0nxpBDz2": "Grail", "qp37xTDh": "MST_SKILLS_750257_DESCRIPTION"},
			{"nj9Lw7mV": "1750257", "0nxpBDz2": "Kiss", "qp37xTDh": "MST_SKILLS_1750257_DESCRIPTION"}},
		"skill_level_mst.json":         {{"nj9Lw7mV": "100", "lv": "1"}, {"nj9Lw7mV": "750257", "lv": "1"}, {"nj9Lw7mV": "1750257", "lv": "1"}},
		"leader_skill_mst.json":        {{"oS3kTZ2W": "10", "dJPf9a5v": "Fire", "qp37xTDh": "x"}, {"oS3kTZ2W": "750257", "dJPf9a5v": "Wish", "qp37xTDh": "MST_LEADERSKILLS_750257_DESCRIPTION"}},
		"extra_passive_skill_mst.json": {{"cP83zNsv": "5", "0nxpBDz2": "Extra"}},
		"fe_skill_mst.json":            {{"ri6D9yBi": "500", "yRlCNyvk": "x", "G5wFDad6": "10"}},
		"unit_fe_skill_mst.json":       {{"pn16CNah": "10017", "VgU78CYj": "1", "ri6D9yBi": "500", "FHThxDv4": ""}},
		"unit_fe_category_mst.json":    {{"pn16CNah": "10017", "VgU78CYj": "1", "XLSB42ED": "x"}},
		"unit_comment_mst.json": {{"pn16CNah": "10011", "qp37xTDh": "a"}, {"pn16CNah": "20011", "qp37xTDh": "b"},
			{"pn16CNah": "750257", "qp37xTDh": "c"}},
		// 10011 -> 20011: the client has it; 20011 -> 750257: published with 750257; 750257 ->
		// 760000 (unknown target) and 750257 -> 10011 (unknown material 999): left out.
		"unit_evo_mst.json": {cuEvo("10011", "20011", "1", "10011"), cuEvo("20011", "750257", "1", "10011"),
			cuEvo("750257", "760000", "1", "10011"), cuEvo("750257", "10011", "1", "999")},
	}
}

// cuEvo returns a unit_evo_mst row, with a material in the first slot (kind, id).
func cuEvo(base, target, kind, mat string) map[string]string {
	r := map[string]string{"pn16CNah": base, "74VFwuTd": target, "Rs7bCE3t": "1000"}
	for i := range evoKinds {
		r[evoKinds[i]], r[evoMats[i]] = "1", "0"
	}
	r[evoKinds[0]], r[evoMats[0]] = kind, mat
	return r
}

func cuValidFile() map[string]any {
	return map[string]any{"format": 1, "units": []string{"750257"}, "rows": map[string]cuRows{
		"unit_fe_category_mst.json": {{"pn16CNah": "750257", "VgU78CYj": "1", "XLSB42ED": "x"}},
		"unit_fe_skill_mst.json": {{"pn16CNah": "750257", "VgU78CYj": "1", "ri6D9yBi": "70261", "FHThxDv4": ""},
			{"pn16CNah": "750257", "VgU78CYj": "1", "ri6D9yBi": "70262", "FHThxDv4": "1@70261"}},
		"fe_skill_mst.json": {{"ri6D9yBi": "70261", "yRlCNyvk": "Boost", "G5wFDad6": "20"},
			{"ri6D9yBi": "70262", "yRlCNyvk": "HP", "G5wFDad6": "10"}},
		"leader_skill_mst.json": {{"oS3kTZ2W": "750257", "dJPf9a5v": "Wish", "qp37xTDh": "Boosts HP"}},
	}}
}

func (f *cuFixture) write(path string, v any) {
	f.t.Helper()
	b, ok := v.([]byte)
	if !ok {
		var err error
		if b, err = json.MarshalIndent(v, "", " "); err != nil {
			f.t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *cuFixture) src() ClientUnitsSource {
	return ClientUnitsSource{MstRoot: f.mst, AssetRoots: []string{filepath.Join(f.t.TempDir(), "empty"), f.assets}, BalanceRoot: f.balance,
		ArchiveRoot: f.archive}
}

func cuRaw(rows cuRows) []json.RawMessage {
	out := make([]json.RawMessage, 0, len(rows))
	for _, r := range rows {
		b, _ := json.Marshal(r)
		out = append(out, b)
	}
	return out
}

func newCUFixture(t *testing.T) *cuFixture {
	t.Helper()
	dir := t.TempDir()
	f := &cuFixture{t: t, mst: filepath.Join(dir, "mst"), assets: filepath.Join(dir, "assets"), balance: filepath.Join(dir, "balance"),
		archive: filepath.Join(dir, "archive")}
	f.write(filepath.Join(f.archive, "unit.json"), []map[string]any{cuRecord(10011, 5, 1, "100", "")})
	tables := cuServerTables()
	var versions cuRows
	for n, spec := range clientTableSpecs {
		f.write(filepath.Join(f.mst, spec.File), map[string]cuRows{spec.Wrapper: tables[spec.File]})
		// The client: the same rows, without those of 750257. The unit table is in two parts.
		var client cuRows
		for _, r := range tables[spec.File] {
			mine := false
			for _, k := range spec.Key {
				mine = mine || strings.Contains(r[k], "750257")
			}
			if !mine {
				client = append(client, r)
			}
		}
		version, parts := int32(1000+n), []cuRows{client}
		if spec.ID == "F_UNIT_MST" {
			parts = []cuRows{client[:1], client[1:]}
		}
		for i, part := range parts {
			name := mstPartFileName(version, spec.FileKey, int32(i+1), int32(len(parts)))
			f.write(filepath.Join(f.assets, "mst", name), cuEncryptPart(cuRaw(part), spec.aesKey))
		}
		versions = append(versions, map[string]string{"moWQ30GH": spec.ID, "e3QNsuZ8": "", "d2RFtP8T": itoaTest(int(version)),
			"H6k1LIxC": itoaTest(len(parts)), "5kbnkTp0": itoaTest(len(client))})
	}
	f.write(filepath.Join(f.mst, "version_info_mst.json"), map[string]cuRows{"w": versions})
	return f
}

func itoaTest(n int) string { b, _ := json.Marshal(n); return string(b) }

func cuJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestClientUnitsTaken (extension X9): the file taken at startup: its rows go into the server
// tables, the client tables are published with the unit's rows.
func TestClientUnitsTaken(t *testing.T) {
	f := newCUFixture(t)
	resetForge(t, f.balance)
	ResetClientUnitsForTest()
	t.Cleanup(ResetClientUnitsForTest)
	SetClientAssetRoots([]string{f.assets})
	f.write(filepath.Join(f.balance, "server", "client_units.json"), cuValidFile())

	// The first load of a table reads the file; fe_skill_mst receives its two rows.
	text, ok := clientUnitsMergedText(f.mst, "fe_skill_mst.json", "", false)
	if !ok || !strings.Contains(text, `"70261"`) || !strings.Contains(text, `"500"`) {
		t.Fatalf("fe_skill_mst merged: %v %s", ok, text)
	}
	// A server row replaced (the leader text), not added.
	text, ok = clientUnitsMergedText(f.mst, "leader_skill_mst.json", "", false)
	if !ok || !strings.Contains(text, "Boosts HP") || strings.Contains(text, "MST_LEADERSKILLS") || strings.Count(text, "oS3kTZ2W") != 2 {
		t.Fatalf("leader_skill_mst merged: %v %s", ok, text)
	}
	// A table the file does not touch: the previous text and boolean.
	if text, ok = clientUnitsMergedText(f.mst, "unit_mst.json", "", false); ok || text != "" {
		t.Fatalf("unit_mst should not have moved: %v %q", ok, text)
	}
	if text, ok = clientUnitsMergedText(f.mst, "gacha_mst.json", "before", true); !ok || text != "before" {
		t.Fatalf("another table should not have moved: %v %q", ok, text)
	}

	st := GetClientUnitsStatus()
	if !st.Present || !st.Applied || st.Rows != 6 || len(st.Units) != 1 || st.Sha256 == "" || st.EvoLeft != 2 {
		t.Fatalf("status: %+v", st)
	}
	want := map[string]int{"F_UNIT_MST": 1, "F_UNIT_CGS_MST": 1, "F_SKILL_MST": 2, "F_SKILL_LEVEL_MST": 2, "F_LEADER_SKILL_MST": 1,
		"F_FE_SKILL_MST": 2, "F_UNIT_FE_SKILL_MST": 2, "F_UNIT_FE_CATEGORY_MST": 1, "F_UNIT_COMMENT_MST": 1, "F_UNIT_EVO_MST": 1}
	tables := ClientUnitTables()
	if len(tables) != len(want) {
		t.Fatalf("published tables: %+v", tables)
	}
	for _, tb := range tables {
		if want[tb.ID] != tb.Added || tb.Version < 1000000 || tb.Version == tb.Base {
			t.Errorf("%s: %+v", tb.ID, tb)
		}
	}
	// The unit table: two parts; the first is the dump's, the second carries the extra row,
	// and decrypts with the table's key.
	unit := tables[0]
	if unit.ID != "F_UNIT_MST" || unit.FileCount != 2 || unit.RecordNum != 3 {
		t.Fatalf("F_UNIT_MST: %+v", unit)
	}
	data, file, ok := ClientUnitPart(mstPartFileName(unit.Version, "2r9cNSdt", 1, 2))
	if !ok || data != nil || file != filepath.Join(f.assets, "mst", "Ver1000_2r9cNSdt_1.dat") {
		t.Fatalf("part 1: %v %q", ok, file)
	}
	data, file, ok = ClientUnitPart(mstPartFileName(unit.Version, "2r9cNSdt", 2, 2))
	if !ok || file != "" {
		t.Fatalf("part 2: %v %q", ok, file)
	}
	rows, err := cuDecryptPart(data, "7nL1WTUb")
	if err != nil || len(rows) != 2 || !strings.Contains(string(rows[0]), "20011") || !strings.Contains(string(rows[1]), "750257") {
		t.Fatalf("part 2 decrypted: %v %s", err, rows)
	}
	if _, _, ok := ClientUnitPart("Ver1000_2r9cNSdt_1.dat"); ok {
		t.Error("the dump version must not answer here")
	}
	if !ClientUnitPublished("750257") || ClientUnitPublished("10011") {
		t.Error("ClientUnitPublished")
	}

	// The version comes from the content: the same on a second validation; a changed row,
	// another version for its table only.
	again := ValidateClientUnits(cuJSON(t, cuValidFile()), f.src())
	if again.Error != "" || again.Tables[0].Version != unit.Version {
		t.Fatalf("second validation: %+v", again)
	}
	changed := cuValidFile()
	changed["rows"].(map[string]cuRows)["fe_skill_mst.json"][0]["G5wFDad6"] = "25"
	other := ValidateClientUnits(cuJSON(t, changed), f.src())
	if other.Error != "" || other.Tables[0].Version != unit.Version || other.Tables[5].ID != "F_FE_SKILL_MST" ||
		other.Tables[5].Version == tables[5].Version {
		t.Fatalf("changed row: %+v", other)
	}
}

// TestClientUnitsAbsent (extension X9): without a root or without a file, the previous path.
func TestClientUnitsAbsent(t *testing.T) {
	f := newCUFixture(t)
	for _, root := range []string{"", f.balance} {
		resetForge(t, root)
		ResetClientUnitsForTest()
		SetClientAssetRoots([]string{f.assets})
		if text, ok := clientUnitsMergedText(f.mst, "fe_skill_mst.json", "", false); ok || text != "" {
			t.Fatalf("root %q: %v %q", root, ok, text)
		}
		if text, ok := clientUnitsMergedText(f.mst, "fe_skill_mst.json", "override", true); !ok || text != "override" {
			t.Fatalf("root %q: %v %q", root, ok, text)
		}
		LoadClientUnitsAtBoot(f.mst)
		if st := GetClientUnitsStatus(); st.Present || st.Applied || ClientUnitTables() != nil {
			t.Fatalf("root %q: %+v", root, st)
		}
		if _, _, ok := ClientUnitPart("Ver1000_2r9cNSdt_1.dat"); ok {
			t.Fatal("no part must answer")
		}
	}
	ResetClientUnitsForTest()
}

// TestClientUnitsRefused (extension X9): each rejection of the reader; a file rejected at
// startup publishes nothing and touches no table.
func TestClientUnitsRefused(t *testing.T) {
	type rowsT = map[string]cuRows
	file := func(edit func(m map[string]any, rows rowsT)) func(*cuFixture) []byte {
		return func(f *cuFixture) []byte {
			m := cuValidFile()
			edit(m, m["rows"].(rowsT))
			return cuJSON(f.t, m)
		}
	}
	server := func(table string, edit func(rows cuRows) cuRows) func(*cuFixture) []byte {
		return func(f *cuFixture) []byte {
			spec, _ := clientTableSpecOf(table)
			f.write(filepath.Join(f.mst, table), map[string]cuRows{spec.Wrapper: edit(cuServerTables()[table])})
			return cuJSON(f.t, cuValidFile())
		}
	}
	drop := func(id string) func(rows cuRows) cuRows {
		return func(rows cuRows) cuRows {
			var out cuRows
			for _, r := range rows {
				keep := true
				for _, v := range r {
					if v == id {
						keep = false
					}
				}
				if keep {
					out = append(out, r)
				}
			}
			return out
		}
	}
	record := func(edit func(m map[string]any, a []map[string]any)) func(*cuFixture) []byte {
		return func(f *cuFixture) []byte {
			m := cuArchiveFile()
			edit(m, m["archive"].([]map[string]any))
			return cuJSON(f.t, m)
		}
	}
	cases := []struct {
		name string
		make func(*cuFixture) []byte
		want string
	}{
		{"too big", func(*cuFixture) []byte {
			return []byte(`{"format":1,"units":["1"],"x":"` + strings.Repeat("a", kMaxClientUnitsBytes) + `"}`)
		}, "at most 16 MiB"},
		{"not JSON", func(*cuFixture) []byte { return []byte(`[1]`) }, "not a JSON object"},
		{"text after", func(*cuFixture) []byte { return []byte(`{"format":1,"units":["1"]} {}`) }, "text after"},
		{"unknown key", file(func(m map[string]any, _ rowsT) { m["tables"] = 1 }), `Unknown top-level key "tables"`},
		{"format", file(func(m map[string]any, _ rowsT) { m["format"] = 2 }), "format must be 1"},
		{"empty units", file(func(m map[string]any, _ rowsT) { m["units"] = []string{} }), "units must be a non-empty list"},
		{"units as numbers", file(func(m map[string]any, _ rowsT) { m["units"] = []int{750257} }), "units must be a non-empty list"},
		{"id", file(func(m map[string]any, _ rowsT) { m["units"] = []string{"0750257"} }), "is not a unit id"},
		{"duplicate unit", file(func(m map[string]any, _ rowsT) { m["units"] = []string{"750257", "750257"} }), "Unit 750257 is listed twice"},
		{"too many units", file(func(m map[string]any, _ rowsT) {
			var ids []string
			for i := 1; i <= kMaxClientUnits+1; i++ {
				ids = append(ids, itoaTest(i))
			}
			m["units"] = ids
		}), "at most 2048"},
		{"rows not an object", file(func(m map[string]any, _ rowsT) { m["rows"] = []int{1} }), "rows must be an object"},
		{"incomplete unit row", file(func(_ map[string]any, r rowsT) { r["unit_mst.json"] = cuRows{{"pn16CNah": "750257"}} }),
			"rows.unit_mst.json does not carry the columns of unit_mst.json"},
		// A unit row fixes the server's row (2026-11-13): never an addition, only the extra
		// skill changes, and it must change something.
		{"unit row that adds", file(func(_ map[string]any, r rowsT) {
			r["unit_mst.json"] = cuRows{cuUnitRow(map[string]string{"pn16CNah": "770000"})}
		}), "unit 770000 is not in the server's unit_mst and not in units; a row may add only a unit this file lists"},
		{"unit row, other column", file(func(_ map[string]any, r rowsT) {
			r["unit_mst.json"] = cuRows{cuUnitRow(map[string]string{"cP83zNsv": "5", "utP1c0CD": "Autre"})}
		}), "changes column utP1c0CD; only cP83zNsv (its extra skill), the image frames (1W9CxaFK, 6z54rgb3, 7hLR6pDN, KC3Jk8Br, MYK1fq6c) and the empty alternate frames (9y1vaEJk, QHhOLCuk, S0BjxW1F, jyj6bl9P, psOjpTAv) can be corrected"},
		// The artwork frames (2026-11-14, batch 109): fixable, in the game's format.
		{"frame: too many values", file(func(_ map[string]any, r rowsT) {
			r["unit_mst.json"] = cuRows{cuUnitRow(map[string]string{"6z54rgb3": "1,2,3,4,5"})}
		}), `(unit 750257): column 6z54rgb3 must be 4 whole numbers separated by commas (x,y,width,height), with a positive width and height, not "1,2,3,4,5"`},
		{"frame: decimal outside the summon", file(func(_ map[string]any, r rowsT) {
			r["unit_mst.json"] = cuRows{cuUnitRow(map[string]string{"6z54rgb3": "1,2,300.5,400"})}
		}), "column 6z54rgb3 must be 4 whole numbers"},
		{"frame: zero width", file(func(_ map[string]any, r rowsT) {
			r["unit_mst.json"] = cuRows{cuUnitRow(map[string]string{"KC3Jk8Br": "10,20,0,300,0"})}
		}), `column KC3Jk8Br must be 5 numbers separated by commas (x,y,width,height,flag), with a positive width and height, not "10,20,0,300,0"`},
		{"frame: not a number", file(func(_ map[string]any, r rowsT) {
			r["unit_mst.json"] = cuRows{cuUnitRow(map[string]string{"KC3Jk8Br": "10,20,NaN,300,0"})}
		}), "column KC3Jk8Br must be 5 numbers"},
		{"unchanged unit row", file(func(_ map[string]any, r rowsT) { r["unit_mst.json"] = cuRows{cuUnitRow(nil)} }),
			"(unit 750257) changes nothing in the server's row"},
		{"unit row of another unit", file(func(_ map[string]any, r rowsT) {
			row := cuServerTables()["unit_mst.json"][1]
			row["cP83zNsv"] = "0"
			r["unit_mst.json"] = cuRows{row}
		}), "Row 20011 of rows.unit_mst.json belongs to no unit of this file"},
		{"unit row, extra skill missing", file(func(_ map[string]any, r rowsT) {
			r["unit_mst.json"] = cuRows{cuUnitRow(map[string]string{"cP83zNsv": "78"})}
		}), "its extra skill 78 is not in extra_passive_skill_mst.json"},
		{"unknown table", file(func(_ map[string]any, r rowsT) { r["gacha_mst.json"] = cuRows{{"a": "b"}} }), "not a unit table this file adds rows to"},
		{"empty list", file(func(_ map[string]any, r rowsT) { r["fe_skill_mst.json"] = cuRows{} }), "rows.fe_skill_mst.json must be a non-empty list"},
		{"non-text value", func(f *cuFixture) []byte {
			return []byte(`{"format":1,"units":["750257"],"rows":{"fe_skill_mst.json":[{"ri6D9yBi":70261,"yRlCNyvk":"a","G5wFDad6":"1"}]}}`)
		}, "must be an object of text values"},
		{"missing column", file(func(_ map[string]any, r rowsT) { delete(r["fe_skill_mst.json"][0], "yRlCNyvk") }), "missing: yRlCNyvk"},
		{"unknown column", file(func(_ map[string]any, r rowsT) { r["fe_skill_mst.json"][0]["zz"] = "1" }), "unknown: zz"},
		{"empty key", file(func(_ map[string]any, r rowsT) { r["fe_skill_mst.json"][0]["ri6D9yBi"] = "" }), "has an empty ri6D9yBi"},
		{"duplicate row", file(func(_ map[string]any, r rowsT) {
			r["fe_skill_mst.json"] = append(r["fe_skill_mst.json"], r["fe_skill_mst.json"][0])
		}), "Row 70261 of rows.fe_skill_mst.json is listed twice"},
		{"row of another unit", file(func(_ map[string]any, r rowsT) {
			r["fe_skill_mst.json"] = append(r["fe_skill_mst.json"], map[string]string{"ri6D9yBi": "999", "yRlCNyvk": "x", "G5wFDad6": "1"})
		}), "Row 999 of rows.fe_skill_mst.json belongs to no unit of this file"},
		{"unknown unit", file(func(m map[string]any, _ rowsT) { m["units"] = []string{"750257", "123"} }), "Unit 123 is not in the server's unit_mst"},
		{"unit already known to the client", file(func(m map[string]any, _ rowsT) { m["units"] = []string{"750257", "10011"} }), "The client already knows unit 10011"},
		{"no animations", server("unit_cgs_mst.json", drop("750257")), "Unit 750257 has no unit_cgs_mst row"},
		{"without texts", server("unit_comment_mst.json", drop("750257")), "Unit 750257 has no unit_comment_mst row"},
		{"evolution to an unknown unit", file(func(_ map[string]any, r rowsT) {
			r["unit_evo_mst.json"] = cuRows{cuEvo("750257", "770000", "1", "10011")}
		}), "Row 750257 / 770000 of rows.unit_evo_mst.json names unit 770000, which the client does not know"},
		{"evolution, unknown material", file(func(_ map[string]any, r rowsT) {
			r["unit_evo_mst.json"] = cuRows{cuEvo("750257", "20011", "1", "888")}
		}), "Row 750257 / 20011 of rows.unit_evo_mst.json names material unit 888"},
		{"evolution of another unit", file(func(_ map[string]any, r rowsT) {
			r["unit_evo_mst.json"] = cuRows{cuEvo("10011", "770000", "1", "10011")}
		}), "Row 10011 / 770000 of rows.unit_evo_mst.json belongs to no unit of this file"},
		{"evolution, kind of material", file(func(_ map[string]any, r rowsT) {
			r["unit_evo_mst.json"] = cuRows{cuEvo("750257", "20011", "3", "10011")}
		}), `names material kind "3"`},
		{"evolution, client item table missing", file(func(_ map[string]any, r rowsT) {
			r["unit_evo_mst.json"] = cuRows{cuEvo("750257", "20011", "2", "800")}
		}), "version_info_mst.json has no F_ITEM_MST row"},
		{"BB missing", server("skill_mst.json", drop("750257")), "its Brave Burst 750257 is not in skill_mst.json"},
		{"SBB without levels", server("skill_level_mst.json", drop("1750257")), "its Super Brave Burst 1750257 is not in skill_level_mst.json"},
		{"leader skill missing", func(f *cuFixture) []byte {
			spec, _ := clientTableSpecOf("leader_skill_mst.json")
			f.write(filepath.Join(f.mst, spec.File), map[string]cuRows{spec.Wrapper: drop("750257")(cuServerTables()[spec.File])})
			m := cuValidFile()
			delete(m["rows"].(rowsT), "leader_skill_mst.json")
			return cuJSON(f.t, m)
		}, "its leader skill 750257 is not in leader_skill_mst.json"},
		{"extra skill missing", server("unit_mst.json", func(rows cuRows) cuRows { rows[2]["cP83zNsv"] = "77"; return rows }),
			"its extra skill 77 is not in extra_passive_skill_mst.json"},
		{"Omni without SP", file(func(_ map[string]any, r rowsT) {
			delete(r, "unit_fe_skill_mst.json")
			delete(r, "fe_skill_mst.json")
			delete(r, "unit_fe_category_mst.json")
		}), "is an Omni unit (rarity 8) with no SP enhancement"},
		{"enhancement without a row", file(func(_ map[string]any, r rowsT) { r["fe_skill_mst.json"] = r["fe_skill_mst.json"][:1] }),
			"SP enhancement 70262 is not in fe_skill_mst.json"},
		{"free enhancement", file(func(_ map[string]any, r rowsT) { r["fe_skill_mst.json"][1]["G5wFDad6"] = "0" }), "SP enhancement 70262 costs nothing"},
		{"missing category", file(func(_ map[string]any, r rowsT) { r["unit_fe_skill_mst.json"][1]["VgU78CYj"] = "11" }),
			"is in category 11, which has no unit_fe_category_mst row"},
		{"dependency", file(func(_ map[string]any, r rowsT) { r["unit_fe_skill_mst.json"][1]["FHThxDv4"] = "1@500" }), `depends on "1@500"`},
		{"row already in the client, unchanged", func(f *cuFixture) []byte {
			// The client already has leader skill 750257, with the file's text: nothing to publish.
			spec, _ := clientTableSpecOf("leader_skill_mst.json")
			rows := cuServerTables()[spec.File]
			rows[1]["qp37xTDh"] = "Boosts HP"
			f.write(filepath.Join(f.assets, "mst", mstPartFileName(1004, spec.FileKey, 1, 1)), cuEncryptPart(cuRaw(rows), spec.aesKey))
			return cuJSON(f.t, cuValidFile())
		}, "Row 750257 of rows.leader_skill_mst.json already exists in the client's table, unchanged"},
		{"row already in the client, column other than the texts", func(f *cuFixture) []byte {
			// The client already has enhancement 70261, at another cost: only the texts are
			// replaced.
			spec, _ := clientTableSpecOf("fe_skill_mst.json")
			rows := append(cuServerTables()[spec.File], map[string]string{"ri6D9yBi": "70261", "yRlCNyvk": "Boost", "G5wFDad6": "99"})
			f.write(filepath.Join(f.assets, "mst", mstPartFileName(1006, spec.FileKey, 1, 1)), cuEncryptPart(cuRaw(rows), spec.aesKey))
			return cuJSON(f.t, cuValidFile())
		}, "Row 70261 of rows.fe_skill_mst.json already exists in the client's table and changes its column G5wFDad6; only the texts of a row the client has can be replaced (none in fe_skill_mst.json)"},
		{"unreadable server table", func(f *cuFixture) []byte {
			f.write(filepath.Join(f.mst, "skill_mst.json"), []byte(`{"autre": []}`))
			return cuJSON(f.t, cuValidFile())
		}, `The game's own skill_mst.json is not {"8aiBoHg5": [rows]}`},
		{"server table missing", func(f *cuFixture) []byte {
			_ = os.Remove(filepath.Join(f.mst, "unit_cgs_mst.json"))
			return cuJSON(f.t, cuValidFile())
		}, "The game's own unit_cgs_mst.json could not be read"},
		{"unknown version", func(f *cuFixture) []byte {
			f.write(filepath.Join(f.mst, "version_info_mst.json"), map[string]cuRows{"w": {{"moWQ30GH": "M_LEVEL_MST", "d2RFtP8T": "1", "H6k1LIxC": "1"}}})
			return cuJSON(f.t, cuValidFile())
		}, "version_info_mst.json has no F_UNIT_MST row"},
		{"client part missing", func(f *cuFixture) []byte {
			_ = os.Remove(filepath.Join(f.assets, "mst", "Ver1000_2r9cNSdt_2.dat"))
			return cuJSON(f.t, cuValidFile())
		}, "part mst/Ver1000_2r9cNSdt_2.dat is not in the game content"},
		{"unreadable client part", func(f *cuFixture) []byte {
			f.write(filepath.Join(f.assets, "mst", "Ver1000_2r9cNSdt_2.dat"), []byte("AAAA"))
			return cuJSON(f.t, cuValidFile())
		}, "part mst/Ver1000_2r9cNSdt_2.dat could not be decoded"},
		{"table published by hand", func(f *cuFixture) []byte {
			f.write(filepath.Join(f.balance, "content", "F_UNIT_MST", "manifest.json"), []byte(`{}`))
			return cuJSON(f.t, cuValidFile())
		}, "content/F_UNIT_MST/manifest.json already publishes F_UNIT_MST by hand"},
		// Extension X10: the archive records.
		{"empty archive", record(func(m map[string]any, _ []map[string]any) { m["archive"] = []int{} }), "archive must be a non-empty list"},
		{"archive not a list", record(func(m map[string]any, _ []map[string]any) { m["archive"] = map[string]int{"a": 1} }), "archive must be a non-empty list"},
		{"too many records", record(func(m map[string]any, _ []map[string]any) {
			var many []map[string]any
			for i := 1; i <= kMaxClientArchive+1; i++ {
				many = append(many, cuRecord(i, 5, 1, "", ""))
			}
			m["archive"] = many
		}), "at most 2048"},
		{"record: unknown key", record(func(_ map[string]any, a []map[string]any) { a[0]["ubb_id"] = "1" }), "Archive record #1 does not read like a record of unit.json"},
		{"record: missing key", record(func(_ map[string]any, a []map[string]any) { delete(a[1], "damage_frame") }), "Archive record #2 does not read like a record of unit.json"},
		{"record: no id", record(func(_ map[string]any, a []map[string]any) { a[0]["id"] = 0 }), "Archive record #1 has no unit id"},
		{"record: duplicate", record(func(m map[string]any, a []map[string]any) { m["archive"] = append(a, a[1]) }), "Archive record 20011 is listed twice"},
		{"record: no stats", record(func(_ map[string]any, a []map[string]any) { a[0]["stats"] = []int{} }), "Archive record 750257 must carry one or two stats rows"},
		{"record: three stats rows", record(func(_ map[string]any, a []map[string]any) {
			s := a[0]["stats"].([]map[string]int)
			a[0]["stats"] = append(s, s[0], s[0])
		}), "Archive record 750257 must carry one or two stats rows"},
		{"record: unit not in the tables", record(func(_ map[string]any, a []map[string]any) { a[1]["id"] = 999 }), "Archive record 999: the unit is not in the server's unit_mst"},
		{"record: already in the archive", record(func(_ map[string]any, a []map[string]any) { a[1] = cuRecord(10011, 5, 1, "100", "") }), "Archive record 10011: the unit already has a record in the game's own unit.json"},
		{"record: unit unknown to the client", func(f *cuFixture) []byte {
			// 760001: in the server's unit_mst, not in the client's, not in units.
			spec, _ := clientTableSpecOf("unit_mst.json")
			rows := append(cuServerTables()["unit_mst.json"], cuStats(map[string]string{"pn16CNah": "760001", "utP1c0CD": "Autre", "7ofj5xa1": "5",
				"nj9Lw7mV": "100", "iEFZ6H19": "0", "cb0P4mp1": "0", "oS3kTZ2W": "10", "cP83zNsv": "0"}, "3"))
			f.write(filepath.Join(f.mst, "unit_mst.json"), map[string]cuRows{spec.Wrapper: rows})
			m := cuArchiveFile()
			m["archive"] = append(m["archive"].([]map[string]any), cuRecord(760001, 5, 3, "100", ""))
			return cuJSON(f.t, m)
		}, "Archive record 760001: the client does not know this unit"},
		{"record: rarity", record(func(_ map[string]any, a []map[string]any) { a[0]["rarity"] = 7 }), `Archive record 750257: rarity is "7", unit_mst says "8"`},
		{"record: element", record(func(_ map[string]any, a []map[string]any) { a[1]["element"] = 3 }), `Archive record 20011: element is "3", unit_mst says "2"`},
		{"record: Brave Burst", record(func(_ map[string]any, a []map[string]any) { a[1]["bb_id"] = "" }), `Archive record 20011: bb_id is "", unit_mst says "100"`},
		{"record: SBB", record(func(_ map[string]any, a []map[string]any) { a[1]["sbb_id"] = "0" }), `Archive record 20011: sbb_id is "0", unit_mst says ""`},
		{"record: stats", record(func(_ map[string]any, a []map[string]any) {
			a[0]["stats"] = []map[string]int{{"hp": 5001, "atk": 2000, "def": 1800, "rec": 1700}}
		}), `Archive record 750257: stats[0].hp is "5001", unit_mst says "5000"`},
		{"unreadable image archive", func(f *cuFixture) []byte {
			f.write(filepath.Join(f.archive, "unit.json"), []byte(`{"not": "a list"}`))
			return cuJSON(f.t, cuArchiveFile())
		}, "The game's own unit.json is not a list of records"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newCUFixture(t)
			data := c.make(f)
			if got := ValidateClientUnits(data, f.src()); !strings.Contains(got.Error, c.want) || got.Tables != nil {
				t.Fatalf("verdict: %q, want %q", got.Error, c.want)
			}
			// At startup: rejected, nothing published, no table touched.
			resetForge(t, f.balance)
			ResetClientUnitsForTest()
			t.Cleanup(ResetClientUnitsForTest)
			SetClientAssetRoots([]string{f.assets})
			SetClientArchiveRoot(f.archive)
			f.write(filepath.Join(f.balance, "server", "client_units.json"), data)
			if text, ok := clientUnitsMergedText(f.mst, "fe_skill_mst.json", "", false); ok || text != "" {
				t.Fatalf("the table moved: %v", ok)
			}
			if st := GetClientUnitsStatus(); !st.Present || st.Applied || !strings.Contains(st.Error, c.want) || ClientUnitTables() != nil {
				t.Fatalf("status: %+v", st)
			}
			if got := ClientUnitsArchiveRecords(); got != nil {
				t.Fatalf("a rejected file adds %d record(s)", len(got))
			}
		})
	}
}

// TestClientUnitsCaps (extension X9, 2026-12-13): the caps raised for the batch of the 665
// units with seven-digit ids. A file at each cap passes the form check (1,090 units and
// 1,112 records fit, with room); one unit, one record or one byte more is refused there.
func TestClientUnitsCaps(t *testing.T) {
	ids := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = itoaTest(1000000 + i)
		}
		return out
	}
	records := func(n int) []map[string]any {
		out := make([]map[string]any, n)
		for i := range out {
			out[i] = cuRecord(1000000+i, 5, 1, "", "")
		}
		return out
	}
	form := func(units []string, archive []map[string]any) []byte {
		m := map[string]any{"format": 1, "units": units}
		if archive != nil {
			m["archive"] = archive
		}
		return cuJSON(t, m)
	}
	if kMaxClientUnits < 1090+512 || kMaxClientArchive < 1112+512 || kMaxClientUnitsBytes < 16<<20 {
		t.Fatalf("caps %d units, %d records, %d bytes: below what the batches of 2026-12-13 need with room",
			kMaxClientUnits, kMaxClientArchive, kMaxClientUnitsBytes)
	}
	full := form(ids(kMaxClientUnits), records(kMaxClientArchive))
	if f, err := parseClientUnitsForm(full); err != nil || len(f.units) != kMaxClientUnits || len(f.archive) != kMaxClientArchive {
		t.Fatalf("file at the caps: %v", err)
	}
	// Padded with spaces up to the byte cap: still read; one byte more: refused.
	padded := append(bytes.Repeat([]byte(" "), kMaxClientUnitsBytes-len(full)), full...)
	if _, err := parseClientUnitsForm(padded); err != nil {
		t.Fatalf("file of exactly %d bytes: %v", len(padded), err)
	}
	for _, c := range []struct {
		name string
		b    []byte
		want string
	}{
		{"one byte too many", append([]byte(" "), padded...), "at most 16 MiB is read"},
		{"one unit too many", form(ids(kMaxClientUnits+1), nil), "units lists 2049 units; at most 2048 are taken."},
		{"one record too many", form(ids(1), records(kMaxClientArchive+1)), "archive lists 2049 records; at most 2048 are taken."},
	} {
		_, err := parseClientUnitsForm(c.b)
		var r *overlayRefusal
		if !errors.As(err, &r) || !strings.Contains(r.msg, c.want) {
			t.Errorf("%s: %v, want a refusal with %q", c.name, err, c.want)
		}
	}
}

// TestClientUnitsEvolutions (extension X9, 2026-11-13): the texts and evolutions of the file's
// units published to the client; an evolution is published only if the client knows its
// base, its target and its materials (units, or items of its F_ITEM_MST table).
func TestClientUnitsEvolutions(t *testing.T) {
	f := newCUFixture(t)
	// The client's item table: item 800 only.
	f.write(filepath.Join(f.assets, "mst", mstPartFileName(2000, clientItemSpec.FileKey, 1, 1)),
		cuEncryptPart(cuRaw(cuRows{{"kixHbe54": "800", "c7Z6xDB2": "Gem"}}), clientItemSpec.aesKey))
	b, err := os.ReadFile(filepath.Join(f.mst, "version_info_mst.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vi map[string]cuRows
	if err := json.Unmarshal(b, &vi); err != nil {
		t.Fatal(err)
	}
	vi["w"] = append(vi["w"], map[string]string{"moWQ30GH": "F_ITEM_MST", "e3QNsuZ8": "", "d2RFtP8T": "2000", "H6k1LIxC": "1", "5kbnkTp0": "1"})
	f.write(filepath.Join(f.mst, "version_info_mst.json"), vi)

	m := cuValidFile()
	rows := m["rows"].(map[string]cuRows)
	rows["unit_evo_mst.json"] = cuRows{cuEvo("750257", "20011", "2", "800")}
	rows["unit_comment_mst.json"] = cuRows{{"pn16CNah": "750257", "qp37xTDh": "Rewritten text"}}
	v := ValidateClientUnits(cuJSON(t, m), f.src())
	if v.Error != "" || v.EvoLeft != 2 || v.Rows != 8 {
		t.Fatalf("verdict: %+v", v)
	}
	byID := map[string]ClientTableInfo{}
	for _, tb := range v.Tables {
		byID[tb.ID] = tb
	}
	if byID["F_UNIT_EVO_MST"].Added != 2 || byID["F_UNIT_COMMENT_MST"].Added != 1 || byID["F_UNIT_EVO_MST"].RecordNum != 3 {
		t.Fatalf("tables: %+v", v.Tables)
	}

	// At startup: the client's evolution table carries the two extra rows, and the redone
	// text replaces the server's.
	resetForge(t, f.balance)
	ResetClientUnitsForTest()
	t.Cleanup(ResetClientUnitsForTest)
	SetClientAssetRoots([]string{f.assets})
	f.write(filepath.Join(f.balance, "server", "client_units.json"), m)
	text, ok := clientUnitsMergedText(f.mst, "unit_comment_mst.json", "", false)
	if !ok || !strings.Contains(text, "Rewritten text") || strings.Count(text, "pn16CNah") != 3 {
		t.Fatalf("unit_comment_mst merged: %v %s", ok, text)
	}
	var evo ClientTableInfo
	for _, tb := range ClientUnitTables() {
		if tb.ID == "F_UNIT_EVO_MST" {
			evo = tb
		}
	}
	data, _, ok := ClientUnitPart(evo.PartName(evo.FileCount))
	if !ok {
		t.Fatalf("evolutions part: %+v", evo)
	}
	got, err := cuDecryptPart(data, "R9IryC5v")
	if err != nil || len(got) != 3 || !strings.Contains(string(got[1]), `"74VFwuTd":"750257"`) || !strings.Contains(string(got[2]), `"85X6JHQA":"800"`) {
		t.Fatalf("decrypted evolutions: %v %s", err, got)
	}
	if st := GetClientUnitsStatus(); !st.Applied || st.EvoLeft != 2 {
		t.Fatalf("status: %+v", st)
	}

	// An item the client does not have: the file's row is rejected; the server's is left
	// out.
	rows["unit_evo_mst.json"] = cuRows{cuEvo("750257", "20011", "2", "801")}
	if v := ValidateClientUnits(cuJSON(t, m), f.src()); !strings.Contains(v.Error, "names material item 801") {
		t.Fatalf("unknown item: %+v", v)
	}
	delete(rows, "unit_evo_mst.json")
	spec, _ := clientTableSpecOf("unit_evo_mst.json")
	f.write(filepath.Join(f.mst, spec.File), map[string]cuRows{spec.Wrapper: append(cuServerTables()[spec.File], cuEvo("750257", "20011", "2", "801"))})
	if v := ValidateClientUnits(cuJSON(t, m), f.src()); v.Error != "" || v.EvoLeft != 3 {
		t.Fatalf("unknown item, server row: %+v", v)
	}
}

// TestClientUnitsArchive (extension X10): the file's archive records. Validated as a dry run
// and at startup; returned to the unit archiver; without a file or without a record, nothing.
func TestClientUnitsArchive(t *testing.T) {
	f := newCUFixture(t)
	data := cuJSON(t, cuArchiveFile())
	if got := ValidateClientUnits(data, f.src()); got.Error != "" || got.Archive != 2 || len(got.Units) != 1 {
		t.Fatalf("verdict: %+v", got)
	}
	// Without the image's archive (tests): validated anyway.
	src := f.src()
	src.ArchiveRoot = ""
	if got := ValidateClientUnits(data, src); got.Error != "" || got.Archive != 2 {
		t.Fatalf("verdict without archive_root: %+v", got)
	}

	boot := func(file any) []int {
		resetForge(t, f.balance)
		ResetClientUnitsForTest()
		t.Cleanup(ResetClientUnitsForTest)
		SetClientAssetRoots([]string{f.assets})
		SetClientArchiveRoot(f.archive)
		path := filepath.Join(f.balance, "server", "client_units.json")
		if file == nil {
			_ = os.Remove(path)
		} else {
			f.write(path, file)
		}
		noteClientMstRoot(f.mst) // the first table load recorded it
		var ids []int
		for _, r := range ClientUnitsArchiveRecords() {
			ids = append(ids, int(r.ID))
		}
		return ids
	}
	// The hook reads the file itself if no unit table has done so before.
	if ids := boot(cuArchiveFile()); len(ids) != 2 || ids[0] != 750257 || ids[1] != 20011 {
		t.Fatalf("returned records: %v", ids)
	}
	if st := GetClientUnitsStatus(); !st.Applied || st.Archive != 2 {
		t.Fatalf("status: %+v", st)
	}
	// The X9 file alone (without a record), then no file: nothing to add.
	if ids := boot(cuValidFile()); ids != nil || !GetClientUnitsStatus().Applied {
		t.Fatalf("without record: %v", ids)
	}
	if ids := boot(nil); ids != nil || GetClientUnitsStatus().Present {
		t.Fatalf("no file: %v", ids)
	}
	// Without a balance root: nothing is read.
	resetForge(t, "")
	ResetClientUnitsForTest()
	if ids := ClientUnitsArchiveRecords(); ids != nil {
		t.Fatalf("no root: %v", ids)
	}
}

// TestClientLacksUnit (fix E24): a unit missing from the client's table is reported unknown
// to it as long as server/client_units.json does not publish it; without a readable table,
// nothing is rejected.
func TestClientLacksUnit(t *testing.T) {
	f := newCUFixture(t)
	resetForge(t, f.balance)
	ResetClientUnitsForTest()
	t.Cleanup(func() {
		ResetClientUnitsForTest()
		SetClientAssetRoots(nil)
		noteClientMstRoot("")
	})
	// Before any table load: mst_root unknown, nothing is rejected.
	noteClientMstRoot("")
	SetClientAssetRoots([]string{f.assets})
	if ClientLacksUnit(750257) {
		t.Fatal("without mst_root, nothing must be rejected")
	}
	// The first table load gives mst_root; no file: 750257 is unknown to the client, 10011
	// and 20011 are known.
	clientUnitsMergedText(f.mst, "gacha_mst.json", "", false)
	if !ClientLacksUnit(750257) || ClientLacksUnit(10011) || ClientLacksUnit(20011) {
		t.Fatal("without file: 750257 unknown to the client, 10011 and 20011 known")
	}
	// The batch in service: it is published, so known.
	ResetClientUnitsForTest()
	f.write(filepath.Join(f.balance, "server", "client_units.json"), cuValidFile())
	clientUnitsMergedText(f.mst, "fe_skill_mst.json", "", false)
	if ClientLacksUnit(750257) || !GetClientUnitsStatus().Applied {
		t.Fatal("with the batch: 750257 is published to the client")
	}
	// An unreadable client table: nothing is rejected.
	ResetClientUnitsForTest()
	_ = os.Remove(filepath.Join(f.balance, "server", "client_units.json"))
	_ = os.Remove(filepath.Join(f.assets, "mst", "Ver1000_2r9cNSdt_2.dat"))
	noteClientMstRoot("")
	noteClientMstRoot(f.mst)
	if ClientLacksUnit(750257) || ClientLacksUnit(10011) {
		t.Fatal("unreadable client table: nothing must be rejected")
	}
}
