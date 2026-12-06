package workshop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/overlay"
)

// itemRowJSON returns an item_mst row (27 columns, all as text), with changed columns.
func itemRowJSON(id, sort, icon string, changes map[string]string) map[string]string {
	row := map[string]string{"kixHbe54": id, "c7Z6xDB2": "Cure", "kP3zJ9Ra": "Cure", "h0K7wjeH": sort, "LH7JB1xI": "0",
		"Mt3Y0bo5": icon, "92udyUrJ": "0", "97yTNbfr": "1", "7ofj5xa1": "1", "XuJL4pc5": "2000", "EIN6D3xJ": "0",
		"eKtE6k0n": "10", "y4jAZ9nI": "0", "0UwMg18F": "3", "moWQ30GH": "1", "6E2fGPWT": "1", "hjAy9St3": "2",
		"2Smu5Mtq": "100,120,0,0", "m9gd5h1u": "99", "t1i2vIbT": "10", "S4ezp6uK": "1", "qp37xTDh": "Heals",
		"ZC0msu2L": "Heals a unit & more", "ZKQ1X69a": "0", "PEhNd0B4": "0", "jkldTrhL": "0", "rNmJkH6K": "0"}
	for k, v := range changes {
		row[k] = v
	}
	return row
}

// kindFixture is the workshop fixture with its shipped kinds, plus summon_ticket_v2_mst (0, 1
// whose icon is missing, 1000 whose icon is a game file), gacha_mst (2000, 3000), item_mst (20000
// heal, 30000 sphere) and their icons; a game file "ailleurs.png" known to the name index.
func kindFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	writeFile(t, filepath.Join(f.dir, "mst", "summon_ticket_v2_mst.json"), []byte(`{"hE1d083b":[`+
		`{"b0D2iq2d":"0","7Ffmi96v":"","s35idar9":null,"b38adb8i":null},`+
		`{"b0D2iq2d":"1","7Ffmi96v":"2000","s35idar9":"Spring","b38adb8i":"spring.png"},`+
		`{"b0D2iq2d":"1000","7Ffmi96v":"3000","s35idar9":"Summer Ticket","b38adb8i":"summer_icon.png","JRqU2bS6":"3"}]}`))
	writeFile(t, filepath.Join(f.dir, "mst", "gacha_mst.json"), []byte(`{"5Y4GJeo3":[{"7Ffmi96v":"2000","4N27mkt1":"Rare"},{"7Ffmi96v":"3000","4N27mkt1":"Fire"}]}`))
	items, _ := json.Marshal(map[string][]map[string]string{"2C7LDzYk": {
		itemRowJSON("20000", "1", "item_thum_1.png", nil),
		itemRowJSON("30000", "3", "sphere_thum_1.png", map[string]string{"c7Z6xDB2": "Famous Blade", "kP3zJ9Ra": "Famous Blade",
			"92udyUrJ": "1", "hjAy9St3": "1", "2Smu5Mtq": "5,0,0,0,0", "m9gd5h1u": "1", "t1i2vIbT": "1", "qp37xTDh": "Boosts Atk by 5%"}),
	}})
	writeFile(t, filepath.Join(f.dir, "mst", "item_mst.json"), items)
	writeFile(t, filepath.Join(f.game, "content", "summon_ticket_v2", "summer_icon.png"), pngOf(t, 98, 98, 30))
	writeFile(t, filepath.Join(f.game, "content", "item", "item_thum_1.png"), pngOf(t, 98, 98, 40))
	writeFile(t, filepath.Join(f.game, "content", "item", "sphere_thum_1.png"), pngOf(t, 98, 98, 50))
	writeFile(t, filepath.Join(f.game, "content", "autre", "ailleurs.png"), pngOf(t, 4, 4, 1))
	f.s.cfg.GameHasName = func(n string) bool {
		return n == "ailleurs.png" || n == "summer_icon.png" || n == "item_thum_1.png" || n == "sphere_thum_1.png"
	}
	return f
}

