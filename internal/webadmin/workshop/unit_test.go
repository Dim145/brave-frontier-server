package workshop

import (
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The fields of a rendered form, read as a browser would send them.
var (
	fieldRe    = regexp.MustCompile(`<input class="input[^"]*" id="f-[^"]+" name="([a-z_0-9]+)" value="([^"]*)"`)
	selectRe   = regexp.MustCompile(`<select class="select" id="f-[^"]+" name="([a-z_0-9]+)"[^>]*>((?:\s*<option[^>]*>[^<]*</option>)*)`)
	selectedRe = regexp.MustCompile(`<option value="([^"]*)" selected>`)
	textareaRe = regexp.MustCompile(`<textarea class="textarea" id="f-[^"]+" name="([a-z_0-9]+)"[^>]*>([^<]*)</textarea>`)
)

// withUnitTables (batch AT5) adds the unit tables around unit 10011 (Fencer Vargas, its
// skills, its texts, its animations) and its eight files in the game.
func withUnitTables(t *testing.T, e *env) {
	t.Helper()
	dir := filepath.Dir(e.root)
	table := func(name, wrapper string, rows ...map[string]string) {
		if rows == nil {
			rows = []map[string]string{}
		}
		b, _ := json.Marshal(map[string][]map[string]string{wrapper: rows})
		writeFile(t, filepath.Join(dir, "mst", name), b)
	}
	table("unit_mst.json", "2r9cNSdt", map[string]string{"pn16CNah": "10011", "utP1c0CD": "Fencer Vargas", "7ofj5xa1": "2", "iNy0ZU5M": "1",
		"gvT2ds0Q": "2", "EI1DF8Yt": "12", "5UvTp7q1": "20", "9i2xhMaJ": "1", "eKtE6k0n": "300", "UZ1Bj7w2": "1030", "3WMz78t6": "1948",
		"i9Tn7kYr": "500", "omuyP54D": "700", "q78KoWsg": "410", "32INDST4": "574", "92ij6UGB": "320", "X9P3AN5d": "448",
		"nj9Lw7mV": "10011", "iEFZ6H19": "0", "cb0P4mp1": "0", "oS3kTZ2W": "100", "cP83zNsv": "0", "QqfI9mM4": "unit_cgg_10011.csv",
		"1W9CxaFK": "311,-39,174,475", "6z54rgb3": "-34,146,808,630", "MYK1fq6c": "128,356,337,263,0", "7hLR6pDN": "52,-53,808,630",
		"KC3Jk8Br": "128,356,337,263,0", "eyUo6a8c": "20:121:1", "6Aou5M9r": "26:50:2:2", "n9h7p02P": "2",
		"jyj6bl9P": "", "QHhOLCuk": "", "S0BjxW1F": "", "psOjpTAv": "", "9y1vaEJk": ""})
	table("unit_cgs_mst.json", "07bx6EXN", map[string]string{"pn16CNah": "10011",
		"Kn51uR4Y": "1:unit_idle_cgs_10011.csv|2:unit_move_cgs_10011.csv|3:unit_atk_cgs_10011.csv|4:unit_atk_cgs_10011.csv"})
	table("unit_comment_mst.json", "gkVH5p8r", map[string]string{"pn16CNah": "10011", "qp37xTDh": "A swordsman.", "gb0qGa1W": "", "0pMem1xg": "",
		"fBg92Ki7": "", "ZEzhmS53": ""})
	table("skill_mst.json", "8aiBoHg5", map[string]string{"nj9Lw7mV": "10011", "0nxpBDz2": "Flare Ride", "qp37xTDh": "5 combo", "hjAy9St3": "1",
		"ToZj4zyn": "1"})
	table("skill_level_mst.json", "3ktU0D2e", map[string]string{"nj9Lw7mV": "10011", "Kn51uR4Y": "1:1500:30,0,0,0,0,0"})
	table("leader_skill_mst.json", "2bGtP7vV", map[string]string{"oS3kTZ2W": "100", "dJPf9a5v": "Fire Spirit's Power", "hjAy9St3": "2",
		"2Smu5Mtq": "1,0,25,0,0,0,0", "qp37xTDh": "25% Atk"})
	table("extra_passive_skill_mst.json", "z5U7utsm")
	table("unit_fe_skill_mst.json", "kXes8fSi")
	table("unit_fe_category_mst.json", "kvSPgNAk")
	table("unit_evo_mst.json", "yY3Mvp51", map[string]string{"pn16CNah": "10011", "74VFwuTd": "10012"})
	table("unit_exp_pattern_mst.json", "JYFGe9y6", map[string]string{"5UvTp7q1": "20", "D9wXQI2V": "150"})
	game := filepath.Join(dir, "game", "content", "unit")
	writeFile(t, filepath.Join(game, "img", "unit_anime_10011.png"), pngOf(t, 64, 64, 200))
	writeFile(t, filepath.Join(game, "img", "unit_ills_full_10011.png"), pngOf(t, 256, 256, 201))
	writeFile(t, filepath.Join(game, "img", "unit_ills_battle_10011.png"), pngOf(t, 108, 108, 202))
	writeFile(t, filepath.Join(game, "img", "unit_ills_thum_10011.png"), pngOf(t, 102, 102, 203))
	writeFile(t, filepath.Join(game, "cgg", "unit_cgg_10011.csv"), []byte("0,1,-16,-32,0,0,100,0,0,0,32,32,0,\r\n"))
	for _, s := range []string{"idle", "move", "atk"} {
		writeFile(t, filepath.Join(game, "cgs", "unit_"+s+"_cgs_10011.csv"), []byte("0,0,0,5,\r\n"))
	}
}

// TestUnitPages (batch AT5) checks the form of a new unit (selectors of units, Brave Bursts,
// leader and extra skills; sections; id by the convention); a rejection keeps the input; the
// creation; "Copy from the template"; the image selector of the copy of a game file; the
// composed preview (animations, artwork placed by its frames); a reader copies nothing.
func TestUnitPages(t *testing.T) {
	e := newEnv(t)
	withUnitTables(t, e)
	b := e.owner()
	checkPage(t, "/workshop", b.get("/workshop"), `href="/workshop/unit/new"`)
	page := b.get("/workshop/new?kind=unit&template=10011")
	checkPage(t, "new unit", page, `name="id" value="910011"`, `data-pick="units"`, `data-pick="bb"`, `data-pick="leaders"`,
		`data-pick="skills"`, `<legend>Brave Burst</legend>`, `<summary>Artwork frames</summary>`,
		`<summary>Evolutions (optional)</summary>`, `<select class="select" id="f-bb_copy" name="bb_copy" required`,
		`<option value="game" selected>`, `value="Fencer Vargas"`, `name="bb_levels"`, `value="-34,146,808,630"`, `<option value="2" selected>2★</option>`)
	checkPage(t, "effect on the enemy", page, `<legend>Effect on the enemy</legend>`, `id="f-hit_effect" name="hit_effect"`,
		`<option value="">The template&#39;s</option>`, `</option><optgroup label="No element (white)"><option value="120">No element: slash</option>`,
		`<option value="370">Dark: large spell</option></optgroup>`, `data-fold-when="hit_effect=unit"`, `name="hit_effect_unit" value=""`)
	// The form as the browser sends it.
	form := url.Values{"workshop_kind": {"unit"}}
	for _, m := range fieldRe.FindAllStringSubmatch(page.body, -1) {
		form.Set(m[1], html.UnescapeString(m[2]))
	}
	for _, m := range selectRe.FindAllStringSubmatch(page.body, -1) {
		if sel := selectedRe.FindStringSubmatch(m[2]); sel != nil {
			form.Set(m[1], html.UnescapeString(sel[1]))
		}
	}
	for _, m := range textareaRe.FindAllStringSubmatch(page.body, -1) {
		form.Set(m[1], html.UnescapeString(m[2]))
	}
	form.Set("name", "Atelier Vargas")
	form.Set("cost", "0")
	r := b.post("/workshop/new?kind=unit", "/workshop/new", form)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Squad cost: an integer from 1 to 999") ||
		!strings.Contains(r.body, `value="Atelier Vargas"`) {
		t.Fatalf("rejection: %d\n%s", r.code, r.body)
	}
	form.Set("cost", "3")
	if r = b.post("/workshop/new?kind=unit", "/workshop/new", form); r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d\n%s", r.code, r.body)
	}
	checkPage(t, "created unit", b.get(r.loc), "Atelier Vargas", "Copy the 6 missing file(s) from the template",
		`action="/workshop/1/copy-template"`, `<svg class="at-screen" viewBox="0 0 640 960" role="img"`,
		`<image href="/workshop/1/preview/illustration" x="-34" y="146" width="808" height="630"`, `src="/workshop/1/preview/idle"`,
		`src="/workshop/1/preview/move"`, `src="/workshop/1/preview/atk"`, `class="at-screen at-screen-crop" viewBox="311 -39 174 475"`, `width="256" height="256"`,
		`data-pick="images:unit/img" data-pick-path="folder"`, "content/unit/cgg/unit_cgg_910011.csv")
	for _, p := range []string{"/workshop/1/preview/idle", "/workshop/1/preview/illustration"} {
		if r := b.get(p); r.code != http.StatusOK || r.h.Get("Content-Type") != "image/png" || !strings.HasPrefix(r.body, "\x89PNG") {
			t.Fatalf("%s: %d %s", p, r.code, r.h.Get("Content-Type"))
		}
	}
	if r := b.get("/workshop/1/preview/sort"); r.code != http.StatusNotFound {
		t.Fatalf("unknown preview: %d", r.code)
	}

	// A reader sees the preview, copies nothing.
	v := e.viewer()
	if r := v.get("/workshop/1"); r.code != http.StatusOK || strings.Contains(r.body, "copier-modele") {
		t.Fatalf("viewer: %d", r.code)
	}
	if r := v.post("/workshop/1", "/workshop/1/copy-template", url.Values{}); r.code != http.StatusForbidden {
		t.Fatalf("copy by the viewer: %d", r.code)
	}

	r = b.post("/workshop/1", "/workshop/1/copy-template", url.Values{})
	if r.code != http.StatusSeeOther || r.loc != "/workshop/1?done=template#files" {
		t.Fatalf("template copy: %d %s", r.code, r.loc)
	}
	after := b.get("/workshop/1?done=template")
	checkPage(t, "copied files", after, "Template files copied", "copy:unit/img/unit_anime_10011.png")
	if strings.Contains(after.body, "missing file(s) from the template") {
		t.Fatal("the button stays after the copy")
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_workshop_files;"); n != 8 {
		t.Fatalf("files: %d", n)
	}
	// Nothing left to copy: the page says so.
	if r := b.post("/workshop/1", "/workshop/1/copy-template", url.Values{}); r.code != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "No file to copy") {
		t.Fatalf("second copy: %d", r.code)
	}
}

