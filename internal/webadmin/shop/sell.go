package shop

// The form of an offer, on one page (docs/web/shop.md § 11): what it gives, at what price, to
// whom and until when, how it shows. A new offer starts from a model or from another offer.
// The sentence to read back, the opinion on the price and the player's page are written by the
// server and follow what is typed (sell.js posts op=read, which writes nothing; without the
// script, "Check" does the same). Writes go through internal/shop, like the MCP server.
//
//	op=read, add:<type>, remove:<n>, addcost:<type>, removecost:<n>, dates:<choice>   shown again, nothing written
//	op=check   the same, with what is to fix
//	op=save    keeps the draft, or saves the offer
//	op=sell    saves it and puts it on sale (open_category=1 opens its category too)

import (
	"cmp"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	shopsvc "bfserver/internal/shop"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed sell.js
var sellJS []byte

var sellJSURL = func() string {
	sum := sha256.Sum256(sellJS)
	return "/shop/sell.js?v=" + hex.EncodeToString(sum[:4])
}()

func (m *module) script(w http.ResponseWriter, _ *http.Request, _ *webadmin.Ctx) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	_, _ = w.Write(sellJS)
}

// ---- Models ----------------------------------------------------------------------------------

// models are the intentions a new offer starts from; their figures are examples to change.
var models = []struct {
	ID         string
	Name, Text i18n.Msg
	Art        shopsvc.Line // the picture of its card
	In         shopsvc.OfferInput
	Days       int // length of the sale from now; 0: always
}{
	{"starter", tr.N("Starter pack"), tr.N("Once per player, always on sale"), shopsvc.Line{Type: "gems"}, shopsvc.OfferInput{
		TitleEN: "Starter Pack", TitleFR: "Pack de départ", TextEN: "A good start for a new summoner. Once per player.", TextFR: "Un bon départ pour un nouvel invocateur. Une fois par joueur.",
		Rewards: []shopsvc.Line{{Type: "gems", Count: 10}, {Type: "summon_ticket", Count: 2}}, Cost: []shopsvc.Line{{Type: "zel", Count: 50000}},
		PlayerLimit: 1, LimitReset: shopsvc.ResetNever, Always: true}, 0},
	{"weekly", tr.N("Weekly deal"), tr.N("Comes back every Monday"), shopsvc.Line{Type: "zel"}, shopsvc.OfferInput{
		TitleEN: "Weekly Deal", TitleFR: "Affaire de la semaine", TextEN: "Once a week. It comes back every Monday.", TextFR: "Une fois par semaine. Elle revient chaque lundi.",
		Rewards: []shopsvc.Line{{Type: "gems", Count: 5}}, Cost: []shopsvc.Line{{Type: "zel", Count: 100000}},
		PlayerLimit: 1, LimitReset: shopsvc.ResetWeekly, Always: true}, 0},
	{"event", tr.N("Event bundle"), tr.N("For gems, during one week"), shopsvc.Line{Type: "event_token"}, shopsvc.OfferInput{
		TitleEN: "Event Bundle", TitleFR: "Lot de l'événement", TextEN: "For a limited time.", TextFR: "Pour un temps limité.",
		Rewards: []shopsvc.Line{{Type: "summon_ticket", Count: 3}, {Type: "zel", Count: 100000}}, Cost: []shopsvc.Line{{Type: "gems", Count: 10}},
		PlayerLimit: 3, LimitReset: shopsvc.ResetPeriod}, 7},
	{"comeback", tr.N("Comeback offer"), tr.N("Generous, once, for two weeks"), shopsvc.Line{Type: "summon_ticket"}, shopsvc.OfferInput{
		TitleEN: "Welcome Back", TitleFR: "Bon retour", TextEN: "Glad to see you again! Once per player.", TextFR: "Heureux de vous revoir ! Une fois par joueur.",
		Rewards: []shopsvc.Line{{Type: "gems", Count: 20}, {Type: "summon_ticket", Count: 3}}, Cost: []shopsvc.Line{{Type: "zel", Count: 50000}},
		PlayerLimit: 1, LimitReset: shopsvc.ResetNever}, 14},
	{"single", tr.N("A single item"), tr.N("One thing, one price"), shopsvc.Line{Type: "item"}, shopsvc.OfferInput{
		Rewards: []shopsvc.Line{{Type: "item", Count: 1}}, Cost: []shopsvc.Line{{Type: "gems", Count: 1}}, LimitReset: shopsvc.ResetPeriod, Always: true}, 0},
}

