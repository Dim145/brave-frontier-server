package gifts

import (
	"context"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
	"unsafe"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/catalog"
	"bfserver/internal/db"
	"bfserver/internal/diag"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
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
	gme.SetLogger(quiet)
}

var testNow = time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)

func setCacheField(t *testing.T, c *cache.ServerCache, name string, value any) {
	t.Helper()
	f := reflect.ValueOf(c).Elem().FieldByName(name)
	if !f.IsValid() {
		t.Fatalf("cache: no field %s", name)
	}
	reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Set(reflect.ValueOf(value))
}

type env struct {
	t    *testing.T
	srv  *httptest.Server
	auth *adminauth.Service
	core *admincore.Service
	svc  *overlay.Service
	db   *db.DB
	root string
	pw   string
}

// newEnv sets up a fresh database (players P1 Alice level 12, P2 Bob level 40, P3 Cid in
// Sandbox mode), with the module mounted; the scheduler is replaced by an immediate pass.
func newEnv(t *testing.T) *env {
	t.Helper()
	// The game cache: what the dry-run validators and the gifts consult.
	items := []packets.ItemMst{{ID: 20000, Name: "Cure"}, {ID: 21000, Name: "Potion"}}
	c := cache.New()
	setCacheField(t, c, "itemMst", items)
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })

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
	for _, sql := range []string{
		"INSERT INTO gumi_live_users (id, last_login_at) VALUES ('G1', 0), ('G2', 0), ('G3', 0);",
		"INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ('P1', 'G1', '', 'Alice', 12), ('P2', 'G2', '', 'Bob', 40), ('P3', 'G3', '', 'Cid', 5);",
		"UPDATE user_info SET friend_id = '271828182' WHERE id = 'P1';",
		"UPDATE user_info SET sandbox_at = 5 WHERE id = 'P3';",
	} {
		if _, err := d.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	now := func() time.Time { return testNow }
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
	snap := catalog.Build(catalog.Sources{Items: items})
	e := &env{t: t, auth: auth, db: d, root: filepath.Join(dir, "balance"), pw: gen}
	e.core = admincore.New(admincore.Options{DB: d, Log: quiet, Now: now})
	e.svc = overlay.New(overlay.Config{Root: e.root, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: d, Log: quiet, Now: now})
	mod := Module(Config{Engine: eng, Core: e.core, Overlay: func() *overlay.Service { return e.svc }, Catalog: func() *catalog.Snapshot { return snap },
		HasContent: func(string) bool { return true }, Diag: diag.New(diag.Config{DB: d, Core: e.core, Log: quiet}),
		Kick: func() { _, _ = e.core.RunDueCampaigns(ctx, false) }, Log: quiet, Now: now})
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
	code    int
	loc     string
	refresh string
	body    string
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
	return resp{code: res.StatusCode, loc: res.Header.Get("Location"), refresh: res.Header.Get("Refresh"), body: string(data)}
}

func (b *browser) get(path string) resp {
	req, _ := http.NewRequest(http.MethodGet, b.e.srv.URL+path, nil)
	return b.send(req)
}

var (
	csrfRe   = regexp.MustCompile(`name="csrf" value="([^"]+)"`)
	baseRe   = regexp.MustCompile(`name="base" value="([^"]*)"`)
	seenRe   = regexp.MustCompile(`name="seen" value="([0-9a-f]+)"`)
	scriptRe = regexp.MustCompile(`<script[^>]*>`)
)

func (b *browser) post(from, path string, form url.Values) resp {
	b.e.t.Helper()
	page := b.get(from).body
	m := csrfRe.FindStringSubmatch(page)
	if m == nil {
		b.e.t.Fatalf("no CSRF token on %s", from)
	}
	form.Set("csrf", m[1])
	if _, given := form["base"]; !given {
		if bm := baseRe.FindStringSubmatch(page); bm != nil {
			form.Set("base", bm[1])
		}
	}
	if _, given := form["seen"]; !given {
		if sm := seenRe.FindStringSubmatch(page); sm != nil {
			form.Set("seen", sm[1])
		}
	}
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.send(req)
}

