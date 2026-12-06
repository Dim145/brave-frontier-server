package server

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/playeraccount"
	"bfserver/internal/shop"
)

// Go extension (shop, batch B3): the player's page, docs/web/shop.md § 6.

var shopAdmin = admincore.AdminActor(1, "admin", "127.0.0.1")

// nnbsp is the French thousands separator (web.Number).
const nnbsp = " "

// shopFixture is a server with the shop, its database and its service (clock frozen at
// pageNow); two players: u1 (French, level 50, 500 gems, 100,000 zel, 5,000 karma,
// two free Vargas, one in a squad) and u2 (English, level 5, 10 gems); a page token
// for each. Vargas's thumbnail is in the content.
type shopFixture struct {
	s          *Server
	svc        *shop.Service
	d          *db.DB
	tok, tokB  string
	free, deck int64 // user_unit_id of Vargas: free, in a squad
	free2      int64
}

func newShopFixture(t *testing.T, withShop bool) *shopFixture {
	t.Helper()
	base, _ := testServer(t, map[string]string{"content/unit/img/unit_ills_thum_10011.png": "\x89PNG\r\n\x1a\nvargas"})
	d := testDB(t)
	clock := func() time.Time { return time.Unix(pageNow, 0) }
	f := &shopFixture{d: d, svc: shop.New(shop.Options{DB: d, Now: clock, Log: quiet})}
	deps := base.d
	deps.DB = d
	if withShop {
		deps.Shop = f.svc
	}
	f.s = New(deps)
	f.s.now = clock
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	for _, p := range []struct {
		id, name    string
		level, gems int64
	}{{"u1", "Alice", 50, 500}, {"u2", "Bob", 5, 10}} {
		exec("INSERT INTO gumi_live_users (id, last_login_at) VALUES ($1, 0);", "g-"+p.id)
		exec("INSERT INTO user_info (id, gumi_user_id, device_id, username, level, gems, zel, karma) VALUES ($1, $2, '', $3, $4, $5, 100000, 5000);",
			p.id, "g-"+p.id, p.name, p.level, p.gems)
	}
	exec("INSERT INTO player_languages (user_id, lang, updated_at) VALUES ('u1', 'fr', 0);")
	unit := func() int64 {
		exec("INSERT INTO user_units (user_id, unit_id, unit_type_id, unit_lvl, base_hp, base_atk, base_def, base_rec, favorite_flg)" +
			" VALUES ('u1', 10011, 1, 12, 100, 100, 100, 100, 0);")
		res, _ := d.Exec(ctx, "SELECT MAX(user_unit_id) AS n FROM user_units WHERE user_id = 'u1';")
		return res.At(0).Int64("n")
	}
	f.free, f.free2, f.deck = unit(), unit(), unit()
	exec("INSERT INTO user_decks (user_id, user_unit_id, deck_type, deck_num, member_type, disp_order) VALUES ('u1', $1, 1, 0, 0, 0);", f.deck)
	var err error
	if f.tok, err = playeraccount.NewPageToken(ctx, d, "u1", pageNow); err != nil {
		t.Fatal(err)
	}
	if f.tokB, err = playeraccount.NewPageToken(ctx, d, "u2", pageNow); err != nil {
		t.Fatal(err)
	}
	// Names: Vargas (en), and its French name through the column in use.
	prev := catalog.Current()
	catalog.Set(catalog.Build(catalog.Sources{Units: []packets.UnitMst{{ID: 10011, UnitName: "Vargas", Rarity: 4}}}))
	catalog.SetTexts(func(lang string) map[string]string {
		if lang == "fr" {
			return map[string]string{"MST_UNIT_10011_NAME": "Vargas (fr)"}
		}
		return nil
	})
	t.Cleanup(func() { catalog.Set(prev); catalog.SetTexts(nil) })
	return f
}

// sell returns an offer created then put on sale.
func (f *shopFixture) sell(t *testing.T, in shop.OfferInput) shop.Offer {
	t.Helper()
	o, err := f.svc.SaveOffer(context.Background(), shopAdmin, 0, 0, in)
	if err == nil {
		o, err = f.svc.SetOfferState(context.Background(), shopAdmin, o.ID, shop.StateActive)
	}
	if err != nil {
		t.Fatalf("offer %q: %v", in.TitleEN, err)
	}
	return o
}

