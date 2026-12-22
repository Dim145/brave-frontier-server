package summon

// The list of gates: the rail of this week and of the next as the players see it, then the gates
// by state, as illustrated cards or in a table to compare them.

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// Tabs of the list (?tab=).
const (
	tabShow    = "show"
	tabPlanned = "planned"
	tabOff     = "off"
	tabFix     = "fix"
)

// maxFeatured is the number of units a card shows.
const maxFeatured = 3

type gateRow struct {
	ID        uint32
	Title     string
	Name      string
	Price     string
	PriceSort int64
	Units     int
	Shares    string
	Where     string
	State     pill
	Rejected  string
}

// cardUnit is a unit of a card.
type cardUnit struct {
	Name, Thumb string
}

// gateCard is a gate of the list, illustrated.
type gateCard struct {
	ID          uint32
	Title       string
	Art         picture
	When        string
	State       string // c-state
	Fix         bool   // a point to fix
	Price       priceView
	Units       []cardUnit
	UnitsLabel  string
	More        int // units of the pool beyond those shown
	Passed      int
	Total       int
	Dots        []bool
	Missing     string
	MissingHref string
	Waiting     string // changed, new: at the next startup
	at          int64
	tab         string
}

// priceView is a price with its currency.
type priceView struct {
	Icon   string // content path; "": none
	Amount string
	Unit   string // "gems", read by screen readers
	Text   string // "5 gems"
}

type stateTab struct {
	Href, Label string
	Count       int
	Current     bool
}

type railView struct {
	Title, Note string
	Tiles       []railTile
	Missing     int
	FixHref     string
	Next        bool
}

type listView struct {
	Tabs     []tab
	CanWrite bool
	Enabled  bool
	Pending  bool
	Rails    []railView
	States   []stateTab
	Tab      string
	Table    bool
	Checked  bool // the diagnostics are there
	Cards    []gateCard
	Gates    []gateRow
	Problems []string
}

// price returns the price of a gacha_mst row, with its currency icon.
func (m *module) price(c *webadmin.Ctx, row overlay.Row) priceView {
	if row == nil {
		return priceView{Text: c.T("not on sale")}
	}
	gems, _ := strconv.ParseInt(row.Text(overlay.ColGachaGems), 10, 64)
	honor, _ := strconv.ParseInt(row.Text(overlay.ColGachaHonor), 10, 64)
	v, icon := priceView{}, ""
	switch {
	case gems > 0:
		v.Amount, v.Unit, icon = web.Number(c.Lang, gems), c.T("gems##price"), "common/gem_thum.png"
		if gems == 1 {
			v.Unit = c.T("gem##price")
		}
	case honor > 0:
		v.Amount, v.Unit, icon = web.Number(c.Lang, honor), c.T("honor points##price"), "common/friend_p_thum.png"
	default:
		return priceView{Text: c.T("no price")}
	}
	v.Text = v.Amount + " " + v.Unit
	if m.has(icon) {
		v.Icon = "/content/" + icon
	}
	return v
}

// thumb returns the address of a unit's thumbnail, "" without its file.
func (m *module) thumb(rel string) string {
	if m.has(rel) {
		return "/content/" + rel
	}
	return ""
}

// weightedOf returns the pool with the rarity of each unit (0: unknown to the server).
func (m *module) weightedOf(pool []overlay.GachaPull) []weighted {
	cat, out := m.catalog(), make([]weighted, 0, len(pool))
	for _, p := range pool {
		u, _ := cat.Unit(int32(p.UnitID))
		out = append(out, weighted{Unit: p.UnitID, Rarity: u.Rarity, Weight: uint64(p.Weight)})
	}
	return out
}

// cardUnits returns the units a card shows: the boosted ones, otherwise the rarest.
func (m *module) cardUnits(c *webadmin.Ctx, pool []overlay.GachaPull) (units []cardUnit, label string, more int) {
	in, _ := intentOf(m.weightedOf(pool))
	list := slices.DeleteFunc(slices.Clone(in.Units), func(u intentUnit) bool { return u.Boost == 1 })
	label = c.T("Featured##units")
	if len(list) == 0 {
		list, label = slices.Clone(in.Units), c.T("Rarest units")
	}
	slices.SortStableFunc(list, func(a, b intentUnit) int {
		return cmp.Or(cmp.Compare(b.Rarity, a.Rarity), cmp.Compare(b.Boost, a.Boost))
	})
	cat := m.catalog()
	for _, u := range list[:min(maxFeatured, len(list))] {
		cu, _ := cat.Unit(int32(u.Unit))
		name := cu.Name
		if name == "" {
			name = "#" + strconv.FormatUint(uint64(u.Unit), 10)
		}
		units = append(units, cardUnit{Name: name, Thumb: m.thumb(cu.Thumb())})
	}
	return units, label, len(in.Units) - len(units)
}