// modelLines are the lines said when a model is chosen.
var modelLines = map[string]i18n.Msg{
	"starter":  tr.N("A starter pack is bought once. Keep it cheap: it is a welcome."),
	"weekly":   tr.N("The limit starts again every Monday at midnight, server time."),
	"event":    tr.N("Set its dates like those of the event, and announce it."),
	"comeback": tr.N("The shop shows an offer to everyone. To reach only the absent players, give a gift instead."),
	"single":   tr.N("Choose the thing first, its picture will stand for the offer."),
}

// periodFor returns a sale of a usual length, in server time.
func periodFor(kind string, now int64) (shopsvc.Period, bool) {
	t := gme.GameTime(now)
	at := func(days, hour int) int64 {
		s, _ := parseZone(time.Date(t.Year(), t.Month(), t.Day()+days, hour, 0, 0, 0, time.UTC).Format(localLayout))
		return s
	}
	start := now - now%60
	switch kind {
	case "weekend":
		back := (int(t.Weekday()) + 1) % 7 // days since Saturday
		friday, monday := at(-back-1, 18), at(-back+2, 0)
		if now >= monday { // the next one
			friday, monday = at(-back+6, 18), at(-back+9, 0)
		}
		return shopsvc.Period{Start: max(friday, start), End: monday}, true
	case "week":
		return shopsvc.Period{Start: start, End: at(8, 0)}, true
	case "twoweeks":
		return shopsvc.Period{Start: start, End: at(15, 0)}, true
	case "month":
		s, _ := parseZone(time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC).Format(localLayout))
		return shopsvc.Period{Start: start, End: s}, true
	}
	return shopsvc.Period{}, false
}

// ---- View --------------------------------------------------------------------------------------

// families are the contents offered first; moreFamilies, behind "Other contents".
var (
	families     = []string{"gems", "zel", "karma", "unit", "item", "summon_ticket", "event_token"}
	moreFamilies = []string{"summoner_sp", "guild_tokens", "dungeon_key", "medal", "summon_ticket_v2", "selector_ticket", "summoner_arm",
		shopsvc.ExpandUnitBox, shopsvc.ExpandItemBox, shopsvc.ExpandFriends}
	costFamilies = []string{shopsvc.CostGems, shopsvc.CostZel, shopsvc.CostKarma, shopsvc.CostItem, shopsvc.CostUnit, shopsvc.CostGuildTokens, shopsvc.CostEventToken}
)

// pickers are the kind of the picker of a line with an id (KINDS of admin.js) and what it asks.
var pickers = map[string]struct {
	Kind string
	Ask  i18n.Msg
}{
	"unit": {"units", tr.N("Which unit? Name or id")}, "item": {"items", tr.N("Which item? Name or id")},
	"material": {"items", tr.N("Which item? Name or id")}, "sphere": {"items", tr.N("Which item? Name or id")},
	"event_token": {"tokens", tr.N("Id of the token")}, "dungeon_key": {"keys", tr.N("Id of the key")},
	"medal": {"medals", tr.N("Id of the medal")}, "summon_ticket_v2": {"tickets", tr.N("Id of the ticket")},
	"selector_ticket": {"selectors", tr.N("Id of the ticket")}, "summoner_arm": {"arms", tr.N("Id of the weapon")},
}

type family struct{ Name, Label, Src, Icon string }

// lot is a row of the content or of the price.
type lot struct {
	N         int
	Prefix    string // "lot" or "cost"
	Type, ID  string
	Count     string
	Param     string // skill of a unit
	Max       int64
	Name, Sub string // of the thing, or of its family
	Src, Icon string
	Pick, Ask string // the picker of a row whose thing is not chosen; "" otherwise
	Focus     bool
}

func (l lot) Field(name string) string { return l.Prefix + strconv.Itoa(l.N) + "_" + name }

type modelCard struct {
	Href, Name, Text, Src, Icon string
	Current                     bool
}

type link struct{ Href, Label string }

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

// QuickDates returns the usual sales offered as buttons.
func (formView) QuickDates() []option {
	return []option{{"weekend", tr.N("This weekend")}, {"week", tr.N("One week")}, {"month", tr.N("Until the end of the month")}}
}

