// Package overlayui is the "Overlay" module of the web admin (batch W3,
// docs/web/overlay.md): the files of the balance overlay (BF_BALANCE_ROOT), their state
// (applied, pending restart, rejected, modified outside the admin), the JSON editor of the
// expert mode with dry-run validation and a preview of the differences, the versions and
// reverting to one of them, import and export, the controlled restart.
//
//	GET  /overlay                          files and state
//	GET  /overlay/file/{path...}      one file: state, verdict, content, versions
//	GET  /overlay/edit[/{chemin...}]   JSON editor (editor)
//	POST /overlay/edit                 check or save (16 MiB; server/client_texts.json: 32)
//	POST /overlay/delete                delete a file
//	GET  /overlay/versions[/{id}]          versions; one version and its preview
//	POST /overlay/versions/{id}/restore  revert to a version (re-authentication, single-use token)
//	GET  /import, POST /import               import: upload (16 MiB; with server/client_texts.json: 32), then preview
//	GET  /import/{token}                     preview of an import
//	POST /import/{token}/apply           import, all or nothing (re-authentication, single-use token)
//	GET  /export, GET /export/download    export by file, by domain, full (audited)
//	GET  /restart, POST /restart       "Going live": what waits, controlled restart (owner, BF_WEB_RESTART)
//	POST /restart/request                ask an owner for a restart; …/requests/{id}/decline, withdraw
//	GET  /overlay/schedule/{token}, /overlay/scheduled…   scheduled changes (extension X31, schedule.go)
package overlayui

