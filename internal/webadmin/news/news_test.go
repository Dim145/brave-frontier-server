package news

import (
	"context"
	"encoding/json"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/webgame"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func init() {
	audit.SetLogger(quiet)
	forge.SetLogger(quiet)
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

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

const (
	urlMst    = `{"At7Gny2V":[{"ut3nd0yV":"1","ME4h3vDn":"http://www.a-lim.jp/","cH0Kdchp":"/bf/web/notice/indexCtrl.php","UMRh8tS2":"https://ios.bfww.gumi.sg/bf/contactus.html","R4Dk2FYs":"/bf/web/friend.php","Rf63vLu7":"http://dead/transfer","iVgm9n6v":"/bf/web/info/html/credit.html","qlO1kVZZ":""}]}`
	bannerMst = `{"Pk5F1vhx":[{"oL71Fz3a":"8004","LM34kfVC":null,"NyYKc1A5":"Facebook","aL70hVYQ":"1,2,3,4,5,6,7,8","XuJL4pc5":"14","jsRoN50z":"https://goo.gl/F40bb3","1gDkL6XR":"banner_facebookV2.png","t5R47iwj":"","d36D1g8T":0},` +
		`{"oL71Fz3a":"8007","LM34kfVC":null,"NyYKc1A5":"Wikia","aL70hVYQ":"1,2,3,4,5,6,7,8","XuJL4pc5":"17","jsRoN50z":"http://goo.gl/BUfhDN","1gDkL6XR":"banner_wikiV2.png","t5R47iwj":"","d36D1g8T":0}]}`
)

type env struct {
	t     *testing.T
	srv   *httptest.Server
	auth  *adminauth.Service
	svc   *overlay.Service
	db    *db.DB
	eng   *web.Engine
	root  string
	pw    string
	clock time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	d := testDB(t)
	e := &env{t: t, db: d, clock: time.Unix(1_800_000_000, 0)}
	now := func() time.Time { return e.clock }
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
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "mst", "url_mst.json"), urlMst)
	writeFile(t, filepath.Join(dir, "mst", "banner_info_mst.json"), bannerMst)
	e.auth, e.eng, e.pw, e.root = auth, eng, gen, filepath.Join(dir, "balance")
	e.svc = overlay.New(overlay.Config{Root: e.root, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: d, Log: quiet, Now: now})
	pages, err := webgame.New(webgame.Config{Engine: eng, Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	game := func(w http.ResponseWriter, r *http.Request, lang string, page gmeboot.NewsPage, posts []gmeboot.NewsPost) {
		pages.RenderNews(w, r, lang, func(uint64, string) (string, string, []webgame.Post) {
			var out []webgame.Post
			for _, p := range gmeboot.NewsIn(posts, lang) {
				out = append(out, webgame.Post{ID: p.ID, Title: p.Title, Date: p.Start[:10], Body: template.HTML(p.HTML)})
			}
			return page.Title, page.Empty, out
		})
	}
	mod := Module(Config{Engine: eng, ServiceFunc: func() *overlay.Service { return e.svc }, DB: d, Log: quiet, Now: now,
		BaseURL: "https://bf.example.org/", Game: game})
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
	h    http.Header
}

func (b *browser) send(req *http.Request) resp {
	b.e.t.Helper()
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return resp{code: res.StatusCode, loc: res.Header.Get("Location"), body: string(data), h: res.Header}
}

func (b *browser) get(path string) resp {
	req, _ := http.NewRequest(http.MethodGet, b.e.srv.URL+path, nil)
	return b.send(req)
}

var (
	csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)
	seenRe = regexp.MustCompile(`name="seen" value="([^"]+)"`)
)