type formView struct {
	Tabs    []tab
	Script  string
	ID      int64 // 0: new draft
	Version int64
	State   string
	Sold    int64
	Action  string
	Back    string
	Models  []modelCard
	From    []link // the other offers to start from

	TitleEN, TitleFR, TextEN, TextFR string
	Channels                         string
	CategoryID                       int64
	Categories                       []shopsvc.Category
	Closed                           *shopsvc.Category // the category chosen, when it is not active
	OpenCategory                     bool
	Image, Icon                      string
	Lots, Costs                      []lot
	Families, MoreFamilies           []family
	CostFamilies                     []family
	PlayerLimit, LimitReset          string
	Resets                           []option
	MaxPerPurchase, GlobalStock      string
	MinLevel, SortOrder              string
	SortOrderWas                     string // the place when the form was opened
	Sandbox, Always                  bool
	Periods                          []periodRow
	MoreDates, Expert                bool // folded parts that hold something

	Trade  i18n.Msg // the sentence: what for what
	Sale   string   // when, and how many times
	Points []point
	Fair   *point
	Phones []phoneView
	Effect string
	Errors errList
	Stale  bool
}

// CanSell reports whether the offer can be put on sale from here.
func (v formView) CanSell() bool {
	return v.State == "" || v.State == shopsvc.StateDraft || v.State == shopsvc.StatePaused
}

const (
	lotRows  = shopsvc.MaxRewardLines + 4
	costRows = shopsvc.MaxCostLines + 2
)

func (m *module) familiesOf(c *webadmin.Ctx, names []string) []family {
	out := make([]family, 0, len(names))
	for _, n := range names {
		f := family{Name: n, Label: capitalize(m.familyLabel(c, n))}
		f.Src, f.Icon = m.art(shopsvc.Line{Type: n})
		out = append(out, f)
	}
	return out
}

func (m *module) familyLabel(c *webadmin.Ctx, kind string) string {
	switch kind {
	case shopsvc.ExpandUnitBox, shopsvc.ExpandItemBox, shopsvc.ExpandFriends:
		return rewardLabel(c.Lang, kind)
	case "item":
		return c.T("Item or sphere")
	}
	return web.T(c.Lang, "shop.kind."+kind)
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0])) + string(r[1:])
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

// maxOf returns the largest quantity of a line, 0 for an unknown type.
func maxOf(kind string, cost bool) int64 {
	if cost {
		k, _ := shopsvc.FindCostKind(kind)
		return k.Max
	}
	if n := shopsvc.ExpansionMax(kind); n > 0 {
		return n
	}
	k, _ := admincore.FindGiftKind(kind)
	return k.Max
}

// resolve returns the id typed, or that of the only unit or item that bears the name typed.
func (m *module) resolve(kind, text string) string {
	if n, err := strconv.ParseInt(text, 10, 32); text == "" || err == nil && n > 0 {
		return text
	}
	cat, found, n := m.catalog(), int32(0), 0
	if cat == nil {
		return text
	}
	switch kind {
	case "unit":
		for _, u := range cat.Units() {
			if strings.EqualFold(u.Name, text) {
				found, n = u.ID, n+1
			}
		}
	case "item", "material", "sphere":
		for _, it := range cat.Items() {
			if strings.EqualFold(it.Name, text) {
				found, n = it.ID, n+1
			}
		}
	}
	if n != 1 {
		return text
	}
	return strconv.Itoa(int(found))
}

// parseLots reads the rows of the content (prefix "lot") or of the price ("cost"), numbered
// again; drop is the row to leave out (-1: none).
func (m *module) parseLots(r *http.Request, c *webadmin.Ctx, prefix string, drop int, errs *errList) []shopsvc.Line {
	cost, rows, out := prefix == "cost", lotRows, []shopsvc.Line{}
	if cost {
		rows = costRows
	}
	for i := 0; i < rows; i++ {
		get := func(name string) string {
			return strings.TrimSpace(r.PostFormValue(prefix + strconv.Itoa(i) + "_" + name))
		}
		l := shopsvc.Line{Type: get("type")}
		most := maxOf(l.Type, cost)
		if most == 0 || i == drop {
			continue
		}
		field := func(name string) string { return prefix + strconv.Itoa(len(out)) + "_" + name }
		if needsID(l.Type, cost) {
			l.ID = m.resolve(l.Type, get("id"))
			if l.ID == "" {
				errs.add(field("id"), c.T("%s: choose which one, or remove the row.", capitalize(m.familyLabel(c, l.Type))))
			}
			if num, err := strconv.ParseInt(l.ID, 10, 32); err == nil && !cost && m.catalog() != nil && (l.Type == "item" || l.Type == "material" || l.Type == "sphere") {
				if it, ok := m.catalog().Item(int32(num)); ok {
					l.Type = giftKindOfItem(it.Type)
				}
			}
		}
		n, ok := wholeNumber(get("n"))
		if get("n") == "" {
			n = 1
		}
		if !ok || n < 1 || n > most {
			errs.add(field("n"), c.T("%s: a quantity from 1 to %s.", capitalize(m.familyLabel(c, l.Type)), web.Number(c.Lang, most)))
			n = 0
		}
		l.Count = n
		if l.Type == "unit" && !cost {
			param, ok := wholeNumber(get("p"))
			if !ok || param > 1<<31-1 {
				errs.add(field("p"), c.T("Skill of the unit: a numeric id."))
				param = 0
			}
			l.Param = int32(param)
		}
		out = append(out, l)
	}
	return out
}

