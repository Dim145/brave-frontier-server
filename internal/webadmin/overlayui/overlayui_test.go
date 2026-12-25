package overlayui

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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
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

type env struct {
	t        *testing.T
	srv      *httptest.Server
	auth     *adminauth.Service
	svc      *overlay.Service
	db       *db.DB
	root     string
	clock    *clock
	pw       string
	restarts int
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

func newEnv(t *testing.T, restart bool, files map[string]string) *env {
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
	dir := t.TempDir()
	root := filepath.Join(dir, "balance")
	for p, text := range files {
		writeFile(t, filepath.Join(root, p), text)
	}
	e := &env{t: t, auth: auth, db: d, root: root, clock: clk, pw: gen}
	cfg := overlay.Config{Root: root, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: d, Log: quiet, Now: clk.now, Sessions: func() int { return 3 }, Commit: "test"}
	if restart {
		cfg.Restart = func() error { e.restarts++; return nil }
	}
	e.svc = overlay.New(cfg)
	mod := Module(Config{Engine: eng, Service: e.svc, Log: quiet, Now: clk.now})
	srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{mod},
		Dashboard: func(ctx context.Context) webadmin.Dashboard {
			sum, _ := e.svc.Summary(ctx)
			return webadmin.Dashboard{Players: 1, Overlay: &webadmin.OverlayDashboard{Files: sum.Files, Pending: sum.Pending,
				Refused: len(sum.Refused), External: len(sum.External), RestartEnabled: sum.RestartEnabled}}
		}})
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
	return &browser{e: e, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}}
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

func (b *browser) postForm(path string, form url.Values) resp {
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.send(req)
}

var (
	csrfRe  = regexp.MustCompile(`name="csrf" value="([^"]+)"`)
	tokenRe = regexp.MustCompile(`name="token" value="([^"]+)"`)
	baseRe  = regexp.MustCompile(`name="base" value="([^"]*)"`)
)

func (b *browser) csrf(from string) string {
	b.e.t.Helper()
	r := b.get(from)
	m := csrfRe.FindStringSubmatch(r.body)
	if m == nil {
		b.e.t.Fatalf("no CSRF token on %s (%d)", from, r.code)
	}
	return m[1]
}

// post sends a form with the CSRF token of the page from.
func (b *browser) post(from, path string, form url.Values) resp {
	b.e.t.Helper()
	if form == nil {
		form = url.Values{}
	}
	form.Set("csrf", b.csrf(from))
	return b.postForm(path, form)
}

// upload sends a multipart form (file) with the CSRF token of the page from.
func (b *browser) upload(from, path, name string, data []byte, fields map[string]string) resp {
	b.e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("csrf", b.csrf(from))
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	if data != nil {
		fw, _ := mw.CreateFormFile("file", name)
		_, _ = fw.Write(data)
	}
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return b.send(req)
}

// owner returns the initial admin account, password changed (fresh session: sensitive mode).
func (e *env) owner() *browser {
	e.t.Helper()
	b := e.browser()
	if r := b.postForm("/login", url.Values{"login": {"admin"}, "password": {e.pw}}); r.code != http.StatusSeeOther {
		e.t.Fatalf("login: %d", r.code)
	}
	if r := b.post("/password", "/password", url.Values{"new": {"owner passphrase one"}, "confirm": {"owner passphrase one"}}); r.code != http.StatusSeeOther {
		e.t.Fatalf("forced change: %d %s", r.code, r.body)
	}
	return b
}

// as returns a logged-in account of the given role.
func (e *env) as(owner *browser, login string, role adminauth.Role) *browser {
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
	if r := b.postForm("/login", url.Values{"login": {login}, "password": {pw}}); r.code != http.StatusSeeOther {
		e.t.Fatalf("login %s: %d", login, r.code)
	}
	if r := b.post("/password", "/password", url.Values{"new": {login + " passphrase two"}, "confirm": {login + " passphrase two"}}); r.code != http.StatusSeeOther {
		e.t.Fatalf("forced change %s: %d", login, r.code)
	}
	return b
}

func (e *env) read(p string) string {
	b, _ := os.ReadFile(filepath.Join(e.root, p))
	return string(b)
}

