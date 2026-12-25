package overlayui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"bfserver/internal/forge"
	"bfserver/internal/overlay"
)

// The files of server/client_texts/ (extension X13, a hundred of them) are folded in the list, in
// the pending files, in the export, in "Going live" and in the preview of an import; a few of them
// are not.
func TestClientTextsFolded(t *testing.T) {
	file := func(i int) (string, string) {
		name := fmt.Sprintf("sgtext_t%03d", i)
		return overlay.ClientTextsDir + "/" + name + ".json",
			`{"format": 2, "language": "fr", "dictionary": "` + name + `", "texts": {"A": "a"}}`
	}
	files := map[string]string{"server/tuning.json": `{"fusion_sp_chance_pct": 30}`}
	for i := range 40 {
		p, text := file(i)
		files[p] = text
	}
	e := newEnv(t, true, files)
	b := e.owner()
	const heading = "Client texts, one file per dictionary: 40 files"
	// outside is the page without what is folded.
	outside := func(body string) string {
		head, rest, ok := strings.Cut(body, "<details")
		for ok {
			_, after, _ := strings.Cut(rest, "</details>")
			var next string
			next, rest, ok = strings.Cut(after, "<details")
			head += next
		}
		return head
	}
	main := func(path string) string {
		r := b.get(path)
		if r.code != http.StatusOK {
			t.Fatalf("%s: %d", path, r.code)
		}
		noInline(t, path, r.body)
		_, body, _ := strings.Cut(r.body, "<main")
		return body
	}
	for _, path := range []string{"/overlay", "/export"} {
		body := main(path)
		if !strings.Contains(body, heading) || !strings.Contains(body, "sgtext_t039.json") || strings.Contains(outside(body), "sgtext_t0") ||
			!strings.Contains(outside(body), "server/tuning.json") {
			t.Errorf("%s: the files are not folded", path)
		}
	}
	// Written by hand since startup: they wait for the restart, folded too.
	for p, text := range files {
		if strings.HasPrefix(p, overlay.ClientTextsDir) {
			writeFile(t, e.root+"/"+p, strings.Replace(text, `"a"`, `"b"`, 1))
		}
	}
	if body := main("/overlay"); !strings.Contains(outside(body), "40 files of server/client_texts/") || !strings.Contains(body, "40 pending restart") {
		t.Error("list: pending files not folded")
	}
	// (No game data here: each one would be refused, which the page says for the first ones.)
	if body := main("/restart"); !strings.Contains(body, heading) || strings.Count(outside(body), ">Fix the file<") != overlay.FoldClientTexts ||
		!strings.Contains(outside(body), "37 more files") || strings.Contains(outside(body), "gl-changes") {
		t.Error("going live: files not folded")
	}

	// The preview of an import of the whole folder: here every file is refused (no game data), so
	// each one is shown; the same files unchanged are folded.
	raw := map[string]json.RawMessage{}
	for i := range 40 {
		p, text := file(i)
		raw[p] = json.RawMessage(text)
	}
	doc, _ := json.Marshal(overlay.Envelope{Format: overlay.ExportFormat, Version: overlay.ExportVersion, Domain: overlay.DomainBalance, Files: raw,
		Records: map[string]json.RawMessage{}})
	r := b.upload("/import", "/import", "overlay-import.json", doc, nil)
	if r.code != http.StatusSeeOther {
		t.Fatalf("import: %d", r.code)
	}
	if body := main(r.loc); !strings.Contains(outside(body), "sgtext_t039.json") || !strings.Contains(body, "cannot be applied") {
		t.Error("import: refused files must stay visible")
	}
	// Few files: named one by one.
	few := newEnv(t, true, map[string]string{overlay.ClientTextsDir + "/sgtext_a.json": `{}`})
	fewOwner := few.owner()
	if r := fewOwner.get("/overlay"); !strings.Contains(outside(r.body), "sgtext_a.json") {
		t.Error("one file: folded")
	}

	// What the startup published with all these files, the number of F_RESOURCE_MST included, is
	// said once, outside the fold: no file gives it in its own state (2026-12-26). Not without
	// client texts in service, nor on a page that lists none of these files.
	const published = `id="texts-published"`
	if body := main("/overlay"); strings.Contains(body, published) {
		t.Error("list: a sentence about client texts with none in service")
	}
	restore := forge.SetClientTextsForTest("fr", forge.ClientTableInfo{ID: "F_RESOURCE_MST", Version: 7449230})
	defer restore()
	for lang, want := range map[string]string{
		"en": `Client texts in service since the startup: 0 "fr" texts in 0 dictionaries; 0 dictionaries published with this column, F_RESOURCE_MST v7449230.`,
		"fr": `Textes du client en service depuis le démarrage : 0 textes « fr » dans 0 dictionnaires ; 0 dictionnaires publiés avec cette colonne, F_RESOURCE_MST v7449230.`,
	} {
		b.lang(lang)
		if body := strings.ReplaceAll(outside(main("/overlay")), "&#34;", `"`); !strings.Contains(body, published) || !strings.Contains(body, want) {
			_, got, _ := strings.Cut(body, published)
			got, _, _ = strings.Cut(got, "</p>")
			t.Errorf("list, %s: %q, want %q", lang, got, want)
		}
	}
	b.lang("en")
	if body := main("/overlay?domain=missions"); strings.Contains(body, published) {
		t.Error("list of another domain: the sentence about client texts is shown")
	}
	if r := fewOwner.get("/overlay"); !strings.Contains(r.body, published) || !strings.Contains(r.body, "F_RESOURCE_MST v7449230") {
		t.Error("one file, not folded: the published number is missing")
	}
	// The JSON editor opens on such a file.
	p, _ := file(0)
	if r := b.get("/overlay/edit/" + p); r.code != http.StatusOK || !strings.Contains(r.body, url.PathEscape("sgtext_t000.json")) {
		t.Errorf("editor: %d", r.code)
	}
}