import (
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed templates/*.html
var templatesFS embed.FS

// Config is what the module reads from the server.
type Config struct {
	Engine  *web.Engine
	Service *overlay.Service
	Log     *slog.Logger
	// Diag names the records and says what a restart does (internal/diag); nil: built from Service.
	Diag *diag.Service
	// Now is the token clock (tests); nil: time.Now.
	Now func() time.Time
}

type module struct {
	cfg     Config
	s       *overlay.Service
	log     *slog.Logger
	pending *pendingStore
	mux     *webadmin.Mux
}

// Module is the "Overlay" module, registered by cmd/bfserver/web_overlay.go. Its templates
// are embedded and parsed here: an error is a programming fault (the tests parse them) that
// stops the startup.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg, s: cfg.Service, log: cfg.Log}
	if m.log == nil {
		m.log = slog.Default()
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	m.pending = newPendingStore(now)
	if m.cfg.Diag == nil {
		m.cfg.Diag = diag.New(diag.Config{Overlay: func() *overlay.Service { return cfg.Service }, Log: m.log})
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/overlayui/templates"); err != nil {
			panic("overlay module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "overlay", Group: webadmin.GroupSystem, Label: tr.N("Overlay"), Icon: "layers",
		Path: "/overlay", Order: 10, Perm: adminauth.PermView, Mount: m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{
			{Group: webadmin.TaskSchedule, Order: 80, Label: tr.N("Scheduled changes"), Icon: "timer", Path: "/overlay/scheduled"},
			{Group: webadmin.TaskServer, Order: 10, Label: tr.N("Going live"), Icon: "power", Path: "/restart"},
			{Under: "/restart", Order: 10, Label: tr.N("Overlay files")},
			{Under: "/restart", Order: 20, Label: tr.N("Import##menu"), Icon: "upload", Path: "/import", Perm: adminauth.PermImport},
			{Under: "/restart", Order: 30, Label: tr.N("Export##menu"), Icon: "download", Path: "/export"}},
		Upcoming: m.upcoming} // the scheduled changes in the dashboard's "Coming up" block (schedule.go)
}

// maxUpload is the limit of the editor and the import: 32 MiB of JSON, for
// server/client_texts.json (the other files stay at 16: overlay.MaxFileSize), plus the form
// envelope.
const maxUpload = overlay.MaxUpload + 1<<20

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page("/overlay", adminauth.PermView, m.list)
	mux.Page("/overlay/file/{path...}", adminauth.PermView, m.file)
	mux.Page("/overlay/edit", adminauth.PermContentWrite, m.editor)
	mux.Page("/overlay/edit/{path...}", adminauth.PermContentWrite, m.editor)
	mux.Upload("/overlay/edit", adminauth.PermContentWrite, maxUpload, false, m.save)
	mux.Action("/overlay/delete", adminauth.PermContentWrite, m.remove)
	mux.Page("/overlay/versions", adminauth.PermView, m.versions)
	mux.Page("/overlay/versions/{id}", adminauth.PermView, m.version)
	mux.Sensitive("/overlay/versions/{id}/restore", adminauth.PermImport, m.rollback)
	mux.Page("/import", adminauth.PermImport, m.importForm)
	mux.Upload("/import", adminauth.PermImport, maxUpload, false, m.importUpload)
	mux.Page("/import/{token}", adminauth.PermImport, m.importPreview)
	mux.Sensitive("/import/{token}/apply", adminauth.PermImport, m.importApply)
	mux.Page("/export", adminauth.PermView, m.exportPage)
	mux.Page("/export/download", adminauth.PermView, m.exportDownload)
	mux.Page("/restart", adminauth.PermView, m.restartPage)
	mux.Sensitive("/restart", adminauth.PermRestart, m.restart)
	mux.Action("/restart/request", adminauth.PermContentWrite, m.askRestart)
	mux.Action("/restart/requests/{id}/decline", adminauth.PermRestart, m.declineRestart)
	mux.Action("/restart/requests/{id}/withdraw", adminauth.PermContentWrite, m.withdrawRestart)
	m.mountSchedule(mux) // extension X31
}

// ---- Shared pages --------------------------------------------------------------------

// done holds the success messages announced by ?done=<code> after a redirect.
var done = map[string]i18n.Msg{
	"saved":     tr.N("File saved. A version is kept and the write is recorded in the log."),
	"deleted":   tr.N("File deleted. Its last version stays in the history."),
	"reverted":  tr.N("Version restored. The replaced content stays in the history."),
	"import":    tr.N("Import applied: each file has its version and its line in the log."),
	"unchanged": tr.N("Nothing to write: the content is identical to the current one."),
	"asked":     tr.N("Your request is sent: the owners see it on their home page."),
	"declined":  tr.N("Request declined. Its author reads your answer on this page."),
	"withdrawn": tr.N("Your request is withdrawn."),
	"scheduled": tr.N("Change scheduled: the server writes it at its date, on your behalf, with its version and its line in the log."),
	"cancelled": tr.N("Scheduled change cancelled, with its return to the previous content if it had one."),
}

// tab describes the tabs of the section.
type tab struct {
	Href, Label, Icon string
	Current           bool
}

func (m *module) tabs(c *webadmin.Ctx, current string) []tab {
	all := []tab{{"/overlay", c.T("Files"), "layers", false}, {"/overlay/versions", c.T("Versions"), "history", false},
		{"/overlay/scheduled", c.T("Scheduled"), "timer", false}}
	if c.Account.Can(adminauth.PermImport) {
		all = append(all, tab{"/import", c.T("Import##noun"), "upload", false})
	}
	all = append(all, tab{"/export", c.T("Export##noun"), "download", false}, tab{"/restart", c.T("Going live"), "power", false})
	for i := range all {
		all[i].Current = all[i].Href == current
	}
	return all
}

// page returns a page of the section, with the "Overlay" menu active.
func (m *module) page(r *http.Request, c *webadmin.Ctx, title string, crumbs ...web.Crumb) *web.Page {
	all := append([]web.Crumb{{Label: c.T("Dashboard"), Href: "/"}, {Label: c.T("Overlay"), Href: "/overlay"}}, crumbs...)
	if len(crumbs) == 0 {
		all[len(all)-1].Href = ""
	}
	p := m.mux.NewPage(r, c, title, all...)
	p.Path = "/overlay"
	if msg, ok := done[r.URL.Query().Get("done")]; ok {
		p.Notice = c.Text(msg)
	}
	return p
}

// editPage is the page of the raw editor, which says what it does before anything is typed.
func (m *module) editPage(r *http.Request, c *webadmin.Ctx, title string, crumbs ...web.Crumb) *web.Page {
	p := m.page(r, c, title, crumbs...)
	p.Lead = c.T("Expert mode: the file as the server reads it, in the forge's format. \"Check\" validates it as a dry run with the same checks as the server, on the proposed state of the whole overlay, and shows the differences; nothing is written before \"Save\".")
	return p
}

func (m *module) render(w http.ResponseWriter, r *http.Request, status int, name string, p *web.Page) {
	m.mux.Render(w, r, status, "overlay/"+name, p)
}

// fail reports an internal error, logged with the request id.
func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error) {
	m.log.Error("overlay: error", "request", c.RequestID, "path", r.URL.Path, "error", err)
	p := m.page(r, c, c.T("Error"))
	p.Problem = c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID)
	p.Data = errorView{Tabs: m.tabs(c, "")}
	m.render(w, r, http.StatusInternalServerError, "error", p)
}

type errorView struct {
	Tabs []tab
	Text string
}

// disabled reports whether the overlay is disabled (BF_BALANCE_ROOT empty).
func (m *module) disabled(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) bool {
	if m.s.Enabled() {
		return false
	}
	p := m.page(r, c, c.T("Overlay"))
	p.Lead = c.T("Every file the admin wrote over the original game. You rarely need this page: each form of the admin writes its own file.")
	p.Data = errorView{Tabs: m.tabs(c, "/overlay"),
		Text: c.T("BF_BALANCE_ROOT is empty: the balance overlay is disabled, the server reads no override and the admin writes none. Set BF_BALANCE_ROOT (for example ./balance) and restart the server.")}
	m.render(w, r, http.StatusOK, "disabled", p)
	return true
}

func actorOf(c *webadmin.Ctx) overlay.Actor {
	return overlay.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}
}

// cleanPath returns the path of a request, or false.
func cleanPath(raw string) (string, bool) {
	p, err := overlay.CleanPath(raw)
	return p, err == nil
}

// fileURL returns the address of a file's page.
func fileURL(p string) string {
	parts := strings.Split(p, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return "/overlay/file/" + strings.Join(parts, "/")
}

func idParam(r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	return id, err == nil && id > 0
}

// writeError returns the message of a rejected write, in the language of the request.
func writeError(c *webadmin.Ctx, err error) string {
	var conflict *overlay.ConflictError
	var refused *overlay.RefusedError
	switch {
	case errors.As(err, &conflict):
		return c.T("Conflict: %s changed since this page was opened (another tab, another account, an external tool). Nothing was written: review the differences with the current content, then try again.", strings.Join(conflict.Paths, ", "))
	case errors.As(err, &refused):
		return c.T("Rejected by the dry-run validation: nothing was written. The details are file by file below.")
	case errors.Is(err, overlay.ErrPath):
		return c.T("This path is not an overlay file that the admin writes.")
	}
	return ""
}