func (e *env) count(sql string, args ...any) int64 {
	e.t.Helper()
	res, err := e.db.Exec(ctx, sql, args...)
	if err != nil {
		e.t.Fatal(err)
	}
	return res.At(0).Int64("n")
}

// noInline checks that there is no inline style or script tag (strict CSP) and no duplicate
// id (the skip link targets #content).
func noInline(t *testing.T, path, body string) {
	t.Helper()
	if strings.Contains(body, " style=") || strings.Contains(body, "<style") || regexp.MustCompile(`<script(?:\s[^>]*)?>[^<]`).MatchString(body) {
		t.Errorf("%s: inline style or script", path)
	}
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(` id="([^"]+)"`).FindAllStringSubmatch(body, -1) {
		if seen[m[1]] {
			t.Errorf("%s: duplicate id %q", path, m[1])
		}
		seen[m[1]] = true
	}
}

func TestPagesRender(t *testing.T) {
	e := newEnv(t, true, map[string]string{
		"server/tuning.json":             `{"fusion_sp_chance_pct": 30}`,
		"server/archive/boss_drops.json": `{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,8], "drop_merit_percent": 10}`,
		"server/archive/notes.json":      `{}`,
	})
	b := e.owner()
	for _, p := range []string{"/overlay", "/overlay?domain=bonus", "/overlay/file/server/tuning.json",
		"/overlay/file/server/archive/notes.json", "/overlay/edit", "/overlay/edit/server/tuning.json",
		"/overlay/edit?path=server/rules.json", "/overlay/versions", "/import", "/export", "/restart"} {
		r := b.get(p)
		if r.code != http.StatusOK {
			t.Errorf("%s: %d", p, r.code)
			continue
		}
		noInline(t, p, r.body)
		if !strings.Contains(r.body, `aria-current="page"`) {
			t.Errorf("%s: active tab or menu missing", p)
		}
	}
	r := b.get("/overlay")
	for _, want := range []string{"server/tuning.json", "server/archive/notes.json", "not read by the server", "server/rules.json"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("list: %q missing", want)
		}
	}
	// The router cleans the path (redirect): never served as is.
	if r := b.get("/overlay/file/server/../etc"); r.code != http.StatusNotFound && r.code != http.StatusMovedPermanently &&
		r.code != http.StatusTemporaryRedirect {
		t.Errorf("path outside the overlay: %d", r.code)
	}
	if r := b.get("/overlay/file/server/nope/x.txt"); r.code != http.StatusNotFound {
		t.Errorf("unknown file: %d", r.code)
	}
}

