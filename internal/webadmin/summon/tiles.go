package summon

// The tiles of the static rail (gacha_category_mst): image, order and gates of each tile, a
// tile added or removed. Tiles 1 (home banner) and 3 (tutorial) cannot be removed; the
// rotation's featured slots and the tiles of the selectors and of Unit Pick are filled by the
// server.

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// protectedTiles: the home banner leads to tile 1, the tutorial touches tile 3.
var protectedTiles = map[string]bool{"1": true, "3": true}

type tileLine struct {
	Index     int
	ID        string
	Img       string
	Order     string
	Gates     string
	Art       string
	Titles    string
	Protected bool
	Overlay   bool
	InImage   bool
	// Measured: Frame and Missing are known (E60, Config.TileBand).
	Measured bool
	Frame    int
	Missing  int
	// Links to the gates; First and Last: of the display order.
	Refs        []railGate
	First, Last bool
	Waiting     bool // its image is uploaded, served at the next startup
	Removed     bool // ticked to be removed when the form is saved
}

type tilesView struct {
	Tabs     []tab
	CanWrite bool
	Files    []overlay.FileState
	Pending  bool
	Lines    []tileLine
	New      tileLine
	Base     string
	Problem  string
	Report   *overlay.Report
	Errors   []fieldErr
	Images   []string
	Slots    string
	Deleted  []string
	// Phone: the rail as the draft makes it, fixed tiles and featured gates; Moved: the order was
	// changed and not saved; CanUpload: images can be added (Config.SaveImage).
	Phone     []railTile
	Moved     bool
	CanUpload bool
	Uploaded  string
}

// ErrFor returns the error of field field ("": none).
func (v tilesView) ErrFor(field string) string {
	for _, e := range v.Errors {
		if e.Field == field {
			return e.Msg
		}
	}
	return ""
}

func (m *module) tilesPage(r *http.Request, c *webadmin.Ctx, t *overlay.MstTable, lines []tileLine, v tilesView) tilesView {
	v.Tabs, v.CanWrite = m.tabs(c, "/gates/tiles"), c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled()
	v.Files = m.fileStates(r, overlay.PathGachaCategory)
	v.Pending = anyPending(v.Files)
	v.Problem, v.Deleted = c.Text(t.Problem), t.Deleted
	if v.Base == "" {
		v.Base = t.SHA
	}
	gates, _ := m.s.SummonGates()
	if lines == nil {
		for i, row := range t.Rows {
			k := row.Text(overlay.ColTileID)
			lines = append(lines, tileLine{Index: i, ID: k, Img: row.Text(overlay.ColTileImg), Order: row.Text(overlay.ColTileOrder),
				Gates: row.Text(overlay.ColTileGates)})
		}
	}
	for i := range lines {
		l := &lines[i]
		l.Protected, l.Overlay, l.InImage = protectedTiles[l.ID], t.Overlay[l.ID], t.Base[l.ID]
		l.Art = m.gachaArt(l.Img)
		if m.cfg.TileBand != nil && l.Img != "" {
			l.Frame, l.Missing, l.Measured = m.cfg.TileBand(l.Img)
		}
		var titles []string
		for _, part := range strings.Split(l.Gates, ",") {
			if id, ok := parseUint(part); ok && gates != nil {
				if g, ok := gates.Gate(id); ok {
					titles = append(titles, gateTitle(g))
					l.Refs = append(l.Refs, railGate{ID: id, Title: gateTitle(g), Known: true})
					continue
				}
				titles = append(titles, c.T("#%d (unknown)", id))
				l.Refs = append(l.Refs, railGate{ID: id, Title: "#" + strconv.FormatUint(uint64(id), 10)})
			}
		}
		l.Titles = strings.Join(titles, ", ")
	}
	orderTiles(lines)
	for i := range lines {
		lines[i].First, lines[i].Last = i == 0, i == len(lines)-1
		lines[i].Waiting = lines[i].Art == "" && m.imageOK(lines[i].Img)
	}
	v.Lines, v.CanUpload = lines, m.cfg.SaveImage != nil && v.CanWrite
	v.Phone = m.phoneRail(lines)
	if rot, err := m.s.SummonRotation(); err == nil {
		var s []string
		for _, t := range rot.Rotation.SlotTiles {
			s = append(s, strconv.Itoa(int(t)))
		}
		v.Slots = strings.Join(s, ", ")
	}
	if gates != nil {
		v.Images = m.knownImages(gates)
	}
	return v
}

// orderTiles puts the lines in the order of the rail.
func orderTiles(lines []tileLine) {
	slices.SortStableFunc(lines, func(a, b tileLine) int {
		x, _ := strconv.Atoi(a.Order)
		y, _ := strconv.Atoi(b.Order)
		return cmp.Compare(x, y)
	})
}

