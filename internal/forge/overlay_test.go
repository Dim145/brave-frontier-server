package forge

// MST and archive overlays on hand-written files.

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/packets"
)

const gachaBase = `{"W":[{"7Ffmi96v":"1000","n":"Honor","r":1.5},{"7Ffmi96v":"2000","n":"Tuto","r":2},` +
	`{"7Ffmi96v":"2500","n":"Old","r":2},{"7Ffmi96v":"3000","n":"Event","r":3}]}`

// mstSetup writes the base table and the overlay; returns the mst directory.
func mstSetup(t *testing.T, table, base, overlay string) (mstRoot string) {
	t.Helper()
	dir := t.TempDir()
	resetForge(t, filepath.Join(dir, "balance"))
	mstRoot = filepath.Join(dir, "mst")
	writeFile(t, filepath.Join(mstRoot, table), base)
	if overlay != "" {
		writeFile(t, filepath.Join(dir, "balance", "server", "mst", table), overlay)
	}
	return mstRoot
}

func TestMstOverlayRows(t *testing.T) {
	overlay := `{"format":1,"table":"gacha_mst.json","rows":[{"7Ffmi96v":"3000","n":"Event+","r":4},` +
		`{"7Ffmi96v":"3100","n":"New","r":5.25}],"delete":["2500"]}`
	mstRoot := mstSetup(t, "gacha_mst.json", gachaBase, overlay)
	text, ok := MergedMstText(mstRoot, "gacha_mst.json")
	if !ok {
		s, _ := GetMstStatus("gacha_mst.json")
		t.Fatalf("rejected: %s", s.Error)
	}
	want := `{"W":[{"7Ffmi96v":"1000","n":"Honor","r":1.5},{"7Ffmi96v":"2000","n":"Tuto","r":2},` +
		`{"7Ffmi96v":"3000","n":"Event+","r":4},{"7Ffmi96v":"3100","n":"New","r":5.25}]}`
	if text != want {
		t.Errorf("merge:\n got %s\nwant %s", text, want)
	}
	s, _ := GetMstStatus("gacha_mst.json")
	if s.Mode != "rows" || s.RowsReplaced != 1 || s.RowsAdded != 1 || s.RowsDeleted != 1 || s.Applied ||
		s.Sha256 != Sha256Hex([]byte(overlay)) || s.BaseSha256 != Sha256Hex([]byte(gachaBase)) {
		t.Errorf("summary before reading: %+v", s)
	}
	MarkMstApplied("gacha_mst.json")
	if s, _ = GetMstStatus("gacha_mst.json"); !s.Applied || s.Error != "" {
		t.Errorf("summary after reading: %+v", s)
	}
	// A second read (mission_mst is loaded twice) returns the same text.
	if again, ok := MergedMstText(mstRoot, "gacha_mst.json"); !ok || again != text {
		t.Error("second load")
	}
	// An unreadable merged text: the base is loaded, the status report says so.
	RecordMstRejected("gacha_mst.json", "After merging, the table no longer reads: x")
	if s, _ = GetMstStatus("gacha_mst.json"); s.Applied || s.RowsAdded != 0 || s.Mode != "rows" {
		t.Errorf("rejected summary: %+v", s)
	}
	if _, ok := MergedMstText(mstRoot, "gacha_mst.json"); ok {
		t.Error("text kept after rejection")
	}
}

