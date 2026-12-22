package shop

import (
	"context"
	"encoding/csv"
	"fmt"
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
	shopsvc "bfserver/internal/shop"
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

// testNow is Saturday 14 November 2026, 12:00 UTC (13:00 in Paris).
var testNow = time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)

// definesImage is a reduced image define_mst (the six prices and two caps).
const definesImage = `{"ouXxIY63":"4000","5pjoGBC4":"3200","C8KkHGa7":"1","I73XkAQi":"1","CA01vo2Q":"1","sy9G24Su":"1","3Ep5akHJ":"1","OjAiNSoh":"5"}`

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
	shop *shopsvc.Service
	ov   *overlay.Service
	db   *db.DB
	root string
	pw   string
}

// newEnv sets up a fresh database (P1 Alice level 50, 100,000 zel; P2 Bob), the module mounted
// with the shop service, admincore and an overlay whose image has a reduced define_mst.
func newEnv(t *testing.T) *env {
	t.Helper()
	items := []packets.ItemMst{{ID: 20000, Name: "Cure"}}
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
		"INSERT INTO gumi_live_users (id, last_login_at) VALUES ('G1', 0), ('G2', 0);",
		"INSERT INTO user_info (id, gumi_user_id, device_id, username, level, gems, zel, karma) VALUES ('P1', 'G1', '', 'Alice', 50, 0, 100000, 5000), ('P2', 'G2', '', 'Bob', 40, 0, 100000, 0);",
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
	if err := os.MkdirAll(filepath.Join(dir, "mst"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mst", "defines_mst.json"), []byte(definesImage), 0o644); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, auth: auth, db: d, root: filepath.Join(dir, "balance"), pw: gen}
	e.shop = shopsvc.New(shopsvc.Options{DB: d, Now: now, Log: quiet})
	e.ov = overlay.New(overlay.Config{Root: e.root, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: d, Log: quiet, Now: now})
	snap := catalog.Build(catalog.Sources{Items: items})
	mod := Module(Config{Engine: eng, Shop: e.shop, Core: admincore.New(admincore.Options{DB: d, Log: quiet, Now: now}),
		Overlay: func() *overlay.Service { return e.ov }, Catalog: func() *catalog.Snapshot { return snap }, Log: quiet, Now: now,
		Diag: diag.New(diag.Config{DB: d, Log: quiet, Catalog: func() *catalog.Snapshot { return snap }})})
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
	h    http.Header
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
	return resp{code: res.StatusCode, loc: res.Header.Get("Location"), h: res.Header, body: string(data)}
}

func (b *browser) get(path string) resp {
	req, _ := http.NewRequest(http.MethodGet, b.e.srv.URL+path, nil)
	return b.send(req)
}

var (
	csrfRe   = regexp.MustCompile(`name="csrf" value="([^"]+)"`)
	scriptRe = regexp.MustCompile(`<script[^>]*>`)
)

// post sends the form from page from (that page's CSRF token).
func (b *browser) post(from, path string, form url.Values) resp {
	b.e.t.Helper()
	page := b.get(from).body
	m := csrfRe.FindStringSubmatch(page)
	if m == nil {
		b.e.t.Fatalf("no CSRF token on %s", from)
	}
	form.Set("csrf", m[1])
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
		e.t.Fatalf("forced change for %s: %d", login, r.code)
	}
	return b
}

func (e *env) owner() *browser { return e.login("admin", e.pw, "owner passphrase one") }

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
	return e.login(login, pw, login+" passphrase two")
}

func (e *env) count(sql string, args ...any) int64 {
	e.t.Helper()
	res, err := e.db.Exec(ctx, sql, args...)
	if err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
	return res.At(0).Int64("n")
}

// checkPage checks the expected status, no inline style or script, the wanted texts.
func checkPage(t *testing.T, label string, r resp, code int, want ...string) {
	t.Helper()
	if r.code != code {
		t.Fatalf("%s: %d, expected %d\n%s", label, r.code, code, r.body)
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
			t.Errorf("%s: %q missing", label, w)
		}
	}
}