func (e *env) login(login, pw, newPw string) *browser {
	e.t.Helper()
	b := e.browser()
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/login", strings.NewReader(url.Values{"login": {login}, "password": {pw}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if r := b.send(req); r.code != http.StatusSeeOther {
		e.t.Fatalf("login of %s: %d", login, r.code)
	}
	if r := b.post("/password", "/password", url.Values{"new": {newPw}, "confirm": {newPw}}); r.code != http.StatusSeeOther {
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

func (e *env) read(p string) string {
	b, _ := os.ReadFile(filepath.Join(e.root, p))
	return string(b)
}

func (e *env) count(sql string, args ...any) int64 {
	e.t.Helper()
	res, err := e.db.Exec(ctx, sql, args...)
	if err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
	return res.At(0).Int64("n")
}

// checkPage checks the expected status, no inline style or script, and the wanted texts.
func checkPage(t *testing.T, label string, r resp, code int, want ...string) {
	t.Helper()
	if r.code != code {
		t.Fatalf("%s: %d, want %d\n%s", label, r.code, code, r.body)
	}
	if strings.Contains(r.body, " style=") {
		t.Errorf("%s: inline style", label)
	}
	for _, s := range scriptRe.FindAllString(r.body, -1) {
		if !strings.Contains(s, "src=") {
			t.Errorf("%s: inline script %s", label, s)
		}
	}
	plain := html.UnescapeString(r.body)
	for _, w := range want {
		if !strings.Contains(r.body, w) && !strings.Contains(plain, w) {
			t.Errorf("%s: \"%s\" missing", label, w)
		}
	}
}

// draft prepares a draft through the journey's pages, up to the last step; it returns its id.
// what, who and when are the fields of the first three steps.
func (b *browser) draft(what, who, when url.Values) string {
	b.e.t.Helper()
	r := b.post("/gifts/new", "/gifts/new", what)
	id, ok := strings.CutSuffix(strings.TrimPrefix(r.loc, "/gifts/campaigns/"), "/who")
	if r.code != http.StatusSeeOther || !ok {
		b.e.t.Fatalf("step What: %d %s\n%s", r.code, r.loc, r.body)
	}
	base := "/gifts/campaigns/" + id
	if r = b.post(base+"/who", base+"/who", who); r.code != http.StatusSeeOther || r.loc != base+"/when" {
		b.e.t.Fatalf("step Who: %d %s\n%s", r.code, r.loc, r.body)
	}
	if r = b.post(base+"/when", base+"/when", when); r.code != http.StatusSeeOther || r.loc != base+"/check" {
		b.e.t.Fatalf("step When: %d %s\n%s", r.code, r.loc, r.body)
	}
	return id
}

func gemsOf(title, n string) url.Values {
	return url.Values{"title": {title}, "lot0_type": {"gems"}, "lot0_n": {n}}
}

func TestCampaignPages(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "empty list", b.get("/gifts"), 200, "Gifts and campaigns", "No campaigns", "Christmas", "Apology", "Welcome", "Give a gift")
	checkPage(t, "first step", b.get("/gifts/new"), 200, "Give a gift", "Start from a model", "No gift yet", `value="add:gems"`, `value="add:summoner_arm"`,
		"Nothing goes out before the last step.", `src="/gifts/journey.js?v=`)
	// The models fill in the gifts and the message.
	checkPage(t, "outage model", b.get("/gifts/new?template=outage"), 200, `name="lot0_type" value="gems"`, `name="lot1_type" value="zel"`, `value="50000"`,
		"Sorry for the downtime! Thank you for your patience.</textarea>", `name="template" value="outage"`)
	checkPage(t, "unknown campaign", b.get("/gifts/campaigns/99"), 404, "Campaign not found")
	checkPage(t, "invalid id", b.get("/gifts/campaigns/abc"), 404, "Campaign not found")
	if r := b.get("/gifts/journey.js"); r.code != 200 || !strings.Contains(r.body, "data-gift-journey") {
		t.Errorf("script: %d", r.code)
	}
	// A viewer sees the list, without being able to create.
	v := e.viewer()
	page := v.get("/gifts")
	checkPage(t, "viewer's list", page, 200, "No campaigns")
	if strings.Contains(page.body, "Start from a model") || strings.Contains(page.body, `href="/gifts/new"`) {
		t.Errorf("the viewer sees the write actions")
	}
	if r := v.get("/gifts/new"); r.code != http.StatusForbidden {
		t.Errorf("journey for a viewer: %d", r.code)
	}
}

