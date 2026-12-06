package workshop

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// metalKeyRow returns the Metal Key row of the image (dungeon_key_mst, read on 2026-11-23).
func metalKeyRow() map[string]string {
	return map[string]string{"16KMNJLb": "1", "BM29ZgnK": "Metal Key", "MHx05sXt": "100600",
		"M2cv6dum": "metal_king_key.png,metal_king_key_s.png", "VX0j1fni": "sp_quest_banner_guerrilla.png",
		"9unNZ6b0": "sp_quest_banner_guerrilla_seal.png", "i9sBW8uD": "1800", "N7I9vYZb": "50", "EK5I6MQ9": "1",
		"fK15a73g": "1,2,3,4,5,6,7", "zfdw7Ry1": "8",
		"CR6aKWg8": "1:1:Metal Parade!:100600,100602:6/3:1:Super Metal Parade:100601,100608:6/5:3:Mega Metal Parade:100614:6",
		"j0Uszek2": "1", "khsb74Nq": "3"}
}

// keyFixture is placesFixture, plus dungeon_key_mst (the Metal Key), its icons and its banners, and
// workshop area 197000.
func keyFixture(t *testing.T) *fixture {
	t.Helper()
	f, _ := placesFixture(t)
	b, _ := json.Marshal(map[string]any{"4NG79sX1": []map[string]string{metalKeyRow()}})
	writeFile(t, filepath.Join(f.dir, "mst", "dungeon_key_mst.json"), b)
	writeFile(t, filepath.Join(f.game, "content", "dungeon_key", "metal_king_key.png"), pngOf(t, 102, 102, 1))
	writeFile(t, filepath.Join(f.game, "content", "dungeon_key", "metal_king_key_s.png"), pngOf(t, 40, 40, 1))
	for _, name := range []string{"sp_quest_banner_guerrilla.png", "sp_quest_banner_guerrilla_seal.png"} {
		writeFile(t, filepath.Join(f.game, "content", "dungeon", name), pngOf(t, 640, 224, 61))
	}
	if _, err := f.s.Create(ctx, f.actor, "zone", Form{"id": "197000", "template": "100001", "name": "Atelier Zone",
		"plate": "sp_quest_banner_teles_2.png", "order": "50000", "parent": "0"}); err != nil {
		t.Fatal(err)
	}
	return f
}

