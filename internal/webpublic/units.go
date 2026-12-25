package webpublic

// Units: the page of a unit (artwork, max stats, skills, evolution line, where to get it now:
// gates, Bazaar, mission captures, rewards). The list is in units_list.go, the comparison in
// compare.go.

import (
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"bfserver/internal/catalog"
)

// maxSources: the gates and Bazaars a unit page shows; maxCaptures: the missions where it is
// captured (the best chance first); maxRewards: the rewards.
const (
	maxSources  = 12
	maxCaptures = 6
	maxRewards  = 6
)

// obtainable returns what a mission lets you capture today and what a reward gives (the
// catalog index, seen at the world's instant), computed once per world.
func (w *world) obtainable() catalog.Availability {
	w.obtainOnce.Do(func() { w.obtain = w.snap.Availability(w.at) })
	return w.obtain
}

// bazaarUnits returns the units of the Bazaar of the week's event.
func (w *world) bazaarUnits() map[int32]bool {
	w.bazaarOnce.Do(func() {
		w.bazaar = map[int32]bool{}
		if e := w.moment.Event; e != nil {
			for _, o := range w.snap.BazaarOffers(e.Token) {
				if o.RewardType == 6 {
					w.bazaar[o.Target] = true
				}
			}
		}
	})
	return w.bazaar
}

type statView struct {
	Key   string
	Label string
	Num   string
	Value string // 0 to 100: the share of the scale
}

type skillView struct {
	Key  string // leader, bb, sbb, ubb, es: the plate's accent
	Kind string
	Name string
	Desc string
	// DescLang: "en" when the description is the catalog's English in a page of another
	// language (its lang attribute); "": in the page language.
	DescLang string
}

// gameTextLang returns the lang attribute of a game text: "" when it is in the page language
// (an English page, or a translated text), "en" when the catalog's English stands in for a
// missing translation.
func (c *pageCtx) gameTextLang(translated bool) string {
	if c.lang == "en" || translated {
		return ""
	}
	return "en"
}

type evoView struct {
	Thumb   thumbView
	Name    string
	Rarity  template.HTML
	Href    string
	Current bool
}

type sourceView struct {
	Thumb thumbView
	Title string
	Href  string // "": nothing to open (a mission, a reward)
	Form  template.HTML
	Value string
}

type artView struct {
	Src string
	Alt string
	W   int
	H   int
}

// powerView is the power rating of a unit (power.go): the rating out of 100 and the tier, two
// key figures of the hero; Source and SourceURL: the source cited under the figures
// (Config.PowerSource, Config.PowerSourceURL), empty: no source line.
type powerView struct {
	Score     string
	Tier      string
	Source    string
	SourceURL string
}

type unitView struct {
	Lang   string
	Crumbs []crumb
	Light  string
	Tint   string // tint-<element>: the element colour of the hero's halo
	Art    *artView
	// AltArt: the alternate artwork (nil: none, or no ordinary artwork to switch from);
	// AltWays: how a player unlocks it now; AltNone: it has one, nothing sells or pays it.
	AltArt    *artView
	AltWays   []sourceView
	AltNone   bool
	Battle    *battleView // animated battle sprite; nil: the unit page shows none
	Eyebrow   string
	Name      string
	Stars     template.HTML
	Rarity    template.HTML
	Element   template.HTML
	Cost      string
	MaxLevel  string
	Power     *powerView // nil: no file, or unit missing from the file
	Stats     []statView
	StatsHint string
	WhereLead string
	Sources   []sourceView // gates and Bazaar
	More      string
	// Captures: the missions where it is captured; Rewards: the rewards that give it.
	Captures    []sourceView
	CaptureMore string
	Rewards     []sourceView
	RewardMore  string
	Skills      []skillView
	EvoTitle    string
	Evo         []evoView
	Lore        string
	LoreLang    string // "en": the lore is untranslated in a page of another language
	// Cross links (batch 132): compare the unit, compare its evolution line, the list filtered
	// on its rarity and element, and on its tier (empty without a rating).
	Compare    string
	CompareEvo string
	Similar    string
	TierHref   string
	TierName   string
	// CalHref: the calendar with the first rotating gate that has the unit marked (CalGate:
	// its name); empty: no rotating gate.
	CalHref string
	CalGate string
}

