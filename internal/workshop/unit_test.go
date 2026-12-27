package workshop

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/overlay"
)

// unitRowFix returns a row of unit_mst (the columns of a game row, all as text).
func unitRowFix(id, name, rarity, element, bb, sbb, ubb, ls, es string) map[string]string {
	return map[string]string{"pn16CNah": id, "utP1c0CD": name, "7ofj5xa1": rarity, "gvT2ds0Q": "2", "07nTrLdD": "0", "9i2xhMaJ": "1",
		"9PsmH7tz": "10010", "xP9oi5Z2": "0", "EI1DF8Yt": "12", "5UvTp7q1": "20", "pA9ZoWa2": "1",
		"UZ1Bj7w2": "1030", "3WMz78t6": "1948", "i9Tn7kYr": "500", "omuyP54D": "700", "q78KoWsg": "410", "32INDST4": "574",
		"92ij6UGB": "320", "X9P3AN5d": "448", "imQJdg64": "400:160:80:80", "CEeqs63b": "0:0:0:0:0:0", "iNy0ZU5M": element,
		"eyUo6a8c": "20:121:1\r\n", "6Aou5M9r": "26:50:2:2", "n9h7p02P": "2", "J2hPXGo5": "3", "mv4o39Uz": "1", "h2L1YI90": "1",
		"XE7Yi5c3": "1", "jFX0a7qe": "0,0", "D4Y5bWK7": "1", "i74vGUFa": "110", "oS3kTZ2W": ls, "cP83zNsv": es, "nj9Lw7mV": bb,
		"iEFZ6H19": sbb, "cb0P4mp1": ubb, "5SUvj4tM": "", "XuJL4pc5": "1", "QwN4hqJ2": "", "QqfI9mM4": "unit_cgg_" + id + ".csv",
		"1W9CxaFK": "311,-39,174,475", "6z54rgb3": "-34,146,808,630", "MYK1fq6c": "128,356,337,263,0", "7hLR6pDN": "52,-53,808,630",
		"KC3Jk8Br": "128,356,337,263.5,0", "3BpHN6VD": "0,-3", "Lkh6gYkT": "5,5", "Gd4NS7H6": "0", "PXD4v2KY": "0", "eKtE6k0n": "300",
		"6yHMXYv1": "3", "y4jAZ9nI": "0", "S4ezp6uK": "1", "qp37xTDh": "1",
		"jyj6bl9P": "", "QHhOLCuk": "", "S0BjxW1F": "", "psOjpTAv": "", "9y1vaEJk": ""}
}

// writeTable writes server/mst/<table> of the image (dir/mst), with the wrapper wrapper.
func writeTable(t *testing.T, dir, table, wrapper string, rows ...map[string]string) {
	t.Helper()
	b, err := json.Marshal(map[string][]map[string]string{wrapper: rows})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "mst", table), b)
}

// The test files of a unit: a 64 × 64 sprite sheet, a frame layout of one image (a
// 32 × 32 piece at the corner of the sheet), a one-step sequence.
const (
	testCGG = "0,1,-16,-32,0,0,100,0,0,0,32,32,0,\r\n"
	testCGS = "0,0,0,5,\r\n"
)

