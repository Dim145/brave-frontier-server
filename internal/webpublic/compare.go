package webpublic

// Unit comparison (batch 132, docs/web/public-site.md): /units/compare?id=…&id=…, two to four
// units side by side (stats, rating, skills), in the order of the address. A unit is added by
// a search (add=…): the best match takes the next place and the page redirects to the
// canonical address. No script, like the rest of the site.

import (
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"bfserver/internal/catalog"
)

// maxCompare is the number of units in a comparison.
const maxCompare = 4

type compareQuery struct {
	IDs []int32
	Add string // a search; the unit that best matches it is added
}

// parseCompareQuery returns the units named in the address, without duplicates, four at most.
func parseCompareQuery(v url.Values, snap *catalog.Snapshot) compareQuery {
	var q compareQuery
	// The list checkboxes are named "pick" (batch 132b): they count as "id".
	got := append(slices.Clone(v["id"]), v["pick"]...)
	if len(got) > maxQueryValues {
		got = got[:maxQueryValues]
	}
	for _, s := range got {
		id, ok := parseID(s)
		if !ok || slices.Contains(q.IDs, id) || len(q.IDs) == maxCompare {
			continue
		}
		if u, ok := snap.Unit(id); ok && !catalog.PlaceholderName(u.Name) {
			q.IDs = append(q.IDs, id)
		}
	}
	q.Add = strings.Join(strings.Fields(v.Get("add")), " ")
	if utf8.RuneCountInString(q.Add) > 64 {
		q.Add = string([]rune(q.Add)[:64])
	}
	return q
}

func (q compareQuery) values() url.Values {
	v := url.Values{}
	for _, id := range q.IDs {
		v.Add("id", itoa(int(id)))
	}
	return v
}

// compareHref returns the comparison of the units ids.
func (c *pageCtx) compareHref(ids []int32) string {
	return c.hrefIn(c.lang, "/units/compare", compareQuery{IDs: ids}.values())
}

// resolveAdd returns the unit the search add designates (the best match that is not already
// compared); 0 without an answer.
func (c *pageCtx) resolveAdd(q compareQuery) int32 {
	for _, u := range c.w.snap.ListUnits(catalog.UnitFilter{Query: q.Add, Names: c.names(), Avail: &catalog.Availability{}}, c.now) {
		if !slices.Contains(q.IDs, u.ID) {
			return u.ID
		}
	}
	return 0
}

type compareUnitView struct {
	ID     int32
	Number string
	Name   string
	Href   string
	Remove string
	Thumb  thumbView
	Rarity template.HTML
	El     template.HTML
	Tier   string // the tier of the rating file; "": none
}

type compareCellView struct {
	Value string
	Bar   string // 0 to 100: the gauge of a stat; "": none
	Best  bool
}

type compareRowView struct {
	Key   string
	Label string
	Cells []compareCellView
}

type compareSkillRowView struct {
	Label string
	Cells []skillView
}

type compareView struct {
	Lang     string
	Crumbs   []crumb
	Units    []compareUnitView
	Rows     []compareRowView
	Skills   []compareSkillRowView
	Notice   string
	Full     bool
	Action   string
	LangCode string
	IDs      []int32
	List     string
}