// TestTicketKind (batch AT3) checks the form of a new ticket (first free id, template ticket whose
// icon is a game file), the rejections, the icon reused or new (uploaded, copied), the dry-run
// validation, the merge by key into server/mst/summon_ticket_v2_mst.json next to what the Gates ›
// Tickets page writes there, and an icon renamed after publication.
func TestTicketKind(t *testing.T) {
	f := kindFixture(t)
	form, err := f.s.NewForm(ctx, "ticket", "")
	if err != nil || form.Get("id") != "9000" || form.Get("template") != "1000" || form.Get("gate") != "3000" ||
		form.Get("icon") != "summer_icon.png" || form.Get("name") != "" {
		t.Fatalf("new form: %v %v", form, err)
	}
	for _, c := range []struct {
		edit map[string]string
		want string
	}{
		{map[string]string{"id": "1000"}, "id: The summon ticket id ranges from 9000 to 9999"},
		{map[string]string{"template": "77"}, "template: The template ticket 77 is not in summon_ticket_v2_mst"},
		{map[string]string{"gate": "9"}, "gate: The gate 9 is not in gacha_mst"},
		{map[string]string{"gate": "abc"}, "gate: The gate is a numeric id"},
		{map[string]string{"name": strings.Repeat("x", 101)}, "name: Name: 100 characters at most"},
		{map[string]string{"icon": "a/b.png"}, "icon: The file name has only letters"},
		{map[string]string{"icon": "icone.gif"}, "icon: The file name ends with \".png\""},
		{map[string]string{"icon": "ailleurs.png"}, "icon: A game file is already called ailleurs.png"},
	} {
		in := form.Clone()
		in["name"] = "Atelier Ticket"
		for k, v := range c.edit {
			in[k] = v
		}
		if _, err := f.s.Create(ctx, f.actor, "ticket", in); !strings.Contains(fieldErrors(err), c.want) {
			t.Errorf("%v: %q, want %q", c.edit, fieldErrors(err), c.want)
		}
	}

	// The template's icon reused as is: nothing to upload, ready.
	form["name"] = "Atelier Ticket"
	d, err := f.s.Create(ctx, f.actor, "ticket", form)
	if err != nil {
		t.Fatal(err)
	}
	j, err := f.s.Judge(ctx, d)
	if err != nil || j.Status != VerdictReady || len(j.Files) != 1 || j.Files[0].State != FileInGame {
		t.Fatalf("judgement, game icon: %+v %v", j, err)
	}
	// A new icon: to be provided, then copied from the template's.
	form["icon"] = "atelier_ticket_9000.png"
	if d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, form); err != nil || d.Verdict != VerdictIncomplete {
		t.Fatalf("new icon: %+v %v", d, err)
	}
	j, _ = f.s.Judge(ctx, d)
	slot := j.Files[0].Slot
	if slot.Name != "icon-atelier_ticket_9000.png" || slot.Path != "summon_ticket_v2/atelier_ticket_9000.png" ||
		slot.Model != "summon_ticket_v2/summer_icon.png" || j.Files[0].ModelW != 98 {
		t.Fatalf("slot: %+v", j.Files[0])
	}
	if _, err := f.s.CopyGameFile(ctx, f.actor, d.ID, slot.Name, slot.Model); err != nil {
		t.Fatal(err)
	}
	// Going back to the game icon makes the pending file (and the upload) leave.
	form["icon"] = "summer_icon.png"
	d, _ = f.s.Get(ctx, d.ID)
	if d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, form); err != nil || len(d.Files) != 0 || d.Verdict != VerdictReady {
		t.Fatalf("back to the game icon: %+v %v", d, err)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_workshop_files;"); n != 0 {
		t.Fatalf("%d pending file(s)", n)
	}
	if entries, _ := os.ReadDir(filepath.Join(f.root, "workshop", "uploads")); len(entries) != 0 {
		t.Fatalf("upload not emptied: %v", entries)
	}
	form["icon"] = "atelier_ticket_9000.png"
	if d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, form); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, slot.Name, pngOf(t, 98, 98, 77), "upload"); err != nil {
		t.Fatal(err)
	}

	// The Gates › Tickets page wrote a row: it remains after publication.
	ch, err := f.ov.MstChange("summon_ticket_v2_mst.json", overlay.MstEdit{Upsert: []overlay.Row{{"b0D2iq2d": "1", "7Ffmi96v": "3000",
		"s35idar9": "Spring W7", "b38adb8i": "spring.png"}}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.ov.Write(ctx, f.actor, overlay.OriginAdmin, "ticket 1", []overlay.Change{ch}); err != nil {
		t.Fatal(err)
	}
	p, err := f.s.Plan(ctx)
	if err != nil || p.Blocked() || len(p.ToWrite()) != 1 || len(p.Changes) != 1 || p.Changes[0].Path != "server/mst/summon_ticket_v2_mst.json" {
		t.Fatalf("plan: %+v %v", p, err)
	}
	if _, err := f.s.Publish(ctx, f.actor, p.Key); err != nil {
		t.Fatal(err)
	}
	text, _ := os.ReadFile(filepath.Join(f.root, "server", "mst", "summon_ticket_v2_mst.json"))
	var file struct {
		Key  []string            `json:"key"`
		Rows []map[string]string `json:"rows"`
	}
	if err := json.Unmarshal(text, &file); err != nil || len(file.Rows) != 2 || file.Rows[0]["s35idar9"] != "Spring W7" {
		t.Fatalf("override: %v %s", err, text)
	}
	want := map[string]string{"b0D2iq2d": "9000", "7Ffmi96v": "3000", "s35idar9": "Atelier Ticket", "b38adb8i": "atelier_ticket_9000.png", "JRqU2bS6": "3"}
	for k, v := range want {
		if file.Rows[1][k] != v {
			t.Fatalf("published row: %v, want %v", file.Rows[1], want)
		}
	}
	if _, err := os.Stat(filepath.Join(ContentRoot(f.root), "content", "summon_ticket_v2", "atelier_ticket_9000.png")); err != nil {
		t.Fatalf("published icon: %v", err)
	}
	if v := f.ov.VerdictNow("server/mst/summon_ticket_v2_mst.json"); v.Refused() {
		t.Fatalf("override verdict: %+v", v)
	}

	// Published: a renamed icon is another file; the old one stays published.
	d, _ = f.s.Get(ctx, d.ID)
	form["icon"] = "atelier_ticket_9000b.png"
	if d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, form); err != nil || d.Verdict != VerdictIncomplete {
		t.Fatalf("renamed icon: %+v %v", d, err)
	}
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "icon-atelier_ticket_9000b.png", pngOf(t, 98, 98, 78), "upload"); err != nil {
		t.Fatalf("deposit of the renamed icon: %v", err)
	}
	p, _ = f.s.Plan(ctx)
	if p.Blocked() || len(p.ToWrite()) != 1 || p.ToWrite()[0].Slot.Path != "summon_ticket_v2/atelier_ticket_9000b.png" {
		t.Fatalf("plan of the renamed icon: %+v", p)
	}
}