// phoneRail returns the rail of this week with the tiles of the draft: the fixed ones, and the
// featured gates after their anchor.
func (m *module) phoneRail(lines []tileLine) []railTile {
	rot, err := m.s.SummonRotation()
	if err != nil {
		return nil
	}
	rotating := map[string]string{}
	for _, e := range rot.Rotation.Pool {
		rotating[strconv.FormatUint(uint64(e.Gate), 10)] = cmp.Or(e.Art, rot.Rotation.DefaultArt)
	}
	var featured []railTile
	if weeks, ok := overlay.RotationWeeks(rot.Rotation, gme.GameWeekAt(m.now().Unix()), 1); ok {
		for _, id := range weeks[0].Gates {
			featured = append(featured, railTile{Featured: true, Art: m.gachaArt(rotating[strconv.FormatUint(uint64(id), 10)]), Gates: []railGate{{ID: id, Title: m.titles()(id)}}})
		}
	}
	anchor := strconv.Itoa(int(rot.Rotation.AfterTile))
	var out []railTile
	for _, l := range lines {
		t := railTile{Art: l.Art}
		for _, g := range l.Refs {
			if _, ok := rotating[strconv.FormatUint(uint64(g.ID), 10)]; !ok {
				t.Gates = append(t.Gates, g)
			}
		}
		if len(t.Gates) > 0 && !l.Removed {
			out = append(out, t)
		}
		if l.ID == anchor {
			out = append(out, featured...)
		}
	}
	return out
}

// moveTile swaps a line with its neighbour: "up:3", "down:3" (the id of the tile).
func moveTile(lines []tileLine, op string) bool {
	verb, id, _ := strings.Cut(op, ":")
	if verb != "up" && verb != "down" {
		return false
	}
	orderTiles(lines)
	i := slices.IndexFunc(lines, func(l tileLine) bool { return l.ID == id })
	j := i + 1
	if verb == "up" {
		j = i - 1
	}
	if i >= 0 && j >= 0 && j < len(lines) {
		lines[i], lines[j] = lines[j], lines[i]
		lines[i].Order, lines[j].Order = lines[j].Order, lines[i].Order
		if lines[i].Order == lines[j].Order { // two tiles of the same rank: number them all
			for k := range lines {
				lines[k].Order = strconv.Itoa(k + 1)
			}
		}
	}
	return true
}

func (m *module) tiles(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	t, err := m.s.SummonTable("gacha_category_mst.json")
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.renderTiles(w, r, c, http.StatusOK, m.tilesPage(r, c, t, nil, tilesView{Uploaded: r.URL.Query().Get("uploaded")}), "")
}

func (m *module) renderTiles(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v tilesView, problem string) {
	p := m.page(r, c, c.T("Rail tiles"), webCrumb(c.T("Tiles")))
	p.Path = "/gates/tiles"
	p.Lead = c.T("The tiles that stay on the summon screen all year round, in the order players scroll them.")
	hole := slices.ContainsFunc(v.Lines, func(l tileLine) bool { return l.Art == "" && !l.Waiting })
	switch {
	case hole:
		webadmin.Guide(p, c.T("A tile has no image: players see a hole there. Choose one."), web.MoodWorried)
	case v.Moved:
		webadmin.Guide(p, c.T("The phone shows the new order. It is written when you save."), web.MoodNeutral)
	default:
		webadmin.Guide(p, c.T("The gates of the rotation have no tile here: they come after tile 3, each in its week."), web.MoodNeutral)
	}
	if problem != "" {
		p.Problem = problem
	} else if v.Report != nil && v.Report.Conflict {
		p.Problem = writeError(c.Lang, &overlay.ConflictError{Paths: conflictPaths(v.Report)})
	}
	p.Data = v
	m.render(w, r, status, "tiles", p)
}

// checkGateList checks a list of gates "2000,2010" (numeric ids, no empty one).
func checkGateList(list string) bool {
	if list == "" {
		return false
	}
	for _, part := range strings.Split(list, ",") {
		if _, ok := parseUint(part); !ok {
			return false
		}
	}
	return true
}

