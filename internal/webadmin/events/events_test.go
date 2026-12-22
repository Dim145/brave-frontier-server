package events

import (
	"context"
	"fmt"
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
	"bfserver/internal/util"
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

// Monday 2026-11-02 08:00 UTC plus one day: the second week of the test rotation.
var testNow = time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)

// The hand-written image: two events, three Bazaar offers, two login days, the campaign
// and its icons.
var image = map[string]string{
	"archive/event_rotation.json": `{"about":"test","first_week":"2026-10-26","grace_seconds":900,"pool":[` +
		`{"name":"Gods","token":48,"payouts":[{"mission":1001,"amount":10,"mode":"each"},{"mission":1002,"amount":400,"mode":"run"}],` +
		`"offers":[{"id":"48-4-21000","token_id":48,"name":"Potion","price":5,"limit":3,"reward_type":4,"target_id":21000,"quantity":1}]},` +
		`{"name":"Summer","token":50,"payouts":[{"mission":2001,"amount":700,"mode":"daily"}],` +
		`"offers":[{"id":"50-4-21010","token_id":50,"name":"Tonic","price":10,"limit":15,"reward_type":4,"target_id":21010,"quantity":2}]}]}`,
	"archive/event_exchange.json": `[{"id":"61-4-21000","token_id":61,"name":"Fujin Potion","price":1,"limit":20,"reward_type":4,"target_id":21000,"quantity":1,"source":"wiki"},` +
		`{"id":"61-5-21010","token_id":61,"name":"Tonic","price":2,"limit":15,"reward_type":5,"target_id":21010,"quantity":1},` +
		`{"id":"13-4-21000","token_id":13,"name":"Potion","price":40,"limit":10,"reward_type":4,"target_id":21000,"quantity":1}]`,
	"archive/login_campaign.json": `[{"day":1,"rewards":[{"kind":"gem","name":"Gem","id":0,"count":1}]},` +
		`{"day":2,"rewards":[{"kind":"item","name":"Potion","id":21000,"count":2},{"kind":"token","name":"Burst Token","id":61,"count":5}]}]`,
	"mst/login_campaign_mst.json": `{"1adb38d5":"56","H1Dkq93v":"1","b38adb8i":"/logincampaign/banner.png","qA7M9EjP":1646294400}`,
	"mst/login_campaign_reward_mst.json": `{"bD18x9Ti":[{"H1Dkq93v":"1","b38adb8i":"/logincampaign/d1.png","n0He37p1":"1"},` +
		`{"H1Dkq93v":"1","b38adb8i":"/logincampaign/d2.png","n0He37p1":"2"}]}`,
}

var present = map[string]bool{"logincampaign/banner.png": true, "logincampaign/d1.png": true, "logincampaign/d2.png": true,
	"logincampaign/d3.png": true, "logincampaign/new.png": true}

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
	svc  *overlay.Service
	db   *db.DB
	root string
	pw   string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvFrom(t, image, true)
}

