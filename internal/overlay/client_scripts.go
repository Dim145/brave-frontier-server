package overlay

// The quest dialogues by language as seen by the admin (extension X41:
// docs/intended-deviations.md): the texts of the event scripts in a language, one file per map,
// quest or event in server/client_scripts/<language>/. The server reads them again when they
// change (forge.GetClientScriptsStatus) and puts a script together when a client asks for it in
// that language. The dry-run verdict is that of its reader (forge.ValidateClientScriptsFiles) on
// all the files of the proposed state together: a script two files hold comes from the first.

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/storage"
)

// ClientScriptsDir: the folder of the quest dialogues; KindClientScripts: the kind of its files.
const (
	ClientScriptsDir  = forge.ClientScriptsDir
	KindClientScripts = "client_scripts"
)

// IsClientScripts reports whether p is a file of quest dialogues that the server reads: the pages
// fold this family, a few hundred files.
func IsClientScripts(p string) bool {
	_, _, ok := forge.ClientScriptsFile(p)
	return ok
}

// clientScriptsSpec is Lookup for a path under server/client_scripts/.
func clientScriptsSpec(s Spec) Spec {
	language, group, ok := forge.ClientScriptsFile(s.Path)
	if !ok {
		s.Label = Raw(strings.TrimPrefix(s.Path, ClientScriptsDir+"/"))
		s.Unread = strings.TrimSuffix(forge.ClientScriptsNameHelp, ".")
		return s
	}
	return s.with(KindClientScripts, DomainBalance, tr.M("Quest dialogues of %s in \"%s\"", group, language))
}

// clientScriptsMemo holds the latest dry-run verdicts, like clientTextsMemo: the same files keep
// their verdict for thirty seconds, the time of a sequence of pages.
var clientScriptsMemo struct {
	sync.Mutex
	entries map[string]clientScriptsJudged
}

type clientScriptsJudged struct {
	at time.Time
	st forge.ClientScriptsStatus
	// kept: it comes from the memo. err: a file of the set could not be read.
	kept bool
	err  error
}

