// Command bfserver is the Brave Frontier Global 2.19.6.0 private server, a faithful port of
// joppe2001's C++ server (docs/faithful-port.md).
//
//	bfserver serve              starts the server (default)
//	bfserver migrate            creates or updates the database (SQLite or PostgreSQL), then exits
//	bfserver healthcheck [url]  for the Docker HEALTHCHECK (no shell in the image)
//	bfserver import-sqlite [-replace] file.sqlite
//	                            copies a SQLite database into the PostgreSQL DATABASE_URL
//	bfserver admin-reset-password <username>
//	                            web admin recovery: a new temporary password
//	                            for an existing admin account (docs/web.md)
//	bfserver export-content <file|->
//	bfserver import-content <file|->
//	                            admin contents in the database (texts, bounties, campaigns,
//	                            shop), without player data: export, and import into a
//	                            new database (content_export.go, docs/operations.md § 8)
//
// Configuration through environment variables only (settings.go), in place of
// drogon's config.json. The database is SQLite (default) or PostgreSQL (BF_DB_DRIVER,
// database.go); the game data comes from disk or from an S3 bucket (BF_STORAGE,
// storage.go).
//
// Startup, in the C++ order (standalone_frontend/main.cpp, drogon/GimuServer.cpp):
// configuration, GimuServer plugin (dumps, cache, archives, gme and forge
// loaders), database (SQLite PRAGMAs or PostgreSQL connection, migrations), post-migration
// steps, HTTP listening.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	// The time zone database (TZ, intended deviation E44): the scratch image has no
	// /usr/share/zoneinfo.
	_ "time/tzdata"

	"bfserver/internal/admin"
	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/config"
	"bfserver/internal/content"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/guildraid"
	"bfserver/internal/gme/handlers"
	_ "bfserver/internal/gme/handlers/all" // registers the ported handlers
	ginventory "bfserver/internal/gme/inventory"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/gme/summon"
	"bfserver/internal/metrics"
	"bfserver/internal/playeraccount"
	"bfserver/internal/realtime"
	"bfserver/internal/server"
	"bfserver/internal/tileband"
)

// gme::SessionError must be recognized by the handler dispatch.
var _ handlers.SessionFailure = (*gme.SessionError)(nil)

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve()
	case "migrate":
		err = migrate()
	case "healthcheck":
		err = healthcheck()
	case "import-sqlite":
		err = importSQLite()
	case "admin-reset-password":
		err = adminResetPassword()
	// export-contenus and import-contenus: the former names of the two commands, still
	// accepted for one release.
	case "export-content", "export-contenus":
		err = exportContents()
	case "import-content", "import-contenus":
		err = importContents()
	case "push-keys":
		err = pushKeys()
	default:
		err = fmt.Errorf("unknown command %q (serve, migrate, healthcheck, import-sqlite, admin-reset-password, export-content, import-content, push-keys)", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "bfserver:", err)
		os.Exit(1)
	}
	// Restart requested from the admin (BF_WEB_RESTART, web_overlay.go): clean shutdown
	// done, exit code 3 makes Docker restart the container.
	if cmd == "serve" && restartRequested.Load() {
		os.Exit(restartExitCode)
	}
}