// newEnvFrom is newEnv on other game files; tables false: no table of the game was read either (a
// new install).
func newEnvFrom(t *testing.T, files map[string]string, tables bool) *env {
	t.Helper()
	// The game cache: what the dry-run validators consult.
	tokens := []packets.EventTokenInfo{{TokenID: 8, Name: "Rift Token"}, {TokenID: 13, Name: "Brave Insignia"},
		{TokenID: 48, Name: "God Token"}, {TokenID: 50, Name: "Beach Ball"}, {TokenID: 61, Name: "Burst Token"}}
	items := []packets.ItemMst{{ID: 21000, Name: "Potion"}, {ID: 21010, Name: "Tonic"}}
	c := cache.New()
	if !tables {
		tokens, items = nil, nil
	}
	setCacheField(t, c, "eventTokenMst", tokens)
	setCacheField(t, c, "itemMst", items)
	var byDungeon util.SortedMap[int32, []int32]
	byDungeon.Set(100, []int32{1001, 1002})
	byDungeon.Set(200, []int32{2001, 2002})
	setCacheField(t, c, "missionsByDungeon", byDungeon)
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
	for _, sql := range []string{"INSERT INTO gumi_live_users (id, last_login_at) VALUES ('G1', 0);",
		"INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ('P1', 'G1', '', 'Alice', 12);",
		"INSERT INTO user_event_tokens (user_id, token_id, count) VALUES ('P1', '61', 40);",
		"INSERT INTO user_exchange_purchases (user_id, shop, offer_id, count) VALUES ('P1', 'event', '13-4-21000', 2), ('P1', 'event-claim', '1001@w2970', 1);"} {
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
	for p, text := range files {
		path := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	snap := catalog.Build(catalog.Sources{Items: items, Tokens: tokens,
		Missions: []packets.MissionMst{{ID: 1001, NameKey: "Gate 1"}, {ID: 1002, NameKey: "Gate 2"}, {ID: 2001, NameKey: "Beach"}, {ID: 2002, NameKey: "Shore"}}})
	if !tables {
		snap = catalog.Build(catalog.Sources{})
	}
	e := &env{t: t, auth: auth, db: d, root: filepath.Join(dir, "balance"), pw: gen}
	e.svc = overlay.New(overlay.Config{Root: e.root, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: d, Log: quiet, Now: now})
	core := admincore.New(admincore.Options{DB: d, Log: quiet, Now: now})
	ev, login := Modules(Config{Engine: eng, Service: e.svc, Core: core,
		Diag: diag.New(diag.Config{DB: d, Core: core, Overlay: func() *overlay.Service { return e.svc }, Catalog: func() *catalog.Snapshot { return snap },
			Rules: func() *forge.RulesSnapshot { return &forge.RulesSnapshot{} }, Mission: func() catalog.MissionLive { return catalog.MissionLive{} },
			Keys: func() []packets.DungeonKeyMst { return nil }, Log: quiet}),
		Catalog: func() *catalog.Snapshot { return snap }, HasContent: func(rel string) bool { return present[rel] },
		Elgifs: func() map[int32]bool { return map[int32]bool{8000404: true} }, Log: quiet, Now: now})
	srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{ev, login}})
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
	return resp{code: res.StatusCode, loc: res.Header.Get("Location"), body: string(data)}
}

func (b *browser) get(path string) resp {
	req, _ := http.NewRequest(http.MethodGet, b.e.srv.URL+path, nil)
	return b.send(req)
}

var (
	csrfRe   = regexp.MustCompile(`name="csrf" value="([^"]+)"`)
	baseRe   = regexp.MustCompile(`name="base" value="([^"]*)"`)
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
		e.t.Fatalf("sign-in of %s: %d", login, r.code)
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

// checkPage checks the expected status, no inline style or script, the wanted texts.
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
	for _, w := range want {
		if !strings.Contains(r.body, w) {
			t.Errorf("%s: %q missing", label, w)
		}
	}
}

func TestPages(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "rotation", b.get("/events"), 200, "Event rotation", "Gods", "Summer", "W0", "current", "Keep this week")
	checkPage(t, "event", b.get("/events/event/0"), 200, "Event &#34;Gods&#34;", "Gate 1", "48-4-21000", "Potion")
	checkPage(t, "new event", b.get("/events/event/new"), 200, "New featured event", `already held by "Gods"`)
	checkPage(t, "unknown event", b.get("/events/event/7"), 404, "Event not found")
	checkPage(t, "bazaar", b.get("/events/bazaar"), 200, "Fujin Potion", "Token 61", "Brave Insignia", "New offer")
	checkPage(t, "offer", b.get("/events/bazaar?offer=13-4-21000"), 200, `Offer "13-4-21000"`, `value="40"`)
	checkPage(t, "calendar", b.get("/login-calendar"), 200, "Login calendar", "Day 2", "Burst Token", "daily_login.json")
	checkPage(t, "campaign", b.get("/login-calendar/campaign"), 200, "/logincampaign/banner.png", "/logincampaign/d2.png", `value="2022-03-03T08:00"`,
		`name="image" value="/logincampaign/banner.png" data-pick="images:logincampaign" data-pick-path="root"`,
		`name="icon" value="/logincampaign/d2.png" data-pick="images:logincampaign" data-pick-path="root"`)
	checkPage(t, "search", b.get("/login-calendar/player"), 200, "A player&#39;s cell")
	if r := b.get("/login-calendar/player?q=P1"); r.code != 303 || r.loc != "/login-calendar/players/P1" {
		t.Fatalf("player search: %d %s", r.code, r.loc)
	}
	checkPage(t, "unknown player", b.get("/events/player?q=nope"), 404, "No player has exactly")
	checkPage(t, "purchases", b.get("/events/players/P1"), 200, "Burst Token", "Permanent Bazaar", "Event payout already taken", "Gate 1", "&#34;run&#34; payout")
	// A viewer reads everything, writes nothing.
	v := e.viewer()
	checkPage(t, "rotation (viewer)", v.get("/events"), 200, "Gods")
	if r := v.post("/events", "/events", url.Values{"op": {"save"}}); r.code != http.StatusForbidden {
		t.Errorf("write by the viewer: %d", r.code)
	}
	if r := v.post("/login-calendar/players/P1", "/login-calendar/players/P1", url.Values{"day": {"1"}}); r.code != http.StatusForbidden {
		t.Errorf("cell by the viewer: %d", r.code)
	}
}