// offerForm returns a page offer, 5 gems for 1,000 zel, limit 1 per player, always.
func offerForm(title string) url.Values {
	return url.Values{"title_en": {title}, "title_fr": {"Pack de gemmes"}, "text_en": {"Five gems."}, "channels": {"page"},
		"category": {"0"}, "lot0_type": {"gems"}, "lot0_n": {"5"}, "cost0_type": {"zel"}, "cost0_n": {"1000"}, "player_limit": {"1"}, "limit_reset": {"never"},
		"max_per_purchase": {"1"}, "always": {"1"}, "p0_start": {""}, "p0_end": {""}, "p1_start": {""}, "p1_end": {""},
		"op": {"save"}}
}

func TestOfferPages(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "empty list", b.get("/shop"), 200, "Shop", "No offers yet", "New offer", "Sections", "Slots and energy")
	checkPage(t, "form", b.get("/shop/new"), 200, "New offer", "Starter pack", `value="add:unit"`, `value="addcost:gems"`,
		`list="images-bundle" data-pick="images:bundle" data-pick-path="folder"`, `list="icons-bundle" data-pick="images:bundle"`,
		"Put on sale", "Keep as a draft", `name="channels" value="page" checked`, "Sale 3", "Unit slots (Unit+)")

	// Validation shown: missing title, no content, reversed period.
	bad := url.Values{"title_en": {""}, "channels": {"page"}, "category": {"0"}, "p0_start": {"2026-11-20T10:00"}, "p0_end": {"2026-11-19T10:00"}, "op": {"check"}}
	r := b.post("/shop/new", "/shop/new", bad)
	checkPage(t, "dry run, rejected", r, 422, "points to fix", "Give", "Add at least one content", `href="#add-content"`, `href="#title_en"`, `href="#p0_start"`)
	if n := e.count("SELECT COUNT(*) AS n FROM shop_offers;"); n != 0 {
		t.Fatalf("the dry-run validation wrote %d offer(s)", n)
	}
	// Gems for zel without a per-player limit: decision 10, attached to the field.
	f := offerForm("Gem pack")
	f.Set("player_limit", "")
	f.Set("op", "check")
	checkPage(t, "decision 10", b.post("/shop/new", "/shop/new", f), 422, `href="#player_limit"`)
	// Dry run, valid: the preview in English and in French.
	f = offerForm("Gem pack")
	f.Set("op", "check")
	checkPage(t, "dry run, valid", b.post("/shop/new", "/shop/new", f), 200, "The offer can go on sale as it is", "Gem pack",
		"Pack de gemmes", "For <strong>1,000 zel</strong>, the player receives <strong>5 gems</strong>", "Always on sale, once per player.")
	if n := e.count("SELECT COUNT(*) AS n FROM shop_offers;"); n != 0 {
		t.Fatal("the dry-run validation wrote an offer")
	}

	// Draft, then detail page.
	r = b.post("/shop/new", "/shop/new", offerForm("Gem pack"))
	if r.code != http.StatusSeeOther || r.loc != "/shop/offers/1?done=draft" {
		t.Fatalf("draft: %d %s\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "offer sheet", b.get("/shop/offers/1?done=draft"), 200, "Gem pack", "draft", "version 1", "5 gems", "1,000 zel",
		"The draft is saved", "Put on sale", "Copy it into a new offer", "Archive for good", "Nobody has bought this offer yet")
	// Actions: activate, duplicate, suspend, archive the copy.
	for _, step := range []struct{ path, loc string }{
		{"/shop/offers/1/activate", "/shop/offers/1?done=active"},
		{"/shop/offers/1/duplicate", "/shop/offers/2?done=duplicated"},
		{"/shop/offers/1/suspend", "/shop/offers/1?done=suspended"},
		{"/shop/offers/2/archive", "/shop/offers/2?done=archive"},
	} {
		if r := b.post("/shop/offers/1", step.path, url.Values{}); r.code != http.StatusSeeOther || r.loc != step.loc {
			t.Fatalf("%s: %d %s\n%s", step.path, r.code, r.loc, r.body)
		}
	}
	// A state that does not allow the action: 409, the detail page says why.
	checkPage(t, "pausing a paused offer", b.post("/shop/offers/1", "/shop/offers/1/suspend", url.Values{}), 409, "The state of the offer changed")
	checkPage(t, "unknown action", b.post("/shop/offers/1", "/shop/offers/1/vendre", url.Values{}), 404, "This action does not exist")
	if got := e.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action LIKE 'shop.offer.%' AND result = 'ok';"); got != 5 {
		t.Errorf("audit of the offers: %d line(s), expected 5 (creation, activation, duplication, pause, archiving)", got)
	}
	// List and filters.
	checkPage(t, "list", b.get("/shop"), 200, "Gem pack", "paused", "The whole shop", "Always on sale", "none sold yet")
	if r := b.get("/shop"); strings.Count(r.body, `href="/shop/offers/`) != 1 {
		t.Errorf("the default list shows an archived offer")
	}
	checkPage(t, "archived filter", b.get("/shop?filter=archive"), 200, "archived", "/shop/offers/2")
	checkPage(t, "on-sale filter", b.get("/shop?filter=on-sale"), 200, "No offers in this filter")
	checkPage(t, "unknown offer", b.get("/shop/offers/99"), 404, "Offer not found")
	// An archived offer can no longer be modified: the form sends back to the detail page.
	if r := b.get("/shop/offers/2/edit"); r.code != http.StatusSeeOther || r.loc != "/shop/offers/2" {
		t.Errorf("editing an archived offer: %d %s", r.code, r.loc)
	}
}

