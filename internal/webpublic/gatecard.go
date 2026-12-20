package webpublic

// A gate as a card and as a scene: the door (the game's stone door, its gold door for
// a gem gate, or a door drawn in CSS), the first units of the pool in front of it, tinted by
// the element of the gate's featured unit. Templates "p-gate-card" and "p-gate-stage" in
// _gatecard.html, style in public-gates.css.

import (
	"html/template"
	"math"
	"sort"
	"strings"

	"bfserver/internal/catalog"
)

// faceView is a figure in front of the door.
type faceView struct {
	Rank string // lead, near, far
	Src  string
}

// stageView is the scene of a gate: the door and, in front of it, the thumbnails of its first
// units. Decoration only: the page gives the names as text.
type stageView struct {
	Rare  bool // the gold door (a gem gate)
	Faces []faceView
	Size  int
	Lazy  bool
}

// castOrder is the place of each figure, the first unit in the centre.
var castOrder = map[int][]int{1: {0}, 2: {1, 0}, 3: {1, 0, 2}, 4: {3, 1, 0, 2}, 5: {3, 1, 0, 2, 4}}

func (c *pageCtx) stage(g catalog.Gate, cast int, lazy bool) stageView {
	v := stageView{Rare: g.Gems > 0, Size: thumbSize, Lazy: lazy}
	var ids []int32
	for _, p := range g.Pool {
		if len(ids) == cast {
			break
		}
		if c.s.images.hasThumb(p.UnitID, c.now) {
			ids = append(ids, p.UnitID)
		}
	}
	for _, i := range castOrder[len(ids)] {
		rank := "far"
		switch i {
		case 0:
			rank = "lead"
		case 1, 2:
			rank = "near"
		}
		v.Faces = append(v.Faces, faceView{Rank: rank, Src: thumbSrc(ids[i])})
	}
	return v
}

// featuredView is the unit a gate shows off: the best rarity of the pool that has an artwork
// (the first in pool order among equals), and the tint of its element.
type featuredView struct {
	ID   int32 // 0: no unit with an artwork
	Tint string
	Art  *artPic // nil: none
}

// featured returns the featured unit of gate g, its artwork drawn in place at (nil: the tint
// of the best rarity only, without reading the images).
func (c *pageCtx) featured(g catalog.Gate, at *artPlace) featuredView {
	// The pool's units the catalog knows, best rarity first (pool order among equals): the
	// artwork search stops at the first unit that has one, so it reads few image headers.
	units := make([]catalog.Unit, 0, len(g.Pool))
	for _, p := range g.Pool {
		if u, ok := c.w.snap.Unit(p.UnitID); ok {
			units = append(units, u)
		}
	}
	sort.SliceStable(units, func(a, b int) bool { return units[a].Rarity > units[b].Rarity })
	if at != nil {
		for _, u := range units {
			if w, h, ok := c.s.images.full(u.ID, c.now); ok {
				return featuredView{ID: u.ID, Tint: tintClass(u.Element), Art: c.artPic(u.ID, w, h, *at)}
			}
		}
	}
	// No artwork: the tint of the best-rarity unit that has an element.
	for _, u := range units {
		if t := tintClass(u.Element); t != "" {
			return featuredView{Tint: t}
		}
	}
	return featuredView{}
}

// tintClass returns the tint class of an element ("tint-fire"), "" for an unknown element.
func tintClass(el string) string {
	if validElement(el) {
		return "tint-" + el
	}
	return ""
}

// poolName returns the name of a pool unit in the page language, the catalog's name when the
// pool only has a placeholder.
func (c *pageCtx) poolName(p catalog.PoolUnit) string {
	name := c.names().Unit(p.UnitID, p.Name)
	if catalog.PlaceholderName(name) {
		name = c.unitName(p.UnitID)
	}
	return name
}

// pctHead returns the share of the best rarity as a headline figure, with one rule for every
// card and column: the fewest decimals (two at most) that keep the figure non-zero and within
// 0.05 point and a tenth of the value ("1%" for 0.998, "4.7%", "0.05%", "100%").
func (c *pageCtx) pctHead(v float64) string {
	r, d := headRound(v)
	return percent(c.lang, r, d)
}

// headRound returns v rounded for pctHead and the number of decimals to print.
func headRound(v float64) (float64, int) {
	if v <= 0 {
		return 0, 0
	}
	for d := 0; d < 2; d++ {
		p := math.Pow(10, float64(d))
		r := math.Round(v*p) / p
		if diff := math.Abs(r - v); r > 0 && diff <= 0.05 && diff <= v/10 {
			return r, d
		}
	}
	return v, 2 // percent adds decimals while the figure prints as zero
}

// gateCardView is a gate card.
type gateCardView struct {
	Featured bool
	Tint     string
	Stage    stageView
	Flag     *flagView
	Title    string
	Href     string
	Price    priceView
	Gems     bool
	Units    string
	Names    string
	More     string
	Rarity   template.HTML // the best rarity of the pool and its share
	Rate     string
	RatePer  string // what the share is: "per summon"
}

// gateCard returns the card of gate g. flag: its label (nil: none).
func (c *pageCtx) gateCard(g catalog.Gate, featured bool, flag *flagView) gateCardView {
	v := gateCardView{Featured: featured, Tint: c.featured(g, nil).Tint, Stage: c.stage(g, 3, true), Flag: flag, Title: g.Title,
		Href: c.gateHref(g.ID), Price: c.price(g), Gems: g.Gems > 0, Units: c.count(len(g.Pool), "gate.unit1", "gate.units")}
	var names []string
	for i, p := range g.Pool {
		if i == 3 {
			break
		}
		names = append(names, c.poolName(p))
	}
	v.Names = strings.Join(names, ", ")
	if more := len(g.Pool) - len(names); more > 0 && len(names) > 0 {
		v.More = c.t("gate.more", c.num(more))
	}
	if len(g.ByRarity) > 0 {
		v.Rarity, v.Rate, v.RatePer = c.rarity(g.ByRarity[0].Rarity), c.pctHead(g.ByRarity[0].Percent), c.t("gate.rate.per")
	}
	return v
}
