package summon

import (
	"bytes"
	"context"
	"encoding/json"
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
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/catalog"
	"bfserver/internal/db"
	"bfserver/internal/diag"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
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

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The hand-written image: four gates, two tiles, two tickets, a rotation with one slot; three
// units in the catalog.
func gachaRow(id, name, gems, honor string) string {
	return `{"7Ffmi96v":"` + id + `","4N27mkt1":"` + name + `","S1oz60Hc":"2","03UGMHxF":"` + gems + `","J3stQ7jd":"` + honor +
		`","1Dg0vUX3":"bg.png","W9ABuJj2":"btn.png","uKYf13AH":"door.png","3sdHQb69":"","W2c9g0Je":""}`
}

var image = map[string]string{
	"mst/gacha_mst.json": `{"5Y4GJeo3":[` + gachaRow("1000", "Honor Summon", "0", "200") + `,` + gachaRow("2000", "Rare", "5", "0") + `,` +
		gachaRow("3000", "Fire", "5", "0") + `,` + gachaRow("4000", "Water", "5", "0") + `]}`,
	"mst/gacha_category_mst.json": `{"IBs49NiH":[{"vx9uyQVQ":"1","In7lGGLn":"t1.png","2r4EoNt4":1,"3rCmq58M":"2000","qA7M9EjP":0,"SzV0Nps7":2147483647},` +
		`{"vx9uyQVQ":"3","In7lGGLn":"t3.png","2r4EoNt4":2,"3rCmq58M":"1000","qA7M9EjP":0,"SzV0Nps7":2147483647}]}`,
	"mst/summon_ticket_v2_mst.json": `{"hE1d083b":[{"b0D2iq2d":"0","7Ffmi96v":"","s35idar9":null,"b38adb8i":null},` +
		`{"b0D2iq2d":"1","7Ffmi96v":"2000","s35idar9":"Spring","b38adb8i":"spring.png"}]}`,
	"archive/gacha.json": `[{"id":1000,"priority":1,"pool":[{"unit_id":10,"weight":100,"name":"A"}]},` +
		`{"id":2000,"priority":2,"caption_msg":"<center>[<color=255:255:0>Rare Summon</color>]","detail_msg":"old","pool":[{"unit_id":10,"weight":50,"name":"A"},{"unit_id":20,"weight":50,"name":"B"}]},` +
		`{"id":3000,"priority":3,"pool":[{"unit_id":30,"weight":1,"name":"C"}]},{"id":4000,"priority":4,"pool":[{"unit_id":20,"weight":1,"name":"B"}]}]`,
	"archive/summon_rotation.json": `{"about":"test","first_week":"2026-10-26","grace_seconds":900,"default_art":"def.png","after_tile":3,` +
		`"slot_tiles":[21],"pool":[{"gate":3000,"art":""},{"gate":4000,"art":""}]}`,
}

var present = map[string]bool{"gacha/t1.png": true, "gacha/t3.png": true, "gacha/def.png": true, "gacha/new.png": true, "gacha/bg.png": true,
	"summon_ticket_v2/ok.png": true}

// saveImage is Config.SaveImage of the next newEnv.
var saveImage func(string, []byte) error

// restart is overlay.Config.Restart of the next newEnv (nil: the server does not restart by itself).
var restart func() error

type env struct {
	t    *testing.T
	srv  *httptest.Server
	auth *adminauth.Service
	svc  *overlay.Service
	db   *db.DB
	root string
	pw   string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvFrom(t, image, catalog.Build(catalog.Sources{Units: []packets.UnitMst{
		{ID: 10, Rarity: 5, UnitName: "A"}, {ID: 20, Rarity: 7, UnitName: "B"}, {ID: 30, Rarity: 4, UnitName: "C"}},
		ArchiveUnits: map[uint32]bool{10: true, 20: true, 30: true}}))
}

// newEnvFrom is newEnv on other game files and another catalog (none at all: a new install).
func newEnvFrom(t *testing.T, files map[string]string, snap *catalog.Snapshot) *env {
	t.Helper()
	d := testDB(t)
	now := func() time.Time { return time.Unix(1_800_000_000, 0) }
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
	for p, text := range files {
		writeFile(t, filepath.Join(dir, p), text)
	}
	e := &env{t: t, auth: auth, db: d, root: filepath.Join(dir, "balance"), pw: gen}
	e.svc = overlay.New(overlay.Config{Root: e.root, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: d, Log: quiet, Now: now, Restart: restart})
	hasFile := func(rel string) bool { return present[rel] }
	mod := Module(Config{SaveImage: saveImage, Engine: eng, Service: e.svc, Catalog: func() *catalog.Snapshot { return snap },
		HasContent: hasFile, Log: quiet, Now: now, InService: func(uint32) bool { return true },
		Diag: diag.New(diag.Config{DB: d, Overlay: func() *overlay.Service { return e.svc }, Catalog: func() *catalog.Snapshot { return snap },
			HasFile: hasFile, Log: quiet}),
		// E60: every tile image measured, frame at row 0 (a small banner).
		TileBand: func(string) (int, int, bool) { return 0, 84, true }})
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

func (b *browser) upload(from, path string, fields map[string]string) resp {
	b.e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("csrf", b.csrf(from))
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return b.send(req)
}

func (e *env) owner() *browser {
	e.t.Helper()
	b := e.browser()
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/login", strings.NewReader(url.Values{"login": {"admin"}, "password": {e.pw}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if r := b.send(req); r.code != http.StatusSeeOther {
		e.t.Fatalf("login: %d", r.code)
	}
	if r := b.post("/password", "/password", url.Values{"new": {"owner passphrase one"}, "confirm": {"owner passphrase one"}}); r.code != http.StatusSeeOther {
		e.t.Fatalf("forced change: %d", r.code)
	}
	return b
}

func (e *env) viewer() *browser { return e.as("reader", adminauth.RoleViewer) }

// as returns a logged-in account of the given role.
func (e *env) as(login string, role adminauth.Role) *browser {
	e.t.Helper()
	acc, err := adminauth.AccountByKey(ctx, e.db, "admin")
	if err != nil || acc == nil {
		e.t.Fatal(err)
	}
	_, pw, err := e.auth.CreateAccount(ctx, acc, adminauth.NewAccount{Login: login, Role: role}, "127.0.0.1")
	if err != nil {
		e.t.Fatal(err)
	}
	b := e.browser()
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/login", strings.NewReader(url.Values{"login": {login}, "password": {pw}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if r := b.send(req); r.code != http.StatusSeeOther {
		e.t.Fatalf("login of %s: %d", login, r.code)
	}
	if r := b.post("/password", "/password", url.Values{"new": {login + " passphrase two"}, "confirm": {login + " passphrase two"}}); r.code != http.StatusSeeOther {
		e.t.Fatalf("forced change of %s: %d", login, r.code)
	}
	return b
}

