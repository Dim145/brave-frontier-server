// Package shop holds the "Shop" module of the web admin (batch B2, docs/web/shop.md § 11):
// offers and their categories, statistics, the purchase log (CSV export, refund) and the prices
// of the native expansions (define_mst, through the overlay). Writes go through the
// internal/shop service (transaction, game lock, audit in the same transaction); native prices
// through the overlay (internal/overlay: dry-run validation, version, audit). Without script:
// the confirmations (data-confirm) and the entity selectors are only enhancements.
//
//	GET  /shop                                 the shop in its order, ?filter=on-sale|soon|problems|…
//	GET  /shop/new, POST                       a new offer: ?model=, ?from=<id>, ?dates=weekend|week|month, ?category= (sell.go)
//	GET  /shop/offers/{id}                     an offer: sentence, player's page, checks, figures, latest purchases
//	GET  /shop/offers/{id}/edit, POST          modification (version + 1; a stale version is rejected)
//	POST /shop/offers/{id}/order               one place up or down (direction=up|down); same for /shop/categories/{id}/order
//	POST /shop/offers/{id}/{action}            activate, suspend, archive, duplicate
//	GET  /shop/categories, POST                sections (categories); creation
//	GET  /shop/categories/{id}, POST           a section; modification
//	POST /shop/categories/{id}/{state}         activate, draft, archive
//	GET  /shop/purchases                       purchases as sentences, filters
//	GET  /shop/purchases/export                CSV export (players.export, sensitive mode)
//	GET  /shop/purchases/{id}                  a purchase: what a refund would do
//	POST /shop/purchases/{id}/refund           refund (players.write, sensitive mode)
//	GET  /shop/statistics                      per day and per offer
//	GET  /shop/expansions, POST                native prices of Unit+, Item+, Friend+… (overlay)
package shop

