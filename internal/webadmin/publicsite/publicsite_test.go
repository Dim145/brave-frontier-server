package publicsite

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
	"strings"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/catalog"
	"bfserver/internal/db"
	"bfserver/internal/gme/summon"
	"bfserver/internal/packets"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/news"
	"bfserver/internal/webpublic"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	// wednesday is Wednesday 2026-11-11, 11:11 UTC.
	wednesday = time.Date(2026, 11, 11, 11, 11, 0, 0, time.UTC)
)

func init() { audit.SetLogger(quiet) }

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

// snapshot returns three gates that have a pool: one on the rail, one featured, and one that
// only a ticket opens (hidden in the game); two named units and one without a name.
func snapshot() *catalog.Snapshot {
	return catalog.Build(catalog.Sources{
		Now: func() time.Time { return wednesday },
		Units: []packets.UnitMst{
			{ID: 10017, UnitName: "Vargas", Rarity: 5, Element: 1},
			{ID: 30017, UnitName: "Lance", Rarity: 3, Element: 3},
			{ID: 70017, UnitName: "MST_UNIT_70017_NAME", Rarity: 2, Element: 1},
		},
		Gates: []catalog.GateSource{
			{Info: packets.GachaInfoMst{ID: 2000, Name: "Rare Summon", Gems: 5},
				Record: packets.GachaRecord{ID: 2000, Pool: []packets.GachaPull{{UnitID: 30017, Weight: 1, Name: "Lance"}}}},
			{Info: packets.GachaInfoMst{ID: 16920, Name: "Uprising Summon", Gems: 5},
				Record: packets.GachaRecord{ID: 16920, Pool: []packets.GachaPull{{UnitID: 10017, Weight: 1, Name: "Vargas"}}}},
			{Info: packets.GachaInfoMst{ID: 3000, Name: "Ticket Gate"},
				Record: packets.GachaRecord{ID: 3000, Pool: []packets.GachaPull{{UnitID: 10017, Weight: 1, Name: "Vargas"}}}},
		},
		Tiles:    []packets.GachaCategory{{ID: 1, DispOrder: 1, GachaIDList: "2000"}},
		Rotation: summon.RotationConfig{FirstWeek: "2026-10-26", GraceSeconds: 900, Pool: []summon.RotationEntry{{Gate: 16920}}},
		Live:     catalog.Live{FeaturedGates: func(int64) []uint32 { return []uint32{16920} }},
	})
}

type env struct {
	t    *testing.T
	srv  *httptest.Server
	auth *adminauth.Service
	db   *db.DB
	site *webpublic.Site
	pw   string
}

type options struct {
	off     bool   // BF_WEB_PUBLIC=false
	baseURL string // BF_WEB_BASE_URL
}

func newEnv(t *testing.T, o options) *env {
	t.Helper()
	d := testDB(t)
	e := &env{t: t, db: d}
	now := func() time.Time { return wednesday }
	auth := adminauth.New(adminauth.Options{DB: d, Iterations: func() uint32 { return 1000 }, Now: now, Log: quiet,
		Sleep: func(context.Context, time.Duration) {}})
	_, gen, err := auth.EnsureDefaultAdmin(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	eng, err := web.New(web.Options{Log: quiet, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	e.auth, e.pw = auth, gen
	snap := snapshot()
	if !o.off {
		texts := news.NewTexts(d, now)
		e.site, err = webpublic.New(webpublic.Config{Engine: eng, Lang: "en", Log: quiet, Now: now, BaseURL: o.baseURL,
			Catalog: func() *catalog.Snapshot { return snap }, DefaultText: news.DefaultText,
			Texts: func(c context.Context) ([]webpublic.StoredText, error) {
				rows, err := texts.Stored(c)
				out := make([]webpublic.StoredText, 0, len(rows))
				for _, r := range rows {
					out = append(out, webpublic.StoredText{Key: r.Key, Lang: r.Lang, Title: r.Title, Body: r.Body})
				}
				return out, err
			}})
		if err != nil {
			t.Fatal(err)
		}
	}
	mod := Module(Config{Engine: eng, DB: d, Log: quiet, Now: now, Enabled: !o.off, Lang: "en", BaseURL: o.baseURL,
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}, Site: func() *webpublic.Site { return e.site }})
	srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{mod}})
	if err != nil {
		t.Fatal(err)
	}
	e.srv = httptest.NewServer(srv)
	t.Cleanup(e.srv.Close)
	return e
}

type browser struct {
	e *env
	c *http.Client
}