func (e *env) read(p string) string {
	b, _ := os.ReadFile(filepath.Join(e.root, p))
	return string(b)
}

var scriptRe = regexp.MustCompile(`<script[^>]*>`)

// checkPage checks 200, no inline style or script.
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

func pct(v float64) string { return web.Percent("en", v) }

// poolForm returns the editor form of gate 2000, with the given pool.
func poolForm(op string, units, weights []string) url.Values {
	f := url.Values{"op": {op}, "name": {"Rare"}, "gems": {"5"}, "honor": {"0"}, "priority": {"2"},
		"legend": {"<center>[<color=255:255:0>Rare Summon</color>]"}, "detail": {"old"}, "unit": units, "weight": weights}
	return f
}

func TestPages(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "/gates", b.get("/gates"), "This week", "Next week", `href="/gates/1000"`, "Honor Summon")
	checkPage(t, "/gates/2000", b.get("/gates/2000"), `name="name" value="Rare"`, "/gates/2000/weights", `value="check"`, "tile(s) 1", `list="images-gacha" data-pick="images:gacha"`)
	checkPage(t, "/gates/2000/weights", b.get("/gates/2000/weights"), "data-pool", `data-rarity-total="7"`, pct(50), "/gates/editor.js?v=", `value="check"`)
	checkPage(t, "/gates/new", b.get("/gates/new"), "New gate", `href="/gates/new?template=2000"`)
	checkPage(t, "/gates/new?template=2000", b.get("/gates/new?template=2000"), `name="id" value="4010"`,
		`id="button" name="button" value="" list="images-gacha" data-pick="images:gacha"`)
	checkPage(t, "/rotation", b.get("/rotation"), "This week", "Next week", "Fire", "Water", "/content/gacha/def.png")
	checkPage(t, "/rotation/pool", b.get("/rotation/pool"), "Slot 21", "Fire", "Water", "up:1", "Add at the end",
		`name="add_image" list="images-gacha" data-pick="images:gacha"`, `id="default_art" name="default_art" value="`)
	checkPage(t, "/gates/tiles", b.get("/gates/tiles"), `name="tile_id" value="1"`, "protected", "New tile",
		`name="new_image" value="" list="images-gacha" data-pick="images:gacha"`, "Top band", "frame from row 0", "padded when first")
	checkPage(t, "/gates/tickets?id=1", b.get("/gates/tickets?id=1"), `name="name" value="Spring"`, "Ticket 1",
		`data-pick="images:summon_ticket_v2"`)
	checkPage(t, "/gates/import", b.get("/gates/import"), "Import a gate")
	if r := b.get("/gates/editor.js"); r.code != http.StatusOK || !strings.HasPrefix(r.h.Get("Content-Type"), "text/javascript") ||
		!strings.Contains(r.body, "data-rarity-total") {
		t.Errorf("script: %d %s", r.code, r.h.Get("Content-Type"))
	}
	if r := b.get("/gates/pool.js"); r.code != http.StatusOK || !strings.HasPrefix(r.h.Get("Content-Type"), "text/javascript") ||
		!strings.Contains(r.body, "data-guided") {
		t.Errorf("script of the pool: %d %s", r.code, r.h.Get("Content-Type"))
	}
	if r := b.get("/gates/9999"); r.code != http.StatusNotFound {
		t.Errorf("unknown gate: %d", r.code)
	}
}