func TestEditorFlow(t *testing.T) {
	e := newEnv(t, false, map[string]string{"server/tuning.json": `{"fusion_sp_chance_pct": 30}`})
	b := e.owner()
	page := b.get("/overlay/edit/server/tuning.json")
	base := baseRe.FindStringSubmatch(page.body)
	if base == nil || base[1] != overlay.SHA([]byte(`{"fusion_sp_chance_pct": 30}`)) {
		t.Fatalf("initial fingerprint: %v", base)
	}
	from := "/overlay/edit/server/tuning.json"
	// Check: nothing is written, the preview shows the difference.
	r := b.post(from, "/overlay/edit", url.Values{"op": {"check"}, "path": {"server/tuning.json"},
		"base": {base[1]}, "content": {"{\r\n  \"fusion_sp_chance_pct\": 45\r\n}\r\n"}})
	if r.code != http.StatusOK || !strings.Contains(r.body, "The server would take this file") ||
		!strings.Contains(r.body, "fusion_sp_chance_pct") || !strings.Contains(r.body, "45") {
		t.Fatalf("check: %d", r.code)
	}
	if e.read("server/tuning.json") != `{"fusion_sp_chance_pct": 30}` {
		t.Fatal("written by a check")
	}
	// Rejected by the validation: nothing is written.
	r = b.post(from, "/overlay/edit", url.Values{"op": {"save"}, "path": {"server/tuning.json"},
		"base": {base[1]}, "content": {`{"fusion_sp_chance_pct": 450}`}})
	if r.code != http.StatusConflict || !strings.Contains(r.body, "Rejected by the dry-run validation") ||
		!strings.Contains(r.body, "fusion_sp_chance_pct must be from 0 to 100") {
		t.Fatalf("rejection: %d", r.code)
	}
	// Save: LF line endings, version, redirect to the file.
	r = b.post(from, "/overlay/edit", url.Values{"op": {"save"}, "path": {"server/tuning.json"},
		"base": {base[1]}, "content": {"{\r\n  \"fusion_sp_chance_pct\": 45\r\n}\r\n"}})
	if r.code != http.StatusSeeOther || r.loc != "/overlay/file/server/tuning.json?done=saved" {
		t.Fatalf("save: %d %s", r.code, r.loc)
	}
	if got := e.read("server/tuning.json"); got != "{\n  \"fusion_sp_chance_pct\": 45\n}\n" {
		t.Fatalf("file: %q", got)
	}
	if r := b.get(r.loc); !strings.Contains(r.body, "File saved") || !strings.Contains(r.body, "admin changed it") {
		t.Fatalf("file page: %d", r.code)
	}
	// Conflict: the form carries the old hash.
	r = b.post(from, "/overlay/edit", url.Values{"op": {"save"}, "path": {"server/tuning.json"},
		"base": {base[1]}, "content": {`{"fusion_sp_chance_pct": 50}`}})
	if r.code != http.StatusConflict || !strings.Contains(r.body, "Conflict") {
		t.Fatalf("conflict: %d", r.code)
	}
	// New file.
	r = b.post("/overlay/edit", "/overlay/edit", url.Values{"op": {"save"}, "new": {"1"},
		"path": {"server/capture.json"}, "content": {`{"units": {}}`}})
	if r.code != http.StatusSeeOther || e.read("server/capture.json") != `{"units": {}}` {
		t.Fatalf("new file: %d %s", r.code, r.body)
	}
	// A path the admin does not write.
	r = b.post("/overlay/edit", "/overlay/edit", url.Values{"op": {"save"}, "new": {"1"},
		"path": {"server/archive/foo.json"}, "content": {`{}`}})
	if r.code != http.StatusConflict {
		t.Fatalf("file not read: %d", r.code)
	}
	r = b.post("/overlay/edit", "/overlay/edit", url.Values{"op": {"save"}, "new": {"1"},
		"path": {"../x.json"}, "content": {`{}`}})
	if r.code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid path: %d", r.code)
	}
	// Delete.
	cur := overlay.SHA([]byte(`{"units": {}}`))
	r = b.post("/overlay/file/server/capture.json", "/overlay/delete", url.Values{"path": {"server/capture.json"}, "base": {cur}})
	if r.code != http.StatusSeeOther || r.loc != "/overlay?done=deleted" {
		t.Fatalf("deletion: %d %s", r.code, r.loc)
	}
	if _, err := os.Stat(filepath.Join(e.root, "server/capture.json")); !os.IsNotExist(err) {
		t.Fatal("file still there")
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action LIKE 'overlay.%';"); n < 4 {
		t.Fatalf("%d audit entries", n)
	}
}

