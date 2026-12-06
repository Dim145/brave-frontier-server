package workshop

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/mission"
	"bfserver/internal/overlay"
)

// bootPlaces runs a real startup on the oracle data and the overlay of o: the cache, the unit
// and mission archives (hand-made fights included), then X9, X17 and X20.
func bootPlaces(t *testing.T, o *oracleWorkshop) *cache.ServerCache {
	t.Helper()
	forge.ResetClientUnitsForTest()
	c := cache.New()
	if err := c.Setup(o.cf.Server(), cache.Options{BaseDir: o.dir, Log: quiet, Forge: forge.CacheHooks(),
		Now: func() time.Time { return cachetest.OracleBoot }}); err != nil {
		t.Fatal(err)
	}
	cache.SetInstance(c)
	opts := archive.Options{BaseDir: o.dir, Forge: forge.ArchiveHooks(), Log: quiet}
	archive.UnitArchiverInstance().Setup(o.cf.Server(), opts)
	mctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	archive.MissionArchiverInstance().Setup(mctx, o.cf.Server(), c, opts)
	forge.FinishMstLoads()
	return c
}

// TestPlacesLikeBoot (batch AT7b): on the oracle data, an area, a dungeon and two missions
// created by the workshop as on its pages: the area and its uploaded plate, the dungeon (uploaded
// banner, game background, open on Saturday and Sunday through X6), one mission with a fight
// copied from 100660, another with the fight of 100661 recomposed by the wave editor (two waves).
// Each one validated as ready (with the places it requires), an item unknown to the client
// rejected as a reward (E41); the preview (two client tables, their weight, the warning), the
// publication in one go. Then a real startup: X20 taken, the tile and the dungeon in the Vortex
// on the intended days, the client tables announced by MstVersions under the name of
// server/client_places.json, their parts decrypted with the rows in clear, the fights served,
// PermitPlace of a player. Skips without the data.
func TestPlacesLikeBoot(t *testing.T) {
	o := newOracleWorkshop(t, nil)
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.ResetClientUnitsForTest()
		cache.SetInstance(prev)
		gmeboot.SetDirs("", "")
	})
	forge.SetClientArchiveRoot(filepath.Join(o.dir, "archive"))
	bootPlaces(t, o) // the server in service: fight archive, today's tables
	s := o.s

	// The area, its uploaded plate.
	plate := pngOf(t, 640, 224, 77)
	zf, err := s.NewForm(ctx, "zone", "100001")
	if err != nil || zf.Get("id") != "197000" {
		t.Fatalf("new area: %v %v", zf, err)
	}
	zf["name"], zf["order"], zf["parent"] = "Atelier Zone", "50000", "0"
	zone, err := s.CreateWithFiles(ctx, o.actor, "zone", zf, map[string][]byte{"plate": plate})
	if err != nil {
		t.Fatal(err)
	}
	// The dungeon, its uploaded banner, the template's background, Saturday and Sunday.
	banner := pngOf(t, 640, 224, 78)
	df, err := s.NewFormWith(ctx, "dungeon", "100660", Form{"zone": "197000"})
	if err != nil || df.Get("id") != "970000" || df.Get("background") != "dungeon_battle_100800.jpg" {
		t.Fatalf("new dungeon: %v %v", df, err)
	}
	df["name"], df["description"], df["days"] = "Atelier Dungeon", "An atelier dungeon.", "sat,sun"
	dun, err := s.CreateWithFiles(ctx, o.actor, "dungeon", df, map[string][]byte{"banner": banner})
	if err != nil {
		t.Fatal(err)
	}
	// Two missions.
	mf, err := s.NewFormWith(ctx, "mission", "100660", Form{"dungeon": "970000"})
	if err != nil || mf.Get("id") != "970000" {
		t.Fatalf("new mission: %v %v", mf, err)
	}
	mf["name"], mf["energy"], mf["rewards"] = "Atelier Lv. 1", "5", "4:700042:1:0:0"
	if _, err := s.Create(ctx, o.actor, "mission", mf); !strings.Contains(inputField(err, "rewards"), "unknown to the client (E41)") {
		t.Fatalf("E41: %v", err)
	}
	mf["rewards"] = "8:0:1:0:0"
	m1, err := s.Create(ctx, o.actor, "mission", mf)
	if err != nil {
		t.Fatal(err)
	}
	mf2, err := s.NewFormWith(ctx, "mission", "100661", Form{"dungeon": "970000"})
	if err != nil || mf2.Get("id") != "970001" {
		t.Fatalf("second mission: %v %v", mf2, err)
	}
	mf2["name"], mf2["energy"], mf2["prerequisite"] = "Atelier Lv. 2", "6", "0"
	m2, err := s.Create(ctx, o.actor, "mission", mf2)
	if err != nil {
		t.Fatal(err)
	}
	// The wave editor on the second one: two waves, the first enemy sturdier.
	tg, err := s.MissionFightTarget(ctx, 970001)
	if err != nil || tg == nil || !tg.HasRecord || len(tg.Record.Stages) < 2 {
		t.Fatalf("editor target: %+v %v", tg, err)
	}
	rec := tg.Record
	rec.Stages = rec.Stages[:2]
	rec.Stages[0].BattleMonsters[0].Hp = 123456
	if m2, err = s.SaveMissionFight(ctx, o.actor, m2.ID, m2.Revision, rec); err != nil {
		t.Fatal(err)
	}

	// Each one ready, with the places it requires.
	for _, d := range []*Draft{zone, dun, m1, m2} {
		cur, err := s.Get(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		j, err := s.Judge(ctx, cur)
		if err != nil || j.Status != VerdictReady {
			t.Fatalf("%s %s: %+v %v", cur.Kind, cur.Ident, j, err)
		}
	}
	plan, err := s.Plan(ctx)
	if err != nil || plan.Blocked() || len(plan.ToWrite()) != 2 || plan.Kept.Any() {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	var paths []string
	for _, c := range plan.Changes {
		paths = append(paths, c.Path)
	}
	slices.Sort(paths)
	if want := []string{overlay.PathClientPlaces, "server/missions/970000.json", "server/missions/970001.json", "server/mst/area_mst.json",
		"server/mst/dungeon_mst.json", "server/mst/mission_mst.json", overlay.PathVortex}; !slices.Equal(paths, want) {
		t.Fatalf("changes: %v", paths)
	}
	var tables []string
	for _, tb := range plan.Tables {
		tables = append(tables, tb.ID)
	}
	if !slices.Equal(tables, []string{"F_DUNGEON_MST", "F_MISSION_MST"}) || !strings.Contains(en(plan.PlacesWarning()), "MB") {
		t.Fatalf("tables: %v %q", tables, plan.PlacesWarning())
	}
	// X6: the days of the new dungeon are validated with it (batch AT7b); alone, they would be
	// rejected.
	for _, c := range plan.Changes {
		if c.Path != overlay.PathVortex {
			continue
		}
		rep, err := o.ov.Validate(ctx, []overlay.Change{c})
		if err != nil || !rep.Blocked || !strings.Contains(rep.Files[0].After.Error, "is not a Vortex dungeon the server offers") {
			t.Fatalf("vortex.json alone: %+v %v", rep, err)
		}
	}
	for _, f := range plan.Report.Files {
		if f.Spec.Path == overlay.PathVortex && (f.After.Refused() || !strings.Contains(f.After.Summary.String(), "1 dungeon with chosen days")) {
			t.Fatalf("vortex.json with the dungeon: %+v", f.After)
		}
	}
	if _, err := s.Publish(ctx, o.actor, plan.Key); err != nil {
		t.Fatal(err)
	}

	// The startup.
	c := bootPlaces(t, o)
	st := forge.GetClientPlacesStatus()
	if !st.Applied || !slices.Equal(st.Dungeons, []string{"970000"}) || !slices.Equal(st.Missions, []string{"970000", "970001"}) || len(st.Tables) != 2 {
		t.Fatalf("X20: %+v", st)
	}
	if vs := forge.GetVortexStatus(); !vs.Applied || vs.Dungeons != 1 {
		t.Fatalf("X6: %+v", vs)
	}
	if c.VortexHiddenAreas().Contains(197000) || !c.VortexPermits().Areas.Contains(197000) {
		t.Fatal("tile 197000 is not in the Vortex")
	}
	if c.VortexPermits().Dungeons.Contains(970000) || !c.VortexDayPermits(5).Dungeons.Contains(970000) ||
		!c.VortexDayPermits(6).Dungeons.Contains(970000) || c.VortexDayPermits(0).Dungeons.Contains(970000) {
		t.Fatal("970000 is not open on Saturday and Sunday only")
	}
	battles := map[int32]int32{}
	for _, m := range c.MissionMst() {
		battles[int32(m.ID)] = int32(m.BattleCount)
	}
	if battles[970000] != 3 || battles[970001] != 2 {
		t.Fatalf("69vnphig: %d %d", battles[970000], battles[970001])
	}
	// The fights served: the copy of the template, and the one from the editor.
	arch := archive.MissionArchiverInstance()
	for _, id := range []uint32{970000, 970001} {
		if !arch.OverlayServes(id) {
			t.Fatalf("battle of %d not served", id)
		}
	}
	if got, ok := arch.Lookup(970001); !ok || len(got.Stages) != 2 || got.Stages[0].BattleMonsters[0].Hp != 123456 || got.Name != "Atelier Lv. 2" {
		t.Fatalf("editor battle: %+v", got)
	}
	// The client tables: announced under the name of server/client_places.json, rows in clear at
	// the end.
	gmeboot.SetDirs(filepath.Join(o.dir, "game_content"), o.dir)
	announced := 0
	for _, r := range gmeboot.MstVersions() {
		for _, tb := range st.Tables {
			if r.ID == tb.ID && int32(r.Version) == tb.Version {
				announced++
			}
		}
	}
	if announced != 2 || st.Tables[0].Source != forge.PathClientPlaces || forge.ClientPartSource(st.Tables[1].PartName(st.Tables[1].FileCount)) != forge.PathClientPlaces {
		t.Fatalf("MstVersions: %d; source %q", announced, st.Tables[0].Source)
	}
	if r := clientRow(t, "F_MISSION_MST", "y1hZzE74", "j28VNcUW", "970001"); r == nil || r["0iAIR2LP"] != "Atelier Lv. 2" || r["69vnphig"] != "2" ||
		r["MHx05sXt"] != "970000" || r["VjCY7rX4"] != "197000" || r["A8DEK5ob"] != "6" {
		t.Fatalf("F_MISSION_MST: %v", r)
	}
	if r := clientRow(t, "F_DUNGEON_MST", "w5W8RPSG", "MHx05sXt", "970000"); r == nil || r["bWsLFP96"] != "Atelier Dungeon" ||
		r["21VKZo0E"] != dun.Form.Get("banner") || r["L8iA9M6c"] != "dungeon_battle_100800.jpg" {
		t.Fatalf("F_DUNGEON_MST: %v", r)
	}
	// The published files.
	for _, rel := range []string{"dungeon/" + zone.Form.Get("plate"), "dungeon/" + dun.Form.Get("banner")} {
		if _, err := os.Stat(filepath.Join(ContentRoot(o.balance), "content", filepath.FromSlash(rel))); err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
	}
	// PermitPlace of a player: the tile (allowed even for a dungeon of the rotation; the dungeon
	// and its missions, on Saturday and Sunday only, are seen above).
	d := testDB(t)
	who := gme.UserIdentity{GumiUserID: "g-at7b", UserID: "u-at7b"}
	if _, err := d.Exec(ctx, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, zel, karma, gems) VALUES ($1, $2, '', 'Test', 1, 0, 0, 0);",
		who.UserID, who.GumiUserID); err != nil {
		t.Fatal(err)
	}
	permit, err := mission.BuildPermitPlace(ctx, d, who)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`{"VjCY7rX4":"197000"}`} {
		if !strings.Contains(permit, want) {
			t.Errorf("PermitPlace without %s", want)
		}
	}
	// The X20 file as the workshop writes it.
	b, _, _ := o.ov.ReadFile(overlay.PathClientPlaces)
	var file struct{ Dungeons, Missions []string }
	if json.Unmarshal(b, &file) != nil || !slices.Equal(file.Missions, []string{"970000", "970001"}) {
		t.Fatalf("client_places.json: %s", b)
	}
}