func TestEditNameAndPrice(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	f := poolForm("check", []string{"10", "20"}, []string{"50", "50"})
	f.Set("name", "Rare W7")
	f.Set("gems", "3")
	r := b.post("/gates/2000", "/gates/2000", f)
	checkPage(t, "check", r, "Preview", "server/mst/gacha_mst.json", `name "Rare" → "Rare W7"`, "price 5 gem(s) → 3 gem(s)")
	if strings.Contains(r.body, "server/archive/gacha.json</span>") {
		t.Error("gacha.json does not change: it must not be written")
	}
	f.Set("op", "save")
	r = b.post("/gates/2000", "/gates/2000", f)
	if r.code != http.StatusSeeOther || r.loc != "/gates/2000?done=saved" {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, r.body)
	}
	if got := e.read(overlay.PathGachaMst); !strings.Contains(got, `"Rare W7"`) || !strings.Contains(got, `"03UGMHxF": "3"`) {
		t.Errorf("gacha_mst.json:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(e.root, overlay.PathGacha)); err == nil {
		t.Error("gacha.json written without a change")
	}
	checkPage(t, "reread", b.get("/gates/2000?done=saved"), `name="name" value="Rare W7"`, "Saved in the overlay", "pending restart")
	// The same form, prepared before the write (empty fingerprint): conflict.
	f.Set("name", "Rare W8")
	f.Set("base_mst", "")
	if r := b.post("/gates/2000", "/gates/2000", f); r.code != http.StatusConflict || !strings.Contains(r.body, "Conflict") {
		t.Errorf("conflict: %d", r.code)
	}
	if !strings.Contains(e.read(overlay.PathGachaMst), `"Rare W7"`) {
		t.Error("the conflict wrote")
	}
}

func TestPoolRatesAndValidation(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	// The displayed rates equal the weights: 30 ÷ 40 and 10 ÷ 40.
	w := poolForm("check", []string{"10", "20"}, []string{"30", "10"})
	w["line"] = []string{"0", "1"}
	r := b.post("/gates/2000/weights", "/gates/2000/weights", w)
	checkPage(t, "rates", r, pct(75), pct(25), "The server would discard the record of gate 2000", "not in the unit archive")
	// The rates text is regenerated from the weights (gate_info.py).
	r = b.post("/gates/2000", "/gates/2000", poolForm("regenerate", []string{"10", "20"}, []string{"30", "10"}))
	checkPage(t, "regenerate", r, "25.0%: 1 unit, 25.00%", "75.0%: 1 unit, 75.00%")
	// Add a unit by its id.
	f := poolForm("add", []string{"10", "20"}, []string{"30", "10"})
	f["line"] = []string{"0", "1"}
	f.Set("add_text", "30")
	f.Set("add_weight", "60")
	checkPage(t, "add", b.post("/gates/2000/weights", "/gates/2000/weights", f), `name="unit" value="30"`, pct(60))
	// A unit outside the archive: error under the field, nothing written.
	r = b.post("/gates/2000", "/gates/2000", poolForm("save", []string{"99"}, []string{"5"}))
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "is not in the units archive") {
		t.Errorf("unknown unit: %d", r.code)
	}
	// The server would reject the record (unit archive empty here): rejection, nothing written.
	r = b.post("/gates/2000", "/gates/2000", poolForm("save", []string{"10", "20"}, []string{"30", "10"}))
	if r.code != http.StatusConflict || !strings.Contains(r.body, "Rejected by the dry-run validation") {
		t.Errorf("rejection: %d", r.code)
	}
	if _, err := os.Stat(filepath.Join(e.root, overlay.PathGacha)); err == nil {
		t.Error("gacha.json written despite the rejection")
	}
	// A visual missing from content/gacha/.
	f = poolForm("check", []string{"10"}, []string{"1"})
	f.Set("background", "absent.png")
	if r := b.post("/gates/2000", "/gates/2000", f); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "absent.png") {
		t.Errorf("visual: %d", r.code)
	}
}

