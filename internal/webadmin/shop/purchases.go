package shop

// The purchase log (filters, pagination, CSV export), a purchase's detail page (cost, content,
// gifts claimed or not) and its refund (joueurs.ecrire, sensitive mode, mandatory reason), then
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

type purchasesView struct {
	Tabs       []tab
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
	v.Rows = m.purchaseRows(c.Lang, ps, titles)
	base := filterQuery(q)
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
// They identify players: permission joueurs.exporter.
func (m *module) export(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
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

type purchaseView struct {
	Tabs      []tab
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
	titles := map[int64]string{}
	if o, err := m.shop.Offer(ctx, p.OfferID); err == nil {
		titles[o.ID] = o.TitleEN
	}
	v := purchaseView{Tabs: tabs("/shop/purchases"), P: m.purchaseRows(c.Lang, []shopsvc.Purchase{p}, titles)[0], Units: p.ConsumedUnits,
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
	if m.core != nil {
		if name, err := m.core.PlayerName(ctx, p.UserID); err == nil {
			v.Player = name
		}
	}
	pg := m.page(r, c, c.T("Purchase no. %d", id), web.Crumb{Label: c.T("Purchases"), Href: "/shop/purchases"}, web.Crumb{Label: c.T("Purchase %d", id)})
	if problem != "" {
		pg.Problem = problem
	}
	pg.Data = v
	m.render(w, r, status, "purchase", pg)
}

// refund refunds a purchase (§ 14.5): only if nothing is claimed; the reason goes to the audit
// log.
func (m *module) refund(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := m.pathID(w, r, c, "purchase")
	if !ok {
		return
	}
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	if reason == "" || len([]rune(reason)) > 500 {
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
	titles, _, err := m.offerTitles(r)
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
	byOffer := map[int64]*offerTotal{}
	buyers := map[int64]map[string]bool{}
	for _, p := range ps {
		t, ok := byOffer[p.OfferID]
		if !ok {
			t = &offerTotal{ID: p.OfferID, Title: titles[p.OfferID]}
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
	status := http.StatusOK
	if len(v.Errors) > 0 {
		p.Problem = c.T("A date is badly entered: the default range is used for it.")
		status = http.StatusUnprocessableEntity
	}
	p.Data = v
	m.render(w, r, status, "statistics", p)
}
