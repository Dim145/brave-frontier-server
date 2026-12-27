package main

// Web interface (Go extension, docs/web.md): the common engine (internal/web), the WebView
// pages and the public site on the game port (each behind its switch), the admin on its
// own listener (BF_WEB_ADMIN_LISTEN).
//
// The admin modules (players, gates…) each register through a web_<module>.go file that
// adds its factory to webModules in an init(): no shared line needs editing.

import (
	"context"
	"html/template"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/content"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/i18n"
	"bfserver/internal/server"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/webgame"
	"bfserver/internal/webpublic"
)

// WebModuleDeps is what a module factory receives.
type WebModuleDeps struct {
	DB     *db.DB
	Log    *slog.Logger
	Auth   *adminauth.Service
	Engine *web.Engine
	// Content: the game files (thumbnails: Content.Has before showing one); batch W2.
	Content *content.Store
	// Cfg: the configuration (environment variables); Sessions: the live game sessions; batch
	// W3.
	Cfg      settings
	Sessions func() int
	// Game: the in-game pages (previews of the batch W9 announcements); nil without a page
	// engine.
	Game *webgame.Pages
	// Ctx: cancelled at server shutdown (gift campaign scheduler, batch W10); nil in tests.
	Ctx context.Context
}

// webModules holds the factories of the admin modules (one per web_<module>.go).
var webModules []func(WebModuleDeps) webadmin.Module

// webStack is what serve() plugs in.
type webStack struct {
	engine *web.Engine
	game   *webgame.Pages
	public *webpublic.Site
}

// gamePages and publicSite return the pages for server.Deps, nil when they are disabled (an
// interface carrying a nil pointer would not be nil).
func (w *webStack) gamePages() server.WebPages {
	if w == nil || w.game == nil {
		return nil
	}
	return w.game
}

func (w *webStack) publicSite() server.WebPages {
	if w == nil || w.public == nil {
		return nil
	}
	return w.public
}

// webInfo is what the pages read from the server (figures, switches), supplied by serve().
type webInfo struct {
	db        *db.DB
	sessions  func() int
	startedAt time.Time
}

// countPlayers returns the registered players; -1 if the database does not respond.
func countPlayers(ctx context.Context, d *db.DB) (n int64) {
	defer func() {
		if recover() != nil {
			n = -1
		}
	}()
	res, err := d.Exec(ctx, "SELECT COUNT(*) AS n FROM user_info;")
	if err != nil || res.Empty() {
		return -1
	}
	return res.At(0).Int64("n")
}

// nextResets returns the next daily and weekly (Monday) reset of the game, at midnight in
// the server time zone.
func nextResets(now int64) (daily, weekly int64) {
	daily = gme.NextGameDayStart(now)
	weekly = gme.GameWeekStart(gme.GameWeekAt(now) + 1)
	return daily, weekly
}

// newWebStack builds the engine and the pages of the game port, according to the switches.
// nil if the whole web interface is disabled (the game port stays the C++ one).
func newWebStack(cfg settings, cs *content.Store, info *webInfo, log *slog.Logger) (*webStack, error) {
	if !cfg.Web.enabled() {
		return nil, nil
	}
	var font *web.GameFont
	if cfg.Web.GameFont != "" {
		var err error
		if font, err = web.LoadGameFont(cfg.Web.GameFont); err != nil {
			return nil, err
		}
	}
	eng, err := web.New(web.Options{Log: log, DevDir: cfg.Web.DevDir, Art: web.NewArt(cs, log), GameFont: font,
		Version: forge.ServerCommit(), AdminPrefix: cfg.Web.AdminPrefix})
	if err != nil {
		return nil, err
	}
	st := &webStack{engine: eng}
	prepareCatalog(log) // batch W2 (web_catalog.go)
	if cfg.Web.GamePages {
		if st.game, err = webgame.New(gamePagesConfig(eng, info.db, cfg, log)); err != nil { // batch W11 (web_game.go)
			return nil, err
		}
	}
	if cfg.Web.Public {
		if st.public, err = webpublic.New(publicSiteConfig(eng, cs, info, cfg, log)); err != nil { // batch W12 (web_public.go)
			return nil, err
		}
	}
	log.Info("web interface", "game_pages", cfg.Web.GamePages, "public_site", cfg.Web.Public,
		"administration", cfg.Web.AdminListen != "", "lang", cfg.Web.Lang, "game_images", eng.Art().Class() != "")
	return st, nil
}