func newLogger(c settings) *slog.Logger {
	var level slog.Level
	_ = level.UnmarshalText([]byte(c.LogLevel))
	opts := &slog.HandlerOptions{Level: level}
	if c.LogFormat == "json" {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}

// app is what startup has prepared.
type app struct {
	cfg   settings
	log   *slog.Logger
	db    *db.DB
	cache *cache.ServerCache
}

// boot does everything that precedes listening.
func boot(ctx context.Context) (*app, error) {
	cfg, err := loadSettings()
	if err != nil {
		return nil, err
	}
	// The server's time zone (TZ, UTC by default; intended deviation E44), before any read
	// of the time: gme.LocalZone and the pages read time.Local.
	time.Local = cfg.Zone
	log := newLogger(cfg)
	slog.SetDefault(log)
	zoneAbbr, zoneOffset := gme.ZoneAbbrev(time.Now().Unix())
	log.Info("server time zone", "TZ", cfg.Zone.String(), "abbreviation", zoneAbbr, "offset_s", zoneOffset)
	// A reverse proxy missing from BF_WEB_TRUSTED_PROXIES (ACC-4, MCP-5, ADMAUTH-1): a warning only.
	logProxyWarnings(log, cfg)
	handlers.SetLogger(log)
	gme.SetLogger(log)
	forge.SetLogger(log)
	forge.SetGme(forgeGme())
	// Storage of the game files (BF_STORAGE: local or s3), before any read.
	if err := setupStorage(cfg, log); err != nil {
		return nil, err
	}
	// relative forge-clears.jsonl: the directory where the C++ does chdir.
	forge.SetClearsBaseDir(cfg.BaseDir)
	// Batch L1: drogon's getDocumentRoot() (MstVersions: game_content/content) and the
	// current directory of the C++ (relative balance_root: announcements, published MST
	// tables).
	gmeboot.SetDirs(cfg.AssetRoots[0], cfg.BaseDir)
	// Go extension (X9): where the client tables are (<root>/mst), for
	// server/client_units.json. Without this file, nothing is read there.
	forge.SetClientAssetRoots(cfg.AssetRoots)
	// Its AES keys (BF_CLIENT_MST_KEYS; empty: those of today's client).
	forge.SetClientTableKeys(cfg.ClientMstKeys)
	// Go extension (X10): the image's archive, which an entry of this file does not replace.
	forge.SetClientArchiveRoot(resolveDir(cfg.BaseDir, cfg.ArchiveRoot))
	// Go extension (X13): server/client_texts.json is taken only if BF_LANGUAGES offers its
	// language (the served column and the offered language go together).
	forge.SetClientLanguages(cfg.Languages)
	a := &app{cfg: cfg, log: log}

	// GimuServer::initAndStart.
	var serverObj config.Value
	archiveOpts := archive.Options{BaseDir: cfg.BaseDir, Forge: forge.ArchiveHooks(), Log: log}
	plugin := map[string]server.BootStep{
		"ServerCache::Setup": func(context.Context) error {
			var err error
			if serverObj, err = serverSection(cfg); err != nil {
				return err
			}
			c := cache.New()
			if err := c.Setup(serverObj, cache.Options{BaseDir: cfg.BaseDir,
				BindHostname: bindHostname(cfg.Listen), Log: log, Forge: forge.CacheHooks(),
				Features: &cfg.Features, NoticeInfo: &cfg.Notice, PlateScan: cfg.VortexCountdown}); err != nil {
				return err
			}
			cache.SetInstance(c)
			a.cache = c
			return nil
		},
		"UnitArchiver::setup": func(context.Context) error {
			archive.UnitArchiverInstance().Setup(serverObj, archiveOpts)
			return nil
		},
		// The balance overrides have replaced unit_mst rows: the archive
		// takes the same stats before anyone reads it.
		"UnitArchiver::applyBalanceStats": func(context.Context) error {
			archive.UnitArchiverInstance().ApplyBalanceStats(a.cache.BalanceTunedUnits())
			return nil
		},
		"MissionArchiver::setup": func(ctx context.Context) error {
			archive.MissionArchiverInstance().Setup(ctx, serverObj, a.cache, archiveOpts)
			return nil
		},
		"GachaArchiver::setup": func(context.Context) error {
			archive.GachaArchiverInstance().Setup(serverObj, a.cache, archiveOpts)
			return nil
		},
		// Batch L4: the daily wheel, the mystery chests and Brave Slots, hand-written data
		// of the archive.
		"gme::loadDailySpinArchive": func(context.Context) error {
			summon.LoadDailySpinArchive(resolveDir(cfg.BaseDir, cfg.ArchiveRoot))
			return nil
		},
		"gme::loadMysteryChestArchive": func(context.Context) error {
			summon.LoadMysteryChestArchive(resolveDir(cfg.BaseDir, cfg.ArchiveRoot))
			return nil
		},
		"gme::loadBraveSlotArchive": func(context.Context) error {
			summon.LoadBraveSlotArchive(resolveDir(cfg.BaseDir, cfg.ArchiveRoot))
			return nil
		},
		// Batch L2: the Summoner's Journal (hand-written archive).
		"gme::loadSummonerJournalArchive": func(context.Context) error {
			ginventory.LoadSummonerJournalArchive(resolveDir(cfg.BaseDir, cfg.ArchiveRoot))
			return nil
		},
		// After UnitArchiver::setup: the friend list walks the unit archive.
		"gme::loadFriendArchive": func(context.Context) error {
			gme.LoadFriendArchive(resolveDir(cfg.BaseDir, cfg.ArchiveRoot))
			return nil
		},
		// Batch L4 (order of server.PluginSteps: after the login campaign): the
		// weekly 6★ selector (unit archive), the unit picks (unit and gate
		// archives, race_pick.json), then the featured banners (gate archive
		// and static rail of the cache).
		"gme::loadSelectorRotation": func(context.Context) error {
			summon.LoadSelectorRotation()
			return nil
		},
		"gme::loadUnitPick": func(context.Context) error {
			summon.LoadUnitPick(resolveDir(cfg.BaseDir, cfg.ArchiveRoot))
			return nil
		},
		"gme::loadSummonRotation": func(context.Context) error {
			summon.LoadSummonRotation(resolveDir(cfg.BaseDir, cfg.ArchiveRoot))
			return nil
		},
		// Batch L8: the login calendar; then the event rotation (mission -> dungeon
		// index of the cache) before the Bazaar, which merges and checks its offers.
		"gme::loadLoginCampaignArchive": func(context.Context) error {
			events.LoadLoginCampaignArchive(resolveDir(cfg.BaseDir, cfg.ArchiveRoot))
			return nil
		},
		"gme::loadEventRotation": func(context.Context) error {
			return events.LoadEventRotation(resolveDir(cfg.BaseDir, cfg.ArchiveRoot))
		},
		"gme::loadExchangeArchive": func(context.Context) error {
			return events.LoadExchangeArchive(resolveDir(cfg.BaseDir, cfg.ArchiveRoot))
		},
		// Overrides: each loader has had its chance; a file of server/mst or
		// server/archive that none has read is reported in forgeStatus.php.
		"forge::finishMstLoads": func(context.Context) error {
			forge.FinishMstLoads()
			return nil
		},
		"forge::reportUnusedMstOverlays": func(context.Context) error {
			forge.ReportUnusedMstOverlays()
			return nil
		},
		"forge::reportUnusedArchiveOverlays": func(context.Context) error {
			forge.ReportUnusedArchiveOverlays()
			return nil
		},
		// rules.json read once here (all the tables it is checked against
		// are loaded), then hot-reloaded by forge.Rules().
		"forge::loadRulesAtBoot": func(context.Context) error {
			forge.LoadRulesAtBoot()
			return nil
		},
		// starter.json: checked against the unit archive and item_mst, loaded.
		"forge::loadStarterAtBoot": func(context.Context) error {
			forge.LoadStarterAtBoot()
			return nil
		},
		// Go extension (X8, docs/intended-deviations.md): server/raids.json, the original raids,
		// validated against the raid tables, item_mst and the archives (AI, units), loaded.
		// Without a file: nothing is read or logged.
		"forge::loadRaidsAtBoot": func(context.Context) error {
			forge.LoadRaidsAtBoot(gmeraid.OriginSource())
			return nil
		},
		// Go extension (X13): server/client_texts.json, the French column of the
		// client's dictionaries, validated against F_RESOURCE_MST and the content dictionaries
		// (mst_root is known: the tables are loaded). Without a file: nothing is read.
		"forge::loadClientTextsAtBoot": func(context.Context) error {
			forge.LoadClientTextsAtBoot(forge.ClientMstRoot())
			return nil
		},
		// The per-quest aggregates of the difficulty log (forgeClears.php).
		"forge::clears::loadAtBoot": func(context.Context) error {
			forge.ClearsLoadAtBoot()
			return nil
		},
		"forge::setBootInfo": func(context.Context) error {
			forge.SetBootInfo(forge.BalanceRoot(), time.Now().Unix())
			return nil
		},
	}
	if err := server.InitAndStart(ctx, cfg.ExtraLog, plugin, log); err != nil {
		return nil, err
	}

	// registerBeginningAdvice: database opened (SQLite with its PRAGMAs, or PostgreSQL per
	// BF_DB_DRIVER), then migrations.
	d, err := openDatabase(cfg, log)
	if err != nil {
		return nil, err
	}
	a.db = d
	handlers.SetDb(d)
	gme.SetDb(d)
	// MigrationManager::RunMigrations reads gme (game day, clocks, Elgif) and the cache.
	env := &db.MigrationEnv{}
	gme.FillMigrationEnv(env)
	a.cache.FillMigrationEnv(env)
	if err := d.Migrate(ctx, env); err != nil {
		d.Close()
		return nil, err
	}
	advice := map[string]server.BootStep{
		// The recorded day shifts, read before any request; an error
		// prevents startup.
		"gme::loadDayShifts": func(ctx context.Context) error { return gme.LoadDayShifts(ctx, d) },
		// Batch L2: owned units realigned on the effective unit_mst (BalanceSync.cpp);
		// never throws (a failure is logged and rolled back).
		"gme::syncUnitStatBasis": func(ctx context.Context) error {
			ginventory.SyncUnitStatBasis(ctx, d)
			return nil
		},
	}
	if err := server.RunBootSteps(ctx, server.BeginningAdviceSteps, advice, log); err != nil {
		d.Close()
		return nil, err
	}
	return a, nil
}

func serve() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Before anything is loaded: the process does without transparent huge pages, unless
	// BF_HUGE_PAGES=true (thp_linux.go). A value that does not parse is refused by boot.
	var hugePagesErr error
	if keep, _ := envBool("BF_HUGE_PAGES"); keep == nil || !*keep {
		hugePagesErr = disableHugePages()
	}
	a, err := boot(ctx)
	if err != nil {
		return err
	}
	defer a.db.Close()
	cfg, log := a.cfg, a.log
	if hugePagesErr != nil {
		log.Warn("transparent huge pages left on: the kernel refused to turn them off for the server", "error", hugePagesErr)
	}
	defer closeStorage(log)

	balanceRoot := a.cache.ServerConfig().BalanceRoot
	if balanceRoot != "" && !filepath.IsAbs(balanceRoot) {
		balanceRoot = filepath.Join(cfg.BaseDir, balanceRoot)
	}
	// Creation workshop (batches AT1 and AT2, docs/web/workshop.md): its published files,
	// as the last content root when it exists at startup (no game file hidden).
	contentRoots := withWorkshopRoot(cfg.AssetRoots, balanceRoot, log)
	cs, err := content.New(contentRoots, log)
	if err != nil {
		return err
	}
	// Go extension X41: a file of quest dialogues names the scripts the game lacks. The files are
	// read now, not at the first script a player asks for (a few hundred on a bucket take seconds).
	forge.SetClientScriptNames(cs.HasName)
	go forge.GetClientScriptsStatus()
	// Go extension X24: the record of the missing files, in the database (written every 30 s,
	// and once more at the end, before the database closes).
	if err := cs.SetInventory(ctx, a.db); err != nil {
		log.Warn("missing-files record unavailable: the list stays in memory", "error", err)
	}
	registerContentMetrics(cs)
	defer func() {
		end, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := cs.FlushMisses(end); err != nil {
			log.Warn("missing-files record: last write failed", "error", err)
		}
	}()
	// Web interface (Go extension, docs/web.md): nil if everything is disabled.
	info := &webInfo{db: a.db, startedAt: time.Now()}
	ws, err := newWebStack(cfg, cs, info, log)
	if err != nil {
		return err
	}
	if ws != nil && ws.public != nil {
		ws.public.Start(ctx) // the home page's party sprites, composed in advance
	}
	log.Info("game handlers", "ported", len(handlers.Ported()), "stubs", len(handlers.Stubs()),
		"requests", len(handlers.Entries()))

	// /dls: the cache body; without BF_PUBLIC_HOST, the requested host (Go extension).
	dls := func(*http.Request) ([]byte, error) { return []byte(a.cache.Dls()), nil }
	if cfg.Dls.PublicHost == "" {
		if dls, err = server.NewDls(cfg.Dls); err != nil {
			return err
		}
	}
	// Seasonal themes (Go extension X19, cmd/bfserver/themes.go): files, the
	// F_RELOAD_FILE_MST table and the title screen background of the served theme;
	// nothing without a switch.
	startThemes(ctx, a, cs, balanceRoot, log)
	dls = themedDls(dls, cfg.Dls)
	// Player accounts (Go extension, docs/accounts.md): the address of the Account page, and
	// the patched client's "Secure your account?" reminder (step 3).
	playeraccount.SetPageBase(cfg.WebBaseURL, cfg.Dls.PublicHost)
	playeraccount.SetReminder(cfg.AccountReminder)
	// Shop (batch B5): the Gems button of the --shop patched client opens the shop
	// page when it is served (BF_SHOP); otherwise TransferCodeIssue rejects "#shop" and "#boutique".
	playeraccount.SetShopPage(shopPageService(cfg, a.db, log) != nil)
	// Fixed game locks (intended deviations E27 and E28): Ishgria after its required mission,
	// the text of the Colosseum window; BF_LOCK_FIXES=false: the C++ responses.
	gme.SetLockFixes(cfg.LockFixes)
	// Summon rail (intended deviation E43): GachaList announces the featured tiles of the
	// next week, closed until Monday; BF_GACHA_PRELOAD=false: the C++ response. A tile
	// whose image is missing from the content is not announced: the client would keep
	// its placeholder.
	summon.SetPreloadTiles(cfg.GachaPreload)
	summon.SetPreloadImageCheck(cs.HasName)
	// First summon tile (intended deviation E60): GachaList sends the padded variant of its
	// image when the image lacks the band the client draws under the Back bar; the content
	// store generates it, once per image. BF_TILE_PAD=false: the C++ response.
	if cfg.TilePad {
		padder := tileband.New(cs.ReadName, cs.Generation)
		summon.SetFirstTilePadder(padder.FirstTile)
		cs.SetGenerated(padder.Serve)
	}
	// Go extension X23: ai.json and raids.json checked every 2 s, the storage and the names
	// relisted every BF_FILES_RELOAD (and on demand), the missing files found again.
	startFilesReload(ctx, cs, cfg.FilesReload, log)
	// Gate of memories (intended deviation E47): the scenarios of won missions are declared
	// seen; BF_SCENARIO_REPLAY=false: the C++ response.
	gme.SetScenarioReplay(cfg.ScenarioReplay)
	// Vortex countdown (intended deviation E52): the dungeons that will close show their
	// time left; BF_VORTEX_COUNTDOWN=false: the C++ PermitPlace.
	gme.SetVortexCountdown(cfg.VortexCountdown)
	// Vortex order (intended deviation E54): the areas inside a category in display order;
	// BF_VORTEX_ORDER=false: the C++ area table.
	gme.SetVortexOrder(cfg.VortexOrder)
	// Unit choices (intended deviation E62): HomeInfo no longer overwrites a favorite or an
	// artwork the client has not sent yet; BF_KEEP_UNIT_CHOICES=false: the C++ HomeInfo.
	gme.SetKeepUnitChoices(cfg.KeepUnitChoices)
	// Guild raids (Go extension, BF_GUILD_RAID): disabled by default, no hub and no Pusher key.
	guildraid.SetEnabled(cfg.GuildRaid)
	var realtimeHub server.WebPages
	if cfg.GuildRaid {
		// The mode's key: BF_GUILD_RAID_KEY, otherwise the one kept in the database (created
		// at first startup); channels and signatures thus survive a restart.
		key := cfg.GuildRaidKey
		if key == "" {
			if key, err = guildraid.LoadOrCreateKey(ctx, a.db); err != nil {
				return fmt.Errorf("guild raids: hub key: %w", err)
			}
		}
		guildraid.SetChannelKey(guildraid.DeriveKey(key, "channels"))
		trusted := cfg.Web.TrustedProxies
		h := guildraid.NewHub(a.db, realtime.Config{Log: log, Secret: guildraid.DeriveKey(key, "signatures"),
			ClientIP: guildRaidClientKey(trusted)})
		guildraid.SetHub(h)
		realtimeHub = h
		defer h.Close()
		metrics.RegisterGauge("bf_guild_raid_connections", "Guild raids: open WebSocket connections.",
			func() float64 { return float64(h.Stats().Conns) })
		metrics.RegisterGauge("bf_guild_raid_channels", "Guild raids: open presence channels.",
			func() float64 { return float64(h.Stats().Channels) })
		metrics.RegisterGauge("bf_guild_raid_subscriptions_total", "Guild raids: successful subscriptions since startup.",
			func() float64 { return float64(h.Stats().Subscribed) })
		metrics.RegisterGauge("bf_guild_raid_refused_total", "Guild raids: connections and subscriptions rejected since startup.",
			func() float64 { s := h.Stats(); return float64(s.Refused + s.AuthRefused) })
		metrics.RegisterGauge("bf_guild_raid_messages_total", "Guild raids: relayed events and server messages since startup.",
			func() float64 { s := h.Stats(); return float64(s.Relayed + s.Published) })
		metrics.RegisterGauge("bf_guild_raid_dropped_events_total", "Guild raids: client events the relay rule dropped since startup.",
			func() float64 { return float64(h.Stats().Dropped) })
		metrics.ReserveRoutes(realtime.AppPathPrefix+guildraid.AppKey, realtime.AuthPath)
		// The mode's data (batch R3): <balance_root>/server/guild_raid.json. Missing or
		// rejected: the guild's research center stays empty, as with the mode disabled.
		if err := guildraid.LoadContent(balanceRoot); err != nil {
			log.Warn("guild raids: " + guildraid.ContentPath + " rejected: " + err.Error())
		} else {
			log.Info("guild raids: data " + guildraid.ContentPath + " : " + guildraid.ContentStatus())
		}
	}
	// Shop, native channel (batch B4, X15): the bundles of the Shop menu, with BF_SHOP.
	enableNativeShop(cfg, a.db, log)
	// Push notifications (BF_PUSH, docs/push-notifications.md): disabled by default.
	pushPages, err := startPush(ctx, cfg, a.db, log)
	if err != nil {
		return err
	}
	// Backups (docs/web/backups.md, web_backups.go): the bf_backup_* metrics and the dashboard
	// read the backup tables of the bfbackup agent every 30 s.
	startBackups(ctx, a.db, log)
	// Languages of the patched client (X12): a language with no text column in the client is
	// greyed out by the patch, whatever the server says; we report it. French (X13) is
	// offered only if its column is served (client texts taken).
	for _, c := range cfg.Languages {
		for _, n := range server.NoColumnLanguages {
			if c == n {
				log.Warn("BF_LANGUAGES: language without a text column in the --language client, greyed out by the patch", "lang", c)
			}
		}
		// Listed by default: without the file, an info message (a rejected file already has
		// its warning "forge: client_texts.json REJECTED").
		for _, n := range server.ColumnLanguages {
			if c == n && !forge.ClientTextsServed(c) {
				log.Info("BF_LANGUAGES: language listed, column not served (server/client_texts.json and server/client_texts/ missing or rejected): it stays at 0 in languageCheck.php", "lang", c)
			}
		}
	}
	handler := server.New(server.Deps{
		Log:            log,
		DB:             a.db,
		Content:        cs,
		ContentRoots:   contentRoots,
		DocumentRoot:   cfg.AssetRoots[0],
		BalanceRoot:    balanceRoot,
		Dls:            dls,
		Feature:        a.cache.Feature,
		FpsCap:         func() uint32 { return a.cache.ServerConfig().FpsCap },
		SessionTimeout: cfg.SessionTimeout,
		KeepAlive:      cfg.HTTPIdleTimeout,
		// eventRotation.php (batch L8): gme::eventScheduleJson.
		EventScheduleJSON: events.EventScheduleJSON,
		// summonRotation.php, summonUnits.php (batch L4): gme::summonRotationJson,
		// gme::summonUnitsJson.
		SummonRotationJSON: summon.SummonRotationJSON,
		SummonUnitsJSON:    summon.SummonUnitsJSON,
		// forgeStatus.php: the same glance limited to rules.json as a game request,
		// then starter.json, so that a tool sees a file it has just written.
		ForgeStatusJSON: func() string {
			forge.Rules()
			_ = forge.GetStarterPack()
			return forge.StatusJSON()
		},
		ForgeClearsJSON: forge.ClearsAggregatesJSON,
		Health: func(ctx context.Context) error {
			_, err := a.db.Exec(ctx, "SELECT 1;")
			return err
		},
		// Account page: the PBKDF2 iterations of the transfer codes.
		AccountIterations: func() uint32 { return a.cache.ServerConfig().TransferPbkdf2Iterations },
		// In-game pages (BF_WEB_GAME_PAGES) and public site (BF_WEB_PUBLIC); nil: disabled.
		GamePages:  ws.gamePages(),
		PublicSite: ws.publicSite(),
		// languageCheck.php of the --language patched client (BF_LANGUAGES, extension X12).
		Languages: cfg.Languages,
		// Shop page and its link on the Account page (BF_SHOP, batch B3); nil: disabled.
		Shop: shopPageService(cfg, a.db, log),
		// The client address of a game request behind a proxy (BF_WEB_TRUSTED_PROXIES).
		TrustedProxies: cfg.Web.TrustedProxies,
		// Real-time hub of the guild raids (BF_GUILD_RAID); nil: disabled.
		Realtime: realtimeHub,
		// Route /bf/push/config (BF_PUSH); nil: disabled.
		Push: pushPages,
	})
	info.sessions = handler.SessionCount
	// Operations (Go extension, docs/operations.md): metrics of each HTTP request
	// and of each game request, live sessions; /metrics and /admin/ on a separate
	// listener (BF_ADMIN_LISTEN, disabled by default), never on the game port. The server's
	// routes keep their label, whatever paths the clients make up.
	metrics.SetSessionsFunc(handler.SessionCount)
	metrics.ReserveRoutes(handler.Routes()...)
	adminCfg := admin.Config{Token: cfg.AdminToken, DB: a.db, Logger: log,
		PasswordIterations: func() uint32 { return a.cache.ServerConfig().TransferPbkdf2Iterations }}
	if err := adminCfg.Validate(); err != nil {
		return err
	}
	go func() {
		if err := admin.Serve(ctx, cfg.AdminListen, admin.Handler(adminCfg), log); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("operations listener", "error", err)
		}
	}()
	// Web admin (BF_WEB_ADMIN_LISTEN, disabled by default): its own listener.
	if ws != nil {
		if err := startWebAdmin(ctx, a, ws, cs, info); err != nil {
			return err
		}
	}
	// drogon's idle_connection_timeout: 60 s to read a request (ReadTimeout) and for
	// each chunk written (idleListener). Porting bug fixed (P2): see
	// idle_timeout.go. Between two requests on a kept-alive connection: BF_HTTP_IDLE_TIMEOUT
	// (intended deviation E45, 300 s by default).
	srv := newHTTPServer(cfg.Listen, metrics.Middleware(handler), kIdleTimeout, cfg.HTTPIdleTimeout)
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	log.Info("server started", "listen", cfg.Listen, "http_idle_timeout", cfg.HTTPIdleTimeout, "database", databaseLabel(cfg), "storage", cfg.Storage,
		"public_host", cfg.Dls.PublicHost, "web_url", cfg.WebBaseURL, "account_reminder", cfg.AccountReminder, "lock_fixes", cfg.LockFixes, "tile_pad", cfg.TilePad, "keep_unit_choices", cfg.KeepUnitChoices, "gacha_preload", cfg.GachaPreload, "scenario_replay", cfg.ScenarioReplay, "vortex_countdown", cfg.VortexCountdown, "vortex_order", cfg.VortexOrder, "files_reload", filesReloadView(cfg.FilesReload), "guild_raids", cfg.GuildRaid, "push", cfg.Push != nil, "langs", strings.Join(cfg.Languages, ","),
		"shop", cfg.Shop)
	if err := srv.Serve(idleListener{Listener: ln, idle: kIdleTimeout}); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	log.Info("server stopped")
	return nil
}

