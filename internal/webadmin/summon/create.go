package summon

// A new gate, step by step (/gates/new): start from a gate that exists, name and price, units, when
// it shows, check. Every step posts to the same address and carries the whole draft in a hidden
// field: nothing is written before "Create the gate", and the pages work without script.

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/diag"
	"bfserver/internal/gme"
	gmesummon "bfserver/internal/gme/summon"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// Steps of the journey.
const (
	stepStart = "start"
	stepLook  = "look"
	stepUnits = "units"
	stepWhen  = "when"
	stepCheck = "check"
)

// maxModels is the number of gates offered to start from.
const maxModels = 24

type modelCard struct {
	ID    string
	Title string
	Art   picture
	Price string
	Units int
}

type newView struct {
	Tabs     []tab
	Step     string
	Steps    []web.Step
	G        gateView // the draft, as the page of a gate shows it
	Models   []modelCard
	Query    string
	More     int
	Images   []string
	First    string // when the rotation would feature it first
	Every    int
	Lines    []string // read back
	Checks   []web.Check
	Report   *overlay.Report
	Errors   []fieldErr
	Tile     picture
	Warnings int
}

// ErrFor returns the error of field field ("": none).
func (v newView) ErrFor(field string) string { return gateView{Errors: v.Errors}.ErrFor(field) }

// Checked reports whether place is the one chosen; the rotation is proposed.
func (v newView) Checked(place string) bool {
	if v.G.D.Place == "" {
		return place == "rotation"
	}
	return v.G.D.Place == place
}

// stepOf returns the step of a field.
func stepOf(field string) string {
	switch field {
	case "place", "tile", "new_tile", "new_tile_image", "rotation_image":
		return stepWhen
	case "add_text":
		return stepUnits
	}
	if strings.HasPrefix(field, "weight-") || strings.HasPrefix(field, "unit-") || strings.HasPrefix(field, "pool-") || strings.HasPrefix(field, "share-") {
		return stepUnits
	}
	return stepLook
}

func (m *module) journeySteps(c *webadmin.Ctx, current string) []web.Step {
	names := []struct{ id, name, note string }{{stepStart, c.T("Start from##step"), c.T("a gate you know")}, {stepLook, c.T("Name and price##step"), ""},
		{stepUnits, c.T("Units##step"), ""}, {stepWhen, c.T("When it shows##step"), ""}, {stepCheck, c.T("Check##step"), ""}}
	at := slices.IndexFunc(names, func(x struct{ id, name, note string }) bool { return x.id == current })
	var out []web.Step
	for i, x := range names {
		s := web.Step{Name: x.name, Note: x.note, Done: i < at, Current: i == at}
		if i == 0 {
			s.Href = "/gates/new"
		}
		out = append(out, s)
	}
	return out
}

func (m *module) newGate(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	gates, err := m.s.SummonGates()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	q := r.URL.Query()
	model, chosen := parseUint(q.Get("template"))
	g, ok := gates.Gate(model)
	if !chosen || !ok || g.Row == nil {
		m.chooseModel(w, r, c, gates, strings.TrimSpace(q.Get("q")))
		return
	}
	d := draftOf(g)
	d.ID = strconv.FormatUint(uint64(nextGateID(gates)), 10)
	d.Model = strconv.FormatUint(uint64(g.ID), 10)
	d.Name = ""
	if d.Copy = q.Get("copy") == "1"; d.Copy {
		d.Name = copyName(gateTitle(g))
	}
	m.setBases(&d, gates)
	m.renderNew(w, r, c, http.StatusOK, newView{Step: stepLook}, d, g, gates, "")
}

// chooseModel shows the gates to start from: those on the rail first, then the latest.
func (m *module) chooseModel(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, gates *overlay.Gates, query string) {
	v := newView{Tabs: m.tabs(c, "/gates"), Step: stepStart, Steps: m.journeySteps(c, stepStart), Query: query}
	arts, at := m.pictures(r.Context()), m.places()
	list := slices.Clone(gates.List)
	placed := func(id uint32) bool {
		_, a := at.rotation[id]
		_, b := at.tiles[id]
		return a || b
	}
	slices.SortStableFunc(list, func(a, b overlay.SummonGate) int {
		if pa, pb := placed(a.ID), placed(b.ID); pa != pb {
			if pa {
				return -1
			}
			return 1
		}
		return int(int64(b.ID) - int64(a.ID))
	})
	needle := strings.ToLower(query)
	for _, g := range list {
		id, title := strconv.FormatUint(uint64(g.ID), 10), gateTitle(g)
		if g.Row == nil || len(g.Record.Pool) == 0 || (needle != "" && id != needle && !strings.Contains(strings.ToLower(title), needle)) {
			continue
		}
		if len(v.Models) == maxModels {
			v.More++
			continue
		}
		v.Models = append(v.Models, modelCard{ID: id, Title: title, Art: pictureOf(arts[int32(g.ID)]), Price: m.price(c, g.Row).Text, Units: len(g.Record.Pool)})
	}
	p := m.page(r, c, c.T("New gate"), web.Crumb{Label: c.T("New gate")})
	p.Lead = c.T("Choose the gate that looks most like the one you want. You change its name, its price and its units next.")
	webadmin.Guide(p, c.T("Nothing is written before the last step, so try freely."), web.MoodHappy)
	p.Data = v
	m.render(w, r, http.StatusOK, "new", p)
}

