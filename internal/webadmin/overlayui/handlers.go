package overlayui

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"bfserver/internal/adminauth"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// ---- Files ---------------------------------------------------------------------------

type fileRow struct {
	overlay.FileState
	URL string
}

// Name is the file without its folder; a file of quest dialogues keeps its language.
func (f fileRow) Name() string {
	if overlay.IsClientScripts(f.Spec.Path) {
		return strings.TrimPrefix(f.Spec.Path, overlay.ClientScriptsDir+"/")
	}
	return path.Base(f.Spec.Path)
}

// family is a family of files that the pages fold: those of server/client_texts/ (a hundred),
// those of server/client_scripts/ (a few hundred).
type family struct {
	Rows                       []fileRow
	Pending, Refused, External int
}

// foldFamily takes the files of a family (is) out of the rows when there are many.
func foldFamily(rows []fileRow, is func(path string) bool) (others []fileRow, folded family) {
	for _, f := range rows {
		if !is(f.Spec.Path) {
			others = append(others, f)
			continue
		}
		folded.Rows = append(folded.Rows, f)
		if f.Pending {
			folded.Pending++
		}
		if f.State == overlay.StateRefused {
			folded.Refused++
		}
		if f.External {
			folded.External++
		}
	}
	if len(folded.Rows) <= overlay.FoldClientTexts {
		return rows, family{}
	}
	return others, folded
}

// foldPaths splits a list of paths the same way: those shown, and how many files of
// server/client_texts/ are left out (the quest dialogues are read live: they never wait).
func foldPaths(paths []string) (shown []string, folded int) {
	for _, p := range paths {
		if overlay.IsClientTextsDict(p) {
			folded++
		} else {
			shown = append(shown, p)
		}
	}
	if folded <= overlay.FoldClientTexts {
		return paths, 0
	}
	return shown, folded
}

type listView struct {
	Tabs             []tab
	Root             string
	Rows             []fileRow
	Texts            family   // the files of server/client_texts/, folded
	TextsPublished   i18n.Msg // what the startup published with them all, number of F_RESOURCE_MST included: no file says it
	Scripts          family   // the files of server/client_scripts/, folded
	ScriptsInService i18n.Msg // what the server serves of them all
	PendingShown     []string // the pending files named one by one
	PendingTexts     int      // the others, files of server/client_texts/
	Domains          []overlay.Domain
	Domain           string
	Summary          overlay.Summary
	Sessions         int
	CanWrite         bool
	CanRestart       bool
	RestartEnabled   bool
	Kinds            []overlay.Kind
}

