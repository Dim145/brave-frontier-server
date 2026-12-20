package forge

import (
	"path/filepath"
	"strings"
	"testing"
)

// altFrameCols are the five alternate frames, as a game row without an alternate artwork has
// them.
func altFrameCols() map[string]string {
	return map[string]string{"jyj6bl9P": "", "QHhOLCuk": "", "S0BjxW1F": "", "psOjpTAv": "", "9y1vaEJk": ""}
}

// altFrameSet are the five alternate frames of a row with an alternate artwork.
func altFrameSet() map[string]string {
	return map[string]string{"jyj6bl9P": "311,-39,174,475", "QHhOLCuk": "-34,146,808,630", "S0BjxW1F": "128,356,337,263,0",
		"psOjpTAv": "128,356,337,263.5,0", "9y1vaEJk": "52,-53,808,630"}
}

// altFixture is newCUFixture with the alternate frame columns in the unit tables (server and
// client): empty, except for 20011, which has an alternate artwork; client is the client's
// unit rows (nil: the server's, without 750257), in two parts.
func altFixture(t *testing.T, client cuRows) *cuFixture {
	t.Helper()
	f := newCUFixture(t)
	spec, _ := clientTableSpecOf("unit_mst.json")
	units := cuServerTables()["unit_mst.json"]
	for i, r := range units {
		cols := altFrameCols()
		if r["pn16CNah"] == "20011" {
			cols = altFrameSet()
		}
		for k, v := range cols {
			units[i][k] = v
		}
	}
	f.write(filepath.Join(f.mst, spec.File), map[string]cuRows{spec.Wrapper: units})
	if client == nil {
		client = units[:2]
	}
	for i, part := range []cuRows{client[:1], client[1:]} {
		f.write(filepath.Join(f.assets, "mst", mstPartFileName(1000, spec.FileKey, int32(i+1), 2)), cuEncryptPart(cuRaw(part), spec.aesKey))
	}
	return f
}

// altRow is the server's row of unit id (with the alternate frame columns), with changes.
func altRow(id string, changes map[string]string) map[string]string {
	for _, r := range cuServerTables()["unit_mst.json"] {
		if r["pn16CNah"] != id {
			continue
		}
		for k, v := range altFrameCols() {
			r[k] = v
		}
		if id == "20011" {
			for k, v := range altFrameSet() {
				r[k] = v
			}
		}
		for k, v := range changes {
			r[k] = v
		}
		return r
	}
	return nil
}

// altFile is a workshop file that only sets the alternate frames of 10011 (lot AA5).
func altFile(changes map[string]string) map[string]any {
	set := altFrameSet()
	for k, v := range changes {
		set[k] = v
	}
	return map[string]any{"format": 1, "rows": map[string]cuRows{"unit_mst.json": {altRow("10011", set)}}}
}