// pageForm returns the fields of a rendered content form, as the browser sends them.
func pageForm(body string) url.Values {
	form := url.Values{}
	for _, m := range fieldRe.FindAllStringSubmatch(body, -1) {
		form.Set(m[1], html.UnescapeString(m[2]))
	}
	for _, m := range selectRe.FindAllStringSubmatch(body, -1) {
		if sel := selectedRe.FindStringSubmatch(m[2]); sel != nil {
			form.Set(m[1], html.UnescapeString(sel[1]))
		}
	}
	for _, m := range textareaRe.FindAllStringSubmatch(body, -1) {
		form.Set(m[1], html.UnescapeString(m[2]))
	}
	return form
}

// TestUnitAltArtWithdraw (lot AA4) checks the "Withdraw the alternate artwork" dialog of a
// published unit whose artwork is on: shown to an editor only, "Unpublish" disabled without an
// open offer, then closing the offer, and "Delete" turning the artwork off with the refund and
// the gift chosen (pending until "Publish").
func TestUnitAltArtWithdraw(t *testing.T) {
	e := newEnv(t)
	withUnitTables(t, e)
	b := e.owner()
	form := pageForm(b.get("/workshop/new?kind=unit&template=10011").body)
	form.Set("workshop_kind", "unit")
	form.Set("alt_art", "1")
	if r := b.post("/workshop/new?kind=unit", "/workshop/new", form); r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d\n%s", r.code, r.body)
	}
	page := b.get("/workshop/1")
	checkPage(t, "unit with an alternate artwork", page, `<details class="at-fold at-fold-section" open>
    <summary>Alternate artwork (optional)</summary>`, `name="alt_frame_sheet" value="-34,146,808,630"`,
		"content/unit/img/unit_ills_full_910011_2.png")
	if strings.Contains(page.body, `id="alt-withdraw"`) {
		t.Fatal("dialog shown before any publication")
	}
	// As if published, an offer on sale.
	if _, err := e.db.Exec(ctx, "UPDATE admin_workshop_drafts SET published_form = form WHERE id = 1;"); err != nil {
		t.Fatal(err)
	}
	page = b.get("/workshop/1")
	checkPage(t, "published unit", page, `commandfor="alt-withdraw" command="show-modal"`, `<dialog id="alt-withdraw" class="dialog"`,
		`value="unpublish" class="btn btn-blue btn-sm" disabled`, `<option value="gems">`)
	if r := e.viewer().get("/workshop/1"); r.code != http.StatusOK || strings.Contains(r.body, `id="alt-withdraw"`) {
		t.Fatalf("viewer: %d", r.code)
	}
	rev := func() string {
		return strconv.FormatInt(e.count("SELECT revision AS n FROM admin_workshop_drafts WHERE id = 1;"), 10)
	}

	// Delete: the artwork off, the refund and the gift kept in the draft.
	form = pageForm(page.body)
	form.Set("revision", rev())
	form.Set("alt_action", "delete")
	form.Set("withdraw_refund", "1")
	form.Set("withdraw_gift_type", "gems")
	form.Set("withdraw_gift_count", "50")
	r := b.post("/workshop/1", "/workshop/1", form)
	if r.code != http.StatusSeeOther || !strings.Contains(r.loc, "done=alt-delete") {
		t.Fatalf("delete: %d %s\n%s", r.code, r.loc, r.body)
	}
	if n := e.count(`SELECT COUNT(*) AS n FROM admin_workshop_drafts WHERE id = 1 AND form LIKE '%"alt_art":"0"%' AND form LIKE '%"alt_withdraw":"delete"%'` +
		` AND form LIKE '%"alt_refund":"1"%' AND form LIKE '%"alt_gift_type":"gems"%' AND form LIKE '%"alt_gift_count":"50"%';`); n != 1 {
		t.Fatal("the deletion is not in the draft")
	}
	page = b.get(r.loc)
	checkPage(t, "deletion pending", page, "Alternate artwork deleted in the draft", "deletion pending")
	// A later save keeps it (the page does not send the hidden fields).
	form = pageForm(page.body)
	form.Set("revision", rev())
	if r = b.post("/workshop/1", "/workshop/1", form); r.code != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", r.code, r.body)
	}
	if n := e.count(`SELECT COUNT(*) AS n FROM admin_workshop_drafts WHERE id = 1 AND form LIKE '%"alt_withdraw":"delete"%' AND form LIKE '%"alt_gift_count":"50"%';`); n != 1 {
		t.Fatal("the deletion is lost at the next save")
	}
}