// migrate is boot without listening.
func migrate() error {
	a, err := boot(context.Background())
	if err != nil {
		return err
	}
	defer closeStorage(a.log)
	a.log.Info("database up to date", "database", databaseLabel(a.cfg))
	return a.db.Close()
}

// healthcheck is the image's HEALTHCHECK ("/bfserver healthcheck [url]"). Without a URL,
// /healthz of the game listener, per BF_LISTEN (review 127, 6-02: the address was fixed
// at 127.0.0.1:8080, and another BF_LISTEN made the container "unhealthy").
func healthcheck() error {
	url := healthcheckURL(os.Getenv("BF_LISTEN"))
	if len(os.Args) > 2 {
		url = os.Args[2]
	}
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck: status %d", resp.StatusCode)
	}
	return nil
}

// healthcheckURL returns /healthz of the listener listen (BF_LISTEN, :8080 by default). A
// listener on all addresses (empty host, 0.0.0.0, ::) is reached through the loopback; a
// specific address is kept.
func healthcheckURL(listen string) string {
	if listen == "" {
		listen = ":8080"
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "http://" + listen + "/healthz"
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz"
}

// resolveDir resolves a relative path of config.json against the directory where the
// C++ does chdir.
func resolveDir(base, p string) string {
	if base == "" || p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(base, p)
}

// forgeGme returns the gme/common functions that the forge calls (forge.GmeHooks); the
// forge does not depend on internal/gme.
func forgeGme() forge.GmeHooks {
	return forge.GmeHooks{
		UnixNow:             gme.UnixNow,
		ExtraSkillFromParam: gme.ExtraSkillFromParam,
		BorrowedHelper:      gme.BorrowedHelper,
		IsOwnHelperID:       gme.IsOwnHelperID,
		OwnHelperUnitID:     gme.OwnHelperUnitID,
		IsFriend: func(ctx context.Context, database db.Database, identity forge.Identity, friendID string) (bool, error) {
			return gme.IsFriend(ctx, database, gme.UserIdentity(identity), friendID)
		},
		HelperLeader: func(ctx context.Context, database db.Database, identity forge.Identity, helperID string) (int32, error) {
			leader, err := gme.GetHelperLeader(ctx, database, gme.UserIdentity(identity), helperID)
			return leader.UnitID, err
		},
		IsRealPlayer: gme.IsRealPlayer,
		LoadPlayerCard: func(ctx context.Context, database db.Database, userID string) (forge.PlayerCard, bool, error) {
			card, ok, err := gme.LoadPlayerCard(ctx, database, userID)
			return forge.PlayerCard{UnitID: card.UnitID,
				BaseHp: card.BaseHp, BaseAtk: card.BaseAtk, BaseDef: card.BaseDef, BaseRec: card.BaseRec,
				ExtHp: card.ExtHp, ExtAtk: card.ExtAtk, ExtDef: card.ExtDef, ExtRec: card.ExtRec}, ok, err
		},
	}
}
