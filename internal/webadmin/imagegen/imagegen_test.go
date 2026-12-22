package imagegen

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	ig "bfserver/internal/imagegen"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func init() {
	audit.SetLogger(quiet)
	gme.SetLogger(quiet)
}

const (
	falKey  = "fal-test-key-id:fal-test-secret-0123"
	ownerPW = "owner passphrase one"
)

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

// provider is a fake provider: it draws a small PNG per image asked, after the release of the
// test when hold is set.
type provider struct {
	mu    sync.Mutex
	calls int
	keys  []string
	hold  chan struct{}
	// opaque: the generations come back opaque (a background removal: always transparent);
	// reqs: the requests received.
	opaque bool
	reqs   []ig.Request
}

func (p *provider) Name() string          { return "fal" }
func (p *provider) Label() string         { return "fal.ai" }
func (p *provider) Families() []ig.Family { return ig.NewFal().Families() }
func (p *provider) Generate(c context.Context, key string, req ig.Request) ([]ig.Image, error) {
	p.mu.Lock()
	p.calls++
	p.keys = append(p.keys, key)
	p.reqs = append(p.reqs, req)
	hold, opaque := p.hold, p.opaque && req.Family != "bria-rmbg"
	p.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-c.Done():
			return nil, c.Err()
		}
	}
	var out []ig.Image
	for i := range req.Images {
		if opaque {
			out = append(out, ig.Image{Data: opaquePNG(40+i, 32), ContentType: "image/png"})
			continue
		}
		out = append(out, ig.Image{Data: pngOf(40+i, 32), ContentType: "image/png"})
	}
	return out, nil
}
func (p *provider) CheckKey(_ context.Context, key, endpoint string) error {
	if key != falKey {
		return &ig.ProviderError{Status: 401, Msg: ig.ErrNoKey.Msg}
	}
	return nil
}
func (p *provider) Prices(context.Context, string, []string) (map[string]ig.ListedPrice, error) {
	return map[string]ig.ListedPrice{"fal-ai/nano-banana-pro/edit": {UnitPrice: 0.15, Unit: "images", Currency: "USD"}}, nil
}

func pngOf(w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range w {
		img.SetNRGBA(i, i%h, color.NRGBA{200, 10, uint8(i), 255})
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

type env struct {
	t     *testing.T
	srv   *httptest.Server
	auth  *adminauth.Service
	db    *db.DB
	svc   *ig.Service
	prov  *provider
	clock *clock
	pw    string
	root  string
	// drafts is the workshop (nil: none).
	drafts *fakeDrafts
}

// newEnv mounts the module with a running worker (run false: none), in the language lang
// (none: the default).
func newEnv(t *testing.T, run bool, lang ...string) *env {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	menv := &db.MigrationEnv{}
	gme.FillMigrationEnv(menv)
	cache.New().FillMigrationEnv(menv)
	if err := d.Migrate(ctx, menv); err != nil {
		t.Fatal(err)
	}
	clk := &clock{t: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)}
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
	e := &env{t: t, auth: auth, db: d, clock: clk, pw: gen, prov: &provider{}, root: t.TempDir()}
	drafts := func() Drafts {
		if e.drafts == nil {
			return nil
		}
		return e.drafts
	}
	e.svc = ig.New(ig.Config{Store: ig.NewStore(d, clk.now), Root: func() string { return e.root }, Providers: []ig.Provider{e.prov},
		Location: time.UTC, Log: quiet})
	if run {
		rctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { e.svc.Run(rctx); close(done) }()
		t.Cleanup(func() { cancel(); <-done })
		for deadline := time.Now().Add(5 * time.Second); !e.svc.Running(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("worker not started")
			}
		}
	}
	mod := Module(Config{Engine: eng, Service: e.svc, Log: quiet, Drafts: drafts})
	cfg := webadmin.Config{Auth: auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{mod, {}}}
	if len(lang) > 0 {
		cfg.Lang = lang[0]
	}
	srv, err := webadmin.New(cfg)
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

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func (e *env) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{e: e, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (b *browser) do(req *http.Request) resp {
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
	return b.do(req)
}

func (b *browser) send(path string, form url.Values) resp {
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.do(req)
}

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
	return b.send(path, form)
}

type file struct {
	name string
	data []byte
}

// upload sends a multipart form, as the generation form does.
func (b *browser) upload(from, path string, values url.Values, files ...file) resp {
	b.e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("csrf", b.csrf(from))
	for k, vs := range values {
		for _, v := range vs {
			_ = mw.WriteField(k, v)
		}
	}
	for _, f := range files {
		w, _ := mw.CreateFormFile("uploads", f.name)
		_, _ = w.Write(f.data)
	}
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return b.do(req)
}

func (e *env) login(login, pw, newPW string) *browser {
	e.t.Helper()
	b := e.browser()
	if r := b.send("/login", url.Values{"login": {login}, "password": {pw}}); r.code != http.StatusSeeOther {
		e.t.Fatalf("login %s: %d", login, r.code)
	}
	if r := b.post("/password", "/password", url.Values{"new": {newPW}, "confirm": {newPW}}); r.code != http.StatusSeeOther {
		e.t.Fatalf("forced change for %s: %d", login, r.code)
	}
	return b
}

func (e *env) owner() *browser { return e.login("admin", e.pw, ownerPW) }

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
	return e.login(login, pw, login+" passphrase two")
}