func TestRotationAndEvent(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	form := func(order ...string) url.Values {
		return url.Values{"ev": order, "first_week": {"2026-10-26"}, "grace_seconds": {"900"}}
	}
	// Move the first one down: a draft, the weeks that change, nothing written.
	f := form("0", "1")
	f.Set("op", "down:0")
	checkPage(t, "draft", b.post("/events", "/events", f), 200, "unwritten draft", "week(s)", "was: Summer")
	if e.read(overlay.PathEventRotation) != "" {
		t.Fatal("a draft wrote")
	}
	// Dry-run validation, then write.
	f = form("1", "0")
	f.Set("op", "check")
	checkPage(t, "preview", b.post("/events", "/events", f), 200, "The server would take this change", "Week of Monday")
	f.Set("op", "save")
	if r := b.post("/events", "/events", f); r.code != 303 || r.loc != "/events?done=saved" {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, r.body)
	}
	got := e.read(overlay.PathEventRotation)
	if !strings.Contains(got, `"Summer"`) || strings.Index(got, `"Summer"`) > strings.Index(got, `"Gods"`) {
		t.Fatalf("order not written:\n%s", got)
	}
	checkPage(t, "after the write", b.get("/events?done=saved"), 200, "Saved in the overlay", "pending restart", "The rotation of the overlay",
		`<a href="/restart">Server restart</a>`)
	r := e.viewer().get("/events")
	checkPage(t, "after the write (no restart permission)", r, 200, "Pending restart.", "An owner must restart the server")
	if strings.Contains(r.body, `href="/restart"`) {
		t.Error("an account that cannot restart gets a link to the restart")
	}
	// "Keep this week's event": the first week shifted (Gods stays S0).
	f = form("0", "1")
	f.Set("op", "realign")
	checkPage(t, "realigned", b.post("/events", "/events", f), 200, `value="2026-10-26"`)
	// A page opened before the write: conflict, draft abandoned.
	f = form("0", "1")
	f.Set("op", "save")
	f.Set("base", "")
	checkPage(t, "conflict", b.post("/events", "/events", f), 409, "changed since this page was opened")
	// A Monday that is not one.
	f = form("0", "1")
	f.Set("first_week", "2026-10-27")
	f.Set("op", "save")
	checkPage(t, "not a Monday", b.post("/events", "/events", f), 422, "is a Monday")

	// A new event: free token, free mission, one offer.
	n := url.Values{"name": {"Forge <W8>"}, "token": {"8"}, "keep": {"1"}, "np_mission_text": {"2002"}, "np_amount": {"5"}, "np_mode": {"daily"},
		"no_name": {"Tonic W8"}, "no_price": {"3"}, "no_limit": {"2"}, "no_type": {"4"}, "no_item_text": {"21010"}, "no_qty": {"1"}, "op": {"check"}}
	checkPage(t, "event dry run", b.post("/events/event/new", "/events/event/new", n), 200,
		"The server would take this change", "added to the pool", "Forge &lt;W8&gt;", "8-4-21010")
	n.Set("op", "save")
	if r := b.post("/events/event/new", "/events/event/new", n); r.code != 303 {
		t.Fatalf("creation: %d\n%s", r.code, r.body)
	}
	got = e.read(overlay.PathEventRotation)
	for _, want := range []string{`"name": "Forge <W8>"`, `"token": 8`, `"mission": 2002`, `"mode": "daily"`, `"id": "8-4-21010"`, `"token_id": 8`} {
		if !strings.Contains(got, want) {
			t.Errorf("creation: %s missing from\n%s", want, got)
		}
	}
	// The week's event (Gods, second in the written pool) stays the week's event.
	st, _ := e.svc.EventRotation()
	weeks, ok := overlay.EventWeeks(st.Rotation, gme.GameWeekAt(testNow.Unix()), 1)
	if !ok || weeks[0].Name != "Gods" || len(st.Rotation.Pool) != 3 {
		t.Errorf("current week: %+v, pool %d", weeks, len(st.Rotation.Pool))
	}
	// A new offer without a target: the message under the unit field (no_unit-err). It was
	// keyed "no_unit_texte", which the page does not read.
	nt := url.Values{"name": {"Forge W9"}, "token": {"9"}, "no_name": {"Tonic W9"}, "no_price": {"3"}, "no_limit": {"2"},
		"no_type": {"6"}, "no_qty": {"1"}, "op": {"save"}}
	checkPage(t, "offer without a target", b.post("/events/event/new", "/events/event/new", nt), 422,
		`id="no_unit-err"`, "Choose the target of the prize")
	// Form rejection: token taken, mission that already pays, Elgif on an item, id taken.
	bad := url.Values{"name": {"Duplicate"}, "token": {"48"}, "np_mission_text": {"1001"}, "np_amount": {"1"}, "np_mode": {"each"},
		"no_name": {"X"}, "no_id": {"61-4-21000"}, "no_price": {"1"}, "no_limit": {"1"}, "no_type": {"4"}, "no_item_text": {"21000"}, "no_qty": {"1"},
		"no_skill": {"8000404"}, "op": {"save"}}
	checkPage(t, "rejection", b.post("/events/event/new", "/events/event/new", bad), 422,
		"a token belongs to one event only", "a mission pays only once", "can carry an Elgif skill", "permanent Bazaar")
	// Edit an event: one payout changed, one mission removed.
	edit := url.Values{"name": {"Gods"}, "token": {"48"}, "p_mission": {"1001", "1002"}, "p_amount": {"25", "400"}, "p_mode": {"each", "run"},
		"o_id": {"48-4-21000"}, "o_name": {"Potion"}, "o_price": {"5"}, "o_limit": {"3"}, "o_type": {"4"}, "o_target": {"21000"}, "o_qty": {"1"},
		"o_skill": {""}, "o_source": {""}, "op": {"p-remove:1"}}
	checkPage(t, "removal of a mission", b.post("/events/event/1", "/events/event/1", edit), 200, `value="25"`)
	edit.Set("op", "save")
	if r := b.post("/events/event/1", "/events/event/1", edit); r.code != 303 {
		t.Fatalf("edit: %d\n%s", r.code, r.body)
	}
	if got = e.read(overlay.PathEventRotation); !strings.Contains(got, `"amount": 25`) {
		t.Errorf("payout not written:\n%s", got)
	}
	// An editor opened before this write: conflict stated, draft abandoned. The place shows
	// its current content; a vanished place, or a new event, the rotation.
	edit.Set("base", "")
	edit.Set("p_amount", "77")
	checkPage(t, "conflict in the editor", b.post("/events/event/1", "/events/event/1", edit), 409,
		"changed since this page was opened", "Event &#34;Gods&#34;", `value="25"`)
	checkPage(t, "conflict, place gone", b.post("/events/event/1", "/events/event/9", edit), 409,
		"changed since this page was opened", "Event rotation")
	checkPage(t, "conflict, new event", b.post("/events/event/new", "/events/event/new", edit), 409,
		"changed since this page was opened", "Event rotation")
	if got = e.read(overlay.PathEventRotation); strings.Contains(got, `"amount": 77`) {
		t.Errorf("a stale draft wrote:\n%s", got)
	}
	// Editor folds: short tables open, add forms closed; an add in error keeps its own fold
	// open.
	checkPage(t, "folds of the editor", b.get("/events/event/1"), 200,
		`<details id="gains" open>`, `<details id="offers" open>`, `<details id="add-gain">`, `<details id="add-offer">`)
	checkPage(t, "addition in error", b.post("/events/event/1", "/events/event/1",
		url.Values{"name": {"Gods"}, "token": {"48"}, "op": {"p-add"}}), 422, `<details id="add-gain" open>`, `<details id="add-offer">`)
	// Restore to the image: the override goes away.
	if r := b.post("/events", "/events", url.Values{"op": {"image"}, "first_week": {"2026-10-26"}, "grace_seconds": {"900"}}); r.code != 303 || r.loc != "/events?done=image" {
		t.Fatalf("back to the image: %d %s", r.code, r.loc)
	}
	if e.read(overlay.PathEventRotation) != "" {
		t.Error("the override should have gone")
	}
	recs, _ := audit.List(ctx, e.db, audit.Filter{Action: "overlay.write", Limit: 10})
	if len(recs) < 3 {
		t.Errorf("log: %d write(s)", len(recs))
	}
}