type resp struct {
	code int
	loc  string
	body string
}

func (b *browser) send(req *http.Request) resp {
	b.e.t.Helper()
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return resp{code: res.StatusCode, loc: res.Header.Get("Location"), body: string(data)}
}

func (b *browser) get(path string) resp {
	req, _ := http.NewRequest(http.MethodGet, b.e.srv.URL+path, nil)
	return b.send(req)
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// post sends a form with the CSRF token read from the page from.
func (b *browser) post(from, path string, form url.Values) resp {
	b.e.t.Helper()
	m := csrfRe.FindStringSubmatch(b.get(from).body)
	if m == nil {
		b.e.t.Fatalf("no CSRF token on %s", from)
	}
	form.Set("csrf", m[1])
	return b.raw(path, form)
}

func (b *browser) raw(path string, form url.Values) resp {
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.send(req)
}

func (e *env) login(login, pw, next string) *browser {
	e.t.Helper()
	jar, _ := cookiejar.New(nil)
	b := &browser{e: e, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if r := b.raw("/login", url.Values{"login": {login}, "password": {pw}}); r.code != http.StatusSeeOther {
		e.t.Fatalf("login of %s: %d", login, r.code)
	}
	if r := b.post("/password", "/password", url.Values{"new": {next}, "confirm": {next}}); r.code != http.StatusSeeOther {
		e.t.Fatalf("forced change of %s: %d", login, r.code)
	}
	return b
}

func (e *env) owner() *browser { return e.login("admin", e.pw, "owner passphrase one") }

func (e *env) viewer() *browser {
	e.t.Helper()
	acc, err := adminauth.AccountByKey(ctx, e.db, "admin")
	if err != nil || acc == nil {
		e.t.Fatal(err)
	}
	_, pw, err := e.auth.CreateAccount(ctx, acc, adminauth.NewAccount{Login: "viewer", Role: adminauth.RoleViewer}, "127.0.0.1")
	if err != nil {
		e.t.Fatal(err)
	}
	return e.login("viewer", pw, "viewer passphrase two")
}

// stored returns the text in the database (false: absent).
func (e *env) stored(key, lang string) (news.Text, bool) {
	e.t.Helper()
	t, _, err := news.NewTexts(e.db, nil).Get(ctx, key, lang)
	if err != nil {
		e.t.Fatal(err)
	}
	return t, t.Stored
}

// audits counts the log entries for these actions.
func (e *env) audits(actions ...string) int64 {
	e.t.Helper()
	var n int64
	for _, a := range actions {
		res, err := e.db.Exec(ctx, "SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = $1;", a)
		if err != nil {
			e.t.Fatal(err)
		}
		n += res.At(0).Int64("n")
	}
	return n
}

// public returns a page of the public site, as a visitor reads it.
func (e *env) public(path string) string {
	e.t.Helper()
	u, _ := url.Parse(path)
	if !e.site.Match(u.Path) {
		e.t.Fatalf("%s: unknown site path", path)
	}
	rec := httptest.NewRecorder()
	e.site.ServeWeb(rec, httptest.NewRequest(http.MethodGet, path, nil), u.Path)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("%s: %d", path, rec.Code)
	}
	return rec.Body.String()
}

var scriptRe = regexp.MustCompile(`<script[^>]*>`)

// checkPage checks the expected status, no inline style or script, and the wanted texts.
func checkPage(t *testing.T, label string, r resp, status int, want ...string) {
	t.Helper()
	if r.code != status {
		t.Fatalf("%s: %d\n%s", label, r.code, r.body)
	}
	if strings.Contains(r.body, " style=") || strings.Contains(r.body, "<style") {
		t.Errorf("%s: inline style", label)
	}
	for _, s := range scriptRe.FindAllString(r.body, -1) {
		if !strings.Contains(s, " src=") {
			t.Errorf("%s: inline script %s", label, s)
		}
	}
	if strings.Contains(r.body, "<iframe") {
		t.Errorf("%s: a frame", label)
	}
	for _, w := range want {
		if !strings.Contains(r.body, w) {
			t.Errorf("%s: %q absent", label, w)
		}
	}
}

func refuse(t *testing.T, label string, r resp, absent ...string) {
	t.Helper()
	for _, a := range absent {
		if strings.Contains(r.body, a) {
			t.Errorf("%s: %q present", label, a)
		}
	}
}

// TestPage checks the state, what the site shows, the caches, the settings and their default
// values, the free pages, the "Open" links and the preview.
func TestPage(t *testing.T) {
	e := newEnv(t, options{baseURL: "https://bf.example.org"})
	b := e.owner()
	r := b.get("/public-site")
	checkPage(t, "/public-site", r, http.StatusOK,
		// State.
		"The site is online.", "BF_WEB_PUBLIC", "English (<span class=\"mono\">en</span>)", `href="https://bf.example.org/"`, "closed", "10.0.0.0/8",
		// What the site shows: two visible gates, one hidden with its reason; two named units
		// out of three.
		"1 featured, 1 on the rail, 0 rotating", "Ticket Gate", "neither on the rail nor rotating", "out of 3 unit_mst rows",
		// Caches and action.
		"Rendered pages", "Battle animations", "Downscaled artwork", "of them pinned for the home page", `action="/public-site/cache"`, "Flush the site cache",
		// Settings: the eight keys, the two languages, the default value alongside.
		`name="site.name@en"`, `name="site.name@fr"`, `name="site.tagline@en"`, `name="site.discord_url@fr"`, `name="site.source_url@en"`,
		`name="site.indexing@en"`, `name="home.hero@en:title"`, `name="home.hero@fr"`, `name="home.howto@en"`, `name="footer.disclaimer@fr"`,
		"Default: <span lang=\"en\">Brave Frontier private server</span>", "Default: no address", "Invocateurs, Grand Gaia vous attend",
		`value="save"`, `formaction="/public-site#preview"`,
		// Free pages: the four fixed pages, their editing and their public address.
		`/p/guide`, `href="/pages/page.guide?lang=fr"`, `href="https://bf.example.org/p/terms?lang=fr"`,
		// Preview: each public page as an absolute address, and the rendered texts.
		`href="https://bf.example.org/week"`, `href="https://bf.example.org/units?lang=fr"`, `href="https://bf.example.org/status"`,
		"English texts", "Summoners, Grand Gaia awaits", `href="https://bf.example.org/p/guide"`, `href="https://bf.example.org/p/guide?lang=fr"`)
	refuse(t, "/public-site", r, `name="site.indexing@fr"`, "not saved yet", `href="/p/guide"`)
	if n := strings.Count(r.body, `data-preview="`); n != 2 {
		t.Errorf("previews per language: %d", n)
	}

	// Without a public address: paths, no links (the admin is on another origin).
	e2 := newEnv(t, options{})
	r = e2.owner().get("/public-site")
	checkPage(t, "without a public address", r, http.StatusOK, "not set", "is not set", `<span class="mono">/week</span>`,
		`<span class="mono">/units?lang=fr</span>`, `<span class="mono">/p/guide</span>`)
	refuse(t, "without a public address", r, `href="/week"`, `href="/p/guide"`, "bf.example.org")
}

// TestSaveSettings checks that a write goes through the "Page texts" (a web_content row, a
// log entry) and the public site serves it at once; an unchanged value writes nothing; a
// value made equal to the default one leaves the database.
func TestSaveSettings(t *testing.T) {
	e := newEnv(t, options{})
	b := e.owner()
	if home := e.public("/"); !strings.Contains(home, "Brave Frontier") || strings.Contains(home, "Grand Gaia Reborn") {
		t.Fatalf("home before the write")
	}
	// The whole form, as the page renders it: only two values change.
	form := formOf(t, b.get("/public-site").body)
	form.Set("site.name@en", "Grand Gaia Reborn")
	form.Set("site.discord_url@fr", "https://discord.gg/example")
	form.Set("home.hero@fr:title", "Bienvenue")
	form.Set("op", "save")
	if r := b.post("/public-site", "/public-site", form); r.code != http.StatusSeeOther || r.loc != "/public-site?done=settings#settings" {
		t.Fatalf("save: %d %s\n%s", r.code, r.loc, r.body)
	}
	if got, ok := e.stored("site.name", "en"); !ok || got.Body != "Grand Gaia Reborn" {
		t.Fatalf("site.name: %+v", got)
	}
	if got, ok := e.stored("site.discord_url", "fr"); !ok || got.Body != "https://discord.gg/example" {
		t.Fatalf("site.discord_url: %+v", got)
	}
	if got, ok := e.stored("home.hero", "fr"); !ok || got.Title != "Bienvenue" || !strings.HasPrefix(got.Body, "Les tours de Grand Gaia") {
		t.Fatalf("home.hero: %+v", got)
	}
	for _, k := range [][2]string{{"site.name", "fr"}, {"site.tagline", "en"}, {"site.indexing", "en"}, {"home.howto", "en"}, {"footer.disclaimer", "fr"}} {
		if _, ok := e.stored(k[0], k[1]); ok {
			t.Errorf("%s (%s) written without a change", k[0], k[1])
		}
	}
	if n := e.audits("texts.update"); n != 3 {
		t.Fatalf("audit log: %d write(s)", n)
	}
	// Read back on the public site, without waiting: the render cache was discarded.
	if home := e.public("/"); !strings.Contains(home, "Grand Gaia Reborn") {
		t.Fatalf("the site does not serve the new name")
	}
	if home := e.public("/?lang=fr"); !strings.Contains(home, "https://discord.gg/example") || !strings.Contains(home, "Bienvenue") {
		t.Fatalf("the site does not serve the Discord link or the French title")
	}
	checkPage(t, "after the write", b.get("/public-site?done=settings"), http.StatusOK, "Settings saved", `value="Grand Gaia Reborn"`, "modified",
		`value="site.name@en"`, "Restore the default value")

	// The same form, sent again: nothing to write.
	form = formOf(t, b.get("/public-site").body)
	form.Set("op", "save")
	if r := b.post("/public-site", "/public-site", form); r.loc != "/public-site?done=unchanged#settings" {
		t.Fatalf("identical: %d %s", r.code, r.loc)
	}
	if n := e.audits("texts.update", "texts.reset"); n != 3 {
		t.Fatalf("audit log after an identical submission: %d", n)
	}

	// The default value typed again, and a cleared line: both rows leave the database.
	form.Set("site.discord_url@fr", "")
	form.Set("site.name@en", "")
	if r := b.post("/public-site", "/public-site", form); r.loc != "/public-site?done=settings#settings" {
		t.Fatalf("back to the default: %d %s", r.code, r.loc)
	}
	if _, ok := e.stored("site.name", "en"); ok {
		t.Error("site.name still in the database")
	}
	if _, ok := e.stored("site.discord_url", "fr"); ok {
		t.Error("site.discord_url still in the database")
	}
	if n := e.audits("texts.reset"); n != 2 {
		t.Fatalf("audit log of the resets to default: %d", n)
	}
	if home := e.public("/"); strings.Contains(home, "Grand Gaia Reborn") {
		t.Fatalf("the site still serves the old name")
	}

	// Indexing: a single setting, that of the default language; robots.txt follows it.
	form = formOf(t, b.get("/public-site").body)
	form.Set("site.indexing@en", "true")
	form.Set("op", "save")
	if r := b.post("/public-site", "/public-site", form); r.code != http.StatusSeeOther {
		t.Fatalf("indexing: %d", r.code)
	}
	if robots := e.public("/robots.txt"); !strings.Contains(robots, "Allow: /") {
		t.Fatalf("robots.txt: %q", robots)
	}
	checkPage(t, "indexing open", b.get("/public-site"), http.StatusOK, "open")
}

var (
	inputRe    = regexp.MustCompile(`<input class="input[^"]*" id="[^"]*" name="([^"]+)" value="([^"]*)"`)
	textareaRe = regexp.MustCompile(`(?s)<textarea class="textarea" id="[^"]*" name="([^"]+)"[^>]*>(.*?)</textarea>`)
	selectRe   = regexp.MustCompile(`(?s)<select class="select" id="[^"]*" name="([^"]+)".*?</select>`)
	selectedRe = regexp.MustCompile(`<option value="([^"]*)" selected>`)
	unescape   = strings.NewReplacer("&#39;", "'", "&#34;", `"`, "&lt;", "<", "&gt;", ">", "&amp;", "&")
)

// formOf returns the settings form as the page renders it (what a browser would send
// without touching anything).
func formOf(t *testing.T, body string) url.Values {
	t.Helper()
	form := url.Values{}
	for _, m := range inputRe.FindAllStringSubmatch(body, -1) {
		form.Set(m[1], unescape.Replace(m[2]))
	}
	for _, m := range textareaRe.FindAllStringSubmatch(body, -1) {
		form.Set(m[1], strings.ReplaceAll(unescape.Replace(m[2]), "\n", "\r\n")) // a browser sends CRLF
	}
	for _, m := range selectRe.FindAllStringSubmatch(body, -1) {
		if s := selectedRe.FindStringSubmatch(m[0]); s != nil {
			form.Set(m[1], s[1])
		}
	}
	// Seven settings in two languages, two of them with a title, the three switches
	// (indexing, bounties page, its automatic section) and the party of the home page.
	if len(form) != 22 {
		t.Fatalf("form: %d fields\n%v", len(form), form)
	}
	return form
}

// TestRefusals checks that a rejection is shown next to its field, and that nothing is
// written, not even the other values of the same submission.
func TestRefusals(t *testing.T) {
	e := newEnv(t, options{})
	b := e.owner()
	long := strings.Repeat("x", 301)
	for _, c := range []struct {
		name, field, value, id, msg string
	}{
		{"ftp address", "site.discord_url@en", "ftp://example.org/x", "site-discord-url-en", "http:// or https://"},
		{"javascript address", "site.source_url@fr", "javascript:alert(1)", "site-source-url-fr", "http:// or https://"},
		{"address without a host", "site.discord_url@fr", "https://", "site-discord-url-fr", "A complete address"},
		{"address too long", "site.source_url@en", "https://example.org/" + strings.Repeat("a", 512), "site-source-url-en", "512 characters at most"},
		{"line too long", "site.tagline@en", long, "site-tagline-en", "300 characters at most"},
		{"line on two lines", "footer.disclaimer@fr", "one\r\ntwo", "footer-disclaimer-fr", "A single line"},
		{"boolean", "site.indexing@en", "maybe", "site-indexing-en", "&#34;true&#34; or &#34;false&#34;"},
		{"title too long", "home.hero@en:title", strings.Repeat("t", 201), "home-hero-en-title", "200 characters"},
		{"text too long", "home.howto@fr", strings.Repeat("m", 64<<10+1), "home-howto-fr", "64 KiB"},
	} {
		form := formOf(t, b.get("/public-site").body)
		form.Set("site.name@fr", "Written with a refusal") // valid, but in the same submission
		form.Set(c.field, c.value)
		form.Set("op", "save")
		r := b.post("/public-site", "/public-site", form)
		checkPage(t, c.name, r, http.StatusUnprocessableEntity, "nothing was written", c.msg, `href="#`+c.id+`"`, `id="`+c.id+`-err"`,
			`aria-invalid="true"`, `value="Written with a refusal"`)
		if strings.Count(r.body, `aria-invalid="true"`) != 1 {
			t.Errorf("%s: %d fields marked", c.name, strings.Count(r.body, `aria-invalid="true"`))
		}
	}
	res, err := e.db.Exec(ctx, "SELECT COUNT(*) AS n FROM web_content;")
	if err != nil || res.At(0).Int64("n") != 0 {
		t.Fatalf("the database changed: %v %v", res, err)
	}
	if n := e.audits("texts.update", "texts.reset"); n != 0 {
		t.Fatalf("audit log: %d", n)
	}
}

// TestPreview checks that "Preview" renders the typed values (restricted Markdown, no HTML)
// without writing anything.
func TestPreview(t *testing.T) {
	e := newEnv(t, options{})
	b := e.owner()
	form := formOf(t, b.get("/public-site").body)
	form.Set("home.hero@en:title", "Hello again")
	form.Set("home.hero@en", "The **towers** are open.\r\n\r\n<script>alert(1)</script> [guide](/p/guide)")
	form.Set("site.tagline@fr", "A test")
	form.Set("op", "preview")
	r := b.post("/public-site", "/public-site", form)
	checkPage(t, "preview", r, http.StatusOK, "not saved yet", "not saved yet", "Hello again", "<strong>towers</strong>",
		"&lt;script&gt;alert(1)&lt;/script&gt;", "<a>guide</a>", "A test")
	if _, ok := e.stored("home.hero", "en"); ok {
		t.Fatal("the preview wrote")
	}
	if n := e.audits("texts.update"); n != 0 {
		t.Fatalf("audit log: %d", n)
	}
	if home := e.public("/"); strings.Contains(home, "Hello again") {
		t.Fatal("the site serves a preview")
	}
}

// TestRights checks that a viewer sees the page read-only; their writes and a write without
// a CSRF token are rejected.
func TestRights(t *testing.T) {
	e := newEnv(t, options{})
	owner := e.owner()
	v := e.viewer()
	r := v.get("/public-site")
	checkPage(t, "viewer", r, http.StatusOK, "Ticket Gate", `name="site.name@en"`, " readonly", " disabled")
	refuse(t, "viewer", r, `value="save"`, `value="preview"`, `action="/public-site/cache"`, `action="/public-site/default"`, "New free page")
	for _, path := range []string{"/public-site", "/public-site/default", "/public-site/cache"} {
		if r := v.post("/public-site", path, url.Values{"site.name@en": {"Pirate"}, "key": {"site.name@en"}, "op": {"save"}}); r.code != http.StatusForbidden {
			t.Errorf("viewer, POST %s: %d", path, r.code)
		}
	}
	// Without a CSRF token, even for the owner.
	for _, path := range []string{"/public-site", "/public-site/default", "/public-site/cache"} {
		if r := owner.raw(path, url.Values{"site.name@en": {"Pirate"}, "key": {"site.name@en"}, "op": {"save"}}); r.code != http.StatusForbidden {
			t.Errorf("no token, POST %s: %d", path, r.code)
		}
	}
	if _, ok := e.stored("site.name", "en"); ok {
		t.Fatal("write refused, but done")
	}
	// Without a session: the sign-in page.
	anon := &browser{e: e, c: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if r := anon.get("/public-site"); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/login") {
		t.Errorf("no session: %d %s", r.code, r.loc)
	}
}

// TestResetDefault checks that "Reset to default" clears the row (audited); a key that is
// not a setting of the page is rejected.
func TestResetDefault(t *testing.T) {
	e := newEnv(t, options{})
	b := e.owner()
	form := formOf(t, b.get("/public-site").body)
	form.Set("site.tagline@fr", "Our own tagline")
	form.Set("op", "save")
	if r := b.post("/public-site", "/public-site", form); r.code != http.StatusSeeOther {
		t.Fatalf("save: %d", r.code)
	}
	if page := e.public("/?lang=fr"); !strings.Contains(page, "Our own tagline") {
		t.Fatal("tagline missing from the site")
	}
	if r := b.post("/public-site", "/public-site/default", url.Values{"key": {"site.tagline@fr"}}); r.loc != "/public-site?done=default#settings" {
		t.Fatalf("default: %d %s", r.code, r.loc)
	}
	if _, ok := e.stored("site.tagline", "fr"); ok {
		t.Fatal("row still in the database")
	}
	if page := e.public("/?lang=fr"); strings.Contains(page, "Our own tagline") {
		t.Fatal("the site still serves the old tagline")
	}
	if n := e.audits("texts.reset"); n != 1 {
		t.Fatalf("audit log: %d", n)
	}
	for _, key := range []string{"page.terms@en", "site.name@de", "site.indexing@fr", "nope@en", "site.name"} {
		if r := b.post("/public-site", "/public-site/default", url.Values{"key": {key}}); r.code != http.StatusNotFound {
			t.Errorf("key %q: %d", key, r.code)
		}
	}
}

// TestFlushCache checks that the action flushes the render cache, is recorded in the log,
// and the page counts zero kept pages again.
func TestFlushCache(t *testing.T) {
	e := newEnv(t, options{})
	b := e.owner()
	for _, p := range []string{"/", "/week", "/gates", "/units"} {
		e.public(p)
	}
	if o := e.site.Overview(ctx); o.Cached != 4 {
		t.Fatalf("kept pages: %d", o.Cached)
	}
	checkPage(t, "before", b.get("/public-site"), http.StatusOK, `<span class="stat-value">4</span>`)
	if r := b.post("/public-site", "/public-site/cache", url.Values{}); r.loc != "/public-site?done=cache#state" {
		t.Fatalf("flush: %d %s", r.code, r.loc)
	}
	if o := e.site.Overview(ctx); o.Cached != 0 {
		t.Fatalf("kept pages after: %d", o.Cached)
	}
	if n := e.audits("public_site.cache.clear"); n != 1 {
		t.Fatalf("audit log: %d", n)
	}
	checkPage(t, "after", b.get("/public-site?done=cache"), http.StatusOK, "Site cache flushed")
}

// TestSiteOff checks that with the site disabled, the page says so, shows neither content
// nor cache, and keeps the settings editable.
func TestSiteOff(t *testing.T) {
	e := newEnv(t, options{off: true, baseURL: "https://bf.example.org"})
	b := e.owner()
	r := b.get("/public-site")
	checkPage(t, "off", r, http.StatusOK, "The public site is off", "BF_WEB_PUBLIC=false", `name="site.name@en"`, `value="save"`,
		"these paths do not answer", `<span class="mono">/week</span>`)
	refuse(t, "off", r, "What the site shows", `action="/public-site/cache"`, "in service", `href="https://bf.example.org/week"`)
	if r := b.post("/public-site", "/public-site/cache", url.Values{}); r.loc != "/public-site?done=disabled#state" {
		t.Fatalf("flush, site off: %d %s", r.code, r.loc)
	}
	if n := e.audits("public_site.cache.clear"); n != 0 {
		t.Fatalf("audit log: %d", n)
	}
	form := formOf(t, r.body)
	form.Set("footer.disclaimer@en", "Fan server.")
	form.Set("op", "save")
	if r := b.post("/public-site", "/public-site", form); r.code != http.StatusSeeOther {
		t.Fatalf("save, site off: %d", r.code)
	}
	if got, ok := e.stored("footer.disclaimer", "en"); !ok || got.Body != "Fan server." {
		t.Fatalf("footer.disclaimer: %+v", got)
	}
}

// TestBountySwitches checks the two bounty switches, like indexing: a single setting each,
// that of the site's default language. Enabled, the public page exists and the navigation
// mentions it; disabled, it is no longer a path of the site.
func TestBountySwitches(t *testing.T) {
	e := newEnv(t, options{baseURL: "https://bf.example.org"})
	b := e.owner()
	r := b.get("/public-site")
	checkPage(t, "/public-site", r, http.StatusOK, `name="bounty.enabled@en"`, `name="bounty.auto@en"`, "Does the site serve the bounties page?",
		"Does the bounties page show what the server itself knows of its gaps?", `the page <span class="mono">/bounty</span> does not exist`,
		`href="/bounties"`, `href="#bounty-enabled-en"`, `href="#bounty-auto-en"`, `id="bounty-enabled-en"`, `id="bounty-auto-en"`)
	refuse(t, "/public-site", r, `name="bounty.enabled@fr"`, `name="bounty.auto@fr"`, `href="https://bf.example.org/bounty"`)
	if e.site.Match("/bounty") {
		t.Fatal("the bounties page answers before being enabled")
	}
	if home := e.public("/"); strings.Contains(home, "/bounty") {
		t.Fatal("the home page names the disabled page")
	}

	// Enable the page: served at the next request, mentioned in the navigation.
	form := formOf(t, r.body)
	form.Set("bounty.enabled@en", "true")
	form.Set("op", "save")
	if r := b.post("/public-site", "/public-site", form); r.code != http.StatusSeeOther || r.loc != "/public-site?done=settings#settings" {
		t.Fatalf("activation: %d %s", r.code, r.loc)
	}
	if t2, ok := e.stored("bounty.enabled", "en"); !ok || t2.Body != "true" || e.audits("texts.update") != 1 {
		t.Fatalf("setting: %+v %v, %d row(s) in the audit log", t2, ok, e.audits("texts.update"))
	}
	page := e.public("/bounty")
	for _, want := range []string{"Bounty hunting", "No notice right now.", "How to send", "This site takes no upload.",
		"Never send a file that holds a login", "We already have", `<a href="/bounty" aria-current="page">`} {
		if !strings.Contains(page, want) {
			t.Errorf("/bounty without %q", want)
		}
	}
	if strings.Contains(page, `id="auto"`) || strings.Contains(page, "<form") {
		t.Error("/bounty: automatic section or form")
	}
	if fr := e.public("/bounty?lang=fr"); !strings.Contains(fr, "Avis de recherche") || !strings.Contains(fr, "Ce site ne reçoit aucun fichier.") ||
		!strings.Contains(fr, "N&#39;envoyez jamais un fichier qui contient un identifiant de connexion") {
		t.Error("/bounty?lang=fr: French default texts")
	}
	if home := e.public("/"); !strings.Contains(home, `<li class="nav-wide"><a href="/bounty">`) {
		t.Fatal("the home page does not name the page")
	}
	r = b.get("/public-site")
	checkPage(t, "page enabled", r, http.StatusOK, "is served and linked in the navigation", "0 bounties (0 wanted, 0 partly found, 0 found)",
		"automatic section off", `href="https://bf.example.org/bounty"`, `href="https://bf.example.org/bounty?lang=fr"`,
		`<option value="true" selected>Yes: the /bounty page is served and linked in the navigation</option>`)

	// The automatic section, separately.
	form = formOf(t, r.body)
	form.Set("bounty.auto@en", "true")
	form.Set("op", "save")
	if r := b.post("/public-site", "/public-site", form); r.code != http.StatusSeeOther {
		t.Fatalf("automatic section: %d", r.code)
	}
	checkPage(t, "automatic section", b.get("/public-site"), http.StatusOK, "automatic section shown")

	// A rejection: nothing is written, the page stays active.
	form = formOf(t, b.get("/public-site").body)
	form.Set("bounty.enabled@en", "maybe")
	form.Set("op", "save")
	checkPage(t, "refusal", b.post("/public-site", "/public-site", form), http.StatusUnprocessableEntity, "&#34;true&#34; or &#34;false&#34;", `href="#bounty-enabled-en"`)
	if !e.site.Match("/bounty") {
		t.Fatal("a refusal disabled the page")
	}

	// Disable the page: the default value leaves the database, the page is no longer a path
	// of the site.
	form = formOf(t, b.get("/public-site").body)
	form.Set("bounty.enabled@en", "false")
	form.Set("op", "save")
	if r := b.post("/public-site", "/public-site", form); r.code != http.StatusSeeOther {
		t.Fatalf("disabling: %d", r.code)
	}
	if _, ok := e.stored("bounty.enabled", "en"); ok {
		t.Error("bounty.enabled still in the database")
	}
	if e.site.Match("/bounty") || e.site.Match("/bounty/lists/combat-1.txt") {
		t.Fatal("the disabled page still answers")
	}
	if home := e.public("/"); strings.Contains(home, "/bounty") {
		t.Fatal("the home page still names the disabled page")
	}
	// Resetting a switch to default: the default language only.
	if r := b.post("/public-site", "/public-site/default", url.Values{"key": {"bounty.auto@en"}}); r.code != http.StatusSeeOther {
		t.Fatalf("back to the default: %d", r.code)
	}
	if r := b.post("/public-site", "/public-site/default", url.Values{"key": {"bounty.auto@fr"}}); r.code != http.StatusNotFound {
		t.Fatalf("switch of another language: %d", r.code)
	}
	// Public site disabled: the switches stay adjustable.
	off := newEnv(t, options{off: true})
	checkPage(t, "site off", off.owner().get("/public-site"), http.StatusOK, `name="bounty.enabled@en"`, `name="bounty.auto@en"`)
}

// TestHomeParty checks the party of the home page: a single line for the whole site (that of
// the default language), unit numbers checked on save, an empty value allowed.
func TestHomeParty(t *testing.T) {
	e := newEnv(t, options{})
	b := e.owner()
	r := b.get("/public-site")
	checkPage(t, "/public-site", r, http.StatusOK, `name="home.party@en" value="10017 20017 30017 40017 50017 60017"`,
		"Party of the home page", "A single value for the whole site: the one of its default language (en).")
	refuse(t, "/public-site", r, `name="home.party@fr"`)

	for _, c := range []struct{ name, value, msg string }{
		{"not a number", "10017 abc", "&#34;abc&#34; is not a unit number."},
		{"leading zero", "010017", "&#34;010017&#34; is not a unit number."},
		{"too long", "1234567890", "&#34;1234567890&#34; is not a unit number."},
		{"seven units", "1 2 3 4 5 6 7", "6 units at most."},
		{"duplicate", "10017, 20017,10017", "Unit 10017 appears twice."},
	} {
		form := formOf(t, b.get("/public-site").body)
		form.Set("home.party@en", c.value)
		form.Set("op", "save")
		r := b.post("/public-site", "/public-site", form)
		checkPage(t, c.name, r, http.StatusUnprocessableEntity, "nothing was written", c.msg, `href="#home-party-en"`, `id="home-party-en-err"`)
	}
	if _, ok := e.stored("home.party", "en"); ok {
		t.Fatal("a refused party was written")
	}

	// Commas and spaces: saved as typed.
	form := formOf(t, b.get("/public-site").body)
	form.Set("home.party@en", "10017, 20017 30017,40017")
	form.Set("op", "save")
	if r := b.post("/public-site", "/public-site", form); r.code != http.StatusSeeOther {
		t.Fatalf("valid party: %d\n%s", r.code, r.body)
	}
	if got, ok := e.stored("home.party", "en"); !ok || got.Body != "10017, 20017 30017,40017" {
		t.Fatalf("home.party: %+v %v", got, ok)
	}

	// Empty: no party, stored as such (not the default value).
	form = formOf(t, b.get("/public-site").body)
	form.Set("home.party@en", "")
	form.Set("op", "save")
	if r := b.post("/public-site", "/public-site", form); r.code != http.StatusSeeOther {
		t.Fatalf("empty party: %d\n%s", r.code, r.body)
	}
	if got, ok := e.stored("home.party", "en"); !ok || got.Body != "" {
		t.Fatalf("empty home.party: %+v %v", got, ok)
	}
}
