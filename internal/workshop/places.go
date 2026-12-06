package workshop

// The Vortex places (batch AT7b, docs/web/workshop.md § "AT7b"): what the "zone", "dungeon" and
// "mission" kinds share. The tables read are those of the next startup (the image and
// server/mst/); a workshop place not yet published is read from its draft.
//
// What makes a place appear in the Vortex (AT6 proof on the emulator, internal/cache
// setup_tables.go):
//   - an area of land 99 with an id below 200 000 is a tile; it is hidden if it has no
//     dungeon, if its name or that of one of its dungeons is not displayable (non-ASCII,
//     "???"), or if the set of banners of its dungeons is that of another tile;
//   - a dungeon appears as soon as one of its missions has a battle; a mission, when it has one;
//   - the client shows a dungeon and a mission that its tables carry (extension X20); an area
//     only needs its area_mst row (UserInfo sends it).

import (
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
)

// Tables and columns of the places (packets.AreaMst, DungeonMst, MissionMst).
const (
	areaTable     = "area_mst.json"
	dungeonTable  = "dungeon_mst.json"
	missionTable  = "mission_mst.json"
	colAreaID     = "VjCY7rX4" // the area (area_mst), that of a dungeon or a mission
	colAreaParent = "sHMai2ZG"
	colAreaName   = "V84mzqoX"
	colAreaPlate  = "H0UB8pqm"
	colLandID     = "9C64Qwe0"
	colOrder      = "XuJL4pc5"
	colPlaceDesc  = "qp37xTDh"
	colDungeonID  = "MHx05sXt" // the dungeon (dungeon_mst), that of a mission
	colDungeonNm  = "bWsLFP96"
	colBanner     = "21VKZo0E"
	colBattleBg   = "L8iA9M6c"
	colMissionID  = "j28VNcUW"
	colRequires   = "HSRhkf70"

	// vortexLand is the Vortex land; vortexAreaMax: a top-level tile has a lower id
	// (kVortexAreaIDMax of the cache).
	vortexLand    = "99"
	vortexAreaMax = 200000
	// dungeonDir holds banners, plates and battle backgrounds under content/.
	dungeonDir = "dungeon/"
	areaDir    = "area/"
	// Dimensions of the game images (read on 2026-11-22: 436 banners at 640 × 224, 359
	// backgrounds out of 362 at 640 × 440).
	bannerW, bannerH = 640, 224
	battleW, battleH = 640, 440

	zoneKindID    = "zone"
	dungeonKindID = "dungeon"
	missionKindID = "mission"
)

// Requirer is a kind one of whose contents requires other workshop contents (the area of a
// dungeon, the dungeon of a mission, batch AT7b): the dry-run validation publishes with it those
// awaiting publication, as "Publish" will.
type Requirer interface {
	Requires(env *Env, f Form) []Ref
}

// Ref is a workshop content, by its kind and its id.
type Ref struct{ Kind, Ident string }

// FormSeeder is a kind whose new form takes values given by the page (the dungeon of a new
// mission, "New mission in this dungeon") before the id is suggested.
type FormSeeder interface {
	Seed(env *Env, f Form, preset Form)
}

// allTextRow returns row r with all its columns as text (null: ""), like the client tables that
// X20 publishes (and those of the image).
func allTextRow(r overlay.Row) overlay.Row {
	out := make(overlay.Row, len(r))
	for col := range r {
		out[col] = r.Text(col)
	}
	return out
}

// displayable reports whether the name is displayed in the Vortex (cache.isDisplayableName: no
// non-ASCII byte, no three "?" in a row). A name that is not displayed hides its area's tile.
func displayable(name string) bool {
	run := 0
	for i := 0; i < len(name); i++ {
		if name[i] > 0x7F {
			return false
		}
		if name[i] == '?' {
			run++
		} else {
			run = 0
		}
		if run >= 3 {
			return false
		}
	}
	return true
}