// unitFixture is kindFixture, plus the unit tables: 10011 (Fencer Vargas, 2★ Fire, its files
// in the game), 10012 (its evolution target, which does not evolve), 10017 (Omni Fire, its SP
// enhancements, animated without a walk: seven files), 20011 (Water, attacks from its place), 20000 (animated by
// .sam), 910011 (already in unit_mst); a game file named after 910021 (name index); unit
// skills, a monster one (5000), and 1910031 (the id the SBB copied from unit 910031 would
// have).
func unitFixture(t *testing.T) *fixture {
	t.Helper()
	f := kindFixture(t)
	selena := unitRowFix("20011", "Aqua Selena", "2", "2", "20011", "0", "0", "100", "0")
	selena["mv4o39Uz"] = "3\r\n"
	writeTable(t, f.dir, "unit_mst.json", "2r9cNSdt",
		unitRowFix("10011", "Fencer Vargas", "2", "1", "10011", "0", "0", "100", "0"),
		unitRowFix("10012", "Blaze Vargas", "3", "1", "10011", "0", "0", "100", "0"),
		unitRowFix("10017", "Ignis Halcyon Vargas", "8", "1", "10017", "110017", "210017", "160", "110"),
		selena,
		unitRowFix("20000", "Sam Unit", "2", "2", "20011", "0", "0", "100", "0"),
		unitRowFix("910011", "Taken", "2", "1", "10011", "0", "0", "100", "0"))
	cgs := func(id string, seqs ...string) map[string]string {
		var parts []string
		for i, s := range seqs {
			parts = append(parts, string(rune('1'+i))+":unit_"+s+"_cgs_"+id+".csv")
		}
		return map[string]string{"pn16CNah": id, "Kn51uR4Y": strings.Join(parts, "|")}
	}
	writeTable(t, f.dir, "unit_cgs_mst.json", "07bx6EXN", cgs("10011", "idle", "move", "atk", "atk"), cgs("10012", "idle", "move", "atk", "atk"),
		cgs("10017", "idle", "idle", "atk", "atk"), cgs("20011", "idle", "move", "atk", "atk"), cgs("910011", "idle", "move", "atk", "atk"),
		map[string]string{"pn16CNah": "20000", "Kn51uR4Y": "1:unit_anime_20000.sam|2:unit_anime_20000.sam"})
	comment := func(id, desc string) map[string]string {
		return map[string]string{"pn16CNah": id, "qp37xTDh": desc, "gb0qGa1W": "Fusion!", "0pMem1xg": " ", "fBg92Ki7": "", "ZEzhmS53": "Here I am."}
	}
	writeTable(t, f.dir, "unit_comment_mst.json", "gkVH5p8r", comment("10011", "A swordsman."), comment("10017", "A god."))
	skill := func(id, name, perm string) map[string]string {
		return map[string]string{"nj9Lw7mV": id, "0nxpBDz2": name, "h6UL9A1B": "1", "AR7y0sY4": "2", "hjAy9St3": "1@5", "qp37xTDh": name + ": text",
			"ToZj4zyn": perm, "R8uaKdbf": ",,"}
	}
	writeTable(t, f.dir, "skill_mst.json", "8aiBoHg5", skill("10011", "Flare Ride", "1"), skill("10017", "Ragna Break", "1"),
		skill("110017", "Helios Vanguard", "1"), skill("210017", "Ignis Finale", "1"), skill("20011", "Aqua Wave", "1"),
		skill("5000", "Morsure", "0"), skill("1910031", "Taken", "1"))
	level := func(id, info string) map[string]string { return map[string]string{"nj9Lw7mV": id, "Kn51uR4Y": info} }
	writeTable(t, f.dir, "skill_level_mst.json", "3ktU0D2e", level("10011", "1:1500:30,0,0,0,0,0@5,1|2:1500:35,0,0,0,0,0@5,1"),
		level("10017", "1:2500:250,100,0,0,0,0@0,50,3"), level("110017", "1:2000:460,200@0,1"), level("210017", "1:3000:1500,2800@0"),
		level("20011", "1:1500:30,0@1"), level("5000", "1:0:10"), level("1910031", "1:1:1"))
	writeTable(t, f.dir, "leader_skill_mst.json", "2bGtP7vV",
		map[string]string{"oS3kTZ2W": "100", "dJPf9a5v": "Fire Spirit's Power", "hjAy9St3": "2", "2Smu5Mtq": "1,0,25,0,0,0,0", "qp37xTDh": "25% Atk"},
		map[string]string{"oS3kTZ2W": "160", "dJPf9a5v": "Eidolon", "hjAy9St3": "1@2", "2Smu5Mtq": "100,0,0,0,30@1,0,50", "qp37xTDh": "100% Atk"})
	writeTable(t, f.dir, "extra_passive_skill_mst.json", "z5U7utsm",
		map[string]string{"cP83zNsv": "110", "0nxpBDz2": "Heartfelt Flame", "UVN5bGoD": "", "h6UL9A1B": "1", "7ofj5xa1": "1",
			"s2gM3deu": "1#0,0", "moWQ30GH": "0", "hjAy9St3": "1,1@50,1", "2Smu5Mtq": "30,30,30,0,30@1,0,0", "qp37xTDh": "30% all"})
	writeTable(t, f.dir, "fe_skill_mst.json", "2h9r3yEY", map[string]string{"ri6D9yBi": "1000", "G5wFDad6": "10", "yRlCNyvk": "SP"})
	writeTable(t, f.dir, "unit_fe_skill_mst.json", "kXes8fSi",
		map[string]string{"pn16CNah": "10017", "VgU78CYj": "1", "XuJL4pc5": "1", "ri6D9yBi": "1000", "FHThxDv4": "", "7XYkj2EU": ""})
	writeTable(t, f.dir, "unit_fe_category_mst.json", "kvSPgNAk",
		map[string]string{"pn16CNah": "10017", "VgU78CYj": "1", "XLSB42ED": "Attack", "XuJL4pc5": "1", "Rs7bCE3t": "0", "HTVh8a65": "0"})
	evo := map[string]string{"pn16CNah": "10011", "74VFwuTd": "10012", "Rs7bCE3t": "2500", "HTVh8a65": "0", "EK7jR4rB": "1", "MVidsUNV": "0"}
	for i := range evoKindCols {
		evo[evoKindCols[i]], evo[evoMatCols[i]] = "1", "0"
	}
	evo[evoMatCols[0]] = "10011"
	writeTable(t, f.dir, "unit_evo_mst.json", "yY3Mvp51", evo)
	writeTable(t, f.dir, "unit_exp_pattern_mst.json", "JYFGe9y6",
		map[string]string{"5UvTp7q1": "20", "D9wXQI2V": "1", "grKTq15A": "0"}, map[string]string{"5UvTp7q1": "20", "D9wXQI2V": "150", "grKTq15A": "99"})
	for _, id := range []string{"10011", "10017", "20011"} {
		writeFile(t, filepath.Join(f.game, "content", "unit", "img", "unit_anime_"+id+".png"), pngOf(t, 64, 64, 200))
		writeFile(t, filepath.Join(f.game, "content", "unit", "img", "unit_ills_full_"+id+".png"), figurePNG(t, 256, 256, 64, 32, 192, 240))
		writeFile(t, filepath.Join(f.game, "content", "unit", "img", "unit_ills_battle_"+id+".png"), pngOf(t, 108, 108, 60))
		writeFile(t, filepath.Join(f.game, "content", "unit", "img", "unit_ills_thum_"+id+".png"), pngOf(t, 102, 102, 61))
		writeFile(t, filepath.Join(f.game, "content", "unit", "cgg", "unit_cgg_"+id+".csv"), []byte(testCGG))
		for _, s := range []string{"idle", "move", "atk"} {
			if id == "10017" && s == "move" {
				continue
			}
			writeFile(t, filepath.Join(f.game, "content", "unit", "cgs", "unit_"+s+"_cgs_"+id+".csv"), []byte(testCGS))
		}
	}
	names := map[string]bool{"ailleurs.png": true, "summer_icon.png": true, "item_thum_1.png": true, "sphere_thum_1.png": true,
		"unit_ills_thum_910021.png": true}
	f.s.cfg.GameHasName = func(n string) bool { return names[n] }
	return f
}

