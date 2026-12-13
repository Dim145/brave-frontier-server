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

// Extension X37: the Merit Shop offers that the server sells and the client's table lacks.

// ctOffer returns an achievement_trade_mst row, with the thirteen columns of the real ones.
func ctOffer(id, name, price, reward string) map[string]string {
	return map[string]string{"Mdgsh04u": id, "hQ1SJZU9": name, "qp37xTDh": "", "3EWLm0sA": price, "np4K1xtq": "", "HSRhkf70": "",
		"sqL73JYw": "0", "a0d2suLZ": "999", "qBAb07rh": reward, "9Hau45Jj": "1", "S8rdp9zk": "1",
		"qA7M9EjP": "2020-01-01 00:00:00", "SzV0Nps7": "2037-12-31 23:59:59"}
}

// newCTFixture is the X9 fixture plus the Merit Shop: the server sells 100 and 200; the
// client's F_ACHIEVEMENT_TRADE_MST (version 432, two parts) has 100, then 200 and 300.
func newCTFixture(t *testing.T) *cuFixture {
	t.Helper()
	f := newCUFixture(t)
	a, b := ctOffer("100", "Blaze Lance", "50", "6:18830:1:1:0"), ctOffer("200", "Alternate Art: Shion", "5000", "15:61097:1:0:0")
	f.write(filepath.Join(f.mst, "achievement_trade_mst.json"), map[string]cuRows{"82CcMZhp": {a, b}})
	parts := []cuRows{{a}, {b, ctOffer("300", "Pumburkiny", "50", "6:18830:1:1:0")}}
	for i, part := range parts {
		name := mstPartFileName(432, "qJBsPw38", int32(i+1), 2)
		f.write(filepath.Join(f.assets, "mst", name), cuEncryptPart(cuRaw(part), "zGcIk58e"))
	}
	raw, err := os.ReadFile(filepath.Join(f.mst, "version_info_mst.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vi map[string]cuRows
	if err := json.Unmarshal(raw, &vi); err != nil {
		t.Fatal(err)
	}
	vi["w"] = append(vi["w"], map[string]string{"moWQ30GH": "F_ACHIEVEMENT_TRADE_MST", "e3QNsuZ8": "", "d2RFtP8T": "432",
		"H6k1LIxC": "2", "5kbnkTp0": "3"})
	f.write(filepath.Join(f.mst, "version_info_mst.json"), vi)
	return f
}

// writeTrades writes the override server/mst/achievement_trade_mst.json (rows mode).
func (f *cuFixture) writeTrades(rows cuRows) {
	f.write(filepath.Join(f.balance, filepath.FromSlash(PathClientTrades)),
		map[string]any{"format": 1, "table": ClientTradesTable, "key": []string{"Mdgsh04u"}, "rows": rows})
}

func ctStart(t *testing.T, f *cuFixture) {
	t.Helper()
	resetForge(t, f.balance)
	ResetClientUnitsForTest()
	t.Cleanup(ResetClientUnitsForTest)
	SetClientAssetRoots([]string{f.assets})
	t.Cleanup(func() { SetClientAssetRoots(nil) })
}

// TestClientTradesPublished checks the override merged at startup: the two offers the client
// lacks are added at the end of the last part (the one it knows, replaced, is not), the table
// is announced and served, and the dry-run verdict on the merged text gives the same version.
func TestClientTradesPublished(t *testing.T) {
	f := newCTFixture(t)
	ctStart(t, f)
	honoka := ctOffer("99700050", "Alternate Art: Honoka & Hisa", "10000", "15:830558:1:0:0")
	michele := ctOffer("99700026", "Alternate Art: Michele", "5000", "15:10256:1:0:0")
	f.writeTrades(cuRows{ctOffer("100", "Blaze Lance", "75", "6:18830:1:1:0"), honoka, michele})

	h := CacheHooks()
	h.MergedMstText(f.mst, "dungeon_mst.json")
	if GetClientTradesStatus().Present || ClientUnitTables() != nil {
		t.Fatal("read when loading another table")
	}
	text, ok := h.MergedMstText(f.mst, ClientTradesTable)
	if !ok {
		st, _ := GetMstStatus(ClientTradesTable)
		t.Fatalf("override not merged: %+v", st)
	}
	st := GetClientTradesStatus()
	if !st.Present || !st.Applied || st.Error != "" || !slices.Equal(st.Offers, []string{"99700050", "99700026"}) {
		t.Fatalf("status: %+v", st)
	}
	all := ClientUnitTables()
	if len(all) != 1 {
		t.Fatalf("published tables: %+v", all)
	}
	tbl := all[0]
	if tbl.ID != "F_ACHIEVEMENT_TRADE_MST" || tbl.Base != 432 || tbl.FileCount != 2 || tbl.RecordNum != 5 || tbl.Added != 2 ||
		tbl.Version < 1000000 || tbl.FileKey != "qJBsPw38" || tbl.Source != PathClientTrades || st.Table != tbl {
		t.Fatalf("F_ACHIEVEMENT_TRADE_MST: %+v", tbl)
	}
	if ClientPartSource(tbl.PartName(2)) != PathClientTrades {
		t.Fatalf("source of the last part: %q", ClientPartSource(tbl.PartName(2)))
	}
	if _, file, ok := ClientUnitPart(tbl.PartName(1)); !ok || file != filepath.Join(f.assets, "mst", "Ver432_qJBsPw38_1.dat") {
		t.Fatalf("part 1: %v %q", ok, file)
	}
	data, file, ok := ClientUnitPart(tbl.PartName(2))
	if !ok || file != "" {
		t.Fatalf("part 2: %v %q", ok, file)
	}
	rows := cpRowsOf(t, data, "zGcIk58e")
	var ids []string
	for _, r := range rows {
		ids = append(ids, r["Mdgsh04u"])
	}
	if !slices.Equal(ids, []string{"200", "300", "99700050", "99700026"}) || !maps.Equal(rows[2], honoka) || !maps.Equal(rows[3], michele) {
		t.Fatalf("last part: %v", rows)
	}
	v := ValidateClientTrades(text, f.mst, []string{f.assets}, f.balance)
	if v.Error != "" || !slices.Equal(v.Offers, st.Offers) || v.Table.Version != tbl.Version || v.Table.Added != 2 {
		t.Fatalf("dry run: %+v", v)
	}
	// Loaded once: a second load changes nothing.
	h.MergedMstText(f.mst, ClientTradesTable)
	if got := ClientUnitTables(); len(got) != 1 || got[0].Version != tbl.Version {
		t.Fatalf("second load: %+v", got)
	}
}

// TestClientTradesNothing checks the previous path: without an override nothing is read; an
// override whose offers the client all knows publishes nothing.
func TestClientTradesNothing(t *testing.T) {
	f := newCTFixture(t)
	ctStart(t, f)
	h := CacheHooks()
	h.MergedMstText(f.mst, ClientTradesTable)
	if st := GetClientTradesStatus(); st.Present || st.Applied || ClientUnitTables() != nil {
		t.Fatalf("without an override: %+v", st)
	}

	f = newCTFixture(t)
	ctStart(t, f)
	f.writeTrades(cuRows{ctOffer("300", "Pumburkiny", "60", "6:18830:1:1:0")})
	text, ok := CacheHooks().MergedMstText(f.mst, ClientTradesTable)
	st := GetClientTradesStatus()
	if !ok || !st.Present || !st.Applied || len(st.Offers) != 0 || ClientUnitTables() != nil {
		t.Fatalf("offers known to the client: %+v", st)
	}
	if v := ValidateClientTrades(text, f.mst, []string{f.assets}, f.balance); v.Error != "" || len(v.Offers) != 0 {
		t.Fatalf("dry run: %+v", v)
	}
}

// TestClientTradesRefused checks the refusals: a table published by hand, a client table
// that cannot be found. The server still sells the offers (the merge stands); nothing is
// published.
func TestClientTradesRefused(t *testing.T) {
	cases := []struct {
		name  string
		setup func(f *cuFixture)
		want  string
	}{
		{"manual publication", func(f *cuFixture) {
			f.write(filepath.Join(f.balance, "content", "F_ACHIEVEMENT_TRADE_MST", "manifest.json"), map[string]any{})
		}, "manifest.json already publishes F_ACHIEVEMENT_TRADE_MST"},
		{"client part missing", func(f *cuFixture) {
			if err := os.Remove(filepath.Join(f.assets, "mst", "Ver432_qJBsPw38_2.dat")); err != nil {
				t.Fatal(err)
			}
		}, "mst/Ver432_qJBsPw38_2.dat is not in the game content"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newCTFixture(t)
			ctStart(t, f)
			f.writeTrades(cuRows{ctOffer("99700026", "Alternate Art: Michele", "5000", "15:10256:1:0:0")})
			c.setup(f)
			if _, ok := CacheHooks().MergedMstText(f.mst, ClientTradesTable); !ok {
				t.Fatal("the merge itself must stand")
			}
			st := GetClientTradesStatus()
			if !st.Present || st.Applied || !strings.Contains(st.Error, c.want) || ClientUnitTables() != nil {
				t.Fatalf("status: %+v", st)
			}
		})
	}
}