func TestRollbackFlow(t *testing.T) {
	e := newEnv(t, false, nil)
	b := e.owner()
	actor := overlay.Actor{ID: 1, Login: "admin"}
	if _, _, err := e.svc.Write(ctx, actor, overlay.OriginAdmin, "", []overlay.Change{{Path: "server/tuning.json", Content: []byte(`{"capture_floor_pct": 10}`)}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Write(ctx, actor, overlay.OriginAdmin, "", []overlay.Change{{Path: "server/tuning.json",
		Content: []byte(`{"capture_floor_pct": 20}`), BaseSHA: overlay.SHA([]byte(`{"capture_floor_pct": 10}`))}}); err != nil {
		t.Fatal(err)
	}
	vs, _ := e.svc.Versions(ctx, "server/tuning.json", 0)
	first := "/overlay/versions/" + itoa(vs[1].ID)
	page := b.get(first)
	tok := tokenRe.FindStringSubmatch(page.body)
	if page.code != http.StatusOK || tok == nil || !strings.Contains(page.body, "capture_floor_pct") {
		t.Fatalf("version page: %d", page.code)
	}
	r := b.postForm(first+"/restore", url.Values{"csrf": {csrfRe.FindStringSubmatch(page.body)[1]}, "token": {tok[1]}})
	if r.code != http.StatusSeeOther || r.loc != "/overlay/file/server/tuning.json?done=reverted" {
		t.Fatalf("rollback: %d %s", r.code, r.loc)
	}
	if e.read("server/tuning.json") != `{"capture_floor_pct": 10}` {
		t.Fatalf("after the rollback: %q", e.read("server/tuning.json"))
	}
	// The token works only once.
	r = b.postForm(first+"/restore", url.Values{"csrf": {csrfRe.FindStringSubmatch(page.body)[1]}, "token": {tok[1]}})
	if r.code != http.StatusConflict || !strings.Contains(r.body, "already used") {
		t.Fatalf("replayed token: %d", r.code)
	}
	// Sensitive mode: after 10 minutes, re-authentication first.
	page = b.get("/overlay/versions/" + itoa(vs[0].ID))
	tok = tokenRe.FindStringSubmatch(page.body)
	e.clock.add(11 * time.Minute)
	r = b.postForm("/overlay/versions/"+itoa(vs[0].ID)+"/restore", url.Values{"csrf": {csrfRe.FindStringSubmatch(page.body)[1]}, "token": {tok[1]}})
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Fatalf("sensitive mode: %d %s", r.code, r.loc)
	}
	if e.read("server/tuning.json") != `{"capture_floor_pct": 10}` {
		t.Fatal("written without re-authentication")
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestImportFlow(t *testing.T) {
	e := newEnv(t, false, map[string]string{"server/tuning.json": `{"fusion_sp_chance_pct": 30}`})
	b := e.owner()
	env := map[string]any{"format": "bf-web-export", "version": 1, "exported_at": "2026-11-09T00:00:00Z",
		"server_commit": "x", "domain": "bonus", "files": map[string]any{
			"server/tuning.json":  map[string]any{"fusion_sp_chance_pct": 35},
			"server/capture.json": map[string]any{"units": map[string]any{"10011": map[string]any{"rate": 5}}},
		}, "records": map[string]any{}}
	data, _ := json.Marshal(env)
	r := b.upload("/import", "/import", "export.json", data, nil)
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/import/") {
		t.Fatalf("upload: %d %s", r.code, r.body)
	}
	preview := b.get(r.loc)
	if preview.code != http.StatusOK || !strings.Contains(preview.body, "Apply the import") ||
		!strings.Contains(preview.body, "server/capture.json") {
		t.Fatalf("preview: %d", preview.code)
	}
	noInline(t, r.loc, preview.body)
	apply := r.loc + "/apply"
	csrf := csrfRe.FindStringSubmatch(preview.body)[1]
	r = b.postForm(apply, url.Values{"csrf": {csrf}})
	if r.code != http.StatusSeeOther || r.loc != "/overlay?done=import" {
		t.Fatalf("apply: %d %s", r.code, r.loc)
	}
	if !strings.Contains(e.read("server/tuning.json"), "35") || !strings.Contains(e.read("server/capture.json"), "10011") {
		t.Fatal("files not written")
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_overlay_versions WHERE origin = 'import';"); n != 2 {
		t.Fatalf("%d import versions", n)
	}
	// The token works only once.
	if r := b.postForm(apply, url.Values{"csrf": {csrf}}); r.code != http.StatusGone {
		t.Fatalf("replayed token: %d", r.code)
	}
	// A rejected import: the preview says so, no button.
	bad := []byte(`{"format":"bf-web-export","version":1,"files":{"server/tuning.json":{"fusion_sp_chance_pct":500}}}`)
	r = b.upload("/import", "/import", "x.json", bad, nil)
	preview = b.get(r.loc)
	if strings.Contains(preview.body, "Apply the import") || !strings.Contains(preview.body, "cannot be applied") {
		t.Fatalf("rejected preview: %d", preview.code)
	}
	// A single file, pasted, at the inferred path.
	r = b.upload("/import", "/import", "", nil, map[string]string{"text": `{"format":1,"squads":[]}`})
	if r.code != http.StatusSeeOther {
		t.Fatalf("pasted text: %d %s", r.code, r.body)
	}
	if p := b.get(r.loc); !strings.Contains(p.body, "server/rules.json") {
		t.Fatal("derived path missing from the preview")
	}
	// Unreadable: the form says so.
	if r := b.upload("/import", "/import", "x.json", []byte(`{nope`), nil); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Invalid JSON") {
		t.Fatalf("invalid JSON: %d", r.code)
	}
	// Over 16 MiB without server/client_texts.json: the form says so.
	if r := b.upload("/import", "/import", "x.json", append(bytes.Repeat([]byte(" "), overlay.MaxImport), "{}"...),
		map[string]string{"path": "server/tuning.json"}); r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "16 MiB at most.") {
		t.Fatalf("over 16 MiB: %d", r.code)
	}
	// Too big: rejected before reading.
	big := bytes.Repeat([]byte(" "), overlay.MaxUpload+2<<20)
	if r := b.upload("/import", "/import", "big.json", big, nil); r.code != http.StatusRequestEntityTooLarge {
		t.Fatalf("too big: %d", r.code)
	}
}