// nextRail returns next week's rail as the next startup would build it: the fixed tiles without
// the gates of the rotation, and next week's featured gates after their anchor tile
// (gmesummon.ApplyWeeklyRail, on the files of the overlay).
func (m *module) nextRail(c *webadmin.Ctx, gates *overlay.Gates, week int64) []railTile {
	tiles, err := m.s.SummonTable("gacha_category_mst.json")
	if err != nil {
		return nil
	}
	pool, arts := map[uint32]bool{}, map[uint32]string{}
	rot, err := m.s.SummonRotation()
	if err != nil {
		return nil
	}
	for _, e := range rot.Rotation.Pool {
		pool[e.Gate], arts[e.Gate] = true, cmp.Or(e.Art, rot.Rotation.DefaultArt)
	}
	gate := func(id uint32) railGate {
		g, ok := gates.Gate(id)
		if !ok {
			return railGate{ID: id, Title: "#" + strconv.FormatUint(uint64(id), 10)}
		}
		out := railGate{ID: id, Title: gateTitle(g), Known: true}
		if id == tutorialGate {
			out.Notes = []string{c.T("during the tutorial only")}
		}
		return out
	}
	var out []railTile
	for _, row := range tiles.Rows {
		id, _ := strconv.Atoi(row.Text(overlay.ColTileID))
		order, _ := strconv.Atoi(row.Text(overlay.ColTileOrder))
		t := railTile{ID: int32(id), Order: order, Art: m.gachaArt(row.Text(overlay.ColTileImg))}
		for _, part := range strings.Split(row.Text(overlay.ColTileGates), ",") {
			if n, ok := parseUint(part); ok && !pool[n] {
				t.Gates = append(t.Gates, gate(n))
			}
		}
		if len(t.Gates) > 0 {
			out = append(out, t)
		}
	}
	slices.SortStableFunc(out, func(a, b railTile) int { return cmp.Compare(a.Order, b.Order) })
	weeks, ok := overlay.RotationWeeks(rot.Rotation, week, 1)
	if !ok || len(weeks) == 0 {
		return out
	}
	var featured []railTile
	for i, id := range weeks[0].Gates {
		t := railTile{Featured: true, Art: m.gachaArt(arts[id]), Gates: []railGate{gate(id)}}
		if i < len(rot.Rotation.SlotTiles) {
			t.ID = rot.Rotation.SlotTiles[i]
		}
		featured = append(featured, t)
	}
	at := slices.IndexFunc(out, func(t railTile) bool { return t.ID == rot.Rotation.AfterTile }) + 1
	return slices.Insert(out, at, featured...)
}

// rail completes a rail: how many tiles lack their image, and where to choose the first one.
func rail(title, note string, tiles []railTile, p places) railView {
	v := railView{Title: title, Note: note, Tiles: tiles}
	for i := range tiles {
		t := &tiles[i]
		if t.Art != "" || len(t.Gates) == 0 {
			continue
		}
		t.Fix = p.image(t.Gates[0].ID)
		v.Missing++
		if v.FixHref == "" {
			v.FixHref = t.Fix
		}
	}
	return v
}