// addLine adds a row of kind; a currency already there is not added twice. It returns the row
// to look at.
func addLine(lines []shopsvc.Line, kind string, cost bool) ([]shopsvc.Line, int) {
	if maxOf(kind, cost) == 0 {
		return lines, -1
	}
	if !needsID(kind, cost) {
		for i, l := range lines {
			if l.Type == kind {
				return lines, i
			}
		}
	}
	n := int64(1)
	switch {
	case kind == "zel" || kind == "karma":
		n = 10000
	case shopsvc.IsExpansion(kind):
		n = 5
	}
	return append(lines, shopsvc.Line{Type: kind, Count: n}), len(lines)
}

func (m *module) lots(c *webadmin.Ctx, prefix string, lines []shopsvc.Line, errs errList, focus int) []lot {
	out := make([]lot, 0, len(lines))
	for i, l := range lines {
		cost := prefix == "cost"
		v := lot{N: i, Prefix: prefix, Type: l.Type, ID: l.ID, Count: show(l.Count), Max: maxOf(l.Type, cost), Focus: i == focus}
		v.Name = capitalize(m.familyLabel(c, l.Type))
		v.Src, v.Icon = m.art(l)
		if l.Param != 0 {
			v.Param = strconv.Itoa(int(l.Param))
		}
		if needsID(l.Type, cost) {
			if l.ID == "" || errs.For(v.Field("id")) != "" {
				v.Pick, v.Ask = pickers[l.Type].Kind, c.Text(pickers[l.Type].Ask)
			} else {
				v.Sub, v.Name = v.Name, m.lineName(c.Lang, l)
			}
		}
		out = append(out, v)
	}
	return out
}

// formOf returns the form of an input.
func (m *module) formOf(in shopsvc.OfferInput) formView {
	v := formView{TitleEN: in.TitleEN, TitleFR: in.TitleFR, TextEN: in.TextEN, TextFR: in.TextFR, Channels: in.Channels,
		CategoryID: in.CategoryID, Image: in.Image, Icon: in.Icon, PlayerLimit: show(in.PlayerLimit), LimitReset: in.LimitReset,
		Resets: resets, MaxPerPurchase: show(in.MaxPerPurchase), GlobalStock: show(in.GlobalStock), MinLevel: show(in.MinLevel),
		SortOrder: show(in.SortOrder), Sandbox: in.Sandbox, Always: in.Always}
	if v.Channels == "" {
		v.Channels = shopsvc.ChannelPage
	}
	if v.LimitReset == "" {
		v.LimitReset = shopsvc.ResetPeriod
	}
	for i, p := range in.Periods {
		v.Periods = append(v.Periods, periodRow{N: i, Start: zoneLocal(p.Start), End: zoneLocal(p.End)})
	}
	v.MoreDates = len(in.Periods) > 1
	for n := len(v.Periods); n < max(len(in.Periods)+2, 3) && n < shopsvc.MaxPeriods; n++ {
		v.Periods = append(v.Periods, periodRow{N: n})
	}
	v.SortOrderWas = v.SortOrder
	return v
}

// typedPeriods returns the rows of the sales as they were sent: a date that does not read, or a
// start without its end, stays in its row.
func typedPeriods(r *http.Request) []periodRow {
	rows, n := periodRowsOf(r), 0
	if len(rows) > 0 {
		n = rows[len(rows)-1] + 1
	}
	var out []periodRow
	for i := 0; i < max(n+2, 3) && i < shopsvc.MaxPeriods; i++ {
		p := "p" + strconv.Itoa(i)
		out = append(out, periodRow{N: i, Start: strings.TrimSpace(r.PostFormValue(p + "_start")), End: strings.TrimSpace(r.PostFormValue(p + "_end"))})
	}
	return out
}

