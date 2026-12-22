package shop

// The shop as the players see it: its sections and their offers as cards, in their order, with
// what is on sale, what starts or ends soon and what has a problem; then an offer's page
// (what it gives, its sentence, the player's page, the figures) and its actions. Writes go
// through internal/shop (transaction, audit). The form is in sell.go.

import (
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	shopsvc "bfserver/internal/shop"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// ---- The shop -----------------------------------------------------------------------------

// card is an offer in the shop.
type card struct {
	ID          int64
	Title       string
	Src, Icon   string
	Gives       string
	Price       []amount
	State, Pill string // c-state, or the word of a pill when the vocabulary has none
	Sale        string
	Sold        string
	Native      bool
	Problem     *point
	First, Last bool
}

// shopSection is a category and its cards.
type shopSection struct {
	ID          int64
	Title       string
	Closed      bool
	Cards       []card
	First, Last bool
}

type filterLink struct {
	Key, Label string
	Count      int
	Current    bool
}

type listView struct {
	Tabs     []tab
	Sections []shopSection
	Filters  []filterLink
	Filter   string
	CanWrite bool
	Total    int
	Shown    int
}

var filterOrder = []struct {
	key   string
	label i18n.Msg
}{
	{"", tr.N("The whole shop")}, {"on-sale", tr.N("On sale now")}, {"soon", tr.N("Starting or ending soon")}, {"problems", tr.N("To fix##filter")},
	{"upcoming", tr.N("Upcoming")}, {"draft", tr.N("Drafts")}, {"suspended", tr.N("Paused")}, {"ended", tr.N("Ended")}, {"archive", tr.N("Archived")},
}

// serious are the points of a review that keep an offer from selling as intended; the others
// are opinions, shown on the offer's own page.
var serious = map[string]bool{"offer.invalid": true, "offer.free_unlimited": true, "offer.profit": true, "offer.category_closed": true, "offer.image_missing": true}

// problemOf returns the first serious point of an offer that sells or is about to.
func (m *module) problemOf(c *webadmin.Ctx, o *shopsvc.Offer, key string, rev diag.OfferReview, now int64) *point {
	if _, open := o.OpenPeriod(now); key == "draft" && open && !o.Always {
		return &point{Kind: "warn", Icon: "triangle-alert", Title: c.T("Still a draft"), Text: c.T("Its sale date has come: put it on sale, or change its dates.")}
	}
	if key != "on-sale" && key != "upcoming" {
		return nil
	}
	for _, f := range rev.Points {
		if !serious[f.Code] || f.Severity == diag.Info {
			continue
		}
		if p, ok := m.pointWords(c, f); ok {
			return &p
		}
	}
	return nil
}

// soon reports whether an active offer starts or ends within soonWindow.
func soon(o *shopsvc.Offer, key string, now int64) bool {
	if o.Always || key != "on-sale" && key != "upcoming" {
		return false
	}
	if p, ok := o.OpenPeriod(now); ok {
		return p.End-now <= soonWindow
	}
	p, ok := o.NextPeriod(now)
	return ok && p.Start-now <= soonWindow
}

func (m *module) categoryNames(r *http.Request) (map[int64]shopsvc.Category, []shopsvc.Category, error) {
	cats, err := m.shop.Categories(r.Context())
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[int64]shopsvc.Category, len(cats))
	for _, c := range cats {
		byID[c.ID] = c
	}
	return byID, cats, nil
}

// reviews returns the review of each offer, by id.
func (m *module) reviews(r *http.Request) map[int64]diag.OfferReview {
	out := map[int64]diag.OfferReview{}
	if m.cfg.Diag == nil {
		return out
	}
	all, err := m.cfg.Diag.ShopReview(r.Context(), m.now())
	if err != nil {
		m.log.Error("shop: review of the offers", "error", err)
	}
	for _, rev := range all {
		out[rev.ID] = rev
	}
	return out
}

func (m *module) card(c *webadmin.Ctx, o *shopsvc.Offer, rev diag.OfferReview, now int64) (k card, key string) {
	key, label, _ := offerStatus(c.Lang, o, now)
	k = card{ID: o.ID, Title: o.Title(c.Lang), Gives: m.linesWords(c, o.Rewards), Price: m.amounts(c, o.Cost), Sale: m.saleWords(c, o, now),
		Native: o.HasChannel(shopsvc.ChannelNative), Problem: m.problemOf(c, o, key, rev, now)}
	k.Src, k.Icon = m.offerArt(o.Rewards)
	if k.State = stateOf(o, key, now, k.Problem != nil); k.State == "" {
		k.Pill = label
	}
	switch {
	case o.GlobalStock > 0:
		k.Sold = c.T("%s sold of %s", web.Number(c.Lang, o.Sold), web.Number(c.Lang, o.GlobalStock))
	case o.Sold > 0:
		k.Sold = c.T("%s sold", web.Number(c.Lang, o.Sold))
	default:
		k.Sold = c.T("none sold yet")
	}
	return k, key
}

