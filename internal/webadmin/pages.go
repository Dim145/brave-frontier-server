package webadmin

// Routes of the core and read-only pages: dashboard, configuration, component gallery,
// preview of the in-game pages, game resources and images.

import (
	"context"
	"net/http"
	"sort"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
)

func (s *Server) routes() {
	assets := func(w http.ResponseWriter, r *http.Request, c *Ctx) { s.eng.Assets().ServeHTTP(w, r) }
	s.handle("GET /static/", route{anon: true, static: true}, assets)
	s.handle("GET /content/", route{perm: adminauth.PermView, static: true}, s.content)
	s.handle("GET /robots.txt", route{anon: true, static: true}, func(w http.ResponseWriter, r *http.Request, c *Ctx) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
	})
	s.handle("GET /favicon.ico", route{anon: true, static: true}, func(w http.ResponseWriter, r *http.Request, c *Ctx) {
		http.Redirect(w, r, s.eng.Assets().URL("icons/favicon.svg"), http.StatusMovedPermanently)
	})

	s.handle("GET /login", route{anon: true}, s.loginPage)
	s.handle("POST /login", route{anon: true}, s.loginPost)
	s.handle("POST /login/code", route{anon: true}, s.loginCodePost)
	s.handle("POST /logout", route{mustChange: true, enroll: true}, s.logout)
	s.handle("POST /lang", route{anon: true, csrf: true}, s.setLang)
	s.handle("POST /preferences", route{}, s.setPreferences) // menu view, guide folded (preferences.go)
	s.handle("GET /password", route{mustChange: true}, s.passwordPage)
	s.handle("POST /password", route{mustChange: true}, s.passwordPost)
	s.handle("GET /reauth", route{enroll: true}, s.reauthPage)
	s.handle("POST /reauth", route{enroll: true}, s.reauthPost)
	s.handle("GET /reauth/resume", route{enroll: true}, s.resumePage) // the form kept meanwhile (kept_post.go)
	s.handle("POST /reauth/resume", route{enroll: true}, s.resumePost)

	// Two-factor authentication of the logged-in account (twofactor.go). Every write is in
	// sensitive mode.
	s.handle("GET /two-factor", route{enroll: true}, s.twoFactorPage)
	s.handle("POST /two-factor/activate", route{enroll: true, sensitive: true}, s.twoFactorBegin)
	s.handle("POST /two-factor/confirm", route{enroll: true, sensitive: true}, s.twoFactorConfirm)
	s.handle("POST /two-factor/codes", route{sensitive: true}, s.twoFactorCodes)
	s.handle("POST /two-factor/deactivate", route{sensitive: true}, s.twoFactorDisable)

	// MCP server (batch 131): outside the session and CSRF chain (mcp.go).
	s.mux.Handle("/mcp", http.HandlerFunc(s.serveMCP))

	s.handle("GET /{$}", route{perm: adminauth.PermView}, s.dashboard)
	s.handle("GET /help", route{perm: adminauth.PermView}, s.help) // help.go
	s.handle("GET /system", route{perm: adminauth.PermConfig}, s.system)
	s.handle("GET /styleguide", route{perm: adminauth.PermView}, s.styleguide)
	s.handle("GET /preview/game/{page}", route{perm: adminauth.PermView}, s.preview)

	s.handle("GET /accounts", route{perm: adminauth.PermAccounts}, s.accounts)
	s.handle("GET /accounts/new", route{perm: adminauth.PermAccounts, sensitive: true}, s.accountNew)
	s.handle("POST /accounts/new", route{perm: adminauth.PermAccounts, sensitive: true}, s.accountCreate)
	s.handle("GET /accounts/{id}", route{perm: adminauth.PermAccounts}, s.accountShow)
	s.handle("POST /accounts/{id}/role", route{perm: adminauth.PermAccounts, sensitive: true}, s.accountRole)
	s.handle("POST /accounts/{id}/deactivate", route{perm: adminauth.PermAccounts, sensitive: true}, s.accountDisable)
	s.handle("POST /accounts/{id}/reactivate", route{perm: adminauth.PermAccounts, sensitive: true}, s.accountEnable)
	s.handle("POST /accounts/{id}/reset", route{perm: adminauth.PermAccounts, sensitive: true}, s.accountReset)
	s.handle("POST /accounts/{id}/unlock", route{perm: adminauth.PermAccounts, sensitive: true}, s.accountUnlock)
	s.handle("POST /accounts/{id}/sessions/close", route{perm: adminauth.PermAccounts, sensitive: true}, s.accountSessionsClose)
	s.handle("POST /accounts/{id}/two-factor/deactivate", route{perm: adminauth.PermAccounts, sensitive: true}, s.accountTOTPDisable)

	s.handle("GET /sessions", route{perm: adminauth.PermView}, s.sessions)
	s.handle("POST /sessions/{id}/close", route{perm: adminauth.PermView}, s.sessionClose)
	s.handle("POST /sessions/close-all", route{perm: adminauth.PermView}, s.sessionsCloseAll)

	s.handle("GET /audit-log", route{perm: adminauth.PermAudit}, s.auditLog)
	s.handle("GET /audit-log/{id}", route{perm: adminauth.PermAudit}, s.auditLogEntry)
	s.handle("GET /audit-log/export.csv", route{perm: adminauth.PermAudit}, s.auditLogExport)
	s.handle("GET /audit-log/export.json", route{perm: adminauth.PermAudit}, s.auditLogExport)
	s.handle("POST /audit-log/purge", route{perm: adminauth.PermAuditPurge, sensitive: true}, s.auditLogPurge)

	s.mountModules()

	// Everything else: 404 (after the session, so as to reveal nothing).
	s.handle("/", route{perm: adminauth.PermView}, func(w http.ResponseWriter, r *http.Request, c *Ctx) {
		s.renderError(w, r, c, http.StatusNotFound, c.T("Page not found"), c.T("This page does not exist in the admin."))
	})
}

