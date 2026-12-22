package workshop

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

// withKindTables adds item_mst (20000 healing, 30000 sphere), summon_ticket_v2_mst (1000),
// gacha_mst (3000) and their icons, next to the token fixture.
func withKindTables(t *testing.T, e *env) {
	t.Helper()
	dir := filepath.Dir(e.root)
	row := func(id, sort, icon, name, cat, effects, params, stack string) string {
		return `{"kixHbe54":"` + id + `","c7Z6xDB2":"` + name + `","kP3zJ9Ra":"` + name + `","h0K7wjeH":"` + sort + `","LH7JB1xI":"0",` +
			`"Mt3Y0bo5":"` + icon + `","92udyUrJ":"` + cat + `","97yTNbfr":"1","7ofj5xa1":"1","XuJL4pc5":"1","EIN6D3xJ":"0","eKtE6k0n":"10",` +
			`"y4jAZ9nI":"0","0UwMg18F":"0","moWQ30GH":"1","6E2fGPWT":"1","hjAy9St3":"` + effects + `","2Smu5Mtq":"` + params + `",` +
			`"m9gd5h1u":"` + stack + `","t1i2vIbT":"1","S4ezp6uK":"1","qp37xTDh":"Short","ZC0msu2L":"Long","ZKQ1X69a":"0","PEhNd0B4":"0",` +
			`"jkldTrhL":"0","rNmJkH6K":"0"}`
	}
	writeFile(t, filepath.Join(dir, "mst", "item_mst.json"), []byte(`{"2C7LDzYk":[`+
		row("20000", "1", "item_thum_1.png", "Cure", "0", "2", "100,120,0,0", "99")+","+
		row("30000", "3", "sphere_thum_1.png", "Famous Blade", "1", "1", "5,0,0,0,0", "1")+`]}`))
	writeFile(t, filepath.Join(dir, "mst", "summon_ticket_v2_mst.json"),
		[]byte(`{"hE1d083b":[{"b0D2iq2d":"1000","7Ffmi96v":"3000","s35idar9":"Summer Ticket","b38adb8i":"summer_icon.png"}]}`))
	writeFile(t, filepath.Join(dir, "mst", "gacha_mst.json"), []byte(`{"5Y4GJeo3":[{"7Ffmi96v":"3000","4N27mkt1":"Fire"}]}`))
	game := filepath.Join(dir, "game", "content")
	writeFile(t, filepath.Join(game, "item", "item_thum_1.png"), pngOf(t, 98, 98, 1))
	writeFile(t, filepath.Join(game, "item", "sphere_thum_1.png"), pngOf(t, 98, 98, 2))
	writeFile(t, filepath.Join(game, "summon_ticket_v2", "summer_icon.png"), pngOf(t, 98, 98, 3))
}

