package forge

// Extension X13 since 2026-12-24 (docs/intended-deviations.md): the client texts, one file per
// dictionary, under server/client_texts/, on the fabricated data of client_texts_test.go.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/cache/cachetest"
)

// ctAll is a batch with every section, and in sgtext_BUFF_DESC a text of an added key.
const ctAll = `{"format": 1, "language": "fr", "texts": {
	"sgtext_en": {"BACK": "Retour", "HELLO": "Bonjour %d amis<br> !", "NEW_1": "Neuf"},
	"sgtext_BUFF_DESC": {"DESC_POISON": "Poison"}},
	"added": {"sgtext_en": {"NEW_1": "New"}},
	"english": {"sgtext_en": {"KEEP": "Kept"}},
	"server": {"Server full.": "Serveur plein.", "Level {x} needed.": "Niveau {x} requis."}}`

// ctSplit writes a client_texts.json as the files of server/client_texts/.
func ctSplit(t *testing.T, single string) map[string]string {
	t.Helper()
	var f struct {
		Texts, Added, English map[string]map[string]string
		Server                map[string]string
	}
	if err := json.Unmarshal([]byte(single), &f); err != nil {
		t.Fatal(err)
	}
	docs := map[string]map[string]any{}
	for section, dicts := range map[string]map[string]map[string]string{"texts": f.Texts, "added": f.Added, "english": f.English} {
		for name, keys := range dicts {
			if docs[name] == nil {
				docs[name] = map[string]any{"format": 2, "language": "fr", "dictionary": name}
			}
			docs[name][section] = keys
		}
	}
	if len(f.Server) > 0 {
		docs["server"] = map[string]any{"format": 2, "language": "fr", "server": f.Server}
	}
	out := map[string]string{}
	for name, doc := range docs {
		b, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		out[ClientTextsDir+"/"+name+".json"] = string(b)
	}
	return out
}

// ctBootFiles runs startup with these files (overlay path -> content), and returns its log too.
func ctBootFiles(t *testing.T, l ctLayout, files map[string]string) (ClientTextsStatus, []string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(l.balance, "server", "client_texts")); err != nil {
		t.Fatal(err)
	}
	for p, text := range files {
		if p != PathClientTexts {
			writeFile(t, filepath.Join(l.balance, p), text)
		}
	}
	ctBoot(t, l, files[PathClientTexts], "fr")
	logs := &cachetest.Logs{}
	SetLogger(logs.Logger())
	defer SetLogger(quietLog)
	LoadClientTextsAtBoot(l.mst)
	// The dry run agrees with startup.
	in := map[string][]byte{}
	for p, text := range files {
		if _, ok := ClientTextsFile(p); ok || p == PathClientTexts {
			in[p] = []byte(text)
		}
	}
	st := GetClientTextsStatus()
	v := ValidateClientTextsFiles(in, l.src("fr"))
	if len(in) > 0 && (v.Error == "") != st.Applied || v.Texts != st.Texts || v.Resource != st.Resource {
		t.Errorf("dry run %+v, startup %+v", v, st)
	}
	for p, f := range v.Files {
		f.Sha256 = Sha256Hex(in[p])
		if !reflect.DeepEqual(f, st.Files[p]) {
			t.Errorf("%s: dry run %+v, startup %+v", p, f, st.Files[p])
		}
	}
	return st, logs.Messages()
}

// ctServed is what startup publishes: each dictionary and each part.
func ctServed(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for base, file := range ClientTextsDictionaries() {
		b, ok := ClientTextsZip("/content/sgtext/" + file)
		if !ok {
			t.Fatalf("%s missing", file)
		}
		out[base] = file + "\x00" + string(b)
	}
	table, _ := ClientTextsTable()
	for i := int32(1); i <= table.FileCount; i++ {
		data, file, _ := ClientTextsPart(table.PartName(i))
		out[table.PartName(i)] = file + "\x00" + string(data)
	}
	return out
}

func dictFile(name string) string { return ClientTextsDir + "/" + name + ".json" }