// keepSeconds gives back to the sales left as they were the seconds the fields do not show: the
// start of a sale is the window of the limit per player.
func keepSeconds(in, was []shopsvc.Period) {
	for i := range in {
		for _, p := range was {
			if in[i].Start == p.Start-p.Start%60 {
				in[i].Start = p.Start
			}
			if in[i].End == p.End-p.End%60 {
				in[i].End = p.End
			}
		}
	}
}

// parseForm returns the input and its form errors.
func (m *module) parseForm(r *http.Request, c *webadmin.Ctx, dropLot, dropCost int) (in shopsvc.OfferInput, errs errList) {
	get := func(name string) string { return strings.TrimSpace(r.PostFormValue(name)) }
	number := func(field, label string) int64 {
		n, ok := wholeNumber(get(field))
		if !ok {
			errs.add(field, c.T("%s: a positive whole number.", label))
		}
		return n
	}
	in.Rewards = m.parseLots(r, c, "lot", dropLot, &errs)
	in.Cost = m.parseLots(r, c, "cost", dropCost, &errs)
	in.TitleEN, in.TitleFR = get("title_en"), get("title_fr")
	in.TextEN, in.TextFR = get("text_en"), get("text_fr")
	in.Channels, in.Image, in.Icon = get("channels"), get("image"), get("icon")
	if id, ok := wholeNumber(get("category")); ok {
		in.CategoryID = id
	} else {
		errs.add("category", c.T("Section: choose from the list."))
	}
	in.PlayerLimit = number("player_limit", c.T("Limit per player"))
	in.LimitReset = get("limit_reset")
	in.MaxPerPurchase = number("max_per_purchase", c.T("Quantity per purchase"))
	in.GlobalStock = number("global_stock", c.T("Stock"))
	in.MinLevel = number("min_level", c.T("Minimum level"))
	if n, ok := signedNumber(get("sort_order")); ok {
		in.SortOrder = n
	} else {
		errs.add("sort_order", c.T("Order: a whole number."))
	}
	in.Sandbox, in.Always = get("sandbox") == "1", get("always") == "1"
	if in.Always {
		return in, errs // the dates typed do not count
	}
	for _, i := range periodRowsOf(r) {
		p := "p" + strconv.Itoa(i)
		start, ok1 := parseZone(get(p + "_start"))
		end, ok2 := parseZone(get(p + "_end"))
		if !ok1 || !ok2 {
			errs.add(p+"_start", c.T("Sale %d: a start and an end, server date and time.", i+1))
			continue
		}
		in.Periods = append(in.Periods, shopsvc.Period{Start: start, End: end})
	}
	return in, errs
}

// periodRowsOf returns the form line of each entered period (empty lines skipped).
func periodRowsOf(r *http.Request) []int {
	var out []int
	for i := 0; i < shopsvc.MaxPeriods; i++ {
		p := "p" + strconv.Itoa(i)
		if strings.TrimSpace(r.PostFormValue(p+"_start")) != "" || strings.TrimSpace(r.PostFormValue(p+"_end")) != "" {
			out = append(out, i)
		}
	}
	return out
}

// checkedRows returns the form line of each period as the service numbers them: those that read, by
// start.
func checkedRows(r *http.Request) []int {
	starts := map[int]int64{}
	rows := slices.DeleteFunc(periodRowsOf(r), func(i int) bool {
		p := "p" + strconv.Itoa(i)
		start, ok1 := parseZone(r.PostFormValue(p + "_start"))
		_, ok2 := parseZone(r.PostFormValue(p + "_end"))
		starts[i] = start
		return !ok1 || !ok2
	})
	slices.SortStableFunc(rows, func(a, b int) int { return cmp.Compare(starts[a], starts[b]) })
	return rows
}

// problemField returns the form field of a problem from the service.
func (m *module) problemField(p shopsvc.FieldProblem, in shopsvc.OfferInput, periodRows []int) string {
	kind, rest, _ := strings.Cut(p.Field, "-")
	i, err := strconv.Atoi(rest)
	line := func(lines []shopsvc.Line, prefix, none string) string {
		if err != nil || i < 0 || i >= len(lines) {
			return none
		}
		field := prefix + strconv.Itoa(i)
		if needsID(lines[i].Type, prefix == "cost") && !m.known(lines[i]) {
			return field + "_id"
		}
		return field + "_n"
	}
	switch kind {
	case "reward":
		return line(in.Rewards, "lot", "add-content")
	case "cost":
		return line(in.Cost, "cost", "add-price")
	case "period":
		if err == nil && i >= 0 && i < len(periodRows) {
			return "p" + strconv.Itoa(periodRows[i]) + "_start"
		}
		return "p0_start"
	case "periods":
		return "always"
	case "channels":
		return "channels-page"
	}
	return p.Field
}

