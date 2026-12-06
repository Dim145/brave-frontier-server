package summon

// The week's rail, the list of gates and a gate's editor (creation included): identity
// (gacha_mst), visuals, texts and weighted pool (gacha.json), live rates, regenerated rates
// text, place of a new gate (tile or rotation).

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	gmesummon "bfserver/internal/gme/summon"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// Columns of gacha_mst that the editor reads (default visuals and texts).
const (
	colBg      = "1Dg0vUX3"
	colBtn     = "W9ABuJj2"
	colDoor    = "uKYf13AH"
	colCaption = "3sdHQb69"
	colDetail  = "W2c9g0Je"
)

// Field bounds (those of the forge, plus common-sense bounds for the text).
const (
	maxPool   = 5000
	maxWeight = 1_000_000
	maxText   = 4000
	maxPrice  = 1_000_000
)

// tutorialGate is the tutorial gate, on the rail during the tutorial only.
const tutorialGate = 2000

// ---- Week rail (live) ---------------------------------------------------------------------

type railGate struct {
	ID    uint32
	Title string
	Known bool     // the gate list holds it: its page opens
	Notes []string // closed by a window, condition, tutorial
}

type railTile struct {
	ID       int32
	Order    int
	Featured bool // featured slot of the rotation
	Art      string
	Gates    []railGate
}

// liveRail returns the week's rail as GachaList builds it for a player who has finished the
// tutorial, without ticket or selector: static tiles without the pool's gates, then the featured
// slots after after_tile. The windows and conditions of rules.json are noted (they depend on the
// time and the player), in lang.
func (m *module) liveRail(lang string, now time.Time) []railTile {
	c := cache.Instance()
	if c == nil {
		return nil
	}
	cats := slices.Clone(c.GachaListRsp().GachaCategories)
	gmesummon.ApplyWeeklyRail(&cats, now.Unix(), false)
	cat := m.catalog()
	slots := map[int32]bool{}
	for _, t := range cat.Rotation().SlotTiles {
		slots[t] = true
	}
	closed := map[uint32][]string{}
	for _, w := range cat.At(now).Windows {
		for _, g := range w.Gates {
			if !w.Open {
				note := tr.T(lang, "closed by the window \"%s\"", w.ID)
				if w.Next > 0 {
					note = tr.T(lang, "closed by the window \"%s\", opens on %s", w.ID, dayTime(lang, w.Next))
				}
				closed[uint32(g)] = append(closed[uint32(g)], note)
			}
		}
	}
	if rules := forge.Rules(); rules != nil {
		for _, u := range rules.Unlocks {
			for _, g := range u.Targets.Gates {
				closed[uint32(g)] = append(closed[uint32(g)], tr.T(lang, "condition \"%s\" (missions cleared)", u.ID))
			}
		}
	}
	gates, _ := m.s.SummonGates()
	known := func(id uint32) bool {
		if gates == nil {
			return false
		}
		_, ok := gates.Gate(id)
		return ok
	}
	var out []railTile
	for _, t := range cats {
		tile := railTile{ID: int32(t.ID), Order: int(int32(t.DispOrder)), Featured: slots[int32(t.ID)], Art: m.gachaArt(t.Img)}
		for _, part := range strings.Split(t.GachaIDList, ",") {
			id, ok := parseUint(part)
			if !ok {
				continue
			}
			g := railGate{ID: id, Title: cat.GateTitle(int32(id)), Known: known(id), Notes: closed[id]}
			if id == tutorialGate {
				g.Notes = append(g.Notes, tr.T(lang, "during the tutorial only"))
			}
			tile.Gates = append(tile.Gates, g)
		}
		out = append(out, tile)
	}
	return out
}

// ---- Gate list (next startup) -------------------------------------------------------------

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

