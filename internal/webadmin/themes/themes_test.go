package themes

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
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
	core "bfserver/internal/themes"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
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

func jpegOf(t testing.TB, w, h int, c uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y += 8 {
		for x := 0; x < w; x += 8 {
			img.Set(x, y, color.RGBA{c, 0, 0, 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func pngOf(t testing.TB, w, h int, c uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.NRGBA{c, c, c, 255})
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

// testPlist is a sprite sheet layout with two buttons, one of them rotated.
const testPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple Computer//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
    <dict>
        <key>frames</key>
        <dict>
            <key>btn_home_01.png</key>
            <dict>
                <key>frame</key><string>{{111,2},{107,104}}</string>
                <key>offset</key><string>{0,0}</string>
                <key>rotated</key><false/>
                <key>sourceColorRect</key><string>{{2,2},{107,104}}</string>
                <key>sourceSize</key><string>{111,108}</string>
            </dict>
            <key>btn_village_01.png</key>
            <dict>
                <key>frame</key><string>{{2,216},{106,104}}</string>
                <key>offset</key><string>{0,0}</string>
                <key>rotated</key><true/>
                <key>sourceColorRect</key><string>{{2,2},{106,104}}</string>
                <key>sourceSize</key><string>{110,108}</string>
            </dict>
        </dict>
        <key>metadata</key>
        <dict><key>format</key><integer>2</integer></dict>
    </dict>
</plist>`

type env struct {
	t      *testing.T
	srv    *httptest.Server
	auth   *adminauth.Service
	db     *db.DB
	svc    *core.Service
	pw     string
	clock  atomic.Int64
	game   map[string][]byte
	assets string // the root of the game files
}

// newEnv sets up a "game" (table F_RELOAD_FILE_MST of the dump with two rows, original files
// and archive theme Noël 2016, title backgrounds, footer frame layout), the themes service on
// a temporary SQLite database, on 2026-12-10 at noon (UTC), and the module behind the admin.
func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, db: testDB(t), game: map[string][]byte{}}
	e.clock.Store(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC).Unix())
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
	assets, mst, balance := t.TempDir(), t.TempDir(), t.TempDir()
	e.assets = assets
	writeFile(t, filepath.Join(mst, "version_info_mst.json"),
		[]byte(`{"KeC10fuL":[{"moWQ30GH":"F_RELOAD_FILE_MST","e3QNsuZ8":"RELOAD FILE","d2RFtP8T":"779","H6k1LIxC":"1","5kbnkTp0":"2"}]}`))
	rows := []json.RawMessage{json.RawMessage(`{"92VHUDEC":"3133","6qjD4Jdh":"a.png"}`), json.RawMessage(`{"92VHUDEC":"3134","6qjD4Jdh":"b.png"}`)}
	writeFile(t, filepath.Join(assets, "mst", "Ver779_kpN3M6tK.dat"), forge.EncodeClientPart(rows, "1U9ouXzP"))
	for rel, data := range map[string][]byte{
		"common/base.jpg":                         jpegOf(t, 640, 1136, 1),
		"common/base2.jpg":                        jpegOf(t, 640, 1136, 2),
		"footer/footer_btn.png":                   pngOf(t, 512, 872, 3),
		"footer/footer_btn.plist":                 []byte(testPlist),
		"home/character_frame.png":                pngOf(t, 644, 354, 4),
		"_Holiday2016/common/base.jpg":            jpegOf(t, 640, 1136, 200),
		"_Holiday2016/footer/footer_btn.png":      pngOf(t, 512, 872, 9),
		"_Holiday2016/home/character_frame.png":   pngOf(t, 644, 383, 10),
		"_Holiday2016/home/home_new_btn_box1.png": pngOf(t, 100, 80, 11),
		"_Holiday2016/home/home_new_btn_box2.png": pngOf(t, 100, 80, 12),
		"wallpaper/xmas_title_zeruiah.jpg":        jpegOf(t, 640, 1136, 50),
		"wallpaper/title_logo20151028.jpg":        jpegOf(t, 640, 1136, 60),
	} {
		writeFile(t, filepath.Join(assets, "content", filepath.FromSlash(rel)), data)
		e.game[rel] = data
	}
	find := func(rel string) (string, bool) {
		p := filepath.Join(assets, "content", filepath.FromSlash(rel))
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p, true
		}
		return "", false
	}
	e.svc, err = core.New(ctx, core.Config{DB: e.db, BalanceRoot: balance, AssetRoots: []string{assets}, MstRoot: mst, Find: find,
		Log: quiet, Now: now, Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	mod := Module(Config{Engine: eng, DB: e.db, Service: func() *core.Service { return e.svc }, Wallpaper: "/wallpaper/title_logo20151028.jpg",
		GameHas: func(rel string) bool { _, ok := find(rel); return ok }, Log: quiet})
	srv, err := webadmin.New(webadmin.Config{Auth: e.auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{mod}})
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

// upload sends a multipart form with data under the field field.
func (b *browser) upload(from, path string, fields map[string]string, field string, data []byte) resp {
	b.e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("csrf", b.csrf(from))
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	if data != nil {
		w, _ := mw.CreateFormFile(field, "file")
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

var scriptRe = regexp.MustCompile(`<script[^>]*>`)

// checkPage checks 200, no inline style or script, the expected texts.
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
			t.Errorf("%s: %q absent", path, w)
		}
	}
}

var revRe = regexp.MustCompile(`name="revision" value="(\d+)"`)

func revision(t *testing.T, body string) string {
	t.Helper()
	m := revRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("no revision on the page")
	}
	return m[1]
}

// themeForm is a complete theme form, date window.
func themeFormValues(rev, name string) url.Values {
	return url.Values{"revision": {rev}, "name": {name}, "description": {"Test"}, "priority": {"5"}, "active": {"1"},
		"rule": {"window"}, "window_start": {"2026-12-01T00:00"}, "window_end": {"2026-12-31T23:59"}}
}

// TestPagesAndForm (batch T2): the home page without a theme, the new form, a creation rejected
// then accepted, the edit, the stale revision.
func TestPagesAndForm(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "/themes", b.get("/themes"), "Seasonal themes", "Two launches per switch", "second launch",
		"no switch has ever happened", "Christmas 2016", `name="key" value="christmas2016"`, "Force a reload",
		"No window in the coming twelve months", "No switch", `href="/themes/new"`)
	checkPage(t, "/themes/new", b.get("/themes/new"), "New theme", `name="window_start"`, `name="yearly_start"`,
		`name="condition"`, "Create the theme")

	// Rejection by the service, shown under its field.
	r := b.post("/themes/new", "/themes/new", url.Values{"name": {""}, "rule": {"window"}})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Give the theme a name.") || !strings.Contains(r.body, `href="#f-name"`) {
		t.Fatalf("empty name: %d", r.code)
	}
	r = b.post("/themes/new", "/themes/new", url.Values{"name": {"X"}, "rule": {"window"}, "window_start": {"2026-12-31T00:00"}, "window_end": {"2026-12-01T00:00"}})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "The end must come after the start.") || !strings.Contains(r.body, `href="#f-window_end"`) {
		t.Fatalf("end before the start: %d", r.code)
	}
	r = b.post("/themes/new", "/themes/new", url.Values{"name": {"X"}, "rule": {"manual"}, "priority": {"lots"}})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "The priority is a whole number") {
		t.Fatalf("priority: %d", r.code)
	}
	r = b.post("/themes/new", "/themes/new", themeFormValues("", "Snow"))
	if r.code != http.StatusSeeOther || r.loc != "/themes/1?done=created" {
		t.Fatalf("creation: %d %s\n%s", r.code, r.loc, r.body)
	}
	p := b.get("/themes/1?done=created")
	checkPage(t, "/themes/1", p, "Theme created", `value="2026-12-01T00:00"`, "Menu background", "Footer", "Title screen background",
		`data-pick="images:common" data-pick-path="folder"`, `data-pick="images:wallpaper"`, `<option value="_Holiday2016/common/base.jpg">`,
		`src="/themes/game/file/background"`, "btn_village_01.png", "turned a quarter turn", `src="/themes/1/preview?small=1"`,
		"approximate", `href="/themes/1/export"`, `action="/themes/1/delete"`)
	rev := revision(t, p.body)

	// Edit, then the same revision: conflict, nothing written.
	r = b.post("/themes/1", "/themes/1", themeFormValues(rev, "Snow 2"))
	if r.code != http.StatusSeeOther || r.loc != "/themes/1?done=saved" {
		t.Fatalf("save: %d %s\n%s", r.code, r.loc, r.body)
	}
	r = b.post("/themes/1", "/themes/1", themeFormValues(rev, "Snow 3"))
	if r.code != http.StatusConflict || !strings.Contains(r.body, "Conflict") || !strings.Contains(r.body, "Snow 2") {
		t.Fatalf("stale revision: %d", r.code)
	}
	if th, _ := e.svc.Get(ctx, 1); th.Name != "Snow 2" {
		t.Fatalf("name after the conflict: %q", th.Name)
	}
	// Every year; the list says so in French and the timeline places it.
	p = b.get("/themes/1")
	r = b.post("/themes/1", "/themes/1", url.Values{"revision": {revision(t, p.body)}, "name": {"Snow 2"}, "rule": {"yearly"},
		"yearly_start": {"12-20 00:00"}, "yearly_end": {"01-05 23:59"}, "active": {"1"}})
	if r.code != http.StatusSeeOther {
		t.Fatalf("yearly rule: %d\n%s", r.code, r.body)
	}
	checkPage(t, "/themes/1", b.get("/themes/1"), "every year, from 20 December at 00:00 to 5 January at 23:59")
	checkPage(t, "/themes", b.get("/themes"), "Twelve-month timeline",
		`class="rate-bar"`, "upcoming", "Changes nothing yet: no picture.", "To fix")
}

// TestFiles (batch T3): upload rejected then accepted, game file, warning, images served
// (theme and origin), composed preview, removal.
func TestFiles(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	if r := b.post("/themes/new", "/themes/new", url.Values{"name": {"Test"}, "rule": {"manual"}}); r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d", r.code)
	}
	// Rejected: a background with the wrong dimensions, a PNG for a JPEG, nothing.
	r := b.upload("/themes/1", "/themes/1/file", map[string]string{"slot": "background"}, "file", jpegOf(t, 100, 100, 1))
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "File rejected (menu background)") || !strings.Contains(r.body, "requires 640 × 1136") {
		t.Fatalf("dimensions: %d\n%s", r.code, r.body)
	}
	if r = b.upload("/themes/1", "/themes/1/file", map[string]string{"slot": "background"}, "file", pngOf(t, 640, 1136, 1)); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "expects a JPEG image") {
		t.Fatalf("type: %d", r.code)
	}
	if r = b.upload("/themes/1", "/themes/1/file", map[string]string{"slot": "background"}, "file", nil); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Choose a file") {
		t.Fatalf("no file: %d", r.code)
	}
	// Accepted.
	background := jpegOf(t, 640, 1136, 77)
	r = b.upload("/themes/1", "/themes/1/file", map[string]string{"slot": "background"}, "file", background)
	if r.code != http.StatusSeeOther || r.loc != "/themes/1?done=file&slot=background#slot-background" {
		t.Fatalf("upload: %d %s\n%s", r.code, r.loc, r.body)
	}
	if r = b.get("/themes/1/file/background"); r.code != http.StatusOK || r.h.Get("Content-Type") != "image/jpeg" || r.body != string(background) ||
		r.h.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("file of the theme: %d %v", r.code, r.h)
	}
	etag := r.h.Get("ETag")
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/themes/1/file/background", nil)
	req.Header.Set("If-None-Match", etag)
	if r = b.send(req); r.code != http.StatusNotModified {
		t.Fatalf("revalidation: %d", r.code)
	}
	if r = b.get("/themes/game/file/background"); r.code != http.StatusOK || r.h.Get("Content-Type") != "image/jpeg" || r.body != string(e.game["common/base.jpg"]) {
		t.Fatalf("original file: %d", r.code)
	}
	if r = b.get("/themes/game/file/footer"); r.code != http.StatusOK || r.h.Get("Content-Type") != "image/png" {
		t.Fatalf("original sprite sheet: %d", r.code)
	}
	if r = b.get("/themes/game/file/title"); r.code != http.StatusOK || r.body != string(e.game["wallpaper/title_logo20151028.jpg"]) {
		t.Fatalf("original title background: %d", r.code)
	}
	for _, p := range []string{"/themes/1/file/footer", "/themes/1/file/inconnu", "/themes/9/file/background", "/themes/game/file/inconnu",
		"/themes/game/file/..%2Fmst"} {
		if r = b.get(p); r.code != http.StatusNotFound {
			t.Errorf("%s: %d", p, r.code)
		}
	}
	// A frame taller than the game's: accepted, with the service's warning.
	if r = b.post("/themes/1", "/themes/1/game", url.Values{"slot": {"squad_frame"}, "path": {"_Holiday2016/home/character_frame.png"}}); r.code != http.StatusSeeOther {
		t.Fatalf("game file: %d %s", r.code, r.body)
	}
	checkPage(t, "/themes/1", b.get("/themes/1?done=file&slot=squad_frame"), "File saved",
		"The image is 644 × 383, the game&#39;s 644 × 354: check its place on the emulator.", "from the game: content/_Holiday2016/home/character_frame.png")
	if _, _, w, err := core.CheckImage("squad_frame", e.game["_Holiday2016/home/character_frame.png"]); err != nil ||
		w.IsZero() || w.In("en") != warningFor(core.Slots[3], core.File{Source: core.SourceGame, Ref: "x", W: 644, H: 383}) {
		t.Errorf("warning different from the service's: %q", w)
	}
	// A missing game file, or outside content/.
	if r = b.post("/themes/1", "/themes/1/game", url.Values{"slot": {"footer"}, "path": {"footer/absent.png"}}); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Game file not found") {
		t.Fatalf("missing file: %d", r.code)
	}
	if r = b.post("/themes/1", "/themes/1/game", url.Values{"slot": {"footer"}, "path": {"../mst/x"}}); r.code != http.StatusUnprocessableEntity {
		t.Fatalf("path outside the content: %d", r.code)
	}
	if r = b.post("/themes/1", "/themes/1/game", url.Values{"slot": {"footer"}, "path": {"_Holiday2016/footer/footer_btn.png"}}); r.code != http.StatusSeeOther {
		t.Fatalf("game sprite sheet: %d", r.code)
	}
	checkPage(t, "/themes/1", b.get("/themes/1"), "Sprite sheet of the theme", `href="/themes/1/file/footer"`, `<title>btn_home_01.png</title>`)
	// Title background: an uploaded JPEG.
	if r = b.upload("/themes/1", "/themes/1/file", map[string]string{"slot": "title"}, "file", jpegOf(t, 640, 1136, 90)); r.code != http.StatusSeeOther {
		t.Fatalf("title background: %d\n%s", r.code, r.body)
	}
	// The composed preview: a 640 × 1136 JPEG.
	r = b.get("/themes/1/preview")
	if r.code != http.StatusOK || r.h.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("preview: %d %v", r.code, r.h)
	}
	if cfg, err := jpeg.DecodeConfig(strings.NewReader(r.body)); err != nil || cfg.Width != 640 || cfg.Height != 1136 {
		t.Fatalf("preview: %v %+v", err, cfg)
	}
	// The list shows the home screen with the theme, and says what it changes.
	checkPage(t, "/themes", b.get("/themes"), `src="/themes/1/preview?small=1"`, "the home background")
	// Removal.
	if r = b.post("/themes/1", "/themes/1/remove", url.Values{"slot": {"background"}}); r.code != http.StatusSeeOther || !strings.Contains(r.loc, "done=removed") {
		t.Fatalf("removal: %d %s", r.code, r.loc)
	}
	if r = b.get("/themes/1/file/background"); r.code != http.StatusNotFound {
		t.Fatalf("removed file still served: %d", r.code)
	}
	if r = b.post("/themes/1", "/themes/1/remove", url.Values{"slot": {"unknown"}}); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Unknown slot") {
		t.Fatalf("unknown slot: %d", r.code)
	}
}

var switchRe = regexp.MustCompile(`<td data-label="Id" class="num mono">(\d+)</td>`)

// TestPresetSwitchesExport (batches T2 and T3): an archive theme, the manual switch, the
// calendar, the log, the forced reload, export and import, deletion.
func TestPresetSwitchesExport(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	r := b.post("/themes", "/themes/preset", url.Values{"key": {"christmas2016"}})
	if r.code != http.StatusSeeOther || r.loc != "/themes/1?done=preset" {
		t.Fatalf("preset: %d %s\n%s", r.code, r.loc, r.body)
	}
	if r = b.post("/themes", "/themes/preset", url.Values{"key": {"unknown"}}); r.code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown preset: %d", r.code)
	}
	checkPage(t, "/themes/1", b.get("/themes/1?done=preset"), "Christmas 2016", "disabled", "review it",
		"from the game: content/_Holiday2016/common/base.jpg", "from the game: content/wallpaper/xmas_title_zeruiah.jpg")
	// Disabled: nothing served, even in December.
	checkPage(t, "/themes", b.get("/themes"), "no switch has ever happened", "Already created", "Christmas 2016</a>")

	// Manual switch: the theme, until a past date: rejected; until further notice.
	r = b.post("/themes", "/themes/switch", url.Values{"mode": {"theme"}, "theme": {"1"}, "until": {"2026-12-01T00:00"}})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "must come after now") {
		t.Fatalf("past end: %d", r.code)
	}
	r = b.post("/themes", "/themes/switch", url.Values{"mode": {"theme"}, "theme": {"1"}})
	if r.code != http.StatusSeeOther || r.loc != "/themes?done=switch#state" {
		t.Fatalf("switch: %d %s\n%s", r.code, r.loc, r.body)
	}
	p := b.get("/themes?done=switch")
	checkPage(t, "/themes", p, "Done: players see it", "manual switch", "the theme &#34;Christmas 2016&#34; is served manually",
		"until further notice", "Menu background, Footer", "wallpaper/xmas_title_zeruiah.jpg", "admin")
	first := switchRe.FindStringSubmatch(p.body)
	if first == nil {
		t.Fatal("no switch in the log")
	}
	if sws, _ := e.svc.Switches(ctx, 5); len(sws) != 1 || sws[0].ThemeID != 1 || sws[0].Reason != core.ReasonManual || sws[0].ActorID == 0 {
		t.Fatalf("switches: %+v", sws)
	}

	// Enabled, the calendar wants it in December: handing control back to the calendar
	// changes nothing.
	tp := b.get("/themes/1")
	form := url.Values{"revision": {revision(t, tp.body)}, "name": {"Noël 2016"}, "rule": {"yearly"}, "yearly_start": {"12-01 00:00"},
		"yearly_end": {"12-31 23:59"}, "active": {"1"}, "priority": {"0"}}
	if r = b.post("/themes/1", "/themes/1", form); r.code != http.StatusSeeOther {
		t.Fatalf("activation: %d\n%s", r.code, r.body)
	}
	if r = b.post("/themes", "/themes/switch", url.Values{"mode": {"auto"}}); r.code != http.StatusSeeOther {
		t.Fatalf("calendar: %d", r.code)
	}
	p = b.get("/themes")
	checkPage(t, "/themes", p, "none: the calendar decides", "ongoing", `<tr class="current">`, "1 Jan 2027, 00:00")
	if sws, _ := e.svc.Switches(ctx, 5); len(sws) != 1 {
		t.Fatalf("one switch too many: %d", len(sws))
	}
	// Force a reload: a new switch, same theme.
	if r = b.post("/themes", "/themes/reload", url.Values{}); r.code != http.StatusSeeOther || r.loc != "/themes?done=reloaded#state" {
		t.Fatalf("reload: %d %s", r.code, r.loc)
	}
	checkPage(t, "/themes", b.get("/themes?done=reloaded"), "Reload recorded", "forced reload")
	if sws, _ := e.svc.Switches(ctx, 5); len(sws) != 2 || sws[0].Reason != core.ReasonReload || sws[0].ReloadID <= sws[1].ReloadID {
		t.Fatalf("reload: %+v", sws)
	}

	// Export, then import: a new theme, disabled, with the same files.
	r = b.get("/themes/1/export")
	if r.code != http.StatusOK || r.h.Get("Content-Type") != "application/zip" || !strings.Contains(r.h.Get("Content-Disposition"), "theme-1.zip") {
		t.Fatalf("export: %d %v", r.code, r.h)
	}
	zipBody := []byte(r.body)
	zr, err := zip.NewReader(bytes.NewReader(zipBody), int64(len(zipBody)))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	if !names["theme.json"] || !names["files/background.jpg"] || !names["files/footer.png"] || !names["files/title.jpg"] {
		t.Fatalf("zip: %v", names)
	}
	if r = b.upload("/themes", "/themes/import", nil, "zip", []byte("not a zip")); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Import rejected") {
		t.Fatalf("import rejected: %d", r.code)
	}
	if r = b.upload("/themes", "/themes/import", nil, "zip", zipBody); r.code != http.StatusSeeOther || r.loc != "/themes/2?done=import" {
		t.Fatalf("import: %d %s\n%s", r.code, r.loc, r.body)
	}
	if th, err := e.svc.Get(ctx, 2); err != nil || th.Enabled || th.Files["background"].Source != core.SourceUpload || th.Wallpaper.Empty() {
		t.Fatalf("imported theme: %+v %v", th, err)
	}
	checkPage(t, "/themes/2", b.get("/themes/2?done=import"), "Theme imported", "uploaded")

	// Deleting the served theme: a switch restores the original files.
	if r = b.post("/themes/1", "/themes/1/delete", url.Values{}); r.code != http.StatusSeeOther || r.loc != "/themes?done=deleted" {
		t.Fatalf("deletion: %d %s", r.code, r.loc)
	}
	sws, _ := e.svc.Switches(ctx, 5)
	if len(sws) != 3 || sws[0].ThemeID != 0 {
		t.Fatalf("after the deletion: %+v", sws)
	}
	checkPage(t, "/themes", b.get("/themes?done=deleted"), "Theme deleted", "no theme: original files", "Noël 2016 (deleted)")
	if r = b.get("/themes/1"); r.code != http.StatusNotFound {
		t.Fatalf("deleted theme: %d", r.code)
	}
}

// TestRights (batch T2): "view" to read, pages and images; contenus.ecrire to write; sensitive
// mode for the manual switch, the reload and the deletion.
func TestRights(t *testing.T) {
	e := newEnv(t)
	owner := e.owner()
	if r := owner.post("/themes", "/themes/preset", url.Values{"key": {"christmas2016"}}); r.code != http.StatusSeeOther {
		t.Fatalf("preset: %d", r.code)
	}
	v := e.account("viewer", adminauth.RoleViewer)
	page := v.get("/themes")
	checkPage(t, "/themes", page, "Seasonal themes", "Christmas 2016", "Switch log")
	for _, s := range []string{`action="/themes/switch"`, `action="/themes/reload"`, `href="/themes/new"`, `action="/themes/preset"`, `action="/themes/import"`} {
		if strings.Contains(page.body, s) {
			t.Errorf("the viewer sees %s", s)
		}
	}
	tp := v.get("/themes/1")
	checkPage(t, "/themes/1", tp, "Christmas 2016", "Files of the theme")
	for _, s := range []string{`action="/themes/1/file"`, `action="/themes/1/game"`, `action="/themes/1/delete"`, "Save"} {
		if strings.Contains(tp.body, s) {
			t.Errorf("the viewer sees %s", s)
		}
	}
	for _, p := range []string{"/themes/1/file/background", "/themes/game/file/background", "/themes/1/preview", "/themes/1/export"} {
		if r := v.get(p); r.code != http.StatusOK {
			t.Errorf("GET %s by the viewer: %d", p, r.code)
		}
	}
	if r := v.get("/themes/new"); r.code != http.StatusForbidden {
		t.Errorf("GET /themes/new by the viewer: %d", r.code)
	}
	for _, p := range []string{"/themes/new", "/themes/preset", "/themes/switch", "/themes/reload", "/themes/1", "/themes/1/game",
		"/themes/1/remove", "/themes/1/delete"} {
		if r := v.post("/themes", p, url.Values{"key": {"christmas2016"}, "mode": {"none"}, "slot": {"background"}}); r.code != http.StatusForbidden {
			t.Errorf("POST %s by the viewer: %d", p, r.code)
		}
	}
	if r := v.upload("/themes", "/themes/1/file", map[string]string{"slot": "background"}, "file", jpegOf(t, 640, 1136, 1)); r.code != http.StatusForbidden {
		t.Errorf("upload by the viewer: %d", r.code)
	}
	if r := v.upload("/themes", "/themes/import", nil, "zip", []byte("x")); r.code != http.StatusForbidden {
		t.Errorf("import by the viewer: %d", r.code)
	}

	// The editor writes, as for the other game contents.
	g := e.account("gestion", adminauth.RoleEditor)
	if r := g.post("/themes", "/themes/new", url.Values{"name": {"By the manager"}, "rule": {"manual"}}); r.code != http.StatusSeeOther {
		t.Fatalf("creation by the manager: %d", r.code)
	}

	// Sensitive mode: eleven minutes after login, the password is asked again.
	csrf := owner.csrf("/themes")
	e.clock.Add(11 * 60)
	for _, p := range []string{"/themes/switch", "/themes/reload", "/themes/1/delete"} {
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+p, strings.NewReader(url.Values{"csrf": {csrf}, "mode": {"none"}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if r := owner.send(req); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
			t.Errorf("%s outside sensitive mode: %d %s", p, r.code, r.loc)
		}
	}
	if sws, _ := e.svc.Switches(ctx, 5); len(sws) != 0 {
		t.Fatalf("a switch happened without sensitive mode: %+v", sws)
	}
	// The rest is not sensitive.
	if r := owner.post("/themes/1", "/themes/1/game", url.Values{"slot": {"new_button1"}, "path": {"_Holiday2016/home/home_new_btn_box1.png"}}); r.code != http.StatusSeeOther {
		t.Fatalf("game file outside sensitive mode: %d", r.code)
	}
}

// TestAbsent checks that without a service, the pages say so (200, the admin walkthrough reads
// them), writes are rejected (503), images are not found.
func TestAbsent(t *testing.T) {
	e := newEnv(t)
	e.svc = nil
	b := e.owner()
	for _, p := range []string{"/themes", "/themes/new", "/themes/1"} {
		checkPage(t, p, b.get(p), "Themes service missing")
	}
	r := b.post("/themes", "/themes/new", url.Values{"name": {"X"}, "rule": {"manual"}})
	if r.code != http.StatusServiceUnavailable || !strings.Contains(r.body, "Themes service missing") {
		t.Fatalf("write without a service: %d", r.code)
	}
	if r = b.get("/themes/game/file/background"); r.code != http.StatusNotFound {
		t.Fatalf("image without a service: %d", r.code)
	}
}

// TestNoGameTable checks that without the game's F_RELOAD_FILE_MST table, the home page says
// why the service is disabled, and the reload is rejected.
func TestNoGameTable(t *testing.T) {
	e := newEnv(t)
	svc, err := core.New(ctx, core.Config{DB: e.db, MstRoot: t.TempDir(), Log: quiet, Location: time.UTC,
		Now: func() time.Time { return time.Unix(e.clock.Load(), 0) }})
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
	b := e.owner()
	checkPage(t, "/themes", b.get("/themes"), "Service disabled", "F_RELOAD_FILE_MST is not found")
	if r := b.post("/themes", "/themes/reload", url.Values{}); r.code != http.StatusConflict || !strings.Contains(r.body, "Reload impossible") {
		t.Fatalf("reload without a table: %d", r.code)
	}
}

// TestPlistAndRotation checks the plist frame layout, and a rotated button set upright.
func TestPlistAndRotation(t *testing.T) {
	frames, err := parsePlist([]byte(testPlist))
	if err != nil || len(frames) != 2 {
		t.Fatalf("plist: %v %+v", err, frames)
	}
	home, village := frames[0], frames[1]
	if home.Name != "btn_home_01.png" || home.X != 111 || home.Y != 2 || home.W != 107 || home.H != 104 || home.Rotated || !home.Home ||
		home.OffX != 2 || home.SrcW != 111 || home.SrcH != 108 {
		t.Fatalf("upright button: %+v", home)
	}
	if !village.Rotated || village.SheetW() != 104 || village.SheetH() != 106 {
		t.Fatalf("turned button: %+v", village)
	}
	for _, bad := range []string{"", "<plist><dict></dict></plist>", "not xml <", `<plist><dict><key>frames</key><dict></dict></dict></plist>`} {
		if _, err := parsePlist([]byte(bad)); err == nil {
			t.Errorf("plist %q accepted", bad)
		}
	}
	// A 4 × 3 sheet whose button (upright: 3 × 4) is rotated a quarter turn clockwise: its
	// upright top-left corner is at the top right of the sheet.
	sheet := image.NewNRGBA(image.Rect(0, 0, 4, 3))
	sheet.Set(3, 0, color.NRGBA{255, 0, 0, 255})
	out := cropFrame(sheet, plistFrame{X: 0, Y: 0, W: 3, H: 4, Rotated: true})
	if out.Bounds().Dx() != 3 || out.Bounds().Dy() != 4 {
		t.Fatalf("straightened button: %v", out.Bounds())
	}
	if r, _, _, _ := out.At(0, 0).RGBA(); r == 0 {
		t.Fatal("the top left corner of the straightened button is not the top right of the sprite sheet")
	}
	if cropFrame(sheet, plistFrame{X: 2, Y: 0, W: 3, H: 4}) != nil {
		t.Fatal("a button outside the sprite sheet is cut out")
	}
	// The composed home screen without any file: a night screen, not an error.
	data, err := composeHome(nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err := jpeg.DecodeConfig(bytes.NewReader(data)); err != nil || cfg.Width != 640 || cfg.Height != 1136 {
		t.Fatalf("empty home: %v", err)
	}
}

// TestTimeline checks the occurrences placed in days, bounded to the twelve months.
func TestTimeline(t *testing.T) {
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(1, 0, 0)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	th := &core.Theme{ID: 3, Name: "Winter", Enabled: true}
	cal := []core.CalendarEntry{
		{Theme: th, Interval: core.Interval{Start: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)}},
		{Theme: th, Interval: core.Interval{Start: time.Date(2027, 11, 20, 0, 0, 0, 0, time.UTC), End: time.Date(2027, 12, 6, 0, 0, 0, 0, time.UTC)}},
	}
	v := timeline(cal, from, to, now)
	if v.Days != 365 || len(v.Months) != 12 || v.Months[0].Label != "Dec" || v.NowX != 9.5 {
		t.Fatalf("timeline: %+v", v)
	}
	a, b := v.Rows[0], v.Rows[1]
	if a.X != 0 || a.W != 5 || !a.Past || a.Ongoing || a.Days != 16 || !a.Last.Equal(time.Date(2026, 12, 5, 23, 59, 0, 0, time.UTC)) {
		t.Fatalf("occurrence started before the timeline: %+v", a)
	}
	if b.X != 354 || b.W != 11 || b.Past || b.Ongoing {
		t.Fatalf("occurrence ended after the timeline: %+v", b)
	}
}