func (m *module) list(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	offers, err := m.shop.Offers(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	_, cats, err := m.categoryNames(r)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	now, revs := m.now().Unix(), m.reviews(r)
	filter := r.URL.Query().Get("filter")
	v := listView{Tabs: tabs(section), Filter: filter, CanWrite: c.Account.Can(adminauth.PermContentWrite), Total: len(offers)}
	counts, byCat := map[string]int{}, map[int64][]card{}
	for i := range offers {
		o := &offers[i]
		k, key := m.card(c, o, revs[o.ID], now)
		in := map[string]bool{key: true, "": key != "archive", "soon": soon(o, key, now), "problems": k.Problem != nil}
		for f, ok := range in {
			if ok {
				counts[f]++
			}
		}
		if in[filter] {
			byCat[o.CategoryID] = append(byCat[o.CategoryID], k)
			v.Shown++
		}
	}
	whole := filter == ""
	add := func(s shopSection) {
		if len(s.Cards) == 0 && !(whole && s.ID != 0) {
			return
		}
		for i := range s.Cards {
			s.Cards[i].First, s.Cards[i].Last = i == 0, i == len(s.Cards)-1
		}
		v.Sections = append(v.Sections, s)
	}
	kept := cats[:0:0]
	for _, cat := range cats {
		if cat.State != shopsvc.CategoryArchived || len(byCat[cat.ID]) > 0 {
			kept = append(kept, cat)
		}
	}
	for i, cat := range kept {
		add(shopSection{ID: cat.ID, Title: cat.Title(c.Lang), Closed: cat.State != shopsvc.CategoryActive, Cards: byCat[cat.ID],
			First: i == 0, Last: i == len(kept)-1})
	}
	add(shopSection{Title: web.T(c.Lang, "shop.other"), Cards: byCat[0]})
	for _, f := range filterOrder {
		if n := counts[f.key]; n > 0 || f.key == "" || f.key == "on-sale" || f.key == filter {
			v.Filters = append(v.Filters, filterLink{Key: f.key, Label: c.Text(f.label), Count: n, Current: f.key == filter})
		}
	}
	p := m.page(r, c, c.T("Shop"))
	p.Lead = c.T("What players buy with what they earn in the game. The sections and the offers are in the order they see.")
	switch n := counts["problems"]; {
	case n > 0:
		webadmin.Guide(p, tr.Plural(c.Lang, n, "%d offer does not sell as it should. Its card says why.", "%d offers do not sell as they should. Their cards say why.", n), web.MoodWorried)
	case counts["on-sale"] == 0 && counts["upcoming"] == 0 && len(offers) > 0:
		webadmin.Guide(p, c.T("Nothing is on sale: players find an empty shop."), web.MoodWorried)
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "offers", p)
}

// ---- Detail page --------------------------------------------------------------------------

type statLine struct {
	Label string
	Value int64
}

type dayRow struct {
	Day                                                 string
	Purchases, Quantity, Buyers, Refunded, Spent, Given int64
}

// task is a card of "And now?".
type task struct{ Href, Icon, Title, Text string }

type showView struct {
	Tabs      []tab
	O         shopsvc.Offer
	Title     string
	State     string
	Pill      string
	Key       string
	Channel   string
	Category  *shopsvc.Category
	Gives     []amount
	Price     []amount
	Trade     i18n.Msg
	Sale      string
	Points    []point
	Fair      *point
	Phones    []phoneView
	Receipt   string
	Undo      string // the POST that undoes what was just done
	UndoLabel string
	Next      []task
	Effect    string
	Note      string
	Sellable  bool // what "Put on sale" needs is there
	Periods   []periodRow
	Stats     shopsvc.OfferStats
	Spent     []statLine
	Given     []statLine
	Days      []dayRow
	Recent    []purchaseRow
	More      bool
	CanWrite  bool
}

// statLines returns one total per key ("gems", "item:20000"…), as labels.
func (m *module) statLines(lang string, totals map[string]int64, cost bool) []statLine {
	keys := make([]string, 0, len(totals))
	for k := range totals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]statLine, 0, len(keys))
	for _, k := range keys {
		t, id, _ := strings.Cut(k, ":")
		label := rewardLabel(lang, t)
		if cost {
			label = costLabel(lang, t)
		}
		if id != "" {
			if name := m.entityName(t, id); name != "" {
				label += " " + name
			}
			label += " (" + id + ")"
		}
		out = append(out, statLine{Label: capitalize(label), Value: totals[k]})
	}
	return out
}