func (s *Server) content(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if s.cfg.Content == nil {
		http.NotFound(w, r)
		return
	}
	s.cfg.Content.ServeHTTP(w, r)
}

// dashView is the home page.
type dashView struct {
	Setup         *setupView // the first steps; nil: none to show
	D             Dashboard
	Now           int64
	StartedAt     int64
	AdminAccounts int64
	AdminSessions int64
	Recent        []audit.Record
	CanAudit      bool
	// CanConfig reports whether the account reads the configuration (the operations listen
	// address).
	CanConfig bool
	// Files are the overlay files shown, those that need a look first (rejected, then pending or
	// partial, then applied); MoreFiles: those that do not, all without an alert.
	Files     []OverlayFile
	MoreFiles int
	// Home is the page above the "Server details" (home.go).
	Home homeView
	// Upcoming is the "Coming up" list; MoreUpcoming: the lines past its bound.
	Upcoming     []Upcoming
	MoreUpcoming int
}

// dashFilesMax is the number of overlay files listed on the dashboard; the rest is on the
// Overlay page.
const dashFilesMax = 12

// dashFiles returns the bounded list of the dashboard. Rejected, pending or partially applied
// files come first and are never cut by the bound.
func dashFiles(list []OverlayFile) (shown []OverlayFile, more int) {
	rank := func(f OverlayFile) int {
		switch f.Pill {
		case "err":
			return 0
		case "warn":
			return 1
		}
		return 2
	}
	shown = append(shown, list...)
	sort.SliceStable(shown, func(i, j int) bool { return rank(shown[i]) < rank(shown[j]) })
	keep := dashFilesMax
	for keep < len(shown) && rank(shown[keep]) < 2 {
		keep++
	}
	if keep < len(shown) {
		shown, more = shown[:keep], len(shown)-keep
	}
	return shown, more
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request, c *Ctx) {
	ctx := r.Context()
	now := s.auth.Now()
	v := dashView{Now: now.Unix(), D: Dashboard{Players: -1}}
	if !s.cfg.StartedAt.IsZero() {
		v.StartedAt = s.cfg.StartedAt.Unix()
	}
	if s.cfg.Dashboard != nil {
		dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		v.D = s.cfg.Dashboard(dctx)
		cancel()
	}
	var err error
	if v.AdminAccounts, err = adminauth.CountAccounts(ctx, s.auth.DB()); err != nil {
		s.fail(w, r, c, err)
		return
	}
	if v.AdminSessions, err = adminauth.CountLiveSessions(ctx, s.auth.DB(), now.Unix()); err != nil {
		s.fail(w, r, c, err)
		return
	}
	v.CanConfig = c.Account.Can(adminauth.PermConfig)
	if o := v.D.Overlay; o != nil {
		v.Files, v.MoreFiles = dashFiles(o.List)
	}
	v.Upcoming, v.MoreUpcoming = s.upcoming(ctx, c, now)
	if c.Account.Can(adminauth.PermAudit) {
		v.CanAudit = true
		if v.Recent, err = audit.List(ctx, s.auth.DB(), audit.Filter{Limit: 8}); err != nil {
			s.fail(w, r, c, err)
			return
		}
	}
	p := s.page(r, c, c.T("Hello, %s", c.Account.Name()))
	v.Home = s.home(ctx, c, now, v.D)
	if s.cfg.Setup != nil && c.Account.Can(adminauth.PermAccounts) {
		v.Setup = s.setup(ctx, c, prefers(r, c.HTTPS, "setup"))
	}
	p.Lead = v.Home.Lead
	Guide(p, v.Home.Advice, v.Home.Mood)
	p.Data = v
	s.render(w, r, http.StatusOK, "dashboard", p)
}

