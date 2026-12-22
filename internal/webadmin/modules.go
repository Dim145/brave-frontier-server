package webadmin

// Module registry: each domain of the admin (players, gates…) is a Module, registered by
// cmd/bfserver/web_<module>.go (a factory added by init() to the list in web.go); no shared
// line has to be edited. The domains of upcoming batches are declared here with a "coming
// soon" page: a module registered under the same id replaces it.

import (
	"context"
	"net/http"
	"sort"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
)

// Menu groups, in order. A group is a key, never shown: its title is GroupTitle.
const (
	GroupTop    = ""
	GroupGame   = "game"
	GroupWeb    = "web"
	GroupSystem = "system"
)

var groupOrder = []string{GroupTop, GroupGame, GroupWeb, GroupSystem}

// groupTitles are the titles of the menu groups (GroupTop has none).
var groupTitles = map[string]i18n.Msg{GroupGame: tr.N("Game"), GroupWeb: tr.N("Web"), GroupSystem: tr.N("System")}

// GroupTitle returns the title of a menu group (zero for GroupTop or an unknown group).
func GroupTitle(group string) i18n.Msg { return groupTitles[group] }

// Module is a domain of the admin. Its texts (Label, Summary) are i18n.Msg made with the
// module's own domain (tr.N("Players")), shown in the reader's language.
type Module struct {
	ID    string   // stable id ("players")
	Group string   // GroupTop, GroupGame, GroupWeb, GroupSystem (a key, not a text)
	Label i18n.Msg // menu entry, title of its "coming soon" page
	Icon  string   // icon (sprite)
	Path  string   // root of the routes ("/players")
	Order int      // order within the group
	// Tasks are the module's entries in the menu by task (tasks.go), the default view; Group and
	// Order place it in the "Advanced" one.
	Tasks []TaskEntry
	Perm  adminauth.Permission // permission to see the entry (PermView by default)
	// Lot and Summary: the "coming soon" page of a module not yet delivered.
	Batch   string
	Summary []i18n.Msg
	// Mount registers the module's routes; nil: "coming soon" page.
	Mount func(m *Mux)
	// Domain is the i18n domain of the module's texts, also the namespace of its templates
	// (AddPages): c.T in its handlers looks up this domain, then admin, then web. "": admin.
	Domain i18n.Domain
	// Upcoming gives the module's lines of the home page's "Coming up" list (improvements
	// study, 2026-12-12): what stops, starts or needs a look in the next UpcomingDays days.
	// The context ends after a second; nil: nothing.
	Upcoming func(ctx context.Context, now time.Time) []Upcoming
}

// Mux registers a module's routes, all behind the common chain; their Ctx carries the
// module's i18n domain.
type Mux struct {
	s      *Server
	domain i18n.Domain
}

// Page registers a read page (GET), with its permission.
func (m *Mux) Page(pattern string, perm adminauth.Permission, h HandlerFunc) {
	m.s.handle("GET "+pattern, route{domain: m.domain, perm: perm}, h)
}

// Action registers a write (POST), origin check and CSRF token included.
func (m *Mux) Action(pattern string, perm adminauth.Permission, h HandlerFunc) {
	m.s.handle("POST "+pattern, route{domain: m.domain, perm: perm}, h)
}

// Sensitive registers a write that also requires the password re-entered less than 10
// minutes ago (deletion, full import, restart…).
func (m *Mux) Sensitive(pattern string, perm adminauth.Permission, h HandlerFunc) {
	m.s.handle("POST "+pattern, route{domain: m.domain, perm: perm, sensitive: true}, h)
}

// Upload registers a write (POST) whose body may be up to maxBytes bytes (file import, JSON
// editor) instead of 1 MiB; sensitive: re-authentication as well.
func (m *Mux) Upload(pattern string, perm adminauth.Permission, maxBytes int64, sensitive bool, h HandlerFunc) {
	m.s.handle("POST "+pattern, route{domain: m.domain, perm: perm, maxBody: maxBytes, sensitive: sensitive}, h)
}

// Reauth requests the sensitive mode from a handler, when it does not depend on the route
// alone (a gift campaign to everyone, not to two named players). False: the password has
// not been re-entered in the last 10 minutes, the redirect to /reauth is done and the
// handler stops.
func (m *Mux) Reauth(w http.ResponseWriter, r *http.Request, c *Ctx) bool {
	return m.s.requireFresh(w, r, c)
}

// Render renders a page of the module (templates registered by web.Engine.AddPages under the
// module's namespace).
func (m *Mux) Render(w http.ResponseWriter, r *http.Request, status int, page string, p *web.Page) {
	_ = m.s.eng.Render(w, r, status, page, p)
}

