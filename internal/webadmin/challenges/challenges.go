// Package challenges holds the "Challenges" and "Operations" modules of the web admin (batch
// W13, docs/web/challenges.md): raids (open rooms, a player's raid state, worlds and missions by
// class; close an abandoned room, fix the class or the dawn), the Frontier Gate (progress,
// current run, reset; rewards read-only), the Frontier Hunter (cycle, rankings, claims,
// hunter rank; rank rewards through the overlay), the Colosseum, the Arena and the daily
// tasks read-only, then the server metrics and the game files requested and missing.
//
// This batch reads, and fixes rows through internal/admincore: each write takes the game's
// write lock, writes its audit line in the same transaction, and none touches a raid table
// during an open run. No game code is changed, except extension X7 (docs/intended-deviations.md):
// the Frontier Hunter event in service is chosen by server/frontier_hunter.json, written by
// the overlay (hunter_event.go); and the original raids of extension X8, server/raids.json,
// written quest by quest by the overlay (batch AT8a, raids_content.go).
//
//	GET  /challenges                                  overview, player search
//	GET  /challenges/raids                            open rooms, worlds, missions by class
//	GET  /challenges/raids/rooms/{id}                a room: members, run, state
//	POST /challenges/raids/rooms/{id}/close         close an abandoned room (re-authentication)
//	GET  /challenges/raids/content[/{mission}], POST  original raids through forms (server/raids.json, X8, batch AT8a)
//	GET  /challenges/raids/content/{mission}/route/{group}, /boss/{boss}, /drops/{boss}, POST
//	GET  /challenges/player?q=                        search a player
//	GET  /challenges/players/{id}[/{onglet}]          their challenges: raid, frontier-gate, frontier-hunter, colisee, arene, taches
//	POST /challenges/players/{id}/raid                fix the class or the dawn
//	POST /challenges/players/{id}/frontier-gate       reset (re-authentication)
//	GET  /challenges/frontier-gate                    gates and rewards
//	GET  /challenges/frontier-hunter                  cycle, event, rankings, claims
//	GET  /challenges/frontier-hunter/rewards, POST rank rewards (overlay, at startup)
//	GET  /challenges/frontier-hunter/event, POST   event in service (extension X7, overlay, at startup)
//	GET  /challenges/colosseum, /challenges/arena, /challenges/tasks
//	POST /challenges/arena                        generated bots (extension X27, overlay, live)
//	GET  /operations                           metrics summary
//	GET  /operations/missing-files[.txt]  game files requested and missing (record X24)
//	POST /operations/missing-files/reload  reload the game files (extension X23)
package challenges

import (
	"bytes"
	"context"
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
	"bfserver/internal/content"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/workshop"
)

//go:embed templates/*.html
var templatesFS embed.FS

// Config is what the modules read from the server.
type Config struct {
	Engine *web.Engine
	// Core is the audited reads and writes (admincore), in the database.
	Core *admincore.Service
	// Overlay is the overlay in service, for the rank rewards; nil, or a disabled overlay:
	// they are not written. Read on each request.
	Overlay func() *overlay.Service
	// Catalog is the catalog in service (names of units, items, missions); nil:
	// catalog.Current.
	Catalog func() *catalog.Snapshot
	// Misses are the game files requested and missing, with their number of requests
	// (content.Store.Misses); nil: unknown.
	Misses func() map[string]int
	// Record is the record of the missing files in the database (extension X24,
	// content.Store.Record); nil, or known false: Misses alone.
	Record func(ctx context.Context) ([]content.MissRecord, bool, error)
	// StandIns are the served files that only stand in for a game file (extension X42,
	// content.Store.StandIns), shown with Misses when there is no record; StandInIssues, what
	// their declarations leave to look at (content.Store.StandInIssues). nil: unknown.
	StandIns      func() []content.StandIn
	StandInIssues func() (stale, problems []string)
	// Reload reloads the game files (extension X23) for actor, and audits it; nil: no button.
	// LastReload and NextReload: the last reload and the next periodic one (zero: none).
	Reload     func(ctx context.Context, actor admincore.Actor) content.ReloadReport
	LastReload func() (content.ReloadReport, bool)
	NextReload func() time.Time
	// Repair: a missing image found again is announced to the phones (extension X25,
	// BF_PLACEHOLDER_REPAIR).
	Repair bool
	// Metrics writes the metrics in the Prometheus text format (metrics.Default.Write);
	// nil: unknown.
	Metrics func(b *bytes.Buffer)
	Log     *slog.Logger
	// Workshop is the creation workshop (batch AT8b): the "Raids: content" page rejects a quest of
	// the workshop, which owns its raids.json entry; nil: no workshop.
	Workshop func() *workshop.Service
	// Diag says where the modes stand and reviews what is scheduled (internal/diag/challenges.go);
	// nil: a service on Core, Overlay and Catalog.
	Diag *diag.Service
	// HasContent reports whether content/<rel> exists; nil: no picture.
	HasContent func(string) bool
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
}

