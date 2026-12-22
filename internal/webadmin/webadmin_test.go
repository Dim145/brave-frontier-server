package webadmin

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func init() { audit.SetLogger(quiet) }

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func testDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	env := &db.MigrationEnv{
		UnixNow:             func() int64 { return 1_800_000_000 },
		GameDayShiftAt:      func(int64) int64 { return 0 },
		DayClockKeys:        db.DayClockKeys{DailyTasks: "daily_task_day_shift", DailySpin: "daily_spin_day_shift", Gifts: "gift_day_shift"},
		RandomElgifSkillSQL: func() string { return "1012700" },
		ElgifUnitID:         50792,
		AchievementTradeMst: func() []db.AchievementTradeOffer { return nil },
		UnitEvoMst:          func() []db.UnitEvo { return nil },
	}
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatal(err)
	}
	return d
}

// fakePreview is two in-game pages for the preview.
type fakePreview struct{}

func (fakePreview) PreviewPages() [][2]string { return [][2]string{{"terms", "Conditions"}} }
func (fakePreview) RenderPreview(w http.ResponseWriter, r *http.Request, key string) bool {
	if key != "terms" {
		return false
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, "<!doctype html><title>Terms</title><p>terms</p>")
	return true
}

type env struct {
	t     *testing.T
	srv   *httptest.Server
	auth  *adminauth.Service
	web   *Server
	clock *clock
	pw    string // drawn initial password
}

func newEnv(t *testing.T, mutate func(*Config)) *env {
	t.Helper()
	d := testDB(t)
	clk := &clock{t: time.Unix(1_800_000_000, 0)}
	auth := adminauth.New(adminauth.Options{DB: d, Iterations: func() uint32 { return 1000 }, Now: clk.now, Log: quiet,
		Sleep: func(context.Context, time.Duration) {}})
	_, gen, err := auth.EnsureDefaultAdmin(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	eng, err := web.New(web.Options{Log: quiet, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Auth: auth, Engine: eng, Log: quiet, Preview: fakePreview{}, StartedAt: clk.now(),
		Settings: func() []Setting {
			return []Setting{{Group: i18n.Msg{ID: "Interface web"}, Name: "BF_WEB_ADMIN_LISTEN", Value: "127.0.0.1:9091"},
				{Group: i18n.Msg{ID: "Exploitation"}, Name: "BF_ADMIN_TOKEN", Value: "set (64 characters)", Secret: true}}
		},
		Dashboard: func(context.Context) Dashboard {
			return Dashboard{Players: 3, GameSessions: 1, NextDaily: 1_800_010_000}
		},
		Content: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "image "+r.URL.Path)
		})}
	if mutate != nil {
		mutate(&cfg)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return &env{t: t, srv: srv, auth: auth, web: s, clock: clk, pw: gen}
}

// browser is a browser (cookies) that does not follow redirects.
type browser struct {
	e      *env
	c      *http.Client
	header http.Header
}

func (e *env) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{e: e, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}, header: http.Header{}}
}

type resp struct {
	code int
	loc  string
	body string
	h    http.Header
}

