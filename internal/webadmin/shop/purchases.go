package shop

// The purchase log (filters, pagination, CSV export), a purchase's detail page (cost, content,
// gifts claimed or not) and its refund (players.write, sensitive mode, mandatory reason), then
// the shop's statistics per day and per offer.

import (
	"encoding/csv"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/i18n"
	shopsvc "bfserver/internal/shop"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

const purchasesPage = 50

type pagination struct {
	Page, Pages, Total int
	Prev, Next         string
}

// purchaseRow is a purchase as a sentence.
type purchaseRow struct {
	shopsvc.Purchase
	Src, Icon string
	Sentence  i18n.Msg
	When      string
	Got       string
	Offer     string
	Player    string
}

// offersByID indexes the offers by id.
func offersByID(offers []shopsvc.Offer) map[int64]shopsvc.Offer {
	out := make(map[int64]shopsvc.Offer, len(offers))
	for _, o := range offers {
		out[o.ID] = o
	}
	return out
}

// purchaseRows writes purchases as sentences: who bought what, for how much and when.
func (m *module) purchaseRows(r *http.Request, c *webadmin.Ctx, ps []shopsvc.Purchase, offers map[int64]shopsvc.Offer) []purchaseRow {
	ids := make([]string, 0, len(ps))
	for _, p := range ps {
		ids = append(ids, p.UserID)
	}
	names := m.playerNames(r, ids)
	out := make([]purchaseRow, 0, len(ps))
	for _, p := range ps {
		row := purchaseRow{Purchase: p, When: moment(c, p.CreatedAt), Got: m.linesWords(c, p.Rewards), Player: names[p.UserID], Offer: c.T("offer %d", p.OfferID)}
		if o, ok := offers[p.OfferID]; ok {
			row.Offer = o.Title(c.Lang)
		}
		what := row.Offer
		if p.Quantity > 1 {
			what = c.T("%s times %s##quantity, offer", web.Number(c.Lang, p.Quantity), row.Offer)
		}
		row.Src, row.Icon = m.offerArt(p.Rewards)
		row.Sentence = tr.M("<strong>%s</strong> took <strong>%s</strong> for free", row.Player, what)
		if cost := m.linesWords(c, p.Cost); cost != "" {
			row.Sentence = tr.M("<strong>%s</strong> bought <strong>%s</strong> for %s", row.Player, what, cost)
		}
		out = append(out, row)
	}
	return out
}

// chip is a filter: Href sets it, or removes it when Remove.
type chip struct {
	Href, Label     string
	Current, Remove bool
}

type purchasesView struct {
	Tabs       []tab
	Chips      []chip
	Open       bool // the whole form of the filters
	Rows       []purchaseRow
	Offers     []shopsvc.Offer
	OfferID    string
	Player     string
	State      string
	From, To   string
	Filtered   bool
	Export     string
	CanExport  bool
	Pagination pagination
	Errors     errList
}

// purchaseFilter returns the filter read from the address (offer, player, state, from, to), its
// values as entered and its errors.
func purchaseFilter(lang string, q url.Values) (f shopsvc.PurchaseFilter, v purchasesView) {
	v.OfferID, v.Player, v.State = strings.TrimSpace(q.Get("offer")), strings.TrimSpace(q.Get("player")), q.Get("state")
	v.From, v.To = strings.TrimSpace(q.Get("from")), strings.TrimSpace(q.Get("to"))
	if n, err := strconv.ParseInt(v.OfferID, 10, 64); err == nil && n > 0 {
		f.OfferID = n
	} else if v.OfferID != "" {
		v.Errors.add("offer", tr.T(lang, "Offer: choose from the list."))
		v.OfferID = ""
	}
	if len(v.Player) > 64 {
		v.Player = v.Player[:64]
	}
	v.Player = strings.ToValidUTF8(v.Player, "") // a character cut in two, or bytes that are no text: PostgreSQL refuses them
	f.UserID = v.Player
	switch v.State {
	case shopsvc.PurchaseDone, shopsvc.PurchaseRefunded:
		f.State = v.State
	default:
		v.State = ""
	}
	if v.From != "" {
		if t, ok := zoneDay(v.From); ok {
			f.From = t
		} else {
			v.Errors.add("from", tr.T(lang, "From: a date (YYYY-MM-DD)."))
		}
	}
	if v.To != "" {
		if t, ok := zoneDay(v.To); ok {
			f.To = shopsvc.DayStart(t + 25*3600) // the next day at midnight (server time zone): the "to" day included
		} else {
			v.Errors.add("to", tr.T(lang, "To: a date (YYYY-MM-DD)."))
		}
	}
	v.Filtered = f.OfferID != 0 || f.UserID != "" || f.State != "" || f.From != 0 || f.To != 0
	return f, v
}

// filterQuery returns the filters as an address, without the page.
func filterQuery(q url.Values) url.Values {
	out := url.Values{}
	for _, k := range []string{"offer", "player", "state", "from", "to"} {
		if val := strings.TrimSpace(q.Get(k)); val != "" {
			out.Set(k, val)
		}
	}
	return out
}

func (m *module) offerTitles(r *http.Request) (map[int64]string, []shopsvc.Offer, error) {
	offers, err := m.shop.Offers(r.Context())
	if err != nil {
		return nil, nil, err
	}
	titles := make(map[int64]string, len(offers))
	for _, o := range offers {
		titles[o.ID] = o.TitleEN
	}
	return titles, offers, nil
}

func (m *module) purchases(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	q := r.URL.Query()
	f, v := purchaseFilter(c.Lang, q)
	v.Tabs, v.CanExport = tabs("/shop/purchases"), c.Account.Can(adminauth.PermPlayersExport)
	titles, offers, err := m.offerTitles(r)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Offers = offers
	page := 1
	if n, err := strconv.Atoi(q.Get("page")); err == nil && n > 1 {
		page = n
	}
	total, err := m.shop.CountPurchases(r.Context(), f)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	pages := max(int((total+purchasesPage-1)/purchasesPage), 1)
	page = min(page, pages)
	f.Limit, f.Offset = purchasesPage, (page-1)*purchasesPage
	ps, err := m.shop.Purchases(r.Context(), f)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Rows = m.purchaseRows(r, c, ps, offersByID(offers))
	base := filterQuery(q)
	with := func(change map[string]string) string {
		qs := filterQuery(q)
		for k, val := range change {
			if qs.Del(k); val != "" {
				qs.Set(k, val)
			}
		}
		if len(qs) == 0 {
			return "/shop/purchases"
		}
		return "/shop/purchases?" + qs.Encode()
	}
	today, week := web.InZone(m.now().Unix()).Format("2006-01-02"), web.InZone(m.now().Unix()-6*24*3600).Format("2006-01-02")
	v.Chips = []chip{{"/shop/purchases", c.T("All##purchases"), !v.Filtered, false},
		{with(map[string]string{"from": today, "to": ""}), c.T("Today"), v.From == today, false},
		{with(map[string]string{"from": week, "to": ""}), c.T("Last 7 days"), v.From == week && v.To == "", false},
		{with(map[string]string{"state": shopsvc.PurchaseRefunded}), c.T("refunded##plural"), v.State == shopsvc.PurchaseRefunded, false}}
	if f.OfferID != 0 {
		v.Chips = append(v.Chips, chip{with(map[string]string{"offer": ""}), titles[f.OfferID], true, true})
	}
	if f.UserID != "" {
		v.Chips = append(v.Chips, chip{with(map[string]string{"player": ""}), m.playerNames(r, []string{f.UserID})[f.UserID], true, true})
	}
	v.Open = len(v.Errors) > 0 || v.To != "" || v.From != "" && v.From != today && v.From != week
	link := func(n int) string {
		qs := filterQuery(q)
		if n > 1 {
			qs.Set("page", strconv.Itoa(n))
		}
		if len(qs) == 0 {
			return "/shop/purchases"
		}
		return "/shop/purchases?" + qs.Encode()
	}
	v.Pagination = pagination{Page: page, Pages: pages, Total: int(total)}
	if page > 1 {
		v.Pagination.Prev = link(page - 1)
	}
	if page < pages {
		v.Pagination.Next = link(page + 1)
	}
	v.Export = "/shop/purchases/export"
	if len(base) > 0 {
		v.Export += "?" + base.Encode()
	}
	p := m.page(r, c, c.T("Shop purchases"), web.Crumb{Label: c.T("Purchases")})
	p.Lead = c.T("Who bought what, the latest first.")
	webadmin.Guide(p, c.T("Open a purchase to refund it: the page says what goes back before you confirm."), web.MoodNeutral)
	status := http.StatusOK
	if len(v.Errors) > 0 {
		p.Problem = c.T("A filter is badly entered: it is ignored.")
		status = http.StatusUnprocessableEntity
	}
	p.Data = v
	m.render(w, r, status, "purchases", p)
}

// csvSafe returns a cell that a spreadsheet will not interpret as a formula.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func joinIDs(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(parts, " ")
}

