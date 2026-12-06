package overlay

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestKeyedChangeCols (batch AT4b) checks the merge by a two-column key
// (town_facility_lv_mst: building and level). The next startup's table is read by its joined
// keys; a replaced row names the double key in a new file and passes the forge; the removal
// of an image row is written as the list of its values, read back as a removed key; a file
// that names another key is rejected; a one-column key writes as before.
func TestKeyedChangeCols(t *testing.T) {
	f := newFixture(t, nil)
	write(t, filepath.Join(filepath.Dir(f.root), "mst", "town_facility_lv_mst.json"), `{"d0EkJ4TB":[`+
		`{"y9ET7Aub":"1","D9wXQI2V":"1","HTVh8a65":"0","rGoJ6Ty9":"2005,2010"},`+
		`{"y9ET7Aub":"1","D9wXQI2V":"2","HTVh8a65":"1000","rGoJ6Ty9":"2025"},`+
		`{"y9ET7Aub":"2","D9wXQI2V":"1","HTVh8a65":"0","rGoJ6Ty9":"1009"}]}`)
	key := []string{"y9ET7Aub", "D9wXQI2V"}
	tbl, err := f.s.KeyedTableCols("town_facility_lv_mst.json", key)
	if err != nil || len(tbl.Rows) != 3 || !tbl.Base["1"+KeySep+"2"] || !slices.Equal(tbl.Cols, key) {
		t.Fatalf("table: %+v %v", tbl, err)
	}
	row, ok := tbl.Row("1" + KeySep + "2")
	if !ok || row.Text("rGoJ6Ty9") != "2025" || tbl.KeyOf(row) != "1"+KeySep+"2" {
		t.Fatalf("row (1, 2): %v %v", row, ok)
	}
	row = row.Clone()
	_ = row.Set("rGoJ6Ty9", "2025,900001")
	ch, err := f.s.KeyedChangeCols("town_facility_lv_mst.json", key, MstEdit{Upsert: []Row{row}, Remove: []string{"2" + KeySep + "1"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Key    []string          `json:"key"`
		Rows   []json.RawMessage `json:"rows"`
		Delete [][]string        `json:"delete"`
	}
	if err := json.Unmarshal(ch.Content, &file); err != nil || !slices.Equal(file.Key, key) || len(file.Rows) != 1 ||
		len(file.Delete) != 1 || !slices.Equal(file.Delete[0], []string{"2", "1"}) {
		t.Fatalf("change: %v %s", err, ch.Content)
	}
	rep, err := f.s.Validate(ctx, []Change{ch})
	if err != nil || rep.Blocked || rep.Files[0].After.Refused() || !strings.Contains(inEN(rep.Files[0].After.Summary), "1 row(s) replaced") {
		t.Fatalf("validation: %+v %v", rep, err)
	}
	if _, _, err := f.s.Write(ctx, f.actor, OriginWorkshop, "test", []Change{ch}); err != nil {
		t.Fatal(err)
	}
	tbl, err = f.s.KeyedTableCols("town_facility_lv_mst.json", key)
	if err != nil || len(tbl.Rows) != 2 || !tbl.Overlay["1"+KeySep+"2"] || !slices.Equal(tbl.Deleted, []string{"2" + KeySep + "1"}) {
		t.Fatalf("table read back: %+v %v", tbl, err)
	}
	if r, _ := tbl.Row("1" + KeySep + "2"); r.Text("rGoJ6Ty9") != "2025,900001" {
		t.Fatalf("row read back: %v", r)
	}
	// Returned to the image: the row and its removal leave the file.
	ch, err = f.s.KeyedChangeCols("town_facility_lv_mst.json", key, MstEdit{Revert: []string{"1" + KeySep + "2", "2" + KeySep + "1"}}, tbl.SHA)
	if err != nil || !ch.Delete {
		t.Fatalf("back to the image: %+v %v", ch, err)
	}

	// A file that names another key.
	write(t, filepath.Join(f.root, "server", "mst", "town_facility_lv_mst.json"),
		`{"format":1,"table":"town_facility_lv_mst.json","key":["y9ET7Aub"],"rows":[]}`)
	var fe *ErrForm
	if _, err := f.s.KeyedChangeCols("town_facility_lv_mst.json", key, MstEdit{Upsert: []Row{row}}, ""); !errors.As(err, &fe) ||
		!strings.Contains(inEN(fe.Why), "names the key") {
		t.Fatalf("other key: %v", err)
	}
	if _, err := f.s.KeyedTableCols("town_facility_lv_mst.json", []string{"y9ET7Aub", ""}); err == nil {
		t.Fatal("empty key column accepted")
	}
}

// TestClientUnitsMemoSeveral (batch AT4b) checks that the memo of the X9 verdict keeps several
// states. The preview of a change of client_units_workshop.json validates the current state
// and the proposed state (two validations); a second preview (the one the following write
// redoes) and the verdicts the workshop reads for the table weights (ClientUnitsVerdict) redo
// none. Thirty seconds later (memo forgotten), the preview validates again.
func TestClientUnitsMemoSeveral(t *testing.T) {
	main := `{"format":1,"units":["1"]}`
	f := newFixture(t, map[string]string{PathClientUnits: main})
	ResetClientUnitsMemoForTest()
	t.Cleanup(ResetClientUnitsMemoForTest)
	workshop := []byte(`{"format":1,"items":["900001"]}`)
	ch := Change{Path: PathClientUnitsWorkshop, Content: workshop}
	judged := func(what string, want int64, f func()) {
		t.Helper()
		before := clientUnitsJudged.Load()
		f()
		if got := clientUnitsJudged.Load() - before; got != want {
			t.Fatalf("%s: %d X9 judgement(s), want %d", what, got, want)
		}
	}
	var rep *Report
	judged("preview", 2, func() { rep, _ = f.s.Validate(ctx, []Change{ch}) })
	if rep == nil || len(rep.Files) != 2 {
		t.Fatalf("report: %+v", rep)
	}
	judged("second preview", 0, func() { _, _ = f.s.Validate(ctx, []Change{ch}) })
	judged("table weights", 0, func() {
		f.s.ClientUnitsVerdict([]byte(main), true, nil, false)
		f.s.ClientUnitsVerdict([]byte(main), true, workshop, true)
	})
	ResetClientUnitsMemoForTest()
	judged("thirty seconds later", 2, func() { _, _ = f.s.Validate(ctx, []Change{ch}) })
}