func TestBazaar(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	offer := url.Values{"o_token": {"61"}, "o_name": {"Tonic & co"}, "o_price": {"7"}, "o_limit": {"4"}, "o_type": {"5"}, "o_item_text": {"21010"},
		"o_qty": {"2"}, "op": {"check"}}
	checkPage(t, "offer dry run", b.post("/events/bazaar", "/events/bazaar", offer), 200, "The server would take this change", "Offers of the permanent Bazaar", "3 → 3")
	offer.Set("op", "save")
	if r := b.post("/events/bazaar", "/events/bazaar", offer); r.code != 303 {
		t.Fatalf("write of the offer: %d\n%s", r.code, r.body)
	}
	got := e.read(overlay.PathEventExchange)
	for _, want := range []string{`"id": "61-5-21010-`, `"name": "Tonic & co"`, `"quantity": 2`} {
		if want == `"id": "61-5-21010-` {
			want = `"id": "61-5-21010"`
		}
		if !strings.Contains(got, want) {
			t.Errorf("offer: %s missing from\n%s", want, got)
		}
	}
	checkPage(t, "bazaar after the write", b.get("/events/bazaar"), 200, "replaced", "Tonic &amp; co", "pending restart")
	// Remove an offer of the image, then restore it.
	if r := b.post("/events/bazaar", "/events/bazaar", url.Values{"op": {"remove:13-4-21000"}}); r.code != 303 {
		t.Fatalf("removal: %d\n%s", r.code, r.body)
	}
	if got = e.read(overlay.PathEventExchange); !strings.Contains(got, `"delete": [`) || !strings.Contains(got, `"13-4-21000"`) {
		t.Errorf("removal not written:\n%s", got)
	}
	checkPage(t, "offer removed", b.get("/events/bazaar"), 200, "removed")
	if r := b.post("/events/bazaar", "/events/bazaar", url.Values{"op": {"restore:13-4-21000"}}); r.code != 303 {
		t.Fatalf("restore: %d", r.code)
	}
	if got = e.read(overlay.PathEventExchange); strings.Contains(got, `"delete"`) {
		t.Errorf("the removal should have gone:\n%s", got)
	}
	// Form rejection: unit outside the archive, unknown Elgif, id of a rotation offer.
	bad := url.Values{"o_token": {"61"}, "o_name": {"U"}, "o_price": {"1"}, "o_limit": {"1"}, "o_type": {"6"}, "o_unit_text": {"999"},
		"o_qty": {"1"}, "o_skill": {"5"}, "o_id": {"48-4-21000"}, "op": {"save"}}
	checkPage(t, "rejection", b.post("/events/bazaar", "/events/bazaar", bad), 422, "unit archive", "extra_passive_skill_mst", "event_rotation.json")
	bad = url.Values{"o_token": {"99"}, "o_name": {""}, "o_price": {"0"}, "o_limit": {"1"}, "o_type": {"4"}, "o_item_text": {"21000"},
		"o_qty": {"1"}, "o_skill": {"8000404"}, "op": {"save"}}
	checkPage(t, "rejection 2", b.post("/events/bazaar", "/events/bazaar", bad), 422, "at least 1 token", "the name is required", "can carry an Elgif skill", "event_token_mst")
	// Conflict: a page opened before.
	offer.Set("base", "")
	checkPage(t, "conflict", b.post("/events/bazaar", "/events/bazaar", offer), 409, "changed since this page was opened")
	// Few offers: the per-token folds are open; ?expand=1 is kept from one page to the next.
	checkPage(t, "folds of the Bazaar", b.get("/events/bazaar?expand=1"), 200, "<details open>", "Fold the offers", `name="expand" value="1"`)
}