// NewPage returns a page with the admin's layout.
func (m *Mux) NewPage(r *http.Request, c *Ctx, title string, crumbs ...web.Crumb) *web.Page {
	return m.s.page(r, c, title, crumbs...)
}

// Auth returns the accounts service (audit in the name of the signed-in account…).
func (m *Mux) Auth() *adminauth.Service { return m.s.auth }

// Engine returns the rendering engine (registration of the module's templates).
func (m *Mux) Engine() *web.Engine { return m.s.eng }

// planned are the domains of upcoming batches (plan § 2.2 and § 8.3).
var planned = []Module{
	{ID: "players", Group: GroupTop, Label: tr.N("Players"), Icon: "users", Path: "/players", Order: 10, Batch: "W4",
		Summary: []i18n.Msg{tr.N("Search by name, id, Friend ID or username."), tr.N("Full record: currencies, level and EXP, units, items, gifts, username account."),
			tr.N("Audited changes, end of session, export and deletion (owner).")}},
	{ID: "calendar", Group: GroupGame, Label: tr.N("Calendar"), Icon: "calendar-days", Path: "/calendar", Order: 10, Batch: "W6",
		Summary: []i18n.Msg{tr.N("Unified calendar: gates, events, Frontier Hunter, Colosseum, login."), tr.N("The game as seen on a given date.")}},
	{ID: "missions", Group: GroupGame, Label: tr.N("Missions and Vortex"), Icon: "swords", Path: "/missions", Order: 20, Batch: "W6",
		Summary: []i18n.Msg{tr.N("Mission tree, activations, dates and time slots (rules.json, hot reload)."), tr.N("Vortex day by day, handmade battles.")}},
	{ID: "gates", Group: GroupGame, Label: tr.N("Gates"), Icon: "sparkles", Path: "/gates", Order: 30, Batch: "W7",
		Summary: []i18n.Msg{tr.N("Rail, gates, pools and rates, tickets."), tr.N("Weekly rotation (switch on Monday at midnight, server time).")}},
	{ID: "events", Group: GroupGame, Label: tr.N("Events"), Icon: "party-popper", Path: "/events", Order: 40, Batch: "W8",
		Summary: []i18n.Msg{tr.N("Featured events, Bazaar, Frontier Hunter."), tr.N("Rotation of the events.")}},
	{ID: "login-calendar", Group: GroupGame, Label: tr.N("Login"), Icon: "calendar-check", Path: "/login-calendar", Order: 50, Batch: "W8",
		Summary: []i18n.Msg{tr.N("Login calendar and daily wheel.")}},
	{ID: "news", Group: GroupGame, Label: tr.N("News"), Icon: "megaphone", Path: "/news", Order: 60, Batch: "W9",
		Summary: []i18n.Msg{tr.N("Game announcements (news/posts.json) with a preview in the WebView."), tr.N("Links and links of the game, texts of the pages.")}},
	{ID: "gifts", Group: GroupGame, Label: tr.N("Gifts and bonuses"), Icon: "gift", Path: "/gifts", Order: 70, Batch: "W10",
		Summary: []i18n.Msg{tr.N("Gifts to a player, to a selection, to everyone; scheduled campaigns."), tr.N("Starter pack, fusion and capture settings.")}},
	{ID: "challenges", Group: GroupGame, Label: tr.N("Challenges"), Icon: "trophy", Path: "/challenges", Order: 80, Batch: "W13",
		Summary: []i18n.Msg{tr.N("Raids, Frontier Gate and Frontier Hunter, Colosseum, Arena.")}},
	// Without Lot: the previews page is served by the core (gamePages), not a "coming soon" page.
	{ID: "game-pages", Group: GroupWeb, Label: tr.N("In-game pages"), Icon: "smartphone", Path: "/game-pages", Order: 10,
		Tasks:   []TaskEntry{{Under: "/pages", Order: 20}},
		Summary: []i18n.Msg{tr.N("All the pages opened by the game's WebView, and their texts.")}},
	{ID: "public-site", Group: GroupWeb, Label: tr.N("Public site"), Icon: "globe", Path: "/public-site", Order: 20, Batch: "W12",
		Summary: []i18n.Msg{tr.N("State of the site, what it shows right now, its caches."), tr.N("Settings in one place (name, tagline, links, indexing, home page texts), free pages, preview.")}},
	{ID: "overlay", Group: GroupSystem, Label: tr.N("Overlay"), Icon: "layers", Path: "/overlay", Order: 10, Batch: "W3",
		Summary: []i18n.Msg{tr.N("Overlay files (BF_BALANCE_ROOT): versions, differences, import and export."),
			tr.N("State \"applied\" or \"pending restart\", controlled restart.")}},
}

