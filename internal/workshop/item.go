package workshop

// The "item" kind (batch AT4): an item_mst row, a copy of a template item of the same sort
// (h0K7wjeH: 1 battle item, 2 material, 3 sphere, 4 evolution item, 5 booster, 6 sphere with
// several effects), whose names, descriptions, rarity, sale price, stack, equippable count,
// sphere category, effects and icon the admin changes; the other columns stay the template's.
//
// Published through X9 items (server/client_units_workshop.json, extension X17): the row enters
// the server's item_mst, and F_ITEM_MST is published to the client. Seen on the emulator
// (2026-11-16): range 9xxxxx accepted, names and icons in the box, the inventory and the battle
// bar, modified effects applied (sphere: ATK ×2; heal: +417 HP).

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"unicode"

	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
)

// Table, columns and directory of the items (packets.ItemMst).
const (
	itemTable        = "item_mst.json"
	colItemID        = "kixHbe54"
	colItemName      = "c7Z6xDB2"
	colItemShort     = "kP3zJ9Ra"
	colItemSort      = "h0K7wjeH"
	colItemIcon      = "Mt3Y0bo5"
	colItemSphereCat = "92udyUrJ"
	colItemRarity    = "7ofj5xa1"
	colItemPrice     = "eKtE6k0n"
	colItemEffects   = "hjAy9St3"
	colItemParams    = "2Smu5Mtq"
	colItemStack     = "m9gd5h1u"
	colItemEquip     = "t1i2vIbT"
	colItemDesc      = "qp37xTDh"
	colItemLongDesc  = "ZC0msu2L"
	itemDir          = "item/"
)

// itemColumns lists the form fields and the columns they fill.
var itemColumns = []struct{ field, col string }{
	{"name", colItemName}, {"short_name", colItemShort}, {"description", colItemDesc}, {"long_description", colItemLongDesc},
	{"rarity", colItemRarity}, {"price", colItemPrice}, {"stack", colItemStack}, {"equippable", colItemEquip},
	{"category", colItemSphereCat}, {"effects", colItemEffects}, {"parameters", colItemParams}, {"icon", colItemIcon},
}

// itemSorts lists the item sorts (h0K7wjeH).
var itemSorts = map[string]i18n.Msg{"1": tr.N("battle item"), "2": tr.N("material"), "3": tr.N("sphere"), "4": tr.N("evolution item"), "5": tr.N("booster"),
	"6": tr.N("sphere with several effects")}

func isSphere(sort string) bool { return sort == "3" || sort == "6" }

type itemKind struct{}

func (itemKind) Info() KindInfo {
	return KindInfo{ID: "item", Label: tr.N("Item"), Plural: tr.N("Items"), Noun: tr.N("item"), Icon: "gem", Lo: 900001, Hi: 999999, ModelField: "template",
		Sections: recipeSections(),
		Fields: append([]Field{
			{Name: "id", Label: tr.N("Id"), Type: FieldID, Hint: tr.N("From 900001 to 999999 (no item of the game or of the community batches). A published content keeps its id.")},
			{Name: "template", Label: tr.N("Template item"), Type: FieldPick, Pick: "items", PickBy: "kind", Max: 10, Required: true,
				Hint: tr.N("An item of the same sort: the columns the form does not show (target, area, visual effect…) stay its own.")},
			{Name: "kind", Label: tr.N("Sort (from the template)"), Type: FieldText, Max: 2, Required: true, ReadOnly: true,
				Hint: tr.N("1 battle item, 2 material, 3 sphere, 4 evolution item, 5 booster, 6 sphere with several effects. It comes from the template and does not change.")},
			{Name: "name", Label: tr.N("Name"), Type: FieldText, Max: 64, Required: true},
			{Name: "short_name", Label: tr.N("Short name"), Type: FieldText, Max: 64, Required: true},
			{Name: "description", Label: tr.N("Short description"), Type: FieldLong, Max: 400,
				Hint: tr.M("A single line; shown under the name (%s).", tr.M("\"%s\"", "Boosts Atk by 5%"))},
			{Name: "long_description", Label: tr.N("Long description"), Type: FieldLong, Max: 1000, Hint: tr.N("A single line.")},
			{Name: "rarity", Label: tr.N("Rarity"), Type: FieldInt, Max: 1, Required: true, Hint: tr.N("From 0 to 7.")},
			{Name: "price", Label: tr.N("Sale price (zel)"), Type: FieldInt, Max: 10, Required: true},
			{Name: "stack", Label: tr.N("Maximum stack"), Type: FieldChoice, Max: 3, Required: true,
				Options: []Option{{"1", plain("1")}, {"99", plain("99")}, {"999", plain("999")}}, Hint: tr.N("The only stacks of the game.")},
			{Name: "equippable", Label: tr.N("Number equippable"), Type: FieldInt, Max: 2, Required: true,
				Hint: tr.N("From 0 to 99 (battle item: per bar; sphere: 1).")},
			{Name: "category", Label: tr.N("Sphere category"), Type: FieldInt, Max: 2, Required: true,
				Hint: tr.N("From 0 to 14 for a sphere; 0 for the other sorts.")},
			{Name: "effects", Label: tr.N("Effects (types)"), Type: FieldText, Max: 200,
				Hint: tr.N("The effect types (hjAy9St3), groups separated by \"@\": \"1\", \"1@17\".")},
			{Name: "parameters", Label: tr.N("Effects (parameters)"), Type: FieldLong, Max: 1000,
				Hint: tr.N("The parameters (2Smu5Mtq), one group per type, separated by \"@\": \"5,0,0,0,0\" (sphere), \"100,120,0,0\" (heal).")},
			{Name: "icon", Label: tr.N("Icon"), Type: FieldText, Max: maxIconName, Required: true, Images: "item", Upload: "item_thum_",
				Hint: tr.N("Three ways to provide the icon: keep the template's, choose another one from the game (files of content/item/, through the picker or their name) or send a PNG with this form; nothing goes into the game before \"Publish\".")},
		}, recipeFields()...),
		Help: tr.N("item_mst: published to the client by X9 (server/client_units_workshop.json: F_ITEM_MST downloaded again by each player). Given through the Presents box, the Bazaar, the shop; crafted in town if it carries a recipe (recipe_mst, unlocked by a building level).")}
}