// The same content gives the same dictionaries and the same F_RESOURCE_MST, whatever its files.
func TestClientTextsFilesSameResult(t *testing.T) {
	l := ctMakeLayout(t)
	one, _ := ctBootFiles(t, l, map[string]string{PathClientTexts: ctAll})
	if !one.Applied || one.Texts != 4 || one.Added != 1 || one.English != 1 || one.Server != 2 {
		t.Fatalf("single file: %+v", one)
	}
	want := ctServed(t)
	split := ctSplit(t, ctAll)
	if len(split) != 3 {
		t.Fatalf("%d files", len(split))
	}
	st, logs := ctBootFiles(t, l, split)
	if !st.Applied || st.Sha256 != "" || len(st.Files) != 3 || st.Files[dictFile("sgtext_en")].Texts != 3 || st.Files[ClientTextsServerFile].Server != 2 {
		t.Fatalf("one file per dictionary: %+v", st)
	}
	if got := ctServed(t); !reflect.DeepEqual(got, want) {
		t.Error("the published dictionaries or parts differ")
	}
	one.Files, one.Sha256, one.BuildMs = nil, "", 0
	st.Files, st.BuildMs = nil, 0
	if !reflect.DeepEqual(st, one) {
		t.Errorf("status %+v, single file %+v", st, one)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "forge: client texts taken: 4 texts in 2 dictionaries") ||
		!strings.Contains(logs[0], "; 3 files of server/client_texts/") {
		t.Errorf("log: %q", logs)
	}
	if got, _ := ServerTextFor("fr", "Level 5 needed."); got != "Niveau 5 requis." {
		t.Errorf("server text: %q", got)
	}
	if got, _ := ClientTextForEnglish("fr", "Back"); got != "Retour" || ClientTextsFor("fr")["NEW_1"] != "Neuf" {
		t.Errorf("by its English: %q", got)
	}
	if ClientTextsOrigin() != "server/client_texts/" {
		t.Errorf("origin: %s", ClientTextsOrigin())
	}
}

// A dictionary's own file replaces everything client_texts.json says about it, without a merge.
func TestClientTextsFilesOverSingle(t *testing.T) {
	l := ctMakeLayout(t)
	st, logs := ctBootFiles(t, l, map[string]string{PathClientTexts: ctAll,
		dictFile("sgtext_en"): `{"format": 2, "language": "fr", "dictionary": "sgtext_en", "texts": {"SHORT": "Bref"}}`})
	one := st.Files[PathClientTexts]
	if !st.Applied || st.Texts != 2 || st.Added != 0 || st.English != 0 || st.Server != 2 ||
		!one.Applied || !reflect.DeepEqual(one.Overridden, []string{"sgtext_en"}) || one.ServerOverridden {
		t.Fatalf("status: %+v", st)
	}
	texts := ClientTextsFor("fr")
	if texts["SHORT"] != "Bref" || texts["BACK"] != "" || texts["DESC_POISON"] != "Poison" {
		t.Errorf("texts: %v", texts)
	}
	b, _ := ClientTextsZip("/sgtext/" + ClientTextsDictionaries()["sgtext_en_338.zip"])
	if _, _, csv := ctUnzip(t, b); strings.Contains(csv, "Retour") || strings.Contains(csv, "NEW_1") || strings.Contains(csv, "Kept") {
		t.Errorf("something of client_texts.json is left:\n%s", csv)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "1 file of server/client_texts/, client_texts.json replaced by them for 1 of its 2 dictionaries") {
		t.Errorf("log: %q", logs)
	}

	st, _ = ctBootFiles(t, l, map[string]string{PathClientTexts: ctAll,
		ClientTextsServerFile: `{"format": 2, "language": "fr", "server": {"Server full.": "Complet."}}`})
	if got, _ := ServerTextFor("fr", "Server full."); got != "Complet." || st.Server != 1 || !st.Files[PathClientTexts].ServerOverridden {
		t.Errorf("server.json: %q %+v", got, st)
	}
	if _, ok := ServerTextFor("fr", "Level 5 needed."); ok {
		t.Error("server.json was merged with the server section")
	}
}