type listView struct {
	Tabs        []tab
	CanWrite    bool
	Enabled     bool
	Files       []overlay.FileState
	Pending     bool
	Restart     bool
	CanRestart  bool
	Week        int64
	WeekStarts  int64
	WeekEnds    int64
	Rail        []railTile
	Gates       []gateRow
	Problems    []string
	PendingText string
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func pullsOf(pool []overlay.GachaPull) []packets.GachaPull {
	out := make([]packets.GachaPull, 0, len(pool))
	for _, p := range pool {
		out = append(out, packets.GachaPull{Name: p.Name, UnitID: packets.U32Int(p.UnitID), Weight: packets.U32Int(p.Weight)})
	}
	return out
}

func sharesText(lang string, by []catalog.RarityShare) string {
	parts := make([]string, 0, len(by))
	for _, r := range by {
		parts = append(parts, fmt.Sprintf("%d★ %s", r.Rarity, percent(lang, r.Percent)))
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, " · ")
}

// priceOf returns the price of a gacha_mst row, as text in lang and as a sort key.
func priceOf(lang string, row overlay.Row) (string, int64) {
	if row == nil {
		return "—", -1
	}
	gems, _ := strconv.ParseInt(row.Text(overlay.ColGachaGems), 10, 64)
	honor, _ := strconv.ParseInt(row.Text(overlay.ColGachaHonor), 10, 64)
	switch {
	case gems > 0:
		return tr.T(lang, "%s gem(s)", web.Number(lang, gems)), gems * 1_000_000
	case honor > 0:
		return tr.T(lang, "%s honor", web.Number(lang, honor)), honor
	}
	return tr.T(lang, "free"), 0
}

// gateTitle returns the legend's title, otherwise the gacha_mst name, otherwise "#id".
func gateTitle(g overlay.SummonGate) string {
	caption := deref(g.Record.CaptionMsg)
	if g.Record.CaptionMsg == nil && g.Row != nil {
		caption = g.Row.Text(colCaption)
	}
	if t := strings.TrimSpace(gmesummon.CaptionTitle(caption)); t != "" {
		return t
	}
	if g.Row != nil && g.Row.Text(overlay.ColGachaName) != "" {
		return g.Row.Text(overlay.ColGachaName)
	}
	return "#" + strconv.FormatUint(uint64(g.ID), 10)
}

// liveRow returns the live gacha_mst row of gate id.
func liveRow(id uint32) (packets.GachaMst, bool) {
	c := cache.Instance()
	if c == nil {
		return packets.GachaMst{}, false
	}
	for _, r := range c.InitializeResp().Gachas {
		if uint32(int32(r.ID)) == id {
			return r, true
		}
	}
	return packets.GachaMst{}, false
}

// gateState compares the gate of the next startup with the live one (text in lang).
func gateState(lang string, g overlay.SummonGate) pill {
	if g.Rejected != "" {
		return pill{"err", tr.T(lang, "discarded by the server"), "octagon-alert"}
	}
	if g.Row == nil {
		return pill{"err", tr.T(lang, "no gacha_mst row"), "ban"}
	}
	if !archive.GachaArchiverInstance().Has(g.ID) {
		return pill{"pending", tr.T(lang, "new, at the next startup"), "hourglass"}
	}
	live, inService := archive.GachaArchiverInstance().Lookup(g.ID)
	if !inService {
		return pill{"pending", tr.T(lang, "new, at the next startup"), "hourglass"}
	}
	a, _ := json.Marshal(overlay.RecordOf(live))
	b, _ := json.Marshal(g.Record)
	row, ok := liveRow(g.ID)
	differs := !bytes.Equal(a, b) || !ok || row.Name != g.Row.Text(overlay.ColGachaName) ||
		strconv.FormatUint(uint64(row.NeedGems), 10) != g.Row.Text(overlay.ColGachaGems) ||
		strconv.FormatUint(uint64(row.NeedFriendPoint), 10) != g.Row.Text(overlay.ColGachaHonor)
	switch {
	case differs:
		return pill{"pending", tr.T(lang, "changed, at the next startup"), "hourglass"}
	case g.RecordOverlay || g.RowOverlay:
		return pill{"active", tr.T(lang, "overlay, in service"), "circle-check"}
	}
	return pill{"off", tr.T(lang, "image"), "circle-dot"}
}

func (m *module) list(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	now := m.now()
	week := gme.GameWeekAt(now.Unix())
	v := listView{Tabs: m.tabs(c, "/gates"), CanWrite: c.Account.Can(adminauth.PermContentWrite), Enabled: m.s.Enabled(),
		Week: week, WeekStarts: gme.GameWeekStart(week), WeekEnds: gme.GameWeekStart(week + 1), Rail: m.liveRail(c.Lang, now),
		CanRestart: c.Account.Can(adminauth.PermRestart)}
	if v.Enabled {
		v.Files = m.fileStates(r, overlay.SummonPaths()...)
		v.Pending = anyPending(v.Files)
		v.Restart = m.s.RestartEnabled()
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
	tilesOf := map[uint32][]string{}
	if tiles, err := m.s.SummonTable("gacha_category_mst.json"); err == nil {
		if !tiles.Problem.IsZero() {
			v.Problems = append(v.Problems, c.Text(tiles.Problem))
		}
		for _, t := range tiles.Rows {
			for _, part := range strings.Split(t.Text(overlay.ColTileGates), ",") {
				if id, ok := parseUint(part); ok {
					tilesOf[id] = append(tilesOf[id], t.Text(overlay.ColTileID))
				}
			}
		}
	}
	inPool := map[uint32]bool{}
	if rot, err := m.s.SummonRotation(); err == nil {
		for _, e := range rot.Rotation.Pool {
			inPool[e.Gate] = true
		}
	}
	cat := m.catalog()
	for _, g := range gates.List {
		row := gateRow{ID: g.ID, Title: gateTitle(g), Units: len(g.Record.Pool), Rejected: g.Rejected, State: gateState(c.Lang, g)}
		if g.Row != nil {
			row.Name = g.Row.Text(overlay.ColGachaName)
		}
		row.Price, row.PriceSort = priceOf(c.Lang, g.Row)
		row.Shares = sharesText(c.Lang, cat.PoolRates(pullsOf(g.Record.Pool)).ByRarity)
		var where []string
		if ts := tilesOf[g.ID]; len(ts) > 0 {
			where = append(where, c.T("tile %s", strings.Join(ts, ", ")))
		}
		if inPool[g.ID] {
			where = append(where, c.T("rotation"))
		}
		row.Where = strings.Join(where, " · ")
		v.Gates = append(v.Gates, row)
	}
	p := m.page(r, c, c.T("Gates"))
	p.Data = v
	m.render(w, r, http.StatusOK, "list", p)
}

// ---- Gate editor --------------------------------------------------------------------------

// pullLine is a line of the pool in the form.
type pullLine struct {
	Unit, Weight, Name string
}

// gateDraft is a gate being edited, as the form carries it.
type gateDraft struct {
	ID, Model                        string
	Name, Gems, Honor, Priority      string
	Button, Background, Door, Banner string
	Caption, Detail                  string
	Pool                             []pullLine
	AddUnit, AddText, AddWeight      string
	// Creation: the gate's place.
	Place, Tile, NewTile, NewTileImg, RotArt string
	// Fingerprints of the files the page was prepared on.
	BaseMst, BaseGacha, BaseTiles, BaseRot string
}

func draftOf(g overlay.SummonGate) gateDraft {
	d := gateDraft{ID: strconv.FormatUint(uint64(g.ID), 10), Priority: strconv.FormatUint(uint64(g.Record.Priority), 10),
		Button: deref(g.Record.Button), Background: deref(g.Record.Background), Door: deref(g.Record.Door),
		Banner: deref(g.Record.Banner), Caption: deref(g.Record.CaptionMsg), Detail: deref(g.Record.DetailMsg)}
	if g.Row != nil {
		d.Name, d.Gems, d.Honor = g.Row.Text(overlay.ColGachaName), g.Row.Text(overlay.ColGachaGems), g.Row.Text(overlay.ColGachaHonor)
	}
	for _, p := range g.Record.Pool {
		d.Pool = append(d.Pool, pullLine{Unit: strconv.FormatUint(uint64(p.UnitID), 10), Weight: strconv.FormatUint(uint64(p.Weight), 10), Name: p.Name})
	}
	return d
}

// textField returns a text field, with LF line endings.
func textField(r *http.Request, name string) string {
	return strings.ReplaceAll(r.PostFormValue(name), "\r\n", "\n")
}

func parseDraft(r *http.Request) gateDraft {
	f := func(name string) string { return strings.TrimSpace(r.PostFormValue(name)) }
	d := gateDraft{ID: f("id"), Model: f("template"), Name: f("name"), Gems: f("gems"), Honor: f("honor"), Priority: f("priority"),
		Button: f("button"), Background: f("background"), Door: f("gate"), Banner: f("banner"),
		Caption: textField(r, "legend"), Detail: textField(r, "detail"),
		AddUnit: f("add"), AddText: f("add_text"), AddWeight: f("add_weight"),
		Place: f("place"), Tile: f("tile"), NewTile: f("new_tile"), NewTileImg: f("new_tile_image"), RotArt: f("rotation_image"),
		BaseMst: r.PostFormValue("base_mst"), BaseGacha: r.PostFormValue("base_gacha"),
		BaseTiles: r.PostFormValue("tiles_base"), BaseRot: r.PostFormValue("base_rotation")}
	units, weights, names := r.PostForm["unit"], r.PostForm["weight"], r.PostForm["unit_name"]
	removed := map[string]bool{}
	for _, i := range r.PostForm["removed"] {
		removed[i] = true
	}
	for i := range units {
		if removed[strconv.Itoa(i)] {
			continue
		}
		line := pullLine{Unit: strings.TrimSpace(units[i])}
		if i < len(weights) {
			line.Weight = strings.TrimSpace(weights[i])
		}
		if i < len(names) {
			line.Name = strings.TrimSpace(names[i])
		}
		d.Pool = append(d.Pool, line)
	}
	return d
}

// takeAdd moves the add line into the pool (chosen unit, or its typed id); the error is in lang.
func (m *module) takeAdd(lang string, d *gateDraft) (string, bool) {
	unit := d.AddUnit
	if unit == "" {
		unit = d.AddText
	}
	if unit == "" {
		return "", false
	}
	id, ok := parseUint(unit)
	if !ok || id == 0 {
		return tr.T(lang, "Choose a unit from the list, or type its id (digits only)."), false
	}
	weight := d.AddWeight
	if weight == "" {
		weight = "100"
	}
	d.Pool = append(d.Pool, pullLine{Unit: strconv.FormatUint(uint64(id), 10), Weight: weight, Name: m.catalog().UnitName(int32(id))})
	d.AddUnit, d.AddText, d.AddWeight = "", "", ""
	return "", true
}

// setPtr returns the value of a visual or a text of the record: kept if it has not changed (null
// or empty included), null if the field is emptied.
func setPtr(orig *string, v string) *string {
	if (orig == nil && v == "") || (orig != nil && *orig == v) {
		return orig
	}
	if v == "" {
		return nil
	}
	s := v
	return &s
}

// built is a gate built from the form.
type built struct {
	Record     overlay.GachaRecord
	Row        overlay.Row
	RecChanged bool
	RowChanged bool
	Errors     []fieldErr
}

// build returns the record and the row the form describes, from those of the next startup
// (orig; for a creation, those of the template). The errors are in lang.
func (m *module) build(lang string, d gateDraft, orig overlay.SummonGate, id uint32) built {
	var b built
	bad := func(field, msg string) { b.Errors = append(b.Errors, fieldErr{field, msg}) }
	if orig.Row == nil {
		bad("name", tr.T(lang, "This gate has no gacha_mst row to edit: create it from \"New gate\"."))
		return b
	}
	b.Row = orig.Row.Clone()
	idText := strconv.FormatUint(uint64(id), 10)
	_ = b.Row.Set(overlay.ColGachaID, idText)
	switch {
	case d.Name == "":
		bad("name", tr.T(lang, "The name is required."))
	case len([]rune(d.Name)) > 100:
		bad("name", tr.T(lang, "100 characters at most."))
	default:
		_ = b.Row.Set(overlay.ColGachaName, d.Name)
	}
	for _, f := range []struct {
		field, col string
		msg        i18n.Msg
		value      string
	}{
		{"gems", overlay.ColGachaGems, tr.N("The price in gems is a whole number from 0 to 1,000,000."), d.Gems},
		{"honor", overlay.ColGachaHonor, tr.N("The price in honor is a whole number from 0 to 1,000,000."), d.Honor}} {
		n, err := strconv.ParseUint(f.value, 10, 32)
		if err != nil || n > maxPrice {
			bad(f.field, f.msg.In(lang))
			continue
		}
		if err := b.Row.Set(f.col, strconv.FormatUint(n, 10)); err != nil {
			bad(f.field, i18n.Localize(lang, err))
		}
	}
	b.RowChanged = !rowEqual(orig.Row, b.Row) || orig.Row.Text(overlay.ColGachaID) != idText

	rec := orig.Record
	rec.ID = id
	if n, err := strconv.ParseUint(d.Priority, 10, 32); err == nil {
		rec.Priority = uint32(n)
	} else {
		bad("priority", tr.T(lang, "The priority is a positive whole number."))
	}
	for _, v := range []struct {
		field, value string
		ptr          **string
	}{{"button", d.Button, &rec.Button}, {"background", d.Background, &rec.Background}, {"gate", d.Door, &rec.Door}, {"banner", d.Banner, &rec.Banner}} {
		if v.value != "" && m.gachaArt(v.value) == "" {
			bad(v.field, tr.T(lang, "\"%s\" is not an image of content/gacha/: choose an existing file.", v.value))
		}
		*v.ptr = setPtr(*v.ptr, v.value)
	}
	for _, t := range []struct {
		field, value string
		ptr          **string
	}{{"legend", d.Caption, &rec.CaptionMsg}, {"detail", d.Detail, &rec.DetailMsg}} {
		if len([]rune(t.value)) > maxText {
			bad(t.field, tr.T(lang, "4,000 characters at most."))
		}
		*t.ptr = setPtr(*t.ptr, t.value)
	}
	cat := m.catalog()
	rec.Pool = []overlay.GachaPull{}
	for i, line := range d.Pool {
		field := "weight-" + strconv.Itoa(i)
		unit, ok := parseUint(line.Unit)
		if !ok || unit == 0 {
			bad("unit-"+strconv.Itoa(i), tr.T(lang, "Line %d: the unit is a numeric id.", i+1))
			continue
		}
		u, known := cat.Unit(int32(unit))
		if !known || !u.InArchive {
			bad("unit-"+strconv.Itoa(i), tr.T(lang, "Line %d: unit %d is not in the units archive: a pull that gives it would fail.", i+1, unit))
		}
		weight, err := strconv.ParseUint(line.Weight, 10, 32)
		if err != nil || weight < 1 || weight > maxWeight {
			bad(field, tr.T(lang, "Line %d: the weight is a whole number from 1 to 1,000,000.", i+1))
			continue
		}
		name := line.Name
		if name == "" {
			name = u.Name
		}
		rec.Pool = append(rec.Pool, overlay.GachaPull{UnitID: unit, Weight: uint32(weight), Name: name})
	}
	switch {
	case len(d.Pool) == 0:
		bad("add_text", tr.T(lang, "The pool is empty: add at least one unit."))
	case len(d.Pool) > maxPool:
		bad("add_text", tr.T(lang, "5,000 units at most."))
	}
	b.Record = rec
	a, _ := json.Marshal(orig.Record)
	n, _ := json.Marshal(rec)
	b.RecChanged = !bytes.Equal(a, n)
	return b
}

func rowEqual(a, b overlay.Row) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return bytes.Equal(ja, jb)
}

// ---- Editor view --------------------------------------------------------------------------

type lineView struct {
	Index       int
	Unit        string
	Weight      string
	Name        string
	Rarity      int32
	Element     string
	Thumb       string
	Percent     float64
	PercentText string
	Known       bool
	Err         string
}

// Stars returns the rarity, for stars.
func (l lineView) Stars() int { return int(l.Rarity) }

type rarityView struct {
	Rarity  int32
	Units   int
	Percent float64
	Text    string
}

type visualView struct {
	Field, Label, Value, Art, Fallback, FallbackArt, Err string
}

type windowView struct {
	ID, State, Next string
	Open            bool
}

type tileOpt struct {
	ID, Label string
}

type gateView struct {
	Tabs        []tab
	CanWrite    bool
	New         bool
	Exists      bool
	Plate       string
	D           gateDraft
	Title       string
	Type        string
	State       pill
	Rejected    string
	InImage     bool
	Overlay     bool
	Files       []overlay.FileState
	Pending     bool
	Lines       []lineView
	Rarities    []rarityView
	TotalWeight uint64
	Visuals     []visualView
	Images      []string
	Tiles       []string
	Rotating    bool
	Featured    []string
	Windows     []windowView
	Unlocks     []string
	Generated   string
	CanGenerate bool
	DetailStale bool
	Errors      []fieldErr
	Report      *overlay.Report
	Models      []tileOpt
	TileOpts    []tileOpt
	JS          string
	ActionURL   string
}

// errFor returns the error of field field ("": none).
func (v gateView) ErrFor(field string) string {
	for _, e := range v.Errors {
		if e.Field == field {
			return e.Msg
		}
	}
	return ""
}

// knownImages returns the images of content/gacha/ that the gates, the tiles and the rotation
// already use (and that exist): the list offered for the visuals.
func (m *module) knownImages(gates *overlay.Gates) []string {
	var names []string
	for _, g := range gates.List {
		for _, p := range []*string{g.Record.Button, g.Record.Background, g.Record.Door, g.Record.Banner} {
			names = append(names, deref(p))
		}
		if g.Row != nil {
			names = append(names, g.Row.Text(colBg), g.Row.Text(colBtn), g.Row.Text(colDoor))
		}
	}
	if tiles, err := m.s.SummonTable("gacha_category_mst.json"); err == nil {
		for _, t := range tiles.Rows {
			names = append(names, t.Text(overlay.ColTileImg))
		}
	}
	if rot, err := m.s.SummonRotation(); err == nil {
		names = append(names, rot.Rotation.DefaultArt)
		for _, e := range rot.Rotation.Pool {
			names = append(names, e.Art)
		}
	}
	var out []string
	for _, n := range sortedUnique(names) {
		if m.gachaArt(n) != "" {
			out = append(out, n)
		}
	}
	return out
}

// view returns the editor page for draft d.
func (m *module) view(r *http.Request, c *webadmin.Ctx, d gateDraft, g overlay.SummonGate, exists, isNew bool, gates *overlay.Gates) gateView {
	v := gateView{Tabs: m.tabs(c, ""), CanWrite: c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled(), New: isNew, Exists: exists,
		D: d, InImage: g.InImage, Overlay: g.RecordOverlay || g.RowOverlay, Rejected: g.Rejected, JS: m.jsURL}
	v.ActionURL, v.Plate = "/gates/"+d.ID, c.T("Gate %s", d.ID)
	if isNew {
		v.ActionURL, v.Plate = "/gates/new", c.T("New gate")
		v.Title = c.T("New gate")
	} else {
		v.Title = gateTitle(g)
		v.State = gateState(c.Lang, g)
	}
	if g.Row != nil {
		v.Type = g.Row.Text(overlay.ColGachaType)
	}
	v.Files = m.fileStates(r, overlay.PathGachaMst, overlay.PathGacha)
	v.Pending = anyPending(v.Files)
	cat := m.catalog()
	// The pool: each line, its chance; each rarity, its share (PoolRates: the pull).
	var pulls []packets.GachaPull
	var total uint64
	for i, line := range d.Pool {
		lv := lineView{Index: i, Unit: line.Unit, Weight: line.Weight, Name: line.Name}
		unit, okUnit := parseUint(line.Unit)
		if u, ok := cat.Unit(int32(unit)); okUnit && ok {
			lv.Known, lv.Rarity, lv.Element = true, u.Rarity, u.Element
			if lv.Name == "" {
				lv.Name = u.Name
			}
			if m.has(u.Thumb()) {
				lv.Thumb = u.Thumb()
			}
		}
		if w, err := strconv.ParseUint(line.Weight, 10, 32); err == nil && okUnit && w > 0 {
			pulls = append(pulls, packets.GachaPull{UnitID: packets.U32Int(unit), Weight: packets.U32Int(w), Name: lv.Name})
			total += w
		}
		v.Lines = append(v.Lines, lv)
	}
	v.TotalWeight = total
	for i := range v.Lines {
		if w, err := strconv.ParseUint(v.Lines[i].Weight, 10, 32); err == nil && total > 0 {
			v.Lines[i].Percent = 100 * float64(w) / float64(total)
			v.Lines[i].PercentText = percent(c.Lang, v.Lines[i].Percent)
		}
	}
	for _, rs := range cat.PoolRates(pulls).ByRarity {
		v.Rarities = append(v.Rarities, rarityView{Rarity: rs.Rarity, Units: rs.Units, Percent: rs.Percent, Text: percent(c.Lang, rs.Percent)})
	}
	if text, ok := cat.RatesText(pulls); ok {
		v.Generated, v.CanGenerate = text, true
		v.DetailStale = catalog.IsRatesText(d.Detail) && d.Detail != text
	}
	// The visuals: the record's value, otherwise that of gacha_mst.
	fallback := func(col string) string {
		if g.Row == nil {
			return ""
		}
		return g.Row.Text(col)
	}
	for _, vis := range []visualView{
		{Field: "button", Label: c.T("Button"), Value: d.Button, Fallback: fallback(colBtn)},
		{Field: "background", Label: c.T("Background"), Value: d.Background, Fallback: fallback(colBg)},
		{Field: "gate", Label: c.T("Door"), Value: d.Door, Fallback: fallback(colDoor)},
		{Field: "banner", Label: c.T("Banner (tile added by the server)"), Value: d.Banner},
	} {
		vis.Art, vis.FallbackArt = m.gachaArt(vis.Value), m.gachaArt(vis.Fallback)
		vis.Err = v.ErrFor(vis.Field)
		v.Visuals = append(v.Visuals, vis)
	}
	if gates != nil {
		v.Images = m.knownImages(gates)
	}
	// Where the gate appears: tiles, rotation (upcoming weeks), rules.
	id, _ := parseUint(d.ID)
	if tiles, err := m.s.SummonTable("gacha_category_mst.json"); err == nil {
		for _, t := range tiles.Rows {
			ids := strings.Split(t.Text(overlay.ColTileGates), ",")
			if !isNew && slices.ContainsFunc(ids, func(s string) bool { n, ok := parseUint(s); return ok && n == id }) {
				v.Tiles = append(v.Tiles, t.Text(overlay.ColTileID))
			}
			v.TileOpts = append(v.TileOpts, tileOpt{ID: t.Text(overlay.ColTileID), Label: c.T("Tile %s · %s", t.Text(overlay.ColTileID), t.Text(overlay.ColTileGates))})
		}
	}
	now := m.now()
	if rot, err := m.s.SummonRotation(); err == nil && !isNew {
		week := gme.GameWeekAt(now.Unix())
		v.Rotating = slices.ContainsFunc(rot.Rotation.Pool, func(e overlay.RotationGate) bool { return e.Gate == id })
		if weeks, ok := overlay.RotationWeeks(rot.Rotation, week, 52); ok && v.Rotating {
			for _, wk := range weeks {
				if slices.Contains(wk.Gates, id) && len(v.Featured) < 4 {
					v.Featured = append(v.Featured, weekLabel(c.Lang, wk.Week-week, wk.Start))
				}
			}
		}
	}
	for _, w := range cat.At(now).Windows {
		if slices.Contains(w.Gates, int32(id)) {
			wv := windowView{ID: w.ID, Open: w.Open, State: c.T("closed##window")}
			if w.Open {
				wv.State = c.T("open##window")
			} else if w.Next > 0 {
				wv.Next = zoneDateTime(c.Lang, w.Next)
			}
			v.Windows = append(v.Windows, wv)
		}
	}
	if rules := forge.Rules(); rules != nil {
		for _, u := range rules.Unlocks {
			if slices.Contains(u.Targets.Gates, int32(id)) {
				v.Unlocks = append(v.Unlocks, u.ID)
			}
		}
	}
	if isNew && gates != nil {
		for _, g := range gates.List {
			if g.Row != nil && len(g.Record.Pool) > 0 {
				v.Models = append(v.Models, tileOpt{ID: strconv.FormatUint(uint64(g.ID), 10), Label: strconv.FormatUint(uint64(g.ID), 10) + " · " + gateTitle(g)})
			}
		}
	}
	return v
}

// weekLabel returns "W+2 · 17 Nov" ("S+2 · 17/11" in French): the Monday, server time zone.
func weekLabel(lang string, offset, start int64) string {
	sign := "+"
	if offset < 0 {
		sign = "−"
		offset = -offset
	}
	n := sign + strconv.FormatInt(offset, 10)
	if offset == 0 {
		n = "0"
	}
	return tr.T(lang, "W%s · %s", n, i18n.DayMonth(web.InZone(start)))
}

// dayTime returns "17 Nov at 15:04 CET" ("17/11 à 15:04 CET" in French): server time zone and
// its abbreviation.
func dayTime(lang string, unix int64) string {
	t := web.InZone(unix)
	abbr, _ := gme.ZoneAbbrev(unix)
	return tr.T(lang, "%s at %s", i18n.DayMonth(t), t.Format("15:04")+" "+abbr)
}

// zoneDateTime returns "17 Nov 2026, 15:04 CET" ("17/11/2026 15:04 CET" in French): server time
// zone and its abbreviation.
func zoneDateTime(lang string, unix int64) string {
	abbr, _ := gme.ZoneAbbrev(unix)
	return web.PlainDateTime(lang, unix) + " " + abbr
}

// ---- Handlers -----------------------------------------------------------------------------

func gateID(r *http.Request) (uint32, bool) {
	id, ok := parseUint(r.PathValue("id"))
	return id, ok && id > 0
}

func (m *module) notFound(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, text string) {
	m.message(w, r, c, http.StatusNotFound, messageView{Tabs: m.tabs(c, ""), Icon: "search", Title: c.T("Not found"), Text: text,
		Href: "/gates", Link: c.T("Back to the gates")})
}

func (m *module) gate(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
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
		m.notFound(w, r, c, c.T("Gate %d is neither in the image's gacha.json nor in the overlay.", id))
		return
	}
	d := draftOf(g)
	m.setBases(&d, gates)
	m.renderGate(w, r, c, http.StatusOK, m.view(r, c, d, g, true, false, gates))
}