// itemRows returns item_mst as the next startup will read it (image and override).
func itemRows(env *Env) (*overlay.MstTable, error) { return env.Table(itemTable, colItemID) }

func (itemKind) modelRow(env *Env, model string) (overlay.Row, error) {
	t, err := itemRows(env)
	if err != nil {
		return nil, err
	}
	if model == "" {
		return nil, nil
	}
	r, _ := t.Row(model)
	return r, nil
}

func (k itemKind) New(env *Env, model string) (Form, error) {
	t, err := itemRows(env)
	if err != nil {
		return nil, err
	}
	var row overlay.Row
	if model != "" {
		row, _ = t.Row(model)
	} else {
		// The first game item whose icon is a game file.
		for _, r := range t.Rows {
			if icon := r.Text(colItemIcon); iconNameProblem(icon).IsZero() && env.GameFile(itemDir+icon) {
				row = r
				break
			}
		}
	}
	f := Form{"template": model}
	if row == nil {
		return f, nil
	}
	f["template"], f["kind"] = row.Text(colItemID), row.Text(colItemSort)
	for _, c := range itemColumns {
		f[c.field] = row.Text(c.col)
	}
	return f, nil
}

// itemRow returns the item row of form f: the template's, with the form columns replaced, all as
// text (like the item_mst rows of the game).
func itemRow(model overlay.Row, f Form) map[string]string {
	out := map[string]string{}
	for col := range model {
		out[col] = model.Text(col)
	}
	for _, c := range itemColumns {
		out[c.col] = f.Get(c.field)
	}
	out[colItemID] = f.Get("id")
	return out
}

// encodeRow returns the row as compact JSON, columns sorted, without escaping < > &.
func encodeRow(row map[string]string) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(row); err != nil {
		return nil, err
	}
	return json.RawMessage(bytes.TrimRight(b.Bytes(), "\n")), nil
}