// workshopFile returns server/client_units_workshop.json as the pending contents would publish it.
func workshopFile(t *testing.T, f *fixture) map[string]json.RawMessage {
	t.Helper()
	env := f.s.env(ctx)
	drafts, err := f.s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pending := map[int64]bool{}
	for _, d := range drafts {
		pending[d.ID] = d.Pending()
	}
	changes, err := f.s.changes(env, drafts, pending)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if c.Path == overlay.PathClientUnitsWorkshop {
			var out map[string]json.RawMessage
			if err := json.Unmarshal(c.Content, &out); err != nil {
				t.Fatal(err)
			}
			return out
		}
	}
	t.Fatal("server/client_units_workshop.json is not written")
	return nil
}

// rowsOf returns the rows of the table table in the workshop file.
func rowsOf(t *testing.T, file map[string]json.RawMessage, table string) []map[string]string {
	t.Helper()
	var rows map[string][]map[string]string
	if err := json.Unmarshal(file["rows"], &rows); err != nil {
		t.Fatal(err)
	}
	return rows[table]
}

// TestUnitKind (batch AT5) checks the form of a new unit (copy of the template, id following
// the convention: 9, the element, a free series, tier 1; neither in unit_mst nor in the
// content), the rejections, a valid unit with copied and modified skills and two evolutions,
// what it publishes (X9: unit_mst, animations, texts, skills, evolutions; X10: its archive
// sheet), an Omni and its SP enhancements taken from the template, a copied skill that follows
// the change of the chosen skill, the Omni frozen after publication.
func TestUnitKind(t *testing.T) {
	f := unitFixture(t)
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil || form.Get("id") != "910031" || form.Get("name") != "Fencer Vargas" || form.Get("bb") != "10011" || form.Get("bb_copy") != "game" ||
		form.Get("bb_name") != "Flare Ride" || form.Get("bb_levels") != "1:1500:30,0,0,0,0,0@5,1|2:1500:35,0,0,0,0,0@5,1" ||
		form.Get("leader") != "100" || form.Get("sbb") != "" || form.Get("frame_summon") != "128,356,337,263.5,0" ||
		form.Get("description") != "A swordsman." || form.Get("exp_type") != "20" {
		t.Fatalf("new unit: %v %v", form, err)
	}
	if water, err := f.s.NewForm(ctx, "unit", "20011"); err != nil || water.Get("id") != "920011" {
		t.Fatalf("Water unit: %v %v", water.Get("id"), err)
	}
	if def, err := f.s.NewForm(ctx, "unit", ""); err != nil || def.Get("template") != "10011" {
		t.Fatalf("default template: %v %v", def.Get("template"), err)
	}
	for _, c := range []struct {
		edit map[string]string
		want string
	}{
		{map[string]string{"id": "900001"}, "id: The unit id ranges from 910000 to 969999"},
		{map[string]string{"id": "910011"}, "id: The id 910011 is already taken"},
		{map[string]string{"id": "910021"}, "id: The id 910021 is already taken"},
		{map[string]string{"template": "77"}, "template: The template unit 77 is not in unit_mst"},
		{map[string]string{"template": "20000"}, "template: The template unit 20000 is animated otherwise than by CGG and CGS"},
		{map[string]string{"rarity": "9"}, "rarity: Rarity: a value among"},
		{map[string]string{"element": "7"}, "element: Element: a value among"},
		{map[string]string{"cost": "0"}, "cost: Squad cost: an integer from 1 to 999"},
		{map[string]string{"max_level": "151"}, "max_level: Maximum level: the curve 20 stops at level 150"},
		{map[string]string{"exp_type": "15"}, "exp_type: The experience curve 15 is not in unit_exp_pattern_mst"},
		{map[string]string{"hp_max": "10"}, "hp_max: HP: at the maximum level, at least that of level 1"},
		{map[string]string{"rarity": "8"}, "rarity: An Omni (rarity 8) has SP enhancements"},
		{map[string]string{"frame_sheet": "1,2,3"}, "frame_sheet: Unit sheet: x,y,width,height (integers)"},
		{map[string]string{"frame_summon": "1,2,0,4,0"}, "frame_summon: Summon: x,y,width,height,flag"},
		{map[string]string{"name": "a\u0007b"}, "name: No control character"},
		{map[string]string{"bb": "424242"}, "bb: Brave Burst: the skill 424242 is not in skill_mst.json"},
		{map[string]string{"bb": "5000"}, "bb: Brave Burst: the skill 5000 is a monster skill"},
		{map[string]string{"bb": "x"}, "bb: Brave Burst: a skill id"},
		{map[string]string{"sbb": "", "sbb_copy": "copy"}, "sbb: Super Brave Burst: choose the skill to copy"},
		{map[string]string{"bb_copy": "copy", "bb_levels": "1:1500:30,0,0,0,0,0@5,1"}, "bb_levels: Brave Burst: the numbers of the copy do not have the shape"},
		{map[string]string{"bb_copy": "copy", "bb_name": "MST_SKILL_1_NAME"}, "bb_name: Brave Burst: the name of a copy is a text"},
		{map[string]string{"sbb": "110017", "sbb_copy": "copy"}, "sbb_copy: Super Brave Burst: the id of the copy, 1910031, is already taken"},
		{map[string]string{"leader": "999"}, "leader: Leader skill: the skill 999 is not in leader_skill_mst.json"},
		{map[string]string{"leader_copy": "copy", "leader_parameters": "1,0,25@0"}, "leader_parameters: Leader skill: the numbers of the copy"},
		{map[string]string{"evo_to": "55555"}, "evo_to: Evolution (to): the unit 55555 is neither in unit_mst"},
		{map[string]string{"evo_to": "910031"}, "evo_to: Evolution (to): a unit does not evolve into itself"},
		{map[string]string{"evo_from": "10011"}, "evo_from: Evolution (from): the unit 10011 already evolves (into 10012)"},
		{map[string]string{"evo_to_zel": "100"}, "evo_to: Evolution (to): name the unit"},
		{map[string]string{"evo_to": "10012", "evo_to_materials": "10011, item:x"}, "evo_to_materials: Evolution (to): \"item:x\" is neither"},
		{map[string]string{"evo_to": "10012", "evo_to_materials": "77777"}, "evo_to_materials: Evolution (to): the material 77777 is not a unit"},
		{map[string]string{"evo_to": "10012", "evo_to_materials": "item:777"}, "evo_to_materials: Evolution (to): the item 777 is not in item_mst"},
		{map[string]string{"evo_to": "10012", "evo_to_zel": "-1"}, "evo_to_zel: Evolution (to): zel: an integer"},
	} {
		in := form.Clone()
		for k, v := range c.edit {
			in[k] = v
		}
		_, err := f.s.Create(ctx, f.actor, "unit", in)
		if got := fieldErrors(err); !strings.Contains(got, c.want) {
			t.Fatalf("%v: %q, want %q", c.edit, got, c.want)
		}
	}

	// A valid unit: Brave Burst and leader skill copied, numbers changed; two evolutions
	// (from 10012 to it, from it to 10011).
	in := form.Clone()
	in["name"], in["atk_max"], in["description"] = "Atelier Vargas", "999", "A workshop swordsman.<br>Really."
	in["bb_copy"], in["bb_name"], in["bb_description"] = "copy", "Atelier Ride", "Burns everything"
	in["bb_levels"] = "1:1500:300,0,0,0,0,0@5,1|2:1500:350,0,0,0,0,0.5@5,1"
	in["leader_copy"], in["leader_name"], in["leader_description"], in["leader_parameters"] = "copy", "Workshop Spirit", "", "1,0,50,0,0,0,0"
	in["evo_from"], in["evo_from_zel"], in["evo_from_materials"] = "10012", "5000", "10011, 10011"
	in["evo_to"], in["evo_to_karma"], in["evo_to_materials"] = "10011", "100", "10011, item:20000"
	d, err := f.s.Create(ctx, f.actor, "unit", in)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if d.Form.Get("leader_description") != "25% Atk" {
		t.Fatalf("copy: the empty description takes that of the skill: %q", d.Form.Get("leader_description"))
	}
	file := workshopFile(t, f)
	var units []string
	_ = json.Unmarshal(file["units"], &units)
	if len(units) != 1 || units[0] != "910031" {
		t.Fatalf("units: %v", units)
	}
	u := rowsOf(t, file, "unit_mst.json")
	if len(u) != 1 || u[0]["pn16CNah"] != "910031" || u[0]["utP1c0CD"] != "Atelier Vargas" || u[0]["nj9Lw7mV"] != "910031" ||
		u[0]["oS3kTZ2W"] != "910031" || u[0]["iEFZ6H19"] != "0" || u[0]["QqfI9mM4"] != "unit_cgg_910031.csv" || u[0]["omuyP54D"] != "999" ||
		u[0]["i74vGUFa"] != "110" || len(u[0]) != len(unitRowFix("1", "", "", "", "", "", "", "", "")) {
		t.Fatalf("unit_mst: %v", u)
	}
	if c := rowsOf(t, file, "unit_cgs_mst.json"); len(c) != 1 ||
		c[0]["Kn51uR4Y"] != "1:unit_idle_cgs_910031.csv|2:unit_move_cgs_910031.csv|3:unit_atk_cgs_910031.csv|4:unit_atk_cgs_910031.csv" {
		t.Fatalf("unit_cgs_mst: %v", c)
	}
	if c := rowsOf(t, file, "unit_comment_mst.json"); len(c) != 1 || c[0]["qp37xTDh"] != "A workshop swordsman.<br>Really." || c[0]["fBg92Ki7"] != "" {
		t.Fatalf("unit_comment_mst: %v", c)
	}
	if s := rowsOf(t, file, "skill_mst.json"); len(s) != 1 || s[0]["nj9Lw7mV"] != "910031" || s[0]["0nxpBDz2"] != "Atelier Ride" ||
		s[0]["hjAy9St3"] != "1@5" || s[0]["ToZj4zyn"] != "1" {
		t.Fatalf("skill_mst: %v", s)
	}
	if s := rowsOf(t, file, "skill_level_mst.json"); len(s) != 1 || s[0]["Kn51uR4Y"] != in["bb_levels"] {
		t.Fatalf("skill_level_mst: %v", s)
	}
	if l := rowsOf(t, file, "leader_skill_mst.json"); len(l) != 1 || l[0]["oS3kTZ2W"] != "910031" || l[0]["2Smu5Mtq"] != "1,0,50,0,0,0,0" ||
		l[0]["dJPf9a5v"] != "Workshop Spirit" {
		t.Fatalf("leader_skill_mst: %v", l)
	}
	evos := rowsOf(t, file, "unit_evo_mst.json")
	if len(evos) != 2 || evos[0]["pn16CNah"] != "910031" || evos[0]["74VFwuTd"] != "10011" || evos[0]["HTVh8a65"] != "100" ||
		evos[0]["Xyt6rhx2"] != "1" || evos[0]["0tna4Idu"] != "2" || evos[0]["wh3YRU08"] != "20000" || evos[0]["6GwnugW3"] != "1" ||
		evos[0]["7MxucW2J"] != "0" || evos[1]["pn16CNah"] != "10012" || evos[1]["74VFwuTd"] != "910031" || evos[1]["Rs7bCE3t"] != "5000" {
		t.Fatalf("unit_evo_mst: %v", evos)
	}
	var archive []map[string]any
	if err := json.Unmarshal(file["archive"], &archive); err != nil || len(archive) != 1 || len(archive[0]) != 16 ||
		archive[0]["bb_id"] != "910031" || archive[0]["sbb_id"] != "" || archive[0]["effect_frame"] != "20:121:1" ||
		archive[0]["cursor_disp_pos"] != "0,0" || archive[0]["after_image"] != float64(1) || archive[0]["name"] != "Atelier Vargas" {
		t.Fatalf("archive: %v %v", archive, err)
	}
	if rows := rowsOf(t, file, "unit_fe_skill_mst.json"); len(rows) != 0 {
		t.Fatalf("a unit that is not Omni has no SP enhancements: %v", rows)
	}
	// A second unit does not take an evolution already declared.
	in2 := form.Clone()
	in2["id"], in2["evo_from"] = "910041", "10012"
	if _, err := f.s.Create(ctx, f.actor, "unit", in2); !strings.Contains(fieldErrors(err), "the evolution of the unit 10012 is already declared by the unit 910031") {
		t.Fatalf("evolution declared twice: %v", fieldErrors(err))
	}

	// An Omni, its SP enhancements taken from the template; seven files (no walk animation).
	omni, err := f.s.NewForm(ctx, "unit", "10017")
	if err != nil || omni.Get("sbb") != "110017" || omni.Get("extra") != "110" || omni.Get("id") != "910041" {
		t.Fatalf("new Omni: %v %v", omni, err)
	}
	do, err := f.s.Create(ctx, f.actor, "unit", omni)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if sl := (unitKind{}).Slots(f.s.env(ctx), do.Form); len(sl) != 7 {
		t.Fatalf("Omni slots: %v", sl)
	}
	file = workshopFile(t, f)
	if fe, cat := rowsOf(t, file, "unit_fe_skill_mst.json"), rowsOf(t, file, "unit_fe_category_mst.json"); len(fe) != 1 ||
		fe[0]["pn16CNah"] != "910041" || fe[0]["ri6D9yBi"] != "1000" || len(cat) != 1 || cat[0]["pn16CNah"] != "910041" {
		t.Fatalf("SP enhancements: %v %v", fe, cat)
	}
	if (unitKind{}).CheckChange(nil, Form{"rarity": "7"}, Form{"rarity": "8"}) == nil || (unitKind{}).CheckChange(nil, Form{"rarity": "7"}, Form{"rarity": "6"}) != nil {
		t.Fatal("a published Omni must stay one")
	}

	// The chosen skill changes, its copy fields left as they are: they follow.
	in3 := do.Form.Clone()
	in3["bb"] = "10011"
	d3, err := f.s.Save(ctx, f.actor, do.ID, do.Revision, in3)
	if err != nil || d3.Form.Get("bb_name") != "Flare Ride" || d3.Form.Get("bb_levels") != "1:1500:30,0,0,0,0,0@5,1|2:1500:35,0,0,0,0,0@5,1" {
		t.Fatalf("skill changed: %v %v", d3.Form, err)
	}
}

