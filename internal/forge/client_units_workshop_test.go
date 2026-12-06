package forge

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// cuWorkshopItems is a workshop file (extension X17) that publishes only one item: 700003,
// a sphere added to the server's item_mst (no units).
func cuWorkshopItems() map[string]any {
	return map[string]any{"format": 1, "items": []string{"700003"},
		"rows": map[string]cuRows{"item_mst.json": {cuItemRow("700003", nil)}}}
}

// bootPair runs a startup with server/client_units.json (main, nil: absent) and
// server/client_units_workshop.json (workshop, nil: absent).
func bootPair(t *testing.T, f *cuFixture, main, workshop any) ClientUnitsStatus {
	t.Helper()
	resetForge(t, f.balance)
	ResetClientUnitsForTest()
	t.Cleanup(ResetClientUnitsForTest)
	SetClientAssetRoots([]string{f.assets})
	for p, v := range map[string]any{PathClientUnits: main, PathClientUnitsWorkshop: workshop} {
		path := filepath.Join(f.balance, filepath.FromSlash(p))
		if v == nil {
			_ = os.Remove(path)
			continue
		}
		f.write(path, v)
	}
	LoadClientUnitsAtBoot(f.mst)
	return GetClientUnitsStatus()
}

// TestClientUnitsWorkshopTogether (extension X17) checks that the two files are validated
// as one: the units of the first and the item of the second are published together, with
// the versions of the single file that would carry everything; the item enters the
// server's item_mst.
func TestClientUnitsWorkshopTogether(t *testing.T) {
	f := cuItemFixture(t, true)
	one := cuValidFile()
	one["items"] = []string{"700003"}
	one["rows"].(map[string]cuRows)["item_mst.json"] = cuRows{cuItemRow("700003", nil)}
	single := bootPair(t, f, one, nil)
	if !single.Applied || single.Workshop {
		t.Fatalf("single file: %+v", single)
	}

	st := bootPair(t, f, cuValidFile(), cuWorkshopItems())
	if !st.Present || !st.Applied || st.Error != "" || !st.Workshop || st.WorkshopSha256 == "" || st.Sha256 == "" ||
		len(st.Units) != 1 || len(st.Items) != 1 || st.ItemsAdded != 1 || st.Rows != 7 {
		t.Fatalf("two files: %+v", st)
	}
	if !reflect.DeepEqual(cuTableByID(st.Tables), cuTableByID(single.Tables)) {
		t.Fatalf("published tables:\n%+v\nsingle file:\n%+v", st.Tables, single.Tables)
	}
	text, ok := clientUnitsMergedText(f.mst, "item_mst.json", "", false)
	if !ok || !strings.Contains(text, `"kixHbe54":"700003"`) {
		t.Fatalf("item_mst merged: %v %s", ok, text)
	}
	if !ClientUnitPublished("750257") {
		t.Fatal("750257 must stay published")
	}
	// The dry-run verdict matches startup.
	v := ValidateClientUnitsFiles(cuJSON(t, cuValidFile()), true, cuJSON(t, cuWorkshopItems()), true, f.src())
	if v.Error != "" || !reflect.DeepEqual(cuTableByID(v.Tables), cuTableByID(st.Tables)) || len(v.Items) != 1 {
		t.Fatalf("verdict: %+v", v)
	}

	// The workshop file alone: its items, without a unit (units may be missing from it).
	st = bootPair(t, f, nil, cuWorkshopItems())
	tables := cuTableByID(st.Tables)
	if !st.Applied || !st.Workshop || st.Sha256 != "" || len(st.Units) != 0 || len(st.Tables) != 1 || tables["F_ITEM_MST"].Added != 1 {
		t.Fatalf("workshop alone: %+v", st)
	}
	if ClientUnitPublished("750257") {
		t.Fatal("without client_units.json, 750257 is not published")
	}
}