func postShop(s *Server, path string, form url.Values) result {
	return do(s, http.MethodPost, path, form.Encode(), "Content-Type", "application/x-www-form-urlencoded")
}

func shopForm(tok string, o shop.Offer, kv ...string) url.Values {
	v := url.Values{"t": {tok}, "o": {itoa(o.ID)}, "v": {itoa(o.Version)}, "q": {"1"}}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return v
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

var keyRe = regexp.MustCompile(`name="k" value="([0-9a-f]{32})"`)

// confirmKey returns the replay token of a confirmation page ("": no Confirm button).
func confirmKey(r result) string {
	m := keyRe.FindSubmatch(r.body)
	if m == nil {
		return ""
	}
	return string(m[1])
}

// follow returns the page a 303 redirect from /bf/web/shop/buy leads to.
func follow(t *testing.T, s *Server, r result) result {
	t.Helper()
	loc := r.header.Get("Location")
	if r.status != http.StatusSeeOther || !strings.HasPrefix(loc, "../shop?") {
		t.Fatalf("redirect expected: %d %q %s", r.status, loc, r.body)
	}
	return do(s, http.MethodGet, "/bf/web/shop?"+strings.TrimPrefix(loc, "../shop?"), "")
}

func wantIn(t *testing.T, label string, r result, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(string(r.body), w) {
			t.Errorf("%s: missing %q\n%s", label, w, r.body)
		}
	}
}

func wantOut(t *testing.T, label string, r result, nots ...string) {
	t.Helper()
	for _, w := range nots {
		if strings.Contains(string(r.body), w) {
			t.Errorf("%s: present %q", label, w)
		}
	}
}

// checkShopHeaders checks the Account page headers, and that the CSP allows the thumbnails.
func checkShopHeaders(t *testing.T, r result) {
	t.Helper()
	checkPageHeaders(t, r)
	if csp := r.header.Get("Content-Security-Policy"); !strings.Contains(csp, "img-src 'self'") || strings.Contains(csp, "script") {
		t.Errorf("CSP: %s", csp)
	}
}

// TestShopPageSwitch checks that with BF_SHOP disabled, /bf/web/shop responds as today
// (C++ 404) and the Account page has no link; enabled, the link carries the same token.
func TestShopPageSwitch(t *testing.T) {
	off := newShopFixture(t, false)
	for _, target := range []string{"/bf/web/shop?t=" + off.tok, "//bf/web/shop?t=" + off.tok} {
		if r := do(off.s, http.MethodGet, target, ""); r.status != 404 || !bytes.Equal(r.body, notFoundPage) {
			t.Errorf("disabled, %s: %d %s", target, r.status, r.body)
		}
	}
	// A thumbnail: the C++ routing (placeholder image from internal/content), not ours.
	if r := do(off.s, http.MethodGet, "/bf/web/shop/img/unit/10011.png", ""); bytes.HasSuffix(r.body, []byte("vargas")) {
		t.Errorf("disabled, thumbnail served: %d", r.status)
	}
	if r := postShop(off.s, "/bf/web/shop/confirm", url.Values{"t": {off.tok}}); r.status != 404 {
		t.Errorf("disabled, confirmation: %d", r.status)
	}
	r := do(off.s, http.MethodGet, "/bf/web/account?t="+off.tok, "")
	wantOut(t, "Account without shop", r, "shop?t=", "Boutique")

	on := newShopFixture(t, true)
	r = do(on.s, http.MethodGet, "/bf/web/account?t="+on.tok, "")
	checkPageHeaders(t, r)
	wantIn(t, "Account (fr)", r, `<a class="btn shop" href="shop?t=`+on.tok+`">Boutique</a>`)
	r = do(on.s, http.MethodGet, "/bf/web/account?t="+on.tokB, "")
	wantIn(t, "Account (en)", r, `href="shop?t=`+on.tokB+`">Shop</a>`)
	// Expired token: neither Account page nor link.
	if r = do(on.s, http.MethodGet, "/bf/web/account?t="+strings.Repeat("0", 64), ""); r.status != 403 {
		t.Errorf("Account expired: %d", r.status)
	}
	wantOut(t, "Account expired", r, "shop?t=")
}