func (m *module) list(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	now := m.now()
	week := gme.GameWeekAt(now.Unix())
	q := r.URL.Query()
	v := listView{Tabs: m.tabs(c, "/gates"), CanWrite: c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled(), Enabled: m.s.Enabled(),
		Table: q.Get("view") == "table", Tab: tabShow}
	if t := q.Get("tab"); t == tabPlanned || t == tabOff || t == tabFix {
		v.Tab = t
	}
	if v.Enabled {
		v.Pending = anyPending(m.fileStates(r, overlay.SummonPaths()...))
	}
	gates, err := m.s.SummonGates()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	for _, p := range []string{c.Text(gates.Problem), c.Text(gates.MstIssue)} {
		if p != "" {
			v.Problems = append(v.Problems, p)
		}
	}
	if tiles, err := m.s.SummonTable("gacha_category_mst.json"); err == nil && !tiles.Problem.IsZero() {
		v.Problems = append(v.Problems, c.Text(tiles.Problem))
	}
	at := m.places()
	switches := gme.GameWeekStart(week + 1)
	v.Rails = []railView{
		rail(c.T("This week"), c.T("until %s##instant", dayTime(c.Lang, switches)), m.liveRail(c.Lang, now), at),
		rail(c.T("Next week"), c.T("from %s##instant", dayTime(c.Lang, switches)), m.nextRail(c, gates, week+1), at)}
	v.Rails[1].Next = true

	var checks map[int32]diag.GateCheck
	if m.cfg.Diag != nil {
		if checks, err = m.cfg.Diag.GateChecks(r.Context(), now); err != nil {
			m.log.Warn("gates: checklists unavailable", "request", c.RequestID, "error", err)
		}
	}
	v.Checked = checks != nil
	windows, arts := m.closedWindows(now), m.pictures(r.Context())
	for i := range v.Rails {
		for j := range v.Rails[i].Tiles {
			if t := &v.Rails[i].Tiles[j]; t.Art == "" && len(t.Gates) > 0 {
				t.Instead = pictureOf(arts[int32(t.Gates[0].ID)])
			}
		}
	}
	count := map[string]int{}
	for _, g := range gates.List {
		if v.Table {
			v.Gates = append(v.Gates, m.gateRow(c, g, at))
		}
		card := m.card(c, g, checks, windows, at, now)
		card.Art = pictureOf(arts[int32(g.ID)])
		count[card.tab]++
		if card.Fix {
			count[tabFix]++
		}
		if !v.Table && (card.tab == v.Tab || (v.Tab == tabFix && card.Fix)) {
			v.Cards = append(v.Cards, card)
		}
	}
	slices.SortStableFunc(v.Cards, func(a, b gateCard) int {
		if v.Tab == tabShow { // the week's gates before the permanent ones
			return cmp.Compare(b.at, a.at)
		}
		return cmp.Compare(a.at, b.at)
	})
	for _, t := range []stateTab{{Href: "/gates#gates", Label: c.T("In the shop window"), Count: count[tabShow], Current: v.Tab == tabShow},
		{Href: "/gates?tab=planned#gates", Label: c.T("Planned"), Count: count[tabPlanned], Current: v.Tab == tabPlanned},
		{Href: "/gates?tab=off#gates", Label: c.T("Off the rail"), Count: count[tabOff], Current: v.Tab == tabOff},
		{Href: "/gates?tab=fix#gates", Label: c.T("With a problem"), Count: count[tabFix], Current: v.Tab == tabFix}} {
		t.Current = t.Current && !v.Table
		v.States = append(v.States, t)
	}

	p := m.page(r, c, c.T("Gates"))
	p.Lead = c.T("What players find when they open the summon screen, this week and the next.")
	switch {
	case v.Rails[0].Missing > 0:
		webadmin.Guide(p, c.T("A tile of this week has no image: players do not see that gate. Choose one first."), web.MoodWorried)
	case v.Rails[1].Missing > 0:
		webadmin.Guide(p, c.T("Next week, a tile has no image. Without it, players will not see the gate."), web.MoodWorried)
	case count[tabFix] > 0:
		webadmin.Guide(p, c.T("The two weeks have their tiles. Some gates still have a point to fix: see \"With a problem\"."), web.MoodNeutral)
	default:
		webadmin.Guide(p, c.T("The two weeks are ready, every tile has its image."), web.MoodHappy)
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "list", p)
}

// card returns the card of a gate.
func (m *module) card(c *webadmin.Ctx, g overlay.SummonGate, checks map[int32]diag.GateCheck, windows map[uint32]int64, at places, now time.Time) gateCard {
	out := gateCard{ID: g.ID, Title: gateTitle(g), Price: m.price(c, g.Row), tab: tabOff, State: web.StateDraft}
	out.Units, out.UnitsLabel, out.More = m.cardUnits(c, g.Record.Pool)
	if st := gateState(c.Lang, g); st.Kind == "pending" {
		out.Waiting = st.Text
	}
	ck, ok := checks[int32(g.ID)]
	if !ok {
		return out
	}
	show := m.showing(c, ck, windows, now)
	out.tab, out.State, out.When, out.at = show.Tab, show.State, show.When, show.At
	bad := problems(ck)
	out.Fix = len(bad) > 0
	out.Passed, out.Total = ck.Passed, ck.Total
	for _, x := range ck.Checks {
		out.Dots = append(out.Dots, x.State == diag.CheckOK)
	}
	if out.Fix && (out.State == web.StateDraft || out.State == web.StateScheduled) {
		out.State = web.StateFix
	}
	// Without a point to fix, the last one open: the place on the rail explains a missing image.
	for _, x := range slices.Backward(ck.Checks) {
		if x.State != diag.CheckOK && len(bad) == 0 {
			bad = append(bad, x)
		}
	}
	if len(bad) > 0 {
		out.Missing, out.MissingHref = missing(c, bad[0]), checkFix(g.ID, at, bad[0])
	}
	return out
}

// gateRow returns the line of a gate in the table.
func (m *module) gateRow(c *webadmin.Ctx, g overlay.SummonGate, at places) gateRow {
	row := gateRow{ID: g.ID, Title: gateTitle(g), Units: len(g.Record.Pool), Rejected: g.Rejected, State: gateState(c.Lang, g)}
	if g.Row != nil {
		row.Name = g.Row.Text(overlay.ColGachaName)
	}
	row.Price, row.PriceSort = priceOf(c.Lang, g.Row)
	row.Shares = sharesText(c.Lang, m.catalog().PoolRates(pullsOf(g.Record.Pool)).ByRarity)
	var where []string
	if ts := at.gates[g.ID]; ts != "" {
		where = append(where, c.T("tile %s", ts))
	}
	if _, ok := at.rotation[g.ID]; ok {
		where = append(where, c.T("rotation"))
	}
	row.Where = strings.Join(where, " · ")
	return row
}
