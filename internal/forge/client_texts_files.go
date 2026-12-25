package forge

// Go extension (X13, docs/intended-deviations.md, "One file per dictionary", 2026-12-24): the
// client texts read as a set of files.
//
//   - server/client_texts.json: every dictionary and the server's texts (client_texts.go);
//   - server/client_texts/sgtext_<name>.json: everything about one dictionary,
//     {"format": 2, "language": "fr", "dictionary": "sgtext_<name>", "texts": {...}, "added": {...},
//     "english": {...}};
//   - server/client_texts/server.json: the server's texts, {"format": 2, "language": "fr",
//     "server": {...}}.
//
// The file of a dictionary replaces everything client_texts.json says about it, server.json its
// "server" section; nothing is merged inside a dictionary. A file refused is refused alone and
// counts as absent. The totals are counted over what is taken from all the files: over one of
// them, no client text is applied. The published dictionaries depend on the texts only, not on
// the files that carry them.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/storage"
)

const (
	// ClientTextsDir holds the files of the dictionaries, relative to the balance root.
	ClientTextsDir = "server/client_texts"
	// ClientTextsServerFile holds the server's texts.
	ClientTextsServerFile = ClientTextsDir + "/server.json"

	// kMaxClientDictBytes is what is read of a file of ClientTextsDir: the ordinary size of an
	// overlay file (internal/overlay: MaxImport).
	kMaxClientDictBytes = 16 << 20

	// kClientTextsLogged is how many refused files startup logs one by one.
	kClientTextsLogged = 10
)

// ClientTextsFileStatus is what became of a file of client texts.
type ClientTextsFileStatus struct {
	Applied    bool // taken, in whole or in part (Overridden)
	Sha256     string
	Error      string
	Language   string
	Dictionary string // sgtext_<name>, for the file of a dictionary
	Texts      int
	Touched    int // dictionaries that have at least one text in the file
	Added      int
	English    int
	Server     int
	// Dictionaries: those client_texts.json names.
	Dictionaries []string
	// Overridden: the dictionaries of client_texts.json that have their own file, taken; what
	// client_texts.json says of them is not used. ServerOverridden: the same for its "server"
	// section.
	Overridden       []string
	ServerOverridden bool
}

// ClientTextsFilesVerdict is the dry-run verdict of a set of files.
type ClientTextsFilesVerdict struct {
	ClientTextsVerdict
	Files map[string]ClientTextsFileStatus
}

// ClientTextsFile reports whether an overlay path is a file of ClientTextsDir that is read, and
// the dictionary it carries ("": the server's texts).
func ClientTextsFile(p string) (dictionary string, ok bool) {
	name, in := strings.CutPrefix(p, ClientTextsDir+"/")
	if !in {
		return "", false
	}
	if p == ClientTextsServerFile {
		return "", true
	}
	name, json := strings.CutSuffix(name, ".json")
	if !json || !sgtextName.MatchString(name) {
		return "", false
	}
	return name, true
}

// ClientTextsNameHelp says which names ClientTextsDir takes.
const ClientTextsNameHelp = "Only sgtext_<name>.json (the texts of a dictionary) and server.json (the server's texts) are read in " + ClientTextsDir + "/."

// ctTotals are the counts that have a cap.
type ctTotals struct{ texts, added, english, server int }

func (f *clientTextsFile) totals() ctTotals {
	t := ctTotals{texts: f.count, server: len(f.server)}
	for _, keys := range f.added {
		t.added += len(keys)
	}
	for _, keys := range f.english {
		t.english += len(keys)
	}
	return t
}

// over names the first total over its cap ("": none).
func (t ctTotals) over() string {
	for _, c := range []struct {
		section, unit string
		n, max        int
	}{
		{"texts", "texts", t.texts, kMaxClientTexts}, {"added", "keys", t.added, kMaxClientAdded},
		{"english", "keys", t.english, kMaxClientEnglish}, {"server", "texts", t.server, kMaxServerTexts},
	} {
		if c.n > c.max {
			return c.section + " holds " + strconv.Itoa(c.n) + " " + c.unit + "; at most " + strconv.Itoa(c.max) + " are taken."
		}
	}
	return ""
}

