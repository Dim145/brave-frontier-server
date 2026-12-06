package workshop

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/overlay"
	"bfserver/internal/packets"
)

// jpegOf returns a w × h JPEG of a single shade.
func jpegOf(t testing.TB, w, h int, c uint8) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = c
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// Rows of the place tables, like those of the image (survey of 2026-11-21).
func areaRowOf(id, parent, name, land, plate string) map[string]any {
	var p any = parent
	if parent == "-" {
		p = nil
	}
	return map[string]any{"sHMai2ZG": p, "VjCY7rX4": id, "V84mzqoX": name, "3v1qg7Uj": "1", "9C64Qwe0": land, "XuJL4pc5": "4",
		"b5VveUd8": "area_sp.jpg", "H0UB8pqm": plate, "HSRhkf70": "0", "np4K1xtq": "", "N4XVE1uA": "0", "gq73WFmj": "", "qp37xTDh": "SP Dungeon"}
}

func dungeonRowOf(id, area, land, name, banner, bg string) map[string]string {
	return map[string]string{"MHx05sXt": id, "bWsLFP96": name, "9C64Qwe0": land, "VjCY7rX4": area, "3hPeI1RV": "0", "XuJL4pc5": "1",
		"21VKZo0E": banner, "L8iA9M6c": bg, "M2cv6dum": "", "SnNtTh51": "300", "M6C1aXfR": "300", "HSRhkf70": "0", "np4K1xtq": "",
		"sYsa10a3": "", "N4XVE1uA": "0,0", "0u1nvMeS": "99", "qp37xTDh": "MST_DUNGEONS_DUNGEON_" + id + "_DESCRIPTION"}
}

func missionRowOf(id, dungeon, area, land, name, party string) map[string]any {
	return map[string]any{"j28VNcUW": id, "0iAIR2LP": name, "9C64Qwe0": land, "VjCY7rX4": area, "MHx05sXt": dungeon, "XuJL4pc5": "1",
		"24biyLHp": "1", "69vnphig": "3", "A8DEK5ob": "25", "2hcq47Cg": "1.0", "d96tuT2E": "5200", "trA1wi9x": "1.0", "Rs7bCE3t": "0",
		"2s8NnYav": "1.0", "HTVh8a65": "0", "PKa13dH7": "1.0", "EI6HtL9A": "1.0", "32SaXjQx": "1.0", "SiYs27Cj": "", "S2ChOKo6": "",
		"wHN6nfh9": "0,0,0:0,0:0", "jeR2rN3V": "1", "Ke14gCAc": "0", "st0Ep96q": "0", "8f4NYKxb": "1:100800", "HSRhkf70": "0",
		"np4K1xtq": "", "sYsa10a3": "", "N4XVE1uA": "0,0", "L8iA9M6c": "", "3sRN9BPS": "bf015_map_wilds.mp3", "nDf28LtU": nil,
		"HeA4I2dN": "1", "1e6jxQzf": party, "PYgkvcsy": "", "qp37xTDh": "Strange creatures."}
}

// modelRecord returns the archive fight of 100660 in the fixture: three waves, a chest weight of
// 2 500 (above the cap of hand-made fights) and a script monster.
func modelRecord() packets.MissionRecord {
	monster := func(id uint32, weight uint32) packets.BattleMonster {
		return packets.BattleMonster{ID: packets.U32Int(id), Name: "Grafl", UnitID: 40061, Position: "180:302", Hp: 4900, Atk: 710,
			Def: 110, AiID: 1, ActMin: 1, ActMax: 1, Wait: 5,
			TreasureDrops: []packets.TreasureDrop{{TargetType: 4, TargetID: "20000", Weight: packets.U32Int(weight), Amount: 1},
				{TargetType: 4, TargetID: "20000", Weight: 500, Amount: 1}}}
	}
	script := []packets.BattleMonster{monster(9, 10)}
	return packets.MissionRecord{ID: 100660, Name: "Guardians of Lore Lv. 3", Exp: 5200, EnergyCost: 25,
		Stages: []packets.MissionStage{{BattleMonsters: []packets.BattleMonster{monster(1, 2500)}},
			{BattleMonsters: []packets.BattleMonster{monster(2, 100), monster(3, 100)}}, {IsBoss: true, BattleMonsters: []packets.BattleMonster{monster(4, 900)}}},
		ScriptMonsters: &script}
}

