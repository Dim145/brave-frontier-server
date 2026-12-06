package server

// Go extension (shop, batch B3, docs/web/shop.md § 6): the shop page, opened in the game's
// WebView from the Account page ("Shop" link), or by the Gems button of the Shop menu of the
// patched client --shop (batch B5, § 9: TransferCodeIssue with the password "#shop" or "#boutique",
// internal/gme/handlers/boot).
//
//	GET  /bf/web/shop?t=<token>[&a=<purchase>[&r=1]]  offers of the token's player; a: the
//	                                                  result of a purchase (r: token already
//	                                                  used)
//	POST /bf/web/shop/confirm                         t, o (offer), v (version shown),
//	                                                  q (quantity): the confirmation (totals,
//	                                                  units to give, replay token k)
//	POST /bf/web/shop/buy                             t, o, v, q, k, u (chosen units):
//	                                                  the purchase, then 303 to the offers
//	                                                  and its result
//	GET  /bf/web/shop/img/unit/<id>.png               thumbnail of a unit from game content;
//	     /bf/web/shop/img/item/<id>.png               of an item (item_mst.thumbnail)
//
// Each path also exists in the "//" form of the in-game pages. BF_SHOP=false (Deps.Shop nil):
// none of these routes, /bf/web/shop follows the C++ routing (404) and the Account page has
// no link.
//
// Authentication: the Account page token, passed as is by its link ("shop?t=…") then by each
// form, as on the Account page. Deriving it would bring nothing: it proves the same player, in
// the same WebView, with the same lifetime (15 minutes) and the same revocation on transfer;
// and a new token on each display of the Account page would drop the oldest ones (5 live per
// player), hence the Account page itself. It goes into no log: the HTTP log only writes the
// path, these routes are not dumped (BF_EXTRA_LOG_DIR), the page loads nothing external
// (Referrer-Policy: no-referrer). The replay token of a purchase (k) is another token, drawn
// for each confirmation page (shop.NewRequestKey): two submissions of the same form make only
// one purchase.
//
// Safety: like the Account page (escaped text, no script, stylesheet allowed by its digest,
// no-store, neither frame nor referrer). The images are the game's, served right here (no
// /content/, which a proxy in front of BF_WEB_BASE_URL may not relay).
//
// Language (X14): the token's player's (accountLang), otherwise English; unit names from the
// catalog (the French column in use); the service's rejections as it writes them
// (shop.Refusal.Text).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/playeraccount"
	"bfserver/internal/shop"
	"bfserver/internal/storage"
	"bfserver/internal/web"
)

// ShopPagePath is the shop page (the same path as the address that TransferCodeIssue gives
// to the Gems button of the patched client --shop, batch B5).
const ShopPagePath = playeraccount.ShopPagePath

// shopPageCSS is the Account page's stylesheet, plus what the shop adds.
const shopPageCSS = accountPageCSS + `h2{margin:12px 0 6px;color:#f4d27a;font:700 16px/1.25 Georgia,"Times New Roman",serif}
.wallet{display:flex;flex-wrap:wrap;gap:2px 14px;margin:0 0 6px;color:#d8cdb0;font-size:13px}
.wallet b{color:#fff4d6}
.msg p{margin:4px 0}
.warn{border-color:#e8b24a;background:rgba(150,110,30,.24);color:#fff1cf}
details>.offer{border-top:1px solid #3a2e12}
.offer{display:flex;gap:10px;padding:10px}
.offer img{flex:none;width:52px;height:52px;border:1px solid #6b5422;border-radius:6px;background:#0b0e1c}
.offer .body{flex:1;min-width:0}
h3{margin:0;color:#f4d27a;font-size:15px;line-height:1.3;overflow-wrap:anywhere}
.offer p{margin:4px 0}
.lines{margin:4px 0;padding-left:18px;font-size:14px;overflow-wrap:anywhere}
.price{font-weight:700;color:#fff4d6}
.free{color:#9fe0a6;font-weight:700}
.facts{margin:4px 0 0;padding:0;list-style:none;color:#b9b09a;font-size:12px}
.blocked{color:#ffc2b8;font-size:13px}
.locked h3{color:#c9b98f}
.buy{display:flex;gap:8px;align-items:flex-end;margin-top:6px}
.buy button{margin-top:0}
.qty{flex:none}
.qty label{margin:0 0 3px}
select{padding:9px 6px;border:1px solid #6b5422;border-radius:6px;background:#070a15;color:#fff7e2;font:16px/1.2 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif}
.label{margin:10px 0 2px;color:#d8cdb0;font-size:13px;font-weight:700}
fieldset{margin:10px 0 0;padding:6px 10px 8px;border:1px solid #4a3b17;border-radius:8px}
legend{padding:0 4px;color:#f4d27a;font-weight:700;font-size:14px}
.units label{display:flex;gap:8px;align-items:center;margin:6px 0;color:#efe6cf;font-size:14px}
.units input{display:inline-block;width:20px;height:20px;margin:0;flex:none}
.back{border:1px solid #59618a;color:#efe6cf;background:linear-gradient(180deg,#39406a,#20253f)}
`