func (e *env) audits(action string) []string {
	e.t.Helper()
	res, err := e.db.Exec(ctx, "SELECT summary, before_json, after_json FROM admin_audit_log WHERE action = $1 ORDER BY id;", action)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for _, r := range res.Rows() {
		out = append(out, r.String("summary")+" "+r.String("before_json")+" "+r.String("after_json"))
	}
	return out
}

func (e *env) allAudit() string {
	e.t.Helper()
	res, err := e.db.Exec(ctx, "SELECT action, summary, before_json, after_json FROM admin_audit_log;")
	if err != nil {
		e.t.Fatal(err)
	}
	var b strings.Builder
	for _, r := range res.Rows() {
		b.WriteString(r.String("action") + r.String("summary") + r.String("before_json") + r.String("after_json") + "\n")
	}
	return b.String()
}

func (e *env) settings() ig.Settings {
	e.t.Helper()
	st, err := e.svc.Store().Settings(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

// settingsForm returns the fields of the settings page as the browser sends them.
var (
	inputRe  = regexp.MustCompile(`<input[^>]*name="([^"]+)"[^>]*>`)
	valueRe  = regexp.MustCompile(`value="([^"]*)"`)
	selectRe = regexp.MustCompile(`(?s)<select[^>]*name="([^"]+)"[^>]*>(.*?)</select>`)
	selRe    = regexp.MustCompile(`<option value="([^"]*)" selected>`)
)

func formOf(body string) url.Values {
	form := url.Values{}
	for _, m := range inputRe.FindAllStringSubmatch(body, -1) {
		if strings.Contains(m[0], `type="checkbox"`) && !strings.Contains(m[0], " checked") {
			continue
		}
		if m[1] == "csrf" {
			continue
		}
		v := ""
		if vm := valueRe.FindStringSubmatch(m[0]); vm != nil {
			v = vm[1]
		}
		form.Set(m[1], strings.ReplaceAll(v, "&#43;", "+"))
	}
	for _, m := range selectRe.FindAllStringSubmatch(body, -1) {
		if s := selRe.FindStringSubmatch(m[2]); s != nil {
			form.Set(m[1], s[1])
		}
	}
	return form
}

// saveKey saves the settings form with the key and the cap.
func (e *env) saveKey(b *browser, key, monthlyCap string) resp {
	e.t.Helper()
	page := b.get("/imagegen/settings")
	if page.code != http.StatusOK {
		e.t.Fatalf("settings form: %d", page.code)
	}
	form := formOf(page.body)
	form.Set("fal_key", key)
	form.Set("monthly_cap", monthlyCap)
	return b.post("/imagegen/settings", "/imagegen/settings", form)
}

var (
	inlineScript = regexp.MustCompile(`<script(?:\s[^>]*)?>`)
	styleAttr    = regexp.MustCompile(`\sstyle=`)
)

func checkPage(t *testing.T, name, body string) {
	t.Helper()
	for _, m := range inlineScript.FindAllString(body, -1) {
		if !strings.Contains(m, " src=") {
			t.Errorf("%s: inline script %s", name, m)
		}
	}
	if styleAttr.MatchString(body) {
		t.Errorf("%s: style attribute", name)
	}
	if strings.Contains(body, falKey) {
		t.Errorf("%s: the key is in the page", name)
	}
}

// TestPagesAndRights: who sees and does what.
func TestPagesAndRights(t *testing.T) {
	e := newEnv(t, true)
	owner := e.owner()
	r := owner.get("/imagegen")
	if r.code != http.StatusOK {
		t.Fatalf("index: %d\n%s", r.code, r.body)
	}
	for _, want := range []string{"Nothing can be drawn yet", "Open the settings", `href="/imagegen/settings"`, `href="/imagegen/generate"`, "No job yet",
		"fal-ai/nano-banana-pro/edit", "$0.00 of $20.00", "openai/gpt-image-2.6/flare/edit"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("index: %q missing", want)
		}
	}
	checkPage(t, "index", r.body)
	for _, p := range []string{"/imagegen/settings", "/imagegen/generate", "/imagegen/generate?model=gpt-image"} {
		r := owner.get(p)
		if r.code != http.StatusOK {
			t.Fatalf("%s: %d\n%s", p, r.code, r.body)
		}
		checkPage(t, p, r.body)
	}
	if r := owner.get("/imagegen/generate?model=gpt-image"); !strings.Contains(r.body, `name="size"`) || !strings.Contains(r.body, `name="transparent"`) ||
		strings.Contains(r.body, `name="aspect"`) {
		t.Error("gpt-image form: sizes and transparency expected, no aspect ratio")
	}
	if r := owner.get("/imagegen/generate"); !strings.Contains(r.body, `name="aspect"`) || strings.Contains(r.body, `name="transparent"`) ||
		!strings.Contains(r.body, "4K (price × 2)") || !strings.Contains(r.body, `data-ig-price="150000"`) || !strings.Contains(r.body, "$0.30") {
		t.Error("nano form: aspect ratios, resolutions, no transparency, estimate of 2 images")
	}
	if r := owner.get("/imagegen/imagegen.js"); r.code != http.StatusOK || !strings.HasPrefix(r.header.Get("Content-Type"), "text/javascript") ||
		!strings.Contains(r.body, "data-ig-poll") {
		t.Errorf("script: %d %q", r.code, r.header.Get("Content-Type"))
	}

	editor := e.as("editor", adminauth.RoleEditor)
	r = editor.get("/imagegen")
	if r.code != http.StatusOK || strings.Contains(r.body, `href="/imagegen/settings"`) || !strings.Contains(r.body, `href="/imagegen/generate"`) {
		t.Errorf("editor index: %d", r.code)
	}
	if r := editor.get("/imagegen/settings"); r.code != http.StatusForbidden {
		t.Errorf("editor settings: %d", r.code)
	}
	if r := editor.get("/imagegen/generate"); r.code != http.StatusOK {
		t.Errorf("editor generate form: %d", r.code)
	}
	if r := editor.post("/imagegen", "/imagegen/check", url.Values{}); r.code != http.StatusForbidden {
		t.Errorf("editor check: %d", r.code)
	}

	viewer := e.as("viewer", adminauth.RoleViewer)
	r = viewer.get("/imagegen")
	if r.code != http.StatusOK || strings.Contains(r.body, `href="/imagegen/settings"`) || strings.Contains(r.body, `href="/imagegen/generate"`) {
		t.Errorf("viewer index: %d", r.code)
	}
	for _, p := range []string{"/imagegen/settings", "/imagegen/generate"} {
		if r := viewer.get(p); r.code != http.StatusForbidden {
			t.Errorf("viewer %s: %d", p, r.code)
		}
	}
	if r := viewer.upload("/imagegen", "/imagegen/generate", url.Values{"model": {"nano-banana-pro"}}); r.code != http.StatusForbidden {
		t.Errorf("viewer generate: %d", r.code)
	}
	if r := viewer.post("/imagegen", "/imagegen/settings", url.Values{"fal_key": {falKey}}); r.code != http.StatusForbidden {
		t.Errorf("viewer save: %d", r.code)
	}
	if st := e.settings(); st.FalKey != "" || st.Revision != 0 {
		t.Errorf("settings written by a non-owner: revision %d", st.Revision)
	}
}

// TestSettingsKeyWriteOnly: the key is saved, never shown, never logged; the revision guards
// the form; the sensitive mode is required.
func TestSettingsKeyWriteOnly(t *testing.T) {
	e := newEnv(t, false)
	b := e.owner()
	if r := e.saveKey(b, falKey, "12.5"); r.code != http.StatusSeeOther || r.loc != "/imagegen?done=saved" {
		t.Fatalf("save: %d %q\n%s", r.code, r.loc, r.body)
	}
	st := e.settings()
	if st.FalKey != falKey || st.MonthlyCapMicros != 12_500_000 || st.Revision != 1 {
		t.Fatalf("saved: revision %d cap %d", st.Revision, st.MonthlyCapMicros)
	}
	r := b.get("/imagegen?done=saved")
	if !strings.Contains(r.body, "Settings saved.") || !strings.Contains(r.body, "stored in the database") {
		t.Error("index after save: notice or key source missing")
	}
	checkPage(t, "index", r.body)
	r = b.get("/imagegen/settings")
	checkPage(t, "settings", r.body)
	if !strings.Contains(r.body, "Remove the stored key") || !strings.Contains(r.body, `value="12.50"`) {
		t.Error("settings after save: remove box or cap missing")
	}
	audits := e.audits("imagegen.settings.update")
	if len(audits) != 1 || !strings.Contains(audits[0], `"fal_key"`) || !strings.Contains(audits[0], "monthly_cap_micros") {
		t.Errorf("audit: %v", audits)
	}
	if strings.Contains(e.allAudit(), falKey) || strings.Contains(e.allAudit(), "fal-test-secret") {
		t.Fatal("the key is in the audit log")
	}
	// Empty key: kept.
	if r := e.saveKey(b, "", "12.5"); r.code != http.StatusSeeOther {
		t.Fatalf("second save: %d", r.code)
	}
	if st := e.settings(); st.FalKey != falKey || st.Revision != 2 {
		t.Errorf("key not kept: revision %d", st.Revision)
	}
	// Stale form: 409.
	form := formOf(b.get("/imagegen/settings").body)
	form.Set("revision", "1")
	form.Set("monthly_cap", "30")
	if r := b.post("/imagegen/settings", "/imagegen/settings", form); r.code != http.StatusConflict ||
		!strings.Contains(r.body, "changed meanwhile") {
		t.Errorf("stale: %d", r.code)
	}
	// Rejected fields: 422, the typed key not shown back.
	form = formOf(b.get("/imagegen/settings").body)
	form.Set("monthly_cap", "lots")
	form.Set("fal_key", "another-new-key-424242")
	if r := b.post("/imagegen/settings", "/imagegen/settings", form); r.code != http.StatusUnprocessableEntity ||
		!strings.Contains(r.body, "The monthly cap is a number") || strings.Contains(r.body, "another-new-key-424242") {
		t.Errorf("invalid: %d", r.code)
	}
	// Remove the key.
	form = formOf(b.get("/imagegen/settings").body)
	form.Set("clear_fal_key", "1")
	if r := b.post("/imagegen/settings", "/imagegen/settings", form); r.code != http.StatusSeeOther {
		t.Fatalf("clear: %d", r.code)
	}
	if st := e.settings(); st.FalKey != "" {
		t.Error("key not removed")
	}
	// Sensitive mode.
	e.clock.add(11 * time.Minute)
	if r := b.get("/imagegen/settings"); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Errorf("form after 11 min: %d %q", r.code, r.loc)
	}
	if r := b.post("/imagegen", "/imagegen/settings", url.Values{"fal_key": {falKey}}); r.code != http.StatusSeeOther ||
		!strings.HasPrefix(r.loc, "/reauth") {
		t.Errorf("save after 11 min: %d %q", r.code, r.loc)
	}
	if r := b.post("/imagegen", "/imagegen/check", url.Values{}); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Errorf("check after 11 min: %d %q", r.code, r.loc)
	}
}

