package workshop

// The synthesis recipe of a workshop item (batch AT4b), optional: a row of recipe_mst (the
// product, the materials, the karma, the cap, the dates), unlocked by a level of a town building
// (the recipe id in the release_receipe list of the town_facility_lv_mst row, with a double key:
// building and level). Both tables are sent by the server (Initialize); the server reads them
// for PermitRecipe (gme.Town.PermittedRecipes: everything a level unlocks, up to the player's
// level) and for synthesis (ItemMix).
//
// The recipe id is that of the item (900001 to 999999: no game recipe in this range, the
// largest is 8870004). Its row starts from the recipe of the template item if it has one (the
// art XuJL4pc5), otherwise from the shape of the game's recipes (the art of the template item).
// It is published by merge by key into server/mst/recipe_mst.json; its id enters the list of
// the chosen level (server/mst/town_facility_lv_mst.json, merge by the double key), without
// touching the other values of the list (those of the game, of other contents); it leaves the
// list of another level, or all of them, when the content changes level or no longer carries a
// recipe (the recipe_mst row then leaves the override).
//
// The client's synthesis screen reads the recipes from its F_RECIPE_MST table (proof on the
// emulator of 2026-11-22): the recipe id also enters recipes of server/client_places.json
// (extension X20), which publishes the recipe_mst row there.

import (
	"strconv"
	"strings"
	"time"

	"bfserver/internal/overlay"
)

// Recipe tables and columns (packets.ReceipeMst, packets.TownFacilityLvMst).
const (
	recipeTable       = "recipe_mst.json"
	colRecipeID       = "4HqhTf3a"
	colRecipeItem     = "kixHbe54"
	colRecipeCount    = "wgV86x1q"
	colRecipeKarma    = "HTVh8a65"
	colRecipeMats     = "75YV2q1i"
	colRecipeKeyItem  = "7dEB1Kwj"
	colRecipeCap      = "H6k1LIxC"
	colRecipeVisual   = "XuJL4pc5"
	colRecipeStart    = "qA7M9EjP"
	colRecipeEnd      = "SzV0Nps7"
	facilityLvTable   = "town_facility_lv_mst.json"
	colFacility       = "y9ET7Aub"
	colFacilityLv     = "D9wXQI2V"
	colFacilityRecipe = "rGoJ6Ty9"
	// recipeMaterials is the maximum number of materials of a recipe (five in the game's recipes).
	recipeMaterials = 5
	// The dates of an always-open recipe (all those of the game).
	recipeAlwaysStart = "0000-00-00 00:00:00"
	recipeAlwaysEnd   = "9999-12-31 23:59:59"
	recipeDateLayout  = "2006-01-02 15:04:05"
	recipeSection     = "recipe"
)

// facilityKey holds the key columns of town_facility_lv_mst.
var facilityKey = []string{colFacility, colFacilityLv}