// What deleting a file of server/client_texts/ does, in both languages, and the folded list: the
// name of the kind once, one short row per file, a filter by name.
func TestClientTextsWords(t *testing.T) {
	files := map[string]string{"server/tuning.json": `{"fusion_sp_chance_pct": 30}`, overlay.ClientTextsDir + "/server.json": `{}`}
	for _, n := range []string{"a", "b", "c", "d"} {
		files[overlay.ClientTextsDir+"/sgtext_"+n+".json"] = `{}`
	}
	b := newEnv(t, true, files).owner()
	for lang, w := range map[string]struct{ dict, server, other, kind string }{
		"en": {"the dictionary takes back what server/client_texts.json says about it if that file is still there, otherwise it is in English",
			"own messages take back what server/client_texts.json says", "will serve the image", "(extension X13)"},
		"fr": {"le dictionnaire reprend ce que server/client_texts.json dit de lui si ce fichier est encore là, sinon il est en anglais",
			"les messages du serveur reprennent ce que server/client_texts.json dit", "servira l&#39;image", "(extension X13)"},
	} {
		b.lang(lang)
		for p, want := range map[string]string{overlay.ClientTextsDir + "/sgtext_a.json": w.dict, overlay.ClientTextsDir + "/server.json": w.server, "server/tuning.json": w.other} {
			body := strings.ReplaceAll(b.get("/overlay/file/"+p).body, "servira l'image", "servira l&#39;image")
			if !strings.Contains(body, want) || p != "server/tuning.json" && strings.Contains(body, w.other) {
				t.Errorf("%s, %s: the delete box does not say %q", lang, p, want)
			}
		}
		_, list, _ := strings.Cut(b.get("/overlay").body, `id="texts"`)
		list, _, _ = strings.Cut(list, "</details>")
		if strings.Contains(list, w.kind) || strings.Count(list, "<tr>") != 6 || !strings.Contains(list, ">sgtext_a.json</a>") ||
			!strings.Contains(list, `data-filter="#table-texts"`) {
			t.Errorf("%s: folded list: %s", lang, list)
		}
	}
}

// The date of a version is an element of the page, not text, in the sentence read before going
// back to it: a content, and a deletion.
func TestVersionReadback(t *testing.T) {
	e := newEnv(t, false, nil)
	b := e.owner()
	actor := overlay.Actor{ID: 1, Login: "admin"}
	const p = "server/tuning.json"
	for _, ch := range []overlay.Change{{Path: p, Content: []byte(`{"capture_floor_pct": 10}`), AnyBase: true}, {Path: p, Delete: true, AnyBase: true},
		{Path: p, Content: []byte(`{"capture_floor_pct": 20}`), AnyBase: true}} {
		if _, _, err := e.svc.Write(ctx, actor, overlay.OriginAdmin, "", []overlay.Change{ch}); err != nil {
			t.Fatal(err)
		}
	}
	vs, _ := e.svc.Versions(ctx, p, 0)
	if len(vs) != 3 || !vs[1].Deleted() {
		t.Fatalf("versions: %+v", vs)
	}
	for lang, want := range map[string][2]string{
		"en": {"The file is deleted again, as on <time datetime=", "The file becomes again what it was on <time datetime="},
		"fr": {"<time datetime=", "Le fichier redevient ce qu'il était le <time datetime="},
	} {
		b.lang(lang)
		for i, v := range []overlay.Version{vs[1], vs[2]} {
			_, box, ok := strings.Cut(b.get("/overlay/versions/"+itoa(v.ID)).body, `<p class="readback-text">`)
			box, _, _ = strings.Cut(box, "</p>")
			if !ok || !strings.Contains(box, want[i]) || strings.Contains(box, "&lt;") {
				t.Errorf("%s, version %d: %s", lang, i, box)
			}
		}
	}
}

// lang sets the language of the admin for this browser.
func (b *browser) lang(l string) {
	u, _ := url.Parse(b.e.srv.URL)
	b.c.Jar.SetCookies(u, []*http.Cookie{{Name: "bfadmin-lang", Value: l, Path: "/"}})
}
