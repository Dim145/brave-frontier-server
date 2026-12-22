package workshop

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	core "bfserver/internal/workshop"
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

func pngOf(t *testing.T, w, h int, c uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = c
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// noGame: newEnv gives a workshop without any table or file of the game.
var noGame bool

type env struct {
	t     *testing.T
	srv   *httptest.Server
	auth  *adminauth.Service
	db    *db.DB
	root  string
	pw    string
	clock atomic.Int64
}

// newEnv sets up event_token_mst from the image (1 and 8112), the icons of token 8112, an
// empty overlay, the workshop and the module behind the admin.
func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvWith(t, nil)
}

// newEnvWith is newEnv, plus the modules that extra adds next to the workshop (the Search
// module of the selectors, selecteurs_test.go).
func newEnvWith(t *testing.T, extra func(eng *web.Engine, svc *core.Service) []webadmin.Module) *env {
	t.Helper()
	return newEnvGen(t, extra, nil)
}

// newEnvGen is newEnvWith with the image generation's hook (nil: off).
func newEnvGen(t *testing.T, extra func(eng *web.Engine, svc *core.Service) []webadmin.Module, hook Generation) *env {
	t.Helper()
	e := &env{t: t, db: testDB(t)}
	e.clock.Store(1_800_000_000)
	now := func() time.Time { return time.Unix(e.clock.Load(), 0) }
	e.auth = adminauth.New(adminauth.Options{DB: e.db, Iterations: func() uint32 { return 1000 }, Now: now, Log: quiet,
		Sleep: func(context.Context, time.Duration) {}})
	_, gen, err := e.auth.EnsureDefaultAdmin(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	e.pw = gen
	eng, err := web.New(web.Options{Log: quiet, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	e.root = filepath.Join(dir, "balance")
	game := filepath.Join(dir, "game")
	if noGame { // nodata_test.go: neither tables nor files
		ov := overlay.New(overlay.Config{Root: e.root, MstRoot: filepath.Join(dir, "none"), ArchiveRoot: filepath.Join(dir, "archive"),
			DB: e.db, Log: quiet, Now: now, Restart: func() error { return nil }})
		return e.serve(eng, core.New(core.Config{DB: e.db, Overlay: ov, GameRoots: []string{game}, Log: quiet, Now: now}), extra, hook)
	}
	writeFile(t, filepath.Join(dir, "mst", "event_token_mst.json"),
		[]byte(`{"l234vdKs":[{"Slkc395l":"1","s35idar9":"ET 0001"},{"Slkc395l":"8112","s35idar9":"Rift Memorial"}]}`))
	writeFile(t, filepath.Join(game, "content", "mytown_top", "event_token_8112_item_icon.png"), pngOf(t, 98, 98, 10))
	writeFile(t, filepath.Join(game, "content", "mytown_top", "event_token_8112_small_icon.png"), pngOf(t, 31, 40, 10))
	writeFile(t, filepath.Join(game, "content", "mytown_top", "event_token_8112_icon.png"), pngOf(t, 45, 62, 10))
	writeFile(t, filepath.Join(game, "content", "mytown_top", "event_exchange_8112_label1.png"), pngOf(t, 260, 156, 10))
	writeFile(t, filepath.Join(game, "content", "mytown_top", "event_exchange_8112_label2.png"), pngOf(t, 260, 156, 11))
	ov := overlay.New(overlay.Config{Root: e.root, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: e.db, Log: quiet, Now: now, Restart: func() error { return nil }})
	svc := core.New(core.Config{DB: e.db, Overlay: ov, GameRoots: []string{game}, Log: quiet, Now: now})
	return e.serve(eng, svc, extra, hook)
}

// serve mounts the module on the service svc.
func (e *env) serve(eng *web.Engine, svc *core.Service, extra func(eng *web.Engine, svc *core.Service) []webadmin.Module, hook Generation) *env {
	t := e.t
	t.Helper()
	mods := []webadmin.Module{Module(Config{Engine: eng, Service: func() *core.Service { return svc }, Log: quiet, Generation: hook})}
	if extra != nil {
		mods = append(mods, extra(eng, svc)...)
	}
	srv, err := webadmin.New(webadmin.Config{Auth: e.auth, Engine: eng, Log: quiet, Modules: mods})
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

func (e *env) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{e: e, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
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

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func (b *browser) csrf(from string) string {
	b.e.t.Helper()
	m := csrfRe.FindStringSubmatch(b.get(from).body)
	if m == nil {
		b.e.t.Fatalf("no CSRF token on %s", from)
	}
	return m[1]
}

func (b *browser) post(from, path string, form url.Values) resp {
	b.e.t.Helper()
	form.Set("csrf", b.csrf(from))
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.send(req)
}

// upload sends a multipart form with the file data under the "file" field.
func (b *browser) upload(from, path string, fields map[string]string, data []byte) resp {
	b.e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("csrf", b.csrf(from))
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	if data != nil {
		w, _ := mw.CreateFormFile("file", "icon.png")
		_, _ = w.Write(data)
	}
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return b.send(req)
}

func (e *env) login(login, pw, next string) *browser {
	e.t.Helper()
	b := e.browser()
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

var scriptRe = regexp.MustCompile(`<script[^>]*>`)

// checkPage checks for 200, no inline style or script, and the expected texts.
func checkPage(t *testing.T, path string, r resp, want ...string) {
	t.Helper()
	if r.code != http.StatusOK {
		t.Fatalf("%s: %d\n%s", path, r.code, r.body)
	}
	if strings.Contains(r.body, " style=") {
		t.Errorf("%s: inline style", path)
	}
	for _, s := range scriptRe.FindAllString(r.body, -1) {
		if !strings.Contains(s, "src=") {
			t.Errorf("%s: inline script %s", path, s)
		}
	}
	for _, w := range want {
		if !strings.Contains(r.body, w) {
			t.Errorf("%s: %q missing", path, w)
		}
	}
}

var planRe = regexp.MustCompile(`name="plan" value="([0-9a-f]+)"`)

// TestFlow (batches AT1 and AT2) checks a token end to end in the admin: draft, upload
// rejected then accepted, copy of a game file, preview, publication (sensitive mode), link to
// the restart.
func TestFlow(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "/workshop", b.get("/workshop"), "What do you want to create?", "The creations", "No draft", `href="/workshop/new?kind=token"`)
	checkPage(t, "/workshop/new", b.get("/workshop/new?kind=token"), `name="id" value="9000"`, `data-pick="tokens"`,
		`name="template" value="8112"`, "Create the draft")

	r := b.post("/workshop/new?kind=token", "/workshop/new", url.Values{"workshop_kind": {"token"}, "id": {"8000"}, "template": {"8112"}, "name": {"X"}})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "ranges from 9000 to 9999") {
		t.Fatalf("id out of range: %d", r.code)
	}
	r = b.post("/workshop/new?kind=token", "/workshop/new", url.Values{"workshop_kind": {"token"}, "id": {"9000"}, "template": {"8112"}, "name": {"Web Token"}})
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/workshop/1?done=created") {
		t.Fatalf("creation: %d %s", r.code, r.loc)
	}
	checkPage(t, "/workshop/1", b.get("/workshop/1?done=created"), "Draft created", "files to provide", "content/mytown_top/event_token_9000_item_icon.png",
		"Copy from the game", `value="mytown_top/event_token_8112_small_icon.png"`, "Delete")

	// A rejected upload, then an accepted one; a copy from the game.
	r = b.upload("/workshop/1", "/workshop/1/file", map[string]string{"slot": "item_icon"}, []byte("not an image"))
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "File rejected") {
		t.Fatalf("rejected upload: %d", r.code)
	}
	icon := pngOf(t, 98, 98, 42)
	if r = b.upload("/workshop/1", "/workshop/1/file", map[string]string{"slot": "item_icon"}, icon); r.code != http.StatusSeeOther {
		t.Fatalf("upload: %d %s", r.code, r.body)
	}
	for slot, src := range map[string]string{"small_icon": "mytown_top/event_token_8112_small_icon.png", "icon": "mytown_top/event_token_8112_icon.png",
		"label1": "mytown_top/event_exchange_8112_label1.png", "label2": "mytown_top/event_exchange_8112_label2.png"} {
		if r = b.post("/workshop/1", "/workshop/1/copy", url.Values{"slot": {slot}, "source": {src}}); r.code != http.StatusSeeOther {
			t.Fatalf("copy of %s: %d %s", slot, r.code, r.body)
		}
	}
	if r = b.get("/workshop/1/file/item_icon"); r.code != http.StatusOK || r.h.Get("Content-Type") != "image/png" || r.body != string(icon) ||
		r.h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("preview: %d %v", r.code, r.h)
	}
	checkPage(t, "/workshop/1", b.get("/workshop/1"), "ready to publish", "copy:mytown_top/event_token_8112_small_icon.png")

	// Saving follows the revision; a stale revision is a conflict.
	r = b.post("/workshop/1", "/workshop/1", url.Values{"revision": {"1"}, "id": {"9000"}, "template": {"8112"}, "name": {"Web Token 2"}})
	if r.code != http.StatusSeeOther || !strings.Contains(r.loc, "done=saved") {
		t.Fatalf("save: %d %s", r.code, r.loc)
	}
	if r = b.post("/workshop/1", "/workshop/1", url.Values{"revision": {"1"}, "id": {"9000"}, "template": {"8112"}, "name": {"Autre"}}); r.code != http.StatusConflict {
		t.Fatalf("stale revision: %d", r.code)
	}

	// The preview, then the publication; a plan from another preview is rejected.
	p := b.get("/workshop/publish")
	checkPage(t, "/workshop/publish", p, "Web Token 2", "Publishing adds to the game", "content/mytown_top/event_token_9000_item_icon.png", "server/mst/event_token_mst.json",
		"None: these contents go through tables that the server sends")
	m := planRe.FindStringSubmatch(p.body)
	if m == nil {
		t.Fatal("no plan on the preview")
	}
	if r = b.post("/workshop/publish", "/workshop/publish", url.Values{"plan": {"0000"}}); r.code != http.StatusConflict || !strings.Contains(r.body, "has changed since the preview") {
		t.Fatalf("stale plan: %d", r.code)
	}
	r = b.post("/workshop/publish", "/workshop/publish", url.Values{"plan": {m[1]}})
	if r.code != http.StatusSeeOther || r.loc != "/workshop/published/1" {
		t.Fatalf("publication: %d %s %s", r.code, r.loc, r.body)
	}
	if r = b.get("/workshop?published=1"); r.loc != "/workshop/published/1" { // the address of before
		t.Fatalf("old address: %d %s", r.code, r.loc)
	}
	checkPage(t, "/workshop/published/1", b.get("/workshop/published/1"), "Publication no. 1 is done", `href="/restart"`, "And now?", "Web Token 2",
		`href="/news/announce?title=Web`, "How many players hold it: unknown")
	checkPage(t, "/workshop?tab=published", b.get("/workshop?tab=published"), "Published (1)", "Web Token 2", `href="/workshop/published/1"`)
	if r = b.get("/workshop/published/7"); r.code != http.StatusNotFound {
		t.Fatalf("unknown publication: %d", r.code)
	}
	if got, err := os.ReadFile(filepath.Join(core.ContentRoot(e.root), "content", "mytown_top", "event_token_9000_item_icon.png")); err != nil || !bytes.Equal(got, icon) {
		t.Fatalf("published icon: %v", err)
	}
	checkPage(t, "/workshop/1", b.get("/workshop/1"), "publication no. 1", "not withdrawn")
	if strings.Contains(b.get("/workshop/1").body, "/workshop/1/delete") {
		t.Fatal("a published content offers deletion")
	}
	if r = b.get("/workshop/publish"); !strings.Contains(r.body, "Nothing to publish") {
		t.Fatal("nothing should have been waiting for publication")
	}
}

// TestRights (batches AT1 and AT2) checks the rights: view to read; contenus.ecrire for
// drafts and uploads; import and sensitive mode to publish.
func TestRights(t *testing.T) {
	e := newEnv(t)
	owner := e.owner()
	if r := owner.post("/workshop/new?kind=token", "/workshop/new", url.Values{"workshop_kind": {"token"}, "id": {"9000"}, "template": {"8112"}, "name": {"J"}}); r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d", r.code)
	}
	v := e.viewer()
	checkPage(t, "/workshop", v.get("/workshop"), "In progress (1)", "of 6")
	checkPage(t, "/workshop/1", v.get("/workshop/1"), `<span class="mono">9000</span>`, "Before publishing")
	if strings.Contains(v.get("/workshop").body, `href="/workshop/new?kind=token"`) {
		t.Error("the viewer is offered a draft")
	}
	for _, p := range []string{"/workshop/new?kind=token", "/workshop/unit/new", "/workshop/publish"} {
		if r := v.get(p); r.code != http.StatusForbidden {
			t.Errorf("GET %s by the viewer: %d", p, r.code)
		}
	}
	for _, p := range []string{"/workshop/new", "/workshop/unit/new", "/workshop/1/step/identity", "/workshop/1", "/workshop/1/delete", "/workshop/1/copy", "/workshop/publish"} {
		if r := v.post("/workshop", p, url.Values{"revision": {"1"}}); r.code != http.StatusForbidden {
			t.Errorf("POST %s by the viewer: %d", p, r.code)
		}
	}
	if r := v.upload("/workshop", "/workshop/1/file", map[string]string{"slot": "item_icon"}, pngOf(t, 98, 98, 1)); r.code != http.StatusForbidden {
		t.Errorf("upload by the viewer: %d", r.code)
	}
	// Publish: sensitive mode. Eleven minutes after login, the password is asked again.
	csrf := owner.csrf("/workshop/publish")
	e.clock.Add(11 * 60)
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/workshop/publish", strings.NewReader(url.Values{"csrf": {csrf}, "plan": {"x"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if r := owner.send(req); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Fatalf("publication outside sensitive mode: %d %s", r.code, r.loc)
	}
	// Deleting a never-published draft: free.
	if r := owner.post("/workshop/1", "/workshop/1/delete", url.Values{"revision": {"1"}}); r.code != http.StatusSeeOther || r.loc != "/workshop?done=deleted" {
		t.Fatalf("deletion: %d %s", r.code, r.loc)
	}
}