// export writes the filter's purchases as CSV (10,000 at most, newest first).
// They identify players: permission players.export, the password again as for the export of
// one player, and an audit entry.
func (m *module) export(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if !m.mux.Reauth(w, r, c) {
		return
	}
	f, _ := purchaseFilter("en", r.URL.Query())
	f.Limit, f.Offset = 10000, 0
	titles, _, err := m.offerTitles(r)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	ps, err := m.shop.Purchases(r.Context(), f)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	// They identify players: who took the list is written down, as for the export of a player.
	m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "shop.purchase.export", TargetKind: "purchase", TargetID: "export",
		Summary: i18n.Encode(tr.M("export of %d purchase(s) of the shop", len(ps))), After: map[string]any{"purchases": len(ps), "filter": r.URL.RawQuery}})
	stamp := m.now().UTC().Format("20060102-150405")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="shop-purchases-`+stamp+`.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"purchase", "date", "player", "offer", "title", "version", "channel", "quantity", "cost", "rewards",
		"units_given", "gifts", "state", "refunded_at", "refunded_by", "refund_gifts"})
	for _, p := range ps {
		refunded := ""
		if p.RefundedAt > 0 {
			refunded = time.Unix(p.RefundedAt, 0).UTC().Format(time.RFC3339)
		}
		units := make([]string, 0, len(p.ConsumedUnits))
		for _, u := range p.ConsumedUnits {
			units = append(units, strconv.FormatInt(u.UnitID, 10)+"#"+strconv.FormatInt(u.UserUnitID, 10)+" lv. "+strconv.FormatInt(u.Level, 10))
		}
		_ = cw.Write([]string{strconv.FormatInt(p.ID, 10), time.Unix(p.CreatedAt, 0).UTC().Format(time.RFC3339), csvSafe(p.UserID),
			strconv.FormatInt(p.OfferID, 10), csvSafe(titles[p.OfferID]), strconv.FormatInt(p.OfferVersion, 10), csvSafe(p.Channel),
			strconv.FormatInt(p.Quantity, 10), csvSafe(m.costSummary("en", p.Cost)), csvSafe(strings.Join(m.linesText("en", p.Rewards, false), ", ")),
			csvSafe(strings.Join(units, ", ")), joinIDs(p.PresentIDs), csvSafe(p.State), refunded, csvSafe(p.RefundedBy), joinIDs(p.RefundPresentIDs)})
	}
	cw.Flush()
}