// dayRows returns the purchases per day (server time zone), newest first.
func dayRows(ps []shopsvc.Purchase) []dayRow {
	byDay := map[string]*dayRow{}
	buyers := map[string]map[string]bool{}
	var days []string
	for _, p := range ps {
		day := web.InZone(p.CreatedAt).Format("2006-01-02")
		d, ok := byDay[day]
		if !ok {
			d = &dayRow{Day: day}
			byDay[day], buyers[day] = d, map[string]bool{}
			days = append(days, day)
		}
		if p.State == shopsvc.PurchaseRefunded {
			d.Refunded++
			continue
		}
		d.Purchases++
		d.Quantity += p.Quantity
		d.Spent += gemsOf(p.Cost)
		d.Given += gemsOf(p.Rewards)
		buyers[day][p.UserID] = true
	}
	sort.Sort(sort.Reverse(sort.StringSlice(days)))
	out := make([]dayRow, 0, len(days))
	for _, day := range days {
		d := byDay[day]
		d.Buyers = int64(len(buyers[day]))
		out = append(out, *d)
	}
	return out
}

func (m *module) show(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := m.pathID(w, r, c, "offer")
	if !ok {
		return
	}
	m.renderShow(w, r, c, id, http.StatusOK, "")
}

// announceURL opens the announcement of an offer, already filled in, in the language of the
// admin like the text models of the announcements.
func (m *module) announceURL(c *webadmin.Ctx, o *shopsvc.Offer, now int64) string {
	q := url.Values{"title": {o.Title(c.Lang)}}
	text := o.Text(c.Lang)
	if got := strings.Join(m.gameLines(c.Lang, o.Rewards), ", "); got != "" {
		line := c.T("In the shop: %s, for free.", got)
		if cost := strings.Join(m.gameLines(c.Lang, o.Cost), ", "); cost != "" {
			line = c.T("In the shop: %s, for %s.", got, cost)
		}
		text = strings.TrimSpace(text + "\n\n" + line)
	}
	q.Set("text", text)
	if p, ok := o.OpenPeriod(now); ok && !o.Always {
		q.Set("end", zoneLocal(p.End))
	} else if p, ok := o.NextPeriod(now); ok && !o.Always {
		q.Set("start", zoneLocal(p.Start))
		q.Set("end", zoneLocal(p.End))
	}
	return "/news/announce?" + q.Encode()
}

