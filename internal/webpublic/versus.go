package webpublic

// Gates as versus columns: leaning columns edged in gold, each tinted by the element
// of its featured unit (the best-rarity unit of the pool that has an artwork), and the sealed
// row of next week's gates. Reusable parts ("p-versus" and "p-sealed" in _versus.html, style in
// public-gates.css): the home page shows them, /gates can too.

import (
	"html/template"
	"sort"
	"strconv"
	"strings"

	"bfserver/internal/catalog"
)

// versusView is a column.
type versusView struct {
	Title    string
	Href     string
	Tint     string  // "tint-fire"; "": no element
	Art      *artPic // the featured unit's artwork; nil: none (the circle alone)
	unit     int32   // the featured unit (warm-up of its artwork)
	Rarity   template.HTML
	Rate     string // "100%", "44.4%": the chance of the best rarity for one summon
	RatePer  string // what the share is: "per summon"
	Note     string // "4 units"
	Price    priceView
	Gems     bool
	Pool     []thumbView
	More     string // "+3"
	Featured bool
	// Eager: the artwork is loaded at once (the first row opens the page, on /gates), first
	// with Priority (the first column); otherwise lazily.
	Eager, Priority bool
}

// versusRowView is a row of columns.
type versusRowView struct {
	Label string // accessible name of the list ("": none, a row after the first)
	Count string // "n-1" to "n-3": wider columns when there are fewer
	Cols  []versusView
}

// maxVersus and versusPool: columns on the home page, pool thumbnails of a column.
const (
	maxVersus  = 3
	versusPool = 5
)

// versus returns the column of gate g.
func (c *pageCtx) versus(g catalog.Gate, featured bool) versusView {
	v := versusView{Title: g.Title, Href: c.gateHref(g.ID), Price: c.price(g), Gems: g.Gems > 0, Featured: featured,
		Note: c.count(len(g.Pool), "gate.unit1", "gate.units")}
	if len(g.ByRarity) > 0 {
		v.Rarity, v.Rate, v.RatePer = c.rarity(g.ByRarity[0].Rarity), c.pctHead(g.ByRarity[0].Percent), c.t("gate.rate.per")
	}
	f := c.featured(g, &placeVersus)
	v.Tint, v.Art, v.unit = f.Tint, f.Art, f.ID
	shown := 0
	for _, p := range g.Pool {
		if shown == versusPool {
			break
		}
		if c.s.images.hasThumb(p.UnitID, c.now) {
			v.Pool = append(v.Pool, thumbView{Has: true, Src: thumbSrc(p.UnitID), Size: thumbSize, Lazy: true})
			shown++
		}
	}
	if more := len(g.Pool) - shown; more > 0 && shown > 0 {
		v.More = "+" + c.num(more)
	}
	return v
}

// homeVersus returns the featured gates of the week as columns; without any, the gates open
// every day (rail), the game's priority first.
func (c *pageCtx) homeVersus() (row versusRowView, featured bool) {
	states := c.w.gateStates()
	row.Label = c.t("versus.label")
	gates := c.featuredGates()
	for _, g := range gates[:min(len(gates), maxVersus)] {
		row.Cols = append(row.Cols, c.versus(g, true))
	}
	featured = len(row.Cols) > 0
	if !featured {
		var open []catalog.Gate
		for _, g := range c.w.snap.Gates() {
			if st, ok := states[g.ID]; ok && st.Visible() && st.Open && !st.Featured && !st.Rotating {
				open = append(open, g)
			}
		}
		sort.SliceStable(open, func(a, b int) bool {
			if open[a].Priority != open[b].Priority {
				return open[a].Priority > open[b].Priority
			}
			return open[a].ID < open[b].ID
		})
		for i, g := range open {
			if i == maxVersus {
				break
			}
			row.Cols = append(row.Cols, c.versus(g, false))
		}
	}
	row.Count = "n-" + strconv.Itoa(max(1, len(row.Cols)))
	return row, featured
}

// versusRows returns gates as rows of columns, three at most per row (/week and
// /gates show every featured gate); only the first row names the list.
func (c *pageCtx) versusRows(gates []catalog.Gate, featured bool) []versusRowView {
	var rows []versusRowView
	for i := 0; i < len(gates); i += maxVersus {
		row := versusRowView{}
		if i == 0 {
			row.Label = c.t("versus.label")
		}
		for _, g := range gates[i:min(i+maxVersus, len(gates))] {
			row.Cols = append(row.Cols, c.versus(g, featured))
		}
		row.Count = "n-" + strconv.Itoa(len(row.Cols))
		rows = append(rows, row)
	}
	return rows
}

// featuredGates returns the featured gates of the week that the game shows, in the week's
// order.
func (c *pageCtx) featuredGates() []catalog.Gate {
	states := c.w.gateStates()
	var out []catalog.Gate
	for _, ref := range c.w.moment.Featured {
		if g, ok := c.w.snap.Gate(ref.ID); ok && states[g.ID].Visible() {
			out = append(out, g)
		}
	}
	return out
}

// sealedView is next week's gates, still sealed.
type sealedView struct {
	From  string // "Sealed until Mon 21 Dec"
	Names string
	Text  string
	Href  string
	Link  string // "": no link (on /week, where the section follows)
	Doors []int  // one door per gate (three at most)
}

// sealed returns next week's gates, nil when the calendar has none. withEvent: the text also
// names next week's event; withLink: the row links to next week on /week (false on /week
// itself, where the section follows and names the event in its lead).
func (c *pageCtx) sealed(withEvent, withLink bool) *sealedView {
	m := c.w.moment
	if len(m.Next) == 0 {
		return nil
	}
	v := &sealedView{From: c.t("versus.sealed", c.shortDay(m.Ends)), Href: c.href("/week#next")}
	if withLink {
		v.Link = c.t("home.week.nextlabel")
	}
	var names []string
	for i, g := range m.Next {
		names = append(names, g.Title)
		if i < 3 {
			v.Doors = append(v.Doors, i)
		}
	}
	v.Names = strings.Join(names, ", ")
	if g, ok := c.w.snap.Gate(m.Next[0].ID); ok && len(g.Pool) > 0 {
		var who []string
		for _, p := range g.Pool {
			if len(who) == 3 {
				break
			}
			who = append(who, c.poolName(p))
		}
		units := c.count(len(g.Pool), "gate.unit1", "gate.units")
		if g.Gems > 0 || g.Honor > 0 {
			v.Text = c.t("versus.sealed.text", units, strings.Join(who, ", "), c.price(g).Text)
		} else { // a ticket gate: no price to say
			v.Text = c.t("versus.sealed.ticket", units, strings.Join(who, ", "))
		}
	}
	if e := m.NextEvent; e != nil && withEvent {
		ev := c.t("week.next.event", e.Name, e.TokenName)
		if v.Text != "" {
			v.Text += " " + ev
		} else {
			v.Text = ev
		}
	}
	return v
}