// known reports whether the catalog knows the thing of a line.
func (m *module) known(l shopsvc.Line) bool {
	return !strings.HasSuffix(m.lineName("en", l), "#"+l.ID)
}

// renderForm shows the form of the input in, with the errors of v.
func (m *module) renderForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v formView, in shopsvc.OfferInput, problem, line string) {
	title, crumbs := c.T("New offer"), []web.Crumb{{Label: c.T("New offer")}}
	v.Action, v.Back, v.Script, v.Tabs = "/shop/new", section, sellJSURL, tabs(section)
	if v.ID != 0 {
		title = c.T("Edit the offer")
		v.Back = "/shop/offers/" + itoa(v.ID)
		v.Action = v.Back + "/edit"
		crumbs = []web.Crumb{{Label: c.T("Offer %d", v.ID), Href: v.Back}, {Label: c.T("Edit")}}
	}
	byID, cats, err := m.categoryNames(r)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	for _, cat := range cats {
		if cat.State != shopsvc.CategoryArchived || cat.ID == v.CategoryID {
			v.Categories = append(v.Categories, cat)
		}
	}
	var chosen *shopsvc.Category
	if cat, ok := byID[v.CategoryID]; ok {
		if chosen = &cat; cat.State == shopsvc.CategoryDraft {
			v.Closed = &cat
		}
	}
	v.Families, v.MoreFamilies, v.CostFamilies = m.familiesOf(c, families), m.familiesOf(c, moreFamilies), m.familiesOf(c, costFamilies)
	v.Expert = v.Channels != shopsvc.ChannelPage || v.Image != "" || v.Icon != "" || v.MinLevel != "" || v.Sandbox || v.MaxPerPurchase != "" && v.MaxPerPurchase != "1"
	for _, e := range v.Errors {
		switch e.Field {
		case "image", "icon", "min_level", "sort_order", "max_per_purchase", "channels-page":
			v.Expert = true
		}
		if strings.HasPrefix(e.Field, "p1_") || strings.HasPrefix(e.Field, "p2_") {
			v.MoreDates = true
		}
	}
	// What is written about the offer.
	o := shopsvc.Offer{ID: v.ID, OfferInput: in, State: v.State, Sold: v.Sold}
	now := m.now().Unix()
	v.Trade, v.Sale, v.Phones = m.tradeWords(c, &o), m.saleWords(c, &o, now), m.phones(c.Lang, &o, chosen, now)
	if len(in.Rewards) > 0 {
		rev := m.review(r, o)
		v.Fair = m.fair(c, rev, &o)
		for _, f := range rev.Points {
			switch f.Code {
			case "offer.invalid", "offer.no_period", "offer.category_closed": // said by the form itself
				continue
			}
			if p, ok := m.pointWords(c, f); ok {
				v.Points = append(v.Points, p)
			}
		}
	}
	v.Effect = c.T("on the shop page as soon as it is opened")
	if in.Channels == shopsvc.ChannelNative {
		v.Effect = c.T("in the Shop menu, when they come back to the home screen")
	}

	p := m.page(r, c, title, crumbs...)
	p.Lead = c.T("What it gives, at what price, to whom and until when.")
	mood := web.MoodNeutral
	switch {
	case problem != "":
		p.Problem, mood = problem, web.MoodWorried
	case len(v.Errors) > 0:
		p.Problem = tr.Plural(c.Lang, len(v.Errors), "Nothing is saved: %d point to fix.", "Nothing is saved: %d points to fix.", len(v.Errors))
		mood = web.MoodWorried
		line = c.T("What you typed is still there. Fix what is marked, then save again.")
	}
	if line != "" {
		webadmin.Guide(p, line, mood)
	}
	p.Data = v
	m.render(w, r, status, "form", p)
}

// starts fills in the models and the offers a new one can start from.
func (m *module) starts(r *http.Request, c *webadmin.Ctx, v *formView, current string) {
	for _, mod := range models {
		card := modelCard{Href: "/shop/new?model=" + mod.ID, Name: c.Text(mod.Name), Text: c.Text(mod.Text), Current: mod.ID == current}
		card.Src, card.Icon = m.art(mod.Art)
		v.Models = append(v.Models, card)
	}
	offers, err := m.shop.Offers(r.Context())
	if err != nil {
		return
	}
	for i := len(offers) - 1; i >= 0 && len(v.From) < 30; i-- {
		v.From = append(v.From, link{"/shop/new?from=" + itoa(offers[i].ID), offers[i].Title(c.Lang)})
	}
}