func (m *module) renderShow(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, id int64, status int, problem string) {
	ctx := r.Context()
	o, err := m.shop.Offer(ctx, id)
	if err == shopsvc.ErrNoOffer {
		m.notFound(w, r, c, "offer")
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	now := m.now().Unix()
	key, label, _ := offerStatus(c.Lang, &o, now)
	base := "/shop/offers/" + itoa(id)
	v := showView{Tabs: tabs(section), O: o, Title: o.Title(c.Lang), Key: key, Channel: channelLabel(c.Lang, o.Channels),
		Gives: m.amounts(c, o.Rewards), Price: m.amounts(c, o.Cost), Trade: m.tradeWords(c, &o), Sale: m.saleWords(c, &o, now),
		CanWrite: c.Account.Can(adminauth.PermContentWrite)}
	if o.CategoryID != 0 {
		if cat, err := m.shop.Category(ctx, o.CategoryID); err == nil {
			v.Category = &cat
		}
	}
	v.Phones = m.phones(c.Lang, &o, v.Category, now)
	rev := m.review(r, o)
	if key != "ended" && key != "archive" {
		v.Points, v.Fair = m.points(c, rev), m.fair(c, rev, &o)
	}
	if v.State = stateOf(&o, key, now, m.problemOf(c, &o, key, rev, now) != nil); v.State == "" {
		v.Pill = label
	}
	v.Sellable = o.Always || len(o.Periods) > 0
	for i, p := range o.Periods {
		v.Periods = append(v.Periods, periodRow{N: i, Start: moment(c, p.Start), End: lastMoment(c, p.End), Open: p.Contains(now)})
	}
	if v.Stats, err = m.shop.OfferStats(ctx, id); err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Spent, v.Given = m.statLines(c.Lang, v.Stats.Spent, true), m.statLines(c.Lang, v.Stats.Given, false)
	all, err := m.shop.Purchases(ctx, shopsvc.PurchaseFilter{OfferID: id, Limit: 10000})
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Days = dayRows(all)
	recent := all
	if len(recent) > 10 {
		recent, v.More = recent[:10], true
	}
	v.Recent = m.purchaseRows(r, c, recent, map[int64]shopsvc.Offer{id: o})

	p := m.page(r, c, v.Title, web.Crumb{Label: c.T("Offer %d", id)})
	v.Receipt, p.Notice = p.Notice, "" // the receipt says it, with its way back
	line, mood := "", web.MoodNeutral
	switch {
	case v.Receipt == "":
	case key == "on-sale" || key == "upcoming":
		if r.URL.Query().Get("done") != "active" || !v.CanWrite {
			break
		}
		v.Undo, v.UndoLabel = base+"/suspend", c.T("Take it off sale")
		v.Effect, v.Note = web.EffectNow, c.T("on the shop page as soon as it is opened")
		if o.Channels == shopsvc.ChannelNative {
			v.Effect, v.Note = web.EffectLogin, c.T("in the Shop menu, when they come back to the home screen")
		}
		if key == "upcoming" {
			next, _ := o.NextPeriod(now)
			v.Note = c.T("from %s: it opens by itself", moment(c, next.Start))
		}
		v.Next = []task{
			{m.announceURL(c, &o, now), "megaphone", c.T("Announce it"), c.T("The text is already written: read it, then publish it.")},
			{section, "gem", c.T("See the shop"), c.T("Its place among the other offers, and the arrows to move it.")},
			{"/shop/new", "plus", c.T("Prepare another offer"), c.T("From a model, or from this one.")}}
		line, mood = c.T("Done! Players only come if they know about it: announce it."), web.MoodHappy
	case key == "suspended" && v.CanWrite:
		v.Undo, v.UndoLabel = base+"/activate", c.T("Put it back on sale")
	}
	if problem != "" {
		p.Problem, line, mood = problem, "", web.MoodWorried
	}
	p.Lead = c.T("What it gives, how it sells, and who bought it.")
	if line != "" {
		webadmin.Guide(p, line, mood)
	}
	p.Data = v
	m.render(w, r, status, "offer", p)
}

// act activates, suspends, archives or duplicates an offer.
func (m *module) act(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := m.pathID(w, r, c, "offer")
	if !ok {
		return
	}
	ctx, actor := r.Context(), actorOf(c)
	var err error
	target, code := id, ""
	switch r.PathValue("action") {
	case "activate":
		_, err = m.shop.SetOfferState(ctx, actor, id, shopsvc.StateActive)
		code = "active"
	case "suspend":
		_, err = m.shop.SetOfferState(ctx, actor, id, shopsvc.StatePaused)
		code = "suspended"
	case "archive":
		_, err = m.shop.SetOfferState(ctx, actor, id, shopsvc.StateArchived)
		code = "archive"
	case "duplicate":
		var dup shopsvc.Offer
		dup, err = m.shop.DuplicateOffer(ctx, actor, id)
		target, code = dup.ID, "duplicated"
	default:
		m.notFound(w, r, c, "page")
		return
	}
	if err != nil {
		e := admincore.AsError(err)
		switch {
		case e == nil:
			m.fail(w, r, c, err)
		case errors.Is(err, shopsvc.ErrNoOffer):
			m.notFound(w, r, c, "offer")
		case errors.Is(err, shopsvc.ErrOfferState):
			m.renderShow(w, r, c, id, http.StatusConflict, c.T("The state of the offer changed in the meantime, or does not allow this action. The page shows the current state."))
		default:
			m.renderShow(w, r, c, id, http.StatusUnprocessableEntity, c.T("Rejected: %s", c.Localize(err)))
		}
		return
	}
	http.Redirect(w, r, "/shop/offers/"+itoa(target)+"?done="+code, http.StatusSeeOther)
}

// order moves an offer, or a category (kind), one place up or down.
func (m *module) order(kind string) webadmin.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		id, ok := m.pathID(w, r, c, kind)
		if !ok {
			return
		}
		direction, move, anchor := r.PostFormValue("direction"), m.shop.MoveOffer, "#offer-"
		if direction != "up" && direction != "down" {
			m.notFound(w, r, c, "page")
			return
		}
		if kind == "category" {
			move, anchor = m.shop.MoveCategory, "#section-"
		}
		_, err := move(r.Context(), actorOf(c), id, direction == "up")
		switch {
		case err == nil:
			http.Redirect(w, r, section+"?done=order"+anchor+itoa(id), http.StatusSeeOther)
		case admincore.AsError(err) == nil:
			m.fail(w, r, c, err)
		case errors.Is(err, shopsvc.ErrNoOffer), errors.Is(err, shopsvc.ErrNoCategory):
			m.notFound(w, r, c, kind)
		default:
			m.message(w, r, c, http.StatusConflict, messageView{Icon: "ban", Title: c.T("Not moved"),
				Text: c.T("It is archived: it no longer has a place in the shop."), Href: section, Link: c.T("Back to the shop")})
		}
	}
}
