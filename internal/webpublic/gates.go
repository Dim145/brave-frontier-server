package webpublic

// Gates: the list by state (featured of the week, always open, rotating) and the page of a
// gate: price, state, rates by rarity, each unit and its chance (its weight divided by the
// total, as the server pulls). A gate the game hides (catalog.GateState.Visible: off the rail
// and the rotation, or closed by a rule) is neither listed nor served.

import (
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"bfserver/internal/catalog"
)

type gateGroupView struct {
	ID    string
	Title string
	Lead  string
	Cards []gateCardView
}

type gatesView struct {
	Lang    string
	Anchors []anchorView
	// Showcase: the week's featured gates as versus columns and next week's still sealed,
	// shown without a search or filter; the list below then leaves them out.
	Showcase []versusRowView
	Sealed   *sealedView
	Groups   []gateGroupView
	// The search and the filters (batch 132b): a GET form, the active filters, the number of
	// gates shown.
	Action   string
	LangCode string
	Q        string
	Facets   []facetView
	Active   []activeView
	Clear    string
	Count    string
	Filtered bool
	Reset    string
}

// gatesQuery is the requested gate list (batch 132b): a search (title, name, or a unit of the
// pool, in the page language and in English), the state and the price.
type gatesQuery struct {
	Q      string
	States []string
	Prices []string
}

// States and prices of a gate, in filter order.
var (
	gateStateKeys = []string{"featured", "open", "rotation"}
	gatePriceKeys = []string{"gems", "honor", "ticket"}
)

func parseGatesQuery(v url.Values) gatesQuery {
	q := gatesQuery{Q: strings.Join(strings.Fields(v.Get("q")), " ")}
	if utf8.RuneCountInString(q.Q) > 64 {
		q.Q = string([]rune(q.Q)[:64])
	}
	q.States = pickValues(v, "state", gateStateKeys)
	q.Prices = pickValues(v, "price", gatePriceKeys)
	return q
}

func (q gatesQuery) values() url.Values {
	v := url.Values{}
	if q.Q != "" {
		v.Set("q", q.Q)
	}
	for _, s := range q.States {
		v.Add("state", s)
	}
	for _, p := range q.Prices {
		v.Add("price", p)
	}
	return v
}

// gatePriceKey returns the currency of a gate.
func gatePriceKey(g catalog.Gate) string {
	switch {
	case g.Gems > 0:
		return "gems"
	case g.Honor > 0:
		return "honor"
	}
	return "ticket"
}