// TestTwoContentsOneFile (batch AT3) checks that with two contents uploading different files at
// the same path, the publication is rejected.
func TestTwoContentsOneFile(t *testing.T) {
	f := kindFixture(t)
	for i, id := range []string{"9000", "9001"} {
		d, err := f.s.Create(ctx, f.actor, "ticket", Form{"id": id, "template": "1000", "name": "T", "icon": "meme.png"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.Deposit(ctx, f.actor, d.ID, "icon-meme.png", pngOf(t, 98, 98, uint8(90+i)), "upload"); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := f.s.Plan(ctx); err != nil || !p.Blocked() || !strings.Contains(strings.Join(ens(p.Problems), "; "), "also receives another file") {
		t.Fatalf("plan: %+v %v", p, err)
	}
}

// TestItemKind (batch AT4) checks the form of a new item (first free id outside item_mst and the
// bundles, template fields), the rejections (type, bounds, stack, effect format, sphere, icon),
// the row published by X17 (27 columns as text, the template's kept), the type frozen after
// publication.
func TestItemKind(t *testing.T) {
	f := kindFixture(t)
	// An imported bundle takes 900001; the item_mst overlay takes 900002.
	writeFile(t, filepath.Join(f.root, "server", "client_units.json"), []byte(`{"format":1,"items":["900001"],"rows":{"item_mst.json":[{"kixHbe54":"900001"}]}}`))
	over, _ := json.Marshal(map[string]any{"format": 1, "table": "item_mst.json", "rows": []map[string]string{itemRowJSON("900002", "2", "item_thum_1.png", nil)}})
	writeFile(t, filepath.Join(f.root, "server", "mst", "item_mst.json"), over)

	form, err := f.s.NewForm(ctx, "item", "")
	if err != nil || form.Get("id") != "900003" || form.Get("template") != "20000" || form.Get("kind") != "1" || form.Get("name") != "Cure" ||
		form.Get("parameters") != "100,120,0,0" || form.Get("icon") != "item_thum_1.png" || form.Get("stack") != "99" {
		t.Fatalf("new form: %v %v", form, err)
	}
	sphere, err := f.s.NewForm(ctx, "item", "30000")
	if err != nil || sphere.Get("kind") != "3" || sphere.Get("category") != "1" || sphere.Get("effects") != "1" {
		t.Fatalf("form of a sphere: %v %v", sphere, err)
	}
	for _, c := range []struct {
		base Form
		edit map[string]string
		want string
	}{
		{form, map[string]string{"id": "900001"}, "id: The id 900001 is already taken in the game tables"},
		{form, map[string]string{"id": "900002"}, "id: The id 900002 is already taken in the game tables"},
		{form, map[string]string{"id": "20001"}, "id: The item id ranges from 900001 to 999999"},
		{form, map[string]string{"template": "30000"}, "template: The template item 30000 is of sort 3; that of this content is 1"},
		{form, map[string]string{"template": "12"}, "template: The template item 12 is not in item_mst"},
		{form, map[string]string{"kind": "9", "template": ""}, "kind: The sort ranges from 1 to 6"},
		{form, map[string]string{"rarity": "9"}, "rarity: Rarity: an integer from 0 to 7"},
		{form, map[string]string{"price": "-1"}, "price: Sale price: an integer from 0 to 2147483647"},
		{form, map[string]string{"stack": "50"}, "stack: Maximum stack: a value among 1, 99, 999"},
		{form, map[string]string{"equippable": "100"}, "equippable: Number equippable: an integer from 0 to 99"},
		{form, map[string]string{"category": "2"}, "category: The sphere category is 0"},
		{form, map[string]string{"effects": "2@3"}, "parameters: The types have 2 group(s) separated by \"@\", the parameters 1"},
		{form, map[string]string{"description": "a\nb"}, "description: Short description: a single line"},
		{form, map[string]string{"icon": "ailleurs.png"}, "icon: A game file is already called ailleurs.png"},
		{sphere, map[string]string{"effects": "x"}, "effects: A sphere has the shape of those of the game"},
		{sphere, map[string]string{"category": "15"}, "category: Sphere category: an integer from 0 to 14"},
	} {
		in := c.base.Clone()
		for k, v := range c.edit {
			in[k] = v
		}
		if _, err := f.s.Create(ctx, f.actor, "item", in); !strings.Contains(fieldErrors(err), c.want) {
			t.Errorf("%v: %q, want %q", c.edit, fieldErrors(err), c.want)
		}
	}

	// A new sphere: effect changed, new icon copied from the template's.
	sphere["name"], sphere["short_name"], sphere["parameters"], sphere["icon"] = "Atelier Blade", "A. Blade", "100,0,0,0,0", "atelier_item_900003.png"
	sphere["description"] = "Boosts Atk by 100% & <more>"
	d, err := f.s.Create(ctx, f.actor, "item", sphere)
	if err != nil {
		t.Fatal(err)
	}
	if d.Ident != "900003" || d.Verdict == VerdictReady {
		t.Fatalf("draft: %+v", d)
	}
	if _, err := f.s.CopyGameFile(ctx, f.actor, d.ID, "icon-atelier_item_900003.png", "item/sphere_thum_1.png"); err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	drafts, _ := f.s.List(ctx)
	changes, err := f.s.changes(f.s.env(ctx), drafts, map[int64]bool{d.ID: true})
	if err != nil || len(changes) != 1 || changes[0].Path != overlay.PathClientUnitsWorkshop {
		t.Fatalf("changes: %+v %v", changes, err)
	}
	var file struct {
		Format int                            `json:"format"`
		Items  []string                       `json:"items"`
		Rows   map[string][]map[string]string `json:"rows"`
	}
	if err := json.Unmarshal(changes[0].Content, &file); err != nil || len(file.Items) != 1 || file.Items[0] != "900003" ||
		len(file.Rows) != 1 || len(file.Rows["item_mst.json"]) != 1 {
		t.Fatalf("server/client_units_workshop.json: %v\n%s", err, changes[0].Content)
	}
	row := file.Rows["item_mst.json"][0]
	want := itemRowJSON("900003", "3", "atelier_item_900003.png", map[string]string{"c7Z6xDB2": "Atelier Blade", "kP3zJ9Ra": "A. Blade",
		"92udyUrJ": "1", "hjAy9St3": "1", "2Smu5Mtq": "100,0,0,0,0", "m9gd5h1u": "1", "t1i2vIbT": "1", "qp37xTDh": "Boosts Atk by 100% & <more>"})
	if len(row) != 27 {
		t.Fatalf("row: %d columns", len(row))
	}
	for k, v := range want {
		if row[k] != v {
			t.Fatalf("row: %s = %q, want %q\n%v", k, row[k], v, row)
		}
	}
	if !strings.Contains(string(changes[0].Content), "& <more>") {
		t.Fatalf("escaped text:\n%s", changes[0].Content)
	}
	// The dry-run validation goes through X9 (rejected here: the fixture lacks the unit tables).
	if j, err := f.s.Judge(ctx, d); err != nil || j.Status != VerdictRefused || !strings.Contains(en(j.Text), "client_units_workshop.json") {
		t.Fatalf("judgement: %+v %v", j, err)
	}

	// Published (by hand, for the test): the type no longer changes.
	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_drafts SET published_form = form WHERE id = $1;", d.ID); err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	other := sphere.Clone()
	other["template"], other["kind"], other["category"] = "20000", "1", "0"
	if _, err := f.s.Save(ctx, f.actor, d.ID, d.Revision, other); !strings.Contains(fieldErrors(err), "kind: A published item keeps its sort (3)") {
		t.Fatalf("sort changed after publication: %q", fieldErrors(err))
	}
}
