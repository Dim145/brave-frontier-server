package shop

// The words and the pictures of an offer: what it gives, what it costs, when it sells, how the
// player's page shows it. The sentences to read back are written here only; the script of the
// form asks the server for them (sell.js).

import (
	"net/http"
	"strconv"
	"strings"

	"bfserver/internal/admincore"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	shopsvc "bfserver/internal/shop"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// kindArt is the picture of a kind of line (relative to content/), and the icon shown without it.
var kindArt = map[string]struct{ rel, icon string }{
	"gems": {"common/gem_thum.png", "gem"}, "zel": {"common/zell_thum.png", "crown"}, "karma": {"common/karma_thum.png", "sparkles"},
	"unit": {"common/unit_thum.png", "swords"}, "item": {"common/material_thum.png", "layers"},
	"material": {"common/material_thum.png", "layers"}, "sphere": {"common/material_thum.png", "layers"},
	"summon_ticket": {"shop_buy_coin/ticket_thum.png", "star"}, "summon_ticket_v2": {"shop_buy_coin/ticket_thum.png", "star"},
	"summoner_sp": {"common/summoner_sp_thum.png", "activity"}, "guild_tokens": {"", "flag"}, "dungeon_key": {"", "key-round"},
	"medal": {"medal/bravemedal_thum.png", "badge-check"}, "event_token": {"", "circle-dot"}, "selector_ticket": {"shop_buy_coin/ticket_thum.png", "star"},
	"summoner_arm": {"", "swords"}, shopsvc.ExpandUnitBox: {"", "users"}, shopsvc.ExpandItemBox: {"", "layers"}, shopsvc.ExpandFriends: {"", "user-plus"},
}

// picture returns the address of a content file, "" when it is missing.
func (m *module) picture(rel string) string {
	if rel == "" || m.cfg.HasContent == nil || !m.cfg.HasContent(rel) {
		return ""
	}
	return "/content/" + rel
}

// thumb returns the picture of the unit or the item of a line, "" without one.
func (m *module) thumb(l shopsvc.Line) string {
	n, err := strconv.ParseInt(l.ID, 10, 32)
	cat := m.catalog()
	if err != nil || cat == nil {
		return ""
	}
	switch l.Type {
	case "unit":
		if u, ok := cat.Unit(int32(n)); ok {
			return m.picture(u.Thumb())
		}
	case "item", "material", "sphere":
		if it, ok := cat.Item(int32(n)); ok {
			return m.picture(it.Thumb())
		}
	}
	return ""
}

// art returns the picture of a line and its icon.
func (m *module) art(l shopsvc.Line) (src, icon string) {
	a := kindArt[l.Type]
	if src = m.thumb(l); src == "" && l.Type == "event_token" && l.ID != "" {
		src = m.picture("mytown_top/event_token_" + strings.Repeat("0", max(0, 4-len(l.ID))) + l.ID + "_item_icon.png")
	}
	if src == "" {
		_, rel := admincore.GiftName(l.Type, l.ID)
		src = m.picture(rel)
	}
	if src == "" {
		src = m.picture(a.rel)
	}
	return src, a.icon
}

// offerArt is the picture that stands for an offer: that of the page (its first unit or item
// with an image), otherwise that of its first content.
func (m *module) offerArt(lines []shopsvc.Line) (src, icon string) {
	for _, l := range lines {
		if src := m.thumb(l); src != "" {
			return src, kindArt[l.Type].icon
		}
	}
	if len(lines) > 0 {
		return m.art(lines[0])
	}
	return "", "gem"
}

// lineName names a line as the game does, in the language lang: "Vargas", "Gems".
func (m *module) lineName(lang string, l shopsvc.Line) string {
	label := web.T(lang, "shop.kind."+l.Type)
	if l.ID == "" {
		return label
	}
	snap := m.catalog()
	if n, err := strconv.ParseInt(l.ID, 10, 32); err == nil && snap != nil {
		names := snap.In(lang)
		switch l.Type {
		case "unit":
			if u, ok := snap.Unit(int32(n)); ok && u.Name != "" {
				return names.Unit(u.ID, u.Name)
			}
		case "item", "material", "sphere":
			if it, ok := snap.Item(int32(n)); ok && it.Name != "" {
				return it.Name
			}
		case "event_token":
			if en := snap.TokenName(int32(n)); en != "" && !strings.HasPrefix(en, "#") {
				return names.Token(int32(n), en)
			}
		}
	}
	if name, _ := admincore.GiftName(l.Type, l.ID); name != "" {
		return name
	}
	return label + " #" + l.ID
}

// gameLine writes a line as the player's page does: "50 Gems", "Vargas ×2", "+20 unit slots".
func (m *module) gameLine(lang string, l shopsvc.Line) string {
	n, name := web.Number(lang, l.Count), m.lineName(lang, l)
	switch {
	case shopsvc.IsExpansion(l.Type):
		return web.T(lang, "shop.line.slots", n, name)
	case l.ID == "":
		return web.T(lang, "shop.line.count", n, name)
	}
	return web.T(lang, "shop.line.named", name, n)
}

func (m *module) gameLines(lang string, lines []shopsvc.Line) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if l.Count > 0 && (l.ID != "" || !needsID(l.Type, false)) {
			out = append(out, m.gameLine(lang, l))
		}
	}
	return out
}

