package players

import (
	"context"
	"encoding/json"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/catalog"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	clock = func() time.Time { return time.Unix(1_800_000_000, 0) }
)

func init() {
	audit.SetLogger(quiet)
	gme.SetLogger(quiet)
}

type env struct {
	t    *testing.T
	db   *db.DB
	auth *adminauth.Service
	srv  *httptest.Server
	pw   string
}

// opts: extra settings of the module (the shop of batch B2: shop_tab_test.go).
func newEnv(t *testing.T, opts ...func(d *db.DB, cfg *Config)) *env {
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
	for _, p := range []struct{ id, gumi, name string }{{"P1", "G1", "Alice"}, {"P2", "G2", "Bob"}} {
		if _, err := d.Exec(ctx, "INSERT INTO gumi_live_users (id, token_hash) VALUES ($1, 'h');", p.gumi); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(ctx, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, gems, zel, karma)"+
			" VALUES ($1, $2, '', $3, 12, 100, 5000, 40);", p.id, p.gumi, p.name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Exec(ctx, "UPDATE user_info SET friend_id = '271828182' WHERE id = 'P1';"); err != nil {
		t.Fatal(err)
	}
	// Game tables: levels (EXP of level l = 100 l), cap 15.
	c := cache.New()
	var prog []packets.UserLevelMst
	for l := 1; l <= 20; l++ {
		prog = append(prog, packets.UserLevelMst{Level: packets.I32Str(l), Exp: packets.I64Str(100 * l), Energy: packets.U32Str(10 + l)})
	}
	c.InitializeResp().Progression = prog
	c.InitializeResp().Defines.MaxTeamLv = 15
	prev := cache.Instance()
	cache.SetInstance(c)
	t.Cleanup(func() { cache.SetInstance(prev) })
	audit.SetClock(clock)
	t.Cleanup(func() { audit.SetClock(nil) })

	auth := adminauth.New(adminauth.Options{DB: d, Iterations: func() uint32 { return 1000 }, Now: clock, Log: quiet,
		Sleep: func(context.Context, time.Duration) {}})
	_, pw, err := auth.EnsureDefaultAdmin(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	eng, err := web.New(web.Options{Log: quiet, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	snap := catalog.Build(catalog.Sources{Items: []packets.ItemMst{{ID: 20000, Name: "Cure", ItemType: 1}},
		Units: []packets.UnitMst{{ID: 10011, UnitName: "Fencer Vargas", Rarity: 2, Element: 1}}})
	cfg := Config{Engine: eng, Service: admincore.New(admincore.Options{DB: d, Now: clock, Log: quiet}),
		Catalog: func() *catalog.Snapshot { return snap }, Log: quiet}
	for _, o := range opts {
		o(d, &cfg)
	}
	mod := Module(cfg)
	srv, err := webadmin.New(webadmin.Config{Auth: auth, Engine: eng, Log: quiet, Modules: []webadmin.Module{mod}})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	return &env{t: t, db: d, auth: auth, srv: hs, pw: pw}
}

type browser struct {
	e    *env
	c    *http.Client
	csrf string
}

var csrfRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func (e *env) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{e: e, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (b *browser) login(login, pw, newPw string) *browser {
	b.e.t.Helper()
	if code, _, _ := b.send(http.MethodPost, "/login", url.Values{"login": {login}, "password": {pw}}); code != http.StatusSeeOther {
		b.e.t.Fatalf("login %s: %d", login, code)
	}
	_, body, _ := b.send(http.MethodGet, "/password", nil)
	m := csrfRe.FindStringSubmatch(body)
	if m == nil {
		b.e.t.Fatal("no CSRF token")
	}
	b.csrf = m[1]
	if code, _, _ := b.send(http.MethodPost, "/password", url.Values{"new": {newPw}, "confirm": {newPw}}); code != http.StatusSeeOther {
		b.e.t.Fatalf("forced change %s: %d", login, code)
	}
	// The CSRF token stays that of the (renewed) session: read again from a page.
	_, body, _ = b.send(http.MethodGet, "/players", nil)
	if m := csrfRe.FindStringSubmatch(body); m != nil {
		b.csrf = m[1]
	}
	return b
}

func (e *env) owner() *browser { return e.browser().login("admin", e.pw, "owner passphrase one") }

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
	return e.browser().login(login, pw, login+" passphrase two")
}

func (b *browser) send(method, path string, form url.Values) (int, string, http.Header) {
	b.e.t.Helper()
	var body io.Reader
	if form != nil {
		if b.csrf != "" && form.Get("csrf") == "" {
			form.Set("csrf", b.csrf)
		}
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(method, b.e.srv.URL+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
		// Escaped apostrophes and quotes (&#39;): the text as one reads it.
		return res.StatusCode, html.UnescapeString(string(data)), res.Header
	}
	return res.StatusCode, string(data), res.Header
}

func (b *browser) get(path string) (int, string) {
	code, body, _ := b.send(http.MethodGet, path, nil)
	return code, body
}

func (b *browser) post(path string, form url.Values) (int, string, http.Header) {
	return b.send(http.MethodPost, path, form)
}

func (e *env) val(sql string) string {
	e.t.Helper()
	res, err := e.db.Exec(ctx, sql)
	if err != nil {
		e.t.Fatal(err)
	}
	if res.Empty() {
		return ""
	}
	return res.At(0).At(0).String()
}

var inlineRe = regexp.MustCompile(`(?i)<script(?:\s+[^>]*)?>[^<]|\sstyle="|\son[a-z]+="`)

func TestPagesRender(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	for _, c := range []struct {
		path string
		code int
		want string
	}{
		{"/players", 200, "Alice"},
		{"/players?q=271+828+182", 200, "by Friend ID"},
		{"/players?level_min=20", 200, "No player matches"},
		{"/players/P1", 200, "271828182"},
		{"/players/P1/currencies", 200, `action="/players/P1/currencies"`},
		{"/players/P1/units", 200, "No units"},
		{"/players/P1/items", 200, `data-picker="/search/items"`},
		{"/players/P1/gifts", 200, "Empty box"},
		{"/players/P1/progression", 200, "Missions cleared"},
		{"/players/P1/account", 200, "Export (bf-player/1)"},
		{"/players/P1/audit-log", 200, "No entry"},
		{"/players/P1/delete", 200, "no recent export"},
		{"/players/P1/inconnu", 404, "This tab does not exist"},
		{"/players/nobody", 404, "No player has the id"},
	} {
		code, body := b.get(c.path)
		if code != c.code || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d, %q missing", c.path, code, c.want)
		}
		if m := inlineRe.FindString(body); m != "" {
			t.Errorf("%s: inline style or script: %q", c.path, m)
		}
	}
	// A match on the name is the ordinary case: no "by name" pill (the list compares the match
	// kind with "name"; admincore used to call it "nom", and every name match carried the pill).
	if _, body := b.get("/players?q=Alice"); !strings.Contains(body, "Alice") || strings.Contains(body, "by name") {
		t.Errorf("name match: the list shows a \"by name\" pill or no Alice")
	}
	// The summary: player state, tabs with the address of each.
	_, body := b.get("/players/P1")
	for _, want := range []string{`aria-current="page"`, `href="/players/P1/audit-log"`, "Never seen on this server", `<span class="rate-label">EXP</span>`, "End the session"} {
		if !strings.Contains(body, want) {
			t.Errorf("summary: %q missing", want)
		}
	}
}

func TestWritesAuditedAndRefused(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	// Currencies: a success redirects, a rejection stays on the page without writing anything.
	code, _, h := b.post("/players/P1/currencies", url.Values{"gems_op": {"add"}, "gems_val": {"50"}, "reason": {"outage"}})
	if code != http.StatusSeeOther || !strings.HasPrefix(h.Get("Location"), "/players/P1/currencies?ok=currencies&entry=") || e.val("SELECT gems FROM user_info WHERE id = 'P1';") != "150" {
		t.Fatalf("currencies: %d %s", code, h.Get("Location"))
	}
	if _, body := b.get("/players/P1/currencies?ok=currencies"); !strings.Contains(body, "Currencies changed") {
		t.Error("success message missing")
	}
	code, body, _ := b.post("/players/P1/currencies", url.Values{"gems_op": {"set"}, "gems_val": {"10000"}})
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, "between 0 and 9999") || !strings.Contains(body, "Nothing was changed") ||
		e.val("SELECT gems FROM user_info WHERE id = 'P1';") != "150" {
		t.Errorf("gems rejection: %d", code)
	}
	if code, body, _ := b.post("/players/P1/currencies", url.Values{"zel_op": {"add"}, "zel_val": {"abc"}}); code != http.StatusUnprocessableEntity || !strings.Contains(body, "whole number") {
		t.Errorf("invalid input: %d", code)
	}
	// Both rejections (bound, input) are logged, without a write.
	if n := e.val("SELECT COUNT(*) FROM admin_audit_log WHERE action = 'players.currencies.update' AND result = 'refused' AND target_id = 'P1';"); n != "2" {
		t.Errorf("logged rejections: %s", n)
	}
	// Counters, level, EXP, energy, name.
	for _, c := range []struct {
		path string
		form url.Values
		ok   string
	}{
		{"counters", url.Values{"honor_op": {"set"}, "honor_val": {"500"}}, "counters"},
		{"level", url.Values{"level": {"5"}, "level_exp": {"10"}}, "level"},
		{"exp", url.Values{"exp": {"590"}}, "exp-level"},
		{"energy", url.Values{}, "energy"},
		{"name", url.Values{"name": {"Élise"}}, "name"},
		{"items", url.Values{"item_id": {"20000"}, "item_op": {"add"}, "item_val": {"3"}, "mode": {"direct"}}, "item"},
		{"items", url.Values{"item_id_q": {"20000"}, "item_op": {"add"}, "item_val": {"2"}}, "item-gift"},
		{"inventory", url.Values{"kind": {"sp"}, "holding_op": {"set"}, "holding_val": {"77"}}, "inventory"},
		{"gifts", url.Values{"type": {"gems"}, "count": {"5"}}, "gift"},
		{"session", url.Values{}, "session"},
	} {
		code, _, h := b.post("/players/P1/"+c.path, c.form)
		if code != http.StatusSeeOther || !strings.Contains(h.Get("Location"), "?ok="+c.ok+"&entry=") {
			t.Errorf("%s: %d %s", c.path, code, h.Get("Location"))
		}
	}
	got := e.val("SELECT friend_points || ',' || level || ',' || exp || ',' || username FROM user_info WHERE id = 'P1';")
	if got != "500,6,0,Élise" {
		t.Errorf("after the writes: %s", got)
	}
	if e.val("SELECT item_num FROM user_items WHERE user_id = 'P1' AND item_id = 20000;") != "3" ||
		e.val("SELECT COUNT(*) FROM user_presents WHERE user_id = 'P1' AND present_type = 4 AND target_cnt = 2;") != "1" ||
		e.val("SELECT sp FROM user_summoner WHERE user_id = 'P1';") != "77" ||
		e.val("SELECT COUNT(*) FROM gumi_live_users WHERE id = 'G1' AND token_hash IS NULL;") != "1" {
		t.Error("items, gift, SP or session")
	}
	// Remove an unclaimed gift.
	pid := e.val("SELECT present_id FROM user_presents WHERE user_id = 'P1' AND present_type = 8;")
	if code, _, h := b.post("/players/P1/gifts/"+pid+"/remove", url.Values{}); code != http.StatusSeeOther || !strings.Contains(h.Get("Location"), "ok=gift-removed&entry=") {
		t.Errorf("gift withdrawal: %d", code)
	}
	// The rejections: the Presents box does not remove; unknown player.
	if code, body, _ := b.post("/players/P1/items", url.Values{"item_id": {"20000"}, "item_op": {"remove"}, "item_val": {"1"}}); code != http.StatusUnprocessableEntity || !strings.Contains(body, "The Presents box only adds") {
		t.Errorf("withdrawal by a gift: %d", code)
	}
	if code, _, _ := b.post("/players/P9/currencies", url.Values{"gems_op": {"add"}, "gems_val": {"1"}}); code != http.StatusNotFound {
		t.Errorf("unknown player: %d", code)
	}
	// Everything is in the log, rejections included.
	_, body = b.get("/players/P1/audit-log")
	for _, want := range []string{"players.currencies.update", "players.counters.update", "players.level.update", "players.energy.refill", "players.name.update", "players.items.update",
		"players.inventory.update", "players.gift.send", "players.session.end", "rejected"} {
		if !strings.Contains(body, want) {
			t.Errorf("audit log: %q missing", want)
		}
	}
}

func TestRoles(t *testing.T) {
	e := newEnv(t)
	owner := e.owner()
	viewer := e.as("viewer", adminauth.RoleViewer)
	editor := e.as("gestion", adminauth.RoleEditor)
	// Viewer: sees, without a form; every write is rejected.
	code, body := viewer.get("/players/P1/currencies")
	if code != 200 || strings.Contains(body, `action="/players/P1/currencies"`) || !strings.Contains(body, "Read-only") {
		t.Errorf("viewer, currencies: %d", code)
	}
	if code, _, _ := viewer.post("/players/P1/currencies", url.Values{"gems_op": {"add"}, "gems_val": {"1"}}); code != http.StatusForbidden {
		t.Errorf("viewer, write: %d", code)
	}
	// Every tab they may open reads without offering a form that writes.
	for _, tab := range []string{"", "/currencies", "/units", "/items", "/gifts", "/account", "/progression"} {
		code, body := viewer.get("/players/P1" + tab)
		_, main, _ := strings.Cut(body, "<main")
		for _, f := range regexp.MustCompile(`<form[^>]*method="post"[^>]*action="([^"]*)"`).FindAllStringSubmatch(main, -1) {
			if f[1] != "/preferences" {
				t.Errorf("viewer, %q: a form writes to %s", tab, f[1])
			}
		}
		if code != http.StatusOK || strings.Contains(main, "btn-gold") {
			t.Errorf("viewer, %q: %d, or a main action is offered", tab, code)
		}
	}
	if code, _ := viewer.get("/players/P1/audit-log"); code != http.StatusForbidden {
		t.Errorf("viewer, log: %d", code)
	}
	if code, _, _ := viewer.post("/players/P1/export", url.Values{}); code != http.StatusForbidden {
		t.Errorf("viewer, export: %d", code)
	}
	// Editor: writes and exports, does not delete.
	if code, _, _ := editor.post("/players/P1/currencies", url.Values{"gems_op": {"add"}, "gems_val": {"1"}}); code != http.StatusSeeOther {
		t.Errorf("editor, write: %d", code)
	}
	if code, _, h := editor.post("/players/P1/export", url.Values{}); code != 200 || !strings.Contains(h.Get("Content-Disposition"), "attachment") {
		t.Errorf("editor, export: %d", code)
	}
	if code, _ := editor.get("/players/P1/delete"); code != http.StatusForbidden {
		t.Errorf("editor, deletion page: %d", code)
	}
	if code, _, _ := editor.post("/players/P1/delete", url.Values{"confirm": {"P1"}}); code != http.StatusForbidden {
		t.Errorf("editor, deletion: %d", code)
	}
	if e.val("SELECT COUNT(*) FROM user_info WHERE id = 'P1';") != "1" {
		t.Fatal("P1 deleted")
	}
	_ = owner
}

func TestExportAndDelete(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	// Without an export: rejection.
	code, body, _ := b.post("/players/P2/delete", url.Values{"confirm": {"P2"}})
	if code != http.StatusConflict || !strings.Contains(body, "export the player first") || e.val("SELECT COUNT(*) FROM user_info WHERE id = 'P2';") != "1" {
		t.Errorf("deletion without an export: %d", code)
	}
	// The export: a dated JSON file, downloaded.
	code, body, h := b.post("/players/P2/export", url.Values{})
	if code != 200 || !strings.HasPrefix(h.Get("Content-Type"), "application/json") ||
		!strings.Contains(h.Get("Content-Disposition"), `filename="bf-player-P2-`) {
		t.Fatalf("export: %d %s %s", code, h.Get("Content-Type"), h.Get("Content-Disposition"))
	}
	var exp admincore.PlayerExport
	if err := json.Unmarshal([]byte(body), &exp); err != nil || exp.Format != "bf-player/1" || len(exp.Tables["user_info"]) != 1 {
		t.Fatalf("export: %v %+v", err, exp.Player)
	}
	if _, page := b.get("/players/P2/delete"); !strings.Contains(page, "export done") {
		t.Error("deletion page: export not seen")
	}
	// Wrong confirmation: rejection.
	if code, body, _ := b.post("/players/P2/delete", url.Values{"confirm": {"P1"}}); code != http.StatusUnprocessableEntity || !strings.Contains(body, "type the player's id exactly") {
		t.Errorf("wrong confirmation: %d", code)
	}
	code, _, h = b.post("/players/P2/delete", url.Values{"confirm": {"P2"}, "device": {"delete"}, "reason": {"test"}})
	if code != http.StatusSeeOther || h.Get("Location") != "/players?ok=deleted" {
		t.Fatalf("deletion: %d %s", code, h.Get("Location"))
	}
	if e.val("SELECT COUNT(*) FROM user_info WHERE id = 'P2';") != "0" || e.val("SELECT COUNT(*) FROM gumi_live_users WHERE id = 'G2';") != "0" ||
		e.val("SELECT COUNT(*) FROM user_info WHERE id = 'P1';") != "1" {
		t.Error("after the deletion")
	}
	if _, body := b.get("/players?ok=deleted"); !strings.Contains(body, "Player deleted") || strings.Contains(body, "Bob") {
		t.Error("list after the deletion")
	}
	if code, _ := b.get("/players/P2"); code != http.StatusNotFound {
		t.Errorf("detail of the deleted player: %d", code)
	}
}