// TestSell checks the way to a sale: a model, rows added and removed without script, a name
// typed in place of an id, a closed section opened with the offer, the receipt and what comes
// next, a copy for the weekend.
func TestSell(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "model", b.get("/shop/new?model=weekly"), 200, "Weekly Deal", `aria-current="true"`, "once per player a week", "every Monday")
	f := offerForm("Cure pack")
	f.Set("op", "add:item")
	checkPage(t, "row added", b.post("/shop/new", "/shop/new", f), 200, `id="lot1_id"`, `data-pick="items"`, `value="remove:1"`)
	f.Set("lot1_type", "item")
	f.Set("lot1_id", "cure")
	f.Set("lot1_n", "3")
	f.Set("op", "read")
	checkPage(t, "name typed", b.post("/shop/new", "/shop/new", f), 200, `name="lot1_id" value="20000"`, "5 gems and 3 Cure")
	f.Set("op", "remove:0")
	if r := b.post("/shop/new", "/shop/new", f); r.code != 200 || !strings.Contains(r.body, `name="lot0_id" value="20000"`) || strings.Contains(r.body, "5 gems") {
		t.Errorf("row removed: %d", r.code)
	}
	f.Set("op", "dates:weekend") // Saturday 14 November: this weekend, from now
	checkPage(t, "weekend", b.post("/shop/new", "/shop/new", f), 200, `name="p0_start" value="2026-11-14T`, `name="p0_end" value="2026-11-16T00:00"`, "Sun 15 Nov at midnight")
	if n := e.count("SELECT COUNT(*) AS n FROM shop_offers;"); n != 0 {
		t.Fatalf("%d offer(s) written before the save", n)
	}

	if _, err := e.shop.SaveCategory(ctx, admincore.AdminActor(1, "admin", ""), 0, shopsvc.CategoryInput{TitleEN: "Bundles"}); err != nil {
		t.Fatal(err)
	}
	f.Set("category", "1")
	f.Set("op", "sell")
	checkPage(t, "closed section", b.post("/shop/new", "/shop/new", f), 422, `href="#open_category"`, "nobody would see the offer")
	f.Set("open_category", "1")
	r := b.post("/shop/new", "/shop/new", f)
	if r.code != http.StatusSeeOther || r.loc != "/shop/offers/1?done=active" {
		t.Fatalf("sale: %d %s\n%s", r.code, r.loc, r.body)
	}
	if cat, _ := e.shop.Category(ctx, 1); cat.State != shopsvc.CategoryActive {
		t.Errorf("section: %s", cat.State)
	}
	checkPage(t, "receipt", b.get(r.loc), 200, "The offer is on sale.", "And now?", "/news/announce?", "Take it off sale", `action="/shop/offers/1/suspend"`)
	checkPage(t, "copy", b.get("/shop/new?from=1&dates=weekend"), 200, `value="Cure pack"`, "This is a copy of", "Sun 15 Nov at midnight")

	// The order, without script; the shop of the players, by section.
	if r := b.post("/shop/new", "/shop/new", offerForm("Second")); r.code != http.StatusSeeOther {
		t.Fatalf("second: %d", r.code)
	}
	if r := b.post("/shop/new", "/shop/new", offerForm("Third")); r.code != http.StatusSeeOther {
		t.Fatalf("third: %d", r.code)
	}
	if r := b.post("/shop", "/shop/offers/3/order", url.Values{"direction": {"up"}}); r.code != http.StatusSeeOther || r.loc != "/shop?done=order#offer-3" {
		t.Fatalf("order: %d %s", r.code, r.loc)
	}
	body := b.get("/shop").body
	if a, z := strings.Index(body, "Third"), strings.Index(body, "Second"); a < 0 || z < a || strings.Index(body, "Cure pack") > a {
		t.Errorf("order of the shop: Third %d, Second %d", a, z)
	}
	checkPage(t, "order, no direction", b.post("/shop", "/shop/offers/3/order", url.Values{}), 404)
}