// carry returns the draft for the hidden field; names of units are read again from the catalog.
func (d gateDraft) carry() string {
	d.Pool = slices.Clone(d.Pool)
	for i := range d.Pool {
		d.Pool[i].Name = ""
	}
	b, _ := json.Marshal(d)
	return string(b)
}

// newDraft reads the draft of the form: what the step shows over what the form carries.
func newDraft(r *http.Request) (d gateDraft, step string, ok bool) {
	carried := r.PostFormValue("carry")
	typed := parseDraft(r)
	if carried == "" { // everything at once
		return typed, "", true
	}
	if json.Unmarshal([]byte(carried), &d) != nil {
		return d, "", false
	}
	step = r.PostFormValue("step")
	switch step {
	case stepLook:
		untouched := typed.Caption == d.Caption
		typed.Model, typed.Pool, typed.Copy = d.Model, d.Pool, d.Copy
		typed.Place, typed.Tile, typed.NewTile, typed.NewTileImg, typed.RotArt = d.Place, d.Tile, d.NewTile, d.NewTileImg, d.RotArt
		typed.BaseMst, typed.BaseGacha, typed.BaseTiles, typed.BaseRot = d.BaseMst, d.BaseGacha, d.BaseTiles, d.BaseRot
		if d = typed; untouched && d.Name != "" {
			d.Caption = withTitle(d.Caption, d.Name)
		}
	case stepWhen:
		d.Place, d.Tile, d.NewTile, d.NewTileImg, d.RotArt = typed.Place, typed.Tile, typed.NewTile, typed.NewTileImg, typed.RotArt
	}
	return d, step, true
}

var captionTitleRe = regexp.MustCompile(`\[((?:<[^>]*>)*)([^\]]*?)((?:<[^>]*>)*)\]`)

// withTitle puts the name of the gate in the title of its caption, the text the players read.
func withTitle(caption, name string) string {
	if gmesummon.CaptionTitle(caption) == "" || strings.ContainsAny(name, "[]<>") {
		return caption
	}
	at := captionTitleRe.FindStringSubmatchIndex(caption)
	if at == nil {
		return caption
	}
	return caption[:at[4]] + name + caption[at[5]:]
}

