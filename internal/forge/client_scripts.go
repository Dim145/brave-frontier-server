package forge

// Go extension X41 (docs/intended-deviations.md): the quest dialogues in a player's language.
//
// The game writes its dialogues in the event scripts themselves (content/event/*.txt and a few
// others): a line is "type=MSGDRAW,msg=<text>,#", its speaker "type=PARAM,id=39,param=<name>,#",
// in English for every language of the client. The scripts stay the only ones stored whole. The
// overlay holds the texts of a language, one file per map, quest or event:
//
//	server/client_scripts/<language>/<group>.json
//	{"format": 1, "language": "fr", "group": "map1",
//	 "scripts": {"map1-dungeon1.txt": {
//	    "names": {"Soldier": "Soldat"},
//	    "lines": [{"en": "<the English, to the byte>", "text": "<its translation>", "n": 2}]}}}
//
// "n" is the occurrence of that English in the script the text is for (1: the first); without it,
// all of them. The game port puts a script together when a client asks for it with
// "lang=<language>" in the address (internal/server, serveClientScript): every byte outside a
// replaced text is the original's. Without that parameter, without a file, or for a text the file
// does not hold, the answer is the original.
//
// The files are read again when they change, within two seconds, and only while someone asks: a
// download with "lang", the list of digests, the admin. ClientScriptsDigests is what the patched
// client reads at each launch to drop from the phone the scripts whose translation changed (the
// game keeps a script for ever under its name alone).

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"bfserver/internal/storage"
)

const (
	// ClientScriptsDir: the folder of the quest dialogues, one folder per language under it.
	ClientScriptsDir = "server/client_scripts"
	// MaxClientScriptsBytes: the size of one file.
	MaxClientScriptsBytes = 4 << 20
	// ClientScriptsNameHelp says which files of the folder are read.
	ClientScriptsNameHelp = "Only files named " + ClientScriptsDir + "/<language>/<group>.json are read: a language of two lowercase letters, a group of lowercase letters, digits, \"-\" and \"_\"."

	maxScriptsPerFile = 512
	maxLinesPerScript = 8192
	maxScriptTextLen  = 16 << 10
	// clientScriptsRecheck: the folder is looked at again at most this often.
	clientScriptsRecheck = 2 * time.Second
	// clientScriptsKept: the files kept read for the next downloads (the scenes of a quest follow
	// one another in the same file).
	clientScriptsKept = 4
)

var (
	clientScriptsPath = regexp.MustCompile(`^` + ClientScriptsDir + `/([a-z]{2})/([a-z0-9][a-z0-9_-]{0,63})\.json$`)
	scriptFileName    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}\.txt$`)
	// A text of a script: a line, or the name of who speaks. A command ends with ",#".
	scriptText = regexp.MustCompile(`(?s)type=(?:MSGDRAW,msg|PARAM,id=39,param)=(.*?),#`)
	// The tags of the engine; anything else between < and > is dialogue ("<Estia>", "<wait-20>").
	scriptTag = regexp.MustCompile(`</(?:color|size|speed)>|<(?:wait|speed|size)=\d+>|<color=[0-9A-Fa-f]{6}>|<br>|<rep_handlename>|<short_handle_name>|<leader_unit_name>|<anchor=(?:left|center|right)>`)
	// ScriptLanguage is the shape of a language in an address or a folder name.
	ScriptLanguage = regexp.MustCompile(`^[a-z]{2}$`)
)