func TestMstOverlayRefusals(t *testing.T) {
	cases := []struct{ table, base, overlay, want string }{
		// Identical to the C++: after the failure, the strict reader also reports the text
		// that follows.
		{"gacha_mst.json", gachaBase, `nope`, "The file is not valid JSON: * Line 1, Column 1\n  Syntax error: value, object or array expected.\n" +
			"* Line 1, Column 2\n  Extra non-whitespace after JSON value."},
		{"gacha_mst.json", gachaBase, `[]`, "The file must be a JSON object: {\"format\": 1, \"table\": ..., ...}."},
		{"gacha_mst.json", gachaBase, `{"format":1,"table":"gacha_mst.json","rows":[],"zz":1}`, `Unknown top-level key "zz".`},
		{"gacha_mst.json", gachaBase, `{"format":2,"table":"gacha_mst.json","rows":[]}`, "format must be 1."},
		{"gacha_mst.json", gachaBase, `{"format":1,"table":"x.json","rows":[]}`, `table must be "gacha_mst.json", the file's own name.`},
		{"gacha_mst.json", gachaBase, `{"format":1,"table":"gacha_mst.json","rows":[],"object":{}}`, "Use exactly one of rows, groups or object."},
		{"gacha_mst.json", gachaBase, `{"format":1,"table":"gacha_mst.json","rows":[],"delete":["2000"]}`, "Row 2000 cannot be deleted: the game needs it."},
		{"gacha_mst.json", gachaBase, `{"format":1,"table":"gacha_mst.json","rows":[],"delete":["9"]}`, "Cannot delete row 9: the table has no such row."},
		{"gacha_mst.json", gachaBase, `{"format":1,"table":"gacha_mst.json","rows":[{"7Ffmi96v":"3000","n":"E","r":1,"x":0}]}`,
			"Row 3000 has a column the table does not have: x."},
		{"gacha_mst.json", gachaBase, `{"format":1,"table":"gacha_mst.json","rows":[{"7Ffmi96v":"3000","n":"E"}]}`,
			"Row 3000 is missing a column the table's rows carry: r."},
		{"gacha_mst.json", gachaBase, `{"format":1,"table":"gacha_mst.json","rows":[{"7Ffmi96v":"3000","n":5,"r":1}]}`,
			"Row 3000: n must be text like the table's own rows, not a whole number."},
		{"gacha_mst.json", gachaBase, `{"format":1,"table":"gacha_mst.json","rows":[{"7Ffmi96v":"3000","n":"a","r":"1"}]}`,
			"Row 3000: r must be a whole number or a decimal number like the table's own rows, not text."},
		{"gacha_mst.json", gachaBase, `{"format":1,"table":"gacha_mst.json","key":["n"],"rows":[]}`,
			"The key for gacha_mst.json is 7Ffmi96v, not n."},
		{"gacha_mst.json", gachaBase, `{"format":1,"table":"gacha_mst.json","rows":[{"7Ffmi96v":"20170","n":"a","r":1}]}`,
			"Banner 20170 is in 20161-20213, the ids Race Pick and Unit Pick use; pick another id."},
		{"gacha_mst.json", gachaBase, `{"format":1,"table":"gacha_mst.json","groups":[]}`,
			"gacha_mst.json takes rows by 7Ffmi96v; use rows, not groups."},
		{"unit_mst.json", gachaBase, `{}`,
			"Unit rows go in server/unit_mst.json (the unit balance file), not server/mst/unit_mst.json; nothing was applied."},
		{"foo_mst.json", `{"W":[{"a":"1"}]}`, `{"format":1,"table":"foo_mst.json","rows":[]}`,
			"Say which column(s) identify a row: \"key\": [\"<column>\"]."},
		{"mission_mst.json", `{"W":[{"j28VNcUW":"5","SiYs27Cj":"","S2ChOKo6":""}]}`,
			`{"format":1,"table":"mission_mst.json","rows":[{"j28VNcUW":"5","SiYs27Cj":"","S2ChOKo6":"daily:3,3:0:500:0:0,13:0:1:0:0"}]}`,
			"Mission 5's repeat-clear rewards (S2ChOKo6) \"13:0:1:0:0\": the present box cannot pay reward type 13."},
	}
	for _, c := range cases {
		mstRoot := mstSetup(t, c.table, c.base, c.overlay)
		if _, ok := MergedMstText(mstRoot, c.table); ok {
			t.Errorf("%s accepted", c.overlay)
			continue
		}
		s, _ := GetMstStatus(c.table)
		if s.Error != c.want || s.Applied {
			t.Errorf("%s :\n got %q\nwant %q", c.overlay, s.Error, c.want)
		}
	}
}

func TestMstOverlayGroupsAndObject(t *testing.T) {
	mstRoot := mstSetup(t, "foo_mst.json", `{"W":[{"g":"1","v":"a"},{"g":"1","v":"b"},{"g":"2","v":"c"}]}`,
		`{"format":1,"table":"foo_mst.json","group_key":["g"],"groups":[{"key":"1","rows":[{"g":"1","v":"z"}]},`+
			`{"key":["3"],"rows":[{"g":"3","v":"y"}]}]}`)
	text, ok := MergedMstText(mstRoot, "foo_mst.json")
	if want := `{"W":[{"g":"1","v":"z"},{"g":"2","v":"c"},{"g":"3","v":"y"}]}`; !ok || text != want {
		t.Errorf("groups: %s", text)
	}
	s, _ := GetMstStatus("foo_mst.json")
	if s.Mode != "groups" || s.RowsDeleted != 2 || s.RowsAdded != 2 || s.GroupsReplaced != 1 || s.GroupsAdded != 1 {
		t.Errorf("groups summary: %+v", s)
	}

	mstRoot = mstSetup(t, "defines_mst.json", `{"a":"1","b":2}`, `{"format":1,"table":"defines_mst.json","object":{"b":3}}`)
	if text, ok := MergedMstText(mstRoot, "defines_mst.json"); !ok || text != `{"a":"1","b":3}` {
		t.Errorf("item: %s", text)
	}
}