// readClientDictForm checks the form of a file of ClientTextsDir and each text on its own.
func readClientDictForm(p string, b []byte) (*clientTextsFile, error) {
	dict, ok := ClientTextsFile(p)
	if !ok {
		return nil, refuse(ClientTextsNameHelp)
	}
	if len(b) > kMaxClientDictBytes {
		return nil, refuse("The file is " + strconv.Itoa(len(b)) + " bytes; at most " + strconv.Itoa(kMaxClientDictBytes>>20) + " MiB is read.")
	}
	form, known, sections := `{"format": 2, "language": "fr", "dictionary": "`+dict+`", "texts": {"<key>": "<text>"}}`,
		[]string{"format", "language", "dictionary", "texts", "added", "english"},
		"format, language and dictionary, then texts, added and english (one of them at least)"
	if dict == "" {
		form, known, sections = `{"format": 2, "language": "fr", "server": {"<English>": "<text>"}}`,
			[]string{"format", "language", "server"}, "format, language and server"
	}
	top, err := ctTopLevel(b, form)
	if err != nil {
		return nil, err
	}
	for _, name := range sortedKeys(top) {
		if !slices.Contains(known, name) {
			return nil, refuse("Unknown top-level key \"" + name + "\"; this file has " + sections + ".")
		}
	}
	if string(bytes.TrimSpace(top["format"])) != "2" {
		return nil, refuse("format must be 2 (1 is the format of " + PathClientTexts + ").")
	}
	f := &clientTextsFile{path: p, own: dict, texts: map[string]map[string]string{}}
	if err := f.readLanguage(top["language"]); err != nil {
		return nil, err
	}
	if dict == "" {
		if err := parseServerTexts(top["server"], f); err != nil {
			return nil, err
		}
		return f, nil
	}
	var name string
	if err := json.Unmarshal(top["dictionary"], &name); err != nil || name != dict {
		return nil, refuse("dictionary must be \"" + dict + "\", the name of the file.")
	}
	for _, s := range []struct {
		section string
		read    func(string, json.RawMessage) error
	}{{"texts", f.readTexts}, {"added", f.readAdded}, {"english", f.readEnglish}} {
		if raw, ok := top[s.section]; ok {
			if err := s.read(dict, raw); err != nil {
				return nil, err
			}
		}
	}
	if !f.has(dict) {
		return nil, refuse("The file has none of texts, added and english: there is nothing to publish.")
	}
	return f, nil
}

// ctJudgement is the judgement of a set of files.
type ctJudgement struct {
	applied *clientTexts // nil: nothing is published
	err     string       // why the whole set is refused ("": each file has its own verdict)
	files   map[string]*ClientTextsFileStatus

	single *clientTextsFile            // client_texts.json, while it is taken
	dicts  map[string]*clientTextsFile // the files of the dictionaries, while they are taken
	server *clientTextsFile            // server.json, while it is taken

	// known is the record of the numbers already published (client_texts_versions.go); knownErr:
	// why it could not be read (the numbers are then those of dictVersion).
	known    map[string]dictVersionRecord
	knownErr error
}

// ctRefusalText is the text of an error of the reader.
func ctRefusalText(err error) string {
	var r *overlayRefusal
	if errors.As(err, &r) {
		return r.msg
	}
	return "The file could not be judged: " + err.Error()
}

// drop refuses a file: it counts as absent from there on.
func (j *ctJudgement) drop(f *clientTextsFile, err error) {
	j.files[f.path].Error = ctRefusalText(err)
	switch {
	case f == j.single:
		j.single = nil
	case f == j.server:
		j.server = nil
	default:
		delete(j.dicts, f.own)
	}
}

// taken returns the files that are still taken, by path.
func (j *ctJudgement) taken() []*clientTextsFile {
	var out []*clientTextsFile
	if j.single != nil {
		out = append(out, j.single)
	}
	for _, name := range sortedKeys(j.dicts) {
		out = append(out, j.dicts[name])
	}
	if j.server != nil {
		out = append(out, j.server)
	}
	return out
}

