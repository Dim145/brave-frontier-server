package overlay

// Extension X13 since 2026-12-24: the client texts, one file per dictionary, under
// server/client_texts/ (docs/intended-deviations.md).

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/cache/cachetest"
	"bfserver/internal/forge"
)

// splitClientTexts writes a client_texts.json as the files of server/client_texts/.
func splitClientTexts(t *testing.T, single []byte) map[string]string {
	t.Helper()
	var f struct {
		Texts, Added, English map[string]map[string]string
		Server                map[string]string
	}
	if err := json.Unmarshal(single, &f); err != nil {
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

// publishedClientTexts is what startup published: each dictionary, by its name in the dump.
func publishedClientTexts(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for base, file := range forge.ClientTextsDictionaries() {
		b, ok := forge.ClientTextsZip("/content/sgtext/" + file)
		if !ok {
			t.Fatalf("%s: not served", file)
		}
		out[base] = file + "\x00" + string(b)
	}
	return out
}

// textsFixture is an overlay on a fabricated game of two dictionaries.
func textsFixture(t *testing.T, files map[string]string) *fixture {
	t.Helper()
	f := newFixture(t, files)
	mst, assets := f.s.cfg.MstRoot, filepath.Join(filepath.Dir(f.root), "game_content")
	write(t, filepath.Join(mst, "version_info_mst.json"),
		`{"W": [{"moWQ30GH": "F_RESOURCE_MST", "e3QNsuZ8": "", "d2RFtP8T": "3275", "H6k1LIxC": "1", "5kbnkTp0": "2"}]}`)
	write(t, filepath.Join(assets, "mst", "Ver3275_hdt2N6mr.dat"), string(forge.EncodeClientPart([]json.RawMessage{
		json.RawMessage(`{"ZwstRU92":"\/sgtext\/sgtext_en_338.zip"}`), json.RawMessage(`{"ZwstRU92":"\/sgtext\/sgtext_menu_41.zip"}`)}, "z5dp9GX8")))
	for name, csv := range map[string]string{"sgtext_en_338": "BACK^Back^a^b^c^d^e\nHELLO^Hello %d^a^b^c^d^e\n", "sgtext_menu_41": "HOME^Home^a^b^c^d^e\n"} {
		var b bytes.Buffer
		zw := zip.NewWriter(&b)
		w, err := zw.Create(name + ".csv")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte(csv))))
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(assets, "content", "sgtext", name+".zip"), b.String())
	}
	forge.SetClientAssetRoots([]string{assets})
	forge.SetClientLanguages([]string{"fr"})
	forge.ResetClientTextsForTest()
	t.Cleanup(func() {
		forge.SetClientAssetRoots(nil)
		forge.SetClientLanguages(nil)
		forge.SetBalanceRoot("")
		forge.ResetClientTextsForTest()
	})
	return f
}

// restart is a restart of the server on the overlay as it is.
func (f *fixture) restart() {
	f.t.Helper()
	forge.SetBalanceRoot(f.root)
	forge.LoadClientTextsAtBoot(f.s.cfg.MstRoot)
	f.s = New(f.s.cfg)
}

const (
	pathEn, pathMenu, pathServer = ClientTextsDir + "/sgtext_en.json", ClientTextsDir + "/sgtext_menu.json", ClientTextsDir + "/server.json"
	testSingle                   = `{"format": 1, "language": "fr", "texts": {"sgtext_en": {"BACK": "Retour"}, "sgtext_menu": {"HOME": "Accueil"}}, "server": {"Full.": "Plein."}}`
	testEn                       = `{"format": 2, "language": "fr", "dictionary": "sgtext_en", "texts": {"BACK": "Retour", "HELLO": "Salut %d", "NEW": "Neuf"}, "added": {"NEW": "New"}}`
	testMenu                     = `{"format": 2, "language": "fr", "dictionary": "sgtext_menu", "texts": {"HOME": "Accueil"}}`
	testServer                   = `{"format": 2, "language": "fr", "server": {"Full.": "Complet."}}`
)