// amount is a line with its picture.
type amount struct{ Src, Icon, Text string }

func (m *module) amounts(c *webadmin.Ctx, lines []shopsvc.Line) []amount {
	out := make([]amount, 0, len(lines))
	for _, l := range lines {
		a := amount{Text: m.words(c, l)}
		a.Src, a.Icon = m.art(l)
		out = append(out, a)
	}
	return out
}

// words writes a line inside a sentence: "5 gems", "2 Cure".
func (m *module) words(c *webadmin.Ctx, l shopsvc.Line) string {
	n := web.Number(c.Lang, l.Count)
	one := l.Count == 1
	switch l.Type {
	case "gems":
		return tr.Plural(c.Lang, int(l.Count), "%s gem", "%s gems", n)
	case "summon_ticket":
		return tr.Plural(c.Lang, int(l.Count), "%s summon ticket", "%s summon tickets", n)
	case "guild_tokens":
		return tr.Plural(c.Lang, int(l.Count), "%s guild token", "%s guild tokens", n)
	}
	if l.ID == "" {
		if shopsvc.IsExpansion(l.Type) {
			return n + " " + rewardLabel(c.Lang, l.Type)
		}
		return n + " " + strings.ToLower(m.lineName(c.Lang, l))
	}
	if one {
		return m.lineName(c.Lang, l)
	}
	return n + " " + m.lineName(c.Lang, l)
}

// enumerate writes "a, b and c".
func enumerate(c *webadmin.Ctx, parts []string) string {
	if n := len(parts); n > 1 {
		return c.T("%s and %s##list", strings.Join(parts[:n-1], ", "), parts[n-1])
	}
	return strings.Join(parts, "")
}

func (m *module) linesWords(c *webadmin.Ctx, lines []shopsvc.Line) string {
	parts := make([]string, 0, len(lines))
	for _, l := range lines {
		if l.Count > 0 && (l.ID != "" || !needsID(l.Type, false)) {
			parts = append(parts, m.words(c, l))
		}
	}
	return enumerate(c, parts)
}

var shortDays = [7]i18n.Msg{tr.N("Sun##day"), tr.N("Mon##day"), tr.N("Tue##day"), tr.N("Wed##day"), tr.N("Thu##day"), tr.N("Fri##day"), tr.N("Sat##day")}

func day(c *webadmin.Ctx, unix int64) string {
	t := gme.GameTime(unix)
	return c.Text(shortDays[t.Weekday()]) + " " + i18n.DayMonth(t).In(c.Lang)
}

// moment writes "Thu 24 Dec at 18:00", server time.
func moment(c *webadmin.Ctx, unix int64) string {
	return c.T("%s at %s##day, time", day(c, unix), gme.GameTime(unix).Format("15:04"))
}

// lastMoment writes the end of a sale; one that ends at 00:00 ends the evening before.
func lastMoment(c *webadmin.Ctx, end int64) string {
	if gme.GameTime(end).Format("15:04") == "00:00" {
		return c.T("%s at midnight", day(c, end-1))
	}
	return moment(c, end)
}

