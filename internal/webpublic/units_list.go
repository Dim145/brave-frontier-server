package webpublic

// List of units (batch W12, extended in batch 132; docs/web/public-site.md): search in the
// page language and in English, facets with the count of each option, sort in both
// directions, active filters removable one by one, numbered pages, card or table view,
// checkboxes to compare. All the state is in the address (GET form, links): the page reads and
// filters without a script. Without a rating file, the tier and the rating disappear: their
// parameters are ignored.

import (
	"html/template"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"bfserver/internal/catalog"
)

// unitsPerPage is the number of units on one page of the list.
const unitsPerPage = 48

// maxQueryValues is the number of values read for a repeated parameter; the rest are ignored.
const maxQueryValues = 32

// viewTable is the table view (view=table); "": the cards.
const viewTable = "table"

// unitsQuery is what the list of units asks for.
type unitsQuery struct {
	Q        string
	Elements []string // in the game's order
	Rarities []int32  // descending
	Tiers    []string // in the order of the rating file (only with a file)
	PMin     int      // bounds of the rating, inclusive: 0 and 100, none
	PMax     int
	Kinds    []string // catalog.UnitKinds
	Genders  []string // catalog.UnitGenders
	Origins  []string // catalog.UnitOrigins
	Kits     []string // catalog.UnitKits, all required
	Final    bool     // final forms only
	AltArt   bool     // units with an alternate artwork only
	Gate     int32    // the pool of a gate the site shows; 0: all
	Source   string   // "", or one of catalog.UnitSourceFilters
	Sort     string   // "": the default sort
	Order    string   // "", catalog.OrderAsc, catalog.OrderDesc
	View     string   // "", viewTable
	Page     int      // starting from 1
	// Picks are the units checked for comparison (batch 132b), four at most, in the order they
	// were chosen: they follow from one page of the list to the next.
	Picks []int32
}

// unitsParse is what reading the parameters needs to know about the site.
type unitsParse struct {
	tiers  []string         // the tiers of the rating file; nil: no rating
	gateOK func(int32) bool // is the gate shown by the site?
	unitOK func(int32) bool // is the unit named (does a unit page exist)?
}

// unitsParse returns the rating tiers and the visible gates, to read a request.
func (c *pageCtx) unitsParse() unitsParse {
	p := unitsParse{gateOK: func(id int32) bool {
		st, ok := c.w.gateStates()[id]
		return ok && st.Visible()
	}}
	p.unitOK = func(id int32) bool {
		u, ok := c.w.snap.Unit(id)
		return ok && !catalog.PlaceholderName(u.Name)
	}
	if c.s.power != nil {
		p.tiers = c.s.power.tiers
	}
	return p
}

// pickValues returns the values of key that are in allowed, in the order of allowed and without
// duplicates; only the first maxQueryValues values received are read.
func pickValues(v url.Values, key string, allowed []string) []string {
	got := v[key]
	if len(got) > maxQueryValues {
		got = got[:maxQueryValues]
	}
	var out []string
	for _, a := range allowed {
		if slices.Contains(got, a) {
			out = append(out, a)
		}
	}
	return out
}