// fail refuses the whole set.
func (j *ctJudgement) fail(msg string) *ctJudgement {
	j.err = msg
	for _, st := range j.files {
		if st.Error == "" {
			st.Error = msg
		}
		st.Applied = false
	}
	return j
}

// reason says why nothing is applied.
func (j *ctJudgement) reason() string {
	if j.err != "" {
		return j.err
	}
	for _, p := range sortedKeys(j.files) {
		if e := j.files[p].Error; e != "" {
			return e
		}
	}
	return ""
}

// effective returns the set once each dictionary has taken its own file, as a single file.
func (j *ctJudgement) effective() *clientTextsFile {
	all := &clientTextsFile{texts: map[string]map[string]string{}, added: map[string]map[string]string{},
		english: map[string]map[string]string{}}
	take := func(f *clientTextsFile, name string) {
		if t := f.texts[name]; len(t) > 0 {
			all.texts[name] = t
			all.count += len(t)
		}
		if a := f.added[name]; len(a) > 0 {
			all.added[name] = a
		}
		if e := f.english[name]; len(e) > 0 {
			all.english[name] = e
		}
	}
	if f := j.single; f != nil {
		all.server = f.server
		for _, name := range f.dictionaries() {
			if j.dicts[name] == nil {
				take(f, name)
			}
		}
	}
	for name, f := range j.dicts {
		take(f, name)
	}
	if j.server != nil {
		all.server = j.server.server
	}
	return all
}

// dictionaries returns the dictionaries the file names, sorted.
func (f *clientTextsFile) dictionaries() []string {
	names := map[string]bool{}
	for _, dicts := range []map[string]map[string]string{f.texts, f.added, f.english} {
		for name := range dicts {
			names[name] = true
		}
	}
	return sortedKeys(names)
}

// over checks the totals of the set.
func (j *ctJudgement) over() string {
	msg := j.effective().totals().over()
	if msg != "" && (len(j.dicts) > 0 || j.server != nil) {
		return "Over all the files of client texts, " + msg + " No client text is applied."
	}
	return msg
}

// judgeClientTextsFiles validates a set of files (overlay path -> content) against F_RESOURCE_MST
// and the client's dictionaries, and builds what they publish. build false (dry-run verdict): the
// versions are computed, the zips are not built.
func judgeClientTextsFiles(files map[string][]byte, src ClientTextsSource, build bool) *ctJudgement {
	j := &ctJudgement{files: map[string]*ClientTextsFileStatus{}, dicts: map[string]*clientTextsFile{}}
	j.known, j.knownErr = readDictVersions(src.BalanceRoot)
	for _, p := range sortedKeys(files) {
		st := &ClientTextsFileStatus{}
		j.files[p] = st
		var f *clientTextsFile
		var err error
		if p == PathClientTexts {
			f, err = readClientTextsForm(files[p])
		} else {
			f, err = readClientDictForm(p, files[p])
		}
		if err == nil && !slices.Contains(src.Languages, f.language) {
			err = refuse("BF_LANGUAGES does not offer " + f.language + ": the column of a language is published only when " +
				"languageCheck.php offers it. Add " + f.language + " to BF_LANGUAGES, or remove this file.")
		}
		if err != nil {
			st.Error = ctRefusalText(err)
			continue
		}
		n := f.totals()
		st.Language, st.Dictionary, st.Touched = f.language, f.own, len(f.texts)
		st.Texts, st.Added, st.English, st.Server = n.texts, n.added, n.english, n.server
		switch {
		case p == PathClientTexts:
			j.single = f
		case p == ClientTextsServerFile:
			j.server = f
		default:
			j.dicts[f.own] = f
		}
	}
	if len(j.taken()) == 0 {
		return j
	}
	// Before reading the dictionaries: the totals of everything read.
	if msg := j.over(); msg != "" {
		return j.fail(msg)
	}
	g, err := readCtGame(src)
	if err != nil {
		return j.fail(ctRefusalText(err))
	}
	for _, f := range j.taken() {
		if err := f.listed(g); err != nil {
			j.drop(f, err)
		}
	}
	// A file refused after some of its texts were used: the build starts again without it. Each
	// round refuses at least one file, and finds every other one to refuse on the way.
	for len(j.taken()) > 0 {
		out, again, err := j.build(g, src, build)
		if err != nil {
			return j.fail(ctRefusalText(err))
		}
		if again {
			continue
		}
		if msg := j.over(); msg != "" { // a refused file gives its dictionary back to client_texts.json
			return j.fail(msg)
		}
		j.finish(out)
		return j
	}
	return j
}

