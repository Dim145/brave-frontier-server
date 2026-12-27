package main

// Server settings, read from the environment (Docker), in place of the keys of drogon's
// config.json quoted in parentheses. No file configures the server: the files read are
// game data (disk or S3 bucket).
//
// Server
//	BF_LISTEN            listen address (listeners)                        :8080
//	BF_HTTP_IDLE_TIMEOUT wait for the next request on a kept-alive         300s
//	                     connection (E45; drogon: 60 s), announced to the
//	                     up-to-date client; Go duration or seconds, from
//	                     1 s to 1 h
//	BF_BASE_DIR          directory of config.json, where the C++ does      /data
//	                     chdir: base of the relative paths; ServerCache
//	                     reads ./game_content/content/dungeon/ there. In s3: the bucket root
//	BF_LOG_FORMAT        text or json                                      text
//	BF_LOG_LEVEL         debug, info, warn, error                          info
//	TZ                   server time zone, a name from the embedded IANA   UTC
//	                     database (Europe/Paris, Etc/GMT+8…): game day and
//	                     game week at midnight in this zone, DST included,
//	                     times sent to the client and pages (intended
//	                     deviation E44); empty or unset: UTC
//	                     (/etc/localtime is not read); unknown: the
//	                     server refuses to start. The C++ server is
//	                     equivalent to Etc/GMT+8 (bfdiff)
//
// Operations (Go extension, docs/operations.md)
//	BF_ADMIN_LISTEN      separate listener: /metrics (Prometheus),         (empty: disabled)
//	                     /healthz, /admin/; never expose it outside the
//	                     internal network
//	BF_ADMIN_TOKEN       token for /admin/ (at least 32 characters)        (empty: /admin/ disabled)
//	BF_HUGE_PAGES        true: the kernel may back the memory of the       false
//	                     server with transparent huge pages; false: the
//	                     server does without them, so that the memory it
//	                     gave back is not gathered again (Linux; thp_linux.go)
//
// Database
//	BF_DB_DRIVER         database: sqlite or postgres (Go extension)       sqlite
//	BF_DB_PATH           SQLite file (db_clients[0].filename)              /data/db/gme.sqlite
//	DATABASE_URL         PostgreSQL connection, if BF_DB_DRIVER=postgres   (required then)
//	                     (postgres://user:password@host:5432/database?sslmode=disable)
//
// Game data (in s3: bucket prefixes, paths relative to BF_BASE_DIR)
//	BF_STORAGE           local (disk) or s3 (bucket, internal/storage)     local
//	BF_ASSETS_DIRS       roots containing content/ and mst/, separated by
//	                     ":"; the first one is document_root               /data/game_content (s3: game_content)
//	BF_MST_ROOT          decoded MST tables (server.mst_root)              /data/mst (s3: mst)
//	BF_SYSTEM_ROOT       brave_slots.json (server.system_root)             /data/system (s3: system)
//	BF_ARCHIVE_ROOT      archives (server.archive_root)                    /data/archive (s3: archive)
//	BF_BALANCE_ROOT      balance overlay (server.balance_root),            (empty: disabled)
//	                     hot-reloaded (in s3: relisted every BF_S3_POLL)
//	BF_CLIENT_MST_KEYS   AES keys of the client tables read by             (empty: the keys of the
//	                     server/client_units.json (extension X9), per      client 2.19.6.0,
//	                     table: F_UNIT_MST=<key>,F_SKILL_MST=<key>;        written in
//	                     malformed: the server refuses to start            internal/forge)
//
// S3 bucket (BF_STORAGE=s3, see docs/s3.md)
//	BF_S3_ENDPOINT       host[:port] of the S3 service; a leading          (required)
//	                     http:// or https:// overrides BF_S3_SECURE
//	BF_S3_BUCKET         bucket name                                       (required)
//	BF_S3_ACCESS_KEY     access key (empty with the secret key: anonymous) (empty)
//	BF_S3_SECRET_KEY     secret key                                        (empty)
//	BF_S3_REGION         region (no GetBucketLocation request)             us-east-1
//	BF_S3_SECURE         TLS                                               true
//	BF_S3_BUCKET_LOOKUP  auto, path (host/bucket/key) or dns (bucket.host) auto
//	BF_S3_PREFIX         key prefix: the root of the server in the         (empty: bucket root)
//	                     bucket
//	BF_S3_POLL           reload of the balance overlay (Go duration        2s
//	                     or seconds; 0: never)
//	BF_S3_FLUSH          sending of writes (forge-clears.jsonl, dumps)     5s
//
// Game files without a restart (Go extensions X23 and X25, docs/web/challenges.md)
//	BF_FILES_RELOAD      relisting of the bucket (s3) and of the index of  10m
//	                     the content names, then check of the missing
//	                     files found again (Go duration or seconds; 0:
//	                     by hand only: admin Operations > Missing files,
//	                     MCP server_reload_files)
//	BF_PLACEHOLDER_REPAIR a missing image found again is announced in      true
//	                     F_RELOAD_FILE_MST: the client deletes the
//	                     replacement image it kept (X25); false: never
//
// /dls
//	BF_PUBLIC_HOST       host[:port] announced by /dls (server.public_host) (empty: the host
//	                                                                       requested by each client,
//	                                                                       Go extension)
//	BF_RESOURCE_HOST     file host (server.resource_host)                  (= BF_PUBLIC_HOST)
//	BF_MST_VERSION       game version (server.game_version)                21900
//	BF_WALLPAPER         title background (server.wallpaper_banner)        /wallpaper/title_logo20151028.jpg
//
// Player accounts (Go extension, docs/accounts.md)
//	BF_WEB_BASE_URL      public address of the web pages, for example      (empty: http:// and
//	                     https://bf.example.com (https recommended         BF_PUBLIC_HOST, else
//	                     outside a local network); the Account page is     the host requested by
//	                     <base>/bf/web/account                             each client)
//	BF_ACCOUNT_REMINDER  "Secure your account?" reminder of the patched    true
//	                     client (--accounts, step 3): iyJH5k6p is "1" in
//	                     Initialize and UserInfo for a player without a
//	                     username; false: the C++ responses (bfdiff
//	                     against the oracle)
//
// Patched client languages (Go extensions X12 and X13, docs/accounts-client.md § 8)
//	BF_LANGUAGES         languages offered by the language screen of the   es,pt,th,id,vi,fr
//	                     --language client (/bf/gme/languageCheck.php),
//	                     comma-separated, among fr, pt, ru, it, de, es,
//	                     th, id, vi; none: English only. fr is offered
//	                     only if its column is served
//	                     (server/client_texts.json loaded, X13), and that
//	                     file is loaded only if fr is listed; ru, it and
//	                     de have no text column in the client: the patch
//	                     greys them out anyway
//
// Shop (Go extension X15, docs/web/shop.md)
//	BF_SHOP              the shop page (/bf/web/shop, batch B3) and its    true
//	                     link on the Account page; false: neither page
//	                     (404 of the C++) nor link. The shop admin stays
//	                     open
//
// Fixed game locks (intended deviations E27 and E28, docs/intended-deviations.md)
//	BF_LOCK_FIXES        Ishgria (gate 2) allowed only after its required  true
//	                     mission from gate_mst (E27); the text of the
//	                     locked Colosseum window (E28); false: the C++
//	                     responses (bfdiff against the oracle)
//
// Summon rail (intended deviation E43, docs/intended-deviations.md)
//	BF_GACHA_PRELOAD     GachaList announces the featured tiles of the     true
//	                     next week, closed until Monday: the client
//	                     downloads their image in advance and the
//	                     featured unit shows on the first visit; false:
//	                     the C++ response (bfdiff against the oracle)
//
// First summon tile (intended deviation E60, docs/intended-deviations.md)
//	BF_TILE_PAD          GachaList sends, for the first tile the client    true
//	                     shows, a padded variant of its image when the
//	                     image lacks the transparent band the client
//	                     draws under the Back bar (generated once per
//	                     image); false: the C++ response
//
// Portal of Memories (intended deviation E47, docs/intended-deviations.md)
//	BF_SCENARIO_REPLAY   GetScenarioPlayingInfo marks as seen the          true
//	                     scenarios of the won missions and of their
//	                     dungeons: Randall's Portal of Memories lists
//	                     them; false: the C++ response (bfdiff against
//	                     the oracle)
//
// Vortex countdown (intended deviation E52, docs/intended-deviations.md)
//	BF_VORTEX_COUNTDOWN  a Vortex dungeon that will close (day rotation,   true
//	                     rules.json windows) shows its time left on its
//	                     banner; false: the C++ PermitPlace (bfdiff
//	                     against the oracle)
//
// Vortex order (intended deviation E54, docs/intended-deviations.md)
//	BF_VORTEX_ORDER      the areas inside a Vortex category in display      true
//	                     order (the client lists them in table order);
//	                     false: the C++ area table (bfdiff against the
//	                     oracle)
//
// Unit choices (intended deviation E62, docs/intended-deviations.md)
//	BF_KEEP_UNIT_CHOICES HomeInfo leaves the list of units out when the    true
//	                     phone already holds it: a favorite or an
//	                     alternate artwork chosen from the home screen
//	                     is no longer lost; false: the C++ response
//	                     (bfdiff against the oracle)
//
// Guild raids (Go extension, docs/guild-raids.md)
//	BF_GUILD_RAID        "Guild Events" for the fixed client (_bfrt1       false
//	                     suffix of the device name): Pusher key of the
//	                     login block, Pusher-compatible real-time hub on
//	                     the game port (/app/…, /bf/pusher/pres-auth.php);
//	                     false: the E26 rejection, no hub
//	BF_GUILD_RAID_KEY    secret of the hub's channels and signatures (at   kept in the database
//	                     least 16 characters); without it, a key created
//	                     at first startup and kept in the database
//	                     (guild_raid_state)
//
// Push notifications (Go extension, docs/push-notifications.md)
//	BF_PUSH              UnifiedPush with a self-hosted ntfy: route        false
//	                     /bf/push/config, registration read in
//	                     Initialize (dzhBs92A), sends to ntfy;
//	                     false: nothing (bfdiff against the oracle)
//	BF_PUSH_NTFY_URL     public origin of ntfy (https://ntfy.example.org)  (required with BF_PUSH)
//	                     ; a send address must start with it
//	BF_PUSH_NTFY_INTERNAL_URL origin for sending (http://ntfy on the       (= BF_PUSH_NTFY_URL)
//	                     stack network)
//	BF_PUSH_VAPID_PUBLIC_KEY, BF_PUSH_VAPID_PRIVATE_KEY P-256 keys in      (required with BF_PUSH)
//	                     base64url, generated by "bfserver push-keys"
//	BF_PUSH_VAPID_SUBJECT mailto: or https: of the VAPID token             (BF_WEB_BASE_URL, https)
//	BF_PUSH_PLAYER_HOURLY notifications per player per hour, excluding     6
//	                     the server category
//
// Web interface (Go extension, docs/web.md)
//	BF_WEB_ADMIN_LISTEN  web admin listener, for example                   (empty: disabled)
//	                     127.0.0.1:9091; never the game port nor the
//	                     operations listener
//	BF_WEB_ADMIN_PASSWORD password of the "admin" account created when     (empty: generated and
//	                     no account exists (12 to 128 characters);         logged once)
//	                     ignored afterwards
//	BF_WEB_ADMIN_ORIGIN  public origin of the admin, for example           (empty: requested host)
//	                     https://admin.example.com: origin check,
//	                     Secure cookie, HSTS
//	BF_WEB_ADMIN_PREFIX  path prefix of the admin, for example             (empty: none)
//	                     /admin: the whole admin under it, the rest
//	                     returns 404; the proxy passes the path as is
//	                     (trailing "/" removed; segments [A-Za-z0-9._~-],
//	                     at most 64 characters)
//	BF_WEB_ADMIN_ALLOW_HTTP login allowed over HTTP outside the loopback   false
//	                     (trusted local network)
//	BF_WEB_ADMIN_REQUIRE_TOTP an admin account without two-factor          false
//	                     authentication must enable it before any other
//	                     page (admin exposed on the Internet)
//	BF_WEB_TRUSTED_PROXIES networks (CIDR, comma-separated) of the         (empty)
//	                     proxies whose X-Forwarded-For and
//	                     X-Forwarded-Proto are read
//	BF_WEB_GAME_PAGES    pages opened by the game WebView (/bf/web/…);     true
//	                     false: the C++ responses (bfdiff against the oracle)
//	BF_WEB_PUBLIC        public site on the game port (/, /status…);       true
//	                     false: the C++ responses
//	BF_WEB_LANG          default language of the public site (en, fr)      en
//	BF_WEB_GAME_FONT     game font supplied by the operator (woff2,        (empty: free font)
//	                     woff, ttf, otf; disk or bucket; relative: to
//	                     BF_BASE_DIR), never embedded
//	BF_WEB_POWER_FILE    power rating of the units (JSON supplied by       (empty: nothing shown)
//	                     the operator), on a unit's page of the public
//	                     site (disk or bucket; relative: to
//	                     BF_BASE_DIR); missing or malformed: nothing
//	BF_WEB_POWER_SOURCE  source of the rating, cited under it (text,       (empty: no line)
//	                     at most 80 characters)
//	BF_WEB_POWER_SOURCE_URL link of this source (http or https),           (empty: no link)
//	                     only with BF_WEB_POWER_SOURCE
//	BF_WEB_DEV_DIR       development: repository root; templates and       (empty)
//	                     assets reread from disk on each request
//	BF_WEB_RESTART       "Restart" in the admin (owner):                   false
//	                     clean shutdown then exit with code 3, which
//	                     Docker restarts (unless-stopped, always, on-failure)
//	BF_MCP               admin MCP server (batch 131,                      false
//	                     docs/web/mcp.md): /mcp on the admin listener,
//	                     keys created in "MCP keys"
//	BF_IMAGEGEN          AI image generation of the workshop               false
//	                     (docs/web/imagegen.md): "Image generation"
//	                     module, its worker and its metrics; false:
//	                     none of them
//	BF_IMAGEGEN_FAL_KEY_FILE file holding the fal.ai API key (a Docker      (empty: the key set
//	                     secret, /run/secrets/…; relative: to             in the admin)
//	                     BF_BASE_DIR), read at each use; it takes
//	                     precedence over the key set in the admin
//
// Game rules (server section of config.json, ServerConfig of the C++)
//	BF_FPS_CAP           frame cap of the proxy (server.fps_cap)           60
//	BF_SESSION_TIMEOUT   seconds before a session is forgotten (app.session_timeout) 1200
//	BF_REQUIRE_SESSION_TOKEN login token required (require_session_token)  true
//	BF_TRANSFER_CODE_TTL_DAYS days a transfer code stays valid             30
//	                     (transfer_code_ttl_days; 0: forever)
//	BF_TRANSFER_PBKDF2_ITERATIONS PBKDF2 iterations of the transfer codes  600000
//	                     (transfer_pbkdf2_iterations, at least 100000)
//	BF_TRANSFER_CLAIM_TTL_SECONDS duration of a transfer reservation       86400
//	                     (transfer_claim_ttl_seconds)
//	BF_VORTEX_WEEKEND_OPENS_ALL the weekend opens all Vortex dungeons      false
//	                     (vortex_weekend_opens_all)
//	BF_VORTEX_ALWAYS_OPEN_DUNGEONS always-open Vortex dungeons,            100000,100050,100100,100300
//	                     comma-separated, or JSON ([]: none)
//	                     (vortex_always_open_dungeons)
//
// Settings of the C++ system/ (defaults: its files, internal/config/system.go)
//	BF_FEATURES          featureCheck.php flags: JSON object with the      (empty: features.json)
//	                     keys of features.json, applied over the
//	                     defaults, for example {"guild":0}
//	BF_NOTICE_ID         announcement id (NoticeInfo, notice_info.json)    3876
//	BF_NOTICE_URL        announcement page                                 (from notice_info.json)
//
// Logs and forge
//	BF_EXTRA_LOG_DIR     directory of the HTTP dumps (extra_log.directory; (empty: disabled)
//	                     extra_log.enable true if it is set)
//	BF_FORGE_CLEARS_FILE forge-clears.jsonl difficulty log                 /data/forge-clears.jsonl
//	                     (internal/forge; relative: to BF_BASE_DIR)
//	BF_SERVER_COMMIT     version shown by the admin, the public site and forgeStatus.php
//	                     (internal/forge) (the build's one: --build-arg BF_VERSION, else unknown)

