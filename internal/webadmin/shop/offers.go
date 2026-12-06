package shop

// Offers: list, draft and modification ("Validate as a dry run": preview and problems, nothing
// written), detail page (content, cost, periods, statistics, sales per day, latest purchases)
// and actions (activate, suspend, archive, duplicate). Writes go through internal/shop
// (transaction, audit); the offer's version is carried by the modification form, and a stale
// version is rejected (409).

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/i18n"
	shopsvc "bfserver/internal/shop"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// The form's lines. The content: one field per type without an id (currencies, counters,
// expansions), 3 units, 3 items, 2 other types with an id; the cost: 4 currencies, 2 items, 1
// unit, 1 event token. The service caps the total (12 contents, 6 costs).
const (
	unitRows      = 3
	itemRows      = 3
	otherRows     = 2
	costItemRows  = 2
	costUnitRows  = 1
	costTokenRows = 1
	spareperiods  = 2 // empty period lines in addition to the entered periods
	minPeriodRows = 3
)

// rewardAmounts is the content without an id, one field each (r_<type>).
var rewardAmounts = []string{"gems", "zel", "karma", "summon_ticket", "summoner_sp", "guild_tokens",
	shopsvc.ExpandUnitBox, shopsvc.ExpandItemBox, shopsvc.ExpandFriends}

// rewardOthers is the content with an id and without a selector.
var rewardOthers = []string{"dungeon_key", "medal", "summon_ticket_v2", "event_token", "selector_ticket", "summoner_arm"}

// costAmounts is the cost without an id, one field each (c_<type>).
var costAmounts = []string{shopsvc.CostGems, shopsvc.CostZel, shopsvc.CostKarma, shopsvc.CostGuildTokens}

// ---- List ---------------------------------------------------------------------------------

type offerRow struct {
	shopsvc.Offer
	Category string
	Status   string
	Label    string
	Pill     string
	Period   string
	Cost     string
	Stock    string
	Channel  string
}

type filterLink struct {
	Key, Label string
	Count      int
	Current    bool
}

type listView struct {
	Tabs     []tab
	Rows     []offerRow
	Filters  []filterLink
	Filter   string
	CanWrite bool
	Total    int
}