// placeDrafts returns the workshop contents of kind kind, by id.
func (e *Env) placeDrafts(kind string) map[string]*Draft {
	out := map[string]*Draft{}
	drafts, err := e.drafts()
	if err != nil {
		return out
	}
	for _, d := range drafts {
		if d.Kind == kind {
			out[d.Ident] = d
		}
	}
	return out
}

// formOf returns the form of a workshop content as a publication would publish it (the current
// form).
func formOf(d *Draft) Form { return d.Form }

// geo holds the areas at next startup, read once.
type geo struct {
	areas    *overlay.MstTable
	byID     map[string]overlay.Row
	parents  map[string]bool // the areas that contain others (categories)
	vortex   map[string]bool // the Vortex areas (top level, or placed under one)
	dungeons *overlay.MstTable
	dByID    map[string]overlay.Row
}

// geography returns area_mst and dungeon_mst at next startup, indexed.
func (e *Env) geography() (*geo, error) {
	if e.geo != nil {
		return e.geo, nil
	}
	areas, err := e.Table(areaTable, colAreaID)
	if err != nil {
		return nil, err
	}
	dungeons, err := e.Table(dungeonTable, colDungeonID)
	if err != nil {
		return nil, err
	}
	g := &geo{areas: areas, byID: map[string]overlay.Row{}, parents: map[string]bool{}, vortex: map[string]bool{},
		dungeons: dungeons, dByID: map[string]overlay.Row{}}
	for _, r := range areas.Rows {
		id := r.Text(colAreaID)
		if _, dup := g.byID[id]; !dup {
			g.byID[id] = r
		}
		if p := r.Text(colAreaParent); p != "" && p != "0" {
			g.parents[p] = true
		}
	}
	for id, r := range g.byID {
		g.vortex[id] = vortexArea(g.byID, r)
	}
	for _, r := range dungeons.Rows {
		if id := r.Text(colDungeonID); g.dByID[id] == nil {
			g.dByID[id] = r
		}
	}
	e.geo = g
	return g, nil
}

// vortexArea reports whether area r is in the Vortex (land 99, id below 200 000 or placed under
// such an area, over eight levels at most, like the cache).
func vortexArea(byID map[string]overlay.Row, r overlay.Row) bool {
	if r.Text(colLandID) != vortexLand {
		return false
	}
	if n, err := strconv.Atoi(r.Text(colAreaID)); err == nil && n < vortexAreaMax {
		return true
	}
	at := r
	for range 8 {
		parent, ok := byID[at.Text(colAreaParent)]
		if !ok || parent.Text(colLandID) != vortexLand {
			return false
		}
		at = parent
		if n, err := strconv.Atoi(at.Text(colAreaID)); err == nil && n > 0 && n < vortexAreaMax {
			return true
		}
	}
	return false
}

// zonePlace returns area id of a dungeon: from the game (area_mst at next startup) or from the
// workshop (its draft); ok false: neither. why: why it cannot receive a dungeon (outside the
// Vortex, category).
func (e *Env) zonePlace(id string) (land string, workshop bool, why i18n.Msg, ok bool) {
	if _, isDraft := e.placeDrafts(zoneKindID)[id]; isDraft {
		return vortexLand, true, i18n.Msg{}, true
	}
	g, err := e.geography()
	if err != nil {
		return "", false, tr.M("area_mst cannot be read: %v", err), false
	}
	r, found := g.byID[id]
	switch {
	case !found:
		return "", false, i18n.Msg{}, false
	case !g.vortex[id]:
		return r.Text(colLandID), false, tr.M("The area %s is not a Vortex area (land 99, id under 200,000 or placed under such an area).", id), true
	case g.parents[id]:
		return r.Text(colLandID), false, tr.M("The area %s \"%s\" is a category (it contains other areas): choose an area that contains dungeons.", id, r.Text(colAreaName)), true
	case !displayable(r.Text(colAreaName)) || g.unreadableDungeon(id):
		// The cache hides it (setup_tables.go): a new dungeon would not appear there, and its days
		// would make server/vortex.json rejected at startup.
		return r.Text(colLandID), false, tr.M("The area %s is hidden from the Vortex: its name or that of one of its dungeons is not displayed (non-ASCII, \"???\"). Choose another area.", id), true
	}
	return r.Text(colLandID), false, i18n.Msg{}, true
}