func (b *browser) do(method, path string, form url.Values) resp {
	b.e.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(method, b.e.srv.URL+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range b.header {
		req.Header[k] = v
	}
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return resp{code: res.StatusCode, loc: res.Header.Get("Location"), body: string(data), h: res.Header}
}

func (b *browser) get(path string) resp { return b.do(http.MethodGet, path, nil) }

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// csrf returns the CSRF token of a page.
func (b *browser) csrf(path string) string {
	b.e.t.Helper()
	r := b.get(path)
	m := csrfRe.FindStringSubmatch(r.body)
	if m == nil {
		b.e.t.Fatalf("no CSRF token on %s (%d)", path, r.code)
	}
	return m[1]
}

// post sends a form with the CSRF token of page from.
func (b *browser) post(from, path string, form url.Values) resp {
	b.e.t.Helper()
	if form == nil {
		form = url.Values{}
	}
	form.Set("csrf", b.csrf(from))
	return b.do(http.MethodPost, path, form)
}

func (b *browser) login(login, password string) resp {
	return b.do(http.MethodPost, "/login", url.Values{"login": {login}, "password": {password}})
}

// ownerBrowser returns the initial admin account, password changed.
func (e *env) ownerBrowser() *browser {
	e.t.Helper()
	b := e.browser()
	if r := b.login("admin", e.pw); r.code != http.StatusSeeOther || r.loc != "/password" {
		e.t.Fatalf("login: %d %s", r.code, r.loc)
	}
	if r := b.post("/password", "/password", url.Values{"new": {"owner passphrase one"}, "confirm": {"owner passphrase one"}}); r.code != http.StatusSeeOther {
		e.t.Fatalf("forced change: %d %s", r.code, r.body)
	}
	return b
}

func TestDefaultAdminForcedChange(t *testing.T) {
	e := newEnv(t, nil)
	b := e.browser()
	if r := b.get("/"); r.code != http.StatusSeeOther || r.loc != "/login" {
		t.Fatalf("without a session: %d %s", r.code, r.loc)
	}
	if r := b.get("/audit-log?actor=x"); r.code != http.StatusSeeOther || r.loc != "/login?next=%2Faudit-log%3Factor%3Dx" {
		t.Fatalf("next: %s", r.loc)
	}
	r := b.get("/login")
	if r.code != 200 || !strings.Contains(r.body, `autocomplete="current-password"`) {
		t.Fatalf("login page: %d", r.code)
	}
	if got := r.h.Get("Content-Security-Policy"); got != web.CSPAdmin {
		t.Fatalf("CSP: %q", got)
	}
	if r.h.Get("X-Frame-Options") != "DENY" || r.h.Get("Cache-Control") != "no-store" || r.h.Get("X-Robots-Tag") != "noindex, nofollow" {
		t.Fatalf("headers: %v", r.h)
	}
	if r := b.login("admin", "wrong password here"); r.code != http.StatusUnauthorized || !strings.Contains(r.body, "Wrong username or password.") {
		t.Fatalf("wrong password: %d", r.code)
	}
	if r := b.login("nobody", "wrong password here"); r.code != http.StatusUnauthorized || !strings.Contains(r.body, "Wrong username or password.") {
		t.Fatalf("unknown username: %d", r.code)
	}
	r = b.login("admin", e.pw)
	if r.code != http.StatusSeeOther || r.loc != "/password" {
		t.Fatalf("login: %d %s", r.code, r.loc)
	}
	ck := r.h.Get("Set-Cookie")
	if !strings.HasPrefix(ck, "bfadmin=") || !strings.Contains(ck, "HttpOnly") || !strings.Contains(ck, "SameSite=Strict") || strings.Contains(ck, "Secure") {
		t.Fatalf("cookie: %s", ck)
	}
	// No page before the change.
	for _, p := range []string{"/", "/audit-log", "/accounts", "/styleguide"} {
		if r := b.get(p); r.code != http.StatusSeeOther || r.loc != "/password" {
			t.Fatalf("%s before the change: %d %s", p, r.code, r.loc)
		}
	}
	r = b.get("/password")
	if r.code != 200 || !strings.Contains(r.body, "temporary password") || strings.Contains(r.body, `id="current"`) {
		t.Fatalf("forced page: %d", r.code)
	}
	r = b.post("/password", "/password", url.Values{"new": {"password1234"}, "confirm": {"password1234"}})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "most common") {
		t.Fatalf("common password: %d", r.code)
	}
	r = b.post("/password", "/password", url.Values{"new": {"owner passphrase one"}, "confirm": {"owner passphrase one"}})
	if r.code != http.StatusSeeOther || r.loc != "/?ok=password" {
		t.Fatalf("change: %d %s", r.code, r.loc)
	}
	r = b.get("/?ok=password")
	if r.code != 200 || !strings.Contains(r.body, "Dashboard") || !strings.Contains(r.body, "Password changed") {
		t.Fatalf("dashboard: %d", r.code)
	}
	// Sign out.
	if r := b.post("/", "/logout", nil); r.code != http.StatusSeeOther || r.loc != "/login?ok=signed-out" {
		t.Fatalf("logout: %d %s", r.code, r.loc)
	}
	if r := b.get("/"); r.code != http.StatusSeeOther {
		t.Fatalf("after logout: %d", r.code)
	}
}

