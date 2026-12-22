// Package missions is the "Missions and Vortex" module of the web admin (batch W6,
// docs/web/missions.md): the editor of server/rules.json (windows, conditions, squad rules on
// missions, dungeons, areas and gates; reloaded live by the game), the mission tree with its
// state now, the handmade battles, the mission rewards, and the Vortex matrix with its
// editable days. Every write goes through the overlay (internal/overlay): dry-run validation by
// the forge, diffs, effects, atomic write, version and audit.
//
//	GET  /missions                         lands; ?land= areas; ?zone= dungeons and missions; ?q= search
//	GET  /missions/{id}                    one mission: state, rules that affect it, battle
//	GET  /missions/rules                  the rules, their state now or at a date (?at=)
//	GET  /missions/rules/{kind}, POST    one rule (fenetre, condition, escouade; ?id= to edit)
//	GET  /missions/rules/remove, POST    what changes without a rule, then its removal
//	POST /missions/rules/undo            take back one's own last write
//	GET  /missions/battles, POST           handmade battles: list, upload validated as a dry run
//	GET  /missions/battles/editor, POST   wave editor of a handmade battle (batch AT7a, ?mission=)
//	GET  /missions/battles/export        the handmade battle, or the archive's (?source=archive)
//	POST /missions/battles/remove         remove a handmade battle
//	GET  /missions/rewards/{id}, POST  rewards of a mission (override of mission_mst)
//	GET  /missions/vortex                  Vortex matrix (?day=: one day, tous)
//	GET  /missions/vortex/edit, POST   days of a dungeon (?dungeon=) or weekend effect (server/vortex.json)
//	GET  /missions/open, …             guided wizard "Open or close something" (open.go)
//	GET  /missions/search/{kind}       pickers: dungeons, areas (JSON)
package missions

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
	"bfserver/internal/cache"
	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/workshop"
)

//go:embed templates/*.html
var templatesFS embed.FS

// Config is what the module reads from the server.
type Config struct {
	Engine  *web.Engine
	Service *overlay.Service
	// Catalog is the catalog in service; nil: catalog.Current.
	Catalog func() *catalog.Snapshot
	// Live is the game state (rules, battles, Vortex); zero: the server's.
	Live *catalog.MissionLive
	Log  *slog.Logger
	// Now is the clock (tests); nil: time.Now.
	Now func() time.Time
	// Workshop is the workshop (batch AT7b): the wave editor composes in its draft the battle of a
	// workshop mission; nil, or returns nil: none.
	Workshop func() *workshop.Service
	// Diag: the diagnostics of the server (players who hold a key); nil: that check is left out.
	Diag *diag.Service
	// HasContent reports whether content/<rel> exists (pictures); nil: no picture.
	HasContent func(rel string) bool
}

type module struct {
	cfg  Config
	s    *overlay.Service
	log  *slog.Logger
	now  func() time.Time
	mux  *webadmin.Mux
	live catalog.MissionLive
}