import (
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"bfserver/internal/config"
	"bfserver/internal/forge"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/playeraccount"
	"bfserver/internal/push"
	"bfserver/internal/server"
	"bfserver/internal/storage"
	"bfserver/internal/web"
)

type settings struct {
	Listen      string
	AdminListen string // operations listener, empty: disabled
	AdminToken  string // token for /admin/, empty: /admin/ disabled
	BaseDir     string
	DBDriver    string // sqlite or postgres
	DBPath      string // BF_DB_DRIVER=sqlite
	DatabaseURL string // BF_DB_DRIVER=postgres
	Storage     string // local or s3
	S3          storage.S3Options
	AssetRoots  []string
	// ClientMstKeys holds the replaced AES keys of the client tables (BF_CLIENT_MST_KEYS,
	// extension X9); empty: those of today's client.
	ClientMstKeys   map[string]string
	MstRoot         string
	SystemRoot      string
	ArchiveRoot     string
	BalanceRoot     string
	Dls             server.DlsConfig
	WebBaseURL      string // BF_WEB_BASE_URL validated, without a trailing "/"; empty: see playeraccount.PageBase
	AccountReminder bool   // BF_ACCOUNT_REMINDER, true by default (playeraccount.SetReminder)
	LockFixes       bool   // BF_LOCK_FIXES, true by default (gme.SetLockFixes; E27, E28)
	GachaPreload    bool   // BF_GACHA_PRELOAD, true by default (summon.SetPreloadTiles; E43)
	TilePad         bool   // BF_TILE_PAD, true by default (summon.SetFirstTilePadder; E60)
	HugePages       bool   // BF_HUGE_PAGES, false by default (thp_linux.go; read by serve before loadSettings)
	// FilesReload is BF_FILES_RELOAD (X23), 10 min by default; 0: by hand only.
	FilesReload time.Duration
	// PlaceholderRepair is BF_PLACEHOLDER_REPAIR (X25), true by default.
	PlaceholderRepair bool
	ScenarioReplay    bool   // BF_SCENARIO_REPLAY, true by default (gme.SetScenarioReplay; E47)
	VortexCountdown   bool   // BF_VORTEX_COUNTDOWN, true by default (gme.SetVortexCountdown; E52)
	VortexOrder       bool   // BF_VORTEX_ORDER, true by default (gme.SetVortexOrder; E54)
	KeepUnitChoices   bool   // BF_KEEP_UNIT_CHOICES, true by default (gme.SetKeepUnitChoices; E62)
	GuildRaid         bool   // BF_GUILD_RAID, false by default (guildraid.SetEnabled, real-time hub)
	GuildRaidKey      string // BF_GUILD_RAID_KEY: secret of the hub and of the channels; empty: kept in the database
	Shop              bool   // BF_SHOP, true by default: the shop page (batch B3, X15)
	// Push is BF_PUSH and its settings (docs/push-notifications.md); nil: module disabled.
	Push *push.Config
	// Languages is BF_LANGUAGES, the languages of languageCheck.php (extension X12); default
	// server.DefaultLanguages, never nil.
	Languages      []string
	FpsCap         uint32
	SessionTimeout time.Duration
	Rules          serverRules
	Features       packets.FeatureCheck
	Notice         packets.NoticeInfo
	ExtraLog       handlers.DumpLogConfig
	LogFormat      string
	LogLevel       string
	Web            webSettings
	// Zone is the server time zone (TZ, intended deviation E44), set in time.Local at startup
	// (main).
	Zone *time.Location
	// HTTPIdleTimeout is BF_HTTP_IDLE_TIMEOUT, the wait for a next request on a kept-alive
	// connection (intended deviation E45), announced by getServerTimeZone.php.
	HTTPIdleTimeout time.Duration
}