func TestExportAndRoles(t *testing.T) {
	e := newEnv(t, true, map[string]string{"server/tuning.json": `{"fusion_sp_chance_pct": 30}`,
		"server/archive/boss_drops.json": `{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,8], "drop_merit_percent": 10}`})
	owner := e.owner()
	r := owner.get("/export/download?all=1")
	if r.code != http.StatusOK || !strings.HasPrefix(r.h.Get("Content-Disposition"), `attachment; filename="overlay-complete-`) {
		t.Fatalf("export: %d %v", r.code, r.h)
	}
	var env overlay.Envelope
	if err := json.Unmarshal([]byte(r.body), &env); err != nil || len(env.Files) != 2 {
		t.Fatalf("envelope: %v %v", env, err)
	}
	if r := owner.get("/export/download?path=server/tuning.json"); r.code != http.StatusOK || !strings.Contains(r.body, "fusion_sp_chance_pct") {
		t.Fatalf("export of a file: %d", r.code)
	}
	if r := owner.get("/export/download?path=server/rules.json"); r.code != http.StatusNotFound {
		t.Fatalf("export of a missing file: %d", r.code)
	}
	// Viewer: sees, does not write, does not import, does not restart.
	viewer := e.as(owner, "reader", adminauth.RoleViewer)
	for p, want := range map[string]int{"/overlay": 200, "/overlay/file/server/tuning.json": 200, "/export": 200,
		"/overlay/edit": 403, "/import": 403, "/restart": 200} {
		if r := viewer.get(p); r.code != want {
			t.Errorf("viewer %s: %d, want %d", p, r.code, want)
		}
	}
	if r := viewer.get("/overlay/file/server/tuning.json"); strings.Contains(r.body, "Edit (JSON)") || strings.Contains(r.body, "Delete…") {
		t.Error("viewer: write actions shown")
	}
	// Editor: writes and imports, does not restart.
	editor := e.as(owner, "editor", adminauth.RoleEditor)
	if r := editor.get("/restart"); !strings.Contains(r.body, "Only an owner") {
		t.Error("editor: restart offered")
	}
	if r := editor.post("/restart", "/restart", nil); r.code != http.StatusForbidden || e.restarts != 0 {
		t.Fatalf("editor restarts: %d %d", r.code, e.restarts)
	}
	// Dashboard: the changed file read at startup is pending.
	if _, _, err := e.svc.Write(ctx, overlay.Actor{ID: 1, Login: "admin"}, overlay.OriginAdmin, "", []overlay.Change{{Path: "server/archive/boss_drops.json",
		Content: []byte(`{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,9], "drop_merit_percent": 10}`), AnyBase: true}}); err != nil {
		t.Fatal(err)
	}
	if r := owner.get("/"); !strings.Contains(r.body, "pending restart") || !strings.Contains(r.body, `href="/restart"`) {
		t.Fatalf("dashboard: %d", r.code)
	}
	if r := owner.get("/overlay"); !strings.Contains(r.body, "Pending restart") {
		t.Fatal("list: pending state missing")
	}
	// Whoever cannot restart gets a sentence, not a link to a page they cannot use (the tab of
	// the section stays).
	const mustRestart = "An owner must restart the server"
	// The content of the page alone: the menu (before it, and after it in the phone panel) always
	// holds "Going live".
	content := func(b *browser, path string) string {
		_, body, _ := strings.Cut(b.get(path).body, "<main")
		body, _, _ = strings.Cut(body, "</main>")
		return body
	}
	if body := content(owner, "/overlay"); strings.Contains(body, mustRestart) || strings.Count(body, `href="/restart"`) != 2 {
		t.Errorf("list (owner): %d link(s) to the restart, want 2 (tab, button)", strings.Count(body, `href="/restart"`))
	}
	links := map[string]int{"editor": 2, "viewer": 1} // the tab; "Ask an owner" for those who may
	for name, b := range map[string]*browser{"editor": editor, "viewer": viewer} {
		if body := content(b, "/"); !strings.Contains(b.get("/").body, mustRestart) || strings.Contains(body, `href="/restart"`) {
			t.Errorf("dashboard (%s): link to the restart, or no sentence", name)
		}
		if body := content(b, "/overlay"); !strings.Contains(b.get("/overlay").body, mustRestart) || strings.Count(body, `href="/restart"`) != links[name] {
			t.Errorf("list (%s): link to the restart, or no sentence", name)
		}
	}
	// Owner: controlled restart, audited.
	r = owner.post("/restart", "/restart", nil)
	if r.code != http.StatusOK || e.restarts != 1 || !strings.Contains(r.body, "Restart requested") {
		t.Fatalf("restart: %d %d", r.code, e.restarts)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'server.restart';"); n != 1 {
		t.Fatalf("%d restart(s) audited", n)
	}
}