// setBases sets the fingerprints of the files the form is prepared on.
func (m *module) setBases(d *gateDraft, gates *overlay.Gates) {
	d.BaseMst, d.BaseGacha = gates.MstSHA, gates.SHA
	if t, err := m.s.SummonTable("gacha_category_mst.json"); err == nil {
		d.BaseTiles = t.SHA
	}
	if rot, err := m.s.SummonRotation(); err == nil {
		d.BaseRot = rot.SHA
	}
}

func (m *module) renderGate(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v gateView) {
	crumb := web.Crumb{Label: v.D.ID}
	title := c.T("Gate %s · %s", v.D.ID, v.Title)
	if v.New {
		crumb, title = web.Crumb{Label: c.T("New gate")}, c.T("New gate")
	}
	p := m.page(r, c, title, crumb)
	if v.Report != nil && v.Report.Conflict {
		p.Problem = writeError(c.Lang, &overlay.ConflictError{Paths: conflictPaths(v.Report)})
	}
	p.Data = v
	m.render(w, r, status, "gate", p)
}

func conflictPaths(rep *overlay.Report) []string {
	var out []string
	for _, f := range rep.Files {
		if f.Conflict {
			out = append(out, f.Spec.Path)
		}
	}
	return out
}

func (m *module) saveGate(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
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
	d := parseDraft(r)
	d.ID = strconv.FormatUint(uint64(id), 10)
	op := r.PostFormValue("op")
	if op == "image" {
		m.revert(w, r, c, g, d)
		return
	}
	m.handleEdit(w, r, c, op, d, g, id, false, gates)
}

