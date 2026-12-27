package forge

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A script as the game writes it: a byte order mark, CRLF line ends, the speaker, the bubble,
// lines with the engine's tags, an empty line, a text between chevrons that is no tag.
const testScript = "\xef\xbb\xbf*,type=PARAM,id=39,param=Tilith,#\r\n" +
	"*,type=PARAM,id=15,param=0,#*,type=MSGDRAW,msg=<size=13>It's so hot! <wait=40>I wanna go home!,#*,type=MSGWAIT,#*,type=STOP,id=-1,#\r\n" +
	"*,type=PARAM,id=39,param=Soldier,#\r\n" +
	"*,type=MSGDRAW,msg=Yes.,#*,type=MSGWAIT,#\r\n" +
	"*,type=MSGDRAW,msg=,#*,type=MSGWAIT,#\r\n" +
	"*,type=MSGDRAW,msg=Hey, <rep_handlename>!<br>Are you there?,#*,type=MSGWAIT,#\r\n" +
	"*,type=MSGDRAW,msg=Yes.,#*,type=MSGWAIT,#\r\n" +
	"*,type=MSGDRAW,msg=<Estia> <wait-20>Who goes there?,#*,type=MSGWAIT,#\r\n" +
	"*,type=BGMSTOP,#\r\n"

func scriptsDoc(t *testing.T, language, group string, scripts map[string]*ScriptTexts) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"format": 1, "language": language, "group": group, "scripts": scripts})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Extension X41: what may take the place of a text of a script.
func TestScriptTextError(t *testing.T) {
	for _, c := range []struct{ en, text, why string }{
		{"Hello.", "Bonjour.", ""},
		{"Hello.", "Bonjour\u00a0!", ""},
		{"<size=13>It's so hot! <wait=40>Home!", "<wait=40>Maison ! <size=13>Quelle chaleur !", ""},
		{"One.<br>Two.", "Un. Deux.", ""},
		{"One. Two.", "Un.<br>Deux.", ""},
		{"<Estia> hello <wait-20>", "<Estia> bonjour", ""},
		{"<color=ff0000>Red</color>", "<color=ff0000>Rouge</color>", ""},
		{"Hello.", "  ", "the text is empty"},
		{"Hello.", "Bonjour,#", "the end of a script command"},
		{"Hello.", "Bon\njour", "a control character or a line break"},
		{"Hello.", "Bon\tjour", "a control character or a line break"},
		{"Hello.", "Bonjour\u202f!", "U+202F"},
		{"Hello.", "Bonjour \xff", "not valid UTF-8"},
		{"<wait=40>Hello.", "Bonjour.", "the engine's tags are none instead of <wait=40>"},
		{"<wait=40>Hello.", "<wait=20>Bonjour.", "the engine's tags are <wait=20> instead of <wait=40>"},
		{"Hey, <rep_handlename>!", "Hé !", "instead of <rep_handlename>"},
		{"How did you summon <leader_unit_name>?!", "Comment as-tu invoqué ton unité ?!", "instead of <leader_unit_name>"},
		{"Hello.", "<wait=10>Bonjour.", "the engine's tags are <wait=10> instead of none"},
		{"<color=ff0000>Red</color>", "<color=ff0000>Rouge", "instead of </color> <color=ff0000>"},
		{"Hello.", strings.Repeat("é", 9<<10), "over 16 KiB"},
	} {
		got := ScriptTextError(c.en, c.text)
		if c.why == "" && got != "" || c.why != "" && !strings.Contains(got, c.why) {
			t.Errorf("ScriptTextError(%q, %.40q) = %q, want %q", c.en, c.text, got, c.why)
		}
	}
}