func TestCampaignFlow(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	what := func(title string) url.Values {
		return url.Values{"title": {title}, "description": {"Sorry!"}, "lot0_type": {"gems"}, "lot0_n": {"3"}, "lot1_type": {"zel"}, "lot1_n": {"5 000"},
			"lot2_type": {"item"}, "lot2_id": {"21000"}, "lot2_n": {"2"}}
	}
	if id := b.draft(what("Outage of the 11th"), url.Values{"audience": {"all"}}, url.Values{"rhythm": {"now"}}); id != "1" {
		t.Fatalf("draft %s", id)
	}
	r := b.get("/gifts/campaigns/1")
	checkPage(t, "draft page", r, 200, "Outage of the 11th", "Draft", "Nothing has gone out.", "3 gems", "5,000 zel", "2 Potion", "All players", "Sandbox mode excluded", "Resume", "Alice", "Bob")
	if r.refresh != "" || strings.Contains(r.body, ">Cid<") {
		t.Errorf("draft page: refresh %q, or the Sandbox player listed", r.refresh)
	}
	// The first step again, on the draft.
	checkPage(t, "first step of the draft", b.get("/gifts/campaigns/1/edit"), 200, `value="Outage of the 11th"`, `value="21000"`, "Potion", "for 2 players")
	if r = b.post("/gifts/campaigns/1/edit", "/gifts/campaigns/1/edit", what("Outage of the 12th")); r.code != http.StatusSeeOther {
		t.Fatalf("edit: %d\n%s", r.code, r.body)
	}
	// Sending: the scheduler (immediate here) serves the two players outside Sandbox.
	if r = b.post("/gifts/campaigns/1/check", "/gifts/campaigns/1/launch", url.Values{}); r.code != http.StatusSeeOther || r.loc != "/gifts/campaigns/1/next" {
		t.Fatalf("launch: %d %s\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "and now", b.get(r.loc), 200, "Your gift is on its way", "And now?", "/news/announce?model=gift", "/notifications?category=gift", "/calendar",
		url.QueryEscape("A gift is waiting for you: 3 gems, 5,000 zel and 2 Potion."))
	if n := e.count("SELECT COUNT(*) AS n FROM user_presents WHERE description = 'Sorry!';"); n != 6 {
		t.Fatalf("gifts in the boxes: %d, want 6", n)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM user_presents WHERE user_id = 'P3';"); n != 0 {
		t.Errorf("the player in Sandbox mode received %d gift(s)", n)
	}
	r = b.get("/gifts/campaigns/1")
	checkPage(t, "done page", r, 200, "Outage of the 12th", "Ended", "2 of 2 players received it.", "0 of the 6 gifts have been claimed so far", "Cancel and withdraw the unclaimed gifts")
	if strings.Contains(r.body, "/gifts/campaigns/1/launch") {
		t.Errorf("a done campaign can be launched again")
	}
	if r = b.get("/gifts/campaigns/1/edit"); r.code != http.StatusSeeOther {
		t.Errorf("first step of a done campaign: %d", r.code)
	}
	if r = b.post("/gifts/campaigns/1", "/gifts/campaigns/1/launch", url.Values{}); r.code != http.StatusConflict {
		t.Errorf("second launch: %d", r.code)
	}
	checkPage(t, "list", b.get("/gifts"), 200, "Outage of the 12th", "Ended", "All players", "3 gems, 5,000 zel and 2 Potion")
	// Cancellation: Alice has claimed her gems; everything else leaves the boxes.
	if _, err := e.db.Exec(ctx, "UPDATE user_presents SET is_receipt = 1 WHERE user_id = 'P1' AND present_type = 8;"); err != nil {
		t.Fatal(err)
	}
	if r = b.post("/gifts/campaigns/1", "/gifts/campaigns/1/cancel", url.Values{}); r.code != http.StatusSeeOther || r.loc != "/gifts/campaigns/1?done=cancelled" {
		t.Fatalf("cancellation: %d %s\n%s", r.code, r.loc, r.body)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM user_presents WHERE description = 'Sorry!';"); n != 1 {
		t.Errorf("after the cancellation: %d gift(s), want only the claimed one", n)
	}
	checkPage(t, "cancelled page", b.get("/gifts/campaigns/1"), 200, "Cancelled. 1 gift had been claimed", "Withdrawn", "Give the same again")
	if r = b.post("/gifts/campaigns/1", "/gifts/campaigns/1/cancel", url.Values{}); r.code != http.StatusConflict {
		t.Errorf("second cancellation: %d", r.code)
	}
	if r = b.post("/gifts/campaigns/1", "/gifts/campaigns/1/exploser", url.Values{}); r.code != http.StatusNotFound {
		t.Errorf("unknown action: %d", r.code)
	}
	// Audit log: the draft, the start and the cancellation in the account's name; the batches
	// in the server's name.
	for action, actor := range map[string]string{"gifts.campaign.create": audit.ActorAdmin, "gifts.campaign.start": audit.ActorAdmin,
		"gifts.campaign.cancel": audit.ActorAdmin, "gifts.campaign.deliver": audit.ActorSystem, "gifts.campaign.withdraw": audit.ActorSystem} {
		recs, _ := audit.List(ctx, e.db, audit.Filter{Action: action, Result: audit.ResultOK, Limit: 10})
		if len(recs) == 0 || recs[0].ActorKind != actor {
			t.Errorf("audit log %s: %+v", action, recs)
		}
	}
}

func TestCampaignSchedule(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	local := testNow.Add(2 * time.Hour).In(gme.LocalZone())
	dated := url.Values{"rhythm": {"once"}, "day": {local.Format(time.DateOnly)}, "time": {local.Format("15:04")}}
	b.draft(gemsOf("Party", "1"), url.Values{"audience": {"filters"}, "min_level": {"20"}}, dated)
	checkPage(t, "schedulable draft", b.get("/gifts/campaigns/1"), 200, "Goes out", "Level 20 at least", "not scheduled yet</span>")
	r := b.post("/gifts/campaigns/1/check", "/gifts/campaigns/1/schedule", url.Values{})
	if r.code != http.StatusSeeOther || r.loc != "/gifts/campaigns/1/next" {
		t.Fatalf("scheduling: %d %s", r.code, r.loc)
	}
	checkPage(t, "and now", b.get(r.loc), 200, "Your gift is scheduled", "You can cancel until", "See it or cancel it")
	// Waking the scheduler does not launch a campaign whose time has not come.
	if n := e.count("SELECT COUNT(*) AS n FROM user_presents;"); n != 0 {
		t.Fatalf("the scheduled campaign went out: %d gift(s)", n)
	}
	checkPage(t, "scheduled page", b.get("/gifts/campaigns/1"), 200, "Scheduled", "Back to draft", "Send without waiting", "Everything is ready.")
	if strings.Contains(b.get("/gifts/campaigns/1").body, "not scheduled yet") {
		t.Error("scheduled campaign shown as not scheduled")
	}
	if r = b.post("/gifts/campaigns/1", "/gifts/campaigns/1/draft", url.Values{}); r.code != http.StatusSeeOther {
		t.Fatalf("back to draft: %d", r.code)
	}
	// A draft without a time cannot be scheduled.
	if r = b.post("/gifts/campaigns/1/when", "/gifts/campaigns/1/when", url.Values{"rhythm": {"now"}}); r.code != http.StatusSeeOther {
		t.Fatalf("edit: %d\n%s", r.code, r.body)
	}
	r = b.post("/gifts/campaigns/1/check", "/gifts/campaigns/1/schedule", url.Values{})
	checkPage(t, "scheduling without a time", r, 422, "Rejected: the start time is past or missing")
	// A campaign that targets nobody does not go out.
	if r = b.post("/gifts/campaigns/1/who", "/gifts/campaigns/1/who", url.Values{"audience": {"filters"}, "min_level": {"900"}}); r.code != http.StatusSeeOther {
		t.Fatalf("edit: %d", r.code)
	}
	r = b.get("/gifts/campaigns/1/check")
	checkPage(t, "nobody", r, 200, "Nobody would receive it", "Fix the point in red first.")
	if strings.Contains(r.body, "Send now to") {
		t.Error("a campaign for nobody can be sent")
	}
	r = b.post("/gifts/campaigns/1/check", "/gifts/campaigns/1/launch", url.Values{})
	checkPage(t, "launch without a player", r, 422, "Rejected: no player matches these criteria")
	// A viewer launches nothing.
	v := e.viewer()
	if r = v.post("/gifts/campaigns/1", "/gifts/campaigns/1/launch", url.Values{}); r.code != http.StatusForbidden {
		t.Errorf("launch by a viewer: %d", r.code)
	}
	// Running: the page reloads by itself.
	if _, err := e.db.Exec(ctx, "UPDATE admin_gift_campaigns SET state = 'running', started_at = 5 WHERE id = 1;"); err != nil {
		t.Fatal(err)
	}
	r = b.get("/gifts/campaigns/1")
	checkPage(t, "running page", r, 200, "Sending in progress", "This page reloads every 3 seconds")
	if r.refresh != "3; url=/gifts/campaigns/1" {
		t.Errorf("reload: %q", r.refresh)
	}
}

func (e *env) write(p, text string) {
	e.t.Helper()
	path := filepath.Join(e.root, p)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func TestSettingsPages(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "settings", b.get("/gifts/settings"), 200, "Fusion and capture settings", "hot-reloaded", "SP chance on fusion (%)",
		"empty: 20.", "Omni line (8) (%)", "Check without saving", ">Save</button>", "At once", "Technical details", "No file in the overlay")
	checkPage(t, "capture", b.get("/gifts/capture"), 200, "Capture by unit and by mission", "New rule", `data-picker="/search/missions"`)
	checkPage(t, "starter pack", b.get("/gifts/starter"), 200, "Starter pack", `name="gems" value="5"`, `name="zel" value="10000"`,
		`name="item0_text" value="20000"`, "<strong>Cure</strong>", "more row(s)", "What a new player finds")
	checkPage(t, "boss", b.get("/gifts/boss"), 200, "Boss captures", "read at startup", "After a server restart", `name="chance5" value="15"`, `name="merit" value="25"`)
	// A viewer reads, without write buttons, and cannot write anything.
	v := e.viewer()
	page := v.get("/gifts/settings")
	checkPage(t, "viewer's settings", page, 200, "SP chance on fusion (%)", "Read-only: your role does not change the settings.", " readonly")
	if strings.Contains(page.body, "Check without saving") {
		t.Errorf("the viewer sees the write buttons")
	}
	if r := v.post("/gifts/settings", "/gifts/settings", url.Values{"op": {"save"}, "capture_floor_pct": {"50"}}); r.code != http.StatusForbidden {
		t.Errorf("write by a viewer: %d", r.code)
	}
}

func TestTuningEditor(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	const path = "/gifts/settings"
	// Dry-run validation: the preview, nothing written.
	r := b.post(path, path, url.Values{"op": {"check"}, "fusion_sp_chance_pct": {"35"}, "capture_floor_pct": {"55"}})
	checkPage(t, "dry-run validation", r, 200, "Preview", "as soon as it is written, without a restart", "server/tuning.json", `value="35"`)
	if e.read("server/tuning.json") != "" {
		t.Fatal("the dry-run validation wrote the file")
	}
	// Bounds: outside 0 to 100, non-integer floor, forced list.
	r = b.post(path, path, url.Values{"op": {"save"}, "fusion_sp_chance_pct": {"101"}, "capture_floor_pct": {"12,5"}, "dup_evo_enabled": {"2"},
		"boss_drop_pct_r8": {"-1"}})
	checkPage(t, "bounds", r, 422, "SP chance on fusion (%): a number from 0 to 100.", "Capture floor (%): a whole number from 0 to 100.",
		"Evolution by duplicate: pick a value from the list.", `value="101"`)
	if e.read("server/tuning.json") != "" {
		t.Fatal("a rejection wrote the file")
	}
	// Write: the keys in the server's order, empty fields absent.
	r = b.post(path, path, url.Values{"op": {"save"}, "fusion_sp_chance_pct": {"35,5"}, "dup_evo_enabled": {"0"}, "capture_floor_pct": {"55"},
		"boss_drop_pct_r7": {"10"}})
	if r.code != http.StatusSeeOther || r.loc != path+"?done=saved" {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, r.body)
	}
	want := "{\n  \"fusion_sp_chance_pct\": 35.5,\n  \"dup_evo_enabled\": 0,\n  \"capture_floor_pct\": 55,\n  \"boss_drop_pct_r7\": 10\n}\n"
	if got := e.read("server/tuning.json"); got != want {
		t.Fatalf("tuning.json:\n%s\nwant:\n%s", got, want)
	}
	if tune, why := forge.ValidateTuning([]byte(want)); why != "" || tune.FusionSpChancePct != 35.5 || tune.DupEvoEnabled || tune.CaptureFloorPct != 55 || tune.BossDropPct[7] == nil {
		t.Errorf("the server does not read the written file: %+v %s", tune, why)
	}
	checkPage(t, "reread", b.get(path+"?done=saved"), 200, "Your settings are saved.", `value="undo"`, `name="fusion_sp_chance_pct" value="35.5"`,
		`<option value="0" selected>forbidden</option>`, "Back to the server's values")
	// Identical: nothing is rewritten. An unknown key written by another tool is kept.
	same := url.Values{"op": {"save"}, "fusion_sp_chance_pct": {"35.5"}, "dup_evo_enabled": {"0"}, "capture_floor_pct": {"55"}, "boss_drop_pct_r7": {"10"}}
	if r = b.post(path, path, same); r.code != http.StatusSeeOther || r.loc != path+"?done=unchanged" {
		t.Fatalf("identical: %d %s", r.code, r.loc)
	}
	e.write("server/tuning.json", `{"capture_floor_pct": 45, "future_key": [1, 2]}`)
	if r = b.post(path, path, url.Values{"op": {"save"}, "capture_floor_pct": {"60"}}); r.code != http.StatusSeeOther {
		t.Fatalf("unknown key: %d\n%s", r.code, r.body)
	}
	if got := e.read("server/tuning.json"); got != "{\n  \"capture_floor_pct\": 60,\n  \"future_key\": [1,2]\n}\n" {
		t.Errorf("unknown key lost: %s", got)
	}
	// Conflict: the file has changed since the page was opened.
	stale := url.Values{"op": {"save"}, "capture_floor_pct": {"61"}, "base": {"0000"}}
	r = b.post(path, path, stale)
	checkPage(t, "conflict", r, 409, "Conflict: the file changed")
	// Reset to defaults: the file leaves the overlay.
	if r = b.post(path, path, url.Values{"op": {"default"}}); r.code != http.StatusSeeOther || r.loc != path+"?done=default" {
		t.Fatalf("defaults: %d %s\n%s", r.code, r.loc, r.body)
	}
	if _, err := os.Stat(filepath.Join(e.root, "server/tuning.json")); !os.IsNotExist(err) {
		t.Errorf("the file stayed: %v", err)
	}
	// All empty: nothing to write, no file created.
	if r = b.post(path, path, url.Values{"op": {"save"}}); r.code != http.StatusSeeOther || r.loc != path+"?done=unchanged" {
		t.Fatalf("all empty: %d %s", r.code, r.loc)
	}
	// A file the form cannot read sends the user to expert mode.
	e.write("server/tuning.json", `{"capture_floor_pct": "beaucoup"}`)
	checkPage(t, "expert mode", b.get(path), 409, "File to edit in expert mode", "/overlay/edit/server/tuning.json")
	if recs, _ := audit.List(ctx, e.db, audit.Filter{Action: "overlay.write", Limit: 10}); len(recs) < 2 {
		t.Errorf("audit log of the writes: %d", len(recs))
	}
}

