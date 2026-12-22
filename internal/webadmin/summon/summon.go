// Package summon is the "Gates" module of the web admin (batch W7, docs/web/gates.md): the
// week's rail as the player sees it, the summon gates (name and price from gacha_mst, visuals,
// texts and weighted pool from gacha.json, rates per unit and per rarity recomputed live,
// regenerated rates text), the creation of a gate and its place (tile or rotation pool), the
// tiles of the static rail, the weekly rotation and its weeks, the tickets, the import and
// export of a gate. Every write goes through the overlay (internal/overlay): dry-run
// validation, differences, effects, atomic write, version and audit. These files are read at
// startup: the game serves them after a restart (controlled restart of batch W3).
//
//	GET  /gates                      rails of this week and the next, gates by state (?tab=, ?view=table)
//	GET  /gates/{id}, POST           a gate: check, regenerate the rates, write, revert to the image
//	POST /gates/{id}/pool            the pool by intentions: featured units, share per rarity
//	GET  /gates/{id}/weights, POST   the weights of the pool, line by line and page by page
//	GET  /gates/new, POST            create a gate, step by step (create.go)
//	GET  /gates/{id}/created         the receipt of a creation
//	GET  /gates/{id}/export          a gate as JSON (row, record, tiles)
//	GET  /gates/import, POST         import a gate (merge by key), preview
//	POST /gates/import/apply     apply the import (single-use token)
//	GET  /gates/import/done      what was imported, and the versions before it
//	GET  /gates/tiles, POST         tiles of the static rail (gacha_category_mst)
//	POST /gates/images               add a tile image (upload.go)
//	GET  /gates/tickets, POST        summon tickets (summon_ticket_v2_mst), selectors
//	GET  /rotation                      the board of the coming weeks (board.go)
//	GET  /rotation/plan, POST           a guided change, read back, then written
//	POST /rotation/undo                 undo it (single-use token)
//	GET  /rotation/pool, POST /rotation the whole ordered pool and the settings
//	GET  /rotation/export               the rotation (whole file, forge format)
//	GET  /gates/editor.js, pool.js  the live rates scripts (weights, intentions)
package summon

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/archive"
	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed templates/*.html
var templatesFS embed.FS

//go:embed editor.js
var editorJS []byte

//go:embed pool.js
var poolJS []byte

// Config is what the module reads from the server.
type Config struct {
	Engine  *web.Engine
	Service *overlay.Service
	// Catalog is the live catalog (units, names); nil: catalog.Current.
	Catalog func() *catalog.Snapshot
	// HasContent reports whether content/<rel> exists; nil: no image is shown.
	HasContent func(rel string) bool
	// Published reports whether content/<rel> is published by the content workshop (served at the
	// next startup). A ticket's icon can come from it. nil: no.
	Published func(rel string) bool
	// TileBand measures a tile image (intended deviation E60): the row where its frame starts
	// and the transparent rows its padded variant adds when it is the first tile; ok false for
	// an image the server cannot read. nil: not shown.
	TileBand func(img string) (frame, missing int, ok bool)
	// Diag gives the publication checklist of the gates (internal/diag); nil: not shown.
	Diag *diag.Service
	// InService reports whether the server in service already has gate id, so that players can
	// see it without a restart; nil: the archive of the server.
	InService func(id uint32) bool
	// SaveImage stores a new tile image, content/gacha/<name>, served at the next startup
	// (Published reports it until then); nil: no upload.
	SaveImage func(name string, data []byte) error
	Log       *slog.Logger
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
}

type module struct {
	cfg     Config
	s       *overlay.Service
	log     *slog.Logger
	now     func() time.Time
	mux     *webadmin.Mux
	pending *pendingStore
	jsURL   string
	// poolJSURL is the script of the pool by intentions.
	poolJSURL string
}

// Module returns the "Gates" module, registered by cmd/bfserver/web_summon.go.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg, s: cfg.Service, log: cfg.Log, now: cfg.Now}
	if m.log == nil {
		m.log = slog.Default()
	}
	if m.now == nil {
		m.now = time.Now
	}
	m.pending = newPendingStore(m.now)
	sum := sha256.Sum256(editorJS)
	m.jsURL = "/gates/editor.js?v=" + hex.EncodeToString(sum[:4])
	sum = sha256.Sum256(poolJS)
	m.poolJSURL = "/gates/pool.js?v=" + hex.EncodeToString(sum[:4])
	if m.cfg.InService == nil {
		m.cfg.InService = func(id uint32) bool { return archive.GachaArchiverInstance().Has(id) }
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/summon/templates"); err != nil {
			panic("gates module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "gates", Group: webadmin.GroupGame, Label: tr.N("Gates"), Icon: "sparkles",
		Path: "/gates", Order: 30, Perm: adminauth.PermView, Mount: m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskSchedule, Order: 20, Guide: "gates"},
			{Label: tr.N("Weekly rotation"), Icon: "rotate-ccw", Path: "/rotation", Under: "/gates", Guide: "gates", Text: tr.N("Which gates come to the front of the summon screen, week by week"), Tool: "rail_board"},
			{Label: tr.N("Summon tiles"), Icon: "layout-dashboard", Path: "/gates/tiles", Under: "/gates", Guide: "gates", Text: tr.N("The tiles that stay all year round, their image and their order")},
			{Label: tr.N("Summon tickets"), Icon: "badge-check", Path: "/gates/tickets", Under: "/gates", Guide: "gates", Text: tr.N("What each ticket opens and who holds some"), Tool: "tickets_review"},
			{Label: tr.N("Import a gate"), Icon: "upload", Path: "/gates/import", Under: "/gates", Guide: "gates", Perm: adminauth.PermImport, Text: tr.N("Bring in a gate exported from another server")}}}
}

// maxUpload is an import (16 MiB of JSON, plus the form's envelope).
const maxUpload = overlay.MaxImport + 1<<20

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page("/gates", adminauth.PermView, m.list)
	mux.Page("/gates/editor.js", adminauth.PermView, m.script(editorJS))
	mux.Page("/gates/pool.js", adminauth.PermView, m.script(poolJS))
	mux.Page("/gates/new", adminauth.PermContentWrite, m.newGate)
	mux.Action("/gates/new", adminauth.PermContentWrite, m.saveNew)
	mux.Page("/gates/tiles", adminauth.PermView, m.tiles)
	mux.Action("/gates/tiles", adminauth.PermContentWrite, m.saveTiles)
	mux.Page("/gates/tickets", adminauth.PermView, m.tickets)
	mux.Action("/gates/tickets", adminauth.PermContentWrite, m.saveTicket)
	mux.Page("/gates/import", adminauth.PermImport, m.importForm)
	mux.Upload("/gates/import", adminauth.PermImport, maxUpload, false, m.importUpload)
	mux.Sensitive("/gates/import/apply", adminauth.PermImport, m.importApply) // an import: sensitive mode (plan § 3.4)
	// An address that only takes a form leads back to its page when it is opened.
	mux.Page("/gates/import/apply", adminauth.PermImport, back("/gates/import"))
	mux.Page("/gates/images", adminauth.PermView, back("/gates/tiles#upload"))
	mux.Page("/rotation/undo", adminauth.PermView, back("/rotation"))
	mux.Page("/gates/import/done", adminauth.PermImport, m.imported)
	mux.Upload("/gates/images", adminauth.PermContentWrite, maxImage+1<<16, false, m.uploadImage)
	mux.Page("/gates/{id}", adminauth.PermView, m.gate)
	mux.Action("/gates/{id}", adminauth.PermContentWrite, m.saveGate)
	mux.Page("/gates/{id}/pool", adminauth.PermView, m.poolBack)
	mux.Action("/gates/{id}/pool", adminauth.PermContentWrite, m.savePool)
	mux.Page("/gates/{id}/weights", adminauth.PermView, m.weights)
	mux.Action("/gates/{id}/weights", adminauth.PermContentWrite, m.saveWeights)
	mux.Page("/gates/{id}/created", adminauth.PermContentWrite, m.created)
	mux.Page("/gates/{id}/export", adminauth.PermView, m.exportGate)
	mux.Page("/rotation", adminauth.PermView, m.rotation)
	mux.Action("/rotation", adminauth.PermContentWrite, m.saveRotation)
	mux.Page("/rotation/pool", adminauth.PermView, m.rotationPool)
	mux.Page("/rotation/plan", adminauth.PermContentWrite, m.plan)
	mux.Action("/rotation/plan", adminauth.PermContentWrite, m.savePlan)
	mux.Action("/rotation/undo", adminauth.PermContentWrite, m.undoPlan)
	mux.Page("/rotation/export", adminauth.PermView, m.exportRotation)
}

func back(to string) webadmin.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, _ *webadmin.Ctx) {
		http.Redirect(w, r, to, http.StatusSeeOther)
	}
}

// script serves a script of the module (same origin: the CSP allows it).
func (m *module) script(body []byte) webadmin.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request, _ *webadmin.Ctx) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(body)
	}
}

// ---- Shared pages -------------------------------------------------------------------------

// done holds the success messages announced by ?done=<code> after a redirect.
var done = map[string]i18n.Msg{
	"saved":     tr.N("Saved in the overlay: a version is kept and the write is logged. The game will serve it after the next server restart."),
	"unchanged": tr.N("Nothing to write: the content is the same as the current one."),
	"image":     tr.N("The gate takes back the image's data at the next startup: its record and its row have left the overlay."),
	"created":   tr.N("Gate created in the overlay. It will appear in the game after the next server restart."),
	"removed":   tr.N("The gate has left the overlay, with its place on the rail. Its files keep their previous versions."),
	"import":    tr.N("Import applied: each file has its version and its line in the log. The game will serve it after the next restart."),
}

type tab struct {
	Href, Label, Icon string
	Current           bool
}

func (m *module) tabs(c *webadmin.Ctx, current string) []tab {
	all := []tab{{"/gates", c.T("Rail and gates"), "sparkles", false}, {"/rotation", c.T("Rotation"), "rotate-ccw", false},
		{"/gates/tiles", c.T("Tiles"), "layout-dashboard", false}, {"/gates/tickets", c.T("Tickets"), "badge-check", false}}
	if c.Account.Can(adminauth.PermImport) {
		all = append(all, tab{"/gates/import", c.T("Import##tab"), "upload", false})
	}
	for i := range all {
		all[i].Current = all[i].Href == current
	}
	return all
}

// page returns a page of the section, "Gates" menu active.
func (m *module) page(r *http.Request, c *webadmin.Ctx, title string, crumbs ...web.Crumb) *web.Page {
	all := append([]web.Crumb{{Label: c.T("Dashboard"), Href: "/"}, {Label: c.T("Gates"), Href: "/gates"}}, crumbs...)
	if len(crumbs) == 0 {
		all[len(all)-1].Href = ""
	}
	p := m.mux.NewPage(r, c, title, all...)
	p.Path = "/gates"
	if msg, ok := done[r.URL.Query().Get("done")]; ok {
		p.Notice = c.Text(msg)
	}
	return p
}

func (m *module) render(w http.ResponseWriter, r *http.Request, status int, name string, p *web.Page) {
	m.mux.Render(w, r, status, "gates/"+name, p)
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
	p := m.page(r, c, v.Title)
	p.Lead = c.T("There is nothing to show here for now: the reason is just below.")
	p.Data = v
	m.render(w, r, status, "message", p)
}

// fail renders an internal error, logged with the request id.
func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error) {
	var form *overlay.ErrForm
	if errors.As(err, &form) {
		m.message(w, r, c, http.StatusConflict, messageView{Tabs: m.tabs(c, ""), Icon: "file-json", Title: c.T("File to edit in expert mode"),
			Text: c.Localize(form), Href: "/overlay/edit/" + form.Path, Link: c.T("Open expert mode")})
		return
	}
	if v, ok := c.NoGameFile(err); ok {
		m.message(w, r, c, webadmin.NoGameFileStatus(r), messageView{Tabs: m.tabs(c, ""), Icon: v.Icon, Title: v.Title, Text: v.Text, Href: v.Href, Link: v.Link})
		return
	}
	m.log.Error("gates: error", "request", c.RequestID, "path", r.URL.Path, "error", err)
	m.message(w, r, c, http.StatusInternalServerError, messageView{Tabs: m.tabs(c, ""), Icon: "octagon-alert", Title: c.T("Error"),
		Text: c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID)})
}

// disabled reports whether the overlay is disabled (BF_BALANCE_ROOT empty): nothing can be
// written.
func (m *module) disabled(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) bool {
	if m.s.Enabled() {
		return false
	}
	m.message(w, r, c, http.StatusOK, messageView{Tabs: m.tabs(c, "/gates"), Icon: "layers", Title: c.T("Overlay disabled"),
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

// has reports whether content/<rel> really exists.
func (m *module) has(rel string) bool {
	return rel != "" && m.cfg.HasContent != nil && m.cfg.HasContent(rel)
}

// gachaArt returns the image content/gacha/<name> if it exists ("" otherwise).
func (m *module) gachaArt(name string) string {
	if name == "" || strings.Contains(name, "..") || strings.ContainsAny(name, "\\\x00") {
		return ""
	}
	rel := "gacha/" + strings.TrimPrefix(name, "/")
	if m.has(rel) {
		return rel
	}
	return ""
}

// imageOK reports whether a tile may name the image content/gacha/<name>: a file of the game, or one
// uploaded and served at the next startup.
func (m *module) imageOK(name string) bool {
	if m.gachaArt(name) != "" {
		return true
	}
	return name != "" && !strings.ContainsAny(name, "/\\\x00") && !strings.Contains(name, "..") && m.cfg.Published != nil && m.cfg.Published("gacha/"+name)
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
		return tr.T(lang, "Rejected by the dry-run validation: nothing was written. The details are below, file by file.")
	}
	return ""
}

// fieldErr is a form error, tied to its field.
type fieldErr struct {
	Field string // field id
	Msg   string
}

type pill struct{ Kind, Text, Icon string }

// fileStates returns the state of the given files (applied, pending restart…).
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

func parseUint(s string) (uint32, bool) {
	n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 32)
	return uint32(n), err == nil
}

func sortedUnique(v []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range v {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// percent returns a percentage in lang: "41.2%", "41,2 %" (two decimals below 1 %).
func percent(lang string, v float64) string { return web.Percent(lang, v) }