// build checks each dictionary and builds it. A file found wrong is dropped; again: what was
// built used it.
func (j *ctJudgement) build(g *ctGame, src ClientTextsSource, build bool) (out *clientTexts, again bool, err error) {
	out = &clientTexts{language: j.taken()[0].language, byFile: map[string]int{}, byEnglish: map[string]string{}}
	out.versions = newDictVersions(j.known)
	ambiguous := map[string]bool{}
	newRows := make([][]json.RawMessage, len(g.parts))
	for i := range g.parts {
		newRows[i] = slices.Clone(g.parts[i])
	}
	changed := map[int]bool{}
	for i, r := range g.rows {
		text, entry, err := readClientDict(src, r)
		if err != nil {
			return nil, false, err
		}
		lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		// client_texts.json is judged whole, even on a dictionary that has its own file: its
		// verdict does not depend on the others.
		var from *clientTextsFile
		var english map[string]string
		if f := j.single; f != nil && f.has(r.name) {
			if en, err := f.checkDict(r, lines); err != nil {
				j.drop(f, err)
				again = true
			} else {
				from, english = f, en
			}
		}
		if f := j.dicts[r.name]; f != nil {
			if en, err := f.checkDict(r, lines); err != nil {
				j.drop(f, err)
				again = again || g.byName[r.name][0] != i // an earlier row of the same dictionary took it
			} else {
				from, english = f, en
			}
		}
		if again {
			continue // only the checks go on
		}
		if from != nil {
			batch := from.texts[r.name]
			for _, key := range sortedKeys(batch) {
				en := english[key]
				if en == "" {
					continue
				}
				if prev, seen := out.byEnglish[en]; !seen {
					// A copy: en is a slice of the whole dictionary, which it would keep in memory.
					out.byEnglish[strings.Clone(en)] = batch[key]
				} else if prev != batch[key] {
					ambiguous[en] = true
				}
			}
		}
		row, err := out.buildClientDict(g, r, from, text, lines, entry, build)
		if err != nil {
			return nil, false, err
		}
		newRows[r.part][r.row] = row
		changed[r.part] = true
	}
	if again {
		return nil, true, nil
	}
	for en := range ambiguous {
		delete(out.byEnglish, en)
	}
	out.publish(g, newRows, changed)
	return out, false, nil
}

// finish records what the files taken give together.
func (j *ctJudgement) finish(out *clientTexts) {
	all := j.effective()
	out.texts, out.touched, out.flat = all.count, len(all.texts), flattenClientTexts(all.texts)
	if len(all.server) > 0 {
		out.server, out.serverPatterns = buildServerTexts(all.server)
	}
	if len(j.dicts) > 0 || j.server != nil {
		out.origin = ClientTextsDir + "/"
	}
	for _, f := range j.taken() {
		st := j.files[f.path]
		st.Applied = true
		if f != j.single {
			continue
		}
		st.Dictionaries = f.dictionaries()
		for _, name := range st.Dictionaries {
			if j.dicts[name] != nil {
				st.Overridden = append(st.Overridden, name)
			}
		}
		st.ServerOverridden = len(f.server) > 0 && j.server != nil
		if out.origin == "" {
			out.origin = PathClientTexts
		} else {
			out.origin = PathClientTexts + " and " + out.origin
		}
	}
	j.applied = out
}

// verdictFiles returns the verdict of each file.
func (j *ctJudgement) verdictFiles() map[string]ClientTextsFileStatus {
	out := make(map[string]ClientTextsFileStatus, len(j.files))
	for p, st := range j.files {
		out[p] = *st
	}
	return out
}