// altArtWays returns how a player unlocks the unit's alternate artwork now: the Merit Shop
// offers on sale, then the achievements that pay it (catalog.AltArtOffers).
func (c *pageCtx) altArtWays(id int32, el string) []sourceView {
	thumb := thumbView{El: elClass(el), Size: thumbSize, Lazy: true}
	if c.s.images.info(altThumbRel(id), false, c.now).ok {
		thumb.Has, thumb.Src = true, altThumbSrc(id)
	} else {
		thumb = c.thumb(id, el, true)
	}
	note := template.HTML(esc(c.t("unit.altart.form")))
	var out []sourceView
	for _, o := range c.w.snap.AltArtOffers(id, c.now.Unix()) {
		v := sourceView{Thumb: thumb, Form: note}
		if o.Kind == catalog.AltArtMerit {
			v.Title, v.Value = c.t("unit.altart.merit"), c.t("unit.altart.price", c.num(o.Price))
		} else {
			v.Title, v.Value = c.frText(o.Title), c.t("unit.altart.achievement")
		}
		out = append(out, v)
	}
	return out
}

// sourceOf returns a way to obtain the unit, in plain words.
func (c *pageCtx) sourceOf(src catalog.UnitSource, self int32) sourceView {
	form, _ := c.w.snap.Unit(src.Unit)
	v := sourceView{Thumb: c.thumb(src.Unit, form.Element, true), Title: src.Title}
	var state string
	if src.Kind == "gate" {
		v.Href, v.Value = c.gateHref(src.Gate), c.pct2(src.Percent)
		st := src.State
		switch {
		case st.Closed:
			state = c.t("unit.src.closed")
		case st.Featured:
			state = c.t("unit.src.featured", c.shortDay(st.Until))
		case st.Open:
			state = c.t("unit.src.always")
		case st.Rotating && st.Next > 0:
			state = c.t("unit.src.back", c.shortDay(st.Next))
		case st.Rotating:
			state = c.t("unit.src.rotation")
		default:
			state = c.t("unit.src.ticket")
		}
	} else {
		v.Title = c.t("unit.src.bazaar", src.Title)
		v.Value = c.t("unit.src.price", c.num(src.Price), c.names().Token(src.Token, c.w.snap.TokenName(src.Token)))
		switch {
		case src.Permanent:
			state = c.t("unit.src.always")
		case src.Featured:
			v.Href, state = c.href("/week#event"), c.t("unit.src.open")
		case src.Next > 0:
			v.Href, state = c.href("/calendar"), c.t("unit.src.back", c.shortDay(src.Next))
		default:
			v.Href, state = c.href("/calendar"), c.t("unit.src.rotation")
		}
		if src.Limit > 0 {
			state += dot + c.t("unit.src.limit", c.num(src.Limit))
		}
	}
	c.formLine(&v, src, self, form.Rarity, state)
	return v
}

// formLine sets the line under the title of a source: the form obtained when it is not the
// unit itself ("as Vargas 5★"), then the state.
func (c *pageCtx) formLine(v *sourceView, src catalog.UnitSource, self, rarity int32, state string) {
	if src.Unit != self {
		// The rarity and the dot after it stay together: a line may break after the rarity's
		// hidden name, never before the dot.
		v.Form = template.HTML(esc(c.t("unit.as", c.unitName(src.Unit)))+` <span class="nowrap">`) + c.rarity(rarity) +
			template.HTML("\u00a0·</span> "+esc(state))
	} else {
		v.Form = template.HTML(esc(state))
	}
}

// missionLine returns where a mission is and what it costs: "Mistral · Cave of Flames · 3
// energy", the Vortex and its day in plain words.
func (c *pageCtx) missionLine(src catalog.UnitSource) string {
	parts := []string{}
	switch {
	case src.Vortex && src.Keyed:
		parts = append(parts, c.t("unit.src.vortex.key"))
	case src.Vortex && src.OffDay:
		parts = append(parts, c.t("unit.src.vortex.off"))
	case src.Vortex:
		parts = append(parts, c.t("unit.src.vortex.today"))
	}
	if place := c.place(src.Mission, src.Place); place != "" {
		parts = append(parts, place)
	}
	if src.Energy > 0 {
		parts = append(parts, c.t("unit.src.energy", c.num(src.Energy)))
	}
	return strings.Join(parts, dot)
}

// captureOf returns a mission where the unit is captured, and the chance per encounter.
func (c *pageCtx) captureOf(src catalog.UnitSource, self int32) sourceView {
	form, _ := c.w.snap.Unit(src.Unit)
	v := sourceView{Thumb: c.thumb(src.Unit, form.Element, true), Title: c.names().Mission(src.Mission, src.Title),
		Value: percent(c.lang, src.Percent, 0)}
	if v.Title == "" {
		v.Title = "#" + strconv.Itoa(int(src.Mission))
	}
	v.Href = c.missionHref(src.Mission) // batch 132b
	line := c.missionLine(src)
	if src.First {
		if line != "" {
			line = dot + line
		}
		line = c.firstCapture(src.After) + line
	}
	c.formLine(&v, src, self, form.Rarity, line)
	return v
}