// Extension X41: a script put together. Every byte outside a replaced text is the original's.
func TestApplyScriptTexts(t *testing.T) {
	out, done, left, unused := ApplyScriptTexts([]byte(testScript), &ScriptTexts{})
	if string(out) != testScript || done != 0 || left != 5 || unused != 0 {
		t.Fatalf("no text: done %d, left %d, unused %d, identical %v", done, left, unused, string(out) == testScript)
	}

	texts := &ScriptTexts{
		Names: map[string]string{"Soldier": "Soldat", "Nobody": "Personne"},
		Lines: []ScriptLine{
			{En: "<size=13>It's so hot! <wait=40>I wanna go home!", Text: "<size=13>Quelle chaleur\u00a0! <wait=40>Je veux rentrer\u00a0!"},
			{En: "Yes.", Text: "Oui."},
			{En: "Yes.", Text: "Si.", N: 2},
			{En: "<Estia> <wait-20>Who goes there?", Text: "<Estia> <wait-20>Qui va là ?"},
			{En: "This line left the script.", Text: "Cette réplique a quitté le script."},
		},
	}
	want := strings.NewReplacer(
		"param=Soldier,#", "param=Soldat,#",
		"msg=<size=13>It's so hot! <wait=40>I wanna go home!,#", "msg=<size=13>Quelle chaleur\u00a0! <wait=40>Je veux rentrer\u00a0!,#",
		"msg=<Estia> <wait-20>Who goes there?,#", "msg=<Estia> <wait-20>Qui va là ?,#",
	).Replace(testScript)
	want = strings.Replace(want, "msg=Yes.,#", "msg=Oui.,#", 1)
	want = strings.Replace(want, "msg=Yes.,#", "msg=Si.,#", 1)
	out, done, left, unused = ApplyScriptTexts([]byte(testScript), texts)
	if string(out) != want {
		t.Fatalf("script put together:\n%q\nwant\n%q", out, want)
	}
	// "Hey, <rep_handlename>!…" has no text: left in English; the empty line counts for nothing.
	if done != 4 || left != 1 || unused != 1 {
		t.Fatalf("done %d, left %d, unused %d; want 4, 1, 1", done, left, unused)
	}
	if !bytes.HasPrefix(out, []byte("\xef\xbb\xbf*,type=PARAM,id=39,param=Tilith,#\r\n")) || !bytes.HasSuffix(out, []byte("*,type=BGMSTOP,#\r\n")) {
		t.Fatalf("the bytes around the texts changed: %q", out)
	}
}

