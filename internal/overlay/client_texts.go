package overlay

// The client texts as seen by the admin (extension X13: docs/intended-deviations.md, batch B3):
// the official texts of a language (French), key by key, that the server places as the seventh
// column of the client's dictionaries. Two layouts: server/client_texts.json, every dictionary;
// and, since 2026-12-24, one file per dictionary in server/client_texts/, which replaces what the
// single file says about it. The server reads them at startup (forge.LoadClientTextsAtBoot); the
// dry-run verdict is that of its reader (forge.ValidateClientTextsFiles) on all the files of the
// proposed state together, on F_RESOURCE_MST and the content's dictionaries, with BF_LANGUAGES: it
// does not depend on what is in service.

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/storage"
)

// PathClientTexts: the single file of the client's texts; KindClientTexts: its kind.
// ClientTextsDir: the folder of the files by dictionary; KindClientTextsDict: their kind.
const (
	PathClientTexts     = forge.PathClientTexts
	KindClientTexts     = "client_texts"
	ClientTextsDir      = forge.ClientTextsDir
	KindClientTextsDict = "client_texts_dict"
)

// IsClientTexts reports whether p carries client texts, in either layout.
func IsClientTexts(p string) bool { return p == PathClientTexts || IsClientTextsDict(p) }

// IsClientTextsDict reports whether p is a file of server/client_texts/ that the server reads
// (one dictionary, or the server's texts): the pages fold this family, a hundred files.
func IsClientTextsDict(p string) bool {
	_, ok := forge.ClientTextsFile(p)
	return ok
}

// FoldClientTexts is the number of files of server/client_texts/ beyond which a page folds them.
const FoldClientTexts = 3

// Folded returns the files of server/client_texts/ of the preview that a page folds: written or
// read without a problem, when there are many.
func (r *Report) Folded() []FileReport {
	var out []FileReport
	for _, f := range r.Files {
		if r.folds(f) {
			out = append(out, f)
		}
	}
	if len(out) <= FoldClientTexts {
		return nil
	}
	return out
}

// Unfolded returns the other files.
func (r *Report) Unfolded() []FileReport {
	texts, scripts := r.Folded() != nil, r.FoldedScripts() != nil
	if !texts && !scripts {
		return r.Files
	}
	var out []FileReport
	for _, f := range r.Files {
		if texts && r.folds(f) || scripts && r.foldsScript(f) {
			continue
		}
		out = append(out, f)
	}
	return out
}

func (r *Report) folds(f FileReport) bool {
	return IsClientTextsDict(f.Spec.Path) && !f.Blocking && !f.Conflict && !f.After.Refused()
}

// clientTextsSpec is Lookup for a path under server/client_texts/.
func clientTextsSpec(s Spec) Spec {
	dict, ok := forge.ClientTextsFile(s.Path)
	switch {
	case !ok:
		s.Label = Raw(strings.TrimPrefix(s.Path, ClientTextsDir+"/"))
		s.Unread = strings.TrimSuffix(forge.ClientTextsNameHelp, ".")
		return s
	case dict == "":
		return s.with(KindClientTextsDict, DomainBalance, tr.N("Client texts: the server's own messages"))
	}
	return s.with(KindClientTextsDict, DomainBalance, tr.M("Client texts of %s", dict))
}

// clientTextsMemo holds the latest dry-run verdicts. Validating decodes the client's 103
// dictionaries (a few seconds): the same files, validated against the same roots and the same
// languages, keep their verdict for thirty seconds, the time of a sequence of pages. Several
// verdicts: a preview validates the current state then the proposed one.
var clientTextsMemo struct {
	sync.Mutex
	entries map[string]clientTextsJudged
}

type clientTextsJudged struct {
	at time.Time
	v  forge.ClientTextsFilesVerdict
	// kept: it comes from the memo. err: a file of the set could not be read.
	kept bool
	err  error
}

const (
	clientTextsMemoFor = 30 * time.Second
	clientTextsMemoMax = 4
)

// clientTextsJudgements counts the validations done outside the memo (tests).
var clientTextsJudgements atomic.Int64