func TestMstOverlayOffAndUnused(t *testing.T) {
	// Without a balance root: no overlay (LoadJson behaviour).
	resetForge(t, "")
	if _, ok := MergedMstText(t.TempDir(), "gacha_mst.json"); ok {
		t.Error("override without root")
	}
	// The oracle's root (./balance) does not exist: nothing either, no status report.
	dir := t.TempDir()
	resetForge(t, filepath.Join(dir, "balance"))
	if _, ok := MergedMstText(dir, "gacha_mst.json"); ok {
		t.Error("override without file")
	}
	ReportUnusedMstOverlays()
	ReportUnusedArchiveOverlays()
	if len(registry.mst) != 0 || len(registry.archive) != 0 {
		t.Error("summaries without files")
	}
	// A file that no loader asks for is reported.
	writeFile(t, filepath.Join(dir, "balance", "server", "mst", "nothing_mst.json"), "{}")
	writeFile(t, filepath.Join(dir, "balance", "server", "mst", "unit_mst_homebrew.json"), "{}")
	writeFile(t, filepath.Join(dir, "balance", "server", "mst", ".hidden.json"), "{}")
	writeFile(t, filepath.Join(dir, "balance", "server", "archive", "stray.json"), "{}")
	ReportUnusedMstOverlays()
	ReportUnusedArchiveOverlays()
	if s, _ := GetMstStatus("nothing_mst.json"); s.Error != "The game server does not read nothing_mst.json; nothing was applied." ||
		s.Sha256 != Sha256Hex([]byte("{}")) {
		t.Errorf("not read: %+v", s)
	}
	if s, _ := GetMstStatus("unit_mst_homebrew.json"); s.Error != "unit_mst_homebrew.json is not one of the game's tables; nothing was applied." {
		t.Errorf("homebrew: %+v", s)
	}
	if _, ok := GetMstStatus(".hidden.json"); ok {
		t.Error("hidden file reported")
	}
	if s, _ := GetArchiveStatus("stray.json"); s.Error != "The game server does not take an overlay of stray.json; nothing was applied." || s.Mode != "" {
		t.Errorf("archive not read: %+v", s)
	}
}

func aiRecord(id uint32, name string) packets.AiRecord {
	return packets.AiRecord{ID: packets.U32Int(id), Name: name, Actions: []packets.AiAction{}}
}

func TestArchiveRecordsOverlay(t *testing.T) {
	dir := t.TempDir()
	resetForge(t, filepath.Join(dir, "balance"))
	overlay := `{"format":1,"file":"ai.json","records":[{"id":2,"name":"B","actions":[]},{"id":4,"name":"d","actions":[]},` +
		`{"id":5,"name":"e"},{"id":2,"name":"again","actions":[]}],"delete":["3",9]}`
	writeFile(t, filepath.Join(dir, "balance", "server", "archive", "ai.json"), overlay)
	base := []packets.AiRecord{aiRecord(1, "a"), aiRecord(2, "b"), aiRecord(3, "c")}
	merged := MergeRecords("ai.json", base,
		func(r *packets.AiRecord) string { return strconv.FormatUint(uint64(r.ID), 10) },
		func(text string, out *packets.AiRecord) *string { return ReadStrict(out, text) },
		func(*packets.AiRecord) *string { return nil }, true)
	var names []string
	for _, r := range merged {
		names = append(names, strconv.Itoa(int(r.ID))+":"+r.Name)
	}
	if got := strings.Join(names, ","); got != "1:a,2:B,4:d" {
		t.Errorf("merge: %s", got)
	}
	s, ok := GetArchiveStatus("ai.json")
	if !ok || !s.Applied || s.Mode != "records" || s.RecordsReplaced != 1 || s.RecordsAdded != 1 || s.RecordsDeleted != 1 ||
		s.Sha256 != Sha256Hex([]byte(overlay)) {
		t.Fatalf("status: %+v", s)
	}
	want := []RejectedRecord{
		{"5", `The record does not read: "actions" is missing.`},
		{"2", "This id is listed twice; only the first one was used."},
		{"9", "There is no record 9 to delete."},
	}
	if len(s.Rejected) != len(want) {
		t.Fatalf("rejection: %+v", s.Rejected)
	}
	for i := range want {
		if s.Rejected[i] != want[i] {
			t.Errorf("rejection %d: %+v, want %+v", i, s.Rejected[i], want[i])
		}
	}

	// Rejected envelopes.
	for _, c := range []struct{ text, want string }{
		{`{"format":1,"file":"ai.json","records":[],"x":1}`, `Unknown top-level key "x".`},
		{`{"format":1,"file":"other.json","records":[]}`, `file must be "ai.json", the file's own name.`},
		{`{"format":1,"file":"ai.json","records":{}}`, "records must be a list of records."},
		{`{"format":1,"file":"ai.json","records":[],"delete":[true]}`, "delete must be a list of ids."},
		{`{"format":1.5,"file":"ai.json","records":[]}`, "format must be 1."},
	} {
		writeFile(t, filepath.Join(dir, "balance", "server", "archive", "ai.json"), c.text)
		if _, ok := ReadRecordsOverlay("ai.json", true); ok {
			t.Errorf("%s accepted", c.text)
		}
		if s, _ := GetArchiveStatus("ai.json"); s.Error != c.want || s.Mode != "records" || s.Applied {
			t.Errorf("%s: %+v", c.text, s)
		}
	}
	writeFile(t, filepath.Join(dir, "balance", "server", "archive", "gacha.json"), `{"format":1,"file":"gacha.json","records":[],"delete":[]}`)
	if _, ok := ReadRecordsOverlay("gacha.json", false); ok {
		t.Error("delete accepted")
	} else if s, _ := GetArchiveStatus("gacha.json"); s.Error != "gacha.json takes no delete list." {
		t.Errorf("delete: %+v", s)
	}
}