func TestClientTextsFilesRegistry(t *testing.T) {
	for _, p := range []string{pathEn, pathServer} {
		spec, ok := Lookup(p)
		if !ok || spec.Kind.ID != KindClientTextsDict || spec.Kind.Apply != ApplyBoot || !spec.Writable || spec.Unread != "" || MaxFileSize(p) != MaxImport {
			t.Errorf("%s: %+v", p, spec)
		}
		if got := dependents(p); !slices.Equal(got, []string{PathClientTexts}) {
			t.Errorf("%s: dependents %v", p, got)
		}
	}
	for _, p := range []string{ClientTextsDir + "/notes.json", ClientTextsDir + "/sgtext_en.txt", ClientTextsDir + "/old/sgtext_en.json"} {
		if spec, _ := Lookup(p); spec.Writable || !strings.Contains(spec.Unread, "sgtext_<name>.json") {
			t.Errorf("%s: %+v", p, spec)
		}
	}
	for doc, want := range map[string]string{
		testEn:     pathEn,
		testServer: pathServer,
		testSingle: PathClientTexts,
		`{"format": 2, "language": "fr", "dictionary": "sgtext_x", "english": {"A": "a"}}`: ClientTextsDir + "/sgtext_x.json",
		`{"format": 2, "language": "fr", "dictionary": "server", "texts": {}}`:             "",
		`{"format": 2, "language": "fr", "dictionary": "../sgtext_x", "texts": {}}`:        "",
		`{"format": 2, "language": "fr", "dictionary": "sgtext_x", "server": {}}`:          "",
	} {
		var v any
		if err := json.Unmarshal([]byte(doc), &v); err != nil {
			t.Fatal(err)
		}
		if p, ok := deducePath(v); ok != (want != "") || ok && p != want {
			t.Errorf("deducePath(%s) = %q, %v, want %q", doc, p, ok, want)
		}
	}
}