func TestRotation(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	f := url.Values{"op": {"up:1"}, "about": {"test"}, "first_week": {"2026-10-26"}, "grace_seconds": {"900"}, "default_art": {"def.png"},
		"after_tile": {"3"}, "gate": {"3000", "4000"}, "art": {"", ""}}
	r := b.post("/rotation", "/rotation", f)
	checkPage(t, "up", r, "draft not written", "change")
	if i, j := strings.Index(r.body, `name="gate" value="4000"`), strings.Index(r.body, `name="gate" value="3000"`); i < 0 || j < 0 || i > j {
		t.Errorf("order: %d %d", i, j)
	}
	f.Set("op", "save")
	f["gate"] = []string{"4000", "3000"}
	if r := b.post("/rotation", "/rotation", f); r.code != http.StatusSeeOther {
		t.Fatalf("write: %d\n%s", r.code, r.body)
	}
	var rot overlay.Rotation
	if err := json.Unmarshal([]byte(e.read(overlay.PathRotation)), &rot); err != nil || len(rot.Pool) != 2 || rot.Pool[0].Gate != 4000 || rot.About != "test" {
		t.Errorf("rotation written: %+v %v", rot, err)
	}
	f.Set("first_week", "2026-10-27")
	f.Set("op", "check")
	if r := b.post("/rotation", "/rotation", f); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "a Monday") {
		t.Errorf("first Monday: %d", r.code)
	}
	// A gate already in the pool is not added twice.
	f.Set("first_week", "2026-10-26")
	f.Set("op", "add")
	f.Set("add_text", "3000")
	if r := b.post("/rotation", "/rotation", f); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "already in the pool") {
		t.Errorf("duplicate: %d", r.code)
	}
}

func TestTilesAndTickets(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	base := url.Values{"op": {"save"}, "tile_id": {"1", "3"}, "tile_image": {"t1.png", "t3.png"}, "tile_order": {"1", "2"},
		"tile_gates": {"2000", "1000"}}
	f := url.Values{}
	for k, v := range base {
		f[k] = v
	}
	f.Set("new_id", "22")
	f.Set("new_image", "new.png")
	f.Set("new_gates", "3000")
	if r := b.post("/gates/tiles", "/gates/tiles", f); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "filled by the server") {
		t.Errorf("reserved tile: %d", r.code)
	}
	// A rejected image shows its message under its field, for a line and for the new tile:
	// the errors were keyed "tuile-image-<i>" and "nouvelle_image", which the page does not read.
	g := url.Values{}
	for k, v := range f {
		g[k] = v
	}
	g.Set("new_id", "50")
	g["tile_image"] = []string{"missing.png", "t3.png"}
	g.Set("new_image", "missing.png")
	r := b.post("/gates/tiles", "/gates/tiles", g)
	for _, want := range []string{`id="tile-image-err-0"`, `id="nim-err"`, `href="#tile-image-0"`, `href="#new_image"`} {
		if !strings.Contains(r.body, want) {
			t.Errorf("rejected image: %q missing (%d)", want, r.code)
		}
	}
	f.Set("new_id", "50")
	f.Add("removed", "3")
	if r := b.post("/gates/tiles", "/gates/tiles", f); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "cannot be removed") {
		t.Errorf("protected tile: %d", r.code)
	}
	f.Del("removed")
	if r := b.post("/gates/tiles", "/gates/tiles", f); r.code != http.StatusSeeOther {
		t.Fatalf("tile: %d\n%s", r.code, r.body)
	}
	if got := e.read(overlay.PathGachaCategory); !strings.Contains(got, `"vx9uyQVQ": "50"`) || !strings.Contains(got, `"3rCmq58M": "3000"`) {
		t.Errorf("tiles:\n%s", got)
	}
	r = b.post("/gates/tickets?id=1", "/gates/tickets", url.Values{"op": {"save"}, "id": {"1"}, "target_id": {"3000"}, "name": {"Spring W7"}, "image": {"spring.png"}})
	if r.code != http.StatusSeeOther {
		t.Fatalf("ticket: %d\n%s", r.code, r.body)
	}
	if got := e.read(overlay.PathSummonTickets); !strings.Contains(got, `"Spring W7"`) || !strings.Contains(got, `"7Ffmi96v": "3000"`) {
		t.Errorf("tickets:\n%s", got)
	}
}