// firstCapture says that a capture is certain until the player's first clear, and the chance
// afterwards.
func (c *pageCtx) firstCapture(after float64) string {
	if after <= 0 {
		return c.t("unit.src.first")
	}
	return c.t("unit.src.first.then", percent(c.lang, after, 0))
}

// rewardOf returns a reward that gives the unit, and how many.
func (c *pageCtx) rewardOf(src catalog.UnitSource, self int32) sourceView {
	form, _ := c.w.snap.Unit(src.Unit)
	v := sourceView{Thumb: c.thumb(src.Unit, form.Element, true), Value: "×" + c.num(max(src.Count, 1))}
	var state string
	switch src.Reward {
	case catalog.RewardFirstClear:
		v.Title = c.names().Mission(src.Mission, src.Title)
		if v.Title == "" {
			v.Title = "#" + strconv.Itoa(int(src.Mission))
		}
		v.Href = c.missionHref(src.Mission) // batch 132b
		state = c.t("unit.src.clear")
		if line := c.missionLine(src); line != "" {
			state += dot + line
		}
	case catalog.RewardLogin:
		v.Title, state = c.t("calendar.login"), c.t("unit.src.login", c.num(src.Day))
	default:
		v.Title = c.t("unit.src.points")
		if src.Milestone {
			state = c.t("unit.src.points.milestone", c.num(src.Price))
		} else {
			state = c.t("unit.src.points.cost", c.num(src.Price))
		}
	}
	c.formLine(&v, src, self, form.Rarity, state)
	return v
}