func TestLoginCalendarAndCell(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	cal := func() url.Values {
		return url.Values{"days": {"2"}, "pd": {"1", "2", "2"}, "pk": {"gem", "item", "token"}, "pi": {"0", "21000", "61"},
			"pc": {"1", "2", "5"}, "pn": {"Gem", "Potion", "Burst Token"}}
	}
	f := cal()
	f.Set("op", "day-add")
	checkPage(t, "day added", b.post("/login-calendar", "/login-calendar", f), 200, "Day 3", "unwritten draft")
	f = cal()
	f.Set("days", "3")
	f["pd"], f["pk"], f["pi"], f["pc"], f["pn"] = append(f["pd"], "3"), append(f["pk"], "token"), append(f["pi"], "8"), append(f["pc"], "10"), append(f["pn"], "")
	f.Set("op", "check")
	checkPage(t, "calendar dry run", b.post("/login-calendar", "/login-calendar", f), 200, "The server would take this change", "Calendar days: 2 → 3")
	f.Set("op", "save")
	if r := b.post("/login-calendar", "/login-calendar", f); r.code != 303 {
		t.Fatalf("write of the calendar: %d\n%s", r.code, r.body)
	}
	got := e.read(overlay.PathLoginCampaign)
	if !strings.Contains(got, `"day": 3`) || !strings.Contains(got, `"name": "Rift Token"`) {
		t.Errorf("calendar written:\n%s", got)
	}
	// Rejection: zero quantity, missing item, day without a prize.
	f = url.Values{"days": {"3"}, "pd": {"1", "2"}, "pk": {"gem", "item"}, "pi": {"0", "5"}, "pc": {"0", "1"}, "pn": {"", ""}, "op": {"save"}}
	checkPage(t, "rejection", b.post("/login-calendar", "/login-calendar", f), 422, "the quantity is at least 1", "is not in the game", "Day 3 has no prize")
	// The grid opens one day in the composer, the others follow in hidden fields; the first day
	// to fix opens by itself; "expand" gives every day in a list and keeps the draft.
	long := url.Values{"days": {"9"}, "open": {"1"}}
	for d := 1; d <= 9; d++ {
		long.Add("pd", fmt.Sprint(d))
		long.Add("pk", "gem")
		long.Add("pi", "0")
		long.Add("pc", "1")
		long.Add("pn", "Gem")
	}
	long.Set("op", "day:9")
	checkPage(t, "day opened", b.post("/login-calendar", "/login-calendar", long), 200,
		`<h2 id="day-9" tabindex="-1">`, `value="day:9" formaction="/login-calendar#ev-day" formnovalidate aria-current="true"`, `<input type="hidden" name="pd" value="1">`, "unwritten draft")
	long.Set("op", "add:item")
	long.Set("open", "4")
	checkPage(t, "gift added to the open day", b.post("/login-calendar", "/login-calendar", long), 200, `<h2 id="day-4" tabindex="-1">`, "Which item?", `data-pick="items"`)
	long.Set("op", "extend")
	checkPage(t, "one more week", b.post("/login-calendar", "/login-calendar", long), 200, "The 16 days", `<h2 id="day-10" tabindex="-1">`, "A week like the last one is added")
	long.Set("op", "expand")
	checkPage(t, "every day in a list", b.post("/login-calendar", "/login-calendar", long), 200,
		`<details id="week-1" open>`, `<details id="week-8" open>`, "Days 1 to 7", "Days 8 to 9", "Show the grid", `name="expand" value="1"`, "unwritten draft")
	long["pc"][2] = "0"
	long.Set("op", "check")
	checkPage(t, "the day to fix is open", b.post("/login-calendar", "/login-calendar", long), 422, `<h2 id="day-3" tabindex="-1">`, "ev-bad", "the quantity is at least 1")
	checkPage(t, "list by address", b.get("/login-calendar?expand=1"), 200, `<details id="week-1" open>`)
	checkPage(t, "grid of the viewer", e.viewer().get("/login-calendar?day=2"), 200, `href="/login-calendar?day=1#ev-day"`, `<h2 id="day-2" tabindex="-1">`)

	// Window and icons: start, duration, day 2 icon changed, day 3 added.
	c := url.Values{"start": {"2026-11-01T08:00"}, "total_days": {"30"}, "image": {"/logincampaign/new.png"},
		"icon": {"/logincampaign/d1.png", "/logincampaign/new.png", "/logincampaign/d3.png"}, "op": {"check"}}
	post := func(v url.Values) resp {
		page := b.get("/login-calendar/campaign").body
		for _, name := range []string{"base_mst", "base_icons"} {
			if m := regexp.MustCompile(`name="` + name + `" value="([^"]*)"`).FindStringSubmatch(page); m != nil {
				v.Set(name, m[1])
			}
		}
		return b.post("/login-calendar/campaign", "/login-calendar/campaign", v)
	}
	checkPage(t, "campaign dry run", post(c), 200, "The server would take this change", "login_campaign_mst.json", "login_campaign_reward_mst.json")
	c.Set("op", "save")
	if r := post(c); r.code != 303 {
		t.Fatalf("write of the campaign: %d\n%s", r.code, r.body)
	}
	if got = e.read(overlay.PathLoginMst); !strings.Contains(got, `"qA7M9EjP": 1793520000`) || !strings.Contains(got, `"1adb38d5": "30"`) {
		t.Errorf("window written:\n%s", got)
	}
	if got = e.read(overlay.PathLoginIcons); !strings.Contains(got, "d3.png") || strings.Contains(got, "d1.png") {
		t.Errorf("icons written:\n%s", got)
	}
	c.Set("image", "/logincampaign/missing.png")
	checkPage(t, "missing banner", post(c), 422, "The banner is a file of the content")

	// A player's cell: placed, audited; out of bounds: rejected.
	checkPage(t, "cell", b.get("/login-calendar/players/P1"), 200, "Alice", "Place the cell", "never")
	if r := b.post("/login-calendar/players/P1", "/login-calendar/players/P1", url.Values{"day": {"0"}, "counted": {"yes"}, "reason": {"test"}}); r.code != 303 ||
		r.loc != "/login-calendar/players/P1?done=cell" {
		t.Fatalf("cell: %d %s\n%s", r.code, r.loc, r.body)
	}
	rows, err := e.db.Exec(ctx, "SELECT current_day, last_day FROM user_login_campaign WHERE user_id = 'P1';")
	if err != nil || rows.Empty() || rows.At(0).Int64("current_day") != 0 || rows.At(0).String("last_day") == "" {
		t.Fatalf("cell in the database: %v", err)
	}
	checkPage(t, "out of bounds", b.post("/login-calendar/players/P1", "/login-calendar/players/P1", url.Values{"day": {"9"}, "counted": {"no"}}), 422, "The square goes from 0 to 0")
	recs, _ := audit.List(ctx, e.db, audit.Filter{Action: "players.login_calendar.update", Limit: 10})
	if len(recs) != 2 {
		t.Errorf("log of the cell: %d line(s)", len(recs))
	}
	checkPage(t, "unknown player", b.get("/login-calendar/players/nope"), 404, "Unknown player.")
}