// webSettings is the web interface (docs/web.md).
type webSettings struct {
	AdminListen    string         // BF_WEB_ADMIN_LISTEN, empty: web admin disabled
	AdminPassword  string         // BF_WEB_ADMIN_PASSWORD (initial "admin" account)
	AdminOrigin    string         // BF_WEB_ADMIN_ORIGIN, without a trailing "/"
	AdminPrefix    string         // BF_WEB_ADMIN_PREFIX, "/admin" without a trailing "/"; empty: none
	AllowHTTP      bool           // BF_WEB_ADMIN_ALLOW_HTTP
	RequireTOTP    bool           // BF_WEB_ADMIN_REQUIRE_TOTP
	AdminLang      string         // BF_WEB_ADMIN_LANG, en or fr; empty (unset): webadmin.DefaultLang, en
	TrustedProxies []netip.Prefix // BF_WEB_TRUSTED_PROXIES
	GamePages      bool           // BF_WEB_GAME_PAGES, true by default
	Public         bool           // BF_WEB_PUBLIC, true by default
	Lang           string         // BF_WEB_LANG, en by default
	GameFont       string         // BF_WEB_GAME_FONT, resolved against BF_BASE_DIR
	PowerFile      string         // BF_WEB_POWER_FILE, resolved against BF_BASE_DIR
	PowerSource    string         // BF_WEB_POWER_SOURCE, empty: no source cited
	PowerSourceURL string         // BF_WEB_POWER_SOURCE_URL, empty: source without a link
	DevDir         string         // BF_WEB_DEV_DIR
	Restart        bool           // BF_WEB_RESTART, false by default (batch W3)
	MCP            bool           // BF_MCP, false by default: admin MCP server at /mcp (batch 131)
	ImageGen       bool           // BF_IMAGEGEN, false by default: AI image generation (docs/web/imagegen.md)
	ImageGenKey    string         // BF_IMAGEGEN_FAL_KEY_FILE, resolved against BF_BASE_DIR; empty: the key of the admin
}