// A refused file is refused alone; its dictionary takes what client_texts.json gives.
func TestClientTextsFilesRefusedAlone(t *testing.T) {
	l := ctMakeLayout(t)
	en := func(rest string) string {
		return `{"format": 2, "language": "fr", "dictionary": "sgtext_en", ` + rest + `}`
	}
	poison := `{"format": 2, "language": "fr", "dictionary": "sgtext_BUFF_DESC", "texts": {"DESC_POISON": "Venin"}}`
	for _, c := range []struct{ name, path, file, want string }{
		{"not JSON", "sgtext_en", `{`, "not a JSON object"},
		{"format 1", "sgtext_en", `{"format": 1, "language": "fr", "dictionary": "sgtext_en", "texts": {"BACK": "x"}}`, "format must be 2"},
		{"language", "sgtext_en", `{"format": 2, "language": "de", "dictionary": "sgtext_en", "texts": {"BACK": "x"}}`, "has no column"},
		{"other dictionary", "sgtext_en", `{"format": 2, "language": "fr", "dictionary": "sgtext_BUFF_DESC", "texts": {"DESC_POISON": "x"}}`,
			`dictionary must be "sgtext_en", the name of the file.`},
		{"no dictionary", "sgtext_en", `{"format": 2, "language": "fr", "texts": {"BACK": "x"}}`, `dictionary must be "sgtext_en"`},
		{"unknown key", "sgtext_en", en(`"server": {"a": "b"}`), `Unknown top-level key "server"`},
		{"nothing", "sgtext_en", `{"format": 2, "language": "fr", "dictionary": "sgtext_en"}`, "none of texts, added and english"},
		{"caret", "sgtext_en", en(`"texts": {"BACK": "a^b"}`), "contains ^"},
		{"two problems", "sgtext_en", en(`"texts": {"BACK": "a^b", "HELLO": "Salut"}`), "contains ^"},
		{"placeholders", "sgtext_en", en(`"texts": {"HELLO": "Salut"}`), "has the placeholders none, but the English has %d <br>"},
		{"unknown keys", "sgtext_en", en(`"texts": {"A": "a", "B": "b", "C": "c", "D": "d", "E": "e", "F": "f", "G": "g"}`),
			"texts names key E, which the client's dictionary sgtext_en_338.zip does not have. And 2 more problems in this file."},
		{"added, there", "sgtext_en", en(`"added": {"BACK": "Back"}`), "added names key BACK"},
		{"english, missing", "sgtext_en", en(`"english": {"NOPE": "x"}`), "a missing key goes in added"},
		{"both", "sgtext_en", en(`"added": {"KEEP": "x"}, "english": {"KEEP": "x"}`), "is in both added and english"},
		{"not listed", "sgtext_other", `{"format": 2, "language": "fr", "dictionary": "sgtext_other", "texts": {"A": "a"}}`, "does not list a dictionary sgtext_other"},
		{"server", "server", `{"format": 2, "language": "fr", "server": {"a {x}": "b"}}`, "has the values none"},
		{"server without texts", "server", `{"format": 2, "language": "fr"}`, "server must be a non-empty object"},
		{"unknown name", "notes", `{}`, "Only sgtext_<name>.json"},
	} {
		p := dictFile(c.path)
		st, logs := ctBootFiles(t, l, map[string]string{PathClientTexts: ctAll, dictFile("sgtext_BUFF_DESC"): poison, p: c.file})
		f := st.Files[p]
		if f.Applied || !strings.Contains(f.Error, c.want) {
			t.Errorf("%s: %+v, want %q", c.name, f, c.want)
		}
		// The others are taken, client_texts.json for sgtext_en included.
		if texts := ClientTextsFor("fr"); !st.Applied || st.Error != "" || texts["BACK"] != "Retour" || texts["DESC_POISON"] != "Venin" || st.Server != 2 {
			t.Errorf("%s: the other files: %+v", c.name, st)
		}
		if len(logs) != 2 || !strings.Contains(logs[0], "forge: client_texts/"+c.path+".json REJECTED: ") || !strings.Contains(logs[0], c.want) {
			t.Errorf("%s: log %q", c.name, logs)
		}
	}
	// Without client_texts.json: English for this dictionary.
	st, _ := ctBootFiles(t, l, map[string]string{dictFile("sgtext_BUFF_DESC"): poison, dictFile("sgtext_en"): en(`"texts": {"NOPE": "x"}`)})
	if texts := ClientTextsFor("fr"); !st.Applied || st.Published != 2 || len(texts) != 1 {
		t.Errorf("English for the refused one: %+v", st)
	}
	// client_texts.json refused, even on a dictionary that has its own file: the files stay.
	bad := strings.Replace(ctAll, `"DESC_POISON"`, `"NOPE"`, 1)
	st, _ = ctBootFiles(t, l, map[string]string{PathClientTexts: bad, dictFile("sgtext_BUFF_DESC"): poison})
	if texts := ClientTextsFor("fr"); !st.Applied || st.Files[PathClientTexts].Applied || len(texts) != 1 || st.Added+st.Server+st.English != 0 {
		t.Errorf("client_texts.json refused: %+v", st)
	}
	// Nothing taken.
	st, logs := ctBootFiles(t, l, map[string]string{dictFile("sgtext_en"): `{}`, dictFile("x"): `{}`})
	if st.Applied || st.Error == "" || ClientTextsServed("fr") || len(logs) != 3 || !strings.Contains(logs[2], "no file is taken") {
		t.Errorf("nothing taken: %+v %q", st, logs)
	}
	// A hidden file (a write that did not finish) is ignored.
	st, _ = ctBootFiles(t, l, map[string]string{ClientTextsDir + "/.sgtext_en.json.tmp-1": `{`})
	if st.Present {
		t.Errorf("hidden file: %+v", st)
	}
}