// gateMatches reports whether each word of the search is in the title, the name or the name of
// a unit of the pool (English and page language).
func (c *pageCtx) gateMatches(g catalog.Gate, words []string) bool {
	var b strings.Builder
	b.WriteString(g.Title + " " + g.Name)
	for _, p := range g.Pool {
		b.WriteString(" " + p.Name + " " + c.names().Unit(p.UnitID, p.Name))
	}
	text := catalog.Fold(b.String())
	for _, w := range words {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}

func (c *pageCtx) gates(q gatesQuery) built {
	states := c.w.gateStates()
	groups := []gateGroupView{
		{ID: "featured", Title: c.t("gates.featured"), Lead: c.t("gates.featured.lead")},
		{ID: "open", Title: c.t("gates.open"), Lead: c.t("gates.open.lead")},
		{ID: "rotation", Title: c.t("gates.rotation"), Lead: c.t("gates.rotation.lead")},
	}
	icons := []string{"star", "circle-check", "calendar-days"}
	type item struct {
		g  catalog.Gate
		st catalog.GateState
	}
	var lists [3][]item
	words := strings.Fields(catalog.Fold(q.Q))
	stateCount, priceCount := map[string]int{}, map[string]int{}
	shown := 0
	for _, g := range c.w.snap.Gates() {
		st, ok := states[g.ID]
		if !ok || !st.Visible() {
			continue // no pool, or hidden in the game
		}
		i := 1 // on the rail
		switch {
		case st.Featured:
			i = 0
		case st.Rotating:
			i = 2
		}
		state := gateStateKeys[i]
		price := gatePriceKey(g)
		text := len(words) == 0 || c.gateMatches(g, words)
		okState := len(q.States) == 0 || slices.Contains(q.States, state)
		okPrice := len(q.Prices) == 0 || slices.Contains(q.Prices, price)
		if text && okPrice {
			stateCount[state]++
		}
		if text && okState {
			priceCount[price]++
		}
		if !text || !okState || !okPrice {
			continue
		}
		shown++
		lists[i] = append(lists[i], item{g, st})
	}
	// Featured: the order of the week; rotation: the next appearance first; elsewhere, the
	// game's priority then the id.
	order := map[int32]int{}
	for i, ref := range c.w.moment.Featured {
		order[ref.ID] = i
	}
	sort.SliceStable(lists[0], func(a, b int) bool { return order[lists[0][a].g.ID] < order[lists[0][b].g.ID] })
	sort.SliceStable(lists[2], func(a, b int) bool {
		x, y := lists[2][a].st.Next, lists[2][b].st.Next
		if (x == 0) != (y == 0) {
			return y == 0
		}
		return x < y
	})
	open := lists[1]
	sort.SliceStable(open, func(a, b int) bool {
		if open[a].g.Priority != open[b].g.Priority {
			return open[a].g.Priority > open[b].g.Priority
		}
		return open[a].g.ID < open[b].g.ID
	})
	v := gatesView{Lang: c.lang, Action: "/gates", Q: q.Q, Reset: c.href("/gates"), Filtered: len(q.values()) > 0, Count: c.count(shown, "gates.count1", "gates.count")}
	if c.lang != c.s.cfg.Lang {
		v.LangCode = c.lang
	}
	c.gateFilters(&v, q, stateCount, priceCount)
	if !v.Filtered {
		if v.Showcase = c.versusRows(c.featuredGates(), true); len(v.Showcase) > 0 {
			// The first row is the first thing under the page head: its artwork is fetched at
			// once, the first column's first (at 1280 px the widest column is the LCP).
			for i := range v.Showcase[0].Cols {
				v.Showcase[0].Cols[i].Eager = true
			}
			v.Showcase[0].Cols[0].Priority = true
			v.Anchors = append(v.Anchors, anchorView{Href: "#featured", Icon: icons[0], Label: groups[0].Title})
		}
		v.Sealed = c.sealed(true, true)
	}
	for i, group := range groups {
		if len(lists[i]) == 0 || (i == 0 && len(v.Showcase) > 0) {
			continue
		}
		for _, it := range lists[i] {
			group.Cards = append(group.Cards, c.gateCard(it.g, it.st.Featured, c.stateFlag(it.st)))
		}
		v.Groups = append(v.Groups, group)
		v.Anchors = append(v.Anchors, anchorView{Href: "#" + group.ID, Icon: icons[i], Label: group.Title})
	}
	title := c.t("gates.title")
	if v.Filtered { // the outcome of the search leads the title
		title = c.outcome(shown, "gates.title.found1", "gates.title.found", "gates.none") + " · " + title
	}
	p := c.page("gates", title, c.t("gates.lead"), q.values())
	p.Data = v
	return built{name: "gates", page: p, status: 200}
}

type jumpView struct {
	Href  string
	Label template.HTML
	Count string
}

type rarityGroupView struct {
	ID    string
	Light string
	Title template.HTML
	Count string
	Total string
	Rows  []unitRowView
}

type gateStateView struct {
	Pill string // badge class: gold, active, info, off
	Icon string
	Text string
	Note template.HTML
}

type gateView struct {
	Lang   string
	Crumbs []crumb
	// The hero: the featured unit's artwork before the summon circle, tinted by its
	// element; without an artwork, the door and the first units (Stage).
	Hero     featuredView
	Rarity   template.HTML // the best rarity and its share, the big figure
	Rate     string
	Gems     bool
	Stage    stageView
	Eyebrow  string
	Title    string
	Notes    []string
	NoteLang string // "en" in a page of another language: the game's caption is English only
	Price    template.HTML
	Icon     string
	Units    template.HTML
	State    gateStateView
	Split    splitView
	Jump     []jumpView
	Groups   []rarityGroupView
	// Filter: the unit list restricted to this pool (batch 132); Calendar: its weeks in the
	// calendar, for a rotating gate (batch 132b).
	Filter   string
	Calendar string
}

var (
	brRe  = regexp.MustCompile(`(?i)<br\s*/?>`)
	tagRe = regexp.MustCompile(`<[^>]*>`)
	// starLineRe matches the caption line that lists the units ("7★ …").
	starLineRe = regexp.MustCompile(`^\d\s*★`)
)

// captionNotes returns the lines of the game caption between the title and the unit list,
// tags removed. The end date ({featured_until}) and the unit list are shown elsewhere on the
// page.
func captionNotes(caption string) []string {
	parts := brRe.Split(caption, -1)
	var out []string
	for i, p := range parts {
		if i == 0 {
			continue
		}
		t := strings.TrimSpace(tagRe.ReplaceAllString(p, ""))
		if t == "" || strings.Contains(t, "{") || starLineRe.MatchString(t) {
			continue
		}
		out = append(out, t)
		if len(out) == 4 {
			break
		}
	}
	return out
}

// gateState returns the state of a gate, in plain words.
func (c *pageCtx) gateState(st catalog.GateState, pool int) gateStateView {
	switch {
	case st.Closed:
		v := gateStateView{Pill: "off", Icon: "lock", Text: c.t("gate.state.closed"), Note: template.HTML(esc(st.Message))}
		if st.Reopens > 0 {
			sep := ""
			if st.Message != "" {
				sep = " "
			}
			v.Note += template.HTML(sep) + c.within("gate.reopens", c.when(st.Reopens))
		}
		return v
	case st.Featured:
		return gateStateView{Pill: "gold", Icon: "star", Text: c.t("gate.state.featured"),
			Note: template.HTML(esc(c.t("gate.ends")) + " <strong>" + string(c.countdown(st.Until)) + "</strong>" + dot + string(c.when(st.Until)))}
	case st.Open:
		return gateStateView{Pill: "active", Icon: "circle-check", Text: c.t("gate.state.open"), Note: template.HTML(esc(c.t("gate.always")))}
	case st.Rotating && st.Next > 0:
		return gateStateView{Pill: "info", Icon: "calendar-days", Text: c.t("gate.state.rotation"),
			Note: c.within("gate.back", c.when(st.Next))}
	case st.Rotating:
		return gateStateView{Pill: "info", Icon: "hourglass", Text: c.t("gate.state.rotation"), Note: template.HTML(esc(c.t("gate.back.unknown")))}
	case pool == 0:
		return gateStateView{Pill: "off", Icon: "lock", Text: c.t("gate.state.closed"), Note: template.HTML(esc(c.t("gate.empty")))}
	}
	return gateStateView{Pill: "off", Icon: "layers", Text: c.t("gate.state.ticket"), Note: template.HTML(esc(c.t("gate.ticket")))}
}

func (c *pageCtx) gate(id int32) built {
	g, ok := c.w.snap.Gate(id)
	if !ok {
		return c.errorPage(http.StatusNotFound, "notfound")
	}
	st := c.w.snap.GateState(id, c.now)
	if !st.Visible() {
		return c.errorPage(http.StatusNotFound, "notfound") // hidden in the game: not found here
	}
	v := gateView{Lang: c.lang, Hero: c.featured(g, &placeGate), Gems: g.Gems > 0, Stage: c.stage(g, 5, false), Eyebrow: c.t("gate.eyebrow"), Title: g.Title, Notes: captionNotes(g.Caption), NoteLang: c.gameTextLang(false),
		State: c.gateState(st, len(g.Pool)), Split: c.rateSplit(g.ByRarity),
		Crumbs: []crumb{{c.t("nav.home"), c.href("/")}, {c.t("nav.gates"), c.href("/gates")}, {g.Title, ""}}}
	if st.Featured {
		v.Eyebrow += dot + c.t("gate.featured")
	}
	if len(g.ByRarity) > 0 {
		v.Rarity, v.Rate = c.rarity(g.ByRarity[0].Rarity), c.pctHead(g.ByRarity[0].Percent)
	}
	switch {
	case g.Gems > 0:
		v.Icon, v.Price = "gem", c.rich("gate.price.gems", c.num(g.Gems))
	case g.Honor > 0:
		v.Icon, v.Price = "users", c.rich("gate.price.honor", c.num(g.Honor))
	default:
		v.Icon, v.Price = "key-round", template.HTML(esc(c.t("gate.price.ticket")))
	}
	if len(g.Pool) == 1 {
		v.Units = template.HTML(esc(c.t("gate.unit1")))
	} else {
		v.Units = c.rich("gate.units", c.num(len(g.Pool)))
	}

	// One group per rarity, the highest first (the pool order).
	start := 0
	for _, sh := range g.ByRarity {
		end := start
		for end < len(g.Pool) && g.Pool[end].Rarity == sh.Rarity {
			end++
		}
		units := g.Pool[start:end]
		start = end
		if len(units) == 0 {
			continue
		}
		gid := "r" + strconv.Itoa(int(sh.Rarity))
		lo, hi := units[len(units)-1].Percent, units[0].Percent
		each := c.t("gate.each", c.pct2(hi))
		if c.pct2(lo) != c.pct2(hi) {
			each = c.t("gate.range", c.pct2(lo), c.pct2(hi))
		}
		group := rarityGroupView{ID: gid, Light: rarityClass(sh.Rarity), Title: c.rarity(sh.Rarity),
			Count: c.count(sh.Units, "gate.unit1", "gate.units") + dot + each, Total: c.pctHead(sh.Percent)}
		for _, p := range units {
			row := c.unitRow(p.UnitID, p.Name, p.Element, c.pct2(p.Percent))
			row.Sub = c.rarity(p.Rarity) + " " + row.Sub
			group.Rows = append(group.Rows, row)
		}
		v.Groups = append(v.Groups, group)
		v.Jump = append(v.Jump, jumpView{Href: "#" + gid, Label: c.rarity(sh.Rarity), Count: c.num(sh.Units)})
	}

	if len(g.Pool) > 0 {
		v.Filter = c.hrefIn(c.lang, "/units", url.Values{"gate": {strconv.Itoa(int(id))}})
	}
	if st.Rotating {
		v.Calendar = c.hrefIn(c.lang, "/calendar", url.Values{"gate": {strconv.Itoa(int(id))}})
	}
	p := c.page("gates", g.Title, g.Title+" · "+c.t("gate.pool.title"), nil)
	p.Data = v
	return built{name: "gate", page: p, status: 200}
}

// gateFilters sets the filters of the gate list, with the count of each option, and the active
// filters.
func (c *pageCtx) gateFilters(v *gatesView, q gatesQuery, states, prices map[string]int) {
	check := func(id, label, name string, keys, chosen []string, count map[string]int, icons map[string]string) facetView {
		f := facetView{ID: id, Label: label}
		for _, k := range keys {
			n, zero := c.chipCount(count[k])
			f.Chips = append(f.Chips, chipView{Name: name, Value: k, Checked: slices.Contains(chosen, k), Icon: icons[k],
				Label: template.HTML(esc(c.t("gates.filter." + k))), Count: n, Zero: zero})
		}
		return f
	}
	v.Facets = []facetView{
		check("g-state", c.t("gates.filter.state"), "state", gateStateKeys, q.States, states,
			map[string]string{"featured": "star", "open": "circle-check", "rotation": "calendar-days"}),
		check("g-price", c.t("gates.filter.price"), "price", gatePriceKeys, q.Prices, prices,
			map[string]string{"gems": "gem", "honor": "users", "ticket": "key-round"}),
	}
	c.withSeps(v.Facets)
	href := func(qq gatesQuery) string { return c.hrefIn(c.lang, "/gates", qq.values()) }
	without := func(list []string, s string) []string {
		return slices.DeleteFunc(slices.Clone(list), func(x string) bool { return x == s })
	}
	if q.Q != "" {
		qq := q
		qq.Q = ""
		v.Active = append(v.Active, activeView{Label: template.HTML(esc(c.t("units.active.q", q.Q))), Href: href(qq)})
	}
	for _, s := range q.States {
		qq := q
		qq.States = without(q.States, s)
		v.Active = append(v.Active, activeView{Label: template.HTML(esc(c.t("gates.filter." + s))), Href: href(qq)})
	}
	for _, p := range q.Prices {
		qq := q
		qq.Prices = without(q.Prices, p)
		v.Active = append(v.Active, activeView{Label: template.HTML(esc(c.t("gates.filter." + p))), Href: href(qq)})
	}
	if len(v.Active) > 0 {
		v.Clear = c.href("/gates")
	}
}