// enabled reports whether a part of the web interface is active.
func (w webSettings) enabled() bool { return w.GamePages || w.Public || w.AdminListen != "" }

// loadWebSettings reads the BF_WEB_* variables; an invalid value prevents startup.
func loadWebSettings(baseDir string) (webSettings, error) {
	w := webSettings{
		AdminListen:   strings.TrimSpace(env("BF_WEB_ADMIN_LISTEN", "")),
		AdminPassword: env("BF_WEB_ADMIN_PASSWORD", ""),
		Lang:          strings.ToLower(strings.TrimSpace(env("BF_WEB_LANG", "en"))),
		DevDir:        env("BF_WEB_DEV_DIR", ""),
		GamePages:     true,
		Public:        true,
	}
	if w.AdminListen != "" {
		if _, port, err := net.SplitHostPort(w.AdminListen); err != nil || port == "" {
			return w, fmt.Errorf("BF_WEB_ADMIN_LISTEN: host:port expected (127.0.0.1:9091, :9091), not %q", w.AdminListen)
		}
	}
	if w.AdminPassword != "" {
		if n := utf8.RuneCountInString(w.AdminPassword); n < 12 || n > 128 {
			return w, fmt.Errorf("BF_WEB_ADMIN_PASSWORD: 12 to 128 characters expected, %d received", n)
		}
	}
	if origin := strings.TrimSpace(env("BF_WEB_ADMIN_ORIGIN", "")); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || (u.Path != "" && u.Path != "/") ||
			u.RawQuery != "" || u.User != nil {
			return w, fmt.Errorf("BF_WEB_ADMIN_ORIGIN: an origin expected (https://admin.example.com), not %q", origin)
		}
		w.AdminOrigin = u.Scheme + "://" + u.Host
	}
	// Path prefix of the admin (docs/web.md "On a single domain, behind a proxy"): empty or
	// "/": none.
	var err error
	if w.AdminPrefix, err = web.CleanPrefix(env("BF_WEB_ADMIN_PREFIX", "")); err != nil {
		return w, err
	}
	for _, key := range []struct {
		name string
		dst  *bool
	}{{"BF_WEB_ADMIN_ALLOW_HTTP", &w.AllowHTTP}, {"BF_WEB_ADMIN_REQUIRE_TOTP", &w.RequireTOTP},
		{"BF_WEB_GAME_PAGES", &w.GamePages}, {"BF_WEB_PUBLIC", &w.Public},
		{"BF_WEB_RESTART", &w.Restart}, {"BF_MCP", &w.MCP}, {"BF_IMAGEGEN", &w.ImageGen}} {
		b, err := envBool(key.name)
		if err != nil {
			return w, err
		}
		if b != nil {
			*key.dst = *b
		}
	}
	for _, f := range strings.FieldsFunc(env("BF_WEB_TRUSTED_PROXIES", ""), func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		p, err := netip.ParsePrefix(f)
		if err != nil {
			a, aerr := netip.ParseAddr(f)
			if aerr != nil {
				return w, fmt.Errorf("BF_WEB_TRUSTED_PROXIES: CIDR network or address expected, not %q", f)
			}
			p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
		}
		w.TrustedProxies = append(w.TrustedProxies, p.Masked())
	}
	switch w.Lang {
	case "en", "fr":
	default:
		return w, fmt.Errorf("BF_WEB_LANG: en or fr, not %q", w.Lang)
	}
	// Language of the admin (docs/web.md "Language of the admin"). Unset stays empty: the admin
	// then takes webadmin.DefaultLang (en).
	w.AdminLang = strings.ToLower(strings.TrimSpace(env("BF_WEB_ADMIN_LANG", "")))
	switch w.AdminLang {
	case "", "en", "fr":
	default:
		return w, fmt.Errorf("BF_WEB_ADMIN_LANG: en or fr, not %q", w.AdminLang)
	}
	if font := env("BF_WEB_GAME_FONT", ""); font != "" {
		w.GameFont = resolveDir(baseDir, font)
	}
	if power := strings.TrimSpace(env("BF_WEB_POWER_FILE", "")); power != "" {
		w.PowerFile = resolveDir(baseDir, power)
	}
	w.PowerSource = strings.TrimSpace(env("BF_WEB_POWER_SOURCE", ""))
	if utf8.RuneCountInString(w.PowerSource) > 80 || !utf8.ValidString(w.PowerSource) ||
		strings.ContainsFunc(w.PowerSource, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return w, fmt.Errorf("BF_WEB_POWER_SOURCE: a one-line text, 80 characters at most")
	}
	if link := strings.TrimSpace(env("BF_WEB_POWER_SOURCE_URL", "")); link != "" {
		if w.PowerSource == "" {
			return w, fmt.Errorf("BF_WEB_POWER_SOURCE_URL requires BF_WEB_POWER_SOURCE (the text of the link)")
		}
		u, err := url.Parse(link)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			return w, fmt.Errorf("BF_WEB_POWER_SOURCE_URL: http:// or https:// address expected, not %q", link)
		}
		w.PowerSourceURL = u.String()
	}
	// The fal.ai key file (a Docker secret): checked at startup only with BF_IMAGEGEN; its
	// content is read at each use, so that a new key needs no restart.
	if key := strings.TrimSpace(env("BF_IMAGEGEN_FAL_KEY_FILE", "")); key != "" {
		w.ImageGenKey = resolveDir(baseDir, key)
		if w.ImageGen {
			if st, err := os.Stat(w.ImageGenKey); err != nil || !st.Mode().IsRegular() {
				return w, fmt.Errorf("BF_IMAGEGEN_FAL_KEY_FILE: a readable file expected, not %q", w.ImageGenKey)
			}
		}
	}
	return w, nil
}

