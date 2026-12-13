// Package gifts holds the "Gifts and bonuses" module of the web admin (batch W10,
// docs/web/gifts.md): gift campaigns (to everyone or to a selection of players, right away
// or at a given time, in batches of 200 players, resumed after a restart, cancellation that
// withdraws unclaimed gifts), their templates, and the server settings written through the
// overlay (internal/overlay): tuning.json, capture.json, starter.json (hot-reloaded) and
// boss_drops.json (read at startup).
//
//	GET  /gifts                                  campaigns, templates
//	GET  /gifts/new[?template=], POST          draft: gifts, target, time; player preview
//	GET  /gifts/campaigns/{id}                   a campaign: preview, progress, summary
//	GET  /gifts/campaigns/{id}/edit, POST    a draft
//	POST /gifts/campaigns/{id}/{action}          launch, schedule, draft, cancel, resume
//	GET  /gifts/settings, POST                   tuning.json
//	GET  /gifts/capture, POST                    capture.json
//	GET  /gifts/starter, POST                     starter.json
//	GET  /gifts/boss, POST                       boss_drops.json
package gifts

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
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed templates/*.html
var templatesFS embed.FS

// Config is what the module reads from the server.
type Config struct {
	Engine *web.Engine
	// Core: the campaigns (admincore), in the database.
	Core *admincore.Service
	// Overlay: the running overlay, for the settings; nil, or a disabled overlay: they are
	// not written. Read on each request (it is built after this module).
	Overlay func() *overlay.Service
	// Catalog: the running catalog (unit and item names); nil: catalog.Current.
	Catalog func() *catalog.Snapshot
	// Kick wakes the campaign scheduler (a campaign was just launched or cancelled); nil: it
	// will pick it up on its next pass.
	Kick func()
	Log  *slog.Logger
	// Now: the clock (tests); nil: time.Now.
	Now func() time.Time
}

type module struct {
	cfg  Config
	core *admincore.Service
	log  *slog.Logger
	now  func() time.Time
	mux  *webadmin.Mux
}

// Module is the "Gifts and bonuses" module, registered by cmd/bfserver/web_gifts.go.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg, core: cfg.Core, log: cfg.Log, now: cfg.Now}
	if m.log == nil {
		m.log = slog.Default()
	}
	if m.now == nil {
		m.now = time.Now
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/gifts/templates"); err != nil {
			panic("gifts module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "gifts", Group: webadmin.GroupGame, Label: tr.N("Gifts and bonuses"), Icon: "gift",
		Path: section, Order: 70, Perm: adminauth.PermView, Mount: m.mount, Domain: tr,
		Upcoming: m.upcoming} // dashboard block "Coming up", upcoming.go
}

const section = "/gifts"

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page("/gifts", adminauth.PermView, m.list)
	mux.Page("/gifts/new", adminauth.PermContentWrite, m.form)
	mux.Action("/gifts/new", adminauth.PermContentWrite, m.save)
	mux.Page("/gifts/campaigns/{id}", adminauth.PermView, m.show)
	mux.Page("/gifts/campaigns/{id}/edit", adminauth.PermContentWrite, m.form)
	mux.Action("/gifts/campaigns/{id}/edit", adminauth.PermContentWrite, m.save)
	// Cancellation withdraws gifts already distributed: sensitive mode. Starts (send,
	// schedule, resume) ask for it in act, when the campaign does not target a list of
	// named players.
	mux.Sensitive("/gifts/campaigns/{id}/cancel", adminauth.PermContentWrite, m.act)
	mux.Action("/gifts/campaigns/{id}/{action}", adminauth.PermContentWrite, m.act)
	for _, e := range editors {
		mux.Page(e.Href, adminauth.PermView, m.setting(e))
		mux.Action(e.Href, adminauth.PermContentWrite, m.saveSetting(e))
	}
}

// ---- Shared pages ------------------------------------------------------------------------

// done holds the success messages announced by ?done=<code> after a redirect.
var done = map[string]i18n.Msg{
	"draft":     tr.N("The draft is saved. Review the preview of the targeted players, then send or schedule."),
	"launched":  tr.N("The campaign is launched: the gifts go out in batches of 200 players. This page updates by itself."),
	"scheduled": tr.N("The campaign is scheduled: the server will launch it at the set time, within 30 seconds."),
	"reverted":  tr.N("The campaign is a draft again: nothing will go out without you."),
	"cancelled": tr.N("The campaign is cancelled. Gifts not yet claimed are withdrawn from the boxes; those already claimed stay."),
	"resumed":   tr.N("Sending resumes where it stopped: no player is served twice."),
	"saved":     tr.N("Written to the overlay: a version is kept and the write is recorded in the audit log."),
	"unchanged": tr.N("Nothing to write: the content is identical to the current one."),
	"default":   tr.N("The file left the overlay: the server goes back to its default values."),
}

type tab struct {
	Href  string
	Label i18n.Msg
	Icon  string
	// Current: the tab of the page.
	Current bool
}

func tabs(current string) []tab {
	all := []tab{{section, tr.N("Campaigns"), "gift", false}}
	for _, e := range editors {
		all = append(all, tab{e.Href, e.Tab, e.Icon, false})
	}
	for i := range all {
		all[i].Current = all[i].Href == current
	}
	return all
}

func (m *module) page(r *http.Request, c *webadmin.Ctx, title string, crumbs ...web.Crumb) *web.Page {
	all := append([]web.Crumb{{Label: c.T("Dashboard"), Href: "/"}, {Label: c.T("Gifts and bonuses"), Href: section}}, crumbs...)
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
	m.mux.Render(w, r, status, "gifts/"+name, p)
}

// messageView is a message page (not found, overlay disabled, error).
type messageView struct {
	Tabs  []tab
	Icon  string
	Title string
	Text  string
	Href  string
	Link  string
}

func (m *module) message(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v messageView) {
	p := m.page(r, c, v.Title)
	v.Tabs = tabs("")
	p.Data = v
	m.render(w, r, status, "message", p)
}

// fail reports an internal error, logged with the request id; a file the forms cannot
// read sends the user to expert mode.
func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error) {
	var form *overlay.ErrForm
	if errors.As(err, &form) {
		m.message(w, r, c, http.StatusConflict, messageView{Icon: "file-json", Title: c.T("File to edit in expert mode"),
			Text: c.Localize(form), Href: "/overlay/edit/" + form.Path, Link: c.T("Open expert mode")})
		return
	}
	m.log.Error("gifts: error", "request", c.RequestID, "path", r.URL.Path, "error", err)
	m.message(w, r, c, http.StatusInternalServerError, messageView{Icon: "octagon-alert", Title: c.T("Error"),
		Text: c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID)})
}

func (m *module) notFound(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	m.message(w, r, c, http.StatusNotFound, messageView{Icon: "gift", Title: c.T("Campaign not found"),
		Text: c.T("This campaign does not exist, or no longer exists."), Href: section, Link: c.T("All campaigns")})
}

func (m *module) catalog() *catalog.Snapshot {
	if m.cfg.Catalog != nil {
		if s := m.cfg.Catalog(); s != nil {
			return s
		}
	}
	return catalog.Current()
}

// nameOf returns the name of a unit ("unit"), an item ("item") or a mission ("mission")
// from the catalog; "" for an unknown or unreadable id.
func (m *module) nameOf(kind, id string) string {
	cat := m.catalog()
	n, err := strconv.ParseInt(id, 10, 32)
	if err != nil || cat == nil {
		return ""
	}
	switch kind {
	case "unit":
		if u, ok := cat.Unit(int32(n)); ok {
			return u.Name
		}
	case "item":
		if it, ok := cat.Item(int32(n)); ok {
			return it.Name
		}
	case "mission":
		if mi, ok := cat.Mission(int32(n)); ok {
			return cat.MissionName(mi.ID)
		}
	}
	return ""
}

func (m *module) kick() {
	if m.cfg.Kick != nil {
		m.cfg.Kick()
	}
}

func actorOf(c *webadmin.Ctx) admincore.Actor {
	return admincore.AdminActor(c.Account.ID, c.Account.Login, c.IP)
}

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

// statusOf returns 422 when the form carries errors.
func statusOf(errs errList) int {
	if len(errs) > 0 {
		return http.StatusUnprocessableEntity
	}
	return http.StatusOK
}

// picked returns the id chosen by an entity picker (hidden field filled by the script),
// or typed in the visible field (without script).
func picked(r *http.Request, name string) string {
	if v := strings.TrimSpace(r.PostFormValue(name)); v != "" {
		return v
	}
	return strings.TrimSpace(r.PostFormValue(name + "_text"))
}

// wholeNumber parses a non-negative integer as typed ("": 0, ok); thin and non-breaking
// thousands spaces are tolerated.
func wholeNumber(text string) (int64, bool) {
	text = strings.NewReplacer(" ", "", " ", "", " ", "").Replace(strings.TrimSpace(text))
	if text == "" {
		return 0, true
	}
	n, err := strconv.ParseInt(text, 10, 64)
	return n, err == nil && n >= 0
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