// recipeFields returns the recipe fields, in the "recipe" section of an item's form: five
// materials and their quantities, the building and its level, the karma, the cap, the dates.
func recipeFields() []Field {
	var out []Field
	for i := 1; i <= recipeMaterials; i++ {
		n := strconv.Itoa(i)
		mat := Field{Name: "recipe_material" + n, Label: tr.M("Material %d", i), Type: FieldPick, Pick: "items", Max: 10, Section: recipeSection}
		qty := Field{Name: "recipe_quantity" + n, Label: tr.M("Quantity %d", i), Type: FieldInt, Max: 4, Section: recipeSection}
		if i == 1 {
			mat.Hint = tr.N("An item of the game or of the workshop, which the client knows; empty: no material.")
			qty.Hint = tr.N("From 1 to 9999, per synthesis.")
		}
		out = append(out, mat, qty)
	}
	return append(out,
		Field{Name: "recipe_building", Label: tr.N("Building that unlocks it"), Type: FieldChoice, Max: 2, Section: recipeSection,
			Options: []Option{{"1", tr.N("1 · Spheres (spheres)")}, {"2", tr.N("2 · Synthesis (items)")}, {"6", tr.N("6 · LS Spheres")}},
			Hint:    tr.N("The town building (town_facility_lv_mst): Spheres for a sphere, Synthesis for an item, like the game's recipes.")},
		Field{Name: "recipe_level", Label: tr.N("Building level"), Type: FieldInt, Max: 3, Section: recipeSection,
			Hint: tr.N("The level that unlocks it; every level above keeps it (Spheres: 1 to 79, Synthesis: 1 to 31, LS Spheres: 0, in the game).")},
		Field{Name: "recipe_karma", Label: tr.N("Karma per synthesis"), Type: FieldInt, Max: 10, Section: recipeSection,
			Hint: tr.N("Empty: 0 (the game goes from 0 to 150,000).")},
		Field{Name: "recipe_cap", Label: tr.N("Cap"), Type: FieldInt, Max: 4, Section: recipeSection,
			Hint: tr.N("-1 or empty: unlimited; otherwise the number of syntheses per player (1: a single one, like 75 recipes of the game).")},
		Field{Name: "recipe_start", Label: tr.N("Open from (UTC)"), Type: FieldText, Max: 19, Section: recipeSection,
			Hint: tr.N("YYYY-MM-DD HH:MM:SS; empty: always (like the game's recipes).")},
		Field{Name: "recipe_end", Label: tr.N("Open until (UTC)"), Type: FieldText, Max: 19, Section: recipeSection,
			Hint: tr.N("YYYY-MM-DD HH:MM:SS; empty: no end. The client shows the remaining time.")},
	)
}

// recipeSections returns the recipe section.
func recipeSections() []Section {
	return []Section{{ID: recipeSection, Title: tr.N("Synthesis recipe (optional)"),
		Hint: tr.N("A recipe makes the item crafted in town, with its materials and karma, from the chosen building level. Its id is the item's. Leave the whole section empty for an item without a recipe; emptied after publication, the recipe is withdrawn.")}}
}

// hasRecipe reports whether a recipe field is filled in.
func hasRecipe(f Form) bool {
	for name, v := range f {
		if strings.HasPrefix(name, "recipe_") && v != "" {
			return true
		}
	}
	return false
}

// recipeMaterial is a material of the recipe and its quantity.
type recipeMaterial struct {
	n          int
	item, qty  string
	itemF, qtF string
}

func recipeMaterialsOf(f Form) []recipeMaterial {
	var out []recipeMaterial
	for i := 1; i <= recipeMaterials; i++ {
		n := strconv.Itoa(i)
		m := recipeMaterial{n: i, item: f.Get("recipe_material" + n), qty: f.Get("recipe_quantity" + n),
			itemF: "recipe_material" + n, qtF: "recipe_quantity" + n}
		if m.item != "" || m.qty != "" {
			out = append(out, m)
		}
	}
	return out
}

// recipeDate returns the date of a field ("": that of an always-open recipe).
func recipeDate(v, always string) (string, time.Time, bool) {
	if v == "" {
		return always, time.Time{}, true
	}
	t, err := time.Parse(recipeDateLayout, v)
	if err != nil || t.Format(recipeDateLayout) != v {
		return "", time.Time{}, false
	}
	return v, t, true
}

// knownItems returns the items a recipe can require or produce: item_mst of the next startup,
// the items of server/client_units.json and those of the workshop (its drafts).
// client: those the client knows (F_ITEM_MST of the content, items published by X9 and by the
// workshop); nil when its table does not read (nothing is then rejected on that ground).
func (k itemKind) knownItems(env *Env) (server, client map[string]bool, err error) {
	t, err := itemRows(env)
	if err != nil {
		return nil, nil, err
	}
	server = map[string]bool{}
	for _, r := range t.Rows {
		server[r.Text(colItemID)] = true
	}
	client, batch := env.clientItems()
	for id := range batch {
		server[id] = true
	}
	drafts, err := env.drafts()
	if err != nil {
		return nil, nil, err
	}
	for _, d := range drafts {
		if d.Kind == "item" {
			server[d.Ident] = true
			if client != nil {
				client[d.Ident] = true
			}
		}
	}
	return server, client, nil
}

