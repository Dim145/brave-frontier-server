package main

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/config"
	"bfserver/internal/packets"
)

// clearEnv ensures no BF_* variable (nor DATABASE_URL) is inherited from the test process.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "BF_") || k == "DATABASE_URL" {
			t.Setenv(k, "")
		}
	}
}

// TestSettingsLocalLikeBefore checks that, without any variable, the server section is the
// one from before batch S, byte for byte (C++ defaults for all the other keys).
func TestSettingsLocalLikeBefore(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if c.Storage != "local" || c.MstRoot != "/data/mst" || c.SystemRoot != "/data/system" ||
		c.ArchiveRoot != "/data/archive" || !slices.Equal(c.AssetRoots, []string{"/data/game_content"}) {
		t.Fatalf("defaults: %+v", c)
	}
	got, err := serverSectionJSON(c)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"archive_root":"/data/archive","fps_cap":60,"game_version":21900,"mst_root":"/data/mst",` +
		`"system_root":"/data/system","wallpaper_banner":"/wallpaper/title_logo20151028.jpg"}`
	if string(got) != want {
		t.Fatalf("section server :\n%s\n%s", got, want)
	}
	def, _ := config.Features("")
	if string(packets.Marshal(&c.Features)) != string(packets.Marshal(&def)) {
		t.Fatal("default features")
	}
	notice := config.DefaultNoticeInfo()
	if c.Notice != notice {
		t.Fatalf("default announcement: %+v", c.Notice)
	}
}

func TestSettingsS3(t *testing.T) {
	clearEnv(t)
	t.Setenv("BF_STORAGE", "s3")
	if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_S3_ENDPOINT") {
		t.Fatalf("without an endpoint: %v", err)
	}
	t.Setenv("BF_S3_ENDPOINT", "http://rustfs:9000")
	if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_S3_BUCKET") {
		t.Fatalf("without a bucket: %v", err)
	}
	t.Setenv("BF_S3_BUCKET", "bf-jeu")
	t.Setenv("BF_S3_POLL", "0")
	t.Setenv("BF_ASSETS_DIRS", "game_content:surcouche")
	t.Setenv("BF_ARCHIVE_ROOT", "/autre/archive")
	c, err := loadSettings()
	if err != nil {
		t.Fatal(err)
	}
	// Bucket prefixes, resolved against BF_BASE_DIR: the same paths as locally.
	if c.MstRoot != "/data/mst" || c.SystemRoot != "/data/system" || c.ArchiveRoot != "/autre/archive" ||
		!slices.Equal(c.AssetRoots, []string{"/data/game_content", "/data/surcouche"}) {
		t.Fatalf("s3 roots: %+v", c)
	}
	if c.S3.Endpoint != "http://rustfs:9000" || c.S3.Bucket != "bf-jeu" || c.S3.Region != "us-east-1" ||
		c.S3.Poll >= 0 || c.S3.Flush != 5*time.Second || c.S3.BucketLookup != "auto" {
		t.Fatalf("S3: %+v", c.S3)
	}
	t.Setenv("BF_S3_ACCESS_KEY", "lone")
	if _, err := loadSettings(); err == nil {
		t.Fatal("access key without a secret key accepted")
	}
	// OPS-4: the example credentials of docker/prod/.env.example are refused.
	t.Setenv("BF_S3_ACCESS_KEY", "example-key-s3")
	t.Setenv("BF_S3_SECRET_KEY", "example0change0this0s30secret")
	if _, err := loadSettings(); err == nil {
		t.Fatal("example S3 credentials accepted")
	}
	t.Setenv("BF_S3_SECRET_KEY", "")
	t.Setenv("BF_S3_ACCESS_KEY", "")
	t.Setenv("BF_STORAGE", "nfs")
	if _, err := loadSettings(); err == nil {
		t.Fatal("BF_STORAGE=nfs accepted")
	}
}

// TestSettingsExamplePassword checks that the example PostgreSQL password of
// docker/prod/.env.example is refused (OPS-4), and that a real one is accepted.
func TestSettingsExamplePassword(t *testing.T) {
	clearEnv(t)
	t.Setenv("BF_DB_DRIVER", "postgres")
	t.Setenv("DATABASE_URL", "postgres://bf:example0change0this0pg0password@postgres:5432/bf?sslmode=disable")
	if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("example password: %v", err)
	}
	t.Setenv("DATABASE_URL", "postgres://bf:Zq7kR2mW9xL4@postgres:5432/bf?sslmode=disable")
	if _, err := loadSettings(); err != nil {
		t.Fatal(err)
	}
}

// TestSettingsRules checks the ServerConfig keys set by the environment.
func TestSettingsRules(t *testing.T) {
	clearEnv(t)
	t.Setenv("BF_REQUIRE_SESSION_TOKEN", "false")
	t.Setenv("BF_TRANSFER_CODE_TTL_DAYS", "0")
	t.Setenv("BF_TRANSFER_PBKDF2_ITERATIONS", "1000")
	t.Setenv("BF_TRANSFER_CLAIM_TTL_SECONDS", "60")
	t.Setenv("BF_VORTEX_WEEKEND_OPENS_ALL", "1")
	t.Setenv("BF_VORTEX_ALWAYS_OPEN_DUNGEONS", "[]")
	c, err := loadSettings()
	if err != nil {
		t.Fatal(err)
	}
	section, err := serverSection(c)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := config.NewServerConfig(section)
	if err != nil {
		t.Fatal(err)
	}
	if sc.RequireSessionToken || sc.TransferCodeTtlDays != 0 || sc.TransferPbkdf2Iterations != 100000 ||
		sc.TransferClaimTtlSeconds != 60 || !sc.VortexWeekendOpensAll || sc.VortexAlwaysOpenDungeons.Len() != 0 {
		t.Fatalf("ServerConfig: %+v", sc)
	}
	t.Setenv("BF_VORTEX_ALWAYS_OPEN_DUNGEONS", "100000, 100300")
	c, _ = loadSettings()
	section, _ = serverSection(c)
	sc, _ = config.NewServerConfig(section)
	if !slices.Equal(sc.VortexAlwaysOpenDungeons.Values(), []int32{100000, 100300}) {
		t.Fatalf("dungeons always open: %v", sc.VortexAlwaysOpenDungeons.Values())
	}
	for k, v := range map[string]string{"BF_REQUIRE_SESSION_TOKEN": "maybe", "BF_TRANSFER_CODE_TTL_DAYS": "-1",
		"BF_VORTEX_ALWAYS_OPEN_DUNGEONS": "a,b"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, v)
			if _, err := loadSettings(); err == nil {
				t.Fatalf("%s=%s accepted", k, v)
			}
		})
	}
}

func TestSettingsSystem(t *testing.T) {
	clearEnv(t)
	t.Setenv("BF_FEATURES", `{"guild":0}`)
	t.Setenv("BF_NOTICE_ID", "12")
	t.Setenv("BF_NOTICE_URL", "http://example/notice")
	c, err := loadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if c.Features.EnableGuilds || !c.Features.MultiSummon || c.Notice.ID != 12 || c.Notice.URL != "http://example/notice" {
		t.Fatalf("features %v, announcement %+v", c.Features.EnableGuilds, c.Notice)
	}
	t.Setenv("BF_FEATURES", `{"guilde":0}`)
	if _, err := loadSettings(); err == nil {
		t.Fatal("unknown features.json key accepted")
	}
}

// Go extension (accounts, step 3): BF_ACCOUNT_REMINDER, active by default.
func TestSettingsAccountReminder(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	if err != nil || !c.AccountReminder {
		t.Fatalf("default: %v %v", c.AccountReminder, err)
	}
	for v, want := range map[string]bool{"false": false, "0": false, "true": true, "1": true} {
		t.Setenv("BF_ACCOUNT_REMINDER", v)
		if c, err = loadSettings(); err != nil || c.AccountReminder != want {
			t.Errorf("%q: %v %v", v, c.AccountReminder, err)
		}
	}
	t.Setenv("BF_ACCOUNT_REMINDER", "oui")
	if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_ACCOUNT_REMINDER") {
		t.Errorf("invalid value: %v", err)
	}
}

// Intended deviations E27 and E28: BF_LOCK_FIXES, active by default, shown by the
// Configuration page.
func TestSettingsLockFixes(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	if err != nil || !c.LockFixes {
		t.Fatalf("default: %v %v", c.LockFixes, err)
	}
	for v, want := range map[string]bool{"false": false, "0": false, "true": true, "1": true} {
		t.Setenv("BF_LOCK_FIXES", v)
		if c, err = loadSettings(); err != nil || c.LockFixes != want {
			t.Errorf("%q: %v %v", v, c.LockFixes, err)
		}
		shown := false
		for _, s := range webSettingsView(c) {
			shown = shown || (s.Name == "BF_LOCK_FIXES" && s.Value == strconv.FormatBool(want))
		}
		if !shown {
			t.Errorf("%q: BF_LOCK_FIXES missing from the Configuration page", v)
		}
	}
	t.Setenv("BF_LOCK_FIXES", "oui")
	if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_LOCK_FIXES") {
		t.Errorf("invalid value: %v", err)
	}
}

// Intended deviation E43: BF_GACHA_PRELOAD, active by default, shown by the Configuration
// page.
func TestSettingsGachaPreload(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	if err != nil || !c.GachaPreload {
		t.Fatalf("default: %v %v", c.GachaPreload, err)
	}
	for v, want := range map[string]bool{"false": false, "0": false, "true": true, "1": true} {
		t.Setenv("BF_GACHA_PRELOAD", v)
		if c, err = loadSettings(); err != nil || c.GachaPreload != want {
			t.Errorf("%q: %v %v", v, c.GachaPreload, err)
		}
		shown := false
		for _, s := range webSettingsView(c) {
			shown = shown || (s.Name == "BF_GACHA_PRELOAD" && s.Value == strconv.FormatBool(want))
		}
		if !shown {
			t.Errorf("%q: BF_GACHA_PRELOAD missing from the Configuration page", v)
		}
	}
	t.Setenv("BF_GACHA_PRELOAD", "oui")
	if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_GACHA_PRELOAD") {
		t.Errorf("invalid value: %v", err)
	}
}

// BF_HUGE_PAGES, off by default, shown by the Configuration page.
func TestSettingsHugePages(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	if err != nil || c.HugePages {
		t.Fatalf("default: %v %v", c.HugePages, err)
	}
	for v, want := range map[string]bool{"false": false, "0": false, "true": true, "1": true} {
		t.Setenv("BF_HUGE_PAGES", v)
		if c, err = loadSettings(); err != nil || c.HugePages != want {
			t.Errorf("%q: %v %v", v, c.HugePages, err)
		}
		shown := false
		for _, s := range webSettingsView(c) {
			shown = shown || (s.Name == "BF_HUGE_PAGES" && s.Value == strconv.FormatBool(want))
		}
		if !shown {
			t.Errorf("%q: BF_HUGE_PAGES missing from the Configuration page", v)
		}
	}
	t.Setenv("BF_HUGE_PAGES", "oui")
	if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_HUGE_PAGES") {
		t.Errorf("invalid value: %v", err)
	}
}

// Intended deviation E62: BF_KEEP_UNIT_CHOICES, active by default, shown by the Configuration
// page.
func TestSettingsKeepUnitChoices(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	if err != nil || !c.KeepUnitChoices {
		t.Fatalf("default: %v %v", c.KeepUnitChoices, err)
	}
	for v, want := range map[string]bool{"false": false, "0": false, "true": true, "1": true} {
		t.Setenv("BF_KEEP_UNIT_CHOICES", v)
		if c, err = loadSettings(); err != nil || c.KeepUnitChoices != want {
			t.Errorf("%q: %v %v", v, c.KeepUnitChoices, err)
		}
		shown := false
		for _, s := range webSettingsView(c) {
			shown = shown || (s.Name == "BF_KEEP_UNIT_CHOICES" && s.Value == strconv.FormatBool(want))
		}
		if !shown {
			t.Errorf("%q: BF_KEEP_UNIT_CHOICES missing from the Configuration page", v)
		}
	}
	t.Setenv("BF_KEEP_UNIT_CHOICES", "oui")
	if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_KEEP_UNIT_CHOICES") {
		t.Errorf("invalid value: %v", err)
	}
}

// Intended deviation E60: BF_TILE_PAD, active by default, shown by the Configuration page.
func TestSettingsTilePad(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	if err != nil || !c.TilePad {
		t.Fatalf("default: %v %v", c.TilePad, err)
	}
	for v, want := range map[string]bool{"false": false, "0": false, "true": true, "1": true} {
		t.Setenv("BF_TILE_PAD", v)
		if c, err = loadSettings(); err != nil || c.TilePad != want {
			t.Errorf("%q: %v %v", v, c.TilePad, err)
		}
		shown := false
		for _, s := range webSettingsView(c) {
			shown = shown || (s.Name == "BF_TILE_PAD" && s.Value == strconv.FormatBool(want))
		}
		if !shown {
			t.Errorf("%q: BF_TILE_PAD missing from the Configuration page", v)
		}
	}
	t.Setenv("BF_TILE_PAD", "oui")
	if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_TILE_PAD") {
		t.Errorf("invalid value: %v", err)
	}
}

// Go extension (X12, languages of the patched client): BF_LANGUAGES, default es,pt,th,id,vi
// (French at 0), "none", rejected values.
func TestSettingsLanguages(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	// French is listed by default (batch B3); languageCheck.php offers it only if its column
	// is served (server/client_texts.json, extension X13).
	if err != nil || !slices.Equal(c.Languages, []string{"es", "pt", "th", "id", "vi", "fr"}) {
		t.Fatalf("default: %q %v", c.Languages, err)
	}
	for v, want := range map[string][]string{
		"none":      {},
		"NONE":      {},
		"es":        {"es"},
		" th , ES ": {"th", "es"},
		"fr,es":     {"fr", "es"},
		"vi id":     {"vi", "id"},
		"es,,pt":    {"es", "pt"},
	} {
		t.Setenv("BF_LANGUAGES", v)
		if c, err = loadSettings(); err != nil || c.Languages == nil || !slices.Equal(c.Languages, want) {
			t.Errorf("%q: %q %v", v, c.Languages, err)
		}
	}
	for _, v := range []string{"en", "es,en", "xx", "es,es", ",", "fr-FR", "es;pt"} {
		t.Setenv("BF_LANGUAGES", v)
		if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_LANGUAGES") {
			t.Errorf("%q accepted: %v", v, err)
		}
	}
}

// Go extension (accounts, docs/accounts.md): BF_WEB_BASE_URL validated at startup.
func TestSettingsWebBaseURL(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	if err != nil || c.WebBaseURL != "" {
		t.Fatalf("default: %q %v", c.WebBaseURL, err)
	}
	t.Setenv("BF_WEB_BASE_URL", "https://bf.example.com/")
	if c, err = loadSettings(); err != nil || c.WebBaseURL != "https://bf.example.com" {
		t.Fatalf("base: %q %v", c.WebBaseURL, err)
	}
	for _, bad := range []string{"bf.example.com", "ftp://bf.example.com", "https://bf.example.com/?a=1"} {
		t.Setenv("BF_WEB_BASE_URL", bad)
		if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_WEB_BASE_URL") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// Web interface (docs/web.md): defaults, validation, an invalid value prevents startup.
func TestWebSettings(t *testing.T) {
	clearEnv(t)
	c, err := loadSettings()
	if err != nil {
		t.Fatal(err)
	}
	w := c.Web
	if !w.GamePages || !w.Public || w.Lang != "en" || w.AdminListen != "" || w.AllowHTTP || w.RequireTOTP || !w.enabled() || w.PowerFile != "" {
		t.Fatalf("defaults: %+v", w)
	}
	t.Setenv("BF_WEB_GAME_PAGES", "false")
	t.Setenv("BF_WEB_PUBLIC", "0")
	if c, _ = loadSettings(); c.Web.enabled() {
		t.Fatal("switches disabled")
	}
	t.Setenv("BF_WEB_ADMIN_LISTEN", "127.0.0.1:9091")
	t.Setenv("BF_WEB_ADMIN_ORIGIN", "https://admin.example.com/")
	t.Setenv("BF_WEB_TRUSTED_PROXIES", "10.0.0.0/8, 192.0.2.1,::1")
	t.Setenv("BF_WEB_LANG", "FR")
	t.Setenv("BF_WEB_GAME_FONT", "fonts/rodin.woff2")
	t.Setenv("BF_WEB_POWER_FILE", "couches/cotes/power.json")
	t.Setenv("BF_WEB_ADMIN_REQUIRE_TOTP", "true")
	c, err = loadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if !c.Web.RequireTOTP {
		t.Fatal("BF_WEB_ADMIN_REQUIRE_TOTP=true ignored")
	}
	if c.Web.AdminOrigin != "https://admin.example.com" || len(c.Web.TrustedProxies) != 3 || c.Web.Lang != "fr" ||
		c.Web.GameFont != "/data/fonts/rodin.woff2" || c.Web.PowerFile != "/data/couches/cotes/power.json" || !c.Web.enabled() {
		t.Fatalf("settings: %+v", c.Web)
	}
	// An absolute path stays as is; the Configuration page of the admin shows it.
	t.Setenv("BF_WEB_POWER_FILE", "/srv/power.json")
	if c, err = loadSettings(); err != nil || c.Web.PowerFile != "/srv/power.json" {
		t.Fatalf("absolute BF_WEB_POWER_FILE: %q %v", c.Web.PowerFile, err)
	}
	shown := false
	for _, s := range webSettingsView(c) {
		shown = shown || (s.Name == "BF_WEB_POWER_FILE" && s.Value == "/srv/power.json")
	}
	if !shown {
		t.Fatal("BF_WEB_POWER_FILE missing from the Configuration page")
	}
	if c.Web.TrustedProxies[1].String() != "192.0.2.1/32" {
		t.Fatalf("address alone: %v", c.Web.TrustedProxies[1])
	}
	// The source of the rating: optional text and link, shown on the Configuration page.
	if c.Web.PowerSource != "" || c.Web.PowerSourceURL != "" {
		t.Fatalf("default source: %q %q", c.Web.PowerSource, c.Web.PowerSourceURL)
	}
	t.Setenv("BF_WEB_POWER_SOURCE", " Example ratings ")
	t.Setenv("BF_WEB_POWER_SOURCE_URL", "https://ratings.example.org/units")
	if c, err = loadSettings(); err != nil || c.Web.PowerSource != "Example ratings" || c.Web.PowerSourceURL != "https://ratings.example.org/units" {
		t.Fatalf("rating source: %q %q %v", c.Web.PowerSource, c.Web.PowerSourceURL, err)
	}
	rows := map[string]string{}
	for _, s := range webSettingsView(c) {
		rows[s.Name] = s.Value
	}
	if rows["BF_WEB_POWER_SOURCE"] != "Example ratings" || rows["BF_WEB_POWER_SOURCE_URL"] != "https://ratings.example.org/units" {
		t.Fatalf("source missing from the Configuration page: %v", rows)
	}
	for _, bad := range []string{"javascript:alert(1)", "ftp://ratings.example.org/", "https://", "https://me@ratings.example.org/", "ratings.example.org"} {
		t.Setenv("BF_WEB_POWER_SOURCE_URL", bad)
		if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_WEB_POWER_SOURCE_URL") {
			t.Fatalf("BF_WEB_POWER_SOURCE_URL=%q accepted: %v", bad, err)
		}
	}
	t.Setenv("BF_WEB_POWER_SOURCE", "two\nlines")
	t.Setenv("BF_WEB_POWER_SOURCE_URL", "")
	if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_WEB_POWER_SOURCE") {
		t.Fatalf("source on two lines accepted: %v", err)
	}
	t.Setenv("BF_WEB_POWER_SOURCE", "")
	t.Setenv("BF_WEB_POWER_SOURCE_URL", "https://ratings.example.org/units")
	if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_WEB_POWER_SOURCE_URL") {
		t.Fatalf("link without a source accepted: %v", err)
	}
	t.Setenv("BF_WEB_POWER_SOURCE_URL", "")
	for key, bad := range map[string]string{
		"BF_WEB_ADMIN_LISTEN":       "9091",
		"BF_WEB_ADMIN_PASSWORD":     "short",
		"BF_WEB_ADMIN_ORIGIN":       "https://admin.example.com/chemin",
		"BF_WEB_TRUSTED_PROXIES":    "not-a-network",
		"BF_WEB_LANG":               "de",
		"BF_WEB_ADMIN_ALLOW_HTTP":   "maybe",
		"BF_WEB_ADMIN_REQUIRE_TOTP": "sans doute",
		"BF_WEB_POWER_SOURCE":       strings.Repeat("x", 81),
	} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, bad)
			if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("%s=%q accepted: %v", key, bad, err)
			}
		})
	}
}

// BF_WEB_ADMIN_PREFIX (docs/web.md "On a single domain, behind a proxy"): empty or "/"
// without a prefix, trailing "/" removed, any other form rejected at startup; the
// Configuration page shows it only when set.
func TestWebAdminPrefix(t *testing.T) {
	clearEnv(t)
	for in, want := range map[string]string{
		"":                            "",
		"/":                           "",
		"  /  ":                       "",
		"/admin":                      "/admin",
		"/admin/":                     "/admin",
		" /admin/ ":                   "/admin",
		"/bf/admin":                   "/bf/admin",
		"/a.b_c~d-e/f":                "/a.b_c~d-e/f",
		"/" + strings.Repeat("x", 63): "/" + strings.Repeat("x", 63),
	} {
		t.Setenv("BF_WEB_ADMIN_PREFIX", in)
		c, err := loadSettings()
		if err != nil || c.Web.AdminPrefix != want {
			t.Fatalf("BF_WEB_ADMIN_PREFIX=%q: %q %v, want %q", in, c.Web.AdminPrefix, err, want)
		}
		shown := false
		for _, s := range webSettingsView(c) {
			shown = shown || s.Name == "BF_WEB_ADMIN_PREFIX"
		}
		if shown != (want != "") {
			t.Fatalf("BF_WEB_ADMIN_PREFIX=%q: shown on the Configuration page: %v", in, shown)
		}
	}
	for _, bad := range []string{"admin", "//", "/admin//", "//admin", "/./x", "/x/..", "/../admin", "/ad min", "/admin?x=1",
		"/admin#x", "/adm%69n", "/é", "/admin\\x", "https://example.com/admin", "/" + strings.Repeat("x", 64)} {
		t.Setenv("BF_WEB_ADMIN_PREFIX", bad)
		if _, err := loadSettings(); err == nil || !strings.Contains(err.Error(), "BF_WEB_ADMIN_PREFIX") {
			t.Fatalf("BF_WEB_ADMIN_PREFIX=%q accepted: %v", bad, err)
		}
	}
}

// TestExampleSecretMarkers: the markers of the current example and those of the example before
// 2026-12-06 (French) are both refused; a real value is not.
func TestExampleSecretMarkers(t *testing.T) {
	for s, want := range map[string]bool{"example0change0this0s30secret": true, "example-key-public": true,
		"exemple0changer0ce0secret0s3": true, "exemple-cle-s3": true, "k3Jx9-real-secret": false} {
		if exampleSecret(s) != want {
			t.Errorf("exampleSecret(%q) = %v", s, !want)
		}
	}
}