// TestCheckKey: the check shows the provider's answer and the listed prices.
func TestCheckKey(t *testing.T) {
	e := newEnv(t, false)
	b := e.owner()
	if r := b.post("/imagegen/settings", "/imagegen/check", url.Values{}); r.code != http.StatusOK || !strings.Contains(r.body, "No API key") {
		t.Errorf("check without key: %d", r.code)
	}
	e.saveKey(b, falKey, "20")
	r := b.post("/imagegen/settings", "/imagegen/check", url.Values{})
	if r.code != http.StatusOK || !strings.Contains(r.body, "The provider accepts the key") ||
		!strings.Contains(r.body, "listed by the provider: 0.15 USD per image") {
		t.Errorf("check: %d\n%s", r.code, r.body)
	}
	checkPage(t, "check", r.body)
}

// TestGenerateJob: the trial form sends a job; its page follows it; its images are served to
// the admin only, never cached; they can be deleted.
func TestGenerateJob(t *testing.T) {
	e := newEnv(t, true)
	b := e.owner()
	e.saveKey(b, falKey, "20")
	ref := pngOf(64, 64)
	e.prov.mu.Lock()
	e.prov.hold = make(chan struct{})
	e.prov.mu.Unlock()
	r := b.upload("/imagegen/generate", "/imagegen/generate", url.Values{"model": {"nano-banana-pro"}, "prompt": {"a knight, same style"},
		"images": {"2"}, "aspect": {"4:3"}, "resolution": {"1K"}}, file{"ref.png", ref})
	if r.code != http.StatusSeeOther || r.loc != "/imagegen/jobs/1" {
		t.Fatalf("generate: %d %q\n%s", r.code, r.loc, r.body)
	}
	audits := e.audits("workshop.imagegen.generate")
	if len(audits) != 1 || !strings.Contains(audits[0], `"estimated_cost_micro_usd":300000`) ||
		!strings.Contains(audits[0], `"endpoint":"fal-ai/nano-banana-pro/edit"`) || !strings.Contains(audits[0], `"references":["`) {
		t.Errorf("audit: %v", audits)
	}
	// Running: the page polls; the state endpoint answers JSON.
	r = b.get("/imagegen/jobs/1")
	if r.code != http.StatusOK || !strings.Contains(r.body, `data-ig-poll="/imagegen/jobs/1/state"`) || !strings.Contains(r.body, "imagegen.js?v=") {
		t.Errorf("job page while running: %d", r.code)
	}
	checkPage(t, "job", r.body)
	var state struct {
		State    string `json:"state"`
		Finished bool   `json:"finished"`
	}
	r = b.get("/imagegen/jobs/1/state")
	if json.Unmarshal([]byte(r.body), &state) != nil || state.Finished || !strings.HasPrefix(r.header.Get("Content-Type"), "application/json") {
		t.Errorf("state: %s", r.body)
	}
	if r := b.post("/imagegen/jobs/1", "/imagegen/jobs/1/delete", url.Values{}); r.code != http.StatusSeeOther {
		t.Errorf("delete while running: %d", r.code)
	}
	close(e.prov.hold)
	var j ig.Job
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		j, _ = e.svc.Store().Job(ctx, 1)
		if j.Finished() || time.Now().After(deadline) {
			break
		}
	}
	if j.State != ig.StateDone || len(j.Results) != 2 {
		t.Fatalf("job: %s %v", j.State, j.Error)
	}
	r = b.get("/imagegen/jobs/1")
	if !strings.Contains(r.body, "/imagegen/files/"+j.Results[0]+".thumb.png") || strings.Contains(r.body, "data-ig-poll") ||
		!strings.Contains(r.body, "/imagegen/jobs/1/delete") {
		t.Errorf("job page when done:\n%s", r.body)
	}
	// The deletion is under the grid, apart from the cards, and says it takes them all.
	if grid, foot := strings.Index(r.body, "</ul>"), strings.Index(r.body, `<div class="ig-job-foot">`); grid < 0 || foot < grid ||
		!strings.Contains(r.body, "2 image(s) in this job.") || !strings.Contains(r.body, "Delete all the images of the job") {
		t.Errorf("deletion of the job's images: grid %d, foot %d", grid, foot)
	}
	checkPage(t, "job done", r.body)
	if r := b.get("/imagegen"); !strings.Contains(r.body, "/imagegen/files/"+j.Results[1]+".thumb.png") || !strings.Contains(r.body, "$0.30 of $20.00") {
		t.Error("index: thumbnails or spending missing")
	}
	// Files: PNG, no-store, nosniff; bad names 404.
	f := b.get("/imagegen/files/" + j.Results[0] + ".png")
	if f.code != http.StatusOK || f.header.Get("Content-Type") != "image/png" || f.header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(f.header.Get("Cache-Control"), "no-store") || !bytes.Equal([]byte(f.body), pngOf(40, 32)) {
		t.Errorf("file: %d %v", f.code, f.header)
	}
	if f := b.get("/imagegen/files/" + j.Results[0] + ".json"); f.code != http.StatusOK || !strings.Contains(f.body, `"job": 1`) {
		t.Errorf("record: %d %s", f.code, f.body)
	}
	for _, bad := range []string{"x.png", j.Results[0] + ".gif", strings.ToUpper(j.Results[0]) + ".png", "..%2F..%2Fetc.png"} {
		if f := b.get("/imagegen/files/" + bad); f.code != http.StatusNotFound {
			t.Errorf("file %s: %d", bad, f.code)
		}
	}
	// A viewer sees the images, cannot delete them.
	viewer := e.as("viewer", adminauth.RoleViewer)
	if f := viewer.get("/imagegen/files/" + j.Results[0] + ".thumb.png"); f.code != http.StatusOK {
		t.Errorf("viewer thumbnail: %d", f.code)
	}
	if r := viewer.get("/imagegen/jobs/1"); strings.Contains(r.body, "/imagegen/jobs/1/delete") {
		t.Error("viewer: delete offered")
	}
	if r := viewer.post("/imagegen/jobs/1", "/imagegen/jobs/1/delete", url.Values{}); r.code != http.StatusForbidden {
		t.Errorf("viewer delete: %d", r.code)
	}
	// Signed out: nothing.
	if f := e.browser().get("/imagegen/files/" + j.Results[0] + ".png"); f.code == http.StatusOK {
		t.Error("image served to a stranger")
	}
	// Delete.
	if r := b.post("/imagegen/jobs/1", "/imagegen/jobs/1/delete", url.Values{}); r.code != http.StatusSeeOther || r.loc != "/imagegen/jobs/1?done=deleted" {
		t.Fatalf("delete: %d %q", r.code, r.loc)
	}
	if f := b.get("/imagegen/files/" + j.Results[0] + ".png"); f.code != http.StatusNotFound {
		t.Errorf("deleted file: %d", f.code)
	}
	if r := b.get("/imagegen/jobs/1?done=deleted"); !strings.Contains(r.body, "The images of the job were deleted.") {
		t.Error("deleted notice missing")
	}
	if a := e.audits("workshop.imagegen.delete"); len(a) != 1 || !strings.Contains(a[0], j.Results[0]) {
		t.Errorf("delete audit: %v", a)
	}
	if r := b.post("/imagegen/jobs/1", "/imagegen/jobs/1/delete", url.Values{}); r.loc != "/imagegen/jobs/1?done=already" {
		t.Errorf("second delete: %q", r.loc)
	}
	for _, p := range []string{"/imagegen/jobs/2", "/imagegen/jobs/x", "/imagegen/jobs/2/state"} {
		if r := b.get(p); r.code != http.StatusNotFound {
			t.Errorf("%s: %d", p, r.code)
		}
	}
	if strings.Contains(e.allAudit(), falKey) {
		t.Error("the key is in the audit log")
	}
	if e.prov.keys[0] != falKey {
		t.Error("the provider did not get the key")
	}
}