func (c *pageCtx) compare(q compareQuery, notice string) built {
	v := compareView{Lang: c.lang, Action: "/units/compare", IDs: q.IDs, Notice: notice, Full: len(q.IDs) >= maxCompare, List: c.href("/units"),
		Crumbs: []crumb{{c.t("nav.home"), c.href("/")}, {c.t("nav.units"), c.href("/units")}, {c.t("compare.title"), ""}}}
	if c.lang != c.s.cfg.Lang {
		v.LangCode = c.lang
	}
	units := make([]catalog.Unit, 0, len(q.IDs))
	for _, id := range q.IDs {
		u, _ := c.w.snap.Unit(id)
		units = append(units, u)
		others := slices.DeleteFunc(slices.Clone(q.IDs), func(x int32) bool { return x == id })
		v.Units = append(v.Units, compareUnitView{ID: id, Number: "#" + itoa(int(id)), Name: c.unitName(id), Href: c.unitHref(id),
			Remove: c.compareHref(others), Thumb: c.thumb(id, u.Element, false), Rarity: c.rarity(u.Rarity), El: c.elLabel(u.Element)})
		if p := c.s.power; p != nil {
			if _, tier, ok := p.rating(id); ok {
				v.Units[len(v.Units)-1].Tier = tier
			}
		}
	}
	if len(units) > 0 {
		scale := c.w.snap.StatScale()
		row := func(key, label string, value func(catalog.Unit) (int64, bool), scaleOf int32, best bool) {
			r := compareRowView{Key: key, Label: label}
			var top int64 = -1
			distinct := map[int64]bool{}
			for _, u := range units {
				if n, ok := value(u); ok {
					top = max(top, n)
					distinct[n] = true
				}
			}
			for _, u := range units {
				n, ok := value(u)
				cell := compareCellView{Value: "—"}
				if ok {
					cell.Value = c.num(n)
					cell.Best = best && len(distinct) > 1 && n == top
					if scaleOf > 0 {
						cell.Bar = strconv.FormatFloat(min(100, 100*float64(n)/float64(scaleOf)), 'f', 1, 64)
					}
				}
				r.Cells = append(r.Cells, cell)
			}
			v.Rows = append(v.Rows, r)
		}
		if p := c.s.power; p != nil {
			r := compareRowView{Key: "tier", Label: c.t("units.tier")}
			for _, u := range units {
				cell := compareCellView{Value: "—"}
				if _, tier, ok := p.rating(u.ID); ok {
					cell.Value = tier
				}
				r.Cells = append(r.Cells, cell)
			}
			v.Rows = append(v.Rows, r)
			row("power", c.t("units.power"), func(u catalog.Unit) (int64, bool) {
				s, _, ok := p.rate(u.ID)
				return int64(s), ok
			}, 100, true)
		}
		stat := func(f func(catalog.Unit) int32) func(catalog.Unit) (int64, bool) {
			return func(u catalog.Unit) (int64, bool) { return int64(f(u)), true }
		}
		row("hp", c.t("stat.hp"), stat(func(u catalog.Unit) int32 { return u.HP }), scale.HP, true)
		row("atk", c.t("stat.atk"), stat(func(u catalog.Unit) int32 { return u.ATK }), scale.ATK, true)
		row("def", c.t("stat.def"), stat(func(u catalog.Unit) int32 { return u.DEF }), scale.DEF, true)
		row("rec", c.t("stat.rec"), stat(func(u catalog.Unit) int32 { return u.REC }), scale.REC, true)
		row("total", c.t("units.total"), func(u catalog.Unit) (int64, bool) {
			return int64(u.HP) + int64(u.ATK) + int64(u.DEF) + int64(u.REC), true
		}, 0, true)
		row("cost", c.t("unit.cost"), stat(func(u catalog.Unit) int32 { return u.Cost }), 0, false)
		row("maxlv", c.t("unit.maxlv"), stat(func(u catalog.Unit) int32 { return u.MaxLevel }), 0, false)

		details := make([]catalog.UnitDetail, len(units))
		for i, u := range units {
			d, _ := c.w.snap.UnitDetail(u.ID)
			details[i] = c.names().Detail(u.ID, d)
		}
		for _, k := range []struct {
			key   string
			table catalog.SkillKind
			pick  func(catalog.UnitDetail) *catalog.Skill
		}{{"skill.leader", catalog.SkillLeader, func(d catalog.UnitDetail) *catalog.Skill { return d.Leader }},
			{"skill.bb", catalog.SkillBurst, func(d catalog.UnitDetail) *catalog.Skill { return d.Burst }},
			{"skill.sbb", catalog.SkillBurst, func(d catalog.UnitDetail) *catalog.Skill { return d.Super }},
			{"skill.ubb", catalog.SkillBurst, func(d catalog.UnitDetail) *catalog.Skill { return d.Ultimate }},
			{"skill.es", catalog.SkillExtra, func(d catalog.UnitDetail) *catalog.Skill { return d.Extra }}} {
			r := compareSkillRowView{Label: c.t(k.key)}
			any := false
			for _, d := range details {
				var sv skillView
				if sk := k.pick(d); sk != nil {
					sv = skillView{Name: sk.Name, Desc: cleanDesc(sk.Desc), DescLang: c.gameTextLang(c.names().SkillDescTranslated(k.table, sk.ID))}
					if catalog.PlaceholderName(sv.Name) {
						sv.Name = ""
					}
					any = any || sv.Name != "" || sv.Desc != ""
				}
				r.Cells = append(r.Cells, sv)
			}
			if any {
				v.Skills = append(v.Skills, r)
			}
		}
	}
	desc := c.t("compare.lead")
	if len(v.Units) > 0 {
		names := make([]string, len(v.Units))
		for i, u := range v.Units {
			names[i] = u.Name
		}
		desc = strings.Join(names, " · ")
	}
	title := c.t("compare.title")
	if notice != "" { // a unit that was not found, or a full comparison: said first
		title = notice + " · " + title
	}
	p := c.page("units", title, desc, q.values())
	p.Data = v
	return built{name: "compare", page: p, status: http.StatusOK}
}

// serveCompare serves the comparison; a search to add redirects to the canonical address
// (303), or renders the page with a notice when nothing matches or the comparison is full.
func (s *Site) serveCompare(w http.ResponseWriter, r *http.Request, c *pageCtx) (handled bool, q compareQuery, notice string) {
	q = parseCompareQuery(r.URL.Query(), c.w.snap)
	if q.Add == "" {
		return false, q, ""
	}
	switch {
	case len(q.IDs) >= maxCompare:
		return false, q, c.t("compare.full")
	default:
		id := c.resolveAdd(q)
		if id == 0 {
			return false, q, c.t("compare.notfound", q.Add)
		}
		// The target is always a path of the site: /units/compare followed by the validated
		// ids and the language (never a received address).
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Location", c.compareHref(append(slices.Clone(q.IDs), id)))
		w.WriteHeader(http.StatusSeeOther)
		return true, q, ""
	}
}