// TestShopProblems checks what the shop says of an offer that does not sell as intended.
func TestShopProblems(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	f := offerForm("Too generous")
	if r := b.post("/shop/new", "/shop/new", f); r.code != http.StatusSeeOther {
		t.Fatal(r.code)
	}
	f = offerForm("Fifteen")
	f.Set("lot0_n", "15")
	f.Set("op", "check")
	checkPage(t, "three times more", b.post("/shop/new", "/shop/new", f), 200, "about 3 times more gems")
	f.Set("cost0_type", "gems")
	f.Set("cost0_n", "2")
	f.Set("player_limit", "")
	f.Set("op", "sell")
	if r := b.post("/shop/new", "/shop/new", f); r.code != http.StatusSeeOther {
		t.Fatalf("%d\n%s", r.code, r.body)
	}
	checkPage(t, "problems", b.get("/shop?filter=problems"), 200, "Fifteen", "This price is below the value of its content", "pays 2 gems and gets 15 back", "To fix")
}

// TestStaleVersion checks a stale version: two tabs modify the same offer; the second is
// rejected (409), nothing is written and its inputs stay in the form.
func TestStaleVersion(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	if r := b.post("/shop/new", "/shop/new", offerForm("Gem pack")); r.code != http.StatusSeeOther {
		t.Fatalf("draft: %d", r.code)
	}
	checkPage(t, "edit form", b.get("/shop/offers/1/edit"), 200, `name="version" value="1"`, `value="Gem pack"`)
	first := offerForm("Gem pack v2")
	first.Set("version", "1")
	if r := b.post("/shop/offers/1/edit", "/shop/offers/1/edit", first); r.code != http.StatusSeeOther || r.loc != "/shop/offers/1?done=modified" {
		t.Fatalf("first edit: %d %s\n%s", r.code, r.loc, r.body)
	}
	second := offerForm("Gem pack from a stale tab")
	second.Set("version", "1")
	r := b.post("/shop/offers/1/edit", "/shop/offers/1/edit", second)
	checkPage(t, "stale version", r, 409, "changed in the meantime", "Stale version", `value="Gem pack from a stale tab"`, `name="version" value="1"`)
	o, err := e.shop.Offer(ctx, 1)
	if err != nil || o.TitleEN != "Gem pack v2" || o.Version != 2 {
		t.Fatalf("after the rejection: %+v %v", o, err)
	}
	// Stock does not go below sales.
	if _, err := e.shop.SetOfferState(ctx, admincore.AdminActor(1, "admin", "127.0.0.1"), 1, shopsvc.StateActive); err != nil {
		t.Fatal(err)
	}
	if _, err := e.shop.Buy(ctx, shopsvc.BuyRequest{UserID: "P1", OfferID: 1, Version: 2, Quantity: 1, Channel: shopsvc.ChannelPage, RequestKey: shopsvc.NewRequestKey()}); err != nil {
		t.Fatal(err)
	}
	low := offerForm("Gem pack v2")
	low.Set("version", "2")
	low.Set("global_stock", "0")
	low.Set("global_stock", "")
	if r := b.post("/shop/offers/1/edit", "/shop/offers/1/edit", low); r.code != http.StatusSeeOther {
		t.Fatalf("no stock: %d\n%s", r.code, r.body)
	}
	low.Set("version", "3")
	low.Set("global_stock", "1")
	if r := b.post("/shop/offers/1/edit", "/shop/offers/1/edit", low); r.code != http.StatusSeeOther {
		t.Fatalf("stock equal to the sales: %d\n%s", r.code, r.body)
	}
	// An offer on sale keeps a period or "always".
	low.Set("version", "4")
	low.Set("always", "0")
	checkPage(t, "active without a period", b.post("/shop/offers/1/edit", "/shop/offers/1/edit", low), 422, "pause it first")
}