// TestKindPages (batches AT3 and AT4) checks the sections of the item and the ticket; the form
// of a new item (template to choose, fixed kind, selector restricted to the kind, stack list,
// descriptions in a text area); a ticket created, ready with the template's icon; a rejection
// keeps the input.
func TestKindPages(t *testing.T) {
	e := newEnv(t)
	withKindTables(t, e)
	b := e.owner()
	checkPage(t, "/workshop", b.get("/workshop"), "No draft", `href="/workshop/new?kind=item"`,
		`href="/workshop/new?kind=ticket"`)
	checkPage(t, "new item", b.get("/workshop/new?kind=item&template=30000"), "Start from another template",
		`<input class="input mono" id="m-template" name="template" value="30000" maxlength="10" data-pick="items"`,
		`name="template" value="30000" maxlength="10" data-pick="items:3"`, `id="f-kind" name="kind" value="3" maxlength="2" readonly`,
		`<select class="select" id="f-stack" name="stack" required`, `<option value="1" selected>1</option>`,
		`<textarea class="textarea" id="f-description" name="description" rows="3" maxlength="400"`, `value="Famous Blade"`,
		`name="id" value="900001"`)
	checkPage(t, "new ticket", b.get("/workshop/new?kind=ticket"), `name="template" value="1000"`, `data-pick="tickets"`,
		`data-pick="gates"`, `name="icon" value="summer_icon.png"`)

	// A rejection keeps the input (the chosen stack).
	obj := url.Values{"workshop_kind": {"item"}, "id": {"900001"}, "template": {"20000"}, "name": {"X"}, "short_name": {"X"}, "rarity": {"9"},
		"price": {"1"}, "stack": {"999"}, "equippable": {"1"}, "category": {"0"}, "effects": {"2"}, "parameters": {"1"}, "icon": {"item_thum_1.png"}}
	// The browser sends both fields: the content kind (workshop_kind) and the item's kind
	// (kind, read-only, taken from the template). Mixing them up rejected every item (seen in a
	// browser on 2026-11-16).
	obj["kind"] = []string{"1"}
	r := b.post("/workshop/new?kind=item", "/workshop/new", obj)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Rarity: an integer from 0 to 7") ||
		!strings.Contains(r.body, `<option value="999" selected>`) || strings.Contains(r.body, "2 characters at most") {
		t.Fatalf("item rejection: %d", r.code)
	}
	obj["rarity"] = []string{"1"}
	if r := b.post("/workshop/new?kind=item", "/workshop/new", obj); r.code != http.StatusSeeOther {
		t.Fatalf("item with both \"kind\" fields: %d\n%s", r.code, r.body)
	}

	r = b.post("/workshop/new?kind=ticket", "/workshop/new", url.Values{"workshop_kind": {"ticket"}, "id": {"9000"}, "template": {"1000"},
		"gate": {"3000"}, "name": {"Atelier Ticket"}, "icon": {"summer_icon.png"}})
	if r.code != http.StatusSeeOther {
		t.Fatalf("ticket: %d\n%s", r.code, r.body)
	}
	checkPage(t, "ticket", b.get(r.loc), "Atelier Ticket", `<span class="mono">9000</span>`, "ready to publish", "content/summon_ticket_v2/summer_icon.png", "game file")
}

// multipart sends a multipart form (fields, and the file data under fileField if it is not
// nil), as the browser sends it.
func (b *browser) multipart(from, path string, fields url.Values, fileField string, data []byte) resp {
	b.e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("csrf", b.csrf(from))
	for k, vs := range fields {
		for _, v := range vs {
			_ = mw.WriteField(k, v)
		}
	}
	if data != nil {
		w, _ := mw.CreateFormFile(fileField, "icon.png")
		_, _ = w.Write(data)
	} else {
		// A file field left empty: the browser sends a part without a file name.
		w, _ := mw.CreateFormField(fileField)
		_, _ = w.Write(nil)
	}
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return b.send(req)
}

func (e *env) count(sql string) int64 {
	e.t.Helper()
	res, err := e.db.Exec(ctx, sql)
	if err != nil {
		e.t.Fatal(err)
	}
	return res.At(0).Int64("n")
}

