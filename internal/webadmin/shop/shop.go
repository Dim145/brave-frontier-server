// Package shop holds the "Shop" module of the web admin (batch B2, docs/web/shop.md § 11):
// offers and their categories, statistics, the purchase log (CSV export, refund) and the prices
// of the native expansions (define_mst, through the overlay). Writes go through the
// internal/shop service (transaction, game lock, audit in the same transaction); native prices
// through the overlay (internal/overlay: dry-run validation, version, audit). Without script:
// the confirmations (data-confirm) and the entity selectors are only enhancements.
//
//	GET  /shop                                  offers: state, channels, category, period, cost, sales, stock; filters
//	GET  /shop/new, POST                   draft; "Validate as a dry run": preview and problems, nothing written
//	GET  /shop/offers/{id}                      detail: content, cost, periods, statistics, sales per day, latest purchases
//	GET  /shop/offers/{id}/edit, POST       modification (version + 1; a stale version is rejected)
//	POST /shop/offers/{id}/{action}             activate, suspend, archive, duplicate
//	GET  /shop/categories, POST                 categories; creation
//	GET  /shop/categories/{id}, POST            a category; modification
//	POST /shop/categories/{id}/{state}           activate, draft, archive
//	GET  /shop/purchases                           purchase log, filters
//	GET  /shop/purchases/export                    CSV export (joueurs.exporter)
//	GET  /shop/purchases/{id}                      a purchase: cost, content, gifts
//	POST /shop/purchases/{id}/refund           refund (joueurs.ecrire, sensitive mode)
//	GET  /shop/statistics                     per day and per offer
//	GET  /shop/expansions, POST            native prices of Unit+, Item+, Friend+… (overlay)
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
	Log     *slog.Logger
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
		Path: section, Order: 75, Perm: adminauth.PermView, Mount: m.mount, Domain: tr}
}

const section = "/shop"

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page("/shop", adminauth.PermView, m.list)
	mux.Page("/shop/new", adminauth.PermContentWrite, m.form)
	mux.Action("/shop/new", adminauth.PermContentWrite, m.save)
	mux.Page("/shop/offers/{id}", adminauth.PermView, m.show)
	mux.Page("/shop/offers/{id}/edit", adminauth.PermContentWrite, m.form)
	mux.Action("/shop/offers/{id}/edit", adminauth.PermContentWrite, m.save)
	mux.Action("/shop/offers/{id}/{action}", adminauth.PermContentWrite, m.act)
	mux.Page("/shop/categories", adminauth.PermView, m.categories)
	mux.Action("/shop/categories", adminauth.PermContentWrite, m.saveCategory)
	mux.Page("/shop/categories/{id}", adminauth.PermView, m.category)
	mux.Action("/shop/categories/{id}", adminauth.PermContentWrite, m.saveCategory)
	mux.Action("/shop/categories/{id}/{state}", adminauth.PermContentWrite, m.categoryState)
	mux.Page("/shop/purchases", adminauth.PermView, m.purchases)
	mux.Page("/shop/purchases/export", adminauth.PermPlayersExport, m.export)
	mux.Page("/shop/purchases/{id}", adminauth.PermView, m.purchase)
	// The refund touches a player (gifts removed, costs given back): joueurs.ecrire and the
	// password re-entered less than 10 minutes ago (batch W14).
	mux.Sensitive("/shop/purchases/{id}/refund", adminauth.PermPlayersWrite, m.refund)
	mux.Page("/shop/statistics", adminauth.PermView, m.stats)
	mux.Page("/shop/expansions", adminauth.PermView, m.prices)
	mux.Action("/shop/expansions", adminauth.PermContentWrite, m.savePrices)
}

// ---- Shared pages -------------------------------------------------------------------------

// done holds the success messages announced by ?done=<code> after a redirect.
var done = map[string]i18n.Msg{
	"draft":      tr.N("The draft is saved. Nothing is on sale: activate it when it is ready."),
	"modified":   tr.N("The offer is saved (new version). A confirmation page open on the previous version will reject the purchase."),
	"active":     tr.N("The offer is on sale, on its channels and during its periods."),
	"suspended":  tr.N("The offer is paused: it no longer sells. You can activate it again."),
	"archive":    tr.N("The offer is archived: this is final. Duplicate it to sell it again."),
	"duplicated": tr.N("Copy created as a draft (sales at zero, version 1). Review it, then activate it."),
	"category":   tr.N("The category is saved."),
	"cat-state":  tr.N("The state of the category has changed."),
	"refunded":   tr.N("The purchase is refunded: its unclaimed gifts are removed, the costs go back to the player as gifts, the stock and the player's limit are given back."),
	"saved":      tr.N("Written to the overlay: a version is kept and the write is logged. The client will see the prices at the next server startup."),
	"unchanged":  tr.N("Nothing to write: the prices are the same as the current ones."),
	"image":      tr.N("The price override is removed: at the next startup, the prices of the image come back."),
}

type tab struct {
	Href    string
	Label   i18n.Msg
	Icon    string
	Current bool
}

func tabs(current string) []tab {
	all := []tab{
		{section, tr.N("Offers"), "gem", false},
		{"/shop/categories", tr.N("Categories"), "list-ordered", false},
		{"/shop/purchases", tr.N("Purchases"), "history", false},
		{"/shop/statistics", tr.N("Statistics"), "activity", false},
		{"/shop/expansions", tr.N("Native expansions"), "layers", false},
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
	v.Tabs = tabs("")
	p.Data = v
	m.render(w, r, status, "message", p)
}

// fail renders an internal error, logged with the request id.
func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error) {
	m.log.Error("shop: error", "request", c.RequestID, "path", r.URL.Path, "error", err)
	m.message(w, r, c, http.StatusInternalServerError, messageView{Icon: "octagon-alert", Title: c.T("Error"),
		Text: c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID)})
}

func (m *module) notFound(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, what string) {
	v := messageView{Icon: "gem", Title: c.T("Offer not found"), Text: c.T("This offer does not exist."), Href: section, Link: c.T("All offers")}
	switch what {
	case "category":
		v = messageView{Icon: "list-ordered", Title: c.T("Category not found"), Text: c.T("This category does not exist."), Href: "/shop/categories", Link: c.T("All categories")}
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

// picked returns the id chosen by an entity selector (hidden field filled by the script), or
// entered in the visible field (without script).
func picked(r *http.Request, name string) string {
	if v := strings.TrimSpace(r.PostFormValue(name)); v != "" {
		return v
	}
	return strings.TrimSpace(r.PostFormValue(name + "_text"))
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

// zoneText returns "14/11/2026 à 20:00 CET" or "14 Nov 2026, 20:00 CET" (server time, in the
// language lang); a dash for 0.
func zoneText(lang string, unix int64) string {
	if unix == 0 {
		return "—"
	}
	return shopsvc.FormatDate(lang, unix)
}