// saleWords writes when an offer sells and how many times, in one sentence.
func (m *module) saleWords(c *webadmin.Ctx, o *shopsvc.Offer, now int64) string {
	var when string
	open, isOpen := o.OpenPeriod(now)
	next, isNext := o.NextPeriod(now)
	switch {
	case o.Always:
		when = c.T("Always on sale")
	case len(o.Periods) == 0:
		return c.T("No date yet: the offer cannot go on sale.")
	case !isOpen && !isNext:
		return c.T("The sale is over since %s.", lastMoment(c, o.Periods[len(o.Periods)-1].End))
	default:
		p := open
		if !isOpen {
			p = next
		}
		when = c.T("On sale from %s to %s", moment(c, p.Start), lastMoment(c, p.End))
	}
	parts := []string{when}
	if o.PlayerLimit > 0 {
		each := ""
		switch {
		case o.LimitReset == shopsvc.ResetDaily:
			each = c.T("a day")
		case o.LimitReset == shopsvc.ResetWeekly:
			each = c.T("a week")
		case o.LimitReset == shopsvc.ResetPeriod && len(o.Periods) > 1:
			each = c.T("at each sale")
		}
		limit := c.T("once per player")
		if o.PlayerLimit > 1 {
			limit = c.T("%s times per player", web.Number(c.Lang, o.PlayerLimit))
		}
		if each != "" {
			limit += " " + each
		}
		parts = append(parts, limit)
	} else {
		parts = append(parts, c.T("without a limit per player"))
	}
	if o.GlobalStock > 0 {
		parts = append(parts, c.T("%s in all", web.Number(c.Lang, o.GlobalStock)))
	}
	if o.MinLevel > 1 {
		parts = append(parts, c.T("from level %s", web.Number(c.Lang, o.MinLevel)))
	}
	out := strings.Join(parts, ", ") + "."
	if n := len(o.Periods); !o.Always && n > 1 {
		out += " " + tr.Plural(c.Lang, n, "%d sale planned.", "%d sales planned.", n)
	}
	return out
}

// tradeWords writes the exchange: "For 50 gems, the player receives 5 gems and 1 Cure."
func (m *module) tradeWords(c *webadmin.Ctx, o *shopsvc.Offer) i18n.Msg {
	gives, costs := m.linesWords(c, o.Rewards), m.linesWords(c, o.Cost)
	switch {
	case gives == "":
		return tr.N("Nothing to receive yet: add a content.")
	case costs == "":
		return tr.M("<strong>For free</strong>, the player receives <strong>%s</strong>.", gives)
	}
	return tr.M("For <strong>%s</strong>, the player receives <strong>%s</strong>.", costs, gives)
}

// ---- State -----------------------------------------------------------------------------------

// endingSoon: a sale that ends within this time is said to be ending; the "soon" view looks
// soonWindow ahead.
const (
	endingSoon = 3 * 24 * 3600
	soonWindow = 7 * 24 * 3600
)

// stateOf returns the state of an offer in the vocabulary of the admin (c-state); "" for those
// it has no word for (paused, archived: a pill says them).
func stateOf(o *shopsvc.Offer, key string, now int64, wrong bool) string {
	switch key {
	case "draft":
		return web.StateDraft
	case "ended":
		return web.StateEnded
	case "suspended", "archive":
		return ""
	}
	switch {
	case wrong:
		return web.StateFix
	case key == "upcoming":
		return web.StateScheduled
	}
	if p, ok := o.OpenPeriod(now); ok && !o.Always && p.End-now <= endingSoon {
		return web.StateEnding
	}
	return web.StateLive
}

// ---- What the checks say ----------------------------------------------------------------------

// point is a finding of the shop checks (internal/diag/shop.go) in the reader's language.
type point struct {
	Kind  string // ok, info, warn, err (gc-note-*)
	Icon  string
	Title string
	Text  string
	Href  string
	Link  string
}

// contentName names a key of diag.OfferValue ("gems", "item:20000") inside a sentence.
func (m *module) contentName(c *webadmin.Ctx, key string) string {
	kind, id, _ := strings.Cut(key, ":")
	if kind == "gems" {
		return c.T("gems##currency")
	}
	name := m.lineName(c.Lang, shopsvc.Line{Type: kind, ID: id})
	if id == "" {
		name = strings.ToLower(name)
	}
	return name
}