// ClientScriptsFile returns the language and the group of an overlay path that carries quest
// dialogues; false for any other path, a file of the folder the server does not read included.
func ClientScriptsFile(p string) (language, group string, ok bool) {
	m := clientScriptsPath.FindStringSubmatch(p)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// ScriptLine is one text of a script: the English it replaces, to the byte, and its translation.
// N: the occurrence it is for (1 is the first), 0 for all of them.
type ScriptLine struct {
	En   string `json:"en"`
	Text string `json:"text"`
	N    int    `json:"n,omitempty"`
}

// ScriptTexts is what a file holds for one script: the names of who speaks and the lines.
type ScriptTexts struct {
	Names map[string]string `json:"names,omitempty"`
	Lines []ScriptLine      `json:"lines,omitempty"`
}

// ScriptTextError says why text cannot take the place of en in a script ("": it can).
//   - A command ends with ",#" and holds on one line: neither may come with a text.
//   - The engine's tags must all be there, whatever their order (a missing <wait> changes the
//     pace, a missing <rep_handlename> drops the player's name); <br> only lays the text out.
//   - U+202F, the narrow no-break space, is not in the game's font (U+00A0 is: seen on screen,
//     study of 2026-12-25).
func ScriptTextError(en, text string) string {
	switch {
	case strings.TrimSpace(text) == "":
		return "the text is empty"
	case len(text) > maxScriptTextLen:
		return "the text is over " + strconv.Itoa(maxScriptTextLen>>10) + " KiB"
	case !utf8.ValidString(text) || strings.ContainsRune(text, utf8.RuneError):
		return "the text is not valid UTF-8"
	case strings.Contains(text, ",#"):
		return "the text holds \",#\", the end of a script command"
	case strings.ContainsRune(text, '\u202f'):
		return "the text holds U+202F (narrow no-break space), which the game's font lacks: use U+00A0"
	}
	for _, r := range text {
		if r < 0x20 || r == 0x7f {
			return "the text holds a control character or a line break"
		}
	}
	a, b := scriptTags(en), scriptTags(text)
	if !slices.Equal(a, b) {
		return "the engine's tags are " + tagList(b) + " instead of " + tagList(a)
	}
	return ""
}

// scriptTags returns the engine's tags of a text, sorted, <br> aside.
func scriptTags(s string) []string {
	tags := scriptTag.FindAllString(s, -1)
	tags = slices.DeleteFunc(tags, func(t string) bool { return t == "<br>" })
	slices.Sort(tags)
	return tags
}

func tagList(tags []string) string {
	if len(tags) == 0 {
		return "none"
	}
	return strings.Join(tags, " ")
}

// scriptInfo is what the server keeps of a script of a file: enough for the list of digests.
type scriptInfo struct {
	digest       string
	lines, names int
}

// scriptsFile is a file of quest dialogues as read.
type scriptsFile struct {
	path     string
	sha      string
	language string
	group    string
	err      string
	scripts  map[string]scriptInfo // nil when the file is refused
	// doc: the texts themselves (dry run, and the files kept for the downloads).
	doc map[string]*ScriptTexts
}

// readScriptsFile reads a file of quest dialogues; a refusal is in err, in plain words.
func readScriptsFile(p string, data []byte) *scriptsFile {
	f := &scriptsFile{path: p, sha: Sha256Hex(data)}
	var ok bool
	if f.language, f.group, ok = ClientScriptsFile(p); !ok {
		f.err = ClientScriptsNameHelp
		return f
	}
	fail := func(msg string) *scriptsFile {
		f.err = msg
		return f
	}
	if len(data) > MaxClientScriptsBytes {
		return fail("The file is over " + strconv.Itoa(MaxClientScriptsBytes>>20) + " MiB: split its group.")
	}
	var raw struct {
		Format   *json.Number            `json:"format"`
		Language *string                 `json:"language"`
		Group    *string                 `json:"group"`
		Scripts  map[string]*ScriptTexts `json:"scripts"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(&raw); err != nil {
		return fail("The file does not read: " + err.Error() + ".")
	}
	if _, err := dec.Token(); err != io.EOF {
		return fail("The file must be a single JSON object.")
	}
	switch {
	case raw.Format == nil || raw.Format.String() != "1":
		return fail("format must be 1.")
	case raw.Language == nil || *raw.Language != f.language:
		return fail("language must be \"" + f.language + "\", the name of the file's folder.")
	case raw.Group == nil || *raw.Group != f.group:
		return fail("group must be \"" + f.group + "\", the name of the file.")
	case f.language == "en":
		return fail("The scripts are in English already: \"en\" is not a language to add.")
	case !slices.Contains(ClientLanguages(), f.language):
		return fail("BF_LANGUAGES does not offer " + f.language + ": a player cannot choose it. Add " + f.language +
			" to BF_LANGUAGES, or remove this file.")
	case len(raw.Scripts) == 0:
		return fail("scripts is empty: the file must hold the texts of a script at least.")
	case len(raw.Scripts) > maxScriptsPerFile:
		return fail("scripts holds more than " + strconv.Itoa(maxScriptsPerFile) + " scripts: split its group.")
	}
	names := make([]string, 0, len(raw.Scripts))
	for name := range raw.Scripts {
		names = append(names, name)
	}
	sort.Strings(names)
	scripts := make(map[string]scriptInfo, len(names))
	for _, name := range names {
		t := raw.Scripts[name]
		in := "Script " + name + ": "
		switch {
		case !scriptFileName.MatchString(name):
			return fail("\"" + name + "\" is not the name of a script (<name>.txt, without a folder).")
		case t == nil || len(t.Names)+len(t.Lines) == 0:
			return fail(in + "neither names nor lines.")
		case len(t.Lines) > maxLinesPerScript:
			return fail(in + "more than " + strconv.Itoa(maxLinesPerScript) + " lines.")
		}
		type key struct {
			en string
			n  int
		}
		seen := make(map[key]bool, len(t.Lines))
		for i, l := range t.Lines {
			at := in + "line " + strconv.Itoa(i+1) + ": "
			switch {
			case l.En == "":
				return fail(at + "en is empty.")
			case strings.Contains(l.En, ",#"):
				return fail(at + "en holds \",#\": it cannot be a text of a script.")
			case l.N < 0 || l.N > maxLinesPerScript:
				return fail(at + "n must be 0 (every occurrence) or the occurrence, from 1.")
			case seen[key{l.En, l.N}]:
				return fail(at + "the same en and n come twice.")
			}
			if why := ScriptTextError(l.En, l.Text); why != "" {
				return fail(at + why + ".")
			}
			seen[key{l.En, l.N}] = true
		}
		who := make([]string, 0, len(t.Names))
		for en := range t.Names {
			who = append(who, en)
		}
		sort.Strings(who)
		for _, en := range who {
			at := in + "name \"" + en + "\": "
			if en == "" || strings.Contains(en, ",#") {
				return fail(in + "a name is empty or holds \",#\".")
			}
			if why := ScriptTextError(en, t.Names[en]); why != "" {
				return fail(at + why + ".")
			}
		}
		scripts[name] = scriptInfo{digest: scriptDigest(t, who), lines: len(t.Lines), names: len(t.Names)}
	}
	f.scripts, f.doc = scripts, raw.Scripts
	return f
}

// scriptDigest is the digest of what a file says of a script: two files that give the same
// names and lines give the same script, whatever the rest of them. Sixteen hexadecimal digits:
// the list of a language goes to the phone at each launch.
func scriptDigest(t *ScriptTexts, sortedNames []string) string {
	h := sha256.New()
	for _, en := range sortedNames {
		h.Write([]byte("n\x00" + en + "\x00" + t.Names[en] + "\x00"))
	}
	for _, l := range t.Lines {
		h.Write([]byte("l\x00" + l.En + "\x00" + l.Text + "\x00" + strconv.Itoa(l.N) + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// ClientScriptAside is a script a file holds and the server does not take from it.
type ClientScriptAside struct {
	Script string
	Reason string
}

// ClientScriptsFileStatus is what the server does with a file of quest dialogues.
type ClientScriptsFileStatus struct {
	// Error: why the file is refused ("": taken). Its scripts are then served in English.
	Error    string
	Sha256   string
	Language string
	Group    string
	// Scripts, Lines, Names: what is taken from it.
	Scripts, Lines, Names int
	// SetAside: its scripts that another file gives first, or that the game does not have.
	SetAside []ClientScriptAside
}

// ClientScriptsTotals counts what a language has in service.
type ClientScriptsTotals struct {
	Files, Scripts, Lines int
}

// ClientScriptsStatus is the state of all the files of quest dialogues.
type ClientScriptsStatus struct {
	Files     map[string]ClientScriptsFileStatus
	Languages map[string]ClientScriptsTotals
}

// scriptsLang is a language in service.
type scriptsLang struct {
	owner  map[string]string // script -> path of the file that gives it
	digest map[string]string // script -> digest
	totals ClientScriptsTotals
}

// resolveClientScripts decides which file gives each script. A script two files of a language
// hold comes from the first in the order of their names; the other file keeps its other scripts.
// A script that the game does not have (known) is named and not counted, but the file keeps it:
// the server still looks for the original when the script is asked for.
func resolveClientScripts(files []*scriptsFile, known func(name string) bool) (ClientScriptsStatus, map[string]*scriptsLang) {
	slices.SortFunc(files, func(a, b *scriptsFile) int { return strings.Compare(a.path, b.path) })
	st := ClientScriptsStatus{Files: make(map[string]ClientScriptsFileStatus, len(files)), Languages: map[string]ClientScriptsTotals{}}
	langs := map[string]*scriptsLang{}
	for _, f := range files {
		fst := ClientScriptsFileStatus{Error: f.err, Sha256: f.sha, Language: f.language, Group: f.group}
		if f.err != "" {
			st.Files[f.path] = fst
			continue
		}
		lang := langs[f.language]
		if lang == nil {
			lang = &scriptsLang{owner: map[string]string{}, digest: map[string]string{}}
			langs[f.language] = lang
		}
		names := make([]string, 0, len(f.scripts))
		for name := range f.scripts {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			info := f.scripts[name]
			if first, taken := lang.owner[name]; taken {
				fst.SetAside = append(fst.SetAside, ClientScriptAside{name, "already given by " + first + ", which comes first"})
				continue
			}
			lang.owner[name], lang.digest[name] = f.path, info.digest
			if known != nil && !known(name) {
				fst.SetAside = append(fst.SetAside, ClientScriptAside{name, "the game's files have no script of this name"})
				continue
			}
			fst.Scripts++
			fst.Lines += info.lines
			fst.Names += info.names
		}
		lang.totals.Files++
		lang.totals.Scripts += fst.Scripts
		lang.totals.Lines += fst.Lines
		st.Files[f.path] = fst
	}
	for code, lang := range langs {
		st.Languages[code] = lang.totals
	}
	return st, langs
}

// clientScriptKnown says whether the game's files hold a script of this name (the index of
// internal/content, set by cmd/bfserver); nil: not checked.
var clientScriptKnown struct {
	sync.Mutex
	f func(name string) bool
}

// SetClientScriptNames sets what says whether the game has a script of a name: a file then names
// the scripts it holds for nothing, and does not count them.
func SetClientScriptNames(f func(name string) bool) {
	clientScriptKnown.Lock()
	defer clientScriptKnown.Unlock()
	clientScriptKnown.f = f
}

// ValidateClientScriptsFiles is the dry run of all the files of quest dialogues of a proposed
// state (overlay path -> content): what the server would do with each, with the files that hold
// the same script and the scripts the game does not have.
func ValidateClientScriptsFiles(files map[string][]byte) ClientScriptsStatus {
	read := make([]*scriptsFile, 0, len(files))
	for p, data := range files {
		read = append(read, readScriptsFile(p, data))
	}
	clientScriptKnown.Lock()
	known := clientScriptKnown.f
	clientScriptKnown.Unlock()
	st, _ := resolveClientScripts(read, known)
	return st
}

// scriptsStamp is what a walk says of a file without reading it.
type scriptsStamp struct {
	size  int64
	mtime time.Time
	etag  string
}

func (a scriptsStamp) same(b scriptsStamp) bool {
	return a.size == b.size && a.mtime.Equal(b.mtime) && a.etag == b.etag
}

type scriptsEntry struct {
	stamp scriptsStamp
	file  *scriptsFile
}

var clientScriptsState struct {
	sync.Mutex
	root    string
	checked time.Time
	files   map[string]*scriptsEntry // by overlay path; doc dropped
	status  ClientScriptsStatus
	langs   map[string]*scriptsLang
	lists   map[string][]byte // list of digests by language, built on demand
	kept    []*scriptsFile    // the last files read for a download, the latest last
}

// refreshClientScripts looks at the folder again when the last look is old, and reads the files
// that changed. Called with the lock held.
func refreshClientScripts() {
	l := &clientScriptsState
	root := BalanceRoot()
	if root != l.root {
		l.root, l.checked, l.files, l.langs, l.lists, l.kept = root, time.Time{}, nil, nil, nil, nil
		l.status = ClientScriptsStatus{}
	}
	if root == "" || !l.checked.IsZero() && time.Since(l.checked) < clientScriptsRecheck {
		return
	}
	l.checked = time.Now()
	dir := filepath.Join(root, filepath.FromSlash(ClientScriptsDir))
	found := map[string]scriptsStamp{}
	languages, err := storage.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		logger().Warn("forge: " + ClientScriptsDir + " could not be listed: " + err.Error() + ". The quest dialogues in service do not change.")
		return
	}
	for _, d := range languages {
		if !d.IsDir() || !ScriptLanguage.MatchString(d.Name()) {
			continue
		}
		entries, err := storage.ReadDir(filepath.Join(dir, d.Name()))
		if err != nil {
			logger().Warn("forge: " + ClientScriptsDir + "/" + d.Name() + " could not be listed: " + err.Error() + ". The quest dialogues in service do not change.")
			return
		}
		for _, e := range entries {
			p := ClientScriptsDir + "/" + d.Name() + "/" + e.Name()
			if _, _, ok := ClientScriptsFile(p); !ok || e.IsDir() {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				continue // removed since the listing
			}
			found[p] = scriptsStamp{fi.Size(), fi.ModTime(), storage.ETag(fi)}
		}
	}
	changed := 0
	for p := range l.files {
		if _, ok := found[p]; !ok {
			delete(l.files, p)
			changed++
		}
	}
	for p, st := range found {
		if old, ok := l.files[p]; ok && old.stamp.same(st) {
			continue
		}
		data, err := storage.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		var f *scriptsFile
		if err != nil {
			f = &scriptsFile{path: p, err: "The file could not be read: " + err.Error()}
			f.language, f.group, _ = ClientScriptsFile(p)
		} else {
			f = readScriptsFile(p, data)
			f.doc = nil // the texts are read again for a download, and only the last files kept
		}
		if l.files == nil {
			l.files = map[string]*scriptsEntry{}
		}
		if old, ok := l.files[p]; !ok || old.file.err != f.err {
			if f.err != "" {
				logger().Warn("forge: " + p + " REJECTED: " + f.err + " Its scripts are served in English.")
			}
		}
		l.files[p] = &scriptsEntry{stamp: st, file: f}
		changed++
	}
	clientScriptKnown.Lock()
	known := clientScriptKnown.f
	clientScriptKnown.Unlock()
	if changed == 0 && (known == nil || len(l.files) == 0) {
		return
	}
	// Without a changed file, only what the game has may have moved (a script added to its files):
	// the count of each file follows, the texts and their digests do not change.
	files := make([]*scriptsFile, 0, len(l.files))
	for _, e := range l.files {
		files = append(files, e.file)
	}
	status, langs := resolveClientScripts(files, known)
	l.status = status
	if changed == 0 {
		return
	}
	l.langs, l.lists, l.kept = langs, nil, nil
	codes := make([]string, 0, len(l.langs))
	for code := range l.langs {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	said := make([]string, 0, len(codes))
	for _, code := range codes {
		t := l.langs[code].totals
		said = append(said, strconv.Itoa(t.Scripts)+" \""+code+"\" script(s) ("+strconv.Itoa(t.Lines)+" line(s)) in "+strconv.Itoa(t.Files)+" file(s)")
	}
	if len(said) == 0 {
		said = []string{"none in service"}
	}
	logger().Info("forge: quest dialogues taken (" + strconv.Itoa(changed) + " file(s) changed): " + strings.Join(said, ", "))
}

// GetClientScriptsStatus returns what the server does with each file of quest dialogues, as of now.
func GetClientScriptsStatus() ClientScriptsStatus {
	l := &clientScriptsState
	l.Lock()
	defer l.Unlock()
	refreshClientScripts()
	out := ClientScriptsStatus{Files: make(map[string]ClientScriptsFileStatus, len(l.status.Files)),
		Languages: make(map[string]ClientScriptsTotals, len(l.status.Languages))}
	for p, f := range l.status.Files {
		out.Files[p] = f
	}
	for code, t := range l.status.Languages {
		out.Languages[code] = t
	}
	return out
}

// ClientScriptTexts returns the texts in service for the script name in a language, and the
// overlay file they come from; false when the language has none for it.
func ClientScriptTexts(language, name string) (texts *ScriptTexts, from string, ok bool) {
	l := &clientScriptsState
	l.Lock()
	refreshClientScripts()
	lang := l.langs[language]
	if lang == nil {
		l.Unlock()
		return nil, "", false
	}
	from, ok = lang.owner[name]
	if !ok {
		l.Unlock()
		return nil, "", false
	}
	sha, root := l.files[from].file.sha, l.root
	for _, f := range l.kept {
		if f.path == from && f.sha == sha {
			l.Unlock()
			return f.doc[name], from, f.doc[name] != nil
		}
	}
	l.Unlock()

	// Outside the lock: a read from a bucket takes its time.
	data, err := storage.ReadFile(filepath.Join(root, filepath.FromSlash(from)))
	var f *scriptsFile
	if err == nil {
		f = readScriptsFile(from, data)
	}
	l.Lock()
	defer l.Unlock()
	if err != nil || f.err != "" || f.sha != sha || f.doc[name] == nil {
		// The file changed since the last look: the original now, the new texts at the next one.
		l.checked = time.Time{}
		return nil, "", false
	}
	l.kept = append(slices.DeleteFunc(l.kept, func(k *scriptsFile) bool { return k.path == from }), f)
	if n := len(l.kept) - clientScriptsKept; n > 0 {
		l.kept = slices.Clone(l.kept[n:])
	}
	return f.doc[name], from, true
}

// ApplyScriptTexts returns script with the texts of t: done lines replaced, left lines kept in
// English (the file has no text for them), unused texts of the file that the script does not
// hold (its English changed). Every byte outside a replaced text is the original's.
func ApplyScriptTexts(script []byte, t *ScriptTexts) (out []byte, done, left, unused int) {
	type key struct {
		en string
		n  int
	}
	texts := make(map[key]string, len(t.Lines))
	used := make(map[key]bool, len(t.Lines))
	for _, l := range t.Lines {
		texts[key{l.En, l.N}] = l.Text
	}
	seen := map[string]int{}
	out = make([]byte, 0, len(script)+len(script)/8)
	last := 0
	for _, m := range scriptText.FindAllSubmatchIndex(script, -1) {
		en := string(script[m[2]:m[3]])
		var text string
		if bytes.HasPrefix(script[m[0]:m[1]], []byte("type=PARAM")) {
			var ok bool
			if text, ok = t.Names[en]; !ok {
				continue
			}
		} else {
			if en == "" {
				continue // an empty line of the script: nothing to say
			}
			seen[en]++
			k := key{en, seen[en]}
			if _, ok := texts[k]; !ok {
				k.n = 0
			}
			var ok bool
			if text, ok = texts[k]; !ok {
				left++
				continue
			}
			used[k] = true
			done++
		}
		out = append(append(out, script[last:m[2]]...), text...)
		last = m[3]
	}
	return append(out, script[last:]...), done, left, len(texts) - len(used)
}

// ClientScriptsDigests returns the list of the scripts in service for a language, for the
// patched client:
//
//	{"format":1,"language":"fr","scripts":{"map1-dungeon1.txt":"<digest>"}}
//
// A script whose digest differs from the one the phone kept, or that left the list, is to be
// dropped from the phone: its next download gives the new texts, or the English. A language
// without a file gives an empty list.
func ClientScriptsDigests(language string) []byte {
	l := &clientScriptsState
	l.Lock()
	defer l.Unlock()
	refreshClientScripts()
	if b, ok := l.lists[language]; ok {
		return b
	}
	list := struct {
		Format   int               `json:"format"`
		Language string            `json:"language"`
		Scripts  map[string]string `json:"scripts"`
	}{1, language, map[string]string{}}
	if lang := l.langs[language]; lang != nil {
		list.Scripts = lang.digest
	}
	b, _ := json.Marshal(list) // keys sorted
	if l.lists == nil {
		l.lists = map[string][]byte{}
	}
	if l.langs[language] != nil {
		l.lists[language] = b // only a language in service: an address cannot fill the memory
	}
	return b
}

// ResetClientScriptsForTest forgets what was read: the next call looks at the folder again.
func ResetClientScriptsForTest() {
	l := &clientScriptsState
	l.Lock()
	defer l.Unlock()
	l.root, l.checked, l.files, l.langs, l.lists, l.kept = "", time.Time{}, nil, nil, nil, nil
	l.status = ClientScriptsStatus{}
}