// placesFixture is kindFixture, plus the place tables of the image (areas Enhancement 100001,
// category Seasons Past 100005 and its area 800140, a story area 1; dungeons 100660, 100700,
// 800140 and 10; missions 100660, 100661, 8301401 with an imposed squad and 10), their
// banners, backgrounds and music, and the archive fight of 100660; checked: what the fight
// loader says of each validated fight ("": served).
func placesFixture(t *testing.T) (*fixture, *[]string) {
	t.Helper()
	f := kindFixture(t)
	mst := func(name, wrapper string, rows any) {
		b, err := json.Marshal(map[string]any{wrapper: rows})
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(f.dir, "mst", name), b)
	}
	mst("area_mst.json", "3SG2wX0R", []map[string]any{
		areaRowOf("100001", "0", "Enhancement", "99", "sp_quest_banner_legacy1.png"),
		areaRowOf("100005", "0", "Seasons Past", "99", "sp_quest_banner_legacy3_2.png"),
		areaRowOf("800140", "100005", "Palette of the Gods", "99", "sp_quest_banner_800140.png"),
		areaRowOf("1", "-", "Mistral", "1", "area_plate_1.png"),
		// Straylize: a tile that the unreadable name of its dungeon already hides; its banner stays
		// free for a workshop area (proof of AT6).
		areaRowOf("103610", "-", "Straylize", "99", "sp_quest_banner_teles_2.png"),
	})
	mst("dungeon_mst.json", "01pzrTCm", []map[string]string{
		dungeonRowOf("100660", "100001", "99", "Guardians of Lore", "sp_quest_banner_lithograph.png", "dungeon_battle_100800.jpg"),
		dungeonRowOf("100700", "100001", "99", "Flying Dragon", "sp_quest_banner_100700.png", "dungeon_battle_100800.jpg"),
		dungeonRowOf("800140", "800140", "99", "Palette of the Gods", "sp_quest_banner_800140.png", "dungeon_battle_800123.jpg"),
		dungeonRowOf("10", "1", "1", "Adventurer's Prairie", "", "dungeon_battle_0001.jpg"),
		dungeonRowOf("9103610", "103610", "99", "?X?g???C???C?Y", "sp_quest_banner_teles_2.png", "dungeon_battle_100800.jpg"),
	})
	mst("mission_mst.json", "oXeC1Ak9", []map[string]any{
		missionRowOf("100660", "100660", "100001", "99", "Guardians of Lore Lv. 3", "0"),
		missionRowOf("100661", "100660", "100001", "99", "Guardians of Lore Lv. 5", "0"),
		missionRowOf("8301401", "800140", "800140", "99", "The Last Judgment", ",,8301401:0,,,@1"),
		missionRowOf("10", "10", "1", "1", "Adventurer's Prairie", "0"),
	})
	for _, name := range []string{"sp_quest_banner_legacy1.png", "sp_quest_banner_legacy3_2.png", "sp_quest_banner_lithograph.png",
		"sp_quest_banner_100700.png", "sp_quest_banner_800140.png", "sp_quest_banner_monday.png", "sp_quest_banner_teles_2.png"} {
		writeFile(t, filepath.Join(f.game, "content", "dungeon", name), pngOf(t, 640, 224, 60))
	}
	writeFile(t, filepath.Join(f.game, "content", "dungeon", "dungeon_battle_100800.jpg"), jpegOf(t, 640, 440, 70))
	writeFile(t, filepath.Join(f.game, "content", "sound", "bf015_map_wilds.mp3"), []byte("ID3"))
	writeFile(t, filepath.Join(f.game, "content", "sound", "bf006_btl_boss.mp3"), []byte("ID3"))
	f.s.cfg.ArchivedMission = func(id uint32) (packets.MissionRecord, bool) {
		if id == 100660 {
			return modelRecord(), true
		}
		return packets.MissionRecord{}, false
	}
	var checked []string
	f.s.cfg.CheckFight = func(name string, text []byte, energies map[uint32]int32) string {
		var rec packets.MissionRecord
		if err := packets.UnmarshalWith(text, &rec, packets.Options{ErrorOnUnknownKeys: true, ErrorOnMissingKeys: true}); err != nil {
			return "does not parse"
		}
		why := ""
		if e, ok := energies[uint32(rec.ID)]; !ok || int64(e) != int64(rec.EnergyCost) {
			why = "energy_cost"
		} else if rec.Stages[0].BattleMonsters[0].Hp == 0 {
			why = "battle_monsters[0]: hp must be at least 1"
		}
		checked = append(checked, name+":"+why)
		return why
	}
	return f, &checked
}