func (b *browser) post(from, path string, form url.Values) resp {
	b.e.t.Helper()
	page := b.get(from).body
	m := csrfRe.FindStringSubmatch(page)
	if m == nil {
		b.e.t.Fatalf("no CSRF token on %s", from)
	}
	form.Set("csrf", m[1])
	if _, given := form["seen"]; !given { // as a browser does with the page's hidden field
		if sm := seenRe.FindStringSubmatch(page); sm != nil {
			form.Set("seen", sm[1])
		}
	}
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.send(req)
}

func (e *env) login(login, pw, next string) *browser {
	e.t.Helper()
	jar, _ := cookiejar.New(nil)
	b := &browser{e: e, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/login", strings.NewReader(url.Values{"login": {login}, "password": {pw}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if r := b.send(req); r.code != http.StatusSeeOther {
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

func (e *env) news() *overlay.NewsFile {
	e.t.Helper()
	f, _, err := e.svc.News()
	if err != nil {
		e.t.Fatal(err)
	}
	return f
}

func (e *env) sha(p string) string {
	b, err := os.ReadFile(filepath.Join(e.root, p))
	if err != nil {
		return ""
	}
	return overlay.SHA(b)
}

var scriptRe = regexp.MustCompile(`<script[^>]*>`)

// checkPage checks a 200, no inline style or script.
func checkPage(t *testing.T, path string, r resp, want ...string) {
	t.Helper()
	if r.code != http.StatusOK {
		t.Fatalf("%s: %d\n%s", path, r.code, r.body)
	}
	if strings.Contains(r.body, " style=") || strings.Contains(r.body, "<style") {
		t.Errorf("%s: inline style", path)
	}
	for _, s := range scriptRe.FindAllString(r.body, -1) {
		if !strings.Contains(s, " src=") {
			t.Errorf("%s: inline script %s", path, s)
		}
	}
	for _, w := range want {
		if !strings.Contains(r.body, w) {
			t.Errorf("%s: %q absent", path, w)
		}
	}
}

var previewRe = regexp.MustCompile(`/news/preview/([0-9a-f]{32})/data`)

// TestPostLifecycle checks: check (double preview), publish, edit, republish, withdraw,
// delete; conflict; the written file is the one the server reads.
func TestPostLifecycle(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "/news", b.get("/news"), "Nothing announced yet", "/news/preview/current/data", `href="/news/announce"`)
	if r := b.get("/news/new?title=Hello"); r.code != http.StatusSeeOther || r.loc != "/news/announce?title=Hello" {
		t.Fatalf("/news/new: %d %s", r.code, r.loc)
	}

	form := url.Values{"title": {"Maintenance"}, "body": {"The server stops for **30 minutes**.\n\n- [Discord](https://discord.gg/x)\n- <b>no</b>"},
		"start": {""}, "end": {""}, "priority": {"0"}, "base": {""}, "op": {"check"}}
	r := b.post("/news", "/news/new", form)
	checkPage(t, "check", r, "Preview in the game", "live", "NEW badge: id 0 →")
	m := previewRe.FindStringSubmatch(r.body)
	if m == nil {
		t.Fatalf("preview without a token:\n%s", r.body)
	}
	if _, err := os.Stat(filepath.Join(e.root, "news", "posts.json")); err == nil {
		t.Fatal("check wrote the file")
	}
	data := b.get("/news/preview/" + m[1] + "/data")
	if data.code != 200 || data.h.Get("Content-Security-Policy") != cspDataPage || !strings.Contains(data.body, "<h2>Maintenance</h2>") ||
		!strings.Contains(data.body, "<strong>30 minutes</strong>") || strings.Contains(data.body, "<b>no</b>") {
		t.Fatalf("page data: %d %q\n%s", data.code, data.h.Get("Content-Security-Policy"), data.body)
	}
	game := b.get("/news/preview/" + m[1] + "/game")
	if game.code != 200 || !strings.Contains(game.body, "Maintenance") || !strings.Contains(game.h.Get("Content-Security-Policy"), "frame-ancestors 'self'") {
		t.Fatalf("game page: %d\n%s", game.code, game.body)
	}
	if r := e.viewer().get("/news/preview/" + m[1] + "/data"); r.code != http.StatusNotFound {
		t.Fatalf("draft of another account: %d", r.code)
	}

	form.Set("op", "publish")
	if r := b.post("/news", "/news/new", form); r.code != http.StatusSeeOther || r.loc != "/news?done=published" {
		t.Fatalf("publish: %d %s\n%s", r.code, r.loc, r.body)
	}
	f := e.news()
	if len(f.Posts) != 1 {
		t.Fatalf("announcements: %+v", f.Posts)
	}
	p := f.Posts[0]
	nowText := overlay.FormatNewsTime(e.clock)
	if p.ID != 1 || p.Start != nowText[:16]+":00" || p.Published != nowText || p.HTML != ArticleHTML(p.Title, p.Start, p.Body) {
		t.Fatalf("written announcement: %+v", p)
	}
	raw, _ := os.ReadFile(filepath.Join(e.root, "news", "posts.json"))
	if v := gmeboot.ValidateNewsPosts(raw); v.Kept != 1 || v.Error != "" {
		t.Fatalf("server verdict: %+v", v)
	}
	id, _ := overlay.NewsBadgeAt(f.Posts, e.clock.Unix())
	checkPage(t, "/news", b.get("/news?done=published"), "Maintenance", "Announcement published", ">"+itoa(id)+" (")
	checkPage(t, "/news/1", b.get("/news/1"), `value="Maintenance"`, "Delete the announcement")

	// Edit: the publication does not move; republish: it takes the time.
	e.clock = e.clock.Add(10 * time.Minute) // under the session's 30 minutes of inactivity
	form = url.Values{"title": {"Maintenance (update)"}, "body": {p.Body}, "start": {inputTime(p.Start)}, "end": {""}, "priority": {"2"},
		"base": {e.sha("news/posts.json")}, "op": {"save"}}
	if r := b.post("/news/1", "/news/1", form); r.loc != "/news?done=saved" {
		t.Fatalf("edit: %d %s\n%s", r.code, r.loc, r.body)
	}
	if q, _ := e.news().Post(1); q.Published != p.Published || q.Title != "Maintenance (update)" || q.Priority != 2 {
		t.Fatalf("edited: %+v", q)
	}
	stale := form.Get("base")
	form.Set("base", e.sha("news/posts.json"))
	form.Set("republish", "1")
	if r := b.post("/news/1", "/news/1", form); r.loc != "/news?done=republished" {
		t.Fatalf("republish: %d %s", r.code, r.loc)
	}
	if q, _ := e.news().Post(1); q.Published != overlay.FormatNewsTime(e.clock) {
		t.Fatalf("republished: %+v", q)
	}
	// Conflict: a stale base writes nothing.
	form.Set("base", stale)
	if r := b.post("/news/1", "/news/1", form); r.code != http.StatusConflict || !strings.Contains(r.body, "Conflict") {
		t.Fatalf("conflict: %d", r.code)
	}
	// Field errors.
	bad := url.Values{"title": {""}, "body": {""}, "start": {"2026-02-30T08:00"}, "end": {"x"}, "priority": {"high"}, "base": {""}, "op": {"check"}}
	r = b.post("/news", "/news/new", bad)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "The title is required") || !strings.Contains(r.body, "Invalid start date") ||
		!strings.Contains(r.body, "Invalid end date") || !strings.Contains(r.body, "The priority is a whole number") {
		t.Fatalf("errors: %d\n%s", r.code, r.body)
	}
	// Scheduled: appears at its start.
	future := e.clock.Add(48 * time.Hour).UTC().Format("2006-01-02T15:04")
	r = b.post("/news", "/news/new", url.Values{"title": {"Soon"}, "body": {"x"}, "start": {future}, "priority": {"0"},
		"base": {e.sha("news/posts.json")}, "op": {"publish"}})
	if r.loc != "/news?done=scheduled" {
		t.Fatalf("scheduled: %d %s\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "/news", b.get("/news"), "Scheduled", "Soon")

	// Withdraw, then delete.
	if r := b.post("/news", "/news/1/remove", url.Values{"base": {e.sha("news/posts.json")}}); r.loc != "/news?done=removed" {
		t.Fatalf("withdraw: %d %s\n%s", r.code, r.loc, r.body)
	}
	if q, _ := e.news().Post(1); q.End != overlay.FormatNewsTime(e.clock) || overlay.NewsStatus(q, e.clock.Unix()) != overlay.NewsExpired {
		t.Fatalf("withdrawn: %+v", q)
	}
	if r := b.post("/news/1", "/news/1/delete", url.Values{"base": {e.sha("news/posts.json")}}); r.loc != "/news?done=deleted" {
		t.Fatalf("delete: %d %s", r.code, r.loc)
	}
	if _, ok := e.news().Post(1); ok || len(e.news().Posts) != 1 {
		t.Fatal("deleted")
	}
	if r := b.get("/news/99"); r.code != http.StatusNotFound {
		t.Fatalf("not found: %d", r.code)
	}
	// Export: the file, audited.
	ex := b.get("/news/export")
	if ex.code != 200 || !strings.Contains(ex.h.Get("Content-Disposition"), "posts.json") || !strings.Contains(ex.body, `"Soon"`) {
		t.Fatalf("export: %d %v", ex.code, ex.h)
	}
	res, _ := e.db.Exec(ctx, "SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = $1;", "overlay.export")
	if res.At(0).Int64("n") != 1 {
		t.Fatal("export not logged")
	}
}

func itoa(n int32) string { b, _ := json.Marshal(n); return string(b) }

// TestPageCSS checks that the data: page stylesheet comes from the design tokens; the page
// is written.
func TestPageCSS(t *testing.T) {
	e := newEnv(t)
	css, err := PageCSS(e.eng)
	if err != nil || !strings.HasPrefix(css, "html{background:#") || strings.Contains(css, "var(") || strings.Contains(css, "</style") {
		t.Fatalf("stylesheet: %v\n%s", err, css)
	}
	b := e.owner()
	r := b.post("/news/page", "/news/page", url.Values{"title": {"What's new"}, "empty": {"Nothing yet."}, "css": {""}, "base": {""}, "op": {"design"}})
	checkPage(t, "design stylesheet", r, "Preview in the game")
	r = b.post("/news/page", "/news/page", url.Values{"title": {"What's new"}, "empty": {"Nothing yet."}, "css": {css}, "base": {""}, "op": {"save"}})
	if r.loc != "/news/page?done=page" {
		t.Fatalf("page: %d %s\n%s", r.code, r.loc, r.body)
	}
	if f := e.news(); f.Page.CSS != css || f.Page.Empty != "Nothing yet." {
		t.Fatalf("written page: %+v", f.Page)
	}
	checkPage(t, "/news/page", b.get("/news/page"), "colours of this server")
	data := b.get("/news/preview/current/data")
	if old := b.get("/news/preview/actuel/data"); old.body != data.body { // the former key, for one release
		t.Error("/news/preview/actuel/data differs from /news/preview/current/data")
	}
	if !strings.Contains(data.body, "Nothing yet.") || !strings.Contains(data.body, css) {
		t.Fatalf("data: page, current:\n%s", data.body)
	}
	r = b.post("/news/page", "/news/page", url.Values{"title": {""}, "empty": {"x"}, "css": {"a{}</style>"}, "base": {e.sha("news/posts.json")}, "op": {"check"}})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "&lt;/style") {
		t.Fatalf("refusal: %d", r.code)
	}
}

// TestLinks checks game links (url_mst) and Links (banner_info_mst) written by an override
// the forge accepts; errors; addresses suggested from BF_WEB_BASE_URL.
func TestLinks(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "/links", b.get("/links"), "url_contact_url", "F_BANNER_INFO_MST", "banner_facebookV2.png",
		`list="images-links" data-pick="images:banner"`)
	r := b.post("/links", "/links/game", url.Values{"op": {"propose"}, "base": {""}})
	checkPage(t, "propose", r, `value="https://bf.example.org/bf/web/contact"`, `value="https://bf.example.org/p/transfer"`)

	game := url.Values{"base": {""}, "url_notice_url": {"/bf/web/notice/indexCtrl.php"}, "url_credit_url": {"/bf/web/info/html/credit.html"},
		"url_contact_url": {"https://bf.example.org/bf/web/contact"}, "url_transfer_site_url": {"http://dead/transfer"},
		"url_official_site": {"http://www.a-lim.jp/"}, "url_friend_refeer_url": {"/bf/web/friend.php"}, "url_gacha_contents_url": {""}, "op": {"check"}}
	r = b.post("/links", "/links/game", game)
	checkPage(t, "check the links", r, "After a server restart", "one launch later")
	game.Set("op", "save")
	if r := b.post("/links", "/links/game", game); r.loc != "/links?done=game-links" {
		t.Fatalf("links: %d %s\n%s", r.code, r.loc, r.body)
	}
	ut, _ := e.svc.LinksTable("url_mst.json")
	if ut.Rows[0].Text("UMRh8tS2") != "https://bf.example.org/bf/web/contact" || ut.SHA == "" {
		t.Fatalf("url_mst: %+v", ut.Rows)
	}
	if st, _ := e.svc.State(ctx, overlay.PathURLMst); st.Verdict.Status != overlay.VerdictOK {
		t.Fatalf("verdict of url_mst: %+v", st.Verdict)
	}
	game.Set("base", ut.SHA)
	game.Set("url_notice_url", "")
	game.Set("url_credit_url", "bf/web/x y")
	game.Set("url_contact_url", "javascript:alert(1)")
	r = b.post("/links", "/links/game", game)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "This link is required") || !strings.Contains(r.body, "starts with") ||
		!strings.Contains(r.body, "A complete address is expected") {
		t.Fatalf("link errors: %d\n%s", r.code, r.body)
	}
	if r := b.post("/links", "/links/game", url.Values{"base": {ut.SHA}, "op": {"image"}}); r.loc != "/links?done=game-links" {
		t.Fatalf("back to the image: %d %s\n%s", r.code, r.loc, r.body)
	}
	if _, err := os.Stat(filepath.Join(e.root, "server", "mst", "url_mst.json")); !os.IsNotExist(err) {
		t.Fatal("the override remains after going back to the image")
	}

	// Links: Wikia removed, Discord added.
	links := url.Values{"base": {""}, "link_id": {"8004", "8007"}, "link_name": {"Facebook", "Wikia"}, "link_url": {"https://goo.gl/F40bb3", "http://goo.gl/BUfhDN"},
		"link_image": {"banner_facebookV2.png", "banner_wikiV2.png"}, "link_order": {"14", "17"}, "link_os": {"1,2,3,4,5,6,7,8", "1,2,3,4,5,6,7,8"},
		"removed": {"8007"}, "new_id": {"8010"}, "new_name": {"Discord"}, "new_url": {"https://discord.gg/abc"},
		"new_image": {"banner_wikiV2.png"}, "new_order": {"1"}, "new_os": {"1,2,3,4,5,6,7,8"}, "op": {"save"}}
	if r := b.post("/links", "/links/links", links); r.loc != "/links?done=links" {
		t.Fatalf("Links: %d %s\n%s", r.code, r.loc, r.body)
	}
	bt, _ := e.svc.LinksTable("banner_info_mst.json")
	if len(bt.Rows) != 2 || bt.Rows[1].Text("NyYKc1A5") != "Discord" || len(bt.Deleted) != 1 || bt.Deleted[0] != "8007" {
		t.Fatalf("written Links: %+v", bt)
	}
	links.Set("new_id", "8004")
	links.Set("base", bt.SHA)
	links.Set("op", "check")
	if r := b.post("/links", "/links/links", links); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "already taken") {
		t.Fatalf("id already taken: %d", r.code)
	}
	// A rejected field shows its message under itself, the new link's and a row's alike: the
	// errors were keyed "nouveau_<field>" and "lien-name-<i>", "lien-order-<i>", which the page
	// does not read.
	links.Set("new_id", "8011")
	links.Set("new_name", "")
	links["link_order"] = []string{"x", "17"}
	r = b.post("/links", "/links/links", links)
	for _, want := range []string{`id="nname-err"`, `id="link-order-err-0"`, `href="#new_name"`, `href="#link-order-0"`} {
		if !strings.Contains(r.body, want) {
			t.Errorf("rejected fields: %q missing (%d)", want, r.code)
		}
	}
}