func TestCSRFAndOrigin(t *testing.T) {
	e := newEnv(t, nil)
	b := e.ownerBrowser()
	// Without a token: audited rejection.
	if r := b.do(http.MethodPost, "/logout", url.Values{}); r.code != http.StatusForbidden || !strings.Contains(r.body, "Form expired") {
		t.Fatalf("without a token: %d", r.code)
	}
	if r := b.do(http.MethodPost, "/logout", url.Values{"csrf": {"bogus"}}); r.code != http.StatusForbidden {
		t.Fatalf("bogus token: %d", r.code)
	}
	// Token by header (scripts).
	tok := b.csrf("/")
	b.header.Set("X-CSRF-Token", tok)
	if r := b.do(http.MethodPost, "/sessions/close-all", url.Values{}); r.code != http.StatusSeeOther {
		t.Fatalf("token in a header: %d", r.code)
	}
	recs, _ := audit.List(ctx, e.auth.DB(), audit.Filter{Action: "auth.csrf.reject"})
	if len(recs) != 2 {
		t.Fatalf("audited CSRF refusals: %d", len(recs))
	}
	// Other origin (browser): rejected before anything, login included.
	c := e.browser()
	c.header.Set("Sec-Fetch-Site", "cross-site")
	if r := c.login("admin", "owner passphrase one"); r.code != http.StatusForbidden || !strings.Contains(r.body, "another site") {
		t.Fatalf("login from another origin: %d", r.code)
	}
	c.header = http.Header{"Origin": {"https://evil.example"}}
	if r := c.login("admin", "owner passphrase one"); r.code != http.StatusForbidden {
		t.Fatalf("foreign Origin: %d", r.code)
	}
	c.header = http.Header{"Sec-Fetch-Site": {"same-origin"}}
	if r := c.login("admin", "owner passphrase one"); r.code != http.StatusSeeOther {
		t.Fatalf("same origin: %d", r.code)
	}
}