// serverRules holds the ServerConfig keys given by the environment; nil: the C++ default
// (key missing from the server section).
type serverRules struct {
	RequireSessionToken      *bool
	TransferCodeTTLDays      *uint32
	TransferPbkdf2Iterations *uint32
	TransferClaimTTLSeconds  *uint32
	VortexWeekendOpensAll    *bool
	VortexAlwaysOpenDungeons *[]int32
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func envUint32(key, def string) (uint32, error) {
	v := env(key, def)
	n, err := strconv.ParseUint(v, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("%s: integer expected, not %q", key, v)
	}
	return uint32(n), nil
}

// envUint32Opt returns nil if the variable is unset or empty.
func envUint32Opt(key string) (*uint32, error) {
	if env(key, "") == "" {
		return nil, nil
	}
	n, err := envUint32(key, "")
	return &n, err
}

// envBool parses true/false, 1/0 (strconv.ParseBool); nil if unset or empty.
func envBool(key string) (*bool, error) {
	v := env(key, "")
	if v == "" {
		return nil, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return nil, fmt.Errorf("%s: true or false expected, not %q", key, v)
	}
	return &b, nil
}

// envDuration parses a Go duration ("2s", "500ms") or a number of seconds.
func envDuration(key, def string) (time.Duration, error) {
	v := env(key, def)
	if n, err := strconv.ParseUint(v, 10, 32); err == nil {
		return time.Duration(n) * time.Second, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("%s: duration expected (2s, 500ms) or seconds, not %q", key, v)
	}
	return d, nil
}

// envIDs parses a list of integers, separated by commas (or spaces), or a JSON array; "[]"
// gives an empty list. nil if the variable is unset or empty.
func envIDs(key string) (*[]int32, error) {
	v := strings.TrimSpace(env(key, ""))
	if v == "" {
		return nil, nil
	}
	ids := []int32{}
	if strings.HasPrefix(v, "[") {
		if err := json.Unmarshal([]byte(v), &ids); err != nil {
			return nil, fmt.Errorf("%s: JSON array of integers expected: %v", key, err)
		}
		return &ids, nil
	}
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		n, err := strconv.ParseInt(f, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("%s: integer expected, not %q", key, f)
		}
		ids = append(ids, int32(n))
	}
	return &ids, nil
}