// TestGenerateRefusals: the form says why nothing was sent.
func TestGenerateRefusals(t *testing.T) {
	e := newEnv(t, true)
	b := e.owner()
	valid := func() url.Values {
		return url.Values{"model": {"nano-banana-pro"}, "prompt": {"a knight"}, "images": {"1"}, "aspect": {"1:1"}, "resolution": {"2K"}}
	}
	ref := file{"ref.png", pngOf(16, 16)}
	r := b.upload("/imagegen/generate", "/imagegen/generate", valid(), ref)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "No API key") {
		t.Errorf("no key: %d", r.code)
	}
	e.saveKey(b, falKey, "0")
	r = b.upload("/imagegen/generate", "/imagegen/generate", valid(), ref)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "The monthly cap is 0") {
		t.Errorf("cap 0: %d", r.code)
	}
	e.saveKey(b, "", "0.2")
	in := valid()
	in.Set("images", "2")
	r = b.upload("/imagegen/generate", "/imagegen/generate", in, ref)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Refused: this job ($0.30)") {
		t.Errorf("over the cap: %d\n%s", r.code, r.body)
	}
	in = valid()
	in.Set("prompt", "x")
	in.Set("aspect", "9:9")
	r = b.upload("/imagegen/generate", "/imagegen/generate", in)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "The text is 3 to 4000 characters.") ||
		!strings.Contains(r.body, "Choose one of the aspect ratios") || !strings.Contains(r.body, `id="prompt-err"`) {
		t.Errorf("fields: %d\n%s", r.code, r.body)
	}
	checkPage(t, "refused form", r.body)
	r = b.upload("/imagegen/generate", "/imagegen/generate", valid(), file{"x.gif", []byte("GIF89a")})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "x.gif: Not a PNG or JPEG image.") {
		t.Errorf("bad upload: %d", r.code)
	}
	if n, _, _ := e.svc.Store().Jobs(ctx, 0, 10, 0); len(n) != 0 {
		t.Errorf("%d jobs written", len(n))
	}
	if a := e.audits("workshop.imagegen.generate"); len(a) != 0 {
		t.Errorf("refused jobs audited: %v", a)
	}
}

