package summon

// The tiles of the static rail (gacha_category_mst): image, order and gates of each tile, a
// tile added or removed. Tiles 1 (home banner) and 3 (tutorial) cannot be removed; the
// rotation's featured slots and the tiles of the selectors and of Unit Pick are filled by the
// server.

import (
	"net/http"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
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
					continue
				}
				titles = append(titles, c.T("#%d (unknown)", id))
			}
		}
		l.Titles = strings.Join(titles, ", ")
	}
	v.Lines = lines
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

func (m *module) tiles(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	t, err := m.s.SummonTable("gacha_category_mst.json")
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.renderTiles(w, r, c, http.StatusOK, m.tilesPage(r, c, t, nil, tilesView{}), "")
}

func (m *module) renderTiles(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v tilesView, problem string) {
	p := m.page(r, c, c.T("Rail tiles"), webCrumb(c.T("Tiles")))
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
	if l.Img == "" || m.gachaArt(l.Img) == "" {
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