// serverZone returns the server time zone from TZ (intended deviation E44): UTC if TZ is
// empty or unset (without reading /etc/localtime, unlike glibc), otherwise a name from the
// embedded IANA database (time/tzdata), a leading ":" allowed. A POSIX rule ("CET-1CEST,…")
// or a file path is rejected: the server does not start.
func serverZone(tz string) (*time.Location, error) {
	name := strings.TrimPrefix(tz, ":")
	if name == "" {
		return time.UTC, nil
	}
	if strings.HasPrefix(name, "/") || strings.ContainsAny(name, ",<>") {
		return nil, fmt.Errorf("TZ %q: a time zone name of the IANA database is expected (Europe/Paris, Etc/GMT+8, UTC), not a path nor a POSIX rule", tz)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("TZ %q: time zone unknown to the IANA database (%v)", tz, err)
	}
	return loc, nil
}

func loadSettings() (settings, error) {
	c := settings{
		Listen:      env("BF_LISTEN", ":8080"),
		AdminListen: env("BF_ADMIN_LISTEN", ""),
		AdminToken:  env("BF_ADMIN_TOKEN", ""),
		BaseDir:     env("BF_BASE_DIR", "/data"),
		DBDriver:    strings.ToLower(env("BF_DB_DRIVER", "sqlite")),
		DBPath:      env("BF_DB_PATH", "/data/db/gme.sqlite"),
		DatabaseURL: env("DATABASE_URL", ""),
		Storage:     strings.ToLower(env("BF_STORAGE", "local")),
		BalanceRoot: env("BF_BALANCE_ROOT", ""),
		Dls: server.DlsConfig{
			PublicHost:   env("BF_PUBLIC_HOST", ""),
			ResourceHost: env("BF_RESOURCE_HOST", ""),
			Wallpaper:    env("BF_WALLPAPER", "/wallpaper/title_logo20151028.jpg"),
		},
		LogFormat: env("BF_LOG_FORMAT", "text"),
		LogLevel:  env("BF_LOG_LEVEL", "info"),
	}
	var err error
	if c.Zone, err = serverZone(os.Getenv("TZ")); err != nil {
		return c, err
	}
	if c.HTTPIdleTimeout, err = envDuration("BF_HTTP_IDLE_TIMEOUT", "300s"); err != nil {
		return c, err
	}
	if c.HTTPIdleTimeout < time.Second || c.HTTPIdleTimeout > time.Hour {
		return c, fmt.Errorf("BF_HTTP_IDLE_TIMEOUT=%v: between 1 s and 1 h", c.HTTPIdleTimeout)
	}
	// The data roots: disk paths, or in s3 bucket prefixes (relative to BF_BASE_DIR, the
	// bucket root: resolved here, so that the server sees the same paths as locally).
	s3 := false
	switch c.Storage {
	case "local":
	case "s3":
		s3 = true
		if c.S3, err = loadS3Settings(); err != nil {
			return c, err
		}
	default:
		return c, fmt.Errorf("BF_STORAGE: local or s3, not %q", c.Storage)
	}
	root := func(key, local, bucket string) string {
		if s3 {
			return resolveDir(c.BaseDir, env(key, bucket))
		}
		return env(key, local)
	}
	c.MstRoot = root("BF_MST_ROOT", "/data/mst", "mst")
	c.SystemRoot = root("BF_SYSTEM_ROOT", "/data/system", "system")
	c.ArchiveRoot = root("BF_ARCHIVE_ROOT", "/data/archive", "archive")
	for _, r := range strings.Split(root("BF_ASSETS_DIRS", "/data/game_content", "game_content"), ":") {
		if r = strings.TrimSpace(r); r != "" {
			if s3 {
				r = resolveDir(c.BaseDir, r)
			}
			c.AssetRoots = append(c.AssetRoots, filepath.Clean(r))
		}
	}
	if len(c.AssetRoots) == 0 {
		return c, fmt.Errorf("BF_ASSETS_DIRS: at least one content root")
	}
	if c.ClientMstKeys, err = forge.ParseClientTableKeys(env("BF_CLIENT_MST_KEYS", "")); err != nil {
		return c, err
	}
	switch c.DBDriver {
	case "sqlite":
	case "postgres":
		if c.DatabaseURL == "" {
			return c, fmt.Errorf("DATABASE_URL: required with BF_DB_DRIVER=postgres")
		}
		if exampleSecret(c.DatabaseURL) {
			return c, fmt.Errorf("DATABASE_URL: still holds the example password of docker/prod/.env.example (BF_PG_PASSWORD)")
		}
	default:
		return c, fmt.Errorf("BF_DB_DRIVER: sqlite or postgres, not %q", c.DBDriver)
	}
	if c.Dls.GameVersion, err = envUint32("BF_MST_VERSION", "21900"); err != nil {
		return c, err
	}
	if c.WebBaseURL, err = playeraccount.ParseWebBaseURL(env("BF_WEB_BASE_URL", "")); err != nil {
		return c, err
	}
	reminder, err := envBool("BF_ACCOUNT_REMINDER")
	if err != nil {
		return c, err
	}
	c.AccountReminder = reminder == nil || *reminder
	lockFixes, err := envBool("BF_LOCK_FIXES")
	if err != nil {
		return c, err
	}
	c.LockFixes = lockFixes == nil || *lockFixes
	gachaPreload, err := envBool("BF_GACHA_PRELOAD")
	if err != nil {
		return c, err
	}
	c.GachaPreload = gachaPreload == nil || *gachaPreload
	tilePad, err := envBool("BF_TILE_PAD")
	if err != nil {
		return c, err
	}
	c.TilePad = tilePad == nil || *tilePad
	hugePages, err := envBool("BF_HUGE_PAGES")
	if err != nil {
		return c, err
	}
	c.HugePages = hugePages != nil && *hugePages
	if c.FilesReload, err = envDuration("BF_FILES_RELOAD", "10m"); err != nil {
		return c, err
	}
	if c.FilesReload > 0 && c.FilesReload < time.Minute {
		return c, fmt.Errorf("BF_FILES_RELOAD: at least 1m (or 0: by hand only), not %s", c.FilesReload)
	}
	repair, err := envBool("BF_PLACEHOLDER_REPAIR")
	if err != nil {
		return c, err
	}
	c.PlaceholderRepair = repair == nil || *repair
	scenarioReplay, err := envBool("BF_SCENARIO_REPLAY")
	if err != nil {
		return c, err
	}
	c.ScenarioReplay = scenarioReplay == nil || *scenarioReplay
	vortexCountdown, err := envBool("BF_VORTEX_COUNTDOWN")
	if err != nil {
		return c, err
	}
	c.VortexCountdown = vortexCountdown == nil || *vortexCountdown
	vortexOrder, err := envBool("BF_VORTEX_ORDER")
	if err != nil {
		return c, err
	}
	c.VortexOrder = vortexOrder == nil || *vortexOrder
	// Intended deviation E62: BF_KEEP_UNIT_CHOICES=false, for the C++ HomeInfo (bfdiff).
	keepUnitChoices, err := envBool("BF_KEEP_UNIT_CHOICES")
	if err != nil {
		return c, err
	}
	c.KeepUnitChoices = keepUnitChoices == nil || *keepUnitChoices
	guildRaid, err := envBool("BF_GUILD_RAID")
	if err != nil {
		return c, err
	}
	c.GuildRaid = guildRaid != nil && *guildRaid
	c.GuildRaidKey = env("BF_GUILD_RAID_KEY", "")
	if c.GuildRaidKey != "" && len(c.GuildRaidKey) < 16 {
		return c, fmt.Errorf("BF_GUILD_RAID_KEY: 16 characters at least, %d received", len(c.GuildRaidKey))
	}
	shopPage, err := envBool("BF_SHOP")
	if err != nil {
		return c, err
	}
	c.Shop = shopPage == nil || *shopPage
	if c.Push, err = loadPushSettings(c.WebBaseURL); err != nil {
		return c, err
	}
	if c.Languages, err = server.ParseLanguages(env("BF_LANGUAGES", "")); err != nil {
		return c, err
	}
	if c.FpsCap, err = envUint32("BF_FPS_CAP", "60"); err != nil {
		return c, err
	}
	timeout, err := envUint32("BF_SESSION_TIMEOUT", "1200")
	if err != nil {
		return c, err
	}
	c.SessionTimeout = time.Duration(timeout) * time.Second
	if c.Rules, err = loadServerRules(); err != nil {
		return c, err
	}
	if c.Features, err = config.Features(env("BF_FEATURES", "")); err != nil {
		return c, err
	}
	noticeID, err := strconv.ParseInt(env("BF_NOTICE_ID", strconv.Itoa(config.DefaultNoticeID)), 10, 32)
	if err != nil {
		return c, fmt.Errorf("BF_NOTICE_ID: integer expected, not %q", env("BF_NOTICE_ID", ""))
	}
	c.Notice = config.NoticeInfo(int32(noticeID), env("BF_NOTICE_URL", config.DefaultNoticeURL))
	if dir := env("BF_EXTRA_LOG_DIR", ""); dir != "" {
		c.ExtraLog = handlers.DumpLogConfig{Enable: true, Directory: dir, HTTPLogPrefix: "http_log",
			HTTPLogSuffix: ".log", DlcErrorLogName: "dlc_404.log"}
	}
	if c.Web, err = loadWebSettings(c.BaseDir); err != nil {
		return c, err
	}
	return c, nil
}