// TestAltArtKindPage (lot AA5): the alternate artwork of a game unit in the admin: the new page
// for unit 10011 (its id, its name read-only, the section open, the "_2" files requested), the
// creation, and the "Withdraw" dialog once published, as for a workshop unit.
func TestAltArtKindPage(t *testing.T) {
	e := newEnv(t)
	withUnitTables(t, e)
	b := e.owner()
	page := b.get("/workshop/new?kind=altart&template=10011")
	checkPage(t, "new alternate artwork", page, `name="id" value="10011"`, `value="Fencer Vargas"`, `<details class="at-fold at-fold-section" open>
    <summary>Alternate artwork</summary>`, `name="alt_frame_sheet" value="-34,146,808,630"`, "content/unit/img/unit_ills_full_10011_2.png")
	form := pageForm(page.body)
	form.Set("workshop_kind", "altart")
	if r := b.post("/workshop/new?kind=altart", "/workshop/new", form); r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d\n%s", r.code, r.body)
	}
	if n := e.count(`SELECT COUNT(*) AS n FROM admin_workshop_drafts WHERE id = 1 AND kind = 'altart' AND ident = '10011' AND form LIKE '%"alt_art":"1"%';`); n != 1 {
		t.Fatal("the content is not in the database")
	}
	if _, err := e.db.Exec(ctx, "UPDATE admin_workshop_drafts SET published_form = form WHERE id = 1;"); err != nil {
		t.Fatal(err)
	}
	checkPage(t, "published alternate artwork", b.get("/workshop/1"), `commandfor="alt-withdraw" command="show-modal"`, `<dialog id="alt-withdraw" class="dialog"`)
}