// problemsOf returns the problems of the dry-run validation of content id, on one line.
func problemsOf(t *testing.T, f *fixture, id int64) (*Draft, string) {
	t.Helper()
	d, err := f.s.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	j, err := f.s.Judge(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	return d, strings.Join(ens(j.Problems), " | ")
}

// TestUnitFiles (batch AT5) checks the eight files of a unit: copied from the template in one
// click (a second time: nothing to copy), template frames kept; another uploaded artwork
// recomputes the frames (rule of batch 109), the template's one restores them; an invalid frame
// layout or sprite sheet rejected at upload; a sprite sheet that does not fit the frame layout,
// or an animation that names no image of the frame layout, reject the content; the composed
// preview.
func TestUnitFiles(t *testing.T) {
	f := unitFixture(t)
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.s.Create(ctx, f.actor, "unit", form)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if d.Verdict != VerdictIncomplete && d.Verdict != VerdictRefused {
		t.Fatalf("without files: %s", d.Verdict)
	}
	slots := (unitKind{}).Slots(f.s.env(ctx), d.Form)
	// Batch UN1: the sprite sheet at the head of the battle animation, then the artworks.
	want := []string{"anime:unit/img/unit_anime_910031.png:unit/img/unit_anime_10011.png", "cgg:unit/cgg/unit_cgg_910031.csv:unit/cgg/unit_cgg_10011.csv",
		"cgs-idle:unit/cgs/unit_idle_cgs_910031.csv:unit/cgs/unit_idle_cgs_10011.csv",
		"cgs-move:unit/cgs/unit_move_cgs_910031.csv:unit/cgs/unit_move_cgs_10011.csv", "cgs-atk:unit/cgs/unit_atk_cgs_910031.csv:unit/cgs/unit_atk_cgs_10011.csv",
		"ills-full:unit/img/unit_ills_full_910031.png:unit/img/unit_ills_full_10011.png",
		"ills-battle:unit/img/unit_ills_battle_910031.png:unit/img/unit_ills_battle_10011.png", "ills-thum:unit/img/unit_ills_thum_910031.png:unit/img/unit_ills_thum_10011.png"}
	if len(slots) != len(want) {
		t.Fatalf("slots: %v", slots)
	}
	for i, sl := range slots {
		if got := sl.Name + ":" + sl.Path + ":" + sl.Model; got != want[i] || !sl.Required {
			t.Fatalf("slot %d: %s, want %s", i, got, want[i])
		}
	}
	// The preview of a draft without files: those of the template.
	if b, err := f.s.UnitPreview(ctx, d.ID, "idle"); err != nil || !strings.HasPrefix(string(b), string(pngMagic)) {
		t.Fatalf("preview without files: %v", err)
	}
	if _, err := f.s.UnitPreview(ctx, d.ID, "skill"); err == nil {
		t.Fatal("preview of an unknown sequence")
	}

	// Six files copied; the portrait and the thumbnail are drawn from the copied artwork
	// (batch UN2).
	n, err := f.s.CopyModelFiles(ctx, f.actor, d.ID)
	if err != nil || n != 6 {
		t.Fatalf("template copy: %d %v", n, err)
	}
	if _, err := f.s.CopyModelFiles(ctx, f.actor, d.ID); err == nil || !strings.Contains(enErr(err), "No file to copy") {
		t.Fatalf("second copy: %v", err)
	}
	d, problems := problemsOf(t, f, d.ID)
	if strings.Contains(problems, "compos") || strings.Contains(problems, "sprite sheet") || len(d.Files) != 8 ||
		d.Form.Get("frame_sheet") != "-34,146,808,630" {
		t.Fatalf("template files: %q, %d files, %v", problems, len(d.Files), d.Form.Get("frame_sheet"))
	}
	if file, _ := d.File("cgg"); file.Source != "copy:unit/cgg/unit_cgg_10011.csv" {
		t.Fatalf("source: %+v", file)
	}
	for _, slot := range []string{"ills-battle", "ills-thum"} {
		if file, _ := d.File(slot); file.Source != SourceGenerated {
			t.Fatalf("%s: %+v", slot, file)
		}
	}

	// Another artwork: frames recomputed; the template's one: template frames.
	rev := d.Revision
	auditBefore := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'workshop.draft.update' AND summary LIKE '%artwork frames%';")
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "ills-full", figurePNG(t, 512, 512, 100, 50, 300, 500), "upload"); err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	if d.Revision != rev+1 || d.Form.Get("frame_sheet") == "-34,146,808,630" || d.Form.Get("frame_summon") == form.Get("frame_summon") ||
		!strings.HasSuffix(d.Form.Get("frame_summon"), ",0") || d.Form.Get("frame_squad") == form.Get("frame_squad") {
		t.Fatalf("frames recomputed: %v (revision %d)", d.Form, d.Revision)
	}
	// One more write (the copy from the template already recorded the portrait square, batch UN2).
	if f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'workshop.draft.update' AND summary LIKE '%artwork frames%';") != auditBefore+1 {
		t.Fatal("audit of the recomputed frames")
	}
	if _, err := f.s.CopyGameFile(ctx, f.actor, d.ID, "ills-full", "unit/img/unit_ills_full_10011.png"); err != nil {
		t.Fatal(err)
	}
	if d, _ = f.s.Get(ctx, d.ID); d.Form.Get("frame_sheet") != "-34,146,808,630" || d.Form.Get("frame_summon") != form.Get("frame_summon") {
		t.Fatalf("template frames given back: %v", d.Form)
	}

	// Rejected at upload: an unreadable frame layout and sprite sheet.
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "cgg", []byte("a,b,c"), "upload"); err == nil || !strings.Contains(enErr(err), "The CGG animation cannot be read") {
		t.Fatalf("unreadable CGG: %v", err)
	}
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "anime", []byte("GIF89a"), "upload"); err == nil || !strings.Contains(enErr(err), "This is not a PNG image") {
		t.Fatalf("unreadable sprite sheet: %v", err)
	}
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "cgs-idle", []byte("1,2,3"), "upload"); err == nil || !strings.Contains(enErr(err), "The CGS sequence cannot be read") {
		t.Fatalf("unreadable CGS: %v", err)
	}

	// A sprite sheet too small for the frame layout: rejected at validation (and at publication).
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "anime", pngOf(t, 16, 16, 7), "upload"); err != nil {
		t.Fatal(err)
	}
	if _, problems = problemsOf(t, f, d.ID); !strings.Contains(problems, "The frame layout picks outside the sprite sheet (1 part(s); the first one, frame 1, part 1: 0,0, 32 × 32, in a sprite sheet of 16 × 16)") {
		t.Fatalf("sprite sheet too small: %q", problems)
	}
	plan, err := f.s.Plan(ctx)
	if err != nil || !strings.Contains(strings.Join(ens(plan.Problems), " | "), "Unit 910031: The frame layout picks outside the sprite sheet") {
		t.Fatalf("plan: %v %v", plan.Problems, err)
	}
	// A sprite sheet large enough, and an idle that names no image of the frame layout.
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "anime", pngOf(t, 48, 48, 7), "upload"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "cgs-idle", []byte("5,0,0,5\r\n"), "upload"); err != nil {
		t.Fatal(err)
	}
	if _, problems = problemsOf(t, f, d.ID); strings.Contains(problems, "picks outside") || !strings.Contains(problems, "The \"idle\" animation does not compose with the frame layout") {
		t.Fatalf("idle without a frame: %q", problems)
	}
	if _, err := f.s.UnitPreview(ctx, d.ID, "idle"); err == nil {
		t.Fatal("the preview of an animation that does not compose passes")
	}
	if b, err := f.s.UnitPreview(ctx, d.ID, "atk"); err != nil || len(b) == 0 {
		t.Fatalf("attack preview: %v", err)
	}
	if w, h, ok := f.s.IllustrationSize(ctx, d); !ok || w != 256 || h != 256 {
		t.Fatalf("artwork: %d × %d %v", w, h, ok)
	}
}