// TestIconUploadInForm (batch 135) checks a ticket's icon sent with the creation form then the
// edit form; an invalid PNG rejected without saving anything; the image selector and the
// explanation of the three ways to provide an icon; the token keeps its drop zone.
func TestIconUploadInForm(t *testing.T) {
	e := newEnv(t)
	withKindTables(t, e)
	b := e.owner()
	checkPage(t, "new ticket", b.get("/workshop/new?kind=ticket"), `enctype="multipart/form-data"`,
		`name="icon" value="summer_icon.png" maxlength="100" data-pick="images:summon_ticket_v2" spellcheck="false" autocomplete="off" data-pick-workshop="0"`,
		`<input class="input" type="file" id="f-icon_file" name="icon_file" accept="image/png" aria-describedby="f-icon-help">`,
		`<label for="f-icon_file">`, "Three ways to provide the icon: keep the template&#39;s, choose another one from the game",
		"nothing goes into the game before &#34;Publish&#34;")
	checkPage(t, "new item", b.get("/workshop/new?kind=item&template=20000"), `data-pick="images:item"`, `name="icon_file"`)
	// The token (batch UN1): its five files can be attached from the new form, all at once
	// (recognized by their name) or one by one, or copied from the template; no upload field.
	tok := b.get("/workshop/new?kind=token")
	checkPage(t, "new token", tok, `enctype="multipart/form-data"`, `name="files" multiple accept="image/png"`,
		`data-slot="item_icon" data-slot-label="Item icon (98 × 98)" data-match="^event_token_\d&#43;_item_icon\.png$" data-target="event_token_9000_item_icon.png"`,
		`name="file_label2" accept="image/png"`, `name="copy_template" value="1"`)
	if strings.Contains(tok.body, "_file\"") {
		t.Error("the token form offers an upload field")
	}

	ticket := url.Values{"workshop_kind": {"ticket"}, "id": {"9000"}, "template": {"1000"}, "gate": {"3000"}, "name": {"Atelier Ticket"},
		"icon": {"summer_icon.png"}}
	// An invalid PNG: rejected, nothing saved, the file to attach again.
	r := b.multipart("/workshop/new?kind=ticket", "/workshop/new", ticket, "icon_file", []byte("not an image"))
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Icon sent rejected: This is not a PNG image") ||
		!strings.Contains(r.body, `href="#f-icon_file"`) || !strings.Contains(r.body, "Attach the icon again") ||
		!strings.Contains(r.body, `name="icon_file" accept="image/png" aria-describedby="f-icon-help" aria-invalid="true"`) {
		t.Fatalf("invalid PNG: %d\n%s", r.code, r.body)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_workshop_drafts;") + e.count("SELECT COUNT(*) AS n FROM admin_workshop_files;"); n != 0 {
		t.Fatalf("a rejection saved %d row(s)", n)
	}

	// Without a file: the template's icon, as before.
	r = b.multipart("/workshop/new?kind=ticket", "/workshop/new", ticket, "icon_file", nil)
	if r.code != http.StatusSeeOther || r.loc != "/workshop/1?done=created" {
		t.Fatalf("without file: %d %s\n%s", r.code, r.loc, r.body)
	}

	// Creation with the icon: its name comes from the id and the content.
	icon := pngOf(t, 98, 98, 5)
	sum := sha256.Sum256(icon)
	name := "ticket_9001_" + hex.EncodeToString(sum[:])[:8] + ".png"
	ticket["id"] = []string{"9001"}
	r = b.multipart("/workshop/new?kind=ticket", "/workshop/new", ticket, "icon_file", icon)
	if r.code != http.StatusSeeOther || r.loc != "/workshop/2?done=created-icon" {
		t.Fatalf("creation with the icon: %d %s\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "created ticket", b.get(r.loc), "Draft created with the uploaded icon", `value="`+name+`"`, `data-pick-workshop="2"`,
		"content/summon_ticket_v2/"+name, "ready to publish", `src="/workshop/2/file/icon-`+name+`"`)
	if got := b.get("/workshop/2/file/icon-" + name); got.code != http.StatusOK || got.body != string(icon) {
		t.Fatalf("icon preview: %d", got.code)
	}

	// Edit with another icon: another name; the old pending file goes away.
	icon2 := pngOf(t, 40, 40, 6)
	sum2 := sha256.Sum256(icon2)
	name2 := "ticket_9001_" + hex.EncodeToString(sum2[:])[:8] + ".png"
	edit := url.Values{"revision": {"1"}, "id": {"9001"}, "template": {"1000"}, "gate": {"3000"}, "name": {"Atelier Ticket 2"}, "icon": {name}}
	r = b.multipart("/workshop/2", "/workshop/2", edit, "icon_file", icon2)
	if r.code != http.StatusSeeOther || r.loc != "/workshop/2?done=icon" {
		t.Fatalf("edit with the icon: %d %s\n%s", r.code, r.loc, r.body)
	}
	page := b.get("/workshop/2")
	checkPage(t, "edited ticket", page, `value="`+name2+`"`, "Atelier Ticket 2", "different dimensions")
	if strings.Contains(page.body, "content/summon_ticket_v2/"+name) {
		t.Error("the old pending icon stayed")
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_workshop_files;"); n != 1 {
		t.Fatalf("%d file(s), want 1", n)
	}
	// A rejected edit keeps the state.
	edit["revision"], edit["icon"] = []string{"2"}, []string{name2}
	if r = b.multipart("/workshop/2", "/workshop/2", edit, "icon_file", []byte{}); r.code != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "The file is empty") {
		t.Fatalf("empty file: %d", r.code)
	}
	checkPage(t, "after the rejection", b.get("/workshop/2"), `value="`+name2+`"`, "revision 2")

	// The reader sees no upload.
	if v := e.viewer().get("/workshop/2"); strings.Contains(v.body, "icon_file") || strings.Contains(v.body, "multipart") {
		t.Error("the viewer is offered an upload")
	}
}