// clientTextsPaths returns the files of client texts of the proposed state, sorted.
func (e *env) clientTextsPaths() ([]string, error) {
	paths := []string{PathClientTexts}
	entries, err := storage.ReadDir(filepath.Join(e.s.cfg.Root, filepath.FromSlash(ClientTextsDir)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, d := range entries {
		if p := ClientTextsDir + "/" + d.Name(); IsClientTextsDict(p) {
			paths = append(paths, p)
		}
	}
	for p := range e.changes {
		if IsClientTextsDict(p) {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

// judgeClientTexts returns the startup's verdict on all the files of client texts of the proposed
// state, computed once for the env, and once for all the envs of a List computation.
func (e *env) judgeClientTexts() clientTextsJudged {
	once := e.memo
	if e.sharedMemo != nil && len(e.changes) == 0 {
		once = e.sharedMemo
	}
	const name = "clientTexts"
	if j, ok := once[name]; ok {
		return j.(clientTextsJudged)
	}
	j := e.judgeClientTextsNow()
	once[name] = j
	return j
}

func (e *env) judgeClientTextsNow() clientTextsJudged {
	paths, err := e.clientTextsPaths()
	if err != nil {
		return clientTextsJudged{at: time.Now(), err: err}
	}
	src := forge.ClientTextsSource{MstRoot: e.s.cfg.MstRoot, AssetRoots: forge.ClientAssetRoots(), BalanceRoot: e.s.cfg.Root,
		Languages: forge.ClientLanguages()}
	key := src.MstRoot + "\x00" + src.BalanceRoot + "\x00" + strings.Join(src.AssetRoots, "\x00") + "\x00" + strings.Join(src.Languages, ",")
	files := map[string][]byte{}
	for _, p := range paths {
		data, present, err := e.read(p)
		if err != nil {
			return clientTextsJudged{at: time.Now(), err: err}
		}
		if present {
			files[p] = data
			key += "\x00" + p + "\x00" + forge.Sha256Hex(data)
		}
	}
	clientTextsMemo.Lock()
	j, ok := clientTextsMemo.entries[key]
	clientTextsMemo.Unlock()
	if ok && time.Since(j.at) < clientTextsMemoFor {
		j.kept = true
		return j
	}
	clientTextsJudgements.Add(1)
	j = clientTextsJudged{v: forge.ValidateClientTextsFiles(files, src), at: time.Now()}
	clientTextsMemo.Lock()
	defer clientTextsMemo.Unlock()
	if clientTextsMemo.entries == nil {
		clientTextsMemo.entries = map[string]clientTextsJudged{}
	}
	clientTextsMemo.entries[key] = j
	for len(clientTextsMemo.entries) > clientTextsMemoMax {
		oldest := ""
		for k, m := range clientTextsMemo.entries {
			if oldest == "" || m.at.Before(clientTextsMemo.entries[oldest].at) {
				oldest = k
			}
		}
		delete(clientTextsMemo.entries, oldest)
	}
	return j
}

// clientTextsVerdict returns the startup's verdict on p, a file of client texts.
func (e *env) clientTextsVerdict(p string) Verdict {
	// Like clientUnitsVerdict: the whole overlay, and the end of the memo (listcache.go).
	e.all = true
	j := e.judgeClientTexts()
	if j.kept {
		e.boundedBy(j.at.Add(clientTextsMemoFor))
	}
	if j.err != nil {
		return refused("The files of client texts could not be read: " + j.err.Error())
	}
	f := j.v.Files[p]
	if f.Error != "" {
		return refused(f.Error)
	}
	if p != PathClientTexts || len(f.Overridden) > 0 || f.ServerOverridden || !f.Applied {
		return accepted(clientTextsSummary(p, f))
	}
	return accepted(tr.M("%s (%s) in %s; %s published with the column \"%s\" (%s), %s v%d",
		pluralMsg(j.v.Texts, tr.M("%d text", j.v.Texts), tr.M("%d texts", j.v.Texts)),
		pluralMsg(j.v.Lines, tr.M("%d line", j.v.Lines), tr.M("%d lines", j.v.Lines)),
		dictCount(j.v.Touched), dictCount(j.v.Published), j.v.Language, columnLabel(j.v.Language),
		j.v.Resource.ID, j.v.Resource.Version))
}

func dictCount(n int) i18n.Msg {
	return pluralMsg(n, tr.M("%d dictionary", n), tr.M("%d dictionaries", n))
}

// clientTextsSummary says what a file taken brings, and for the single file which of its
// dictionaries have their own file.
func clientTextsSummary(p string, f forge.ClientTextsFileStatus) i18n.Msg {
	var out i18n.Msg
	server := i18n.Msg{}
	if n := f.Server; n > 0 {
		server = pluralMsg(n, tr.M("%d server text", n), tr.M("%d server texts", n))
	}
	if f.Dictionary == "" && p != PathClientTexts {
		return tr.M("%s in \"%s\"", server, f.Language)
	}
	texts := pluralMsg(f.Texts, tr.M("%d \"%s\" text", f.Texts, f.Language), tr.M("%d \"%s\" texts", f.Texts, f.Language))
	if p == PathClientTexts {
		out = tr.M("%s in %s", texts, dictCount(f.Touched))
	} else {
		out = tr.M("%s in %s", texts, f.Dictionary)
	}
	if n := f.Added; n > 0 {
		out = list(out, pluralMsg(n, tr.M("%d key added", n), tr.M("%d keys added", n)))
	}
	if n := f.English; n > 0 {
		out = list(out, pluralMsg(n, tr.M("%d English text replaced", n), tr.M("%d English texts replaced", n)))
	}
	if p != PathClientTexts {
		return out
	}
	out = list(out, server)
	left := slices.DeleteFunc(slices.Clone(f.Dictionaries), func(d string) bool { return slices.Contains(f.Overridden, d) })
	switch n := len(f.Overridden); {
	case n == 0:
	case len(left) == 0 && (f.Server == 0 || f.ServerOverridden):
		return tr.M("%s; everything in it is replaced by the files of %s/: it can be deleted", out, ClientTextsDir)
	case len(left) == 0:
		out = tr.M("%s; all its dictionaries are replaced by their own file", out)
	case n > len(left):
		out = tr.M("%s; %d of its dictionaries are replaced by their own file, all but %s", out, n, someNames(left))
	default:
		out = tr.M("%s; replaced by their own file: %s", out, someNames(f.Overridden))
	}
	if f.ServerOverridden {
		out = tr.M("%s; its server texts are replaced by server.json", out)
	}
	return out
}

// someNames lists names, the first twenty.
func someNames(names []string) i18n.Msg {
	const shown = 20
	if n := len(names) - shown; n > 0 {
		return tr.M("%s and %d other(s)", strings.Join(names[:shown], ", "), n)
	}
	return Raw(strings.Join(names, ", "))
}

// clientTextsBootState sets the state of a file of client texts from the startup's report; false:
// startup did not see it.
func clientTextsBootState(f *FileState) bool {
	st := forge.GetClientTextsStatus()
	file, seen := st.Files[f.Spec.Path]
	switch {
	case !seen:
		return false
	case file.Error != "" && !st.Applied:
		f.State, f.Detail = StateRefused, tr.M("Rejected at startup: %s The client's dictionaries stay those of the game; the language is not offered.", file.Error)
	case file.Error != "":
		f.State, f.Detail = StateRefused, tr.M("Rejected at startup: %s This file counts as absent, the others are applied.", file.Error)
	case len(st.Files) == 1 && f.Spec.Path == PathClientTexts:
		f.State = StateApplied
		f.Detail = tr.M("Applied at startup: %d \"%s\" text(s) in %d dictionary(ies); %d dictionary(ies) published with this column, %s v%d. languageCheck.php offers \"%s\".",
			st.Texts, st.Language, st.Touched, st.Published, st.Resource.ID, st.Resource.Version, st.Language)
	default:
		f.State, f.Detail = StateApplied, tr.M("Applied at startup: %s.", clientTextsSummary(f.Spec.Path, file))
	}
	return true
}

// ClientTextsPublished says what the startup published with all the files of client texts
// together: the texts, the dictionaries and the number of F_RESOURCE_MST, the one a phone compares
// with its own. The single file alone says it in its own state; with one file per dictionary no
// file can, so the pages and the tools say it once for the family (2026-12-26: after an import in
// production, this number was in the startup log only). Zero: no file of client texts is applied.
func ClientTextsPublished() i18n.Msg {
	st := forge.GetClientTextsStatus()
	if !st.Applied {
		return i18n.Msg{}
	}
	return tr.M("%s in %s; %s published with this column, %s v%d",
		pluralMsg(st.Texts, tr.M("%d \"%s\" text", st.Texts, st.Language), tr.M("%d \"%s\" texts", st.Texts, st.Language)),
		dictCount(st.Touched), dictCount(st.Published), st.Resource.ID, st.Resource.Version)
}

// columnLabel returns the column of a language, in plain words.
func columnLabel(language string) i18n.Msg {
	if language == "fr" {
		return tr.N("seventh value, patched client --language")
	}
	return tr.N("column of the language")
}