// powerParam parses a rating bound, an integer from 0 to 100.
func powerParam(s string) (int, bool) {
	if s == "" || len(s) > 3 {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > 100 {
		return 0, false
	}
	return n, true
}

var rarityValues = []string{"8", "7", "6", "5", "4", "3", "2", "1"}

// parseUnitsQuery reads the parameters of the list; anything unexpected is discarded, so that
// two equivalent requests give the same cache key.
func parseUnitsQuery(v url.Values, p unitsParse) unitsQuery {
	q := unitsQuery{Page: 1, PMax: 100}
	q.Q = strings.Join(strings.Fields(v.Get("q")), " ")
	if utf8.RuneCountInString(q.Q) > 64 {
		q.Q = string([]rune(q.Q)[:64])
	}
	q.Elements = pickValues(v, "element", elements)
	for _, r := range pickValues(v, "rarity", rarityValues) {
		n, _ := strconv.Atoi(r)
		q.Rarities = append(q.Rarities, int32(n))
	}
	if p.tiers != nil {
		q.Tiers = pickValues(v, "tier", p.tiers)
		if n, ok := powerParam(v.Get("pmin")); ok {
			q.PMin = n
		}
		if n, ok := powerParam(v.Get("pmax")); ok {
			q.PMax = n
		}
		if q.PMin > q.PMax {
			q.PMin, q.PMax = q.PMax, q.PMin
		}
	}
	q.Kinds = pickValues(v, "type", catalog.UnitKinds)
	q.Genders = pickValues(v, "gender", catalog.UnitGenders)
	q.Origins = pickValues(v, "origin", catalog.UnitOrigins)
	q.Kits = pickValues(v, "kit", catalog.UnitKits)
	q.Final = v.Get("final") == "1"
	q.AltArt = v.Get("alt") == "1"
	if id, ok := parseID(v.Get("gate")); ok && p.gateOK != nil && p.gateOK(id) {
		q.Gate = id
	}
	if w := v.Get("where"); slices.Contains(catalog.UnitSourceFilters, w) {
		q.Source = w
	}
	if s := v.Get("sort"); slices.Contains(catalog.UnitSorts, s) && (s != catalog.SortPower || p.tiers != nil) {
		q.Sort = s
	}
	q = q.normalSort()
	if o := v.Get("order"); (o == catalog.OrderAsc || o == catalog.OrderDesc) && q.sortBy() != catalog.SortMatch {
		q.Order = o
	}
	if v.Get("view") == viewTable {
		q.View = viewTable
	}
	if n, err := strconv.Atoi(v.Get("page")); err == nil && n > 1 && n <= 100000 {
		q.Page = n
	}
	q.Picks = parsePicks(v["pick"], p.unitOK)
	return q
}

// parsePicks returns the units checked for comparison: named, without duplicates, maxCompare at
// most, in the order received; only the first maxQueryValues values are read.
func parsePicks(got []string, ok func(int32) bool) []int32 {
	if len(got) > maxQueryValues {
		got = got[:maxQueryValues]
	}
	var out []int32
	for _, s := range got {
		id, valid := parseID(s)
		if !valid || ok == nil || !ok(id) || slices.Contains(out, id) {
			continue
		}
		if out = append(out, id); len(out) == maxCompare {
			break
		}
	}
	return out
}

// normalSort: sorting by rarity is the default without a search: it leaves the address.
func (q unitsQuery) normalSort() unitsQuery {
	if q.Sort == catalog.SortRarity && q.Q == "" {
		q.Sort = ""
	}
	return q
}

// sortBy returns the sort in effect (relevance with a search, otherwise rarity, by default).
func (q unitsQuery) sortBy() string {
	switch {
	case q.Sort != "":
		return q.Sort
	case q.Q != "":
		return catalog.SortMatch
	}
	return catalog.SortRarity
}

// descending reports whether the sort in effect is descending.
func (q unitsQuery) descending() bool {
	switch q.Order {
	case catalog.OrderAsc:
		return false
	case catalog.OrderDesc:
		return true
	}
	return catalog.SortDescending(q.sortBy())
}

// values returns the parameters of the request, in their canonical form (no default value and
// no unknown parameter).
func (q unitsQuery) values() url.Values {
	v := url.Values{}
	if q.Q != "" {
		v.Set("q", q.Q)
	}
	for _, el := range q.Elements {
		v.Add("element", el)
	}
	for _, r := range q.Rarities {
		v.Add("rarity", itoa(int(r)))
	}
	for _, t := range q.Tiers {
		v.Add("tier", t)
	}
	if q.PMin > 0 {
		v.Set("pmin", itoa(q.PMin))
	}
	if q.PMax < 100 {
		v.Set("pmax", itoa(q.PMax))
	}
	for _, k := range q.Kinds {
		v.Add("type", k)
	}
	for _, g := range q.Genders {
		v.Add("gender", g)
	}
	for _, o := range q.Origins {
		v.Add("origin", o)
	}
	for _, k := range q.Kits {
		v.Add("kit", k)
	}
	if q.Final {
		v.Set("final", "1")
	}
	if q.AltArt {
		v.Set("alt", "1")
	}
	if q.Gate != 0 {
		v.Set("gate", itoa(int(q.Gate)))
	}
	if q.Source != "" {
		v.Set("where", q.Source)
	}
	if q.Sort != "" {
		v.Set("sort", q.Sort)
	}
	if q.Order != "" {
		v.Set("order", q.Order)
	}
	if q.View != "" {
		v.Set("view", q.View)
	}
	if q.Page > 1 {
		v.Set("page", itoa(q.Page))
	}
	for _, id := range q.Picks {
		v.Add("pick", itoa(int(id)))
	}
	return v
}

// moreFilters returns the active filters placed under "More filters".
func (q unitsQuery) moreFilters() int {
	n := len(q.Kinds) + len(q.Genders) + len(q.Origins) + len(q.Kits)
	for _, on := range []bool{q.PMin > 0 || q.PMax < 100, q.Final, q.AltArt, q.Source != ""} {
		if on {
			n++
		}
	}
	return n
}

type chipView struct {
	Name    string
	Value   string
	Label   template.HTML
	Icon    string
	Checked bool
	Radio   bool
	Count   string // the count of the option; "": none
	Zero    bool   // no unit with this option
	Sep     string // between the label and the count, for screen readers only (": ", "\u00a0: ")
}

// withSeps gives the chips of the facets the separator of the page's language.
func (c *pageCtx) withSeps(fs []facetView) {
	sep := c.t("a11y.count.sep")
	for i := range fs {
		for j := range fs[i].Chips {
			fs[i].Chips[j].Sep = sep
		}
	}
}

// facetView is a group of filters (checkboxes, or radio buttons).
type facetView struct {
	ID    string
	Label string
	Radio bool
	Chips []chipView
}

type optionView struct {
	Value    string
	Label    string
	Selected bool
}

// activeView is an active filter, and the link that removes it.
type activeView struct {
	Label template.HTML
	Href  string
}

type pageLink struct {
	Label   string
	Href    string
	Current bool
	Gap     bool // "…" between two distant page numbers
}

type pagerView struct {
	Text  string
	Prev  string
	Next  string
	Pages []pageLink
}

// metricView is the value of the current sort on a card ("ATK 2,842").
type metricView struct {
	Label string
	Value string
}

type unitCardView struct {
	ID     int32
	Picked bool // checked for comparison (batch 132b)
	Number string
	Edge   string
	Thumb  thumbView
	Name   string
	Href   string
	Rarity template.HTML
	El     template.HTML
	Tier   string // tier and rating: empty without a rating
	Power  string
	Metric *metricView
	Where  string // "3 gates": summonable now
	Bazaar bool   // in this week's Bazaar
	// Otherwise: capturable today in a mission, or given by a reward.
	Capture bool
	Reward  bool
	// The table view.
	HP, ATK, DEF, REC, Total, Cost string
}

// headView is the header of a table column, a link that sorts on it (in the other direction if
// it already sorts).
type headView struct {
	Label string
	Abbr  string // the full label when Label is abbreviated
	Href  string
	Sort  string // aria-sort: ascending, descending; "": the column does not sort
	Num   bool
}

type viewLink struct {
	Label   string
	Icon    string
	Href    string
	Current bool
}

type powerFormView struct {
	Min string
	Max string
}

type unitsView struct {
	Lang     string
	Lead     string
	Action   string
	LangCode string // hidden "lang" field of the form when the language is not the default one
	View     string // hidden "view" field
	Gate     int32  // hidden "gate" field
	Q        string
	Main     []facetView // element, rarity, tier
	More     []facetView // under "More filters"
	MoreOpen bool
	MoreN    int
	Power    *powerFormView // nil: no rating
	Sorts    []optionView
	Orders   []optionView
	Reset    string
	Active   []activeView
	Clear    string
	Count    template.HTML
	Views    []viewLink
	Table    bool
	Rated    bool
	Heads    []headView
	Cards    []unitCardView
	Pager    *pagerView
	Compare  string // the action of the comparison form
	// The selection to compare (batch 132b): all the checked units (hidden fields of the filter
	// form), those from other pages (recalled in the bar, with a link that removes them), their
	// number, and the list parameters for "Keep the selection".
	PickIDs []int32
	Picks   []pickView
	PickN   int
	Keep    []hiddenField
}

// pickView is a unit checked on another page of the list.
type pickView struct {
	ID     int32
	Name   string
	Thumb  thumbView
	Remove string
}

// hiddenField is a hidden field of a form.
type hiddenField struct {
	Name  string
	Value string
}

// unitFilter returns the request, for the catalog.
func (c *pageCtx) unitFilter(q unitsQuery) catalog.UnitFilter {
	avail := c.w.obtainable()
	f := catalog.UnitFilter{Query: q.Q, Names: c.names(), Elements: q.Elements, Rarities: q.Rarities, Kinds: q.Kinds,
		Genders: q.Genders, Origins: q.Origins, Kits: q.Kits, Final: q.Final, AltArt: q.AltArt, Gate: q.Gate, Source: q.Source, Avail: &avail,
		Sort: q.Sort, Order: q.Order}
	if p := c.s.power; p != nil {
		f.Rating = p.rate
		for _, t := range q.Tiers {
			f.Tiers = append(f.Tiers, p.index(t))
		}
		if q.PMin > 0 || q.PMax < 100 {
			f.Power = &catalog.PowerRange{Min: q.PMin, Max: q.PMax}
		}
	}
	return f
}

// unitsHref returns the list for request q (first page if page is 1).
func (c *pageCtx) unitsHref(q unitsQuery) string { return c.hrefIn(c.lang, "/units", q.values()) }

// count returns the count of an option, in its displayed form.
func (c *pageCtx) chipCount(n int) (string, bool) { return c.num(n), n == 0 }

func (c *pageCtx) units(q unitsQuery) built {
	res := c.w.snap.FacetUnits(c.unitFilter(q), c.now)
	list, counts := res.Units, res.Counts
	total := len(list)
	pages := (total + unitsPerPage - 1) / unitsPerPage
	if pages == 0 {
		pages = 1
	}
	if q.Page > pages {
		q.Page = pages
	}
	from := (q.Page - 1) * unitsPerPage
	to := min(from+unitsPerPage, total)
	rated := c.s.power != nil

	v := unitsView{Lang: c.lang, Lead: c.t("units.lead", c.num(c.w.namedUnits())), Action: "/units", Q: q.Q, View: q.View, Gate: q.Gate,
		Reset: c.href("/units"), Table: q.View == viewTable, Rated: rated, Compare: "/units/compare"}
	if c.lang != c.s.cfg.Lang {
		v.LangCode = c.lang
	}

	// The facets: one chip per option, with its count.
	elFacet := facetView{ID: "f-element", Label: c.t("units.element")}
	for _, el := range elements {
		n, zero := c.chipCount(counts.Element[el])
		elFacet.Chips = append(elFacet.Chips, chipView{Name: "element", Value: el, Checked: slices.Contains(q.Elements, el), Count: n, Zero: zero,
			Label: template.HTML(`<span class="el-mark el-` + el + `" aria-hidden="true"></span>` + esc(c.t("el."+el)))})
	}
	rarFacet := facetView{ID: "f-rarity", Label: c.t("units.rarity")}
	for r := int32(8); r >= 1; r-- {
		label := c.starsText(r)
		if r == 8 {
			label = "Omni"
		}
		n, zero := c.chipCount(counts.Rarity[r])
		rarFacet.Chips = append(rarFacet.Chips, chipView{Name: "rarity", Value: strconv.Itoa(int(r)), Checked: slices.Contains(q.Rarities, r),
			Label: label, Count: n, Zero: zero})
	}
	v.Main = []facetView{elFacet, rarFacet}
	if rated {
		tierFacet := facetView{ID: "f-tier", Label: c.t("units.tier")}
		for i, name := range c.s.power.tiers {
			n, zero := c.chipCount(counts.Tier[i])
			tierFacet.Chips = append(tierFacet.Chips, chipView{Name: "tier", Value: name, Checked: slices.Contains(q.Tiers, name),
				Label: template.HTML(esc(name)), Count: n, Zero: zero})
		}
		v.Main = append(v.Main, tierFacet)
		v.Power = &powerFormView{}
		if q.PMin > 0 {
			v.Power.Min = itoa(q.PMin)
		}
		if q.PMax < 100 {
			v.Power.Max = itoa(q.PMax)
		}
	}

	srcFacet := facetView{ID: "f-where", Label: c.t("units.source"), Radio: true}
	n, zero := c.chipCount(counts.Source[catalog.SourceAny])
	srcFacet.Chips = append(srcFacet.Chips, chipView{Name: "where", Value: "", Radio: true, Checked: q.Source == "", Count: n, Zero: zero,
		Label: template.HTML(esc(c.t("units.source.any")))})
	for _, s := range []struct{ value, icon string }{{catalog.SourceNow, "circle-check"}, {catalog.SourceSummon, "sparkles"},
		{catalog.SourceBazaar, "gift"}, {catalog.SourceCapture, "swords"}, {catalog.SourceReward, "trophy"}} {
		n, zero := c.chipCount(counts.Source[s.value])
		srcFacet.Chips = append(srcFacet.Chips, chipView{Name: "where", Value: s.value, Radio: true, Checked: q.Source == s.value, Icon: s.icon,
			Label: template.HTML(esc(c.t("units.source." + s.value))), Count: n, Zero: zero})
	}
	check := func(id, label, name string, values []string, chosen []string, count map[string]int) facetView {
		f := facetView{ID: id, Label: label}
		for _, val := range values {
			n, zero := c.chipCount(count[val])
			f.Chips = append(f.Chips, chipView{Name: name, Value: val, Checked: slices.Contains(chosen, val),
				Label: template.HTML(esc(c.t(id[2:] + "." + val))), Count: n, Zero: zero})
		}
		return f
	}
	n, zero = c.chipCount(counts.Final)
	evoFacet := facetView{ID: "f-evo", Label: c.t("unit.evo.title"), Chips: []chipView{{Name: "final", Value: "1", Checked: q.Final,
		Count: n, Zero: zero, Icon: "arrow-up", Label: template.HTML(esc(c.t("units.final")))}}}
	n, zero = c.chipCount(counts.AltArt)
	artFacet := facetView{ID: "f-art", Label: c.t("units.art"), Chips: []chipView{{Name: "alt", Value: "1", Checked: q.AltArt,
		Count: n, Zero: zero, Icon: "image", Label: template.HTML(esc(c.t("units.altart")))}}}
	v.More = []facetView{srcFacet, check("f-kit", c.t("units.kit"), "kit", catalog.UnitKits, q.Kits, counts.Kit), evoFacet, artFacet,
		check("f-kind", c.t("units.kind"), "type", catalog.UnitKinds, q.Kinds, counts.Kind),
		check("f-gender", c.t("units.gender"), "gender", catalog.UnitGenders, q.Genders, counts.Gender)}
	if c.w.communityUnits() > 0 || len(q.Origins) > 0 {
		v.More = append(v.More, check("f-origin", c.t("units.origin"), "origin", catalog.UnitOrigins, q.Origins, counts.Origin))
	}
	c.withSeps(v.Main)
	c.withSeps(v.More)
	v.MoreN = q.moreFilters()
	v.MoreOpen = v.MoreN > 0

	// Sort and direction.
	by := q.sortBy()
	if q.Q != "" {
		v.Sorts = append(v.Sorts, optionView{Value: "", Label: c.t("units.sort.match"), Selected: by == catalog.SortMatch})
	}
	for _, s := range catalog.UnitSorts {
		if s == catalog.SortPower && !rated {
			continue
		}
		v.Sorts = append(v.Sorts, optionView{Value: s, Label: c.t("units.sort." + s), Selected: by == s})
	}
	v.Orders = []optionView{{Value: "", Label: c.t("units.order.default"), Selected: q.Order == ""},
		{Value: catalog.OrderDesc, Label: c.t("units.order.desc"), Selected: q.Order == catalog.OrderDesc},
		{Value: catalog.OrderAsc, Label: c.t("units.order.asc"), Selected: q.Order == catalog.OrderAsc}}

	v.Active, v.Clear = c.activeFilters(q)

	switch {
	case total == 0:
	case total == 1:
		v.Count = template.HTML("<strong>" + esc(c.t("units.count1")) + "</strong>")
	default:
		v.Count = c.rich("units.count", c.num(total), c.num(from+1), c.num(to))
	}
	for _, view := range []struct{ value, label, icon string }{{"", "units.view.cards", "layout-dashboard"}, {viewTable, "units.view.table", "list-ordered"}} {
		qq := q
		qq.View = view.value
		v.Views = append(v.Views, viewLink{Label: c.t(view.label), Icon: view.icon, Href: c.unitsHref(qq), Current: q.View == view.value})
	}
	if v.Table {
		v.Heads = c.unitHeads(q, rated)
	}

	// The selection to compare: those from other pages are recalled in the bar.
	onPage := map[int32]bool{}
	for _, u := range list[from:to] {
		onPage[u.ID] = true
	}
	v.PickIDs, v.PickN = q.Picks, len(q.Picks)
	for _, id := range q.Picks {
		if onPage[id] {
			continue
		}
		u, _ := c.w.snap.Unit(id)
		qq := q
		qq.Picks = slices.DeleteFunc(slices.Clone(q.Picks), func(x int32) bool { return x == id })
		v.Picks = append(v.Picks, pickView{ID: id, Name: c.unitName(id), Thumb: c.thumb(id, u.Element, true), Remove: c.unitsHref(qq)})
	}
	keep := q.values()
	keep.Del("pick")
	for _, k := range slices.Sorted(maps.Keys(keep)) {
		for _, val := range keep[k] {
			v.Keep = append(v.Keep, hiddenField{Name: k, Value: val})
		}
	}

	var bazaar map[int32]bool
	var obtain catalog.Availability
	if total > 0 {
		bazaar, obtain = c.w.bazaarUnits(), c.w.obtainable()
	}
	for _, u := range list[from:to] {
		name := c.names().Unit(u.ID, u.Name)
		card := unitCardView{ID: u.ID, Picked: slices.Contains(q.Picks, u.ID), Number: "#" + strconv.Itoa(int(u.ID)), Edge: rarityClass(u.Rarity), Thumb: c.thumb(u.ID, u.Element, true),
			Name: name, Href: c.unitHref(u.ID), Rarity: c.rarity(u.Rarity), El: c.elLabel(u.Element), Bazaar: bazaar[u.ID],
			Capture: obtain.Capture[u.ID], Reward: obtain.Reward[u.ID],
			HP: c.num(u.HP), ATK: c.num(u.ATK), DEF: c.num(u.DEF), REC: c.num(u.REC), Total: c.num(int64(u.HP) + int64(u.ATK) + int64(u.DEF) + int64(u.REC)),
			Cost: c.num(u.Cost)}
		if score, tier, ok := c.s.power.rating(u.ID); ok {
			card.Tier, card.Power = tier, strconv.Itoa(score)
		}
		switch by {
		case catalog.SortHP, catalog.SortATK, catalog.SortDEF, catalog.SortREC:
			card.Metric = &metricView{Label: c.t("stat." + by), Value: map[string]string{"hp": card.HP, "atk": card.ATK, "def": card.DEF, "rec": card.REC}[by]}
		case catalog.SortTotal:
			card.Metric = &metricView{Label: c.t("units.total"), Value: card.Total}
		case catalog.SortCost:
			card.Metric = &metricView{Label: c.t("unit.cost"), Value: card.Cost}
		}
		if n := c.w.openGates(u); n > 0 {
			card.Where = c.count(n, "units.gate1", "units.gates")
		}
		v.Cards = append(v.Cards, card)
	}
	if pages > 1 {
		v.Pager = c.unitsPager(q, pages)
	}

	// A search or a filter: its outcome leads the page title, the first thing a screen reader
	// says after the form is sent (the page reloads).
	title := c.t("units.title")
	if q.Q != "" || len(v.Active) > 0 {
		title = c.outcome(total, "units.title.found1", "units.title.found", "units.none.title") + " · " + title
	}
	p := c.page("units", title, v.Lead, q.values())
	p.Data = v
	return built{name: "units", page: p, status: 200}
}

// outcome returns the outcome of a search for a page title: "No unit matches", "1 unit found",
// "48 units found".
func (c *pageCtx) outcome(n int, one, many, none string) string {
	if n == 0 {
		return c.t(none)
	}
	return c.count(n, one, many)
}

// unitsPager returns the pages: the first, the neighbours of the current page, the last.
func (c *pageCtx) unitsPager(q unitsQuery, pages int) *pagerView {
	pg := &pagerView{Text: c.t("page.of", c.num(q.Page), c.num(pages))}
	link := func(n int) string {
		qq := q
		qq.Page = n
		return c.unitsHref(qq)
	}
	if q.Page > 1 {
		pg.Prev = link(q.Page - 1)
	}
	if q.Page < pages {
		pg.Next = link(q.Page + 1)
	}
	last := 0
	for n := 1; n <= pages; n++ {
		if n != 1 && n != pages && (n < q.Page-2 || n > q.Page+2) {
			continue
		}
		if last != 0 && n > last+1 {
			pg.Pages = append(pg.Pages, pageLink{Gap: true})
		}
		pg.Pages = append(pg.Pages, pageLink{Label: c.num(n), Href: link(n), Current: n == q.Page})
		last = n
	}
	return pg
}

// unitHeads returns the table columns; each sorts on itself, in the other direction if it
// already sorts.
func (c *pageCtx) unitHeads(q unitsQuery, rated bool) []headView {
	by, desc := q.sortBy(), q.descending()
	head := func(label, abbr, sort string, num bool) headView {
		h := headView{Label: label, Abbr: abbr, Num: num}
		if sort == "" {
			return h
		}
		qq := q
		qq.Sort, qq.Order, qq.Page = sort, "", 1
		if by == sort {
			h.Sort = "ascending"
			if desc {
				h.Sort = "descending"
			}
			// In the direction opposite to the one in effect.
			qq.Order = catalog.OrderDesc
			if desc {
				qq.Order = catalog.OrderAsc
			}
		}
		qq = qq.normalSort()
		if qq.Sort == "" && qq.Order == catalog.OrderDesc {
			qq.Order = "" // descending rarity: the default
		}
		h.Href = c.unitsHref(qq)
		return h
	}
	heads := []headView{head(c.t("units.col.unit"), "", catalog.SortName, false), head(c.t("units.rarity"), "", catalog.SortRarity, false),
		head(c.t("units.element"), "", "", false)}
	if rated {
		heads = append(heads, head(c.t("units.tier"), "", "", false), head(c.t("units.col.power"), c.t("units.power"), catalog.SortPower, true))
	}
	for _, s := range []string{"hp", "atk", "def", "rec"} {
		heads = append(heads, head(c.t("stat."+s), "", s, true))
	}
	return append(heads, head(c.t("units.total"), "", catalog.SortTotal, true), head(c.t("unit.cost"), "", catalog.SortCost, true),
		head(c.t("units.col.number"), "", catalog.SortID, true))
}

// activeFilters returns the active filters, each with the link that removes it, and the link
// that removes them all (the sort and the view stay).
func (c *pageCtx) activeFilters(q unitsQuery) ([]activeView, string) {
	var out []activeView
	add := func(label template.HTML, drop func(*unitsQuery)) {
		qq := q
		qq.Page = 1
		drop(&qq)
		out = append(out, activeView{Label: label, Href: c.unitsHref(qq.normalSort())})
	}
	text := func(s string) template.HTML { return template.HTML(esc(s)) }
	without := func(list []string, s string) []string {
		return slices.DeleteFunc(slices.Clone(list), func(x string) bool { return x == s })
	}
	if q.Q != "" {
		add(text(c.t("units.active.q", q.Q)), func(x *unitsQuery) { x.Q = "" })
	}
	if q.Gate != 0 {
		title := "#" + itoa(int(q.Gate))
		if g, ok := c.w.snap.Gate(q.Gate); ok && g.Title != "" {
			title = g.Title
		}
		add(text(c.t("units.active.gate", title)), func(x *unitsQuery) { x.Gate = 0 })
	}
	for _, el := range q.Elements {
		add(c.elLabel(el), func(x *unitsQuery) { x.Elements = without(x.Elements, el) })
	}
	for _, r := range q.Rarities {
		add(c.rarity(r), func(x *unitsQuery) {
			x.Rarities = slices.DeleteFunc(slices.Clone(x.Rarities), func(y int32) bool { return y == r })
		})
	}
	for _, t := range q.Tiers {
		add(text(c.t("units.active.tier", t)), func(x *unitsQuery) { x.Tiers = without(x.Tiers, t) })
	}
	if q.PMin > 0 || q.PMax < 100 {
		add(text(c.t("units.active.power", itoa(q.PMin), itoa(q.PMax))), func(x *unitsQuery) { x.PMin, x.PMax = 0, 100 })
	}
	if q.Source != "" {
		add(text(c.t("units.source."+q.Source)), func(x *unitsQuery) { x.Source = "" })
	}
	for _, k := range q.Kits {
		add(text(c.t("kit."+k)), func(x *unitsQuery) { x.Kits = without(x.Kits, k) })
	}
	if q.Final {
		add(text(c.t("units.final")), func(x *unitsQuery) { x.Final = false })
	}
	if q.AltArt {
		add(text(c.t("units.altart")), func(x *unitsQuery) { x.AltArt = false })
	}
	for _, k := range q.Kinds {
		add(text(c.t("kind."+k)), func(x *unitsQuery) { x.Kinds = without(x.Kinds, k) })
	}
	for _, g := range q.Genders {
		add(text(c.t("gender."+g)), func(x *unitsQuery) { x.Genders = without(x.Genders, g) })
	}
	for _, o := range q.Origins {
		add(text(c.t("origin."+o)), func(x *unitsQuery) { x.Origins = without(x.Origins, o) })
	}
	if len(out) == 0 {
		return nil, ""
	}
	clear := unitsQuery{Sort: q.Sort, Order: q.Order, View: q.View, PMax: 100, Page: 1, Picks: q.Picks}.normalSort()
	if clear.sortBy() == catalog.SortMatch {
		clear.Sort, clear.Order = "", ""
	}
	return out, c.unitsHref(clear)
}

// communityUnits returns the number of named units that come from server/client_units.json.
func (w *world) communityUnits() int {
	w.communityOnce.Do(func() {
		for _, u := range w.snap.Units() {
			if !catalog.PlaceholderName(u.Name) && w.snap.UnitCommunity(u.ID) {
				w.community++
			}
		}
	})
	return w.community
}
