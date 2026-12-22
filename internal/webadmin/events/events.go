// Package events holds the "Events" and "Login" modules of the web admin (batch W8,
// docs/web/events.md): the rotation of featured events (pool order = calendar, upcoming
// weeks that change, creation of an event), the Bazaar (offers added, replaced, removed),
// the login calendar (days and prizes, displayed window, icons), a player's cell (write
// audited by admincore), their tokens and purchases, read-only. The contents go through the
// overlay (internal/overlay): dry-run validation, differences, effects, atomic write,
// version and audit; they are read at startup, the game serves them after a restart.
//
//	GET  /events, POST               event of a week (?week=, folder.go); rotation: weeks, pool, settings
//	GET  /events/swap?a=&b=, POST    exchange of two weeks
//	GET  /events/event/{n}, POST an event of the pool (n: its place, or "new")
//	GET  /events/bazaar, POST         permanent Bazaar: offers, one offer, removal
//	GET  /events/player?q=           a player's tokens and purchases (read-only)
//	GET  /events/players/{id}
//	GET  /login-calendar, POST                login calendar: days and prizes
//	GET  /login-calendar/campaign, POST       displayed window, banner, day icons
//	GET  /login-calendar/player?q=            a player's cell
//	GET  /login-calendar/players/{id}, POST
package events