func (i *webInfo) sessionCount() int {
	if i == nil || i.sessions == nil {
		return 0
	}
	return i.sessions()
}

// gameNews returns the visible announcements (internal/gme/boot.NewsBoard) for the game
// page, in the language of the page: the HTML of the announcement (posts.json) as is, or its
// escaped text.
func gameNews(nowUnix uint64, lang string) (string, string, []webgame.Post) {
	page, posts := gmeboot.NewsBoard(nowUnix)
	return gamePosts(page, posts, lang)
}

// gamePosts returns the page and the announcements for the game page (served, or batch W9
// preview). The <article> fragment written by the admin (newsArticleBody, web_news.go) only
// gives its body there: the template already shows the title and the date. An announcement
// without a version in lang stays in English, and says so.
func gamePosts(page gmeboot.NewsPage, posts []gmeboot.NewsPost, lang string) (string, string, []webgame.Post) {
	out := make([]webgame.Post, 0, len(posts))
	for _, p := range posts {
		in := ""
		if lang != "en" && (lang != "fr" || !p.French()) {
			in = "en"
		}
		p = p.In(lang)
		body := template.HTML(p.HTML)
		if p.HTML == "" {
			body = template.HTML(strings.ReplaceAll(template.HTMLEscapeString(strings.ReplaceAll(p.Body, "\r", "")), "\n", "<br>"))
		} else if b, ok := newsArticleBody(p); ok {
			body = b
		}
		out = append(out, webgame.Post{ID: p.ID, Title: p.Title, Date: p.Start[:min(10, len(p.Start))], Body: body, Lang: in})
	}
	return page.Title, page.Empty, out
}

