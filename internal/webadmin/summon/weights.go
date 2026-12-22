package summon

// The weights of a gate, line by line (the expert page): a pool holds up to 5,000 units, so it has
// its own address and is cut into pages. What is typed on a page travels with the form
// (weightEdits), so that turning the pages loses nothing; saving goes through the same write as the
// gate (handleEdit).
//
//	GET  /gates/{id}/weights   ?page= the lines
//	POST /gates/{id}/weights   op: page:N, add, check, save

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// weightsPage is the number of lines of a page.
const weightsPage = 60

// weightEdits is what was typed: the new weight of a line of the pool ("-": removed), by its index,
// and the units added at the end.
type weightEdits struct {
	Lines map[int]string
	Added []pullLine
}

const removedLine = "-"

// String writes the edits for the hidden field: "3:120,7:-,+20344:100".
func (e weightEdits) String() string {
	var parts []string
	idx := make([]int, 0, len(e.Lines))
	for i := range e.Lines {
		idx = append(idx, i)
	}
	slices.Sort(idx)
	for _, i := range idx {
		parts = append(parts, strconv.Itoa(i)+":"+e.Lines[i])
	}
	for _, l := range e.Added {
		parts = append(parts, "+"+l.Unit+":"+l.Weight)
	}
	return strings.Join(parts, ",")
}

func parseWeightEdits(s string) weightEdits {
	e := weightEdits{Lines: map[int]string{}}
	for part := range strings.SplitSeq(s, ",") {
		key, weight, ok := strings.Cut(part, ":")
		if !ok {
			continue
		}
		if unit, added := strings.CutPrefix(key, "+"); added {
			e.Added = append(e.Added, pullLine{Unit: unit, Weight: weight})
		} else if i, err := strconv.Atoi(key); err == nil && i >= 0 {
			e.Lines[i] = weight
		}
	}
	return e
}

// apply returns the pool with the edits.
func (e weightEdits) apply(pool []pullLine) []pullLine {
	var out []pullLine
	for i, l := range pool {
		w, edited := e.Lines[i]
		if edited && w == removedLine {
			continue
		}
		if edited {
			l.Weight = w
		}
		out = append(out, l)
	}
	return append(out, e.Added...)
}

type weightsView struct {
	ID, Title         string
	CanWrite          bool
	Base, Edits       string
	Pending           int // lines changed, not saved
	Lines             []lineView
	Rarities          []rarityView
	Units             int
	Total             uint64
	Page, Pages       int
	Numbers           []int
	Errors            []fieldErr
	Report            *overlay.Report
	JS                string
	AddText, AddValue string
}

// ErrFor returns the error of field field ("": none).
func (v weightsView) ErrFor(field string) string { return gateView{Errors: v.Errors}.ErrFor(field) }

// loadGate returns the gate of the address; false: an answer has been written.
func (m *module) loadGate(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) (overlay.SummonGate, *overlay.Gates, bool) {
	id, ok := gateID(r)
	if !ok {
		m.notFound(w, r, c, c.T("This gate does not exist."))
		return overlay.SummonGate{}, nil, false
	}
	gates, err := m.s.SummonGates()
	if err != nil {
		m.fail(w, r, c, err)
		return overlay.SummonGate{}, nil, false
	}
	g, ok := gates.Gate(id)
	if !ok {
		m.notFound(w, r, c, c.T("Gate %d does not exist.", id))
	}
	return g, gates, ok
}