// Module returns the "Missions and Vortex" module, registered by cmd/bfserver/web_missions.go.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg, s: cfg.Service, log: cfg.Log, now: cfg.Now}
	if m.log == nil {
		m.log = slog.Default()
	}
	if m.now == nil {
		m.now = time.Now
	}
	if cfg.Live != nil {
		m.live = *cfg.Live
	} else {
		m.live = catalog.ServerMissionLive()
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/missions/templates"); err != nil {
			panic("missions module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "missions", Group: webadmin.GroupGame, Label: tr.N("Missions and Vortex"), Icon: "swords",
		Path: "/missions", Order: 20, Perm: adminauth.PermView, Mount: m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskSchedule, Order: 40, Icon: "map"},
			{Label: tr.N("Open or close something"), Icon: "timer", Path: openPath, Perm: adminauth.PermContentWrite, Under: "/missions"}}}
}

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page("/missions", adminauth.PermView, m.tree)
	mux.Page("/missions/rules", adminauth.PermView, m.rules)
	mux.Page("/missions/rules/{kind}", adminauth.PermView, m.rule)
	mux.Page("/missions/rules/remove", adminauth.PermContentWrite, m.confirmRemove)
	mux.Action("/missions/rules/remove", adminauth.PermContentWrite, m.removeRule)
	mux.Action("/missions/rules/undo", adminauth.PermContentWrite, m.undoRules)
	mux.Action("/missions/rules/{kind}", adminauth.PermContentWrite, m.saveRule)
	mux.Page("/missions/battles", adminauth.PermView, m.fights)
	mux.Upload("/missions/battles", adminauth.PermContentWrite, maxFightBody, false, m.saveFight)
	mux.Page(editorPath, adminauth.PermView, m.fightEditor)
	mux.Upload(editorPath, adminauth.PermContentWrite, editorMaxBody, false, m.saveFightEditor)
	mux.Page("/missions/battles/export", adminauth.PermView, m.exportFight)
	mux.Action("/missions/battles/remove", adminauth.PermContentWrite, m.removeFight)
	mux.Page("/missions/rewards/{id}", adminauth.PermView, m.rewards)
	mux.Action("/missions/rewards/{id}", adminauth.PermContentWrite, m.saveRewards)
	mux.Page("/missions/vortex", adminauth.PermView, m.vortex)
	mux.Page("/missions/vortex/calendar", adminauth.PermView, m.vortexCalendar)
	mux.Page("/missions/vortex/edit", adminauth.PermView, m.vortexEdit)
	mux.Action("/missions/vortex/edit", adminauth.PermContentWrite, m.saveVortex)
	mux.Page("/missions/search/{kind}", adminauth.PermView, m.search)
	mux.Page(openPath, adminauth.PermContentWrite, m.openWhat)
	mux.Action(openPath, adminauth.PermContentWrite, m.openSchedule)
	mux.Page(openPath+"/open.js", adminauth.PermContentWrite, m.openScript)
	mux.Page(openPath+"/when", adminauth.PermContentWrite, m.openWhen)
	mux.Page(openPath+"/after", adminauth.PermContentWrite, m.openAfter)
	mux.Page(openPath+"/check", adminauth.PermContentWrite, m.openCheck)
	mux.Page(openPath+"/done", adminauth.PermContentWrite, m.openDone)
	mux.Page("/missions/{id}", adminauth.PermView, m.mission)
}

// done holds the success messages announced by ?done=<code> after a redirect.
var done = map[string]i18n.Msg{
	"saved":          tr.N("Written to the overlay: a version is kept and the write is logged. The game reloads rules.json within 2 seconds."),
	"unchanged":      tr.N("Nothing to write: the content is identical to the current one."),
	"removed":        tr.N("Rule removed: the game reloads rules.json within 2 seconds."),
	"undone":         tr.N("Undone: the rules are as they were before. The game reloads them within 2 seconds."),
	"battle":         tr.N("Battle written to the overlay: a version is kept and the write is logged. The game reloads server/missions within 2 seconds."),
	"battle-removed": tr.N("Handmade battle removed: the game reloads server/missions within 2 seconds."),
	"vortex":         tr.N("Written to server/vortex.json: a version is kept and the write is logged. The Vortex changes at the next restart of the server."),
	"rewards":        tr.N("Rewards written to the mission_mst overlay: they apply at the next restart of the server."),
}

type tab struct {
	Href  string
	Label i18n.Msg
	Icon  string
	// Current: the tab of the page.
	Current bool
}

func (m *module) tabs(current string) []tab {
	all := []tab{{"/missions", tr.N("Mission tree"), "swords", false}, {"/missions/rules", tr.N("Rules"), "calendar-check", false},
		{"/missions/battles", tr.N("Handmade battles"), "pencil", false}, {"/missions/vortex", tr.N("Vortex"), "calendar-days", false},
		{"/missions/vortex/calendar", tr.N("Vortex calendar"), "calendar-days", false}}
	for i := range all {
		all[i].Current = all[i].Href == current
	}
	return all
}

// page returns a page of the section, with the "Missions and Vortex" menu active.
func (m *module) page(r *http.Request, c *webadmin.Ctx, title string, crumbs ...web.Crumb) *web.Page {
	all := append([]web.Crumb{{Label: c.T("Dashboard"), Href: "/"}, {Label: c.T("Missions and Vortex"), Href: "/missions"}}, crumbs...)
	if len(crumbs) == 0 {
		all[len(all)-1].Href = ""
	}
	p := m.mux.NewPage(r, c, title, all...)
	p.Path = "/missions"
	if msg, ok := done[r.URL.Query().Get("done")]; ok {
		p.Notice = c.Text(msg)
	}
	return p
}