import (
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed templates/*.html
var templatesFS embed.FS

// Config is what the modules read from the server.
type Config struct {
	Engine  *web.Engine
	Service *overlay.Service
	// Core runs the operations on players (calendar cell, tokens, purchases).
	Core *admincore.Service
	// Catalog returns the catalog in service; nil: catalog.Current.
	Catalog func() *catalog.Snapshot
	// HasContent reports whether content/<rel> exists; nil: images are not checked.
	HasContent func(rel string) bool
	// Elgifs returns the known Elgif skills (extra_passive_skill_mst); nil: only the dry-run
	// validation judges them.
	Elgifs func() map[int32]bool
	// Diag checks the event of a week and prepares the exchange of two (folder.go), and reviews the
	// login calendar; nil: the pages do without. Banners is the picture of each Vortex dungeon.
	Diag    *diag.Service
	Banners func() map[int32]string
	Log     *slog.Logger
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
}

type module struct {
	cfg  Config
	s    *overlay.Service
	core *admincore.Service
	log  *slog.Logger
	now  func() time.Time
	mux  *webadmin.Mux
}

// Modules returns the "Events" and "Login" modules, registered by
// cmd/bfserver/web_events.go (two menu entries, a single set of templates).
func Modules(cfg Config) (eventsModule, loginModule webadmin.Module) {
	m := &module{cfg: cfg, s: cfg.Service, core: cfg.Core, log: cfg.Log, now: cfg.Now}
	if m.log == nil {
		m.log = slog.Default()
	}
	if m.now == nil {
		m.now = time.Now
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/events/templates"); err != nil {
			panic("events module: " + err.Error())
		}
	}
	eventsModule = webadmin.Module{ID: "events", Group: webadmin.GroupGame, Label: tr.N("Events"), Icon: "party-popper",
		Path: "/events", Order: 40, Perm: adminauth.PermView, Mount: m.mountEvents, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskSchedule, Order: 30, Guide: "events"}}}
	loginModule = webadmin.Module{ID: "login-calendar", Group: webadmin.GroupGame, Label: tr.N("Login"), Icon: "calendar-check",
		Path: "/login-calendar", Order: 50, Perm: adminauth.PermView, Mount: m.mountLogin, Domain: tr,
		Tasks:    []webadmin.TaskEntry{{Group: webadmin.TaskSchedule, Order: 70, Label: tr.N("Login calendar"), Guide: "events"}},
		Upcoming: m.upcomingLogin} // dashboard block "Coming up", upcoming.go
	return eventsModule, loginModule
}

func (m *module) mountEvents(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page("/events", adminauth.PermView, m.rotation)
	mux.Action("/events", adminauth.PermContentWrite, m.saveRotation)
	mux.Page("/events/swap", adminauth.PermContentWrite, m.swap)
	mux.Action("/events/swap", adminauth.PermContentWrite, m.saveSwap)
	mux.Page("/events/event/{n}", adminauth.PermView, m.event)
	mux.Action("/events/event/{n}", adminauth.PermContentWrite, m.saveEvent)
	mux.Page("/events/bazaar", adminauth.PermView, m.bazaar)
	mux.Action("/events/bazaar", adminauth.PermContentWrite, m.saveBazaar)
	mux.Page("/events/player", adminauth.PermView, m.findPlayer)
	mux.Page("/events/players/{id}", adminauth.PermView, m.playerEvents)
}

func (m *module) mountLogin(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page("/login-calendar", adminauth.PermView, m.calendar)
	mux.Action("/login-calendar", adminauth.PermContentWrite, m.saveCalendar)
	mux.Page("/login-calendar/campaign", adminauth.PermView, m.campaign)
	mux.Action("/login-calendar/campaign", adminauth.PermContentWrite, m.saveCampaign)
	mux.Page("/login-calendar/player", adminauth.PermView, m.findPlayer)
	mux.Page("/login-calendar/players/{id}", adminauth.PermView, m.playerCell)
	mux.Action("/login-calendar/players/{id}", adminauth.PermPlayersWrite, m.savePlayerCell)
}

// ---- Shared pages ------------------------------------------------------------------------

// done holds the success messages announced by ?done=<code> after a redirect.
var done = map[string]i18n.Msg{
	"saved":     tr.N("Saved in the overlay: a version is kept and the write is logged. The game will serve it after the next restart of the server."),
	"unchanged": tr.N("Nothing to write: the content is identical to the current one."),
	"image":     tr.N("The override is removed: the game will take the data of the image again at the next startup."),
	"cell":      tr.N("The player's cell is saved and logged. The client shows it at its next launch."),
}

type tab struct {
	Href  string
	Label i18n.Msg
	Icon  string
	// Current: the tab of the page.
	Current bool
}

const (
	sectionEvents = "/events"
	sectionLogin  = "/login-calendar"
)

func tabs(section, current string) []tab {
	all := []tab{{"/events", tr.N("Event of the week"), "party-popper", false}, {"/events/bazaar", tr.N("Bazaar"), "gem", false},
		{"/events/player", tr.N("A player's purchases"), "users", false}}
	if section == sectionLogin {
		all = []tab{{"/login-calendar", tr.N("Calendar"), "calendar-check", false}, {"/login-calendar/campaign", tr.N("Window and icons"), "image", false},
			{"/login-calendar/player", tr.N("A player's cell"), "users", false}}
	}
	for i := range all {
		all[i].Current = all[i].Href == current
	}
	return all
}

// page returns a page of one of the two sections, with its menu entry active.
func (m *module) page(r *http.Request, c *webadmin.Ctx, section, title string, crumbs ...web.Crumb) *web.Page {
	root := web.Crumb{Label: c.T("Events"), Href: sectionEvents}
	if section == sectionLogin {
		root = web.Crumb{Label: c.T("Login"), Href: sectionLogin}
	}
	all := append([]web.Crumb{{Label: c.T("Dashboard"), Href: "/"}, root}, crumbs...)
	if len(crumbs) == 0 {
		all[len(all)-1].Href = ""
	}
	p := m.mux.NewPage(r, c, title, all...)
	p.Path = section
	if msg, ok := done[r.URL.Query().Get("done")]; ok {
		p.Notice = c.Text(msg)
	}
	return p
}

func (m *module) render(w http.ResponseWriter, r *http.Request, status int, name string, p *web.Page) {
	m.mux.Render(w, r, status, "events/"+name, p)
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

func (m *module) message(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, section string, status int, v messageView) {
	p := m.page(r, c, section, v.Title)
	p.Lead = c.T("There is nothing to show here for now: the reason is just below.")
	v.Tabs = tabs(section, "")
	p.Data = v
	m.render(w, r, status, "message", p)
}

// fail renders an internal error, logged with the request id; a file the forms cannot read
// sends to expert mode.
func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, section string, err error) {
	var form *overlay.ErrForm
	if errors.As(err, &form) {
		m.message(w, r, c, section, http.StatusConflict, messageView{Icon: "file-json", Title: c.T("File to edit in expert mode"),
			Text: c.Localize(form), Href: "/overlay/edit/" + form.Path, Link: c.T("Open expert mode")})
		return
	}
	if v, ok := c.NoGameFile(err); ok {
		m.message(w, r, c, section, webadmin.NoGameFileStatus(r), messageView{Icon: v.Icon, Title: v.Title, Text: v.Text, Href: v.Href, Link: v.Link})
		return
	}
	m.log.Error("events: error", "request", c.RequestID, "path", r.URL.Path, "error", err)
	m.message(w, r, c, section, http.StatusInternalServerError, messageView{Icon: "octagon-alert", Title: c.T("Error"),
		Text: c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID)})
}

// disabled reports whether the overlay is disabled (BF_BALANCE_ROOT empty): nothing can be
// written.
func (m *module) disabled(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, section string) bool {
	if m.s.Enabled() {
		return false
	}
	m.message(w, r, c, section, http.StatusOK, messageView{Icon: "layers", Title: c.T("Overlay disabled"),
		Text: c.T("BF_BALANCE_ROOT is empty: the balance overlay is disabled, the server reads no override and the admin writes none. Set BF_BALANCE_ROOT (for example ./balance) and restart the server.")})
	return true
}

func (m *module) catalog() *catalog.Snapshot {
	if m.cfg.Catalog != nil {
		if s := m.cfg.Catalog(); s != nil {
			return s
		}
	}
	return catalog.Current()
}

// has reports whether content/<rel> really exists. True when nothing tells.
func (m *module) has(rel string) bool {
	if rel == "" || strings.Contains(rel, "..") || strings.ContainsAny(rel, "\\\x00") {
		return false
	}
	return m.cfg.HasContent == nil || m.cfg.HasContent(strings.TrimPrefix(rel, "/"))
}

// thumb returns the thumbnail if it exists in the content ("" otherwise).
func (m *module) thumb(rel string) string {
	if rel != "" && m.cfg.HasContent != nil && m.cfg.HasContent(rel) {
		return rel
	}
	return ""
}

func actorOf(c *webadmin.Ctx) overlay.Actor {
	return overlay.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}
}

// writeError returns the message of a rejected write, in the language of the request ("":
// internal error).
func writeError(c *webadmin.Ctx, err error) string {
	var conflict *overlay.ConflictError
	var refused *overlay.RefusedError
	switch {
	case errors.As(err, &conflict):
		return c.T("Conflict: %s changed since this page was opened (other tab, other account, external tool). Nothing was written: read the differences with the current content again, then reload the page.", strings.Join(conflict.Paths, ", "))
	case errors.As(err, &refused):
		return c.T("Rejected by the dry-run validation: nothing was written. The details are below, file by file.")
	}
	return ""
}

// staleMsg is the problem of a form whose file changed since the page was opened.
func staleMsg(c *webadmin.Ctx) string {
	return c.T("The file changed since this page was opened (other tab, other account, external tool): the draft is abandoned, the page shows the current content.")
}

// foldAbove: beyond this number of lines, a list is in a fold (<details>) closed when the
// page opens, so that it stays short on a phone; the fold opens by itself when an error or
// the current action targets it. weekDays: the login calendar days go by week, one fold per
// week beyond the first.
const (
	foldAbove = 8
	weekDays  = 7
)

// fieldErr is a form error, tied to its field.
type fieldErr struct {
	Field string // field id
	Msg   string
}

type errList []fieldErr

func (l *errList) add(field, msg string) { *l = append(*l, fieldErr{field, msg}) }

// For returns the error of field field ("": none).
func (l errList) For(field string) string {
	for _, e := range l {
		if e.Field == field {
			return e.Msg
		}
	}
	return ""
}

// hasPrefix reports whether an error concerns a field whose id starts this way.
func (l errList) hasPrefix(prefixes ...string) bool {
	for _, e := range l {
		for _, p := range prefixes {
			if strings.HasPrefix(e.Field, p) {
				return true
			}
		}
	}
	return false
}

// fileView is the state of a file, its path split into directory and name (a long path
// wraps after the directory on a small screen).
type fileView struct {
	overlay.FileState
	Dir, Name string
}

// fileStates returns the state of the given files (applied, pending restart…).
func (m *module) fileStates(r *http.Request, paths ...string) (out []fileView, pending bool) {
	for _, p := range paths {
		if st, err := m.s.State(r.Context(), p); err == nil {
			i := strings.LastIndex(p, "/") + 1
			out = append(out, fileView{FileState: st, Dir: p[:i], Name: p[i:]})
			pending = pending || st.State == overlay.StatePending
		}
	}
	return out, pending
}

// commit validates as a dry run (write false) or writes the changes; it returns the report,
// the message of a rejection and the success code ("saved", "unchanged"). The audit
// summary is stored language-neutral (i18n.Encode).
func (m *module) commit(r *http.Request, c *webadmin.Ctx, write bool, summary i18n.Msg, changes []overlay.Change) (rep *overlay.Report, problem, code string, err error) {
	if !write {
		rep, err = m.s.Validate(r.Context(), changes)
		return rep, "", "", err
	}
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(summary), changes)
	if err != nil {
		if msg := writeError(c, err); msg != "" {
			return rep, msg, "", nil
		}
		return rep, "", "", err
	}
	if len(results) == 0 {
		return rep, "", "unchanged", nil
	}
	return rep, "", "saved", nil
}

func atoi32(s string) (int32, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32)
	return int32(n), err == nil
}

// weekLabel returns "W+2 · 17 Nov" ("S+2 · 17/11" in French): the Monday, server time zone.
func weekLabel(c *webadmin.Ctx, offset, start int64) string {
	day := i18n.DayMonth(web.InZone(start))
	switch {
	case offset < 0:
		return c.T("W−%d · %s", -offset, day)
	case offset > 0:
		return c.T("W+%d · %s", offset, day)
	}
	return c.T("W0 · %s", day)
}

// statusOf returns 422 when the form carries errors.
func statusOf(errs errList) int {
	if len(errs) > 0 {
		return http.StatusUnprocessableEntity
	}
	return http.StatusOK
}

func webCrumb(label string) web.Crumb { return web.Crumb{Label: label} }