// startWebAdmin starts the web admin (BF_WEB_ADMIN_LISTEN), initial "admin" account
// included. Returns without doing anything if the listener is disabled.
func startWebAdmin(ctx context.Context, a *app, st *webStack, cs *content.Store, info *webInfo) error {
	cfg, log := a.cfg, a.log
	if cfg.Web.AdminListen == "" {
		return nil
	}
	audit.SetLogger(log)
	iterations := func() uint32 { return a.cache.ServerConfig().TransferPbkdf2Iterations }
	auth := adminauth.New(adminauth.Options{DB: a.db, Iterations: iterations, Log: log})
	created, generated, err := auth.EnsureDefaultAdmin(ctx, cfg.Web.AdminPassword)
	if err != nil {
		return err
	}
	switch {
	case created && generated != "":
		// Only once, at first startup: to be changed at the first login.
		log.Warn("initial admin account: " + adminauth.DefaultLogin + " / " + generated +
			"; to change at the first sign-in (BF_WEB_ADMIN_PASSWORD to choose it)")
	case created:
		log.Info("initial admin account created with BF_WEB_ADMIN_PASSWORD; to change at the first sign-in",
			"login", adminauth.DefaultLogin)
	case cfg.Web.AdminPassword != "":
		log.Info("BF_WEB_ADMIN_PASSWORD ignored: admin accounts already exist")
	}
	gamePages := st.game
	if gamePages == nil {
		if p, err := webgame.New(gamePagesConfig(st.engine, a.db, cfg, log)); err == nil {
			gamePages = p // preview possible even with in-game pages disabled
		}
	}
	deps := WebModuleDeps{DB: a.db, Log: log, Auth: auth, Engine: st.engine, Content: cs,
		Cfg: cfg, Sessions: info.sessionCount, Game: gamePages, Ctx: ctx}
	var modules []webadmin.Module
	for _, f := range webModules {
		modules = append(modules, f(deps))
	}
	var preview webadmin.Previewer
	if gamePages != nil {
		preview = freshPreview{gamePages}
	}
	dashboard := func(ctx context.Context) webadmin.Dashboard {
		daily, weekly := nextResets(time.Now().Unix())
		d := webadmin.Dashboard{Players: countPlayers(ctx, a.db), GameSessions: info.sessionCount(),
			BalanceRoot: a.cache.ServerConfig().BalanceRoot, Storage: cfg.Storage, Database: databaseLabel(cfg),
			NextDaily: daily, NextWeekly: weekly,
			Active24h: activePlayers24h(ctx, a.db), Week: catalogWeek(time.Now(), cs)} // batch W2 (web_catalog.go)
		if !a.cache.ServerConfig().RequireSessionToken {
			d.Warnings = append(d.Warnings, tr.N("BF_REQUIRE_SESSION_TOKEN=false: the game's login token is not required, which also weakens the Account page."))
		}
		for _, w := range proxyWarnings(cfg) {
			d.Warnings = append(d.Warnings, w.Msg)
		}
		d.Overlay, d.OverlayLate = overlayDashboard(ctx) // batches W3 and 129 (web_overlay.go)
		// The token JSON API (internal/admin): served by the operations listener, with a token.
		d.OpsListen, d.TokenAPI = cfg.AdminListen, cfg.AdminListen != "" && cfg.AdminToken != ""
		return d
	}
	// Admin MCP server (batch 131, web_mcp.go): nil when BF_MCP disables it.
	// Its dashboard also carries the warnings of the backups (web_backups.go), which the home page
	// has in its queue "To do".
	var srv *webadmin.Server // set below, before the first request
	mcpHandler := newMCPHandler(deps, func(ctx context.Context) webadmin.Dashboard {
		d := dashboard(ctx)
		d.Warnings = append(d.Warnings, backupWarnings()...)
		return d
	}, func(q string) []webadmin.Found {
		found, _ := srv.Find(q, nil)
		return found
	})
	srv, err = webadmin.New(webadmin.Config{Auth: auth, Engine: st.engine, Content: cs, Origin: cfg.Web.AdminOrigin,
		AllowHTTP: cfg.Web.AllowHTTP, RequireTOTP: cfg.Web.RequireTOTP, Lang: cfg.Web.AdminLang, TrustedProxies: cfg.Web.TrustedProxies, Settings: func() []webadmin.Setting { return webSettingsView(cfg) },
		Dashboard: dashboard, Pending: overlayPending, Todo: homeTodo(deps), Setup: firstSteps(deps), Home: homePage(deps), MCP: mcpHandler,
		Preview: preview, Modules: modules, Log: log, StartedAt: info.startedAt})
	if err != nil {
		return err
	}
	go func() {
		if err := webadmin.Serve(ctx, cfg.Web.AdminListen, srv.Handler(), log); err != nil && err != http.ErrServerClosed {
			log.Error("web admin listener", "error", err)
		}
	}()
	return nil
}

// freshPreview is the preview of the in-game pages in the admin, with the texts reloaded
// from the database (without the cache of the served pages: web_game.go).
type freshPreview struct{ *webgame.Pages }

func (p freshPreview) RenderPreview(w http.ResponseWriter, r *http.Request, key string) bool {
	return p.Pages.RenderPreview(w, r.WithContext(freshTexts(r.Context())), key)
}