func (m *module) weights(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	g, gates, ok := m.loadGate(w, r, c)
	if !ok {
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	m.renderWeights(w, r, c, http.StatusOK, g, weightsView{Base: gates.SHA, Page: page}, weightEdits{Lines: map[int]string{}}, "")
}

func (m *module) saveWeights(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	g, gates, ok := m.loadGate(w, r, c)
	if !ok {
		return
	}
	pool := draftOf(g).Pool
	edits := parseWeightEdits(r.PostFormValue("edits"))
	v := weightsView{Base: r.PostFormValue("base"), AddValue: strings.TrimSpace(r.PostFormValue("add_weight"))}
	v.Page, _ = strconv.Atoi(r.PostFormValue("page"))
	// The lines of the page: by index, with the unit they had, in case the pool moved meanwhile.
	removed := r.PostForm["removed"]
	lines, units, weights := r.PostForm["line"], r.PostForm["unit"], r.PostForm["weight"]
	for n, text := range lines {
		i, err := strconv.Atoi(text)
		if err != nil || n >= len(units) || n >= len(weights) || i < 0 {
			continue
		}
		weight := strings.TrimSpace(weights[n])
		if slices.Contains(removed, text) {
			weight = removedLine
		}
		switch {
		case i >= len(pool): // a unit added before
			if j := i - len(pool); j < len(edits.Added) && edits.Added[j].Unit == units[n] {
				edits.Added[j].Weight = weight
			}
		case pool[i].Unit != units[n]:
			m.renderWeights(w, r, c, http.StatusConflict, g, weightsView{Base: gates.SHA, Page: v.Page}, weightEdits{Lines: map[int]string{}},
				writeError(c.Lang, &overlay.ConflictError{Paths: []string{overlay.PathGacha}}))
			return
		case weight == pool[i].Weight:
			delete(edits.Lines, i)
		default:
			edits.Lines[i] = weight
		}
	}
	edits.Added = slices.DeleteFunc(edits.Added, func(l pullLine) bool { return l.Weight == removedLine })

	op, arg, _ := strings.Cut(r.PostFormValue("op"), ":")
	add := gateDraft{AddUnit: strings.TrimSpace(r.PostFormValue("add")), AddText: strings.TrimSpace(r.PostFormValue("add_text")), AddWeight: v.AddValue}
	if msg, ok := m.takeAdd(c.Lang, &add); msg != "" {
		v.Errors, v.AddText = append(v.Errors, fieldErr{"add_text", msg}), add.AddText
	} else if ok {
		edits.Added = append(edits.Added, add.Pool...)
		v.AddValue = ""
		if op == "add" {
			v.Page = 1 << 30 // the last one, where it is
		}
	} else if op == "add" {
		v.Errors = append(v.Errors, fieldErr{"add_text", c.T("Choose a unit from the list, or type its id (digits only).")})
	}
	if op == "page" {
		v.Page, _ = strconv.Atoi(arg)
	}
	if op == "page" || op == "add" || len(v.Errors) > 0 {
		status := http.StatusOK
		if len(v.Errors) > 0 {
			status = http.StatusUnprocessableEntity
		}
		m.renderWeights(w, r, c, status, g, v, edits, "")
		return
	}

	d := draftOf(g)
	m.setBases(&d, gates)
	d.BaseGacha, d.Pool = v.Base, edits.apply(pool)
	m.followText(&d, g)
	b := m.build(c.Lang, d, g, g.ID)
	if v.Errors = b.Errors; len(v.Errors) > 0 {
		m.renderWeights(w, r, c, http.StatusUnprocessableEntity, g, v, edits, "")
		return
	}
	if !b.RecChanged {
		http.Redirect(w, r, "/gates/"+d.ID+"/weights?done=unchanged", http.StatusSeeOther)
		return
	}
	res := m.writeGate(r, c, d, b, g.ID, false, op == "save", gates)
	if res.err != nil {
		m.fail(w, r, c, res.err)
		return
	}
	if res.saved != "" {
		http.Redirect(w, r, "/gates/"+d.ID+"/weights?done="+res.saved, http.StatusSeeOther)
		return
	}
	v.Report, v.Errors = res.report, res.errors
	status := http.StatusOK
	if res.problem != "" && op == "save" {
		status = http.StatusConflict
	}
	m.renderWeights(w, r, c, status, g, v, edits, res.problem)
}

// followText rewrites the rates text the players read after a change of the pool, unless someone
// wrote it by hand.
func (m *module) followText(d *gateDraft, g overlay.SummonGate) {
	shown := d.Detail
	if g.Record.DetailMsg == nil && g.Row != nil {
		shown = g.Row.Text(colDetail)
	}
	if text, ok := m.ratesText(d.Pool); ok && (strings.TrimSpace(shown) == "" || catalog.IsRatesText(shown)) && text != shown {
		d.Detail = text
	}
}

func (m *module) renderWeights(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, g overlay.SummonGate, v weightsView, edits weightEdits, problem string) {
	v.ID, v.Title = strconv.FormatUint(uint64(g.ID), 10), gateTitle(g)
	v.CanWrite = c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled()
	v.JS, v.Edits, v.Pending = m.jsURL, edits.String(), len(edits.Lines)+len(edits.Added)
	if v.AddValue == "" {
		v.AddValue = "100"
	}
	pool := draftOf(g).Pool
	var all []lineView
	var pulls []packets.GachaPull
	for i, l := range append(slices.Clone(pool), edits.Added...) {
		lv := lineView{Index: i, Unit: l.Unit, Weight: l.Weight, Name: l.Name}
		if e, ok := edits.Lines[i]; ok && i < len(pool) {
			if lv.Removed = e == removedLine; !lv.Removed {
				lv.Weight = e
			}
		}
		if id, ok := parseUint(l.Unit); ok {
			u, known := m.catalog().Unit(int32(id))
			lv.Known, lv.Rarity = known, u.Rarity
			if lv.Name == "" {
				lv.Name = u.Name
			}
			if n, err := strconv.ParseUint(lv.Weight, 10, 32); err == nil && !lv.Removed {
				lv.weight = n
				v.Total += n
				v.Units++
				pulls = append(pulls, packets.GachaPull{UnitID: packets.U32Int(id), Weight: packets.U32Int(n)})
			}
		}
		lv.Err = v.ErrFor("weight-" + strconv.Itoa(i))
		all = append(all, lv)
	}
	v.Pages = max(1, (len(all)+weightsPage-1)/weightsPage)
	v.Page = min(max(v.Page, 1), v.Pages)
	for n := range v.Pages {
		v.Numbers = append(v.Numbers, n+1)
	}
	from := (v.Page - 1) * weightsPage
	v.Lines = all[from:min(from+weightsPage, len(all))]
	here := map[int32]uint64{} // weights of the lines the page shows: the script adds them to the rest
	for i := range v.Lines {
		l := &v.Lines[i]
		here[l.Rarity] += l.weight
		if v.Total > 0 {
			l.Percent = 100 * float64(l.weight) / float64(v.Total)
		}
		l.PercentText = percent(c.Lang, l.Percent)
		if u, ok := m.catalog().Unit(unitID(l.Unit)); ok && m.has(u.Thumb()) {
			l.Thumb = m.thumb(u.Thumb())
		}
	}
	sum := map[int32]uint64{}
	for _, l := range all {
		sum[l.Rarity] += l.weight
	}
	for _, rs := range m.catalog().PoolRates(pulls).ByRarity {
		v.Rarities = append(v.Rarities, rarityView{Rarity: rs.Rarity, Units: rs.Units, Percent: rs.Percent, Text: percent(c.Lang, rs.Percent),
			Elsewhere: sum[rs.Rarity] - here[rs.Rarity]})
	}
	p := m.page(r, c, c.T("Weights of %s", v.Title), web.Crumb{Label: v.Title, Href: "/gates/" + v.ID}, web.Crumb{Label: c.T("Weights")})
	p.Lead = c.T("Every unit of the pool with its weight. Its chance is its weight divided by the total of the weights.")
	if v.Pending > 0 {
		webadmin.Guide(p, tr.Plural(c.Lang, v.Pending, "%d line is changed and not saved. You can turn the pages, I keep what you typed.", "%d lines are changed and not saved. You can turn the pages, I keep what you typed.", v.Pending), web.MoodNeutral)
	} else {
		webadmin.Guide(p, c.T("You rarely need this page: on the gate, featured units and a share per rarity do the same without counting."), web.MoodNeutral)
	}
	if problem != "" {
		p.Problem = problem
	}
	p.Data = v
	m.render(w, r, status, "weights", p)
}

func unitID(s string) int32 {
	n, _ := parseUint(s)
	return int32(n)
}
