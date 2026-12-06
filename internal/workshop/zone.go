package workshop

// The "zone" kind (batch AT7b): a Vortex tile, a row of area_mst only (seen on the emulator
// during the AT6 proof: UserInfo sends the area table, the client replaces its own; no client
// table to publish). Copy of a Vortex area: the administrator changes the name, the plate (the
// tile image), the order and the parent category; the kind, the background and the description
// stay those of the template. Published by key merge into server/mst/area_mst.json.
//
// An area without a dungeon is hidden: it appears at the restart following the publication of
// one of its dungeons ("dungeon" kind).

import (
	"strconv"

	"bfserver/internal/overlay"
)

// Range of workshop areas: 197000 to 197890, in steps of 10 (197900 to 197990 stay for tests
// made by hand, AT6 proof); below 200 000, a top-level tile.
const zoneLo, zoneHi = 197000, 197890

type zoneKind struct{}

func (zoneKind) Info() KindInfo {
	return KindInfo{ID: zoneKindID, Label: tr.N("Vortex area"), Plural: tr.N("Vortex areas"), Icon: "map", Lo: zoneLo, Hi: zoneHi,
		Noun: tr.N("Vortex area##noun"), ModelField: "template", Feminine: true, ModelFromWorkshop: true,
		Fields: []Field{
			{Name: "id", Label: tr.N("Id"), Type: FieldID,
				Hint: tr.N("From 197000 to 197890, in steps of 10 (under 200,000: a top-level tile; 197900 to 197990 are kept for tests). A published content keeps its id.")},
			{Name: "template", Label: tr.N("Template area"), Type: FieldPick, Pick: "zones:99", Max: 10, Required: true,
				Hint: tr.N("A Vortex area: its kind, its background and its description stay its own.")},
			{Name: "name", Label: tr.N("Name"), Type: FieldText, Max: 64, Required: true,
				Hint: tr.N("The name of the area, in plain text (ASCII letters, without accents: otherwise the server hides the tile).")},
			{Name: "plate", Label: tr.N("Tile plate"), Type: FieldText, Max: maxIconName, Required: true, Images: "dungeon",
				Upload: "sp_quest_banner_zone_",
				Hint:   tr.N("The image of the tile, a 640 × 224 PNG under content/dungeon/: keep the template's, choose another one from the game (picker, or its name) or send one with this form.")},
			{Name: "order", Label: tr.N("Order"), Type: FieldInt, Max: 9, Required: true,
				Hint: tr.N("The place of the tile: the largest at the top of the Vortex (those of the game go up to 12,600; the Parade is forced to 99,999).")},
			{Name: "parent", Label: tr.N("Parent category"), Type: FieldPick, Pick: "zones:99", Max: 10,
				Hint: tr.N("Empty or 0: a tile at the top level of the Vortex; otherwise a Vortex category (an area that contains others, like 100002 or 100005).")},
		},
		Help: tr.N("area_mst: a Vortex tile (UserInfo sends the areas: no client table changes). It stays hidden as long as no dungeon is published there.")}
}

// zoneModel returns the row of the template area (nil: missing).
func zoneModel(env *Env, model string) (overlay.Row, error) {
	g, err := env.geography()
	if err != nil {
		return nil, err
	}
	return g.byID[model], nil
}

func (k zoneKind) New(env *Env, model string) (Form, error) {
	g, err := env.geography()
	if err != nil {
		return nil, err
	}
	if model == "" {
		// The first top-level Vortex tile whose plate is a game file.
		for _, r := range g.areas.Rows {
			id := r.Text(colAreaID)
			p := r.Text(colAreaParent)
			if g.vortex[id] && !g.parents[id] && (p == "" || p == "0") && env.GameFile(dungeonDir+r.Text(colAreaPlate)) {
				model = id
				break
			}
		}
	}
	f := Form{"template": model}
	if r := g.byID[model]; r != nil {
		f["name"], f["plate"], f["order"], f["parent"] = r.Text(colAreaName), r.Text(colAreaPlate), r.Text(colOrder), r.Text(colAreaParent)
	}
	return f, nil
}

// SuggestID returns the first free id in steps of 10.
func (zoneKind) SuggestID(_ *Env, _ Form, free func(int64) bool) (int64, bool) {
	for n := int64(zoneLo); n <= zoneHi; n += 10 {
		if free(n) {
			return n, true
		}
	}
	return 0, false
}

func (k zoneKind) Check(env *Env, f Form) []FieldError {
	var errs []FieldError
	if n, ok := placeID(f.Get("id")); ok && n%10 != 0 {
		errs = append(errs, FieldError{"id", tr.N("The id of an area goes in steps of 10 (197000, 197010…).")})
	}
	g, err := env.geography()
	if err != nil {
		return append(errs, FieldError{"template", tr.M("area_mst cannot be read: %v", err)})
	}
	if m := f.Get("template"); m != "" {
		if r := g.byID[m]; r == nil || !g.vortex[m] {
			errs = append(errs, FieldError{"template", tr.M("The template area %s is not a Vortex area of area_mst.", m)})
		}
	}
	if name := f.Get("name"); name != "" && !displayable(name) {
		errs = append(errs, FieldError{"name", tr.N("The name has only ASCII characters (without accents) and not \"???\": otherwise the server hides the tile.")})
	}
	if p := f.Get("plate"); p != "" && !env.GameFile(areaDir+p) {
		if why := env.fileProblem(dungeonDir, p, ".png"); !why.IsZero() {
			errs = append(errs, FieldError{"plate", why})
		}
	}
	if fe := boundedInt(f, "order", tr.N("The order"), 0, 2147483647); fe != nil {
		errs = append(errs, *fe)
	}
	if p := f.Get("parent"); p != "" && p != "0" && (!g.parents[p] || !g.vortex[p]) {
		errs = append(errs, FieldError{"parent", tr.M("The parent category %s is not a Vortex category (an area that contains others): empty or 0 for the top level.", p)})
	}
	return errs
}

func (k zoneKind) Slots(env *Env, f Form) []Slot {
	p := f.Get("plate")
	if p == "" || env.GameFile(areaDir+p) {
		return nil // a game plate under content/area/: nothing to provide
	}
	modelPlate := ""
	if r, err := zoneModel(env, f.Get("template")); err == nil && r != nil {
		modelPlate = r.Text(colAreaPlate)
	}
	return env.fileSlot("plate-", dungeonDir, tr.N("Tile plate"), p, modelPlate, SlotPNG, bannerW, bannerH)
}

func (k zoneKind) Contribute(env *Env, f Form, b *Build) error {
	model, err := zoneModel(env, f.Get("template"))
	if err != nil {
		return err
	}
	if model == nil {
		return errNoModel(tr.N("the area"), f.Get("template"), "area_mst")
	}
	row := allTextRow(model)
	// Empty: top level, written 0 (the parent of a template area can be null, 247 Vortex areas of
	// the image: "" would name a missing area, and the forge would reject the row).
	parent := f.Get("parent")
	if parent == "" {
		parent = "0"
	}
	for _, s := range []struct{ col, value string }{{colAreaID, f.Get("id")}, {colAreaName, f.Get("name")},
		{colAreaPlate, f.Get("plate")}, {colOrder, f.Get("order")}, {colAreaParent, parent}} {
		row[s.col] = s.value
	}
	b.UpsertRow(areaTable, colAreaID, row)
	return nil
}

// Used returns area_mst of the next startup.
func (zoneKind) Used(env *Env) (map[int64]bool, error) {
	g, err := env.geography()
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	for id := range g.byID {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			out[n] = true
		}
	}
	return out, nil
}