func (m *module) saveNew(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	gates, err := m.s.SummonGates()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	d, step, ok := newDraft(r)
	model, _ := parseUint(d.Model)
	g, found := gates.Gate(model)
	if !ok || !found || g.Row == nil {
		m.notFound(w, r, c, c.T("The template gate does not exist."))
		return
	}
	op := r.PostFormValue("op")
	show := func(status int, v newView, problem string) { m.renderNew(w, r, c, status, v, d, g, gates, problem) }
	if step == stepUnits {
		f := m.parsePool(c, r)
		d.Guided = f
		orig := m.poolOf(d.Pool)
		if back := op == "to:"+stepLook; !m.apply(c, f, op, r.PostForm["pick"]) {
			if !back {
				m.check(c, f)
			}
			if len(f.Errors) == 0 {
				if lines, ok := m.lines(f, orig); ok && len(lines) > 0 {
					d.Pool = lines
				} else if !back {
					f.Errors = append(f.Errors, fieldErr{"pool-total", c.T("No whole weights give these shares: round them, then save again.")})
				}
			}
			if len(f.Errors) > 0 {
				show(http.StatusUnprocessableEntity, newView{Step: stepUnits, Errors: f.Errors}, "")
				return
			}
			d.Guided = nil
		} else {
			status := http.StatusOK
			if len(f.Errors) > 0 {
				status = http.StatusUnprocessableEntity
			}
			show(status, newView{Step: stepUnits, Errors: f.Errors}, "")
			return
		}
	}
	m.followText(&d, g)
	if op == "regenerate" {
		if text, ok := m.ratesText(d.Pool); ok {
			d.Detail = text
		}
		show(http.StatusOK, newView{Step: stepLook}, "")
		return
	}

	id, okID := parseUint(d.ID)
	if okID {
		d.ID = strconv.FormatUint(uint64(id), 10) // "0123" is gate 123
	}
	var errs []fieldErr
	switch {
	case !okID || id == 0:
		errs = append(errs, fieldErr{"id", c.T("The id is a positive whole number.")})
	case id >= 20161 && id <= 20213:
		errs = append(errs, fieldErr{"id", c.T("Gates 20161 to 20213 are those of Race Pick and Unit Pick: choose another id.")})
	default:
		if _, exists := gates.Mst.Row(d.ID); exists {
			errs = append(errs, fieldErr{"id", c.T("gacha_mst already has a row %s: choose a free id.", d.ID)})
		} else if _, exists := gates.Gate(id); exists {
			errs = append(errs, fieldErr{"id", c.T("gacha.json already has a gate %s.", d.ID)})
		}
	}
	b := m.build(c.Lang, d, g, id)
	errs = append(errs, b.Errors...)
	target, moving := strings.CutPrefix(op, "to:")
	order := []string{stepLook, stepUnits, stepWhen, stepCheck}
	if moving && target != stepCheck && slices.Contains(order, target) {
		// Forward: the step left must be right. Backward: always.
		if slices.Index(order, target) > slices.Index(order, step) {
			if own := slices.DeleteFunc(errs, func(e fieldErr) bool { return stepOf(e.Field) != step }); len(own) > 0 {
				show(http.StatusUnprocessableEntity, newView{Step: step, Errors: own}, "")
				return
			}
		}
		show(http.StatusOK, newView{Step: target}, "")
		return
	}
	_, placeErrs, err := m.gateChanges(c.Lang, d, b, id, true, gates)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if errs = append(errs, placeErrs...); len(errs) > 0 {
		at := stepOf(errs[0].Field)
		show(http.StatusUnprocessableEntity, newView{Step: at, Errors: slices.DeleteFunc(errs, func(e fieldErr) bool { return stepOf(e.Field) != at })}, "")
		return
	}
	res := m.writeGate(r, c, d, b, id, true, op == "save", gates)
	switch {
	case res.err != nil:
		m.fail(w, r, c, res.err)
		return
	case res.saved != "":
		http.Redirect(w, r, "/gates/"+d.ID+"/created", http.StatusSeeOther)
		return
	}
	status := http.StatusOK
	if res.problem != "" && op == "save" {
		status = http.StatusConflict
	}
	v := newView{Step: stepCheck, Errors: res.errors, Report: res.report}
	m.fillCheck(r, c, &v, d, b, id)
	show(status, v, res.problem)
}

func (m *module) poolOf(lines []pullLine) []overlay.GachaPull {
	var out []overlay.GachaPull
	for _, l := range lines {
		unit, ok1 := parseUint(l.Unit)
		weight, ok2 := parseUint(l.Weight)
		if ok1 && ok2 {
			out = append(out, overlay.GachaPull{UnitID: unit, Weight: weight, Name: m.catalog().UnitName(int32(unit))})
		}
	}
	return out
}

