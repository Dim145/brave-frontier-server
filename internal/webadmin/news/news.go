// Package news is the "News" module of the web admin (batch W9, docs/web/news.md): the
// game's announcements (news/posts.json, reloaded live), their page (title, "nothing new"
// text, stylesheet drawn from the design tokens), the double preview in a phone frame (the
// in-game page and the data: page of NoticeInfo), the game links (url_mst) and Links
// (banner_info_mst) by MST override, and the page texts (web_content) with their default
// texts. The files go through the overlay (internal/overlay: dry-run validation, diffs,
// effects, atomic write, version, audit); the texts, through the database (audit in the same
// transaction).
//
//	GET  /news                        drafts, scheduled, live, ended announcements; what players see now
//	GET  /news/announce, POST         "Announce something", first step of a new draft; the address
//	                                  takes title, text, link, image, start, end, push… (docs/web/news.md)
//	GET  /news/announce/{id}/what, POST  the draft: what to say; then /where, /when, /check
//	POST /news/announce/{id}/publish  published, notification sent or planned; GET …/done: and now?
//	POST /news/announce/{id}/delete   the draft leaves
//	GET  /news/new                    the same journey; its POST: check, publish in one form
//	GET  /news/{id}, POST             one announcement: check, save, republish
//	POST /news/{id}/remove           end now
//	POST /news/{id}/delete         removed from the file
//	GET  /news/page, POST             title, "nothing new" text, stylesheet of the data: page
//	GET  /news/export                 posts.json (export of the domain = the file)
//	GET  /news/preview/{key}/{view}     preview (key: current, draft-<id> or a token; view: game, data)
//	GET  /links, POST /links/game, POST /links/links   game links, Links
//	GET  /pages, GET POST /pages/{key}    page texts, by language
package news