func (c *pageCtx) unit(id int32) built {
	u, ok := c.w.snap.Unit(id)
	if !ok || catalog.PlaceholderName(u.Name) {
		return c.errorPage(http.StatusNotFound, "notfound")
	}
	d, _ := c.w.snap.UnitDetail(id)
	// Batch B4: the name, the skills and the description in the page language, English as a
	// per-key fallback (catalog.Names). u.Name is then used wherever the name is shown.
	u.Name = c.names().Unit(id, u.Name)
	d = c.names().Detail(id, d)
	v := unitView{Lang: c.lang, Light: "el-" + elClass(u.Element), Tint: "tint-" + elClass(u.Element), Eyebrow: c.t("unit.eyebrow", strconv.Itoa(int(u.ID))), Name: u.Name,
		Stars: c.starsRowOf(u.Rarity, true), Rarity: c.rarity(u.Rarity), Cost: c.num(u.Cost), MaxLevel: c.num(u.MaxLevel), Lore: d.Lore,
		LoreLang: c.gameTextLang(c.names().LoreTranslated(id)),
		Crumbs:   []crumb{{c.t("nav.home"), c.href("/")}, {c.t("nav.units"), c.href("/units")}, {u.Name, ""}}}
	if validElement(u.Element) {
		v.Element = template.HTML(`<span class="element element-` + u.Element + `"><span class="element-mark" aria-hidden="true"></span>` +
			esc(c.t("el."+u.Element)) + `</span>`)
	}
	if w, h, ok := c.s.images.full(id, c.now); ok {
		v.Art = &artView{Src: fullSrc(id), Alt: c.t("unit.illustration", u.Name), W: w, H: h}
	}
	if v.Art != nil && u.AltArt {
		if w, h, ok := c.s.images.altFull(id, c.now); ok {
			v.AltArt = &artView{Src: altFullSrc(id), Alt: c.t("unit.altart.img", u.Name), W: w, H: h}
		}
	}
	if u.AltArt {
		v.AltWays = c.altArtWays(id, u.Element)
		v.AltNone = len(v.AltWays) == 0
	}
	v.Battle = c.battle(id, u.Name)
	if score, tier, ok := c.s.power.rating(id); ok {
		v.Power = &powerView{Score: strconv.Itoa(score), Tier: tier,
			Source: c.s.cfg.PowerSource, SourceURL: c.s.cfg.PowerSourceURL}
		v.TierHref, v.TierName = c.hrefIn(c.lang, "/units", url.Values{"tier": {tier}}), tier
	}

	// Gauges: each stat measured at the 99th percentile of the game's units, capped.
	scale := c.w.snap.StatScale()
	for _, s := range []struct {
		key        string
		val, scale int32
	}{{"hp", u.HP, scale.HP}, {"atk", u.ATK, scale.ATK}, {"def", u.DEF, scale.DEF}, {"rec", u.REC, scale.REC}} {
		part := 0.0
		if s.scale > 0 && s.val > 0 {
			part = min(100, 100*float64(s.val)/float64(s.scale))
		}
		v.Stats = append(v.Stats, statView{Key: s.key, Label: c.t("stat." + s.key), Num: c.num(s.val), Value: strconv.FormatFloat(part, 'f', 1, 64)})
	}
	v.StatsHint = c.t("unit.stats.hint", c.num(c.w.namedUnits()))

	// Where to get it: what is available first (the catalog order); gates and Bazaar, then
	// the missions where it is captured, then the rewards.
	sources := c.w.snap.UnitSources(id, c.now)
	direct := false
	var gates, captures, rewards int
	for _, src := range sources {
		direct = direct || src.Unit == id
		switch src.Kind {
		case catalog.SourceKindCapture:
			if captures++; captures <= maxCaptures {
				v.Captures = append(v.Captures, c.captureOf(src, id))
			}
		case catalog.SourceKindReward:
			if rewards++; rewards <= maxRewards {
				v.Rewards = append(v.Rewards, c.rewardOf(src, id))
			}
		default:
			if src.Kind == catalog.SourceKindGate && src.State.Rotating && v.CalHref == "" {
				v.CalHref = c.hrefIn(c.lang, "/calendar", url.Values{"gate": {strconv.Itoa(int(src.Gate))}})
				v.CalGate = src.Title
			}
			if gates++; gates <= maxSources {
				v.Sources = append(v.Sources, c.sourceOf(src, id))
			}
		}
	}
	switch {
	case len(sources) == 0:
		v.WhereLead = c.t("unit.where.none")
	case !direct:
		v.WhereLead = c.t("unit.where.via")
	case captures+rewards > 0:
		v.WhereLead = c.t("unit.where.lead.all")
	default:
		v.WhereLead = c.t("unit.where.lead")
	}
	if gates > maxSources {
		v.More = c.t("gate.more", c.num(gates-maxSources))
	}
	if n := captures - maxCaptures; n > 0 {
		v.CaptureMore = c.count(n, "unit.capture.more1", "unit.capture.more")
	}
	if n := rewards - maxRewards; n > 0 {
		v.RewardMore = c.t("gate.more", c.num(n))
	}

	for _, s := range []struct {
		kind  string
		table catalog.SkillKind
		skill *catalog.Skill
	}{{"leader", catalog.SkillLeader, d.Leader}, {"bb", catalog.SkillBurst, d.Burst}, {"sbb", catalog.SkillBurst, d.Super},
		{"ubb", catalog.SkillBurst, d.Ultimate}, {"es", catalog.SkillExtra, d.Extra}} {
		if s.skill == nil {
			continue
		}
		sk := skillView{Key: s.kind, Kind: c.t("skill." + s.kind), Name: s.skill.Name, Desc: cleanDesc(s.skill.Desc),
			DescLang: c.gameTextLang(c.names().SkillDescTranslated(s.table, s.skill.ID))}
		if catalog.PlaceholderName(sk.Name) {
			sk.Name = ""
		}
		if sk.Name != "" || sk.Desc != "" {
			v.Skills = append(v.Skills, sk)
		}
	}
	v.Compare = c.compareHref([]int32{id})
	similar := url.Values{"rarity": {strconv.Itoa(int(u.Rarity))}}
	if validElement(u.Element) {
		similar.Set("element", u.Element)
	}
	v.Similar = c.hrefIn(c.lang, "/units", similar)
	if len(d.Chain) > 1 {
		v.EvoTitle = c.t("unit.evo.eyebrow", c.num(len(d.Chain)))
		// The evolution line compared: its last four forms at most (the strongest).
		v.CompareEvo = c.compareHref(d.Chain[max(0, len(d.Chain)-maxCompare):])
		for _, fid := range d.Chain {
			f, _ := c.w.snap.Unit(fid)
			e := evoView{Thumb: c.thumb(fid, f.Element, true), Name: c.unitName(fid), Rarity: c.rarity(f.Rarity), Current: fid == id}
			if !e.Current && !catalog.PlaceholderName(f.Name) {
				e.Href = c.unitHref(fid)
			}
			v.Evo = append(v.Evo, e)
		}
	}

	p := c.page("units", u.Name, u.Name+" · "+c.t("unit.stats")+", "+c.t("unit.skills.title")+", "+c.t("unit.where.title"), nil)
	p.Data = v
	return built{name: "unit", page: p, status: 200}
}

// cleanDesc returns the description of a skill, without the game's tags.
func cleanDesc(s string) string {
	if catalog.PlaceholderName(s) {
		return "" // translation key left as is
	}
	s = brRe.ReplaceAllString(s, " ")
	s = tagRe.ReplaceAllString(s, "")
	return strings.Join(strings.Fields(s), " ")
}