func TestBossAndCaptureEditors(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	// Boss: nine chances (index 0 unused), the value, the note.
	boss := url.Values{"op": {"save"}, "merit": {"30"}, "note": {"test"}}
	for i, v := range []string{"30", "25", "20", "20", "15", "8", "4", "2"} {
		boss.Set("chance"+string(rune('1'+i)), v)
	}
	r := b.post("/gifts/boss", "/gifts/boss", boss)
	if r.code != http.StatusSeeOther {
		t.Fatalf("boss: %d\n%s", r.code, r.body)
	}
	want := "{\n  \"chance_by_line_rarity\": [0, 30, 25, 20, 20, 15, 8, 4, 2],\n  \"drop_merit_percent\": 30,\n  \"note\": \"test\"\n}\n"
	if got := e.read("server/archive/boss_drops.json"); got != want {
		t.Fatalf("boss_drops.json :\n%s", got)
	}
	checkPage(t, "boss pending", b.get("/gifts/boss"), 200, "Pending restart", `name="chance1" value="30"`, `value="test"`)
	boss.Set("chance3", "")
	boss.Set("merit", "250")
	checkPage(t, "boss out of bounds", b.post("/gifts/boss", "/gifts/boss", boss), 422, "3★ line: a whole number from 0 to 100.",
		"Value of a captured copy: a whole number from 0 to 100.")

	// Capture: a unit rule, a mission rule; rejection; removal.
	const path = "/gifts/capture"
	rules := url.Values{"op": {"save"}, "rules": {"3"},
		"rule0_unit_text": {"10011"}, "rule0_enabled": {"0"},
		"rule1_unit": {"10012"}, "rule1_mission_text": {"1001"}, "rule1_enabled": {"1"}, "rule1_rate": {"25"}}
	if r = b.post(path, path, rules); r.code != http.StatusSeeOther {
		t.Fatalf("capture: %d\n%s", r.code, r.body)
	}
	want = "{\n  \"units\": {\n    \"10011\": {\"enabled\": false}\n  },\n  \"missions\": {\n    \"1001\": {\n      \"10012\": {\"enabled\": true, \"rate\": 25}\n    }\n  }\n}\n"
	if got := e.read("server/capture.json"); got != want {
		t.Fatalf("capture.json:\n%s\nwant:\n%s", got, want)
	}
	if c, why := forge.ValidateCapture([]byte(want)); why != "" || len(c.Units) != 1 || len(c.Missions[1001]) != 1 {
		t.Errorf("the server does not read the written file: %+v %s", c, why)
	}
	page := b.get(path)
	checkPage(t, "capture reread", page, 200, `name="rule0_unit_text" value="10011"`, `name="rule1_mission_text" value="1001"`, `name="rule1_rate"`,
		"Remove this rule", `name="rules" value="5"`)
	bad := url.Values{"op": {"save"}, "rules": {"3"}, "rule0_unit_text": {"10011"}, "rule1_unit_text": {"10011"}, "rule1_rate": {"25"},
		"rule2_mission_text": {"1001"}, "rule2_rate": {"120"}}
	checkPage(t, "capture rejected", b.post(path, path, bad), 422, "Rule 1: say whether capture is allowed, or give a rate.",
		"Rule 2: this unit already has a rule for this mission.", "Rule 3: pick the unit", "Rule 3: the rate is a whole number from 0 to 100, or empty.")
	// X39: a first capture guaranteed; only with a mission; the box reads back ticked.
	first := url.Values{"op": {"save"}, "rules": {"2"}, "rule0_unit_text": {"10011"}, "rule0_enabled": {"0"},
		"rule1_unit_text": {"10012"}, "rule1_first": {"1"}, "rule1_rate": {"0"}}
	checkPage(t, "first capture without a mission", b.post(path, path, first), 422, "Rule 2: a guaranteed first capture needs a mission.",
		`name="rule1_first" value="1" checked`)
	first.Set("rule1_mission_text", "1001")
	if r = b.post(path, path, first); r.code != http.StatusSeeOther {
		t.Fatalf("first capture: %d\n%s", r.code, r.body)
	}
	if got := e.read("server/capture.json"); !strings.Contains(got, `"10012": {"rate": 0, "first_clear": true}`) {
		t.Errorf("first capture written: %s", got)
	}
	checkPage(t, "first capture reread", b.get(path), 200, `name="rule1_first" value="1" checked`, `name="rule0_first" value="1">`)
	// Remove the mission rule; removing the last rule deletes the file.
	rules.Del("base")
	rules.Set("rule1_remove", "1")
	if r = b.post(path, path, rules); r.code != http.StatusSeeOther {
		t.Fatalf("removal: %d\n%s", r.code, r.body)
	}
	if got := e.read("server/capture.json"); strings.Contains(got, "10012") || !strings.Contains(got, "10011") {
		t.Errorf("after the removal: %s", got)
	}
	rules.Del("base")
	rules.Set("rule0_remove", "1")
	if r = b.post(path, path, rules); r.code != http.StatusSeeOther {
		t.Fatalf("last removal: %d\n%s", r.code, r.body)
	}
	if _, err := os.Stat(filepath.Join(e.root, "server/capture.json")); !os.IsNotExist(err) {
		t.Errorf("capture.json without a rule stayed: %v", err)
	}
}