func (m *module) saveTiles(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	t, err := m.s.SummonTable("gacha_category_mst.json")
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := tilesView{Base: r.PostFormValue("base")}
	ids, imgs, orders, lists := r.PostForm["tile_id"], r.PostForm["tile_image"], r.PostForm["tile_order"], r.PostForm["tile_gates"]
	removed := map[string]bool{}
	for _, k := range r.PostForm["removed"] {
		removed[k] = true
	}
	at := func(v []string, i int) string {
		if i < len(v) {
			return strings.TrimSpace(v[i])
		}
		return ""
	}
	var lines []tileLine
	var edit overlay.MstEdit
	for i, id := range ids {
		id = strings.TrimSpace(id)
		row, ok := t.Row(id)
		if !ok {
			continue // a tile gone in the meantime: validation will say so (conflict)
		}
		l := tileLine{Index: len(lines), ID: id, Img: at(imgs, i), Order: at(orders, i), Gates: strings.ReplaceAll(at(lists, i), " ", "")}
		if removed[id] {
			if protectedTiles[id] {
				v.Errors = append(v.Errors, fieldErr{"tile-image-" + strconv.Itoa(l.Index), c.T("Tile %s cannot be removed: the game needs it.", id)})
			} else {
				edit.Remove = append(edit.Remove, id)
				l.Removed = true
				lines = append(lines, l)
				continue
			}
		}
		lines = append(lines, l)
		next := row.Clone()
		v.Errors = append(v.Errors, m.setTile(c.Lang, next, l, strconv.Itoa(l.Index))...)
		if !rowEqual(row, next) {
			edit.Upsert = append(edit.Upsert, next)
		}
	}
	nv := tileLine{ID: strings.TrimSpace(r.PostFormValue("new_id")), Img: strings.TrimSpace(r.PostFormValue("new_image")),
		Order: strings.TrimSpace(r.PostFormValue("new_order")), Gates: strings.ReplaceAll(strings.TrimSpace(r.PostFormValue("new_gates")), " ", "")}
	v.New = nv
	if nv.ID != "" || nv.Img != "" || nv.Gates != "" {
		row, msg := newTileRow(t, nv.ID, nv.Img, nv.Gates)
		if !msg.IsZero() {
			v.Errors = append(v.Errors, fieldErr{"new_id", c.Text(msg)})
		} else {
			if nv.Order != "" {
				if err := row.Set(overlay.ColTileOrder, nv.Order); err != nil {
					v.Errors = append(v.Errors, fieldErr{"new_order", c.T("The order is a whole number.")})
				}
			}
			v.Errors = append(v.Errors, m.setTile(c.Lang, row, tileLine{Img: nv.Img, Order: row.Text(overlay.ColTileOrder), Gates: nv.Gates}, "new")...)
			edit.Upsert = append(edit.Upsert, row)
		}
	}
	if moveTile(lines, r.PostFormValue("op")) {
		v.Errors, v.Moved = nil, true
		m.renderTiles(w, r, c, http.StatusOK, m.tilesPage(r, c, t, lines, v), "")
		return
	}
	if len(v.Errors) > 0 {
		m.renderTiles(w, r, c, http.StatusUnprocessableEntity, m.tilesPage(r, c, t, lines, v), "")
		return
	}
	if len(edit.Upsert) == 0 && len(edit.Remove) == 0 {
		http.Redirect(w, r, "/gates/tiles?done=unchanged", http.StatusSeeOther)
		return
	}
	change, err := m.s.MstChange("gacha_category_mst.json", edit, v.Base)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if r.PostFormValue("op") != "save" {
		rep, err := m.s.Validate(r.Context(), []overlay.Change{change})
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Report = rep
		m.renderTiles(w, r, c, http.StatusOK, m.tilesPage(r, c, t, lines, v), "")
		return
	}
	summary := i18n.Encode(tr.M("rail tiles: %d changed or added, %d removed", len(edit.Upsert), len(edit.Remove)))
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, summary, []overlay.Change{change})
	if err != nil {
		v.Report = rep
		if msg := writeError(c.Lang, err); msg != "" {
			m.renderTiles(w, r, c, http.StatusConflict, m.tilesPage(r, c, t, lines, v), msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	code := "saved"
	if len(results) == 0 {
		code = "unchanged"
	}
	http.Redirect(w, r, "/gates/tiles?done="+code, http.StatusSeeOther)
}

// setTile sets the image, order and gates of a tile; returns the field errors (suffix: the
// line index, or "new"), in lang.
func (m *module) setTile(lang string, row overlay.Row, l tileLine, suffix string) []fieldErr {
	var errs []fieldErr
	field := func(name string) string {
		if suffix == "new" {
			return "new_" + name
		}
		return "tile-" + name + "-" + suffix
	}
	if !m.imageOK(l.Img) {
		errs = append(errs, fieldErr{field("image"), tr.T(lang, "\"%s\" is not an image of content/gacha/: choose an existing file.", l.Img)})
	} else {
		_ = row.Set(overlay.ColTileImg, l.Img)
	}
	if _, err := strconv.Atoi(l.Order); err != nil {
		errs = append(errs, fieldErr{field("order"), tr.T(lang, "The display order is a whole number.")})
	} else if err := row.Set(overlay.ColTileOrder, l.Order); err != nil {
		errs = append(errs, fieldErr{field("order"), i18n.Localize(lang, err)})
	}
	if !checkGateList(l.Gates) {
		errs = append(errs, fieldErr{field("gates"), tr.T(lang, "The gates are ids separated by commas (2000,2010), at least one.")})
	} else {
		_ = row.Set(overlay.ColTileGates, l.Gates)
	}
	return errs
}