// TestTexts checks default texts, audited write and return to the default text, free page,
// rejected values, "web_content" section of the import and export.
func TestTexts(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "/pages", b.get("/pages"), "site.name", "page.terms", "default</span>")
	checkPage(t, "/pages/page.terms", b.get("/pages/page.terms?lang=fr"), "Conditions d&#39;utilisation", "Jouez loyalement")
	tx := NewTexts(e.db, nil)
	if got, ok, _ := tx.Get(ctx, "site.name", "fr"); !ok || got.Stored || got.Body != "Serveur privé Brave Frontier" {
		t.Fatalf("default: %+v", got)
	}
	if r := b.post("/pages/site.name?lang=fr", "/pages/site.name", url.Values{"lang": {"fr"}, "body": {"My server"}, "op": {"save"}}); r.loc != "/pages/site.name?lang=fr&done=text" {
		t.Fatalf("save: %d %s\n%s", r.code, r.loc, r.body)
	}
	if got, _, _ := tx.Get(ctx, "site.name", "fr"); !got.Stored || got.Body != "My server" {
		t.Fatalf("saved: %+v", got)
	}
	r := b.post("/pages/page.terms?lang=en", "/pages/page.terms", url.Values{"lang": {"en"}, "title": {"Rules"}, "body": {"**Be nice.**"}, "op": {"preview"}})
	checkPage(t, "preview", r, "<strong>Be nice.</strong>")
	if r := b.post("/pages/site.discord_url?lang=en", "/pages/site.discord_url", url.Values{"lang": {"en"}, "body": {"javascript:x"}, "op": {"save"}}); r.code != http.StatusUnprocessableEntity {
		t.Fatalf("address rejected: %d", r.code)
	}
	if r := b.get("/pages/new?slug=Guide%20!"); r.code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid page address: %d", r.code)
	}
	if r := b.get("/pages/new?slug=guide"); r.loc != "/pages/page.guide?lang=en" {
		t.Fatalf("free page: %d %s", r.code, r.loc)
	}
	if r := b.post("/pages/page.guide?lang=en", "/pages/page.guide", url.Values{"lang": {"en"}, "title": {"Guide"}, "body": {"1. Install"}, "op": {"save"}}); r.code != http.StatusSeeOther {
		t.Fatalf("free page written: %d\n%s", r.code, r.body)
	}
	checkPage(t, "/pages", b.get("/pages"), "page.guide", "edited")
	if r := b.post("/pages/site.name?lang=fr", "/pages/site.name", url.Values{"lang": {"fr"}, "op": {"default"}}); r.loc != "/pages/site.name?lang=fr&done=default" {
		t.Fatalf("default: %d %s", r.code, r.loc)
	}
	if got, _, _ := tx.Get(ctx, "site.name", "fr"); got.Stored {
		t.Fatal("text still in the database")
	}
	res, _ := e.db.Exec(ctx, "SELECT COUNT(*) AS n FROM admin_audit_log WHERE action IN ('texts.update', 'texts.reset');")
	if res.At(0).Int64("n") != 3 {
		t.Fatalf("audit of the texts: %d", res.At(0).Int64("n"))
	}

	// "web_content" section: export, check, apply.
	sec := tx.Section()
	raw, err := sec.Export(ctx, e.db)
	if err != nil || !strings.Contains(string(raw), `"page.guide"`) {
		t.Fatalf("export: %s %v", raw, err)
	}
	if _, err := sec.Check(ctx, e.db, json.RawMessage(`[{"key":"nope","lang":"en","title":"","body":"x"}]`)); err == nil {
		t.Fatal("unknown key accepted")
	}
	if _, err := sec.Check(ctx, e.db, json.RawMessage(`[{"key":"site.name","lang":"de","title":"","body":"x"}]`)); err == nil {
		t.Fatal("unknown language accepted")
	}
	in := json.RawMessage(`[{"key":"footer.disclaimer","lang":"en","title":"ignored","body":"Fan server."}]`)
	if sum, err := sec.Check(ctx, e.db, in); err != nil || !strings.Contains(sum.In("en"), "1 text(s)") {
		t.Fatalf("check: %s %v", sum.In("en"), err)
	}
	if err := db.RunInTx(ctx, e.db, func(t2 *db.Tx) error { return sec.Apply(ctx, t2, in) }); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := tx.Get(ctx, "footer.disclaimer", "en"); got.Body != "Fan server." || got.Title != "" {
		t.Fatalf("imported: %+v", got)
	}
}