import (
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/announce"
	"bfserver/internal/db"
	"bfserver/internal/diag"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed templates/*.html
var templatesFS embed.FS

// GameRenderer renders the game's news page (internal/webgame) with these announcements, by
// the same code as the served page.
type GameRenderer func(w http.ResponseWriter, r *http.Request, lang string, page gmeboot.NewsPage, posts []gmeboot.NewsPost)

// Config is what the module reads from the server.
type Config struct {
	Engine  *web.Engine
	Service *overlay.Service
	// ServiceFunc returns the overlay, read when the routes are mounted if Service is nil (that
	// of the "Overlay" module, whose factory may run after this one).
	ServiceFunc func() *overlay.Service
	// DB is the database (page texts); nil: texts read only (default).
	DB  *db.DB
	Log *slog.Logger
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
	// BaseURL is BF_WEB_BASE_URL, for the absolute addresses of the game links ("": not
	// suggested).
	BaseURL string
	// Game is the preview of the in-game page; nil: only the data: page is shown.
	Game GameRenderer
	// Diag: the checks of an announcement and the audience of a notification (internal/diag).
	Diag *diag.Service
	// HasContent reports whether content/<rel> exists; nil: unknown.
	HasContent func(rel string) bool
}

type module struct {
	cfg    Config
	s      *overlay.Service
	log    *slog.Logger
	now    func() time.Time
	mux    *webadmin.Mux
	drafts *drafts
	texts  *Texts
	ann    *announce.Service
}

// Module returns the "News" module, registered by cmd/bfserver/web_news.go. When mounted, it
// also declares the "web_content" section of the full import and export.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg, s: cfg.Service, log: cfg.Log, now: cfg.Now}
	if m.log == nil {
		m.log = slog.Default()
	}
	if m.now == nil {
		m.now = time.Now
	}
	m.drafts = newDrafts(m.now)
	m.texts = NewTexts(cfg.DB, m.now)
	m.ann = announce.New(announce.Config{DB: cfg.DB, Overlay: func() *overlay.Service { return m.s }, Now: m.now, Log: m.log})
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/news/templates"); err != nil {
			panic("news module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "news", Group: webadmin.GroupGame, Label: tr.N("News"), Icon: "megaphone",
		Path: "/news", Order: 60, Perm: adminauth.PermView, Mount: m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{
			{Group: webadmin.TaskTalk, Order: 10},
			{Group: webadmin.TaskTalk, Order: 20, Label: tr.N("What players read"), Icon: "book-open", Path: "/pages"},
			{Under: "/pages", Order: 10, Label: tr.N("Links##menu"), Icon: "external-link", Path: "/links"}}}
}

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	if m.s == nil && m.cfg.ServiceFunc != nil {
		m.s = m.cfg.ServiceFunc()
	}
	if m.s != nil && m.cfg.DB != nil {
		m.s.RegisterRecords(RecordsSection, m.texts.Section())
	}
	mux.Page("/news", adminauth.PermView, m.list)
	mux.Page(announcePath, adminauth.PermContentWrite, m.announceNew)
	mux.Action(announcePath, adminauth.PermContentWrite, m.announceCreate)
	mux.Page(announcePath+"/announce.js", adminauth.PermView, m.announceScript)
	mux.Page(announcePath+"/{id}", adminauth.PermContentWrite, m.announceStep("what"))
	for _, step := range []string{"what", "where", "when"} {
		mux.Page(announcePath+"/{id}/"+step, adminauth.PermContentWrite, m.announceStep(step))
		mux.Action(announcePath+"/{id}/"+step, adminauth.PermContentWrite, m.announceSave(step))
	}
	mux.Page(announcePath+"/{id}/check", adminauth.PermContentWrite, m.announceStep("check"))
	mux.Page(announcePath+"/{id}/done", adminauth.PermContentWrite, m.announceStep("done"))
	mux.Action(announcePath+"/{id}/publish", adminauth.PermContentWrite, m.announcePublish)
	mux.Action(announcePath+"/{id}/delete", adminauth.PermContentWrite, m.announceDelete)
	mux.Page("/news/new", adminauth.PermContentWrite, m.newPost)
	mux.Action("/news/new", adminauth.PermContentWrite, m.savePost)
	mux.Page("/news/page", adminauth.PermView, m.pageForm)
	mux.Action("/news/page", adminauth.PermContentWrite, m.savePage)
	mux.Page("/news/export", adminauth.PermView, m.export)
	mux.Page("/news/preview/{key}/{view}", adminauth.PermView, m.preview)
	mux.Page("/news/{id}", adminauth.PermView, m.editPost)
	mux.Action("/news/{id}", adminauth.PermContentWrite, m.savePost)
	mux.Action("/news/{id}/remove", adminauth.PermContentWrite, m.withdraw)
	mux.Action("/news/{id}/delete", adminauth.PermContentWrite, m.deletePost)
	mux.Page("/links", adminauth.PermView, m.links)
	mux.Action("/links/game", adminauth.PermContentWrite, m.saveGameLinks)
	mux.Action("/links/links", adminauth.PermContentWrite, m.saveBanners)
	mux.Page("/pages", adminauth.PermView, m.textsList)
	mux.Page("/pages/{key}", adminauth.PermView, m.textForm)
	mux.Action("/pages/{key}", adminauth.PermContentWrite, m.saveText)
}

// ---- Common pages ------------------------------------------------------------------------

// done holds the success messages announced by ?done=<code> after a redirect.
var done = map[string]i18n.Msg{
	"published":     tr.N("Announcement published: players see it from now on, and the NEW badge lights up at their next login."),
	"scheduled":     tr.N("Announcement scheduled: it will appear at its start, and the NEW badge will light up at the next login of each player."),
	"saved":         tr.N("Announcement saved: players read the new text from now on. The NEW badge does not light up again."),
	"republished":   tr.N("Announcement republished: the NEW badge lights up again for each player at their next login."),
	"removed":       tr.N("Announcement withdrawn: players no longer see it. It stays in the list, under \"Ended\"."),
	"deleted":       tr.N("Announcement deleted. The previous version of the news is kept."),
	"draft":         tr.N("Draft kept: take it up again whenever you like."),
	"draft-deleted": tr.N("Draft deleted."),
	"page":          tr.N("News page saved: title, text and stylesheet are served from the next request."),
	"unchanged":     tr.N("Nothing to write: the content is identical to the current one."),
	"game-links":    tr.N("Addresses saved: the game receives them after the next restart of the server; the title screen, one launch later."),
	"links":         tr.N("Links saved: they go out after the next restart of the server. The Links screen of the game keeps its downloaded table until a new version of it is published."),
	"text":          tr.N("Text saved (logged)."),
	"default":       tr.N("Text restored to its default value (logged)."),
}

type tab struct {
	Href, Label, Icon string
	Current           bool
}

func (m *module) tabs(c *webadmin.Ctx, current string) []tab {
	all := []tab{{"/pages", c.T("Page texts"), "book-open", false}, {"/news/page", c.T("News page"), "palette", false},
		{"/links", c.T("Links of the game"), "external-link", false}}
	for i := range all {
		all[i].Current = all[i].Href == current
	}
	return all
}

// page returns a page of the section, with the "News" menu active.
func (m *module) page(r *http.Request, c *webadmin.Ctx, title string, crumbs ...web.Crumb) *web.Page {
	all := append([]web.Crumb{{Label: c.T("Dashboard"), Href: "/"}, {Label: c.T("News"), Href: "/news"}}, crumbs...)
	if len(crumbs) == 0 {
		all[len(all)-1].Href = ""
	}
	p := m.mux.NewPage(r, c, title, all...)
	p.Path = "/news"
	if msg, ok := done[r.URL.Query().Get("done")]; ok {
		p.Notice = c.Text(msg)
	}
	return p
}

func (m *module) render(w http.ResponseWriter, r *http.Request, status int, name string, p *web.Page) {
	m.mux.Render(w, r, status, "news/"+name, p)
}

// messageView is a message page (overlay disabled, not found, error).
type messageView struct {
	Tabs  []tab
	Icon  string
	Title string
	Text  string
	Href  string
	Link  string
}

func (m *module) message(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v messageView) {
	p := m.page(r, c, v.Title, web.Crumb{Label: v.Title})
	p.Lead = c.T("This page cannot be shown. The reason is below, with the way back.")
	p.Data = v
	m.render(w, r, status, "message", p)
}

// fail reports an internal error, logged with the request id; a file that the forms cannot
// rewrite sends to the expert mode.
func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error) {
	var form *overlay.ErrForm
	if errors.As(err, &form) {
		m.message(w, r, c, http.StatusConflict, messageView{Tabs: m.tabs(c, ""), Icon: "file-json", Title: c.T("File to edit in expert mode"),
			Text: c.Localize(form), Href: "/overlay/edit/" + form.Path, Link: c.T("Open expert mode")})
		return
	}
	m.log.Error("news: error", "request", c.RequestID, "path", r.URL.Path, "error", err)
	m.message(w, r, c, http.StatusInternalServerError, messageView{Tabs: m.tabs(c, ""), Icon: "octagon-alert", Title: c.T("Error"),
		Text: c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID)})
}

// disabled reports that the overlay is disabled (BF_BALANCE_ROOT empty): nothing can be written.
func (m *module) disabled(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) bool {
	if m.s.Enabled() {
		return false
	}
	m.message(w, r, c, http.StatusOK, messageView{Tabs: m.tabs(c, "/news"), Icon: "layers", Title: c.T("Overlay disabled"),
		Text: c.T("BF_BALANCE_ROOT is empty: the overlay is disabled, the server reads no announcement and the admin writes none. Set BF_BALANCE_ROOT (for example ./balance) and restart the server.")})
	return true
}

func actorOf(c *webadmin.Ctx) overlay.Actor {
	return overlay.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}
}

// writeError returns the message of a rejected write, in lang ("": internal error).
func writeError(lang string, err error) string {
	var conflict *overlay.ConflictError
	var refused *overlay.RefusedError
	switch {
	case errors.As(err, &conflict):
		return tr.T(lang, "Conflict: %s changed since this page was opened (another tab, another account, an external tool). Nothing was written: review the differences with the current content, then reload the page.", strings.Join(conflict.Paths, ", "))
	case errors.As(err, &refused):
		return tr.T(lang, "Rejected by the dry-run validation: nothing was written. The details are below.")
	}
	return ""
}

// conflictPaths returns the conflicting files of a preview.
func conflictPaths(rep *overlay.Report) []string {
	var out []string
	for _, f := range rep.Files {
		if f.Conflict {
			out = append(out, f.Spec.Path)
		}
	}
	return out
}

// fieldErr is a form error, tied to its field.
type fieldErr struct {
	Field string // field id
	Msg   string
}

// errFor returns the error of the field field ("": none).
func errFor(errs []fieldErr, field string) string {
	for _, e := range errs {
		if e.Field == field {
			return e.Msg
		}
	}
	return ""
}

// fileStates returns the state of the given files (applied, waiting for restart…).
func (m *module) fileStates(r *http.Request, paths ...string) []overlay.FileState {
	var out []overlay.FileState
	for _, p := range paths {
		if st, err := m.s.State(r.Context(), p); err == nil {
			out = append(out, st)
		}
	}
	return out
}

func anyPending(files []overlay.FileState) bool {
	for _, f := range files {
		if f.State == overlay.StatePending {
			return true
		}
	}
	return false
}

func canWrite(c *webadmin.Ctx) bool { return c.Account.Can(adminauth.PermContentWrite) }

// kib returns a size in KiB, rounded up, as a message ("12 KiB", "12 Kio").
func kib(n int) i18n.Msg { return tr.M("%d KiB", (n+1023)/1024) }