func TestRestartDisabledAndOverlayOff(t *testing.T) {
	e := newEnv(t, false, nil)
	b := e.owner()
	if r := b.get("/restart"); !strings.Contains(r.body, "BF_WEB_RESTART=true") {
		t.Fatal("restart disabled: explanation missing")
	}
	if r := b.post("/restart", "/restart", nil); r.code != http.StatusForbidden {
		t.Fatalf("restart disabled: %d", r.code)
	}
	// Without BF_BALANCE_ROOT: the page says so.
	off := overlay.New(overlay.Config{Log: quiet})
	eng, _ := web.New(web.Options{Log: quiet, Version: "test"})
	mod := Module(Config{Engine: eng, Service: off, Log: quiet})
	srv, err := webadmin.New(webadmin.Config{Auth: e.auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{mod}})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	e2 := *e
	e2.srv = ts
	b2 := e2.browser()
	if r := b2.postForm("/login", url.Values{"login": {"admin"}, "password": {"owner passphrase one"}}); r.code != http.StatusSeeOther {
		t.Fatalf("login: %d", r.code)
	}
	if r := b2.get("/overlay"); r.code != http.StatusOK || !strings.Contains(r.body, "BF_BALANCE_ROOT is empty") {
		t.Fatalf("overlay disabled: %d", r.code)
	}
}

