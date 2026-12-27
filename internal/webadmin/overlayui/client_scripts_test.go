package overlayui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"bfserver/internal/forge"
	"bfserver/internal/overlay"
)

// scriptsFile is a file of quest dialogues the server takes: path, content.
func scriptsFile(i int) (string, string) {
	return fmt.Sprintf("%s/fr/map%02d.json", overlay.ClientScriptsDir, i),
		fmt.Sprintf(`{"format": 1, "language": "fr", "group": "map%02d", "scripts": {"map%d-dungeon1.txt": {"lines": [{"en": "Yes.", "text": "Oui."}]}}}`, i, i)
}

// scriptsEnv is newEnv with n files of quest dialogues that the server reads.
func scriptsEnv(t *testing.T, n int) *env {
	t.Helper()
	files := map[string]string{"server/tuning.json": `{"fusion_sp_chance_pct": 30}`}
	for i := range n {
		p, text := scriptsFile(i + 1)
		files[p] = text
	}
	langs, root := forge.ClientLanguages(), forge.BalanceRoot()
	t.Cleanup(func() {
		forge.SetClientLanguages(langs)
		forge.SetBalanceRoot(root)
		forge.ResetClientScriptsForTest()
	})
	e := newEnv(t, true, files)
	forge.SetClientLanguages([]string{"fr"})
	forge.SetBalanceRoot(e.root)
	forge.ResetClientScriptsForTest()
	return e
}

// The files of server/client_scripts/ (extension X41, a few hundred of them) are folded in the
// list, in the export and in the preview of an import, like those of server/client_texts/; a few
// of them are not. What is in service is said once, above them.
func TestClientScriptsFolded(t *testing.T) {
	const heading = "Quest dialogues, one file per map, quest or event: %d files"
	const published = `id="scripts-published"`
	// main is the page without its menu; block the folded family, "" without one; rest the page
	// without that block.
	main := func(b *browser, path string) string {
		t.Helper()
		r := b.get(path)
		if r.code != http.StatusOK {
			t.Fatalf("%s: %d", path, r.code)
		}
		noInline(t, path, r.body)
		_, body, _ := strings.Cut(r.body, "<main")
		return strings.ReplaceAll(body, "&#34;", `"`)
	}
	split := func(body, title string) (block, rest string) {
		at := strings.Index(body, `<summary id="`+title+`"`)
		if at < 0 {
			return "", body
		}
		from := strings.LastIndex(body[:at], "<details")
		to := at + strings.Index(body[at:], "</details>")
		return body[from:to], body[:from] + body[to:]
	}

	// Few files: named one by one, with what is in service.
	b := scriptsEnv(t, overlay.FoldClientTexts).owner()
	body := main(b, "/overlay")
	if block, rest := split(body, "title-scripts"); block != "" || !strings.Contains(rest, "server/client_scripts/fr/map03.json") {
		t.Error("few files: folded")
	}
	if want := `Quest dialogues in service: 3 "fr" scripts, 3 lines in 3 files.`; !strings.Contains(body, published) || !strings.Contains(body, want) {
		t.Errorf("few files: no sentence %q", want)
	}

	// Many: folded.
	e := scriptsEnv(t, 40)
	b = e.owner()
	for _, path := range []string{"/overlay", "/export"} {
		block, rest := split(main(b, path), "title-scripts")
		if !strings.Contains(block, fmt.Sprintf(heading, 40)) || !strings.Contains(block, "fr/map40.json") || strings.Contains(rest, "/map40.json") ||
			!strings.Contains(rest, "server/tuning.json") {
			t.Errorf("%s: the files are not folded", path)
		}
		if strings.Contains(block, "<details open") || strings.Contains(block, `id="scripts" open`) || strings.Contains(block, "pending restart") {
			t.Errorf("%s: block open or waiting without a reason", path)
		}
	}
	for lang, want := range map[string][]string{
		"en": {"Quest dialogues in service: 40 ", fmt.Sprintf(heading, 40), "They are read again when they change, within 2 s."},
		"fr": {"Dialogues des quêtes en service : 40 ", "Dialogues des quêtes, un fichier par carte, quête ou événement : 40 fichiers", "Ils sont relus quand ils changent, sous 2 s."},
	} {
		b.lang(lang)
		body := main(b, "/overlay")
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("list, %s: no %q", lang, w)
			}
		}
	}
	b.lang("en")
	p, text := scriptsFile(1)
	if body := main(b, "/overlay/file/"+p); !strings.Contains(body, "Within 2 s, the scripts of this file are served in English again.") {
		t.Error("file: the delete box does not say what happens")
	}
	// Another domain: neither the block nor the sentence. Theirs: no "No file" beside the block.
	if body := main(b, "/overlay?domain=missions"); strings.Contains(body, `id="scripts"`) || strings.Contains(body, published) {
		t.Error("list of another domain: the quest dialogues are shown")
	}
	if body := main(b, "/overlay?domain="+overlay.DomainBalance); !strings.Contains(body, `id="scripts"`) || strings.Contains(body, "No file of this domain") {
		t.Error("list of their domain: no block, or an empty list beside it")
	}

	// The preview of an import: the files that would be taken are folded.
	raw := map[string]json.RawMessage{}
	for i := range 10 {
		p, text := scriptsFile(i + 1)
		raw[p] = json.RawMessage(strings.Replace(text, "Oui.", "Oui !", 1))
	}
	doc, _ := json.Marshal(overlay.Envelope{Format: overlay.ExportFormat, Version: overlay.ExportVersion, Domain: overlay.DomainBalance, Files: raw,
		Records: map[string]json.RawMessage{}})
	r := b.upload("/import", "/import", "overlay-import.json", doc, nil)
	if r.code != http.StatusSeeOther {
		t.Fatalf("import: %d", r.code)
	}
	if block, rest := split(main(b, r.loc), "title-folded-scripts"); !strings.Contains(block, "Quest dialogues, one file per map, quest or event: ") ||
		!strings.Contains(block, "map10.json") || strings.Contains(rest, `<span class="mono">server/client_scripts/`) {
		t.Error("import: the files are not folded")
	}

	// A rejected file opens the block.
	writeFile(t, e.root+"/"+p, strings.Replace(text, `"group": "map01"`, `"group": "map02"`, 1))
	forge.ResetClientScriptsForTest()
	if body := main(b, "/overlay"); !strings.Contains(body, `id="scripts" open`) || !strings.Contains(body, "1 rejected") {
		t.Error("list: a rejected file does not open the block")
	}
}