// keyProblems returns the validation problems that mention the key or a tier.
func keyProblems(t *testing.T, f *fixture, d *Draft) []string {
	t.Helper()
	j, err := f.s.Judge(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range ens(j.Problems) {
		if strings.Contains(p, "tier") || strings.Contains(p, "dungeon_key") || strings.Contains(p, "Key:") {
			out = append(out, p)
		}
	}
	return out
}

// TestDungeonKey checks the optional key of a workshop dungeon: the template key fills the empty
// fields, the rejections, the tier missions validated at publication (a future mission accepted on
// save), the icons and images uploaded or copied from the template, the exact published
// dungeon_key_mst row (columns of the game's keys, last field of the tiers empty, key named in the
// file), no Vortex days, a published key that cannot be removed.
func TestDungeonKey(t *testing.T) {
	f := keyFixture(t)
	form, err := f.s.NewFormWith(ctx, "dungeon", "", Form{"zone": "197000"})
	if err != nil {
		t.Fatal(err)
	}
	form["name"] = "Atelier Dungeon"
	if form.Get("key_template") != "" {
		t.Fatalf("a new dungeon has a key: %v", form)
	}
	g := form.Clone()
	g["key_template"] = "1"
	// The template key fills the empty fields; without missions, no tier is offered.
	if _, err := f.s.Create(ctx, f.actor, "dungeon", g); !slices.Equal(fieldsOf(err), []string{"key_tiers"}) {
		t.Fatalf("key without a tier: %v", err)
	}
	g["key_tiers"] = "1:Atelier Parade:970000"
	d, err := f.s.Create(ctx, f.actor, "dungeon", g)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"key_name": "Atelier Dungeon Key", "key_icon": "metal_king_key.png", "key_icon_small": "metal_king_key_s.png",
		"key_open": "sp_quest_banner_guerrilla.png", "key_closed": "sp_quest_banner_guerrilla_seal.png", "key_tiers": "1:Atelier Parade:970000"}
	for k, v := range want {
		if d.Form.Get(k) != v {
			t.Errorf("%s: %q, want %q", k, d.Form.Get(k), v)
		}
	}
	// The tier's mission does not exist yet: saved, rejected at validation.
	if p := keyProblems(t, f, d); len(p) != 1 || !strings.Contains(p[0], "970000") || !strings.Contains(p[0], "does not exist yet") {
		t.Fatalf("tier without a mission: %v", p)
	}

	// The rejections.
	bad := func(field, value string) Form {
		h := d.Form.Clone()
		h["id"] = "970010"
		h["key_tiers"] = "1:Atelier Parade:970010"
		h[field] = value
		return h
	}
	for _, c := range []struct {
		form Form
		want string
	}{
		{bad("days", "sat"), "days"}, {bad("key_template", "99"), "key_template"}, {bad("key_name", "MST_KEY"), "key_name"},
		{bad("key_name", "Imp Key"), "key_name"}, {bad("key_name", "Clé"), "key_name"}, {bad("key_tiers", "2:Atelier Parade:970010"), "key_tiers"},
		{bad("key_tiers", "1:A:970010/3:B:970011/5:C:970012/1:D:970013"), "key_tiers"}, {bad("key_tiers", "Atelier Parade"), "key_tiers"},
		{bad("key_tiers", "0:Atelier Parade:970010"), "key_tiers"}, {bad("key_tiers", "1:Parade é:970010"), "key_tiers"},
		{bad("key_tiers", "1:A:970010/1:B:970011"), "key_tiers"}, {bad("key_tiers", "1:A:970010,970010"), "key_tiers"},
		{bad("key_tiers", "1:A:100660"), "key_tiers"}, {bad("key_tiers", "1:A:970020"), "key_tiers"},
		{bad("key_tiers", "60:A:970010"), "key_tiers"}, {bad("key_tiers", "1:A:x"), "key_tiers"},
		{bad("key_icon", "cle.jpg"), "key_icon"}, {bad("key_icon_small", "../x.png"), "key_icon_small"},
		{bad("key_open", "x.jpg"), "key_open"}, {bad("key_closed", "a b.png"), "key_closed"},
	} {
		if _, err := f.s.Create(ctx, f.actor, "dungeon", c.form); !slices.Contains(fieldsOf(err), c.want) {
			t.Errorf("%s = %q: %v", c.want, c.form.Get(c.want), err)
		}
	}

	// The missions: 970000 in the tier, 970001 in none.
	mission := func(id string) *Draft {
		t.Helper()
		mf, err := f.s.NewFormWith(ctx, "mission", "", Form{"dungeon": "970000"})
		if err != nil {
			t.Fatal(err)
		}
		mf["id"], mf["name"] = id, "Atelier Lv. "+id
		m, err := f.s.Create(ctx, f.actor, "mission", mf)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	m0, m1 := mission("970000"), mission("970001")
	if p := keyProblems(t, f, m0); len(p) != 0 {
		t.Errorf("tier mission: %v", p)
	}
	if p := keyProblems(t, f, m1); len(p) != 1 || !strings.Contains(p[0], "970001") || !strings.Contains(p[0], "in none of its tiers") {
		t.Errorf("mission outside the tiers: %v", p)
	}
	d, _ = f.s.Get(ctx, d.ID)
	if p := keyProblems(t, f, d); len(p) != 1 || !strings.Contains(p[0], "970001") || !strings.Contains(p[0], "is in no tier") {
		t.Errorf("dungeon, a mission outside the tiers: %v", p)
	}
	h := d.Form.Clone()
	h["key_tiers"] = "1:Atelier Parade:970000 / 3:Super Atelier Parade:970000,970001"
	if d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, h); err != nil {
		t.Fatal(err)
	}
	if p := keyProblems(t, f, d); len(p) != 0 {
		t.Errorf("dungeon, complete tiers: %v", p)
	}
	if p := keyProblems(t, f, m1); len(p) != 0 {
		t.Errorf("mission added to the tier: %v", p)
	}

	// What is published: the key row, its key named in the file; no Vortex days.
	all, _ := f.s.List(ctx)
	pending := map[int64]bool{}
	for _, x := range all {
		pending[x.ID] = true
	}
	changes, err := f.s.changes(f.s.env(ctx), all, pending)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Key  []string            `json:"key"`
		Rows []map[string]string `json:"rows"`
	}
	if err := json.Unmarshal(contentOf(changes, "server/mst/dungeon_key_mst.json"), &file); err != nil {
		t.Fatalf("dungeon_key_mst.json: %v", err)
	}
	row := metalKeyRow()
	for col, v := range map[string]string{"16KMNJLb": "9000", "BM29ZgnK": "Atelier Dungeon Key", "MHx05sXt": "970000",
		"CR6aKWg8": "1:1:Atelier Parade:970000:/3:1:Super Atelier Parade:970000,970001:"} {
		row[col] = v
	}
	if !slices.Equal(file.Key, []string{"16KMNJLb"}) || len(file.Rows) != 1 || !maps.Equal(file.Rows[0], row) {
		t.Errorf("published row: %+v", file)
	}
	if v := contentOf(changes, "server/vortex.json"); strings.Contains(string(v), "970000") {
		t.Errorf("Vortex days of a key dungeon: %s", v)
	}

	// Once published, the key cannot be removed; it can be modified.
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_drafts SET published_form = form, published_at = 1 WHERE id = $1;", d.ID); err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	h = d.Form.Clone()
	h["key_template"] = ""
	if _, err := f.s.Save(ctx, f.actor, d.ID, d.Revision, h); !slices.Contains(fieldsOf(err), "key_template") {
		t.Errorf("key removed: %v", err)
	}
	h = d.Form.Clone()
	h["key_name"] = "Atelier Dungeon Key II"
	if d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, h); err != nil {
		t.Fatalf("key changed: %v", err)
	}

	// The key files: the uploaded icon (its name derived from the content), the small one copied
	// from the template's under a new name, a closed image with the wrong dimensions rejected.
	icon := pngOf(t, 102, 102, 33)
	h = d.Form.Clone()
	h["key_icon_small"] = "workshop_key_small_970000.png"
	if d, err = f.s.SaveWithFiles(ctx, f.actor, d.ID, d.Revision, h, map[string][]byte{"key_icon": icon}); err != nil {
		t.Fatal(err)
	}
	if want := "workshop_key_970000_" + shaHex(icon)[:8] + ".png"; d.Form.Get("key_icon") != want {
		t.Fatalf("icon sent: %q, want %q", d.Form.Get("key_icon"), want)
	}
	states := func() map[string]SlotState {
		t.Helper()
		j, err := f.s.Judge(ctx, d)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]SlotState{}
		for _, st := range j.Files {
			out[st.Slot.Path] = st
		}
		return out
	}
	st := states()
	if a, b := st["dungeon_key/"+d.Form.Get("key_icon")], st["dungeon_key/workshop_key_small_970000.png"]; a.State != FileToWrite ||
		b.State != FileMissing || b.Slot.Model != "dungeon_key/metal_king_key_s.png" || st["dungeon/sp_quest_banner_guerrilla.png"].State != FileInGame {
		t.Fatalf("key files: %+v", st)
	}
	if n, err := f.s.CopyModelFiles(ctx, f.actor, d.ID); err != nil || n != 1 {
		t.Fatalf("template copy: %d %v", n, err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	if b := states()["dungeon_key/workshop_key_small_970000.png"]; b.State != FileToWrite || b.File == nil || b.File.Source != "copy:dungeon_key/metal_king_key_s.png" {
		t.Fatalf("small icon copied: %+v", b)
	}
	if _, err := f.s.SaveWithFiles(ctx, f.actor, d.ID, d.Revision, d.Form, map[string][]byte{"key_closed": pngOf(t, 640, 200, 3)}); !strings.Contains(inputField(err, "key_closed_file"), "640 × 224") {
		t.Fatalf("closed image too small: %v", err)
	}

	// The key id of a dungeon (9000 + (id − 970000) / 10) already taken by a hand-written key.
	writeFile(t, filepath.Join(f.root, "server", "mst", "dungeon_key_mst.json"),
		[]byte(`{"key":["16KMNJLb"],"rows":[{"16KMNJLb":"9001","BM29ZgnK":"Atelier Key","MHx05sXt":"100660"}]}`))
	if keyIDOf("970010") != "9001" || keyIDOf("979890") != "9989" || keyIDOf("100660") != "" {
		t.Errorf("key ids: %s %s %q", keyIDOf("970010"), keyIDOf("979890"), keyIDOf("100660"))
	}
	if _, err := f.s.Create(ctx, f.actor, "dungeon", bad("key_name", "Other Key")); !strings.Contains(fieldErrors(err), "9001, is already that of a key") {
		t.Errorf("key id taken: %v", err)
	}
}

// TestFormEqualEmpty checks that an absent field equals an empty field.
func TestFormEqualEmpty(t *testing.T) {
	if !(Form{"a": "1"}).Equal(Form{"a": "1", "key_template": ""}) || !(Form{"a": "1", "b": ""}).Equal(Form{"a": "1"}) {
		t.Error("an empty field differs from a missing field")
	}
	if (Form{"a": "1"}).Equal(Form{"a": "1", "b": "x"}) || (Form{"a": "1"}).Equal(Form{"a": "2"}) {
		t.Error("different forms equal")
	}
}