// shopPageCSP is the page's policy: its stylesheet (by its digest), its images (the
// thumbnails served under /bf/web/shop/img/) and the submission of its forms to itself.
var shopPageCSP = func() string {
	sum := sha256.Sum256([]byte(shopPageCSS))
	return "default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'; img-src 'self'; " +
		"form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
}()

// shopPageTmpl is the page (offers, confirmation, result). Addresses are relative: the
// page works under a BF_WEB_BASE_URL prefix. Here is "shop/" from /bf/web/shop and
// "" from /bf/web/shop/confirm or /buy.
var shopPageTmpl = template.Must(template.New("shop").Funcs(template.FuncMap{"t": web.T}).Parse(`<!DOCTYPE html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="dark">
<meta name="referrer" content="no-referrer">
<title>{{t .Lang "shop.title"}}</title>
<style>{{.CSS}}</style>
</head>
<body>
<main>
<h1>{{t .Lang "shop.title"}}</h1>
{{- if .Expired}}
<p class="msg err" role="alert">{{.Problem}}</p>
{{- else}}
{{- with .Wallet}}
<p class="wallet">{{range .}}<span>{{.Label}} <b>{{.Value}}</b></span>{{end}}</p>
{{- end}}
{{- with .Result}}
<div class="msg ok" role="status">
<p><strong>{{.Done}}</strong></p>
{{- with .Rewards}}
<ul class="lines">{{range .}}<li>{{.}}</li>{{end}}</ul>
{{- end}}
{{- range .Notes}}
<p>{{.}}</p>
{{- end}}
</div>
{{- end}}
{{- with .Warn}}
<p class="msg warn" role="status">{{.}}</p>
{{- end}}
{{- with .Problem}}
<p class="msg err" role="alert">{{.}}</p>
{{- end}}
{{- with .Confirm}}
<h2>{{t $.Lang "shop.confirm.title"}}</h2>
<div class="offer">
{{- with .Offer.Image}}<img src="{{$.Here}}{{.}}" alt="" width="52" height="52">{{end}}
<div class="body">
<h3>{{.Offer.Title}}</h3>
{{- with .Offer.Text}}
<p class="hint">{{.}}</p>
{{- end}}
</div>
</div>
<p class="label">{{t $.Lang "shop.confirm.get"}}</p>
<ul class="lines">{{range .Rewards}}<li>{{.}}</li>{{end}}</ul>
<p class="label">{{t $.Lang "shop.confirm.pay"}}</p>
{{- if .Cost}}
<ul class="lines">{{range .Cost}}<li>{{.}}</li>{{end}}</ul>
{{- else}}
<p class="free">{{t $.Lang "shop.free"}}</p>
{{- end}}
{{- if .CanBuy}}
<form method="post" action="buy" autocomplete="off">
<input type="hidden" name="t" value="{{$.Token}}">
<input type="hidden" name="o" value="{{.Offer.ID}}">
<input type="hidden" name="v" value="{{.Offer.Version}}">
<input type="hidden" name="q" value="{{.Quantity}}">
<input type="hidden" name="k" value="{{.Key}}">
{{- range .Units}}
<fieldset class="units">
<legend>{{.Legend}}</legend>
{{- range .Units}}
<label><input type="checkbox" name="u" value="{{.ID}}"{{if .Checked}} checked{{end}}>{{.Label}}</label>
{{- end}}
</fieldset>
{{- end}}
{{- if .Units}}
<p class="hint">{{t $.Lang "shop.confirm.units_hint"}}</p>
{{- end}}
<button type="submit">{{t $.Lang "shop.confirm.button"}}</button>
</form>
{{- end}}
<a class="btn back" href="{{$.Back}}">{{t $.Lang "shop.back"}}</a>
{{- else}}
{{- if .Sections}}
{{- range .Sections}}
<details{{if .Open}} open{{end}}>
<summary>{{.Title}}</summary>
{{- range .Offers}}
<div class="offer{{if .Blocked}} locked{{end}}">
{{- with .Image}}<img src="{{$.Here}}{{.}}" alt="" width="52" height="52">{{end}}
<div class="body">
<h3>{{.Title}}</h3>
{{- with .Text}}
<p class="hint">{{.}}</p>
{{- end}}
<ul class="lines">{{range .Rewards}}<li>{{.}}</li>{{end}}</ul>
<p class="price">{{if .Free}}<span class="free">{{.Price}}</span>{{else}}{{.Price}}{{end}}</p>
{{- with .Facts}}
<ul class="facts">{{range .}}<li>{{.}}</li>{{end}}</ul>
{{- end}}
{{- if .Blocked}}
<p class="blocked">{{.Blocked}}</p>
{{- else}}
<form class="buy" method="post" action="{{$.Here}}confirm" autocomplete="off">
<input type="hidden" name="t" value="{{$.Token}}">
<input type="hidden" name="o" value="{{.ID}}">
<input type="hidden" name="v" value="{{.Version}}">
{{- if .Quantities}}
<div class="qty"><label for="q{{.ID}}">{{t $.Lang "shop.quantity"}}</label><select id="q{{.ID}}" name="q">{{range .Quantities}}<option>{{.}}</option>{{end}}</select></div>
{{- else}}
<input type="hidden" name="q" value="1">
{{- end}}
<button type="submit">{{t $.Lang "shop.buy"}}</button>
</form>
{{- end}}
</div>
</div>
{{- end}}
</details>
{{- end}}
{{- else}}
<p class="hint">{{t .Lang "shop.empty"}}</p>
{{- end}}
{{- end}}
{{- end}}
{{- if and .Expired .Back}}
<a class="btn back" href="{{.Back}}">{{t .Lang "shop.back"}}</a>
{{- end}}
<a class="btn close" href="bfcall://closewebview">{{t .Lang "game.close"}}</a>
</main>
</body>
</html>
`))