// TestRoles checks that a viewer sees and does not write.
func TestRoles(t *testing.T) {
	e := newEnv(t)
	v := e.viewer()
	checkPage(t, "/news", v.get("/news"))
	checkPage(t, "/links", v.get("/links"))
	checkPage(t, "/pages", v.get("/pages"))
	for _, path := range []string{"/links", "/news/page", "/pages/page.guide?lang=en"} {
		if r := v.get(path); r.code != http.StatusOK || strings.Contains(r.body, `name="op" value="`) {
			t.Errorf("viewer %s: %d, or a button that writes", path, r.code)
		}
	}
	if r := v.get("/news/new"); r.code != http.StatusForbidden {
		t.Fatalf("new announcement: %d", r.code)
	}
	if r := v.post("/news", "/news/1/remove", url.Values{}); r.code != http.StatusForbidden {
		t.Fatalf("withdraw: %d", r.code)
	}
	if r := v.post("/pages", "/pages/site.name", url.Values{"lang": {"en"}, "body": {"x"}, "op": {"save"}}); r.code != http.StatusForbidden {
		t.Fatalf("text: %d", r.code)
	}
}

// TestArticle checks the fragment written in posts.json, recognized by the in-game page; HTML
// written by hand is not.
func TestArticle(t *testing.T) {
	html := ArticleHTML("A <b>", "2026-11-09 08:00:00", "x & **y**\n<script>")
	if !strings.HasPrefix(html, "<article><h2>A &lt;b&gt;</h2><p class=\"date\">2026-11-09</p><p>") || strings.Contains(html, "<script>") ||
		!strings.Contains(html, "<strong>y</strong>") {
		t.Fatalf("fragment: %s", html)
	}
	if body, ok := ArticleBody("A <b>", "2026-11-09 08:00:00", "x & **y**\n<script>", html); !ok || strings.Contains(string(body), "<h2>") {
		t.Fatalf("body: %v %s", ok, body)
	}
	if _, ok := ArticleBody("A", "2026-11-09 08:00:00", "x", "<article><h2>A</h2></article>"); ok {
		t.Fatal("handwritten HTML recognized")
	}
	if u, err := dataPageHTML(gmeboot.NewsPageURL(gmeboot.NewNewsPage(), nil)); err != nil || !strings.Contains(u, "No news right now.") {
		t.Fatalf("data: page: %v %s", err, u)
	}
}