// checkRecipe runs the recipe checks (none without a recipe).
func (k itemKind) checkRecipe(env *Env, f Form) []FieldError {
	if !hasRecipe(f) {
		return nil
	}
	var errs []FieldError
	mats := recipeMaterialsOf(f)
	if len(mats) == 0 {
		errs = append(errs, FieldError{"recipe_material1", tr.N("A recipe requires at least one material (or empty the whole section: no recipe).")})
	}
	server, client, err := k.knownItems(env)
	if err != nil {
		return append(errs, FieldError{"recipe_material1", tr.M("The game items cannot be read: %v", err)})
	}
	seen := map[string]bool{}
	for _, m := range mats {
		switch {
		case m.item == "":
			errs = append(errs, FieldError{m.itemF, tr.M("Material %d: a quantity without a material.", m.n)})
		case !isDecimal(m.item):
			errs = append(errs, FieldError{m.itemF, tr.M("Material %d: the id of an item (a number).", m.n)})
		case m.item == f.Get("id"):
			errs = append(errs, FieldError{m.itemF, tr.M("Material %d: the item cannot be crafted from itself.", m.n)})
		case seen[m.item]:
			errs = append(errs, FieldError{m.itemF, tr.M("Material %d: the item %s is already a material; add up the quantities.", m.n, m.item)})
		case !server[m.item]:
			errs = append(errs, FieldError{m.itemF, tr.M("Material %d: the item %s is neither in item_mst nor in the workshop.", m.n, m.item)})
		case client != nil && !client[m.item]:
			errs = append(errs, FieldError{m.itemF, tr.M("Material %d: the client does not know the item %s (the synthesis screen would crash): take an item the client knows.", m.n, m.item)})
		}
		seen[m.item] = true
		if m.item != "" {
			if fe := boundedInt(Form{m.qtF: m.qty}, m.qtF, tr.M("Quantity %d", m.n), 1, 9999); fe != nil {
				errs = append(errs, *fe)
			} else if m.qty == "" {
				errs = append(errs, FieldError{m.qtF, tr.M("Quantity %d: required.", m.n)})
			}
		}
	}
	if fe := boundedInt(f, "recipe_karma", tr.N("Karma"), 0, 2147483647); fe != nil {
		errs = append(errs, *fe)
	}
	if v := f.Get("recipe_cap"); v != "" && v != "-1" {
		if fe := boundedInt(f, "recipe_cap", tr.N("Cap (-1: unlimited)"), 1, 9999); fe != nil {
			errs = append(errs, *fe)
		}
	}
	_, start, okStart := recipeDate(f.Get("recipe_start"), recipeAlwaysStart)
	_, end, okEnd := recipeDate(f.Get("recipe_end"), recipeAlwaysEnd)
	if !okStart {
		errs = append(errs, FieldError{"recipe_start", tr.N("Start: a date YYYY-MM-DD HH:MM:SS (UTC), or empty.")})
	}
	if !okEnd {
		errs = append(errs, FieldError{"recipe_end", tr.N("End: a date YYYY-MM-DD HH:MM:SS (UTC), or empty.")})
	}
	if okStart && okEnd && !start.IsZero() && !end.IsZero() && !end.After(start) {
		errs = append(errs, FieldError{"recipe_end", tr.N("The end comes after the start.")})
	}
	bat, lv := f.Get("recipe_building"), f.Get("recipe_level")
	switch {
	case bat == "":
		errs = append(errs, FieldError{"recipe_building", tr.N("Building that unlocks it: to choose.")})
	case lv == "":
		errs = append(errs, FieldError{"recipe_level", tr.N("Building level: required.")})
	case !isDecimal(lv):
		errs = append(errs, FieldError{"recipe_level", tr.N("Building level: an integer.")})
	default:
		t, err := env.TableCols(facilityLvTable, facilityKey)
		if err != nil {
			errs = append(errs, FieldError{"recipe_level", tr.M("town_facility_lv_mst cannot be read: %v", err)})
			break
		}
		if _, ok := t.Row(bat + overlay.KeySep + lv); !ok {
			var levels []int
			for _, r := range t.Rows {
				if r.Text(colFacility) == bat {
					if n, err := strconv.Atoi(r.Text(colFacilityLv)); err == nil {
						levels = append(levels, n)
					}
				}
			}
			why := tr.M("The building %s has no level in town_facility_lv_mst.", bat)
			if len(levels) > 0 {
				lo, hi := levels[0], levels[0]
				for _, n := range levels {
					lo, hi = min(lo, n), max(hi, n)
				}
				why = tr.M("The building %s ranges from level %d to level %d in town_facility_lv_mst.", bat, lo, hi)
			}
			errs = append(errs, FieldError{"recipe_level", why})
		}
	}
	return errs
}