// shopView is what the page shows. Texts are already in the page language.
type shopView struct {
	CSS      template.CSS
	Lang     string
	Here     string // prefix of the page's relative addresses
	Back     string // back to the offers from a confirmation ("": none)
	Token    string // the page token, sent back by each form
	Expired  bool   // unknown or expired token, player gone, error: the message and Close
	Problem  string
	Warn     string
	Wallet   []shopAmount
	Result   *shopResult
	Sections []shopSection
	Confirm  *shopConfirm
	status   int
}

type shopAmount struct{ Label, Value string }

type shopSection struct {
	Title  string
	Open   bool
	Offers []shopOffer
}

// shopOffer is a displayed offer.
type shopOffer struct {
	ID, Version int64
	Title, Text string
	Image       string   // relative address of the thumbnail ("": none)
	Rewards     []string // what one receives
	Price       string   // "Price: 50 gems", "Free"
	Free        bool
	Facts       []string // remaining, end of sale, limit renewal
	Blocked     string   // why it cannot be bought ("": buyable subject to the cost)
	Quantities  []int64  // offered quantities (none: 1)
}

type shopConfirm struct {
	Offer         shopOffer
	Quantity      int64
	Rewards, Cost []string // totals
	Units         []shopUnitChoice
	Key           string // replay token of this confirmation
	CanBuy        bool
}

type shopUnitChoice struct {
	Legend string
	Units  []shopUnitOption
}

type shopUnitOption struct {
	ID      int64
	Label   string
	Checked bool
}

type shopResult struct {
	Done    string
	Rewards []string
	Notes   []string
}

// shopHere returns the prefix of relative addresses according to the page path.
func shopHere(path string) string {
	if strings.HasSuffix(lowerASCII(path), "/shop") {
		return "shop/"
	}
	return ""
}

// shopBack returns the offers link from /bf/web/shop/confirm or /buy.
func shopBack(token string) string { return "../shop?" + url.Values{"t": {token}}.Encode() }

