package workshop

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/content"
	"bfserver/internal/forge"
)

// clientRow returns the row with key (col = id) of a table published to the client, searched in
// all its parts (nil: absent).
func clientRow(t *testing.T, tableID, aesKey, col, id string) map[string]string {
	t.Helper()
	for _, tb := range forge.ClientUnitTables() {
		if tb.ID != tableID {
			continue
		}
		for i := int32(1); i <= tb.FileCount; i++ {
			data, file, ok := forge.ClientUnitPart(tb.PartName(i))
			if !ok {
				t.Fatalf("%s: part %d missing", tb.ID, i)
			}
			if file != "" {
				b, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				data = b
			}
			rows, err := forge.DecodeClientPart(data, aesKey)
			if err != nil {
				t.Fatalf("%s: part %d: %v", tb.ID, i, err)
			}
			for _, raw := range rows {
				var r map[string]string
				if json.Unmarshal(raw, &r) == nil && r[col] == id {
					return r
				}
			}
		}
	}
	return nil
}

// TestUnitLikeBoot (batch AT5): on the oracle's data, a unit that is a variant of the Omni 10017
// (Ignis Halcyon Vargas) created in the workshop: id proposed by the convention (910011, Fire),
// its Brave Burst copied and modified (id 910011, numbers changed), its SBB and its leader skill
// from the game, its SP enhancements taken from the template, an evolution to 10011; its eight
// files copied from the template in one click (template's frames kept); validated as ready (X9
// and X10), published. Then a real startup: the row is in the cache's unit_mst, the published
// client tables carry its rows (unit, animations, texts, copied Brave Burst, its levels, SP
// enhancements, evolution), the archive record gives it (FromArchivedUnit) and the client knows
// it (E24), the eight files are served. Skips without the data.
func TestUnitLikeBoot(t *testing.T) {
	o := newOracleWorkshop(t, nil)
	s := o.s
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.ResetClientUnitsForTest()
		cache.SetInstance(prev)
		archive.UnitArchiverInstance().Setup(o.cf.Server(), archive.Options{BaseDir: o.dir, Log: quiet})
	})
	forge.SetClientArchiveRoot(filepath.Join(o.dir, "archive"))

	form, err := s.NewForm(ctx, "unit", "10017")
	if err != nil || form.Get("id") != "910011" || form.Get("rarity") != "8" || form.Get("bb") != "10017" || form.Get("sbb") != "110017" ||
		form.Get("leader") != "160" || form.Get("frame_sheet") == "" || form.Get("bb_levels") == "" {
		t.Fatalf("new unit: %v %v", form, err)
	}
	form["name"], form["atk_max"] = "Atelier Vargas", "9999"
	form["bb_copy"], form["bb_name"], form["bb_description"] = "copy", "Atelier Break", "A Brave Burst of the workshop"
	form["bb_levels"] = strings.Replace(form["bb_levels"], "250,100", "900,100", 1)
	form["evo_to"], form["evo_to_zel"], form["evo_to_materials"] = "10011", "1000", "10130, 10130"
	d, err := s.Create(ctx, o.actor, "unit", form)
	if err != nil {
		t.Fatal(err)
	}
	if d.Verdict != VerdictIncomplete {
		t.Fatalf("without files: %s %s", d.Verdict, d.VerdictText)
	}
	n, err := s.CopyModelFiles(ctx, o.actor, d.ID)
	if err != nil || n != 6 {
		t.Fatalf("copy of the template files: %d %v", n, err)
	}
	if d, err = s.Get(ctx, d.ID); err != nil || d.Verdict != VerdictReady || d.Form.Get("frame_sheet") != form.Get("frame_sheet") {
		t.Fatalf("judged: %s %s (%v)", d.Verdict, d.VerdictText, err)
	}
	for _, what := range []string{"idle", "atk", "move", PreviewIllustration} {
		if b, err := s.UnitPreview(ctx, d.ID, what); err != nil || !bytes.HasPrefix(b, pngMagic) {
			t.Fatalf("preview %s: %v", what, err)
		}
	}
	plan, err := s.Plan(ctx)
	if err != nil || plan.Blocked() || len(plan.ToWrite()) != 8 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	tables := map[string]bool{}
	for _, tb := range plan.Tables {
		tables[tb.ID] = true
	}
	for _, id := range []string{"F_UNIT_MST", "F_UNIT_CGS_MST", "F_UNIT_COMMENT_MST", "F_SKILL_MST", "F_SKILL_LEVEL_MST", "F_UNIT_FE_SKILL_MST",
		"F_UNIT_FE_CATEGORY_MST", "F_UNIT_EVO_MST"} {
		if !tables[id] {
			t.Fatalf("plan: %s does not change (%+v)", id, plan.Tables)
		}
	}
	if _, err := s.Publish(ctx, o.actor, plan.Key); err != nil {
		t.Fatal(err)
	}

	// The startup.
	c := cache.New()
	if err := c.Setup(o.cf.Server(), cache.Options{BaseDir: o.dir, Log: quiet, Forge: forge.CacheHooks(),
		Now: func() time.Time { return cachetest.OracleBoot }}); err != nil {
		t.Fatal(err)
	}
	forge.FinishMstLoads()
	found := false
	for _, u := range c.UnitMst() {
		if int32(u.ID) == 910011 {
			found = u.UnitName == "Atelier Vargas" && int32(u.SkillID) == 910011 && int32(u.ExtraSkillID) == 110017 &&
				int32(u.MaxAtk) == 9999 && u.AnimCgg == "unit_cgg_910011.csv"
		}
	}
	if !found {
		t.Fatal("unit 910011 is not in the cache's unit_mst, or not as published")
	}
	st := forge.GetClientUnitsStatus()
	if !st.Applied || !slices.Contains(st.Units, "910011") || st.Archive != 1 || st.Added != 1 || st.EvoLeft != 0 {
		t.Fatalf("X9 report: %+v", st)
	}
	for _, c := range []struct{ table, key, col, id, check, want string }{
		{"F_UNIT_MST", "7nL1WTUb", "pn16CNah", "910011", "utP1c0CD", "Atelier Vargas"},
		{"F_UNIT_CGS_MST", "Y7ezNyn2", "pn16CNah", "910011", "Kn51uR4Y", "1:unit_idle_cgs_910011.csv|2:unit_move_cgs_910011.csv|3:unit_atk_cgs_910011.csv|4:unit_atk_cgs_910011.csv"},
		{"F_SKILL_MST", "JA03wvHG", "nj9Lw7mV", "910011", "0nxpBDz2", "Atelier Break"},
		{"F_UNIT_EVO_MST", "R9IryC5v", "74VFwuTd", "10011", "pn16CNah", "910011"},
	} {
		r := clientRow(t, c.table, c.key, c.col, c.id)
		if r == nil || r[c.check] != c.want {
			t.Fatalf("%s %s: %v", c.table, c.id, r)
		}
	}
	if r := clientRow(t, "F_SKILL_LEVEL_MST", "rF97pVdT", "nj9Lw7mV", "910011"); r == nil || !strings.HasPrefix(r["Kn51uR4Y"], "1:2500:900,100") {
		t.Fatalf("F_SKILL_LEVEL_MST: %v", r)
	}
	if r := clientRow(t, "F_UNIT_COMMENT_MST", "Apc5eIw6", "pn16CNah", "910011"); r == nil {
		t.Fatal("F_UNIT_COMMENT_MST without the unit's row")
	}
	if r := clientRow(t, "F_UNIT_FE_SKILL_MST", "dc0jxn8u", "pn16CNah", "910011"); r == nil {
		t.Fatal("F_UNIT_FE_SKILL_MST without the unit's SP enhancements")
	}

	// The archive record: the unit can be given, and the client knows it (E24).
	a := archive.UnitArchiverInstance()
	a.Setup(o.cf.Server(), archive.Options{BaseDir: o.dir, Forge: forge.ArchiveHooks(), Log: quiet})
	unit, ok := archive.FromArchivedUnit(910011, 1)
	if !ok || uint32(unit.UnitID) != 910011 || unit.BaseHp == 0 || forge.ClientLacksUnit(910011) {
		t.Fatalf("gift: %v %+v", ok, unit)
	}

	// The served files.
	roots, added := ContentRoots([]string{o.gameRoot}, o.balance)
	if !added {
		t.Fatal("workshop root not added")
	}
	cs, err := content.New(roots, quiet)
	if err != nil {
		t.Fatal(err)
	}
	model, _ := os.ReadFile(filepath.Join(o.gameRoot, "content", "unit", "img", "unit_anime_10017.png"))
	for _, p := range []string{"unit/img/unit_anime_910011.png", "unit/img/unit_ills_full_910011.png", "unit/img/unit_ills_battle_910011.png",
		"unit/img/unit_ills_thum_910011.png", "unit/cgg/unit_cgg_910011.csv", "unit/cgs/unit_idle_cgs_910011.csv",
		"unit/cgs/unit_move_cgs_910011.csv", "unit/cgs/unit_atk_cgs_910011.csv"} {
		rec := httptest.NewRecorder()
		cs.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/content/"+p, nil))
		if rec.Code != http.StatusOK || (strings.HasSuffix(p, "anime_910011.png") && !bytes.Equal(rec.Body.Bytes(), model)) {
			t.Fatalf("%s: %d", p, rec.Code)
		}
	}
}