// unreadableDungeon reports whether a dungeon of area area has a name that is not displayed.
func (g *geo) unreadableDungeon(area string) bool {
	for _, r := range g.dungeons.Rows {
		if r.Text(colAreaID) == area && r.Text(colLandID) == vortexLand && !displayable(r.Text(colDungeonNm)) {
			return true
		}
	}
	return false
}

// dungeonPlace returns dungeon id of a mission: its area and its land, from the game (dungeon_mst
// at next startup) or from the workshop (its draft); ok false: neither.
func (e *Env) dungeonPlace(id string) (zone, land string, workshop, ok bool) {
	if d, isDraft := e.placeDrafts(dungeonKindID)[id]; isDraft {
		f := formOf(d)
		land, _, _, _ = e.zonePlace(f.Get("zone"))
		return f.Get("zone"), land, true, true
	}
	g, err := e.geography()
	if err != nil {
		return "", "", false, false
	}
	r, found := g.dByID[id]
	if !found {
		return "", "", false, false
	}
	return r.Text(colAreaID), r.Text(colLandID), false, true
}

// vortexDungeon reports whether game dungeon id is in the Vortex (land 99, Vortex area).
func (g *geo) vortexDungeon(id string) bool {
	r, ok := g.dByID[id]
	return ok && r.Text(colLandID) == vortexLand && g.vortex[r.Text(colAreaID)]
}

// bannerClash returns the tile whose set of banners would be that of area zone when dungeon self
// ("": none) carries banner banner there; "": none. The cache hides one of the two tiles (the
// lowest display_order is kept, setup_tables.go). The area's dungeons are those of the next
// startup and those of the workshop. Zero Msg: none.
func (e *Env) bannerClash(zone, self, banner string) i18n.Msg {
	g, err := e.geography()
	if err != nil {
		return i18n.Msg{}
	}
	sets := map[string][]string{}
	// unreadable: the areas an unreadable name already hides (itself or one of its dungeons:
	// "???", non-ASCII); they do not enter the comparison (Straylize, 103610, and its banner).
	unreadable := map[string]bool{}
	for _, r := range g.dungeons.Rows {
		id := r.Text(colDungeonID)
		if id == self || r.Text(colLandID) != vortexLand {
			continue
		}
		area := r.Text(colAreaID)
		sets[area] = append(sets[area], r.Text(colBanner))
		if !displayable(r.Text(colDungeonNm)) {
			unreadable[area] = true
		}
	}
	for id, d := range e.placeDrafts(dungeonKindID) {
		if id == self || g.dByID[id] != nil {
			continue // published: already in dungeon_mst (its current row equals the draft's)
		}
		f := formOf(d)
		sets[f.Get("zone")] = append(sets[f.Get("zone")], f.Get("banner"))
	}
	mine := append(slices.Clone(sets[zone]), banner)
	slices.Sort(mine)
	key := strings.Join(mine, "\x00")
	zones := e.placeDrafts(zoneKindID)
	for area, banners := range sets {
		if area == zone || g.parents[area] || !g.vortex[area] && zones[area] == nil || unreadable[area] {
			continue
		}
		if r, ok := g.byID[area]; ok && !displayable(r.Text(colAreaName)) {
			continue
		}
		slices.Sort(banners)
		if strings.Join(banners, "\x00") == key {
			if r, ok := g.byID[area]; ok {
				return tr.M("%s \"%s\"", area, r.Text(colAreaName))
			} else if d := zones[area]; d != nil {
				return tr.M("%s \"%s\" (workshop)", area, d.Form.Get("name"))
			}
			return plain(area)
		}
	}
	return i18n.Msg{}
}

// placeID parses the id of a place (number without leading zero); false otherwise.
func placeID(text string) (int64, bool) {
	n, err := strconv.ParseInt(text, 10, 64)
	return n, err == nil && n >= 0 && strconv.FormatInt(n, 10) == text
}