func (m *module) pointWords(c *webadmin.Ctx, f diag.Finding) (point, bool) {
	x := f.Facts
	p := point{Kind: "warn", Icon: "triangle-alert"}
	switch f.Severity {
	case diag.Urgent:
		p.Kind, p.Icon = "err", "octagon-alert"
	case diag.Info:
		p.Kind, p.Icon = "info", "info"
	}
	num := func(n int64) string { return web.Number(c.Lang, n) }
	factor := func(v float64) string {
		out := strconv.FormatFloat(v, 'f', -1, 64)
		if c.Lang == "fr" {
			out = strings.Replace(out, ".", ",", 1)
		}
		return out
	}
	switch f.Code {
	case "offer.invalid":
		p.Title, p.Text = c.T("The offer cannot be sold as it is"), x.Message
	case "offer.free_unlimited":
		p.Title = c.T("Free, and without a limit")
		p.Text = c.T("Anyone can take it again and again. Add a price or a limit per player.")
	case "offer.free":
		p.Title, p.Text = c.T("This offer is free"), c.T("The limit per player keeps it from being taken endlessly.")
	case "offer.profit":
		p.Title = c.T("This price is below the value of its content")
		p.Text = c.T("The player pays %s %s and gets %s back.", num(x.Total), m.contentName(c, x.Reason), num(x.Count))
		if x.Reason == "zel" {
			p.Text = c.T("The player pays %s zel and gets %s back, counting the sale of the items in the game.", num(x.Total), num(x.Count))
		}
	case "offer.generous":
		p.Title = c.T("Very generous next to your other offers")
		p.Text = c.T("For the same number of %s, it gives about %s times more %s.", m.contentName(c, x.Reason), factor(x.Factor), m.contentName(c, x.Items[0].ID))
	case "offer.stingy":
		p.Title = c.T("Dearer than your other offers")
		p.Text = c.T("For the same number of %s, it gives about %s times less %s.", m.contentName(c, x.Reason), factor(float64(int64(10/x.Factor+0.5))/10), m.contentName(c, x.Items[0].ID))
	case "offer.no_period":
		p.Title, p.Text = c.T("No sale date"), c.T("Choose when it sells, or \"Always\".")
	case "offer.over":
		p.Title, p.Text = c.T("The sale is over"), c.T("Its last date has passed: it no longer shows.")
	case "offer.category_closed":
		p.Title = c.T("Nobody sees it")
		p.Text = c.T("Its section \"%s\" is closed.", x.Items[0].Name)
		p.Href, p.Link = "/shop/categories/"+x.Items[0].ID, c.T("Open the section##link")
	case "offer.sold_out":
		p.Title, p.Text = c.T("Sold out"), c.T("The %s copies are sold. Raise the stock to sell more.", num(x.Total))
	case "offer.image_missing":
		p.Title, p.Text = c.T("An image is missing"), c.T("The game does not have %s: the bundle would show without it.", strings.Join(x.Paths, ", "))
	default:
		return p, false
	}
	return p, true
}

func (m *module) points(c *webadmin.Ctx, r diag.OfferReview) []point {
	var out []point
	for _, f := range r.Points {
		if p, ok := m.pointWords(c, f); ok {
			out = append(out, p)
		}
	}
	return out
}

// fair is the line shown when nothing stands out: the price was compared, or could not be.
func (m *module) fair(c *webadmin.Ctx, r diag.OfferReview, o *shopsvc.Offer) *point {
	if len(o.Rewards) == 0 || len(o.Cost) == 0 {
		return nil
	}
	for _, f := range r.Points {
		switch f.Code {
		case "offer.invalid", "offer.profit", "offer.generous", "offer.stingy":
			return nil
		}
	}
	if r.Value.Compared == 0 {
		return &point{Kind: "info", Icon: "info", Title: c.T("Nothing to compare this price with"),
			Text: c.T("No other offer sells the same thing for the same currency.")}
	}
	return &point{Kind: "ok", Icon: "circle-check", Title: c.T("In line with your other offers"),
		Text: tr.Plural(c.Lang, r.Value.Compared, "Compared with %d offer that gives %s for %s.", "Compared with %d offers that give %s for %s.",
			r.Value.Compared, m.contentName(c, r.Value.Reward.ID), m.contentName(c, r.Value.Cost))}
}