// clientScriptsPaths returns the files of quest dialogues of the proposed state, sorted.
func (e *env) clientScriptsPaths() ([]string, error) {
	var paths []string
	dir := filepath.Join(e.s.cfg.Root, filepath.FromSlash(ClientScriptsDir))
	languages, err := storage.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, d := range languages {
		if !d.IsDir() {
			continue
		}
		entries, err := storage.ReadDir(filepath.Join(dir, d.Name()))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		for _, f := range entries {
			if p := ClientScriptsDir + "/" + d.Name() + "/" + f.Name(); IsClientScripts(p) {
				paths = append(paths, p)
			}
		}
	}
	for p := range e.changes {
		if IsClientScripts(p) {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

// judgeClientScripts returns the server's verdict on all the files of quest dialogues of the
// proposed state, computed once for the env, and once for all the envs of a List computation.
func (e *env) judgeClientScripts() clientScriptsJudged {
	once := e.memo
	if e.sharedMemo != nil && len(e.changes) == 0 {
		once = e.sharedMemo
	}
	const name = "clientScripts"
	if j, ok := once[name]; ok {
		return j.(clientScriptsJudged)
	}
	j := e.judgeClientScriptsNow()
	once[name] = j
	return j
}

func (e *env) judgeClientScriptsNow() clientScriptsJudged {
	paths, err := e.clientScriptsPaths()
	if err != nil {
		return clientScriptsJudged{at: time.Now(), err: err}
	}
	key := e.s.cfg.Root + "\x00" + strings.Join(forge.ClientLanguages(), ",")
	files := map[string][]byte{}
	for _, p := range paths {
		data, present, err := e.read(p)
		if err != nil {
			return clientScriptsJudged{at: time.Now(), err: err}
		}
		if present {
			files[p] = data
			key += "\x00" + p + "\x00" + forge.Sha256Hex(data)
		}
	}
	clientScriptsMemo.Lock()
	j, ok := clientScriptsMemo.entries[key]
	clientScriptsMemo.Unlock()
	if ok && time.Since(j.at) < clientTextsMemoFor {
		j.kept = true
		return j
	}
	j = clientScriptsJudged{st: forge.ValidateClientScriptsFiles(files), at: time.Now()}
	clientScriptsMemo.Lock()
	defer clientScriptsMemo.Unlock()
	if clientScriptsMemo.entries == nil {
		clientScriptsMemo.entries = map[string]clientScriptsJudged{}
	}
	clientScriptsMemo.entries[key] = j
	for len(clientScriptsMemo.entries) > clientTextsMemoMax {
		oldest := ""
		for k, m := range clientScriptsMemo.entries {
			if oldest == "" || m.at.Before(clientScriptsMemo.entries[oldest].at) {
				oldest = k
			}
		}
		delete(clientScriptsMemo.entries, oldest)
	}
	return j
}

// clientScriptsVerdict returns the server's verdict on p, a file of quest dialogues.
func (e *env) clientScriptsVerdict(p string) Verdict {
	// Like clientTextsVerdict: the whole overlay (a file that appears may hold the same script),
	// and the end of the memo (listcache.go).
	e.all = true
	j := e.judgeClientScripts()
	if j.kept {
		e.boundedBy(j.at.Add(clientTextsMemoFor))
	}
	if j.err != nil {
		return refused("The files of quest dialogues could not be read: " + j.err.Error())
	}
	f := j.st.Files[p]
	if f.Error != "" {
		return refused(f.Error)
	}
	var rej []Rejection
	for _, a := range f.SetAside {
		rej = append(rej, Rejection{ID: a.Script, Reason: a.Reason})
	}
	return withRejected(clientScriptsSummary(f.Language, f.Scripts, f.Lines, f.Names), rej)
}

// clientScriptsSummary says what a file, or a language, brings.
func clientScriptsSummary(language string, scripts, lines, names int) i18n.Msg {
	out := tr.M("%s, %s",
		pluralMsg(scripts, tr.M("%d \"%s\" script", scripts, language), tr.M("%d \"%s\" scripts", scripts, language)),
		pluralMsg(lines, tr.M("%d line", lines), tr.M("%d lines", lines)))
	if names > 0 {
		out = list(out, pluralMsg(names, tr.M("%d name of a speaker", names), tr.M("%d names of speakers", names)))
	}
	return out
}

// clientScriptsHotState sets the state of a present file of quest dialogues from what the server
// has in service.
func (s *Service) clientScriptsHotState(f *FileState) {
	file, seen := forge.GetClientScriptsStatus().Files[f.Spec.Path]
	switch {
	case seen && file.Sha256 == f.SHA && file.Error != "":
		f.State, f.Detail = StateRefused, tr.M("Rejected: %s Its scripts are served in English.", file.Error)
	case f.Verdict.Refused():
		f.State, f.Detail = StateRefused, tr.M("Rejected: %s Its scripts are served in English.", f.Verdict.Error)
	case seen && file.Sha256 == f.SHA:
		s.fromVerdict(f, tr.M("In service (read again when it changes): %s.",
			clientScriptsSummary(file.Language, file.Scripts, file.Lines, file.Names)))
	default:
		f.State, f.Detail = StateReload, tr.N("Written, taken by the server within 2 s.")
	}
}

// ClientScriptsInService says what the server serves of the quest dialogues, all the files
// together, one part per language. Zero: no file is in service.
func ClientScriptsInService() i18n.Msg {
	st := forge.GetClientScriptsStatus()
	codes := make([]string, 0, len(st.Languages))
	for code := range st.Languages {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	var out i18n.Msg
	for _, code := range codes {
		t := st.Languages[code]
		out = list(out, tr.M("%s in %s", clientScriptsSummary(code, t.Scripts, t.Lines, 0),
			pluralMsg(t.Files, tr.M("%d file", t.Files), tr.M("%d files", t.Files))))
	}
	return out
}

// FoldedScripts returns the files of quest dialogues of the preview that a page folds, like
// Folded for the client texts: written or read without a problem, when there are many.
func (r *Report) FoldedScripts() []FileReport {
	var out []FileReport
	for _, f := range r.Files {
		if r.foldsScript(f) {
			out = append(out, f)
		}
	}
	if len(out) <= FoldClientTexts {
		return nil
	}
	return out
}

func (r *Report) foldsScript(f FileReport) bool {
	return IsClientScripts(f.Spec.Path) && !f.Blocking && !f.Conflict && !f.After.Refused()
}
