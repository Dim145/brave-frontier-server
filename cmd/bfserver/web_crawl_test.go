package main

// Crawl of the whole web admin, all its modules plugged in as by startWebAdmin: end-to-end
// login, each GET route of the registry (menu), each link found in the pages (href, src,
// action, formaction, data-*), the url() of the stylesheets, the paths of the scripts.
// Without a prefix here; under BF_WEB_ADMIN_PREFIX in web_prefix_test.go.
//
// BF_ADMIN_CRAWL_DUMP=<directory>: each page crawled without a prefix is written there,
// normalized (CSRF token, dates, request ids): enough to compare it, byte for byte, with
// the same crawl on the code from before the prefix (this file depends only on it).

import (
	"context"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/webgame"
)

// setAdminPrefix sets the engine prefix (web_prefix_test.go); nil: none.
var setAdminPrefix func(o *web.Options, prefix string)

const (
	crawlFirstPassword = "crawl-initial-1234"
	crawlPassword      = "crawl-test-pass-5678"
	crawlMaxFetch      = 900
)

// crawlAdmin is a complete admin on a test server, and its browser.
type crawlAdmin struct {
	t       *testing.T
	base    string // http://127.0.0.1:port
	prefix  string
	client  *http.Client
	modules []webadmin.Module
	srv     *webadmin.Server
	csrf    string
}