// giftState is a gift of a purchase, and where it stands.
type giftState struct {
	ID    int64
	State string // claimed, pending, removed
	Label i18n.Msg
	Pill  string
	Text  string
}

// refundView says what a refund would do, or why there is none.
type refundView struct {
	Back  []amount // the gifts the player receives
	Taken []string // the gifts that leave their Presents box
	Lost  []amount // the units they gave, which do not come back
	Why   string   // why it cannot be refunded; "": it can
	Gift  string   // the gift that makes up for it, ready to send
	Offer string   // what the sale of the offer gets back
}

type purchaseView struct {
	Tabs      []tab
	Refund    refundView
	Receipt   string
	P         purchaseRow
	Units     []shopsvc.ConsumedUnit
	Gifts     []giftState
	Refunds   []giftState
	Claimed   int
	Pending   int
	Player    string
	CanRefund bool
	CanAudit  bool // the link to the reason, in the audit log
	Reason    string
	Errors    errList
}

// gifts returns the state of gifts ids in the player's box (the last 1,000 reloaded).
func (m *module) gifts(r *http.Request, userID string, ids []int64) ([]giftState, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var box []admincore.Gift
	if m.core != nil {
		var err error
		box, err = m.core.ListGifts(r.Context(), userID, 1000)
		if e := admincore.AsError(err); err != nil && (e == nil || e.Status != admincore.StatusNotFound) {
			return nil, err
		}
	}
	byID := make(map[int64]admincore.Gift, len(box))
	for _, g := range box {
		byID[g.PresentID] = g
	}
	out := make([]giftState, 0, len(ids))
	for _, id := range ids {
		g, ok := byID[id]
		switch {
		case !ok:
			out = append(out, giftState{ID: id, State: "removed", Label: tr.N("removed"), Pill: "off"})
		case g.Claimed:
			out = append(out, giftState{ID: id, State: "claimed", Label: tr.N("claimed"), Pill: "ok", Text: g.Description})
		default:
			out = append(out, giftState{ID: id, State: "pending", Label: tr.N("pending"), Pill: "pending", Text: g.Description})
		}
	}
	return out, nil
}