// exampleSecret reports whether a secret still carries a marker of the publicly known example
// values of docker/prod/.env.example: the server refuses to start with them. The French markers
// are those of the example before 2026-12-06, still refused: an .env copied from it stays unsafe.
func exampleSecret(s string) bool {
	for _, m := range []string{"example0change", "example-key", "exemple0changer", "exemple-cle"} {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// loadS3Settings reads the BF_S3_* variables (mounted root and live directories:
// setupStorage).
func loadS3Settings() (storage.S3Options, error) {
	o := storage.S3Options{
		Endpoint:     env("BF_S3_ENDPOINT", ""),
		Bucket:       env("BF_S3_BUCKET", ""),
		AccessKey:    env("BF_S3_ACCESS_KEY", ""),
		SecretKey:    env("BF_S3_SECRET_KEY", ""),
		Region:       env("BF_S3_REGION", storage.DefaultS3Region),
		BucketLookup: strings.ToLower(env("BF_S3_BUCKET_LOOKUP", "auto")),
		Prefix:       env("BF_S3_PREFIX", ""),
		Secure:       true,
	}
	if o.Endpoint == "" {
		return o, fmt.Errorf("BF_S3_ENDPOINT: required with BF_STORAGE=s3")
	}
	if o.Bucket == "" {
		return o, fmt.Errorf("BF_S3_BUCKET: required with BF_STORAGE=s3")
	}
	if (o.AccessKey == "") != (o.SecretKey == "") {
		return o, fmt.Errorf("BF_S3_ACCESS_KEY and BF_S3_SECRET_KEY: both or none (anonymous access)")
	}
	if exampleSecret(o.AccessKey) || exampleSecret(o.SecretKey) {
		return o, fmt.Errorf("BF_S3_ACCESS_KEY, BF_S3_SECRET_KEY: still the example values of docker/prod/.env.example")
	}
	switch o.BucketLookup {
	case "auto", "path", "dns":
	default:
		return o, fmt.Errorf("BF_S3_BUCKET_LOOKUP: auto, path or dns, not %q", o.BucketLookup)
	}
	secure, err := envBool("BF_S3_SECURE")
	if err != nil {
		return o, err
	}
	if secure != nil {
		o.Secure = *secure
	}
	if o.Poll, err = envDuration("BF_S3_POLL", "2s"); err != nil {
		return o, err
	}
	if o.Poll == 0 {
		o.Poll = -1 // never reloaded
	}
	if o.Flush, err = envDuration("BF_S3_FLUSH", "5s"); err != nil {
		return o, err
	}
	if o.Flush == 0 {
		return o, fmt.Errorf("BF_S3_FLUSH: non-zero duration expected")
	}
	return o, nil
}

// loadServerRules reads the ServerConfig keys that the environment can set.
func loadServerRules() (serverRules, error) {
	var r serverRules
	var err error
	if r.RequireSessionToken, err = envBool("BF_REQUIRE_SESSION_TOKEN"); err != nil {
		return r, err
	}
	if r.TransferCodeTTLDays, err = envUint32Opt("BF_TRANSFER_CODE_TTL_DAYS"); err != nil {
		return r, err
	}
	if r.TransferPbkdf2Iterations, err = envUint32Opt("BF_TRANSFER_PBKDF2_ITERATIONS"); err != nil {
		return r, err
	}
	if r.TransferClaimTTLSeconds, err = envUint32Opt("BF_TRANSFER_CLAIM_TTL_SECONDS"); err != nil {
		return r, err
	}
	if r.VortexWeekendOpensAll, err = envBool("BF_VORTEX_WEEKEND_OPENS_ALL"); err != nil {
		return r, err
	}
	if r.VortexAlwaysOpenDungeons, err = envIDs("BF_VORTEX_ALWAYS_OPEN_DUNGEONS"); err != nil {
		return r, err
	}
	return r, nil
}

// serverSection builds the "server" section of the GimuServer plugin (config.json of the
// C++) from the environment, for ServerCache::Setup. Missing keys take the C++ defaults
// (config.NewServerConfig).
func serverSection(c settings) (config.Value, error) {
	data, err := serverSectionJSON(c)
	if err != nil {
		return config.Value{}, err
	}
	return config.Parse(data)
}

// serverSectionJSON returns the text of the "server" section.
func serverSectionJSON(c settings) ([]byte, error) {
	m := map[string]any{
		"mst_root":         c.MstRoot,
		"system_root":      c.SystemRoot,
		"archive_root":     c.ArchiveRoot,
		"game_version":     c.Dls.GameVersion,
		"wallpaper_banner": c.Dls.Wallpaper,
		"fps_cap":          c.FpsCap,
	}
	if c.Dls.PublicHost != "" {
		m["public_host"] = c.Dls.PublicHost
	}
	if c.Dls.ResourceHost != "" {
		m["resource_host"] = c.Dls.ResourceHost
	}
	if c.BalanceRoot != "" {
		m["balance_root"] = c.BalanceRoot
	}
	r := c.Rules
	if r.RequireSessionToken != nil {
		m["require_session_token"] = *r.RequireSessionToken
	}
	if r.TransferCodeTTLDays != nil {
		m["transfer_code_ttl_days"] = *r.TransferCodeTTLDays
	}
	if r.TransferPbkdf2Iterations != nil {
		m["transfer_pbkdf2_iterations"] = *r.TransferPbkdf2Iterations
	}
	if r.TransferClaimTTLSeconds != nil {
		m["transfer_claim_ttl_seconds"] = *r.TransferClaimTTLSeconds
	}
	if r.VortexWeekendOpensAll != nil {
		m["vortex_weekend_opens_all"] = *r.VortexWeekendOpensAll
	}
	if r.VortexAlwaysOpenDungeons != nil {
		m["vortex_always_open_dungeons"] = *r.VortexAlwaysOpenDungeons
	}
	return json.Marshal(m)
}

// bindHostname is GetDrogonBindHostname(), the "ip:port" of the listener, default of
// public_host.
func bindHostname(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	if host == "" {
		host = "0.0.0.0"
	}
	return net.JoinHostPort(host, port)
}

// loadPushSettings reads BF_PUSH and its settings; nil without BF_PUSH. The keys and the
// addresses are checked when the module is created (push.New), at startup.
func loadPushSettings(webBaseURL string) (*push.Config, error) {
	on, err := envBool("BF_PUSH")
	if err != nil || on == nil || !*on {
		return nil, err
	}
	c := &push.Config{
		PublicURL:    env("BF_PUSH_NTFY_URL", ""),
		InternalURL:  env("BF_PUSH_NTFY_INTERNAL_URL", ""),
		VAPIDPublic:  env("BF_PUSH_VAPID_PUBLIC_KEY", ""),
		VAPIDPrivate: env("BF_PUSH_VAPID_PRIVATE_KEY", ""),
		Subject:      env("BF_PUSH_VAPID_SUBJECT", ""),
	}
	if c.PublicURL == "" {
		return nil, fmt.Errorf("BF_PUSH: BF_PUSH_NTFY_URL is missing")
	}
	if c.Subject == "" {
		if !strings.HasPrefix(webBaseURL, "https://") {
			return nil, fmt.Errorf("BF_PUSH: BF_PUSH_VAPID_SUBJECT is missing (mailto: or https:), and BF_WEB_BASE_URL is not https")
		}
		c.Subject = webBaseURL
	}
	hourly, err := envUint32("BF_PUSH_PLAYER_HOURLY", "6")
	if err != nil {
		return nil, err
	}
	if hourly == 0 || hourly > 1000 {
		return nil, fmt.Errorf("BF_PUSH_PLAYER_HOURLY: from 1 to 1000, not %d", hourly)
	}
	c.PlayerHourly = int(hourly)
	return c, nil
}
