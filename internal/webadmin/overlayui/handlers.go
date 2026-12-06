package overlayui

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"bfserver/internal/adminauth"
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

type listView struct {
	Tabs           []tab
	Root           string
	Rows           []fileRow
	Domains        []overlay.Domain
	Domain         string
	Summary        overlay.Summary
	Sessions       int
	CanWrite       bool
	CanRestart     bool
	RestartEnabled bool
	Kinds          []overlay.Kind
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
	}
	p := m.page(r, c, c.T("Overlay"))
	if n := len(v.Summary.Pending); n > 0 {
		text := c.T("%d files read at startup have changed: applied at the next restart of the server.", n)
		if n == 1 {
			text = c.T("1 file read at startup has changed: applied at the next restart of the server.")
		}
		p.Banners = append(p.Banners, web.Banner{Kind: "warn", Href: "/restart", Link: c.T("Restart##noun"), Text: text})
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
}

type fileView struct {
	Tabs      []tab
	F         overlay.FileState
	Content   string
	Truncated bool
	Binary    bool
	Versions  []versionRow
	CanWrite  bool
	CanImport bool
	EditURL   string
	ExportURL string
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
	for _, ver := range versions {
		v.Versions = append(v.Versions, versionRow{Version: ver, URL: "/overlay/versions/" + strconv.FormatInt(ver.ID, 10),
			Current: ver.SHA == st.SHA})
	}
	if d, ok := m.s.ImageDiff(p); ok {
		v.ImageDiff = &d
	}
	page := m.page(r, c, c.Text(st.Spec.Label), web.Crumb{Label: p})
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
		p := m.page(r, c, c.T("New file"), web.Crumb{Label: c.T("New file")})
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
	p := m.page(r, c, c.T("Edit %s", path), web.Crumb{Label: path, Href: v.FileURL}, web.Crumb{Label: c.T("Edit")})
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
			return m.page(r, c, title, web.Crumb{Label: c.T("New file")})
		}
		return m.page(r, c, title, web.Crumb{Label: v.Path, Href: v.FileURL}, web.Crumb{Label: c.T("Edit")})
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
	if len(v.Content) > overlay.MaxImport {
		p := page(c.T("Edit %s", path))
		p.Problem = c.T("The content exceeds 16 MiB: nothing was saved.")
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
		page = max(page, 1)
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
	for _, ver := range list {
		v.Rows = append(v.Rows, versionRow{Version: ver, URL: "/overlay/versions/" + strconv.FormatInt(ver.ID, 10)})
	}
	p := m.page(r, c, c.T("Versions"), web.Crumb{Label: c.T("Versions")})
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
	Why        string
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
	v := versionView{Tabs: m.tabs(c, "/overlay/versions"), V: ver, FileURL: fileURL(ver.Path), Current: cur}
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
	page := m.page(r, c, c.T("Version %d", ver.ID), web.Crumb{Label: ver.Path, Href: v.FileURL},
		web.Crumb{Label: c.T("Version %d", ver.ID)})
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
}

func (m *module) importForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	m.renderImport(w, r, c, http.StatusOK, "", "")
}

func (m *module) renderImport(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, path, problem string) {
	v := importView{Tabs: m.tabs(c, "/import"), Path: path, MaxMiB: overlay.MaxImport >> 20}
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
		data, err = io.ReadAll(io.LimitReader(f, overlay.MaxImport+1))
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

// ---- Restart -------------------------------------------------------------------------

type restartView struct {
	Tabs       []tab
	Enabled    bool
	CanRestart bool
	Pending    []overlay.FileState
	Sessions   int
	Done       bool
}

func (m *module) restartData(r *http.Request, c *webadmin.Ctx) (restartView, error) {
	v := restartView{Tabs: m.tabs(c, "/restart"), Enabled: m.s.RestartEnabled(),
		CanRestart: c.Account.Can(adminauth.PermRestart), Sessions: m.s.GameSessions()}
	if !m.s.Enabled() {
		return v, nil
	}
	list, err := m.s.List(r.Context())
	if err != nil {
		return v, err
	}
	for _, f := range list {
		if f.Pending {
			v.Pending = append(v.Pending, f)
		}
	}
	return v, nil
}

func (m *module) restartPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	v, err := m.restartData(r, c)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	p := m.page(r, c, c.T("Restart##noun"), web.Crumb{Label: c.T("Restart##noun")})
	p.Data = v
	m.render(w, r, http.StatusOK, "restart", p)
}

func (m *module) restart(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	v, err := m.restartData(r, c)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	p := m.page(r, c, c.T("Restart##noun"), web.Crumb{Label: c.T("Restart##noun")})
	if !v.Enabled {
		p.Problem = c.T("Restart from the admin is disabled: BF_WEB_RESTART=true enables it.")
		p.Data = v
		m.render(w, r, http.StatusForbidden, "restart", p)
		return
	}
	var pending []string
	for _, f := range v.Pending {
		pending = append(pending, f.Spec.Path)
	}
	slices.Sort(pending)
	if err := m.s.Restart(r.Context(), actorOf(c), pending); err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Done = true
	p.Notice = c.T("Restart requested: the server shuts down cleanly, then Docker starts it again. Reload the page in a few seconds.")
	p.Data = v
	m.render(w, r, http.StatusOK, "restart", p)
}