func TestCategories(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "empty categories", b.get("/shop/categories"), 200, "No sections", "New section")
	checkPage(t, "category without a title", b.post("/shop/categories", "/shop/categories", url.Values{"title_en": {""}, "sort_order": {"x"}}), 422,
		"Give a title in English", "Order: a whole number")
	r := b.post("/shop/categories", "/shop/categories", url.Values{"title_en": {"Bundles"}, "title_fr": {"Lots"}, "image": {"bundle_cat.png"}, "sort_order": {"2"}})
	if r.code != http.StatusSeeOther || r.loc != "/shop/categories/1?done=category" {
		t.Fatalf("creation: %d %s\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "category", b.get("/shop/categories/1"), 200, "Bundles", "state-draft", "Players do not see this section", "/shop/new?category=1", `value="Lots"`, "Open the section", "Archive",
		`list="images-category" data-pick="images:bundleshop" data-pick-path="folder"`)
	if r := b.post("/shop/categories/1", "/shop/categories/1/activate", url.Values{}); r.code != http.StatusSeeOther || r.loc != "/shop/categories/1?done=cat-state" {
		t.Fatalf("activation: %d %s", r.code, r.loc)
	}
	if r := b.post("/shop/categories/1", "/shop/categories/1", url.Values{"title_en": {"Bundles!"}, "title_fr": {"Lots"}, "image": {"a/../b.png"}, "sort_order": {"1"}}); r.code != 422 {
		t.Errorf("image rejected: %d", r.code)
	}
	if r := b.post("/shop/categories/1", "/shop/categories/1", url.Values{"title_en": {"Bundles!"}, "image": {"bundle_cat.png"}, "sort_order": {"1"}}); r.code != http.StatusSeeOther {
		t.Fatalf("edit: %d\n%s", r.code, r.body)
	}
	checkPage(t, "category list", b.get("/shop/categories"), 200, "Bundles!", "state-live", "0 offers")
	// The category is offered by an offer's form, and a native offer requires it.
	checkPage(t, "form with a category", b.get("/shop/new"), 200, `<option value="1">Bundles!</option>`)
	f := offerForm("Native pack")
	f.Set("channels", "native")
	f.Set("cost0_type", "gems")
	f.Set("cost0_n", "10")
	f.Set("op", "check")
	checkPage(t, "native without category or image", b.post("/shop/new", "/shop/new", f), 422, `href="#category"`, `href="#image"`)
	f.Set("category", "1")
	f.Set("image", "bundle_01.png")
	checkPage(t, "valid native", b.post("/shop/new", "/shop/new", f), 200, "The offer can go on sale as it is", "For <strong>10 gems</strong>",
		"in the Shop menu, when they come back to the home screen")
	if n := e.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action LIKE 'shop.category.%' AND result = 'ok';"); n != 3 {
		t.Errorf("audit of the categories: %d", n)
	}
}