// TestRecipeSection (batch AT4b) checks an item's recipe in its own field group (legend, help
// linked to the group), its materials in the item selector, its building as a list; an item
// created with its recipe by the browser keeps it in its draft, and a recipe rejection is
// shown on its field.
func TestRecipeSection(t *testing.T) {
	e := newEnv(t)
	withKindTables(t, e)
	dir := filepath.Dir(e.root)
	writeFile(t, filepath.Join(dir, "mst", "recipe_mst.json"), []byte(`{"8f0bCciN":[{"4HqhTf3a":"1009","kixHbe54":"20000","wgV86x1q":"1",`+
		`"HTVh8a65":"0","75YV2q1i":"10000:1","7dEB1Kwj":"","H6k1LIxC":"-1","XuJL4pc5":"20000","qA7M9EjP":"0000-00-00 00:00:00","SzV0Nps7":"9999-12-31 23:59:59"}]}`))
	writeFile(t, filepath.Join(dir, "mst", "town_facility_lv_mst.json"), []byte(`{"d0EkJ4TB":[`+
		`{"y9ET7Aub":"2","D9wXQI2V":"1","HTVh8a65":"0","rGoJ6Ty9":"1009"},{"y9ET7Aub":"2","D9wXQI2V":"2","HTVh8a65":"100","rGoJ6Ty9":""}]}`))
	b := e.owner()
	checkPage(t, "new item", b.get("/workshop/new?kind=item&template=20000"),
		`<fieldset class="stack-sm" aria-describedby="s-recipe-help">`, `<legend>Synthesis recipe (optional)</legend>`,
		`<p class="hint" id="s-recipe-help">`, `id="f-recipe_material1" name="recipe_material1" value="" maxlength="10" data-pick="items"`,
		`id="f-recipe_quantity1" name="recipe_quantity1" value="" maxlength="4" inputmode="numeric"`,
		`<select class="select" id="f-recipe_building" name="recipe_building"`, `<option value="2">2 · Synthesis (items)</option>`)
	obj := url.Values{"workshop_kind": {"item"}, "id": {"900001"}, "template": {"20000"}, "kind": {"1"}, "name": {"X"}, "short_name": {"X"},
		"rarity": {"1"}, "price": {"1"}, "stack": {"99"}, "equippable": {"1"}, "category": {"0"}, "effects": {"2"}, "parameters": {"1"},
		"icon": {"item_thum_1.png"}, "recipe_material1": {"30000"}, "recipe_quantity1": {"2"}, "recipe_building": {"2"}, "recipe_level": {"7"}}
	r := b.post("/workshop/new?kind=item", "/workshop/new", obj)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "The building 2 ranges from level 1 to level 2") ||
		!strings.Contains(r.body, `<option value="2" selected>`) || !strings.Contains(r.body, `href="#f-recipe_level"`) {
		t.Fatalf("recipe rejection: %d", r.code)
	}
	obj["recipe_level"] = []string{"2"}
	if r = b.post("/workshop/new?kind=item", "/workshop/new", obj); r.code != http.StatusSeeOther {
		t.Fatalf("item with recipe: %d\n%s", r.code, r.body)
	}
	checkPage(t, "item", b.get(r.loc), `name="recipe_material1" value="30000"`, `name="recipe_level" value="2"`)
}
