package workshop

import (
	"bytes"
	"html"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// sentPart is one file of a multipart upload (the field, the name on the admin's machine,
// the bytes).
type sentPart struct {
	field, name string
	data        []byte
}

// multipartParts sends the form values and the files parts, as a browser does.
func (b *browser) multipartParts(from, path string, values url.Values, parts ...sentPart) resp {
	b.e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("csrf", b.csrf(from))
	for k, vs := range values {
		for _, v := range vs {
			_ = mw.WriteField(k, v)
		}
	}
	for _, p := range parts {
		w, _ := mw.CreateFormFile(p.field, p.name)
		_, _ = w.Write(p.data)
	}
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return b.send(req)
}

// browserForm returns the fields of a content form, as the page renders them (values, lists,
// text areas).
func browserForm(body string) url.Values {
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

// TestBulkUploadPages (batch UN1) checks the flow of a new unit (step rail, drop zone, slots
// and their expressions, other ways to come, collapsed groups); creation with its eight files
// at once, recognized by their name; a chosen role, a file set aside; the rejections (unknown
// name, roles that no longer match the uploaded files), which save nothing; a file attached
// when saving a draft; the reader without upload.
func TestBulkUploadPages(t *testing.T) {
	e := newEnv(t)
	withUnitTables(t, e)
	b := e.owner()
	page := b.get("/workshop/new?kind=unit&template=10011")
	checkPage(t, "new unit", page, `<nav class="at-steps" aria-label="Flow">`, `<span class="visually-hidden">Step 1: </span><span class="at-steps-name">Identity</span>`,
		`href="#step-images"`, `<span class="at-steps-name">Skills</span>`, "after the creation", `id="step-identity"`, `id="step-images"`, `id="step-skills"`,
		`enctype="multipart/form-data"`, `<input class="input at-drop-input" type="file" id="f-files" name="files" multiple`,
		`data-slot="anime" data-slot-label="Sprite sheet" data-match="^unit_anime_\d&#43;\.png$" data-target="unit_anime_910011.png"`,
		`data-slot="cgs-move"`, `name="file_anime" accept="image/png"`, `name="file_cgg" accept=".csv,text/csv,text/plain"`,
		`<h3 class="at-group-title">Battle animation</h3>`, `<h3 class="at-group-title">Artworks</h3>`, `name="copy_template" value="1"`,
		`id="from-a-sprite"`, `id="frame-by-frame"`, `id="repaint-template"`, `data-fold-when="bb_copy=copy"`, "<summary>Texts and numbers of the copy</summary>",
		`form="template-choice"`, `id="template-choice" action="/workshop/new" hidden`, "Create the draft", `src="/content/unit/img/unit_ills_full_10011.png"`)
	if strings.Contains(page.body, `id="title-preview"`) {
		t.Fatal("old title of the preview")
	}
	// The rail: the step to do marked, the page's steps in flow order.
	if i, j, k := strings.Index(page.body, `id="step-identity"`), strings.Index(page.body, `id="step-images"`), strings.Index(page.body, `id="step-skills"`); !(i < j && j < k) {
		t.Fatalf("order of the steps: %d %d %d", i, j, k)
	}
	if !strings.Contains(page.body, `<a href="#step-identity" aria-current="step">`) {
		t.Fatal("current step")
	}

	form := browserForm(page.body)
	form.Set("workshop_kind", "unit")
	form.Set("name", "Atelier Upload")
	game := filepath.Join(filepath.Dir(e.root), "game", "content", "unit")
	read := func(rel string) []byte {
		data, err := os.ReadFile(filepath.Join(game, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	all := []sentPart{
		{"files", "unit_anime_10011.png", read("img/unit_anime_10011.png")},
		{"files", "unit_cgg_10011.csv", read("cgg/unit_cgg_10011.csv")},
		{"files", "unit_idle_cgs_10011.csv", read("cgs/unit_idle_cgs_10011.csv")},
		{"files", "unit_move_cgs_10011.csv", read("cgs/unit_move_cgs_10011.csv")},
		{"files", "unit_atk_cgs_10011.csv", read("cgs/unit_atk_cgs_10011.csv")},
		{"files", "unit_ills_full_10011.png", read("img/unit_ills_full_10011.png")},
		{"files", "unit_ills_battle_10011.png", read("img/unit_ills_battle_10011.png")},
		{"files", "unit_ills_thum_10011.png", read("img/unit_ills_thum_10011.png")},
	}
	nothing := func(label string) {
		t.Helper()
		if n := e.count("SELECT COUNT(*) AS n FROM admin_workshop_drafts;") + e.count("SELECT COUNT(*) AS n FROM admin_workshop_files;"); n != 0 {
			t.Fatalf("%s: a rejection saved %d row(s)", label, n)
		}
	}

	// An unknown name, without a role: rejected, nothing saved, the input kept.
	r := b.multipartParts("/workshop/new?kind=unit", "/workshop/new", form, append(all[:1:1], sentPart{"files", "final sheet.png", all[0].data})...)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, `<a href="#f-files">&#34;final sheet.png&#34;: name not recognised.`) ||
		!strings.Contains(r.body, "Attach the files again") || !strings.Contains(r.body, `value="Atelier Upload"`) ||
		!strings.Contains(r.body, `name="files" multiple accept="image/png,.csv,text/csv,text/plain" aria-describedby="f-files-help f-files-err" aria-invalid="true"`) ||
		!strings.Contains(r.body, `<span class="at-steps-state">1 point to fix</span>`) {
		t.Fatalf("unknown name: %d\n%s", r.code, r.body)
	}
	nothing("unknown name")
	// Roles that no longer match the uploaded files.
	roles := url.Values{}
	for k, v := range form {
		roles[k] = v
	}
	roles.Set("role_0", "anime")
	roles.Set("role_0_name", "autre.png")
	if r = b.multipartParts("/workshop/new?kind=unit", "/workshop/new", roles, all[0]); r.code != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "The chosen roles no longer match the uploaded files") {
		t.Fatalf("stale roles: %d\n%s", r.code, r.body)
	}
	nothing("stale roles")

	// The eight files at once, a ninth set aside ("Do not send it"), and the thumbnail by its
	// chosen role.
	roles = url.Values{}
	for k, v := range form {
		roles[k] = v
	}
	roles.Set("role_7", "ills-thum")
	roles.Set("role_7_name", "vignette.png")
	roles.Set("role_8", "-")
	roles.Set("role_8_name", "notes.txt")
	parts := append(append([]sentPart{}, all[:7]...), sentPart{"files", "vignette.png", all[7].data}, sentPart{"files", "notes.txt", []byte("to ignore")})
	r = b.multipartParts("/workshop/new?kind=unit", "/workshop/new", roles, parts...)
	if r.code != http.StatusSeeOther || r.loc != "/workshop/1?done=created-stored" {
		t.Fatalf("creation with the files: %d %s\n%s", r.code, r.loc, r.body)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_workshop_files WHERE draft_id = 1 AND source = 'upload';"); n != 8 {
		t.Fatalf("stored files: %d", n)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_workshop_files WHERE path = 'unit/img/unit_ills_thum_910011.png';"); n != 1 {
		t.Fatal("renamed thumbnail")
	}
	created := b.get(r.loc)
	checkPage(t, "created unit", created, "stored in their slots and renamed to its id", `href="#step-preview"`, `id="step-preview"`, `id="step-publish"`,
		`<span class="at-steps-state">8 of 8</span>`, "content/unit/img/unit_anime_910011.png", `src="/workshop/1/file/anime"`, "Replace",
		`<summary>Copy a file from the game</summary>`, `form="copy-anime"`, `id="copy-anime" action="/workshop/1/copy" hidden`,
		`data-pick="images:unit/img" data-pick-path="folder"`, `src="/workshop/1/preview/idle"`, `id="title-report"`)
	if strings.Contains(created.body, "missing file(s) from the template") {
		t.Fatal("nothing to copy: the button remains")
	}

	// A file attached on save: by its slot.
	saved := browserForm(created.body)
	saved.Set("revision", "1")
	other := pngOf(t, 64, 64, 99)
	r = b.multipartParts("/workshop/1", "/workshop/1", saved, sentPart{"file_anime", "my-sheet.png", other})
	if r.code != http.StatusSeeOther || r.loc != "/workshop/1?done=stored" {
		t.Fatalf("save with a file: %d %s\n%s", r.code, r.loc, r.body)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_workshop_files WHERE draft_id = 1 AND slot = 'anime' AND size = " + strconv.Itoa(len(other)) + ";"); n != 1 {
		t.Fatal("sprite sheet replaced")
	}
	// Batch UN3: a sprite sheet over 2,048 pixels passes with a warning, shown as a pill on the
	// file, in the verdict and on the step.
	wide := pngOf(t, 2100, 40, 98)
	if r = b.multipartParts("/workshop/1", "/workshop/1", saved, sentPart{"file_anime", "large.png", wide}); r.code != http.StatusSeeOther {
		t.Fatalf("wide sprite sheet: %d\n%s", r.code, r.body)
	}
	// (The fixture's verdict is rejected for other reasons: its client tables.)
	checkPage(t, "wide sprite sheet", b.get("/workshop/1"), `<p class="at-slot-warn mb-0"><span class="pill pill-warn">`, "warning</span> <span>",
		"8 of 8, 1 warning")
	// A file rejected in its slot: the error points back to it.
	r = b.multipartParts("/workshop/1", "/workshop/1", saved, sentPart{"file_cgg", "cgg.csv", []byte("a,b,c")})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, `<a href="#f-file_cgg">&#34;cgg.csv&#34; (Frame layout (CGG)): The CGG animation cannot be read`) ||
		!strings.Contains(r.body, `id="f-file_cgg" name="file_cgg" accept=".csv,text/csv,text/plain" aria-invalid="true"`) {
		t.Fatalf("file rejected at its slot: %d\n%s", r.code, r.body)
	}

	// The reader: no drop zone, no file field.
	v := e.viewer()
	if r := v.get("/workshop/1"); r.code != http.StatusOK || strings.Contains(r.body, `name="files"`) || strings.Contains(r.body, `name="file_`) ||
		strings.Contains(r.body, "multipart") || !strings.Contains(r.body, `aria-label="Flow"`) {
		t.Fatalf("viewer: %d", r.code)
	}
	// A workshop list: create in one click, the unit's thumbnail, the kinds without content on
	// one line.
	checkPage(t, "/workshop", b.get("/workshop"), `class="at-kind" href="/workshop/new?kind=unit"`, `src="/workshop/1/file/ills-thum"`,
		"Kinds without content", "Items (0)")
}