// startOf returns the input a new offer starts from: a model, another offer, or nothing.
func (m *module) startOf(r *http.Request, c *webadmin.Ctx, q url.Values) (in shopsvc.OfferInput, model, line string) {
	in, now := shopsvc.OfferInput{Always: true}, m.now().Unix()
	line = c.T("Start from a model: you change everything after.")
	for _, mod := range models {
		if mod.ID != q.Get("model") {
			continue
		}
		in = mod.In
		if mod.Days > 0 {
			in.Periods = []shopsvc.Period{{Start: now - now%60, End: now + int64(mod.Days)*24*3600}}
			if p, ok := periodFor(map[int]string{7: "week", 14: "twoweeks"}[mod.Days], now); ok {
				in.Periods[0] = p
			}
		}
		model, line = mod.ID, c.Text(modelLines[mod.ID])
	}
	if id, err := strconv.ParseInt(q.Get("from"), 10, 64); err == nil {
		if o, err := m.shop.Offer(r.Context(), id); err == nil {
			in = o.OfferInput
			in.SortOrder = 0
			in.Periods = nil
			for _, p := range o.Periods {
				if p.End > now {
					in.Periods = append(in.Periods, p)
				}
			}
			line = c.T("This is a copy of \"%s\". The first offer does not change.", o.Title(c.Lang))
		}
	}
	if n, ok := wholeNumber(q.Get("category")); ok && n > 0 {
		in.CategoryID = n
	}
	if p, ok := periodFor(q.Get("dates"), now); ok {
		in.Always, in.Periods = false, []shopsvc.Period{p}
	}
	return in, model, line
}