// The totals are counted over what is taken of all the files; over one, nothing is applied.
func TestClientTextsFilesTotals(t *testing.T) {
	keys := func(prefix string, n int) string {
		var b strings.Builder
		b.WriteByte('{')
		for i := range n {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(`"` + prefix + strconv.Itoa(i) + `":"t"`)
		}
		b.WriteByte('}')
		return b.String()
	}
	dict := func(name, section string, n int) string {
		return `{"format": 2, "language": "fr", "dictionary": "` + name + `", "` + section + `": ` + keys("K", n) + `}`
	}
	l := ctMakeLayout(t)
	half := kMaxClientAdded / 2
	// At the cap: taken.
	st, _ := ctBootFiles(t, l, map[string]string{dictFile("sgtext_en"): dict("sgtext_en", "added", half), dictFile("sgtext_BUFF_DESC"): dict("sgtext_BUFF_DESC", "added", half)})
	if kMaxClientAdded != 20000 || !st.Applied || st.Added != kMaxClientAdded {
		t.Fatalf("added keys at the cap: %+v", st)
	}
	for _, c := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"added", map[string]string{dictFile("sgtext_en"): dict("sgtext_en", "added", half), dictFile("sgtext_BUFF_DESC"): dict("sgtext_BUFF_DESC", "added", half+1)},
			"added holds 20001 keys; at most 20000 are taken. No client text is applied."},
		{"english", map[string]string{dictFile("sgtext_en"): dict("sgtext_en", "english", 600), dictFile("sgtext_BUFF_DESC"): dict("sgtext_BUFF_DESC", "english", 401)},
			"english holds 1001 keys; at most 1000 are taken."},
		{"texts", map[string]string{dictFile("sgtext_en"): dict("sgtext_en", "texts", kMaxClientTexts/2), dictFile("sgtext_BUFF_DESC"): dict("sgtext_BUFF_DESC", "texts", kMaxClientTexts/2+1)},
			"texts holds 200001 texts; at most 200000 are taken."},
		{"server", map[string]string{PathClientTexts: ctAll, ClientTextsServerFile: `{"format": 2, "language": "fr", "server": ` + keys("K", kMaxServerTexts+1) + `}`},
			"server holds 5001 texts; at most 5000 are taken."},
	} {
		st, logs := ctBootFiles(t, l, c.files)
		if st.Applied || !strings.Contains(st.Error, c.want) || ClientTextsServed("fr") {
			t.Errorf("%s: %+v, want %q", c.name, st.Error, c.want)
		}
		if len(logs) != 1 || !strings.Contains(logs[0], "forge: client texts REJECTED: Over all the files of client texts, ") {
			t.Errorf("%s: log %q", c.name, logs)
		}
	}
	// What a file replaces is not counted: the same added keys in both layouts.
	single := `{"format": 1, "language": "fr", "texts": {"sgtext_en": {"BACK": "Retour"}}, "added": {"sgtext_en": ` + keys("K", kMaxClientAdded) + `}}`
	files := ctSplit(t, single)
	files[PathClientTexts] = single
	if st, _ := ctBootFiles(t, l, files); !st.Applied || st.Added != kMaxClientAdded {
		t.Errorf("both layouts: %v %s", st.Applied, st.Error)
	}
}