func boundedInt(f Form, field string, label i18n.Msg, lo, hi int64) *FieldError {
	v := f.Get(field)
	if v == "" {
		return nil // required: the workshop says so
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || strconv.FormatInt(n, 10) != v || n < lo || n > hi {
		return &FieldError{field, tr.M("%s: an integer from %d to %d.", label, lo, hi)}
	}
	return nil
}

func (k itemKind) Check(env *Env, f Form) []FieldError {
	var errs []FieldError
	model, err := k.modelRow(env, f.Get("template"))
	if err != nil {
		return []FieldError{{"template", tr.M("item_mst cannot be read: %v", err)}}
	}
	sortOf := f.Get("kind")
	switch {
	case f.Get("template") != "" && model == nil:
		errs = append(errs, FieldError{"template", tr.M("The template item %s is not in item_mst (a game item).", f.Get("template"))})
	case model != nil && model.Text(colItemSort) != sortOf:
		errs = append(errs, FieldError{"template", tr.M("The template item %s is of sort %s; that of this content is %s (%s): choose a template of the same sort.",
			f.Get("template"), model.Text(colItemSort), sortOf, itemSorts[sortOf])})
	}
	if _, ok := itemSorts[sortOf]; !ok && sortOf != "" {
		errs = append(errs, FieldError{"kind", tr.N("The sort ranges from 1 to 6; it comes from the template.")})
	}
	for _, fe := range []*FieldError{boundedInt(f, "rarity", tr.N("Rarity"), 0, 7), boundedInt(f, "price", tr.N("Sale price"), 0, 2147483647),
		boundedInt(f, "equippable", tr.N("Number equippable"), 0, 99), boundedInt(f, "category", tr.N("Sphere category"), 0, 14)} {
		if fe != nil {
			errs = append(errs, *fe)
		}
	}
	if !isSphere(sortOf) && f.Get("category") != "" && f.Get("category") != "0" {
		errs = append(errs, FieldError{"category", tr.N("The sphere category is 0 for an item that is not a sphere.")})
	}
	for _, name := range []string{"name", "short_name", "description", "long_description", "effects", "parameters"} {
		for _, c := range f.Get(name) {
			if !unicode.IsPrint(c) {
				errs = append(errs, FieldError{name, tr.N("No control character.")})
				break
			}
		}
	}
	// The shape of the effects: as many "@" groups on both sides; a sphere, like those of the
	// game (the X9 check).
	effects, params := strings.Split(f.Get("effects"), "@"), strings.Split(f.Get("parameters"), "@")
	if len(effects) != len(params) {
		errs = append(errs, FieldError{"parameters", tr.M("The types have %d group(s) separated by \"@\", the parameters %d: one group of parameters per type.",
			len(effects), len(params))})
	} else if model != nil && isSphere(sortOf) {
		raw, err := encodeRow(itemRow(model, f))
		if err == nil {
			if why := forge.SphereShapeProblem(raw); why != "" {
				errs = append(errs, FieldError{"effects", tr.M("A sphere has the shape of those of the game (positive integer types, parameters that start with a number, an icon); X9 would reject the item: item %s.", why)})
			}
		}
	}
	if f.Get("icon") != "" {
		if why := env.iconProblem(itemDir, f.Get("icon")); !why.IsZero() {
			errs = append(errs, FieldError{"icon", why})
		}
	}
	return append(errs, k.checkRecipe(env, f)...)
}

// CheckChange checks that a published item keeps its sort (a player may hold it).
func (itemKind) CheckChange(_ *Env, f, published Form) []FieldError {
	if f.Get("kind") != published.Get("kind") {
		return []FieldError{{"kind", tr.M("A published item keeps its sort (%s): a player may hold it.", published.Get("kind"))}}
	}
	return nil
}

func (k itemKind) Slots(env *Env, f Form) []Slot {
	modelIcon := ""
	if model, err := k.modelRow(env, f.Get("template")); err == nil && model != nil {
		modelIcon = model.Text(colItemIcon)
	}
	return env.iconSlot(itemDir, tr.N("Item icon"), f.Get("icon"), modelIcon)
}

func (k itemKind) Contribute(env *Env, f Form, b *Build) error {
	model, err := k.modelRow(env, f.Get("template"))
	if err != nil {
		return err
	}
	if model == nil {
		return errNoModel(tr.N("the item"), f.Get("template"), "item_mst")
	}
	raw, err := encodeRow(itemRow(model, f))
	if err != nil {
		return err
	}
	b.ClientItem(f.Get("id"))
	b.ClientRows(itemTable, raw)
	return k.contributeRecipe(env, f, b)
}

// Used returns the server's item_mst (image and override), the client's item table
// (F_ITEM_MST of the content, when it can be read: otherwise X9 will reject anyway), the
// items of server/client_units.json (imported batches) and the ids of recipe_mst (an item's
// id is its recipe's, batch AT4b).
func (k itemKind) Used(env *Env) (map[int64]bool, error) {
	t, err := itemRows(env)
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	add := func(id string) {
		if n, err := strconv.ParseInt(strings.TrimSpace(id), 10, 64); err == nil {
			out[n] = true
		}
	}
	for _, r := range t.Rows {
		add(r.Text(colItemID))
	}
	client, batch := env.clientItems()
	for id := range client {
		add(id)
	}
	for id := range batch {
		add(id)
	}
	// recipe_mst unreadable: no recipe would be published (checkRecipe says so); the id stays
	// free for an item without a recipe.
	recipes, _ := recipeIDs(env)
	for n := range recipes {
		out[n] = true
	}
	return out, nil
}

// errNoModel reports that a content's template has disappeared from its table (what: "the item",
// "the ticket"; table: a table name, or a Msg).
func errNoModel(what i18n.Msg, model string, table any) error {
	return tr.Errorf("%s template %s is not in %s", what, model, table)
}