// fillCheck completes the last step: what is about to happen, and the checklist of the gate.
func (m *module) fillCheck(r *http.Request, c *webadmin.Ctx, v *newView, d gateDraft, b built, id uint32) {
	v.Lines = append(v.Lines, tr.Plural(c.Lang, len(b.Record.Pool), "%s gives %d unit. Price: %s.", "%s gives one of %d units. Price: %s.", d.Name, len(b.Record.Pool), m.price(c, b.Row).Text))
	prop := diag.GateProposal{Record: b.Record, Row: b.Row}
	switch d.Place {
	case "rotation":
		if rot, err := m.s.SummonRotation(); err == nil {
			next := overlay.RotationWith(rot.Rotation, overlay.RotationGate{Gate: id, Art: d.RotArt}, gme.GameWeekAt(m.now().Unix()))
			prop.Rotation = &next
			if day := m.firstWeek(c.Lang, next, id); day != "" {
				v.Lines = append(v.Lines, c.T("Players find it at the front for one week from %s, then at each turn of the rotation.", day))
			}
		}
	case "tile":
		if t, err := m.s.SummonTable("gacha_category_mst.json"); err == nil {
			if row, ok := t.Row(d.Tile); ok {
				prop.Tile, prop.Image = d.Tile, row.Text(overlay.ColTileImg)
			}
		}
		v.Lines = append(v.Lines, c.T("Players find it all year round, on tile %s with the gates already there.", d.Tile))
	case "new-tile":
		prop.Tile, prop.Image = d.NewTile, d.NewTileImg
		v.Lines = append(v.Lines, c.T("Players find it all year round, on its own tile at the end of the rail."))
	default:
		v.Lines = append(v.Lines, c.T("Players do not see it yet: no tile leads to it."))
	}
	if a := m.gachaArt(prop.Image); a != "" {
		v.Tile = picture{Src: "/content/" + a}
	} else if a := m.gachaArt(d.RotArt); a != "" {
		v.Tile = picture{Src: "/content/" + a}
	}
	if m.cfg.Diag == nil {
		return
	}
	g, err := m.cfg.Diag.GateReview(r.Context(), prop, m.now())
	if err != nil {
		m.log.Warn("gates: checklist unavailable", "gate", id, "error", err)
		return
	}
	at := m.places()
	for _, ck := range g.Checks {
		x := checkView(c, id, at, ck)
		x.Href = "" // the gate has no page yet: the steps lead there
		v.Checks = append(v.Checks, x)
		if !x.OK {
			v.Warnings++
		}
	}
}

// firstWeek returns the day the rotation features gate id first, within two years.
func (m *module) firstWeek(lang string, rot overlay.Rotation, id uint32) string {
	if start := m.firstStart(rot, id); start != 0 {
		return dayText(lang, start)
	}
	return ""
}

// firstStart returns the start of the first week, from now on, that features gate id; 0: none.
func (m *module) firstStart(rot overlay.Rotation, id uint32) int64 {
	weeks, ok := overlay.RotationWeeks(rot, gme.GameWeekAt(m.now().Unix()), 104)
	if ok {
		for _, w := range weeks {
			if slices.Contains(w.Gates, id) {
				return w.Start
			}
		}
	}
	return 0
}

// announceGate returns the announce journey (docs/web/news.md) filled in for a gate: its name, and
// the start of the week that features it (0: no date).
func announceGate(c *webadmin.Ctx, name string, start int64) string {
	q := url.Values{"model": {"gate"}, "category": {"event"}, "title": {c.T("New summon gate: %s", name)}, "text": {c.T("%s joins the summon screen. Come and try your luck!", name)}}
	if start > 0 {
		q.Set("start", gme.GameTime(start).Format("2006-01-02T15:04"))
	}
	return "/news/announce?" + q.Encode()
}

func (m *module) renderNew(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v newView, d gateDraft, g overlay.SummonGate, gates *overlay.Gates, problem string) {
	v.Tabs, v.Steps = m.tabs(c, "/gates"), m.journeySteps(c, v.Step)
	if v.Step == stepWhen {
		if d.NewTile == "" {
			d.NewTile = m.freeTile()
		}
		if rot, err := m.s.SummonRotation(); err == nil {
			id := unitID(d.ID)
			next := overlay.RotationWith(rot.Rotation, overlay.RotationGate{Gate: uint32(id)}, gme.GameWeekAt(m.now().Unix()))
			v.First = m.firstWeek(c.Lang, next, uint32(id))
		}
	}
	v.G = m.view(r, c, d, g, false, true, gates)
	v.G.Errors, v.G.Carry, v.Images = v.Errors, d.carry(), v.G.Images
	title := c.T("New gate")
	if d.Copy {
		title = c.T("Copy of a gate")
	}
	p := m.page(r, c, title, web.Crumb{Label: title})
	p.Problem = problem
	switch v.Step {
	case stepLook:
		p.Lead = c.T("It starts as %s. Give it its own name and price.", gateTitle(g))
		webadmin.Guide(p, c.T("The name is what players read on the gate. Pictures and texts can wait, they come from the gate you started from."), web.MoodNeutral)
	case stepUnits:
		p.Lead = c.T("The units a player can get, and how often each rarity comes out.")
		webadmin.Guide(p, c.T("Feature one or two units: that is what makes players come."), web.MoodNeutral)
	case stepWhen:
		p.Lead = c.T("Where players will find it on the summon screen.")
		webadmin.Guide(p, c.T("The rotation is the usual choice: the gate comes to the front when its week arrives, and the weeks before it do not move."), web.MoodNeutral)
	default:
		p.Lead = c.T("Read it once, then create it.")
		if v.Warnings > 0 || len(v.Errors) > 0 {
			webadmin.Guide(p, c.T("A point of the list is not settled. You can still go back a step, nothing is lost."), web.MoodWorried)
		} else {
			webadmin.Guide(p, c.T("Everything is ready. You can remove the gate right after if you change your mind."), web.MoodHappy)
		}
	}
	p.Data = v
	m.render(w, r, status, "new", p)
}