// TestWorkerStopped: without the worker the pages say so and the form refuses.
func TestWorkerStopped(t *testing.T) {
	e := newEnv(t, false)
	b := e.owner()
	e.saveKey(b, falKey, "20")
	if r := b.get("/imagegen"); !strings.Contains(r.body, "The generation worker is not running") {
		t.Error("index: worker warning missing")
	}
	r := b.upload("/imagegen/generate", "/imagegen/generate", url.Values{"model": {"nano-banana-pro"}, "prompt": {"a knight"},
		"images": {"1"}}, file{"ref.png", pngOf(16, 16)})
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, "The generation worker is not running.") {
		t.Errorf("generate: %d", r.code)
	}
}

// TestFrench: the pages in French, amounts included.
func TestFrench(t *testing.T) {
	e := newEnv(t, true, "fr")
	b := e.owner()
	r := b.get("/imagegen")
	if !strings.Contains(r.body, "Génération d&#39;images") || !strings.Contains(r.body, "0,00 $ sur 20,00 $") {
		t.Errorf("index in French:\n%s", r.body)
	}
	if r = b.get("/imagegen/generate"); !strings.Contains(r.body, "Coût estimé de cette tâche") || !strings.Contains(r.body, "0,30 $") ||
		!strings.Contains(r.body, `data-ig-lang="fr"`) {
		t.Error("form in French")
	}
}