// TestClientUnitsAltFrames (extension X38, lot AA5): a workshop file that only sets the empty
// alternate frames of a unit the client knows: the server's row takes them, the client's row is
// republished in place with them (its part rebuilt, its other columns kept), alone or with the
// units of client_units.json; the dry-run verdict matches the startup's; the version follows
// the frames.
func TestClientUnitsAltFrames(t *testing.T) {
	f := altFixture(t, nil)
	st := bootPair(t, f, nil, altFile(nil))
	if !st.Applied || st.Error != "" || len(st.Units) != 0 || len(st.AltFrames) != 1 || st.AltFrames[0] != "10011" || len(st.Tables) != 1 {
		t.Fatalf("status: %+v", st)
	}
	text, ok := clientUnitsMergedText(f.mst, "unit_mst.json", "", false)
	if !ok || !strings.Contains(text, `"QHhOLCuk":"-34,146,808,630"`) || strings.Count(text, `"pn16CNah"`) != 3 {
		t.Fatalf("server's unit_mst: %v %s", ok, text)
	}
	unit := st.Tables[0]
	if unit.ID != "F_UNIT_MST" || unit.Added != 0 || unit.Replaced != 1 || unit.RecordNum != 2 || unit.FileCount != 2 {
		t.Fatalf("F_UNIT_MST: %+v", unit)
	}
	spec, _ := clientTableSpecOf("unit_mst.json")
	first, path, ok := ClientUnitPart(unit.PartName(1))
	rows, err := cuDecryptPart(first, spec.aesKey)
	if !ok || path != "" || err != nil || len(rows) != 1 {
		t.Fatalf("first part rebuilt: %v %q %v", ok, path, err)
	}
	for k, v := range altFrameSet() {
		if rowText(rows[0], k) != v {
			t.Fatalf("client's row: %s = %q, want %q (%s)", k, rowText(rows[0], k), v, rows[0])
		}
	}
	if rowText(rows[0], "utP1c0CD") != "Vargas" || rowText(rows[0], "6z54rgb3") != "-5,-165,1377,1377" {
		t.Fatalf("client's other columns: %s", rows[0])
	}
	last, _, _ := ClientUnitPart(unit.PartName(2))
	if rows, err := cuDecryptPart(last, spec.aesKey); err != nil || len(rows) != 1 || rowText(rows[0], "pn16CNah") != "20011" {
		t.Fatalf("last part: %v %s", err, rows)
	}
	v := ValidateClientUnitsFiles(nil, false, cuJSON(t, altFile(nil)), true, f.src())
	if v.Error != "" || len(v.AltFrames) != 1 || len(v.Tables) != 1 || v.Tables[0].Version != unit.Version {
		t.Fatalf("verdict: %+v", v)
	}
	if other := ValidateClientUnitsFiles(nil, false, cuJSON(t, altFile(map[string]string{"QHhOLCuk": "-30,140,800,620"})), true, f.src()); other.Error != "" ||
		other.Tables[0].Version == unit.Version {
		t.Fatalf("a changed frame must change the version: %+v", other)
	}

	// With the units of client_units.json: 750257 added, 10011 replaced.
	both := bootPair(t, f, cuValidFile(), altFile(nil))
	for _, tb := range both.Tables {
		if tb.ID == "F_UNIT_MST" && (tb.Added != 1 || tb.Replaced != 1 || tb.RecordNum != 3) {
			t.Fatalf("with client_units.json: %+v", tb)
		}
	}
	if !both.Applied || len(both.Units) != 1 || len(both.AltFrames) != 1 {
		t.Fatalf("with client_units.json: %+v", both)
	}
}

// TestClientUnitsAltFramesRefused (extension X38): an alternate frame the game row already has,
// a malformed one, a unit the client does not know, a client row that already has an alternate
// artwork or lacks the columns, another column changed; each at startup and as a dry run.
func TestClientUnitsAltFramesRefused(t *testing.T) {
	unknown := altFile(nil)
	unknown["rows"].(map[string]cuRows)["unit_mst.json"] = cuRows{altRow("750257", altFrameSet())}
	changed := altFile(nil)
	changed["rows"].(map[string]cuRows)["unit_mst.json"] = cuRows{altRow("20011", map[string]string{"QHhOLCuk": "1,2,3,4"})}
	clientAlt := cuServerTables()["unit_mst.json"][:2]
	for i := range clientAlt {
		for k, v := range altFrameSet() {
			clientAlt[i][k] = v
		}
	}
	clientBare := cuServerTables()["unit_mst.json"][:2]
	for _, c := range []struct {
		name   string
		client cuRows
		file   map[string]any
		want   string
	}{
		{"game artwork", nil, changed, "Row #1 of rows.unit_mst.json (unit 20011) changes its alternate frame QHhOLCuk"},
		{"malformed", nil, altFile(map[string]string{"QHhOLCuk": "1,2,3"}), "column QHhOLCuk must be 4 whole numbers"},
		{"zero width", nil, altFile(map[string]string{"psOjpTAv": "1,2,0,4,0"}), "column psOjpTAv must be 5 numbers"},
		{"other column", nil, altFile(map[string]string{"utP1c0CD": "Other"}), "changes column utP1c0CD; a unit that is not in units can only get its empty alternate frames"},
		{"normal frame", nil, altFile(map[string]string{"6z54rgb3": "1,2,3,4"}), "changes column 6z54rgb3; a unit that is not in units"},
		{"unknown to the client", nil, unknown, "Row 750257 of rows.unit_mst.json sets alternate frames of a unit the client does not know"},
		{"client's artwork", clientAlt, altFile(nil), "the client's row already has an alternate artwork"},
		{"client without the columns", clientBare, altFile(nil), "the client's row has no column"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := altFixture(t, c.client)
			st := bootPair(t, f, nil, c.file)
			if st.Applied || !strings.Contains(st.Error, c.want) || ClientUnitTables() != nil {
				t.Fatalf("status: %+v\nwant: %s", st, c.want)
			}
			if v := ValidateClientUnitsFiles(nil, false, cuJSON(t, c.file), true, f.src()); v.Error != st.Error {
				t.Fatalf("verdict %q, startup %q", v.Error, st.Error)
			}
		})
	}
}