type module struct {
	cfg  Config
	core *admincore.Service
	log  *slog.Logger
	now  func() time.Time
	mux  *webadmin.Mux
	diag *diag.Service
}

// Modules returns the "Challenges" and "Operations" modules, registered by
// cmd/bfserver/web_challenges.go (two menu entries, a single set of templates).
func Modules(cfg Config) (challengesModule, opsModule webadmin.Module) {
	m := &module{cfg: cfg, core: cfg.Core, log: cfg.Log, now: cfg.Now}
	if m.log == nil {
		m.log = slog.Default()
	}
	if m.now == nil {
		m.now = time.Now
	}
	if m.diag = cfg.Diag; m.diag == nil {
		m.diag = diag.New(diag.Config{Core: cfg.Core, Overlay: cfg.Overlay, Catalog: cfg.Catalog, Log: m.log, Metrics: cfg.Metrics})
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/challenges/templates"); err != nil {
			panic("challenges module: " + err.Error())
		}
	}
	challengesModule = webadmin.Module{ID: "challenges", Group: webadmin.GroupGame, Label: tr.N("Challenges"), Icon: "trophy",
		Path: sectionChallenges, Order: 80, Perm: adminauth.PermView, Mount: m.mountChallenges, Domain: tr,
		Tasks:    []webadmin.TaskEntry{{Group: webadmin.TaskSchedule, Order: 50, Guide: "challenges"}},
		Upcoming: upcomingHunter} // dashboard block "Coming up", hunter_rotation.go
	opsModule = webadmin.Module{ID: "operations", Group: webadmin.GroupSystem, Label: tr.N("Operations"), Icon: "activity",
		Path: sectionOps, Order: 45, Perm: adminauth.PermView, Mount: m.mountOps, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskServer, Order: 30, Label: tr.N("Server health")}}}
	return challengesModule, opsModule
}

const (
	sectionChallenges = "/challenges"
	sectionOps        = "/operations"
)

func (m *module) mountChallenges(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page("/challenges", adminauth.PermView, m.overview)
	mux.Page("/challenges/raids", adminauth.PermView, m.raids)
	mux.Page("/challenges/raids/rooms/{id}", adminauth.PermView, m.raidRoom)
	mux.Sensitive("/challenges/raids/rooms/{id}/close", adminauth.PermPlayersWrite, m.closeRaidRoom)
	// Batch AT8a: server/raids.json through forms (raids_content.go).
	mux.Page(raidsContentPath, adminauth.PermView, m.raidsContent)
	mux.Page(raidsContentPath+"/{mission}", adminauth.PermView, m.raidsQuest)
	mux.Action(raidsContentPath+"/{mission}", adminauth.PermContentWrite, m.saveRaidsQuest)
	mux.Page(raidsContentPath+"/{mission}/route/{group}", adminauth.PermView, m.raidsGroup)
	mux.Action(raidsContentPath+"/{mission}/route/{group}", adminauth.PermContentWrite, m.saveRaidsGroup)
	mux.Page(raidsContentPath+"/{mission}/boss/{boss}", adminauth.PermView, m.raidsBossPage)
	mux.Action(raidsContentPath+"/{mission}/boss/{boss}", adminauth.PermContentWrite, m.saveRaidsBoss)
	mux.Page(raidsContentPath+"/{mission}/drops/{boss}", adminauth.PermView, m.raidsDropsPage)
	mux.Action(raidsContentPath+"/{mission}/drops/{boss}", adminauth.PermContentWrite, m.saveRaidsDrops)
	mux.Page("/challenges/player", adminauth.PermView, m.findPlayer)
	mux.Page("/challenges/players/{id}", adminauth.PermView, m.player)
	mux.Page("/challenges/players/{id}/{tab}", adminauth.PermView, m.player)
	mux.Action("/challenges/players/{id}/raid", adminauth.PermPlayersWrite, m.savePlayerRaid)
	mux.Sensitive("/challenges/players/{id}/frontier-gate", adminauth.PermPlayersWrite, m.resetPlayerGate)
	mux.Page("/challenges/frontier-gate", adminauth.PermView, m.gates)
	mux.Page("/challenges/frontier-hunter", adminauth.PermView, m.hunter)
	mux.Page("/challenges/frontier-hunter/rewards", adminauth.PermView, m.rankRewards)
	mux.Action("/challenges/frontier-hunter/rewards", adminauth.PermContentWrite, m.saveRankRewards)
	mux.Page(hunterPlanPath, adminauth.PermContentWrite, m.hunterPlan)
	mux.Page(hunterPlanPath+"/when", adminauth.PermContentWrite, m.hunterWhen)
	mux.Page(hunterPlanPath+"/check", adminauth.PermContentWrite, m.hunterCheck)
	mux.Action(hunterPlanPath, adminauth.PermContentWrite, m.saveHunterPlan)
	mux.Page(hunterPlanPath+"/done", adminauth.PermContentWrite, m.hunterPlanned)
	mux.Page(hunterEventPath, adminauth.PermView, m.hunterEvent)
	mux.Action(hunterEventPath, adminauth.PermContentWrite, m.saveHunterEvent)
	mux.Page("/challenges/colosseum", adminauth.PermView, m.colosseum)
	mux.Page("/challenges/arena", adminauth.PermView, m.arena)
	mux.Action(arenaPath, adminauth.PermContentWrite, m.saveArenaBots)
	mux.Page("/challenges/tasks", adminauth.PermView, m.daily)
}