// ValidateClientTextsFiles returns the verdict that a set of files (overlay path -> content:
// client_texts.json and the files of ClientTextsDir) would get at startup, without recording
// anything or building any zip. Error: why nothing at all would be published.
func ValidateClientTextsFiles(files map[string][]byte, src ClientTextsSource) ClientTextsFilesVerdict {
	j := judgeClientTextsFiles(files, src, false)
	v := ClientTextsFilesVerdict{Files: j.verdictFiles()}
	c := j.applied
	if c == nil {
		v.Error = j.reason()
		return v
	}
	v.ClientTextsVerdict = ClientTextsVerdict{Language: c.language, Texts: c.texts, Touched: c.touched, Published: len(c.dicts),
		Lines: c.lines, Resource: c.resource}
	return v
}

// ---- startup ----

// LoadClientTextsAtBoot reads <balance_root>/server/client_texts.json and the files of
// <balance_root>/server/client_texts/ once, at startup (after the tables are loaded: mst_root is
// known), and records the report. Without a root or without a file: nothing is read or logged.
func LoadClientTextsAtBoot(mstRoot string) {
	var status ClientTextsStatus
	var applied *clientTexts
	defer func() {
		clientTextsState.Lock()
		clientTextsState.status, clientTextsState.applied = status, applied
		clientTextsState.Unlock()
	}()
	root := BalanceRoot()
	if root == "" {
		return
	}
	files, bad := readClientTextsFiles(root)
	if len(files)+len(bad) == 0 {
		return
	}
	status.Present = true
	// The previous words when client_texts.json is alone.
	what := "client texts"
	if _, one := files[PathClientTexts]; len(files)+len(bad) == 1 && (one || bad[PathClientTexts] != "") {
		what = "client_texts.json"
	}
	const kept = " The client's dictionaries stay those of the game: no language column is published."
	start := time.Now()
	j := judgeClientTextsFiles(files, ClientTextsSource{MstRoot: mstRoot, AssetRoots: ClientAssetRoots(), BalanceRoot: root,
		Languages: ClientLanguages()}, true)
	for p, why := range bad {
		j.files[p] = &ClientTextsFileStatus{Error: why}
	}
	for p, b := range files {
		j.files[p].Sha256 = Sha256Hex(b)
	}
	status.Files = j.verdictFiles()
	status.Sha256 = status.Files[PathClientTexts].Sha256
	if j.applied == nil {
		status.Error = j.reason()
	}
	if j.err != "" || j.applied == nil && len(j.files) == 1 {
		logger().Warn("forge: " + what + " REJECTED: " + status.Error + kept)
	}
	if j.err == "" && len(j.files) > 1 {
		logRefusedClientTexts(j.files)
		if j.applied == nil {
			logger().Warn("forge: client texts REJECTED: no file is taken." + kept)
		}
	}
	v := j.applied
	if v == nil {
		return
	}
	applied = v
	status.Applied, status.Language, status.Texts, status.Touched = true, v.language, v.texts, v.touched
	status.Published, status.Lines, status.Resource = len(v.dicts), v.lines, v.resource
	status.BuildMs = time.Since(start).Milliseconds()
	status.Added, status.Server, status.English = v.added, len(v.server), v.english
	extra := ""
	if v.added > 0 || len(v.server) > 0 {
		// Batch 104: nothing is added to the previous log line without these sections.
		extra = "; " + ctPlural(v.added, "key", "keys") + " added, " + ctPlural(len(v.server), "server text", "server texts")
	}
	if v.english > 0 {
		// 2026-12-06: likewise, nothing without the "english" section.
		if extra == "" {
			extra = "; "
		} else {
			extra += ", "
		}
		extra += ctPlural(v.english, "English text", "English texts") + " replaced"
	}
	if own := len(j.taken()); j.single == nil || own > 1 {
		if j.single != nil {
			own--
		}
		extra += "; " + ctPlural(own, "file", "files") + " of " + ClientTextsDir + "/"
		if j.single != nil {
			st := status.Files[PathClientTexts]
			extra += ", client_texts.json replaced by them for " + strconv.Itoa(len(st.Overridden)) + " of its " +
				ctPlural(len(st.Dictionaries), "dictionary", "dictionaries")
		}
	}
	logger().Info("forge: " + what + " taken: " + ctPlural(v.texts, "text", "texts") + " in " +
		ctPlural(v.touched, "dictionary", "dictionaries") + ", " + ctPlural(len(v.dicts), "dictionary", "dictionaries") +
		" published with a column for " + v.language + " (" + ctPlural(v.lines, "line takes", "lines take") + " a text of the file), " +
		clientResourceSpec.ID + " v" + strconv.Itoa(int(v.resource.Version)) + " (built in " +
		strconv.FormatInt(status.BuildMs, 10) + " ms)" + extra)
	// The numbers published, for the next startup (client_texts_versions.go). A record that
	// could not be read is left as it is.
	if j.knownErr != nil {
		logger().Warn("forge: " + PathClientTextsVersions + " could not be read (" + j.knownErr.Error() +
			"): the dictionaries take the numbers drawn from their content, and one changed since may keep the number of its old text. " +
			"Delete this file if it is damaged.")
	} else if changed, err := v.versions.save(root); err != nil {
		logger().Warn("forge: " + PathClientTextsVersions + " could not be written (" + err.Error() +
			"): at a later change, a dictionary may take a number already published.")
	} else if changed && v.versions.moved > 0 {
		logger().Info("forge: " + ctPlural(v.versions.moved, "dictionary", "dictionaries") +
			" changed since the last startup: new numbers, recorded in " + PathClientTextsVersions)
	} else if changed {
		// The line an operator looks for before bringing a new batch: this server now knows the
		// numbers the players hold.
		logger().Info("forge: numbers of " + ctPlural(len(v.versions.next), "dictionary", "dictionaries") +
			" recorded in " + PathClientTextsVersions)
	}
}