// webSettingsView returns the configuration shown by the admin, secrets masked.
func webSettingsView(cfg settings) []webadmin.Setting {
	// mask returns the text shown for a secret (its length only); zero when it is not set.
	mask := func(v string) i18n.Msg {
		if v == "" {
			return i18n.Msg{}
		}
		return tr.M("set (%d characters)", len(v))
	}
	val := func(key, def string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return def
	}
	rows := []webadmin.Setting{
		{Group: tr.N("Server"), Name: "BF_LISTEN", Value: cfg.Listen, Help: tr.N("game port listener")},
		{Group: tr.N("Server"), Name: "BF_BASE_DIR", Value: cfg.BaseDir, Help: tr.N("base of the relative paths; in s3, the root of the bucket")},
		{Group: tr.N("Server"), Name: "BF_LOG_FORMAT", Value: cfg.LogFormat, Help: tr.N("log format (text, json)")},
		{Group: tr.N("Server"), Name: "BF_LOG_LEVEL", Value: cfg.LogLevel, Help: tr.N("log level")},
		{Group: tr.N("Server"), Name: "BF_SERVER_COMMIT", Value: forge.ServerCommit(), Help: tr.N("announced commit")},
		{Group: tr.N("Database"), Name: "BF_DB_DRIVER", Value: cfg.DBDriver, Help: tr.N("sqlite or postgres")},
		{Group: tr.N("Database"), Name: "BF_DB_PATH", Value: cfg.DBPath, Help: tr.N("SQLite file")},
		{Group: tr.N("Database"), Name: "DATABASE_URL", Value: databaseURLView(cfg), Help: tr.N("PostgreSQL connection (password masked)")},
		{Group: tr.N("Game data"), Name: "BF_STORAGE", Value: cfg.Storage, Help: tr.N("local (disk) or s3 (bucket)")},
		{Group: tr.N("Game data"), Name: "BF_ASSETS_DIRS", Value: strings.Join(cfg.AssetRoots, ":"), Help: tr.N("content roots")},
		{Group: tr.N("Game data"), Name: "BF_MST_ROOT", Value: cfg.MstRoot, Help: tr.N("MST tables")},
		{Group: tr.N("Game data"), Name: "BF_ARCHIVE_ROOT", Value: cfg.ArchiveRoot, Help: tr.N("archives")},
		{Group: tr.N("Game data"), Name: "BF_SYSTEM_ROOT", Value: cfg.SystemRoot, Help: tr.N("brave_slots.json")},
		{Group: tr.N("Game data"), Name: "BF_BALANCE_ROOT", Value: cfg.BalanceRoot, Help: tr.N("overlay, reloaded hot (empty: disabled)")},
		{Group: tr.N("Game data"), Name: "BF_FILES_RELOAD", Value: filesReloadView(cfg.FilesReload), Help: tr.N("relisting of the game files and check of the missing files found again (X23; 0: by hand only)")},
		{Group: tr.N("Game data"), Name: "BF_PLACEHOLDER_REPAIR", Value: strconv.FormatBool(cfg.PlaceholderRepair), Help: tr.N("a missing image found again is announced to the client, which deletes the replacement image it kept (X25)")},
		{Group: tr.N("Game data"), Name: "BF_S3_ENDPOINT", Value: cfg.S3.Endpoint, Help: tr.N("S3 service")},
		{Group: tr.N("Game data"), Name: "BF_S3_BUCKET", Value: cfg.S3.Bucket, Help: tr.N("bucket")},
		{Group: tr.N("Game data"), Name: "BF_S3_ACCESS_KEY", ValueText: mask(cfg.S3.AccessKey), Secret: cfg.S3.AccessKey != "", Help: tr.N("access key")},
		{Group: tr.N("Game data"), Name: "BF_S3_SECRET_KEY", ValueText: mask(cfg.S3.SecretKey), Secret: cfg.S3.SecretKey != "", Help: tr.N("secret key")},
		{Group: tr.N("/dls and pages"), Name: "BF_PUBLIC_HOST", Value: cfg.Dls.PublicHost, Help: tr.N("host announced by /dls (empty: the requested host)")},
		{Group: tr.N("/dls and pages"), Name: "BF_WEB_BASE_URL", Value: cfg.WebBaseURL, Help: tr.N("public address of the web pages")},
		{Group: tr.N("/dls and pages"), Name: "BF_ACCOUNT_REMINDER", Value: strconv.FormatBool(cfg.AccountReminder), Help: tr.N("\"Secure your account?\" reminder")},
		{Group: tr.N("/dls and pages"), Name: "BF_LANGUAGES", Value: strings.Join(cfg.Languages, ","), Help: tr.N("languages of the language screen of the patched client (none: English only); fr only if the client texts are taken (X13)")},
		{Group: tr.N("/dls and pages"), Name: "BF_SHOP", Value: strconv.FormatBool(cfg.Shop), Help: tr.N("shop page (/bf/web/shop) and its link on the Account page (batch B3, X15)")},
		{Group: tr.N("Game rules"), Name: "BF_REQUIRE_SESSION_TOKEN", Value: val("BF_REQUIRE_SESSION_TOKEN", "true"), Help: tr.N("login token required")},
		{Group: tr.N("Game rules"), Name: "BF_TRANSFER_PBKDF2_ITERATIONS", Value: val("BF_TRANSFER_PBKDF2_ITERATIONS", "600000"), Help: tr.N("PBKDF2 iterations (player and admin accounts)")},
		{Group: tr.N("Game rules"), Name: "BF_SESSION_TIMEOUT", Value: val("BF_SESSION_TIMEOUT", "1200"), Help: tr.N("seconds before a game session is forgotten")},
		{Group: tr.N("Game rules"), Name: "BF_VORTEX_WEEKEND_OPENS_ALL", Value: val("BF_VORTEX_WEEKEND_OPENS_ALL", "false"), Help: tr.N("the weekend opens the whole Vortex")},
		{Group: tr.N("Game rules"), Name: "BF_LOCK_FIXES", Value: strconv.FormatBool(cfg.LockFixes), Help: tr.N("Ishgria after its required mission, text of the Colosseum lock (E27, E28; false: the C++ responses)")},
		{Group: tr.N("Game rules"), Name: "BF_GACHA_PRELOAD", Value: strconv.FormatBool(cfg.GachaPreload), Help: tr.N("GachaList announces the featured tiles of the next week, closed until Monday: their image is downloaded in advance (E43; false: the C++ response)")},
		{Group: tr.N("Game rules"), Name: "BF_TILE_PAD", Value: strconv.FormatBool(cfg.TilePad), Help: tr.N("GachaList sends, for the first tile shown, a padded variant of its image when the image lacks the transparent band the game draws under the Back bar (E60; false: the C++ response)")},
		{Group: tr.N("Game rules"), Name: "BF_SCENARIO_REPLAY", Value: strconv.FormatBool(cfg.ScenarioReplay), Help: tr.N("GetScenarioPlayingInfo declares as seen the scenarios of the won missions and of their dungeons: Randall's Gate of memories lists them (E47; false: the C++ response)")},
		{Group: tr.N("Game rules"), Name: "BF_VORTEX_COUNTDOWN", Value: strconv.FormatBool(cfg.VortexCountdown), Help: tr.N("The Vortex dungeons that will close (day rotation, rules.json windows) show their time left on their banner (E52; false: the C++ response)")},
		{Group: tr.N("Game rules"), Name: "BF_VORTEX_ORDER", Value: strconv.FormatBool(cfg.VortexOrder), Help: tr.N("The areas inside a Vortex category are listed in display order, as at the root (E54; false: the C++ table order)")},
		{Group: tr.N("Game rules"), Name: "BF_KEEP_UNIT_CHOICES", Value: strconv.FormatBool(cfg.KeepUnitChoices), Help: tr.N("A favorite or an alternate artwork chosen on a unit opened from the home screen is kept: HomeInfo sends the list of units only when it has changed (E62; false: the C++ response)")},
		{Group: tr.N("Game rules"), Name: "BF_GUILD_RAID", Value: strconv.FormatBool(cfg.GuildRaid), Help: tr.N("guild raids (\"Guild Events\") for the fixed client, real-time hub compatible with Pusher on the game port (false: the E26 rejection)")},
		{Group: tr.N("Game rules"), Name: "BF_GUILD_RAID_KEY", ValueText: mask(cfg.GuildRaidKey), Secret: cfg.GuildRaidKey != "", Help: tr.N("secret of the channels and signatures of the guild raid hub (empty: random, changes at each restart)")},
		{Group: tr.N("Web interface"), Name: "BF_WEB_ADMIN_LISTEN", Value: cfg.Web.AdminListen, Help: tr.N("listener of this admin")},
		{Group: tr.N("Web interface"), Name: "BF_WEB_ADMIN_PASSWORD", ValueText: mask(cfg.Web.AdminPassword), Secret: cfg.Web.AdminPassword != "", Help: tr.N("initial password (ignored once an account is created)")},
		{Group: tr.N("Web interface"), Name: "BF_WEB_ADMIN_ORIGIN", Value: cfg.Web.AdminOrigin, Help: tr.N("public origin of the admin")},
		{Group: tr.N("Web interface"), Name: "BF_WEB_ADMIN_ALLOW_HTTP", Value: strconv.FormatBool(cfg.Web.AllowHTTP), Help: tr.N("HTTP allowed outside the local loopback")},
		{Group: tr.N("Web interface"), Name: "BF_WEB_ADMIN_REQUIRE_TOTP", Value: strconv.FormatBool(cfg.Web.RequireTOTP), Help: tr.N("two-factor authentication required from every admin account")},
		{Group: tr.N("Web interface"), Name: "BF_WEB_TRUSTED_PROXIES", Value: val("BF_WEB_TRUSTED_PROXIES", ""), Help: tr.N("trusted proxies (X-Forwarded-*)")},
		{Group: tr.N("Web interface"), Name: "BF_WEB_GAME_PAGES", Value: strconv.FormatBool(cfg.Web.GamePages), Help: tr.N("pages of the game's WebView")},
		{Group: tr.N("Web interface"), Name: "BF_WEB_PUBLIC", Value: strconv.FormatBool(cfg.Web.Public), Help: tr.N("public site")},
		{Group: tr.N("Web interface"), Name: "BF_WEB_LANG", Value: cfg.Web.Lang, Help: tr.N("default language of the public site")},
		{Group: tr.N("Web interface"), Name: "BF_WEB_GAME_FONT", Value: cfg.Web.GameFont, Help: tr.N("game font (optional)")},
		{Group: tr.N("Web interface"), Name: "BF_WEB_POWER_FILE", Value: cfg.Web.PowerFile, Help: tr.N("power rating on the record of a unit (optional)")},
		{Group: tr.N("Web interface"), Name: "BF_WEB_POWER_SOURCE", Value: cfg.Web.PowerSource, Help: tr.N("source of the rating, quoted under it")},
		{Group: tr.N("Web interface"), Name: "BF_WEB_POWER_SOURCE_URL", Value: cfg.Web.PowerSourceURL, Help: tr.N("link of the source of the rating")},
		{Group: tr.N("Web interface"), Name: "BF_WEB_DEV_DIR", Value: cfg.Web.DevDir, Help: tr.N("development: templates reread from the disk")},
		{Group: tr.N("Web interface"), Name: "BF_WEB_RESTART", Value: strconv.FormatBool(cfg.Web.Restart), Help: tr.N("\"Restart\" in the admin (exit 3, restarted by Docker)")},
		{Group: tr.N("Web interface"), Name: "BF_MCP", Value: strconv.FormatBool(cfg.Web.MCP), Help: tr.N("admin MCP server at /mcp of this listener (keys: System › MCP keys)")},
		{Group: tr.N("Web interface"), Name: "BF_IMAGEGEN", Value: strconv.FormatBool(cfg.Web.ImageGen), Help: tr.N("AI image generation of the workshop: \"Image generation\" module, its worker and its metrics")},
		{Group: tr.N("Web interface"), Name: "BF_IMAGEGEN_FAL_KEY_FILE", Value: cfg.Web.ImageGenKey, Help: tr.N("file of the fal.ai API key (Docker secret), used instead of the key set in the admin")},
		{Group: tr.N("Operations"), Name: "BF_ADMIN_LISTEN", Value: cfg.AdminListen, Help: tr.N("listens on /metrics, /healthz, /admin/ (JSON API)")},
		{Group: tr.N("Operations"), Name: "BF_HUGE_PAGES", Value: strconv.FormatBool(cfg.HugePages), Help: tr.N("transparent huge pages of the kernel for the memory of the server; false: it does without them, so that the memory it gave back is not gathered again")},
		{Group: tr.N("Operations"), Name: "BF_ADMIN_TOKEN", ValueText: mask(cfg.AdminToken), Secret: cfg.AdminToken != "", Help: tr.N("token of the JSON API (empty: disabled)")},
	}
	// The path prefix, shown only if it is set: without it, the page stays the one from
	// before, byte for byte.
	if cfg.Web.AdminPrefix != "" {
		for i, row := range rows {
			if row.Name == "BF_WEB_ADMIN_ORIGIN" {
				rows = append(rows[:i+1], append([]webadmin.Setting{{Group: tr.N("Web interface"), Name: "BF_WEB_ADMIN_PREFIX",
					Value: cfg.Web.AdminPrefix, Help: tr.N("path prefix of the admin (the proxy passes it as is)")}}, rows[i+1:]...)...)
				break
			}
		}
	}
	return rows
}

// databaseURLView returns DATABASE_URL without its password.
func databaseURLView(cfg settings) string {
	if cfg.DatabaseURL == "" {
		return ""
	}
	return redactURL(cfg.DatabaseURL)
}