func (m *module) mountOps(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page("/operations", adminauth.PermView, m.metrics)
	mux.Page("/operations/missing-files", adminauth.PermView, m.missing)
	mux.Page("/operations/missing-files.txt", adminauth.PermView, m.missingText)
	mux.Action("/operations/missing-files/reload", adminauth.PermContentWrite, m.reloadFiles)
}

// ---- Common pages ----------------------------------------------------------------------------

// done holds the success messages announced by ?done=<code> after a redirect.
var done = map[string]i18n.Msg{
	"room":          tr.N("The room is closed: its members have left it and will see the list of worlds again. The closing is logged."),
	"raid":          tr.N("The player's raid state is fixed and logged. The game reads it the next time they enter the raids."),
	"gate":          tr.N("The Frontier Gate progress is reset and logged. The game reloads it the next time the Frontier Gate opens."),
	"run":           tr.N("The Frontier Gate run is closed without paying anything more; the closing is logged."),
	"saved":         tr.N("Saved in the overlay: a version is kept and the write is logged. The game will serve these rewards after the next restart of the server."),
	"unchanged":     tr.N("Nothing to write: the content is identical to the current one."),
	"image":         tr.N("The row has left the override: the game will take the image's row again at the next startup."),
	"event":         tr.N("Saved in the overlay: a version is kept and the write is logged. The game will serve this event after the next restart of the server."),
	"raids":         tr.N("Saved in server/raids.json: a version is kept and the write is logged. The server reads the file again within 2 seconds: the state at the top of the raids content page says whether it took it."),
	"reload":        tr.N("The game files are reloaded: the report is below."),
	"reload-errors": tr.N("The game files are reloaded with errors: the report is below. What failed kept its previous state."),
	"rotation":      tr.N("Saved in the overlay: a version is kept and the write is logged. After the next restart of the server, the first event of the list runs this week, then the server changes event on Monday by itself."),
	"origin":        tr.N("The file is deleted, a version is kept and the deletion is logged. After the next restart, the game will serve the last row of challenge_mst again."),
	"bots":          tr.N("Saved in server/arena_bots.json: a version is kept and the write is logged. The server takes it at the next Arena search, without a restart."),
	"bots-off":      tr.N("The file is deleted, a version is kept and the deletion is logged. From the next Arena search, the Arena keeps the npc_mst bots again."),
}

type tab struct {
	Href  string
	Label i18n.Msg
	Icon  string
	// Current: the tab of the page.
	Current bool
}

func tabs(section, current string) []tab {
	all := []tab{{"/challenges", tr.N("Overview##challenges"), "trophy", false}, {"/challenges/raids", same("Raids"), "swords", false},
		{"/challenges/frontier-gate", same("Frontier Gate"), "flag", false},
		{"/challenges/frontier-hunter", same("Frontier Hunter"), "crown", false},
		{"/challenges/colosseum", tr.N("Colosseum"), "shield-check", false}, {"/challenges/arena", tr.N("Arena"), "star", false},
		{"/challenges/tasks", tr.N("Daily tasks"), "list-ordered", false}, {"/challenges/player", tr.N("A player"), "users", false}}
	if section == sectionOps {
		all = []tab{{"/operations", tr.N("Server health"), "activity", false},
			{"/operations/missing-files", tr.N("Missing files"), "image", false}}
	}
	for i := range all {
		all[i].Current = all[i].Href == current
	}
	return all
}