// readClientTextsFiles reads the files of client texts of an overlay (overlay path -> content);
// bad: those that cannot be read, or that ClientTextsDir does not take, and why. Hidden files
// (temporary files of a write) are ignored, as everywhere in the overlay.
func readClientTextsFiles(root string) (files map[string][]byte, bad map[string]string) {
	files, bad = map[string][]byte{}, map[string]string{}
	read := func(p string) {
		b, err := storage.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			bad[p] = "The file could not be read: " + err.Error() + "."
			return
		}
		files[p] = b
	}
	if isRegularFile(filepath.Join(root, filepath.FromSlash(PathClientTexts))) {
		read(PathClientTexts)
	}
	entries, err := storage.ReadDir(filepath.Join(root, filepath.FromSlash(ClientTextsDir)))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			bad[ClientTextsDir] = "The folder could not be read: " + err.Error() + "."
		}
		return files, bad
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p := ClientTextsDir + "/" + e.Name()
		if _, ok := ClientTextsFile(p); !ok || !isRegularFile(filepath.Join(root, filepath.FromSlash(p))) {
			bad[p] = ClientTextsNameHelp
			continue
		}
		read(p)
	}
	return files, bad
}

// logRefusedClientTexts logs the refused files, the first ones by name.
func logRefusedClientTexts(files map[string]*ClientTextsFileStatus) {
	n := 0
	for _, p := range sortedKeys(files) {
		if files[p].Error == "" {
			continue
		}
		if n++; n <= kClientTextsLogged {
			logger().Warn("forge: " + strings.TrimPrefix(p, "server/") + " REJECTED: " + files[p].Error + " This file counts as absent.")
		}
	}
	if n > kClientTextsLogged {
		logger().Warn("forge: " + ctPlural(n-kClientTextsLogged, "more file", "more files") + " of client texts REJECTED (Overlay page of the admin).")
	}
}

// ClientTextsOrigin returns the files the published client texts come from, for a log line.
func ClientTextsOrigin() string {
	clientTextsState.Lock()
	defer clientTextsState.Unlock()
	if a := clientTextsState.applied; a != nil && a.origin != "" {
		return a.origin
	}
	return PathClientTexts
}