// buyOne makes P1 buy offer 1 (active) through the service, as the player's page will.
func (e *env) buyOne(user string) shopsvc.Purchase {
	e.t.Helper()
	o, err := e.shop.Offer(ctx, 1)
	if err != nil {
		e.t.Fatal(err)
	}
	p, err := e.shop.Buy(ctx, shopsvc.BuyRequest{UserID: user, OfferID: 1, Version: o.Version, Quantity: 1, Channel: shopsvc.ChannelPage, RequestKey: shopsvc.NewRequestKey()})
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

func TestPurchasesExportRefund(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	if r := b.post("/shop/new", "/shop/new", offerForm("=Gem pack")); r.code != http.StatusSeeOther {
		t.Fatalf("draft: %d\n%s", r.code, r.body)
	}
	if r := b.post("/shop/offers/1", "/shop/offers/1/activate", url.Values{}); r.code != http.StatusSeeOther {
		t.Fatalf("activation: %d", r.code)
	}
	p := e.buyOne("P1")
	e.buyOne("P2")
	checkPage(t, "purchases", b.get("/shop/purchases"), 200, "2 purchases", "<strong>Alice</strong> bought <strong>=Gem pack</strong> for 1,000 zel", "<strong>Bob</strong>", "receives 5 gems", "Export as CSV")
	checkPage(t, "filtered purchases", b.get("/shop/purchases?player=P1&state=done&from=2026-11-14&to=2026-11-14"), 200, "1 purchase", "with these filters", "Remove this filter")
	checkPage(t, "badly entered filter", b.get("/shop/purchases?from=hier"), 422, "From: a date")
	checkPage(t, "offer sheet", b.get("/shop/offers/1"), 200, "Distinct buyers", "2026-11-14", "Gifts pending", "All the purchases of this offer")
	checkPage(t, "statistics", b.get("/shop/statistics"), 200, "2026-11-14", "Gems delivered", "=Gem pack")
	checkPage(t, "purchase", b.get(fmt.Sprintf("/shop/purchases/%d", p.ID)), 200, "Alice", "0 claimed, 1 pending", "Refund the purchase", "Shop: =Gem pack",
		"Goes back to the player", "1,000 zel", "Leaves their Presents box", "the player can buy it again")

	// CSV export: header, one line per purchase, a formula cell neutralized.
	r := b.get("/shop/purchases/export?player=P1")
	if r.code != 200 || !strings.HasPrefix(r.h.Get("Content-Type"), "text/csv") || !strings.Contains(r.h.Get("Content-Disposition"), "shop-purchases-") {
		t.Fatalf("export: %d %v", r.code, r.h)
	}
	recs, err := csv.NewReader(strings.NewReader(r.body)).ReadAll()
	if err != nil || len(recs) != 2 || recs[0][0] != "purchase" || recs[1][2] != "P1" || recs[1][4] != "'=Gem pack" || recs[1][12] != "done" {
		t.Fatalf("CSV: %q %v", recs, err)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'shop.purchase.export' AND result = 'ok' AND after_json LIKE '%player=P1%';"); n != 1 {
		t.Errorf("the export of the purchases wrote %d audit entries, expected 1", n)
	}

	// Refund: sensitive mode, mandatory reason, then rejected a second time.
	path := fmt.Sprintf("/shop/purchases/%d", p.ID)
	if _, err := e.db.Exec(ctx, "UPDATE admin_sessions SET reauth_at = 0;"); err != nil {
		t.Fatal(err)
	}
	if r := b.post(path, path+"/refund", url.Values{"reason": {"price error"}}); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Fatalf("refund without re-entry: %d %s", r.code, r.loc)
	}
	if n := e.count("SELECT COUNT(*) AS n FROM shop_purchases WHERE state = 'refunded';"); n != 0 {
		t.Fatal("refunded without re-entering the password")
	}
	if r := b.get("/shop/purchases/export"); r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/reauth") {
		t.Fatalf("export of every purchase without re-entry: %d %s", r.code, r.loc)
	}
	if _, err := e.db.Exec(ctx, "UPDATE admin_sessions SET reauth_at = $1;", testNow.Unix()); err != nil {
		t.Fatal(err)
	}
	checkPage(t, "without a reason", b.post(path, path+"/refund", url.Values{"reason": {"  "}}), 422, "the reason is missing", `href="#reason"`)
	if r := b.post(path, path+"/refund", url.Values{"reason": {"price error"}}); r.code != http.StatusSeeOther || r.loc != path+"?done=refunded" {
		t.Fatalf("refund: %d %s\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "refunded purchase", b.get(path+"?done=refunded"), 200, "refunded", "Gifts of the refund", "removed", "The purchase is refunded", "What went back to the player")
	if n := e.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'shop.purchase.refund' AND result = 'ok' AND after_json LIKE '%price error%';"); n != 1 {
		t.Errorf("audit of the refund (with the reason): %d line(s)", n)
	}
	// Already refunded: the page no longer offers the refund, and a forced submission is rejected.
	if strings.Contains(b.get(path).body, "Refund the purchase") {
		t.Error("the refund is still offered")
	}
	checkPage(t, "second refund", b.post(path, path+"/refund", url.Values{"reason": {"again"}}), 409, "already refunded")
	checkPage(t, "unknown purchase", b.get("/shop/purchases/99"), 404, "Purchase not found")
}