func (m *module) list(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	// A file changed outside the admin: its content enters the versions.
	if _, err := m.s.RecordExternal(r.Context()); err != nil {
		m.log.Warn("overlay: external versions not recorded", "error", err)
	}
	list, err := m.s.List(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := listView{Tabs: m.tabs(c, "/overlay"), Root: m.s.Root(), Domains: overlay.Domains(),
		Domain: overlay.CanonDomain(r.URL.Query().Get("domain")), Sessions: m.s.GameSessions(),
		CanWrite: c.Account.Can(adminauth.PermContentWrite), CanRestart: c.Account.Can(adminauth.PermRestart),
		RestartEnabled: m.s.RestartEnabled(), Kinds: overlay.Kinds()}
	if overlay.DomainLabel(v.Domain).IsZero() {
		v.Domain = ""
	}
	v.Summary.Enabled = true
	v.Summary.RestartEnabled = v.RestartEnabled
	scripts := false // the page lists files of quest dialogues
	for _, f := range list {
		if f.Present {
			v.Summary.Files++
		}
		if f.Pending {
			v.Summary.Pending = append(v.Summary.Pending, f.Spec.Path)
		}
		if f.State == overlay.StateRefused {
			v.Summary.Refused = append(v.Summary.Refused, f.Spec.Path)
		}
		if f.External {
			v.Summary.External = append(v.Summary.External, f.Spec.Path)
		}
		if v.Domain != "" && f.Spec.Domain != v.Domain {
			continue
		}
		v.Rows = append(v.Rows, fileRow{FileState: f, URL: fileURL(f.Spec.Path)})
		if overlay.IsClientTextsDict(f.Spec.Path) && v.TextsPublished.IsZero() {
			v.TextsPublished = overlay.ClientTextsPublished()
		}
		scripts = scripts || overlay.IsClientScripts(f.Spec.Path)
	}
	if scripts {
		v.ScriptsInService = overlay.ClientScriptsInService()
	}
	v.Rows, v.Texts = foldFamily(v.Rows, overlay.IsClientTextsDict)
	v.Rows, v.Scripts = foldFamily(v.Rows, overlay.IsClientScripts)
	v.PendingShown, v.PendingTexts = foldPaths(v.Summary.Pending)
	p := m.page(r, c, c.T("Overlay"))
	p.Lead = c.T("Every file the admin wrote over the original game. You rarely need this page: each form of the admin writes its own file.")
	if n := len(v.Summary.Refused); n > 0 {
		webadmin.Guide(p, tr.Plural(c.Lang, n, "1 file is rejected by the server: the players get the original instead.", "%d files are rejected by the server: the players get the original instead.", n), web.MoodWorried)
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "list", p)
}

// maxShown is the size beyond which only part of a file's content is shown.
const maxShown = 256 << 10

type versionRow struct {
	overlay.Version
	URL     string
	Current bool
	Label   i18n.Msg // the file, in words
	What    i18n.Msg // "marie changed it"
	Why     string   // the reason given, "" without one
}

type fileView struct {
	Tabs      []tab
	F         overlay.FileState
	Content   string
	Truncated bool
	Binary    bool
	Versions  []versionRow
	Effect    string // when players see a change of this file
	CanWrite  bool
	CanImport bool
	EditURL   string
	ExportURL string
	// DeleteText is what deleting the file does, when it is not the usual sentence.
	DeleteText string
	// ImageDiff is a whole file of server/archive compared with the one in the image.
	ImageDiff *overlay.Diff
}

func (m *module) file(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	p, ok := cleanPath(r.PathValue("path"))
	if !ok {
		m.notFound(w, r, c, c.T("This path is not in the overlay."))
		return
	}
	m.renderFile(w, r, c, p, "")
}

func (m *module) renderFile(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, p, problem string) {
	st, err := m.s.State(r.Context(), p)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	versions, err := m.s.Versions(r.Context(), p, 0)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if !st.Present && len(versions) == 0 && st.Spec.Kind.ID == overlay.KindUnread {
		m.notFound(w, r, c, c.T("No file at this path."))
		return
	}
	v := fileView{Tabs: m.tabs(c, "/overlay"), F: st, CanWrite: c.Account.Can(adminauth.PermContentWrite) && st.Spec.Writable,
		CanImport: c.Account.Can(adminauth.PermImport), EditURL: "/overlay/edit/" + strings.TrimPrefix(fileURL(p), "/overlay/file/"),
		ExportURL: "/export/download?path=" + url.QueryEscape(p)}
	switch {
	case overlay.IsClientScripts(p):
		v.DeleteText = c.T("Within 2 s, the scripts of this file are served in English again. The content stays in the versions: it can be restored.")
	case !overlay.IsClientTextsDict(p):
	case p == overlay.ClientTextsDir+"/server.json":
		v.DeleteText = c.T("At the next restart, the server's own messages take back what server/client_texts.json says about them if that file is still there, otherwise they are in English. The content stays in the versions: it can be restored.")
	default:
		v.DeleteText = c.T("At the next restart, the dictionary takes back what server/client_texts.json says about it if that file is still there, otherwise it is in English. The content stays in the versions: it can be restored.")
	}
	if st.Present {
		data, _, err := m.readCurrent(p)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Binary = !utf8.Valid(data)
		if len(data) > maxShown {
			data, v.Truncated = data[:maxShown], true
		}
		if !v.Binary {
			v.Content = strings.ToValidUTF8(string(data), "�")
		}
	}
	if v.Versions, err = m.rows(r.Context(), c, versions, st.SHA); err != nil {
		m.fail(w, r, c, err)
		return
	}
	if e, err := diag.EffectOf(p); err == nil {
		v.Effect = notch(e.Effect)
	}
	if d, ok := m.s.ImageDiff(p); ok {
		v.ImageDiff = &d
	}
	page := m.page(r, c, c.Text(st.Spec.Label), web.Crumb{Label: p})
	page.Lead = c.Text(st.Detail)
	page.Problem = problem
	page.Data = v
	status := http.StatusOK
	if problem != "" {
		status = http.StatusConflict
	}
	m.render(w, r, status, "file", page)
}

// readCurrent returns the current content of a file (through the service's empty proposed
// state).
func (m *module) readCurrent(p string) ([]byte, bool, error) {
	return m.s.ReadFile(p)
}

func (m *module) notFound(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, text string) {
	p := m.page(r, c, c.T("Not found"))
	p.Problem = text
	p.Data = errorView{Tabs: m.tabs(c, "/overlay")}
	m.render(w, r, http.StatusNotFound, "error", p)
}

// ---- Editor (expert mode) ------------------------------------------------------------

type editorView struct {
	Tabs     []tab
	Path     string
	NewFile  bool
	Spec     overlay.Spec
	Known    bool
	Content  string
	Base     string
	Large    bool
	Report   *overlay.Report
	Checked  bool
	Paths    []string
	Tables   []string
	FileURL  string
	Unsaved  bool
	MaxMiB   int
	Disabled bool
}

func (m *module) editorPaths() ([]string, []string) {
	return overlay.FixedPaths(), overlay.MstTableNames()
}

func (m *module) editor(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	v := editorView{Tabs: m.tabs(c, "/overlay"), MaxMiB: overlay.MaxImport >> 20}
	v.Paths, v.Tables = m.editorPaths()
	raw := r.PathValue("path")
	if raw == "" {
		raw = r.URL.Query().Get("path")
	}
	if raw == "" {
		v.NewFile = true
		p := m.editPage(r, c, c.T("New file"), web.Crumb{Label: c.T("New file")})
		p.Data = v
		m.render(w, r, http.StatusOK, "edit", p)
		return
	}
	path, ok := cleanPath(raw)
	if !ok {
		m.notFound(w, r, c, c.T("This path is not in the overlay."))
		return
	}
	spec, known := overlay.Lookup(path)
	v.Path, v.Spec, v.Known, v.FileURL = path, spec, known, fileURL(path)
	v.MaxMiB = overlay.MaxFileSize(path) >> 20
	data, present, err := m.readCurrent(path)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if present {
		v.Base = overlay.SHA(data)
		v.Content = string(data)
		v.Large = len(data) > 2<<20
	} else {
		v.NewFile = true
	}
	p := m.editPage(r, c, c.T("Edit %s", path), web.Crumb{Label: path, Href: v.FileURL}, web.Crumb{Label: c.T("Edit")})
	if !spec.Writable {
		p.Problem = c.T("The admin does not write this file (the server does not read it, or it is a published client table).")
		v.Disabled = true
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "edit", p)
}

// save checks (dry-run validation, differences) or saves.
func (m *module) save(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	v := editorView{Tabs: m.tabs(c, "/overlay"), MaxMiB: overlay.MaxImport >> 20, Checked: true, Unsaved: true}
	v.Paths, v.Tables = m.editorPaths()
	v.NewFile = r.PostFormValue("new") == "1"
	v.Base = r.PostFormValue("base")
	// A form field arrives in CRLF: the file keeps LF line endings.
	v.Content = strings.ReplaceAll(r.PostFormValue("content"), "\r\n", "\n")
	raw := strings.TrimSpace(r.PostFormValue("path"))
	page := func(title string) *web.Page {
		if v.Path == "" {
			return m.editPage(r, c, title, web.Crumb{Label: c.T("New file")})
		}
		return m.editPage(r, c, title, web.Crumb{Label: v.Path, Href: v.FileURL}, web.Crumb{Label: c.T("Edit")})
	}
	path, ok := cleanPath(raw)
	if !ok {
		p := page(c.T("New file"))
		p.Problem = c.T("Give the path of the file, relative to the overlay (for example server/rules.json).")
		p.Data = v
		m.render(w, r, http.StatusUnprocessableEntity, "edit", p)
		return
	}
	spec, known := overlay.Lookup(path)
	v.Path, v.Spec, v.Known, v.FileURL = path, spec, known, fileURL(path)
	v.MaxMiB = overlay.MaxFileSize(path) >> 20
	if len(v.Content) > overlay.MaxFileSize(path) {
		p := page(c.T("Edit %s", path))
		p.Problem = c.T("The content exceeds %d MiB: nothing was saved.", v.MaxMiB)
		v.Content = ""
		p.Data = v
		m.render(w, r, http.StatusRequestEntityTooLarge, "edit", p)
		return
	}
	change := overlay.Change{Path: path, Content: []byte(v.Content), BaseSHA: v.Base}
	if r.PostFormValue("op") != "save" {
		rep, err := m.s.Validate(r.Context(), []overlay.Change{change})
		if err != nil {
			m.saveError(w, r, c, page(c.T("Edit %s", path)), &v, err)
			return
		}
		v.Report = rep
		p := page(c.T("Edit %s", path))
		if rep.Conflict {
			p.Problem = writeError(c, &overlay.ConflictError{Paths: []string{path}})
		}
		p.Data = v
		m.render(w, r, http.StatusOK, "edit", p)
		return
	}
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(tr.N("JSON editor (expert mode)")),
		[]overlay.Change{change})
	if err != nil {
		v.Report = rep
		m.saveError(w, r, c, page(c.T("Edit %s", path)), &v, err)
		return
	}
	code := "saved"
	if len(results) == 0 {
		code = "unchanged"
	}
	http.Redirect(w, r, fileURL(path)+"?done="+code, http.StatusSeeOther)
}