// TestShopPageRender checks the player's offers, in their language, with what remains, the
// end of the sale, the blocks; the headers; the "//" form; an expired token.
func TestShopPageRender(t *testing.T) {
	useParisZone(t) // server time zone: Europe/Paris (E44), the page's times follow it
	f := newShopFixture(t, true)
	ctx := context.Background()
	cat, err := f.svc.SaveCategory(ctx, shopAdmin, 0, shop.CategoryInput{TitleEN: "Packs", TitleFR: "Lots"})
	if err == nil {
		_, err = f.svc.SetCategoryState(ctx, shopAdmin, cat.ID, shop.CategoryActive)
	}
	if err != nil {
		t.Fatal(err)
	}
	starter := f.sell(t, shop.OfferInput{CategoryID: cat.ID, TitleEN: "Starter pack", TitleFR: "Pack de départ",
		TextEN: "For <new> players", TextFR: "Pour les <nouveaux>", Always: true,
		Rewards: []shop.Line{{Type: "unit", ID: "10011", Count: 1}, {Type: "zel", Count: 1000}}, PlayerLimit: 3, GlobalStock: 50, MaxPerPurchase: 3})
	f.sell(t, shop.OfferInput{TitleEN: "Gem bag", TitleFR: "Sac de gemmes", Always: true,
		Rewards: []shop.Line{{Type: "gems", Count: 5}}, Cost: []shop.Line{{Type: "zel", Count: 20000}}, PlayerLimit: 1, LimitReset: shop.ResetDaily})
	f.sell(t, shop.OfferInput{TitleEN: "Veteran", Always: true, MinLevel: 60, Rewards: []shop.Line{{Type: "karma", Count: 10}}})
	f.sell(t, shop.OfferInput{TitleEN: "Soon", Periods: []shop.Period{{Start: pageNow + 3600, End: pageNow + 7200}},
		Rewards: []shop.Line{{Type: "zel", Count: 1}}})
	f.sell(t, shop.OfferInput{TitleEN: "Sale", Periods: []shop.Period{{Start: pageNow - 60, End: pageNow + 86400}},
		Rewards: []shop.Line{{Type: "unit_box", Count: 20}}})

	r := do(f.s, http.MethodGet, "/bf/web/shop?t="+f.tok, "")
	if r.status != 200 {
		t.Fatalf("status %d: %s", r.status, r.body)
	}
	checkShopHeaders(t, r)
	wantIn(t, "offers (fr)", r, `<html lang="fr">`, "<h1>Boutique</h1>", "Gemmes <b>500</b>", "Zel <b>100"+nnbsp+"000</b>",
		"<summary>Lots</summary>", "<summary>Autres offres</summary>", "<h3>Pack de départ</h3>",
		"Pour les &lt;nouveaux&gt;", "<li>Vargas (fr) ×1</li>", "<li>1"+nnbsp+"000 Zel</li>", `<span class="free">Gratuit</span>`,
		"Encore 3 pour vous", "Encore 50 en stock", `<img src="shop/img/unit/10011.png" alt="" width="52" height="52">`,
		`<select id="q`+itoa(starter.ID)+`" name="q"><option>1</option><option>2</option><option>3</option></select>`,
		`action="shop/confirm"`, `<input type="hidden" name="t" value="`+f.tok+`">`,
		"Prix : 20"+nnbsp+"000 Zel", "Votre limite se renouvelle le 16/01/2027 à 00:00 CET",
		"Atteignez le niveau 60 pour acheter cette offre.", "En vente du 15/01/2027 à 10:00 CET au 15/01/2027 à 11:00 CET",
		"<li>&#43;20 places d&#39;unités</li>", "En vente jusqu&#39;au 16/01/2027 à 09:00 CET", "Fermer")
	wantOut(t, "offers (fr)", r, "<script", "For &lt;new&gt;")
	// The "//" form and HEAD.
	if r2 := do(f.s, http.MethodGet, "//bf/web/shop?t="+f.tok, ""); r2.status != 200 || !bytes.Contains(r2.body, []byte("Pack de départ")) {
		t.Errorf("//: %d", r2.status)
	}
	if h := do(f.s, http.MethodHead, "/bf/web/shop?t="+f.tok, ""); h.status != 200 || len(h.body) != 0 {
		t.Errorf("HEAD: %d %d bytes", h.status, len(h.body))
	}
	// English for u2 (level 5): their balance, the English of the offers and rejections.
	r = do(f.s, http.MethodGet, "/bf/web/shop?t="+f.tokB, "")
	wantIn(t, "offers (en)", r, `<html lang="en">`, "<h1>Shop</h1>", "Gems <b>10</b>", "<h3>Starter pack</h3>", "<li>Vargas ×1</li>",
		"Price: 20,000 Zel", "Reach level 60 to buy this offer.", "<summary>Other offers</summary>", "Close")
	// Unknown, malformed or expired token: 403, with no offer or token.
	for _, target := range []string{"/bf/web/shop", "/bf/web/shop?t=" + strings.Repeat("0", 64), "/bf/web/shop?t=%3Cscript%3E"} {
		r := do(f.s, http.MethodGet, target, "")
		if r.status != 403 || !bytes.Contains(r.body, []byte("This page has expired")) || bytes.Contains(r.body, []byte(`name="t"`)) {
			t.Errorf("%s: %d %s", target, r.status, r.body)
		}
		checkShopHeaders(t, r)
	}
	f.s.now = func() time.Time { return time.Unix(pageNow+playeraccount.PageTokenSeconds, 0) }
	if r := do(f.s, http.MethodGet, "/bf/web/shop?t="+f.tok, ""); r.status != 403 {
		t.Errorf("expired token: %d", r.status)
	}
	if r := postShop(f.s, "/bf/web/shop/buy", shopForm(f.tok, starter, "k", shop.NewRequestKey())); r.status != 403 {
		t.Errorf("purchase, expired token: %d", r.status)
	}
	if r := postShop(f.s, "/bf/web/shop/confirm", url.Values{}); r.status != 403 {
		t.Errorf("confirmation without token: %d", r.status)
	}
	if r := do(f.s, http.MethodPost, "/bf/web/shop/buy", "{}", "Content-Type", "application/json"); r.status != 400 {
		t.Errorf("JSON body: %d", r.status)
	}
	if n := count(t, f.d, "SELECT COUNT(*) AS n FROM shop_purchases;"); n != 0 {
		t.Errorf("purchases: %d", n)
	}
}