// builtin are the core's entries (batch W1), served by this package.
var builtin = []Module{
	{ID: "dashboard", Group: GroupTop, Label: tr.N("Dashboard"), Icon: "layout-dashboard", Path: "/", Order: 0,
		Tasks: []TaskEntry{{Group: TaskHome}}},
	{ID: "help", Group: GroupTop, Label: tr.N("Help"), Icon: "book-open", Path: "/help", Order: 6,
		Tasks: []TaskEntry{{Group: TaskHome, Order: 20}}},
	{ID: "accounts", Group: GroupSystem, Label: tr.N("Admin accounts"), Icon: "shield-user", Path: "/accounts", Order: 20, Perm: adminauth.PermAccounts,
		Tasks: []TaskEntry{{Group: TaskServer, Order: 60, Label: tr.N("Accounts##menu")}}},
	{ID: "sessions", Group: GroupSystem, Label: tr.N("Sessions"), Icon: "monitor", Path: "/sessions", Order: 25,
		Tasks: []TaskEntry{{Group: TaskServer, Order: 70}}},
	{ID: "audit-log", Group: GroupSystem, Label: tr.N("Audit log##menu"), Icon: "scroll-text", Path: "/audit-log", Order: 30, Perm: adminauth.PermAudit,
		Tasks: []TaskEntry{{Group: TaskServer, Order: 50, Icon: "file-json"}}},
	{ID: "system", Group: GroupSystem, Label: tr.N("Configuration"), Icon: "settings", Path: "/system", Order: 40, Perm: adminauth.PermConfig,
		Tasks: []TaskEntry{{Group: TaskServer, Order: 40}}},
	{ID: "styleguide", Group: GroupSystem, Label: tr.N("Gallery"), Icon: "palette", Path: "/styleguide", Order: 50,
		Tasks: []TaskEntry{{Under: "/system", Order: 10}}},
}

// mergeModules returns the planned modules, replaced by the registered ones. A registered
// zero Module (no ID) is dropped: a factory returns it when its feature is switched off.
func mergeModules(registered []Module) []Module {
	byID := map[string]Module{}
	var order []string
	for _, m := range append(append([]Module(nil), planned...), registered...) {
		if m.ID == "" {
			continue // the zero Module: a factory whose feature is off (BF_IMAGEGEN…)
		}
		if _, seen := byID[m.ID]; !seen {
			order = append(order, m.ID)
		}
		if m.Perm == "" {
			m.Perm = adminauth.PermView
		}
		byID[m.ID] = m
	}
	out := make([]Module, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

// nav returns the "Advanced" menu of the signed-in account (permitted entries only).
func (s *Server) nav(c *Ctx, path string, badges map[string]int) []web.NavGroup {
	all := s.allModules()
	hrefs := make([]string, len(all))
	for i, m := range all {
		hrefs[i] = m.Path
	}
	at := closest(path, hrefs)
	groups := map[string][]Module{}
	for _, m := range all {
		perm := m.Perm
		if perm == "" {
			perm = adminauth.PermView
		}
		if c.Account == nil || !c.Account.Can(perm) {
			continue
		}
		groups[m.Group] = append(groups[m.Group], m)
	}
	var out []web.NavGroup
	for _, g := range groupOrder {
		ms := groups[g]
		if len(ms) == 0 {
			continue
		}
		sort.SliceStable(ms, func(i, j int) bool { return ms[i].Order < ms[j].Order })
		ng := web.NavGroup{Title: c.Text(GroupTitle(g))}
		for _, m := range ms {
			n := badges[m.Path]
			for _, e := range m.Tasks { // the badge of a page of the module that has no entry here
				if e.Path != "" && e.Path != m.Path && (e.Perm == "" || c.Account.Can(e.Perm)) {
					n += badges[e.Path]
				}
			}
			ng.Items = append(ng.Items, web.NavItem{Label: c.Text(m.Label), Href: m.Path, Icon: m.Icon, Current: m.Path == at,
				Badge: n, Soon: m.Mount == nil && m.Batch != ""})
		}
		out = append(out, ng)
	}
	return out
}

// mountModules mounts the routes of the registered modules, and the "coming soon" pages of
// the others.
func (s *Server) mountModules() {
	for _, m := range s.modules {
		if m.Mount != nil {
			m.Mount(&Mux{s: s, domain: m.Domain})
			continue
		}
		mod := m
		if mod.ID == "game-pages" {
			s.handle("GET "+mod.Path, route{perm: mod.Perm}, s.gamePages)
			continue
		}
		s.handle("GET "+mod.Path, route{perm: mod.Perm}, func(w http.ResponseWriter, r *http.Request, c *Ctx) {
			p := s.page(r, c, c.Text(mod.Label), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.Text(mod.Label)})
			p.Data = mod
			s.render(w, r, http.StatusOK, "soon", p)
		})
	}
}