func startCrawlAdmin(t *testing.T, prefix string) *crawlAdmin {
	t.Helper()
	var logw io.Writer = io.Discard
	if os.Getenv("BF_ADMIN_CRAWL_LOG") != "" { // read before clearEnv
		logw = os.Stderr
	}
	clearEnv(t)
	t.Setenv("BF_IMAGEGEN", "true") // the image generation pages too (docs/web/imagegen.md)
	log := slog.New(slog.NewTextHandler(logw, &slog.HandlerOptions{Level: slog.LevelError}))
	audit.SetLogger(log)
	c := cache.New()
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	c.ServerConfig().BalanceRoot = t.TempDir()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(log))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	env := &db.MigrationEnv{
		UnixNow:             func() int64 { return 1_800_000_000 },
		GameDayShiftAt:      func(int64) int64 { return 0 },
		DayClockKeys:        db.DayClockKeys{DailyTasks: "daily_task_day_shift", DailySpin: "daily_spin_day_shift", Gifts: "gift_day_shift"},
		RandomElgifSkillSQL: func() string { return "1012700" },
		ElgifUnitID:         50792,
		AchievementTradeMst: func() []db.AchievementTradeOffer { return nil },
		UnitEvoMst:          func() []db.UnitEvo { return nil },
	}
	if err := d.Migrate(context.Background(), env); err != nil {
		t.Fatal(err)
	}
	opts := web.Options{Log: log, Version: "test"}
	if prefix != "" {
		setAdminPrefix(&opts, prefix)
	}
	eng, err := web.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return time.Unix(1_800_000_000, 0) }
	auth := adminauth.New(adminauth.Options{DB: d, Iterations: func() uint32 { return 1000 }, Now: clock, Log: log,
		Sleep: func(context.Context, time.Duration) {}})
	if _, _, err := auth.EnsureDefaultAdmin(context.Background(), crawlFirstPassword); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadSettings()
	if err != nil {
		t.Fatal(err)
	}
	game, err := webgame.New(gamePagesConfig(eng, d, cfg, log))
	if err != nil {
		t.Fatal(err)
	}
	deps := WebModuleDeps{DB: d, Log: log, Auth: auth, Engine: eng, Cfg: cfg, Sessions: func() int { return 0 }, Game: game}
	var modules []webadmin.Module
	for _, f := range webModules {
		modules = append(modules, f(deps))
	}
	srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: log, Preview: freshPreview{game}, Modules: modules,
		Settings:  func() []webadmin.Setting { return webSettingsView(cfg) },
		Dashboard: func(context.Context) webadmin.Dashboard { return webadmin.Dashboard{Players: 0, Active24h: -1} }})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	jar, _ := cookiejar.New(nil)
	return &crawlAdmin{t: t, base: hs.URL, prefix: prefix, modules: modules, srv: srv, client: &http.Client{Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// p returns the internal path under the prefix.
func (a *crawlAdmin) p(path string) string { return a.prefix + path }

// do sends a request (site path, prefix included); returns the response and its body.
func (a *crawlAdmin) do(method, path string, form url.Values) (*http.Response, string) {
	a.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, a.base+path, body)
	if err != nil {
		a.t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res, err := a.client.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

// expect checks the expected status and, for a redirect, the expected location.
func (a *crawlAdmin) expect(res *http.Response, code int, location string) {
	a.t.Helper()
	if res.StatusCode != code || res.Header.Get("Location") != location {
		a.t.Fatalf("%s %s: %d %q, want %d %q", res.Request.Method, res.Request.URL.Path, res.StatusCode,
			res.Header.Get("Location"), code, location)
	}
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// login runs the end-to-end login. A page requested without a session leads to the login
// with "next"; the initial password forces its change (POST with CSRF token); the logout;
// the next login returns to the requested page.
func (a *crawlAdmin) login() {
	a.t.Helper()
	res, _ := a.do("GET", a.p("/audit-log"), nil)
	a.expect(res, http.StatusSeeOther, a.p("/login?next=%2Faudit-log"))
	res, body := a.do("GET", a.p("/login?next=%2Faudit-log"), nil)
	if res.StatusCode != 200 || !strings.Contains(body, `action="`+a.p("/login")+`"`) || !strings.Contains(body, `name="next" value="/audit-log"`) {
		a.t.Fatalf("login page (%d):\n%s", res.StatusCode, body)
	}
	res, _ = a.do("POST", a.p("/login"), url.Values{"login": {"admin"}, "password": {crawlFirstPassword}, "next": {"/audit-log"}})
	a.expect(res, http.StatusSeeOther, a.p("/password"))
	cookie := res.Header.Get("Set-Cookie")
	if !strings.HasPrefix(cookie, "bfadmin=") || !strings.Contains(cookie, "Path=/;") {
		a.t.Fatalf("session cookie: %q", cookie)
	}
	res, body = a.do("GET", a.p("/password"), nil)
	m := csrfRe.FindStringSubmatch(body)
	if res.StatusCode != 200 || m == nil {
		a.t.Fatalf("password change (%d):\n%s", res.StatusCode, body)
	}
	res, _ = a.do("POST", a.p("/password"), url.Values{"csrf": {m[1]}, "current": {crawlFirstPassword},
		"new": {crawlPassword}, "confirm": {crawlPassword}})
	a.expect(res, http.StatusSeeOther, a.p("/?ok=password"))
	res, body = a.do("GET", a.p("/"), nil)
	if m = csrfRe.FindStringSubmatch(body); res.StatusCode != 200 || m == nil {
		a.t.Fatalf("dashboard (%d)", res.StatusCode)
	}
	res, _ = a.do("POST", a.p("/logout"), url.Values{"csrf": {m[1]}})
	a.expect(res, http.StatusSeeOther, a.p("/login?ok=signed-out"))
	res, _ = a.do("GET", a.p("/"), nil)
	a.expect(res, http.StatusSeeOther, a.p("/login"))
	res, _ = a.do("POST", a.p("/login"), url.Values{"login": {"admin"}, "password": {crawlPassword}, "next": {"/audit-log"}})
	a.expect(res, http.StatusSeeOther, a.p("/audit-log"))
	res, body = a.do("GET", a.p("/audit-log"), nil)
	if m = csrfRe.FindStringSubmatch(body); res.StatusCode != 200 || m == nil {
		a.t.Fatalf("log after login (%d)", res.StatusCode)
	}
	a.csrf = m[1]
}

var (
	attrRe   = regexp.MustCompile(`\s(href|src|action|formaction|data-[a-z-]+)="([^"]*)"`)
	cssURLRe = regexp.MustCompile(`url\(\s*['"]?([^'")]+)['"]?\s*\)`)
	jsPathRe = regexp.MustCompile("[\"'`](/[A-Za-z][^\"'`]*)")
)

// noGameData lists the pages that read a game data file (archive, game image) missing from
// the test, and respond 500 without it; the real test sees them served.
var noGameData = map[string]bool{"/events": true, "/login-calendar": true, "/gates": true, "/shop/expansions": true}

// crawlReport is the result of a crawl.
type crawlReport struct {
	fetched   int
	links     int               // links found (pages, stylesheets, scripts)
	outside   []string          // internal paths outside the prefix
	notFound  []string          // 404 responses
	failed    []string          // 5xx responses
	pages     map[string]string // path -> HTML page (status 200)
	jsLiteral []string          // hard-coded paths in a script
}

// crawl runs the crawl, from the starting paths (without a prefix) to each link found.
func (a *crawlAdmin) crawl(seeds []string) crawlReport {
	a.t.Helper()
	rep := crawlReport{pages: map[string]string{}}
	seen := map[string]bool{}
	variants := map[string]int{}
	var queue []string
	push := func(target string) {
		if seen[target] {
			return
		}
		path, _, _ := strings.Cut(target, "?")
		if variants[path] >= 3 {
			return
		}
		seen[target] = true
		variants[path]++
		queue = append(queue, target)
	}
	for _, s := range seeds {
		push(a.p(s))
	}
	check := func(from, ref, attr string) {
		ref = strings.TrimSpace(html.UnescapeString(ref))
		if ref == "" || strings.HasPrefix(ref, "#") || strings.HasPrefix(ref, "data:") {
			return
		}
		if strings.HasPrefix(attr, "data-") && !strings.HasPrefix(ref, "/") {
			return // a data-* attribute that carries no path
		}
		base, _ := url.Parse(a.base + from)
		u, err := base.Parse(ref)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host != base.Host {
			return // other site, bfcall://, mailto:…
		}
		rep.links++
		if !strings.HasPrefix(u.Path, a.p("/")) {
			rep.outside = append(rep.outside, from+" -> "+attr+"="+ref)
			return
		}
		if attr != "action" && attr != "formaction" {
			u.Fragment = ""
			push(u.RequestURI())
		}
	}
	for len(queue) > 0 && rep.fetched < crawlMaxFetch {
		target := queue[0]
		queue = queue[1:]
		res, body := a.do("GET", target, nil)
		rep.fetched++
		switch {
		case res.StatusCode == http.StatusNotFound:
			// The game images: none here (the content is empty); the stylesheet requests them
			// only if the page carries their class (html.art-…).
			if !strings.HasPrefix(target, a.p("/static/art/")) {
				rep.notFound = append(rep.notFound, target)
			}
			continue
		case res.StatusCode >= 500:
			if !noGameData[strings.TrimPrefix(target, a.prefix)] {
				rep.failed = append(rep.failed, fmt.Sprintf("%s (%d)", target, res.StatusCode))
			}
			continue
		case res.StatusCode >= 300 && res.StatusCode < 400:
			check(target, res.Header.Get("Location"), "href")
			continue
		}
		ctype := res.Header.Get("Content-Type")
		switch {
		case strings.HasPrefix(ctype, "text/html"):
			rep.pages[target] = body
			for _, m := range attrRe.FindAllStringSubmatch(body, -1) {
				check(target, m[2], m[1])
			}
		case strings.HasPrefix(ctype, "text/css"):
			for _, m := range cssURLRe.FindAllStringSubmatch(body, -1) {
				check(target, m[1], "url()")
			}
		case strings.HasPrefix(ctype, "text/javascript"):
			for _, m := range jsPathRe.FindAllStringSubmatch(body, -1) {
				rep.jsLiteral = append(rep.jsLiteral, target+": "+m[1])
			}
		}
	}
	if len(queue) > 0 {
		a.t.Logf("crawl capped at %d requests, %d paths not visited", crawlMaxFetch, len(queue))
	}
	return rep
}

// seeds returns the GET routes of the registry (each menu entry, modules included) and
// those of the core outside the menu.
func (a *crawlAdmin) seeds() []string {
	out := []string{"/", "/accounts", "/accounts/new", "/sessions", "/audit-log", "/audit-log/export.csv", "/audit-log/export.json",
		"/system", "/styleguide", "/password", "/two-factor", "/reauth", "/robots.txt", "/favicon.ico"}
	for _, m := range a.modules {
		out = append(out, m.Path)
	}
	_, body := a.do("GET", a.p("/"), nil)
	for _, m := range attrRe.FindAllStringSubmatch(body, -1) {
		if m[1] == "href" && strings.HasPrefix(m[2], a.p("/")) {
			out = append(out, strings.TrimPrefix(html.UnescapeString(m[2]), a.prefix))
		}
	}
	return out
}

// verify checks: no path outside the prefix, no 404, no error, no hard-coded path in a
// script.
func (rep crawlReport) verify(t *testing.T) {
	t.Helper()
	for name, list := range map[string][]string{"outside the prefix": rep.outside, "404": rep.notFound, "error": rep.failed,
		"hard-coded path in a script": rep.jsLiteral} {
		if len(list) > 0 {
			sort.Strings(list)
			t.Errorf("%s (%d) :\n%s", name, len(list), strings.Join(list[:min(len(list), 40)], "\n"))
		}
	}
	if rep.fetched < 50 || len(rep.pages) < 30 {
		t.Errorf("crawl too short: %d requests, %d pages", rep.fetched, len(rep.pages))
	}
	t.Logf("crawl: %d requests, %d HTML pages, %d links found", rep.fetched, len(rep.pages), rep.links)
}

var (
	normDate  = regexp.MustCompile(`\d{2}/\d{2}/\d{4} \d{2}:\d{2} UTC|\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z`)
	normSpan  = regexp.MustCompile(`(il y a|dans|\bin) [0-9][^<"]*|\b[0-9][0-9a-z ]* ago\b|à l'instant|just now`)
	normRID   = regexp.MustCompile(`\b[0-9a-f]{16}\b`)
	normTimer = regexp.MustCompile(`\b\d+(\.\d+)?\s?(ms|µs|s)\b`)
)

// normalize returns a page without what changes from one crawl to another (CSRF token,
// dates and relative durations, request ids).
func normalize(page, csrf string) string {
	if csrf != "" {
		page = strings.ReplaceAll(page, csrf, "CSRF")
	}
	page = normDate.ReplaceAllString(page, "DATE")
	page = normSpan.ReplaceAllString(page, "DURÉE")
	page = normTimer.ReplaceAllString(page, "TEMPS")
	return normRID.ReplaceAllString(page, "RID")
}

// TestAdminCrawl checks the admin without a prefix, all its modules: end-to-end login,
// crawl without a 404. The BF_ADMIN_CRAWL_DUMP survey, done on the code from before the
// prefix (commit de24829) and on the one after it, showed the 131 pages identical byte for
// byte without a prefix, except for the process memory (/operations). No frozen
// fingerprint here: it would fail every intended change of a template.
func TestAdminCrawl(t *testing.T) {
	dir := os.Getenv("BF_ADMIN_CRAWL_DUMP") // read before clearEnv
	a := startCrawlAdmin(t, "")
	a.login()
	rep := a.crawl(a.seeds())
	rep.verify(t)
	if dir != "" {
		for path, page := range rep.pages {
			name := strings.NewReplacer("/", "_", "?", "@", "&", "+", "%", "~").Replace(path)
			if err := os.WriteFile(filepath.Join(dir, name+".html"), []byte(normalize(page, a.csrf)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}