// form shows the form of a new offer, or of an existing one (not archived).
func (m *module) form(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if r.PathValue("id") == "" {
		in, model, line := m.startOf(r, c, r.URL.Query())
		v := m.formOf(in)
		v.Lots, v.Costs = m.lots(c, "lot", in.Rewards, nil, -1), m.lots(c, "cost", in.Cost, nil, -1)
		m.starts(r, c, &v, model)
		m.renderForm(w, r, c, http.StatusOK, v, in, "", line)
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
	v := m.formOf(o.OfferInput)
	v.ID, v.Version, v.State, v.Sold = id, o.Version, o.State, o.Sold
	v.Lots, v.Costs = m.lots(c, "lot", o.Rewards, nil, -1), m.lots(c, "cost", o.Cost, nil, -1)
	line := ""
	if o.State == shopsvc.StateActive {
		line = c.T("This offer is on sale: a change counts for the next purchases, not for the past ones.")
	}
	m.renderForm(w, r, c, http.StatusOK, v, o.OfferInput, "", line)
}

// save shows the form again (rows, dates, check), saves the offer, or puts it on sale.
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

	op, arg, _ := strings.Cut(r.PostFormValue("op"), ":")
	dropLot, dropCost := -1, -1
	if n, err := strconv.Atoi(arg); err == nil {
		switch op {
		case "remove":
			dropLot = n
		case "removecost":
			dropCost = n
		}
	}
	in, errs := m.parseForm(r, c, dropLot, dropCost)
	lotFocus, costFocus, reading := -1, -1, true
	switch op {
	case "add":
		in.Rewards, lotFocus = addLine(in.Rewards, arg, false)
	case "addcost":
		in.Cost, costFocus = addLine(in.Cost, arg, true)
	case "dates":
		if p, ok := periodFor(arg, m.now().Unix()); ok {
			in.Always, in.Periods = false, []shopsvc.Period{p}
		}
	case "read", "remove", "removecost":
	default:
		reading = false
	}
	was := strings.TrimSpace(r.PostFormValue("sort_order_was"))
	if current != nil {
		keepSeconds(in.Periods, current.Periods)
		// The place was not touched here: a move made since the form was opened stays.
		if r.PostForm.Has("sort_order_was") && was == strings.TrimSpace(r.PostFormValue("sort_order")) {
			in.SortOrder, was = current.SortOrder, show(current.SortOrder)
		}
	}
	v := m.formOf(in)
	v.SortOrderWas = was
	if op != "dates" && !in.Always {
		v.Periods = typedPeriods(r)
		v.MoreDates = slices.ContainsFunc(v.Periods, func(p periodRow) bool { return p.N > 0 && p.Start+p.End != "" })
	}
	fill := func() {
		v.ID, v.Version, v.Errors, v.OpenCategory = id, version, errs, r.PostFormValue("open_category") == "1"
		if current != nil {
			v.State, v.Sold = current.State, current.Sold
		} else {
			m.starts(r, c, &v, r.URL.Query().Get("model"))
		}
		v.Lots, v.Costs = m.lots(c, "lot", in.Rewards, errs, lotFocus), m.lots(c, "cost", in.Cost, errs, costFocus)
	}
	if reading { // a row or the script: nothing is judged yet
		errs = nil
		fill()
		m.renderForm(w, r, c, http.StatusOK, v, in, "", "")
		return
	}

	checked, problems := m.shop.CheckOffer(ctx, in)
	rows := checkedRows(r)
	for _, p := range problems {
		field := m.problemField(p, in, rows)
		if errs.For(field) == "" && errs.For(strings.TrimSuffix(field, "_n")+"_id") == "" {
			errs.add(field, c.Text(p.Msg))
		}
	}
	sell := op == "sell"
	if len(checked.Periods) == 0 && !checked.Always && errs.For("always") == "" && errs.For("p0_start") == "" {
		switch {
		case current != nil && current.State == shopsvc.StateActive: // an active offer stays sellable
			errs.add("always", c.T("An offer on sale keeps a period, or \"always\": pause it first to remove its periods."))
		case sell:
			errs.add("always", c.T("Choose when it sells: always, or give a start and an end."))
		}
	}
	openCategory := int64(0)
	if sell && in.CategoryID != 0 {
		if cat, err := m.shop.Category(ctx, in.CategoryID); err == nil && cat.State != shopsvc.CategoryActive {
			if r.PostFormValue("open_category") == "1" {
				openCategory = cat.ID
			} else {
				errs.add("open_category", c.T("The section \"%s\" is closed: nobody would see the offer. Tick the box to open it too, or choose another one.", cat.Title(c.Lang)))
			}
		}
	}
	fill()
	if len(errs) > 0 {
		m.renderForm(w, r, c, http.StatusUnprocessableEntity, v, in, "", "")
		return
	}
	if op == "check" {
		m.renderForm(w, r, c, http.StatusOK, v, in, "", c.T("The offer can go on sale as it is. Nothing is written yet."))
		return
	}
	if id == 0 && in.SortOrder == 0 { // a new offer goes last
		in.SortOrder = min(m.lastRank(r, in.CategoryID)+1, shopsvc.MaxSortOrder)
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
			m.renderForm(w, r, c, http.StatusConflict, v, in, c.T("The offer was changed in the meantime (another tab, another account): nothing is written. What you typed is below."), "")
		case errors.Is(err, shopsvc.ErrStockBelowSold):
			v.Errors.add("global_stock", c.T("The stock cannot go below the number of sales (%s).", web.Number(c.Lang, v.Sold)))
			m.renderForm(w, r, c, http.StatusConflict, v, in, "", "")
		case errors.Is(err, shopsvc.ErrOfferState):
			m.renderForm(w, r, c, http.StatusConflict, v, in, c.T("This offer is archived: it can no longer be edited. Duplicate it to sell it again."), "")
		default:
			m.renderForm(w, r, c, http.StatusUnprocessableEntity, v, in, c.T("Rejected: %s", c.Localize(err)), "")
		}
		return
	}
	code := "draft"
	if id != 0 {
		code = "modified"
	}
	if sell {
		if openCategory != 0 {
			_, err = m.shop.SetCategoryState(ctx, actorOf(c), openCategory, shopsvc.CategoryActive)
		}
		if err == nil && o.State != shopsvc.StateActive {
			_, err = m.shop.SetOfferState(ctx, actorOf(c), o.ID, shopsvc.StateActive)
		}
		if err != nil {
			if admincore.AsError(err) == nil {
				m.fail(w, r, c, err)
				return
			}
			m.renderShow(w, r, c, o.ID, http.StatusConflict, c.T("The offer is saved, but it is not on sale: %s", c.Localize(err)))
			return
		}
		code = "active"
	}
	http.Redirect(w, r, "/shop/offers/"+itoa(o.ID)+"?done="+code, http.StatusSeeOther)
}

// lastRank returns the largest rank of the offers of a category.
func (m *module) lastRank(r *http.Request, category int64) int64 {
	offers, err := m.shop.Offers(r.Context())
	if err != nil {
		return 0
	}
	last := int64(0)
	for _, o := range offers {
		if o.CategoryID == category && o.State != shopsvc.StateArchived {
			last = max(last, o.SortOrder)
		}
	}
	return last
}