func TestRolesAndAccounts(t *testing.T) {
	e := newEnv(t, nil)
	owner := e.ownerBrowser()
	// Creation of an editor (sensitive mode: password entered just now).
	r := owner.get("/accounts/new")
	if r.code != 200 {
		t.Fatalf("form: %d", r.code)
	}
	r = owner.post("/accounts/new", "/accounts/new", url.Values{"login": {"a b"}, "role": {"editor"}})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "3 to 32 characters") {
		t.Fatalf("invalid username: %d", r.code)
	}
	r = owner.post("/accounts/new", "/accounts/new", url.Values{"login": {"gestion"}, "display_name": {"Manager <b>"}, "role": {"editor"}})
	m := regexp.MustCompile(`id="temporary-password">([A-Za-z0-9]{20})<`).FindStringSubmatch(r.body)
	if r.code != 200 || m == nil {
		t.Fatalf("creation: %d", r.code)
	}
	temp := m[1]
	// The editor: forced change, then no accounts (audited 403), but the audit log.
	ed := e.browser()
	if r := ed.login("gestion", temp); r.loc != "/password" {
		t.Fatalf("manager login: %s", r.loc)
	}
	if r := ed.post("/password", "/password", url.Values{"new": {"editor passphrase two"}, "confirm": {"editor passphrase two"}}); r.code != http.StatusSeeOther {
		t.Fatalf("manager's change: %d", r.code)
	}
	r = ed.get("/accounts")
	if r.code != http.StatusForbidden || !strings.Contains(r.body, "Access denied") {
		t.Fatalf("accounts for a manager: %d", r.code)
	}
	if r := ed.do(http.MethodPost, "/accounts/new", url.Values{"csrf": {ed.csrf("/")}, "login": {"intrus"}, "role": {"owner"}}); r.code != http.StatusForbidden {
		t.Fatalf("creation by a manager: %d", r.code)
	}
	if strings.Contains(ed.get("/").body, `href="/accounts"`) {
		t.Fatal("the manager's menu shows the accounts")
	}
	if r := ed.get("/audit-log"); r.code != 200 {
		t.Fatalf("manager's log: %d", r.code)
	}
	if recs, _ := audit.List(ctx, e.auth.DB(), audit.Filter{Action: "auth.permission.reject"}); len(recs) != 2 {
		t.Fatalf("audited permission refusals: %d", len(recs))
	}
	// A viewer does not see the audit log.
	r = owner.post("/accounts/new", "/accounts/new", url.Values{"login": {"reader"}, "role": {"viewer"}})
	vtemp := regexp.MustCompile(`id="temporary-password">([A-Za-z0-9]{20})<`).FindStringSubmatch(r.body)[1]
	v := e.browser()
	v.login("reader", vtemp)
	v.post("/password", "/password", url.Values{"new": {"viewer passphrase three"}, "confirm": {"viewer passphrase three"}})
	if r := v.get("/audit-log"); r.code != http.StatusForbidden {
		t.Fatalf("log for a viewer: %d", r.code)
	}
	if r := v.get("/system"); r.code != 200 || !strings.Contains(r.body, "BF_WEB_ADMIN_LISTEN") {
		t.Fatalf("configuration for a viewer: %d", r.code)
	}
	// Account list and page, escaping of the display name.
	r = owner.get("/accounts")
	if r.code != 200 || !strings.Contains(r.body, "gestion") || strings.Contains(r.body, "Manager <b>") {
		t.Fatalf("list: %d", r.code)
	}
	acc, _ := adminauth.AccountByKey(ctx, e.auth.DB(), "gestion")
	id := "/accounts/" + itoa(acc.ID)
	if r := owner.get(id); r.code != 200 || !strings.Contains(r.body, "Close their sessions") {
		t.Fatalf("account page: %d", r.code)
	}
	// Role, then last owner protected.
	if r := owner.post(id, id+"/role", url.Values{"role": {"viewer"}}); r.code != http.StatusSeeOther {
		t.Fatalf("role: %d", r.code)
	}
	self, _ := adminauth.AccountByKey(ctx, e.auth.DB(), "admin")
	selfPath := "/accounts/" + itoa(self.ID)
	if r := owner.post(selfPath, selfPath+"/role", url.Values{"role": {"editor"}}); r.code != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "last active owner") {
		t.Fatalf("last owner: %d", r.code)
	}
	// Disabling: the editor's session drops.
	if r := owner.post(id, id+"/deactivate", nil); r.code != http.StatusSeeOther {
		t.Fatalf("disabling: %d", r.code)
	}
	if r := ed.get("/"); r.code != http.StatusSeeOther {
		t.Fatalf("session of a disabled account: %d", r.code)
	}
	// Reset: temporary password shown once.
	owner.post(id, id+"/reactivate", nil)
	r = owner.post(id, id+"/reset", nil)
	if r.code != 200 || !regexp.MustCompile(`id="temporary-password">[A-Za-z0-9]{20}<`).MatchString(r.body) {
		t.Fatalf("reset: %d", r.code)
	}
	// No other route creates an account.
	for _, p := range []string{"/register", "/inscription", "/accounts/creer", "/api/comptes"} {
		if r := owner.do(http.MethodPost, p, url.Values{"csrf": {owner.csrf("/")}, "login": {"x"}}); r.code != http.StatusNotFound &&
			r.code != http.StatusMethodNotAllowed {
			t.Fatalf("%s: %d", p, r.code)
		}
	}
	// Audit log: creation and rejections visible, audited export.
	r = owner.get("/audit-log?action=accounts")
	if r.code != 200 || !strings.Contains(r.body, "accounts.create") {
		t.Fatalf("filtered log: %d", r.code)
	}
	// A former domain ("compte", one release) reads as its new name, in the export too.
	r = owner.get("/audit-log/export.csv?action=compte&target_kind=compte")
	if r.code != 200 || !strings.HasPrefix(r.h.Get("Content-Type"), "text/csv") || !strings.Contains(r.body, "accounts.create") ||
		!strings.HasPrefix(r.body, "id,date,actor_kind,actor_id,actor,ip,action,target_kind,target_id,result,summary,error,before,after") {
		t.Fatalf("CSV export: %d %.200s", r.code, r.body)
	}
	if r := owner.get("/audit-log/export.json"); r.code != 200 || !strings.HasPrefix(r.body, "[") {
		t.Fatalf("JSON export: %d", r.code)
	}
	if recs, _ := audit.List(ctx, e.auth.DB(), audit.Filter{Action: "audit.export"}); len(recs) != 2 ||
		!strings.Contains(recs[1].AfterJSON, `"action":"accounts"`) || !strings.Contains(recs[1].AfterJSON, `"target_kind":"account"`) {
		t.Fatalf("audited exports: %d %+v", len(recs), recs)
	}
	recs, _ := audit.List(ctx, e.auth.DB(), audit.Filter{Action: "accounts.create", Limit: 1})
	if r := owner.get("/audit-log/" + itoa(recs[0].ID)); r.code != 200 || !strings.Contains(r.body, "Differences") {
		t.Fatalf("log entry: %d", r.code)
	}
}