// TestGoingLive: the waiting change in words, the request of an editor, the answer of an owner.
func TestGoingLive(t *testing.T) {
	e := newEnv(t, true, map[string]string{"server/archive/boss_drops.json": `{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,8], "drop_merit_percent": 10}`})
	owner := e.owner()
	marie := e.as(owner, "marie", adminauth.RoleEditor)
	if r := marie.get("/restart"); !strings.Contains(r.body, "Nothing waits") || strings.Contains(r.body, "/restart/request") {
		t.Fatal("nothing waits: the page offers a request, or does not say it")
	}
	if r := marie.post("/restart", "/restart/request", url.Values{"note": {"x"}}); r.code != http.StatusConflict || !strings.Contains(r.body, "nothing to ask for") {
		t.Fatalf("request for nothing: %d", r.code)
	}
	if _, _, err := e.svc.Write(ctx, overlay.Actor{ID: 2, Login: "marie"}, overlay.OriginAdmin, "more merit", []overlay.Change{{Path: "server/archive/boss_drops.json",
		Content: []byte(`{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,8], "drop_merit_percent": 25}`), AnyBase: true}}); err != nil {
		t.Fatal(err)
	}
	r := owner.get("/restart")
	for _, want := range []string{"1 change waits", "By marie", "more merit", "Drop merit percent", "<del>10</del>", "<ins>25</ins>",
		"3 players are in the game now.", "Restart and put live", "After a server restart", "Undo this change before it goes live"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("page of the owner: %q missing", want)
		}
	}
	_, body, _ := strings.Cut(r.body, "<main")
	if n := strings.Count(body, "btn-gold"); n != 1 || strings.Contains(body, "server/archive/boss_drops.json</a>") {
		t.Errorf("%d gold button(s), want 1", n)
	}
	noInline(t, "/restart", r.body)
	if r = marie.get("/restart"); strings.Contains(r.body, "Restart and put live") || !strings.Contains(r.body, "Ask an owner to put this live") {
		t.Fatal("editor: no request offered")
	}
	// Too long: refused, the text stays.
	long := strings.Repeat("a", overlay.RequestNoteMax+1)
	if r = marie.post("/restart", "/restart/request", url.Values{"note": {long}}); r.code != http.StatusConflict || !strings.Contains(r.body, long) {
		t.Fatalf("note too long: %d", r.code)
	}
	if r = marie.post("/restart", "/restart/request", url.Values{"note": {"For tonight <b>"}}); r.code != http.StatusSeeOther || r.loc != "/restart?done=asked" {
		t.Fatalf("request: %d %s", r.code, r.loc)
	}
	if r = marie.get("/restart"); !strings.Contains(r.body, "Withdraw my request") || strings.Contains(r.body, "Ask an owner to put this live") {
		t.Error("the author does not see their request")
	}
	if r = owner.get("/restart"); !strings.Contains(r.body, "marie asks you") || !strings.Contains(r.body, "For tonight &lt;b&gt;") {
		t.Error("the owner does not see the request")
	}
	// Only an owner declines.
	if r = marie.post("/restart", "/restart/requests/1/decline", nil); r.code != http.StatusForbidden {
		t.Fatalf("editor declines: %d", r.code)
	}
	viewer := e.as(owner, "reader", adminauth.RoleViewer)
	if r = viewer.post("/restart", "/restart/request", nil); r.code != http.StatusForbidden {
		t.Fatalf("viewer asks: %d", r.code)
	}
	if r = owner.post("/restart", "/restart/requests/1/decline", url.Values{"reason": {"Tomorrow"}}); r.code != http.StatusSeeOther {
		t.Fatalf("decline: %d", r.code)
	}
	if r = owner.post("/restart", "/restart/requests/1/decline", nil); r.code != http.StatusConflict {
		t.Fatalf("declined twice: %d", r.code)
	}
	if r = marie.get("/restart"); !strings.Contains(r.body, "admin declined your request") || !strings.Contains(r.body, "Tomorrow") {
		t.Error("the author does not read the answer")
	}
	// A new request, withdrawn; another, answered by the restart.
	marie.post("/restart", "/restart/request", nil)
	if r = marie.post("/restart", "/restart/requests/2/withdraw", nil); r.code != http.StatusSeeOther {
		t.Fatalf("withdraw: %d", r.code)
	}
	marie.post("/restart", "/restart/request", nil)
	if r = owner.post("/restart", "/restart", nil); r.code != http.StatusOK || e.restarts != 1 {
		t.Fatalf("restart: %d", r.code)
	}
	if r = marie.get("/restart"); !strings.Contains(r.body, "admin restarted the server after your request") {
		t.Error("the author does not read that the server restarted")
	}
}

// TestHistoryWords: the versions as sentences, the difference as fields and values.
func TestHistoryWords(t *testing.T) {
	e := newEnv(t, false, map[string]string{"server/tuning.json": `{"capture_floor_pct": 5}`})
	b := e.owner()
	for _, pct := range []string{"10", "20"} {
		if _, _, err := e.svc.Write(ctx, overlay.Actor{ID: 1, Login: "admin"}, overlay.OriginAdmin, "try "+pct, []overlay.Change{{Path: "server/tuning.json",
			Content: []byte(`{"capture_floor_pct": ` + pct + `}`), AnyBase: true}}); err != nil {
			t.Fatal(err)
		}
	}
	vs, _ := e.svc.Versions(ctx, "server/tuning.json", 0)
	r := b.get("/overlay/file/server/tuning.json")
	for _, want := range []string{"admin changed it", "Changed outside the admin", "try 20", "in the file today", "See or go back"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("history: %q missing", want)
		}
	}
	r = b.get("/overlay/versions/" + itoa(vs[1].ID))
	for _, want := range []string{"try 10", "Capture floor pct", "<del>5</del>", "<ins>10</ins>", "<del>20</del>", "The file becomes again what it was",
		`aria-current="true">At once`, "raw differences"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("version: %q missing", want)
		}
	}
	noInline(t, "version", r.body)
}