// sendShopPage writes the page with its safety headers.
func (s *Server) sendShopPage(rc *reqCtx, v *shopView) {
	v.CSS = template.CSS(shopPageCSS)
	if v.Lang == "" {
		v.Lang = "en"
	}
	if v.status == 0 {
		v.status = http.StatusOK
	}
	var b bytes.Buffer
	if err := shopPageTmpl.Execute(&b, v); err != nil {
		s.log.Error("Shop page: render failed: " + err.Error())
		rc.send(statusResponse(http.StatusInternalServerError))
		return
	}
	resp := newResponse()
	resp.status = v.status
	resp.body = b.Bytes()
	resp.headers = append(resp.headers,
		[2]string{"Cache-Control", "no-store"},
		[2]string{"Pragma", "no-cache"},
		[2]string{"X-Frame-Options", "DENY"},
		[2]string{"X-Content-Type-Options", "nosniff"},
		[2]string{"Referrer-Policy", "no-referrer"},
		[2]string{"Content-Security-Policy", shopPageCSP})
	rc.send(resp)
}

// shopFail returns an error page (expired token, player gone, server error), with no offer.
func shopFail(lang, text string, status int) *shopView {
	return &shopView{Lang: lang, Expired: true, Problem: text, status: status}
}

// shopUser returns the player of the page token; otherwise "" and the page to send.
func (s *Server) shopUser(ctx context.Context, token string, now int64) (string, *shopView) {
	userID, err := playeraccount.PageUser(ctx, s.d.DB, token, now)
	if err != nil {
		s.log.Error("Shop page: " + err.Error())
		return "", shopFail("en", web.T("en", pageMsgServer), http.StatusInternalServerError)
	}
	if userID == "" {
		return "", shopFail("en", web.T("en", "shop.msg.expired"), http.StatusForbidden)
	}
	return userID, nil
}

// shopForm returns the form of a submission; false (page already sent) if it is not one.
func (s *Server) shopForm(rc *reqCtx) (url.Values, bool) {
	ct := lowerASCII(rc.r.Header.Get("Content-Type"))
	form, err := url.ParseQuery(string(rc.body))
	if err != nil || (ct != "" && !strings.HasPrefix(ct, "application/x-www-form-urlencoded")) {
		s.sendShopPage(rc, shopFail("en", web.T("en", pageMsgServer), http.StatusBadRequest))
		return nil, false
	}
	return form, true
}