// isDecimal reports whether v is a positive integer written without a leading zero.
func isDecimal(v string) bool {
	n, err := strconv.ParseInt(v, 10, 64)
	return err == nil && n >= 0 && strconv.FormatInt(n, 10) == v
}

// recipeRow returns the recipe_mst row of the recipe of form f (id: that of the item).
func (k itemKind) recipeRow(env *Env, f Form) (overlay.Row, error) {
	t, err := env.Table(recipeTable, colRecipeID)
	if err != nil {
		return nil, err
	}
	model := f.Get("template")
	var row overlay.Row
	for _, r := range t.Rows {
		if r.Text(colRecipeItem) == model {
			row = r.Clone()
			break
		}
	}
	if row == nil {
		// The shape of the game's recipes (all their values as text); the art: that of the
		// template item.
		visual := "0"
		if m, err := k.modelRow(env, model); err == nil && m != nil {
			visual = m.Text(colRecipeVisual)
		}
		row = overlay.Row{colRecipeVisual: visual}
		for _, c := range []string{colRecipeID, colRecipeItem, colRecipeCount, colRecipeKarma, colRecipeMats, colRecipeKeyItem,
			colRecipeCap, colRecipeStart, colRecipeEnd} {
			row[c] = ""
		}
	}
	var mats []string
	for _, m := range recipeMaterialsOf(f) {
		mats = append(mats, m.item+":"+m.qty)
	}
	karma, capAmount := f.Get("recipe_karma"), f.Get("recipe_cap")
	if karma == "" {
		karma = "0"
	}
	if capAmount == "" {
		capAmount = "-1"
	}
	start, _, _ := recipeDate(f.Get("recipe_start"), recipeAlwaysStart)
	end, _, _ := recipeDate(f.Get("recipe_end"), recipeAlwaysEnd)
	for _, s := range []struct{ col, value string }{{colRecipeID, f.Get("id")}, {colRecipeItem, f.Get("id")}, {colRecipeCount, "1"},
		{colRecipeKarma, karma}, {colRecipeMats, strings.Join(mats, ",")}, {colRecipeKeyItem, ""}, {colRecipeCap, capAmount},
		{colRecipeStart, start}, {colRecipeEnd, end}} {
		if err := row.Set(s.col, s.value); err != nil {
			return nil, err
		}
	}
	return row, nil
}

// contributeRecipe adds the content's recipe (recipe_mst row, id in the list of its building
// level), or its removal.
func (k itemKind) contributeRecipe(env *Env, f Form, b *Build) error {
	id := f.Get("id")
	if !hasRecipe(f) {
		b.RemoveRow(recipeTable, colRecipeID, id)
		b.ListEntry(facilityLvTable, facilityKey, colFacilityRecipe, id, nil)
		b.ClientRecipe(id, false)
		return nil
	}
	row, err := k.recipeRow(env, f)
	if err != nil {
		return err
	}
	b.UpsertRow(recipeTable, colRecipeID, row)
	b.ListEntry(facilityLvTable, facilityKey, colFacilityRecipe, id, []string{f.Get("recipe_building"), f.Get("recipe_level")})
	// Extension X20: the client reads its recipes from F_RECIPE_MST (proof of 2026-11-22).
	b.ClientRecipe(id, true)
	return nil
}

// recipeIDs returns the ids of recipe_mst (next startup), which a new item does not take (its
// id is that of its recipe).
func recipeIDs(env *Env) (map[int64]bool, error) {
	t, err := env.Table(recipeTable, colRecipeID)
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	for _, r := range t.Rows {
		if n, err := strconv.ParseInt(r.Text(colRecipeID), 10, 64); err == nil {
			out[n] = true
		}
	}
	return out, nil
}
