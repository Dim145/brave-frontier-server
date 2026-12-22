package bounties

// The "Bounties" module end to end, over HTTP: roles, CSRF, validation, the writes and their
// log line, the sensitive mode (deletion, import), the export and the two-step import, and
// the public site serving the change on the next request.

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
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
	"bfserver/internal/bounty"
	"bfserver/internal/catalog"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/news"
	"bfserver/internal/webpublic"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	// thursday is Thursday 2026-11-12, 09:00 UTC.
	thursday = time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
)

const ownerPassword = "owner passphrase one"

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

// clock is a clock that the test moves forward.
type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

type env struct {
	t     *testing.T
	srv   *httptest.Server
	auth  *adminauth.Service
	db    *db.DB
	site  *webpublic.Site
	store *bounty.Store
	clock *clock
	pw    string
}

type options struct {
	off     bool   // BF_WEB_PUBLIC=false
	noDB    bool   // module without a database
	baseURL string // BF_WEB_BASE_URL
}

func newEnv(t *testing.T, o options) *env {
	t.Helper()
	d := testDB(t)
	e := &env{t: t, db: d, clock: &clock{at: thursday}}
	auth := adminauth.New(adminauth.Options{DB: d, Iterations: func() uint32 { return 1000 }, Now: e.clock.now, Log: quiet,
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
	e.store = bounty.NewStore(d, e.clock.now)
	if !o.off {
		texts := news.NewTexts(d, e.clock.now)
		snap := catalog.Build(catalog.Sources{Now: e.clock.now})
		e.site, err = webpublic.New(webpublic.Config{Engine: eng, Lang: "en", Log: quiet, Now: e.clock.now, BaseURL: o.baseURL,
			Catalog: func() *catalog.Snapshot { return snap }, DefaultText: news.DefaultText, Bounties: e.store.List,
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
	cfg := Config{Engine: eng, DB: d, Log: quiet, Now: e.clock.now, Enabled: !o.off, Lang: "en", BaseURL: o.baseURL,
		Site: func() *webpublic.Site { return e.site }}
	if o.noDB {
		cfg.DB = nil
	}
	srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{Module(cfg)}})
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
	code   int
	loc    string
	body   string
	header http.Header
}

func (b *browser) send(req *http.Request) resp {
	b.e.t.Helper()
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	return resp{code: res.StatusCode, loc: res.Header.Get("Location"), body: string(data), header: res.Header}
}

func (b *browser) get(path string) resp {
	req, _ := http.NewRequest(http.MethodGet, b.e.srv.URL+path, nil)
	return b.send(req)
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func (b *browser) csrf(from string) string {
	b.e.t.Helper()
	m := csrfRe.FindStringSubmatch(b.get(from).body)
	if m == nil {
		b.e.t.Fatalf("no CSRF token on %s", from)
	}
	return m[1]
}

// post sends a form with the CSRF token read on the page from.
func (b *browser) post(from, path string, form url.Values) resp {
	b.e.t.Helper()
	form.Set("csrf", b.csrf(from))
	return b.raw(path, form)
}

func (b *browser) raw(path string, form url.Values) resp {
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.send(req)
}

// upload sends a multipart form (import), file included.
func (b *browser) upload(from, path string, fields map[string]string, file []byte) resp {
	b.e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("csrf", b.csrf(from))
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	if file != nil {
		fw, _ := mw.CreateFormFile("file", "avis.json")
		_, _ = fw.Write(file)
	}
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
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
		e.t.Fatalf("forced change for %s: %d", login, r.code)
	}
	return b
}

func (e *env) owner() *browser { return e.login("admin", e.pw, ownerPassword) }

func (e *env) account(login string, role adminauth.Role) *browser {
	e.t.Helper()
	acc, err := adminauth.AccountByKey(ctx, e.db, "admin")
	if err != nil || acc == nil {
		e.t.Fatal(err)
	}
	_, pw, err := e.auth.CreateAccount(ctx, acc, adminauth.NewAccount{Login: login, Role: role}, "127.0.0.1")
	if err != nil {
		e.t.Fatal(err)
	}
	return e.login(login, pw, login+" passphrase two")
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

// lastAudit returns the last log entry for this action.
func (e *env) lastAudit(action string) db.Row {
	e.t.Helper()
	res, err := e.db.Exec(ctx, "SELECT actor_kind, actor_name, target_kind, target_id, result, summary, before_json, after_json FROM admin_audit_log WHERE action = $1 ORDER BY id DESC LIMIT 1;", action)
	if err != nil || res.Empty() {
		e.t.Fatalf("no %s entry in the log (%v)", action, err)
	}
	return res.Front()
}

func (e *env) notices() []bounty.Notice {
	e.t.Helper()
	list, err := e.store.List(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return list
}

func (e *env) codes() string {
	var out []string
	for _, n := range e.notices() {
		out = append(out, n.Code+":"+n.State)
	}
	return strings.Join(out, " ")
}

func (e *env) id(code string) string {
	e.t.Helper()
	for _, n := range e.notices() {
		if n.Code == code {
			return strconv.FormatInt(n.ID, 10)
		}
	}
	e.t.Fatalf("bounty %s missing", code)
	return ""
}

// enable turns the public page on, written as "Public site" does.
func (e *env) enable(keys ...string) {
	e.t.Helper()
	texts := news.NewTexts(e.db, e.clock.now)
	for _, k := range keys {
		if err := texts.Set(ctx, overlay.Actor{ID: 1, Login: "test"}, k, "en", "", "true"); err != nil {
			e.t.Fatal(err)
		}
	}
	if e.site != nil {
		e.site.Invalidate()
	}
}

// public returns a page of the public site, as a visitor reads it; false: the path is not
// on the site.
func (e *env) public(path string) (string, bool) {
	e.t.Helper()
	u, _ := url.Parse(path)
	if !e.site.Match(u.Path) {
		return "", false
	}
	rec := httptest.NewRecorder()
	e.site.ServeWeb(rec, httptest.NewRequest(http.MethodGet, path, nil), u.Path)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("%s: %d", path, rec.Code)
	}
	return rec.Body.String(), true
}

var scriptRe = regexp.MustCompile(`<script[^>]*>`)

// checkPage checks the expected status, no inline style or script, and the wanted texts.
func checkPage(t *testing.T, label string, r resp, status int, want ...string) {
	t.Helper()
	if r.code != status {
		t.Fatalf("%s: %d %s\n%s", label, r.code, r.loc, r.body)
	}
	if strings.Contains(r.body, " style=") || strings.Contains(r.body, "<style") {
		t.Errorf("%s: inline style", label)
	}
	for _, s := range scriptRe.FindAllString(r.body, -1) {
		if !strings.Contains(s, " src=") {
			t.Errorf("%s: inline script %s", label, s)
		}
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

// form returns the form of a valid bounty.
func form(code, category, state string) url.Values {
	return url.Values{"code": {code}, "section": {category}, "state": {state}, "priority": {"high"},
		"title-en": {"Battles of " + code}, "what-en": {"The **waves** of each quest."}, "seek-en": {"- network captures"},
		"title-fr": {"Combats de " + code}, "what-fr": {"Les vagues."},
		"list":       {"565\r\n666\r\n"},
		"link-label": {"A public repository", ""}, "link-url": {"https://example.org/dumps", ""},
		"op": {"save"}}
}

// TestListAndCreate checks the empty page, creation through the form, the list by category,
// and the public site serving the bounty on the next request.
func TestListAndCreate(t *testing.T) {
	e := newEnv(t, options{baseURL: "https://bf.example.org"})
	b := e.owner()
	r := b.get("/bounties")
	checkPage(t, "/bounties empty", r, http.StatusOK, "Bounties", "page off", `href="/public-site#settings"`, "bounty.enabled", "No bounties",
		`href="/bounties/new"`, `href="/bounties/import"`, `href="/bounties/export"`, "0 wanted, 0 partly found, 0 found",
		// The three texts of the page, to edit in "Page texts".
		`href="/pages/bounty.intro?lang=en"`, `href="/pages/bounty.howto?lang=fr"`, `href="/pages/bounty.have?lang=en"`, "default", "Nobody sees this board yet")
	if _, ok := e.public("/bounty"); ok {
		t.Fatal("the public page answers before being turned on")
	}

	// The new form, then the preview: nothing is written.
	checkPage(t, "/bounties/new", b.get("/bounties/new"), http.StatusOK, "New bounty", `action="/bounties/new"`, `name="code"`, `name="title-en"`,
		`name="title-fr"`, `name="what-en"`, `name="usage-fr"`, `name="seek-en"`, `name="accepted-fr"`, `name="found-en"`, `name="list"`,
		`id="link-url-1"`, `id="link-label-3"`, `<option value="battles" selected>Battles</option>`, `<option value="wanted" selected>wanted</option>`,
		`<option value="medium" selected>medium</option>`, "Create the bounty")
	f := form("combat-1", "battles", "wanted")
	f.Set("op", "preview")
	r = b.post("/bounties/new", "/bounties/new", f)
	checkPage(t, "preview", r, http.StatusOK, `id="preview"`, "Nothing is written yet", `data-preview="en"`, `data-preview="fr"`,
		"The <strong>waves</strong> of each quest.", "<li>network captures</li>", "Combats de combat-1", `value="COMBAT-1"`)
	if len(e.notices()) != 0 || e.audits("bounties.create") != 0 {
		t.Fatal("the preview wrote")
	}

	// The creation.
	r = b.post("/bounties/new", "/bounties/new", form("combat-1", "battles", "wanted"))
	if r.code != http.StatusSeeOther || r.loc != "/bounties/1?done=created" {
		t.Fatalf("creation: %d %s\n%s", r.code, r.loc, r.body)
	}
	list := e.notices()
	if len(list) != 1 || list[0].Code != "COMBAT-1" || list[0].EN.Title != "Battles of combat-1" || list[0].FR.What != "Les vagues." ||
		list[0].List != "565\n666" || len(list[0].Links) != 1 || list[0].Links[0].URL != "https://example.org/dumps" || list[0].Priority != "high" {
		t.Fatalf("bounty created: %+v", list)
	}
	a := e.lastAudit("bounties.create")
	if a.String("actor_name") != "admin" || a.String("target_kind") != "bounty" || a.String("target_id") != "COMBAT-1" || a.String("result") != audit.ResultOK ||
		!strings.Contains(a.String("after_json"), `"title":"Battles of combat-1"`) || !strings.Contains(a.String("after_json"), `"list_lines":2`) {
		t.Fatalf("audit of the creation: %v %v", a.String("summary"), a.String("after_json"))
	}
	for _, n := range []url.Values{form("COMBAT-2", "battles", "partial"), form("EFFET-1", "effects", "found")} {
		if r := b.post("/bounties/new", "/bounties/new", n); r.code != http.StatusSeeOther {
			t.Fatalf("creation: %d\n%s", r.code, r.body)
		}
	}
	checkPage(t, "receipt", b.get("/bounties/1?done=created"), http.StatusOK, "The bounty COMBAT-1 is created.", "And now?", "Turn the page on",
		"the site asks for <strong>Battles of combat-1</strong>", "Say what you accept")
	r = b.get("/bounties?state=found")
	checkPage(t, "found", r, http.StatusOK, "Battles of EFFET-1", `aria-current="page">Found`)
	refuse(t, "found", r, "Battles of COMBAT-2")
	r = b.get("/bounties")
	checkPage(t, "/bounties", r, http.StatusOK, `id="section-battles"`, "Battles (2)", `id="section-effects"`, "Effects (1)",
		"COMBAT-1", "Battles of combat-1", "3: 1 wanted, 1 partly found, 1 found", `action="/bounties/`+e.id("COMBAT-1")+`/state"`,
		`action="/bounties/`+e.id("COMBAT-2")+`/order"`, `href="/bounties/`+e.id("EFFET-1")+`"`, "priority: high, list of 2 line(s), 1 link(s), English and French")
	refuse(t, "/bounties", r, "No bounties")

	// The public site: disabled, it serves nothing; enabled, it serves the bounties at once.
	if _, ok := e.public("/bounty"); ok {
		t.Fatal("the public page answers without being turned on")
	}
	e.enable("bounty.enabled")
	body, ok := e.public("/bounty")
	if !ok || !strings.Contains(body, `id="combat-1"`) || !strings.Contains(body, `id="effet-1"`) || !strings.Contains(body, "3 notices") {
		t.Fatalf("the public page does not serve the bounties (%v)", ok)
	}
	checkPage(t, "/bounties, page on", b.get("/bounties"), http.StatusOK, "page on", "served and listed in the site navigation",
		`href="https://bf.example.org/bounty"`, `href="https://bf.example.org/bounty?lang=fr"`)
}

// TestEdit checks the edit, its rejections next to the field, the conflict, the site update.
func TestEdit(t *testing.T) {
	e := newEnv(t, options{baseURL: "https://bf.example.org"})
	b := e.owner()
	e.enable("bounty.enabled")
	if r := b.post("/bounties/new", "/bounties/new", form("COMBAT-1", "battles", "wanted")); r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d", r.code)
	}
	if r := b.post("/bounties/new", "/bounties/new", form("COMBAT-2", "battles", "wanted")); r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d", r.code)
	}
	path := "/bounties/" + e.id("COMBAT-1")
	r := b.get(path)
	checkPage(t, path, r, http.StatusOK, "Bounty COMBAT-1", `action="`+path+`"`, `value="COMBAT-1"`, `value="Battles of COMBAT-1"`, "The **waves** of each quest.",
		`<option value="high" selected>high</option>`, "565\n666</textarea>", `value="https://example.org/dumps"`, `action="`+path+`/delete"`,
		`href="https://bf.example.org/bounty#combat-1"`, `href="https://bf.example.org/bounty?lang=fr#combat-1"`, `name="version" value="`)
	version := regexp.MustCompile(`name="version" value="(\d+)"`).FindStringSubmatch(r.body)[1]

	// Rejection: the error next to the field, the input kept, nothing written.
	before := e.audits("bounties.update")
	for _, c := range []struct{ name, field, value, id, msg string }{
		{"id", "code", "battle", "code", "a prefix in capitals"},
		{"id taken", "code", "COMBAT-2", "code", "already that of another bounty"},
		{"category", "section", "nope", "section", "Unknown category"},
		{"state", "state", "lost", "state", "Unknown state"},
		{"priority", "priority", "urgent", "priority", "Unknown priority"},
		{"title too long", "title-fr", strings.Repeat("t", 161), "title-fr", "160 characters"},
		{"text too long", "seek-en", strings.Repeat("m", 4001), "seek-en", "4000 characters"},
		{"link", "link-url", "javascript:alert(1)", "link-url-1", "http or https"},
		{"list", "list", "a\x00b", "list", "control character"},
	} {
		f := form("COMBAT-1", "battles", "wanted")
		f.Set("version", version)
		f.Set("what-fr", "Input kept")
		f.Set(c.field, c.value)
		r := b.post(path, path, f)
		checkPage(t, c.name, r, http.StatusUnprocessableEntity, "nothing was written", c.msg, `href="#`+c.id+`"`, `id="`+c.id+`-err"`,
			`aria-invalid="true"`, "Input kept")
	}
	if e.audits("bounties.update") != before || e.notices()[0].FR.What != "Les vagues." {
		t.Fatal("a rejection wrote")
	}
	// Both titles emptied: a single rejection, on the title.
	f := form("COMBAT-1", "battles", "wanted")
	f.Set("title-en", "")
	f.Set("what-en", "")
	f.Set("seek-en", "")
	f.Set("title-fr", "")
	f.Set("what-fr", "")
	checkPage(t, "no title", b.post(path, path, f), http.StatusUnprocessableEntity, "A bounty has a title", `href="#title-en"`)

	// The save: the site serves the new text on the next request.
	f = form("COMBAT-1", "battles", "partial")
	f.Set("version", version)
	f.Set("title-en", "Battles, now half found")
	f.Set("found-en", "Half of them.")
	e.clock.add(time.Minute)
	r = b.post(path, path, f)
	if r.code != http.StatusSeeOther || r.loc != path+"?done=modified" {
		t.Fatalf("save: %d %s\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "announce it", b.get(r.loc), http.StatusOK, "/news/announce?", "title="+strings.ReplaceAll(url.QueryEscape("Wanted: Battles, now half found"), "+", "&#43;"))
	body, _ := e.public("/bounty")
	if !strings.Contains(body, "Battles, now half found") || !strings.Contains(body, `class="bounty-card is-partial" id="combat-1"`) || !strings.Contains(body, "Half of them.") {
		t.Fatal("the site does not serve the edited bounty")
	}
	a := e.lastAudit("bounties.update")
	if a.String("target_id") != "COMBAT-1" || !strings.Contains(a.String("before_json"), `"state":"wanted"`) || !strings.Contains(a.String("after_json"), `"state":"partial"`) {
		t.Fatalf("audit of the edit: %s", a.String("after_json"))
	}
	// Conflict: the version of the form is no longer the one in the database.
	f.Set("title-en", "Written from a stale page")
	r = b.post(path, path, f)
	checkPage(t, "conflict", r, http.StatusConflict, "Conflict: this bounty was changed since this page was opened", "Written from a stale page")
	if e.notices()[0].EN.Title != "Battles, now half found" {
		t.Fatal("the conflict wrote")
	}
	// Renaming: the public anchor follows.
	f = form("TOUR-7", "modes", "wanted")
	r = b.post(path, path, f)
	if r.code != http.StatusSeeOther {
		t.Fatalf("rename: %d\n%s", r.code, r.body)
	}
	body, _ = e.public("/bounty")
	if !strings.Contains(body, `id="tour-7"`) || strings.Contains(body, `id="combat-1"`) || !strings.Contains(body, `id="cat-modes"`) {
		t.Fatal("the site does not follow the rename")
	}
	// An unknown bounty.
	for _, p := range []string{"/bounties/9999", "/bounties/abc", "/bounties/0"} {
		if r := b.get(p); r.code != http.StatusNotFound {
			t.Errorf("%s: %d", p, r.code)
		}
	}
	if r := b.post(path, "/bounties/9999", form("X-1", "other", "wanted")); r.code != http.StatusNotFound {
		t.Errorf("write to an unknown bounty: %d", r.code)
	}
}

// TestStateOrderDelete checks the state, the order, the deletion in sensitive mode.
func TestStateOrderDelete(t *testing.T) {
	e := newEnv(t, options{})
	b := e.owner()
	e.enable("bounty.enabled")
	for _, c := range []string{"COMBAT-1", "COMBAT-2", "COMBAT-3"} {
		if r := b.post("/bounties/new", "/bounties/new", form(c, "battles", "wanted")); r.code != http.StatusSeeOther {
			t.Fatalf("creation: %d", r.code)
		}
	}
	id1, id2, id3 := e.id("COMBAT-1"), e.id("COMBAT-2"), e.id("COMBAT-3")

	// State.
	r := b.post("/bounties", "/bounties/"+id2+"/state", url.Values{"state": {"found"}})
	if r.code != http.StatusSeeOther || r.loc != "/bounties?done=state&id="+id2+"&was=wanted" {
		t.Fatalf("state: %d %s", r.code, r.loc)
	}
	if r := b.post("/bounties", "/bounties/"+id2+"/state", url.Values{"state": {"found"}}); r.loc != "/bounties?done=unchanged" {
		t.Fatalf("same state: %d %s", r.code, r.loc)
	}
	if r := b.post("/bounties", "/bounties/"+id2+"/state", url.Values{"state": {"lost"}}); r.code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown state: %d", r.code)
	}
	if r := b.post("/bounties", "/bounties/9999/state", url.Values{"state": {"found"}}); r.code != http.StatusNotFound {
		t.Fatalf("unknown bounty: %d", r.code)
	}
	checkPage(t, "receipt of the state", b.get("/bounties?done=state&id="+id2+"&was=wanted"), http.StatusOK, "COMBAT-2 is now", "Undo", `name="state" value="wanted"`)
	if e.codes() != "COMBAT-1:wanted COMBAT-2:found COMBAT-3:wanted" || e.audits("bounties.state") != 1 {
		t.Fatalf("after the state: %s, %d line(s)", e.codes(), e.audits("bounties.state"))
	}
	if a := e.lastAudit("bounties.state"); !strings.Contains(i18n.Decode("en", a.String("summary")), "wanted → found") || a.String("target_id") != "COMBAT-2" {
		t.Errorf("audit of the state: %s", a.String("summary"))
	}
	body, _ := e.public("/bounty")
	if !strings.Contains(body, `class="bounty-card is-found" id="combat-2"`) {
		t.Fatal("the site does not serve the new state")
	}

	// Order.
	if r := b.post("/bounties", "/bounties/"+id3+"/order", url.Values{"direction": {"up"}}); r.loc != "/bounties?done=order" {
		t.Fatalf("move up: %d %s", r.code, r.loc)
	}
	if r := b.post("/bounties", "/bounties/"+id1+"/order", url.Values{"direction": {"up"}}); r.loc != "/bounties?done=end" {
		t.Fatalf("moving the first up: %d %s", r.code, r.loc)
	}
	if r := b.post("/bounties", "/bounties/"+id1+"/order", url.Values{"direction": {"down"}}); r.loc != "/bounties?done=order" {
		t.Fatalf("move down: %d %s", r.code, r.loc)
	}
	if e.codes() != "COMBAT-3:wanted COMBAT-1:wanted COMBAT-2:found" || e.audits("bounties.order") != 2 {
		t.Fatalf("after the order: %s, %d line(s)", e.codes(), e.audits("bounties.order"))
	}
	body, _ = e.public("/bounty")
	if strings.Index(body, `id="combat-3"`) > strings.Index(body, `id="combat-1"`) {
		t.Fatal("the site does not follow the order")
	}
	// The list disables "move up" for the first and "move down" for the last.
	list := b.get("/bounties").body
	if strings.Count(list, `value="up" class="btn btn-ghost btn-sm" disabled`) != 1 || strings.Count(list, `value="down" class="btn btn-ghost btn-sm" disabled`) != 1 {
		t.Error("order buttons at the ends")
	}

	// Deletion: sensitive mode. The password is more than ten minutes old: it is asked again first.
	e.clock.add(11 * time.Minute)
	r = b.post("/bounties/"+id2, "/bounties/"+id2+"/delete", url.Values{})
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Fatalf("sensitive mode: %d %s", r.code, r.loc)
	}
	if len(e.notices()) != 3 {
		t.Fatal("the deletion wrote before the re-authentication")
	}
	if r := b.post("/reauth", "/reauth", url.Values{"password": {ownerPassword}, "next": {"/bounties/" + id2}}); r.code != http.StatusSeeOther {
		t.Fatalf("re-authentication: %d", r.code)
	}
	r = b.post("/bounties/"+id2, "/bounties/"+id2+"/delete", url.Values{})
	if r.code != http.StatusSeeOther || r.loc != "/bounties?done=deleted" {
		t.Fatalf("deletion: %d %s", r.code, r.loc)
	}
	if e.codes() != "COMBAT-3:wanted COMBAT-1:wanted" {
		t.Fatalf("after the deletion: %s", e.codes())
	}
	a := e.lastAudit("bounties.delete")
	if a.String("target_id") != "COMBAT-2" || !strings.Contains(a.String("before_json"), `"title":"Battles of COMBAT-2"`) {
		t.Fatalf("audit of the deletion: %s", a.String("before_json"))
	}
	if body, _ := e.public("/bounty"); strings.Contains(body, `id="combat-2"`) {
		t.Fatal("the site still serves the deleted bounty")
	}
	if r := b.post("/bounties", "/bounties/"+id2+"/delete", url.Values{}); r.code != http.StatusNotFound {
		t.Fatalf("second deletion: %d", r.code)
	}
}

// TestRolesAndCSRF checks that a reader reads and exports, writes nothing; no write without
// a token; without a session, the login first.
func TestRolesAndCSRF(t *testing.T) {
	e := newEnv(t, options{})
	owner := e.owner()
	if r := owner.post("/bounties/new", "/bounties/new", form("COMBAT-1", "battles", "wanted")); r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d", r.code)
	}
	id := e.id("COMBAT-1")
	v := e.account("viewer", adminauth.RoleViewer)
	r := v.get("/bounties")
	checkPage(t, "viewer: /bounties", r, http.StatusOK, "COMBAT-1", `href="/bounties/export"`)
	refuse(t, "viewer: /bounties", r, `href="/bounties/new"`, `href="/bounties/import"`, `/state"`, `/order"`)
	r = v.get("/bounties/" + id)
	checkPage(t, "viewer: a bounty", r, http.StatusOK, "Bounty COMBAT-1", "readonly", "disabled")
	refuse(t, "viewer: a bounty", r, "/delete", `value="save"`, `value="preview"`)
	if r := v.get("/bounties/export"); r.code != http.StatusOK {
		t.Errorf("viewer: export %d", r.code)
	}
	before := e.audits("auth.permission.reject")
	token := v.csrf("/bounties")
	for _, p := range []string{"/bounties/new", "/bounties/" + id, "/bounties/" + id + "/state", "/bounties/" + id + "/order", "/bounties/" + id + "/delete",
		"/bounties/import", "/bounties/import/apply"} {
		f := form("COMBAT-9", "battles", "found")
		f.Set("csrf", token)
		f.Set("direction", "up")
		if r := v.raw(p, f); r.code != http.StatusForbidden {
			t.Errorf("viewer: POST %s = %d", p, r.code)
		}
	}
	for _, p := range []string{"/bounties/new", "/bounties/import"} {
		if r := v.get(p); r.code != http.StatusForbidden {
			t.Errorf("viewer: GET %s = %d", p, r.code)
		}
	}
	if n := e.audits("auth.permission.reject") - before; n != 9 {
		t.Errorf("logged right rejections: %d", n)
	}
	if e.codes() != "COMBAT-1:wanted" {
		t.Fatalf("a viewer wrote: %s", e.codes())
	}

	// A manager writes, imports and deletes.
	g := e.account("gestion", adminauth.RoleEditor)
	if r := g.post("/bounties", "/bounties/"+id+"/state", url.Values{"state": {"partial"}}); r.code != http.StatusSeeOther {
		t.Errorf("manager: state %d", r.code)
	}
	if r := g.get("/bounties/import"); r.code != http.StatusOK {
		t.Errorf("manager: import %d", r.code)
	}

	// Without a CSRF token, or with a fake one: rejected, logged, nothing written.
	before = e.audits("auth.csrf.reject")
	for _, p := range []string{"/bounties/new", "/bounties/" + id, "/bounties/" + id + "/state", "/bounties/" + id + "/order", "/bounties/" + id + "/delete", "/bounties/import/apply"} {
		if r := owner.raw(p, form("COMBAT-9", "battles", "found")); r.code != http.StatusForbidden {
			t.Errorf("without a token: POST %s = %d", p, r.code)
		}
		f := form("COMBAT-9", "battles", "found")
		f.Set("csrf", "bogus")
		if r := owner.raw(p, f); r.code != http.StatusForbidden {
			t.Errorf("bogus token: POST %s = %d", p, r.code)
		}
	}
	if n := e.audits("auth.csrf.reject") - before; n != 12 {
		t.Errorf("logged CSRF rejections: %d", n)
	}
	if e.codes() != "COMBAT-1:partial" {
		t.Fatalf("a write without a token went through: %s", e.codes())
	}
	// Without a session: the login page.
	anon := &browser{e: e, c: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	for _, p := range []string{"/bounties", "/bounties/" + id, "/bounties/export", "/bounties/import"} {
		if r := anon.get(p); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/login") {
			t.Errorf("without a session: %s = %d %s", p, r.code, r.loc)
		}
	}
	if r := anon.raw("/bounties/"+id+"/delete", url.Values{}); r.code != http.StatusSeeOther && r.code != http.StatusForbidden {
		t.Errorf("without a session: deletion %d", r.code)
	}
}

const sampleImport = `{"format":"bf-bounties","version":1,"bounties":[
 {"code":"COMBAT-2","category":"battles","state":"found","priority":"low","en":{"title":"Second, now found"},"list":["a","b","c"]},
 {"code":"COMBAT-1","category":"battles","state":"wanted","priority":"high","en":{"title":"Battles of COMBAT-1","what":"The **waves** of each quest.","look":"- network captures"},"fr":{"title":"Combats de COMBAT-1","what":"Les vagues."},"list":["565","666"],"links":[{"label":"A public repository","url":"https://example.org/dumps"}]},
 {"code":"TABLE-1","category":"tables","state":"partial","priority":"medium","fr":{"title":"Une archive perdue"}}]}`

// TestImportExport checks the export, then the two-step import: the check writes nothing,
// the application (sensitive mode) writes all or nothing, each bounty in the log.
func TestImportExport(t *testing.T) {
	e := newEnv(t, options{})
	b := e.owner()
	e.enable("bounty.enabled")
	for _, c := range []string{"COMBAT-1", "COMBAT-2", "EFFET-1"} {
		if r := b.post("/bounties/new", "/bounties/new", form(c, map[bool]string{true: "effects", false: "battles"}[c == "EFFET-1"], "wanted")); r.code != http.StatusSeeOther {
			t.Fatalf("creation: %d", r.code)
		}
	}
	// Export: the document, its name, its log line; reimported, it changes nothing.
	r := b.get("/bounties/export")
	if r.code != http.StatusOK || !strings.HasPrefix(r.header.Get("Content-Type"), "application/json") ||
		!strings.Contains(r.header.Get("Content-Disposition"), `attachment; filename="bounties-20261112-`) {
		t.Fatalf("export: %d %v", r.code, r.header)
	}
	exported := r.body
	if back, err := bounty.Parse([]byte(exported)); err != nil || len(back) != 3 || back[0].Code != "COMBAT-1" || back[2].Code != "EFFET-1" {
		t.Fatalf("unreadable export: %v\n%s", err, exported)
	}
	if e.audits("bounties.export") != 1 {
		t.Error("export not logged")
	}
	r = b.upload("/bounties/import", "/bounties/import", nil, []byte(exported))
	checkPage(t, "re-imported export", r, http.StatusOK, "0 created, 0 replaced, 3 unchanged", "Nothing to write")
	refuse(t, "re-imported export", r, `action="/bounties/import/apply"`)

	// The import page.
	checkPage(t, "/bounties/import", b.get("/bounties/import?new=1"), http.StatusOK, "Import bounties", `enctype="multipart/form-data"`, `name="file"`,
		`name="text"`, `name="replace"`, "See what would change")

	// Rejection: nothing written, each reason stated, the pasted text kept.
	states := e.codes()
	for name, c := range map[string]struct{ text, msg string }{
		"empty":          {"", "Choose a file"},
		"pas du JSON":    {"bounties", "Unreadable JSON"},
		"autre format":   {`{"format":"bf-web-export","version":1,"bounties":[]}`, "bf-bounties"},
		"invalid bounty": {`{"format":"bf-bounties","version":1,"bounties":[{"code":"A-1","category":"nope","state":"wanted","priority":"high","en":{"title":"x"}}]}`, "Bounty 1 (A-1): Unknown category"},
	} {
		r := b.upload("/bounties/import", "/bounties/import", map[string]string{"text": c.text}, nil)
		checkPage(t, name, r, http.StatusUnprocessableEntity, "Import rejected: nothing was written", c.msg)
	}
	if e.codes() != states || e.audits("bounties.import") != 0 {
		t.Fatal("a rejected import wrote")
	}

	// The check: the plan, without writing.
	r = b.upload("/bounties/import", "/bounties/import", map[string]string{"text": sampleImport}, nil)
	checkPage(t, "check", r, http.StatusOK, "What the import would do", "1 created, 1 replaced, 1 unchanged, 1 kept outside the document; the page order changes",
		"Bounties missing from the document are kept", "COMBAT-2", "Second, now found", "replaced", "TABLE-1", "created", "EFFET-1", "kept", "unchanged",
		`action="/bounties/import/apply"`, `name="token" value="`)
	if e.codes() != states || e.audits("bounties.import", "bounties.update") != 0 {
		t.Fatal("the check wrote")
	}
	token := regexp.MustCompile(`name="token" value="([0-9a-f]{32})"`).FindStringSubmatch(r.body)
	if token == nil {
		t.Fatal("no import token")
	}
	// The checked import waits: the page finds it again (return from re-entering the password).
	checkPage(t, "pending import", b.get("/bounties/import"), http.StatusOK, "What the import would do", `value="`+token[1]+`"`)

	// The application: sensitive mode.
	e.clock.add(11 * time.Minute)
	r = b.post("/bounties/import", "/bounties/import/apply", url.Values{"token": {token[1]}})
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Fatalf("sensitive mode: %d %s", r.code, r.loc)
	}
	if e.codes() != states {
		t.Fatal("the import wrote before the re-authentication")
	}
	if r := b.post("/reauth", "/reauth", url.Values{"password": {ownerPassword}, "next": {"/bounties/import"}}); r.code != http.StatusSeeOther {
		t.Fatalf("re-authentication: %d", r.code)
	}
	// Another account's token is worth nothing.
	other := e.account("gestion", adminauth.RoleEditor)
	if r := other.post("/bounties/import", "/bounties/import/apply", url.Values{"token": {token[1]}}); r.code != http.StatusGone {
		t.Fatalf("token of another account: %d", r.code)
	}
	r = b.post("/bounties/import", "/bounties/import/apply", url.Values{"token": {token[1]}})
	if r.code != http.StatusSeeOther || r.loc != "/bounties?done=import" {
		t.Fatalf("apply: %d %s\n%s", r.code, r.loc, r.body)
	}
	if e.codes() != "COMBAT-2:found COMBAT-1:wanted EFFET-1:wanted TABLE-1:partial" {
		t.Fatalf("after the import: %s", e.codes())
	}
	if e.audits("bounties.import") != 1 || e.audits("bounties.update") != 1 || e.audits("bounties.create") != 4 {
		t.Fatalf("log of the import: %d import, %d edit, %d creation", e.audits("bounties.import"), e.audits("bounties.update"), e.audits("bounties.create"))
	}
	if a := e.lastAudit("bounties.import"); !strings.Contains(i18n.Decode("en", a.String("summary")), "import of 3 bounties (merge") || !strings.Contains(a.String("after_json"), `"created":["TABLE-1"]`) {
		t.Errorf("audit of the import: %s %s", a.String("summary"), a.String("after_json"))
	}
	body, _ := e.public("/bounty")
	if !strings.Contains(body, `id="table-1"`) || !strings.Contains(body, "Second, now found") || strings.Index(body, `id="combat-2"`) > strings.Index(body, `id="combat-1"`) {
		t.Fatal("the site does not serve the imported list")
	}
	// The token is used only once.
	if r := b.post("/bounties/import", "/bounties/import/apply", url.Values{"token": {token[1]}}); r.code != http.StatusGone {
		t.Fatalf("replayed token: %d", r.code)
	}
	checkPage(t, "no pending import any more", b.get("/bounties/import"), http.StatusOK, `enctype="multipart/form-data"`)

	// The replacement, by a file: the bounties missing from the document are deleted.
	r = b.upload("/bounties/import", "/bounties/import", map[string]string{"replace": "1"}, []byte(sampleImport))
	checkPage(t, "replacement", r, http.StatusOK, "0 created, 0 replaced, 3 unchanged, 1 deleted", "are <strong>deleted</strong>", "deleted")
	token = regexp.MustCompile(`name="token" value="([0-9a-f]{32})"`).FindStringSubmatch(r.body)
	if r := b.post("/bounties/import", "/bounties/import/apply", url.Values{"token": {token[1]}}); r.loc != "/bounties?done=import" {
		t.Fatalf("replacement: %d %s", r.code, r.loc)
	}
	if e.codes() != "COMBAT-2:found COMBAT-1:wanted TABLE-1:partial" || e.audits("bounties.delete") != 1 {
		t.Fatalf("after the replacement: %s", e.codes())
	}
	// A document too large: rejected before it is read.
	big := bytes.Repeat([]byte("x"), bounty.MaxImport+128<<10)
	if r := b.upload("/bounties/import", "/bounties/import", nil, big); r.code != http.StatusRequestEntityTooLarge && r.code != http.StatusForbidden {
		t.Errorf("document too large: %d", r.code)
	}
}

// TestNoDBAndSiteOff checks that without a database nothing is written; with the public site
// disabled, the bounties are written all the same.
func TestNoDBAndSiteOff(t *testing.T) {
	e := newEnv(t, options{noDB: true})
	b := e.owner()
	r := b.get("/bounties")
	checkPage(t, "without a database", r, http.StatusOK, "No database", "No bounties")
	refuse(t, "without a database", r, `href="/bounties/new"`)
	if r := b.post("/bounties", "/bounties/new", form("COMBAT-1", "battles", "wanted")); r.code != http.StatusConflict {
		t.Errorf("without a database: creation %d", r.code)
	}
	if r := b.get("/bounties/import"); r.code != http.StatusConflict {
		t.Errorf("without a database: import %d", r.code)
	}

	off := newEnv(t, options{off: true})
	bo := off.owner()
	if r := bo.post("/bounties/new", "/bounties/new", form("COMBAT-1", "battles", "wanted")); r.code != http.StatusSeeOther {
		t.Fatalf("site off: creation %d", r.code)
	}
	checkPage(t, "site off", bo.get("/bounties"), http.StatusOK, "COMBAT-1", "the public site itself is off", "BF_WEB_PUBLIC")
}

// TestTooManyLinks: the "twelve links at most" rejection shows under the first link address
// (link-url-1); it was tied to a former field id, "lien-adresse-1", and showed nowhere.
func TestTooManyLinks(t *testing.T) {
	e := newEnv(t, options{})
	b := e.owner()
	f := form("COMBAT-9", "battles", "wanted")
	f["link-label"], f["link-url"] = nil, nil
	for i := 0; i < 13; i++ {
		f.Add("link-label", "repo")
		f.Add("link-url", "https://example.org/dumps")
	}
	r := b.post("/bounties/new", "/bounties/new", f)
	checkPage(t, "13 links", r, http.StatusUnprocessableEntity, `<p class="field-error" id="link-url-1-err">`, "Twelve links at most.")
}

// TestModels checks a bounty started from a model or from another one, its number given by the
// server, and what the page says is missing.
func TestModels(t *testing.T) {
	e := newEnv(t, options{})
	b := e.owner()
	r := b.get("/bounties/new?model=battle")
	checkPage(t, "model", r, http.StatusOK, `value="BATTLE-1"`, `value="Battles of [quest]"`, `lang="fr"`, "Replace the words between brackets",
		`<option value="high" selected>high</option>`, "A battle to rebuild")
	if n := strings.Count(r.body, "btn btn-gold"); n != 1 {
		t.Errorf("%d gold buttons", n)
	}
	f := form("", "battles", "wanted")
	if r := b.post("/bounties/new", "/bounties/new", f); r.code != http.StatusSeeOther || e.codes() != "BATTLE-1:wanted" {
		t.Fatalf("number given by the server: %d %s", r.code, e.codes())
	}
	checkPage(t, "copy", b.get("/bounties/new?from=1"), http.StatusOK, `value="BATTLE-2"`, `value="Battles of"`)
	for name, want := range map[string]string{"units": "UNIT-1", "battles": "BATTLE-2", "other": "FIND-1"} {
		if got := suggestCode(name, e.notices()); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}