// Extension X41: the strict reading of a file.
func TestClientScriptsFileRead(t *testing.T) {
	prev := ClientLanguages()
	SetClientLanguages([]string{"fr", "es"})
	t.Cleanup(func() { SetClientLanguages(prev) })
	const p = ClientScriptsDir + "/fr/map1.json"
	good := `{"format": 1, "language": "fr", "group": "map1", "scripts": {"map1-dungeon1.txt": {"names": {"Soldier": "Soldat"}, "lines": [{"en": "Yes.", "text": "Oui."}, {"en": "Yes.", "text": "Si.", "n": 2}]}}}`
	f := readScriptsFile(p, []byte(good))
	if f.err != "" || f.language != "fr" || f.group != "map1" || len(f.scripts) != 1 ||
		f.scripts["map1-dungeon1.txt"].lines != 2 || f.scripts["map1-dungeon1.txt"].names != 1 || len(f.scripts["map1-dungeon1.txt"].digest) != 16 {
		t.Fatalf("good file: %+v", f)
	}
	// The digest follows the texts of the script, not the rest of the file.
	same := readScriptsFile(ClientScriptsDir+"/fr/other.json", []byte(strings.Replace(strings.Replace(good, `"map1"`, `"other"`, 1),
		`"scripts": {`, `"scripts": {"map2.txt": {"lines": [{"en": "No.", "text": "Non."}]}, `, 1)))
	changed := readScriptsFile(p, []byte(strings.Replace(good, "Si.", "Oui !", 1)))
	renamed := readScriptsFile(p, []byte(strings.Replace(good, "Soldat", "Garde", 1)))
	if same.err != "" || same.scripts["map1-dungeon1.txt"].digest != f.scripts["map1-dungeon1.txt"].digest {
		t.Fatalf("same texts in another file: %+v", same)
	}
	if changed.scripts["map1-dungeon1.txt"].digest == f.scripts["map1-dungeon1.txt"].digest ||
		renamed.scripts["map1-dungeon1.txt"].digest == f.scripts["map1-dungeon1.txt"].digest {
		t.Fatal("a changed line or name keeps the digest")
	}

	for _, c := range []struct{ path, text, why string }{
		{ClientScriptsDir + "/fr/Map1.json", good, "Only files named"},
		{ClientScriptsDir + "/french/map1.json", good, "Only files named"},
		{p, `[]`, "does not read"},
		{p, good + ` {}`, "a single JSON object"},
		{p, strings.Replace(good, `"format": 1`, `"format": 2`, 1), "format must be 1"},
		{p, strings.Replace(good, `"language": "fr"`, `"language": "es"`, 1), `language must be "fr"`},
		{p, strings.Replace(good, `"group": "map1"`, `"group": "map2"`, 1), `group must be "map1"`},
		{p, strings.Replace(good, `"group": "map1",`, `"group": "map1", "note": "x",`, 1), `unknown field "note"`},
		{p, strings.Replace(good, `"text": "Oui."`, `"fr": "Oui."`, 1), `unknown field "fr"`},
		{ClientScriptsDir + "/en/map1.json", strings.Replace(good, `"language": "fr"`, `"language": "en"`, 1), "in English already"},
		{ClientScriptsDir + "/pt/map1.json", strings.Replace(good, `"language": "fr"`, `"language": "pt"`, 1), "BF_LANGUAGES does not offer pt"},
		{p, `{"format": 1, "language": "fr", "group": "map1", "scripts": {}}`, "scripts is empty"},
		{p, `{"format": 1, "language": "fr", "group": "map1", "scripts": {"event/map1.txt": {"lines": [{"en": "a", "text": "b"}]}}}`, "is not the name of a script"},
		{p, `{"format": 1, "language": "fr", "group": "map1", "scripts": {"map1.json": {"lines": [{"en": "a", "text": "b"}]}}}`, "is not the name of a script"},
		{p, `{"format": 1, "language": "fr", "group": "map1", "scripts": {"map1.txt": {}}}`, "Script map1.txt: neither names nor lines"},
		{p, `{"format": 1, "language": "fr", "group": "map1", "scripts": {"map1.txt": null}}`, "Script map1.txt: neither names nor lines"},
		{p, `{"format": 1, "language": "fr", "group": "map1", "scripts": {"map1.txt": {"lines": [{"en": "", "text": "b"}]}}}`, "line 1: en is empty"},
		{p, `{"format": 1, "language": "fr", "group": "map1", "scripts": {"map1.txt": {"lines": [{"en": "a", "text": "b"}, {"en": "a", "text": "c"}]}}}`, "line 2: the same en and n come twice"},
		{p, `{"format": 1, "language": "fr", "group": "map1", "scripts": {"map1.txt": {"lines": [{"en": "a", "text": "b", "n": -1}]}}}`, "line 1: n must be"},
		{p, `{"format": 1, "language": "fr", "group": "map1", "scripts": {"map1.txt": {"lines": [{"en": "a"}]}}}`, "line 1: the text is empty"},
		{p, `{"format": 1, "language": "fr", "group": "map1", "scripts": {"map1.txt": {"lines": [{"en": "<wait=5>a", "text": "b"}]}}}`, "line 1: the engine's tags are none instead of <wait=5>"},
		{p, `{"format": 1, "language": "fr", "group": "map1", "scripts": {"map1.txt": {"names": {"Soldier": "Sol,#dat"}}}}`, `name "Soldier": the text holds ",#"`},
		{p, `{"format": 1, "language": "fr", "group": "map1", "scripts": {"map1.txt": {"names": {"": "Soldat"}}}}`, "a name is empty"},
		{p, `{"format": 1, "language": "fr", "group": "map1", "scripts": {"map1.txt": {"lines": [{"en": "a", "text": "` + strings.Repeat("é", 3<<20) + `"}]}}}`, "over 4 MiB"},
	} {
		if got := readScriptsFile(c.path, []byte(c.text)); !strings.Contains(got.err, c.why) || got.scripts != nil {
			t.Errorf("%s %.90s: %q, want %q", c.path, c.text, got.err, c.why)
		}
	}
}