var filterOrder = []struct {
	key   string
	label i18n.Msg
}{
	{"", tr.N("All (archived excluded)")}, {"on-sale", tr.N("On sale")}, {"upcoming", tr.N("Upcoming")}, {"ended", tr.N("Ended")},
	{"draft", tr.N("Drafts")}, {"suspended", tr.N("Paused")}, {"archive", tr.N("Archived")},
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

func (m *module) list(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	offers, err := m.shop.Offers(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	cats, _, err := m.categoryNames(r)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	now := m.now().Unix()
	filter := r.URL.Query().Get("filter")
	v := listView{Tabs: tabs(section), Filter: filter, CanWrite: c.Account.Can(adminauth.PermContentWrite), Total: len(offers)}
	counts := map[string]int{}
	for _, o := range offers {
		key, label, pill := offerStatus(c.Lang, &o, now)
		counts[key]++
		if key != "archive" {
			counts[""]++
		}
		if (filter == "" && key == "archive") || (filter != "" && filter != key) {
			continue
		}
		row := offerRow{Offer: o, Status: key, Label: label, Pill: pill, Period: periodText(c.Lang, &o, now),
			Cost: m.costSummary(c.Lang, o.Cost), Stock: stockText(c.Lang, o.Sold, o.GlobalStock), Channel: channelLabel(c.Lang, o.Channels)}
		if cat, ok := cats[o.CategoryID]; ok {
			row.Category = cat.TitleEN
		}
		v.Rows = append(v.Rows, row)
	}
	sort.SliceStable(v.Rows, func(i, j int) bool {
		a, b := v.Rows[i], v.Rows[j]
		if a.CategoryID != b.CategoryID {
			return a.CategoryID < b.CategoryID
		}
		if a.SortOrder != b.SortOrder {
			return a.SortOrder < b.SortOrder
		}
		return a.ID < b.ID
	})
	for _, f := range filterOrder {
		v.Filters = append(v.Filters, filterLink{Key: f.key, Label: c.Text(f.label), Count: counts[f.key], Current: f.key == filter})
	}
	p := m.page(r, c, c.T("Shop"))
	p.Data = v
	m.render(w, r, http.StatusOK, "offers", p)
}

// ---- Form ---------------------------------------------------------------------------------

type amountField struct {
	Name, Label, Value, Hint string
}

type idRow struct {
	N      int
	Prefix string // field names: ru0, ri1, ro0, ci0, cu0, ce0…
	Type   string
	ID     string
	Count  string
	Param  string
}

// Rank returns the line's rank, starting from 1.
func (r idRow) Rank() int { return r.N + 1 }

type periodRow struct {
	N          int
	Start, End string
	Open       bool
}

// Rank returns the line's rank, starting from 1.
func (r periodRow) Rank() int { return r.N + 1 }

// NativeIcons returns the files of the bundle/ folder offered for the icon and image of a native
// bundle (batch B4, V1: files the client already has).
func (formView) NativeIcons() []string { return shopsvc.NativeIcons }

type formView struct {
	Tabs           []tab
	ID             int64 // 0: new draft
	Version        int64
	State          string
	Sold           int64
	Action         string
	TitleEN        string
	TitleFR        string
	TextEN         string
	TextFR         string
	Channels       string
	CategoryID     int64
	Categories     []shopsvc.Category
	Image          string
	Icon           string
	RAmounts       []amountField
	RUnits         []idRow
	RItems         []idRow
	ROthers        []idRow
	OtherKinds     []admincore.GiftKind
	CAmounts       []amountField
	CItems         []idRow
	CUnits         []idRow
	CTokens        []idRow
	PlayerLimit    string
	LimitReset     string
	Resets         []option
	MaxPerPurchase string
	GlobalStock    string
	MinLevel       string
	SortOrder      string
	Sandbox        bool
	Always         bool
	Periods        []periodRow
	Errors         errList
	Preview        *preview
	Stale          bool
	// Open collapsible sections: a filled line or an error does not stay hidden.
	UnitsOpen, ItemsOpen, OthersOpen, CostOpen bool
}

func rows(prefix string, n int) []idRow {
	out := make([]idRow, n)
	for i := range out {
		out[i] = idRow{N: i, Prefix: prefix + strconv.Itoa(i)}
	}
	return out
}

// place puts line l into the first empty line of rs.
func place(rs []idRow, l shopsvc.Line) {
	for i := range rs {
		if rs[i].ID == "" && rs[i].Count == "" {
			rs[i].Type, rs[i].ID, rs[i].Count = l.Type, l.ID, show(l.Count)
			if l.Param != 0 {
				rs[i].Param = strconv.Itoa(int(l.Param))
			}
			return
		}
	}
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// formOf returns the form of an input.
func (m *module) formOf(lang string, in shopsvc.OfferInput) formView {
	v := formView{TitleEN: in.TitleEN, TitleFR: in.TitleFR, TextEN: in.TextEN, TextFR: in.TextFR, Channels: in.Channels,
		CategoryID: in.CategoryID, Image: in.Image, Icon: in.Icon, PlayerLimit: show(in.PlayerLimit), LimitReset: in.LimitReset,
		Resets: resets, MaxPerPurchase: show(in.MaxPerPurchase), GlobalStock: show(in.GlobalStock), MinLevel: show(in.MinLevel),
		SortOrder: show(in.SortOrder), Sandbox: in.Sandbox, Always: in.Always,
		RUnits: rows("ru", unitRows), RItems: rows("ri", itemRows), ROthers: rows("ro", otherRows),
		CItems: rows("ci", costItemRows), CUnits: rows("cu", costUnitRows), CTokens: rows("ce", costTokenRows)}
	if v.Channels == "" {
		v.Channels = shopsvc.ChannelPage
	}
	if v.LimitReset == "" {
		v.LimitReset = shopsvc.ResetPeriod
	}
	amounts := map[string]int64{}
	for _, l := range in.Rewards {
		switch {
		case l.Type == "unit":
			place(v.RUnits, l)
		case l.Type == "item" || l.Type == "material" || l.Type == "sphere":
			place(v.RItems, l)
		case l.ID == "" && (shopsvc.IsExpansion(l.Type) || !giftNeedsID(l.Type)):
			amounts[l.Type] += l.Count
		default:
			place(v.ROthers, l)
		}
	}
	for _, name := range rewardAmounts {
		hint := tr.T(lang, "empty: none")
		if shopsvc.IsExpansion(name) {
			hint = tr.T(lang, "applied at once, within the caps of ShopUse; empty: none")
		}
		v.RAmounts = append(v.RAmounts, amountField{Name: "r_" + name, Label: capitalize(rewardLabel(lang, name)), Value: show(amounts[name]), Hint: hint})
	}
	for _, name := range rewardOthers {
		kind, _ := admincore.FindGiftKind(name)
		v.OtherKinds = append(v.OtherKinds, kind)
	}
	costs := map[string]int64{}
	for _, l := range in.Cost {
		switch l.Type {
		case shopsvc.CostItem:
			place(v.CItems, l)
		case shopsvc.CostUnit:
			place(v.CUnits, l)
		case shopsvc.CostEventToken:
			place(v.CTokens, l)
		default:
			costs[l.Type] += l.Count
		}
	}
	for _, name := range costAmounts {
		v.CAmounts = append(v.CAmounts, amountField{Name: "c_" + name, Label: capitalize(costLabel(lang, name)), Value: show(costs[name]), Hint: tr.T(lang, "empty: nothing")})
	}
	for i, p := range in.Periods {
		v.Periods = append(v.Periods, periodRow{N: i, Start: zoneLocal(p.Start), End: zoneLocal(p.End)})
	}
	for n := len(v.Periods); n < max(len(in.Periods)+spareperiods, minPeriodRows) && n < shopsvc.MaxPeriods; n++ {
		v.Periods = append(v.Periods, periodRow{N: n})
	}
	return v
}

func giftNeedsID(t string) bool {
	k, ok := admincore.FindGiftKind(t)
	return !ok || k.NeedsID
}

// giftKindOfItem returns the gift type of an item according to item_type (3 and 6: sphere; 2:
// material; otherwise item), like the gift to a player (batch W4) and the campaigns (W10).
func giftKindOfItem(t int32) string {
	switch t {
	case 3, 6:
		return "sphere"
	case 2:
		return "material"
	}
	return "item"
}

// parseForm returns the input, its form errors, and the field of each line (to attach the
// service's problems to it, reward-<n> and cost-<n>).
func (m *module) parseForm(r *http.Request, lang string) (in shopsvc.OfferInput, errs errList, rewardFields, costFields []string) {
	get := func(name string) string { return strings.TrimSpace(r.PostFormValue(name)) }
	number := func(field, label string) int64 {
		n, ok := wholeNumber(get(field))
		if !ok {
			errs.add(field, tr.T(lang, "%s: a positive whole number.", label))
		}
		return n
	}
	in.TitleEN, in.TitleFR = get("title_en"), get("title_fr")
	in.TextEN, in.TextFR = strings.TrimSpace(r.PostFormValue("text_en")), strings.TrimSpace(r.PostFormValue("text_fr"))
	in.Channels, in.Image, in.Icon = get("channels"), get("image"), get("icon")
	if id, ok := wholeNumber(get("category")); ok {
		in.CategoryID = id
	} else {
		errs.add("category", tr.T(lang, "Category: choose from the list."))
	}
	addReward := func(field string, l shopsvc.Line) {
		in.Rewards = append(in.Rewards, l)
		rewardFields = append(rewardFields, field)
	}
	addCost := func(field string, l shopsvc.Line) {
		in.Cost = append(in.Cost, l)
		costFields = append(costFields, field)
	}
	for _, name := range rewardAmounts {
		if n := number("r_"+name, capitalize(rewardLabel(lang, name))); n > 0 {
			addReward("r_"+name, shopsvc.Line{Type: name, Count: n})
		}
	}
	cat := m.catalog()
	for i := 0; i < unitRows; i++ {
		p := "ru" + strconv.Itoa(i)
		id, n := picked(r, p), number(p+"_n", tr.T(lang, "Quantity of unit %d", i+1))
		param, ok := wholeNumber(get(p + "_p"))
		if !ok || param > 1<<31-1 {
			errs.add(p+"_p", tr.T(lang, "Skill of unit %d: a numeric id.", i+1))
			param = 0
		}
		if id == "" && n == 0 {
			continue
		}
		addReward(p+"_text", shopsvc.Line{Type: "unit", ID: id, Count: max(n, 1), Param: int32(param)})
	}
	for i := 0; i < itemRows; i++ {
		p := "ri" + strconv.Itoa(i)
		id, n := picked(r, p), number(p+"_n", tr.T(lang, "Quantity of item %d", i+1))
		if id == "" && n == 0 {
			continue
		}
		kind := "item" // the gift type follows item_type: item, material or sphere
		if num, err := strconv.ParseInt(id, 10, 32); err == nil && cat != nil {
			if it, ok := cat.Item(int32(num)); ok {
				kind = giftKindOfItem(it.Type)
			}
		}
		addReward(p+"_text", shopsvc.Line{Type: kind, ID: id, Count: max(n, 1)})
	}
	for i := 0; i < otherRows; i++ {
		p := "ro" + strconv.Itoa(i)
		id, n := get(p+"_id"), number(p+"_n", tr.T(lang, "Quantity of other content %d", i+1))
		if id == "" && n == 0 {
			continue
		}
		addReward(p+"_id", shopsvc.Line{Type: get(p + "_type"), ID: id, Count: max(n, 1)})
	}
	for _, name := range costAmounts {
		if n := number("c_"+name, tr.T(lang, "Cost in %s", costLabel(lang, name))); n > 0 {
			addCost("c_"+name, shopsvc.Line{Type: name, Count: n})
		}
	}
	idCost := func(prefix string, count int, kind string, label func(n int) string, pick bool) {
		for i := 0; i < count; i++ {
			p := prefix + strconv.Itoa(i)
			field := p + "_id"
			id := get(field)
			if pick {
				field, id = p+"_text", picked(r, p)
			}
			n := number(p+"_n", label(i+1))
			if id == "" && n == 0 {
				continue
			}
			addCost(field, shopsvc.Line{Type: kind, ID: id, Count: max(n, 1)})
		}
	}
	idCost("ci", costItemRows, shopsvc.CostItem, func(n int) string { return tr.T(lang, "Requested item %d: quantity", n) }, true)
	idCost("cu", costUnitRows, shopsvc.CostUnit, func(n int) string { return tr.T(lang, "Requested unit %d: quantity", n) }, true)
	idCost("ce", costTokenRows, shopsvc.CostEventToken, func(n int) string { return tr.T(lang, "Requested event token %d: quantity", n) }, false)
	in.PlayerLimit = number("player_limit", tr.T(lang, "Limit per player"))
	in.LimitReset = get("limit_reset")
	in.MaxPerPurchase = number("max_per_purchase", tr.T(lang, "Quantity per purchase"))
	in.GlobalStock = number("global_stock", tr.T(lang, "Stock"))
	in.MinLevel = number("min_level", tr.T(lang, "Minimum level"))
	if n, ok := signedNumber(get("sort_order")); ok {
		in.SortOrder = n
	} else {
		errs.add("sort_order", tr.T(lang, "Order: a whole number."))
	}
	in.Sandbox, in.Always = get("sandbox") == "1", get("always") == "1"
	for i := 0; i < shopsvc.MaxPeriods; i++ {
		p := "p" + strconv.Itoa(i)
		if _, present := r.PostForm[p+"_start"]; !present {
			break
		}
		start, end := get(p+"_start"), get(p+"_end")
		if start == "" && end == "" {
			continue
		}
		s, ok1 := parseZone(start)
		e, ok2 := parseZone(end)
		if !ok1 || !ok2 {
			errs.add(p+"_start", tr.T(lang, "Period %d: a start and an end, server date and time.", i+1))
			continue
		}
		in.Periods = append(in.Periods, shopsvc.Period{Start: s, End: e})
	}
	return in, errs, rewardFields, costFields
}

// problemField returns the form field of a problem from the service.
func problemField(p shopsvc.FieldProblem, rewardFields, costFields []string, periodRows []int) string {
	index := func(rest string) int {
		i, err := strconv.Atoi(rest)
		if err != nil {
			return -1
		}
		return i
	}
	switch {
	case strings.HasPrefix(p.Field, "reward-"):
		if i := index(strings.TrimPrefix(p.Field, "reward-")); i >= 0 && i < len(rewardFields) {
			return rewardFields[i]
		}
		return "r_gems"
	case strings.HasPrefix(p.Field, "cost-"):
		if i := index(strings.TrimPrefix(p.Field, "cost-")); i >= 0 && i < len(costFields) {
			return costFields[i]
		}
		return "c_gems"
	case strings.HasPrefix(p.Field, "period-"):
		if i := index(strings.TrimPrefix(p.Field, "period-")); i >= 0 && i < len(periodRows) {
			return "p" + strconv.Itoa(periodRows[i]) + "_start"
		}
		return "p0_start"
	case p.Field == "periods":
		return "always"
	case p.Field == "channels":
		return "channels-page"
	}
	return p.Field
}

// periodRowsOf returns the form line of each entered period (empty lines skipped).
func periodRowsOf(r *http.Request) []int {
	var out []int
	for i := 0; i < shopsvc.MaxPeriods; i++ {
		p := "p" + strconv.Itoa(i)
		if _, present := r.PostForm[p+"_start"]; !present {
			break
		}
		if strings.TrimSpace(r.PostFormValue(p+"_start")) != "" || strings.TrimSpace(r.PostFormValue(p+"_end")) != "" {
			out = append(out, i)
		}
	}
	return out
}

func (m *module) renderForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v formView, problem string) {
	title, crumbs := c.T("New offer"), []web.Crumb{{Label: c.T("New offer")}}
	v.Action = "/shop/new"
	if v.ID != 0 {
		title = c.T("Edit the offer")
		v.Action = "/shop/offers/" + itoa(v.ID) + "/edit"
		crumbs = []web.Crumb{{Label: c.T("Offer %d", v.ID), Href: "/shop/offers/" + itoa(v.ID)}, {Label: c.T("Edit")}}
	}
	v.Tabs = tabs(section)
	_, cats, err := m.categoryNames(r)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	for _, cat := range cats {
		if cat.State != shopsvc.CategoryArchived || cat.ID == v.CategoryID {
			v.Categories = append(v.Categories, cat)
		}
	}
	filled := func(rs []idRow) bool {
		for _, row := range rs {
			if row.ID != "" || row.Count != "" {
				return true
			}
		}
		return false
	}
	v.UnitsOpen, v.ItemsOpen, v.OthersOpen = filled(v.RUnits), filled(v.RItems), filled(v.ROthers)
	v.CostOpen = filled(v.CItems) || filled(v.CUnits) || filled(v.CTokens)
	for _, e := range v.Errors {
		switch {
		case strings.HasPrefix(e.Field, "ru"):
			v.UnitsOpen = true
		case strings.HasPrefix(e.Field, "ri"):
			v.ItemsOpen = true
		case strings.HasPrefix(e.Field, "ro"):
			v.OthersOpen = true
		case strings.HasPrefix(e.Field, "ci"), strings.HasPrefix(e.Field, "cu"), strings.HasPrefix(e.Field, "ce"):
			v.CostOpen = true
		}
	}
	p := m.page(r, c, title, crumbs...)
	switch {
	case problem != "":
		p.Problem = problem
	case len(v.Errors) > 0:
		p.Problem = c.T("Nothing is saved: %d error(s) to fix.", len(v.Errors))
	}
	p.Data = v
	m.render(w, r, status, "form", p)
}

// form shows the form of a new offer, or of an existing one (not archived).
func (m *module) form(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if r.PathValue("id") == "" {
		m.renderForm(w, r, c, http.StatusOK, m.formOf(c.Lang, shopsvc.OfferInput{MaxPerPurchase: 1}), "")
		return
	}
	id, ok := m.pathID(w, r, c, "offer")
	if !ok {
		return
	}
	o, err := m.shop.Offer(r.Context(), id)
	switch {
	case err == shopsvc.ErrNoOffer:
		m.notFound(w, r, c, "offer")
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	case o.State == shopsvc.StateArchived:
		http.Redirect(w, r, "/shop/offers/"+itoa(id), http.StatusSeeOther)
		return
	}
	v := m.formOf(c.Lang, o.OfferInput)
	v.ID, v.Version, v.State, v.Sold = id, o.Version, o.State, o.Sold
	m.renderForm(w, r, c, http.StatusOK, v, "")
}

// save handles "Validate as a dry run" (preview, nothing is written) or the save.
func (m *module) save(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	ctx := r.Context()
	var id, version int64
	var current *shopsvc.Offer
	if r.PathValue("id") != "" {
		var ok bool
		if id, ok = m.pathID(w, r, c, "offer"); !ok {
			return
		}
		o, err := m.shop.Offer(ctx, id)
		if err == shopsvc.ErrNoOffer {
			m.notFound(w, r, c, "offer")
			return
		}
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		current = &o
		version, _ = wholeNumber(r.PostFormValue("version"))
	}
	in, errs, rewardFields, costFields := m.parseForm(r, c.Lang)
	checked, problems := m.shop.CheckOffer(ctx, in)
	periodRows := periodRowsOf(r)
	for _, p := range problems {
		if field := problemField(p, rewardFields, costFields, periodRows); errs.For(field) == "" {
			errs.add(field, c.Text(p.Msg))
		}
	}
	v := m.formOf(c.Lang, in)
	v.ID, v.Version, v.Errors = id, version, errs
	if current != nil {
		v.State, v.Sold = current.State, current.Sold
	}
	// An active offer stays sellable: a period or "always" (as on activation).
	if current != nil && current.State == shopsvc.StateActive && !checked.Always && len(checked.Periods) == 0 && v.Errors.For("always") == "" {
		v.Errors.add("always", c.T("An offer on sale keeps a period, or \"always\": pause it first to remove its periods."))
	}
	if r.PostFormValue("op") == "check" {
		v.Preview = m.previewOf(r, c.Lang, checked, v.Errors, current)
		m.renderForm(w, r, c, statusOf(v.Errors), v, "")
		return
	}
	if len(v.Errors) > 0 {
		m.renderForm(w, r, c, http.StatusUnprocessableEntity, v, "")
		return
	}
	o, err := m.shop.SaveOffer(ctx, actorOf(c), id, version, in)
	if err != nil {
		e := admincore.AsError(err)
		switch {
		case e == nil:
			m.fail(w, r, c, err)
		case errors.Is(err, shopsvc.ErrNoOffer):
			m.notFound(w, r, c, "offer")
		case errors.Is(err, shopsvc.ErrStaleVersion):
			v.Stale = true
			m.renderForm(w, r, c, http.StatusConflict, v, c.T("The offer was changed in the meantime (another tab, another account): nothing is written. Your entries are below; reload the offer to start again from its current version."))
		case errors.Is(err, shopsvc.ErrStockBelowSold):
			v.Errors.add("global_stock", c.T("The stock cannot go below the number of sales (%s).", web.Number(c.Lang, v.Sold)))
			m.renderForm(w, r, c, http.StatusConflict, v, "")
		case errors.Is(err, shopsvc.ErrOfferState):
			m.renderForm(w, r, c, http.StatusConflict, v, c.T("This offer is archived: it can no longer be edited. Duplicate it to sell it again."))
		default:
			m.renderForm(w, r, c, http.StatusUnprocessableEntity, v, c.T("Rejected: %s", c.Localize(err)))
		}
		return
	}
	code := "draft"
	if id != 0 {
		code = "modified"
	}
	http.Redirect(w, r, "/shop/offers/"+itoa(o.ID)+"?done="+code, http.StatusSeeOther)
}

func statusOf(errs errList) int {
	if len(errs) > 0 {
		return http.StatusUnprocessableEntity
	}
	return http.StatusOK
}

// ---- Preview ("Validate as a dry run") --------------------------------------------------

type langPreview struct {
	Lang, Label, Title, Text string
}

type preview struct {
	Valid    bool
	Count    int
	Langs    []langPreview
	Rewards  []string
	Cost     string
	Limits   []string
	Native   bool
	Gems     int64
	Left     string
	Warnings []string
}

func (m *module) previewOf(r *http.Request, lang string, in shopsvc.OfferInput, errs errList, current *shopsvc.Offer) *preview {
	o := shopsvc.Offer{OfferInput: in}
	pv := &preview{Valid: len(errs) == 0, Count: len(errs), Rewards: m.linesText(lang, in.Rewards, false), Cost: m.costSummary(lang, in.Cost),
		Native: in.Channels == shopsvc.ChannelNative || in.Channels == shopsvc.ChannelBoth, Gems: gemsOf(in.Cost)}
	for _, l := range []struct {
		code  string
		label i18n.Msg
	}{{"en", tr.N("English")}, {"fr", tr.N("French")}} {
		pv.Langs = append(pv.Langs, langPreview{Lang: l.code, Label: l.label.In(lang), Title: o.Title(l.code), Text: o.Text(l.code)})
	}
	left := int64(999)
	if in.PlayerLimit > 0 {
		left = in.PlayerLimit
		pv.Limits = append(pv.Limits, tr.T(lang, "%s left for each player, renewal: %s", web.Number(lang, in.PlayerLimit), resetLabel(lang, in.LimitReset)))
	} else {
		pv.Limits = append(pv.Limits, tr.T(lang, "no limit per player"))
	}
	if in.GlobalStock > 0 {
		sold := int64(0)
		if current != nil {
			sold = current.Sold
		}
		left = min(left, max(in.GlobalStock-sold, 0))
		pv.Limits = append(pv.Limits, tr.T(lang, "%s left in all (stock %s)", web.Number(lang, max(in.GlobalStock-sold, 0)), web.Number(lang, in.GlobalStock)))
	}
	if in.MaxPerPurchase > 1 {
		pv.Limits = append(pv.Limits, tr.T(lang, "up to %s per purchase on the page (1 in native)", web.Number(lang, in.MaxPerPurchase)))
	}
	if in.MinLevel > 0 {
		pv.Limits = append(pv.Limits, tr.T(lang, "from level %s", web.Number(lang, in.MinLevel)))
	}
	pv.Left = web.Number(lang, left)
	now := m.now().Unix()
	pv.Limits = append(pv.Limits, tr.T(lang, "period: %s", periodText(lang, &o, now)))
	if !in.Always && len(in.Periods) > 0 {
		if _, open := o.OpenPeriod(now); !open {
			if _, next := o.NextPeriod(now); !next {
				pv.Warnings = append(pv.Warnings, tr.T(lang, "All the periods are over: once activated, the offer would not sell."))
			}
		}
	}
	if !in.Always && len(in.Periods) == 0 {
		pv.Warnings = append(pv.Warnings, tr.T(lang, "Neither a period nor \"always\": the draft is saved, but it cannot be activated."))
	}
	if len(in.Cost) == 0 {
		pv.Warnings = append(pv.Warnings, tr.T(lang, "No cost: the offer is free. A limit per player keeps it from being taken endlessly."))
	}
	if in.CategoryID != 0 {
		if cat, err := m.shop.Category(r.Context(), in.CategoryID); err == nil && cat.State != shopsvc.CategoryActive {
			pv.Warnings = append(pv.Warnings, tr.T(lang, "The category \"%s\" is not active: its offers do not show until it is.", cat.TitleEN))
		}
	}
	if in.Image == "" && !pv.Native {
		pv.Warnings = append(pv.Warnings, tr.T(lang, "No image: the player's page will show the thumbnail of the first content."))
	}
	if in.TitleFR == "" || (in.TextEN != "" && in.TextFR == "") {
		pv.Warnings = append(pv.Warnings, tr.T(lang, "No French text: players in French will see the English one."))
	}
	if pv.Native {
		for _, l := range in.Rewards {
			if !shopsvc.NativeRewardType(l.Type) {
				pv.Warnings = append(pv.Warnings, tr.T(lang, "\"%s\" does not show in the native list of bundles.", rewardLabel(lang, l.Type)))
			}
		}
		pv.Warnings = append(pv.Warnings, tr.T(lang, "Native images: a file the client already has (banners, game thumbnails). A missing file makes its download loop (§ 7)."))
	}
	return pv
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

type purchaseRow struct {
	shopsvc.Purchase
	Offer   string
	Cost    string
	Rewards string
}

type showView struct {
	Tabs     []tab
	O        shopsvc.Offer
	Label    string
	Pill     string
	Channel  string
	Category *shopsvc.Category
	Rewards  []string
	Cost     []string
	Reset    string
	Periods  []periodRow
	Period   string
	Stats    shopsvc.OfferStats
	Spent    []statLine
	Given    []statLine
	Days     []dayRow
	Recent   []purchaseRow
	More     bool
	CanWrite bool
	Now      int64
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

func (m *module) purchaseRows(lang string, ps []shopsvc.Purchase, offers map[int64]string) []purchaseRow {
	out := make([]purchaseRow, 0, len(ps))
	for _, p := range ps {
		out = append(out, purchaseRow{Purchase: p, Offer: offers[p.OfferID], Cost: m.costSummary(lang, p.Cost),
			Rewards: strings.Join(m.linesText(lang, p.Rewards, false), ", ")})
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
	_, label, pill := offerStatus(c.Lang, &o, now)
	v := showView{Tabs: tabs(section), O: o, Label: label, Pill: pill, Channel: channelLabel(c.Lang, o.Channels),
		Rewards: m.linesText(c.Lang, o.Rewards, false), Cost: m.linesText(c.Lang, o.Cost, true), Reset: resetLabel(c.Lang, o.LimitReset),
		Period: periodText(c.Lang, &o, now), CanWrite: c.Account.Can(adminauth.PermContentWrite), Now: now}
	if o.CategoryID != 0 {
		if cat, err := m.shop.Category(ctx, o.CategoryID); err == nil {
			v.Category = &cat
		}
	}
	for i, p := range o.Periods {
		v.Periods = append(v.Periods, periodRow{N: i, Start: zoneText(c.Lang, p.Start), End: zoneText(c.Lang, p.End), Open: p.Contains(now)})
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
	if len(recent) > 20 {
		recent, v.More = recent[:20], true
	}
	v.Recent = m.purchaseRows(c.Lang, recent, map[int64]string{id: o.TitleEN})
	p := m.page(r, c, o.TitleEN, web.Crumb{Label: c.T("Offer %d", id)})
	if problem != "" {
		p.Problem = problem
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