// TestRights checks rights: the reader sees everything except the export; it writes nothing.
// The editor creates, sells, exports and refunds.
func TestRights(t *testing.T) {
	e := newEnv(t)
	owner := e.owner()
	if r := owner.post("/shop/new", "/shop/new", offerForm("Gem pack")); r.code != http.StatusSeeOther {
		t.Fatalf("draft: %d", r.code)
	}
	if r := owner.post("/shop/offers/1", "/shop/offers/1/activate", url.Values{}); r.code != http.StatusSeeOther {
		t.Fatalf("activation: %d", r.code)
	}
	p := e.buyOne("P1")
	viewer := e.as("viewer", adminauth.RoleViewer)
	for _, path := range []string{"/shop", "/shop/offers/1", "/shop/categories", "/shop/purchases", fmt.Sprintf("/shop/purchases/%d", p.ID),
		"/shop/statistics", "/shop/expansions"} {
		r := viewer.get(path)
		checkPage(t, "viewer "+path, r, 200)
		for _, w := range []string{"New offer", "Refund the purchase", "Export as CSV", "Save the prices", "Check without saving", "Put on sale", "Move up", "New section"} {
			if strings.Contains(r.body, w) {
				t.Errorf("viewer %s: \"%s\" offered", path, w)
			}
		}
	}
	for _, path := range []string{"/shop/new", "/shop/offers/1/edit", "/shop/purchases/export"} {
		if r := viewer.get(path); r.code != http.StatusForbidden {
			t.Errorf("viewer GET %s: %d", path, r.code)
		}
	}
	for _, path := range []string{"/shop/new", "/shop/offers/1/suspend", "/shop/offers/1/edit", "/shop/categories",
		fmt.Sprintf("/shop/purchases/%d/refund", p.ID), "/shop/expansions"} {
		if r := viewer.post("/shop", path, url.Values{"reason": {"x"}, "title_en": {"x"}}); r.code != http.StatusForbidden {
			t.Errorf("viewer POST %s: %d", path, r.code)
		}
	}
	if o, _ := e.shop.Offer(ctx, 1); o.State != shopsvc.StateActive {
		t.Errorf("the viewer changed the state: %s", o.State)
	}
	editor := e.as("gestion", adminauth.RoleEditor)
	if r := editor.get("/shop/purchases/export"); r.code != 200 {
		t.Errorf("editor, export: %d", r.code)
	}
	path := fmt.Sprintf("/shop/purchases/%d", p.ID)
	if r := editor.post(path, path+"/refund", url.Values{"reason": {"goodwill gesture"}}); r.code != http.StatusSeeOther {
		t.Errorf("editor, refund: %d\n%s", r.code, r.body)
	}
	if r := editor.post("/shop/offers/1", "/shop/offers/1/suspend", url.Values{}); r.code != http.StatusSeeOther {
		t.Errorf("editor, pause: %d", r.code)
	}
}