func TestArchiveFileOverlay(t *testing.T) {
	dir := t.TempDir()
	resetForge(t, filepath.Join(dir, "balance"))
	if _, ok := ReadFileOverlay("boss_drops.json"); ok {
		t.Error("missing override read")
	}
	text := `{"chance_by_line_rarity":[0,1,2,3,4,5,6,7,8]}`
	writeFile(t, filepath.Join(dir, "balance", "server", "archive", "boss_drops.json"), text)
	o, ok := ReadFileOverlay("boss_drops.json")
	if !ok || string(o.Bytes) != text || o.Sha256 != Sha256Hex([]byte(text)) {
		t.Fatal("reading the override")
	}
	if why, missing := MissingTopKey(o.Bytes, []string{"chance_by_line_rarity", "drop_merit_percent"}); !missing ||
		why != `The file has no "drop_merit_percent".` {
		t.Errorf("missing key: %q", why)
	}
	if why, _ := MissingTopKey([]byte(`[1]`), []string{"a"}); why != "The file must be a JSON object." {
		t.Errorf("array: %q", why)
	}
	if why, _ := MissingTopKey([]byte(`{"a":1,}`), []string{"a"}); why != "The file is not valid JSON: * Line 1, Column 8\n  Missing '}' or object member name" {
		t.Errorf("invalid JSON: %q", why)
	}
	RecordFileOverlay("boss_drops.json", o.Sha256, true, "")
	if s, _ := GetArchiveStatus("boss_drops.json"); !s.Applied || s.Mode != "file" {
		t.Errorf("applied: %+v", s)
	}
	RecordFileOverlay("boss_drops.json", o.Sha256, false, "nope")
	if s, _ := GetArchiveStatus("boss_drops.json"); s.Applied || s.Error != "nope" || s.Sha256 != o.Sha256 {
		t.Errorf("rejected: %+v", s)
	}
}

func TestReadStrictAndPlainReadError(t *testing.T) {
	var drop packets.TreasureDrop
	if why := ReadStrict(&drop, `{"target_type":1,"weight":2,"amount":3}`); why == nil || *why != `"target_id" is missing.` {
		t.Errorf("missing member: %v", why)
	}
	var mimic packets.RandomMimicChests
	if why := ReadStrict(&mimic, `{"chance":1,"monsters":[{"id":1}]}`); why == nil || *why != `"name" is missing.` {
		t.Errorf("nested missing member: %v", why)
	}
	if why := ReadStrict(&drop, `{"target_type":1,"weight":2,"amount":3,"target_id":"x","zz":1}`); why == nil ||
		*why != `"zz" is not a field it takes.` {
		t.Errorf("unknown member: %v", why)
	}
	if why := ReadStrict(&drop, `{"target_type":1,"weight":2,"amount":3,"target_id":"x"} x`); why == nil ||
		!strings.HasPrefix(*why, "syntax_error near ") {
		t.Errorf("trailing text: %v", why)
	}
	var drops []packets.TreasureDrop
	if why := ReadStrictSlice(&drops, `[{"target_type":1,"weight":2,"amount":3,"target_id":"x"},{"weight":1}]`); why == nil ||
		*why != `"target_type" is missing.` {
		t.Errorf("vector: %v", why)
	}
	// archivePlainReadError finds the name again for the archivers' reads.
	err := packetsMissingKey(t, `{"id":1,"name":"a"}`)
	if got := archivePlainReadError(err, []byte(`{"id":1,"name":"a"}`)); got != `"actions" is missing.` {
		t.Errorf("archive hook: %q", got)
	}
}

func packetsMissingKey(t *testing.T, text string) error {
	t.Helper()
	var ai packets.AiRecord
	err := packets.UnmarshalWith([]byte(text), &ai, kStrictOpts)
	if err == nil {
		t.Fatal("read accepted")
	}
	return err
}