import (
	"embed"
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
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	shopsvc "bfserver/internal/shop"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed templates/*.html
var templatesFS embed.FS

// Config is what the module reads from the server.
type Config struct {
	Engine *web.Engine
	// Shop is the shop service (cmd/bfserver/shop.go: shopService).
	Shop *shopsvc.Service
	// Core provides a player's gifts (state of a purchase's gifts).
	Core *admincore.Service
	// Overlay is the live overlay, for native prices; nil, or a disabled overlay: they are not
	// written. Read on each request (it is built after this module).
	Overlay func() *overlay.Service
	// Catalog is the live catalog (names of units and items); nil: catalog.Current.
	Catalog func() *catalog.Snapshot
	// HasContent reports whether a file is under content/ (pictures); nil: none is shown.
	HasContent func(rel string) bool
	// Diag reviews the offers (price, dates, missing content); nil: no opinion.
	Diag *diag.Service
	Log  *slog.Logger
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
}

type module struct {
	cfg  Config
	shop *shopsvc.Service
	core *admincore.Service
	log  *slog.Logger
	now  func() time.Time
	mux  *webadmin.Mux
}

// Module returns the "Shop" module, registered by cmd/bfserver/web_shop.go.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg, shop: cfg.Shop, core: cfg.Core, log: cfg.Log, now: cfg.Now}
	if m.log == nil {
		m.log = slog.Default()
	}
	if m.now == nil {
		m.now = time.Now
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/shop/templates"); err != nil {
			panic("shop module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "shop", Group: webadmin.GroupGame, Label: tr.N("Shop"), Icon: "gem",
		Path: section, Order: 75, Perm: adminauth.PermView, Mount: m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskEconomy, Order: 10}}}
}

const section = "/shop"

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page("/shop", adminauth.PermView, m.list)
	mux.Page("/shop/sell.js", adminauth.PermView, m.script)
	mux.Page("/shop/new", adminauth.PermContentWrite, m.form)
	mux.Action("/shop/new", adminauth.PermContentWrite, m.save)
	mux.Page("/shop/offers/{id}", adminauth.PermView, m.show)
	mux.Page("/shop/offers/{id}/edit", adminauth.PermContentWrite, m.form)
	mux.Action("/shop/offers/{id}/edit", adminauth.PermContentWrite, m.save)
	mux.Action("/shop/offers/{id}/order", adminauth.PermContentWrite, m.order("offer"))
	mux.Action("/shop/offers/{id}/{action}", adminauth.PermContentWrite, m.act)
	mux.Page("/shop/categories", adminauth.PermView, m.categories)
	mux.Action("/shop/categories", adminauth.PermContentWrite, m.saveCategory)
	mux.Page("/shop/categories/{id}", adminauth.PermView, m.category)
	mux.Action("/shop/categories/{id}", adminauth.PermContentWrite, m.saveCategory)
	mux.Action("/shop/categories/{id}/order", adminauth.PermContentWrite, m.order("category"))
	mux.Action("/shop/categories/{id}/{state}", adminauth.PermContentWrite, m.categoryState)
	mux.Page("/shop/purchases", adminauth.PermView, m.purchases)
	mux.Page("/shop/purchases/export", adminauth.PermPlayersExport, m.export)
	mux.Page("/shop/purchases/{id}", adminauth.PermView, m.purchase)
	// The refund touches a player (gifts removed, costs given back): players.write and the
	// password re-entered less than 10 minutes ago (batch W14).
	mux.Sensitive("/shop/purchases/{id}/refund", adminauth.PermPlayersWrite, m.refund)
	mux.Page("/shop/statistics", adminauth.PermView, m.stats)
	mux.Page("/shop/expansions", adminauth.PermView, m.prices)
	mux.Action("/shop/expansions", adminauth.PermContentWrite, m.savePrices)
}

// ---- Shared pages -------------------------------------------------------------------------

// done holds the success messages announced by ?done=<code> after a redirect.
var done = map[string]i18n.Msg{
	"draft":      tr.N("The draft is saved. Nobody sees it yet."),
	"modified":   tr.N("The offer is saved. The past purchases do not change."),
	"active":     tr.N("The offer is on sale."),
	"suspended":  tr.N("The offer is paused: it no longer sells. You can put it back on sale."),
	"archive":    tr.N("The offer is archived, for good. Copy it to sell it again."),
	"duplicated": tr.N("The copy is a draft. Read it, then put it on sale."),
	"order":      tr.N("The order has changed. Players see it when they next open the shop."),
	"category":   tr.N("The section is saved."),
	"cat-state":  tr.N("The state of the section has changed."),
	"refunded":   tr.N("The purchase is refunded."),
	"unchanged":  tr.N("Nothing to save: these are already the current prices."),
}

type tab struct {
	Href    string
	Label   i18n.Msg
	Icon    string
	Current bool
}

func tabs(current string) []tab {
	all := []tab{
		{section, tr.N("The shop##tab"), "gem", false},
		{"/shop/categories", tr.N("Sections"), "list-ordered", false},
		{"/shop/purchases", tr.N("Purchases"), "history", false},
		{"/shop/statistics", tr.N("Statistics"), "activity", false},
		{"/shop/expansions", tr.N("Slots and energy"), "layers", false},
	}
	for i := range all {
		all[i].Current = all[i].Href == current
	}
	return all
}

func (m *module) page(r *http.Request, c *webadmin.Ctx, title string, crumbs ...web.Crumb) *web.Page {
	all := append([]web.Crumb{{Label: c.T("Dashboard"), Href: "/"}, {Label: c.T("Shop"), Href: section}}, crumbs...)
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
	m.mux.Render(w, r, status, "shop/"+name, p)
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
	p := m.page(r, c, v.Title, web.Crumb{Label: v.Title})
	p.Lead = c.T("This page cannot be shown. The reason is below, with the way back.")
	v.Tabs = tabs("")
	p.Data = v
	m.render(w, r, status, "message", p)
}

// fail renders an internal error, logged with the request id.
func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error) {
	if v, ok := c.NoGameFile(err); ok {
		m.message(w, r, c, webadmin.NoGameFileStatus(r), messageView{Icon: v.Icon, Title: v.Title, Text: v.Text, Href: v.Href, Link: v.Link})
		return
	}
	m.log.Error("shop: error", "request", c.RequestID, "path", r.URL.Path, "error", err)
	m.message(w, r, c, http.StatusInternalServerError, messageView{Icon: "octagon-alert", Title: c.T("Error"),
		Text: c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID)})
}

func (m *module) notFound(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, what string) {
	v := messageView{Icon: "gem", Title: c.T("Offer not found"), Text: c.T("This offer does not exist."), Href: section, Link: c.T("All offers")}
	switch what {
	case "category":
		v = messageView{Icon: "list-ordered", Title: c.T("Section not found"), Text: c.T("This section does not exist."), Href: "/shop/categories", Link: c.T("All sections")}
	case "purchase":
		v = messageView{Icon: "history", Title: c.T("Purchase not found"), Text: c.T("This purchase does not exist."), Href: "/shop/purchases", Link: c.T("All purchases")}
	case "page":
		v = messageView{Icon: "circle-x", Title: c.T("Page not found"), Text: c.T("This action does not exist."), Href: section, Link: c.T("The shop")}
	}
	m.message(w, r, c, http.StatusNotFound, v)
}

func (m *module) catalog() *catalog.Snapshot {
	if m.cfg.Catalog != nil {
		if s := m.cfg.Catalog(); s != nil {
			return s
		}
	}
	return catalog.Current()
}

func actorOf(c *webadmin.Ctx) admincore.Actor {
	return admincore.AdminActor(c.Account.ID, c.Account.Login, c.IP)
}

// pathID returns the numeric id of the route; false: 404 already rendered.
func (m *module) pathID(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, what string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		m.notFound(w, r, c, what)
		return 0, false
	}
	return id, true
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

// wholeNumber parses an entered positive or zero integer ("": 0, ok); thin and non-breaking
// thousands spaces tolerated.
func wholeNumber(text string) (int64, bool) {
	text = strings.NewReplacer(" ", "", " ", "", " ", "").Replace(strings.TrimSpace(text))
	if text == "" {
		return 0, true
	}
	n, err := strconv.ParseInt(text, 10, 64)
	return n, err == nil && n >= 0
}

// signedNumber parses an integer, negative allowed ("": 0, ok).
func signedNumber(text string) (int64, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, true
	}
	n, err := strconv.ParseInt(text, 10, 64)
	return n, err == nil
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// show formats a number for a field, empty for 0.
func show(n int64) string {
	if n == 0 {
		return ""
	}
	return itoa(n)
}

// ---- Server time --------------------------------------------------------------------------

// localLayout is the format of a datetime-local field, entered in server time (TZ time zone).
const localLayout = "2006-01-02T15:04"

// zoneLocal returns the unix instant for a datetime-local field ("": empty).
func zoneLocal(unix int64) string {
	if unix == 0 {
		return ""
	}
	return web.InZone(unix).Format(localLayout)
}

// parseZone returns the instant of an entered server time ("2026-11-14T20:00"); an hour that
// repeats or is missing at a clock change is read as time.Date reads it.
func parseZone(text string) (int64, bool) {
	wall, err := time.ParseInLocation(localLayout, strings.TrimSpace(text), gme.LocalZone())
	if err != nil {
		if wall, err = time.ParseInLocation("2006-01-02T15:04:05", strings.TrimSpace(text), gme.LocalZone()); err != nil {
			return 0, false
		}
	}
	return wall.Unix(), true
}

// zoneDay returns the start (midnight, server time zone) of the entered day "YYYY-MM-DD".
func zoneDay(text string) (int64, bool) {
	day, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(text), time.UTC)
	if err != nil {
		return 0, false
	}
	return gme.GameDayStart(gme.GameDayDate(day.Year(), day.Month(), day.Day())), true
}
