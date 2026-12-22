package summon

// The pool of a gate by intentions (intent.go): featured units with a boost, a share per rarity,
// units added several at a time, a simulation of ten summons. The whole form travels with each
// button, so that it works without script; saving turns the intentions into weights and goes
// through the write of the weights editor (handleEdit).

import (
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

const (
	drawCount = 10 // summons of the simulation
	maxFound  = 30 // units offered at a time
	// maxListed is the number of units of the pool listed to be ticked: beyond, the page would weigh
	// more than its budget. The weights list them all.
	maxListed = 200
)

var elementKeys = []string{"fire", "water", "earth", "thunder", "light", "dark"}

// guidedForm is the state of the form.
type guidedForm struct {
	In   intent
	Text map[int32]string // the shares as typed
	Fit  fit
	// Sent: the form was sent; otherwise it was read from the weights.
	Sent bool
	// The search of units to add, and those ticked in it.
	Query, Element string
	Rarity         int32
	Ticked         []uint32
	Seed           uint64
	Errors         []fieldErr
}

// shareText writes hundredths of a percent, "19" or "8.7", as the field takes them.
func shareText(v int) string {
	return strconv.FormatFloat(float64(v)/100, 'f', -1, 64)
}

// parseShare reads a percentage, with a point or a comma and two decimals at most.
func parseShare(s string) (int, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", ".")
	whole, decimals, _ := strings.Cut(s, ".")
	if whole == "" && decimals == "" || len(decimals) > 2 {
		return 0, false
	}
	n, err := strconv.ParseUint("0"+whole+(decimals + "00")[:2], 10, 32)
	if err != nil || n > fullShare {
		return 0, false
	}
	return int(n), true
}

// guidedFormOf reads the form from the weights of a pool.
func (m *module) guidedFormOf(lines []pullLine) *guidedForm {
	var pool []overlay.GachaPull
	for _, l := range lines {
		unit, ok1 := parseUint(l.Unit)
		weight, ok2 := parseUint(l.Weight)
		if ok1 && ok2 {
			pool = append(pool, overlay.GachaPull{UnitID: unit, Weight: weight})
		}
	}
	f := &guidedForm{Seed: rand.Uint64N(1 << 31)}
	f.In, f.Fit = intentOf(m.weightedOf(pool))
	return f
}

// parsePool reads the form as sent.
func (m *module) parsePool(c *webadmin.Ctx, r *http.Request) *guidedForm {
	f := &guidedForm{Sent: true, Fit: fit{Exact: true}, In: intent{Shares: map[int32]int{}}, Text: map[int32]string{},
		Query: strings.TrimSpace(r.PostFormValue("q")), Element: r.PostFormValue("element")}
	if n, err := strconv.Atoi(r.PostFormValue("rarity")); err == nil {
		f.Rarity = int32(n)
	}
	f.Seed, _ = strconv.ParseUint(r.PostFormValue("draw"), 10, 32)
	units := strings.Split(r.PostFormValue("units"), ",")
	if len(units) > maxPool {
		units = units[:maxPool]
		f.tooMany(c)
	}
	for _, part := range units {
		if part == "" {
			continue
		}
		id, ok := parseUint(part)
		if !ok || id == 0 {
			f.Errors = append(f.Errors, fieldErr{"pool-units", c.T("\"%s\" is not the id of a unit.", part)})
			continue
		}
		boost, err := strconv.Atoi(r.PostFormValue("boost-" + part))
		if err != nil || !slices.Contains(boosts, boost) {
			boost = 1
		}
		m.include(c, f, id, boost)
	}
	for _, id := range r.PostForm["found"] {
		if n, ok := parseUint(id); ok {
			f.Ticked = append(f.Ticked, n)
		}
	}
	for name := range r.PostForm {
		rarity, ok := strings.CutPrefix(name, "share-")
		n, err := strconv.ParseInt(rarity, 10, 32)
		if !ok || err != nil || n < 0 {
			continue
		}
		text := r.PostFormValue(name)
		share, ok := parseShare(text)
		if !ok {
			f.Errors = append(f.Errors, fieldErr{name, c.T("The share of the %d★ goes from 0 to 100, with two decimals at most.", n)})
		}
		f.In.Shares[int32(n)], f.Text[int32(n)] = share, text
	}
	return f
}

// tooMany says that the pool is full, once.
func (f *guidedForm) tooMany(c *webadmin.Ctx) {
	full := fieldErr{"pool-units", c.T("5,000 units at most.")}
	if !slices.Contains(f.Errors, full) {
		f.Errors = append(f.Errors, full)
	}
}

// include adds a unit, unless it is there already or the pool is full.
func (m *module) include(c *webadmin.Ctx, f *guidedForm, id uint32, boost int) {
	if slices.ContainsFunc(f.In.Units, func(u intentUnit) bool { return u.Unit == id }) {
		return
	}
	if len(f.In.Units) >= maxPool {
		f.tooMany(c)
		return
	}
	u, _ := m.catalog().Unit(int32(id))
	f.In.Units = append(f.In.Units, intentUnit{Unit: id, Rarity: u.Rarity, Boost: boost})
}

// dropEmpty removes the shares of the rarities without a unit: they have to be placed again.
func (f *guidedForm) dropEmpty() {
	parts := f.In.parts()
	for r := range f.In.Shares {
		if parts[r] == 0 {
			delete(f.In.Shares, r)
			delete(f.Text, r)
		}
	}
}

// apply runs a button of the form that writes nothing; false for "check" and "save".
func (m *module) apply(c *webadmin.Ctx, f *guidedForm, op string, picked []string) bool {
	chosen := func(u intentUnit) bool { return slices.Contains(picked, strconv.FormatUint(uint64(u.Unit), 10)) }
	nothing := func(field string) { f.Errors = append(f.Errors, fieldErr{field, c.T("Tick at least one unit.")}) }
	verb, arg, _ := strings.Cut(op, ":")
	switch verb {
	case "find":
	case "draw":
		f.Seed = rand.Uint64N(1 << 31)
	case "add", "add-featured":
		if len(f.Ticked) == 0 {
			nothing("pool-add")
		}
		boost := 1
		if verb == "add-featured" {
			boost = 2
		}
		for _, id := range f.Ticked {
			m.include(c, f, id, boost)
		}
		f.Ticked = nil
	case "feature":
		if len(picked) == 0 {
			nothing("pool-units")
		}
		for i, u := range f.In.Units {
			if chosen(u) && u.Boost == 1 {
				f.In.Units[i].Boost = 2
			}
		}
	case "remove":
		if len(picked) == 0 {
			nothing("pool-units")
		}
		f.In.Units = slices.DeleteFunc(f.In.Units, chosen)
		f.dropEmpty()
	case "fill":
		// The difference goes to one rarity, when it can take it.
		n, err := strconv.ParseInt(arg, 10, 32)
		left := fullShare - f.In.total()
		if share := f.In.Shares[int32(n)] + left; err == nil && share >= 0 && share <= fullShare {
			f.In.Shares[int32(n)], f.Text[int32(n)] = share, shareText(share)
		}
	default:
		return false
	}
	return true
}

// check returns what prevents saving.
func (m *module) check(c *webadmin.Ctx, f *guidedForm) {
	bad := func(field, msg string) { f.Errors = append(f.Errors, fieldErr{field, msg}) }
	if len(f.In.Units) == 0 {
		bad("pool-add", c.T("The pool is empty: add at least one unit."))
		return
	}
	parts := f.In.parts()
	for r, share := range f.In.Shares {
		if share > 0 && parts[r] == 0 {
			bad("share-"+strconv.Itoa(int(r)), c.T("The %d★ have a share but no unit: add one, or give the share to another rarity.", r))
		}
	}
	cat := m.catalog()
	for _, u := range f.In.Units {
		if cu, ok := cat.Unit(int32(u.Unit)); !ok || !cu.InArchive {
			bad("pool-units", c.T("The game does not know unit %d: remove it from the pool.", u.Unit))
		}
	}
	if left := fullShare - f.In.total(); len(f.Errors) == 0 && left != 0 {
		bad("pool-total", gapText(c, left))
	}
}

// gapText says what is left to place, or placed in excess.
func gapText(c *webadmin.Ctx, left int) string {
	if left > 0 {
		return c.T("%s left to place: the shares must make 100%%.", percentOf(c.Lang, left))
	}
	return c.T("%s too much: the shares must make 100%%.", percentOf(c.Lang, -left))
}

// percentOf writes hundredths of a percent, without needless decimals: "19%", "8.7 %".
func percentOf(lang string, v int) string {
	if v%100 == 0 {
		return tr.T(lang, "%d%%", v/100)
	}
	return tr.T(lang, "%s%%", decimal(lang, shareText(v)))
}

func decimal(lang, s string) string {
	if lang == "fr" {
		return strings.ReplaceAll(s, ".", ",")
	}
	return s
}

// lines returns the pool of weights the form makes. When the form says exactly what the gate
// already has, its lines are returned untouched: the same chances need no write.
func (m *module) lines(f *guidedForm, orig []overlay.GachaPull) ([]pullLine, bool) {
	was, now := intentOf(m.weightedOf(orig))
	keep := now.Exact && slices.Equal(was.Units, f.In.Units) && len(was.Shares) == len(f.In.Shares)
	for r, s := range was.Shares {
		keep = keep && f.In.Shares[r] == s
	}
	var out []pullLine
	line := func(id, weight uint32, name string) {
		out = append(out, pullLine{Unit: strconv.FormatUint(uint64(id), 10), Weight: strconv.FormatUint(uint64(weight), 10), Name: name})
	}
	names := map[uint32]string{}
	for _, p := range orig {
		names[p.UnitID] = p.Name
		if keep {
			line(p.UnitID, p.Weight, p.Name)
		}
	}
	if keep {
		return out, true
	}
	weights, ok := f.In.weights()
	if !ok {
		return nil, false
	}
	for i, u := range f.In.Units {
		if weights[i] == 0 {
			continue // a rarity at 0: its units leave the pool
		}
		name := names[u.Unit]
		if name == "" {
			name = m.catalog().UnitName(int32(u.Unit))
		}
		line(u.Unit, weights[i], name)
	}
	return out, true
}

// ratesText returns the rates text of a pool.
func (m *module) ratesText(lines []pullLine) (string, bool) {
	var pulls []packets.GachaPull
	for _, l := range lines {
		u, ok1 := parseUint(l.Unit)
		w, ok2 := parseUint(l.Weight)
		if ok1 && ok2 {
			pulls = append(pulls, packets.GachaPull{UnitID: packets.U32Int(u), Weight: packets.U32Int(w)})
		}
	}
	return m.catalog().RatesText(pulls)
}

// poolBack: the address of the form, opened again, leads to the gate.
func (m *module) poolBack(w http.ResponseWriter, r *http.Request, _ *webadmin.Ctx) {
	http.Redirect(w, r, "/gates/"+r.PathValue("id"), http.StatusSeeOther)
}

func (m *module) savePool(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	id, ok := gateID(r)
	if !ok {
		m.notFound(w, r, c, c.T("This gate does not exist."))
		return
	}
	gates, err := m.s.SummonGates()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	g, ok := gates.Gate(id)
	if !ok {
		m.notFound(w, r, c, c.T("Gate %d does not exist.", id))
		return
	}
	d := draftOf(g)
	m.setBases(&d, gates)
	d.BaseMst, d.BaseGacha = r.PostFormValue("base_mst"), r.PostFormValue("base_gacha")
	op := r.PostFormValue("op")
	f := m.parsePool(c, r)
	d.Guided = f
	if !m.apply(c, f, op, r.PostForm["pick"]) {
		m.check(c, f)
		var lines []pullLine
		if len(f.Errors) == 0 {
			if lines, ok = m.lines(f, g.Record.Pool); !ok {
				f.Errors = append(f.Errors, fieldErr{"pool-total", c.T("No whole weights give these shares: round them, then save again.")})
			}
		}
		if len(f.Errors) == 0 {
			d.Pool = lines
			m.followText(&d, g)
			m.handleEdit(w, r, c, op, d, g, id, gates)
			return
		}
	}
	v := m.view(r, c, d, g, true, false, gates)
	status := http.StatusOK
	if len(f.Errors) > 0 {
		v.Errors, status = f.Errors, http.StatusUnprocessableEntity
	}
	m.renderGate(w, r, c, status, v)
}

// ---- View ---------------------------------------------------------------------------------

// poolUnit is a unit of the form.
type poolUnit struct {
	ID            uint32
	Name, Thumb   string
	Element       string
	Rarity        int32
	Boost         int
	Ticked, Known bool
	// Featured: the chance with the boost and without it; Alone: the only unit of its rarity.
	Odds, Against string
	Alone         bool
}

// Stars returns the rarity, for the stars.
func (u poolUnit) Stars() int { return int(u.Rarity) }

type shareRow struct {
	Rarity         int32
	Field          string
	Text           string
	Percent        float64
	Units, Boosted int
	Parts          int    // sum of the boosts
	Each           string // the chance of an ordinary unit
	Zero           bool
	Err            string
}

type poolGroup struct {
	Rarity int32
	Count  int
	Units  []poolUnit
}

type poolView struct {
	Sent     bool
	Action   string
	CSV      string
	Count    int
	Featured []poolUnit
	Boosts   []int
	Shares   []shareRow
	Total    string
	TotalOK  bool
	Gap      string
	FillTo   int32
	CanFill  bool
	Groups   []poolGroup
	Unlisted int // units of the pool beyond maxListed
	// Inexact: the weights do not follow the model; Rounded: only the shares were rounded.
	Inexact, Rounded bool
	Moved            int
	Shift            string
	// Search of units to add.
	Query, Element string
	Rarity         int32
	Elements       []string
	Rarities       []int32
	Found          []poolUnit
	More           int
	// Simulation.
	Seed, Again          uint64 // this draw, the next one (without a form)
	Draws                []poolUnit
	Cost                 string
	Top                  int32
	TopOdds, FeaturedOdd string
}

// odds writes a chance: "1 chance in 33", or a percentage when it is high.
func odds(lang string, p float64) string {
	switch {
	case p <= 0:
		return tr.T(lang, "no chance")
	case p > 0.4:
		return tr.T(lang, "%s of the summons", percentOf(lang, int(math.Round(p*fullShare))))
	}
	return tr.T(lang, "1 chance in %s", web.Number(lang, int64(math.Round(1/p))))
}

func against(lang string, p float64) string {
	if p > 0.4 {
		return percentOf(lang, int(math.Round(p*fullShare)))
	}
	if p <= 0 {
		return "0"
	}
	return tr.T(lang, "1 in %s", web.Number(lang, int64(math.Round(1/p))))
}

func (m *module) poolUnitOf(id uint32) poolUnit {
	u, ok := m.catalog().Unit(int32(id))
	out := poolUnit{ID: id, Name: u.Name, Element: u.Element, Rarity: u.Rarity, Known: ok, Boost: 1}
	if ok {
		out.Thumb = m.thumb(u.Thumb())
	}
	if out.Name == "" {
		out.Name = "#" + strconv.FormatUint(uint64(id), 10)
	}
	return out
}

// search returns the units to offer, those already in the pool aside; the ticked ones first.
func (m *module) search(f *guidedForm) (found []poolUnit, more int) {
	inPool := map[uint32]bool{}
	for _, u := range f.In.Units {
		inPool[u.Unit] = true
	}
	for _, id := range f.Ticked {
		if !inPool[id] {
			inPool[id] = true
			u := m.poolUnitOf(id)
			u.Ticked = true
			found = append(found, u)
		}
	}
	cat := m.catalog()
	list := cat.Units()
	if f.Query != "" {
		list = cat.SearchUnits(catalog.ParseQuery(f.Query), 0)
	} else {
		// Without a name, the rarest and the newest first.
		list = slices.Clone(list)
		slices.SortStableFunc(list, func(a, b catalog.Unit) int {
			if a.Rarity != b.Rarity {
				return int(b.Rarity - a.Rarity)
			}
			return int(b.ID - a.ID)
		})
	}
	n := 0
	for _, u := range list {
		if inPool[uint32(u.ID)] || !u.InArchive || (f.Element != "" && u.Element != f.Element) || (f.Rarity != 0 && u.Rarity != f.Rarity) ||
			(f.Query == "" && u.Kind != 0) {
			continue
		}
		if n++; n > maxFound {
			more++
			continue
		}
		found = append(found, m.poolUnitOf(uint32(u.ID)))
	}
	return found, more
}

// poolView returns the form and its figures: the server's are the reference, the script only
// repeats them while typing.
func (m *module) poolView(c *webadmin.Ctx, f *guidedForm, d gateDraft, g overlay.SummonGate) *poolView {
	in := f.In
	v := &poolView{Sent: f.Sent, Action: "/gates/" + d.ID + "/pool", Count: len(in.Units), Boosts: boosts, Total: percentOf(c.Lang, in.total()),
		TotalOK: in.total() == fullShare, Inexact: !f.Fit.Exact, Rounded: f.Fit.Moved == 0, Moved: f.Fit.Moved, Shift: decimal(c.Lang, fmt.Sprintf("%.2f", f.Fit.Shift)),
		Query: f.Query, Element: f.Element, Rarity: f.Rarity, Elements: elementKeys, Seed: f.Seed, Again: rand.Uint64N(1 << 31)}
	left := fullShare - in.total()
	if left != 0 {
		v.Gap = gapText(c, left)
	}
	errs := map[string]string{}
	for _, e := range f.Errors {
		errs[e.Field] = e.Msg
	}
	parts, ids := in.parts(), []string{}
	groups, boosted := map[int32]*poolGroup{}, map[int32]int{}
	for _, r := range in.rarities() {
		v.Groups = append(v.Groups, poolGroup{Rarity: r})
	}
	for i := range v.Groups {
		groups[v.Groups[i].Rarity] = &v.Groups[i]
	}
	for _, u := range in.Units {
		ids = append(ids, strconv.FormatUint(uint64(u.Unit), 10))
		pu := m.poolUnitOf(u.Unit)
		pu.Boost = u.Boost
		grp := groups[u.Rarity]
		grp.Count++
		grp.Units = append(grp.Units, pu)
		if u.Boost > 1 {
			boosted[u.Rarity]++
			with, without := in.chance(u, parts)
			pu.Odds, pu.Against, pu.Alone = odds(c.Lang, with), against(c.Lang, without), parts[u.Rarity] == u.Boost
			v.Featured = append(v.Featured, pu)
		}
	}
	v.CSV = strings.Join(ids, ",")
	room := maxListed
	for i := range v.Groups {
		grp := &v.Groups[i]
		n := min(room, len(grp.Units))
		v.Unlisted += len(grp.Units) - n
		grp.Units, room = grp.Units[:n], room-n
	}
	slices.SortStableFunc(v.Featured, func(a, b poolUnit) int { return int(b.Rarity - a.Rarity) })
	// The rarities of the units, and those that only have a share.
	list := in.rarities()
	for r := range in.Shares {
		if !slices.Contains(list, r) {
			list = append(list, r)
		}
	}
	slices.Sort(list)
	slices.Reverse(list)
	for _, r := range list {
		share := in.Shares[r]
		row := shareRow{Rarity: r, Field: "share-" + strconv.Itoa(int(r)), Text: decimal(c.Lang, shareText(share)), Percent: float64(share) / 100,
			Boosted: boosted[r], Parts: parts[r], Zero: share == 0}
		if t, typed := f.Text[r]; typed {
			row.Text = t
		}
		if grp := groups[r]; grp != nil {
			row.Units = grp.Count
		}
		if share > 0 && parts[r] > 0 {
			row.Each = odds(c.Lang, float64(share)/fullShare/float64(parts[r]))
		}
		row.Err = errs[row.Field]
		v.Shares = append(v.Shares, row)
		// The difference goes to the most common rarity that can take it.
		if s := share + left; left != 0 && s >= 0 && s <= fullShare && parts[r] > 0 {
			v.FillTo, v.CanFill = r, true
		}
	}
	for _, u := range m.catalog().Units() {
		if u.InArchive && !slices.Contains(v.Rarities, u.Rarity) {
			v.Rarities = append(v.Rarities, u.Rarity)
		}
	}
	slices.Sort(v.Rarities)
	slices.Reverse(v.Rarities)
	v.Found, v.More = m.search(f)

	for _, u := range in.draw(drawCount, f.Seed) {
		pu := m.poolUnitOf(u.Unit)
		pu.Boost = u.Boost
		v.Draws = append(v.Draws, pu)
	}
	if len(v.Draws) > 0 {
		atLeast := func(p float64) string { return percent(c.Lang, 100*(1-math.Pow(1-p, drawCount))) }
		var featured float64
		for _, u := range in.Units {
			if in.Shares[u.Rarity] > 0 && u.Rarity > v.Top {
				v.Top = u.Rarity
			}
			if u.Boost > 1 {
				p, _ := in.chance(u, parts)
				featured += p
			}
		}
		if in.Shares[v.Top] == fullShare {
			v.Top = 0 // a single rarity: nothing to say
		}
		v.TopOdds = atLeast(float64(in.Shares[v.Top]) / fullShare)
		if featured > 0 {
			v.FeaturedOdd = atLeast(math.Min(1, featured))
		}
		v.Cost = m.tenPrice(c, g)
	}
	return v
}

// tenPrice returns the price of the ten summons, "" for a gate without price.
func (m *module) tenPrice(c *webadmin.Ctx, g overlay.SummonGate) string {
	if g.Row == nil {
		return ""
	}
	for _, x := range []struct {
		col  string
		text i18n.Msg
	}{{overlay.ColGachaGems, tr.N("%s gems##cost")}, {overlay.ColGachaHonor, tr.N("%s honor points##cost")}} {
		if n, _ := strconv.ParseInt(g.Row.Text(x.col), 10, 64); n > 0 {
			return tr.T(c.Lang, x.text.ID, web.Number(c.Lang, n*drawCount))
		}
	}
	return ""
}
