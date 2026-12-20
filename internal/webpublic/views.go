package webpublic

// Parts shared by the pages: unit thumbnail, segmented gauge, unit row. Each has
// its template in templates/_parts.html.

import (
	"html/template"
	"strconv"

	"bfserver/internal/catalog"
)

// thumbView is the thumbnail of a unit: the game image if the content has it, otherwise a
// medallion in the element's tint.
type thumbView struct {
	Has  bool
	Src  string
	El   string
	Size int
	Lazy bool
}

func (c *pageCtx) thumb(id int32, el string, lazy bool) thumbView {
	v := thumbView{El: elClass(el), Size: thumbSize, Lazy: lazy}
	if c.s.images.hasThumb(id, c.now) {
		v.Has, v.Src = true, thumbSrc(id)
	}
	return v
}

// The gate scene and the gate card: gatecard.go.

// flagView is the label of a gate card.
type flagView struct {
	Icon  string
	Text  string
	Class string // "", gate-flag-next, gate-flag-next gate-flag-closed
}

type priceView struct {
	Icon string
	Text string
}

// gateHref returns the page of a gate.
func (c *pageCtx) gateHref(id int32) string { return c.href("/gates/" + strconv.Itoa(int(id))) }

// unitHref returns the page of a unit.
func (c *pageCtx) unitHref(id int32) string { return c.href("/units/" + strconv.Itoa(int(id))) }

// price returns the price of a summon.
func (c *pageCtx) price(g catalog.Gate) priceView {
	switch {
	case g.Gems > 0:
		return priceView{Icon: "gem", Text: c.t("gate.gems", c.num(g.Gems))}
	case g.Honor > 0:
		return priceView{Icon: "users", Text: c.t("gate.honor", c.num(g.Honor))}
	}
	return priceView{Icon: "key-round", Text: c.t("gate.price.ticket")}
}

// stateFlag returns the label that gives the state of a gate in a list.
func (c *pageCtx) stateFlag(st catalog.GateState) *flagView {
	switch {
	case st.Closed:
		return &flagView{Icon: "lock", Text: c.t("gate.state.closed"), Class: "gate-flag-next gate-flag-closed"}
	case st.Featured:
		return &flagView{Icon: "star", Text: c.t("gate.featured")}
	case st.Rotating && st.Next > 0:
		return &flagView{Icon: "calendar-days", Text: c.t("gate.back", c.shortDay(st.Next)), Class: "gate-flag-next"}
	case st.Rotating:
		return &flagView{Icon: "hourglass", Text: c.t("gate.state.rotation"), Class: "gate-flag-next"}
	}
	return nil
}

// segView and legendView are one part of the segmented gauge and its legend line.
type segView struct {
	Class string
	X     string
	W     string
}

type legendView struct {
	Class string
	Label template.HTML
	Value string
	Units string
}

// splitView is the breakdown of a gate by rarity: a single segmented gauge, the legend carries
// the values.
type splitView struct {
	Segs   []segView
	Legend []legendView
}

// splitWidths returns the place of each part of a segmented gauge 1000 wide, for parts in
// percent: the x position and the width of each, to one decimal.
func splitWidths(percents []float64) (xs, ws []string) {
	const total, gap, minW = 1000.0, 4.0, 3.0
	if len(percents) == 0 {
		return nil, nil
	}
	usable := total - gap*float64(len(percents)-1)
	widths := make([]float64, len(percents))
	var small, large float64
	for i, pct := range percents {
		widths[i] = usable * pct / 100
		if widths[i] < minW {
			widths[i] = minW
			small += minW
		} else {
			large += widths[i]
		}
	}
	// Parts that are too thin keep a visible width, taken from the others.
	scale := 1.0
	if large > 0 && small+large > usable {
		scale = (usable - small) / large
	}
	x := 0.0
	for _, w := range widths {
		if w > minW {
			w *= scale
		}
		xs = append(xs, strconv.FormatFloat(x, 'f', 1, 64))
		ws = append(ws, strconv.FormatFloat(w, 'f', 1, 64))
		x += w + gap
	}
	return xs, ws
}

func (c *pageCtx) rateSplit(by []catalog.RarityShare) splitView {
	var v splitView
	percents := make([]float64, len(by))
	for i, sh := range by {
		percents[i] = sh.Percent
	}
	xs, ws := splitWidths(percents)
	for i, sh := range by {
		class := shareClass(sh.Rarity)
		v.Segs = append(v.Segs, segView{Class: class, X: xs[i], W: ws[i]})
		v.Legend = append(v.Legend, legendView{Class: class, Label: c.rarity(sh.Rarity), Value: c.pctHead(sh.Percent),
			Units: c.count(sh.Units, "gate.unit1", "gate.units")})
	}
	return v
}

// unitRowView is a unit in a list (gate pool, picker).
type unitRowView struct {
	Thumb  thumbView
	Name   string
	Href   string // "": unit missing from unit_mst, without a unit page
	Sub    template.HTML
	Chance string
}

// unitRow returns the row of unit id (name: its name in the list, in English; the page
// language replaces it if there is a text).
func (c *pageCtx) unitRow(id int32, name, el, chance string) unitRowView {
	v := unitRowView{Thumb: c.thumb(id, el, true), Name: c.names().Unit(id, name), Sub: c.elLabel(el), Chance: chance}
	if u, ok := c.w.snap.Unit(id); ok && !catalog.PlaceholderName(u.Name) {
		v.Href = c.unitHref(id)
	}
	if catalog.PlaceholderName(v.Name) {
		v.Name = c.unitName(id)
	}
	return v
}

// unitName returns the name of a unit to show: the one from unit_mst, "#<id>" if it is missing
// or is only a translation key; in the page language if there is a text (batch B4).
func (c *pageCtx) unitName(id int32) string {
	if u, ok := c.w.snap.Unit(id); ok && !catalog.PlaceholderName(u.Name) {
		return c.names().Unit(id, u.Name)
	}
	return "#" + strconv.Itoa(int(id))
}

// crumb is an element of the breadcrumb trail (empty Href: the current page).
type crumb struct {
	Label string
	Href  string
}

// anchorView is a navigation link within the page.
type anchorView struct {
	Href  string
	Icon  string
	Label string
}

// resetView is a server clock (rollover, cycle, season).
type resetView struct {
	Title string
	Name  string // what is running (season "November 2026", cycle 12); empty for a rollover
	Left  template.HTML
	When  template.HTML
	What  string
}

func (c *pageCtx) reset(title string, at int64, what string) resetView {
	return resetView{Title: title, Left: c.countdown(at), When: c.when(at), What: what}
}