func TestSensitiveReauth(t *testing.T) {
	e := newEnv(t, nil)
	owner := e.ownerBrowser()
	e.clock.add(11 * time.Minute)
	r := owner.get("/accounts/new")
	if r.code != http.StatusSeeOther || r.loc != "/reauth?next=%2Faccounts%2Fnew" {
		t.Fatalf("sensitive mode: %d %s", r.code, r.loc)
	}
	if r := owner.get(r.loc); strings.Contains(r.body, "Nothing was done") || !strings.Contains(r.body, `href="/">Cancel`) {
		t.Fatal("page opened by a link: the page speaks of a form, or Cancel does not lead home")
	}
	// A form sent: it is not replayed, the page says so (after a wrong password too) and Cancel
	// goes back to the page of the form.
	for name, r := range map[string]resp{"page": owner.get("/reauth?next=%2Faccounts%2F1&posted=1"),
		"wrong password": owner.post("/reauth", "/reauth", url.Values{"password": {"bogus"}, "next": {"/accounts/1"}, "posted": {"1"}})} {
		if !strings.Contains(r.body, "Nothing was done") || !strings.Contains(r.body, `name="posted" value="1"`) ||
			!strings.Contains(r.body, `href="/accounts/1">Cancel`) {
			t.Fatalf("form sent (%s): %d", name, r.code)
		}
	}
	if r := owner.get("/reauth?next=%2F%2Fevil.example%2Fx&posted=1"); !strings.Contains(r.body, `href="/">Cancel`) {
		t.Fatal("Cancel leads out of the site")
	}
	if r := owner.post("/reauth?next=%2Faccounts%2Fnew", "/reauth", url.Values{"password": {"bogus"}, "next": {"/accounts/new"}}); r.code != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", r.code)
	}
	r = owner.post("/reauth", "/reauth", url.Values{"password": {"owner passphrase one"}, "next": {"/accounts/new"}})
	if r.code != http.StatusSeeOther || r.loc != "/accounts/new" {
		t.Fatalf("re-authentication: %d %s", r.code, r.loc)
	}
	if r := owner.get("/accounts/new"); r.code != 200 {
		t.Fatalf("after: %d", r.code)
	}
	// An external return address is ignored.
	e.clock.add(11 * time.Minute)
	r = owner.post("/reauth", "/reauth", url.Values{"password": {"owner passphrase one"}, "next": {"//evil.example/x"}})
	if r.code != http.StatusSeeOther || r.loc != "/" {
		t.Fatalf("external return: %s", r.loc)
	}
	if got := safeNext("https://evil.example"); got != "" {
		t.Fatal(got)
	}
	if got := safeNext("/\\evil.example"); got != "" {
		t.Fatal(got)
	}
}

func TestLoginRateLimitHTTP(t *testing.T) {
	e := newEnv(t, nil)
	b := e.browser()
	for i := 0; i < 10; i++ {
		b.login("admin", "not the password")
	}
	r := b.login("admin", e.pw)
	if r.code != http.StatusTooManyRequests || r.h.Get("Retry-After") == "" {
		t.Fatalf("rate limit: %d %v", r.code, r.h)
	}
}