// A lone file and an envelope of the whole folder are imported; each file waits for the restart
// on its own, has its history, and goes back to a version; the export gives the envelope back.
func TestClientTextsFilesImport(t *testing.T) {
	f := textsFixture(t, map[string]string{PathClientTexts: testSingle})
	if m := ClientTextsPublished(); !m.IsZero() {
		t.Errorf("published before any startup: %q", inEN(m))
	}
	f.restart()
	state := func(p string) FileState {
		t.Helper()
		st, err := f.s.State(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	apply := func(doc string) *Report {
		t.Helper()
		imp, err := f.s.ParseImport([]byte(doc), "")
		if err != nil {
			t.Fatal(err)
		}
		changes, err := f.s.Changes(imp)
		if err != nil {
			t.Fatal(err)
		}
		_, rep, err := f.s.ApplyImport(ctx, f.actor, imp, changes)
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	if st := state(PathClientTexts); st.State != StateApplied || !strings.Contains(inEN(st.Detail), "F_RESOURCE_MST") {
		t.Fatalf("single file: %+v", st)
	}

	rep := apply(testEn)
	if len(rep.Files) != 2 || rep.Files[0].Spec.Path != pathEn || inEN(rep.Files[0].After.Summary) != `3 "fr" texts in sgtext_en, 1 key added` ||
		rep.Files[1].Spec.Path != PathClientTexts || !strings.Contains(inEN(rep.Files[1].After.Summary), "replaced by their own file: sgtext_en") {
		t.Fatalf("lone file: %+v", rep.Files)
	}
	if st := state(pathEn); st.State != StatePending || state(PathClientTexts).State != StateApplied {
		t.Fatalf("after the lone file: %+v", st)
	}

	// The whole folder in one envelope.
	files := map[string]json.RawMessage{pathEn: json.RawMessage(testEn), pathMenu: json.RawMessage(testMenu), pathServer: json.RawMessage(testServer)}
	doc, _ := json.Marshal(Envelope{Format: ExportFormat, Version: ExportVersion, Domain: DomainBalance, Files: files, Records: map[string]json.RawMessage{}})
	rep = apply(string(doc))
	if n := len(rep.Changed()); n != 2 { // sgtext_en is the same
		t.Fatalf("envelope: %d files changed", n)
	}
	if s := inEN(rep.Files[len(rep.Files)-1].After.Summary); !strings.Contains(s, "it can be deleted") {
		t.Errorf("single file, everything replaced: %s", s)
	}
	f.restart()
	for p, want := range map[string]string{pathEn: `Applied at startup: 3 "fr" texts in sgtext_en, 1 key added.`, pathMenu: `Applied at startup: 1 "fr" text in sgtext_menu.`,
		pathServer: `Applied at startup: 1 server text in "fr".`} {
		if st := state(p); st.State != StateApplied || inEN(st.Detail) != want {
			t.Errorf("%s: %s %q, want %q", p, st.State, inEN(st.Detail), want)
		}
	}
	if got, _ := forge.ServerTextFor("fr", "Full."); got != "Complet." {
		t.Errorf("server text: %q", got)
	}
	// No file of the folder gives the number of F_RESOURCE_MST in its state (2026-12-26: after an
	// import in production it was in the startup log only): the family says it once.
	published := forge.GetClientTextsStatus().Resource.Version
	number := strconv.Itoa(int(published))
	if got, want := inEN(ClientTextsPublished()), `4 "fr" texts in 2 dictionaries; 2 dictionaries published with this column, F_RESOURCE_MST v`+number; got != want || published <= 3275 {
		t.Errorf("published: %q, want %q", got, want)
	}
	if got, want := ClientTextsPublished().In("fr"), `4 textes « fr » dans 2 dictionnaires ; 2 dictionnaires publiés avec cette colonne, F_RESOURCE_MST v`+number; got != want {
		t.Errorf("published, in French: %q, want %q", got, want)
	}
	for _, p := range []string{pathEn, pathMenu, pathServer} {
		if d := inEN(state(p).Detail); strings.Contains(d, "F_RESOURCE_MST") {
			t.Errorf("%s gives the number in its own state (%q): the family's sentence is no longer needed", p, d)
		}
	}

	// Export, then import elsewhere: the same files.
	data, _, err := f.s.Export(ctx, f.actor, Selection{Domain: DomainBalance})
	if err != nil {
		t.Fatal(err)
	}
	g := textsFixture(t, nil)
	imp, err := g.s.ParseImport(data, "")
	if err != nil {
		t.Fatal(err)
	}
	changes, _ := g.s.Changes(imp)
	if _, _, err := g.s.ApplyImport(ctx, g.actor, imp, changes); err != nil {
		t.Fatal(err)
	}
	for p := range files {
		a, _ := f.read(p)
		if b, ok := g.read(p); !ok || a != b {
			t.Errorf("%s: %q after a round trip, %q before", p, b, a)
		}
	}

	// A refused text blocks its file alone, and the message names the key.
	bad := strings.Replace(testMenu, `"HOME"`, `"NOPE"`, 1)
	if _, _, err := g.s.Write(ctx, g.actor, OriginAdmin, "", []Change{{Path: pathMenu, Content: []byte(bad), AnyBase: true}}); err == nil ||
		!strings.Contains(err.Error(), pathMenu+": texts names key NOPE") {
		t.Errorf("refused file: %v", err)
	}
	// History of one file.
	if _, _, err := g.s.Write(ctx, g.actor, OriginAdmin, "", []Change{{Path: pathMenu, Content: []byte(strings.Replace(testMenu, "Accueil", "Maison", 1)), AnyBase: true}}); err != nil {
		t.Fatal(err)
	}
	if vs, err := g.s.Versions(ctx, pathMenu, 0); err != nil || len(vs) != 2 {
		t.Errorf("versions of %s: %d, %v", pathMenu, len(vs), err)
	}
	if vs, _ := g.s.Versions(ctx, pathEn, 0); len(vs) != 1 {
		t.Errorf("versions of %s: %d", pathEn, len(vs))
	}
	// One file goes back to its version, the others stay.
	vs, _ := g.s.Versions(ctx, pathMenu, 0)
	now, _ := g.s.State(ctx, pathMenu)
	if _, _, err := g.s.Rollback(ctx, g.actor, vs[1].ID, now.SHA); err != nil {
		t.Fatal(err)
	}
	if text, _ := g.read(pathMenu); !strings.Contains(text, "Accueil") {
		t.Errorf("after going back: %s", text)
	}
	if a, _ := f.read(pathEn); a == "" {
		t.Error("the other file is gone")
	} else if b, _ := g.read(pathEn); a != b {
		t.Errorf("going back changed %s", pathEn)
	}
}

// A refused file at startup is refused alone, in the admin too; the list validates the family
// once, and not again without a change.
func TestClientTextsFilesList(t *testing.T) {
	f := textsFixture(t, map[string]string{pathEn: strings.Replace(testEn, "Salut %d", "Salut", 1), pathMenu: testMenu, pathServer: testServer,
		ClientTextsDir + "/notes.json": `{}`})
	f.restart()
	before := clientTextsJudgements.Load()
	list, err := f.s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]FileState{}
	for _, st := range list {
		states[st.Spec.Path] = st
	}
	if st := states[pathEn]; st.State != StateRefused || !strings.Contains(inEN(st.Detail), "The text of HELLO") || !strings.Contains(inEN(st.Detail), "the others are applied") {
		t.Errorf("refused file: %+v", st)
	}
	if states[pathMenu].State != StateApplied || states[pathServer].State != StateApplied || states[ClientTextsDir+"/notes.json"].State != StateUnread {
		t.Errorf("the others: %s, %s, %s", states[pathMenu].State, states[pathServer].State, states[ClientTextsDir+"/notes.json"].State)
	}
	if _, err := f.s.List(ctx); err != nil {
		t.Fatal(err)
	}
	if n := clientTextsJudgements.Load() - before; n != 1 {
		t.Errorf("%d validations for two lists, want 1", n)
	}
}

// The files of a real batch give the very dictionaries of the single file
// (BF_CLIENT_TEXTS_BATCH: its client_texts.json; or, for a batch already written one file per
// dictionary, its folder, or its overlay-import.json). Without it, a batch of data/game/layers/.
// With BF_CLIENT_TEXTS_PREVIOUS, the batch the players hold, that batch is started first and the
// record of its numbers (forge.PathClientTextsVersions) is handed to the startup of the new one, as
// on a server that goes from one to the other: the test fails on a dictionary that changes and
// keeps its number.
func TestClientTextsFilesLikeBoot(t *testing.T) {
	if _, err := os.Stat(filepath.Join(cachetest.Root(), "data/game/assets/content/sgtext/sgtext_en_338.zip")); err != nil {
		t.Skip(err)
	}
	batch := os.Getenv("BF_CLIENT_TEXTS_BATCH")
	if batch == "" {
		batch = cachetest.Layer("language-fr-2026-12-06b/client_texts.json")
		if _, err := os.Stat(batch); err != nil {
			t.Skip(err)
		}
	} else if !filepath.IsAbs(batch) {
		batch = filepath.Join(cachetest.Root(), batch)
	}

	// The batch the players hold today (BF_CLIENT_TEXTS_PREVIOUS, named like the batch): what
	// it publishes is kept, to see below which dictionaries change and keep their number.
	var before map[string]string
	record := "" // the numbers the previous batch was published under
	withRecord := func(overlay map[string]string) map[string]string {
		if record == "" {
			return overlay
		}
		out := maps.Clone(overlay)
		out[forge.PathClientTextsVersions] = record
		return out
	}
	if prev := os.Getenv("BF_CLIENT_TEXTS_PREVIOUS"); prev != "" {
		if !filepath.IsAbs(prev) {
			prev = filepath.Join(cachetest.Root(), prev)
		}
		held := map[string]string{}
		if strings.HasSuffix(prev, ".json") {
			single, err := os.ReadFile(prev)
			if err != nil {
				t.Fatal(err)
			}
			held[PathClientTexts] = string(single)
		} else {
			entries, err := os.ReadDir(filepath.Join(prev, "client_texts"))
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				b, err := os.ReadFile(filepath.Join(prev, "client_texts", e.Name()))
				if err != nil {
					t.Fatal(err)
				}
				held[ClientTextsDir+"/"+e.Name()] = string(b)
			}
		}
		if _, st := bootClientTexts(t, held); !st.Applied || st.Error != "" {
			t.Fatalf("previous batch %s: %+v", prev, st)
		}
		before = publishedClientTexts(t)
		b, err := os.ReadFile(filepath.Join(forge.BalanceRoot(), filepath.FromSlash(forge.PathClientTextsVersions)))
		if err != nil {
			t.Fatalf("record of the previous batch: %v", err)
		}
		record = string(b)
	}

	var files map[string]string
	var want map[string]string
	var one forge.ClientTextsStatus
	if strings.HasSuffix(batch, ".json") {
		single, err := os.ReadFile(batch)
		if err != nil {
			t.Fatal(err)
		}
		if _, one = bootClientTexts(t, withRecord(map[string]string{PathClientTexts: string(single)})); !one.Applied {
			t.Fatalf("single file: %+v", one)
		}
		want = publishedClientTexts(t)
		files = splitClientTexts(t, single)
	} else {
		files = map[string]string{}
		dir := filepath.Join(batch, "client_texts")
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			b, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			files[ClientTextsDir+"/"+e.Name()] = string(b)
		}
	}

	s, st := bootClientTexts(t, withRecord(files))
	if !st.Applied || st.Error != "" || st.Published != 103 || len(st.Files) != len(files) {
		t.Fatalf("one file per dictionary: %+v", st)
	}
	for p, f := range st.Files {
		if !f.Applied || f.Error != "" {
			t.Errorf("%s: %+v", p, f)
		}
	}
	got := publishedClientTexts(t)
	if before != nil {
		// The client downloads a dictionary when it has no file of that number: a dictionary
		// whose content changes while its number stays is never downloaded by a player who
		// holds the previous batch. Drawn from the content alone, the number stayed once in a
		// thousand; the record of the numbers published keeps it from staying.
		file := func(published string) string {
			name, _, _ := strings.Cut(published, "\x00")
			return name
		}
		changed, stuck := 0, []string{}
		for base, now := range got {
			was, ok := before[base]
			if !ok || was == now {
				continue
			}
			changed++
			if file(was) == file(now) {
				stuck = append(stuck, file(now))
			}
		}
		slices.Sort(stuck)
		if len(stuck) > 0 {
			t.Errorf("%d dictionaries change and keep their number, a player who holds the previous batch keeps the old file: %v", len(stuck), stuck)
		}
		t.Logf("%d dictionaries of %d change from the previous batch, %d of them keep their number", changed, len(got), len(stuck))
	}
	if want != nil {
		same := 0
		for base := range want {
			if got[base] == want[base] {
				same++
			}
		}
		if same != 103 || len(got) != 103 || st.Resource != one.Resource || st.Texts != one.Texts || st.Added != one.Added || st.English != one.English || st.Server != one.Server {
			t.Fatalf("%d dictionaries of 103 are the same; F_RESOURCE_MST %+v, single file %+v", same, st.Resource, one.Resource)
		}
		t.Logf("103 dictionaries identical to the single file's, F_RESOURCE_MST v%d both ways", st.Resource.Version)
	}
	t.Logf("%d files: %d texts in %d dictionaries, %d keys added, %d English replaced, %d server texts, F_RESOURCE_MST v%d, %d ms",
		len(files), st.Texts, st.Touched, st.Added, st.English, st.Server, st.Resource.Version, st.BuildMs)
	forge.ResetClientTextsForTest()
	kept, peak, _ := heapCost(func() { forge.LoadClientTextsAtBoot(forge.ClientMstRoot()) })
	t.Logf("heap kept after GC %+d MiB, peak %+d MiB", kept>>20, peak>>20)

	// The admin: every file accepted, the whole folder in one import.
	list, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range list {
		if IsClientTextsDict(f.Spec.Path) && (f.State != StateApplied || f.Verdict.Status != VerdictOK) {
			t.Errorf("%s: %s, %+v", f.Spec.Path, f.State, f.Verdict)
		}
	}
	raw := map[string]json.RawMessage{}
	largest := 0
	for p, text := range files {
		raw[p] = json.RawMessage(text)
		largest = max(largest, len(text))
	}
	doc, err := json.Marshal(Envelope{Format: ExportFormat, Version: ExportVersion, Domain: DomainBalance, Files: raw, Records: map[string]json.RawMessage{}})
	if !strings.HasSuffix(batch, ".json") {
		doc, err = os.ReadFile(filepath.Join(batch, "overlay-import.json"))
	}
	if err != nil {
		t.Fatal(err)
	}
	imp, err := s.ParseImport(doc, "")
	if err != nil || len(imp.Files) != len(files) {
		t.Fatalf("envelope: %v", err)
	}
	changes, err := s.Changes(imp)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := s.Validate(ctx, changes)
	if err != nil || rep.Blocked || len(rep.Changed()) != 0 {
		t.Fatalf("envelope: %v, blocked %v, %d files changed", err, rep.Blocked, len(rep.Changed()))
	}
	t.Logf("envelope of %d bytes read back (at most %d); largest file %d bytes", len(doc), MaxImport, largest)
}

// A page folds the files of server/client_texts/ of a preview when there are many, those in
// trouble apart.
func TestClientTextsFilesFolded(t *testing.T) {
	r := &Report{Files: []FileReport{{Spec: Spec{Path: PathClientTexts}}}}
	for _, name := range []string{"a", "b", "c", "d"} {
		if len(r.Folded()) != 0 || len(r.Unfolded()) != len(r.Files) {
			t.Fatalf("%d files: folded", len(r.Files))
		}
		r.Files = append(r.Files, FileReport{Spec: Spec{Path: ClientTextsDir + "/sgtext_" + name + ".json"}})
	}
	r.Files = append(r.Files, FileReport{Spec: Spec{Path: ClientTextsDir + "/sgtext_e.json"}, Blocking: true})
	if len(r.Folded()) != 4 || len(r.Unfolded()) != 2 {
		t.Fatalf("%d folded, %d shown", len(r.Folded()), len(r.Unfolded()))
	}
}