// handleEdit checks, adds a unit, regenerates the rates text, or writes.
func (m *module) handleEdit(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, op string, d gateDraft,
	orig overlay.SummonGate, id uint32, isNew bool, gates *overlay.Gates) {
	var errs []fieldErr
	if msg, _ := m.takeAdd(c.Lang, &d); msg != "" {
		errs = append(errs, fieldErr{"add_text", msg})
	}
	if op == "regenerate" {
		var pulls []packets.GachaPull
		for _, line := range d.Pool {
			u, ok1 := parseUint(line.Unit)
			wt, ok2 := parseUint(line.Weight)
			if ok1 && ok2 {
				pulls = append(pulls, packets.GachaPull{UnitID: packets.U32Int(u), Weight: packets.U32Int(wt)})
			}
		}
		if text, ok := m.catalog().RatesText(pulls); ok {
			d.Detail = text
		} else {
			errs = append(errs, fieldErr{"detail", c.T("The rates text cannot be computed: the pool names a unit missing from unit_mst, or has no weight.")})
		}
	}
	v := m.view(r, c, d, orig, !isNew, isNew, gates)
	v.Errors = append(v.Errors, errs...)
	if op == "add" || op == "regenerate" || op == "prepare" {
		status := http.StatusOK
		if len(v.Errors) > 0 {
			status = http.StatusUnprocessableEntity
		}
		m.renderGate(w, r, c, status, v)
		return
	}
	b := m.build(c.Lang, d, orig, id)
	changes, placeErrs, err := m.gateChanges(c.Lang, d, b, id, isNew, gates)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Errors = append(v.Errors, b.Errors...)
	v.Errors = append(v.Errors, placeErrs...)
	if len(v.Errors) > 0 {
		m.renderGate(w, r, c, http.StatusUnprocessableEntity, v)
		return
	}
	if len(changes) == 0 {
		http.Redirect(w, r, "/gates/"+d.ID+"?done=unchanged", http.StatusSeeOther)
		return
	}
	// The dry-run validation first, to check and also to write: a record the server would discard
	// leaves the file "partly applied", which does not block the overlay write; here, the edited
	// gate must be taken.
	rep, err := m.s.Validate(r.Context(), changes)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Report = rep
	v.Errors = append(v.Errors, ownRejections(c.Lang, rep, []uint32{id})...)
	if op != "save" {
		m.renderGate(w, r, c, http.StatusOK, v)
		return
	}
	refusal := func(msg string) {
		p := m.page(r, c, c.T("Gate %s", d.ID), web.Crumb{Label: d.ID})
		p.Problem = msg
		p.Data = v
		m.render(w, r, http.StatusConflict, "gate", p)
	}
	switch {
	case rep.Conflict:
		refusal(writeError(c.Lang, &overlay.ConflictError{Paths: conflictPaths(rep)}))
		return
	case rep.Blocked || len(v.Errors) > 0:
		refusal(writeError(c.Lang, &overlay.RefusedError{Report: rep}))
		return
	}
	// The audit summary is stored language-neutral (i18n.Encode), shown in the reader's language.
	summary := i18n.Encode(tr.M("gate %d: %s", id, editSummary(b, isNew)))
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, summary, changes)
	if err != nil {
		v.Report = rep
		if msg := writeError(c.Lang, err); msg != "" {
			refusal(msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	code := "saved"
	switch {
	case len(results) == 0:
		code = "unchanged"
	case isNew:
		code = "created"
	}
	http.Redirect(w, r, "/gates/"+d.ID+"?done="+code, http.StatusSeeOther)
}

// editSummary returns what a write of the gate changes (audit summary).
func editSummary(b built, isNew bool) i18n.Msg {
	switch {
	case isNew:
		return tr.N("creation")
	case b.RowChanged && b.RecChanged:
		return tr.N("name and price (gacha_mst), pool, visuals and texts (gacha.json)")
	case b.RowChanged:
		return tr.N("name and price (gacha_mst)")
	case b.RecChanged:
		return tr.N("pool, visuals and texts (gacha.json)")
	}
	return i18n.Msg{}
}

// gateChanges returns the files the form changes: the row and the record (only if they change),
// and for a creation, its place. The field errors are in lang.
func (m *module) gateChanges(lang string, d gateDraft, b built, id uint32, isNew bool, gates *overlay.Gates) ([]overlay.Change, []fieldErr, error) {
	var changes []overlay.Change
	var errs []fieldErr
	if len(b.Errors) > 0 {
		return nil, nil, nil
	}
	if b.RowChanged || isNew {
		ch, err := m.s.MstChange("gacha_mst.json", overlay.MstEdit{Upsert: []overlay.Row{b.Row}}, d.BaseMst)
		if err != nil {
			return nil, nil, err
		}
		changes = append(changes, ch)
	}
	if b.RecChanged || isNew {
		ch, err := m.s.GachaChange([]overlay.GachaRecord{b.Record}, nil, d.BaseGacha)
		if err != nil {
			return nil, nil, err
		}
		changes = append(changes, ch)
	}
	if !isNew {
		return changes, nil, nil
	}
	idText := strconv.FormatUint(uint64(id), 10)
	switch d.Place {
	case "tile":
		tiles, err := m.s.SummonTable("gacha_category_mst.json")
		if err != nil {
			return nil, nil, err
		}
		row, ok := tiles.Row(d.Tile)
		if !ok {
			errs = append(errs, fieldErr{"tile", tr.T(lang, "Choose a tile of the rail.")})
			break
		}
		row = row.Clone()
		list := row.Text(overlay.ColTileGates)
		if list != "" {
			list += ","
		}
		_ = row.Set(overlay.ColTileGates, list+idText)
		ch, err := m.s.MstChange("gacha_category_mst.json", overlay.MstEdit{Upsert: []overlay.Row{row}}, d.BaseTiles)
		if err != nil {
			return nil, nil, err
		}
		changes = append(changes, ch)
	case "new-tile":
		tiles, err := m.s.SummonTable("gacha_category_mst.json")
		if err != nil {
			return nil, nil, err
		}
		row, msg := newTileRow(tiles, d.NewTile, d.NewTileImg, idText)
		if !msg.IsZero() {
			errs = append(errs, fieldErr{"new_tile", msg.In(lang)})
			break
		}
		if d.NewTileImg == "" || m.gachaArt(d.NewTileImg) == "" {
			errs = append(errs, fieldErr{"new_tile_image", tr.T(lang, "Choose the tile's image among the files of content/gacha/.")})
			break
		}
		ch, err := m.s.MstChange("gacha_category_mst.json", overlay.MstEdit{Upsert: []overlay.Row{row}}, d.BaseTiles)
		if err != nil {
			return nil, nil, err
		}
		changes = append(changes, ch)
	case "rotation":
		rot, err := m.s.SummonRotation()
		if err != nil {
			return nil, nil, err
		}
		if d.RotArt != "" && m.gachaArt(d.RotArt) == "" {
			errs = append(errs, fieldErr{"rotation_image", tr.T(lang, "\"%s\" is not an image of content/gacha/.", d.RotArt)})
			break
		}
		r := rot.Rotation
		r.Pool = append(slices.Clone(r.Pool), overlay.RotationGate{Gate: id, Art: d.RotArt})
		ch, err := m.s.RotationChange(r, d.BaseRot)
		if err != nil {
			return nil, nil, err
		}
		changes = append(changes, ch)
	case "", "none":
	default:
		errs = append(errs, fieldErr{"place", tr.T(lang, "Unknown place.")})
	}
	return changes, errs, nil
}

// reservedTile reports the tiles the server fills itself (check from the forge).
func reservedTile(id int64) bool {
	return (id >= 21 && id <= 23) || (id >= 101 && id <= 199) || (id >= 9101 && id <= 9104) || (id >= 9111 && id <= 9112)
}

// newTileRow returns a new tile (columns and kinds of a tile from the image), after the last
// one of the rail; otherwise the reason (a zero Msg: no error).
func newTileRow(tiles *overlay.MstTable, idText, img, gates string) (overlay.Row, i18n.Msg) {
	id, err := strconv.ParseInt(idText, 10, 32)
	switch {
	case err != nil || id <= 0:
		return nil, tr.N("The tile id is a positive whole number.")
	case reservedTile(id):
		return nil, tr.N("Tiles 21 to 23, 101 to 199, 9101 to 9104, 9111 and 9112 are filled by the server: choose another id.")
	case len(tiles.Rows) == 0:
		return nil, tr.N("The image's rail has no tile to copy.")
	}
	if _, exists := tiles.Row(strconv.FormatInt(id, 10)); exists {
		return nil, tr.M("Tile %s already exists.", idText)
	}
	row := tiles.Rows[0].Clone()
	order := 0
	for _, t := range tiles.Rows {
		if n, err := strconv.Atoi(t.Text(overlay.ColTileOrder)); err == nil && n > order {
			order = n
		}
	}
	_ = row.Set(overlay.ColTileID, strconv.FormatInt(id, 10))
	_ = row.Set(overlay.ColTileImg, img)
	_ = row.Set(overlay.ColTileOrder, strconv.Itoa(order+1))
	_ = row.Set(overlay.ColTileGates, gates)
	return row, i18n.Msg{}
}

// revert makes the gate take back the image's data (or leave the overlay if it is only there
// through it).
func (m *module) revert(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, g overlay.SummonGate, d gateDraft) {
	var changes []overlay.Change
	if g.RecordOverlay {
		ch, err := m.s.GachaChange(nil, []uint32{g.ID}, d.BaseGacha)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		changes = append(changes, ch)
	}
	if g.RowOverlay {
		ch, err := m.s.MstChange("gacha_mst.json", overlay.MstEdit{Revert: []string{strconv.FormatUint(uint64(g.ID), 10)}}, d.BaseMst)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		changes = append(changes, ch)
	}
	target := "/gates/" + d.ID + "?done=image"
	if !g.InImage {
		target = "/gates?done=image"
	}
	if len(changes) == 0 {
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	_, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(tr.M("gate %d: reverted to the image", g.ID)), changes)
	if err != nil {
		if msg := writeError(c.Lang, err); msg != "" {
			gates, _ := m.s.SummonGates()
			v := m.view(r, c, draftOf(g), g, true, false, gates)
			v.Report = rep
			p := m.page(r, c, c.T("Gate %s", d.ID), web.Crumb{Label: d.ID})
			p.Problem = msg
			p.Data = v
			m.render(w, r, http.StatusConflict, "gate", p)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// ownRejections returns the gates ids whose gacha.json record the server would discard at the
// next startup (the file would be "partly applied"), in lang.
func ownRejections(lang string, rep *overlay.Report, ids []uint32) []fieldErr {
	var out []fieldErr
	for _, f := range rep.Files {
		if f.Spec.Path != overlay.PathGacha {
			continue
		}
		for _, rj := range f.After.Rejected {
			if n, ok := parseUint(rj.ID); ok && slices.Contains(ids, n) {
				out = append(out, fieldErr{"add_text", tr.T(lang, "The server would discard the record of gate %s: %s", rj.ID, rj.Reason)})
			}
		}
	}
	return out
}

// ---- Creation -----------------------------------------------------------------------------

// nextGateID returns a free id, beyond the gates of gacha_mst, outside 20161 to 20213.
func nextGateID(gates *overlay.Gates) uint32 {
	var max uint32
	for _, r := range gates.Mst.Rows {
		if n, ok := parseUint(r.Text(overlay.ColGachaID)); ok && n > max && n < 90_000 {
			max = n
		}
	}
	next := (max/10 + 1) * 10
	if next >= 20161 && next <= 20213 {
		next = 20220
	}
	return next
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
	model := uint32(tutorialGate)
	if q, ok := parseUint(r.URL.Query().Get("template")); ok {
		model = q
	}
	g, ok := gates.Gate(model)
	if !ok || g.Row == nil {
		if len(gates.List) == 0 {
			m.notFound(w, r, c, c.T("No gate to use as a template."))
			return
		}
		g = gates.List[0]
	}
	d := draftOf(g)
	d.ID = strconv.FormatUint(uint64(nextGateID(gates)), 10)
	d.Model = strconv.FormatUint(uint64(g.ID), 10)
	d.Name = c.T("New gate")
	d.Place = "none"
	m.setBases(&d, gates)
	m.renderGate(w, r, c, http.StatusOK, m.view(r, c, d, g, false, true, gates))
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
	d := parseDraft(r)
	op := r.PostFormValue("op")
	model, _ := parseUint(d.Model)
	g, ok := gates.Gate(model)
	if !ok || g.Row == nil {
		m.notFound(w, r, c, c.T("The template gate does not exist."))
		return
	}
	if op == "template" {
		// Change template: the pool, visuals and texts of the new template.
		nd := draftOf(g)
		nd.ID, nd.Model, nd.Name = d.ID, d.Model, d.Name
		nd.Place, nd.Tile, nd.NewTile, nd.NewTileImg, nd.RotArt = d.Place, d.Tile, d.NewTile, d.NewTileImg, d.RotArt
		nd.BaseMst, nd.BaseGacha, nd.BaseTiles, nd.BaseRot = d.BaseMst, d.BaseGacha, d.BaseTiles, d.BaseRot
		m.renderGate(w, r, c, http.StatusOK, m.view(r, c, nd, g, false, true, gates))
		return
	}
	id, okID := parseUint(d.ID)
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
	if len(errs) > 0 && (op == "check" || op == "save") {
		v := m.view(r, c, d, g, false, true, gates)
		v.Errors = errs
		m.renderGate(w, r, c, http.StatusUnprocessableEntity, v)
		return
	}
	// The template gives the row's columns (type, dates…); the record starts from it too: the form
	// carries its visuals, texts and pool.
	m.handleEdit(w, r, c, op, d, g, id, true, gates)
}