func (m *module) purchase(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := m.pathID(w, r, c, "purchase")
	if !ok {
		return
	}
	m.renderPurchase(w, r, c, id, http.StatusOK, "", nil)
}

func (m *module) renderPurchase(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, id int64, status int, problem string, errs errList) {
	ctx := r.Context()
	p, err := m.shop.Purchase(ctx, id)
	if err == shopsvc.ErrNoPurchase {
		m.notFound(w, r, c, "purchase")
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	offers := map[int64]shopsvc.Offer{}
	if o, err := m.shop.Offer(ctx, p.OfferID); err == nil {
		offers[o.ID] = o
	}
	v := purchaseView{Tabs: tabs("/shop/purchases"), P: m.purchaseRows(r, c, []shopsvc.Purchase{p}, offers)[0], Units: p.ConsumedUnits,
		CanRefund: c.Account.Can(adminauth.PermPlayersWrite) && p.State == shopsvc.PurchaseDone, CanAudit: c.Account.Can(adminauth.PermAudit), Errors: errs,
		Reason: strings.TrimSpace(r.PostFormValue("reason"))}
	if v.Gifts, err = m.gifts(r, p.UserID, p.PresentIDs); err != nil {
		m.fail(w, r, c, err)
		return
	}
	if v.Refunds, err = m.gifts(r, p.UserID, p.RefundPresentIDs); err != nil {
		m.fail(w, r, c, err)
		return
	}
	for _, g := range v.Gifts {
		switch g.State {
		case "claimed":
			v.Claimed++
		case "pending":
			v.Pending++
		}
	}
	v.Player = v.P.Player
	v.Refund = m.refundOf(c, p, offers[p.OfferID], v)
	pg := m.page(r, c, c.T("Purchase no. %d", id), web.Crumb{Label: c.T("Purchases"), Href: "/shop/purchases"}, web.Crumb{Label: c.T("Purchase %d", id)})
	pg.Lead = c.T("What was paid, what was received, and what can still be given back.")
	v.Receipt, pg.Notice = pg.Notice, ""
	switch {
	case problem != "":
		pg.Problem = problem
		webadmin.Guide(pg, c.T("Nothing has changed. Read what is written, then try again."), web.MoodWorried)
	case v.Receipt != "":
		webadmin.Guide(pg, c.T("It is done. The player finds it in their Presents box."), web.MoodHappy)
	case p.State == shopsvc.PurchaseDone && v.Refund.Why != "":
		webadmin.Guide(pg, c.T("This purchase cannot be refunded. A gift can make up for it."), web.MoodNeutral)
	case v.CanRefund:
		webadmin.Guide(pg, c.T("A refund cannot be undone. Read what goes back before you confirm."), web.MoodNeutral)
	}
	pg.Data = v
	m.render(w, r, status, "purchase", pg)
}

// refundOf says what refunding p does (internal/shop/refund.go), or why it is refused.
func (m *module) refundOf(c *webadmin.Ctx, p shopsvc.Purchase, o shopsvc.Offer, v purchaseView) refundView {
	f := refundView{Taken: []string{}}
	for _, l := range p.Cost {
		if l.Type == shopsvc.CostUnit {
			f.Lost = append(f.Lost, m.amounts(c, []shopsvc.Line{l})...)
			continue
		}
		f.Back = append(f.Back, m.amounts(c, []shopsvc.Line{l})...)
	}
	for _, l := range p.Rewards {
		if !shopsvc.IsExpansion(l.Type) {
			f.Taken = append(f.Taken, m.words(c, l))
		}
	}
	parts := []string{}
	if o.GlobalStock > 0 {
		parts = append(parts, c.T("the stock of the offer goes back up"))
	}
	if o.PlayerLimit > 0 {
		parts = append(parts, c.T("the player can buy it again"))
	}
	f.Offer = enumerate(c, parts)
	switch {
	case len(p.Applied()) > 0:
		f.Why = c.T("The slots bought were added at once to the player's storage: they cannot be taken back.")
	case v.Claimed > 0:
		f.Why = tr.Plural(c.Lang, v.Claimed, "%d gift of this purchase is already claimed: it cannot be taken back.", "%d gifts of this purchase are already claimed: they cannot be taken back.", v.Claimed)
	}
	if f.Why != "" {
		q := url.Values{"text": {"Refund: " + v.P.Offer}}
		other := false
		for _, l := range p.Cost {
			if l.Type == shopsvc.CostUnit || l.Type == shopsvc.CostEventToken {
				continue
			}
			// The quick form gives gems, zel, karma and items; the Gifts tab gives the rest.
			if other = l.Type == shopsvc.CostGuildTokens; other {
				break
			}
			q.Set("kind", l.Type)
			q.Set("count", itoa(l.Count))
			if l.ID != "" {
				q.Set("item_id", l.ID)
			}
			break
		}
		if f.Gift = "/players/" + p.UserID + "/give?" + q.Encode(); other {
			f.Gift = "/players/" + p.UserID + "/gifts#send-gift"
		}
	}
	return f
}

// refund refunds a purchase (§ 14.5): only if nothing is claimed; the reason goes to the audit
// log.
func (m *module) refund(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := m.pathID(w, r, c, "purchase")
	if !ok {
		return
	}
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	if reason == "" || len([]rune(reason)) > shopsvc.MaxRefundReason {
		var errs errList
		errs.add("reason", c.T("Give the reason for the refund (500 characters at most): it goes to the audit log."))
		m.renderPurchase(w, r, c, id, http.StatusUnprocessableEntity, c.T("Nothing is refunded: the reason is missing."), errs)
		return
	}
	if _, err := m.shop.Refund(r.Context(), actorOf(c), id, reason); err != nil {
		e := admincore.AsError(err)
		switch {
		case e == nil:
			m.fail(w, r, c, err)
		case errors.Is(err, shopsvc.ErrNoPurchase):
			m.notFound(w, r, c, "purchase")
		case e.Status == admincore.StatusConflict:
			m.renderPurchase(w, r, c, id, http.StatusConflict, c.T("Rejected: %s.", c.Localize(err)), nil)
		default:
			m.renderPurchase(w, r, c, id, http.StatusUnprocessableEntity, c.T("Rejected: %s.", c.Localize(err)), nil)
		}
		return
	}
	http.Redirect(w, r, "/shop/purchases/"+itoa(id)+"?done=refunded", http.StatusSeeOther)
}

// ---- Statistics ---------------------------------------------------------------------------

type offerTotal struct {
	ID                                        int64
	Title                                     string
	Src, Icon                                 string
	Purchases, Quantity, Buyers, Spent, Given int64
}

type statsView struct {
	Tabs      []tab
	From, To  string
	Days      []shopsvc.DayStats
	Total     shopsvc.DayStats
	Offers    []offerTotal
	Truncated bool
	Errors    errList
	Balance   i18n.Msg // the gems of the range, in a sentence
	Ranges    []statRange
}

// statRange is a ready-made range of dates.
type statRange struct {
	Label   i18n.Msg
	Href    string
	Current bool
}

// stats shows the shop per day (gems spent and delivered, to watch the economy) and per offer,
// over a range of days (server time zone; 30 days by default).
func (m *module) stats(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	q, lang := r.URL.Query(), c.Lang
	now := m.now().Unix()
	to := shopsvc.DayStart(now)
	from := shopsvc.DayStart(to - 29*24*3600 + 3600)
	v := statsView{Tabs: tabs("/shop/statistics"), From: strings.TrimSpace(q.Get("from")), To: strings.TrimSpace(q.Get("to"))}
	if v.From != "" {
		if t, ok := zoneDay(v.From); ok {
			from = t
		} else {
			v.Errors.add("from", tr.T(lang, "From: a date (YYYY-MM-DD)."))
		}
	}
	if v.To != "" {
		if t, ok := zoneDay(v.To); ok {
			to = t
		} else {
			v.Errors.add("to", tr.T(lang, "To: a date (YYYY-MM-DD)."))
		}
	}
	end := shopsvc.DayStart(to + 25*3600) // the day after the last day, at midnight (server time zone)
	if v.From == "" {
		v.From = web.InZone(from).Format("2006-01-02")
	}
	if v.To == "" {
		v.To = web.InZone(to).Format("2006-01-02")
	}
	days, err := m.shop.DailyStats(r.Context(), from, end)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	sort.SliceStable(days, func(i, j int) bool { return days[i].Day > days[j].Day })
	v.Days = days
	for _, d := range days {
		v.Total.Purchases += d.Purchases
		v.Total.GemsSpent += d.GemsSpent
		v.Total.GemsGiven += d.GemsGiven
	}
	switch net := v.Total.GemsGiven - v.Total.GemsSpent; {
	case net > 0:
		v.Balance = tr.M("The shop put %s gems into the game over these days.", i18n.Num(net))
	case net < 0:
		v.Balance = tr.M("The shop took %s gems out of the game over these days.", i18n.Num(-net))
	default:
		v.Balance = tr.N("The shop took as many gems as it gave over these days.")
	}
	today := shopsvc.DayStart(now)
	for _, n := range []int64{7, 30, 90} {
		a, b := web.InZone(shopsvc.DayStart(today-(n-1)*24*3600+3600)).Format("2006-01-02"), web.InZone(today).Format("2006-01-02")
		v.Ranges = append(v.Ranges, statRange{tr.M("%d days", n), "/shop/statistics?from=" + a + "&to=" + b, v.From == a && v.To == b})
	}
	_, offers, err := m.offerTitles(r)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	ps, err := m.shop.Purchases(r.Context(), shopsvc.PurchaseFilter{State: shopsvc.PurchaseDone, From: from, To: end, Limit: 10000})
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Truncated = len(ps) >= 10000
	titles := map[int64]string{}
	for _, o := range offers {
		titles[o.ID] = o.Title(c.Lang)
	}
	byOffer := map[int64]*offerTotal{}
	buyers := map[int64]map[string]bool{}
	for _, p := range ps {
		t, ok := byOffer[p.OfferID]
		if !ok {
			t = &offerTotal{ID: p.OfferID, Title: titles[p.OfferID]}
			t.Src, t.Icon = m.offerArt(p.Rewards)
			byOffer[p.OfferID], buyers[p.OfferID] = t, map[string]bool{}
		}
		t.Purchases++
		t.Quantity += p.Quantity
		t.Spent += gemsOf(p.Cost)
		t.Given += gemsOf(p.Rewards)
		buyers[p.OfferID][p.UserID] = true
	}
	for id, t := range byOffer {
		t.Buyers = int64(len(buyers[id]))
		v.Offers = append(v.Offers, *t)
	}
	sort.Slice(v.Offers, func(i, j int) bool {
		if v.Offers[i].Purchases != v.Offers[j].Purchases {
			return v.Offers[i].Purchases > v.Offers[j].Purchases
		}
		return v.Offers[i].ID < v.Offers[j].ID
	})
	p := m.page(r, c, c.T("Shop statistics"), web.Crumb{Label: c.T("Statistics")})
	p.Lead = c.T("The purchases made, refunds left out, per day and per offer.")
	webadmin.Guide(p, c.T("A gem delivered is a new gem in the game; a gem spent is gone. Keep an eye on both."), web.MoodNeutral)
	status := http.StatusOK
	if len(v.Errors) > 0 {
		p.Problem = c.T("A date is badly entered: the default range is used for it.")
		status = http.StatusUnprocessableEntity
	}
	p.Data = v
	m.render(w, r, status, "statistics", p)
}