// page returns a page of one of the two sections, its menu entry active.
func (m *module) page(r *http.Request, c *webadmin.Ctx, section, title string, crumbs ...web.Crumb) *web.Page {
	root := web.Crumb{Label: c.T("Challenges"), Href: sectionChallenges}
	if section == sectionOps {
		root = web.Crumb{Label: c.T("Operations"), Href: sectionOps}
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

// same is a text that reads the same in every language (a name of the game).
func same(s string) i18n.Msg { return i18n.Msg{ID: s} }

func (m *module) render(w http.ResponseWriter, r *http.Request, status int, name string, p *web.Page) {
	if intro, ok := intros[name]; ok && p.Lead == "" {
		p.Lead = intro.lead.In(p.Lang)
		if !intro.line.IsZero() && p.Problem == "" && p.Notice == "" {
			webadmin.Guide(p, intro.line.In(p.Lang), web.MoodNeutral)
		}
	}
	m.mux.Render(w, r, status, "challenges/"+name, p)
}

// messageView is a message page (not found, error).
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
	v.Tabs = tabs(section, "")
	p.Data = v
	m.render(w, r, status, "message", p)
}

// fail reports an internal error, logged with the request id; a file that the forms cannot
// read sends back to expert mode.
func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, section string, err error) {
	var form *overlay.ErrForm
	if errors.As(err, &form) {
		m.message(w, r, c, section, http.StatusConflict, messageView{Icon: "file-json", Title: c.T("File to edit in expert mode"),
			Text: c.Localize(form), Href: "/overlay/edit/" + form.Path, Link: c.T("Open expert mode")})
		return
	}
	if errors.Is(err, fs.ErrNotExist) {
		m.log.Warn("challenges: a table of the game is missing", "path", r.URL.Path, "error", err)
		m.message(w, r, c, section, http.StatusConflict, messageView{Icon: "layers", Title: c.T("A table of the game is missing"),
			Text: c.T("This page needs the data of the game, and the server does not have it. Whoever hosts the server puts it in the folder of the game data; the page works again after a restart."),
			Href: "/operations/missing-files", Link: c.T("See the missing files")})
		return
	}
	m.log.Error("challenges: error", "request", c.RequestID, "path", r.URL.Path, "error", err)
	m.message(w, r, c, section, http.StatusInternalServerError, messageView{Icon: "octagon-alert", Title: c.T("Error"),
		Text: c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID)})
}

func (m *module) catalog() *catalog.Snapshot {
	if m.cfg.Catalog != nil {
		if s := m.cfg.Catalog(); s != nil {
			return s
		}
	}
	return catalog.Current()
}

// overlay returns the overlay in service, nil if it is disabled.
func (m *module) overlay() *overlay.Service {
	if m.cfg.Overlay == nil {
		return nil
	}
	if s := m.cfg.Overlay(); s != nil && s.Enabled() {
		return s
	}
	return nil
}

func actorOf(c *webadmin.Ctx) admincore.Actor {
	return admincore.AdminActor(c.Account.ID, c.Account.Login, c.IP)
}

// refusal returns the message of an admincore rejection, as a sentence ("": internal error).
func refusal(c *webadmin.Ctx, err error) string {
	e := admincore.AsError(err)
	if e == nil || e.Msg.IsZero() {
		return ""
	}
	text := c.Localize(e)
	msg := strings.ToUpper(text[:1]) + text[1:]
	if !strings.HasSuffix(msg, ".") {
		msg += "."
	}
	return msg
}

// refusedNotice is what the page says about a rejection, at the top.
func refusedNotice(c *webadmin.Ctx) string {
	return c.T("Rejected: nothing was written. The rejection is logged.")
}

// fieldErr is a form error, tied to its field.
type fieldErr struct {
	Field string // id of the field
	Msg   string
}

type errList []fieldErr

func (l *errList) add(field, msg string) { *l = append(*l, fieldErr{field, msg}) }

// For returns the error of the field field ("": none).
func (l errList) For(field string) string {
	for _, e := range l {
		if e.Field == field {
			return e.Msg
		}
	}
	return ""
}

// pager is a paginated list (template c-pagination).
type pager struct {
	Page, Pages, Total int
	Prev, Next         string
}

// paginate returns the requested page of a list of total elements, per per page; from and to
// bound the slice; href builds the address of a page.
func paginate(total, per, page int, href func(page int) string) (p pager, from, to int) {
	pages := max((total+per-1)/per, 1)
	page = min(max(page, 1), pages)
	p = pager{Page: page, Pages: pages, Total: total}
	if page > 1 {
		p.Prev = href(page - 1)
	}
	if page < pages {
		p.Next = href(page + 1)
	}
	from = min((page-1)*per, total)
	return p, from, min(from+per, total)
}

func pageParam(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("page"))
	if err != nil || n < 1 {
		return 1
	}
	return n
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// zoneDate returns the day of an instant in the server's time zone, in the language lang
// ("02/11/2026", "2 Nov 2026"): the clock of the Frontier Hunter, whose weeks are the game
// weeks (intended deviation E44), and of the Colosseum season.
func zoneDate(lang string, unix int64) string { return web.PlainDate(lang, web.InZone(unix)) }