// formInt returns an integer from the form (0 if it is missing or malformed).
func formInt(v string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// shopUnits returns the checked units (at most 64; malformed values are ignored).
func shopUnits(form url.Values) []int64 {
	var out []int64
	for _, v := range form["u"] {
		if n := formInt(v); n > 0 && len(out) < 64 {
			out = append(out, n)
		}
	}
	return out
}

// handleShopPage handles GET /bf/web/shop?t=<token>[&a=<purchase>[&r=1]].
func (s *Server) handleShopPage(rc *reqCtx) {
	if s.d.DB == nil || s.d.Shop == nil {
		rc.send(notFound())
		return
	}
	q, _ := url.ParseQuery(rc.query)
	ctx := context.WithoutCancel(rc.r.Context())
	userID, fail := s.shopUser(ctx, q.Get("t"), s.now().Unix())
	if fail != nil {
		s.sendShopPage(rc, fail)
		return
	}
	v := &shopView{Lang: s.accountLang(ctx, userID), Here: shopHere(rc.path), Token: q.Get("t")}
	if a := formInt(q.Get("a")); a > 0 {
		s.shopResultView(ctx, v, userID, a, q.Get("r") == "1")
	}
	s.shopOffersView(ctx, v, userID)
	s.sendShopPage(rc, v)
}

// handleShopConfirm handles POST /bf/web/shop/confirm, the confirmation of a purchase.
func (s *Server) handleShopConfirm(rc *reqCtx) {
	if s.d.DB == nil || s.d.Shop == nil {
		rc.send(notFound())
		return
	}
	form, ok := s.shopForm(rc)
	if !ok {
		return
	}
	ctx := context.WithoutCancel(rc.r.Context())
	token := form.Get("t")
	userID, fail := s.shopUser(ctx, token, s.now().Unix())
	if fail != nil {
		s.sendShopPage(rc, fail)
		return
	}
	v := &shopView{Lang: s.accountLang(ctx, userID), Here: shopHere(rc.path), Token: token, Back: shopBack(token)}
	s.shopConfirmView(ctx, v, userID, formInt(form.Get("o")), formInt(form.Get("q")), formInt(form.Get("v")), nil, "")
	s.sendShopPage(rc, v)
}

// handleShopBuy handles POST /bf/web/shop/buy, the purchase. Succeeded (or already done with
// this replay token): 303 to the offers, which show the result. Rejected: the confirmation
// again, with the reason, the reloaded offer and a new replay token.
func (s *Server) handleShopBuy(rc *reqCtx) {
	if s.d.DB == nil || s.d.Shop == nil {
		rc.send(notFound())
		return
	}
	form, ok := s.shopForm(rc)
	if !ok {
		return
	}
	ctx := context.WithoutCancel(rc.r.Context())
	token := form.Get("t")
	userID, fail := s.shopUser(ctx, token, s.now().Unix())
	if fail != nil {
		s.sendShopPage(rc, fail)
		return
	}
	lang := s.accountLang(ctx, userID)
	offerID, qty, units := formInt(form.Get("o")), formInt(form.Get("q")), shopUnits(form)
	p, err := s.d.Shop.Buy(ctx, shop.BuyRequest{UserID: userID, OfferID: offerID, Version: formInt(form.Get("v")),
		Quantity: max(qty, 1), Channel: shop.ChannelPage, RequestKey: form.Get("k"), Units: units})
	if err == nil {
		target := url.Values{"t": {token}, "a": {strconv.FormatInt(p.ID, 10)}}
		if p.Replayed {
			target.Set("r", "1")
		}
		resp := statusResponse(http.StatusSeeOther)
		resp.headers = append(resp.headers, [2]string{"Location", "../shop?" + target.Encode()},
			[2]string{"Cache-Control", "no-store"}, [2]string{"Referrer-Policy", "no-referrer"})
		rc.send(resp)
		return
	}
	r := shop.AsRefusal(err)
	switch {
	case r == nil:
		f := shopFail(lang, web.T(lang, pageMsgServer), http.StatusInternalServerError)
		f.Back = shopBack(token)
		s.sendShopPage(rc, f)
		return
	case r.Code == shop.RefusePlayer:
		s.sendShopPage(rc, shopFail(lang, r.Text(lang), http.StatusForbidden))
		return
	}
	v := &shopView{Lang: lang, Here: shopHere(rc.path), Token: token, Back: shopBack(token)}
	s.shopConfirmView(ctx, v, userID, offerID, max(qty, 1), 0, units, r.Text(lang))
	s.sendShopPage(rc, v)
}

// shopOffersView fills in the player's offers (PageCatalog); an error gives the error page.
func (s *Server) shopOffersView(ctx context.Context, v *shopView, userID string) {
	cat, err := s.d.Shop.PageCatalog(ctx, userID)
	if r := shop.AsRefusal(err); r != nil {
		*v = *shopFail(v.Lang, r.Text(v.Lang), http.StatusForbidden)
		return
	}
	if err != nil {
		s.log.Error("Shop page: offers of " + userID + " unreadable: " + err.Error())
		*v = *shopFail(v.Lang, web.T(v.Lang, pageMsgServer), http.StatusInternalServerError)
		return
	}
	v.Wallet = shopWallet(v.Lang, cat.Player)
	names := newShopNames(v.Lang)
	for i, sec := range cat.Sections {
		title := sec.Category.Title(v.Lang)
		if sec.Category.ID == 0 {
			title = web.T(v.Lang, "shop.other")
		}
		out := shopSection{Title: title, Open: i == 0 || len(cat.Sections) <= 3}
		for _, o := range sec.Offers {
			out.Offers = append(out.Offers, s.shopOfferView(v.Lang, o, names))
		}
		v.Sections = append(v.Sections, out)
	}
}

// shopWallet returns the balances at the top of the page.
func shopWallet(lang string, p shop.PlayerState) []shopAmount {
	return []shopAmount{{web.T(lang, "shop.kind.gems"), web.Number(lang, p.Gems)},
		{web.T(lang, "shop.kind.zel"), web.Number(lang, p.Zel)}, {web.T(lang, "shop.kind.karma"), web.Number(lang, p.Karma)}}
}

// shopOfferView returns an offer as the page shows it.
func (s *Server) shopOfferView(lang string, v shop.OfferView, names shopNames) shopOffer {
	o := shopOffer{ID: v.ID, Version: v.Version, Title: v.Title(lang), Text: v.Text(lang), Image: s.shopOfferImage(v.Offer)}
	o.Rewards = names.lines(v.Rewards, false)
	o.Price, o.Free = shopPrice(lang, names.lines(v.Cost, true))
	upcoming := v.Blocked != nil && v.Blocked.Code == shop.RefuseOutOfPeriod
	switch {
	case upcoming && v.Period.End > 0:
		o.Blocked = web.T(lang, "shop.window", shop.FormatDate(lang, v.Period.Start), shop.FormatDate(lang, v.Period.End))
	case v.Blocked != nil:
		o.Blocked = v.Blocked.Text(lang)
	}
	// What remains: "0" can already be read in the block (limit reached, sold out).
	if v.PlayerLeft != shop.Unlimited && v.PlayerLeft > 0 {
		o.Facts = append(o.Facts, web.T(lang, "shop.left.player", web.Number(lang, v.PlayerLeft)))
	}
	if v.StockLeft != shop.Unlimited && v.StockLeft > 0 {
		o.Facts = append(o.Facts, web.T(lang, "shop.left.stock", web.Number(lang, v.StockLeft)))
	}
	if v.Period.End > 0 && !upcoming {
		o.Facts = append(o.Facts, web.T(lang, "shop.until", shop.FormatDate(lang, v.Period.End)))
	}
	if v.PlayerLimit > 0 && v.RenewsAt > 0 && (v.Blocked == nil || v.Blocked.Code != shop.RefuseLimit) {
		o.Facts = append(o.Facts, web.T(lang, "shop.renews", shop.FormatDate(lang, v.RenewsAt)))
	}
	if v.Blocked == nil && v.MaxPerPurchase > 1 {
		most := v.MaxPerPurchase
		if v.Left != shop.Unlimited {
			most = min(most, v.Left)
		}
		if most > 1 {
			for n := int64(1); n <= most; n++ {
				o.Quantities = append(o.Quantities, n)
			}
		}
	}
	return o
}

// shopPrice returns "Price: …" or "Free".
func shopPrice(lang string, cost []string) (string, bool) {
	if len(cost) == 0 {
		return web.T(lang, "shop.free"), true
	}
	return web.T(lang, "shop.price", strings.Join(cost, ", ")), false
}

// shopConfirmView fills in the confirmation of a purchase (Prepare). shown: the version the
// player saw (0: unknown); chosen: the units already checked; problem: the reason for a
// rejected purchase (""). An unknown offer leads back to the offers, with the reason.
func (s *Server) shopConfirmView(ctx context.Context, v *shopView, userID string, offerID, qty, shown int64, chosen []int64, problem string) {
	quote, err := s.d.Shop.Prepare(ctx, userID, offerID, max(qty, 1), shop.ChannelPage)
	r := shop.AsRefusal(err)
	switch {
	case err != nil && r == nil:
		s.log.Error("Shop page: purchase of offer " + strconv.FormatInt(offerID, 10) + " by " + userID + " not prepared: " + err.Error())
		back := v.Back
		*v = *shopFail(v.Lang, web.T(v.Lang, pageMsgServer), http.StatusInternalServerError)
		v.Back = back
		return
	case r != nil && r.Code == shop.RefusePlayer:
		*v = *shopFail(v.Lang, r.Text(v.Lang), http.StatusForbidden)
		return
	case r != nil && quote.View.ID == 0:
		v.Problem = r.Text(v.Lang)
		if problem != "" {
			v.Problem = problem
		}
		v.Back = ""
		s.shopOffersView(ctx, v, userID)
		return
	}
	names := newShopNames(v.Lang)
	c := &shopConfirm{Offer: s.shopOfferView(v.Lang, quote.View, names), Quantity: quote.Quantity, CanBuy: err == nil,
		Rewards: names.lines(quote.Rewards, false), Cost: names.lines(quote.Cost, true)}
	if c.CanBuy {
		c.Key = shop.NewRequestKey()
	}
	if quote.Quantity > 1 {
		c.Offer.Title = web.T(v.Lang, "shop.times", c.Offer.Title, web.Number(v.Lang, quote.Quantity))
	}
	picked := map[int64]bool{}
	for _, id := range chosen {
		picked[id] = true
	}
	for _, u := range quote.Units {
		choice := shopUnitChoice{Legend: web.T(v.Lang, "shop.confirm.units", names.line(u.Line, true))}
		for _, own := range u.Units {
			choice.Units = append(choice.Units, shopUnitOption{ID: own.UserUnitID, Label: names.ownedUnit(own), Checked: picked[own.UserUnitID]})
		}
		c.Units = append(c.Units, choice)
	}
	v.Confirm, v.Wallet = c, shopWallet(v.Lang, quote.Player)
	switch {
	case problem != "":
		v.Problem = problem
	case r != nil:
		v.Problem = r.Text(v.Lang)
	case shown != 0 && shown != quote.View.Version:
		v.Warn = web.T(v.Lang, "shop.changed")
	}
}

// shopResultView fills in the result of a player's purchase (a=<purchase> after the
// redirect). A purchase of another player, or an unknown one, shows nothing.
func (s *Server) shopResultView(ctx context.Context, v *shopView, userID string, purchaseID int64, replayed bool) {
	p, err := s.d.Shop.Purchase(ctx, purchaseID)
	if err != nil || p.UserID != userID {
		return
	}
	title := "#" + strconv.FormatInt(p.OfferID, 10)
	if o, err := s.d.Shop.Offer(ctx, p.OfferID); err == nil {
		title = o.Title(v.Lang)
	}
	if p.Quantity > 1 {
		title = web.T(v.Lang, "shop.times", title, web.Number(v.Lang, p.Quantity))
	}
	names := newShopNames(v.Lang)
	res := &shopResult{Done: web.T(v.Lang, "shop.done", title), Rewards: names.lines(p.Rewards, false)}
	if replayed {
		res.Notes = append(res.Notes, web.T(v.Lang, "shop.done.replay"))
	}
	if len(p.PresentIDs) > 0 {
		res.Notes = append(res.Notes, web.T(v.Lang, "shop.done.box"))
	}
	if len(p.Applied()) > 0 {
		res.Notes = append(res.Notes, web.T(v.Lang, "shop.done.slots"))
	}
	for _, l := range p.Cost {
		// A debit of user_info: the game header keeps the old balance until the home screen.
		if l.Type == shop.CostGems || l.Type == shop.CostZel || l.Type == shop.CostKarma || l.Type == shop.CostGuildTokens {
			res.Notes = append(res.Notes, web.T(v.Lang, "shop.done.update"))
			break
		}
	}
	if len(p.ConsumedUnits) > 0 {
		res.Notes = append(res.Notes, web.T(v.Lang, "shop.done.units"))
	}
	v.Result = res
}

// ---- Line names ------------------------------------------------------------------------------

// shopNames holds the game names in the page language (server catalog).
type shopNames struct {
	lang  string
	snap  *catalog.Snapshot
	names catalog.Names
}

func newShopNames(lang string) shopNames {
	snap := catalog.Current()
	return shopNames{lang: lang, snap: snap, names: snap.In(lang)}
}

func (n shopNames) lines(lines []shop.Line, cost bool) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, n.line(l, cost))
	}
	return out
}