func (m *module) saveError(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, p *web.Page, v *editorView, err error) {
	msg := writeError(c, err)
	if msg == "" {
		m.fail(w, r, c, err)
		return
	}
	p.Problem = msg
	p.Data = *v
	m.render(w, r, http.StatusConflict, "edit", p)
}

// remove deletes a file (an empty version records it).
func (m *module) remove(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	path, ok := cleanPath(r.PostFormValue("path"))
	if !ok {
		m.notFound(w, r, c, c.T("This path is not in the overlay."))
		return
	}
	_, _, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(tr.N("deletion")),
		[]overlay.Change{{Path: path, Delete: true, BaseSHA: r.PostFormValue("base")}})
	if err != nil {
		msg := writeError(c, err)
		if msg == "" {
			m.fail(w, r, c, err)
			return
		}
		m.renderFile(w, r, c, path, msg)
		return
	}
	http.Redirect(w, r, "/overlay?done=deleted", http.StatusSeeOther)
}

// ---- Versions -----------------------------------------------------------------------

type versionsView struct {
	Tabs  []tab
	Rows  []versionRow
	Path  string
	Pager pager
}

type pager struct {
	Page, Pages, Total int
	Prev, Next         string
}

func (m *module) versions(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	v := versionsView{Tabs: m.tabs(c, "/overlay/versions")}
	var list []overlay.Version
	var err error
	if raw := r.URL.Query().Get("path"); raw != "" {
		path, ok := cleanPath(raw)
		if !ok {
			m.notFound(w, r, c, c.T("This path is not in the overlay."))
			return
		}
		v.Path = path
		list, err = m.s.Versions(r.Context(), path, 0)
		v.Pager = pager{Page: 1, Pages: 1, Total: len(list)}
	} else {
		const per = 50
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		page = min(max(page, 1), 1<<31/per) // beyond: the offset would overflow
		total, cerr := m.s.CountVersions(r.Context())
		if cerr != nil {
			m.fail(w, r, c, cerr)
			return
		}
		list, err = m.s.RecentVersions(r.Context(), per, (page-1)*per)
		v.Pager = pager{Page: page, Pages: max(1, int((total+per-1)/per)), Total: int(total)}
		if page > 1 {
			v.Pager.Prev = "/overlay/versions?page=" + strconv.Itoa(page-1)
		}
		if page < v.Pager.Pages {
			v.Pager.Next = "/overlay/versions?page=" + strconv.Itoa(page+1)
		}
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if v.Rows, err = m.rows(r.Context(), c, list, ""); err != nil {
		m.fail(w, r, c, err)
		return
	}
	p := m.page(r, c, c.T("Versions"), web.Crumb{Label: c.T("Versions")})
	p.Lead = c.T("Every write keeps the version before it. Open one to see what changed, or to go back to it.")
	p.Data = v
	m.render(w, r, http.StatusOK, "versions", p)
}

type versionView struct {
	Tabs       []tab
	V          *overlay.Version
	FileURL    string
	Content    string
	Truncated  bool
	Current    overlay.FileState
	Report     *overlay.Report
	Token      string
	CanRestore bool
	CanLog     bool // the link to the entry of the log
	Why        string
	Row        versionRow
	Did        *changesView // what this version changed, nil: nothing to compare with
	Back       changesView  // what going back to it changes
	Effect     string
}

func (m *module) version(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	id, ok := idParam(r, "id")
	if !ok {
		m.notFound(w, r, c, c.T("Unknown version."))
		return
	}
	m.renderVersion(w, r, c, id, "")
}

func (m *module) renderVersion(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, id int64, problem string) {
	ver, err := m.s.Version(r.Context(), id)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if ver == nil {
		m.notFound(w, r, c, c.T("Unknown version (perhaps removed: 50 versions are kept per file)."))
		return
	}
	cur, err := m.s.State(r.Context(), ver.Path)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := versionView{CanLog: c.Opens("/audit-log"), Tabs: m.tabs(c, "/overlay/versions"), V: ver, FileURL: fileURL(ver.Path), Current: cur}
	content := ver.Content
	if len(content) > maxShown {
		content, v.Truncated = content[:maxShown], true
	}
	v.Content = string(content)
	change, cerr := ver.Change(cur.SHA)
	switch {
	case cerr != nil:
		v.Why = c.T("The content of this version is not kept: it cannot be restored.")
	default:
		rep, err := m.s.Validate(r.Context(), []overlay.Change{change})
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Report = rep
		switch {
		case len(rep.Changed()) == 0:
			v.Why = c.T("The current file is already this version.")
		case rep.Blocked:
			v.Why = c.T("This version would be rejected today (details below): restoring it is blocked.")
		case !c.Account.Can(adminauth.PermImport):
			v.Why = c.T("Your role does not allow restoring a version.")
		default:
			v.CanRestore = true
			v.Token = m.pending.put(&pendingOp{kind: pendingRollback, account: c.Account.ID, version: ver.ID, base: cur.SHA})
		}
	}
	if err := m.describe(r.Context(), c, &v); err != nil {
		m.fail(w, r, c, err)
		return
	}
	page := m.page(r, c, c.T("Version %d", ver.ID), web.Crumb{Label: c.Text(cur.Spec.Label), Href: v.FileURL},
		web.Crumb{Label: c.T("Version %d", ver.ID)})
	page.Lead = c.Text(cur.Spec.Label)
	page.Problem = problem
	page.Data = v
	status := http.StatusOK
	if problem != "" {
		status = http.StatusConflict
	}
	m.render(w, r, status, "version", page)
}

func (m *module) rollback(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	id, ok := idParam(r, "id")
	if !ok {
		m.notFound(w, r, c, c.T("Unknown version."))
		return
	}
	op := m.pending.take(r.PostFormValue("token"), c.Account.ID, pendingRollback)
	if op == nil || op.version != id {
		m.renderVersion(w, r, c, id, c.T("This form was already used or has expired (30 minutes): check the preview below, then try again."))
		return
	}
	_, _, err := m.s.Rollback(r.Context(), actorOf(c), id, op.base)
	if err != nil {
		msg := writeError(c, err)
		if msg == "" {
			msg = c.Localize(err)
		}
		m.renderVersion(w, r, c, id, msg)
		return
	}
	ver, _ := m.s.Version(r.Context(), id)
	to := "/overlay?done=reverted"
	if ver != nil {
		to = fileURL(ver.Path) + "?done=reverted"
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// ---- Import --------------------------------------------------------------------------

type importView struct {
	Tabs   []tab
	Paths  []string
	Tables []string
	Path   string
	MaxMiB int
	// TextsMiB: the limit with server/client_texts.json.
	TextsMiB int
}

func (m *module) importForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	m.renderImport(w, r, c, http.StatusOK, "", "")
}

func (m *module) renderImport(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, path, problem string) {
	v := importView{Tabs: m.tabs(c, "/import"), Path: path, MaxMiB: overlay.MaxImport >> 20, TextsMiB: overlay.MaxUpload >> 20}
	v.Paths, v.Tables = m.editorPaths()
	p := m.page(r, c, c.T("Import##noun"), web.Crumb{Label: c.T("Import##noun")})
	p.Problem = problem
	p.Data = v
	m.render(w, r, status, "import", p)
}

func (m *module) importUpload(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	path := strings.TrimSpace(r.PostFormValue("path"))
	var data []byte
	name := c.T("pasted text")
	if f, h, err := r.FormFile("file"); err == nil {
		defer f.Close()
		data, err = io.ReadAll(io.LimitReader(f, overlay.MaxUpload+1))
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		name = h.Filename
	}
	if len(data) == 0 {
		data = []byte(strings.ReplaceAll(r.PostFormValue("text"), "\r\n", "\n"))
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		m.renderImport(w, r, c, http.StatusUnprocessableEntity, path, c.T("Choose a JSON file, or paste its content."))
		return
	}
	imp, err := m.s.ParseImport(data, path)
	if err != nil {
		var ie *overlay.ImportError
		if errors.As(err, &ie) {
			m.renderImport(w, r, c, http.StatusUnprocessableEntity, path, c.Text(ie.Msg))
			return
		}
		m.fail(w, r, c, err)
		return
	}
	changes, err := m.s.Changes(imp)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	rep, err := m.s.Validate(r.Context(), changes)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	sections, err := m.s.CheckRecords(r.Context(), imp)
	if err != nil {
		var ie *overlay.ImportError
		if errors.As(err, &ie) {
			m.renderImport(w, r, c, http.StatusUnprocessableEntity, path, c.Text(ie.Msg))
			return
		}
		m.fail(w, r, c, err)
		return
	}
	token := m.pending.put(&pendingOp{kind: pendingImport, account: c.Account.ID, name: name, imp: imp,
		changes: changes, report: rep, sections: sections})
	http.Redirect(w, r, "/import/"+token, http.StatusSeeOther)
}

type importPreviewView struct {
	Tabs     []tab
	Token    string
	Name     string
	Imp      *overlay.Import
	Report   *overlay.Report
	Sections map[string]string
	Changed  int
	Same     int
	Blocked  bool
}

func (m *module) importPreview(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	token := r.PathValue("token")
	op := m.pending.get(token, c.Account.ID, pendingImport)
	if op == nil {
		m.renderImport(w, r, c, http.StatusGone, "", c.T("This preview has expired (30 minutes) or was already applied: upload the file again."))
		return
	}
	m.renderPreview(w, r, c, http.StatusOK, op, "")
}

func (m *module) renderPreview(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, op *pendingOp, problem string) {
	v := importPreviewView{Tabs: m.tabs(c, "/import"), Token: op.token, Name: op.name, Imp: op.imp, Report: op.report,
		Blocked: op.report.Blocked}
	if len(op.sections) > 0 {
		v.Sections = make(map[string]string, len(op.sections))
		for name, sum := range op.sections {
			v.Sections[name] = c.Text(sum)
		}
	}
	v.Changed = len(op.report.Changed())
	for _, f := range op.report.Files {
		if f.Changed && f.NoChange {
			v.Same++
		}
	}
	p := m.page(r, c, c.T("Import preview"), web.Crumb{Label: c.T("Import##noun"), Href: "/import"}, web.Crumb{Label: c.T("Preview")})
	p.Path = "/overlay"
	p.Problem = problem
	p.Data = v
	m.render(w, r, status, "import-preview", p)
}

func (m *module) importApply(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	op := m.pending.take(r.PathValue("token"), c.Account.ID, pendingImport)
	if op == nil {
		m.renderImport(w, r, c, http.StatusGone, "", c.T("This import was already applied, or its preview has expired (30 minutes): upload the file again."))
		return
	}
	_, rep, err := m.s.ApplyImport(r.Context(), actorOf(c), op.imp, op.changes)
	if err != nil {
		msg := writeError(c, err)
		if msg == "" {
			var ie *overlay.ImportError
			if !errors.As(err, &ie) {
				m.fail(w, r, c, err)
				return
			}
			msg = c.Text(ie.Msg)
		}
		if rep != nil {
			op.report = rep
		}
		m.renderPreview(w, r, c, http.StatusConflict, op, c.T("%s Upload the file again for a new preview.", msg))
		return
	}
	http.Redirect(w, r, "/overlay?done=import", http.StatusSeeOther)
}

// ---- Export --------------------------------------------------------------------------

type domainRow struct {
	ID, Label string
	Count     int
}

type exportView struct {
	Tabs    []tab
	Domains []domainRow
	Files   []fileRow
	Texts   family // the files of server/client_texts/, folded
	Scripts family // the files of server/client_scripts/, folded
	Total   int
}

func (m *module) exportPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	list, err := m.s.List(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := exportView{Tabs: m.tabs(c, "/export")}
	count := map[string]int{}
	for _, f := range list {
		if !f.Present || f.Spec.Kind.ID == overlay.KindManifest {
			continue
		}
		v.Files = append(v.Files, fileRow{FileState: f, URL: fileURL(f.Spec.Path)})
		if f.Spec.Unread == "" {
			count[f.Spec.Domain]++
			v.Total++
		}
	}
	v.Files, v.Texts = foldFamily(v.Files, overlay.IsClientTextsDict)
	v.Files, v.Scripts = foldFamily(v.Files, overlay.IsClientScripts)
	for _, d := range overlay.Domains() {
		v.Domains = append(v.Domains, domainRow{ID: d.ID, Label: c.Text(d.Label), Count: count[d.ID]})
	}
	p := m.page(r, c, c.T("Export##noun"), web.Crumb{Label: c.T("Export##noun")})
	p.Data = v
	m.render(w, r, http.StatusOK, "export", p)
}

func (m *module) exportDownload(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	q := r.URL.Query()
	sel := overlay.Selection{Path: q.Get("path"), Domain: q.Get("domain"), All: q.Get("all") == "1"}
	if sel.Path == "" && sel.Domain == "" && !sel.All {
		sel.All = true
	}
	data, name, err := m.s.Export(r.Context(), actorOf(c), sel)
	if err != nil {
		if errors.Is(err, overlay.ErrPath) || errors.Is(err, overlay.ErrNothingToExport) {
			m.notFound(w, r, c, c.T("Nothing to export: %s.", err))
			return
		}
		m.fail(w, r, c, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