// Extension X41: the files in service. A script two files hold comes from the first; the files
// are read again when they change; the list of digests follows.
func TestClientScriptsInService(t *testing.T) {
	prevRoot, prevLangs := BalanceRoot(), ClientLanguages()
	root := t.TempDir()
	SetLogger(quietLog)
	SetBalanceRoot(root)
	SetClientLanguages([]string{"fr", "es"})
	ResetClientScriptsForTest()
	t.Cleanup(func() {
		SetBalanceRoot(prevRoot)
		SetClientLanguages(prevLangs)
		ResetClientScriptsForTest()
	})
	write := func(p string, data []byte) {
		t.Helper()
		abs := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, data, 0o644); err != nil {
			t.Fatal(err)
		}
		// The folder is looked at again at once, not two seconds later.
		clientScriptsState.Lock()
		clientScriptsState.checked = time.Time{}
		clientScriptsState.Unlock()
	}
	digests := func(language string) map[string]string {
		t.Helper()
		var list struct {
			Format   int               `json:"format"`
			Language string            `json:"language"`
			Scripts  map[string]string `json:"scripts"`
		}
		if err := json.Unmarshal(ClientScriptsDigests(language), &list); err != nil || list.Format != 1 || list.Language != language || list.Scripts == nil {
			t.Fatalf("digests of %s: %v %s", language, err, ClientScriptsDigests(language))
		}
		return list.Scripts
	}

	// Nothing in the overlay: no text, an empty list, and the list of an address is not kept.
	if _, _, ok := ClientScriptTexts("fr", "map1-dungeon1.txt"); ok || len(digests("fr")) != 0 || len(digests("zz")) != 0 {
		t.Fatal("texts without a file")
	}
	if n := len(clientScriptsState.lists); n != 0 {
		t.Fatalf("%d list(s) kept for languages without a file", n)
	}

	pMap1, pMap2, pBad := ClientScriptsDir+"/fr/map1.json", ClientScriptsDir+"/fr/map2.json", ClientScriptsDir+"/fr/zzz.json"
	write(pMap1, scriptsDoc(t, "fr", "map1", map[string]*ScriptTexts{
		"map1-dungeon1.txt": {Names: map[string]string{"Soldier": "Soldat"}, Lines: []ScriptLine{{En: "Yes.", Text: "Oui."}}},
		"map1-dungeon2.txt": {Lines: []ScriptLine{{En: "No.", Text: "Non."}}},
	}))
	write(pMap2, scriptsDoc(t, "fr", "map2", map[string]*ScriptTexts{
		"map1-dungeon2.txt": {Lines: []ScriptLine{{En: "No.", Text: "Que non."}}},
		"map2-dungeon1.txt": {Lines: []ScriptLine{{En: "Go.", Text: "Va."}, {En: "Now.", Text: "Maintenant."}}},
	}))
	write(pBad, []byte(`{"format": 1, "language": "fr", "group": "zzz", "scripts": {"zzz.txt": {"lines": [{"en": "<wait=1>a", "text": "b"}]}}}`))
	write(ClientScriptsDir+"/fr/notes.txt", []byte("not a file the server reads"))
	write(ClientScriptsDir+"/es/map1.json", scriptsDoc(t, "es", "map1", map[string]*ScriptTexts{
		"map1-dungeon1.txt": {Lines: []ScriptLine{{En: "Yes.", Text: "Sí."}}},
	}))

	st := GetClientScriptsStatus()
	if len(st.Files) != 4 || st.Languages["fr"] != (ClientScriptsTotals{Files: 2, Scripts: 3, Lines: 4}) ||
		st.Languages["es"] != (ClientScriptsTotals{Files: 1, Scripts: 1, Lines: 1}) {
		t.Fatalf("status: %+v", st)
	}
	if f := st.Files[pMap1]; f.Error != "" || f.Scripts != 2 || f.Lines != 2 || f.Names != 1 || len(f.SetAside) != 0 || f.Language != "fr" || f.Group != "map1" || len(f.Sha256) != 64 {
		t.Fatalf("map1: %+v", f)
	}
	if f := st.Files[pMap2]; f.Error != "" || f.Scripts != 1 || f.Lines != 2 || len(f.SetAside) != 1 || f.SetAside[0].Script != "map1-dungeon2.txt" ||
		!strings.Contains(f.SetAside[0].Reason, "already given by "+pMap1) {
		t.Fatalf("map2: %+v", f)
	}
	if f := st.Files[pBad]; !strings.Contains(f.Error, "Script zzz.txt: line 1: the engine's tags") || f.Scripts != 0 {
		t.Fatalf("refused file: %+v", f)
	}

	texts, from, ok := ClientScriptTexts("fr", "map1-dungeon2.txt")
	if !ok || from != pMap1 || len(texts.Lines) != 1 || texts.Lines[0].Text != "Non." {
		t.Fatalf("a script two files hold: %+v from %q, %v", texts, from, ok)
	}
	if texts, from, ok = ClientScriptTexts("es", "map1-dungeon1.txt"); !ok || from != ClientScriptsDir+"/es/map1.json" || texts.Lines[0].Text != "Sí." {
		t.Fatalf("spanish: %+v from %q, %v", texts, from, ok)
	}
	for _, c := range [][2]string{{"fr", "zzz.txt"}, {"fr", "map9.txt"}, {"es", "map2-dungeon1.txt"}, {"pt", "map1-dungeon1.txt"}, {"en", "map1-dungeon1.txt"}} {
		if _, _, ok := ClientScriptTexts(c[0], c[1]); ok {
			t.Errorf("texts for %s in %s", c[1], c[0])
		}
	}
	before := digests("fr")
	if len(before) != 3 || len(before["map1-dungeon1.txt"]) != 16 || len(digests("es")) != 1 || before["zzz.txt"] != "" {
		t.Fatalf("digests: %v", before)
	}
	if !bytes.HasPrefix(ClientScriptsDigests("fr"), []byte(`{"format":1,"language":"fr","scripts":{"map1-dungeon1.txt":"`)) {
		t.Fatalf("list: %s", ClientScriptsDigests("fr"))
	}

	// A file changes: one script's digest with it, the others keep theirs.
	write(pMap1, scriptsDoc(t, "fr", "map1", map[string]*ScriptTexts{
		"map1-dungeon1.txt": {Names: map[string]string{"Soldier": "Soldat"}, Lines: []ScriptLine{{En: "Yes.", Text: "Oui, bien sûr."}}},
		"map1-dungeon2.txt": {Lines: []ScriptLine{{En: "No.", Text: "Non."}}},
	}))
	after := digests("fr")
	if after["map1-dungeon1.txt"] == before["map1-dungeon1.txt"] || after["map1-dungeon2.txt"] != before["map1-dungeon2.txt"] ||
		after["map2-dungeon1.txt"] != before["map2-dungeon1.txt"] {
		t.Fatalf("digests after a change: %v, before %v", after, before)
	}
	if texts, _, ok = ClientScriptTexts("fr", "map1-dungeon1.txt"); !ok || texts.Lines[0].Text != "Oui, bien sûr." {
		t.Fatalf("texts after a change: %+v", texts)
	}

	// The first file leaves: the second one gives the script they shared; the refused one is fixed.
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(pMap1))); err != nil {
		t.Fatal(err)
	}
	write(pBad, scriptsDoc(t, "fr", "zzz", map[string]*ScriptTexts{"zzz.txt": {Lines: []ScriptLine{{En: "a", Text: "b"}}}}))
	st = GetClientScriptsStatus()
	if _, there := st.Files[pMap1]; there || st.Languages["fr"] != (ClientScriptsTotals{Files: 2, Scripts: 3, Lines: 4}) ||
		len(st.Files[pMap2].SetAside) != 0 || st.Files[pBad].Error != "" {
		t.Fatalf("status after the removal: %+v", st)
	}
	if texts, from, ok = ClientScriptTexts("fr", "map1-dungeon2.txt"); !ok || from != pMap2 || texts.Lines[0].Text != "Que non." {
		t.Fatalf("the script they shared: %+v from %q", texts, from)
	}
	if _, _, ok = ClientScriptTexts("fr", "map1-dungeon1.txt"); ok {
		t.Fatal("texts of a removed file")
	}
	if d := digests("fr"); len(d) != 3 || d["map1-dungeon1.txt"] != "" || d["zzz.txt"] == "" || d["map1-dungeon2.txt"] == before["map1-dungeon2.txt"] {
		t.Fatalf("digests after the removal: %v", d)
	}

	// A script the game does not have is named and not counted, in the dry run and in service,
	// without a change of the file; its texts stay ready, and its digest in the list.
	SetClientScriptNames(func(name string) bool { return name != "map2-dungeon1.txt" })
	t.Cleanup(func() { SetClientScriptNames(nil) })
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(pMap2)))
	if err != nil {
		t.Fatal(err)
	}
	dry := ValidateClientScriptsFiles(map[string][]byte{pMap2: data})
	if f := dry.Files[pMap2]; f.Error != "" || f.Scripts != 1 || f.Lines != 1 || len(f.SetAside) != 1 || f.SetAside[0].Script != "map2-dungeon1.txt" ||
		!strings.Contains(f.SetAside[0].Reason, "no script of this name") {
		t.Fatalf("dry run: %+v", f)
	}
	clientScriptsState.Lock()
	clientScriptsState.checked = time.Time{} // two seconds later
	clientScriptsState.Unlock()
	st = GetClientScriptsStatus()
	if f := st.Files[pMap2]; f.Scripts != 1 || f.Lines != 1 || len(f.SetAside) != 1 || f.SetAside[0].Script != "map2-dungeon1.txt" ||
		st.Languages["fr"] != (ClientScriptsTotals{Files: 2, Scripts: 2, Lines: 2}) {
		t.Fatalf("in service with a script the game lacks: %+v %+v", f, st.Languages)
	}
	if texts, _, ok = ClientScriptTexts("fr", "map2-dungeon1.txt"); !ok || len(texts.Lines) != 2 || digests("fr")["map2-dungeon1.txt"] == "" {
		t.Fatalf("texts of a script the game lacks: %+v %v", texts, ok)
	}
	// The game gets the script: counted again, the file untouched.
	SetClientScriptNames(func(string) bool { return true })
	clientScriptsState.Lock()
	clientScriptsState.checked = time.Time{}
	clientScriptsState.Unlock()
	if st = GetClientScriptsStatus(); st.Files[pMap2].Scripts != 2 || len(st.Files[pMap2].SetAside) != 0 ||
		st.Languages["fr"] != (ClientScriptsTotals{Files: 2, Scripts: 3, Lines: 4}) {
		t.Fatalf("after the game got the script: %+v", st)
	}

	// Without an overlay: nothing.
	SetBalanceRoot("")
	if _, _, ok = ClientScriptTexts("fr", "map2-dungeon1.txt"); ok || len(digests("fr")) != 0 || len(GetClientScriptsStatus().Files) != 0 {
		t.Fatal("texts without an overlay")
	}
}