// line returns "50 gems", "Vargas ×2", "+20 unit slots".
func (n shopNames) line(l shop.Line, cost bool) string {
	count := web.Number(n.lang, l.Count)
	label := web.T(n.lang, "shop.kind."+l.Type)
	if shop.IsExpansion(l.Type) {
		return web.T(n.lang, "shop.line.slots", count, label)
	}
	needsID := false
	if cost {
		k, _ := shop.FindCostKind(l.Type)
		needsID = k.NeedsID
	} else if k, ok := admincore.FindGiftKind(l.Type); ok {
		needsID = k.NeedsID
	}
	if !needsID || l.ID == "" {
		return web.T(n.lang, "shop.line.count", count, label)
	}
	return web.T(n.lang, "shop.line.named", n.name(l.Type, l.ID, label), count)
}

// name returns the name of a unit, an item or a token; "<kind> #<id>" if it is unknown.
func (n shopNames) name(kind, id, label string) string {
	num, err := strconv.ParseInt(id, 10, 32)
	if err == nil && n.snap != nil {
		switch kind {
		case "unit":
			if u, ok := n.snap.Unit(int32(num)); ok && u.Name != "" {
				return n.names.Unit(u.ID, u.Name)
			}
		case "item", "material", "sphere":
			if it, ok := n.snap.Item(int32(num)); ok && it.Name != "" {
				return it.Name
			}
		case "event_token":
			if en := n.snap.TokenName(int32(num)); en != "" && !strings.HasPrefix(en, "#") {
				return n.names.Token(int32(num), en)
			}
		}
	}
	return label + " #" + id
}