// TestClientUnitsWorkshopRefused (extension X17) checks that an id in both files gets the
// whole rejected (nothing is published, no table changes); the rejections say which file;
// the workshop file names at least one unit or one item.
func TestClientUnitsWorkshopRefused(t *testing.T) {
	f := cuItemFixture(t, true)
	withUnit := cuWorkshopItems()
	withUnit["units"] = []string{"750257"}
	sameRow := cuWorkshopItems()
	sameRow["rows"].(map[string]cuRows)["leader_skill_mst.json"] = cuRows{{"oS3kTZ2W": "750257", "dJPf9a5v": "Wish", "qp37xTDh": "x"}}
	withArchive := cuWorkshopItems()
	withArchive["units"] = []string{"20011"}
	withArchive["archive"] = []map[string]any{cuRecord(750257, 8, 6, "750257", "1750257")}
	mainArchive := cuArchiveFile()
	for _, c := range []struct {
		name           string
		main, workshop any
		want           string
	}{
		{"item in both", cuItemsFile(), cuWorkshopItems(), cuBothFilesText + "Item 700003 is in both files"},
		{"unit in both", cuValidFile(), withUnit, cuBothFilesText + "Unit 750257 is in both files"},
		{"row in both", cuValidFile(), sameRow, cuBothFilesText + "Row 750257 of rows.leader_skill_mst.json is in both files"},
		{"record in both", mainArchive, withArchive, cuBothFilesText + "Archive record 750257 is in both files"},
		{"neither unit nor item", cuValidFile(), map[string]any{"format": 1}, PathClientUnitsWorkshop + ": The file lists no unit and no item"},
		{"empty units", nil, map[string]any{"format": 1, "units": []string{}, "items": []string{"700003"}},
			PathClientUnitsWorkshop + ": units must be a non-empty list"},
		{"unreadable first file", map[string]any{"format": 2}, cuWorkshopItems(), PathClientUnits + ": format must be 1."},
		{"overall validation", cuValidFile(), map[string]any{"format": 1, "items": []string{"700099"}},
			cuBothFilesText + "Item 700099 is not in the server's item_mst"},
		{"workshop alone, validation", nil, map[string]any{"format": 1, "items": []string{"700099"}},
			PathClientUnitsWorkshop + ": Item 700099 is not in the server's item_mst"},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := bootPair(t, f, c.main, c.workshop)
			if !st.Present || st.Applied || !strings.HasPrefix(st.Error, c.want) || ClientUnitTables() != nil {
				t.Fatalf("status: %+v\nwant: %s", st, c.want)
			}
			if text, ok := clientUnitsMergedText(f.mst, "item_mst.json", "", false); ok || text != "" {
				t.Fatalf("item_mst should not have moved: %v %q", ok, text)
			}
			var main []byte
			if c.main != nil {
				main = cuJSON(t, c.main)
			}
			v := ValidateClientUnitsFiles(main, c.main != nil, cuJSON(t, c.workshop), true, f.src())
			if v.Error != st.Error {
				t.Fatalf("verdict %q, startup %q", v.Error, st.Error)
			}
		})
	}
}

// TestClientUnitsWorkshopAbsent (extension X17) checks that without the workshop file,
// everything is as before, byte for byte: same verdict, same rejection, same report.
func TestClientUnitsWorkshopAbsent(t *testing.T) {
	f := cuItemFixture(t, true)
	for _, file := range []map[string]any{cuValidFile(), cuItemsFile(), {"format": 1, "units": []string{}}} {
		b := cuJSON(t, file)
		if a, b := ValidateClientUnitsFiles(b, true, nil, false, f.src()), ValidateClientUnits(b, f.src()); !reflect.DeepEqual(a, b) {
			t.Fatalf("verdicts:\n%+v\n%+v", a, b)
		}
	}
	st := bootPair(t, f, cuItemsFile(), nil)
	if !st.Applied || st.Workshop || st.WorkshopSha256 != "" {
		t.Fatalf("status: %+v", st)
	}
	st = bootPair(t, f, map[string]any{"format": 1, "units": []string{}}, nil)
	if st.Applied || st.Error != "units must be a non-empty list of unit ids written as text ([\"750257\"])." {
		t.Fatalf("rejection: %+v", st)
	}
	st = bootPair(t, f, nil, nil)
	if st.Present || st.Applied || ClientUnitTables() != nil {
		t.Fatalf("no file: %+v", st)
	}
}