// TestSettingsModels: a model added and made the default in one save; a removed row stays
// checked when the form comes back with an error.
func TestSettingsModels(t *testing.T) {
	e := newEnv(t, false)
	b := e.owner()
	page := b.get("/imagegen/settings")
	form := formOf(page.body)
	if form.Get("models_count") != "5" || form.Get("model_new_4") != "1" || form.Get("cutout_model") != "cutout" {
		t.Fatalf("form: %v", form)
	}
	// The background removal model is offered for its own setting only.
	if strings.Contains(page.body, `<option value="cutout" selected>Bria`) == false ||
		strings.Count(page.body, `<option value="cutout"`) != 1 {
		t.Error("the background removal model is not (only) in its own select")
	}
	form.Set("model_id_4", "nano-4k")
	form.Set("model_label_4", "Nano 4K")
	form.Set("model_family_4", "nano-banana-pro")
	form.Set("model_endpoint_4", "fal-ai/nano-banana-pro/edit")
	form.Set("model_price_4", "0,30")
	form.Set("model_enabled_4", "1")
	form.Set("default_model", "nano-4k")
	if r := b.post("/imagegen/settings", "/imagegen/settings", form); r.code != http.StatusSeeOther {
		t.Fatalf("save: %d\n%s", r.code, r.body)
	}
	st := e.settings()
	if m, ok := st.Model("nano-4k"); !ok || m.PriceMicros != 300_000 || st.DefaultModel != "nano-4k" || len(st.Models) != 5 ||
		st.CutoutModel != "cutout" {
		t.Fatalf("settings: %+v", st)
	}
	if r := b.get("/imagegen/generate"); !strings.Contains(r.body, `name="model" value="nano-4k"`) {
		t.Error("the form does not open on the new default model")
	}
	form = formOf(b.get("/imagegen/settings").body)
	form.Set("model_remove_1", "1")
	form.Set("monthly_cap", "-3")
	r := b.post("/imagegen/settings", "/imagegen/settings", form)
	if r.code != http.StatusUnprocessableEntity || !strings.Contains(r.body, `name="model_remove_1" value="1" checked`) {
		t.Errorf("rejected form: %d", r.code)
	}
	if len(e.settings().Models) != 5 {
		t.Error("a rejected form removed a model")
	}
}