// fieldsOf returns the fields in error of a rejection, sorted.
func fieldsOf(err error) []string {
	var out []string
	for _, part := range strings.Split(fieldErrors(err), " | ") {
		if name, _, ok := strings.Cut(part, ": "); ok {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// contentOf returns the content of the change of path p (nil: none).
func contentOf(changes []overlay.Change, p string) []byte {
	for _, c := range changes {
		if c.Path == p {
			return c.Content
		}
	}
	return nil
}

// TestZoneKind (batch AT7b): the form of a new area (in steps of 10, the first top-level Vortex
// tile as template), the rejections, the uploaded plate (640 × 224 required) and the published
// area_mst row.
func TestZoneKind(t *testing.T) {
	f, _ := placesFixture(t)
	form, err := f.s.NewForm(ctx, "zone", "")
	if err != nil || form.Get("id") != "197000" || form.Get("template") != "100001" || form.Get("name") != "Enhancement" ||
		form.Get("plate") != "sp_quest_banner_legacy1.png" || form.Get("order") != "4" || form.Get("parent") != "0" {
		t.Fatalf("new area: %v %v", form, err)
	}
	bad := func(field, value string) Form {
		g := form.Clone()
		g[field] = value
		return g
	}
	for _, c := range []struct {
		form Form
		want string
	}{
		{bad("id", "197005"), "id"}, {bad("id", "196990"), "id"}, {bad("template", "1"), "template"}, {bad("name", "Zoné"), "name"},
		{bad("name", "Zone ???"), "name"}, {bad("plate", "plaque.jpg"), "plate"}, {bad("plate", "ailleurs.png"), "plate"},
		{bad("parent", "100001"), "parent"}, {bad("order", "-1"), "order"},
	} {
		if _, err := f.s.Create(ctx, f.actor, "zone", c.form); !slices.Contains(fieldsOf(err), c.want) {
			t.Errorf("%s = %q: %v", c.want, c.form.Get(c.want), err)
		}
	}
	// The uploaded plate: 640 × 224 required.
	g := form.Clone()
	g["name"], g["order"] = "Atelier Zone", "50000"
	if _, err := f.s.CreateWithFiles(ctx, f.actor, "zone", g, map[string][]byte{"plate": pngOf(t, 640, 200, 1)}); inputField(err, "plate_file") == "" ||
		!strings.Contains(inputField(err, "plate_file"), "640 × 224") {
		t.Fatalf("plate too small: %v", err)
	}
	plate := pngOf(t, 640, 224, 2)
	d, err := f.s.CreateWithFiles(ctx, f.actor, "zone", g, map[string][]byte{"plate": plate})
	if err != nil {
		t.Fatal(err)
	}
	want := "sp_quest_banner_zone_197000_" + shaHex(plate)[:8] + ".png"
	if d.Form.Get("plate") != want || len(d.Files) != 1 || d.Files[0].Path != "dungeon/"+want || d.Files[0].Width != 640 {
		t.Fatalf("plate sent: %v %+v", d.Form, d.Files)
	}
	changes, err := f.s.changes(f.s.env(ctx), []*Draft{d}, map[int64]bool{d.ID: true})
	if err != nil || len(changes) != 1 {
		t.Fatalf("changes: %+v %v", changes, err)
	}
	var file struct {
		Key  []string            `json:"key"`
		Rows []map[string]string `json:"rows"`
	}
	if err := json.Unmarshal(contentOf(changes, "server/mst/area_mst.json"), &file); err != nil || len(file.Rows) != 1 {
		t.Fatalf("area_mst: %s %v", contentOf(changes, "server/mst/area_mst.json"), err)
	}
	r := file.Rows[0]
	if r["VjCY7rX4"] != "197000" || r["V84mzqoX"] != "Atelier Zone" || r["H0UB8pqm"] != want || r["XuJL4pc5"] != "50000" ||
		r["sHMai2ZG"] != "0" || r["9C64Qwe0"] != "99" || r["b5VveUd8"] != "area_sp.jpg" || len(r) != 13 {
		t.Fatalf("row: %v", r)
	}
	// A game plate under content/area/: nothing to provide.
	writeFile(t, filepath.Join(f.game, "content", "area", "sp_quest_banner_800141.png"), pngOf(t, 640, 224, 3))
	g["plate"], g["id"] = "sp_quest_banner_800141.png", "197010"
	if d2, err := f.s.Create(ctx, f.actor, "zone", g); err != nil || len(zoneKind{}.Slots(f.s.env(ctx), d2.Form)) != 0 {
		t.Fatalf("game plate under area/: %v", err)
	}
}

// TestDungeonKind (batch AT7b): the form of a new dungeon in a workshop area ("New dungeon in
// this area"), the rejections (tile hidden by duplicate banners included), the uploaded PNG
// banner and JPEG background, the published row, its days in server/vortex.json (merged with
// those of the Vortex page) and X20; the area frozen once published.
func TestDungeonKind(t *testing.T) {
	f, _ := placesFixture(t)
	zone, err := f.s.Create(ctx, f.actor, "zone", Form{"id": "197000", "template": "100001", "name": "Atelier Zone", "plate": "sp_quest_banner_teles_2.png",
		"order": "50000", "parent": "0"})
	if err != nil {
		t.Fatal(err)
	}
	form, err := f.s.NewFormWith(ctx, "dungeon", "", Form{"zone": "197000"})
	if err != nil || form.Get("id") != "970000" || form.Get("template") != "100660" || form.Get("zone") != "197000" ||
		form.Get("name") != "Guardians of Lore" || form.Get("description") != "" || form.Get("banner") != "sp_quest_banner_lithograph.png" ||
		form.Get("background") != "dungeon_battle_100800.jpg" || form.Get("days") != "" {
		t.Fatalf("new dungeon: %v %v", form, err)
	}
	bad := func(field, value string) Form {
		g := form.Clone()
		g[field] = value
		return g
	}
	for _, c := range []struct {
		form Form
		want string
	}{
		{bad("id", "970005"), "id"}, {bad("id", "979900"), "id"}, {bad("template", "10"), "template"}, {bad("zone", "100005"), "zone"},
		{bad("zone", "1"), "zone"}, {bad("zone", "197990"), "zone"}, {bad("zone", "103610"), "zone"}, {bad("name", "MST_DUNGEONS_DUNGEON_1_NAME"), "name"},
		{bad("name", "Donjon é"), "name"}, {bad("description", "MST_X"), "description"}, {bad("banner", "a.jpg"), "banner"},
		{bad("background", "fond.png"), "background"}, {bad("days", "lun"), "days"}, {bad("days", "sat,sat"), "days"},
		// Area 800140 has only one dungeon, with this banner: the new tile would be hidden.
		{bad("banner", "sp_quest_banner_800140.png"), "banner"},
	} {
		if _, err := f.s.Create(ctx, f.actor, "dungeon", c.form); !slices.Contains(fieldsOf(err), c.want) {
			t.Errorf("%s = %q: %v", c.want, c.form.Get(c.want), err)
		}
	}
	// Banner and background uploaded: PNG 640 × 224, JPEG 640 × 440.
	g := form.Clone()
	g["name"], g["description"], g["days"] = "Atelier Dungeon", "A new dungeon.", "sun,sat"
	if _, err := f.s.CreateWithFiles(ctx, f.actor, "dungeon", g, map[string][]byte{"background": pngOf(t, 640, 440, 1)}); !strings.Contains(inputField(err, "background_file"), "JPEG") {
		t.Fatalf("PNG for the background: %v", err)
	}
	if _, err := f.s.CreateWithFiles(ctx, f.actor, "dungeon", g, map[string][]byte{"background": jpegOf(t, 640, 480, 1)}); !strings.Contains(inputField(err, "background_file"), "640 × 440") {
		t.Fatalf("background too big: %v", err)
	}
	banner, bg := pngOf(t, 640, 224, 9), jpegOf(t, 640, 440, 9)
	d, err := f.s.CreateWithFiles(ctx, f.actor, "dungeon", g, map[string][]byte{"banner": banner, "background": bg})
	if err != nil {
		t.Fatal(err)
	}
	wantB, wantF := "sp_quest_banner_workshop_970000_"+shaHex(banner)[:8]+".png", "dungeon_battle_workshop_970000_"+shaHex(bg)[:8]+".jpg"
	if d.Form.Get("banner") != wantB || d.Form.Get("background") != wantF || len(d.Files) != 2 {
		t.Fatalf("files sent: %v %+v", d.Form, d.Files)
	}
	j, err := f.s.Judge(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range j.Files {
		if st.State != FileToWrite || st.Slot.W != 640 {
			t.Fatalf("file %+v", st)
		}
	}
	if pending := f.s.withRequired(f.s.env(ctx), []*Draft{zone, d}, d); !pending[zone.ID] || !pending[d.ID] {
		t.Fatalf("the area is not published with the dungeon: %v", pending)
	}
	// The Vortex page has already written the days of 100700: they stay.
	writeFile(t, filepath.Join(f.root, "server", "vortex.json"), []byte(`{"format":1,"days":{"100700":["mon"]}}`))
	all, _ := f.s.List(ctx)
	changes, err := f.s.changes(f.s.env(ctx), all, map[int64]bool{zone.ID: true, d.ID: true})
	if err != nil {
		t.Fatal(err)
	}
	var dun struct {
		Rows []map[string]string `json:"rows"`
	}
	if err := json.Unmarshal(contentOf(changes, "server/mst/dungeon_mst.json"), &dun); err != nil || len(dun.Rows) != 1 {
		t.Fatalf("dungeon_mst: %v", err)
	}
	r := dun.Rows[0]
	if r["MHx05sXt"] != "970000" || r["bWsLFP96"] != "Atelier Dungeon" || r["qp37xTDh"] != "A new dungeon." || r["VjCY7rX4"] != "197000" ||
		r["9C64Qwe0"] != "99" || r["21VKZo0E"] != wantB || r["L8iA9M6c"] != wantF || r["0u1nvMeS"] != "99" || len(r) != 17 {
		t.Fatalf("row: %v", r)
	}
	if v := string(contentOf(changes, overlay.PathVortex)); !strings.Contains(v, `"100700": [`) || !strings.Contains(v, `"970000": [`) ||
		strings.Index(v, `"sat"`) > strings.Index(v, `"sun"`) {
		t.Fatalf("vortex.json: %s", v)
	}
	if p := string(contentOf(changes, overlay.PathClientPlaces)); !strings.Contains(p, `"dungeons": [`) || !strings.Contains(p, `"970000"`) || strings.Contains(p, "missions") {
		t.Fatalf("client_places.json: %s", p)
	}
	// A game banner up to date with the C++ server without days: always open (X6 wins).
	b := newBuild()
	h := g.Clone()
	h["banner"], h["days"] = "sp_quest_banner_monday.png", ""
	if err := (dungeonKind{}).Contribute(f.s.env(ctx), h, b); err != nil || !b.vortex["970000"].always {
		t.Fatalf("Monday banner: %+v %v", b.vortex, err)
	}
	// A variant: new names, the banner and the background copied from the template in one click
	// (workshop_copy_template), checked like an upload (PNG, JPEG, dimensions).
	v := form.Clone()
	v["id"], v["name"], v["banner"], v["background"] = "970010", "Atelier Copy", "sp_quest_banner_workshop_copie.png", "dungeon_battle_workshop_copie.jpg"
	cp, err := f.s.Create(ctx, f.actor, "dungeon", v)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(enStored(cp.VerdictText), "Vortex banner") && !strings.Contains(enStored(cp.VerdictText), "client_places") {
		t.Fatalf("without files: %s %s", cp.Verdict, cp.VerdictText)
	}
	if n, err := f.s.CopyModelFiles(ctx, f.actor, cp.ID); err != nil || n != 2 {
		t.Fatalf("template copy: %d %v", n, err)
	}
	cp, _ = f.s.Get(ctx, cp.ID)
	for _, file := range cp.Files {
		if file.Width != 640 || !strings.HasPrefix(file.Source, "copy:dungeon/") {
			t.Fatalf("copied file: %+v", file)
		}
	}
	// Published: the area no longer changes.
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_drafts SET published_form = form WHERE id = $1;", d.ID); err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	moved := d.Form.Clone()
	moved["zone"] = "100001"
	if _, err := f.s.Save(ctx, f.actor, d.ID, d.Revision, moved); !slices.Contains(fieldsOf(err), "zone") {
		t.Fatalf("area changed after publication: %v", err)
	}
}

// TestMissionKind (batch AT7b): the form of a new mission in a workshop dungeon (id in its
// block), the rejections, the published row (69vnphig taken from the fight), the fight copied
// from the template (weights reduced, without script monsters, id, name, energy and gains from
// the form), kept from one save to the next, composed by the wave editor (SaveMissionFight),
// returned to the template; client_places.json keeps the places imported by hand.
func TestMissionKind(t *testing.T) {
	f, checked := placesFixture(t)
	if _, err := f.s.Create(ctx, f.actor, "zone", Form{"id": "197000", "template": "100001", "name": "Atelier Zone",
		"plate": "sp_quest_banner_teles_2.png", "order": "50000", "parent": "0"}); err != nil {
		t.Fatal(err)
	}
	dun, err := f.s.Create(ctx, f.actor, "dungeon", Form{"id": "970000", "template": "100660", "zone": "197000", "name": "Atelier Dungeon",
		"banner": "sp_quest_banner_teles_2.png", "background": "dungeon_battle_100800.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	// Outside a workshop dungeon: the first free id outside the blocks of its dungeons.
	if form, err := f.s.NewForm(ctx, "mission", ""); err != nil || form.Get("id") != "970010" || form.Get("dungeon") != "100660" {
		t.Fatalf("new mission in a game dungeon: %v %v", form, err)
	}
	form, err := f.s.NewFormWith(ctx, "mission", "", Form{"dungeon": "970000"})
	if err != nil || form.Get("id") != "970000" || form.Get("template") != "100660" || form.Get("dungeon") != "970000" ||
		form.Get("name") != "Guardians of Lore Lv. 3" || form.Get("energy") != "25" || form.Get("exp") != "5200" || form.Get("continue") != "1" ||
		form.Get("music") != "bf015_map_wilds.mp3" || form.Get("boss_music") != "" || form.Get("battle") != "" {
		t.Fatalf("new mission: %v %v", form, err)
	}
	bad := func(field, value string) Form {
		g := form.Clone()
		g[field] = value
		return g
	}
	for _, c := range []struct {
		form Form
		want string
	}{
		{bad("id", "970010"), "id"}, {bad("template", "8301401"), "template"}, {bad("template", "1"), "template"}, {bad("dungeon", "10"), "dungeon"},
		{bad("dungeon", "123"), "dungeon"}, {bad("name", "MST_X"), "name"}, {bad("difficulty", "11"), "difficulty"},
		{bad("energy", "10000"), "energy"}, {bad("zel", "100000001"), "zel"}, {bad("continue", "2"), "continue"},
		{bad("rewards", "8:0:1:0"), "rewards"}, {bad("rewards", "4:99999:1:0:0"), "rewards"},
		{bad("prerequisite", "123"), "prerequisite"}, {bad("prerequisite", "970000"), "prerequisite"}, {bad("prerequisite", "100660,100660"), "prerequisite"},
		{bad("music", "absent.mp3"), "music"}, {bad("boss_music", "x.ogg"), "boss_music"}, {bad("battle", "{}"), "battle"},
	} {
		if _, err := f.s.Create(ctx, f.actor, "mission", c.form); !slices.Contains(fieldsOf(err), c.want) {
			t.Errorf("%s = %q: %v", c.want, c.form.Get(c.want), err)
		}
	}
	g := form.Clone()
	g["name"], g["energy"], g["zel"], g["karma"], g["rewards"], g["prerequisite"] = "Atelier Lv. 1", "5", "300", "40", "8:0:1:0:0,4:20000:2:0:0", "100660"
	m1, err := f.s.Create(ctx, f.actor, "mission", g)
	if err != nil {
		t.Fatal(err)
	}
	g2 := g.Clone()
	g2["id"], g2["name"], g2["prerequisite"] = "970001", "Atelier Lv. 2", "970000"
	m2, err := f.s.Create(ctx, f.actor, "mission", g2)
	if err != nil {
		t.Fatal(err)
	}
	if pending := f.s.withRequired(f.s.env(ctx), []*Draft{dun, m1}, m1); len(pending) != 2 {
		t.Fatalf("required: %v", pending)
	}
	all, _ := f.s.List(ctx)
	pendingAll := map[int64]bool{}
	for _, d := range all {
		pendingAll[d.ID] = true
	}
	changes, err := f.s.changes(f.s.env(ctx), all, pendingAll)
	if err != nil {
		t.Fatal(err)
	}
	var mis struct {
		Rows []map[string]string `json:"rows"`
	}
	if err := json.Unmarshal(contentOf(changes, "server/mst/mission_mst.json"), &mis); err != nil || len(mis.Rows) != 2 {
		t.Fatalf("mission_mst: %v", err)
	}
	r := mis.Rows[0]
	if r["j28VNcUW"] != "970000" || r["0iAIR2LP"] != "Atelier Lv. 1" || r["MHx05sXt"] != "970000" || r["VjCY7rX4"] != "197000" ||
		r["9C64Qwe0"] != "99" || r["69vnphig"] != "3" || r["A8DEK5ob"] != "5" || r["Rs7bCE3t"] != "300" || r["HTVh8a65"] != "40" ||
		r["SiYs27Cj"] != "8:0:1:0:0,4:20000:2:0:0" || r["HSRhkf70"] != "100660" || r["nDf28LtU"] != "" || r["8f4NYKxb"] != "1:100800" || len(r) != 36 {
		t.Fatalf("row: %v", r)
	}
	var rec packets.MissionRecord
	if err := packets.UnmarshalWith(contentOf(changes, "server/missions/970000.json"), &rec, packets.Options{ErrorOnUnknownKeys: true, ErrorOnMissingKeys: true}); err != nil {
		t.Fatalf("battle: %v", err)
	}
	if rec.ID != 970000 || rec.Name != "Atelier Lv. 1" || rec.EnergyCost != 5 || rec.Zel != 300 || rec.Karma != 40 || rec.Exp != 5200 ||
		rec.ScriptMonsters != nil || len(rec.Stages) != 3 || rec.Stages[0].BattleMonsters[0].TreasureDrops[0].Weight != 1000 ||
		rec.Stages[0].BattleMonsters[0].TreasureDrops[1].Weight != 200 {
		t.Fatalf("copied battle: %+v", rec)
	}
	if p := string(contentOf(changes, overlay.PathClientPlaces)); !strings.Contains(p, "\"missions\": [\n    \"970000\",\n    \"970001\"\n  ]") {
		t.Fatalf("client_places.json: %s", p)
	}

	// The wave editor: a fight rejected by the loader changes nothing; accepted, it enters the
	// draft (next revision), then the form saved without it keeps it.
	tg, err := f.s.MissionFightTarget(ctx, 970000)
	if err != nil || tg == nil || tg.DraftID != m1.ID || tg.Energy != 5 || !tg.HasRecord || tg.Edited || !tg.HasModel ||
		!strings.Contains(en(tg.Source), "archive battle of mission 100660") {
		t.Fatalf("target: %+v %v", tg, err)
	}
	if other, _ := f.s.MissionFightTarget(ctx, 100660); other != nil {
		t.Fatal("100660 is not a workshop mission")
	}
	edited := tg.Record
	edited.Stages = edited.Stages[:2]
	broken := edited
	broken.Stages = []packets.MissionStage{{BattleMonsters: []packets.BattleMonster{{ID: 1, Name: "x"}}}}
	var refused *FightRefusedError
	if _, err := f.s.SaveMissionFight(ctx, f.actor, m1.ID, m1.Revision, broken); !errorsAs(err, &refused) || !strings.Contains(refused.Why, "hp") {
		t.Fatalf("battle rejected: %v", err)
	}
	if _, err := f.s.SaveMissionFight(ctx, f.actor, m1.ID, m1.Revision+1, edited); err == nil {
		t.Fatal("stale revision accepted")
	}
	m1b, err := f.s.SaveMissionFight(ctx, f.actor, m1.ID, m1.Revision, edited)
	if err != nil || m1b.Revision != m1.Revision+1 || m1b.Form.Get("battle") == "" || !slices.Contains(*checked, "970000.json:") {
		t.Fatalf("saved battle: %v %v", err, *checked)
	}
	if sum := f.s.MissionFightSummary(ctx, m1b); sum == nil || !sum.Edited || sum.Waves != 2 || sum.Href != "/missions/battles/editor?mission=970000" {
		t.Fatalf("summary: %+v", sum)
	}
	keep := m1b.Form.Clone()
	keep["battle"], keep["name"] = "", "Atelier Lv. 1b"
	m1c, err := f.s.Save(ctx, f.actor, m1.ID, m1b.Revision, keep)
	if err != nil || m1c.Form.Get("battle") != m1b.Form.Get("battle") {
		t.Fatalf("kept battle: %v", err)
	}
	b := newBuild()
	if err := (missionKind{}).Contribute(f.s.env(ctx), m1c.Form, b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b.fights["970000"]), `"name": "Atelier Lv. 1b"`) || b.mst[missionTable].rows[0].Text("69vnphig") != "2" {
		t.Fatalf("published editor battle: %s", b.fights["970000"])
	}
	back := m1c.Form.Clone()
	back["battle"] = "template"
	if m1d, err := f.s.Save(ctx, f.actor, m1.ID, m1c.Revision, back); err != nil || m1d.Form.Get("battle") != "" {
		t.Fatalf("back to the template: %v", err)
	}

	// The template loses its fight: a published mission keeps its own (nothing is blocked).
	writeFile(t, filepath.Join(f.root, "server", "missions", "970001.json"), contentOf(changes, "server/missions/970001.json"))
	archived := f.s.cfg.ArchivedMission
	f.s.cfg.ArchivedMission = func(uint32) (packets.MissionRecord, bool) { return packets.MissionRecord{}, false }
	b = newBuild()
	if err := (missionKind{}).Contribute(f.s.env(ctx), m2.Form, b); err != nil || !strings.Contains(string(b.fights["970001"]), `"name": "Atelier Lv. 2"`) {
		t.Fatalf("published battle kept: %v", err)
	}
	if err := (missionKind{}).Contribute(f.s.env(ctx), g, newBuild()); err == nil || !strings.Contains(enErr(err), "has no battle") {
		t.Fatalf("without a battle: %v", err)
	}
	f.s.cfg.ArchivedMission = archived

	// client_places.json imported by hand: its places are kept, in their position, before those of
	// the workshop; the preview shows them; without a workshop place, the file does not change.
	hand := `{"format": 1, "dungeons": ["979980"], "missions": ["979991", "979980"], "lands": [{"9C64Qwe0": "979"}]}`
	writeFile(t, filepath.Join(f.root, "server", "client_places.json"), []byte(hand))
	changes, kept, err := f.s.changesKept(f.s.env(ctx), all, pendingAll)
	if err != nil || !kept.Any() || !slices.Equal(kept.Dungeons, []string{"979980"}) || !slices.Equal(kept.Missions, []string{"979991", "979980"}) || kept.Lands != 1 {
		t.Fatalf("kept: %+v %v", kept, err)
	}
	var places struct {
		Dungeons, Missions []string
		Lands              []map[string]string
	}
	if err := json.Unmarshal(contentOf(changes, overlay.PathClientPlaces), &places); err != nil ||
		!slices.Equal(places.Dungeons, []string{"979980", "970000"}) || !slices.Equal(places.Missions, []string{"979991", "979980", "970000", "970001"}) ||
		len(places.Lands) != 1 || places.Lands[0]["9C64Qwe0"] != "979" {
		t.Fatalf("file: %s %v", contentOf(changes, overlay.PathClientPlaces), err)
	}
	f.s.kinds = []Kind{tokenKind{}}
	if changes, kept, err = f.s.changesKept(f.s.env(ctx), nil, nil); err != nil || len(changes) != 0 || len(kept.Missions) != 2 {
		t.Fatalf("without a workshop place: %+v %+v %v", changes, kept, err)
	}
}

// errorsAs is errors.As, without importing errors in this file twice.
func errorsAs(err error, target **FightRefusedError) bool {
	e, ok := err.(*FightRefusedError)
	if ok {
		*target = e
	}
	return ok
}

// TestZoneNullParent: a new area copied from a Vortex area whose parent is null (247 areas of the
// image, including the first tile, 100000, the template offered by default): its "Parent category"
// is empty; it starts as 0 (top level), not "", which the validation rejected ("names parent area ,
// which is not in the area table"). Defect seen on 2026-11-23, on a fresh stack.
func TestZoneNullParent(t *testing.T) {
	f, _ := placesFixture(t)
	form, err := f.s.NewForm(ctx, "zone", "103610")
	if err != nil || form.Get("parent") != "" {
		t.Fatalf("new area: %v %v", form, err)
	}
	form["name"], form["order"] = "Atelier Zone", "50000"
	d, err := f.s.Create(ctx, f.actor, "zone", form)
	if err != nil {
		t.Fatal(err)
	}
	j, err := f.s.Judge(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ens(j.Problems) {
		if strings.Contains(p, "parent area") {
			t.Fatalf("empty parent rejected: %v", j.Problems)
		}
	}
	changes, err := f.s.changes(f.s.env(ctx), []*Draft{d}, map[int64]bool{d.ID: true})
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(contentOf(changes, "server/mst/area_mst.json"), &file); err != nil || len(file.Rows) != 1 || file.Rows[0]["sHMai2ZG"] != "0" {
		t.Fatalf("area_mst: %s %v", contentOf(changes, "server/mst/area_mst.json"), err)
	}
}