func count(t *testing.T, d *db.DB, sql string, args ...any) int64 {
	t.Helper()
	res, err := d.Exec(context.Background(), sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	return res.At(0).Int64("n")
}

// TestShopPageBuy checks the confirmation then the purchase (free, in gems, in chosen units),
// the replay, the version, the service rejections, the result and the gift text.
func TestShopPageBuy(t *testing.T) {
	f := newShopFixture(t, true)
	ctx := context.Background()
	free := f.sell(t, shop.OfferInput{TitleEN: "Starter pack", TitleFR: "Pack de départ", Always: true, PlayerLimit: 1,
		LimitReset: shop.ResetNever, Rewards: []shop.Line{{Type: "zel", Count: 1000}}})
	paid := f.sell(t, shop.OfferInput{TitleEN: "Gem bag", TitleFR: "Sac de gemmes", Always: true, MaxPerPurchase: 2,
		Rewards: []shop.Line{{Type: "item", ID: "20000", Count: 2}}, Cost: []shop.Line{{Type: "gems", Count: 100}}})
	trade := f.sell(t, shop.OfferInput{TitleEN: "Trade", TitleFR: "Échange", Always: true,
		Rewards: []shop.Line{{Type: "karma", Count: 500}}, Cost: []shop.Line{{Type: "unit", ID: "10011", Count: 1}}})

	// 1. Free: confirmation, purchase, redirect, result, gift in French.
	r := postShop(f.s, "/bf/web/shop/confirm", shopForm(f.tok, free))
	checkShopHeaders(t, r)
	wantIn(t, "confirmation", r, "<h2>Confirmez votre achat</h2>", "<h3>Pack de départ</h3>", "Vous recevez", "<li>1"+nnbsp+"000 Zel</li>",
		"Vous payez", `<p class="free">Gratuit</p>`, `action="buy"`, `href="../shop?t=`+f.tok+`"`, "Retour à la boutique",
		`name="v" value="`+itoa(free.Version)+`"`)
	key := confirmKey(r)
	if key == "" || key == f.tok {
		t.Fatalf("replay token: %q", key)
	}
	if again := confirmKey(postShop(f.s, "/bf/web/shop/confirm", shopForm(f.tok, free))); again == key {
		t.Error("the same replay token for two confirmations")
	}
	buy := postShop(f.s, "/bf/web/shop/buy", shopForm(f.tok, free, "k", key))
	if loc := buy.header.Get("Location"); strings.Contains(loc, "k=") || !strings.Contains(loc, "t="+f.tok) {
		t.Errorf("redirect: %q", loc)
	}
	r = follow(t, f.s, buy)
	wantIn(t, "result", r, "Achat effectué : Pack de départ.", "Votre achat vous attend dans votre Coffre (boîte à cadeaux).",
		`<p class="blocked">Limite d&#39;achat atteinte.</p>`)
	wantOut(t, "result", r, "une seconde fois", "Vos gemmes", "Encore 0")
	res, _ := f.d.Exec(ctx, "SELECT description FROM user_presents WHERE user_id = 'u1';")
	if res.Len() != 1 || res.At(0).String("description") != "Shop: Pack de départ" {
		t.Errorf("gift: %v", res.Rows())
	}
	// Replay: the same token does not make a second purchase.
	r = follow(t, f.s, postShop(f.s, "/bf/web/shop/buy", shopForm(f.tok, free, "k", key)))
	wantIn(t, "replay", r, "Cet achat était déjà fait : rien n&#39;a été débité une seconde fois.")
	if n := count(t, f.d, "SELECT COUNT(*) AS n FROM shop_purchases;"); n != 1 {
		t.Errorf("purchases after the replay: %d", n)
	}
	// The result of a purchase is only shown to its player.
	r = do(f.s, http.MethodGet, "/bf/web/shop?t="+f.tokB+"&a=1", "")
	wantOut(t, "another player's purchase", r, "Purchase complete", "Achat effectué")

	// 2. In gems, quantity 2: the totals, the debit, the reminder about the game's counter.
	r = postShop(f.s, "/bf/web/shop/confirm", shopForm(f.tok, paid, "q", "2"))
	wantIn(t, "gems", r, "<h3>Sac de gemmes ×2</h3>", "<li>Objet #20000 ×4</li>", "<li>200 Gemmes</li>", `name="q" value="2"`)
	r = follow(t, f.s, postShop(f.s, "/bf/web/shop/buy", shopForm(f.tok, paid, "q", "2", "k", confirmKey(r))))
	wantIn(t, "gems, result", r, "Achat effectué : Sac de gemmes ×2.", "Vos gemmes, votre zel et votre karma se mettent à jour",
		"Gemmes <b>300</b>")

	// 3. Version: the offer changes between the page and the confirmation, then before the
	// purchase.
	r = postShop(f.s, "/bf/web/shop/confirm", shopForm(f.tok, paid, "v", itoa(paid.Version+5)))
	wantIn(t, "stale viewed version", r, "Cette offre a changé depuis l&#39;ouverture de la boutique")
	key = confirmKey(r)
	in := paid.OfferInput
	in.TitleFR = "Sac de gemmes (nouveau)"
	changed, err := f.svc.SaveOffer(ctx, shopAdmin, paid.ID, paid.Version, in)
	if err != nil {
		t.Fatal(err)
	}
	r = postShop(f.s, "/bf/web/shop/buy", shopForm(f.tok, paid, "k", key))
	wantIn(t, "version changed", r, `role="alert">L&#39;offre a changé : vérifiez-la de nouveau.</p>`, "Sac de gemmes (nouveau)",
		`name="v" value="`+itoa(changed.Version)+`"`)
	if k2 := confirmKey(r); k2 == "" || k2 == key {
		t.Errorf("replay token after a rejection: %q", k2)
	}

	// 4. Cost in units: only free units are offered; the choice is checked.
	r = postShop(f.s, "/bf/web/shop/confirm", shopForm(f.tok, trade))
	wantIn(t, "units", r, "<legend>Unités à donner : Vargas (fr) ×1</legend>",
		`<label><input type="checkbox" name="u" value="`+itoa(f.free)+`">Vargas (fr) · Niv. 12 · ★4</label>`, "Seules les unités hors de vos escouades")
	wantOut(t, "units", r, `value="`+itoa(f.deck)+`"`)
	key = confirmKey(r)
	r = postShop(f.s, "/bf/web/shop/buy", shopForm(f.tok, trade, "k", key))
	wantIn(t, "no unit", r, "Choisissez exactement 1 unité(s) à donner.", `name="u"`)
	form := shopForm(f.tok, trade, "k", confirmKey(r))
	form["u"] = []string{itoa(f.deck)}
	r = postShop(f.s, "/bf/web/shop/buy", form)
	wantIn(t, "protected unit", r, "Une unité choisie est protégée", `value="`+itoa(f.free2)+`"`)
	form = shopForm(f.tok, trade, "k", confirmKey(r))
	form["u"] = []string{itoa(f.free2)}
	r = follow(t, f.s, postShop(f.s, "/bf/web/shop/buy", form))
	wantIn(t, "units, result", r, "Achat effectué : Échange.", "Dans le jeu, les unités données restent affichées")
	wantOut(t, "units, result", r, "Vos gemmes, votre zel")
	if n := count(t, f.d, "SELECT COUNT(*) AS n FROM user_units WHERE user_unit_id = $1;", f.free2); n != 0 {
		t.Errorf("given unit still there: %d", n)
	}

	// 5. Service rejection at confirmation: no Confirm button; unknown offer: the offers.
	r = postShop(f.s, "/bf/web/shop/confirm", shopForm(f.tokB, paid))
	wantIn(t, "not enough", r, "Not enough Gems.", "Back to the shop")
	if confirmKey(r) != "" {
		t.Error("confirmation possible without the gems")
	}
	r = postShop(f.s, "/bf/web/shop/confirm", url.Values{"t": {f.tokB}, "o": {"999"}})
	wantIn(t, "unknown offer", r, "This offer is no longer on sale.", "<h3>Starter pack</h3>", `action="confirm"`)
}

// TestShopImages checks the content thumbnails, served under the page; nothing else.
func TestShopImages(t *testing.T) {
	f := newShopFixture(t, true)
	r := do(f.s, http.MethodGet, "/bf/web/shop/img/unit/10011.png", "")
	if r.status != 200 || r.header.Get("Content-Type") != "image/png" || !bytes.HasSuffix(r.body, []byte("vargas")) ||
		r.header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("thumbnail: %d %v %q", r.status, r.header, r.body)
	}
	if r := do(f.s, http.MethodGet, "//bf/web/shop/img/unit/10011.png", ""); r.status != 200 {
		t.Errorf("// form: %d", r.status)
	}
	for _, p := range []string{"/bf/web/shop/img/unit/10012.png", "/bf/web/shop/img/item/1.png"} {
		if r := do(f.s, http.MethodGet, p, ""); r.status != 404 || len(r.body) != 0 {
			t.Errorf("%s: %d %q", p, r.status, r.body)
		}
	}
	// Outside the expected form: the C++ routing, as today (not our thumbnail).
	for _, p := range []string{"/bf/web/shop/img/unit/../10011.png", "/bf/web/shop/img/unit/x.png", "/bf/web/shop/img/gems/1.png",
		"/bf/web/shop/img/unit/10011.png/x"} {
		if r := do(f.s, http.MethodGet, p, ""); bytes.HasSuffix(r.body, []byte("vargas")) || r.header.Get("Cache-Control") == "public, max-age=86400" {
			t.Errorf("%s: %d", p, r.status)
		}
	}
}