// TestPrices checks the native expansion prices: dry-run check, write into the overlay, reload,
// version conflict, revert to the image.
func TestPrices(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	checkPage(t, "prices", b.get("/shop/expansions"), 200, "original prices", "More room for units", "unit_box_ext_count", "colosseum_shop_ticket", `name="base" value=""`)
	form := url.Values{"I73XkAQi": {"2"}, "CA01vo2Q": {"1"}, "3Ep5akHJ": {"1"}, "C8KkHGa7": {"1"}, "sy9G24Su": {"1"}, "OjAiNSoh": {"5"}, "base": {""}}
	bad := url.Values{}
	for k, v := range form {
		bad[k] = v
	}
	bad.Set("OjAiNSoh", "500")
	bad.Set("op", "check")
	checkPage(t, "prices out of bounds", b.post("/shop/expansions", "/shop/expansions", bad), 422, `href="#OjAiNSoh"`, "from 1 to 99")
	form.Set("op", "check")
	checkPage(t, "check", b.post("/shop/expansions", "/shop/expansions", form), 200, "Dry-run check", "next startup")
	if _, err := os.Stat(filepath.Join(e.root, "server", "mst", "defines_mst.json")); err == nil {
		t.Fatal("the check wrote the override")
	}
	form.Set("op", "write")
	if r := b.post("/shop/expansions", "/shop/expansions", form); r.code != http.StatusSeeOther || r.loc != "/shop/expansions?done=saved" {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, r.body)
	}
	st, err := e.ov.ShopPrices()
	if err != nil || !st.Overridden || st.Prices[0].Value != 2 {
		t.Fatalf("read back: %+v %v", st, err)
	}
	checkPage(t, "overridden prices", b.get("/shop/expansions"), 200, "changed prices", "Back to the original prices")
	if n := e.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'overlay.write' AND summary LIKE '%boutique.agrandissements%';"); n != 1 {
		t.Errorf("audit: %d", n)
	}
	// A form opened before the write (empty base) is rejected.
	checkPage(t, "conflict", b.post("/shop/expansions", "/shop/expansions", url.Values{"op": {"write"}, "base": {""}, "I73XkAQi": {"3"}}), 409, "The prices changed since this page was opened")
	r := b.post("/shop/expansions", "/shop/expansions", url.Values{"op": {"image"}, "base": {st.SHA}})
	if r.code != http.StatusSeeOther || r.loc != "/shop/expansions?done=image" {
		t.Fatalf("back to the image: %d %s\n%s", r.code, r.loc, r.body)
	}
	if st, _ := e.ov.ShopPrices(); st.Overridden || st.SHA != "" {
		t.Errorf("after going back to the image: %+v", st)
	}
	// The receipt undoes the last change, once: the changed prices are back.
	checkPage(t, "receipt", b.get(r.loc), 200, "The original prices come back", `value="undo"`)
	if r = b.post("/shop/expansions", "/shop/expansions", url.Values{"op": {"undo"}, "base": {""}}); r.loc != "/shop/expansions?done=undone" {
		t.Fatalf("undo: %d %s\n%s", r.code, r.loc, r.body)
	}
	if st, _ := e.ov.ShopPrices(); !st.Overridden || st.Prices[0].Value != 2 {
		t.Errorf("after the undo: %+v", st)
	}
	checkPage(t, "stale undo", b.post("/shop/expansions", "/shop/expansions", url.Values{"op": {"undo"}, "base": {""}}), 409, "The prices changed since this page was opened")
}

// TestBudgets checks performance budgets (batch W14): the shop's pages stay pages, whatever the
// number of purchases in the database (the purchase list is paginated, the statistics bounded).
func TestBudgets(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	if r := b.post("/shop/new", "/shop/new", offerForm("Gem pack")); r.code != http.StatusSeeOther {
		t.Fatalf("draft: %d", r.code)
	}
	for i := 0; i < 60; i++ {
		if _, err := e.shop.DuplicateOffer(ctx, admincore.AdminActor(1, "admin", "127.0.0.1"), 1); err != nil {
			t.Fatal(err)
		}
	}
	tx := `INSERT INTO shop_purchases (offer_id, offer_version, user_id, quantity, window_key, channel, request_key, cost_json, rewards_json, present_ids, state, created_at)
		VALUES ($1, 1, $2, 1, 0, 'page', $3, '[{"type":"zel","count":1000}]', '[{"type":"gems","count":5}]', '', 'done', $4);`
	for i := 0; i < 3000; i++ {
		if _, err := e.db.Exec(ctx, tx, int64(1+i%61), fmt.Sprintf("P%d", 1+i%2), fmt.Sprintf("k%d", i), testNow.Unix()-int64(i)*600); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/shop", "/shop/purchases", "/shop/purchases?page=3", "/shop/statistics", "/shop/offers/1"} {
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+path, nil)
		req.Header.Set("Accept-Encoding", "gzip") // set by hand: the client does not decompress
		start := time.Now()
		res, err := b.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(res.Body)
		res.Body.Close()
		took := time.Since(start)
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Encoding") != "gzip" {
			t.Fatalf("%s: %d, encoding %q", path, res.StatusCode, res.Header.Get("Content-Encoding"))
		}
		t.Logf("%s: %d compressed bytes, %s (61 offers, 3,000 purchases)", path, len(data), took.Round(time.Millisecond))
		if len(data) > 60<<10 {
			t.Errorf("%s: %d compressed bytes (safeguard 60 KiB)", path, len(data))
		}
		if took > 2*time.Second {
			t.Errorf("%s: %s (safeguard 2 s)", path, took)
		}
	}
}