func TestCreateGate(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	f := poolForm("check", []string{"10"}, []string{"1"})
	f.Set("template", "2000")
	for id, want := range map[string]string{"20170": "Race Pick", "2000": "already has a row"} {
		f.Set("id", id)
		if r := b.post("/gates/new", "/gates/new", f); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, want) {
			t.Errorf("id %s: %d", id, r.code)
		}
	}
	// A new gate at the end of the rotation: the preview shows the three files.
	f.Set("id", "5000")
	f.Set("name", "New")
	f.Set("place", "rotation")
	r := b.post("/gates/new", "/gates/new", f)
	checkPage(t, "creation", r, "server/mst/gacha_mst.json", "server/archive/gacha.json", "server/archive/summon_rotation.json")
}

func TestExportImport(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	r := b.get("/gates/2000/export")
	if r.code != http.StatusOK || !strings.Contains(r.h.Get("Content-Disposition"), "gate-2000-") {
		t.Fatalf("export: %d", r.code)
	}
	var env overlay.Envelope
	if err := json.Unmarshal([]byte(r.body), &env); err != nil || env.Domain != "gate" || len(env.Files) != 3 {
		t.Fatalf("envelope: %+v %v", env, err)
	}
	// Overlay › Import rejects it: it would replace whole files.
	if _, err := e.svc.ParseImport([]byte(r.body), ""); err == nil {
		t.Error("Overlay › Import accepts the envelope of a gate")
	}
	// Import of a gate: the row merged by key, the preview, then the application. The envelope
	// carries the domain id written before 2026-12-06, still accepted.
	row := gachaRow("3000", "Fire W7", "5", "0")
	text := `{"format":"bf-web-export","version":1,"exported_at":"","server_commit":"","domain":"portail",` +
		`"files":{"server/mst/gacha_mst.json":{"format":1,"table":"gacha_mst.json","rows":[` + row + `]}},"records":{}}`
	r = b.upload("/gates/import", "/gates/import", map[string]string{"text": text})
	checkPage(t, "preview", r, "Apply the import", `name "Fire" → "Fire W7"`)
	m := regexp.MustCompile(`name="token" value="([^"]+)"`).FindStringSubmatch(r.body)
	if m == nil {
		t.Fatal("no token")
	}
	if r := b.post("/gates/import", "/gates/import/apply", url.Values{"token": {m[1]}}); r.code != http.StatusSeeOther {
		t.Fatalf("apply: %d\n%s", r.code, r.body)
	}
	if got := e.read(overlay.PathGachaMst); !strings.Contains(got, `"Fire W7"`) || strings.Contains(got, `"Rare"`) {
		t.Errorf("gacha_mst.json:\n%s", got)
	}
	if r := b.post("/gates/import", "/gates/import/apply", url.Values{"token": {m[1]}}); r.code != http.StatusGone {
		t.Errorf("replayed token: %d", r.code)
	}
	// A whole domain is not imported here.
	r = b.upload("/gates/import", "/gates/import", map[string]string{"text": strings.Replace(text, `"domain":"portail"`, `"domain":"gates"`, 1)})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Overlay › Import") {
		t.Errorf("domain: %d", r.code)
	}
}

func TestViewerReadsOnly(t *testing.T) {
	e := newEnv(t)
	e.owner()
	v := e.viewer()
	r := v.get("/gates/2000")
	checkPage(t, "reader", r, `name="name" value="Rare"`)
	if strings.Contains(r.body, `value="save"`) || !strings.Contains(r.body, " readonly") {
		t.Error("the viewer sees the write buttons")
	}
	if r := v.post("/gates/2000", "/gates/2000", poolForm("save", []string{"10"}, []string{"1"})); r.code != http.StatusForbidden {
		t.Errorf("viewer write: %d", r.code)
	}
	if r := v.get("/gates/new"); r.code != http.StatusForbidden {
		t.Errorf("creation by the viewer: %d", r.code)
	}
}