func TestStarterEditor(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	const path = "/gifts/starter"
	// Rejection: out of bounds, duplicate item, unknown item, empty pack.
	r := b.post(path, path, url.Values{"op": {"save"}, "gems": {"10000"}, "zel": {"0"}, "karma": {"0"},
		"item0_text": {"21000"}, "item0_n": {"1000"}, "item1_text": {"21000"}, "item1_n": {"1"}, "item2_text": {"99999"}, "item2_n": {"1"}})
	checkPage(t, "rejection", r, 422, "Gems: a whole number from 0 to 9,999.", "Item 1 quantity: a whole number from 1 to 999.",
		"Item 2: item 21000 is already in the pack", "Item 3: the game knows no item 99999.")
	r = b.post(path, path, url.Values{"op": {"save"}, "gems": {"0"}, "zel": {"0"}, "karma": {"0"}})
	checkPage(t, "empty pack", r, 422, "The pack gives nothing")
	// Write: the server's strict format.
	ok := url.Values{"op": {"save"}, "gems": {"10"}, "zel": {"20000"}, "karma": {"0"}, "item0": {"21000"}, "item0_text": {"Potion"}, "item0_n": {"2"},
		"item3_text": {"20000"}, "item3_n": {"5"}}
	if r = b.post(path, path, ok); r.code != http.StatusSeeOther || r.loc != path+"?done=saved" {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, r.body)
	}
	got := e.read("server/starter.json")
	parsed := forge.ValidateStarter([]byte(got), nil, nil)
	if parsed.Pack == nil || parsed.Pack.Gems != 10 || parsed.Pack.Zel != 20000 || len(parsed.Pack.Items) != 2 || parsed.Pack.Items[0].ID != 21000 ||
		parsed.Pack.Items[0].Count != 2 || parsed.Pack.Items[1].ID != 20000 || len(parsed.Pack.Units) != 0 {
		t.Fatalf("starter.json: %s\n%+v", got, parsed)
	}
	checkPage(t, "reread", b.get(path), 200, `name="gems" value="10"`, `name="item0_text" value="21000"`, "<strong>Potion</strong>", `name="item1_text" value="20000"`)
	// A unit the archive does not know: the server rejects it, nothing is written.
	ok.Del("base")
	ok.Set("unit0_text", "10011")
	r = b.post(path, path, ok)
	checkPage(t, "unit unknown to the server", r, 409, "Rejected by the dry-run validation", "Unit 10011 is not one the game server can give.")
	if e.read("server/starter.json") != got {
		t.Errorf("a rejection changed the file")
	}
	// Reset to defaults.
	if r = b.post(path, path, url.Values{"op": {"default"}}); r.code != http.StatusSeeOther {
		t.Fatalf("defaults: %d", r.code)
	}
	checkPage(t, "defaults", b.get(path), 200, `name="gems" value="5"`, `name="item0_text" value="20000"`)
}

func TestOverlayDisabled(t *testing.T) {
	e := newEnv(t)
	e.svc = overlay.New(overlay.Config{DB: e.db, Log: quiet})
	b := e.owner()
	checkPage(t, "overlay disabled", b.get("/gifts/settings"), 200, "Overlay disabled")
	checkPage(t, "campaigns without an overlay", b.get("/gifts"), 200, "No campaigns")
}