func TestInsecureHTTP(t *testing.T) {
	e := newEnv(t, nil)
	b := e.browser()
	// A host name that is not the loopback, over HTTP: login rejected.
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/login", strings.NewReader(url.Values{"login": {"admin"}, "password": {e.pw}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Host = "admin.example.com"
	res, err := b.c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "Unencrypted connection") {
		t.Fatalf("HTTP outside the local loopback: %d", res.StatusCode)
	}
	// With BF_WEB_ADMIN_ALLOW_HTTP, allowed (warning banner).
	e2 := newEnv(t, func(c *Config) { c.AllowHTTP = true })
	req, _ = http.NewRequest(http.MethodPost, e2.srv.URL+"/login", strings.NewReader(url.Values{"login": {"admin"}, "password": {e2.pw}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Host = "admin.example.com"
	res, err = e2.browser().c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("HTTP allowed: %d", res.StatusCode)
	}
	// Behind a trusted proxy over HTTPS: __Host- cookie, Secure, HSTS.
	e3 := newEnv(t, func(c *Config) { c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")} })
	req, _ = http.NewRequest(http.MethodPost, e3.srv.URL+"/login", strings.NewReader(url.Values{"login": {"admin"}, "password": {e3.pw}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	req.Host = "admin.example.com"
	res, err = e3.browser().c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	ck := res.Header.Get("Set-Cookie")
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(ck, "__Host-bfadmin=") || !strings.Contains(ck, "Secure") ||
		res.Header.Get("Strict-Transport-Security") == "" {
		t.Fatalf("HTTPS proxy: %d %s", res.StatusCode, ck)
	}
	recs, _ := audit.List(ctx, e3.auth.DB(), audit.Filter{Action: "auth.login", Limit: 1})
	if len(recs) == 0 || recs[0].IP != "203.0.113.9" {
		t.Fatalf("client address behind the proxy: %+v", recs)
	}
}

func TestPagesRender(t *testing.T) {
	e := newEnv(t, nil)
	owner := e.ownerBrowser()
	recs, _ := audit.List(ctx, e.auth.DB(), audit.Filter{Limit: 1})
	self, _ := adminauth.AccountByKey(ctx, e.auth.DB(), "admin")
	for _, p := range []string{"/", "/system", "/styleguide", "/sessions", "/audit-log", "/audit-log/" + itoa(recs[0].ID),
		"/accounts", "/accounts/" + itoa(self.ID), "/game-pages", "/players", "/gates", "/overlay", "/password"} {
		r := owner.get(p)
		if r.code != 200 {
			t.Errorf("%s: %d", p, r.code)
			continue
		}
		if !strings.Contains(r.body, `<main id="content"`) || strings.Contains(r.body, "ZgotmplZ") {
			t.Errorf("%s: incomplete page or value refused by html/template", p)
		}
	}
	if r := owner.get("/players"); !strings.Contains(r.body, "W4") || !strings.Contains(r.body, "Coming soon") {
		t.Error("\"coming soon\" page")
	}
	if r := owner.get("/system"); !strings.Contains(r.body, "set (64 characters)") {
		t.Error("masked secret")
	}
	r := owner.get("/preview/game/terms")
	if r.code != 200 || r.h.Get("Content-Security-Policy") != web.CSPPreview || r.h.Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Fatalf("preview: %d %v", r.code, r.h)
	}
	if r := owner.get("/preview/game/absente"); r.code != 404 {
		t.Fatalf("unknown preview: %d", r.code)
	}
	if r := owner.get("/nexiste/pas"); r.code != 404 {
		t.Fatalf("unknown: %d", r.code)
	}
	if r := owner.get("/content/unit/x.png"); r.code != 200 || r.body != "image /content/unit/x.png" {
		t.Fatalf("content: %d %q", r.code, r.body)
	}
	if r := e.browser().get("/content/unit/x.png"); r.code != http.StatusSeeOther {
		t.Fatalf("content without a session: %d", r.code)
	}
	css := regexp.MustCompile(`href="(/static/admin\.[0-9a-f]{8}\.css)"`).FindStringSubmatch(owner.get("/").body)
	if css == nil {
		t.Fatal("style sheet")
	}
	if r := e.browser().get(css[1]); r.code != 200 || !strings.Contains(r.h.Get("Cache-Control"), "immutable") {
		t.Fatalf("resource without a session: %d", r.code)
	}
	if r := e.browser().get("/robots.txt"); !strings.Contains(r.body, "Disallow: /") {
		t.Fatal("robots.txt")
	}
}

func TestSessionsPage(t *testing.T) {
	e := newEnv(t, nil)
	owner := e.ownerBrowser()
	other := e.browser()
	other.login("admin", "owner passphrase one")
	r := owner.get("/sessions")
	if r.code != 200 || strings.Count(r.body, `/close"`) < 2 || !strings.Contains(r.body, "this session") {
		t.Fatalf("sessions: %d", r.code)
	}
	if r := owner.post("/sessions", "/sessions/close-all", nil); r.code != http.StatusSeeOther || r.loc != "/login?ok=sessions-closed" {
		t.Fatalf("log out everywhere: %d %s", r.code, r.loc)
	}
	if r := other.get("/"); r.code != http.StatusSeeOther {
		t.Fatal("the other session stayed open")
	}
}

func TestModuleRegistry(t *testing.T) {
	mounted := false
	e := newEnv(t, func(c *Config) {
		c.Modules = []Module{{ID: "players", Group: GroupTop, Label: tr.N("Players"), Icon: "users", Path: "/players",
			Mount: func(m *Mux) {
				mounted = true
				m.Page("/players", adminauth.PermView, func(w http.ResponseWriter, r *http.Request, c *Ctx) {
					_, _ = io.WriteString(w, "players module of "+c.Account.Login)
				})
				m.Action("/players/action", adminauth.PermPlayersWrite, func(w http.ResponseWriter, r *http.Request, c *Ctx) {
					_, _ = io.WriteString(w, "written")
				})
			}}}
	})
	if !mounted {
		t.Fatal("module not mounted")
	}
	owner := e.ownerBrowser()
	if r := owner.get("/players"); r.body != "players module of admin" {
		t.Fatalf("module: %q", r.body)
	}
	if r := owner.do(http.MethodPost, "/players/action", url.Values{}); r.code != http.StatusForbidden {
		t.Fatalf("action without a token: %d", r.code)
	}
	if r := owner.post("/", "/players/action", nil); r.body != "written" {
		t.Fatalf("action: %q", r.body)
	}
	// The menu entry is no longer "soon".
	if body := owner.get("/").body; !strings.Contains(body, `href="/players"`) || strings.Contains(body, `<span>Players</span><span class="soon">`) {
		t.Fatal("menu of the registered module")
	}
}

func TestLoopbackHost(t *testing.T) {
	for h, want := range map[string]bool{"127.0.0.1:9091": true, "localhost:9091": true, "[::1]:9091": true, "admin.localhost": true,
		"LOCALHOST": true, "127.1.2.3": true, "admin.example.com": false, "10.0.0.2:9091": false, "evil.com": false, "": false} {
		if got := isLoopbackHost(h); got != want {
			t.Errorf("isLoopbackHost(%q) = %v", h, got)
		}
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// An open session does not prevent signing in again from an old form (login only has the
// origin check).
func TestLoginWithStaleSession(t *testing.T) {
	e := newEnv(t, nil)
	b := e.ownerBrowser()
	if r := b.login("admin", "owner passphrase one"); r.code != http.StatusSeeOther || r.loc != "/" {
		t.Fatalf("login again with an open session: %d %s", r.code, r.loc)
	}
	if r := b.get("/"); r.code != 200 {
		t.Fatalf("after: %d", r.code)
	}
}

// TestPrefixReauthReferer (BF_WEB_ADMIN_PREFIX) checks that the return after re-authenticating
// a sensitive write comes from the page the form was sent from (Referer), prefix removed; a
// page outside the prefix is not part of the admin.
func TestPrefixReauthReferer(t *testing.T) {
	e := newEnv(t, func(c *Config) {
		eng, err := web.New(web.Options{Log: quiet, Version: "test", AdminPrefix: "/admin"})
		if err != nil {
			t.Fatal(err)
		}
		c.Engine = eng
	})
	b := e.browser()
	if r := b.do(http.MethodPost, "/admin/login", url.Values{"login": {"admin"}, "password": {e.pw}}); r.code != http.StatusSeeOther || r.loc != "/admin/password" {
		t.Fatalf("login: %d %s", r.code, r.loc)
	}
	if r := b.post("/admin/password", "/admin/password", url.Values{"new": {"owner passphrase one"}, "confirm": {"owner passphrase one"}}); r.code != http.StatusSeeOther || r.loc != "/admin/?ok=password" {
		t.Fatalf("forced change: %d %s", r.code, r.loc)
	}
	e.clock.add(11 * time.Minute)
	token := b.csrf("/admin/accounts/1")
	for ref, want := range map[string]string{
		e.srv.URL + "/admin/accounts/1?x=1": "/admin/reauth?next=%2Faccounts%2F1%3Fx%3D1&posted=1",
		e.srv.URL + "/accounts/1":           "/admin/reauth?next=%2Faccounts%2F1%2Funlock&posted=1",
	} {
		b.header.Set("Referer", ref)
		r := b.do(http.MethodPost, "/admin/accounts/1/unlock", url.Values{"csrf": {token}})
		if to, id, _ := strings.Cut(r.loc, "&kept="); r.code != http.StatusSeeOther || to != want || id == "" {
			t.Fatalf("Referer %s: %d %s, want %s", ref, r.code, r.loc, want)
		}
	}
}