// systemView is the configuration, by group.
type systemView struct {
	Groups []settingGroup
}

type settingGroup struct {
	Title    string
	Settings []settingRow
}

// settingRow is a setting in the language of the reader.
type settingRow struct {
	Name, Value, Help string
	Secret            bool
}

func (s *Server) system(w http.ResponseWriter, r *http.Request, c *Ctx) {
	var v systemView
	if s.cfg.Settings != nil {
		idx := map[string]int{}
		for _, st := range s.cfg.Settings() {
			title := c.Text(st.Group)
			i, ok := idx[title]
			if !ok {
				i = len(v.Groups)
				idx[title] = i
				v.Groups = append(v.Groups, settingGroup{Title: title})
			}
			row := settingRow{Name: st.Name, Value: st.Value, Help: c.Text(st.Help), Secret: st.Secret}
			if !st.ValueText.IsZero() {
				row.Value = c.Text(st.ValueText)
			}
			v.Groups[i].Settings = append(v.Groups[i].Settings, row)
		}
	}
	p := s.page(r, c, c.T("Configuration"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Configuration")})
	p.Data = v
	s.render(w, r, http.StatusOK, "system", p)
}

// styleguideView is the component gallery.
type styleguideView struct {
	Icons    []string
	Swatches []swatch
	Now      int64
	Week     int64
	// Data of the admin components that take a list.
	Steps    []web.Step
	Checks   []web.Check
	Todos    []web.Todo
	Timeline web.Timeline
}

type swatch struct {
	Class, Name, Value string
	Use                i18n.Msg
}

var swatches = []swatch{
	{"sw-night-950", "--bf-night-950", "#041c22", tr.N("wells: fields and code")},
	{"sw-night-900", "--bf-night-900", "#031318", tr.N("page background")},
	{"sw-navy-800", "--bf-navy-800", "#06262e", tr.N("panels")},
	{"sw-navy-700", "--bf-navy-700", "#09333c", tr.N("raised surfaces, popovers")},
	{"sw-navy-600", "--bf-navy-600", "#0c3f49", tr.N("hover")},
	{"sw-ink-50", "--bf-ink-50", "#f3ecdc", tr.N("text")},
	{"sw-ink-200", "--bf-ink-200", "#cddcdb", tr.N("secondary text")},
	{"sw-ink-400", "--bf-ink-400", "#a3c4c9", tr.N("hints")},
	{"sw-gold-300", "--bf-gold-300", "#f8c862", tr.N("gold on hover")},
	{"sw-gold-400", "--bf-gold-400", "#f3b33d", tr.N("main action, selection")},
	{"sw-gold-700", "--bf-gold-700", "#a4651a", tr.N("dark gold")},
	{"sw-gold-900", "--bf-gold-900", "#5e4a1e", tr.N("deep gold")},
	{"sw-line-500", "--bf-line-500", "#4f8992", tr.N("field borders")},
	{"sw-line-700", "--bf-line-700", "#164049", tr.N("separators")},
	{"sw-blue-300", "--bf-blue-300", "#86ecff", tr.N("links, focus")},
	{"sw-blue-600", "--bf-blue-600", "#1f7f94", tr.N("teal")},
	{"sw-red-500", "--bf-red-500", "#ff9a8a", tr.N("danger")},
	{"sw-ok", "--bf-ok", "#63e6a1", tr.N("success")},
	{"sw-warn", "--bf-warn", "#ffa66b", tr.N("warning")},
	{"sw-err", "--bf-err", "#ff9a8a", tr.N("error")},
	{"sw-info", "--bf-info", "#86ecff", tr.N("information")},
}

func (s *Server) styleguide(w http.ResponseWriter, r *http.Request, c *Ctx) {
	icons := s.eng.IconNames()
	sort.Strings(icons)
	now := s.auth.Now()
	p := s.page(r, c, c.T("Component gallery"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Gallery")})
	p.Lead = c.T("The building blocks of these pages, for a developer: take one from here before writing a new one.")
	p.Data = styleguideView{Icons: icons, Swatches: swatches, Now: now.Unix(), Week: nextWeekly(now.Unix()),
		Steps: []web.Step{{Name: c.T("What##sample"), Note: c.T("a gift"), Href: "#components", Done: true},
			{Name: c.T("To whom"), Note: c.T("every player"), Href: "#components", Done: true},
			{Name: c.T("When##sample"), Current: true}, {Name: c.T("Read again")}},
		Checks: []web.Check{{Label: c.T("Name and price"), OK: true}, {Label: c.T("Pool: rates add up"), OK: true},
			{Label: c.T("Tile image"), Note: c.T("The game shows an empty tile without it."), Href: "#components"}},
		Todos: []web.Todo{
			{Severity: web.SeverityUrgent, Icon: "image", What: c.T("New Year Gem Summon has no tile"), Why: c.T("Players would see an empty place in the list of gates."),
				When: c.T("before Monday 00:00"), Href: "#components", Action: c.T("Choose the image")},
			{Severity: web.SeveritySoon, Icon: "calendar-days", What: c.T("No featured gate in the week of 4 January"), When: c.T("in 13 days"),
				Href: "#components", Action: c.T("Choose a gate")},
			{Severity: web.SeverityInfo, Icon: "download", What: c.T("Version 1.4.0 is out"), Href: "#components", Action: c.T("Read the notes")}},
		Timeline: web.Timeline{Caption: c.T("What is planned over four weeks"),
			Weeks: []web.TimelineWeek{{Label: "21/12", Note: c.T("this week"), Now: true}, {Label: "28/12"}, {Label: "04/01"}, {Label: "11/01"}},
			Rows: []web.TimelineRow{{Label: c.T("Gates"), Cells: [][]web.TimelineItem{{{Text: "Winter Summon", Href: "#components"}}, {{Text: "New Year Gem Summon", Note: c.T("tile image missing"), Gap: true}},
				{}, {{Text: "Heroes Across Time"}}}}}}}
	s.render(w, r, http.StatusOK, "styleguide", p)
}

// nextWeekly returns the next Monday at midnight, server time zone (weekly game rollover),
// for the gallery.
func nextWeekly(now int64) int64 { return gme.GameWeekStart(gme.GameWeekAt(now) + 1) }

// gamePagesView is the in-game pages served by this batch, as a preview.
type gamePagesView struct {
	Pages [][2]string
	Mod   Module
}

func (s *Server) gamePages(w http.ResponseWriter, r *http.Request, c *Ctx) {
	v := gamePagesView{}
	for _, m := range s.modules {
		if m.ID == "game-pages" {
			v.Mod = m
		}
	}
	if s.cfg.Preview != nil {
		v.Pages = s.cfg.Preview.PreviewPages()
	}
	p := s.page(r, c, c.T("In-game pages"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("In-game pages")})
	p.Data = v
	s.render(w, r, http.StatusOK, "game-pages", p)
}

// preview renders an in-game page for the phone frame (same origin, no script).
func (s *Server) preview(w http.ResponseWriter, r *http.Request, c *Ctx) {
	web.SetSecurityHeaders(w.Header(), web.SpaceAdmin, web.HeaderOptions{HTTPS: c.HTTPS, Preview: true})
	if s.cfg.Preview == nil || !s.cfg.Preview.RenderPreview(w, r, r.PathValue("page")) {
		s.renderError(w, r, c, http.StatusNotFound, c.T("Page not found"), c.T("This in-game page does not exist."))
	}
}