// freeTile returns a tile id that is free and not one of those the server fills.
func (m *module) freeTile() string {
	t, err := m.s.SummonTable("gacha_category_mst.json")
	if err != nil {
		return ""
	}
	for id := int64(30); ; id++ {
		if _, taken := t.Row(strconv.FormatInt(id, 10)); !taken && !reservedTile(id) {
			return strconv.FormatInt(id, 10)
		}
	}
}

// ---- Created: and now? --------------------------------------------------------------------

type createdView struct {
	Tabs               []tab
	ID, Title          string
	Art                picture
	When               string
	Announce           string // the announce journey, filled in
	Rotating           bool
	BaseMst, BaseGacha string
	CanWrite           bool
}

func (m *module) created(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	g, gates, ok := m.loadGate(w, r, c)
	if !ok {
		return
	}
	id := strconv.FormatUint(uint64(g.ID), 10)
	v := createdView{Tabs: m.tabs(c, "/gates"), ID: id, Title: gateTitle(g), Art: pictureOf(m.pictures(r.Context())[int32(g.ID)]),
		BaseMst: gates.MstSHA, BaseGacha: gates.SHA, CanWrite: m.s.Enabled() && !g.InImage}
	start := int64(0)
	if rot, err := m.s.SummonRotation(); err == nil {
		v.When = m.firstWeek(c.Lang, rot.Rotation, g.ID)
		start = m.firstStart(rot.Rotation, g.ID)
		_, v.Rotating = m.places().rotation[g.ID]
	}
	v.Announce = announceGate(c, v.Title, start)
	p := m.page(r, c, c.T("%s is created", v.Title), web.Crumb{Label: v.Title, Href: "/gates/" + id}, web.Crumb{Label: c.T("Created")})
	if p.Lead = c.T("Players will find it after a server restart, once its place on the rail comes."); v.When != "" {
		p.Lead = c.T("Players will find it at the front of the summon screen from %s, after a server restart.", v.When)
	}
	webadmin.Guide(p, c.T("Well done. Now tell the players: a gate nobody hears about stays quiet."), web.MoodHappy)
	p.Data = v
	m.render(w, r, http.StatusOK, "created", p)
}

// unplace returns the changes that take a gate off the rail: out of the rotation and of the tiles.
func (m *module) unplace(id uint32) ([]overlay.Change, error) {
	var out []overlay.Change
	rot, err := m.s.SummonRotation()
	if err != nil {
		return nil, err
	}
	next := overlay.RotationWithout(rot.Rotation, id, gme.GameWeekAt(m.now().Unix()))
	if len(next.Pool) != len(rot.Rotation.Pool) {
		ch, err := m.s.RotationChange(next, rot.SHA)
		if err != nil {
			return nil, err
		}
		out = append(out, ch)
	}
	tiles, err := m.s.SummonTable("gacha_category_mst.json")
	if err != nil {
		return nil, err
	}
	var edit overlay.MstEdit
	text := strconv.FormatUint(uint64(id), 10)
	for _, row := range tiles.Rows {
		list := strings.Split(row.Text(overlay.ColTileGates), ",")
		left := slices.DeleteFunc(slices.Clone(list), func(s string) bool { return strings.TrimSpace(s) == text })
		key := row.Text(overlay.ColTileID)
		switch {
		case len(left) == len(list):
		case len(left) == 0:
			edit.Revert = append(edit.Revert, key) // its own tile goes with it
		default:
			row = row.Clone()
			_ = row.Set(overlay.ColTileGates, strings.Join(left, ","))
			edit.Upsert = append(edit.Upsert, row)
		}
	}
	if len(edit.Upsert)+len(edit.Revert) > 0 {
		ch, err := m.s.MstChange("gacha_category_mst.json", edit, tiles.SHA)
		if err != nil {
			return nil, err
		}
		out = append(out, ch)
	}
	return out, nil
}

// giveTicket returns the address of the gift journey, with the ticket it is about.
func giveTicket(id string) string {
	return "/gifts/new?" + url.Values{"kind": {"ticket"}, "ticket": {id}}.Encode()
}