// review reads an offer, saved or typed; without the diagnostics, an empty review.
func (m *module) review(r *http.Request, o shopsvc.Offer) diag.OfferReview {
	if m.cfg.Diag == nil {
		return diag.OfferReview{}
	}
	rev, err := m.cfg.Diag.OfferReview(r.Context(), o, m.now())
	if err != nil {
		m.log.Error("shop: review of an offer", "offer", o.ID, "error", err)
	}
	return rev
}

// ---- The player's page -------------------------------------------------------------------------

// phoneView is the offer on the player's page (internal/server/shop_page.go), in one language.
type phoneView struct {
	ID, Lang, Shop, Section string
	Src                     string
	Title, Text             string
	Lines                   []string
	Price                   string
	Free                    bool
	Facts                   []string
	Buy                     string
	Coins                   []phoneCoin
}

type phoneCoin struct{ Label, Value string }

func (m *module) phone(lang string, o *shopsvc.Offer, cat *shopsvc.Category, now int64) phoneView {
	v := phoneView{ID: "sh-phone-" + lang, Lang: lang, Shop: web.T(lang, "shop.title"), Section: web.T(lang, "shop.other"), Title: o.Title(lang), Text: o.Text(lang),
		Lines: m.gameLines(lang, o.Rewards), Price: web.T(lang, "shop.free"), Free: true, Buy: web.T(lang, "shop.buy"),
		Coins: []phoneCoin{{web.T(lang, "shop.kind.gems"), web.Number(lang, 120)}, {web.T(lang, "shop.kind.zel"), web.Number(lang, 250000)}}}
	if cat != nil {
		v.Section = cat.Title(lang)
	}
	for _, l := range o.Rewards {
		if v.Src = m.thumb(l); v.Src != "" {
			break
		}
	}
	if cost := m.gameLines(lang, o.Cost); len(cost) > 0 {
		v.Price, v.Free = web.T(lang, "shop.price", strings.Join(cost, ", ")), false
	}
	if o.PlayerLimit > 0 {
		v.Facts = append(v.Facts, web.T(lang, "shop.left.player", web.Number(lang, o.PlayerLimit)))
	}
	if o.GlobalStock > 0 {
		v.Facts = append(v.Facts, web.T(lang, "shop.left.stock", web.Number(lang, max(o.GlobalStock-o.Sold, 0))))
	}
	if !o.Always {
		if p, ok := o.OpenPeriod(now); ok {
			v.Facts = append(v.Facts, web.T(lang, "shop.until", shopsvc.FormatDate(lang, p.End)))
		} else if p, ok := o.NextPeriod(now); ok {
			v.Facts = append(v.Facts, web.T(lang, "shop.window", shopsvc.FormatDate(lang, p.Start), shopsvc.FormatDate(lang, p.End)))
		}
	}
	return v
}

// phones returns the page in the reader's language, then in the other one.
func (m *module) phones(lang string, o *shopsvc.Offer, cat *shopsvc.Category, now int64) []phoneView {
	first, second := "en", "fr"
	if lang == "fr" {
		first, second = second, first
	}
	return []phoneView{m.phone(first, o, cat, now), m.phone(second, o, cat, now)}
}

// playerNames returns the names of the players of a page of purchases; the id for a player who
// has none.
func (m *module) playerNames(r *http.Request, ids []string) map[string]string {
	out := map[string]string{}
	for _, id := range ids {
		if _, seen := out[id]; seen {
			continue
		}
		out[id] = id
		if m.core == nil {
			continue
		}
		if name, err := m.core.PlayerName(r.Context(), id); err == nil && name != "" {
			out[id] = name
		}
	}
	return out
}

func needsID(kind string, cost bool) bool {
	if shopsvc.IsExpansion(kind) {
		return false
	}
	if cost {
		k, ok := shopsvc.FindCostKind(kind)
		return !ok || k.NeedsID
	}
	k, ok := admincore.FindGiftKind(kind)
	return !ok || k.NeedsID
}