func (m *module) render(w http.ResponseWriter, r *http.Request, status int, name string, p *web.Page) {
	m.mux.Render(w, r, status, "missions/"+name, p)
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

func (m *module) notFound(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, text string) {
	m.message(w, r, c, http.StatusNotFound, messageView{Tabs: m.tabs(""), Icon: "search", Title: c.T("Not found"), Text: text,
		Href: "/missions", Link: c.T("Back to the missions")})
}

// fail reports an internal error, logged with the request id; a file that the forms cannot
// read sends to the expert mode.
func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error) {
	var form *overlay.ErrForm
	if errors.As(err, &form) {
		m.message(w, r, c, http.StatusConflict, messageView{Tabs: m.tabs(""), Icon: "file-json", Title: c.T("File to edit in expert mode"),
			Text: c.Localize(form), Href: "/overlay/edit/" + form.Path, Link: c.T("Open expert mode")})
		return
	}
	if v, ok := c.NoGameFile(err); ok {
		m.message(w, r, c, webadmin.NoGameFileStatus(r), messageView{Tabs: m.tabs(""), Icon: v.Icon, Title: v.Title, Text: v.Text, Href: v.Href, Link: v.Link})
		return
	}
	m.log.Error("missions: error", "request", c.RequestID, "path", r.URL.Path, "error", err)
	m.message(w, r, c, http.StatusInternalServerError, messageView{Tabs: m.tabs(""), Icon: "octagon-alert", Title: c.T("Error"),
		Text: c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID)})
}

// disabled reports that the overlay is disabled (BF_BALANCE_ROOT empty): nothing can be written.
func (m *module) disabled(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) bool {
	if m.s.Enabled() {
		return false
	}
	m.message(w, r, c, http.StatusOK, messageView{Tabs: m.tabs(""), Icon: "layers", Title: c.T("Overlay disabled"),
		Text: c.T("BF_BALANCE_ROOT is empty: the balance overlay is disabled, the server reads no rule and the admin writes none. Set BF_BALANCE_ROOT (for example ./balance) and restart the server.")})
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

// with returns m with the arguments args (a table entry whose text takes values).
func with(m i18n.Msg, args ...any) i18n.Msg {
	m.Args = args
	return m
}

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
	// Forge: the message comes from the forge (in English, as is).
	Forge bool
}

// fileStates returns the state of the given files (applied, reload imminent, rejected…).
func (m *module) fileStates(r *http.Request, paths ...string) []overlay.FileState {
	var out []overlay.FileState
	for _, p := range paths {
		if st, err := m.s.State(r.Context(), p); err == nil {
			out = append(out, st)
		}
	}
	return out
}

// ---- Simulated date ------------------------------------------------------------------------

const inputTime = "2006-01-02T15:04"

// parseInstant parses a datetime-local input in the time zone loc, with or without seconds,
// or the rules.json form "YYYY-MM-DD HH:MM:SS". The simulated date is read in the server's
// time zone; the rules.json dates, in UTC.
func parseInstant(s string, loc *time.Location) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{inputTime, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// instant is the instant at which the page looks at the game: now, or ?at= (simulator).
type instant struct {
	At        int64
	Value     string // value of the datetime-local field, in server time
	Simulated bool
	Query     string // "?at=…" to carry over in the links ("": now)
	Amp       string // "&at=…"
}

func (m *module) instantOf(raw string) instant {
	zone := gme.LocalZone()
	now := m.now().In(zone)
	if t, ok := parseInstant(raw, zone); ok {
		v := t.Format(inputTime)
		return instant{At: t.Unix(), Value: v, Simulated: true, Query: "?at=" + v, Amp: "&at=" + v}
	}
	return instant{At: now.Unix(), Value: now.Format(inputTime)}
}

func parseInt32(s string) (int32, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32)
	return int32(n), err == nil
}

func timeOf(unix int64) time.Time { return time.Unix(unix, 0).UTC() }

// areaRow returns the area_mst row in service (pictures), nil if it is missing.
func areaRow(id int32) *packets.AreaMst {
	c := cache.Instance()
	if c == nil {
		return nil
	}
	rows := c.AreaMst()
	for i := range rows {
		if int32(rows[i].AreaID) == id {
			return &rows[i]
		}
	}
	return nil
}

// missionRow returns the mission_mst row in service (rewards), nil if it is missing.
func missionRow(id int32) *packets.MissionMst {
	c := cache.Instance()
	if c == nil {
		return nil
	}
	rows := c.MissionMst()
	for i := range rows {
		if int32(rows[i].ID) == id {
			return &rows[i]
		}
	}
	return nil
}