// ownedUnit returns "Vargas · Lv. 12 · ★4" (Omni: "Omni+3").
func (n shopNames) ownedUnit(u shop.OwnedUnit) string {
	parts := []string{n.name("unit", strconv.FormatInt(u.UnitID, 10), web.T(n.lang, "shop.kind.unit")),
		web.T(n.lang, "shop.unit.level", web.Number(n.lang, u.Level))}
	rarity := u.Rarity
	if rarity == 0 && n.snap != nil && u.UnitID > 0 && u.UnitID <= 1<<31-1 {
		if cu, ok := n.snap.Unit(int32(u.UnitID)); ok {
			rarity = int64(cu.Rarity)
		}
	}
	switch {
	case rarity == 8:
		parts = append(parts, "Omni")
	case rarity > 0:
		parts = append(parts, "★"+strconv.FormatInt(rarity, 10))
	}
	if u.Omni > 0 {
		parts = append(parts, "Omni+"+strconv.FormatInt(u.Omni, 10))
	}
	return strings.Join(parts, " · ")
}

// ---- Thumbnails ------------------------------------------------------------------------------

// shopArt is the presence of the thumbnails in the content, kept 10 minutes (on s3, each
// presence check is a HEAD request).
type shopArt struct {
	mu   sync.Mutex
	seen map[string]shopArtSeen
}

