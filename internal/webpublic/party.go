package webpublic

// The party of the home page's battle hero: up to six units in formation, each with
// its idle battle sprite, a plate in the HUD and its Brave Burst, played in CSS when its plate
// is chosen. The editable setting home.party lists the units (value of the site's default
// language); a unit is kept only if the catalog names it, its idle sprite can be composed and
// it has a Brave Burst. Fewer than minParty units: no party, the hero shows without it.

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"bfserver/internal/catalog"
	"bfserver/internal/web"
)

const (
	keyParty = "home.party"
	minParty = 3
	// shortName: a name longer than this is cut to its last word on a plate.
	shortName = 12
)

// parseParty returns the unit ids of a party setting, with the admin's rule (web.SplitUnitList):
// each kept once, web.MaxParty at most; anything else is ignored.
func parseParty(s string) []int32 {
	var out []int32
	seen := map[int32]bool{}
	for _, tok := range web.SplitUnitList(s) {
		id, ok := web.UnitID(tok)
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
		if len(out) == web.MaxParty {
			break
		}
	}
	return out
}

// partySetting returns the ids of the setting home.party: the value of the site's default
// language, the default party when the key is unknown.
func (s *Site) partySetting(w *world) []int32 {
	stored := w.texts.stored[keyParty]
	if t, ok := stored[s.cfg.Lang]; ok {
		return parseParty(t.Body)
	}
	if s.cfg.DefaultText != nil {
		if _, body, ok := s.cfg.DefaultText(keyParty, s.cfg.Lang); ok {
			return parseParty(body)
		}
	}
	return parseParty(web.DefaultParty)
}

// partyIDs returns the units of the party that can be shown: named in the catalog, with an idle
// sprite and a Brave Burst. Empty when fewer than minParty remain.
func (s *Site) partyIDs(w *world) []int32 {
	var out []int32
	for _, id := range s.partySetting(w) {
		u, ok := w.snap.Unit(id)
		if !ok || catalog.PlaceholderName(u.Name) {
			continue
		}
		if d, ok := w.snap.UnitDetail(id); !ok || d.Burst == nil {
			continue
		}
		if !s.battles.info(id, w.at).ok {
			continue
		}
		out = append(out, id)
	}
	if len(out) < minParty {
		return nil
	}
	return out
}

// plateName returns the name on a HUD plate: the part before a comma ("Vargas, Fire God"),
// otherwise the whole name, cut to its last word when it is long ("Ignis Halcyon Vargas").
func plateName(name string) string {
	if i := strings.IndexByte(name, ','); i > 0 {
		name = strings.TrimSpace(name[:i])
	}
	if utf8.RuneCountInString(name) <= shortName {
		return name
	}
	words := strings.Fields(name)
	return words[len(words)-1]
}

// hitsRe reads the hit count that opens a Brave Burst description ("15 combo Fire attack").
var hitsRe = regexp.MustCompile(`(?i)^(\d{1,3})\s*-?\s*(?:combo|hits?\b)`)

// burstHits returns the hit count of a Brave Burst read from its description, 0 if unknown.
func burstHits(desc string) int {
	m := hitsRe.FindStringSubmatch(strings.TrimSpace(desc))
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// spriteRef is a sprite image and its canvas size.
type spriteRef struct {
	Src  string
	W, H int
}

// partyUnitView is a unit of the party.
type partyUnitView struct {
	N      int // 1 to 6: the slot, the radio, the layers of its Brave Burst
	ID     int32
	Name   string
	Short  string
	Tint   string // "tint-fire", "" without element
	HP     string
	Zoom   string // integer zoom class of the sprites
	Idle   spriteRef
	Still  string
	Atk    *spriteRef // nil: no attack sequence (the idle strikes)
	Full   *artPic    // the artwork of the cut-in; nil: none
	Thumb  thumbView
	BB     string
	BBDesc string
	// DescLang: "en" when the description is the catalog's English in a page of another language.
	DescLang string
	Hits     string // "15 hits"; "": unknown
	Href     string
	Launch   string // accessible name of the plate
	Page     string // "Vargas's page"
}

// partyView is the party of the battle hero.
type partyView struct {
	Units []partyUnitView
}

// spriteZoom returns the zoom class of a party sprite: twice the canvas on a large screen
// for an ordinary unit, once for a very large canvas (the CSS halves both on a phone).
func spriteZoom(w, h int) string {
	if max(w, h) > 260 {
		return "pz-1"
	}
	return "pz-2"
}

// party returns the party of the hero, nil without enough units. partyIDs has kept only the
// units with a name, an idle sprite and a Brave Burst.
func (c *pageCtx) party() *partyView {
	ids := c.s.partyIDs(c.w)
	if len(ids) == 0 {
		return nil
	}
	v := &partyView{}
	for _, id := range ids {
		info := c.s.battles.info(id, c.now)
		if !info.ok { // the composition failed since partyIDs looked
			continue
		}
		u, _ := c.w.snap.Unit(id)
		d, _ := c.w.snap.UnitDetail(id)
		d = c.names().Detail(id, d)
		name := c.names().Unit(id, u.Name)
		idle := info.layout[seqIdle]
		p := partyUnitView{N: len(v.Units) + 1, ID: id, Name: name, Short: plateName(name), HP: c.num(u.HP), Zoom: spriteZoom(idle.W, idle.H),
			Idle: spriteRef{Src: battleSrc(id, seqIdle), W: idle.W, H: idle.H}, Still: battleStillSrc(id),
			Thumb: c.thumb(id, u.Element, false), Tint: tintClass(u.Element), BB: d.Burst.Name, BBDesc: cleanDesc(d.Burst.Desc), Href: c.unitHref(id)}
		if p.BB == "" {
			p.BB = c.t("home.party.bb")
		}
		p.DescLang = c.gameTextLang(c.names().SkillDescTranslated(catalog.SkillBurst, d.Burst.ID))
		if info.cgs[seqAtk] != "" {
			a := info.layout[seqAtk]
			p.Atk = &spriteRef{Src: battleSrc(id, seqAtk), W: a.W, H: a.H}
		}
		if w, h, ok := c.s.images.full(id, c.now); ok {
			p.Full = c.artPic(id, w, h, placeCutIn)
		}
		if n := burstHits(p.BBDesc); n > 0 {
			p.Hits = c.num(n)
		}
		p.Launch = c.t("home.party.launch", name, p.BB)
		p.Page = c.t("home.party.page", name)
		v.Units = append(v.Units, p)
	}
	if len(v.Units) < minParty {
		return nil
	}
	return v
}