type shopArtSeen struct {
	path string
	at   time.Time
}

const shopArtTTL = 10 * time.Minute

// shopFind returns the real path of content/<rel>, "" if it is missing.
func (s *Server) shopFind(rel string) string {
	if s.d.Content == nil || rel == "" {
		return ""
	}
	now := time.Now()
	s.shopArt.mu.Lock()
	if v, ok := s.shopArt.seen[rel]; ok && now.Sub(v.at) < shopArtTTL && !now.Before(v.at) {
		s.shopArt.mu.Unlock()
		return v.path
	}
	s.shopArt.mu.Unlock()
	p, _ := s.d.Content.Find(rel)
	s.shopArt.mu.Lock()
	if s.shopArt.seen == nil || len(s.shopArt.seen) >= 4096 {
		s.shopArt.seen = map[string]shopArtSeen{}
	}
	s.shopArt.seen[rel] = shopArtSeen{path: p, at: now}
	s.shopArt.mu.Unlock()
	return p
}

// shopThumbRel returns the thumbnail file of a unit or an item, under content/ ("": none).
func shopThumbRel(kind string, id int64) string {
	switch kind {
	case "unit":
		return "unit/img/unit_ills_thum_" + strconv.FormatInt(id, 10) + ".png"
	case "item":
		if snap := catalog.Current(); snap != nil && id > 0 && id <= 1<<31-1 {
			if it, ok := snap.Item(int32(id)); ok {
				return it.Thumb()
			}
		}
	}
	return ""
}

// shopOfferImage returns the thumbnail of an offer, from its content: the first unit, or the
// first item (material, sphere), whose content has the image; "" otherwise.
func (s *Server) shopOfferImage(o shop.Offer) string {
	for _, l := range o.Rewards {
		kind := ""
		switch l.Type {
		case "unit":
			kind = "unit"
		case "item", "material", "sphere":
			kind = "item"
		default:
			continue
		}
		id := formInt(l.ID)
		if s.shopFind(shopThumbRel(kind, id)) != "" {
			return "img/" + kind + "/" + strconv.FormatInt(id, 10) + ".png"
		}
	}
	return ""
}

// shopImage returns the kind and id of a thumbnail address (…/shop/img/unit/12.png).
func shopImage(path string) (kind string, id int64, ok bool) {
	lp := lowerASCII(path)
	for _, prefix := range []string{ShopPagePath + "/img/", "/" + ShopPagePath + "/img/"} {
		rest, found := strings.CutPrefix(lp, prefix)
		if !found {
			continue
		}
		kind, file, found := strings.Cut(rest, "/")
		num, isPNG := strings.CutSuffix(file, ".png")
		if !found || !isPNG || (kind != "unit" && kind != "item") || num == "" || len(num) > 10 || strings.Trim(num, "0123456789") != "" {
			return "", 0, false
		}
		n, err := strconv.ParseInt(num, 10, 64)
		return kind, n, err == nil && n > 0
	}
	return "", 0, false
}

// handleShopImage serves a thumbnail (GET) from the game content; 404 without a body if it
// is missing.
func (s *Server) handleShopImage(rc *reqCtx, kind string, id int64) {
	p := s.shopFind(shopThumbRel(kind, id))
	if p == "" {
		rc.send(statusResponse(http.StatusNotFound))
		return
	}
	f, err := storage.Open(p)
	if err != nil {
		rc.send(statusResponse(http.StatusNotFound))
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		rc.send(statusResponse(http.StatusNotFound))
		return
	}
	h := rc.w.Header()
	rc.commonHeaders(h)
	h.Set("Content-Type", fileMime(p))
	h.Set("Cache-Control", "public, max-age=86400")
	h.Set("X-Content-Type-Options", "nosniff")
	stripConditional(rc.r)
	http.ServeContent(rc.w, rc.r, "", st.ModTime(), f)
}
